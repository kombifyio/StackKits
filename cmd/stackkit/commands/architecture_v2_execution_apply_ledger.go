package commands

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/kombifyio/stackkits/contracts/runtimeapply"
	"github.com/kombifyio/stackkits/internal/applyledger"
	"github.com/kombifyio/stackkits/internal/applyoutcome"
	"github.com/kombifyio/stackkits/internal/architecturev2"
	"github.com/kombifyio/stackkits/internal/generationartifact"
	"github.com/kombifyio/stackkits/internal/localevidence"
	"github.com/kombifyio/stackkits/internal/resolvedplan"
	"github.com/kombifyio/stackkits/internal/runtimeexecutor/opentofu"
	"github.com/kombifyio/stackkits/internal/runtimeobservation"
	"github.com/kombifyio/stackkits/internal/runtimeprofile"
	"path/filepath"
	"slices"
	"time"
)

// reportApplyLedger persists and emits one per-unit Apply account through the
// same path whether the host was blocked or execution stopped part-way.
func reportApplyLedger(workspace string, options architectureV2ExecutionCLIOptions, ledger applyledger.Ledger) {
	ledger = scopeApplyLedger(options, ledger)
	persistApplyLedger(workspace, ledger)
	if options.applySink != nil {
		_ = options.applySink(architectureV2ApplyCommandResult{
			SchemaVersion: "stackkit.apply-result/v2", Status: string(ledger.Overall),
			Observations: []runtimeobservation.Observation{}, EvidenceLinks: []runtimeobservation.EvidenceLink{},
			Outcomes: &ledger,
		})
		return
	}
	printApplyLedger(ledger)
}

// scopeApplyLedger records another host's runtime targets as out_of_scope
// in a host-scoped Apply instead of reporting them skipped or applied.
func scopeApplyLedger(options architectureV2ExecutionCLIOptions, ledger applyledger.Ledger) applyledger.Ledger {
	if options.executionScope == nil {
		return ledger
	}
	scope := options.executionScope
	return applyledger.WithExecutionScope(ledger, func(subject applyledger.Subject) bool {
		return architectureV2ScopeIncludesSubject(scope, subject.RuntimeOwnerRef, subject.SiteRef, subject.NodeRef)
	})
}

// reportApplyLedgerForFailure emits the per-unit account of a partial Apply
// through the machine-readable sink, and prints it for a human otherwise.
//
// It never replaces the returned error: the command still fails. What changes
// is that the caller learns which units are running on the host.
func reportApplyLedgerForFailure(
	workspace string,
	options architectureV2ExecutionCLIOptions,
	plan generationartifact.VerifiedPlan,
	cause error,
	observedAt time.Time,
) *applyledger.Ledger {
	var reconcile *architecturev2.ProductApplyReconcileRequiredError
	if !errors.As(cause, &reconcile) {
		return nil
	}
	steps := make([]applyledger.StepOutcome, 0)
	operationID := ""
	for _, operation := range reconcile.Operations() {
		if operationID == "" {
			operationID = operation.Operation.OperationID
		}
		states := make(map[string]runtimeapply.StepSnapshot, len(operation.Snapshot.Steps))
		for _, state := range operation.Snapshot.Steps {
			states[state.StepID] = state
		}
		for _, step := range operation.Operation.Steps {
			if state, recorded := states[step.ID]; recorded {
				steps = append(steps, applyledger.StepOutcome{Step: step, State: state})
			}
		}
	}
	ledger := applyledger.FromJournal(
		plan.ApplyRequirements(), steps, plan.Binding().PlanHash, operationID, cause.Error(), observedAt,
	)
	ledger = applyledger.WithDegradedUnits(ledger, applyoutcome.DegradedUnits(cause))
	reportApplyLedger(workspace, options, ledger)
	return &ledger
}

// printApplyLedger renders the per-unit account for a human operator.
func printApplyLedger(ledger applyledger.Ledger) {
	if humanOutputSuppressed() {
		return
	}
	printInfo("Apply outcome: %s (%d applied, %d failed, %d not attempted)",
		ledger.Overall, ledger.Summary.Applied, ledger.Summary.Failed, ledger.Summary.Skipped+ledger.Summary.Unverified)
	for _, unit := range ledger.Units {
		label := unit.Subject.WorkloadRef
		if label == "" {
			label = unit.Subject.RequirementID
		}
		switch unit.Outcome {
		case applyledger.OutcomeApplied:
			printSuccess("  %s: applied", label)
		case applyledger.OutcomeDegraded:
			if unit.Failure == nil {
				printWarning("  %s: %s", label, unit.Outcome)
				continue
			}
			printWarning("  %s: degraded (%s)", label, unit.Failure.Class)
			for _, guidance := range unit.Failure.Remediation {
				printInfo("      %s", guidance)
			}
		case applyledger.OutcomeFailed:
			detail := string(unit.Outcome)
			if unit.Failure != nil {
				detail = unit.Failure.Class
			}
			printError("  %s: failed (%s)", label, detail)
			if unit.Failure != nil {
				for _, guidance := range unit.Failure.Remediation {
					printInfo("      %s", guidance)
				}
			}
		case applyledger.OutcomeOutOfScope:
			printInfo("  %s: the server %s/%s applies it", label, unit.Subject.SiteRef, unit.Subject.NodeRef)
		default:
			printWarning("  %s: %s", label, unit.Outcome)
		}
	}
	for _, global := range ledger.GlobalOutcomes {
		detail := string(global.Outcome)
		if global.Failure != nil && global.Failure.Class != "" {
			detail = global.Failure.Class
		}
		printWarning("  %s (global): %s", global.Scope, detail)
		if global.Failure != nil {
			for _, guidance := range global.Failure.Remediation {
				printInfo("      %s", guidance)
			}
		}
	}
	if ledger.Next != nil && ledger.Next.Command != "" {
		printInfo("  Continue with: %s", ledger.Next.Command)
	}
}

