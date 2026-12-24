package architecturev2renderer

import (
	"errors"
	"fmt"
	"slices"

	"github.com/kombifyio/stackkits/internal/localbackuppolicy"
)

// VerifyBackupGraph checks that the backup source of the plan names exactly
// the components this signed workload bundle runs. The one component a graph
// may leave out (ApplicationRuntime.UnlistedComponent) must hold no data.
func (bundle ApplicationDeliveryBundleDescriptor) VerifyBackupGraph(graph localbackuppolicy.ApplicationRuntime) error {
	if bundle.SiteRef != graph.SiteRef || bundle.NodeRef != graph.NodeRef {
		return fmt.Errorf("backup graph of workload %s differs from its signed workload placement", graph.WorkloadRef)
	}
	for _, component := range graph.Components {
		index := slices.IndexFunc(bundle.Components, func(candidate ApplicationDeliveryComponentDescriptor) bool {
			return candidate.ID == component.ComponentRef
		})
		if index < 0 {
			return fmt.Errorf("backup graph component %s is absent from the signed workload %s", component.ComponentRef, graph.WorkloadRef)
		}
		selected := bundle.Components[index]
		dependencies := slices.Clone(selected.DependsOn)
		slices.Sort(dependencies)
		// Plans up to v0.70.5 omit that Home Assistant starts after the Matter
		// socket initializer. It changes no part and no data of the snapshot.
		if component.ComponentRef == localbackuppolicy.HomeAssistantComponentRef && !slices.Contains(component.DependsOn, localbackuppolicy.HomeAssistantMatterSocketInitRef) {
			dependencies = slices.DeleteFunc(dependencies, func(ref string) bool { return ref == localbackuppolicy.HomeAssistantMatterSocketInitRef })
		}
		healthFailure := component.HealthFailure
		if healthFailure == "" {
			healthFailure = "blocking"
		}
		if selected.Role != component.Role || selected.Lifecycle != component.Lifecycle || selected.HealthFailure != healthFailure || selected.ImageRef != component.ImageRef || selected.ImageDigest != component.ImageDigest || !slices.Equal(dependencies, component.DependsOn) {
			return errors.New("backup graph differs from the signed workload component contract")
		}
	}
	unlisted, _ := graph.UnlistedComponent()
	for _, component := range bundle.Components {
		if slices.ContainsFunc(graph.Components, func(named localbackuppolicy.ApplicationRuntimeComponent) bool {
			return named.ComponentRef == component.ID
		}) {
			continue
		}
		if component.ID != unlisted || slices.ContainsFunc(component.Volumes, func(volume ApplicationDeliveryVolumeDescriptor) bool {
			return volume.Backup || volume.Class != "cache" || volume.SharedFromComponent == ""
		}) {
			return fmt.Errorf("backup graph of workload %s differs from its signed workload component set: it does not name %s", graph.WorkloadRef, component.ID)
		}
	}
	return nil
}
