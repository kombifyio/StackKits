// Package main provides the HTTP API server for kombify StackKits.
//
// This is a lightweight REST API that wraps the existing CLI logic,
// making StackKits functionality available to:
//   - kombify Stack (via internal calls or Cloudflare Edge)
//   - kombify Gateway (Cloudflare Edge) for external consumers
//   - AI agents and native client apps
//
// Usage:
//
//	stackkit-server                          # default :8082
//	stackkit-server --port 9090             # custom port
//	stackkit-server --base-dir /stackkits   # custom StackKit directory
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"github.com/kombifyio/stackkits/internal/ownapplication"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/kombifyio/stackkits/internal/accessgatetable"
	"github.com/kombifyio/stackkits/internal/api"
	"github.com/kombifyio/stackkits/internal/auth"
	"github.com/kombifyio/stackkits/internal/auth/cookiescrubber"
	"github.com/kombifyio/stackkits/internal/auth/gateserver"
	"github.com/kombifyio/stackkits/internal/federationcontrol"
	"github.com/kombifyio/stackkits/internal/federationdataplane"
	"github.com/kombifyio/stackkits/internal/identity"
	"github.com/kombifyio/stackkits/internal/localorigin"
	"github.com/kombifyio/stackkits/internal/localowner"
	"github.com/kombifyio/stackkits/internal/runtimeexecutor/nativehost"
	"github.com/kombifyio/stackkits/internal/runtimeprofile"
	"github.com/kombifyio/stackkits/internal/stackkitmcp"
	"github.com/kombifyio/stackkits/internal/telemetry"
)

// Build identity is set at build time via ldflags.
var (
	Version   = "dev"
	GitCommit = "unknown"
	BuildDate = "unknown"
)

const apiWriteTimeout = 14*time.Minute + 30*time.Second

