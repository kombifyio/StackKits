package commands

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/signal"
	"regexp"
	"strings"
	"syscall"
	"time"

	"github.com/kombifyio/stackkits/internal/advancedcapability"
	"github.com/kombifyio/stackkits/internal/advancedtrust"
	"github.com/kombifyio/stackkits/internal/architecturev2"
	"github.com/kombifyio/stackkits/internal/backuplifecycle"
	"github.com/kombifyio/stackkits/internal/confinedfs"
	"github.com/kombifyio/stackkits/internal/fleetmember"
	"github.com/kombifyio/stackkits/internal/localevidence"
	"github.com/kombifyio/stackkits/internal/resolvedplan"
	"github.com/spf13/cobra"

	wire "github.com/kombifyio/stackkits/contracts/advancedcapability"
)

// The Advanced restore drill proves that a backup anchor can be restored
// without touching live application data: it verifies the running runtime,
// creates or selects a snapshot anchor, stages a restore of that anchor,
// verifies the staged tree, removes the staging area, and re-verifies the
// live runtime. It never activates the staged data.

const (
	restoreDrillReportSchema   = "stackkit.restore-drill-report/v1"
	restoreDrillCommandName    = "advanced restore-drill run"
	restoreDrillRolloutPrefix  = "advanced.restore-drill."
	restoreDrillCleanupTimeout = 5 * time.Minute

	restoreDrillPhaseVerifyRuntime       = "verify-runtime"
	restoreDrillPhaseBackup              = "backup"
	restoreDrillPhaseSelectAnchor        = "select-anchor"
	restoreDrillPhaseCheckSpace          = "check-space"
	restoreDrillPhaseStageRestore        = "stage-restore"
	restoreDrillPhaseVerifyStaged        = "verify-staged-restore"
	restoreDrillPhaseCleanupStaging      = "cleanup-staging"
	restoreDrillPhaseVerifyLiveUnchanged = "verify-live-unchanged"

	restoreDrillStatusSucceeded = "succeeded"
	restoreDrillStatusFailed    = "failed"
	restoreDrillStatusSkipped   = "skipped"
)

var restoreDrillIDPattern = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{7,99}$`)

var (
	advancedRestoreDrillCapability   string
	advancedRestoreDrillHomeGrant    string
	advancedRestoreDrillAnchor       string
	advancedRestoreDrillOperationID  string
	advancedRestoreDrillWorkload     string
	advancedRestoreDrillOwnerApprove bool
	advancedRestoreDrillJSON         bool
)

var advancedRestoreDrillCmd = &cobra.Command{
	Use:   "restore-drill",
	Short: "Run capability-gated native restore drills",
}

var advancedRestoreDrillRunCmd = &cobra.Command{
	Use:   "run",
	Short: "Stage and verify a restore of a backup anchor without activation",
	Long: `Run a native v2 restore drill as an Advanced operation.

The drill is admitted only with an offline-verified capability that allows
restore.drill, the local Owner-approved issuer trust, and explicit
--owner-approve. It verifies the current runtime, creates a new snapshot
anchor (or validates --anchor in local custody), checks that the restored copy
fits, stages a restore of that anchor, verifies the staged tree, removes the
staging area, and verifies that the live runtime is unchanged. Staged data is
never activated. A drill that fails leaves no copy and no open restore; what a
killed one left is removed by the next drill or backup run.

