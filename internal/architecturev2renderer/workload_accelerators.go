package architecturev2renderer

import (
	"slices"

	"github.com/kombifyio/stackkits/internal/engine"
)

// selectedPaaSAccelerator is the GPU grant carried by one bundle component.
type selectedPaaSAccelerator struct {
	Profile string `json:"profile"`
	Vendor  string `json:"vendor"`
	Access  string `json:"access"`
}

// ApplicationDeliveryAccelerator is the validated GPU grant of a component.
type ApplicationDeliveryAccelerator struct {
	Profile string
	Vendor  string
	// Access is "cdi" (NVIDIA, device nvidia.com/gpu=all) or
	// "rocm-device-nodes" (AMD, /dev/kfd and /dev/dri).
	Access string
}

// applyModuleAccelerator grants the selected profile to exactly the governed
// components admitted by the single-source engine trait table and swaps in a
// declared image variant. Catalog components never carry a grant themselves.
func applyModuleAccelerator(moduleRef string, components []selectedPaaSRuntimeComponent, accelerator ModuleAccelerator, path string) ([]selectedPaaSRuntimeComponent, error) {
	for _, component := range accelerator.Components {
		if !engine.TraitAdmitted(engine.TraitAccelerator, moduleRef, component) {
			return nil, fail(ErrInvalidPlan, path, "accelerator profile %q grants a GPU to %q, which is not a governed accelerator component", accelerator.Profile, component)
		}
	}
	result := slices.Clone(components)
	granted := 0
	for index := range result {
		if result[index].Accelerator != nil {
			return nil, fail(ErrInvalidPlan, path, "catalog components never declare an accelerator grant")
		}
		if !slices.Contains(accelerator.Components, result[index].ID) {
			continue
		}
		result[index].Accelerator = &selectedPaaSAccelerator{Profile: accelerator.Profile, Vendor: accelerator.Vendor, Access: accelerator.Access}
		if image, ok := accelerator.Images[result[index].ID]; ok {
			result[index].Image.Ref, result[index].Image.Digest = image.Ref, image.Digest
		}
		granted++
	}
	if granted != len(accelerator.Components) {
		return nil, fail(ErrInvalidPlan, path, "accelerator profile %q names a component the module does not run", accelerator.Profile)
	}
	return result, nil
}

// parseAccelerator validates the GPU grant a rendered bundle carries.
func parseAccelerator(component selectedPaaSRuntimeComponent, moduleRef, path string) (*ApplicationDeliveryAccelerator, error) {
	grant := component.Accelerator
	if grant == nil {
		return nil, nil
	}
	if !engine.TraitAdmitted(engine.TraitAccelerator, moduleRef, component.ID) || grant.Profile == "" ||
		!((grant.Vendor == "nvidia" && grant.Access == "cdi") || (grant.Vendor == "amd" && grant.Access == "rocm-device-nodes")) {
		return nil, fail(ErrInvalidPlan, path+".accelerator", "a GPU is granted only to a governed component through its vendor's container access")
	}
	return &ApplicationDeliveryAccelerator{Profile: grant.Profile, Vendor: grant.Vendor, Access: grant.Access}, nil
}
