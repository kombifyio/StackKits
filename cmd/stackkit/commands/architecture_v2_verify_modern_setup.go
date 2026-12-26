package commands

import (
	"context"
	"errors"
	"time"

	"github.com/kombifyio/stackkits/contracts/runtimeexecutor"
	"github.com/kombifyio/stackkits/internal/generationartifact"
)

// verifyArchitectureV2LocalOwnerSetupState is the owner-bound Verify for
// application setup (`stackkit setup <workload>`, `retry-appsetup`, and
// automatic post-Apply owner setup). On the Home node of a Modern Homelab it
// verifies Home's owner custody and Basement runtime/PocketID owner binding
// (and live Home state on the Home-scoped plan when offline is false); the
// Cloud member has no local owner binding and stays refused. Every other plan
// goes through verifyArchitectureV2LocalState unchanged.
func verifyArchitectureV2LocalOwnerSetupState(
	ctx context.Context,
	workspaceRoot string,
	plan generationartifact.VerifiedPlan,
	manifest generationartifact.ArtifactManifest,
	offline bool,
	appliedRequests ...runtimeexecutor.ExecutionRequest,
) (architectureV2OwnerVerifySummary, *architectureV2RuntimeVerifySummary, error) {
	if !architectureV2ModernPlan(plan) {
		return verifyArchitectureV2LocalState(ctx, workspaceRoot, plan, manifest, offline, appliedRequests...)
	}
	if len(appliedRequests) > 1 {
		return architectureV2OwnerVerifySummary{}, nil, errors.New("local Architecture v2 Verify accepts at most one applied runtime request")
	}
	var appliedRequest runtimeexecutor.ExecutionRequest
	if len(appliedRequests) == 1 {
		appliedRequest = appliedRequests[0]
	}
	local, err := loadArchitectureV2LocalExecution(workspaceRoot, time.Now())
	if err != nil {
		return architectureV2OwnerVerifySummary{}, nil, localApplyCustodyError(err)
	}
	if local.member != nil {
		return architectureV2OwnerVerifySummary{}, nil, modernLocalLifecycleRefusal(workspaceRoot)
	}
	ownerSummary, localBinding, err := verifyArchitectureV2OwnerCustody(workspaceRoot)
	if err != nil {
		return architectureV2OwnerVerifySummary{}, nil, err
	}
	scoped, err := local.scopedPlan(plan)
	if err != nil {
		return architectureV2OwnerVerifySummary{}, nil, err
	}
	return verifyArchitectureV2LocalBasementState(ctx, workspaceRoot, scoped, manifest, appliedRequest, ownerSummary, localBinding, offline)
}
