package commands

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"

	"github.com/kombifyio/stackkits/internal/advancedcapability"
	"github.com/kombifyio/stackkits/internal/architecturev2"
	"github.com/kombifyio/stackkits/internal/backuplifecycle"
	"github.com/kombifyio/stackkits/internal/config"
	"github.com/kombifyio/stackkits/internal/confinedfs"
	"github.com/kombifyio/stackkits/internal/generationartifact"
	"github.com/kombifyio/stackkits/internal/lifecyclemutation"
	"github.com/kombifyio/stackkits/internal/localevidence"
	"github.com/kombifyio/stackkits/internal/stackspecintent"
	"github.com/kombifyio/stackkits/internal/workloadremoval"
	"github.com/spf13/cobra"
)

func configureApplicationRelocationCommands() {
	candidate := &cobra.Command{Use: "relocate-candidate", Short: "Author a same-StackSpec placement change that keeps the application and its data", Args: machineAwareNoArgs, RunE: runApplicationRelocationCandidate}
	candidate.Flags().String("node", "", "Destination node in this StackSpec")
	candidate.Flags().StringArray("workload", nil, "Selected application to relocate; repeat for a use case")
	candidate.Flags().String("use-case", "", "Relocate every currently selected member of this catalog use case")
	candidate.Flags().String("output", "", "New relocation candidate StackSpec path")
	target := &cobra.Command{Use: "relocate-target", Short: "Admit a same-StackSpec relocation candidate and issue the receiving-node admission", Args: machineAwareNoArgs, RunE: runApplicationTransferTarget}
	target.Flags().String("identity-file", "", "Existing private receiving age identity (default: a new node-held identity)")
	target.Flags().String("expected-plan-hash", "", "Exact receiving candidate Plan hash")
	target.Flags().String("candidate-spec", "", "Homelab-approved relocation candidate StackSpec to persist and generate")
	target.Flags().String("source-owner", "", "Source Owner the Homelab receive capability names")
	target.Flags().String("expected-spec-hash", "", "Exact current intent the relocation candidate was authored from")
	target.Flags().String("portable-configuration-digest", "", "Canonical digest of the portable application configuration")
	target.Flags().String("inventory", "", "Home receiving from its Cloud server: Inventory whose link binding was issued for the candidate, when the relocation changes the bridge")
	target.Flags().String("capability", "", "Managed node: Homelab capability for this exact receiving admission")
	finish := &cobra.Command{Use: "relocate-finish", Short: "After a verified destination, retire only this node's runtime and adopt the relocation", Args: machineAwareNoArgs, RunE: runApplicationRelocationFinish}
	for _, flag := range []string{"source-receipt", "target-outcome", "target-fingerprint", "candidate-spec", "candidate-output", "inventory"} {
		finish.Flags().String(flag, "", "Exact relocation source-retirement input")
	}
	finish.Flags().String("capability", "", "Homelab capability for this exact runtime retirement")
	finish.Flags().String("member-admission", "", "Cloud member: Home's signed admission of this member under the adopted relocation (fleet admit-member)")
	finish.Flags().StringArray("home-authorization", nil, "Cloud member: Home's signed removal grant for one leaving application (fleet authorize-member-removal); repeat per application")
	finish.Flags().Bool("owner-approve", false, "Approve retiring this node's runtime while the application stays in the shared StackSpec")
	abort := &cobra.Command{Use: "relocate-abort", Short: "Restore the prior placement and hold the destination runtime stopped", Args: machineAwareNoArgs, RunE: runApplicationRelocationAbort}
	for _, flag := range []string{"source-receipt", "source-owner", "source-fingerprint", "transfer-id", "archive-sha256", "expected-plan-hash"} {
		abort.Flags().String(flag, "", "Exact admitted relocation authority")
	}
	abort.Flags().String("candidate-output", "", "New candidate path for the restored placement")
	abort.Flags().String("inventory", "", "Existing local inventory for the restored placement")
	abort.Flags().String("capability", "", "Homelab capability for this exact destination unwind")
	abort.Flags().String("member-admission", "", "Cloud member: Home's signed admission of this member under the prior placement (fleet admit-member)")
	abort.Flags().Bool("owner-approve", false, "Restore the prior placement; the application stays in the shared StackSpec")
	backupCmd.AddCommand(candidate, target, finish, abort)
}

