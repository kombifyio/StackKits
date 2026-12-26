package commands

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"reflect"
	"regexp"
	"strings"
	"time"

	"github.com/kombifyio/stackkits/contracts/runtimeexecutor"
	"github.com/kombifyio/stackkits/internal/actionableerror"
	"github.com/kombifyio/stackkits/internal/applicationlifecycle"
	"github.com/kombifyio/stackkits/internal/architecturev2"
	"github.com/kombifyio/stackkits/internal/backuplifecycle"
	"github.com/kombifyio/stackkits/internal/config"
	"github.com/kombifyio/stackkits/internal/confinedfs"
	"github.com/kombifyio/stackkits/internal/generationartifact"
	"github.com/kombifyio/stackkits/internal/lifecyclemutation"
	"github.com/kombifyio/stackkits/internal/localbackuppolicy"
	"github.com/kombifyio/stackkits/internal/localbackupschedule"
	"github.com/kombifyio/stackkits/internal/localevidence"
	"github.com/kombifyio/stackkits/internal/runtimeobservation"
	"github.com/kombifyio/stackkits/internal/stackspecmigration"
	"github.com/spf13/cobra"
)

type nativeV2BackupOperation string

const (
	nativeV2BackupConfigure nativeV2BackupOperation = "configure"
	nativeV2BackupStatus    nativeV2BackupOperation = "status"
	nativeV2BackupRun       nativeV2BackupOperation = "run"
	nativeV2BackupRestore   nativeV2BackupOperation = "restore"
	nativeV2BackupAbandon   nativeV2BackupOperation = "restore-abandon"
)

type nativeV2BackupAuthority struct {
	OwnerRef           string
	AuthorityRef       string
	WorkspaceRoot      string
	OutputRoot         string
	Plan               generationartifact.VerifiedPlan
	Lineage            backuplifecycle.AuthorityLineage
	PolicyDigest       string
	PolicyArtifact     []byte
	Policy             localbackuppolicy.Policy
	AppliedAuthority   *nativeV2AppliedAuthority
	HistoricalCustody  *architecturev2.HistoricalAppliedRuntimeCustody
	HistoricalPlan     generationartifact.HistoricalPlan
	HistoricalManifest generationartifact.ArtifactManifest
	// Retained is set when the last signed Apply answers instead of the current
	// generation; Plan and AppliedAuthority are then empty.
	Retained         *nativeV2RetainedApply
	HistoricalStable *publicUpgradeBridge
}

type nativeV2BackupContinuation func(
	context.Context,
	nativeV2BackupOperation,
	nativeV2BackupAuthority,
	nativeV2BackupRequest,
) (any, error)

type nativeV2BackupRequest struct {
	OperationID      string
	SnapshotAnchorID string
	OwnerApproved    bool
	Scheduled        bool
}

var (
	continueNativeV2Backup                   nativeV2BackupContinuation = continueNativeV2BackupProduction
	inspectNativeV2BackupAuthorityForRequest                            = inspectNativeV2BackupAuthority
	inspectHomeBackupAuthorityForRequest                                = inspectHomeBackupAuthority
)

