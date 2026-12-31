package localbackuppolicy

import "strings"

// ownApplicationWorkloadPrefix marks the workloads the owner added next to the
// kit. The renderer never selects one: the node adds them to the rendered
// policy from its own signed record.
const ownApplicationWorkloadPrefix = "own-"

// WithoutOwnApplications returns the policy without the owner's own
// applications, in the form the kit renders it, and the volumes it left out.
func (policy Policy) WithoutOwnApplications() (Policy, []string, error) {
	source := policy.SourceProjection()
	volumes := make([]ApplicationVolume, 0, len(source.ApplicationVolumes))
	var own []string
	for _, volume := range source.ApplicationVolumes {
		if strings.HasPrefix(volume.WorkloadRef, ownApplicationWorkloadPrefix) {
			own = append(own, volume.VolumeName)
			continue
		}
		volumes = append(volumes, volume)
	}
	runtimes := make([]ApplicationRuntime, 0, len(source.ApplicationRuntimes))
	for _, runtime := range source.ApplicationRuntimes {
		if !strings.HasPrefix(runtime.WorkloadRef, ownApplicationWorkloadPrefix) {
			runtimes = append(runtimes, runtime)
		}
	}
	rendered, err := GovernedSourceWithApplicationVolumesAndRuntimesForCoreModule(source.CoreModuleRef, volumes, runtimes)
	if err != nil {
		return Policy{}, nil, err
	}
	if rendered, err = rendered.WithMarketplaceServices(source.MarketplaceServices); err != nil {
		return Policy{}, nil, err
	}
	policy.Source = rendered
	return policy, own, nil
}