// Resolve destinations from the verified local runtime requirements and the
// same owner metadata used by production registration. Generated filenames and
// ambient root discovery cannot select owners for an ordinary Product Apply.
func architectureV2SelectedLocalGenericApplyRoots(plan generationartifact.VerifiedPlan, local localevidence.LocalBinding) ([]string, error) {
	roots := map[string]bool{}
	for _, target := range plan.ApplyRequirements().RuntimeInstances {
		if !slices.Contains(target.SiteRefs, local.SiteRef) || !slices.Contains(target.NodeRefs, local.NodeRef) {
			continue
		}
		add := func(root string, pathErr error) error {
			if pathErr != nil {
				return pathErr
			}
			if len(target.SiteRefs) != 1 || len(target.NodeRefs) != 1 {
				return fmt.Errorf("Apply runtime %s has ambiguous local destination authority", target.ID)
			}
			roots[root] = true
			return nil
		}
		if target.RuntimeAdapter != nil {
			// This is the existing ordinary operations owner registration, not
			// an adapter capability that platform owners may also implement.
			if target.RuntimeAdapter.ID == architectureV2StandaloneApplicationAdapterRef && target.RuntimeAdapter.ModuleRef == architectureV2StandaloneApplicationAdapterModuleRef && target.WorkloadRef != "" {
				if err := add(opentofu.WorkloadRootRelativePath("stackkit-" + target.WorkloadRef + "-" + local.NodeRef)); err != nil {
					return nil, err
				}
			}
			continue
		}
		for _, binding := range opentofu.DefaultModuleBindings() {
			if target.OwnerKind == "module" && target.OwnerRef == binding.ModuleRef && target.ModuleRef == binding.ModuleRef && target.ProviderRef == binding.ProviderRef && target.WorkloadRef == binding.WorkloadRef && target.RuntimeKind == "container" && target.RuntimeDelivery == "stackkit" && target.RuntimeEngine == "docker" && (target.UnitRef == opentofu.UnitRef || target.UnitRef == opentofu.TerramateUnitRef) {
				if err := add(opentofu.RootRelativePath(binding.RuntimeDir)); err != nil {
					return nil, err
				}
			}
		}
		selector := architecturev2.ProductRuntimeOwnerSelector{OwnerKind: target.OwnerKind, OwnerRef: target.OwnerRef, ProviderRef: target.ProviderRef, ModuleRef: target.ModuleRef, UnitRef: target.UnitRef, RuntimeKind: target.RuntimeKind, RuntimeDelivery: target.RuntimeDelivery, RuntimeEngine: target.RuntimeEngine, WorkloadRef: target.WorkloadRef}
		for _, owner := range architecturev2.ProductStaticRuntimeOwnerCatalog() {
			if owner.Selector != selector {
				continue
			}
			// These production registrations wrap their native operations in
			// WithProductOpenTofuContractRoot.
			switch owner.ID {
			case architecturev2.ProductRuntimeOwnerCloudPublicEdge, architecturev2.ProductRuntimeOwnerBridgeOriginMTLS, architecturev2.ProductRuntimeOwnerFederationLink, architecturev2.ProductRuntimeOwnerBridgePublication, architecturev2.ProductRuntimeOwnerFederationControlAgent:
				if err := add(opentofu.ModuleRootRelativePath(target.ModuleRef)); err != nil {
					return nil, err
				}
			}
		}
	}
	result := make([]string, 0, len(roots))
	for root := range roots {
		result = append(result, root)
	}
	slices.Sort(result)
	return result, nil
}

