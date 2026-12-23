package architecturev2renderer

import (
	"maps"
	"reflect"
	"slices"
	"strings"
)

// Private AI agent control plane (docs/use-case-expansion/ai-agents.md):
// Paperclip with its own PostgreSQL in one bundle. Paperclip starts the agents
// of its local adapters (Claude Code, Codex, OpenCode, Hermes CLI, the process
// adapter) as child processes of its own container, so the container is the
// sandbox and the governed runtime makes it a gVisor one: no host Docker
// socket, no owner home, no egress, no StackKits credential, budgets at zero
// and no provider key. It signs its operators in itself (Better Auth,
// authenticated + private) behind the kit's login on a private route only.
const (
	paperclipWorkloadModuleID = "stackkits-paperclip-runtime"
	paperclipPort             = 3100

	// PaperclipAllowedHostnamesEnv receives the route host at apply time:
	// Paperclip's private-mode hostname guard answers 403 to every other
	// host, and Better Auth trusts the browser origin derived from it.
	PaperclipAllowedHostnamesEnv = "PAPERCLIP_ALLOWED_HOSTNAMES"
)

var paperclipSecretSlots = []string{"database-password", "session-secret"}

func paperclipWorkloadRendererSchema() string {
	return `stackkit.workload-bundle/v2|PaperclipWorkloadBundle|application-adapter|route:authority-bound-module-route-v1:private-only|provider-lifecycle:not-owned|components:paperclip,postgres|sandbox-runtime:runsc|docker-socket:none|egress:none|volumes:home,database|route-host:` +
		PaperclipAllowedHostnamesEnv + `|entrypoint:` + paperclipEntrypointJSON + `|release:` + paperclipRelease + `|postgres:` + paperclipPostgresRelease + `|secret-material:references-only|peer:ai/private-ai-internal`
}

// paperclipComponents are the two governed components: the Paperclip image
// under the gVisor runtime with its home volume, and its PostgreSQL. The
// entrypoint wrapper composes DATABASE_URL from the custody password (URL
// encoded by Node) and hands over to the image entrypoint, which chowns the
// home volume and drops to the unprivileged node user.
func paperclipComponents() ([]selectedPaaSRuntimeComponent, error) {
	entrypoint, err := pinnedStringListClone(paperclipEntrypointJSON)
	if err != nil {
		return nil, err
	}
	return []selectedPaaSRuntimeComponent{
		{
			ID: "paperclip", Role: "application", Lifecycle: "daemon",
			SandboxRuntime: SandboxRuntimeRunsc,
			Image:          selectedPaaSRuntimeImage{Ref: paperclipImageRef, Digest: paperclipImageDigest},
			DependsOn:      []string{"paperclip-postgres"}, NetworkRefs: []string{"paperclip-internal"},
			Entrypoint: entrypoint,
			Environment: map[string]string{
				"HOST":                          "0.0.0.0",
				"PORT":                          "3100",
				"SERVE_UI":                      "true",
				"PAPERCLIP_HOME":                "/paperclip",
				"PAPERCLIP_INSTANCE_ID":         "default",
				"PAPERCLIP_DEPLOYMENT_MODE":     "authenticated",
				"PAPERCLIP_DEPLOYMENT_EXPOSURE": "private",
				"PAPERCLIP_SETTING_DEFAULTS":    `{"feedbackDataSharingPreference":"not_allowed"}`,
				"PAPERCLIP_HIDDEN_SETTINGS":     "instance.general.feedbackDataSharingPreference",
			},
			SecretFiles:          slices.Clone(paperclipSecretFiles),
			RouteHostEnvironment: map[string]string{PaperclipAllowedHostnamesEnv: "route-host"},
			Volumes: []selectedPaaSRuntimeVolume{
				{ID: "home", Target: "/paperclip", Class: "persistent", Backup: true},
			},
			Health:       selectedPaaSRuntimeHealth{Kind: "http", Path: "/api/health", Port: paperclipPort},
			Resources:    &selectedPaaSRuntimeLimits{MemoryLimit: "4g", MemoryReservation: "512m", CPUs: 2},
			PeerNetworks: []selectedPaaSPeerNetwork{{WorkloadRef: "ai", NetworkRef: "private-ai-internal"}},
		},
		{
			ID: "paperclip-postgres", Role: "database", Lifecycle: "daemon",
			Image:     selectedPaaSRuntimeImage{Ref: paperclipPostgresImageRef, Digest: paperclipPostgresImageDigest},
			DependsOn: []string{}, NetworkRefs: []string{"paperclip-internal"},
			Environment:       map[string]string{"POSTGRES_DB": "paperclip", "POSTGRES_USER": "paperclip"},
			SecretEnvironment: map[string]string{"POSTGRES_PASSWORD": "database-password"},
			Volumes: []selectedPaaSRuntimeVolume{
				{ID: "database", Target: "/var/lib/postgresql/data", Class: "persistent", Backup: true},
			},
			Health:    selectedPaaSRuntimeHealth{Kind: "command", Command: []string{"pg_isready", "-U", "paperclip", "-d", "paperclip"}},
			Resources: &selectedPaaSRuntimeLimits{MemoryLimit: "1g", MemoryReservation: "256m"},
		},
	}, nil
}

