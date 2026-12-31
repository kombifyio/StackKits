package ownapplication

import (
	"context"
	"errors"

	contract "github.com/kombifyio/stackkits/contracts/ownapplication"
	"github.com/kombifyio/stackkits/internal/backuplifecycle"
	"github.com/kombifyio/stackkits/internal/lifecyclemutation"
	"github.com/kombifyio/stackkits/internal/restoreactivation"
)

// Outcome and reason codes of putting an application's data back from a backup.
const (
	UpdateDataRestored    = "restored"
	ReasonRestoreNoData   = "application_without_data"
	ReasonRestoreResult   = "restore_result_unusable"
	ReasonRestoreVolumes  = "restore_volumes_changed"
	ReasonRestoreStaging  = "restore_staging_unavailable"
	ReasonRestoreActivate = "restore_failed"
)

// DataRestoreRequest puts the data of one own application back from a staged,
// owner-signed restore result (stackkit backup restore). Bind narrows that
// result to the live volumes of the application's Compose project.
type DataRestoreRequest struct {
	Name             string
	RestoreResultID  string
	SnapshotAnchorID string
	DryRun           bool
	OperationID      string
	ReviewDigest     string
	OwnerApproved    bool
	Bind             func(project string, volumes []string) (restoreactivation.Authority, error)
}

var (
	readStagedData     = readStaged
	activateStagedData = activateStaged
	removeStagedData   = restoreactivation.RemoveStagedVolumes
	preflightRestore   = preflightData
)

// readStaged reads the staged data back before anything stops.
func readStaged(ctx context.Context, workspace string, authority restoreactivation.Authority) (staged []backuplifecycle.VolumeReadback, err error) {
	err = lifecyclemutation.WithIdleMutation(workspace, lifecyclemutation.JoinRequest{}, func() error {
		staged, err = restoreactivation.ReadStagedVolumes(ctx, workspace, authority)
		return err
	})
	return staged, err
}

// activateStaged copies the staged data over the live volumes of the stopped
// application under the lifecycle lock.
func activateStaged(ctx context.Context, workspace string, authority restoreactivation.Authority, staged []backuplifecycle.VolumeReadback) error {
	return lifecyclemutation.WithIdleMutation(workspace, lifecyclemutation.JoinRequest{}, func() error {
		return restoreactivation.ActivateStagedVolumes(ctx, workspace, authority, staged)
	})
}

