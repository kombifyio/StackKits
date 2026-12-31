package ownapplication

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	contract "github.com/kombifyio/stackkits/contracts/ownapplication"
	"github.com/kombifyio/stackkits/internal/runtimeexecutor/nativehost"
)

// rollbackAdoption removes the new workload when one was started and starts
// the original(s) again with their original restart policies.
func rollbackAdoption(ctx context.Context, workspace string, docker nativehost.OwnAdoptionDocker, req AdoptionRequest, app contract.Application, checkpoint AdoptionCheckpoint, created bool, hooks AdoptionHooks) error {
	ctx = context.WithoutCancel(ctx)
	var problems []string
	if created {
		if err := removeAdopted(ctx, workspace, req, app.Name, checkpoint, req.OperationID+".rollback", hooks); err != nil {
			problems = append(problems, err.Error())
		}
	}
	for _, orig := range checkpoint.originals() {
		if err := docker.SetRestartPolicy(ctx, orig.ContainerID, orig.RestartPolicy); err != nil {
			problems = append(problems, "restore the original's restart policy: "+err.Error())
		}
		if orig.Running {
			if err := docker.Start(ctx, orig.ContainerID); err != nil {
				problems = append(problems, "start the original: "+err.Error())
			}
		}
	}
	if len(problems) != 0 {
		return errors.New(strings.Join(problems, "; "))
	}
	return nil
}

// matchesAdoptedRecord reports whether the record is the application this
// adoption created, whatever ran on it since. A project carries no original
// container in its document, so its generation proves it.
func matchesAdoptedRecord(record Record, checkpoint AdoptionCheckpoint) bool {
	app := record.Bundle.Application
	if app.IsAdopted() {
		return app.AdoptedFrom != nil && app.AdoptedFrom.ContainerID == checkpoint.ContainerID
	}
	if !app.IsProject() || checkpoint.ComposeProject == "" || app.Name != checkpoint.Name || checkpoint.OperationID == "" {
		return false
	}
	if checkpoint.Generation != "" {
		return record.Generation == checkpoint.Generation
	}
	return record.Operation.ID == checkpoint.OperationID || record.Generation == createdGeneration("", checkpoint.OperationID)
}

// adoptedRecordUnproven reports a project under the name of an adoption that
// kept no generation: it may be the rebuilt application or a later one.
func adoptedRecordUnproven(record Record, checkpoint AdoptionCheckpoint) bool {
	return checkpoint.Generation == "" && checkpoint.ComposeProject != "" && record.Bundle.Application.IsProject() && !matchesAdoptedRecord(record, checkpoint)
}

// removeAdopted removes the rebuilt application through the reviewed
// own-application remove. Its named volume is retained (backup keeps it).
// It removes only an application adopted from this checkpoint: an unrelated
// application of the same name is never touched.
func removeAdopted(ctx context.Context, workspace string, req AdoptionRequest, name string, checkpoint AdoptionCheckpoint, operation string, hooks AdoptionHooks) error {
	state, err := Load(workspace)
	if err != nil {
		return errors.New("read own-application custody: " + err.Error())
	}
	record, exists := state.Applications[name]
	if !exists || record.State == "removed" {
		return nil
	}
	if adoptedRecordUnproven(record, checkpoint) {
		return fmt.Errorf("the application %s still exists, and this earlier adoption does not prove that it is the rebuilt one; remove it first with --action remove, which keeps its data, then restore the original", name)
	}
	if !matchesAdoptedRecord(record, checkpoint) {
		return nil
	}
	review, err := Execute(ctx, workspace, req.Installation, Request{Action: "remove", Name: name, DryRun: true})
	if err == nil {
		_, err = Execute(ctx, workspace, req.Installation, Request{Action: "remove", Name: name, OperationID: operation, ReviewDigest: review.ReviewDigest, OwnerApproved: true})
	}
	if hooks.AfterMutation != nil {
		hooks.AfterMutation()
	}
	if err != nil {
		return errors.New("remove the rebuilt application: " + err.Error())
	}
	return nil
}

