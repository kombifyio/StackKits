package architecturev2renderer

import (
	"encoding/json"
	"reflect"
	"slices"

	"github.com/kombifyio/stackkits/internal/runtimeprofile"
)

const (
	privateAIWorkloadModuleID = "stackkits-private-ai-runtime"
	privateAIWorkloadUnitID   = "private-ai"
)

const privateAIWorkloadRendererSchema = `stackkit.workload-bundle/v2|PrivateAIWorkloadBundle|application-adapter|route:authority-bound-module-route-v1|provider-lifecycle:not-owned|components:privateAI|release:` + privateAIRelease + `|secret-material:not-included|companions:ai-search,ai-documents,ai-image-video,ai-assistant,ai-harness,ai-control-plane,ai-speech,ai-gateway|optional:kombify-ai-connector:kombify-connector-setting:issued-token-file|optional:ollama-model-packs:model-pack-settings:reviewed-tags:one-shot-pull|optional:external-provider:open-webui-openai-api:wallet-bound-key|full-local:canonical-profile-and-bundle:reviewed-offline-model:create:no-egress`

// The optional kombify AI connector (decision record 2026-09-27 §4). Its
// token is issued by the owner's kombify AI, never minted: `stackkit setup
// ai-connect` custodies it under PrivateAIConnectorTokenRef and turns on
// PrivateAIConnectorSetting. Plan secret inputs are always required and
// minted, so the token is not one; the renderer binds the fixed workload
// reference only while the connector is on, and Apply fails closed when the
// custody is absent.
const (
	PrivateAIConnectorComponent = "kombify-ai-connector"
	PrivateAIConnectorSetting   = "kombify-connector"
	PrivateAIConnectorTokenSlot = "kombify-ai-connector-token"
	PrivateAIConnectorTokenRef  = "secret://workloads/ai/kombify-ai-connector-token"
	privateAIConnectorTokenFile = "/run/secrets/kombify-ai-connector-token"
	privateAIConnectorMetrics   = "127.0.0.1:20241"
)

var (
	privateAIConnectorCommand     = []string{"tunnel", "--no-autoupdate", "--metrics", privateAIConnectorMetrics, "run", "--token-file", privateAIConnectorTokenFile}
	privateAIConnectorHealth      = []string{"cloudflared", "tunnel", "--metrics", privateAIConnectorMetrics, "ready"}
	privateAIConnectorSecretFiles = []selectedPaaSSecretFile{{Slot: PrivateAIConnectorTokenSlot, Target: privateAIConnectorTokenFile, PathEnvironment: "TUNNEL_TOKEN_FILE", UID: 65532, GID: 65532}}
)

// PrivateAIWorkloadBundleDescriptor is the closed, credential-free runtime
// artifact accepted by the selected-PaaS executor. OwnerPasswordRef is opaque.
type PrivateAIWorkloadBundleDescriptor = WorkloadBundleDescriptor

func PrivateAIWorkloadBundleRendererContract() RendererContract {
	return privateAIWorkload().contract()
}

// ParsePrivateAIWorkloadBundle validates the closed generated artifact before
// any selected-PaaS owner may consume it.
func ParsePrivateAIWorkloadBundle(data []byte) (PrivateAIWorkloadBundleDescriptor, error) {
	return privateAIWorkload().parse(data)
}

