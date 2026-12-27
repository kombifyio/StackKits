package coolify

import (
	"bytes"
	"errors"
	"fmt"
	"net/netip"
	"net/url"
	"strings"

	"gopkg.in/yaml.v3"
)

// ProxyOverlayConfig configures the hardened Option-A HTTP-only internal proxy
// overlay and optional zero-custody cookie-scrubber sidecar.
type ProxyOverlayConfig struct {
	TrustBoundary       TrustBoundaryConfig
	ProxyImage          string
	ScrubberListen      string
	TinyAuthCookieNames []string
	StagedBinaryPath    string

	// BaseComposeYAML, when provided, is merged with the generated overlay and
	// validated via ValidateEffectiveProxyDeployment so inherited base hazards
	// (host ports 80/443, network_mode: host, ACME flags, unverified env_file
	// or mounted Traefik configs) fail closed before deployment.
	BaseComposeYAML []byte
}

// CookieScrubberSidecarConfig configures the isolated zero-custody
// cookie-scrubber container definition.
type CookieScrubberSidecarConfig struct {
	Image               string
	StagedBinaryPath    string
	ListenAddr          string
	UpstreamURL         string
	TinyAuthCookieNames []string
}

// RenderCookieScrubberSidecar returns the hardened zero-custody Compose
// service definition for stackkit-server --mode=cookie-scrubber:
//   - pinned alpine base image
//   - non-root, read-only rootfs, cap_drop ALL, no-new-privileges
//   - zero custody mounts, zero signer socket, zero Docker socket, zero MCP token
//   - joined strictly to [basement-core, coolify-edge]
func RenderCookieScrubberSidecar(cfg CookieScrubberSidecarConfig) (map[string]any, error) {
	image := strings.TrimSpace(cfg.Image)
	if image == "" {
		image = CookieScrubberBaseImageRef + "@" + CookieScrubberBaseImageDigest
	}
	binaryPath := strings.TrimSpace(cfg.StagedBinaryPath)
	if binaryPath == "" {
		binaryPath = "./stackkit-server"
	}
	listen := strings.TrimSpace(cfg.ListenAddr)
	if listen == "" {
		listen = CookieScrubberDefaultListen
	}
	upstream := strings.TrimSpace(cfg.UpstreamURL)
	if upstream == "" {
		upstream = CookieScrubberDefaultUpstream
	}
	// Validate scrubber config fail-closed without importing server-side internal/auth packages.
	if err := validateCookieScrubberUpstreamURL(upstream); err != nil {
		return nil, err
	}

	tinyAuthNames := dedupeCookieScrubberNames(append([]string{"tinyauth", "tinyauth_session"}, cfg.TinyAuthCookieNames...))

	command := []string{
		"/usr/local/bin/stackkit-server",
		"--mode=cookie-scrubber",
		"--scrubber-listen=" + listen,
		"--scrubber-upstream=" + upstream,
		"--scrubber-tinyauth-cookies=" + strings.Join(tinyAuthNames, ","),
	}

	service := map[string]any{
		"image":        image,
		"restart":      "unless-stopped",
		"user":         "65534:65534",
		"read_only":    true,
		"cap_drop":     []string{"ALL"},
		"security_opt": []string{"no-new-privileges:true"},
		"mem_limit":    "64m",
		"command":      command,
		"volumes": []map[string]any{
			{
				"type":      "bind",
				"source":    binaryPath,
				"target":    "/usr/local/bin/stackkit-server",
				"read_only": true,
			},
		},
		"networks": []string{NetworkBasementCore, NetworkCoolifyEdge},
	}
	return service, nil
}

