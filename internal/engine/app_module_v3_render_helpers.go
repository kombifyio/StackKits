package engine

import (
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"
)

// appModuleWithSettings applies the variant each of the owner's settings
// selects. A value no variant answers is refused. The declaration stays
// untouched.
func appModuleWithSettings(component AppModuleV3Component, settings map[string]string) (AppModuleV3Component, error) {
	if len(component.SettingVariants) == 0 {
		return component, nil
	}
	environment, secrets := maps.Clone(component.Environment), maps.Clone(component.SecretEnvironment)
	command, answered := slices.Clone(component.Command), map[string]bool{}
	for _, variant := range component.SettingVariants {
		if value := settings[variant.SettingRef]; value != "" {
			matches := variant.Value == "" || variant.Value == value
			answered[variant.SettingRef] = answered[variant.SettingRef] || matches
			if !matches {
				continue
			}
		} else if !variant.Default {
			continue
		}
		command = append(command, variant.Arguments...)
		maps.Copy(environment, variant.Environment)
		if variant.ValueEnvironment != "" {
			environment[variant.ValueEnvironment] = settings[variant.SettingRef]
		}
		maps.Copy(secrets, variant.SecretEnvironment)
		component.Egress = component.Egress || variant.Egress
	}
	for setting, matched := range answered {
		if !matched {
			return component, fmt.Errorf("setting %q has no declared variant for the owner's value", setting)
		}
	}
	component.Command, component.Environment, component.SecretEnvironment = command, environment, secrets
	return component, nil
}

// appModuleWithCompanions adds the wiring of every selected companion to a
// component and returns the internal hosts the companions call it by. The
// declaration stays untouched.
func appModuleWithCompanions(component AppModuleV3Component, selected []AppModuleCompanion) (AppModuleV3Component, []string) {
	var authorities []string
	environment, secrets := maps.Clone(component.Environment), maps.Clone(component.SecretEnvironment)
	for _, companion := range component.Companions {
		if !slices.Contains(selected, AppModuleCompanion{WorkloadRef: companion.WorkloadRef, AlternativeRef: companion.AlternativeRef}) {
			continue
		}
		for name, value := range companion.Environment {
			environment[name] = value
		}
		for name, slot := range companion.SecretEnvironment {
			secrets[name] = AppModuleCompanionSecretSlot(companion.WorkloadRef, slot)
		}
		authorities = append(authorities, companion.TrustedAuthorities...)
	}
	component.Environment, component.SecretEnvironment = environment, secrets
	return component, authorities
}

// RenderAppModuleV3OpenTofu wraps a render in the Stage 1 OpenTofu root of
// the module's delivery contract. The root references the private .env the
// node adapter writes beside compose.yaml, like the native executor.
func RenderAppModuleV3OpenTofu(module AppModuleV3, render AppModuleRender) ([]byte, error) {
	if module.Delivery.Contract != DeliveryOpenTofuStage1 {
		return nil, fail(ErrRendererFailure, "render."+module.ModuleRef+".delivery", "module delivery contract is %q", module.Delivery.Contract)
	}
	return RenderComposePayloadOpenTofu(ComposePayloadSpec{
		ResourcePrefix: module.Delivery.ResourcePrefix, ProjectName: render.ProjectName,
		Compose: render.Compose, EnvFile: ".env",
		NoWait: module.Delivery.NoWait, AdoptNoRecreate: module.Delivery.AdoptNoRecreate,
	})
}

func applyAppModuleSecurity(security *AppModuleV3Security, service *WorkloadComposeService) {
	if security == nil {
		return
	}
	service.CapDrop = append([]string(nil), security.CapDrop...)
	service.CapAdd = append([]string(nil), security.CapAdd...)
	service.SecurityOpt = append([]string(nil), security.SecurityOpt...)
	if len(security.Sysctls) != 0 {
		service.Sysctls = security.Sysctls
	}
	service.User = security.User
	if security.ReadOnly != nil && *security.ReadOnly {
		service.ReadOnly = true
	}
	service.PidsLimit = security.PidsLimit
	service.MemLimit = security.MemLimit
	service.MemSwapLimit = security.MemswapLimit
	if security.CPUs > 0 {
		service.CPUs = strconv.FormatFloat(security.CPUs, 'f', -1, 64)
	}
	if security.OOMScoreAdj != nil {
		score := *security.OOMScoreAdj
		service.OOMScoreAdj = &score
	}
	for _, list := range []*[]string{&service.CapDrop, &service.CapAdd, &service.SecurityOpt} {
		if len(*list) == 0 {
			*list = nil
		}
	}
}

