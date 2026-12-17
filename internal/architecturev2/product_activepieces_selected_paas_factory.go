package architecturev2

import "github.com/kombifyio/stackkits/internal/runtimeexecutor/nativehost"

// NewProductActivepiecesSelectedPaaSRegistration binds the MIT-core Activepieces
// visual workflow alternative to the shared selected application executor.
func NewProductActivepiecesSelectedPaaSRegistration(version, adapter, module string, operations nativehost.SelectedPaaSWorkloadOperations) (ProductRuntimeOwnerRegistration, error) {
	return newProductApplicationSelectedPaaSRegistration(nativehost.SelectedPaaSApplicationActivepieces, version, adapter, module, operations)
}
