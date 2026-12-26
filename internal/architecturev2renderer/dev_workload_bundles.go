package architecturev2renderer

import (
	"bytes"
	"encoding/json"
	"maps"
	"net"
	"net/url"
	"strconv"
	"strings"
)

// Agent-first Dev workloads (D-2026-12-16-02):
//   - OpenCode Server (`opencode`): gVisor-sandboxed alternative in `dev-workbench`
//   - Woodpecker CI (`woodpecker`): host-Docker-socket-free CI control plane + gVisor local-backend agent in `dev-ci`
//   - Forgejo Actions Runner (`forgejo-runner`): gVisor-sandboxed host-mode runner (`docker_host: "-"`) in `dev-ci`
//   - Redroid (`redroid`): ephemeral Android 16 KVM+binder container in `dev-test-devices`
//   - dockur/windows (`dockur-windows`): ephemeral KVM Windows test VM in `dev-test-devices`
//   - Browserless (`browserless`): stateless headless Chromium/Playwright grid (no /dev/kvm) in `dev-browser-testing`
const (
	opencodeWorkloadModuleID      = "stackkits-opencode-runtime"
	woodpeckerWorkloadModuleID    = "stackkits-woodpecker-runtime"
	forgejoRunnerWorkloadModuleID = "stackkits-forgejo-runner-runtime"
	redroidWorkloadModuleID       = "stackkits-redroid-runtime"
	dockurWindowsWorkloadModuleID = "stackkits-dockur-windows-runtime"
	browserlessWorkloadModuleID   = "stackkits-browserless-runtime"

	woodpeckerWorkloadRef     = "dev-ci"
	woodpeckerServerPort      = 8000
	woodpeckerAgentHealthPort = 3000

	redroidWorkloadRef = "dev-test-devices"
	redroidADBPort     = 5555
)

func opencodeWorkload() singleContainerWorkload {
	command, err := pinnedStringListClone(opencodeCommandJSON)
	if err != nil {
		panic(err)
	}
	return singleContainerWorkload{
		kind: "OpenCodeWorkloadBundle", name: "OpenCode", moduleID: opencodeWorkloadModuleID, unitID: "opencode",
		workloadRef: "dev-workbench", alternativeRef: "opencode", release: opencodeRelease,
		imageRef: opencodeImageRef, imageDigest: opencodeImageDigest, port: 4096,
		dataBinding:       "dev-workbench",
		schemaBoundary:    "|sandbox:runsc|docker-socket:none|init:true|peer:none",
		requiredPrivilege: "admin", ingressAuth: "forward-auth",
		component: selectedPaaSRuntimeComponent{
			ID: "opencode", Role: "application", Lifecycle: "daemon", Egress: true, Init: true,
			SandboxRuntime: SandboxRuntimeRunsc,
			Image:          selectedPaaSRuntimeImage{Ref: opencodeImageRef, Digest: opencodeImageDigest},
			DependsOn:      []string{}, NetworkRefs: []string{"opencode-internal"},
			Command: command,
			Environment: map[string]string{
				"XDG_DATA_HOME":   "/var/lib/opencode/data",
				"XDG_CONFIG_HOME": "/var/lib/opencode/config",
				"XDG_STATE_HOME":  "/var/lib/opencode/state",
				"XDG_CACHE_HOME":  "/var/cache/opencode",
			},
			Volumes: []selectedPaaSRuntimeVolume{
				{ID: "state", Target: "/var/lib/opencode", Class: "persistent", Backup: true},
				{ID: "workspace", Target: "/workspace", Class: "persistent", Backup: true},
				{ID: "cache", Target: "/var/cache/opencode", Class: "cache", Backup: false},
			},
			Health:    selectedPaaSRuntimeHealth{Kind: "http", Path: "/global/health", Port: 4096},
			Resources: &selectedPaaSRuntimeLimits{MemoryLimit: "4g", MemoryReservation: "512m", CPUs: 2},
		},
	}
}