func runApplicationRelocationCandidate(cmd *cobra.Command, _ []string) error {
	node, _ := cmd.Flags().GetString("node")
	outputPath, _ := cmd.Flags().GetString("output")
	useCase, _ := cmd.Flags().GetString("use-case")
	workloads, _ := cmd.Flags().GetStringArray("workload")
	if node == "" || outputPath == "" {
		return errors.New("relocation candidate requires --node and --output")
	}
	if (useCase == "") == (len(workloads) == 0) {
		return errors.New("relocation candidate requires exactly one of --use-case or --workload")
	}
	workspace := getWorkDir()
	specPath, _, _, err := config.NewLoader(workspace).ResolveStackSpecPathForRead(specFile)
	if err != nil {
		return err
	}
	baselineRaw, err := os.ReadFile(specPath) // #nosec G304 -- The operator selects the baseline StackSpec and names a new private candidate file.
	if err != nil {
		return err
	}
	author, err := architecturev2.NewEmbeddedService(architecturev2.StackKitsV2Contract(version))
	if err != nil {
		return err
	}
	current, err := author.ValidateStackSpec(baselineRaw)
	if err != nil {
		return err
	}
	if useCase != "" {
		workloads, err = author.SpecUseCaseWorkloads(current.CanonicalStackSpec, useCase)
		if err != nil {
			return err
		}
	}
	output, err := filepath.Abs(resolvePathFromWorkDir(workspace, outputPath))
	if err != nil {
		return err
	}
	active, err := filepath.Abs(specPath)
	if err != nil {
		return err
	}
	if output == active {
		return errors.New("the relocation candidate must not replace the active StackSpec")
	}
	candidate, err := author.MaterializeApplicationRelocation(current.CanonicalStackSpec, workloads, node)
	if err != nil {
		return err
	}
	moved, err := relocatedWorkloadIDs(current.CanonicalStackSpec, candidate.CanonicalStackSpec)
	if err != nil {
		return err
	}
	slices.Sort(workloads)
	if !slices.Equal(moved, workloads) {
		return errors.New("the relocation candidate did not move exactly the selected applications")
	}
	file, err := os.OpenFile(output, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600) // #nosec G304 -- The operator names a new private candidate file that must not already exist.
	if err != nil {
		return fmt.Errorf("create new relocation candidate: %w", err)
	}
	if _, err = file.Write(append(candidate.CanonicalStackSpec, '\n')); err != nil {
		return errors.Join(err, file.Close())
	}
	if err = file.Close(); err != nil {
		return err
	}
	result := map[string]any{
		"apiVersion": "stackkit.application-relocation-candidate/v1", "previousSpecHash": current.SpecHash,
		"specHash": candidate.SpecHash, "path": output, "destinationNode": node, "workloads": workloads,
		"outcome": "candidate", "runtimeApplied": false,
	}
	return writeCommandResult(cmd, cmd.CommandPath(), result)
}

// proveApplicationRelocation reports the workloads a candidate moves onto
// localNode when, and only when, its bytes are exactly that relocation of the
// baseline. An addition, a removal or any other edit is refused.
func proveApplicationRelocation(baseline, candidate []byte, localNode string) ([]string, error) {
	moved, err := relocatedWorkloadIDs(baseline, candidate)
	if err != nil {
		return nil, err
	}
	if len(moved) == 0 {
		return nil, errors.New("receiving candidate does not relocate an application onto this node")
	}
	author, err := architecturev2.NewEmbeddedService(architecturev2.StackKitsV2Contract(version))
	if err != nil {
		return nil, err
	}
	authored, err := author.MaterializeApplicationRelocation(baseline, moved, localNode)
	if err != nil {
		return nil, err
	}
	checked, err := author.ValidateStackSpec(candidate)
	if err != nil {
		return nil, err
	}
	if !bytes.Equal(authored.CanonicalStackSpec, checked.CanonicalStackSpec) {
		return nil, errors.New("receiving candidate is not the relocation of this StackSpec onto this node")
	}
	return moved, nil
}

