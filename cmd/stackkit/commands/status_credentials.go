package commands

import (
	"slices"

	"github.com/kombifyio/stackkits/internal/architecturev2"
	"github.com/kombifyio/stackkits/internal/generationartifact"
	"github.com/kombifyio/stackkits/internal/runtimeexecutor/nativehost"
)

// Report only local add-ons in the verified Apply. Unavailable custody is
// distinct from both a pending activation and a known active credential.
func (output *architectureV2StatusResult) projectCredentialActivations(applied nativeV2AppliedAuthority) {
	requirements := applied.Plan.ApplyRequirements()
	for _, workload := range requirements.Workloads {
		if !generationartifact.ImmichAddOnUsesIssuedCredential(workload.ModuleRef) || !workloadPlacedOnBinding(requirements, workload.ID, applied.Owner.Binding) ||
			!slices.ContainsFunc(applied.AppliedWorkloads, func(w architecturev2.AppliedWorkloadIdentity) bool { return w.WorkloadRef == workload.ID }) {
			continue
		}
		deployment, readErr := nativeAppliedWorkloadDeployment(applied, workload.ID)
		if readErr != nil {
			output.UnverifiedCredentialActivations = append(output.UnverifiedCredentialActivations, workload.ID)
			continue
		}
		slot, readErr := nativehost.ImmichAddOnCredential(applied.WorkspaceRoot, deployment)
		if readErr != nil {
			output.UnverifiedCredentialActivations = append(output.UnverifiedCredentialActivations, workload.ID)
			continue
		}
		if slot.Pending() {
			output.PendingCredentialActivations = append(output.PendingCredentialActivations, workload.ID)
		}
	}
}