func privateAIWorkload() governedWorkload {
	return governedWorkload{
		kind: "PrivateAIWorkloadBundle", name: "Private AI", slug: "private-ai", workloadRef: "ai",
		entry: "open-webui", release: privateAIRelease, imageRef: privateAIImageRef, imageDigest: privateAIImageDigest,
		schema: privateAIWorkloadRendererSchema + fullLocalNetworkContractSalt,
		endpoint: governedWorkloadEndpoint{
			port: 8080, dataClasses: []string{"personal"},
		},
		secretSlots: []string{"owner-password", "session-key"},
		secretRefsRule: func(refs map[string]string, components []selectedPaaSRuntimeComponent, path string) error {
			companionSlots, err := companionSecretSlotsOf(privateAIWorkloadModuleID, components)
			if err != nil || !validPrivateAISecretRefs(refs, privateAIConnectorEnabled(components), privateAIExternalProviderEnabled(components), companionSlots) {
				return fail(ErrInvalidPlan, path, "requires opaque owner-password and session-key references, plus the connector token reference exactly while the connector runs and a companion secret reference exactly while its add-on is wired")
			}
			return nil
		},
		inputs:     governedCompanionInputs(PrivateAIConnectorSetting, "model-pack-general", "model-pack-coding", "model-pack-vision", privateAIModelSizeSetting, PrivateAIExternalProviderSetting),
		components: func([]selectedPaaSRuntimeComponent, string) error { return nil },
		materialize: func(unit RenderUnit, inputs governedWorkloadInputs, bundle *selectedPaaSWorkloadBundle, path string) error {
			components, connector, err := materializePrivateAIConnector(bundle.Components, inputs.settings, path+".runtime.components")
			if err != nil {
				return err
			}
			if connector {
				bundle.SecretRefs[PrivateAIConnectorTokenSlot] = PrivateAIConnectorTokenRef
			}
			external, err := materializePrivateAIExternalProvider(components, inputs.settings, path+".inputs."+PrivateAIExternalProviderSetting)
			if err != nil {
				return err
			}
			if external {
				bundle.SecretRefs[PrivateAIExternalProviderKeySlot] = PrivateAIExternalProviderKeyRef
			}
			for index := range components {
				if err := materializeCompanionEnvironment(privateAIWorkloadModuleID, &components[index], inputs.companions, path+".runtime.components"); err != nil {
					return err
				}
				if err := materializeCompanionSecretEnvironment(privateAIWorkloadModuleID, &components[index], inputs.companions, bundle.SecretRefs, path+".runtime.components"); err != nil {
					return err
				}
			}
			var offline *runtimeprofile.OfflineBundleRef
			if unit.DataProfile().FullLocal() {
				ref, present := unit.OfflineBundle()
				if !present || ref.Validate() != nil {
					return fail(ErrInvalidPlan, path, "Full Local requires its canonical bundle reference")
				}
				offline = &ref
				components, err = materializePrivateAIOffline(components, ref, path+".runtime.components")
				if err != nil {
					return err
				}
			}
			components, err = validatePrivateAIRuntimeComponents(components, path+".runtime.components", offline)
			if err != nil {
				return err
			}
			if accelerator, selected := unit.ModuleAccelerator(); selected {
				components, err = applyModuleAccelerator(privateAIWorkloadModuleID, components, accelerator, path+".acceleratorProfile")
				if err != nil {
					return err
				}
				if offline != nil {
					return fail(ErrInvalidPlan, path, "offline bundle profile admits the CPU Ollama image only")
				}
				if _, err := validatePrivateAIRuntimeComponents(components, path+".runtime.components", nil); err != nil {
					return err
				}
			}
			bundle.Components = components
			if offline != nil {
				bundle.DataProfile, bundle.OfflineBundle = runtimeprofile.FullLocalProfile, offline
				bundle.LocalNetwork = unit.LocalNetwork()
			}
			return nil
		},
		rendered: func(bundle *selectedPaaSWorkloadBundle, _ []selectedPaaSRuntimeComponent, path string) error {
			offline, err := privateAIBundleProfile(bundle.DataProfile, bundle.OfflineBundle, path+".dataProfile")
			if bundle.DataProfile.FullLocal() {
				if bundle.LocalNetwork == nil {
					return fail(ErrInvalidPlan, path, "Full Local requires its plan-bound network")
				}
				if err := bundle.LocalNetwork.Validate(); err != nil {
					return err
				}
			}
			if err != nil {
				return err
			}
			if _, err := validatePrivateAIRuntimeComponents(bundle.Components, path+".components", offline); err != nil {
				return err
			}
			bundle.DataProfile, bundle.OfflineBundle, bundle.LocalNetwork = "", nil, nil
			return nil
		},
		describe: func(bundle selectedPaaSWorkloadBundle, descriptor *WorkloadBundleDescriptor) {
			descriptor.OwnerPasswordRef = bundle.SecretRefs["owner-password"]
		},
		admitsEarlierContract: true,
	}.closed()
}

var (
	privateAIOpenWebUIBaseEnvironment = map[string]string{
		"OLLAMA_BASE_URL":                 "http://ollama:11434",
		"ENABLE_SIGNUP":                   "false",
		"ENABLE_PERSISTENT_CONFIG":        "false",
		"ENABLE_OPENAI_API":               "false",
		"RAG_EMBEDDING_MODEL_AUTO_UPDATE": "false",
		"WHISPER_MODEL_AUTO_UPDATE":       "false",
		"OFFLINE_MODE":                    "true",
		"HF_HUB_OFFLINE":                  "1",
	}
	privateAIOpenWebUIBaseSecrets = map[string]string{
		"WEBUI_ADMIN_PASSWORD": "owner-password",
		"WEBUI_SECRET_KEY":     "session-key",
	}
)