func relocatedWorkloadIDs(previous, candidate []byte) ([]string, error) {
	before, err := workloadPlacements(previous)
	if err != nil {
		return nil, err
	}
	after, err := workloadPlacements(candidate)
	if err != nil {
		return nil, err
	}
	if len(before) != len(after) {
		return nil, errors.New("a relocation keeps every application; it does not add or remove one")
	}
	moved := []string{}
	for id, prior := range before {
		next, ok := after[id]
		if !ok {
			return nil, errors.New("a relocation keeps every application; it does not add or remove one")
		}
		if !slices.Equal(prior, next) {
			moved = append(moved, id)
		}
	}
	slices.Sort(moved)
	return moved, nil
}

func workloadPlacements(raw []byte) (map[string][]string, error) {
	var document struct {
		Workloads map[string]struct {
			Placement struct {
				NodeRefs []string `json:"nodeRefs"`
			} `json:"placement"`
		} `json:"workloads"`
	}
	if err := json.Unmarshal(raw, &document); err != nil || document.Workloads == nil {
		return nil, errors.New("relocation candidate lacks its workload placement")
	}
	placements := make(map[string][]string, len(document.Workloads))
	for id, workload := range document.Workloads {
		placements[id] = workload.Placement.NodeRefs
	}
	return placements, nil
}

func sameWorkloadIDs(previous, candidate []byte) bool {
	before, err := workloadPlacements(previous)
	if err != nil {
		return false
	}
	after, err := workloadPlacements(candidate)
	if err != nil || len(before) != len(after) {
		return false
	}
	for id := range before {
		if _, ok := after[id]; !ok {
			return false
		}
	}
	return true
}