func appModuleDeploy(declared *AppModuleV3Resources) *WorkloadComposeDeploy {
	if declared == nil {
		return nil
	}
	deploy := &WorkloadComposeDeploy{}
	if declared.MemoryLimit != "" || declared.CPUs > 0 {
		deploy.Resources.Limits = &WorkloadComposeResourceBounds{Memory: declared.MemoryLimit}
		if declared.CPUs > 0 {
			deploy.Resources.Limits.CPUs = strconv.FormatFloat(declared.CPUs, 'f', -1, 64)
		}
	}
	if declared.MemoryReservation != "" {
		deploy.Resources.Reservations = &WorkloadComposeResourceBounds{Memory: declared.MemoryReservation}
	}
	if deploy.Resources.Limits == nil && deploy.Resources.Reservations == nil {
		return nil
	}
	return deploy
}

// CoreRoutingNetwork is the external routing network a plan-bound Core owner
// provides to workload routes.
func CoreRoutingNetwork(coreModuleRef string) (string, error) {
	switch coreModuleRef {
	case "stackkits-basement-core-lite-runtime":
		return "stackkit-basement-core", nil
	case "stackkits-cloud-core-standalone-runtime":
		return "stackkit-cloud-core-standalone", nil
	case "stackkits-cloud-core-joined-runtime":
		return "stackkit-cloud-core-joined", nil
	default:
		return "", fmt.Errorf("route requires a supported plan-bound core owner, got %q", coreModuleRef)
	}
}

// HomeCore reports a Core with separate LAN and remote listeners. A Cloud
// Core's only listener is public and therefore remote.
func HomeCore(coreModuleRef string) bool {
	return coreModuleRef == "stackkits-basement-core-lite-runtime"
}

func composeLiteral(value string) string { return strings.ReplaceAll(value, "$", "$$") }

func composeLiteralArguments(values []string) []string {
	if len(values) == 0 {
		return nil
	}
	result := make([]string, len(values))
	for i, value := range values {
		result[i] = composeLiteral(value)
	}
	return result
}

func governedAppModuleV3SharedVolume(moduleRef, componentID string, volume AppModuleV3Volume) bool {
	if volume.SharedFrom == nil {
		return false
	}
	if slices.Contains(gameNodeSharedVolumes[moduleRef][componentID], volume.SharedFrom.ComponentRef+"/"+volume.SharedFrom.VolumeRef) {
		return !volume.ReadOnly
	}
	if moduleRef == "stackkits-home-assistant-runtime" &&
		(componentID == "home-assistant" || componentID == HomeAssistantMatterSocketInitID) &&
		volume.ID == HomeAssistantMatterSocketVolumeID &&
		volume.Target == HomeAssistantMatterSocketDir &&
		volume.Class == "cache" &&
		!volume.Backup &&
		!volume.ReadOnly &&
		volume.SharedFrom.ComponentRef == HomeAssistantMatterComponentID &&
		volume.SharedFrom.VolumeRef == HomeAssistantMatterSocketVolumeID {
		return true
	}
	if moduleRef == "stackkits-home-assistant-runtime" &&
		componentID == HomeAssistantLANDiscoveryComponentID &&
		volume.ID == HomeAssistantLANDiscoverySocketVolumeID &&
		volume.Target == HomeAssistantLANDiscoverySocketDir &&
		volume.Class == "cache" &&
		!volume.Backup &&
		!volume.ReadOnly &&
		volume.SharedFrom.ComponentRef == "home-assistant" &&
		volume.SharedFrom.VolumeRef == HomeAssistantLANDiscoverySocketVolumeID {
		return true
	}
	return moduleRef == "stackkits-home-assistant-runtime" &&
		componentID == HomeAssistantHomeKitComponentID &&
		volume.ID == HomeAssistantHomeKitSocketVolumeID &&
		volume.Target == HomeAssistantHomeKitSocketDir &&
		volume.Class == "cache" &&
		!volume.Backup &&
		!volume.ReadOnly &&
		volume.SharedFrom.ComponentRef == "home-assistant" &&
		volume.SharedFrom.VolumeRef == HomeAssistantHomeKitSocketVolumeID
}

func volumeOwnsPath(volumes []AppModuleV3Volume, path string) bool {
	for _, volume := range volumes {
		prefix := strings.TrimSuffix(volume.Target, "/")
		if path == prefix || strings.HasPrefix(path, prefix+"/") {
			return true
		}
	}
	return false
}