// RestoreData reviews or runs the return of an application's data to a backup.
// The images, configuration and secrets stay as they are. The execution reads
// the staged data back, stops the application, takes the same data checkpoint
// a tag update takes, copies the staged data into the live volumes, starts the
// application and verifies it. Any failure brings the checkpoint data back.
// The checkpoint stays afterwards: a rollback with it undoes the restore.
func RestoreData(ctx context.Context, workspace string, installation contract.Installation, req DataRestoreRequest) (ImageUpdateResult, error) {
	out := ImageUpdateResult{APIVersion: ImageUpdateVersion, Name: req.Name, TargetCheck: TargetNotChecked, OperationID: req.OperationID, RestoreResultID: req.RestoreResultID, SnapshotAnchorID: req.SnapshotAnchorID}
	refuse := func(reason, message string) (ImageUpdateResult, error) {
		out.Outcome, out.Reason, out.Message = UpdateRefused, reason, message
		return out, errors.New(message)
	}
	s, err := loadOwnApplications(workspace)
	if err != nil {
		return refuse(ReasonPending, err.Error())
	}
	current, exists := s.Applications[req.Name]
	if !exists || current.State == "removed" {
		return refuse(ReasonNotFound, "own application is absent; create it again first, a removed application has nothing to start")
	}
	startID := req.OperationID + ".restore-start"
	if c := current.Checkpoint; c != nil && !req.DryRun && c.OperationID == req.OperationID && !checkpointBlocks(c) {
		out.Checkpoint = checkpointReport(req.Name, *c)
		if c.State == CheckpointRetained && current.Operation.ID == startID && current.Operation.Status == "succeeded" {
			out.Outcome, out.Message = UpdateDataRestored, "this operation already completed"
			return out, nil
		}
		return refuse(ReasonPending, "this operation ID already started; review the restore again under a new one")
	}
	if checkpointBlocks(current.Checkpoint) {
		out.Checkpoint = checkpointReport(req.Name, *current.Checkpoint)
		return refuse(ReasonCheckpointBlocks, "the data checkpoint of "+current.Checkpoint.OperationID+" is "+current.Checkpoint.State+" and still holds the only intact data; restore it (--action rollback --checkpoint) or discard it (--action discard-checkpoint) first")
	}
	if current.Operation.Status != "succeeded" || current.TransitionFrom != nil {
		return refuse(ReasonPending, "an own application operation is pending; inspect status and reconcile it first")
	}
	volumes := applicationVolumes(current.Bundle)
	if len(volumes) == 0 {
		return refuse(ReasonRestoreNoData, "the application keeps no data volume, so a backup holds nothing of it")
	}
	authority, err := req.Bind("stackkit-"+current.Bundle.Application.WorkloadRef()+"-"+current.Bundle.Installation.NodeRef, volumes)
	if errors.Is(err, restoreactivation.ErrOwnApplicationVolumes) {
		return refuse(ReasonRestoreVolumes, "this backup does not hold exactly the data volumes the application has now: it was taken before the application existed, while a change was unfinished, or with other volumes; nothing changed")
	}
	if err != nil {
		return refuse(ReasonRestoreResult, err.Error()+"; nothing changed")
	}
	// The review covers the start under the current record, installation and
	// host rules, and the exact staged data that replaces the live data.
	review := Request{Action: "start", Name: req.Name, DryRun: true}
	if current.State == "running" {
		review.Action = "restart"
	}
	reviewed, err := executeOwnApplication(ctx, workspace, installation, review)
	if err != nil {
		reason := refusalCode(err)
		if reason == "" {
			reason = ReasonUpdateRefused
		}
		return refuse(reason, err.Error())
	}
	digest := hash(struct {
		Action, Review, RestoreResult, SnapshotAnchor string
		Volumes                                       []string
	}{"restore-data", reviewed.ReviewDigest, authority.RestoreResultID, req.SnapshotAnchorID, authority.Volumes})
	if req.DryRun {
		if req.ReviewDigest != "" || req.OperationID != "" {
			return refuse(ReasonApprovalMissing, "a dry run takes no review digest or operation ID")
		}
		out.Outcome, out.ReviewDigest = UpdateReviewed, digest
		out.Checkpoint = &ImageUpdateCheckpoint{State: "planned", Volumes: volumes}
		out.Message = "everything the application saved after this backup is replaced"
		if len(current.Bundle.Application.SecretRefList()) != 0 {
			out.Message += "; its passwords stay the current ones, so data from before a password change may not open and then comes back as it was"
		}
		if current.Checkpoint != nil && current.Checkpoint.State != CheckpointDiscarded {
			out.ReplacesCheckpoint = checkpointReport(req.Name, *current.Checkpoint)
		}
		return out, nil
	}
	if !req.OwnerApproved || req.OperationID == "" || req.ReviewDigest == "" {
		return refuse(ReasonApprovalMissing, "restoring data runs with --owner-approve, --operation-id and the --review-digest of its dry run")
	}
	if req.ReviewDigest != digest {
		return refuse(ReasonUpdateRefused, "review digest is stale or differs from this restore")
	}
	out.ReviewDigest = digest

	staged, err := readStagedData(ctx, workspace, authority)
	if err != nil {
		return refuse(ReasonRestoreStaging, "the staged backup is no longer on this node or could not be read; run stackkit backup restore again; nothing changed: "+err.Error())
	}
	var incoming int64
	for _, volume := range staged {
		incoming += volume.Bytes
	}
	if _, err = preflightRestore(ctx, current.Bundle, authority.KopiaHelperImage, incoming); err != nil {
		reason := ReasonCheckpoint
		if errors.Is(err, errCheckpointSpace) {
			reason = ReasonCheckpointSpace
		}
		if code := refusalCode(err); code != "" {
			reason = code
		}
		return refuse(reason, err.Error()+"; nothing changed")
	}
	checkpoint, err := stopAndCheckpoint(ctx, workspace, installation, req.Name, req.OperationID, authority.KopiaHelperImage, authority.PlanHash, current, func(*DataCheckpoint) {})
	if err != nil {
		return refuse(ReasonCheckpoint, err.Error())
	}
	settle := func(state string) error {
		checkpoint.State = state
		return setDataCheckpointState(workspace, req.Name, checkpoint.OperationID, state)
	}
	reason := ReasonRestoreActivate
	if err = activateStagedData(ctx, workspace, authority, staged); err == nil {
		reason = ReasonVerifyFailed
		if _, err = runReviewed(ctx, workspace, installation, Request{Action: "start", Name: req.Name}, startID); err == nil {
			err = verifyRunning(ctx, workspace, installation, req.Name)
		}
	}
	if err == nil {
		err = settle(CheckpointRetained)
		out.Outcome, out.Checkpoint = UpdateDataRestored, checkpointReport(req.Name, checkpoint)
		if err != nil {
			out.Reason, out.Message = ReasonPending, "restored and verified; recording the retained checkpoint failed: "+err.Error()
			return out, err
		}
		removeStagedData(ctx, workspace, authority)
		return out, nil
	}
	failure := err
	rctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), RollbackBudget)
	defer cancel()
	if settleErr := settle(CheckpointKept); settleErr != nil {
		failure = errors.Join(failure, settleErr)
	}
	returned, rollbackReason, rollbackErr := rollbackWithData(rctx, workspace, installation, req.Name, req.OperationID, "start", &checkpoint)
	out.Rollback, out.Checkpoint = &returned, checkpointReport(req.Name, checkpoint)
	if rollbackErr != nil {
		out.Outcome, out.Reason = UpdateRollbackFailed, rollbackReason
		out.Message = failure.Error() + "; bringing the earlier data back: " + rollbackErr.Error()
		return out, errors.Join(failure, rollbackErr)
	}
	out.Outcome, out.Reason, out.Message = UpdateRolledBack, reason, failure.Error()
	return out, failure
}