func forgejoRunnerWorkload() singleContainerWorkload {
	command, err := pinnedStringListClone(forgejoRunnerCommandJSON)
	if err != nil {
		panic(err)
	}
	return singleContainerWorkload{
		kind: "ForgejoRunnerWorkloadBundle", name: "Forgejo Runner", moduleID: forgejoRunnerWorkloadModuleID, unitID: "forgejo-runner",
		workloadRef: "dev-ci", alternativeRef: "forgejo-runner", release: forgejoRunnerRelease,
		imageRef: forgejoRunnerImageRef, imageDigest: forgejoRunnerImageDigest, port: 8088,
		secretRefs: []string{"registration-token"}, dataBinding: "dev-ci",
		schemaBoundary:    "|sandbox:runsc|docker-socket:none|executor:host-in-gvisor|peer:dev/forgejo-internal|bootstrap:register-if-absent|volume-init:chown-1000",
		requiredPrivilege: "admin", ingressAuth: "forward-auth",
		component: selectedPaaSRuntimeComponent{
			ID: "forgejo-runner", Role: "application", Lifecycle: "daemon", Egress: true,
			SandboxRuntime: SandboxRuntimeRunsc,
			Image:          selectedPaaSRuntimeImage{Ref: forgejoRunnerImageRef, Digest: forgejoRunnerImageDigest},
			DependsOn:      []string{}, NetworkRefs: []string{"forgejo-runner-internal"},
			PeerNetworks:      []selectedPaaSPeerNetwork{{WorkloadRef: "dev", NetworkRef: "forgejo-internal"}},
			Command:           command,
			SecretEnvironment: map[string]string{"FORGEJO_RUNNER_REGISTRATION_TOKEN": "registration-token"},
			Volumes: []selectedPaaSRuntimeVolume{
				{ID: "data", Target: "/data", Class: "persistent", Backup: true},
				{ID: "cache", Target: "/data/cache", Class: "cache", Backup: false},
			},
			Health:    selectedPaaSRuntimeHealth{Kind: "http", Path: "/", Port: 8088},
			Resources: &selectedPaaSRuntimeLimits{MemoryLimit: "4g", MemoryReservation: "512m", CPUs: 2},
		},
	}
}

func dockurWindowsWorkload() singleContainerWorkload {
	return singleContainerWorkload{
		kind: "DockurWindowsWorkloadBundle", name: "dockur/windows", moduleID: dockurWindowsWorkloadModuleID, unitID: "dockur-windows",
		workloadRef: "dev-test-devices", alternativeRef: "dockur-windows", release: dockurWindowsRelease,
		imageRef: dockurWindowsImageRef, imageDigest: dockurWindowsImageDigest, port: 8006,
		schemaBoundary:    "|host-kernel:kvm,tun|storage:ephemeral-no-backup|peer:none",
		requiredPrivilege: "admin", ingressAuth: "forward-auth",
		component: selectedPaaSRuntimeComponent{
			ID: "dockur-windows", Role: "application", Lifecycle: "daemon", Egress: true,
			HostKernelCapabilities: []string{HostKernelCapabilityKVM, HostKernelCapabilityTun},
			Image:                  selectedPaaSRuntimeImage{Ref: dockurWindowsImageRef, Digest: dockurWindowsImageDigest},
			DependsOn:              []string{}, NetworkRefs: []string{"dockur-windows-internal"},
			Environment: map[string]string{
				"VERSION":   "11",
				"RAM_SIZE":  "4G",
				"CPU_CORES": "2",
				"DISK_SIZE": "32G",
			},
			Volumes:   []selectedPaaSRuntimeVolume{{ID: "storage", Target: "/storage", Class: "cache", Backup: false}},
			Health:    selectedPaaSRuntimeHealth{Kind: "http", Path: "/", Port: 8006},
			Resources: &selectedPaaSRuntimeLimits{MemoryLimit: "6g", MemoryReservation: "4g", CPUs: 2},
		},
	}
}

func browserlessWorkload() singleContainerWorkload {
	return singleContainerWorkload{
		kind: "BrowserlessWorkloadBundle", name: "Browserless", moduleID: browserlessWorkloadModuleID, unitID: "browserless",
		workloadRef: "dev-browser-testing", alternativeRef: "browserless", release: browserlessRelease,
		imageRef: browserlessImageRef, imageDigest: browserlessImageDigest, port: 3000,
		secretRefs:     []string{"token"},
		schemaBoundary: "|kvm:not-required|storage:ephemeral-no-backup|ingress:native|health:devtools-well-known-200|peer:none",
		ingressAuth:    "native",
		component: selectedPaaSRuntimeComponent{
			ID: "browserless", Role: "application", Lifecycle: "daemon", Egress: true,
			Image:     selectedPaaSRuntimeImage{Ref: browserlessImageRef, Digest: browserlessImageDigest},
			DependsOn: []string{}, NetworkRefs: []string{"browserless-internal"},
			Environment: map[string]string{
				"HOST":       "0.0.0.0",
				"PORT":       "3000",
				"CONCURRENT": "4",
				"TIMEOUT":    "60000",
			},
			SecretEnvironment: map[string]string{"TOKEN": "token"},
			Health:            selectedPaaSRuntimeHealth{Kind: "http", Path: "/.well-known/appspecific/com.chrome.devtools.json", Port: 3000},
			Resources:         &selectedPaaSRuntimeLimits{MemoryLimit: "2g", MemoryReservation: "1g", CPUs: 2},
		},
	}
}