func runApplicationRelocationFinish(cmd *cobra.Command, _ []string) error {
	sourcePath, _ := cmd.Flags().GetString("source-receipt")
	outcomePath, _ := cmd.Flags().GetString("target-outcome")
	targetFingerprint, _ := cmd.Flags().GetString("target-fingerprint")
	candidatePath, _ := cmd.Flags().GetString("candidate-spec")
	approved, _ := cmd.Flags().GetBool("owner-approve")
	if sourcePath == "" || outcomePath == "" || targetFingerprint == "" || candidatePath == "" || !approved {
		return errors.New("relocate-finish requires the source receipt, activated target outcome, target fingerprint, relocation candidate and --owner-approve")
	}
	source, transfer, outcomeDigest, held, err := readActivatedTransferProof(cmd)
	if err != nil {
		return err
	}
	workspace := getWorkDir()
	candidateRaw, err := readAdvancedRegular(resolvePathFromWorkDir(workspace, candidatePath), maxAdvancedCandidateBytes, "relocation candidate StackSpec")
	if err != nil {
		return err
	}
	service, err := architecturev2.NewEmbeddedService(architecturev2.StackKitsV2Contract(version))
	if err != nil {
		return err
	}
	candidate, err := service.ValidateStackSpec(candidateRaw)
	if err != nil {
		return err
	}
	specPath, _, _, err := config.NewLoader(workspace).ResolveStackSpecPathForRead(specFile)
	if err != nil {
		return err
	}
	specBytes, err := os.ReadFile(specPath) // #nosec G304 -- The local relocation workflow selects this node's StackSpec.
	if err != nil {
		return err
	}
	current, err := service.ValidateStackSpec(specBytes)
	if err != nil {
		return err
	}
	member, err := readRelocationMemberPlan(cmd, workspace, service, candidate.SpecHash)
	if err != nil {
		return err
	}
	if current.SpecHash == candidate.SpecHash {
		return completeRelocatedSource(cmd, source.SourceOperationID, transfer, current.SpecHash, outcomeDigest, held, service, member)
	}
	if current.SpecHash != transfer.Lineage.Binding.SpecHash {
		return errors.New("held source intent differs from the original transfer and the relocation candidate")
	}
	moved, err := proveApplicationRelocation(current.CanonicalStackSpec, candidate.CanonicalStackSpec, transfer.Destination.NodeRef)
	if err != nil {
		return err
	}
	slices.Sort(held)
	if !slices.Equal(held, moved) {
		return errors.New("the held source applications are not the ones this relocation candidate moves")
	}
	grants, err := readRelocationRemovalGrants(cmd, workspace, held)
	if err != nil {
		return err
	}
	placements, err := workloadPlacements(current.CanonicalStackSpec)
	if err != nil {
		return err
	}
	generated, err := inspectNativeV2TransferGeneratedAuthority(cmd.Context(), workspace, specFile)
	if err != nil {
		return err
	}
	for _, id := range held {
		if refs := placements[id]; len(refs) != 1 || refs[0] != generated.Owner.Binding.NodeRef {
			return fmt.Errorf("relocate-finish runs on the node %q is leaving", id)
		}
	}
	if generated.Plan.Binding().SpecHash != current.SpecHash {
		return errors.New("generated plan differs from the source StackSpec; generate it before relocate-finish")
	}
	stackID, err := applicationTransferPlanStackID(generated.Plan.Canonical())
	if err != nil {
		return err
	}
	if stackID != transfer.Destination.StackID {
		return errors.New("relocate-finish moves an application inside one StackSpec; a different deployment uses transfer-finish")
	}
	if generated.Owner.Binding.NodeRef == transfer.Destination.NodeRef {
		return errors.New("relocate-finish runs on the node the application is leaving")
	}
	inventoryPath, _ := cmd.Flags().GetString("inventory")
	inventory, err := readArchitectureV2Inventory(workspace, inventoryPath)
	if err != nil {
		return err
	}
	if err = requireAdoptableRelocation(workspace, transfer.Destination.NodeRef, member, service, candidate, inventory); err != nil {
		return fmt.Errorf("relocation candidate does not resolve: %w", err)
	}
	var intent struct {
		Install struct {
			Mode string `json:"mode"`
		} `json:"install"`
	}
	if err = json.Unmarshal(current.CanonicalStackSpec, &intent); err != nil {
		return err
	}
	advanced, err := applicationTransferAdvanced(workspace, intent.Install.Mode)
	if err != nil {
		return err
	}
	join, err := currentLifecycleMutationJoin("backup relocate-finish")
	if err != nil {
		return err
	}
	var adopted string
	var memberPlan relocationMemberResult
	err = lifecyclemutation.WithSnapshotMutationContext(cmd.Context(), workspace, join, source.SourceOperationID, func(ctx context.Context) error {
		journal, e := backuplifecycle.NewCreator().OpenTransferJournal(workspace)
		if e != nil {
			return e
		}
		if e = journal.RecordApplicationTransferOutcome(source.SourceOperationID, transfer.ID, outcomeDigest, "activated"); e != nil {
			return e
		}
		if e = journal.PrepareApplicationTransferRetirement(source.SourceOperationID, transfer.ID, candidate.SpecHash, advanced); e != nil {
			return e
		}
		if advanced {
			scope := advancedcapability.TransferRetirement{BaselineSpecHash: current.SpecHash, CandidateSpecHash: candidate.SpecHash, OperationID: source.SourceOperationID, OutcomeDigest: outcomeDigest, Role: "source", TransferID: transfer.ID}
			if e = admitApplicationTransferRetirement(cmd, candidate.CanonicalStackSpec, scope, generated.Plan); e != nil {
				return e
			}
		}
		if e = removeRelocatedLocalRuntimes(ctx, workspace, generated, held, current.CanonicalStackSpec, inventory, grants); e != nil {
			return e
		}
		persisted, e := stackspecintent.PersistWithSnapshotLease(ctx, source.SourceOperationID, stackspecintent.Request{WorkspaceRoot: workspace, SpecPath: specPath, Candidate: candidate.CanonicalStackSpec, ExpectedSpecHash: current.SpecHash, BuildVersion: version, Authority: service})
		if e != nil {
			return e
		}
		adopted = persisted.SpecHash
		if e = journal.CompleteApplicationTransferRetirement(source.SourceOperationID, transfer.ID, adopted); e != nil {
			return e
		}
		memberPlan, e = member.install(ctx, workspace, source.SourceOperationID, service)
		return e
	})
	if err != nil {
		return err
	}
	return finishRelocatedSource(cmd, transfer, adopted, outcomeDigest, held, service, memberPlan)
}