func main() {
	if err := runtimeprofile.Boot(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	port := flag.Int("port", 8082, "HTTP server port")
	baseDir := flag.String("base-dir", "", "Base directory for StackKit definitions (default: executable directory)")
	apiKey := flag.String("api-key", "", "API key for authentication (or set STACKKITS_API_KEY env var)")
	allowUnauthenticated := flag.Bool("allow-unauthenticated", false, "Allow unauthenticated API access for local development only (or set STACKKITS_ALLOW_UNAUTHENTICATED=true)")
	corsOrigins := flag.String("cors-origins", "", "Comma-separated allowed CORS origins (or set STACKKITS_CORS_ORIGINS; empty disables browser CORS)")
	allowWildcardCORS := flag.Bool("allow-wildcard-cors", false, "Allow wildcard CORS for local development only (or set STACKKITS_ALLOW_WILDCARD_CORS=true)")
	rateLimit := flag.Int("rate-limit", 60, "Max requests per IP per minute; 0 = no limit (or set STACKKITS_RATE_LIMIT)")
	trustedProxies := flag.String("trusted-proxies", "", "Comma-separated trusted proxy IPs/CIDRs for X-Forwarded-For rate limiting (or set STACKKITS_TRUSTED_PROXIES)")
	logDir := flag.String("log-dir", "", "Directory containing deploy logs (or set STACKKITS_LOG_DIR)")
	logLevel := flag.String("log-level", "info", "Log level: debug, info, warn, error")
	mcpToken := flag.String("mcp-token", "", "Dedicated bearer token for POST /mcp (or set STACKKIT_MCP_TOKEN or STACKKIT_MCP_TOKEN_FILE); without one /mcp denies every request")
	mcpAllowWrite := flag.Bool("mcp-allow-write", false, "Enable mutating MCP tools (or set STACKKIT_MCP_ALLOW_WRITE=true)")
	originListen := flag.String("origin-listen", "", "Optional loopback socket for owner-bound origin mTLS; disabled by default")
	controlListen := flag.String("federation-control-listen", "", "Optional owner-bound Cloud mTLS receiver socket for Home plan/verify actions")
	edgeListen := flag.String("bridge-edge-listen", "", "Optional Cloud edge listener serving only the Owner-signed bridge publication route table; disabled by default")
	homeEnrollListen := flag.String("home-enroll-listen", "", "Optional Home LAN device enrollment listener (TLS 1.3, step-ca server certificate); enrolls a person's device at once only for a direct peer on the site network; disabled by default")
	accessGateListen := flag.String("access-gate-listen", "", "Optional Access Gate forward-auth listener for the core routers (route table from STACKKIT_ACCESS_GATE_ROUTES); disabled by default")
	hubListen := flag.String("hub-listen", "", "Optional Homelab Hub listener for the core routers: the Hub PWA and the device-facing identity routes; disabled by default")
	joinedStateListen := flag.String("joined-state-listen", "", "Optional joined-state listener of a Modern Home node: only the verification state a joined server reads over the inter-site link, behind its one-use proof; disabled by default")
	joinedStateRelay := flag.String("joined-state-relay", "", "Relay (host:port) of the inter-site link through which a Modern Homelab Cloud member reads Home's verification state, and the only path it uses; disabled by default")
	hubLANCredentialFile := flag.String("hub-lan-credential-file", "", "Per-install Hub LAN credential file (minted by stackkit apply); the core router presents it only on its LAN-gated Hub router, and the Hub's LAN-only routes refuse a request without it; required with --hub-listen")
	identityBaseDir := flag.String("identity-base-dir", "", "Workspace that holds the Authority's verification custody, device registry and applied plan for the enrollment listener, the Access Gate verifier and the Hub (default: --base-dir)")
	identitySignerSocket := flag.String("identity-signer-socket", "", "Unix socket of the host-side identity signer (stackkit device signer), which holds the Owner custody: the enrollment listener's certificate and the Owner recovery routes; without it both fail closed")
	mode := flag.String("mode", "", "Server mode: api (default), cookie-scrubber (isolated zero-custody reverse proxy) or federation-dataplane (the inter-site link's TCP relay; reads only "+federationdataplane.DescriptorPath+", which its systemd service binds) or federation-link-restore (one run at boot as root: brings the inter-site link of the last Apply in --base-dir up); or set STACKKIT_SERVER_MODE")
	scrubberListen := flag.String("scrubber-listen", "", "Listen address for --mode=cookie-scrubber (or set STACKKIT_SCRUBBER_LISTEN; default :8085)")
	scrubberUpstream := flag.String("scrubber-upstream", "", "Upstream HTTP URL for --mode=cookie-scrubber (or set STACKKIT_SCRUBBER_UPSTREAM)")
	scrubberTinyAuthCookies := flag.String("scrubber-tinyauth-cookies", "", "Comma-separated TinyAuth cookie names to scrub in --mode=cookie-scrubber (or set STACKKIT_SCRUBBER_TINYAUTH_COOKIES)")
	flag.Parse()

	setupLogging(*logLevel)

	serverMode := strings.ToLower(strings.TrimSpace(firstNonEmpty(*mode, os.Getenv("STACKKIT_SERVER_MODE"), "api")))
	switch serverMode {
	case "cookie-scrubber":
		// Zero-custody mode: boot ONLY the isolated cookie-scrubber HTTP server.
		// ZERO custody/identity verifier initialization, ZERO signer socket,
		// ZERO MCP token, ZERO workspace or Docker access.
		if *identitySignerSocket != "" || *identityBaseDir != "" || *mcpToken != "" || *mcpAllowWrite ||
			*apiKey != "" || *baseDir != "" || *accessGateListen != "" || *hubListen != "" || *hubLANCredentialFile != "" ||
			*joinedStateListen != "" || *joinedStateRelay != "" || *homeEnrollListen != "" || *originListen != "" || *controlListen != "" || *edgeListen != "" {
			slog.Error("cookie-scrubber mode forbids custody, API, identity, signer, MCP, and workspace flags")
			os.Exit(1)
		}
		listen := firstNonEmpty(*scrubberListen, os.Getenv("STACKKIT_SCRUBBER_LISTEN"), ":8085")
		upstream := firstNonEmpty(*scrubberUpstream, os.Getenv("STACKKIT_SCRUBBER_UPSTREAM"))
		parsedUpstream, err := cookiescrubber.ValidateUpstreamURL(upstream)
		if err != nil {
			slog.Error("cookie-scrubber configuration rejected", "error", err)
			os.Exit(1)
		}
		tinyAuthCookies := cookiescrubber.ParseTinyAuthCookieNames(firstNonEmpty(*scrubberTinyAuthCookies, os.Getenv("STACKKIT_SCRUBBER_TINYAUTH_COOKIES")))
		scrubberServer, err := cookiescrubber.NewServer(listen, cookiescrubber.Config{
			UpstreamURL:         parsedUpstream.String(),
			TinyAuthCookieNames: tinyAuthCookies,
			HealthPath:          cookiescrubber.DefaultHealthPath,
		})
		if err != nil {
			slog.Error("cookie-scrubber configuration rejected", "error", err)
			os.Exit(1)
		}
		slog.Info("starting kombify StackKits zero-custody cookie-scrubber",
			"version", Version,
			"listen", listen,
			"upstream", parsedUpstream.String(),
		)
		runServer(scrubberServer, nil)
		return
	case "federation-dataplane":
		// Only the relay: no API, custody, signer, MCP, workspace or Docker
		// access, and no setting beyond the descriptor the link owner wrote.
		if err := runFederationDataplane(); err != nil {
			slog.Error("inter-site relay stopped", "error", err)
			os.Exit(1)
		}
		return
	case "federation-link-restore":
		if err := runFederationLinkRestore(*baseDir); err != nil {
			slog.Error("the inter-site link did not come up", "error", err)
			os.Exit(1)
		}
		return
	case "api":
	default:
		slog.Error("unsupported server mode; expected api, cookie-scrubber, federation-dataplane or federation-link-restore", "mode", serverMode)
		os.Exit(1)
	}

	cfg, cfgErr := resolveConfig(*port, *baseDir, *apiKey, *corsOrigins, *rateLimit, *logDir, *trustedProxies, *mcpToken, *mcpAllowWrite, *allowUnauthenticated, *allowWildcardCORS)
	if cfgErr != nil {
		slog.Error(cfgErr.Error())
		os.Exit(1)
	}

	slog.Info("starting kombify StackKits API server",
		"version", Version,
		"port", cfg.Port,
		"base_dir", cfg.BaseDir,
	)

	otelShutdown := initServerTelemetry(Version)
	defer otelShutdown()

	identityRoot := cfg.BaseDir
	if strings.TrimSpace(*identityBaseDir) != "" {
		identityRoot = filepath.Clean(*identityBaseDir)
	}
	// The node /mcp verifies the agent envelopes this process's Access Gate
	// admitted, against the Gateway key pinned in the identity workspace.
	cfg.MCPAgentEnvelopes = identityMCPAgentEnvelopes{root: identityRoot}
	srv := api.NewServer(cfg)
	// The verifier refuses proofs and passkey sign-ins dated before its start
	// (replay across restarts), so it starts with the process, not with the
	// first request: otherwise the first enrollment after every restart fails.
	if _, err := identity.HomeVerifierFor(identityRoot); err != nil {
		slog.Error("identity verifier unavailable", "error", err)
		os.Exit(1)
	}
	serverContext, stopServerContext := context.WithCancel(context.Background())
	defer stopServerContext()
	if *joinedStateRelay != "" {
		if err := identity.ValidateHomeJoinedStateRelay(*joinedStateRelay); err != nil {
			slog.Error("joined-state relay configuration rejected", "error", err)
			os.Exit(1)
		}
	}
	// The Owner custody stays on the host: the host-side identity signer keeps
	// the Home trust current and answers what needs the Owner key.
	var signer identity.HomeAuthoritySigner
	if path := strings.TrimSpace(*identitySignerSocket); path != "" {
		signer = identity.NewHomeAuthoritySignerClient(path)
	}

	httpServer := newHTTPServer(cfg, srv.Handler())

	var originServer *http.Server
	if *originListen != "" {
		originServer, cfgErr = localorigin.NewServer(cfg.BaseDir, *originListen)
		if cfgErr != nil {
			slog.Error("origin listener configuration rejected", "error", cfgErr)
			os.Exit(1)
		}
	}
	var controlServer *http.Server
	if *controlListen != "" {
		controlServer, cfgErr = federationcontrol.NewServer(cfg.BaseDir, *controlListen)
		if cfgErr != nil {
			slog.Error("federation control receiver configuration rejected", "error", cfgErr)
			os.Exit(1)
		}
	}
	var edgeServer *http.Server
	if *edgeListen != "" {
		// No human/device verifier exists in this process yet, so every route
		// refuses requests until one is supplied: the edge stays default-closed.
		edgeServer, cfgErr = nativehost.NewBridgePublicationEdgeServer(cfg.BaseDir, *edgeListen, nil)
		if cfgErr != nil {
			slog.Error("bridge publication edge configuration rejected", "error", cfgErr)
			os.Exit(1)
		}
	}
	var enrollServer *http.Server
	if *homeEnrollListen != "" {
		enrollServer, cfgErr = identity.NewHomeEnrollmentServer(identityRoot, *homeEnrollListen, identity.HomeEnrollmentCertificateSource(identityRoot, signer))
		if cfgErr != nil {
			slog.Error("home enrollment listener configuration rejected", "error", cfgErr)
			os.Exit(1)
		}
	}
	appHosts, appOIDCHosts, launchHosts, kombifyLaunchHosts := []string{}, []string{}, []string{}, []string{}
	appAddressHosts, appHostServices := []string{}, []accessgatetable.Route{}
	var additionalLaunchHosts func() ([]string, error)
	var additionalKombifyLaunchHosts func() ([]string, error)
	var serviceRoutes func() (accessgatetable.Table, error)
	var gateRoutes []accessgatetable.Route
	arrivals := accessgatetable.NewArrivals(time.Now())
	if *accessGateListen != "" {
		table, tableErr := loadAccessGateTable()
		if tableErr != nil {
			slog.Error("access gate configuration rejected", "error", tableErr)
			os.Exit(1)
		}
		gateRoutes = table.Routes
		appHosts, appOIDCHosts, launchHosts, kombifyLaunchHosts = accessGateAppHosts(table), accessGateAppOIDCHosts(table), accessGateLaunchHosts(table), accessGateKombifyLaunchHosts(table)
		appAddressHosts, appHostServices = accessGateAppAddressHosts(table), accessGateAppHostServices(table)
		serviceRoutes = func() (accessgatetable.Table, error) {
			return ownapplication.AccessTable(identityRoot, table)
		}
		additionalLaunchHosts = func() ([]string, error) {
			expanded, err := serviceRoutes()
			if err != nil {
				return nil, err
			}
			return accessGateLaunchHosts(expanded), nil
		}
		additionalKombifyLaunchHosts = func() ([]string, error) {
			expanded, err := serviceRoutes()
			if err != nil {
				return nil, err
			}
			return accessGateKombifyLaunchHosts(expanded), nil
		}
		// A join never hands another server a certificate scope over these hosts.
		if err := identity.RecordHomeAuthorityHosts(identityRoot, accessGateHosts(table)); err != nil {
			slog.Warn("the Access Gate hosts were not recorded for joins", "error", err)
		}
		gateServer, gateErr := gateserver.New(identityRoot, *accessGateListen, table, arrivals)
		if gateErr != nil {
			slog.Error("access gate configuration rejected", "error", gateErr)
			os.Exit(1)
		}
		serveAccessGate(gateServer)
	}
	// A server that joined an Authority reads its verification state toward
	// the 60 s revocation target and reports from its gate's table which
	// applications take a personal address; on any other server this idles. A
	// Cloud member reads through its node's relay of the inter-site link.
	go identity.KeepHomeJoinedStateCurrent(serverContext, identityRoot, *joinedStateRelay, gateRoutes)
	if *hubListen != "" {
		hubLANCredential, credentialErr := identity.LoadHomeHubLANCredential(*hubLANCredentialFile)
		if credentialErr != nil {
			slog.Error("hub listener configuration rejected", "error", credentialErr)
			os.Exit(1)
		}
		hubServer, hubErr := identity.NewHomeHubServer(serverContext, identityRoot, *hubListen, identity.HomeHubOptions{
			Signer: signer, AppHosts: appHosts, AppOIDCHosts: appOIDCHosts, AppAddressHosts: appAddressHosts, AppHostServices: appHostServices,
			LaunchHosts: launchHosts, KombifyLaunchHosts: kombifyLaunchHosts,
			AdditionalLaunchHosts: additionalLaunchHosts, AdditionalKombifyLaunchHosts: additionalKombifyLaunchHosts,
			ServiceRoutes: serviceRoutes, Arrivals: arrivals, LANCredential: hubLANCredential,
		})
		if hubErr != nil {
			slog.Error("hub listener configuration rejected", "error", hubErr)
			os.Exit(1)
		}
		servePlainListener("hub", hubServer)
	}
	if *joinedStateListen != "" {
		joinedStateServer, joinedStateErr := identity.NewHomeJoinedStateServer(identityRoot, *joinedStateListen)
		if joinedStateErr != nil {
			slog.Error("joined-state listener configuration rejected", "error", joinedStateErr)
			os.Exit(1)
		}
		servePlainListener("joined-state", joinedStateServer)
	}
	runServer(httpServer, enrollServer, originServer, controlServer, edgeServer)
}

// runFederationDataplane is --mode=federation-dataplane. The mode takes no
// other flag, so a unit cannot widen the relay beyond its descriptor.
func runFederationDataplane() error {
	if err := onlyFlags("mode", "log-level"); err != nil {
		return err
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	return federationdataplane.Run(ctx)
}

// runFederationLinkRestore is --mode=federation-link-restore, the boot unit of
// the link owner. A link that must not come back is no failure: systemd would
// only try again.
func runFederationLinkRestore(workspace string) error {
	if err := onlyFlags("mode", "log-level", "base-dir"); err != nil {
		return err
	}
	if !filepath.IsAbs(workspace) {
		return errors.New("federation-link-restore mode needs the workspace as an absolute --base-dir")
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	link, err := nativehost.NewOSFederationLinkOperations(workspace).RestoreInterSiteLink(ctx)
	if errors.Is(err, nativehost.ErrLinkNotRestored) {
		slog.Warn("the inter-site link stays down", "reason", err)
		return nil
	}
	if err == nil {
		slog.Info("inter-site link up", "link", link)
	}
	return err
}

func onlyFlags(admitted ...string) error {
	var refused error
	flag.Visit(func(set *flag.Flag) {
		if !slices.Contains(admitted, set.Name) {
			refused = fmt.Errorf("this server mode takes no --%s", set.Name)
		}
	})
	return refused
}

func initServerTelemetry(version string) func() {
	runtime, shutdown, err := telemetry.SetupOTel(context.Background(), serverOTelConfig(version))
	if err != nil {
		// Only the exporter failed: local tracing is installed and shutdown must
		// still run, so warn that export is unavailable and keep both.
		slog.Warn("otel export unavailable, local tracing stays on", "error", telemetry.RedactTelemetryValue(err.Error()))
	}
	if runtime.Enabled {
		slog.Info("otel telemetry enabled", "service", runtime.ServiceName, "protocol", runtime.Protocol)
	}
	return func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if err := shutdown(ctx); err != nil {
			slog.Warn("otel telemetry shutdown failed", "error", err)
		}
	}
}

func serverOTelConfig(version string) telemetry.OTelConfig {
	return telemetry.OTelConfig{
		ServiceName:    "stackkit-server",
		ServiceVersion: version,
		Environment:    firstEnv("STACKKIT_ENVIRONMENT", "KOMBIFY_ENVIRONMENT", "GO_ENV", "APP_ENV"),
		StackKit:       firstEnv("STACKKIT_STACKKIT", "STACKKIT_KIT"),
		Provider:       firstEnv("STACKKIT_PROVIDER", "STACKKIT_E2E_CLOUD_NODE_ENGINE"),
		NodeID:         firstEnv("STACKKIT_NODE_ID", "STACKKIT_TARGET_NODE_ID", "STACKKITS_INSTANCE_ID"),
	}
}

func newHTTPServer(cfg api.ServerConfig, handler http.Handler) *http.Server {
	return &http.Server{
		Addr:              fmt.Sprintf(":%d", cfg.Port),
		Handler:           handler,
		ReadHeaderTimeout: 15 * time.Second,
		ReadTimeout:       30 * time.Second,
		WriteTimeout:      apiWriteTimeout,
		IdleTimeout:       120 * time.Second,
	}
}

func setupLogging(logLevel string) {
	var level slog.Level
	switch logLevel {
	case "debug":
		level = slog.LevelDebug
	case "warn":
		level = slog.LevelWarn
	case "error":
		level = slog.LevelError
	default:
		level = slog.LevelInfo
	}
	logger := slog.New(slog.NewJSONHandler(os.Stdout, &slog.HandlerOptions{Level: level}))
	slog.SetDefault(logger)
}

func resolveConfig(port int, baseDir, apiKey, corsOrigins string, rateLimit int, logDir, trustedProxies, mcpToken string, mcpAllowWrite, allowUnauthenticated, allowWildcardCORS bool) (api.ServerConfig, error) {
	dir := resolveBaseDir(baseDir)
	runtimeProfile := resolveRuntimeProfile()
	productionGuards := runtimeProfileRequiresProductionGuards(runtimeProfile)
	key, err := resolveAPIKey(apiKey, allowUnauthenticated, productionGuards)
	if err != nil {
		return api.ServerConfig{}, err
	}
	stepUpOrigin := strings.TrimSpace(os.Getenv("STACKKIT_OWNER_STEP_UP_ORIGIN"))
	if stepUpOrigin != "" {
		stepUpOrigin, err = localowner.NormalizeStepUpOrigin(stepUpOrigin)
		if err != nil {
			return api.ServerConfig{}, fmt.Errorf("STACKKIT_OWNER_STEP_UP_ORIGIN must be an HTTPS origin without credentials, path, query or fragment: %w", err)
		}
		if key == "" {
			return api.ServerConfig{}, fmt.Errorf("STACKKIT_OWNER_STEP_UP_ORIGIN requires an API key for approval creation")
		}
	}
	origins, err := resolveCORSOrigins(corsOrigins, allowWildcardCORS, productionGuards)
	if err != nil {
		return api.ServerConfig{}, err
	}
	rl := resolveRateLimit(rateLimit)
	ld := resolveLogDir(logDir, dir)
	proxies := resolveTrustedProxies(trustedProxies)
	mcpTok, err := resolveMCPToken(mcpToken, key)
	if err != nil {
		return api.ServerConfig{}, err
	}
	mcpWrite := mcpAllowWrite || envBool("STACKKIT_MCP_ALLOW_WRITE")
	if mcpWrite {
		slog.Warn("StackKits MCP write tools are enabled")
	}

	// Per-caller Ed25519 service identity; a malformed key stops startup.
	// Without keys the StackActions answer 503.
	serviceAuthKeys, err := auth.LoadEd25519FromEnv()
	if err != nil {
		return api.ServerConfig{}, err
	}

	return api.ServerConfig{
		OwnerStepUpOrigin:                 stepUpOrigin,
		Port:                              port,
		BaseDir:                           dir,
		Version:                           Version,
		GitCommit:                         GitCommit,
		APIKey:                            key,
		CORSOrigins:                       origins,
		RateLimit:                         rl,
		LogDir:                            ld,
		TrustedProxies:                    proxies,
		ServiceAuthCallerKeys:             serviceAuthKeys,
		StackActionMode:                   resolveStackActionMode(),
		StackActionRestoreVerifierCommand: strings.TrimSpace(os.Getenv("STACKKITS_RESTORE_DRILL_COMMAND")),
		MCPToken:                          mcpTok,
		MCPAllowWrite:                     mcpWrite,
		MCPPinBaseDir:                     envBool("STACKKIT_MCP_PIN_BASE_DIR"),
	}, nil
}

func resolveRuntimeProfile() string {
	for _, key := range []string{"STACKKITS_RUNTIME_PROFILE", "KOMBIFY_ENV", "APP_ENV", "ENVIRONMENT"} {
		value := strings.ToLower(strings.TrimSpace(os.Getenv(key)))
		switch value {
		case "prod", "production", "public", "managed", "enterprise":
			return "production"
		case "dev", "development", "local", "test":
			return "local"
		}
	}
	if envBool("STACKKITS_PRODUCTION") {
		return "production"
	}
	return "local"
}

func runtimeProfileRequiresProductionGuards(profile string) bool {
	return profile == "production"
}

func resolveStackActionMode() string {
	mode := strings.ToLower(strings.TrimSpace(os.Getenv("STACKKITS_STACK_ACTION_MODE")))
	switch mode {
	case "apply":
		slog.Warn("StackKits StackActions will execute OpenTofu apply/state commands")
		return "apply"
	case "", "dry-run":
		return "dry-run"
	default:
		slog.Warn("unknown STACKKITS_STACK_ACTION_MODE; falling back to dry-run", "mode", mode)
		return "dry-run"
	}
}

func resolveLogDir(flagVal, baseDir string) string {
	dir := flagVal
	if dir == "" {
		dir = os.Getenv("STACKKITS_LOG_DIR")
	}
	if dir == "" {
		// Default: .stackkit/logs/ relative to base dir
		dir = filepath.Join(baseDir, ".stackkit", "logs")
	}
	if dir != "" {
		slog.Info("deploy logs directory", "log_dir", dir)
	}
	return dir
}

func resolveBaseDir(flagVal string) string {
	dir := flagVal
	if dir == "" {
		exe, err := os.Executable()
		if err != nil {
			slog.Error("failed to get executable path", "error", err)
			os.Exit(1)
		}
		dir = filepath.Dir(exe)
	}
	if envDir := os.Getenv("STACKKITS_BASE_DIR"); envDir != "" {
		dir = envDir
	}
	return dir
}

func resolveAPIKey(flagVal string, allowUnauthenticated bool, productionGuards bool) (string, error) {
	key := flagVal
	if key == "" {
		key = os.Getenv("STACKKITS_API_KEY")
	}
	// A file keeps the key out of the process environment, which container
	// inspection and the Docker socket proxy would otherwise expose.
	if path := strings.TrimSpace(os.Getenv("STACKKITS_API_KEY_FILE")); key == "" && path != "" {
		raw, err := os.ReadFile(path) // #nosec G703 -- operator-configured credential file: path is the operator-set STACKKITS_API_KEY_FILE environment value of the server process; no request input reaches it
		if err != nil {
			return "", fmt.Errorf("STACKKITS_API_KEY_FILE: %w", err)
		}
		if key = strings.TrimSpace(string(raw)); key == "" {
			return "", fmt.Errorf("STACKKITS_API_KEY_FILE: %s is empty", path)
		}
	}
	bypassRequested := allowUnauthenticated || envBool("STACKKITS_ALLOW_UNAUTHENTICATED")
	if productionGuards && bypassRequested {
		return "", fmt.Errorf("unauthenticated API access is forbidden when STACKKITS_RUNTIME_PROFILE is production/public/managed")
	}
	if key != "" {
		slog.Info("API key authentication enabled")
	} else {
		if bypassRequested {
			slog.Warn("unauthenticated API access enabled for local development")
			return "", nil
		}
		return "", fmt.Errorf("API key is required; set STACKKITS_API_KEY or pass --allow-unauthenticated for local development")
	}
	return key, nil
}

// resolveMCPToken returns the dedicated credential for POST /mcp. The API key
// is never a fallback and may not double as the MCP token; without a token the
// route stays mounted and denies every request.
func resolveMCPToken(flagVal, apiKey string) (string, error) {
	token, err := stackkitmcp.ResolveMCPToken(flagVal)
	if err != nil {
		return "", fmt.Errorf("MCP token configuration rejected: %w", err)
	}
	if token == "" {
		slog.Warn("no MCP token configured; POST /mcp denies every request until STACKKIT_MCP_TOKEN_FILE, STACKKIT_MCP_TOKEN or --mcp-token is set")
		return "", nil
	}
	if apiKey = strings.TrimSpace(apiKey); apiKey != "" && token == apiKey {
		return "", fmt.Errorf("the MCP token must differ from the API key; configure a dedicated MCP token")
	}
	slog.Info("MCP token authentication enabled")
	return token, nil
}

func resolveCORSOrigins(flagVal string, allowWildcard bool, productionGuards bool) ([]string, error) {
	corsStr := flagVal
	if corsStr == "" {
		corsStr = os.Getenv("STACKKITS_CORS_ORIGINS")
	}
	wildcardRequested := allowWildcard || envBool("STACKKITS_ALLOW_WILDCARD_CORS")
	if productionGuards && wildcardRequested {
		return nil, fmt.Errorf("wildcard CORS is forbidden when STACKKITS_RUNTIME_PROFILE is production/public/managed")
	}
	if corsStr == "" {
		if wildcardRequested {
			slog.Warn("wildcard CORS enabled for local development")
			return []string{"*"}, nil
		}
		slog.Info("browser CORS disabled; set STACKKITS_CORS_ORIGINS to allow browser clients")
		return nil, nil
	}
	var origins []string
	for _, o := range strings.Split(corsStr, ",") {
		if trimmed := strings.TrimSpace(o); trimmed != "" {
			if trimmed == "*" && productionGuards {
				return nil, fmt.Errorf("wildcard CORS is forbidden when STACKKITS_RUNTIME_PROFILE is production/public/managed")
			}
			origins = append(origins, trimmed)
		}
	}
	if len(origins) == 0 {
		slog.Info("browser CORS disabled; no valid origins configured")
	} else {
		slog.Info("CORS restricted", "origins", origins)
	}
	return origins, nil
}

func resolveTrustedProxies(flagVal string) []string {
	proxyStr := flagVal
	if proxyStr == "" {
		proxyStr = os.Getenv("STACKKITS_TRUSTED_PROXIES")
	}
	if proxyStr == "" {
		return nil
	}
	var proxies []string
	for _, proxy := range strings.Split(proxyStr, ",") {
		if trimmed := strings.TrimSpace(proxy); trimmed != "" {
			proxies = append(proxies, trimmed)
		}
	}
	if len(proxies) > 0 {
		slog.Info("trusted proxies configured", "proxies", proxies)
	}
	return proxies
}

func envBool(name string) bool {
	switch strings.ToLower(strings.TrimSpace(os.Getenv(name))) {
	case "1", "true", "yes", "on":
		return true
	default:
		return false
	}
}

func firstEnv(keys ...string) string {
	for _, key := range keys {
		if value := strings.TrimSpace(os.Getenv(key)); value != "" {
			return value
		}
	}
	return ""
}

func firstNonEmpty(values ...string) string {
	for _, value := range values {
		if trimmed := strings.TrimSpace(value); trimmed != "" {
			return trimmed
		}
	}
	return ""
}

func resolveRateLimit(flagVal int) int {
	rl := flagVal
	if envRL := os.Getenv("STACKKITS_RATE_LIMIT"); envRL != "" {
		if v, err := strconv.Atoi(envRL); err == nil {
			rl = v
		}
	}
	if rl > 0 {
		slog.Info("rate limiting enabled", "max_per_minute", rl)
	}
	return rl
}

// runServer serves until a signal ends it. enrollServer, when set, listens on
// the home network for TLS and the browsers' plain presence step.
func runServer(httpServer, enrollServer *http.Server, originServers ...*http.Server) {
	done := make(chan os.Signal, 1)
	signal.Notify(done, os.Interrupt, syscall.SIGTERM)
	defer signal.Stop(done)
	for _, origin := range originServers {
		if origin == nil {
			continue
		}
		go func(server *http.Server) {
			if err := server.ListenAndServeTLS("", ""); err != nil && err != http.ErrServerClosed {
				slog.Error("origin listener failed", "error", err)
				done <- syscall.SIGTERM
			}
		}(origin)
	}

	if enrollServer != nil {
		go func() {
			listener, err := identity.ListenHomeEnrollment(enrollServer)
			if err == nil {
				err = enrollServer.Serve(listener)
			}
			if !errors.Is(err, http.ErrServerClosed) {
				slog.Error("home enrollment listener failed", "error", err)
				done <- syscall.SIGTERM
			}
		}()
	}

	go func() {
		if err := httpServer.ListenAndServe(); err != nil && err != http.ErrServerClosed {
			slog.Error("server failed", "error", err)
			os.Exit(1)
		}
	}()

	slog.Info("server listening", "addr", httpServer.Addr)

	<-done
	slog.Info("shutting down...")

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	for _, origin := range append(originServers, enrollServer) {
		if origin != nil {
			_ = origin.Shutdown(ctx)
		}
	}

	if err := httpServer.Shutdown(ctx); err != nil {
		slog.Error("shutdown error", "error", err)
	}

	slog.Info("server stopped")
}
