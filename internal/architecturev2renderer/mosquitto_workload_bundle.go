package architecturev2renderer

import (
	"encoding/json"
	"fmt"
	"slices"
)

const mosquittoWorkloadRendererSchema = `stackkit.workload-bundle/v3|MosquittoWorkloadBundle|application-adapter|route:authority-bound-module-route-v1|provider-lifecycle:not-owned|components:mosquitto|release:` +
	mosquittoRelease + `|secret-material:mqtt-password-reference|lan-listener:1883-owner-setting|compute:module-compute-profile-v1|limits:reservation-plus-headroom|mqtt-flow-control:upstream-count-bounds|home-assistant-link:owner-setting-private-peer-network`

func validateMosquittoRuntimeComponents(components []selectedPaaSRuntimeComponent, profile json.RawMessage, path string) ([]selectedPaaSRuntimeComponent, error) {
	limits, _, err := computeProfileLimits(profile, mosquittoWorkloadModuleID)
	if err != nil {
		return nil, wrap(ErrInvalidPlan, path, "validate selected broker resources", err)
	}
	command, err := mosquittoProfileCommand(profile)
	if err != nil {
		return nil, err
	}
	validated, err := validateMosquittoRuntimeComponentsAgainst(components, command, limits, mosquittoImageRef, mosquittoImageDigest, path)
	if err == nil {
		return validated, nil
	}
	// Read retained v3 custody from the diagnosed pre-correction recipe only.
	// Generation never uses these historical byte limits.
	legacyCommand, legacyErr := mosquittoRetainedV3Command(profile)
	if legacyErr == nil {
		if retained, legacyErr := validateMosquittoRuntimeComponentsAgainst(components, legacyCommand, limits, mosquittoImageRef, mosquittoImageDigest, path); legacyErr == nil {
			return retained, nil
		}
	}
	return nil, err
}

func validateMosquittoRuntimeComponentsAgainst(components []selectedPaaSRuntimeComponent, command []string, limits *selectedPaaSRuntimeLimits, imageRef, imageDigest, path string) ([]selectedPaaSRuntimeComponent, error) {
	for _, component := range components {
		if err := validatePeerNetworks(mosquittoWorkloadModuleID, component, path); err != nil {
			return nil, err
		}
	}
	if len(components) != 1 || components[0].ID != "mosquitto" || components[0].Lifecycle != "daemon" ||
		components[0].Image.Ref != imageRef || components[0].Image.Digest != imageDigest ||
		components[0].Health.Kind != "http" || components[0].Health.Path != "/api/v1/systree" || components[0].Health.Port != 8080 || !sameEnvironment(components[0].Environment, map[string]string{}) ||
		len(components[0].SecretEnvironment) != 0 || !slices.Equal(components[0].SecretFiles, []selectedPaaSSecretFile{mosquittoPasswordFile}) ||
		!exactStringList(components[0].Command, command) || components[0].Resources == nil || *components[0].Resources != *limits {
		return nil, fail(ErrInvalidPlan, path, "Mosquitto runtime graph differs from the closed "+mosquittoRelease+" contract")
	}
	if !sameWorkloadVolumes(components[0].Volumes, selectedPaaSRuntimeVolume{ID: "data", Target: "/mosquitto/data", Class: "persistent", Backup: true}) {
		return nil, fail(ErrInvalidPlan, path+".volumes", "Mosquitto volume set differs from the closed contract")
	}
	return components, nil
}

func mosquittoCommandMatches(command []string) bool {
	want, err := pinnedStringListReadOnly(mosquittoCommandJSON)
	return err == nil && exactStringList(command, want)
}

func mosquittoProfileCommand(profile json.RawMessage) ([]string, error) {
	_, _, err := computeProfileLimits(profile, mosquittoWorkloadModuleID)
	if err != nil {
		return nil, err
	}
	command, err := pinnedStringListClone(mosquittoCommandJSON)
	if err != nil || len(command) != 3 {
		return nil, fmt.Errorf("decode pinned Mosquitto command")
	}
	// Compute profiles allocate resources; they do not change MQTT delivery semantics.
	// Keep the pinned recipe and upstream queue/inflight count bounds for every
	// allocation instead of inventing per-client byte budgets from host RAM.
	return command, nil
}