func validatePrivateAIRuntimeComponents(components []selectedPaaSRuntimeComponent, path string, offline *runtimeprofile.OfflineBundleRef) ([]selectedPaaSRuntimeComponent, error) {
	seen := map[string]bool{}
	var core []selectedPaaSRuntimeComponent
	for _, c := range components {
		if offline != nil && (c.Egress || c.ID == PrivateAIConnectorComponent || c.Accelerator != nil) {
			return nil, fail(ErrInvalidPlan, path, "Full Local AI components have no external egress or accelerator")
		}
		if privateAIModelPackComponent(c.ID) {
			valid := validPrivateAIModelPull(c)
			if offline != nil {
				valid = validPrivateAIOfflineModel(c, *offline)
			}
			if seen[c.ID] || !valid {
				return nil, fail(ErrInvalidPlan, path, "a model pack must stay the governed one-shot pull of one reviewed model tag")
			}
			seen[c.ID] = true
			continue
		}
		if seen[c.ID] {
			return nil, fail(ErrInvalidPlan, path, "AI runtime identity or network differs")
		}
		seen[c.ID] = true
		switch c.ID {
		case "open-webui":
			if c.Accelerator != nil {
				return nil, fail(ErrInvalidPlan, path, "Open WebUI runs on the CPU")
			}
			if len(c.CompanionEnvironment) != 0 || len(c.CompanionSecretEnvironment) != 0 {
				return nil, fail(ErrInvalidPlan, path, "Open WebUI companion declarations differ")
			}
			environment, err := splitCompanionEnvironment(privateAIWorkloadModuleID, c.ID, c.Environment)
			if err != nil {
				return nil, fail(ErrInvalidPlan, path, "Open WebUI companion wiring differs from the governed search and document add-ons")
			}
			secretEnvironment, _, err := splitCompanionSecretEnvironment(privateAIWorkloadModuleID, c.ID, c.SecretEnvironment)
			if err != nil {
				return nil, fail(ErrInvalidPlan, path, "Open WebUI companion secret wiring differs from the governed speech add-on")
			}
			environment, secretEnvironment, err = splitPrivateAIExternalProvider(c, environment, secretEnvironment)
			if err != nil {
				return nil, fail(ErrInvalidPlan, path, "%s", err.Error())
			}
			c.Egress = false
			c.Environment = environment
			c.SecretEnvironment = secretEnvironment
			core = append(core, c)
		case "ollama":
			if !validPrivateAIOllamaImage(c) {
				return nil, fail(ErrInvalidPlan, path, "Ollama runtime must not implicitly download models")
			}
			c.Image = selectedPaaSRuntimeImage{Ref: ollamaImageRef, Digest: ollamaImageDigest}
			c.Accelerator = nil
			core = append(core, c)
		case PrivateAIConnectorComponent:
			if c.Role != "application" || c.Lifecycle != "daemon" || len(c.Entrypoint) != 0 || c.EnabledBySetting != "" || !exactStringList(c.NetworkRefs, []string{"private-ai-internal"}) {
				return nil, fail(ErrInvalidPlan, path, "AI runtime identity or network differs")
			}
			if err := validatePrivateAIConnector(c, path); err != nil {
				return nil, err
			}
		default:
			return nil, fail(ErrInvalidPlan, path, "unknown AI component")
		}
	}
	err := governedComponentGraph{
		moduleID: privateAIWorkloadModuleID, name: "Private AI", release: privateAIRelease,
		allowAnyResources: true,
		components: []selectedPaaSRuntimeComponent{
			{
				ID: "open-webui", Role: "application", Lifecycle: "daemon",
				Image:             selectedPaaSRuntimeImage{Ref: privateAIImageRef, Digest: privateAIImageDigest},
				DependsOn:         []string{"ollama"},
				NetworkRefs:       []string{"private-ai-internal"},
				OwnerEnvironment:  map[string]string{"WEBUI_ADMIN_EMAIL": "email"},
				Environment:       privateAIOpenWebUIBaseEnvironment,
				SecretEnvironment: privateAIOpenWebUIBaseSecrets,
				Volumes:           []selectedPaaSRuntimeVolume{governedVolume("data", "/app/backend/data", true)},
				Health:            selectedPaaSRuntimeHealth{Kind: "http", Path: "/health", Port: 8080},
			},
			{
				ID: "ollama", Role: "application", Lifecycle: "daemon", Egress: offline == nil,
				Image:       selectedPaaSRuntimeImage{Ref: ollamaImageRef, Digest: ollamaImageDigest},
				NetworkRefs: []string{"private-ai-internal"},
				Environment: map[string]string{"OLLAMA_KEEP_ALIVE": "5m", "OLLAMA_CONTEXT_LENGTH": "8192"},
				Volumes:     []selectedPaaSRuntimeVolume{governedVolume("models", "/root/.ollama", false)},
				Health:      selectedPaaSRuntimeHealth{Kind: "command", Command: []string{"ollama", "list"}},
			},
		},
	}.validate(core, path)
	if err != nil {
		return nil, err
	}
	return components, nil
}

