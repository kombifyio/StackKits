package architecturev2renderer

import (
	"reflect"
	"slices"
	"strings"
)

// Private AI agent harness (docs/use-case-expansion/ai-agents.md): OpenHands
// Agent Canvas. The agent's shell, editor and automations run inside this one
// container (agent-server conversation runtime "local"), so the container is
// the sandbox and the governed runtime makes it a gVisor one: no host Docker
// socket, no owner home, its own settings and workspace volumes, the node's
// Ollama as model endpoint, and a private route behind the kit's login only.
const (
	openHandsWorkloadModuleID = "stackkits-openhands-runtime"
	openHandsPort             = 8000

	// OpenHandsSettingsSeedEnv carries the governed settings seed the
	// container's entrypoint writes to the agent server's settings file on the
	// first start only: the node's Ollama endpoint as the agent's model. An
	// environment value, not a mounted file: governed files are root-owned
	// 0600 and the image runs as uid 10001, which could not read them
	// (measured 2026-09-28; the seed was never applied).
	OpenHandsSettingsSeedEnv = "STACKKIT_OPENHANDS_SETTINGS_SEED"
	// OpenHandsDefaultModel is the LiteLLM model reference of the seed: the
	// plan's general-assistant preset served by the node's Ollama through the
	// tool-calling ollama_chat provider. The owner pulls it in Open WebUI.
	OpenHandsDefaultModel = "ollama_chat/qwen3.5:9b"
	openHandsOllamaURL    = "http://ollama:11434"
)

// openHandsSettingsSeed is agent-server PersistedSettings v3 with agent
// settings v6: only the LLM model and endpoint; no secret. The catalog
// declares the same value as the component's seed variable.
const openHandsSettingsSeed = `{"schema_version":3,"agent_settings":{"schema_version":6,"agent_kind":"openhands","llm":{"model":"` +
	OpenHandsDefaultModel + `","base_url":"` + openHandsOllamaURL + `"}}}`

func openHandsWorkloadRendererSchema() string {
	return `stackkit.workload-bundle/v2|OpenHandsWorkloadBundle|application-adapter|route:authority-bound-module-route-v1|provider-lifecycle:not-owned|components:openhands|sandbox-runtime:runsc|docker-socket:none|egress:agent|volumes:settings,workspace|settings-seed:env:` +
		OpenHandsSettingsSeedEnv + `|entrypoint:` + openhandsEntrypointJSON + `|release:` + openhandsRelease + `|secret-material:not-included|peer:ai/private-ai-internal`
}

// openHandsComponent is the one governed OpenHands component: the all-in-one
// image under the gVisor runtime, its two backed-up volumes, egress for the
// agent's clones and installs, and the private AI network to reach Ollama.
func openHandsComponent() (selectedPaaSRuntimeComponent, error) {
	entrypoint, err := pinnedStringListClone(openhandsEntrypointJSON)
	if err != nil {
		return selectedPaaSRuntimeComponent{}, err
	}
	return selectedPaaSRuntimeComponent{
		ID: "openhands", Role: "application", Lifecycle: "daemon", Egress: true,
		SandboxRuntime: SandboxRuntimeRunsc,
		Image:          selectedPaaSRuntimeImage{Ref: openhandsImageRef, Digest: openhandsImageDigest},
		DependsOn:      []string{}, NetworkRefs: []string{"openhands-internal"},
		Entrypoint:  entrypoint,
		Environment: map[string]string{"DO_NOT_TRACK": "1", "VITE_DO_NOT_TRACK": "1", OpenHandsSettingsSeedEnv: openHandsSettingsSeed},
		Volumes: []selectedPaaSRuntimeVolume{
			{ID: "settings", Target: "/home/openhands/.openhands", Class: "persistent", Backup: true},
			{ID: "workspace", Target: "/projects", Class: "persistent", Backup: true},
		},
		Health:       selectedPaaSRuntimeHealth{Kind: "http", Path: "/alive", Port: openHandsPort},
		Resources:    &selectedPaaSRuntimeLimits{MemoryLimit: "6g", MemoryReservation: "1g", CPUs: 2},
		PeerNetworks: []selectedPaaSPeerNetwork{{WorkloadRef: "ai", NetworkRef: "private-ai-internal"}},
	}, nil
}

// validateOpenHandsRuntimeComponents admits exactly the governed component;
// nothing else reaches the container, and the container never runs outside
// the sandbox runtime.
func validateOpenHandsRuntimeComponents(components []selectedPaaSRuntimeComponent, path string) error {
	expected, err := openHandsComponent()
	if err != nil {
		return wrap(ErrInvalidPlan, path, "decode governed OpenHands entrypoint", err)
	}
	if len(components) != 1 {
		return fail(ErrInvalidPlan, path, "OpenHands runtime graph differs from the closed "+openhandsRelease+" contract")
	}
	actual := components[0]
	if err := validateSandboxRuntime(openHandsWorkloadModuleID, actual, path); err != nil {
		return err
	}
	if err := validatePeerNetworks(openHandsWorkloadModuleID, actual, path); err != nil {
		return err
	}
	byID := func(a, b selectedPaaSRuntimeVolume) int { return strings.Compare(a.ID, b.ID) }
	actual.Volumes = slices.SortedFunc(slices.Values(actual.Volumes), byID)
	expected.Volumes = slices.SortedFunc(slices.Values(expected.Volumes), byID)
	if !reflect.DeepEqual(actual, expected) {
		return fail(ErrInvalidPlan, path, "OpenHands runtime graph differs from the closed "+openhandsRelease+" contract")
	}
	return nil
}

func openHandsWorkload() governedWorkload {
	return governedWorkload{
		kind: "OpenHandsWorkloadBundle", name: "OpenHands", slug: "openhands", workloadRef: "ai-harness",
		release: openhandsRelease, imageRef: openhandsImageRef, imageDigest: openhandsImageDigest, schema: openHandsWorkloadRendererSchema(),
		endpoint:   governedWorkloadEndpoint{port: openHandsPort, dataClasses: []string{"personal"}, protocols: []string{"https"}},
		private:    true,
		inputs:     governedRouteInputsWithoutAccelerator("OpenHands has no GPU: inference runs in Ollama"),
		components: validateOpenHandsRuntimeComponents,
	}.closed()
}

func init() { registerGovernedApplication(openHandsWorkload) }
