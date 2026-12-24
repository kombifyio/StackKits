package localbackuppolicy

import "slices"

const (
	// HomeAssistantComponentRef and HomeAssistantMatterSocketInitRef name two
	// parts of the managed Home Assistant that the renderer joins with Matter on.
	HomeAssistantComponentRef          = "home-assistant"
	HomeAssistantMatterSocketInitRef   = "matter-socket-init"
	homeAssistantLANHelperComponentRef = "lan-discovery"
	homeAssistantLANHelperVolumeRef    = "lan-discovery-socket"
)

// UnlistedComponent names the component that this graph may have left out
// although its workload runs it, and its only volume in the Compose document. Plans compiled by v0.69.18 to v0.70.5 read
// the unset switch of Home Assistant's discovery helper as off and omitted the
// running helper, so such a home could take no snapshot, not even the one
// before the upgrade that repairs its plan. The helper holds no data, only the
// socket it shares with Home Assistant: a snapshot of such a plan is complete
// while the helper keeps running. Every other graph returns "".
func (runtime ApplicationRuntime) UnlistedComponent() (componentRef, logicalVolume string) {
	named := func(ref string) bool {
		return slices.ContainsFunc(runtime.Components, func(component ApplicationRuntimeComponent) bool {
			return component.ComponentRef == ref
		})
	}
	if named(HomeAssistantComponentRef) && !named(homeAssistantLANHelperComponentRef) {
		return homeAssistantLANHelperComponentRef,
			StandaloneComposeLogicalVolumeName(HomeAssistantComponentRef, homeAssistantLANHelperVolumeRef)
	}
	return "", ""
}
