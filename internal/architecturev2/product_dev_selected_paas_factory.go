package architecturev2

import "github.com/kombifyio/stackkits/internal/runtimeexecutor/nativehost"

func NewProductOpenCodeSelectedPaaSRegistration(version, adapter, module string, operations nativehost.SelectedPaaSWorkloadOperations) (ProductRuntimeOwnerRegistration, error) {
	return newProductApplicationSelectedPaaSRegistration(nativehost.SelectedPaaSApplicationOpenCode, version, adapter, module, operations)
}

func NewProductWoodpeckerSelectedPaaSRegistration(version, adapter, module string, operations nativehost.SelectedPaaSWorkloadOperations) (ProductRuntimeOwnerRegistration, error) {
	return newProductApplicationSelectedPaaSRegistration(nativehost.SelectedPaaSApplicationWoodpecker, version, adapter, module, operations)
}

func NewProductForgejoRunnerSelectedPaaSRegistration(version, adapter, module string, operations nativehost.SelectedPaaSWorkloadOperations) (ProductRuntimeOwnerRegistration, error) {
	return newProductApplicationSelectedPaaSRegistration(nativehost.SelectedPaaSApplicationForgejoRunner, version, adapter, module, operations)
}

func NewProductRedroidSelectedPaaSRegistration(version, adapter, module string, operations nativehost.SelectedPaaSWorkloadOperations) (ProductRuntimeOwnerRegistration, error) {
	return newProductApplicationSelectedPaaSRegistration(nativehost.SelectedPaaSApplicationRedroid, version, adapter, module, operations)
}

func NewProductDockurWindowsSelectedPaaSRegistration(version, adapter, module string, operations nativehost.SelectedPaaSWorkloadOperations) (ProductRuntimeOwnerRegistration, error) {
	return newProductApplicationSelectedPaaSRegistration(nativehost.SelectedPaaSApplicationDockurWindows, version, adapter, module, operations)
}

func NewProductBrowserlessSelectedPaaSRegistration(version, adapter, module string, operations nativehost.SelectedPaaSWorkloadOperations) (ProductRuntimeOwnerRegistration, error) {
	return newProductApplicationSelectedPaaSRegistration(nativehost.SelectedPaaSApplicationBrowserless, version, adapter, module, operations)
}