// validatePaperclipRuntimeComponents admits exactly the governed graph:
// nothing else reaches the containers, the entry component never runs
// outside the sandbox runtime, and no component has egress or an accelerator.
func validatePaperclipRuntimeComponents(components []selectedPaaSRuntimeComponent, path string) error {
	expected, err := paperclipComponents()
	if err != nil {
		return wrap(ErrInvalidPlan, path, "decode governed Paperclip entrypoint", err)
	}
	if len(components) != len(expected) {
		return fail(ErrInvalidPlan, path, "Paperclip runtime graph differs from the closed "+paperclipRelease+" contract")
	}
	byComponentID := func(a, b selectedPaaSRuntimeComponent) int { return strings.Compare(a.ID, b.ID) }
	byVolumeID := func(a, b selectedPaaSRuntimeVolume) int { return strings.Compare(a.ID, b.ID) }
	actual := slices.SortedFunc(slices.Values(components), byComponentID)
	expected = slices.SortedFunc(slices.Values(expected), byComponentID)
	for index := range expected {
		want, got := expected[index], actual[index]
		if got.ID != want.ID {
			return fail(ErrInvalidPlan, path, "Paperclip runtime graph differs from the closed "+paperclipRelease+" contract")
		}
		if got.Accelerator != nil || got.Egress {
			return fail(ErrInvalidPlan, path+"."+got.ID, "Paperclip components run without egress and without an accelerator grant")
		}
		if err := validateSandboxRuntime(paperclipWorkloadModuleID, got, path+"."+got.ID); err != nil {
			return err
		}
		if err := validatePeerNetworks(paperclipWorkloadModuleID, got, path+"."+got.ID); err != nil {
			return err
		}
		if !sameEnvironment(got.Environment, want.Environment) || !sameEnvironment(got.SecretEnvironment, want.SecretEnvironment) ||
			!sameEnvironment(got.RouteHostEnvironment, want.RouteHostEnvironment) {
			return fail(ErrInvalidPlan, path+"."+got.ID, "Paperclip environment differs from the closed "+paperclipRelease+" contract")
		}
		got.Environment, got.SecretEnvironment = maps.Clone(want.Environment), maps.Clone(want.SecretEnvironment)
		got.RouteHostEnvironment = maps.Clone(want.RouteHostEnvironment)
		got.Volumes = slices.SortedFunc(slices.Values(got.Volumes), byVolumeID)
		want.Volumes = slices.SortedFunc(slices.Values(want.Volumes), byVolumeID)
		if !reflect.DeepEqual(got, want) {
			return fail(ErrInvalidPlan, path+"."+got.ID, "Paperclip runtime graph differs from the closed "+paperclipRelease+" contract")
		}
	}
	return nil
}

// parsePaperclipRouteHostFields admits the route-host binding for the
// Paperclip entry component alone: no published port, no ACME passthrough, and
// never a public route. Without a route the variable stays unset and
// Paperclip answers only its own loopback health probe.
func parsePaperclipRouteHostFields(component selectedPaaSRuntimeComponent, route *applicationDeliveryRoute, path string) (componentHostBindings, error) {
	if component.ID != "paperclip" || len(component.PublishedPorts) != 0 || component.AcmeTLSALPNPort != 0 ||
		!reflect.DeepEqual(component.RouteHostEnvironment, map[string]string{PaperclipAllowedHostnamesEnv: "route-host"}) {
		return componentHostBindings{}, fail(ErrInvalidPlan, path, "Paperclip admits only its allowed-hostnames route-host binding")
	}
	if route != nil && route.Exposure == "public" {
		return componentHostBindings{}, fail(ErrInvalidPlan, path, "Paperclip runs the owner's agents and is never published")
	}
	return componentHostBindings{RouteHostEnvironment: []string{PaperclipAllowedHostnamesEnv}}, nil
}

func paperclipWorkload() governedWorkload {
	return governedWorkload{
		kind: "PaperclipWorkloadBundle", name: "Paperclip", slug: "paperclip", workloadRef: "ai-control-plane",
		release: paperclipRelease, imageRef: paperclipImageRef, imageDigest: paperclipImageDigest, schema: paperclipWorkloadRendererSchema(),
		endpoint:    governedWorkloadEndpoint{port: paperclipPort, dataClasses: []string{"personal"}, protocols: []string{"https"}},
		secretSlots: paperclipSecretSlots,
		private:     true,
		inputs:      governedRouteInputsWithoutAccelerator("Paperclip has no GPU: inference runs in Ollama or Hermes"),
		components:  validatePaperclipRuntimeComponents,
	}.closed()
}

func init() { registerGovernedApplication(paperclipWorkload) }
