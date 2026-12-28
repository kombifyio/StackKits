package architecturev2renderer

import (
	"slices"

	"github.com/kombifyio/stackkits/internal/engine"
)

// Governed Linux host kernel device capabilities required by ephemeral Dev
// test emulators.
const (
	HostKernelCapabilityKVM           = "kvm"
	HostKernelCapabilityAndroidBinder = "android-binder"
	HostKernelCapabilityTun           = "tun"
)

// validateHostKernelCapabilities accepts a component's hostKernelCapabilities
// only when it matches the single-source engine trait table exactly, and
// refuses a governed emulator component without it.
func validateHostKernelCapabilities(moduleRef string, component selectedPaaSRuntimeComponent, path string) error {
	required := engine.RequiredHostKernelCapabilities(moduleRef, component.ID)
	switch {
	case len(component.HostKernelCapabilities) == 0 && len(required) == 0:
		return nil
	case len(required) == 0:
		return fail(ErrInvalidPlan, path+".hostKernelCapabilities", "host kernel capabilities are admitted only for governed ephemeral test-emulator components")
	case !slices.Equal(component.HostKernelCapabilities, required):
		return fail(ErrInvalidPlan, path+".hostKernelCapabilities", "%s requires exact Linux host kernel capabilities %v", component.ID, required)
	}
	return nil
}