func ParseOpenCodeWorkloadBundle(data []byte) (SingleContainerWorkloadBundleDescriptor, error) {
	return opencodeWorkload().parse(data)
}

func ParseForgejoRunnerWorkloadBundle(data []byte) (SingleContainerWorkloadBundleDescriptor, error) {
	return forgejoRunnerWorkload().parse(data)
}

func ParseDockurWindowsWorkloadBundle(data []byte) (SingleContainerWorkloadBundleDescriptor, error) {
	return dockurWindowsWorkload().parse(data)
}

func ParseBrowserlessWorkloadBundle(data []byte) (SingleContainerWorkloadBundleDescriptor, error) {
	return browserlessWorkload().parse(data)
}

// --- Woodpecker CI (2-component bundle: server + gVisor local-backend agent) ---

var woodpeckerSecretSlots = []string{"agent-secret", "forge-client", "forge-secret"}

func woodpeckerWorkloadRendererSchema() string {
	return `stackkit.workload-bundle/v2|WoodpeckerWorkloadBundle|application-adapter|route:authority-bound-module-route-v1|provider-lifecycle:not-owned|components:woodpecker-server,woodpecker-agent|agent-sandbox:runsc|agent-git:alpine-apk|backend:local|docker-socket:none|forge:gitea-or-forgejo-https-oauth|host:delivery-route|data:dev-ci|release:` +
		woodpeckerRelease + `|secret-material:references-only`
}

func WoodpeckerWorkloadBundleRendererContract() RendererContract {
	return woodpeckerWorkload().contract()
}

func ParseWoodpeckerWorkloadBundle(data []byte) (SingleContainerWorkloadBundleDescriptor, error) {
	return woodpeckerWorkload().parse(data)
}

