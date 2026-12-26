package commands

import (
	"context"
	"errors"
	"fmt"
	"github.com/kombifyio/stackkits/contracts/runtimeexecutor"
	"github.com/kombifyio/stackkits/internal/architecturev2"
	"github.com/kombifyio/stackkits/internal/confinedfs"
	"github.com/kombifyio/stackkits/internal/generationartifact"
	"github.com/kombifyio/stackkits/internal/localevidence"
	"github.com/kombifyio/stackkits/internal/workloadremoval"
	"os"
	"strings"
	"time"
)

// printStackKitsMCPAccess tells the owner where the Core's MCP endpoint and
// its apply-minted token are. It prints the token's location, never its value.
func printStackKitsMCPAccess(wd string, access *accessSummary) {
	tokenPath, err := localevidence.StackKitServerMCPTokenPath(wd)
	if err != nil {
		return
	}
	if _, err := os.Stat(tokenPath); err != nil {
		return
	}
	endpoint := "POST /mcp on the base host"
	if access != nil && strings.TrimSpace(access.HubURL) != "" {
		endpoint = strings.TrimRight(access.HubURL, "/") + "/mcp"
	}
	printInfo("StackKits MCP: %s (send the token from %s as 'Authorization: Bearer <token>')", endpoint, tokenPath)
}

func (g architectureV2ExecutionGate) removeV2Workload(
	wd string,
	options architectureV2ExecutionCLIOptions,
	authority architectureV2ExecutionAuthority,
	plan generationartifact.VerifiedPlan,
	manifest generationartifact.ArtifactManifest,
	receipt generationartifact.GenerationReceipt,
	transaction *confinedfs.Transaction,
) error {
	workloadRef := strings.TrimSpace(options.workloadRef)
	if transaction == nil {
		return errors.New("architecture v2 workload removal requires the held lifecycle transaction")
	}
	verifyAuthority, ok := authority.(architectureV2ProductVerifyAuthority)
	if !ok {
		return errors.New("architecture v2 workload removal requires Product Apply verification authority")
	}
	applied, err := readCurrentArchitectureV2ApplyResult(
		wd,
		plan.Binding(),
		func(data []byte) (architecturev2.VerifiedApplyResult, error) {
			return verifyAuthority.VerifyProductApplyResult(architecturev2.ProductApplyResultVerificationInput{
				Plan: plan, Manifest: manifest, Receipt: receipt, Versions: g.versions, Result: data,
			})
		},
	)
	if err != nil {
		if workloadRef != "" {
			return fmt.Errorf("verify current Product Apply before workload removal: %w", err)
		}
		return removeLabeledDockerResources(wd, options.context, err)
	}
	if workloadRef != "" {
		now := time.Now
		if g.now != nil {
			now = g.now
		}
		member, err := verifyMemberRemovalGrant(wd, options, applied.Summary().AppliedAt, now().UTC())
		if err != nil {
			return err
		}
		options.memberGranted = member
	}
	if len(options.workloadRefs) > 0 {
		prepared := make([]preparedArchitectureV2WorkloadRemoval, 0, len(options.workloadRefs))
		for _, ref := range options.workloadRefs {
			one := options
			one.workloadRef, one.workloadRefs = ref, nil
			ready, err := g.prepareAppliedV2WorkloadRemoval(wd, one, authority, plan, applied)
			if err != nil {
				return fmt.Errorf("preflight selected use-case workload %s before any removal: %w", ref, err)
			}
			prepared = append(prepared, ready)
		}
		for index, ref := range options.workloadRefs {
			one := options
			one.workloadRef, one.workloadRefs = ref, nil
			ready := prepared[index]
			if err := g.executeNativeWorkloadRemoval(wd, one, plan, transaction, ready.rootRequest, ready.placement, ready.configured); err != nil {
				return fmt.Errorf("remove selected use-case workload %s: %w", ref, err)
			}
		}
		return nil
	}
	if workloadRef == "" {
		if options.removalJSON || options.removalEvidenceJSON {
			return errors.New("architecture v2 whole-deployment remove cannot emit --json or --terminal-evidence-json; pass --workload for one result")
		}
		refs := orderedRemovalWorkloadRefs(applied.Summary().AppliedWorkloads)
		if len(refs) == 0 {
			return removeLabeledDockerResources(wd, options.context, errors.New("applied result has no workloads"))
		}
		for _, ref := range refs {
			one := options
			one.workloadRef = ref
			printInfo("Removing workload %s", ref)
			if removeErr := g.removeOneAppliedV2Workload(wd, one, authority, plan, transaction, applied); removeErr != nil {
				return fmt.Errorf("remove workload %s: %w", ref, removeErr)
			}
		}
		return nil
	}
	return g.removeOneAppliedV2Workload(wd, options, authority, plan, transaction, applied)
}

