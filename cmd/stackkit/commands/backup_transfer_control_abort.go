package commands

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"

	"github.com/kombifyio/stackkits/internal/architecturev2"
	"github.com/kombifyio/stackkits/internal/backuplifecycle"
	"github.com/kombifyio/stackkits/internal/config"
	"github.com/kombifyio/stackkits/internal/confinedfs"
	"github.com/kombifyio/stackkits/internal/lifecyclemutation"
	"github.com/kombifyio/stackkits/internal/restoreactivation"
	"github.com/spf13/cobra"
)

func stopReceivingApplication(cmd *cobra.Command, retirer func(context.Context, *cobra.Command, string, backuplifecycle.ApplicationTransfer, []string, string, *backuplifecycle.Service) error) error {
	approved, _ := cmd.Flags().GetBool("owner-approve")
	if !approved {
		return errors.New("receiving abort requires --owner-approve")
	}
	_, t, err := readApplicationTransferControlSource(cmd)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(admitModernHomeBackup(cmd.Context()), backupLongOperationTimeout)
	defer cancel()
	if err = verifyApplicationTransferIssuedAdmission(getWorkDir(), t, false); err != nil {
		return err
	}
	verb := "transfer-abort"
	if strings.Contains(cmd.CommandPath(), "relocate-abort") {
		verb = "relocate-abort"
	}
	operation := verb + "." + strings.TrimPrefix(t.ID, "sha256:")
	author, member, err := readAbortMemberPlan(cmd, getWorkDir(), t.Destination.Nonce)
	if err != nil {
		return err
	}
	join, err := currentLifecycleMutationJoin("backup " + verb)
	if err != nil {
		return err
	}
	var outcome backuplifecycle.ApplicationTransferOutcome
	targetAbsent, rerun, retired := false, false, false
	stop := func(lease context.Context) error {
		if _, exists, e := readStoredApplicationTransferOutcome(getWorkDir(), t, "activated"); e != nil {
			return e
		} else if exists {
			return errors.New("activated destination cannot be aborted: preserve accepted target writes; source remains retired/held")
		}
		importID, e := restoreactivation.TransferOperationID(t.ID)
		if e != nil {
			return e
		}
		record, e := lifecyclemutation.ReadRestoreActivationRecord(getWorkDir(), importID)
		if e == nil && (record.Status == lifecyclemutation.StatusSucceeded || record.Phase == lifecyclemutation.PhaseCommitSucceeded) {
			return errors.New("committed destination activation cannot be aborted")
		}
		if e != nil && !errors.Is(e, os.ErrNotExist) {
			return e
		}
		if prior, exists, e := readStoredApplicationTransferOutcome(getWorkDir(), t, "stopped"); e != nil {
			return e
		} else if exists {
			outcome, rerun = prior, true
			return nil
		}
		// A withdrawn admission was never consumed (withdraw refuses a consumed
		// one and preparation refuses a withdrawn one): nothing was received
		// here, so the stop is signed without the receiving plan it replaced.
		if withdrawn, e := applicationTransferAdmissionWithdrawn(getWorkDir(), t.Destination.Nonce); e != nil {
			return e
		} else if withdrawn {
			stopped, e := pendingApplicationTransferStoppedOutcome(getWorkDir(), t)
			if e != nil {
				return e
			}
			outcome = stopped
			return persistApplicationTransferOutcome(getWorkDir(), outcome)
		}
		// Resume the exact CAS terminalization after a crash without requiring a
		// stale pre-retirement generation to match the already retired spec.
		if planned, e := backuplifecycle.ReadApplicationTransferRetirementCandidate(getWorkDir(), operation, t.ID); e == nil && planned != "" {
			specPath, _, _, e := config.NewLoader(getWorkDir()).ResolveStackSpecPathForRead(specFile)
			if e != nil {
				return e
			}
			raw, e := os.ReadFile(specPath) // #nosec G304 -- The local transfer workflow selects the StackSpec and its own generated intent/outcome files.
			if e != nil {
				return e
			}
			author, e := architecturev2.NewEmbeddedService(architecturev2.StackKitsV2Contract(version))
			if e != nil {
				return e
			}
			current, e := author.ValidateStackSpec(raw)
			if e != nil {
				return e
			}
			if current.SpecHash == planned {
				journal, e := backuplifecycle.NewCreator().OpenTransferJournal(getWorkDir())
				if e != nil {
					return e
				}
				if e = journal.CompleteApplicationTransferAbortRetirement(operation, t.ID, planned); e != nil {
					return e
				}
				retired = true
				outcome, e = pendingApplicationTransferStoppedOutcome(getWorkDir(), t)
				if e != nil {
					return e
				}
				return persistApplicationTransferOutcome(getWorkDir(), outcome)
			}
		}
		generated, e := inspectNativeV2TransferGeneratedAuthority(lease, getWorkDir(), specFile)
		if e != nil {
			return e
		}
		expected, _ := cmd.Flags().GetString("expected-plan-hash")
		if expected != t.Destination.PlanHash {
			return errors.New("abort requires exact receiving Plan")
		}
		if e = generated.Plan.RequireExpectedPlanHash(expected); e != nil {
			return e
		}
		d := t.Destination
		var plan struct {
			StackID string `json:"stackId"`
		}
		if e = json.Unmarshal(generated.Plan.Canonical(), &plan); e != nil {
			return e
		}
		if d.OwnerRef != generated.OwnerRef || d.StackID != plan.StackID || d.SiteRef != generated.Owner.Binding.SiteRef || d.NodeRef != generated.Owner.Binding.NodeRef {
			return errors.New("abort differs from receiving owner/node")
		}
		root, e := confinedfs.Open(getWorkDir())
		if e != nil {
			return e
		}
		defer root.Close()
		tx, e := root.BeginTransaction()
		if e != nil {
			return e
		}
		defer tx.Close()
		_, requirement, e := nativeV2BackupPolicyRequirement(generated.Plan, generated.Owner.Binding.SiteRef, generated.Owner.Binding.NodeRef)
		if e != nil {
			return e
		}
		_, _, policy, e := readNativeV2BackupPolicyForArtifact(tx, generated.Manifest, requirement.ID)
		if e != nil {
			return e
		}
		workloads := make([]string, len(t.Runtimes))
		for i, r := range t.Runtimes {
			workloads[i] = r.WorkloadRef
		}
		closure, e := restoreactivation.ApplicationTransferProjection(generated.WorkspaceRoot, generated.Plan, generated.Manifest, workloads, policy)
		if e != nil {
			return e
		}
		if e = restoreactivation.RequireApplicationTransferConfiguration(t, generated.Plan, workloads); e != nil {
			return e
		}
		if _, e = backuplifecycle.MatchApplicationTransfer(t, policy, closure); e != nil {
			return e
		}
		absent := restoreactivation.SetAsideApplicationTransferTargetNeverStarted(lease, getWorkDir(), t.ID, policy, workloads, closure)
		if absent != nil {
			// What an earlier completed move away left here is not this transfer's
			// application. It stays, and the next return replaces it.
			left, e := retiredApplicationRuntimes(lease, getWorkDir(), d.NodeRef, workloads)
			if e != nil {
				return e
			}
			if len(left) != 0 {
				absent = restoreactivation.RequireApplicationTransferTargetAbsentOrRetired(lease, getWorkDir(), policy, workloads, left, closure)
			}
		}
		if absent != nil {
			if e = verifyApplicationTransferPreparation(getWorkDir(), t, func() string { value, _ := cmd.Flags().GetString("source-fingerprint"); return value }()); e != nil { // compare exact source fingerprint from original pinned provenance below
				return errors.New("applied target abort requires original successful transfer preparation")
			}
			current, e := inspectNativeV2BackupAuthorityForRequest(lease, getWorkDir(), specFile)
			if e != nil {
				return e
			}
			if e = requireRelocationInsideModern(current.WorkspaceRoot, current.Plan, t.SourceOwner); e != nil {
				return e
			}
			backup, e := newNativeV2ApplicationBackupService(current, workloads, nil, func() string { return t.ID })
			if e != nil {
				return e
			}
			persistent, e := restoreactivation.ApplicationTransferPersistentWorkloads(policy, workloads)
			if e != nil {
				return e
			}
			_, e = backup.Run(lease, backuplifecycle.RunInput{OwnerRef: current.OwnerRef, AuthorityRef: current.AuthorityRef, Lineage: current.Lineage, PolicyArtifact: current.PolicyArtifact, OperationID: operation, ProtectRecovery: true, Workloads: persistent})
			if !errors.Is(e, backuplifecycle.ErrApplicationTransferHeld) {
				if e == nil {
					return errors.New("target abort did not persist exact stopped hold")
				}
				return e
			}
			stopped, e := pendingApplicationTransferStoppedOutcome(getWorkDir(), t)
			outcome = stopped
			if e != nil {
				return e
			}
			encoded, e := json.Marshal(stopped)
			if e != nil {
				return e
			}
			sum := sha256.Sum256(encoded)
			journal, e := backuplifecycle.NewCreator().OpenTransferJournal(getWorkDir())
			if e != nil {
				return e
			}
			if e = journal.RecordApplicationTransferOutcome(operation, t.ID, "sha256:"+hex.EncodeToString(sum[:]), "stopped"); e != nil {
				return e
			}
			if e = retirer(lease, cmd, operation, t, workloads, generated.Plan.Binding().SpecHash, journal); e != nil {
				return e
			}
			retired = true
		} else {
			targetAbsent = true
		}
		if outcome.TransferID == "" {
			outcome, e = pendingApplicationTransferStoppedOutcome(getWorkDir(), t)
			if e != nil {
				return e
			}
		}
		return persistApplicationTransferOutcome(getWorkDir(), outcome)
	}
	var restored relocationMemberResult
	err = lifecyclemutation.WithSnapshotMutationContext(ctx, getWorkDir(), join, operation, func(lease context.Context) error {
		if e := stop(lease); e != nil {
			return e
		}
		// The stopped outcome is durable. Only now does a Cloud member return
		// to the StackSpec and plan of Home's admission.
		var e error
		restored, e = member.install(lease, getWorkDir(), operation, author)
		return e
	})
	if err != nil {
		return err
	}
	// No receiving runtime ever existed: a managed admit's candidate leaves
	// the desired intent again. A rerun keeps whatever the first abort settled.
	if targetAbsent || rerun {
		if _, e := restoreApplicationTransferAdmittedIntent(ctx, getWorkDir(), t.Destination.Nonce); e != nil && !rerun {
			return e
		}
	}
	if retired || member.member {
		// The retired receiving intent gets its own generated plan; the held
		// receiving runtime and its data stay.
		current, e := currentApplicationTransferIntent(getWorkDir())
		if e == nil {
			e = generateRestoredSourcePlan(ctx, getWorkDir(), t.SourceOwner, current.SpecHash, author)
		}
		if e != nil {
			return fmt.Errorf("receiving intent is retired and held stopped; regenerate its plan: %w", e)
		}
	}
	if restored.EvidenceKeyRequestPath != "" {
		// Stdout carries exactly the signed outcome the source verifies.
		fmt.Fprintf(cmd.ErrOrStderr(), "This Cloud server holds the prior plan %s again. Relay %s to Home for fleet certify-member-key, import the certificate, then apply.\n", restored.PlanHash, restored.EvidenceKeyRequestPath)
	}
	archiveDigest, _ := cmd.Flags().GetString("archive-sha256")
	cleanupApplicationTransferCustody(cmd, getWorkDir(), t.Destination.Nonce, archiveDigest)
	return json.NewEncoder(cmd.OutOrStdout()).Encode(outcome)
}