func woodpeckerWorkload() governedWorkload {
	w := governedWorkload{
		kind: "WoodpeckerWorkloadBundle", name: "Woodpecker CI", slug: "woodpecker", workloadRef: woodpeckerWorkloadRef,
		entry: "woodpecker-server", release: woodpeckerRelease, imageRef: woodpeckerImageRef, imageDigest: woodpeckerImageDigest,
		schema: woodpeckerWorkloadRendererSchema(),
		endpoint: governedWorkloadEndpoint{
			port: woodpeckerServerPort, ingressAuth: "forward-auth",
			dataClasses: []string{"personal"}, protocols: []string{"https"},
			exposures: []string{"local", "remote-private"},
		},
		secretSlots:   woodpeckerSecretSlots,
		routeRequired: true,
		routeRule: func(route *applicationDeliveryRoute, path string) error {
			if route.Exposure == "public" || route.IngressAuth != "forward-auth" {
				return fail(ErrInvalidPlan, path, "Woodpecker CI stays private behind forward-auth")
			}
			return nil
		},
		originEnv: "WOODPECKER_HOST", originBare: true,
		inputs: governedSettingInputs("forge-type", "forge-url"),
		components: func(components []selectedPaaSRuntimeComponent, path string) error {
			return governedComponentGraph{
				moduleID: woodpeckerWorkloadModuleID, name: "Woodpecker", release: woodpeckerRelease,
				components: woodpeckerExpectedComponents(),
			}.validate(components, path)
		},
	}.closed()
	w.materialize = func(_ RenderUnit, inputs governedWorkloadInputs, bundle *selectedPaaSWorkloadBundle, path string) error {
		forgeType, forgeURL, err := resolveWoodpeckerForgeSettings(inputs.settings, inputs.route, path+".inputs")
		if err != nil {
			return err
		}
		entry := w.entryIn(bundle.Components)
		env := maps.Clone(entry.Environment)
		secretEnv := maps.Clone(entry.SecretEnvironment)
		switch forgeType {
		case "gitea":
			env["WOODPECKER_GITEA"] = "true"
			env["WOODPECKER_GITEA_URL"] = forgeURL
			secretEnv["WOODPECKER_GITEA_CLIENT"] = "forge-client"
			secretEnv["WOODPECKER_GITEA_SECRET"] = "forge-secret"
		case "forgejo":
			env["WOODPECKER_FORGEJO"] = "true"
			env["WOODPECKER_FORGEJO_URL"] = forgeURL
			secretEnv["WOODPECKER_FORGEJO_CLIENT"] = "forge-client"
			secretEnv["WOODPECKER_FORGEJO_SECRET"] = "forge-secret"
		}
		entry.Environment, entry.SecretEnvironment = env, secretEnv
		return nil
	}
	w.rendered = func(_ *selectedPaaSWorkloadBundle, components []selectedPaaSRuntimeComponent, path string) error {
		entry := w.entryIn(components)
		if entry == nil {
			return fail(ErrInvalidPlan, path+".components", "Woodpecker runtime graph is missing component %q", "woodpecker-server")
		}
		hasGitea := entry.Environment["WOODPECKER_GITEA"] == "true"
		hasForgejo := entry.Environment["WOODPECKER_FORGEJO"] == "true"
		if hasGitea == hasForgejo {
			return fail(ErrInvalidPlan, path+".components.woodpecker-server", "Woodpecker must bind exactly one of Gitea or Forgejo")
		}
		if hasGitea {
			if _, err := validateWoodpeckerForgeURL(entry.Environment["WOODPECKER_GITEA_URL"], path+".components.woodpecker-server.WOODPECKER_GITEA_URL"); err != nil {
				return err
			}
			if entry.SecretEnvironment["WOODPECKER_GITEA_CLIENT"] != "forge-client" || entry.SecretEnvironment["WOODPECKER_GITEA_SECRET"] != "forge-secret" {
				return fail(ErrInvalidPlan, path+".components.woodpecker-server", "Woodpecker Gitea OAuth secret bindings differ from the closed contract")
			}
			delete(entry.Environment, "WOODPECKER_GITEA")
			delete(entry.Environment, "WOODPECKER_GITEA_URL")
			delete(entry.SecretEnvironment, "WOODPECKER_GITEA_CLIENT")
			delete(entry.SecretEnvironment, "WOODPECKER_GITEA_SECRET")
		} else {
			if _, err := validateWoodpeckerForgeURL(entry.Environment["WOODPECKER_FORGEJO_URL"], path+".components.woodpecker-server.WOODPECKER_FORGEJO_URL"); err != nil {
				return err
			}
			if entry.SecretEnvironment["WOODPECKER_FORGEJO_CLIENT"] != "forge-client" || entry.SecretEnvironment["WOODPECKER_FORGEJO_SECRET"] != "forge-secret" {
				return fail(ErrInvalidPlan, path+".components.woodpecker-server", "Woodpecker Forgejo OAuth secret bindings differ from the closed contract")
			}
			delete(entry.Environment, "WOODPECKER_FORGEJO")
			delete(entry.Environment, "WOODPECKER_FORGEJO_URL")
			delete(entry.SecretEnvironment, "WOODPECKER_FORGEJO_CLIENT")
			delete(entry.SecretEnvironment, "WOODPECKER_FORGEJO_SECRET")
		}
		return nil
	}
	return w
}

func resolveWoodpeckerForgeSettings(settings map[string]json.RawMessage, route *applicationDeliveryRoute, path string) (string, string, error) {
	forgeType := "gitea"
	if raw, ok := settings["forge-type"]; ok && !bytes.Equal(bytes.TrimSpace(raw), []byte("null")) {
		var value string
		if err := decodeStrict(raw, &value); err != nil {
			return "", "", wrap(ErrInvalidPlan, path+".forge-type", "decode Woodpecker forge-type", err)
		}
		value = strings.ToLower(strings.TrimSpace(value))
		if value != "gitea" && value != "forgejo" {
			return "", "", fail(ErrInvalidPlan, path+".forge-type", "Woodpecker forge-type must be \"gitea\" or \"forgejo\"")
		}
		forgeType = value
	}
	if raw, ok := settings["forge-url"]; ok && !bytes.Equal(bytes.TrimSpace(raw), []byte("null")) {
		var value string
		if err := decodeStrict(raw, &value); err != nil {
			return "", "", wrap(ErrInvalidPlan, path+".forge-url", "decode Woodpecker forge-url", err)
		}
		validated, err := validateWoodpeckerForgeURL(value, path+".forge-url")
		if err != nil {
			return "", "", err
		}
		return forgeType, validated, nil
	}
	derived, err := deriveSiblingDevForgeURL(route, path+".forge-url")
	if err != nil {
		return "", "", err
	}
	return forgeType, derived, nil
}