// materializePrivateAIConnector checks the catalog declaration of the optional
// connector and the model packs and keeps each only while the owner turned its
// boolean setting on; a kept model pack pulls the reviewed tag of the selected
// model-size. Every other component is unconditional.
func materializePrivateAIConnector(components []selectedPaaSRuntimeComponent, settings map[string]json.RawMessage, path string) ([]selectedPaaSRuntimeComponent, bool, error) {
	enabled := false
	if raw, set := settings[PrivateAIConnectorSetting]; set {
		if err := json.Unmarshal(raw, &enabled); err != nil {
			return nil, false, fail(ErrInvalidPlan, path+"."+PrivateAIConnectorSetting, "must be a boolean")
		}
	}
	models, err := privateAIModelSelection(settings, path)
	if err != nil {
		return nil, false, err
	}
	result := make([]selectedPaaSRuntimeComponent, 0, len(components))
	declared := false
	declaredPacks := map[string]bool{}
	for _, component := range components {
		if privateAIModelPackComponent(component.ID) {
			governed, ok := privateAIModelPullCommand()
			if declaredPacks[component.ID] || !ok || !exactStringList(component.Command, governed) || !slices.ContainsFunc(privateAIModelPacks, func(pack privateAIModelPack) bool {
				return pack.Component == component.ID && pack.Setting == component.EnabledBySetting
			}) {
				return nil, false, fail(ErrInvalidPlan, path, "model pack %s must be declared once with the governed pull, gated by its setting", component.ID)
			}
			declaredPacks[component.ID] = true
			if tag, selected := models[component.ID]; selected {
				component.EnabledBySetting = ""
				component.Command = append(slices.Clone(governed), tag)
				result = append(result, component)
			}
			continue
		}
		if component.ID != PrivateAIConnectorComponent {
			if component.EnabledBySetting != "" {
				return nil, false, fail(ErrInvalidPlan, path, "only the kombify AI connector is optional")
			}
			result = append(result, component)
			continue
		}
		if declared || component.EnabledBySetting != PrivateAIConnectorSetting {
			return nil, false, fail(ErrInvalidPlan, path, "the kombify AI connector must be declared once and gated by its setting")
		}
		declared = true
		if enabled {
			component.EnabledBySetting = ""
			result = append(result, component)
		}
	}
	if enabled && !declared {
		return nil, false, fail(ErrInvalidPlan, path, "the kombify AI connector setting is on but the catalog declares no connector")
	}
	for component := range models {
		if !declaredPacks[component] {
			return nil, false, fail(ErrInvalidPlan, path, "model pack %s is selected but the catalog declares no pull for it", component)
		}
	}
	return result, enabled, nil
}

func privateAIConnectorEnabled(components []selectedPaaSRuntimeComponent) bool {
	for _, component := range components {
		if component.ID == PrivateAIConnectorComponent {
			return true
		}
	}
	return false
}