const (
	mosquittoWorkloadModuleID   = "stackkits-mosquitto-runtime"
	mosquittoWorkloadAPIVersion = "stackkit.workload-bundle/v3"
)

// mosquittoWorkload admits the component graph in its materialized form: the
// compute profile sets resources and command, the owner settings the LAN
// listener and the Home Assistant link.
func mosquittoWorkload() governedWorkload {
	return governedWorkload{
		kind: "MosquittoWorkloadBundle", name: "Mosquitto", slug: "mosquitto", workloadRef: "smart-home-mqtt",
		release: mosquittoRelease, imageRef: mosquittoImageRef, imageDigest: mosquittoImageDigest, schema: mosquittoWorkloadRendererSchema,
		apiVersion: mosquittoWorkloadAPIVersion, templateRef: "builtin://workloads/mosquitto/bundle/v3.json", version: "3.0.0",
		earlierAPIVersion: mosquittoV2APIVersion, earlierRelease: mosquittoV2Release,
		endpoint:    governedWorkloadEndpoint{port: 8080, dataClasses: []string{"personal"}, protocols: []string{"https"}},
		secretSlots: []string{"mqtt-password"},
		inputs:      governedProfileInputs("lan-listener", "home-assistant-link"),
		components:  func([]selectedPaaSRuntimeComponent, string) error { return nil },
		materialize: func(_ RenderUnit, inputs governedWorkloadInputs, bundle *selectedPaaSWorkloadBundle, path string) error {
			for index := range bundle.Components {
				component := &bundle.Components[index]
				var link bool
				if raw, ok := inputs.settings["home-assistant-link"]; ok {
					if err := json.Unmarshal(raw, &link); err != nil {
						return fail(ErrInvalidPlan, path+".inputs.home-assistant-link", "requires an explicit boolean")
					}
				}
				if !link {
					component.PeerNetworks = nil
				}
				if !mosquittoCommandMatches(component.Command) {
					return fail(ErrInvalidPlan, path+".runtime.components.command", "catalog command differs from the pinned broker command")
				}
				limits, _, err := computeProfileLimits(inputs.computeProfile, mosquittoWorkloadModuleID)
				if err != nil {
					return err
				}
				command, err := mosquittoProfileCommand(inputs.computeProfile)
				if err != nil {
					return err
				}
				component.Resources, component.Command = limits, command
				if err := validateDeclaredLANRights(mosquittoWorkloadModuleID, *component, path+".runtime.components"); err != nil {
					return err
				}
				if err := materializeLANRights(component, inputs.settings, path+".inputs"); err != nil {
					return err
				}
			}
			if _, err := validateMosquittoRuntimeComponents(bundle.Components, inputs.computeProfile, path+".runtime.components"); err != nil {
				return err
			}
			bundle.ComputeProfile = inputs.computeProfile
			return nil
		},
		rendered: func(bundle *selectedPaaSWorkloadBundle, _ []selectedPaaSRuntimeComponent, path string) error {
			for index, component := range bundle.Components {
				if _, _, err := parseLANRights(component, mosquittoWorkloadModuleID, fmt.Sprintf("%s.components[%d]", path, index)); err != nil {
					return err
				}
			}
			var err error
			if bundle.APIVersion == mosquittoV2APIVersion {
				if len(bundle.ComputeProfile) != 0 {
					return fail(ErrInvalidPlan, path+".computeProfile", "legacy v2 bundles cannot carry a v3 profile")
				}
				_, err = validateMosquittoV2RuntimeComponents(bundle.Components, path+".components")
			} else {
				_, err = validateMosquittoRuntimeComponents(bundle.Components, bundle.ComputeProfile, path+".components")
			}
			if err != nil {
				return err
			}
			bundle.ComputeProfile = nil
			return nil
		},
	}.closed()
}

func ParseMosquittoWorkloadBundle(data []byte) (WorkloadBundleDescriptor, error) {
	return mosquittoWorkload().parse(data)
}

func init() { registerGovernedApplication(mosquittoWorkload) }
