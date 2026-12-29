package architecturev2renderer

const (
	mosquittoWorkloadModuleID   = "stackkits-mosquitto-runtime"
	mosquittoWorkloadAPIVersion = "stackkit." + profileBundleFormat
)

// withRetainedMosquittoBundles is read-only. Current plans use the module
// parser first. Applied v2 and the short-lived v3 recipe are bound to their
// original image and startup, even after the active release advances.
func withRetainedMosquittoBundles(base governedWorkload, owner selectedPaaSRuntimeComponent, released map[string][]string, current func([]byte) (WorkloadBundleDescriptor, error)) func([]byte) (WorkloadBundleDescriptor, error) {
	retained := base
	retained.release, retained.imageRef, retained.imageDigest = mosquittoV2Release, mosquittoV2ImageRef, mosquittoV2ImageDigest
	retained.apiVersion, retained.earlierAPIVersion = mosquittoWorkloadAPIVersion, mosquittoV2APIVersion
	retained.rendered = func(bundle *selectedPaaSWorkloadBundle, components []selectedPaaSRuntimeComponent, path string) error {
		if len(components) != 1 || components[0].ID != owner.ID ||
			components[0].Image != (selectedPaaSRuntimeImage{Ref: mosquittoV2ImageRef, Digest: mosquittoV2ImageDigest}) {
			return fail(ErrInvalidPlan, path+".components", "unknown retained broker release")
		}
		c := &components[0]
		command, err := pinnedStringListReadOnly(mosquittoV2CommandJSON)
		if err != nil {
			return err
		}
		limits := &selectedPaaSRuntimeLimits{MemoryLimit: "128m", MemoryReservation: "32m"}
		if bundle.APIVersion == mosquittoV2APIVersion {
			if len(bundle.ComputeProfile) != 0 {
				return fail(ErrInvalidPlan, path+".computeProfile", "v2 cannot carry a compute profile")
			}
		} else {
			// #2093 restored the original startup before #2096 corrected
			// the profile descriptions. The older startup was never used
			// with a profile from the corrected catalog.
			history := released
			oldStartup := !exactStringList(c.Command, command)
			if oldStartup {
				history = nil
			}
			var reservedBytes int64
			limits, reservedBytes, err = catalogProfileLimits(bundle.ComputeProfile, mosquittoWorkloadModuleID, mosquittoRetainedV3Profiles(), history)
			if err != nil {
				return wrap(ErrInvalidPlan, path+".computeProfile", "validate retained broker profile", err)
			}
			if oldStartup {
				command, err = mosquittoRetainedV3Command(reservedBytes)
			}
		}
		if err != nil || c.Resources == nil || *c.Resources != *limits || !exactStringList(c.Command, command) {
			return fail(ErrInvalidPlan, path+".components", "retained broker differs from its frozen recipe")
		}
		// Restore only the checked historical fields on the comparison
		// copy. The module still validates every other right and binding.
		defaults := *owner.Resources
		c.Image, c.Resources, c.Command = owner.Image, &defaults, owner.Command
		bundle.ComputeProfile = nil
		return base.rendered(bundle, components, path)
	}
	return func(data []byte) (WorkloadBundleDescriptor, error) {
		descriptor, err := current(data)
		if err != nil {
			if prior, priorErr := retained.parse(data); priorErr == nil {
				return prior, nil
			}
		}
		return descriptor, err
	}
}