// RenderHardenedProxyOverlay generates the Option-A HTTP-only Coolify internal
// proxy overlay together with the zero-custody cookie-scrubber sidecar, and
// verifies the effective deployment (merged with BaseComposeYAML when supplied)
// against ValidateEffectiveProxyDeployment before returning.
func RenderHardenedProxyOverlay(cfg ProxyOverlayConfig) ([]byte, error) {
	posture, err := EvaluateTrustBoundary(cfg.TrustBoundary)
	if err != nil {
		return nil, err
	}
	proxyImage := strings.TrimSpace(cfg.ProxyImage)
	if proxyImage == "" {
		proxyImage = CoolifyProxyImageRef
	}

	proxyService := map[string]any{
		"image":        proxyImage,
		"restart":      "unless-stopped",
		"cap_drop":     []string{"ALL"},
		"security_opt": []string{"no-new-privileges:true"},
		"command": []string{
			"--providers.docker=true",
			"--providers.docker.exposedbydefault=false",
			"--entrypoints.http.address=:80",
			"--api.dashboard=false",
		},
		"networks": []string{NetworkCoolifyEdge},
	}

	upstreamURL := CookieScrubberDefaultUpstream
	if posture.Mode == TrustModeIsolatedExtensionVM {
		addrPort, parseErr := netip.ParseAddrPort(posture.PrivateListenerAddr)
		if parseErr != nil {
			return nil, parseErr
		}
		proxyService["ports"] = []string{fmt.Sprintf("%s:80", addrPort.String())}
		upstreamURL = fmt.Sprintf("http://%s", addrPort.String())
	}

	scrubberService, err := RenderCookieScrubberSidecar(CookieScrubberSidecarConfig{
		StagedBinaryPath:    cfg.StagedBinaryPath,
		ListenAddr:          cfg.ScrubberListen,
		UpstreamURL:         upstreamURL,
		TinyAuthCookieNames: cfg.TinyAuthCookieNames,
	})
	if err != nil {
		return nil, err
	}

	doc := map[string]any{
		"services": map[string]any{
			"coolify-proxy":           proxyService,
			CookieScrubberServiceName: scrubberService,
		},
		"networks": map[string]any{
			NetworkBasementCore: map[string]any{"external": true},
			NetworkCoolifyEdge:  map[string]any{"internal": posture.Mode == TrustModeSingleNodeTrustedOwner},
		},
	}
	raw, err := yaml.Marshal(doc)
	if err != nil {
		return nil, err
	}
	if len(bytes.TrimSpace(cfg.BaseComposeYAML)) > 0 {
		if err := ValidateEffectiveProxyDeployment(cfg.BaseComposeYAML, raw); err != nil {
			return nil, fmt.Errorf("coolify effective proxy deployment failed validation: %w", err)
		}
	} else {
		if err := ValidateEffectiveProxyDeployment(raw); err != nil {
			return nil, fmt.Errorf("coolify proxy overlay failed self-validation: %w", err)
		}
	}
	return raw, nil
}

func validateCookieScrubberUpstreamURL(raw string) error {
	upstreamRaw := strings.TrimSpace(raw)
	if upstreamRaw == "" {
		return errors.New("cookiescrubber: upstream URL is required")
	}
	upstream, err := url.Parse(upstreamRaw)
	if err != nil {
		return errors.New("cookiescrubber: invalid upstream URL")
	}
	if (upstream.Scheme != "http" && upstream.Scheme != "https") || upstream.Host == "" {
		return errors.New("cookiescrubber: upstream URL must use http or https with a host")
	}
	if upstream.User != nil || upstream.RawQuery != "" || upstream.ForceQuery || upstream.Fragment != "" {
		return errors.New("cookiescrubber: upstream URL must not carry credentials, query string, or fragment")
	}
	return nil
}

func dedupeCookieScrubberNames(inputs []string) []string {
	seen := make(map[string]struct{}, len(inputs))
	out := make([]string, 0, len(inputs))
	for _, entry := range inputs {
		for _, part := range strings.Split(entry, ",") {
			name := strings.TrimSpace(part)
			if name == "" {
				continue
			}
			key := strings.ToLower(name)
			if _, dup := seen[key]; dup {
				continue
			}
			seen[key] = struct{}{}
			out = append(out, name)
		}
	}
	return out
}