func removeLabeledDockerResources(wd string, ctx context.Context, reason error) error {
	printWarning("No verified Product Apply evidence in %s (%v); removing Docker resources labeled by StackKits", wd, reason)
	if ctx == nil {
		ctx = context.Background()
	}
	if err := dockerFallbackCleanup(ctx, false, false); err != nil {
		return fmt.Errorf("remove labeled Docker resources: %w", err)
	}
	cleanupFiles(wd, false)
	removeCoreMCPCredentials(wd)
	printSuccess("Removed labeled Docker resources in %s", wd)
	return nil
}

func orderedRemovalWorkloadRefs(workloads []architecturev2.AppliedWorkloadIdentity) []string {
	seen := map[string]bool{}
	refs := make([]string, 0, len(workloads))
	for i := len(workloads) - 1; i >= 0; i-- {
		ref := strings.TrimSpace(workloads[i].WorkloadRef)
		if ref == "" || seen[ref] {
			continue
		}
		seen[ref] = true
		refs = append(refs, ref)
	}
	return refs
}

func (g architectureV2ExecutionGate) removeOneAppliedV2Workload(
	wd string,
	options architectureV2ExecutionCLIOptions,
	authority architectureV2ExecutionAuthority,
	plan generationartifact.VerifiedPlan,
	transaction *confinedfs.Transaction,
	applied architecturev2.VerifiedApplyResult,
) error {
	ready, err := g.prepareAppliedV2WorkloadRemoval(wd, options, authority, plan, applied)
	if errors.Is(err, errNoLocalWorkloadPlacement) {
		if absent, absentErr := reportMemberWorkloadAbsent(wd, options); absent || absentErr != nil {
			return absentErr
		}
	}
	if err != nil {
		return err
	}
	return g.executeNativeWorkloadRemoval(wd, options, plan, transaction, ready.rootRequest, ready.placement, ready.configured)
}

type preparedArchitectureV2WorkloadRemoval struct {
	rootRequest runtimeexecutor.ExecutionRequest
	placement   workloadremoval.AppliedPlacement
	configured  *architectureV2ConfiguredStandardRuntime
}

func (g architectureV2ExecutionGate) prepareAppliedV2WorkloadRemoval(wd string, options architectureV2ExecutionCLIOptions, authority architectureV2ExecutionAuthority, plan generationartifact.VerifiedPlan, applied architecturev2.VerifiedApplyResult) (preparedArchitectureV2WorkloadRemoval, error) {
	var ready preparedArchitectureV2WorkloadRemoval
	workloadRef := strings.TrimSpace(options.workloadRef)
	if workloadRef == "" {
		return ready, errors.New("architecture v2 remove requires one exact ResolvedPlan workload ref")
	}
	sharedRequestDigest, err := architectureV2SharedRequestDigest(applied)
	if err != nil {
		return ready, err
	}
	if sharedRequestDigest == "" {
		return ready, errors.New("current Product Apply result has no sealed runtime request custody")
	}
	custody, ok := authority.(architectureV2AppliedRuntimeCustody)
	if !ok {
		return ready, errors.New("architecture v2 workload removal requires applied runtime request custody")
	}
	ctx := options.context
	if ctx == nil {
		ctx = context.Background()
	}
	rootRequest, err := custody.LoadAppliedRuntimeRequest(ctx, sharedRequestDigest)
	if err != nil {
		return ready, err
	}
	configured, _, err := architectureV2ConfiguredStandardRuntimeFromInventory(options)
	if err != nil {
		return ready, err
	}
	var placement workloadremoval.AppliedPlacement
	if workloadRef == "marketplace" {
		placement, err = appliedMarketplaceRemovalPlacement(applied, rootRequest, options)
	} else {
		placement, err = appliedWorkloadRemovalPlacement(applied, rootRequest.RequestDigest, workloadRef, options)
	}
	if err != nil {
		return ready, err
	}
	if _, err := validateNativeWorkloadRemovalTarget(wd, options, plan, rootRequest, placement, configured); err != nil {
		return ready, err
	}
	return preparedArchitectureV2WorkloadRemoval{rootRequest: rootRequest, placement: placement, configured: configured}, nil
}