// publishRILAppliedProfile creates a root assertion only from the same durable,
// authenticated result and control files that Product Apply just completed.
func (g architectureV2ExecutionGate) publishRILAppliedProfile(wd string, options architectureV2ExecutionCLIOptions, plan resolvedplan.ResolvedPlan, persisted generationartifact.VerifiedPlan, manifest generationartifact.ArtifactManifest, receipt generationartifact.GenerationReceipt, result architecturev2.VerifiedApplyResult, applied architectureV2PersistedApplyResult, planPath, manifestPath, receiptPath string) error {
	profileValue := ""
	if value, ok := plan["dataProfile"]; ok {
		var valid bool
		profileValue, valid = value.(string)
		if !valid || profileValue == "" {
			return errors.New("invalid applied data profile")
		}
	}
	profile, err := runtimeprofile.Parse(profileValue)
	if err != nil {
		return err
	}
	if profile.FullLocal() {
		return nil
	}
	if value, ok := plan["loc"]; ok {
		loc, valid := value.(string)
		if !valid || loc != "hosted" {
			return nil
		}
	}
	if value, ok := plan["edition"]; ok {
		edition, valid := value.(string)
		if !valid || (edition != "selfhost-oss" && edition != "saas-standalone" && edition != "saas-embedded" && edition != "preview") {
			return nil
		}
	}
	workspace, err := filepath.Abs(wd)
	if err != nil {
		return err
	}
	workspace = filepath.Clean(workspace)
	paths := []string{planPath, manifestPath, receiptPath, filepath.Join(workspace, filepath.FromSlash(applied.ResultPath)), filepath.Join(workspace, filepath.FromSlash(applied.OwnerReceiptPath))}
	expiresAt := ""
	if localKind := localReceiptKindForRIL(applied.OwnerReceiptPath, workspace); localKind == "member" {
		paths = append(paths, filepath.Join(workspace, ".stackkit/custody/member.json"), filepath.Join(workspace, ".stackkit/custody/member-evidence-key.json"), filepath.Join(workspace, ".stackkit/custody/member-evidence-certificate.json"))
	} else {
		paths = append(paths, filepath.Join(workspace, ".stackkit/custody/owner.json"), filepath.Join(workspace, ".stackkit/custody/owner-key.json"))
	}
	raw := make([][]byte, len(paths))
	for i := range paths {
		paths[i], err = filepath.Abs(paths[i])
		if err != nil {
			return err
		}
		paths[i] = filepath.Clean(paths[i])
		raw[i], err = runtimeprofile.ReadRILEvidence(workspace, paths[i])
		if err != nil {
			return err
		}
	}
	manifestBytes, err := manifest.MarshalCanonical()
	if err != nil {
		return err
	}
	receiptBytes, err := receipt.MarshalCanonical()
	if err != nil {
		return err
	}
	if !bytes.Equal(raw[0], persisted.Canonical()) || !bytes.Equal(raw[1], manifestBytes) || !bytes.Equal(raw[2], receiptBytes) {
		return errors.New("RIL plan or generation evidence changed")
	}
	if g.newVerifyAuthority == nil {
		return errors.New("RIL result verifier unavailable")
	}
	authority, err := g.newVerifyAuthority(wd, options)
	if err != nil {
		return err
	}
	if closer, ok := authority.(interface{ Close() error }); ok {
		defer closer.Close()
	}
	verifier, ok := authority.(architectureV2ProductVerifyAuthority)
	if !ok {
		return errors.New("RIL result verifier unavailable")
	}
	verified, err := verifier.VerifyProductApplyResult(architecturev2.ProductApplyResultVerificationInput{Plan: persisted, Manifest: manifest, Receipt: receipt, Versions: g.versions, Result: raw[3]})
	if err != nil {
		return err
	}
	if verified.ResultHash() != result.ResultHash() || verified.Summary().PlanHash != persisted.Binding().PlanHash {
		return errors.New("RIL applied result binding mismatch")
	}
	if len(paths) == 8 {
		var certificate struct {
			ValidUntil time.Time `json:"validUntil"`
		}
		if err = json.Unmarshal(raw[7], &certificate); err != nil || certificate.ValidUntil.IsZero() {
			return errors.New("invalid RIL member certificate expiry")
		}
		expiresAt = certificate.ValidUntil.Format(time.RFC3339Nano)
	}
	if err = verifyOwnerApplyResultReceipt(workspace, raw[3], raw[4], verified.ResultHash()); err != nil {
		return err
	}
	return runtimeprofile.PublishRILAuthority(workspace, persisted.Binding().PlanHash, verified.ResultHash(), expiresAt, paths, raw)
}

// Identify custody before reading its complete trust chain; receipt verification
// below still decides whether the claimed kind is authentic.
func localReceiptKindForRIL(receiptPath, workspace string) string {
	raw, err := runtimeprofile.ReadRILEvidence(workspace, filepath.Join(workspace, filepath.FromSlash(receiptPath)))
	if err != nil {
		return ""
	}
	var v struct {
		Kind string `json:"kind"`
	}
	if json.Unmarshal(raw, &v) == nil && v.Kind == memberApplyResultReceiptKind {
		return "member"
	}
	return "owner"
}