var nativeV2BackupOperationIDPattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,127}$`)
var nativeV2BackupDigestPattern = regexp.MustCompile(`^sha256:[a-f0-9]{64}$`)

func runNativeV2BackupCommand(cmd *cobra.Command, operation nativeV2BackupOperation, requestedOperationID string) error {
	return runNativeV2BackupRequest(cmd, operation, nativeV2BackupRequest{OperationID: requestedOperationID})
}

func runNativeV2BackupRestoreCommand(
	cmd *cobra.Command,
	snapshotAnchorID string,
	requestedOperationID string,
	ownerApproved bool,
) error {
	return runNativeV2BackupRequest(cmd, nativeV2BackupRestore, nativeV2BackupRequest{
		OperationID:      requestedOperationID,
		SnapshotAnchorID: strings.TrimSpace(snapshotAnchorID),
		OwnerApproved:    ownerApproved,
	})
}

func runNativeV2BackupRestoreAbandonCommand(
	cmd *cobra.Command,
	operationID string,
	ownerApproved bool,
) error {
	return runNativeV2BackupRequest(cmd, nativeV2BackupAbandon, nativeV2BackupRequest{
		OperationID:   strings.TrimSpace(operationID),
		OwnerApproved: ownerApproved,
	})
}

func runNativeV2BackupRequest(
	cmd *cobra.Command,
	operation nativeV2BackupOperation,
	request nativeV2BackupRequest,
) error {
	if cmd == nil {
		return errors.New("native v2 backup command is required")
	}
	if operation == nativeV2BackupConfigure && cmd.Flags().Lookup("repo") != nil {
		return errors.New("native v2 backup repository paths are CUE-owned; --repo is not accepted")
	}
	if request.Scheduled && (operation != nativeV2BackupRun || request.OperationID != "" || request.SnapshotAnchorID != "") {
		return errors.New("scheduled backup must use the ordinary run operation with a schedule-owned operation ID")
	}
	if !request.Scheduled {
		operationID, err := normalizeNativeV2BackupOperationID(operation, request.OperationID)
		if err != nil {
			return err
		}
		request.OperationID = operationID
	}
	if operation == nativeV2BackupRestore || operation == nativeV2BackupAbandon {
		if !request.OwnerApproved {
			if operation == nativeV2BackupAbandon {
				return errors.New("native v2 restore abandonment requires --owner-approve")
			}
			return errors.New("native v2 restore requires --owner-approve")
		}
		if operation == nativeV2BackupRestore && !nativeV2BackupDigestPattern.MatchString(request.SnapshotAnchorID) {
			return errors.New("native v2 restore requires a sha256 snapshot-anchor ID")
		}
	}
	ctx := cmd.Context()
	if ctx == nil {
		ctx = context.Background()
	}
	// configure, status, run, staged restore and its abandonment are the
	// backup commands a Modern Home runs (brief B1a).
	ctx = admitModernHomeBackup(ctx)
	changeReturn := backupChangeReturnFrom(ctx)
	workspace := getWorkDir()
	inspect := func(ctx context.Context) (nativeV2BackupAuthority, *retainedBackupWarning, error) {
		current, err := inspectHomeBackupAuthorityForRequest(ctx, workspace, specFile)
		return current, current.warning(), err
	}
	initial, initialWarning, err := inspect(ctx)
	if err != nil {
		if operation == nativeV2BackupStatus && errors.Is(err, errBackupSourceAbsent) {
			// On the read only: this server has no backup to check.
			err = &backupSourceUnavailableError{cause: err}
		} else if operation == nativeV2BackupStatus && backupStatusBeforeFirstApply(workspace, specFile, err) {
			err = &backupStackNotAppliedError{cause: err}
		}
		return fmt.Errorf("backup %s authority: %w", operation, err)
	}
	if operation == nativeV2BackupRun && len(initial.Policy.SourceProjection().ManagedVolumeNames) == 0 {
		// The joined Cloud server of a Modern Homelab owns only the volumes of
		// the applications placed on it. Without one its Kopia has no source,
		// so a snapshot could only fail while it holds the lock every change
		// of this server needs.
		if !request.Scheduled {
			return errBackupNothingToProtect
		}
		return emitNativeV2BackupResult(cmd, operation, nativeBackupScheduleNoop{
			APIVersion: "stackkit.local-backup-scheduled-dispatch/v1", State: nativeBackupNothingToProtect, ChangeReturn: changeReturn,
		})
	}
	var (
		result  any
		offsite *offsiteCopyOutcome
		// entered marks that every writer lock was held: from then on a busy
		// error is no longer safe to retry.
		entered bool
	)
	execute := func(ctx context.Context) error {
		var locked nativeV2BackupAuthority
		observe := func(_ *confinedfs.Transaction, _ *confinedfs.OutputLock) (observeErr error) {
			current, warning, inspectErr := inspect(ctx)
			if inspectErr != nil {
				return fmt.Errorf("backup %s locked authority: %w", operation, inspectErr)
			}
			if !sameNativeV2BackupAuthority(initial, current) || !reflect.DeepEqual(initialWarning, warning) {
				return errors.New("native v2 backup authority changed while acquiring the output lock")
			}
			entered, locked = true, current
			var interruptedCopy error
			if operation == nativeV2BackupRun {
				// Before the local snapshot: it only quiesces writers that are
				// running, so ones a killed off-site copy left stopped must
				// start first.
				if interruptedCopy = resumeOffsiteWindow(current); interruptedCopy != nil {
					_, _ = fmt.Fprintf(cmd.ErrOrStderr(), "applications stopped by an earlier off-site copy could not be resumed: %v\n", interruptedCopy)
				}
				defer func() {
					// Only the on-demand run copies off site: a plan pays for the
					// copy and Homelab gates its dispatch, while the node's own
					// timer (--scheduled) stays a local-only baseline.
					if _, anchored := result.(backuplifecycle.SnapshotAnchor); anchored && !request.Scheduled && observeErr == nil {
						offsite = copyBackupOffsite(ctx, locked, request.OperationID, interruptedCopy)
					}
				}()
			}
			if operation == nativeV2BackupRun {
				// A killed restore drill leaves its copy, and its open restore
				// would refuse this and every later snapshot.
				if drillErr := settleOpenRestoreDrills(ctx, current); drillErr != nil {
					_, _ = fmt.Fprintf(cmd.ErrOrStderr(), "an interrupted restore drill could not be cleaned up: %v\n", drillErr)
				}
			}
			var scheduleAuthorization localbackupschedule.Authorization
			if request.Scheduled {
				var alreadyHandled bool
				scheduleAuthorization, alreadyHandled, inspectErr = authorizeScheduledNativeBackup(ctx, current)
				if inspectErr != nil {
					return inspectErr
				}
				if alreadyHandled {
					if resumeErr := resumeInterruptedSnapshots(current, ""); resumeErr != nil {
						return fmt.Errorf("resume the applications of an interrupted backup: %w", resumeErr)
					}
					result = nativeBackupScheduleNoop{APIVersion: "stackkit.local-backup-scheduled-dispatch/v1", State: "no-snapshot-due", LastExecution: scheduleAuthorization.Execution, ChangeReturn: changeReturn}
					return nil
				}
				if scheduleAuthorization.Execution == nil || scheduleAuthorization.Execution.OperationID == "" {
					return errors.New("scheduled backup has no admitted pending operation")
				}
				request.OperationID = scheduleAuthorization.Execution.OperationID
				ctx, inspectErr = lifecyclemutation.BindAppGroupScheduledSnapshotContext(ctx, workspace, request.OperationID)
				if inspectErr != nil {
					return inspectErr
				}
			}
			if operation == nativeV2BackupRun {
				if resumeErr := resumeInterruptedSnapshots(current, request.OperationID); resumeErr != nil {
					_, _ = fmt.Fprintf(cmd.ErrOrStderr(), "applications stopped by an earlier interrupted backup could not be resumed: %v\n", resumeErr)
				}
			}
			var (
				lifecycleRuns  []architectureV2ApplicationLifecycleRun
				lifecycleStage string
				lifecycleRef   string
			)
			switch operation {
			case nativeV2BackupRun:
				lifecycleStage, lifecycleRef = "backup", "stackkit.backup"
			}
			startedAt := time.Now().UTC()
			if lifecycleStage != "" && len(current.Plan.Canonical()) != 0 {
				// Only the applications of this node: on a Modern Home an
				// application of the Cloud server is not in this snapshot.
				var include func(string) bool
				if onNode := nativeV2BackupWorkloadsOnNode(current.Plan, current.Policy.Target.SiteRef, current.Policy.Target.NodeRef); onNode != nil {
					include = func(workloadRef string) bool { return onNode[workloadRef] }
				}
				lifecycleRuns, inspectErr = beginArchitectureV2ApplicationLifecyclesMatching(
					workspace, current.Plan, lifecycleStage, lifecycleRef, "", "", include, startedAt, false,
				)
				if inspectErr != nil {
					return inspectErr
				}
			}
			result, inspectErr = continueNativeV2Backup(ctx, operation, current, request)
			if inspectErr == nil && warning != nil && operation == nativeV2BackupStatus {
				status, ok := result.(backuplifecycle.RepositoryStatus)
				if !ok {
					return errors.New("historical backup observation returned no repository status")
				}
				result = retainedBackupStatus{
					RepositoryStatus: status, AppliedPlanHash: current.Lineage.Binding.PlanHash, Warning: *warning,
				}
			}
			if inspectErr == nil && request.Scheduled {
				inspectErr = completeScheduledNativeBackup(current, scheduleAuthorization, result)
			}
			if inspectErr != nil {
				return failArchitectureV2ApplicationLifecycles(
					workspace, lifecycleRuns,
					"native backup lifecycle failed before owner evidence was completed",
					time.Now().UTC(), inspectErr,
				)
			}
			if len(lifecycleRuns) == 0 {
				return nil
			}
			evidence, recoveryRef, evidenceErr := nativeV2BackupApplicationLifecycleEvidence(
				operation, request, result,
			)
			if evidenceErr != nil {
				return requireArchitectureV2ApplicationLifecycleRecovery(
					workspace, lifecycleRuns,
					"native backup lifecycle completed but its owner evidence could not be bound",
					recoveryRef, time.Now().UTC(), evidenceErr,
				)
			}
			return succeedArchitectureV2ApplicationLifecycles(
				workspace, lifecycleRuns, evidence, time.Now().UTC(),
			)
		}
		if operation == nativeV2BackupStatus {
			// Status only reads the repository and authenticated receipts. It must
			// never own the output transaction: periodic observations (Guard) run
			// beside owner-triggered backups and applies and must not make them
			// fail with a busy output.
			return withArchitectureV2ReadOnlyOutput(workspace, initial.OutputRoot, func() error { return observe(nil, nil) })
		}
		return withArchitectureV2OutputLock(workspace, initial.OutputRoot, observe)
	}
	switch operation {
	case nativeV2BackupStatus:
		err = execute(ctx)
	case nativeV2BackupRun:
		join, joinErr := currentLifecycleMutationJoin("backup " + string(operation))
		if joinErr != nil {
			return joinErr
		}
		// The node's timer and a managed dispatch share the nightly slot, so a
		// run waits its turn instead of failing until the next slot.
		wait := backupRunLockWait
		if request.Scheduled {
			wait = backupScheduledLockWait
		}
		err = retryWhileNodeBusy(ctx, wait, backupRunLockPoll, func() (bool, error) {
			runErr := lifecyclemutation.WithLocalBackupMutationContext(ctx, workspace, join, request.OperationID, execute)
			return entered, runErr
		})
	default:
		err = withLifecycleMutation(workspace, "backup "+string(operation), func() error { return execute(ctx) })
	}
	if err != nil {
		return err
	}
	anchor, anchored := result.(backuplifecycle.SnapshotAnchor)
	if anchored && initialWarning != nil {
		_, _ = fmt.Fprintf(cmd.ErrOrStderr(), "Warning: %s (%s)\n", initialWarning.Message, initialWarning.ReasonCode)
	}
	if anchored && operation == nativeV2BackupRun && !request.Scheduled && offsite == nil {
		// The copy reads the finished local backup, so nothing is stopped and no
		// lock is held for it.
		offsite = copyToAttachedTargetAfterRun(ctx, initial, request.OperationID)
	}
	if operation == nativeV2BackupStatus {
		switch status := result.(type) {
		case backuplifecycle.RepositoryStatus:
			result = backupStatusWithOffsite{RepositoryStatus: status, Offsite: inspectAttachedCopy(initial)}
		case retainedBackupStatus:
			status.Offsite = inspectAttachedCopy(initial)
			result = status
		}
	}
	if anchored && offsite != nil {
		if offsite.State == offsiteCopyFailed {
			return &offsiteCopyError{anchor: anchor, outcome: *offsite, changeReturn: changeReturn}
		}
	}
	if anchored && (offsite != nil || initialWarning != nil || changeReturn != nil) {
		result = backupRunResult{SnapshotAnchor: anchor, Offsite: offsite, Warning: initialWarning, ChangeReturn: changeReturn}
	}
	return emitNativeV2BackupResult(cmd, operation, result)
}

const (
	backupRunLockWait = 10 * time.Minute
	// The backup of a timer run has 14 minutes in all, and the service starts
	// again on failure.
	backupScheduledLockWait = 3 * time.Minute
	backupRunLockPoll       = 5 * time.Second
)

// retryWhileNodeBusy repeats run while another writer holds a node lock and run
// had not started its work.
func retryWhileNodeBusy(ctx context.Context, wait, poll time.Duration, run func() (started bool, err error)) error {
	deadline := time.Now().Add(wait)
	for {
		started, err := run()
		if started || !errors.Is(err, confinedfs.ErrOutputLockBusy) || time.Now().After(deadline) {
			return err
		}
		select {
		case <-ctx.Done():
			return err
		case <-time.After(poll):
		}
	}
}

func nativeV2BackupApplicationLifecycleEvidence(
	operation nativeV2BackupOperation,
	request nativeV2BackupRequest,
	result any,
) ([]applicationlifecycle.Evidence, string, error) {
	switch operation {
	case nativeV2BackupRun:
		anchor, ok := result.(backuplifecycle.SnapshotAnchor)
		if !ok {
			return nil, "urn:stackkit:backup-operation:" + request.OperationID,
				errors.New("native backup runtime returned no snapshot anchor")
		}
		ref, err := backuplifecycle.SnapshotAnchorEvidenceRef(anchor.ID)
		if err != nil {
			return nil, "urn:stackkit:snapshot-anchor:" + anchor.ID, err
		}
		return []applicationlifecycle.Evidence{{
			Kind: "snapshot-anchor", Ref: ref, Digest: anchor.ID,
		}}, ref, nil
	case nativeV2BackupRestore:
		restore, ok := result.(backuplifecycle.RestoreResult)
		if !ok {
			return nil, "urn:stackkit:restore-operation:" + request.OperationID,
				errors.New("native restore runtime returned no restore result")
		}
		snapshotRef, err := backuplifecycle.SnapshotAnchorEvidenceRef(request.SnapshotAnchorID)
		if err != nil {
			return nil, "urn:stackkit:snapshot-anchor:" + request.SnapshotAnchorID, err
		}
		resultRef, err := backuplifecycle.RestoreResultEvidenceRef(restore.ID)
		if err != nil {
			return nil, "urn:stackkit:restore-result:" + restore.ID, err
		}
		return []applicationlifecycle.Evidence{
			{Kind: "snapshot-anchor", Ref: snapshotRef, Digest: request.SnapshotAnchorID},
			{Kind: "restore-result", Ref: resultRef, Digest: restore.ID},
			{Kind: "owner-observation", Ref: resultRef + "#verification", Digest: restore.ID},
		}, resultRef, nil
	default:
		return nil, "", nil
	}
}

func inspectNativeV2BackupAuthority(ctx context.Context, workspace, requestedSpec string) (nativeV2BackupAuthority, error) {
	if err := requireModernBackupSource(workspace, requestedSpec); err != nil {
		return nativeV2BackupAuthority{}, err
	}
	// The applied inspection contains the generated one, and each resolves the
	// whole plan. The generated one runs alone only to name the reason when
	// nothing current is applied.
	applied, appliedErr := inspectNativeV2BackupAppliedAuthority(ctx, workspace, requestedSpec, modernHomeBackupAdmitted(ctx))
	current := applied
	if appliedErr != nil {
		generated, err := inspectNativeV2Authority(ctx, workspace, requestedSpec, nativeV2InspectionOptions{backup: true})
		if err != nil {
			return nativeV2BackupAuthority{}, err
		}
		current = generated
	}
	// Deny unsupported application data operations from the verified current
	// delivery contract before opening Kopia or reading a historical checkpoint.
	if err := requireNativeBackupDelivery(workspace, current.Plan, current.Owner.Binding); err != nil {
		return nativeV2BackupAuthority{}, err
	}
	if appliedErr != nil {
		return nativeV2BackupAuthority{}, appliedErr
	}
	return buildNativeV2BackupAuthorityFromApplied(workspace, applied)
}

func buildNativeV2BackupAuthorityFromApplied(workspace string, applied nativeV2AppliedAuthority) (nativeV2BackupAuthority, error) {
	if err := requireNativeBackupDelivery(workspace, applied.Plan, applied.Owner.Binding); err != nil {
		return nativeV2BackupAuthority{}, err
	}
	heldRoot, err := confinedfs.Open(applied.WorkspaceRoot)
	if err != nil {
		return nativeV2BackupAuthority{}, err
	}
	defer heldRoot.Close()
	transaction, err := heldRoot.BeginTransaction()
	if err != nil {
		return nativeV2BackupAuthority{}, err
	}
	defer transaction.Close()
	coreModuleRef, policyArtifactRequirement, err := nativeV2BackupPolicyRequirement(
		applied.Plan, applied.Owner.Binding.SiteRef, applied.Owner.Binding.NodeRef,
	)
	if err != nil {
		return nativeV2BackupAuthority{}, err
	}
	_, _, policy, err := readNativeV2BackupPolicyForArtifact(
		transaction, applied.Manifest, policyArtifactRequirement.ID,
	)
	if err != nil {
		return nativeV2BackupAuthority{}, err
	}
	if policy.Target.SiteRef != applied.Owner.Binding.SiteRef || policy.Target.NodeRef != applied.Owner.Binding.NodeRef {
		return nativeV2BackupAuthority{}, errors.New("local Kopia policy target differs from owner custody")
	}
	if policy.Source.CoreModuleRef != coreModuleRef {
		return nativeV2BackupAuthority{}, errors.New("local Kopia policy source differs from the applied Core profile")
	}
	policy, policyArtifact, policyDigest, err := extendedBackupPolicy(workspace, policy)
	if err != nil {
		return nativeV2BackupAuthority{}, err
	}
	return nativeV2BackupAuthority{
		OwnerRef: applied.OwnerRef, AuthorityRef: applied.AuthorityRef, WorkspaceRoot: applied.WorkspaceRoot,
		OutputRoot: applied.OutputRoot, Plan: applied.Plan, Lineage: applied.Lineage,
		PolicyDigest: policyDigest, PolicyArtifact: policyArtifact, Policy: policy, AppliedAuthority: &applied,
	}, nil
}
func verifyNativeV2BackupRestore(
	ctx context.Context,
	expected nativeV2BackupAuthority,
	request backuplifecycle.RestoreVerificationRequest,
	requireApplicationObservation bool,
	activationScope ...nativeRestoreActivationScope,
) (backuplifecycle.RestoreVerification, error) {
	if expected.HistoricalStable != nil {
		return verifyPublishedStableBackupRestore(ctx, expected, request)
	}
	current, err := inspectHomeBackupAuthorityForRequest(ctx, expected.WorkspaceRoot, specFile)
	if err != nil {
		return backuplifecycle.RestoreVerification{}, err
	}
	if !sameNativeV2BackupAuthority(expected, current) ||
		request.OwnerRef != current.OwnerRef ||
		request.AuthorizationLineage != current.Lineage ||
		request.SnapshotAnchorID == "" ||
		request.OperationID == "" ||
		request.StagingPath != backuplifecycle.RestoreStagingPath(request.OperationID) {
		return backuplifecycle.RestoreVerification{}, errors.New("native v2 restore target authority changed before live post-verification")
	}
	return verifyNativeV2CurrentRuntime(ctx, current, requireApplicationObservation, activationScope...)
}

// verifyNativeV2CurrentRuntime proves, read-only, that the exact current
// native v2 authority still has a ready local runtime and Owner closure. It is
// shared by the staged-restore post-verifier and the Advanced restore drill.
func verifyNativeV2CurrentRuntime(
	ctx context.Context,
	current nativeV2BackupAuthority,
	requireApplicationObservation bool,
	activationScope ...nativeRestoreActivationScope,
) (backuplifecycle.RestoreVerification, error) {
	if current.Retained != nil {
		return verifyRetainedBackupRuntime(ctx, current)
	}
	gate := newArchitectureV2ExecutionGate()
	reader, err := gate.newAuthority()
	if err != nil {
		return backuplifecycle.RestoreVerification{}, err
	}
	if closer, ok := reader.(interface{ Close() error }); ok {
		defer func() { _ = closer.Close() }()
	}
	planPath := filepath.Join(
		current.WorkspaceRoot,
		filepath.FromSlash(current.OutputRoot),
		".stackkit",
		"resolved-plan.json",
	)
	plan, err := reader.ReadCanonicalPlan(planPath)
	if err != nil {
		return backuplifecycle.RestoreVerification{}, err
	}
	if plan.Binding() != current.Lineage.Binding || plan.OutputRoot() != current.OutputRoot {
		return backuplifecycle.RestoreVerification{}, errors.New("native v2 restore post-verifier read a different canonical Plan")
	}
	_, manifestPath, _ := plan.MetadataPaths(current.WorkspaceRoot)
	manifest, err := generationartifact.ReadManifest(manifestPath)
	if err != nil {
		return backuplifecycle.RestoreVerification{}, err
	}
	appliedRequests, err := nativeV2RestoreAppliedRequests(ctx, current.WorkspaceRoot, plan, manifest)
	if err != nil {
		return backuplifecycle.RestoreVerification{}, err
	}
	verifyLocal := verifyArchitectureV2LocalState
	if modernHomeBackupAdmitted(ctx) {
		verifyLocal = verifyArchitectureV2LocalBackupState
	}
	owner, runtime, err := verifyLocal(
		ctx,
		current.WorkspaceRoot,
		plan,
		manifest,
		false,
		appliedRequests...,
	)
	if err != nil {
		return backuplifecycle.RestoreVerification{}, err
	}
	// A member backup is bound to member:<site>/<node>. Verify still names
	// the Home owner; the member binding is what has to match the record.
	boundOwner := owner.OwnerRef
	if current.Lineage.Member {
		if owner.Member == nil {
			boundOwner = ""
		} else {
			boundOwner = localevidence.MemberLocalOwnerRef(owner.Member.Binding)
		}
	}
	if runtime == nil || runtime.Status != "ready" ||
		runtime.ServiceCount == 0 || runtime.ProbeCount == 0 ||
		boundOwner != current.OwnerRef ||
		owner.OwnerBindingDigest != current.Lineage.OwnerBindingDigest ||
		owner.PocketIDSubject != current.Lineage.PocketIDSubject {
		return backuplifecycle.RestoreVerification{}, errors.New("native v2 restore post-verifier did not prove the current local service and Owner closure")
	}
	if requireApplicationObservation {
		if err := verifyNativeV2BackupApplications(ctx, current, activationScope...); err != nil {
			return backuplifecycle.RestoreVerification{}, err
		}
	}
	return backuplifecycle.RestoreVerification{
		APIVersion:         "stackkit.local-backup-restore-verification/v1",
		OwnerRef:           boundOwner,
		OwnerBindingDigest: owner.OwnerBindingDigest,
		PocketIDSubject:    owner.PocketIDSubject,
		PlanHash:           current.Lineage.Binding.PlanHash,
		ServicesVerified:   true,
		VerifiedAt:         time.Now().UTC(),
	}, nil
}

var loadNativeV2RestoreAppliedRequest = loadArchitectureV2AppliedRuntimeRequest

// nativeV2RestoreAppliedRequests supplies the live Cloud core post-verifier
// with the sealed request of the verified Apply, exactly as `stackkit verify`
// does; a zero-value request fails its own validation (kombify-StackKits-v6jg).
// That core is Cloud Kit, and the Cloud server of a Modern Homelab. The
// Basement live verifier, including Home, reads its runtime custody instead.
func nativeV2RestoreAppliedRequests(
	ctx context.Context,
	workspace string,
	plan generationartifact.VerifiedPlan,
	manifest generationartifact.ArtifactManifest,
) ([]runtimeexecutor.ExecutionRequest, error) {
	kitSlug, _, err := architectureV2LocalVerifyIdentity(plan)
	if err != nil {
		return nil, err
	}
	if kitSlug != "cloud-kit" && !(architectureV2ModernPlan(plan) && architectureV2WorkspaceIsMember(workspace)) {
		return nil, nil
	}
	request, err := loadNativeV2RestoreAppliedRequest(ctx, workspace, plan, manifest)
	if err != nil {
		return nil, fmt.Errorf("load the applied Cloud runtime request for restore post-verification: %w", err)
	}
	return []runtimeexecutor.ExecutionRequest{request}, nil
}

// errBackupSourceAbsent is the one case where the applied plan holds no backup
// source policy artifact at all for this node: the kit core owns no local
// backup source. A plan with more than one, or with an incomplete artifact, is
// a plan integrity defect and stays an untyped error. Callers outside the
// status read keep this error's text unchanged.
var errBackupSourceAbsent = errors.New(
	"native v2 backup requires exactly one applied Basement core or Cloud standalone core source-policy artifact",
)

// backupSourceUnavailableError reports, on the status read, a server whose
// applied kit core owns no local backup source (the Coolify Cloud core, or a
// node of a multi-node kit that does not run the backup runtime). It is a fact
// of the kit's layout, not of configuration, so no local command can make a
// backup of this server readable; the guidance names where the backup of this
// kit is made.
type backupSourceUnavailableError struct{ cause error }

func (e *backupSourceUnavailableError) Error() string { return e.cause.Error() }

func (e *backupSourceUnavailableError) Unwrap() error { return e.cause }

func (e *backupSourceUnavailableError) Guidance() []string {
	return []string{
		"This server has no local backup source: its applied kit core owns no backup repository, so there is nothing here to check.",
		"Modern Homelab: the backup is made by the home server; run the check there.",
	}
}

// errBackupNothingToProtect refuses a backup on demand of a server whose
// source policy names no volume.
var errBackupNothingToProtect = errors.New("this server runs no application with data, so there is nothing to back up")

// backupStackNotAppliedError reports, on the status read, a workspace that
// records no completed Apply and holds no backup custody. A backup follows the
// first Apply, so there is nothing to repair; without this reason the owner
// and the Guard saw the same generic failure as for an unreadable repository.
type backupStackNotAppliedError struct{ cause error }

func (e *backupStackNotAppliedError) Error() string {
	return "no completed Apply is recorded in this workspace, so there is no backup to check: " + e.cause.Error()
}

func (e *backupStackNotAppliedError) Unwrap() error { return e.cause }

func (e *backupStackNotAppliedError) Guidance() []string {
	return []string{
		"No completed Apply is recorded in this server's StackKits workspace, so no backup exists here to check.",
		"Finish the installation with `stackkit apply` (on a server managed by kombify: deploy the stack in Homelab), then set the backup up.",
	}
}

// backupStatusBeforeFirstApply reports true only when there is positive
// evidence that the workspace has never completed an Apply (either no
// StackSpec exists yet, or a valid StackSpec exists whose plan/apply artifacts
// are purely absent) and neither Apply results nor backup custody exist.
// Malformed or unreadable StackSpecs, unsafe directories, joined errors with
// non-absence causes, and typed product failures stay untouched.
func backupStatusBeforeFirstApply(workspace, requestedSpec string, cause error) bool {
	if cause == nil {
		return false
	}
	var actionable interface {
		ActionableError() actionableerror.Contract
	}
	if errors.As(cause, &actionable) {
		return false
	}
	if reason, _ := typedProductFailureReason(cause); reason != "" {
		return false
	}
	root, err := confinedfs.Open(workspace)
	if err != nil {
		return false
	}
	defer func() { _ = root.Close() }()
	transaction, err := root.BeginTransaction()
	if err != nil {
		return false
	}
	defer func() { _ = transaction.Close() }()
	for _, directory := range []string{
		path.Join(architectureV2ApplyEvidenceRoot, "results"),
		path.Join(architectureV2ApplyEvidenceRoot, "receipts"),
		backuplifecycle.CustodyDirectory,
	} {
		if exists, _, err := transaction.Exists(directory); err != nil || exists {
			return false
		}
	}

	loader := config.NewLoader(workspace)
	specPath, _, _, resolveErr := loader.ResolveStackSpecPathForRead(requestedSpec)
	if resolveErr != nil {
		return false
	}
	rawSpec, readErr := os.ReadFile(specPath) // #nosec G304 -- Path resolved by the local CLI workspace loader.
	if readErr != nil {
		if !errors.Is(readErr, os.ErrNotExist) {
			return false
		}
		// No StackSpec exists yet: accept only the expected missing-closure
		// or pure-absence error, never an unrelated inspection failure.
		return isPureExpectedAbsence(cause, errNativeV2ClosureUnavailable)
	}
	doc, parseErr := stackspecmigration.Read(rawSpec)
	if parseErr != nil || !doc.Version.IsV2() || doc.V2 == nil {
		return false
	}
	// A valid v2 StackSpec exists, so only a pure missing-artifact error
	// (e.g. resolved-plan.json / manifest / receipt not yet generated) proves
	// the stack has not been applied yet.
	return isPureExpectedAbsence(cause)
}

// isPureExpectedAbsence returns true only when every branch of a possibly
// wrapped/joined error tree resolves to os.ErrNotExist or one of the expected
// absence sentinels. Single-error wrappers are unwrapped recursively before
// checking leaf sentinels so a wrapped joined error containing a non-absence
// failure (e.g. fmt.Errorf("...: %w", errors.Join(os.ErrNotExist, os.ErrPermission)))
// is never misclassified as absence.
func isPureExpectedAbsence(err error, sentinels ...error) bool {
	if err == nil {
		return false
	}
	if joined, ok := err.(interface{ Unwrap() []error }); ok {
		errs := joined.Unwrap()
		if len(errs) == 0 {
			return false
		}
		for _, sub := range errs {
			if !isPureExpectedAbsence(sub, sentinels...) {
				return false
			}
		}
		return true
	}
	if inner := errors.Unwrap(err); inner != nil {
		return isPureExpectedAbsence(inner, sentinels...)
	}
	if errors.Is(err, os.ErrNotExist) {
		return true
	}
	for _, sentinel := range sentinels {
		if sentinel != nil && errors.Is(err, sentinel) {
			return true
		}
	}
	return false
}

// nativeV2BackupPolicyRequirement selects the one source-policy artifact and
// its applied Core runtime from the already verified Plan-owned Apply
// requirements. It does not infer a profile from generated Compose or from a
// default compute tier.
func nativeV2BackupPolicyRequirement(
	plan generationartifact.VerifiedPlan,
	siteRef string,
	nodeRef string,
) (string, generationartifact.ApplyArtifactRequirement, error) {
	requirements := plan.ApplyRequirements()
	var (
		selected generationartifact.ApplyArtifactRequirement
		matches  int
	)
	for _, candidate := range requirements.Artifacts {
		if candidate.OwnerKind != "render-instance" ||
			candidate.UnitRef != "source-policy" ||
			candidate.Kind != "native-config" || candidate.Format != "json" ||
			candidate.Mode != "0600" ||
			candidate.ExecutionClass != generationartifact.ApplyExecutionClassArtifactOnly {
			continue
		}
		if candidate.ModuleRef != localbackuppolicy.CoreModuleRef && !localbackuppolicy.IsCloudCore(candidate.ModuleRef) {
			continue
		}
		if len(candidate.SiteRefs) != 1 || candidate.SiteRefs[0] != siteRef ||
			len(candidate.NodeRefs) != 1 || candidate.NodeRefs[0] != nodeRef {
			continue
		}
		selected = candidate
		matches++
	}
	if matches == 0 {
		return "", generationartifact.ApplyArtifactRequirement{}, errBackupSourceAbsent
	}
	if matches != 1 || selected.ID == "" || selected.InstanceRef == "" || selected.OutputRef == "" {
		return "", generationartifact.ApplyArtifactRequirement{}, errors.New(
			"native v2 backup requires exactly one applied Basement core or Cloud standalone core source-policy artifact",
		)
	}
	// The Core runtime is the compose unit, or the unit named after the
	// opentofu or terramate generation target.
	coreUnitRef, err := architectureV2CoreRuntimeUnitRef(plan)
	if err != nil {
		return "", generationartifact.ApplyArtifactRequirement{}, err
	}
	runtimeMatches := 0
	for _, runtime := range requirements.RuntimeInstances {
		if runtime.OwnerKind == "module" && runtime.ModuleRef == selected.ModuleRef &&
			runtime.UnitRef == coreUnitRef && runtime.InstanceRef != "" &&
			len(runtime.SiteRefs) == 1 && runtime.SiteRefs[0] == siteRef &&
			len(runtime.NodeRefs) == 1 && runtime.NodeRefs[0] == nodeRef {
			runtimeMatches++
		}
	}
	if runtimeMatches != 1 {
		return "", generationartifact.ApplyArtifactRequirement{}, errors.New(
			"native v2 backup requires exactly one applied Core runtime for its source-policy profile",
		)
	}
	return selected.ModuleRef, selected, nil
}

func readNativeV2BackupPolicyForArtifact(
	transaction *confinedfs.Transaction,
	manifest generationartifact.ArtifactManifest,
	artifactID string,
) ([]byte, string, localbackuppolicy.Policy, error) {
	var artifact generationartifact.RenderedArtifact
	count := 0
	for _, candidate := range manifest.Artifacts {
		if candidate.ID == artifactID {
			artifact = candidate
			count++
		}
	}
	if count != 1 || artifact.Kind != "native-config" || artifact.Format != "json" ||
		artifact.Mode != "0600" || strings.TrimSpace(artifact.Path) == "" {
		return nil, "", localbackuppolicy.Policy{}, errors.New("native v2 backup requires exactly one governed local Kopia policy artifact")
	}
	raw, info, err := transaction.ReadStable(artifact.Path)
	if err != nil || !info.Mode().IsRegular() || info.Size() <= 0 || info.Size() > 64<<10 {
		return nil, "", localbackuppolicy.Policy{}, errors.New("local Kopia policy artifact is not a bounded plain file")
	}
	digest, err := localbackuppolicy.Digest(raw)
	if err != nil {
		return nil, "", localbackuppolicy.Policy{}, err
	}
	if digest != artifact.SHA256 {
		return nil, "", localbackuppolicy.Policy{}, errors.New("local Kopia policy bytes differ from the verified manifest")
	}
	policy, err := localbackuppolicy.Decode(raw)
	if err != nil {
		return nil, "", localbackuppolicy.Policy{}, err
	}
	return append([]byte(nil), raw...), digest, policy, nil
}

func currentApplyReceiptHash(
	workspace string,
	transaction *confinedfs.Transaction,
	verifiedApply architecturev2.VerifiedApplyResult,
) (string, error) {
	resultHash := verifiedApply.ResultHash()
	name := strings.TrimPrefix(resultHash, "sha256:") + ".json"
	if len(name) != 69 {
		return "", errors.New("current Apply result has an invalid content address")
	}
	receiptPath := filepath.ToSlash(filepath.Join(architectureV2ApplyEvidenceRoot, "receipts", name))
	raw, info, err := transaction.ReadStable(receiptPath)
	if err != nil || !info.Mode().IsRegular() || info.Size() <= 0 || info.Size() > 64<<10 {
		return "", errors.New("owner-signed Apply receipt is not a bounded content-addressed file")
	}
	canonicalResult, err := verifiedApply.Canonical()
	if err != nil {
		return "", err
	}
	if err := verifyOwnerApplyResultReceipt(workspace, canonicalResult, raw, resultHash); err != nil {
		return "", fmt.Errorf("verify exact owner-signed Apply receipt: %w", err)
	}
	sum := sha256.Sum256(raw)
	return "sha256:" + hex.EncodeToString(sum[:]), nil
}

func workspaceRelativeBackupPath(workspace, target string) string {
	relative, err := filepath.Rel(workspace, target)
	if err != nil {
		return target
	}
	return filepath.ToSlash(relative)
}

func normalizeNativeV2BackupOperationID(operation nativeV2BackupOperation, requested string) (string, error) {
	if operation != nativeV2BackupRun && operation != nativeV2BackupRestore && operation != nativeV2BackupAbandon {
		return "", nil
	}
	requested = strings.TrimSpace(requested)
	if requested == "" {
		if operation == nativeV2BackupAbandon {
			return "", errors.New("restore abandonment requires an exact --operation-id")
		}
		random := make([]byte, 8)
		if _, err := rand.Read(random); err != nil {
			return "", fmt.Errorf("generate backup operation ID: %w", err)
		}
		prefix := "backup-"
		if operation == nativeV2BackupRestore {
			prefix = "restore-"
		}
		requested = prefix + time.Now().UTC().Format("20060102T150405Z") + "-" + hex.EncodeToString(random)
	}
	if !nativeV2BackupOperationIDPattern.MatchString(requested) {
		return "", errors.New("--operation-id must be 1-128 portable non-secret characters")
	}
	return requested, nil
}

func sameNativeV2BackupAuthority(left, right nativeV2BackupAuthority) bool {
	return left.OwnerRef == right.OwnerRef &&
		left.AuthorityRef == right.AuthorityRef &&
		left.WorkspaceRoot == right.WorkspaceRoot &&
		left.OutputRoot == right.OutputRoot &&
		bytes.Equal(left.Plan.Canonical(), right.Plan.Canonical()) &&
		left.PolicyDigest == right.PolicyDigest &&
		left.Lineage == right.Lineage &&
		bytes.Equal(left.PolicyArtifact, right.PolicyArtifact) &&
		reflect.DeepEqual(left.Policy, right.Policy) &&
		(left.Retained == nil) == (right.Retained == nil) &&
		samePublicUpgradeBridge(left.HistoricalStable, right.HistoricalStable)
}

// samePublicUpgradeBridge compares two historical upgrade bridges across a lock
// re-inspection without rejecting fresh wall-clock observation timestamps from
// repeated `verify --offline` / `verify` calls. Every authoritative plan,
// owner, apply, runtime, service, health, route, and release field stays exact.
func samePublicUpgradeBridge(left, right *publicUpgradeBridge) bool {
	if left == nil || right == nil {
		return left == right
	}
	normalizedLeft := *left
	normalizedRight := *right
	normalizedLeft.Verify = normalizeVerifyReportForAuthorityComparison(left.Verify)
	normalizedRight.Verify = normalizeVerifyReportForAuthorityComparison(right.Verify)
	normalizedLeft.LiveVerify = normalizeVerifyReportForAuthorityComparison(left.LiveVerify)
	normalizedRight.LiveVerify = normalizeVerifyReportForAuthorityComparison(right.LiveVerify)
	return reflect.DeepEqual(normalizedLeft, normalizedRight)
}

func normalizeVerifyReportForAuthorityComparison(report architectureV2VerifyReport) architectureV2VerifyReport {
	if len(report.Observations) == 0 {
		return report
	}
	observations := make([]runtimeobservation.Observation, len(report.Observations))
	for i, observation := range report.Observations {
		observation.ObservedAt = time.Time{}
		if len(observation.HTTPProbes) > 0 {
			probes := make([]runtimeobservation.HTTPProbeEvidence, len(observation.HTTPProbes))
			for j, probe := range observation.HTTPProbes {
				probe.ObservedAt = time.Time{}
				probe.ObservationRef = ""
				probe.ObservationDigest = ""
				probes[j] = probe
			}
			observation.HTTPProbes = probes
		}
		observations[i] = observation
	}
	report.Observations = observations
	return report
}

func emitNativeV2BackupResult(cmd *cobra.Command, operation nativeV2BackupOperation, result any) error {
	if backupOutputJSON {
		return writeCommandResult(cmd, cmd.CommandPath(), result)
	}
	if noop, ok := result.(nativeBackupScheduleNoop); ok {
		reason := "the approved schedule has no pending UTC slot"
		if noop.State == nativeBackupNothingToProtect {
			reason = "this server runs no application with data"
		}
		_, err := fmt.Fprintf(cmd.OutOrStdout(), "No new snapshot: %s.\n", reason)
		return err
	}
	if retained, ok := result.(retainedBackupStatus); ok {
		if _, err := fmt.Fprintf(cmd.OutOrStdout(), "Warning: %s (%s)\nShowing backups for the last verified Apply.\n", retained.Warning.Message, retained.Warning.ReasonCode); err != nil {
			return err
		}
		result = backupStatusWithOffsite{RepositoryStatus: retained.RepositoryStatus, Offsite: retained.Offsite}
	}
	if status, ok := result.(backupStatusWithOffsite); operation == nativeV2BackupStatus && ok {
		if _, err := fmt.Fprintf(cmd.OutOrStdout(), "Repository ready: %t\nConsistency: %s\n", status.Ready, status.Consistency); err != nil {
			return err
		}
		if coverage := status.Coverage; coverage != nil {
			if _, err := fmt.Fprintf(cmd.OutOrStdout(), "Recovery mode: %s\nSelected source volumes: %s\nPolicy exclusions: %s\nIndependent off-host recovery: %s\nApplication data/client recovery: %s\n",
				coverage.RecoveryMode, strings.Join(coverage.ManagedVolumeNames, ", "), strings.Join(coverage.ExcludePaths, ", "),
				coverage.OffHostRecovery, coverage.ApplicationRecovery); err != nil {
				return err
			}
		}
		if status.History != nil {
			if status.History.Issue != "" {
				if _, err := fmt.Fprintf(cmd.OutOrStdout(), "History: %s\n", status.History.Issue); err != nil {
					return err
				}
			}
			if len(status.History.RecoveryPoints) != 0 {
				if _, err := fmt.Fprintln(cmd.OutOrStdout(), "Recorded recovery points (historical content has not been checked):"); err != nil {
					return err
				}
				for _, point := range status.History.RecoveryPoints {
					plan := "historical plan"
					if point.CurrentPlan {
						plan = "current plan"
					}
					if _, err := fmt.Fprintf(cmd.OutOrStdout(), "  %s  %s  [%s, %s]\n",
						point.RecordedAt.Format(time.RFC3339), point.EvidenceID, plan, point.State); err != nil {
						return err
					}
				}
				if _, err := fmt.Fprintln(cmd.OutOrStdout(), "Select a point with: stackkit backup restore <snapshot-anchor-id> --owner-approve"); err != nil {
					return err
				}
			}
			for _, event := range []struct {
				label string
				age   backuplifecycle.EvidenceAge
			}{{"Snapshot receipt", status.History.Snapshot}, {"Staged restore receipt", status.History.StagedRestore}} {
				text := event.age.State
				if event.age.RecordedAt != nil {
					text += " at " + event.age.RecordedAt.Format(time.RFC3339)
					if !event.age.CurrentPlan {
						text += " [historical plan]"
					}
				}
				if event.age.AgeSeconds != nil {
					text += fmt.Sprintf(" (%s ago)", (time.Duration(*event.age.AgeSeconds) * time.Second).String())
				}
				if _, err := fmt.Fprintf(cmd.OutOrStdout(), "%s: %s\n", event.label, text); err != nil {
					return err
				}
			}
			if availability := status.History.Availability; availability != nil {
				if _, err := fmt.Fprintf(cmd.OutOrStdout(), "Snapshot manifest: %s", availability.State); err != nil {
					return err
				}
				if availability.Reason != "" {
					if _, err := fmt.Fprintf(cmd.OutOrStdout(), " (%s)", availability.Reason); err != nil {
						return err
					}
				}
				if _, err := fmt.Fprintln(cmd.OutOrStdout()); err != nil {
					return err
				}
			}
			for _, objective := range status.History.RecoveryObjectives {
				if _, err := fmt.Fprintf(cmd.OutOrStdout(), "Recovery objective %s: snapshot age %s (limit %ds); application recovery %s (limit %ds)\n",
					objective.BindingRef, objective.DataLoss.State, objective.DataLoss.LimitSeconds,
					objective.RecoveryTime.State, objective.RecoveryTime.LimitSeconds); err != nil {
					return err
				}
			}
		}
		if offsite := status.Offsite; offsite != nil {
			text := "no copy yet"
			if offsite.State != "" {
				text = offsite.State + " at " + offsite.Time.Format(time.RFC3339)
			}
			if offsite.Reason != "" {
				text += " (" + offsite.Reason + ")"
			}
			if _, err := fmt.Fprintf(cmd.OutOrStdout(), "Off-site copy: %s\n", text); err != nil {
				return err
			}
		}
		_, err := fmt.Fprintln(cmd.OutOrStdout(), "A recorded receipt or present manifest does not prove complete backup content or successful application recovery.")
		return err
	}
	if copied, ok := result.(backupRunResult); ok && copied.Offsite != nil {
		_, err := fmt.Fprintf(cmd.OutOrStdout(), "Native v2 backup %s completed\nOff-site copy: %s (%s)\n", operation, copied.Offsite.State, copied.Offsite.Consistency)
		return err
	}
	if restored, ok := result.(backuplifecycle.RestoreResult); ok && operation == nativeV2BackupRestore {
		// The staged copy is not live yet. Without this ID the owner could not
		// take the step that brings the data back.
		_, err := fmt.Fprintf(cmd.OutOrStdout(), "The backup is checked and ready beside the live data; nothing has changed yet.\nBring it back with: stackkit backup restore activate %s --owner-approve\nOne application only: add --workload <name>\n", restored.ID)
		return err
	}
	_, err := fmt.Fprintf(cmd.OutOrStdout(), "Native v2 backup %s completed\n", operation)
	return err
}

// backupStatusWithOffsite adds the copy in an attached store, when there is one.
type backupStatusWithOffsite struct {
	backuplifecycle.RepositoryStatus
	Offsite *attachedCopyStatus `json:"offsite,omitempty"`
}

type retainedBackupStatus struct {
	backuplifecycle.RepositoryStatus
	Offsite         *attachedCopyStatus   `json:"offsite,omitempty"`
	AppliedPlanHash string                `json:"appliedPlanHash"`
	Warning         retainedBackupWarning `json:"warning"`
}

type retainedBackupWarning struct {
	ReasonCode       string   `json:"reasonCode"`
	Message          string   `json:"message"`
	AccessPolicyRefs []string `json:"accessPolicyRefs,omitempty"`
}