The Cloud server of a Modern Homelab holds no Owner key and takes no
capability. It drills one of its own backups with the approval Home signed for
it ("stackkit fleet authorize-member-restore-drill"): --home-authorization
together with the same --anchor and --operation-id.`,
	Example: `  stackkit advanced restore-drill run --capability capability.json --owner-approve --json

  # On the Cloud server of a Modern Homelab
  stackkit advanced restore-drill run --home-authorization member-restore-drill.json \
    --anchor sha256:... --operation-id nightly-drill-1 --owner-approve --json`,
	Args: cobra.NoArgs,
	RunE: runAdvancedRestoreDrill,
}

func init() {
	flags := advancedRestoreDrillRunCmd.Flags()
	flags.StringVar(&advancedRestoreDrillCapability, "capability", "",
		"Path to a canonical stackkit.advanced-capability/v1 file that allows restore.drill")
	flags.StringVar(&advancedRestoreDrillHomeGrant, "home-authorization", "",
		"On a Cloud member: path to Home's signed approval of exactly this drill")
	flags.StringVar(&advancedRestoreDrillAnchor, "anchor", "",
		"Existing sha256 snapshot-anchor ID to drill; a new backup anchor is created when omitted")
	flags.StringVar(&advancedRestoreDrillOperationID, "operation-id", "",
		"Stable lowercase drill ID (8-100 characters); generated when omitted")
	flags.StringVar(&advancedRestoreDrillWorkload, "workload", "",
		"Recover and verify one PostgreSQL-backed application into an isolated clone target")
	flags.BoolVar(&advancedRestoreDrillOwnerApprove, "owner-approve", false,
		"Explicitly approve the drill's backup and staged restore side effects")
	flags.BoolVar(&advancedRestoreDrillJSON, "json", false,
		"Emit stackkit.command-result/v1 JSON")
	advancedRestoreDrillCmd.AddCommand(advancedRestoreDrillRunCmd)
	advancedCmd.AddCommand(advancedRestoreDrillCmd)
}

// restoreDrillReport is the stackkit.restore-drill-report/v1 subject.
type restoreDrillReport struct {
	BackupRenewal       *wire.BackupRenewal         `json:"backupRenewal,omitempty"`
	ApplicationRecovery *applicationRecoveryReceipt `json:"applicationRecovery,omitempty"`
	BackupSurvival      json.RawMessage             `json:"backupSurvival,omitempty"`
	SchemaVersion       string                      `json:"schemaVersion"`
	Mode                string                      `json:"mode"`
	Operation           string                      `json:"operation"`
	DrillID             string                      `json:"drillId"`
	Status              string                      `json:"status"`
	CapabilityID        string                      `json:"capabilityId"`
	AnchorID            string                      `json:"anchorId"`
	AnchorSource        string                      `json:"anchorSource"`
	KopiaSnapshotIDs    []string                    `json:"kopiaSnapshotIds"`
	RestoreResultID     string                      `json:"restoreResultId"`
	StagingPath         string                      `json:"stagingPath"`
	StagingRemoved      bool                        `json:"stagingRemoved"`
	Space               *restoreDrillSpace          `json:"space,omitempty"`
	ReasonCode          string                      `json:"reasonCode,omitempty"`
	Activated           bool                        `json:"activated"`
	Phases              []restoreDrillPhase         `json:"phases"`
	Verification        []restoreDrillCheck         `json:"verification"`
	StartedAt           time.Time                   `json:"startedAt"`
	CompletedAt         time.Time                   `json:"completedAt"`
}

type restoreDrillPhase struct {
	Name       string    `json:"name"`
	Status     string    `json:"status"`
	StartedAt  time.Time `json:"startedAt"`
	DurationMS int64     `json:"durationMs"`
	Error      string    `json:"error,omitempty"`
}

type restoreDrillCheck struct {
	Name   string `json:"name"`
	Status string `json:"status"`
	Detail string `json:"detail,omitempty"`
}

type advancedRestoreDrillScope struct {
	StackID     string
	OwnerRef    string
	TrustSHA256 string
	Trust       advancedcapability.TrustBundle
}

type advancedRestoreDrillAdmission struct {
	grant         advancedcapability.Grant
	capabilityRaw []byte
	scope         advancedRestoreDrillScope
}

// advancedRestoreDrillStaging is one drill's staged-restore area. Verify is
// read-only; Remove deletes only the drill's staged tree.
type advancedRestoreDrillStaging interface {
	Verify(context.Context, backuplifecycle.RestoreResult) ([]restoreDrillCheck, error)
	Remove(context.Context) error
}

type advancedRestoreDrillDependencies struct {
	scope         func(workspace string) (advancedRestoreDrillScope, error)
	verifyRuntime func(context.Context, nativeV2BackupAuthority) (backuplifecycle.RestoreVerification, error)
	loadAnchor    func(workspace, anchorID string) (backuplifecycle.SnapshotAnchor, error)
	space         func(ctx context.Context, authority nativeV2BackupAuthority, anchorID, operationID string) (backuplifecycle.RestoreSpace, error)
	discard       func(ctx context.Context, authority nativeV2BackupAuthority, operationID string) error
	staging       func(ctx context.Context, workspace string, authority nativeV2BackupAuthority, drillID, stagingPath string) (advancedRestoreDrillStaging, error)
	now           func() time.Time
}

var advancedRestoreDrillDeps = advancedRestoreDrillDependencies{
	scope:         advancedRestoreDrillScopeFromWorkspace,
	verifyRuntime: verifyRestoreDrillRuntime,
	loadAnchor:    backuplifecycle.LoadSnapshotAnchor,
	space:         restoreDrillSpaceFromRuntime,
	discard:       discardRestoreDrillStaging,
	staging:       newRestoreDrillStaging,
	now:           time.Now,
}

type restoreDrillFailedError struct{ cause error }

func (err *restoreDrillFailedError) Error() string {
	return "advanced restore drill failed: " + err.cause.Error()
}

func (err *restoreDrillFailedError) Unwrap() error { return err.cause }

func runAdvancedRestoreDrill(cmd *cobra.Command, _ []string) error {
	ctx := cmd.Context()
	if ctx == nil {
		ctx = context.Background()
	}
	// A managed run that is cancelled still ends its restore and cleans up.
	ctx, stopSignals := signal.NotifyContext(ctx, os.Interrupt, syscall.SIGTERM)
	defer stopSignals()
	workspace := getWorkDir()
	member, err := localevidence.IsFleetMember(workspace)
	if err != nil {
		return writeRestoreDrillDenial(cmd, "", err)
	}
	capabilityPath := strings.TrimSpace(advancedRestoreDrillCapability)
	homeGrantPath := strings.TrimSpace(advancedRestoreDrillHomeGrant)
	switch {
	case member && homeGrantPath == "":
		return writeRestoreDrillDenial(cmd, "", fleetmember.ErrRestoreDrillRequired)
	case member && capabilityPath != "":
		return writeRestoreDrillDenialCode(cmd, "restore_drill_request_invalid",
			"a Cloud member takes no capability; Home verified it when it signed --home-authorization")
	case !member && homeGrantPath != "":
		return writeRestoreDrillDenialCode(cmd, "restore_drill_request_invalid",
			"--home-authorization is for a Cloud member; this workspace holds its own Owner custody")
	case !member && capabilityPath == "":
		// Standard Mode has no capability and is denied like every other
		// Advanced operation.
		return writeRestoreDrillDenial(cmd, "", &advancedcapability.Denial{
			Code:   advancedcapability.ReasonCapabilityUnavailable,
			Field:  "capability",
			Detail: "advanced restore drill requires an offline-verifiable capability",
		})
	}
	if !advancedRestoreDrillOwnerApprove {
		return writeRestoreDrillDenialCode(cmd, "owner_approval_required",
			"advanced restore drill requires explicit --owner-approve")
	}
	anchorID := strings.TrimSpace(advancedRestoreDrillAnchor)
	if anchorID != "" && !nativeV2BackupDigestPattern.MatchString(anchorID) {
		return writeRestoreDrillDenialCode(cmd, "restore_drill_request_invalid",
			"--anchor must be a sha256 snapshot-anchor ID")
	}
	drillID, err := normalizeRestoreDrillID(advancedRestoreDrillOperationID)
	if err != nil {
		return writeRestoreDrillDenialCode(cmd, "restore_drill_request_invalid", err.Error())
	}
	workloadRef, err := validateRestoreDrillWorkloadFlag(advancedRestoreDrillWorkload)
	if err != nil {
		return writeRestoreDrillDenialCode(cmd, "restore_drill_request_invalid", err.Error())
	}

	if member && (anchorID == "" || strings.TrimSpace(advancedRestoreDrillOperationID) == "") {
		return writeRestoreDrillDenialCode(cmd, "restore_drill_request_invalid",
			"a Cloud member needs the --anchor and --operation-id Home approved")
	}
	if workloadRef != "" && (member || restoreDrillOnModernHomelab(workspace)) {
		return writeRestoreDrillDenialCode(cmd, "restore_drill_request_invalid",
			"--workload does not run on a Modern Homelab yet; the drill of the whole server does")
	}
	now := advancedRestoreDrillDeps.now().UTC().Truncate(time.Second)
	// Capability, trust and Owner scope, or on a Cloud member Home's approval,
	// are verified before any backup, staging, lock or journal side effect.
	admit := func(now time.Time) (advancedRestoreDrillAdmission, error) {
		return admitAdvancedRestoreDrill(workspace, resolvePathFromWorkDir(workspace, capabilityPath), now)
	}
	if member {
		admit = func(now time.Time) (advancedRestoreDrillAdmission, error) {
			return admitMemberRestoreDrill(workspace, resolvePathFromWorkDir(workspace, homeGrantPath), drillID, anchorID, now)
		}
	}
	admission, err := admit(now)
	if err != nil {
		return writeRestoreDrillDenial(cmd, drillID, err)
	}

	report := restoreDrillReport{
		SchemaVersion: restoreDrillReportSchema, Mode: "advanced",
		Operation: advancedcapability.OperationRestoreDrill, DrillID: drillID,
		Status: restoreDrillStatusFailed, CapabilityID: admission.grant.CapabilityID,
		KopiaSnapshotIDs: []string{}, Phases: []restoreDrillPhase{},
		Verification: []restoreDrillCheck{}, StartedAt: time.Now().UTC(),
	}
	drillErr := executeAdvancedRestoreDrill(admitModernHomeBackup(ctx), workspace, admit, admission, anchorID, workloadRef, &report)
	report.CompletedAt = time.Now().UTC()
	report.Activated = false
	if drillErr == nil {
		report.Status = restoreDrillStatusSucceeded
	} else {
		report.ReasonCode = restoreDrillReasonCode(drillErr)
		drillErr = &restoreDrillFailedError{cause: drillErr}
	}
	return writeRestoreDrillReport(cmd, report, drillErr)
}

func executeAdvancedRestoreDrill(
	ctx context.Context,
	workspace string,
	admit func(time.Time) (advancedRestoreDrillAdmission, error),
	admission advancedRestoreDrillAdmission,
	anchorID, workloadRef string,
	report *restoreDrillReport,
) error {
	initial, err := inspectNativeV2BackupAuthorityForRequest(ctx, workspace, specFile)
	if err != nil {
		return fmt.Errorf("restore drill authority: %w", err)
	}
	if initial.HistoricalStable != nil {
		return errors.New("restore drill requires a native v2 applied authority")
	}
	if workloadRef != "" {
		if _, _, err := admitRestoreDrillWorkloadTarget(initial, workloadRef); err != nil {
			return err
		}
	}
	if err := verifyRestoreDrillBackupRenewal(initial, admission.grant, report.DrillID, advancedRestoreDrillDeps.now().UTC()); err != nil {
		return err
	}
	if admission.grant.BackupRenewal != nil {
		var cancel context.CancelFunc
		ctx, cancel = context.WithDeadline(ctx, admission.grant.ExpiresAt)
		defer cancel()
	}
	return withLifecycleMutation(workspace, restoreDrillCommandName, func() error {
		return withArchitectureV2OutputLock(workspace, initial.OutputRoot, func(*confinedfs.Transaction, *confinedfs.OutputLock) error {
			current, inspectErr := inspectNativeV2BackupAuthorityForRequest(ctx, workspace, specFile)
			if inspectErr != nil {
				return fmt.Errorf("restore drill locked authority: %w", inspectErr)
			}
			if !sameNativeV2BackupAuthority(initial, current) {
				return errors.New("restore drill authority changed while acquiring the output lock")
			}
			revalidated, admitErr := admit(advancedRestoreDrillDeps.now().UTC())
			if admitErr != nil {
				return admitErr
			}
			if !equalAdvancedRestoreDrillAdmission(admission, revalidated) {
				return errors.New("advanced restore drill authority changed after admission")
			}
			if err := verifyRestoreDrillBackupRenewal(current, revalidated.grant, report.DrillID, advancedRestoreDrillDeps.now().UTC()); err != nil {
				return err
			}
			if revalidated.grant.BackupRenewal != nil {
				if _, err := continueNativeV2Backup(ctx, nativeV2BackupConfigure, current, nativeV2BackupRequest{OperationID: report.DrillID + "-configure", OwnerApproved: true}); err != nil {
					return err
				}
				report.BackupRenewal = revalidated.grant.BackupRenewal
			}
			// What a killed drill left would take the room this one measures.
			if err := settleOpenRestoreDrills(ctx, current); err != nil {
				return fmt.Errorf("clean up after an earlier interrupted restore drill: %w", err)
			}
			return runRestoreDrillPhases(ctx, workspace, current, anchorID, workloadRef, report, revalidated.grant.ExpiresAt)
		})
	})
}

func runRestoreDrillPhases(
	ctx context.Context,
	workspace string,
	authority nativeV2BackupAuthority,
	anchorID, workloadRef string,
	report *restoreDrillReport,
	approvedUntil time.Time,
) error {
	deps := advancedRestoreDrillDeps
	drillID := report.DrillID
	restoreOperationID, err := nextRestoreDrillOperation(workspace, drillID)
	if err != nil {
		return err
	}
	stagingPath := backuplifecycle.RestoreStagingPath(restoreOperationID)
	report.StagingPath = stagingPath

	anchorPhase := restoreDrillPhaseBackup
	if anchorID != "" {
		anchorPhase = restoreDrillPhaseSelectAnchor
	}
	if err := restoreDrillRunPhase(report, restoreDrillPhaseVerifyRuntime, func() error {
		_, err := deps.verifyRuntime(ctx, authority)
		report.addCheck("live-runtime", err)
		return err
	}); err != nil {
		if workloadRef != "" {
			report.skipRemaining(anchorPhase, restoreDrillPhaseCheckSpace, restoreDrillPhaseStageRestore,
				restoreDrillPhaseVerifyStaged, restoreDrillPhaseRecoverIsolated, restoreDrillPhaseCleanupStaging, restoreDrillPhaseVerifyLiveUnchanged)
		} else {
			report.skipRemaining(anchorPhase, restoreDrillPhaseCheckSpace, restoreDrillPhaseStageRestore,
				restoreDrillPhaseVerifyStaged, restoreDrillPhaseCleanupStaging, restoreDrillPhaseVerifyLiveUnchanged)
		}
		return err
	}

	var anchor backuplifecycle.SnapshotAnchor
	if err := restoreDrillRunPhase(report, anchorPhase, func() error {
		var err error
		anchor, err = restoreDrillAnchor(ctx, workspace, authority, anchorID, drillID)
		return err
	}); err != nil {
		if workloadRef != "" {
			report.skipRemaining(restoreDrillPhaseCheckSpace, restoreDrillPhaseStageRestore, restoreDrillPhaseVerifyStaged, restoreDrillPhaseRecoverIsolated, restoreDrillPhaseCleanupStaging)
		} else {
			report.skipRemaining(restoreDrillPhaseCheckSpace, restoreDrillPhaseStageRestore, restoreDrillPhaseVerifyStaged, restoreDrillPhaseCleanupStaging)
		}
		return errors.Join(err, restoreDrillVerifyLive(ctx, workspace, authority, report))
	}
	report.AnchorID = anchor.ID
	report.AnchorSource = map[bool]string{true: "selected", false: "created"}[anchorID != ""]
	report.addSnapshotID(anchor.Snapshot.SnapshotID)

	// A copy that does not fit is refused before anything is written.
	if err := restoreDrillRunPhase(report, restoreDrillPhaseCheckSpace, func() error {
		return checkRestoreDrillSpace(ctx, authority, anchor.ID, restoreOperationID, report, approvedUntil)
	}); err != nil {
		if workloadRef != "" {
			report.skipRemaining(restoreDrillPhaseStageRestore, restoreDrillPhaseVerifyStaged, restoreDrillPhaseRecoverIsolated, restoreDrillPhaseCleanupStaging)
		} else {
			report.skipRemaining(restoreDrillPhaseStageRestore, restoreDrillPhaseVerifyStaged, restoreDrillPhaseCleanupStaging)
		}
		return errors.Join(err, restoreDrillVerifyLive(ctx, workspace, authority, report))
	}

	var (
		staging  advancedRestoreDrillStaging
		restored backuplifecycle.RestoreResult
	)
	stageErr := restoreDrillRunPhase(report, restoreDrillPhaseStageRestore, func() error {
		var err error
		staging, err = deps.staging(ctx, workspace, authority, drillID, stagingPath)
		if err != nil {
			return fmt.Errorf("prepare restore drill staging: %w", err)
		}
		if err := backuplifecycle.OpenRestoreDrill(workspace, restoreOperationID); err != nil {
			return fmt.Errorf("record the restore drill before it stages: %w", err)
		}
		raw, err := continueNativeV2Backup(ctx, nativeV2BackupRestore, authority, nativeV2BackupRequest{
			OperationID: restoreOperationID, SnapshotAnchorID: anchor.ID, OwnerApproved: true,
		})
		if err != nil {
			return err
		}
		result, ok := raw.(backuplifecycle.RestoreResult)
		if !ok {
			return errors.New("native restore runtime returned no restore result")
		}
		if result.SnapshotAnchorID != anchor.ID || result.Receipt.StagingPath != stagingPath {
			return errors.New("staged restore result differs from the drill anchor or staging area")
		}
		restored = result
		report.RestoreResultID = result.ID
		report.addSnapshotID(result.Receipt.SnapshotID)
		return nil
	})

	var verifyErr error
	if stageErr == nil {
		verifyErr = restoreDrillRunPhase(report, restoreDrillPhaseVerifyStaged, func() error {
			checks, err := staging.Verify(ctx, restored)
			report.Verification = append(report.Verification, checks...)
			return err
		})
	} else {
		report.skipRemaining(restoreDrillPhaseVerifyStaged)
	}

	var isolateErr error
	if workloadRef != "" {
		if stageErr == nil && verifyErr == nil {
			isolateErr = restoreDrillRunPhase(report, restoreDrillPhaseRecoverIsolated, func() error {
				return executeIsolatedApplicationRecoveryPhase(ctx, workspace, authority, anchor, restored, stagingPath, workloadRef, report)
			})
		} else {
			report.skipRemaining(restoreDrillPhaseRecoverIsolated)
		}
	}

	var cleanupErr error
	if staging != nil {
		cleanupErr = restoreDrillRunPhase(report, restoreDrillPhaseCleanupStaging, func() error {
			cleanupCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), restoreDrillCleanupTimeout)
			defer cancel()
			if stageErr != nil {
				// The restore may still be running inside the backup container
				// and its operation is open: it would block every later backup.
				if err := settleRestoreDrill(cleanupCtx, authority, restoreOperationID); err != nil {
					return err
				}
				report.StagingRemoved = true
				return nil
			}
			if err := staging.Remove(cleanupCtx); err != nil {
				return fmt.Errorf("%w: %w", errRestoreDrillLeftovers, err)
			}
			report.StagingRemoved = true
			return backuplifecycle.CloseRestoreDrill(workspace, restoreOperationID)
		})
	} else {
		report.skipRemaining(restoreDrillPhaseCleanupStaging)
	}
	if err := errors.Join(stageErr, verifyErr, isolateErr, cleanupErr, restoreDrillVerifyLive(ctx, workspace, authority, report)); err != nil {
		return err
	}
	return recordPhotoReadbacks(workspace, authority, report)
}

func restoreDrillAnchor(
	ctx context.Context,
	workspace string,
	authority nativeV2BackupAuthority,
	anchorID, drillID string,
) (backuplifecycle.SnapshotAnchor, error) {
	if anchorID != "" {
		anchor, err := advancedRestoreDrillDeps.loadAnchor(workspace, anchorID)
		if err != nil {
			return backuplifecycle.SnapshotAnchor{}, fmt.Errorf("load snapshot anchor from local custody: %w", err)
		}
		if anchor.ID != anchorID || anchor.OwnerRef != authority.OwnerRef {
			return backuplifecycle.SnapshotAnchor{}, errors.New("snapshot anchor is not bound to the current local Owner")
		}
		return anchor, nil
	}
	raw, err := continueNativeV2Backup(ctx, nativeV2BackupRun, authority, nativeV2BackupRequest{
		OperationID: drillID + "-backup",
	})
	if err != nil {
		return backuplifecycle.SnapshotAnchor{}, err
	}
	anchor, ok := raw.(backuplifecycle.SnapshotAnchor)
	if !ok || !nativeV2BackupDigestPattern.MatchString(anchor.ID) {
		return backuplifecycle.SnapshotAnchor{}, errors.New("native backup runtime returned no snapshot anchor")
	}
	return anchor, nil
}

// restoreDrillVerifyLive proves that the drill left the live authority and
// runtime exactly as it found them.
func restoreDrillVerifyLive(
	ctx context.Context,
	workspace string,
	authority nativeV2BackupAuthority,
	report *restoreDrillReport,
) error {
	return restoreDrillRunPhase(report, restoreDrillPhaseVerifyLiveUnchanged, func() error {
		if err := ctx.Err(); err != nil {
			return err // a cancelled drill says nothing about the live runtime
		}
		current, err := inspectNativeV2BackupAuthorityForRequest(ctx, workspace, specFile)
		if err == nil && !sameNativeV2BackupAuthority(authority, current) {
			err = errors.New("live applied authority changed during the restore drill")
		}
		if err == nil {
			_, err = advancedRestoreDrillDeps.verifyRuntime(ctx, current)
		}
		report.addCheck("live-runtime-unchanged", err)
		return err
	})
}

func restoreDrillRunPhase(report *restoreDrillReport, name string, execute func() error) error {
	phase := restoreDrillRolloutPrefix + name
	attributes := map[string]string{"drillId": report.DrillID}
	rolloutEvent(phase, "started", "restore drill phase started", attributes)
	started := time.Now().UTC()
	err := execute()
	record := restoreDrillPhase{
		Name: name, Status: restoreDrillStatusSucceeded, StartedAt: started,
		DurationMS: time.Since(started).Milliseconds(),
	}
	if err != nil {
		record.Status = restoreDrillStatusFailed
		record.Error = err.Error()
		rolloutFailure(phase, err)
	} else {
		rolloutEvent(phase, "succeeded", "restore drill phase succeeded", attributes)
	}
	report.Phases = append(report.Phases, record)
	return err
}

func (report *restoreDrillReport) skipRemaining(names ...string) {
	for _, name := range names {
		report.Phases = append(report.Phases, restoreDrillPhase{
			Name: name, Status: restoreDrillStatusSkipped, StartedAt: time.Now().UTC(),
		})
		rolloutEvent(restoreDrillRolloutPrefix+name, "skipped", "restore drill phase skipped",
			map[string]string{"drillId": report.DrillID})
	}
}

func (report *restoreDrillReport) addCheck(name string, err error) {
	check := restoreDrillCheck{Name: name, Status: "passed"}
	if err != nil {
		check.Status = "failed"
		check.Detail = err.Error()
	}
	report.Verification = append(report.Verification, check)
}

func (report *restoreDrillReport) addSnapshotID(id string) {
	id = strings.TrimSpace(id)
	if id == "" {
		return
	}
	for _, existing := range report.KopiaSnapshotIDs {
		if existing == id {
			return
		}
	}
	report.KopiaSnapshotIDs = append(report.KopiaSnapshotIDs, id)
}

func normalizeRestoreDrillID(requested string) (string, error) {
	requested = strings.TrimSpace(requested)
	if requested == "" {
		random := make([]byte, 8)
		if _, err := rand.Read(random); err != nil {
			return "", fmt.Errorf("generate restore drill ID: %w", err)
		}
		requested = "drill-" + strings.ToLower(time.Now().UTC().Format("20060102t150405z")) + "-" + hex.EncodeToString(random)
	}
	if !restoreDrillIDPattern.MatchString(requested) {
		return "", errors.New("--operation-id must be 8-100 lowercase portable characters")
	}
	return requested, nil
}

func admitAdvancedRestoreDrill(
	workspace, capabilityPath string,
	now time.Time,
) (advancedRestoreDrillAdmission, error) {
	capabilityRaw, err := readAdvancedRegular(capabilityPath, maxAdvancedTrustBundleBytes, "Advanced capability")
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return advancedRestoreDrillAdmission{}, &advancedcapability.Denial{
				Code: advancedcapability.ReasonCapabilityRequired, Field: "capability", Detail: "file is required",
			}
		}
		return advancedRestoreDrillAdmission{}, err
	}
	scope, err := advancedRestoreDrillDeps.scope(workspace)
	if err != nil {
		return advancedRestoreDrillAdmission{}, err
	}
	trust := scope.Trust
	grant, err := advancedcapability.Verify(capabilityRaw, advancedcapability.Request{
		Now: now, TrustBundle: &trust,
		StackID: scope.StackID, OwnerRef: scope.OwnerRef,
		Operation: advancedcapability.OperationRestoreDrill,
	})
	if err != nil {
		return advancedRestoreDrillAdmission{}, err
	}
	return advancedRestoreDrillAdmission{
		grant: grant, capabilityRaw: bytes.Clone(capabilityRaw), scope: scope,
	}, nil
}

func equalAdvancedRestoreDrillAdmission(left, right advancedRestoreDrillAdmission) bool {
	return left.grant.CapabilityID == right.grant.CapabilityID &&
		left.grant.KeyID == right.grant.KeyID &&
		left.scope.StackID == right.scope.StackID &&
		left.scope.OwnerRef == right.scope.OwnerRef &&
		left.scope.TrustSHA256 == right.scope.TrustSHA256 &&
		bytes.Equal(left.capabilityRaw, right.capabilityRaw)
}

// advancedRestoreDrillScopeFromWorkspace derives the exact local scope a
// restore.drill capability must match: verified Owner custody, the
// Owner-approved issuer trust, and the stackId of the current v2 baseline.
func advancedRestoreDrillScopeFromWorkspace(workspace string) (advancedRestoreDrillScope, error) {
	owner, err := localevidence.LoadOwnerCustody(workspace)
	if err != nil {
		return advancedRestoreDrillScope{}, &advancedcapability.Denial{
			Code: advancedcapability.ReasonCapabilityScopeMismatch, Field: "ownerRef", Detail: "verified local Owner custody is required",
		}
	}
	trust, err := advancedtrust.Load(workspace)
	if err != nil {
		return advancedRestoreDrillScope{}, &advancedcapability.Denial{
			Code: advancedcapability.ReasonTrustBundleUnavailable, Field: "trustBundle", Detail: "verified Owner-approved local trust is required",
		}
	}
	baselineRaw, sourceVersion, handled, err := classifyArchitectureV2ExecutionSpec(workspace, specFile)
	if err != nil {
		return advancedRestoreDrillScope{}, err
	}
	if !handled || !sourceVersion.IsV2() {
		return advancedRestoreDrillScope{}, errors.New("advanced restore drill requires a canonical Architecture v2 StackSpec")
	}
	inventory, err := readArchitectureV2Inventory(workspace, "")
	if err != nil {
		return advancedRestoreDrillScope{}, err
	}
	service, err := architecturev2.NewEmbeddedService(architecturev2.StackKitsV2Contract(version))
	if err != nil {
		return advancedRestoreDrillScope{}, err
	}
	current, err := service.ResolveCurrent(architecturev2.ResolveInput{StackSpec: baselineRaw, Inventory: inventory})
	if err != nil {
		return advancedRestoreDrillScope{}, err
	}
	baseline, err := current.Result()
	if err != nil {
		return advancedRestoreDrillScope{}, err
	}
	stackID, _, _, err := advancedPlanIdentity(baseline)
	if err != nil {
		return advancedRestoreDrillScope{}, err
	}
	return advancedRestoreDrillScope{
		StackID: stackID, OwnerRef: owner.OwnerRef,
		TrustSHA256: trust.BundleSHA256, Trust: trust.TrustBundle(),
	}, nil
}

// verifyRestoreDrillRuntime reuses the native v2 verify path read-only.
func verifyRestoreDrillRuntime(
	ctx context.Context,
	authority nativeV2BackupAuthority,
) (backuplifecycle.RestoreVerification, error) {
	return verifyNativeV2CurrentRuntime(ctx, authority, false)
}

func writeRestoreDrillDenial(cmd *cobra.Command, drillID string, err error) error {
	var ownerDecision *resolvedplan.PrivilegedRouteOwnerDecision
	if errors.As(err, &ownerDecision) {
		return machineAwareCommandError(cmd, err)
	}
	reason, ok := advancedcapability.Reason(err)
	if !ok {
		if code := memberRestoreDrillReason(err); code != "" {
			reason, ok = advancedcapability.ReasonCode(code), true
		}
	}
	if !ok {
		now := time.Now().UTC()
		return writeRestoreDrillReport(cmd, restoreDrillReport{
			SchemaVersion: restoreDrillReportSchema, Mode: "advanced",
			Operation: advancedcapability.OperationRestoreDrill, DrillID: drillID,
			Status: restoreDrillStatusFailed, StartedAt: now, CompletedAt: now,
			KopiaSnapshotIDs: []string{}, Phases: []restoreDrillPhase{}, Verification: []restoreDrillCheck{},
		}, err)
	}
	denial := driftOperationDenial{
		SchemaVersion: operationDenialSchemaVersion,
		Operation:     advancedcapability.OperationRestoreDrill, Mode: "advanced",
		ReasonCode: string(reason), Message: err.Error(),
	}
	return emitRestoreDrillDenial(cmd, denial, err)
}

func writeRestoreDrillDenialCode(cmd *cobra.Command, code, message string) error {
	denial := driftOperationDenial{
		SchemaVersion: operationDenialSchemaVersion,
		Operation:     advancedcapability.OperationRestoreDrill, Mode: "advanced",
		ReasonCode: code, Message: message,
	}
	return emitRestoreDrillDenial(cmd, denial, &driftReconcileDeniedError{denial: denial})
}

func emitRestoreDrillDenial(cmd *cobra.Command, denial driftOperationDenial, cause error) error {
	if advancedRestoreDrillJSON {
		if err := writeCommandResultStatus(cmd, cmd.CommandPath(), "denied", denial); err != nil {
			return errors.Join(cause, err)
		}
	} else {
		_, _ = fmt.Fprintf(cmd.ErrOrStderr(), "Denied: %s\n", denial.Message)
	}
	return cause
}

func writeRestoreDrillReport(cmd *cobra.Command, report restoreDrillReport, drillErr error) error {
	if advancedRestoreDrillJSON {
		status := "success"
		if drillErr != nil {
			status = "failed"
		}
		if err := writeCommandResultStatus(cmd, cmd.CommandPath(), status, report); err != nil {
			return errors.Join(drillErr, err)
		}
		return drillErr
	}
	if drillErr != nil {
		return drillErr
	}
	_, err := fmt.Fprintf(cmd.OutOrStdout(),
		"Restore drill %s %s\nAnchor: %s (%s)\nStaged restore: %s (removed: %t, activated: false)\n",
		report.DrillID, report.Status, report.AnchorID, report.AnchorSource,
		report.RestoreResultID, report.StagingRemoved,
	)
	return err
}