// finishRelocatedSource generates the adopted plan and reports it. Home and its
// Cloud member end in the same plan hash.
func finishRelocatedSource(cmd *cobra.Command, transfer backuplifecycle.ApplicationTransfer, specHash, outcomeDigest string, workloads []string, service *architecturev2.Service, member relocationMemberResult) error {
	if err := generateRelocatedIntent(cmd.Context(), getWorkDir(), transfer.Destination.NodeRef, specHash, service); err != nil {
		return fmt.Errorf("source runtime is retired and the relocation is adopted; regenerate its plan: %w", err)
	}
	result := map[string]any{
		"apiVersion": "stackkit.application-relocation-source-finish/v1", "transferId": transfer.ID,
		"sourceState": "relocated-runtime-retired", "intentRetained": true, "adoptedSpecHash": specHash,
		"destinationOutcomeDigest": outcomeDigest, "workloads": workloads,
	}
	member.describe(result)
	return json.NewEncoder(cmd.OutOrStdout()).Encode(result)
}

func completeRelocatedSource(cmd *cobra.Command, operationID string, transfer backuplifecycle.ApplicationTransfer, specHash, outcomeDigest string, workloads []string, service *architecturev2.Service, member relocationMemberPlan) error {
	planned, err := backuplifecycle.ReadApplicationTransferRetirementCandidate(getWorkDir(), operationID, transfer.ID)
	if err != nil || planned != specHash {
		return errors.New("relocated source intent differs from the planned relocation")
	}
	join, err := currentLifecycleMutationJoin("backup relocate-finish")
	if err != nil {
		return err
	}
	var memberPlan relocationMemberResult
	err = lifecyclemutation.WithSnapshotMutationContext(cmd.Context(), getWorkDir(), join, operationID, func(ctx context.Context) error {
		journal, e := backuplifecycle.NewCreator().OpenTransferJournal(getWorkDir())
		if e != nil {
			return e
		}
		if e = journal.CompleteApplicationTransferRetirement(operationID, transfer.ID, specHash); e != nil {
			return e
		}
		memberPlan, e = member.install(ctx, getWorkDir(), operationID, service)
		return e
	})
	if err != nil {
		return err
	}
	return finishRelocatedSource(cmd, transfer, specHash, outcomeDigest, workloads, service, memberPlan)
}

// readActivatedTransferProof verifies the source receipt and the activated
// destination outcome. Copy exports and any outcome other than activated are refused.
func readActivatedTransferProof(cmd *cobra.Command) (backuplifecycle.ApplicationTransferExportReceipt, backuplifecycle.ApplicationTransfer, string, []string, error) {
	sourcePath, _ := cmd.Flags().GetString("source-receipt")
	outcomePath, _ := cmd.Flags().GetString("target-outcome")
	targetFingerprint, _ := cmd.Flags().GetString("target-fingerprint")
	approved, _ := cmd.Flags().GetBool("owner-approve")
	if sourcePath == "" || outcomePath == "" || targetFingerprint == "" || !approved {
		return backuplifecycle.ApplicationTransferExportReceipt{}, backuplifecycle.ApplicationTransfer{}, "", nil, errors.New("activated transfer proof requires source receipt, target outcome, target fingerprint and --owner-approve")
	}
	raw, err := os.ReadFile(sourcePath) // #nosec G304 -- The operator names the source receipt for this transfer.
	if err != nil {
		return backuplifecycle.ApplicationTransferExportReceipt{}, backuplifecycle.ApplicationTransfer{}, "", nil, err
	}
	var source backuplifecycle.ApplicationTransferExportReceipt
	if err = json.Unmarshal(raw, &source); err != nil {
		return source, backuplifecycle.ApplicationTransfer{}, "", nil, err
	}
	if source.Export.Manifest.ApplicationTransfer == nil {
		return source, backuplifecycle.ApplicationTransfer{}, "", nil, errors.New("source receipt contains no transfer")
	}
	signer, err := localevidence.LoadApplicationTransferSigner(getWorkDir())
	if err != nil {
		return source, backuplifecycle.ApplicationTransfer{}, "", nil, err
	}
	transfer, err := backuplifecycle.VerifyApplicationTransferExportReceipt(source, signer.OwnerRef, signer.Fingerprint, source.Export.Manifest.ApplicationTransfer.ID, source.Export.ArchiveSHA256)
	if err != nil {
		return source, transfer, "", nil, err
	}
	if transfer.Mode != "migrate" {
		return source, transfer, "", nil, errors.New("copy exports do not authorize source retirement")
	}
	raw, err = os.ReadFile(outcomePath) // #nosec G304 -- The operator names the destination outcome for this transfer.
	if err != nil {
		return source, transfer, "", nil, err
	}
	var outcome backuplifecycle.ApplicationTransferOutcome
	if err = json.Unmarshal(raw, &outcome); err != nil {
		return source, transfer, "", nil, err
	}
	if err = backuplifecycle.VerifyApplicationTransferOutcome(outcome, transfer, targetFingerprint); err != nil {
		return source, transfer, "", nil, err
	}
	if err = requireApplicationTransferPeer(getWorkDir(), transfer.Destination.StackID, transfer.Destination.OwnerRef, targetFingerprint); err != nil {
		return source, transfer, "", nil, err
	}
	if outcome.State != "activated" {
		return source, transfer, "", nil, errors.New("source retirement requires verified activated destination")
	}
	canonical, err := json.Marshal(outcome)
	if err != nil {
		return source, transfer, "", nil, err
	}
	sum := sha256.Sum256(canonical)
	workloads, err := backuplifecycle.ReadApplicationTransferRetirementHold(getWorkDir(), source.SourceOperationID, transfer.ID)
	if err != nil {
		return source, transfer, "", nil, err
	}
	return source, transfer, "sha256:" + hex.EncodeToString(sum[:]), workloads, nil
}

