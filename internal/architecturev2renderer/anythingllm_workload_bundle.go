package architecturev2renderer

import (
	"maps"
	"slices"
	"strings"
)

// AnythingLLM is the chat alternative of the Private AI workload (owner
// decision 2026-09-27): the same pinned Ollama as private-ai plus AnythingLLM
// instead of Open WebUI, so a switch keeps the model volume. AnythingLLM
// runs in single-user password mode with the owner password from custody,
// signs sessions with the custody session key, talks only to the local
// Ollama, keeps documents in LanceDB inside its storage volume and sends no
// telemetry. Its upstream entrypoint is wrapped once to link server/.env into
// the storage volume, because AnythingLLM persists UI-made settings there.
const (
	anythingLLMWorkloadModuleID = "stackkits-anythingllm-runtime"
	anythingLLMPort             = 3001
)

const anythingLLMWorkloadRendererSchema = `stackkit.workload-bundle/v2|AnythingLLMWorkloadBundle|application-adapter|route:authority-bound-module-route-v1|provider-lifecycle:not-owned|components:anythingllm,ollama|entrypoint:governed-env-link-v1|release:` + anythingLLMRelease + `|secret-material:not-included|companions:ai-search,ai-image-video,ai-harness,ai-control-plane,ai-speech,ai-gateway|init:true`

// anythingLLMExpectedComponents is the closed component graph before companion
// wiring and accelerator grants are applied. The Ollama component is the
// Private AI one: same image, network, volume and health.
func anythingLLMExpectedComponents() []selectedPaaSRuntimeComponent {
	entrypoint, err := pinnedStringListClone(anythingLLMEntrypointJSON)
	if err != nil {
		panic(err)
	}
	return []selectedPaaSRuntimeComponent{{
		ID: "anythingllm", Role: "application", Lifecycle: "daemon",
		Image:       selectedPaaSRuntimeImage{Ref: anythingLLMImageRef, Digest: anythingLLMImageDigest},
		DependsOn:   []string{"ollama"},
		NetworkRefs: []string{"private-ai-internal"},
		Entrypoint:  entrypoint,
		Environment: map[string]string{
			"SERVER_PORT": "3001", "STORAGE_DIR": "/app/server/storage",
			"LLM_PROVIDER": "ollama", "OLLAMA_BASE_PATH": "http://ollama:11434",
			"EMBEDDING_ENGINE": "ollama", "EMBEDDING_BASE_PATH": "http://ollama:11434",
			"DISABLE_TELEMETRY": "true",
		},
		SecretEnvironment: map[string]string{"AUTH_TOKEN": "owner-password", "JWT_SECRET": "session-key"},
		Volumes:           []selectedPaaSRuntimeVolume{{ID: "storage", Target: "/app/server/storage", Class: "persistent", Backup: true}},
		Health:            selectedPaaSRuntimeHealth{Kind: "http", Path: "/api/ping", Port: anythingLLMPort},
		Resources:         &selectedPaaSRuntimeLimits{MemoryLimit: "2g", MemoryReservation: "512m"},
		// The entrypoint shell as PID 1 has no signal handlers; under init
		// docker stop no longer waits for SIGKILL (measured 2026-09-28).
		Init: true,
	}, {
		ID: "ollama", Role: "application", Lifecycle: "daemon", Egress: true,
		Image:       selectedPaaSRuntimeImage{Ref: ollamaImageRef, Digest: ollamaImageDigest},
		DependsOn:   []string{},
		NetworkRefs: []string{"private-ai-internal"},
		Environment: map[string]string{"OLLAMA_KEEP_ALIVE": "5m"},
		Volumes:     []selectedPaaSRuntimeVolume{{ID: "models", Target: "/root/.ollama", Class: "persistent", Backup: false}},
		Health:      selectedPaaSRuntimeHealth{Kind: "command", Command: []string{"ollama", "list"}},
		Resources:   &selectedPaaSRuntimeLimits{MemoryLimit: "10g", MemoryReservation: "1g"},
	}}
}