// restoreOriginal returns to the original within the retention window: the
// rebuilt application is removed (its volume retained) and the original gets
// its restart policy back and starts when it ran before. Data written since
// the adoption stays only in the retained volume of the rebuilt application.
// It also recovers an interrupted adoption or a failed rollback.
func restoreOriginal(ctx context.Context, workspace string, docker nativehost.OwnAdoptionDocker, req AdoptionRequest, hooks AdoptionHooks) (AdoptionResult, error) {
	result := emptyAdoptionResult("restore-original")
	if !req.OwnerApproved || !operationID.MatchString(req.OperationID) {
		return result, errors.New("--restore-original requires --owner-approve and a stable --operation-id")
	}
	checkpoint, err := checkpointForContainer(ctx, workspace, docker, req)
	if err != nil {
		return result, err
	}
	result.Checkpoint, result.Name, result.ContainerID = &checkpoint, checkpoint.Name, checkpoint.ContainerID
	switch checkpoint.Phase {
	case "restored", "rolled-back":
		result.Outcome, result.OriginalState = outcomeForPhase(checkpoint.Phase), originalsState(ctx, docker, checkpoint)
		result.Notice = "The original is already back (" + checkpoint.Phase + ")."
		return result, nil
	case "released":
		return result, errors.New("the original was released (removed); there is nothing to restore")
	case "adopted":
		if time.Now().After(checkpoint.RetainUntil) {
			return result, fmt.Errorf("the retention window ended at %s; the original is still kept, but restoring it now would discard more than a week of the application's changes; adopt again or release it", checkpoint.RetainUntil.Format(time.RFC3339))
		}
		for _, orig := range checkpoint.originals() {
			if state := originalState(ctx, docker, orig.ContainerID); state != "exited" && state != "created" {
				return result, fmt.Errorf("the original is %s; only a stopped original is restored", state)
			}
		}
	default:
		// An interrupted adoption (process killed, host rebooted) or a failed
		// rollback: recover exactly as the in-process rollback would have.
	}
	operation := req.OperationID + ".restore"
	if err := removeAdopted(ctx, workspace, req, checkpoint.Name, checkpoint, operation, hooks); err != nil {
		return result, err
	}
	var problems []string
	for _, orig := range checkpoint.originals() {
		if err := docker.SetRestartPolicy(ctx, orig.ContainerID, orig.RestartPolicy); err != nil {
			problems = append(problems, "restore the original's restart policy: "+err.Error())
		}
		if orig.Running {
			if err := docker.Start(ctx, orig.ContainerID); err != nil {
				problems = append(problems, "start the original: "+err.Error())
			}
		}
	}
	if len(problems) != 0 {
		return result, errors.New(strings.Join(problems, "; "))
	}
	recovered := checkpoint.Phase != "adopted"
	checkpoint.Phase, checkpoint.At = "restored", time.Now().UTC()
	if recovered {
		checkpoint.Phase = "rolled-back"
	}
	if err := saveCheckpoint(workspace, checkpoint); err != nil {
		return result, err
	}
	result.Outcome, result.OriginalState = outcomeForPhase(checkpoint.Phase), originalsState(ctx, docker, checkpoint)
	result.Notice = "The original is back with its own restart policy. The rebuilt application is removed; " + checkpointRetainedVolumeNotice(checkpoint)
	if !recovered {
		result.Notice += " with any data written since the adoption"
	}
	result.Notice += "."
	return result, nil
}

// releaseOriginal removes the retained original once the adopted application
// runs. Its volumes and bind sources stay; nothing else is deleted.
func releaseOriginal(ctx context.Context, workspace string, docker nativehost.OwnAdoptionDocker, req AdoptionRequest) (AdoptionResult, error) {
	result := emptyAdoptionResult("release-original")
	if !req.OwnerApproved || !operationID.MatchString(req.OperationID) {
		return result, errors.New("--release-original requires --owner-approve and a stable --operation-id")
	}
	checkpoint, err := checkpointForContainer(ctx, workspace, docker, req)
	if err != nil {
		return result, err
	}
	result.Checkpoint, result.Name, result.ContainerID = &checkpoint, checkpoint.Name, checkpoint.ContainerID
	if checkpoint.Phase == "released" {
		result.Outcome, result.OriginalState, result.Notice = "released", "removed", "The original was already released."
		return result, nil
	}
	if checkpoint.Phase != "adopted" {
		return result, fmt.Errorf("adoption is %s; only an adopted application releases its original", checkpoint.Phase)
	}
	// The signed custody, not the checkpoint, proves the adoption.
	state, err := Load(workspace)
	if err != nil {
		return result, err
	}
	record, exists := state.Applications[checkpoint.Name]
	if !exists || record.State != "running" || record.Operation.Status != "succeeded" || !matchesAdoptedRecord(record, checkpoint) {
		return result, errors.New("the adopted application is not running from this container in signed custody; the original stays")
	}
	for _, orig := range checkpoint.originals() {
		if state := originalState(ctx, docker, orig.ContainerID); state != "exited" && state != "created" {
			return result, fmt.Errorf("the original is %s; only a stopped original is released", state)
		}
	}
	for _, orig := range checkpoint.originals() {
		if err := docker.Remove(ctx, orig.ContainerID); err != nil {
			return result, fmt.Errorf("remove the original: %w", err)
		}
	}
	checkpoint.Phase, checkpoint.At = "released", time.Now().UTC()
	if err := saveCheckpoint(workspace, checkpoint); err != nil {
		return result, err
	}
	result.Outcome, result.OriginalState = "released", "removed"
	result.Notice = checkpointDataSourceNotice(checkpoint)
	return result, nil
}
