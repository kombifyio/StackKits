package commands

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"

	"github.com/kombifyio/stackkits/internal/advancedcapability"
	"github.com/kombifyio/stackkits/internal/architecturev2"
	"github.com/kombifyio/stackkits/internal/backuplifecycle"
	"github.com/kombifyio/stackkits/internal/config"
	"github.com/kombifyio/stackkits/internal/lifecyclemutation"
	"github.com/kombifyio/stackkits/internal/localevidence"
	"github.com/kombifyio/stackkits/internal/stackspecintent"
	"github.com/spf13/cobra"
)

func runApplicationTransferFinish(cmd *cobra.Command, _ []string) error {
	sourcePath, _ := cmd.Flags().GetString("source-receipt")
	outcomePath, _ := cmd.Flags().GetString("target-outcome")
	targetFingerprint, _ := cmd.Flags().GetString("target-fingerprint")
	approved, _ := cmd.Flags().GetBool("owner-approve")
	if sourcePath == "" || outcomePath == "" || targetFingerprint == "" || !approved {
		return errors.New("transfer finish requires source receipt, target outcome, independently pinned target fingerprint and --owner-approve")
	}
	raw, err := os.ReadFile(sourcePath) // #nosec G304 -- The local transfer workflow selects the StackSpec and its own generated intent/outcome files.
	if err != nil {
		return err
	}
	var source backuplifecycle.ApplicationTransferExportReceipt
	if err = json.Unmarshal(raw, &source); err != nil {
		return err
	}
	if source.Export.Manifest.ApplicationTransfer == nil {
		return errors.New("source receipt contains no transfer")
	}
	signer, err := localevidence.LoadApplicationTransferSigner(getWorkDir())
	if err != nil {
		return err
	}
	t, err := backuplifecycle.VerifyApplicationTransferExportReceipt(source, signer.OwnerRef, signer.Fingerprint, source.Export.Manifest.ApplicationTransfer.ID, source.Export.ArchiveSHA256)
	if err != nil {
		return err
	}
	if t.Mode != "migrate" {
		return errors.New("copy exports do not authorize source retirement")
	}
	raw, err = os.ReadFile(outcomePath) // #nosec G304 -- The local transfer workflow selects the StackSpec and its own generated intent/outcome files.
	if err != nil {
		return err
	}
	var outcome backuplifecycle.ApplicationTransferOutcome
	if err = json.Unmarshal(raw, &outcome); err != nil {
		return err
	}
	if err = backuplifecycle.VerifyApplicationTransferOutcome(outcome, t, targetFingerprint); err != nil {
		return err
	}
	if err = requireApplicationTransferPeer(getWorkDir(), t.Destination.StackID, t.Destination.OwnerRef, targetFingerprint); err != nil {
		return err
	}
	if outcome.State != "activated" {
		return errors.New("source retirement requires verified activated destination")
	}
	canonical, err := json.Marshal(outcome)
	if err != nil {
		return err
	}
	sum := sha256.Sum256(canonical)
	outcomeDigest := "sha256:" + hex.EncodeToString(sum[:])
	workloads, err := backuplifecycle.ReadApplicationTransferRetirementHold(getWorkDir(), source.SourceOperationID, t.ID)
	if err != nil {
		return err
	}
	service, err := architecturev2.NewEmbeddedService(architecturev2.StackKitsV2Contract(version))
	if err != nil {
		return err
	}
	specPath, _, _, err := config.NewLoader(getWorkDir()).ResolveStackSpecPathForRead(specFile)
	if err != nil {
		return err
	}
	specBytes, err := os.ReadFile(specPath) // #nosec G304 -- The local transfer workflow selects the StackSpec and its own generated intent/outcome files.
	if err != nil {
		return err
	}
	current, err := service.ValidateStackSpec(specBytes)
	if err != nil {
		return err
	}
	if current.SpecHash != t.Lineage.Binding.SpecHash {
		planned, e := backuplifecycle.ReadApplicationTransferRetirementCandidate(getWorkDir(), source.SourceOperationID, t.ID)
		if e != nil || planned != current.SpecHash {
			return errors.New("held source intent differs from original transfer and planned retirement")
		}
		join, e := currentLifecycleMutationJoin("backup transfer-finish")
		if e != nil {
			return e
		}
		e = lifecyclemutation.WithSnapshotMutationContext(cmd.Context(), getWorkDir(), join, source.SourceOperationID, func(context.Context) error {
			journal, e := backuplifecycle.NewCreator().OpenTransferJournal(getWorkDir())
			if e != nil {
				return e
			}
			return journal.CompleteApplicationTransferRetirement(source.SourceOperationID, t.ID, current.SpecHash)
		})
		if e != nil {
			return e
		}
		if e = generateApplicationTransferIntent(cmd.Context(), getWorkDir()); e != nil {
			return fmt.Errorf("source intent is retired with its data retained; regenerate its plan: %w", e)
		}
		return json.NewEncoder(cmd.OutOrStdout()).Encode(map[string]string{"transferId": t.ID, "sourceState": "retired-stopped-data-retained", "retiredSpecHash": current.SpecHash})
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
	resolved, err := service.Resolve(architecturev2.ResolveInput{StackSpec: current.CanonicalStackSpec, Inventory: inventory})
	if err != nil {
		return err
	}
	plan, err := service.VerifyCanonicalPlan(resolved.CanonicalPlan)
	if err != nil {
		return err
	}
	workloads, err = service.OrderWorkloadRemovals(plan, workloads)
	if err != nil {
		return err
	}
	var planStack struct {
		StackID string `json:"stackId"`
	}
	if err = json.Unmarshal(plan.Canonical(), &planStack); err != nil {
		return err
	}
	if planStack.StackID != "" && planStack.StackID == t.Destination.StackID {
		return errors.New("this transfer stays inside one StackSpec; retire only this node's runtime with stackkit backup relocate-finish, which keeps the application in the shared intent")
	}
	candidate, err := service.MaterializeWorkloadRemovals(current.CanonicalStackSpec, workloads)
	if err != nil {
		return err
	}
	if _, err = service.Resolve(architecturev2.ResolveInput{StackSpec: candidate.CanonicalStackSpec, Inventory: inventory}); err != nil {
		return err
	}
	join, err := currentLifecycleMutationJoin("backup transfer-finish")
	if err != nil {
		return err
	}
	var retiredHash string
	err = lifecyclemutation.WithSnapshotMutationContext(cmd.Context(), getWorkDir(), join, source.SourceOperationID, func(ctx context.Context) error {
		// The existing snapshot journal owns the transfer's source hold.
		journalService, e := backuplifecycle.NewCreator().OpenTransferJournal(getWorkDir())
		if e != nil {
			return e
		}
		if e := journalService.RecordApplicationTransferOutcome(source.SourceOperationID, t.ID, outcomeDigest, "activated"); e != nil {
			return e
		}
		if e := journalService.PrepareApplicationTransferRetirement(source.SourceOperationID, t.ID, candidate.SpecHash, advanced); e != nil {
			return e
		}
		if advanced {
			scope := advancedcapability.TransferRetirement{BaselineSpecHash: current.SpecHash, CandidateSpecHash: candidate.SpecHash, OperationID: source.SourceOperationID, OutcomeDigest: outcomeDigest, Role: "source", TransferID: t.ID}
			if e := admitApplicationTransferRetirement(cmd, candidate.CanonicalStackSpec, scope, plan); e != nil {
				return e
			}
		}
		persisted, e := stackspecintent.PersistWithSnapshotLease(ctx, source.SourceOperationID, stackspecintent.Request{WorkspaceRoot: getWorkDir(), SpecPath: specPath, Candidate: candidate.CanonicalStackSpec, ExpectedSpecHash: current.SpecHash, BuildVersion: version, Authority: service})
		if e != nil {
			return e
		}
		retiredHash = persisted.SpecHash
		return journalService.CompleteApplicationTransferRetirement(source.SourceOperationID, t.ID, retiredHash)
	})
	if err != nil {
		return err
	}
	// The retired intent gets its own generated plan, so the node's later
	// lifecycle operations admit it; the stopped runtime and its data stay.
	if err = generateApplicationTransferIntent(cmd.Context(), getWorkDir()); err != nil {
		return fmt.Errorf("source intent is retired with its data retained; regenerate its plan: %w", err)
	}
	return json.NewEncoder(cmd.OutOrStdout()).Encode(map[string]any{"apiVersion": "stackkit.application-transfer-source-finish/v1", "transferId": t.ID, "sourceState": "retired-stopped-data-retained", "retiredSpecHash": retiredHash, "destinationOutcomeDigest": outcomeDigest, "workloads": workloads})
}
