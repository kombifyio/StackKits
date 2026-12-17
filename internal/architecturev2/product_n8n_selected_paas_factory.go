package architecturev2

import "github.com/kombifyio/stackkits/internal/runtimeexecutor/nativehost"

// NewProductN8nSelectedPaaSRegistration binds the owner-operated n8n visual
// workflow workload to the shared selected application executor.
func NewProductN8nSelectedPaaSRegistration(version, adapter, module string, operations nativehost.SelectedPaaSWorkloadOperations) (ProductRuntimeOwnerRegistration, error) {
	return newProductApplicationSelectedPaaSRegistration(nativehost.SelectedPaaSApplicationN8n, version, adapter, module, operations)
}