func restoreRelocatedDestinationIntent(ctx context.Context, cmd *cobra.Command, operation string, transfer backuplifecycle.ApplicationTransfer, _ []string, expectedSpec string, journal *backuplifecycle.Service) error {
	authority, err := architecturev2.NewEmbeddedService(architecturev2.StackKitsV2Contract(version))
	if err != nil {
		return err
	}
	specPath, _, _, err := config.NewLoader(getWorkDir()).ResolveStackSpecPathForRead(specFile)
	if err != nil {
		return err
	}
	raw, err := os.ReadFile(specPath) // #nosec G304 -- The local relocation workflow selects this node's StackSpec.
	if err != nil {
		return err
	}
	current, err := authority.ValidateStackSpec(raw)
	if err != nil {
		return err
	}
	if current.SpecHash != expectedSpec {
		return errors.New("target desired intent changed before relocation unwind")
	}
	record, found, err := readApplicationTransferAdmittedIntent(getWorkDir(), transfer.Destination.Nonce)
	if err != nil {
		return err
	}
	if !found {
		return errors.New("relocate-abort restores the placement this node recorded when it admitted the candidate")
	}
	restored, err := authority.ValidateStackSpec(record.BaselineSpec)
	if err != nil {
		return err
	}
	if !sameWorkloadIDs(restored.CanonicalStackSpec, current.CanonicalStackSpec) {
		return errors.New("this admission added applications; stop it with stackkit backup transfer-abort")
	}
	if current.SpecHash == restored.SpecHash {
		return journal.CompleteApplicationTransferAbortRetirement(operation, transfer.ID, restored.SpecHash)
	}
	if current.SpecHash != record.CandidateSpecHash {
		return errors.New("receiving intent changed after the relocation admission; the prior placement is not restored")
	}
	var intent struct {
		Install struct {
			Mode string `json:"mode"`
		} `json:"install"`
	}
	if err = json.Unmarshal(current.CanonicalStackSpec, &intent); err != nil {
		return err
	}
	advanced, err := applicationTransferAdvanced(getWorkDir(), intent.Install.Mode)
	if err != nil {
		return err
	}
	inventoryPath, _ := cmd.Flags().GetString("inventory")
	inventory, err := readArchitectureV2Inventory(getWorkDir(), inventoryPath)
	if err != nil {
		return err
	}
	resolved, err := authority.Resolve(architecturev2.ResolveInput{StackSpec: current.CanonicalStackSpec, Inventory: inventory})
	if err != nil {
		return err
	}
	plan, err := authority.VerifyCanonicalPlan(resolved.CanonicalPlan)
	if err != nil {
		return err
	}
	if err = journal.PrepareApplicationTransferRetirement(operation, transfer.ID, restored.SpecHash, advanced); err != nil {
		return err
	}
	if advanced {
		stopped, e := pendingApplicationTransferStoppedOutcome(getWorkDir(), transfer)
		if e != nil {
			return e
		}
		encoded, e := json.Marshal(stopped)
		if e != nil {
			return e
		}
		sum := sha256.Sum256(encoded)
		scope := advancedcapability.TransferRetirement{BaselineSpecHash: current.SpecHash, CandidateSpecHash: restored.SpecHash, OperationID: operation, OutcomeDigest: "sha256:" + hex.EncodeToString(sum[:]), Role: "destination", TransferID: transfer.ID}
		if e = admitApplicationTransferRetirement(cmd, restored.CanonicalStackSpec, scope, plan); e != nil {
			return e
		}
	}
	persisted, err := stackspecintent.PersistWithSnapshotLease(ctx, operation, stackspecintent.Request{WorkspaceRoot: getWorkDir(), SpecPath: specPath, Candidate: restored.CanonicalStackSpec, ExpectedSpecHash: current.SpecHash, BuildVersion: version, Authority: authority})
	if err != nil {
		return err
	}
	return journal.CompleteApplicationTransferAbortRetirement(operation, transfer.ID, persisted.SpecHash)
}