func validateWoodpeckerForgeURL(raw, path string) (string, error) {
	trimmed := strings.TrimSpace(raw)
	parsed, err := url.Parse(trimmed)
	if err != nil || parsed.Scheme != "https" || parsed.Hostname() == "" || parsed.User != nil ||
		parsed.RawQuery != "" || parsed.Fragment != "" ||
		(parsed.Path != "" && parsed.Path != "/") || (parsed.RawPath != "" && parsed.RawPath != "/") {
		return "", fail(ErrInvalidPlan, path, "Woodpecker forge URL must be an HTTPS origin (no path, credentials, query, or fragment)")
	}
	return (&url.URL{Scheme: "https", Host: parsed.Host}).String(), nil
}

func deriveSiblingDevForgeURL(route *applicationDeliveryRoute, path string) (string, error) {
	if route == nil || route.Host == "" {
		return "", fail(ErrInvalidPlan, path, "Woodpecker forge-url is required when no dotted delivery host exists")
	}
	dot := strings.IndexByte(route.Host, '.')
	if dot <= 0 || dot >= len(route.Host)-1 {
		return "", fail(ErrInvalidPlan, path, "Woodpecker forge-url is required when delivery route host %q has no parent domain", route.Host)
	}
	host := "dev" + route.Host[dot:]
	if route.Port != 0 && route.Port != 443 {
		host = net.JoinHostPort(host, strconv.Itoa(route.Port))
	}
	return (&url.URL{Scheme: "https", Host: host}).String(), nil
}

func woodpeckerExpectedComponents() []selectedPaaSRuntimeComponent {
	return []selectedPaaSRuntimeComponent{
		{
			ID: "woodpecker-server", Role: "application", Lifecycle: "daemon", Egress: true,
			Image:     selectedPaaSRuntimeImage{Ref: woodpeckerImageRef, Digest: woodpeckerImageDigest},
			DependsOn: []string{}, NetworkRefs: []string{"woodpecker-internal"},
			Environment: map[string]string{
				"WOODPECKER_OPEN":          "false",
				"WOODPECKER_ADMIN":         "owner",
				"WOODPECKER_DB_DRIVER":     "sqlite3",
				"WOODPECKER_DB_DATASOURCE": "/var/lib/woodpecker/woodpecker.sqlite",
			},
			SecretEnvironment: map[string]string{
				"WOODPECKER_AGENT_SECRET": "agent-secret",
			},
			Volumes:   []selectedPaaSRuntimeVolume{{ID: "data", Target: "/var/lib/woodpecker", Class: "persistent", Backup: true}},
			Health:    selectedPaaSRuntimeHealth{Kind: "http", Path: "/healthz", Port: woodpeckerServerPort},
			Resources: &selectedPaaSRuntimeLimits{MemoryLimit: "512m", MemoryReservation: "128m"},
		},
		{
			ID: "woodpecker-agent", Role: "application", Lifecycle: "daemon", Egress: true,
			SandboxRuntime: SandboxRuntimeRunsc,
			Image:          selectedPaaSRuntimeImage{Ref: woodpeckerAgentImageRef, Digest: woodpeckerAgentImageDigest},
			DependsOn:      []string{"woodpecker-server"}, NetworkRefs: []string{"woodpecker-internal"},
			Entrypoint: []string{"/bin/sh", "-ec", "command -v git >/dev/null 2>&1 || apk add --no-cache git >/dev/null; exec /bin/woodpecker-agent"},
			Environment: map[string]string{
				"WOODPECKER_SERVER":        "woodpecker-server:9000",
				"WOODPECKER_BACKEND":       "local",
				"WOODPECKER_HEALTHCHECK":   "true",
				"WOODPECKER_MAX_WORKFLOWS": "2",
			},
			SecretEnvironment: map[string]string{"WOODPECKER_AGENT_SECRET": "agent-secret"},
			Volumes:           []selectedPaaSRuntimeVolume{{ID: "workspace", Target: "/tmp/woodpecker", Class: "cache", Backup: false}},
			Health:            selectedPaaSRuntimeHealth{Kind: "http", Path: "/healthz", Port: woodpeckerAgentHealthPort},
			Resources:         &selectedPaaSRuntimeLimits{MemoryLimit: "4g", MemoryReservation: "512m", CPUs: 2},
		},
	}
}

