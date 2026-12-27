package commands

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"time"

	"github.com/kombifyio/stackkits/internal/advancedcapability"
	"github.com/kombifyio/stackkits/internal/advancedtrust"
	"github.com/kombifyio/stackkits/internal/architecturev2"
	"github.com/kombifyio/stackkits/internal/backuplifecycle"
	"github.com/kombifyio/stackkits/internal/config"
	"github.com/kombifyio/stackkits/internal/generationartifact"
	"github.com/kombifyio/stackkits/internal/localevidence"
	"github.com/kombifyio/stackkits/internal/stackspecintent"
	"github.com/spf13/cobra"
)

func retireAbortedApplicationTransferTarget(ctx context.Context, cmd *cobra.Command, operation string, t backuplifecycle.ApplicationTransfer, workloads []string, expectedSpec string, journal *backuplifecycle.Service) error {
	authority, err := architecturev2.NewEmbeddedService(architecturev2.StackKitsV2Contract(version))
	if err != nil {
		return err
	}
	specPath, _, _, err := config.NewLoader(getWorkDir()).ResolveStackSpecPathForRead(specFile)
	if err != nil {
		return err
	}
	raw, err := os.ReadFile(specPath) // #nosec G304 -- The local transfer workflow selects the StackSpec and its own generated intent/outcome files.
	if err != nil {
		return err
	}
	current, err := authority.ValidateStackSpec(raw)
	if err != nil {
		return err
	}
	if current.SpecHash != expectedSpec {
		return errors.New("target desired intent changed before abort retirement")
	}
	record, found, err := readApplicationTransferAdmittedIntent(getWorkDir(), t.Destination.Nonce)
	if err != nil {
		return err
	}
	if found && sameWorkloadIDs(record.BaselineSpec, current.CanonicalStackSpec) {
		return errors.New("this admission relocated an application inside one StackSpec; restore its placement with stackkit backup relocate-abort, which keeps the application in the shared intent")
	}
	var intent struct {
		Install struct {
			Mode string `json:"mode"`
		}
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
	// This runs on the destination, so the local plan stack is always
	// t.Destination.StackID. ApplicationTransfer carries no source stack id.
	// Every relocate-target records an admitted-intent baseline, and the
	// workload-id guard above already refuses to delete that shared intent.
	ordered, err := authority.OrderWorkloadRemovals(plan, workloads)
	if err != nil {
		return err
	}
	candidate, err := authority.MaterializeWorkloadRemovals(current.CanonicalStackSpec, ordered)
	if err != nil {
		return err
	}
	if _, err = authority.Resolve(architecturev2.ResolveInput{StackSpec: candidate.CanonicalStackSpec, Inventory: inventory}); err != nil {
		return err
	}
	if err = journal.PrepareApplicationTransferRetirement(operation, t.ID, candidate.SpecHash, advanced); err != nil {
		return err
	}
	if advanced {
		stopped, e := pendingApplicationTransferStoppedOutcome(getWorkDir(), t)
		if e != nil {
			return e
		}
		raw, e := json.Marshal(stopped)
		if e != nil {
			return e
		}
		sum := sha256.Sum256(raw)
		scope := advancedcapability.TransferRetirement{BaselineSpecHash: current.SpecHash, CandidateSpecHash: candidate.SpecHash, OperationID: operation, OutcomeDigest: "sha256:" + hex.EncodeToString(sum[:]), Role: "destination", TransferID: t.ID}
		if e = admitApplicationTransferRetirement(cmd, candidate.CanonicalStackSpec, scope, plan); e != nil {
			return e
		}
	}
	persisted, err := stackspecintent.PersistWithSnapshotLease(ctx, operation, stackspecintent.Request{WorkspaceRoot: getWorkDir(), SpecPath: specPath, Candidate: candidate.CanonicalStackSpec, ExpectedSpecHash: current.SpecHash, BuildVersion: version, Authority: authority})
	if err != nil {
		return err
	}
	return journal.CompleteApplicationTransferAbortRetirement(operation, t.ID, persisted.SpecHash)
}

// The pending proof is signed once under the abort lease. A crash before the
// selected intent CAS must replay exactly this digest, not a fresh timestamp.
func pendingApplicationTransferStoppedOutcome(workspace string, t backuplifecycle.ApplicationTransfer) (backuplifecycle.ApplicationTransferOutcome, error) {
	if prior, exists, err := readStoredApplicationTransferOutcome(workspace, t, "stopped", true); err != nil {
		return prior, err
	} else if exists {
		return prior, nil
	}
	outcome, err := backuplifecycle.SignApplicationTransferOutcome(workspace, backuplifecycle.ApplicationTransferOutcome{TransferID: t.ID, Destination: t.Destination, State: "stopped"})
	if err != nil {
		return outcome, err
	}
	return outcome, persistApplicationTransferOutcome(workspace, outcome, true)
}

// admitApplicationTransferRetirement runs beneath the original snapshot lease.
// It neither joins a full upgrade nor applies or rolls back the source runtime.
// All expected scope fields were reconstructed from the signed hold/outcome
// and the canonical selected removal candidate in this invocation.
func admitApplicationTransferRetirement(cmd *cobra.Command, candidate []byte, expected advancedcapability.TransferRetirement, plan generationartifact.VerifiedPlan) error {
	if path, _ := cmd.Flags().GetString("candidate-output"); path != "" {
		// Retries may reuse only byte-identical canonical candidate output.
		if existing, e := readAdvancedRegular(path, maxAdvancedCandidateBytes, "transfer retirement candidate"); e == nil {
			if !bytes.Equal(existing, candidate) {
				return errors.New("transfer retirement output already names a different candidate")
			}
		} else if errors.Is(e, os.ErrNotExist) {
			if e = writeApplicationTransferFile(path, candidate); e != nil {
				return e
			}
		} else {
			return e
		}
	}
	owner, err := localevidence.LoadOwnerCustody(getWorkDir())
	if err != nil {
		return err
	}
	trusted, err := advancedtrust.Load(getWorkDir())
	if err != nil {
		return err
	}
	var local struct {
		StackID string `json:"stackId"`
	}
	if err = json.Unmarshal(plan.Canonical(), &local); err != nil {
		return err
	}
	if plan.Binding().SpecHash != expected.BaselineSpecHash {
		return errors.New("transfer retirement plan differs from its canonical baseline")
	}
	trust := trusted.TrustBundle()
	path, _ := cmd.Flags().GetString("capability")
	if path == "" {
		if err = writeCommandResultStatus(cmd, cmd.CommandPath(), "denied", map[string]any{"apiVersion": "stackkit.application-transfer-retirement-request/v1", "reasonCode": string(advancedcapability.ReasonCapabilityRequired), "status": "awaiting-capability", "stackId": local.StackID, "ownerRef": owner.OwnerRef, "transferRetirement": expected}); err != nil {
			return err
		}
		return &advancedcapability.Denial{Code: advancedcapability.ReasonCapabilityRequired, Field: "capability", Detail: "exact Homelab transfer retirement capability is required; selected runtime remains stopped and data retained"}
	}
	raw, err := readAdvancedRegular(resolvePathFromWorkDir(getWorkDir(), path), maxAdvancedTrustBundleBytes, "Advanced capability")
	if err != nil {
		return err
	}
	_, err = advancedcapability.Verify(raw, advancedcapability.Request{Now: time.Now().UTC(), TrustBundle: &trust, StackID: local.StackID, OwnerRef: owner.OwnerRef, Operation: advancedcapability.OperationApplicationTransferRetire, TransferRetirement: &expected})
	if err != nil {
		return err
	}
	journal, err := backuplifecycle.NewCreator().OpenTransferJournal(getWorkDir())
	if err != nil {
		return err
	}
	return journal.RecordApplicationTransferRetirementAuthorization(expected.OperationID, expected.TransferID, raw)
}
