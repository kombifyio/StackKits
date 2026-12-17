package architecturev2renderer

import "slices"

// Governed Linux host kernel device capabilities required by ephemeral Dev
// test emulators.
const (
	HostKernelCapabilityKVM           = "kvm"
	HostKernelCapabilityAndroidBinder = "android-binder"
	HostKernelCapabilityTun           = "tun"
)

// governedHostKernelCapabilities lists the only module components that may
// request direct Linux host kernel device interfaces (/dev/kvm, Android
// binder/ashmem). Renderers refuse any undeclared or partial declaration.
var governedHostKernelCapabilities = map[string]struct {
	component    string
	capabilities []string
}{
	redroidWorkloadModuleID:       {component: "redroid", capabilities: []string{HostKernelCapabilityKVM, HostKernelCapabilityAndroidBinder}},
	dockurWindowsWorkloadModuleID: {component: "dockur-windows", capabilities: []string{HostKernelCapabilityKVM, HostKernelCapabilityTun}},
}

// validateHostKernelCapabilities accepts a component's hostKernelCapabilities
// only when it matches the governed declaration of its module exactly, and
// refuses a governed emulator component without it.
func validateHostKernelCapabilities(moduleRef string, component selectedPaaSRuntimeComponent, path string) error {
	rights, governed := governedHostKernelCapabilities[moduleRef]
	governed = governed && rights.component == component.ID
	switch {
	case len(component.HostKernelCapabilities) == 0 && !governed:
		return nil
	case !governed:
		return fail(ErrInvalidPlan, path+".hostKernelCapabilities", "host kernel capabilities are admitted only for governed ephemeral test-emulator components")
	case !slices.Equal(component.HostKernelCapabilities, rights.capabilities):
		return fail(ErrInvalidPlan, path+".hostKernelCapabilities", "%s requires exact Linux host kernel capabilities %v", component.ID, rights.capabilities)
	}
	return nil
}