// --- Redroid (ephemeral Linux KVM + Android binder container, ADB TCP 5555) ---

func redroidWorkloadRendererSchema() string {
	return `stackkit.workload-bundle/v2|RedroidWorkloadBundle|application-adapter|route:authority-bound-module-route-v1|provider-lifecycle:not-owned|components:redroid|host-kernel:kvm,android-binder|android-init:privileged|health:boot-completed-and-adb-tcp-5555|storage:ephemeral-no-backup|release:` +
		redroidRelease + `|secret-material:not-included`
}

func RedroidWorkloadBundleRendererContract() RendererContract {
	return redroidWorkload().contract()
}

func ParseRedroidWorkloadBundle(data []byte) (SingleContainerWorkloadBundleDescriptor, error) {
	return redroidWorkload().parse(data)
}

func redroidWorkload() governedWorkload {
	return governedWorkload{
		kind: "RedroidWorkloadBundle", name: "Redroid", slug: "redroid", workloadRef: redroidWorkloadRef,
		release: redroidRelease, imageRef: redroidImageRef, imageDigest: redroidImageDigest,
		schema: redroidWorkloadRendererSchema(), healthKind: "tcp",
		endpoint: governedWorkloadEndpoint{
			port: redroidADBPort, upstreamProtocol: "tcp", privilege: "admin", healthRef: "redroid-adb",
			ingressAuth: "forward-auth", unbound: true,
			protocols: []string{"tcp"}, exposures: []string{"local", "remote-private"},
		},
		routeRule: func(_ *applicationDeliveryRoute, path string) error {
			return fail(ErrInvalidPlan, path, "Redroid is accessed privately over ADB and is never HTTP-routed")
		},
		components: func(components []selectedPaaSRuntimeComponent, path string) error {
			return governedComponentGraph{
				moduleID: redroidWorkloadModuleID, name: "Redroid", release: redroidRelease,
				components: []selectedPaaSRuntimeComponent{redroidExpectedComponent()},
			}.validate(components, path)
		},
	}.closed()
}

func redroidExpectedComponent() selectedPaaSRuntimeComponent {
	command, err := pinnedStringListClone(redroidCommandJSON)
	if err != nil {
		panic(err)
	}
	return selectedPaaSRuntimeComponent{
		ID: "redroid", Role: "application", Lifecycle: "daemon", Egress: true,
		HostKernelCapabilities: []string{HostKernelCapabilityKVM, HostKernelCapabilityAndroidBinder},
		Image:                  selectedPaaSRuntimeImage{Ref: redroidImageRef, Digest: redroidImageDigest},
		DependsOn:              []string{}, NetworkRefs: []string{"redroid-internal"},
		Command:   command,
		Volumes:   []selectedPaaSRuntimeVolume{{ID: "data", Target: "/data", Class: "cache", Backup: false}},
		Health:    selectedPaaSRuntimeHealth{Kind: "command", Command: []string{"/system/bin/sh", "-ec", `[ "$(/system/bin/getprop sys.boot_completed)" = "1" ]`}},
		Resources: &selectedPaaSRuntimeLimits{MemoryLimit: "4g", MemoryReservation: "2g", CPUs: 2},
	}
}

func init() { registerSingleContainerApplication("OpenCode", opencodeWorkload) }

func init() { registerGovernedApplication(woodpeckerWorkload) }

func init() {
	registerApplication(func() Application {
		application := singleContainerApplication("Forgejo Runner", forgejoRunnerWorkload())
		application.ExpectedStatuses = []int{200, 404}
		return application
	})
}

func init() { registerGovernedApplication(redroidWorkload) }

func init() { registerSingleContainerApplication("dockur/windows", dockurWindowsWorkload) }

func init() { registerSingleContainerApplication("Browserless", browserlessWorkload) }
