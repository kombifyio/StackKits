package resolvedplan

import (
	"net/netip"

	"github.com/kombifyio/stackkits/internal/dataprofilev1"

	"github.com/kombifyio/stackkits/internal/localbackuppolicy"
)

const (
	// HomeAssistantLANDiscoverySettingRef is the owner switch of the managed
	// Home Assistant's discovery helper.
	HomeAssistantLANDiscoverySettingRef = "lan-discovery"

	homeAssistantComponentRef           = localbackuppolicy.HomeAssistantComponentRef
	homeAssistantMatterSettingRef       = "matter-server"
	homeAssistantHomeKitSettingRef      = "homekit-bridge-ip"
	homeAssistantCloudPlacementSiteRef  = "cloud"
	homeAssistantLANHelperCoreModuleRef = localbackuppolicy.CoreModuleRef
)

// HomeAssistantLANHelperRuns is the one rule for the only optional component
// that runs while nobody set its switch: the discovery helper is on for a
// routed Home core unless the owner turns it off, and never runs on a Cloud
// placement or in Full Local. The renderer, the backup source and the service
// control all ask here, so that none of them reads an unset switch as off.
func HomeAssistantLANHelperRuns(set, on bool, coreModuleRef, siteRef string, fullLocal bool) bool {
	return (!set || on) && coreModuleRef == homeAssistantLANHelperCoreModuleRef &&
		siteRef != homeAssistantCloudPlacementSiteRef && !fullLocal
}

// optionalComponentRuns reports whether the plan runs the component that its
// module gates by the owner setting on this Site.
type optionalComponentRuns func(module map[string]any, setting, siteRef string) (bool, error)

func (source moduleRenderInputSource) optionalComponentRuns(module map[string]any, setting, siteRef string) (bool, error) {
	if setting != HomeAssistantLANDiscoverySettingRef {
		return moduleSettingOn(module, setting), nil
	}
	moduleRef, err := stringField(module, "resolvedPlan.modules", "id")
	if err != nil {
		return false, err
	}
	route, routed, err := source.resolve(moduleRenderInputBinding{sourceRef: moduleInputSourceNetworkModuleRoute}, moduleRef, moduleRenderInputTarget{})
	if err != nil || !routed {
		return false, err
	}
	delivery, err := asObject(route, "resolvedPlan.network.moduleRoute")
	if err != nil {
		return false, err
	}
	coreModuleRef, _, err := optionalStringField(delivery, "resolvedPlan.network.moduleRoute", "coreModuleRef")
	if err != nil {
		return false, err
	}
	return HomeAssistantLANHelperRuns(moduleSettingPresent(module, setting), moduleSettingOn(module, setting),
		coreModuleRef, siteRef, source.dataProfile == dataprofile.FullLocal), nil
}

func moduleSettingPresent(module map[string]any, setting string) bool {
	units, _ := module["renderUnits"].([]any)
	for _, raw := range units {
		unit, _ := raw.(map[string]any)
		values, _ := unit["values"].(map[string]any)
		if _, present := values[setting]; present {
			return true
		}
	}
	return false
}

// moduleSettingOn reports whether a render unit of the module turns the owner
// setting on: true for a switch, or a canonical RFC 1918 IPv4 address for
// homekit-bridge-ip. It says nothing about a switch nobody set.
func moduleSettingOn(module map[string]any, setting string) bool {
	units, _ := module["renderUnits"].([]any)
	for _, raw := range units {
		unit, _ := raw.(map[string]any)
		values, _ := unit["values"].(map[string]any)
		if enabled, _ := values[setting].(bool); enabled {
			return true
		}
		if setting == homeAssistantHomeKitSettingRef {
			if ip, _ := values[setting].(string); ip != "" {
				if addr, err := netip.ParseAddr(ip); err == nil && addr.Is4() && addr.IsPrivate() && addr.String() == ip {
					return true
				}
			}
		}
	}
	return false
}