// removeRelocatedLocalRuntimes stops and removes only this node's runtime for
// the applications that are leaving. Their data is retained, and the shared
// StackSpec is adopted by the caller after this returns. A Cloud member removes
// one application per Home grant.
func removeRelocatedLocalRuntimes(ctx context.Context, workspace string, generated nativeV2AppliedAuthority, workloads []string, stackSpec, inventory []byte, grants map[string]string) error {
	if len(workloads) == 0 {
		return nil
	}
	binding := generated.Owner.Binding
	ordered, err := architecturev2.NewEmbeddedService(architecturev2.StackKitsV2Contract(version))
	if err != nil {
		return err
	}
	workloads, err = ordered.OrderWorkloadRemovals(generated.Plan, workloads)
	if err != nil {
		return err
	}
	var removed []workloadremoval.Evidence
	options := architectureV2ExecutionCLIOptions{context: ctx, stackSpecData: stackSpec, inventoryData: inventory,
		localSiteRef: binding.SiteRef, localNodeRef: binding.NodeRef, localChannelRef: binding.ChannelRef,
		dataDisposition: workloadremoval.DataDispositionRetain,
		removalEvidenceSink: func(evidence workloadremoval.Evidence) error {
			removed = append(removed, evidence)
			return nil
		},
	}
	gate := newArchitectureV2ExecutionGate()
	authority, err := gate.openV2Authority(workspace, architectureV2Remove, options)
	if err != nil {
		return err
	}
	if closer, ok := authority.(interface{ Close() error }); ok {
		defer closer.Close()
	}
	_, manifestPath, receiptPath := generated.Plan.MetadataPaths(workspace)
	manifest, err := generationartifact.ReadManifest(manifestPath)
	if err != nil {
		return err
	}
	receipt, err := generationartifact.ReadReceipt(receiptPath)
	if err != nil {
		return err
	}
	return withArchitectureV2OutputLock(workspace, generated.Plan.OutputRoot(), func(transaction *confinedfs.Transaction, _ *confinedfs.OutputLock) error {
		if err := architecturev2.RequireNoPendingOutputTransaction(transaction, generated.Plan.OutputRoot()); err != nil {
			return err
		}
		batches := [][]string{workloads}
		if grants != nil {
			batches = slices.Collect(slices.Chunk(workloads, 1))
		}
		for _, batch := range batches {
			options.workloadRef, options.workloadRefs, options.homeGrantPath = batch[0], batch, grants[batch[0]]
			if err := gate.removeV2Workload(workspace, options, authority, generated.Plan, manifest, receipt, transaction); err != nil {
				return fmt.Errorf("remove relocated local runtime before adopting the placement: %w", err)
			}
		}
		if len(removed) != len(workloads) {
			return errors.New("relocated workloads have no complete terminal removal evidence")
		}
		return nil
	})
}
