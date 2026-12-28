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

// Agent-first Dev workloads with bespoke multi-component or unrouted ADB logic
// (D-2026-12-16-02). Standard Dev workloads (opencode, forgejo-runner,
// dockur-windows, browserless) render directly from #AppModuleV3.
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

func init() { registerGovernedApplication(woodpeckerWorkload) }

func init() { registerGovernedApplication(redroidWorkload) }