// validateAnythingLLMRuntimeComponents admits exactly the closed graph: the
// AnythingLLM component with its pinned private configuration plus governed
// companion wiring, and the Private AI Ollama component, optionally with the
// module's accelerator grant.
func validateAnythingLLMRuntimeComponents(components []selectedPaaSRuntimeComponent, path string) error {
	expected := anythingLLMExpectedComponents()
	if len(components) != len(expected) {
		return fail(ErrInvalidPlan, path, "requires AnythingLLM and Ollama")
	}
	normalized := slices.Clone(components)
	for index := range normalized {
		actual := &normalized[index]
		want := expected[index]
		if actual.ID != want.ID {
			return fail(ErrInvalidPlan, path, "AI runtime component order differs from the closed AnythingLLM contract")
		}
		if len(actual.CompanionEnvironment) != 0 || len(actual.CompanionSecretEnvironment) != 0 {
			return fail(ErrInvalidPlan, path, "rendered components carry only materialized companion wiring")
		}
		switch actual.ID {
		case "anythingllm":
			if actual.Accelerator != nil {
				return fail(ErrInvalidPlan, path, "AnythingLLM runs on the CPU")
			}
			environment, err := splitCompanionEnvironment(anythingLLMWorkloadModuleID, actual.ID, actual.Environment)
			if err != nil {
				return fail(ErrInvalidPlan, path, "AnythingLLM companion wiring differs from the governed web-search add-on")
			}
			if !sameEnvironment(environment, want.Environment) {
				return fail(ErrInvalidPlan, path, "AnythingLLM must retain its private Ollama, LanceDB and telemetry configuration")
			}
			secretEnvironment, _, err := splitCompanionSecretEnvironment(anythingLLMWorkloadModuleID, actual.ID, actual.SecretEnvironment)
			if err != nil || !sameEnvironment(secretEnvironment, want.SecretEnvironment) {
				return fail(ErrInvalidPlan, path, "AnythingLLM companion secret wiring differs from the governed speech add-on")
			}
			actual.Environment = maps.Clone(want.Environment)
			actual.SecretEnvironment = maps.Clone(want.SecretEnvironment)
		case "ollama":
			if !validPrivateAIOllamaImage(*actual) {
				return fail(ErrInvalidPlan, path, "Ollama runtime must not implicitly download models")
			}
			actual.Image, actual.Accelerator = want.Image, nil
		}
	}
	return governedComponentGraph{
		moduleID: anythingLLMWorkloadModuleID, name: "AnythingLLM", release: anythingLLMRelease,
		components: expected,
	}.validate(normalized, path)
}

func anythingLLMWorkload() governedWorkload {
	return governedWorkload{
		kind: "AnythingLLMWorkloadBundle", name: "AnythingLLM", slug: "anythingllm", workloadRef: "ai",
		release: anythingLLMRelease, imageRef: anythingLLMImageRef, imageDigest: anythingLLMImageDigest, schema: anythingLLMWorkloadRendererSchema,
		endpoint:         governedWorkloadEndpoint{port: anythingLLMPort, dataClasses: []string{"personal"}},
		secretSlots:      []string{"owner-password", "session-key"},
		companionSecrets: true,
		// AnythingLLM declares no owner settings; the kombify AI connector
		// belongs to the Open WebUI alternative.
		inputs: governedCompanionInputs(),
		// The graph is admitted once its companion wiring and accelerator
		// grant are applied: in materialize and in rendered.
		components: func([]selectedPaaSRuntimeComponent, string) error { return nil },
		materialize: func(unit RenderUnit, inputs governedWorkloadInputs, bundle *selectedPaaSWorkloadBundle, path string) error {
			path += ".runtime.components"
			for index := range bundle.Components {
				if err := materializeCompanionEnvironment(anythingLLMWorkloadModuleID, &bundle.Components[index], inputs.companions, path); err != nil {
					return err
				}
				if err := materializeCompanionSecretEnvironment(anythingLLMWorkloadModuleID, &bundle.Components[index], inputs.companions, bundle.SecretRefs, path); err != nil {
					return err
				}
			}
			if err := validateAnythingLLMRuntimeComponents(bundle.Components, path); err != nil {
				return err
			}
			accelerator, selected := unit.ModuleAccelerator()
			if !selected {
				return nil
			}
			components, err := applyModuleAccelerator(anythingLLMWorkloadModuleID, bundle.Components, accelerator, strings.TrimSuffix(path, ".runtime.components")+".acceleratorProfile")
			if err != nil {
				return err
			}
			bundle.Components = components
			return validateAnythingLLMRuntimeComponents(components, path)
		},
		rendered: func(bundle *selectedPaaSWorkloadBundle, _ []selectedPaaSRuntimeComponent, path string) error {
			return validateAnythingLLMRuntimeComponents(bundle.Components, path+".components")
		},
	}.closed()
}

func init() { registerGovernedApplication(anythingLLMWorkload) }