// validatePrivateAIConnector admits only the outbound-only connector: the
// pinned cloudflared image on the internal network next to Ollama, reading its
// token from a read-only file, with egress, no port, no volume, no route and
// no other credential.
func validatePrivateAIConnector(c selectedPaaSRuntimeComponent, path string) error {
	if c.Image.Ref != kombifyAIConnectorImageRef || c.Image.Digest != kombifyAIConnectorImageDigest ||
		!validPrivateAIConnectorCommand(c.Command) ||
		!c.Egress || c.HealthFailure != "degraded" || !exactStringList(c.DependsOn, []string{"ollama"}) ||
		len(c.Environment) != 0 || len(c.SecretEnvironment) != 0 || len(c.OwnerEnvironment) != 0 || len(c.CompanionEnvironment) != 0 || len(c.CompanionSecretEnvironment) != 0 ||
		!reflect.DeepEqual(c.SecretFiles, privateAIConnectorSecretFiles) || len(c.RestoreActivationEnvironment) != 0 ||
		len(c.Volumes) != 0 || c.Accelerator != nil || c.Health.Kind != "command" || !exactStringList(c.Health.Command, privateAIConnectorHealth) ||
		c.Resources == nil || c.Resources.MemoryLimit != "256m" || c.Resources.MemoryReservation != "" || c.Resources.CPUs != 0 {
		return fail(ErrInvalidPlan, path, "the kombify AI connector must stay the pinned outbound-only tunnel with its token file")
	}
	if len(c.PublishedPorts) != 0 || len(c.LANListeners) != 0 || c.DevicePassthrough != nil || len(c.Devices) != 0 ||
		len(c.PeerNetworks) != 0 || c.RouteHostLoopback || c.DockerLifecycleOwner != nil || len(c.RouteHostEnvironment) != 0 || c.AcmeTLSALPNPort != 0 ||
		c.HomeIdentityAccess != nil || c.PocketIDClient != nil || c.JellyfinSSOPlugin != nil || c.HomeAssistantOIDC != nil || c.HomeAssistantNotify != nil {
		return fail(ErrInvalidPlan, path, "the kombify AI connector receives no inbound, host or identity right")
	}
	return nil
}

// validPrivateAIConnectorCommand requires the governed command, which the
// catalog projects as kombifyAIConnectorCommandJSON: the token only from its
// file and metrics only on loopback.
func validPrivateAIConnectorCommand(command []string) bool {
	catalog, err := pinnedStringListReadOnly(kombifyAIConnectorCommandJSON)
	return err == nil &&
		exactStringList(catalog, privateAIConnectorCommand) && exactStringList(command, privateAIConnectorCommand)
}

func init() {
	governedCustodyNodeRights[privateAIWorkloadModuleID] = parsePrivateAIConnectorNodeFields
}

// parsePrivateAIConnectorNodeFields admits the connector token file only for
// the governed connector component.
func parsePrivateAIConnectorNodeFields(component selectedPaaSRuntimeComponent, secretRefs map[string]string, path string) ([]ApplicationDeliverySecretFile, []string, error) {
	if component.ID != PrivateAIConnectorComponent || len(component.RestoreActivationEnvironment) != 0 ||
		!reflect.DeepEqual(component.SecretFiles, privateAIConnectorSecretFiles) ||
		secretRefs[PrivateAIConnectorTokenSlot] != PrivateAIConnectorTokenRef {
		return nil, nil, fail(ErrInvalidPlan, path, "a custody file is admitted only for the kombify AI connector token")
	}
	file := component.SecretFiles[0]
	return []ApplicationDeliverySecretFile{{Slot: file.Slot, Target: file.Target, PathEnvironment: file.PathEnvironment, UID: file.UID, GID: file.GID}}, nil, nil
}

// validPrivateAISecretRefs requires exactly the owner-password and
// session-key references, the connector token reference while the connector
// runs, the provider key reference while an external provider is set, and one
// opaque reference per companion secret slot the governed component uses.
func validPrivateAISecretRefs(refs map[string]string, connector, externalProvider bool, companionSlots []string) bool {
	expected := 2 + len(companionSlots)
	if externalProvider {
		expected++
		if refs[PrivateAIExternalProviderKeySlot] != PrivateAIExternalProviderKeyRef {
			return false
		}
	}
	if connector {
		expected++
		if refs[PrivateAIConnectorTokenSlot] != PrivateAIConnectorTokenRef {
			return false
		}
	}
	for _, slot := range companionSlots {
		if !validSecretReference(refs[slot]) {
			return false
		}
	}
	return len(refs) == expected && validSecretReference(refs["owner-password"]) && validSecretReference(refs["session-key"])
}

// privateAIOllamaROCmImageRef is the only image variant Private AI admits: the
// ROCm build of the pinned Ollama release, selected by the amd accelerator
// profile, whose digest the hash-bound plan carries.
const privateAIOllamaROCmImageRef = ollamaImageRef + "-rocm"

func validPrivateAIOllamaImage(c selectedPaaSRuntimeComponent) bool {
	if c.Accelerator != nil && c.Accelerator.Vendor == "amd" {
		return c.Image.Ref == privateAIOllamaROCmImageRef && acceleratorImageDigestPattern.MatchString(c.Image.Digest)
	}
	return c.Image.Ref == ollamaImageRef && c.Image.Digest == ollamaImageDigest
}

func init() { registerGovernedApplication(privateAIWorkload) }
