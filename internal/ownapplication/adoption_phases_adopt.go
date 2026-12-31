package ownapplication

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"time"

	"github.com/kombifyio/stackkits/internal/localbackuppolicy"
	"github.com/kombifyio/stackkits/internal/runtimeexecutor/nativehost"
)

func adopt(ctx context.Context, workspace string, docker nativehost.OwnAdoptionDocker, req AdoptionRequest, hooks AdoptionHooks) (AdoptionResult, error) {
	if !req.OwnerApproved || !operationID.MatchString(req.OperationID) {
		return AdoptionResult{}, errors.New("adopt requires --owner-approve and a stable --operation-id")
	}
	if req.Offline || req.HelperImage == "" {
		return AdoptionResult{}, errors.New("adopt runs only on the installed node with its backup helper")
	}
	if !regexp.MustCompile(`^sha256:[a-f0-9]{64}$`).MatchString(req.PlanDigest) {
		return AdoptionResult{}, errors.New("adopt requires the --plan-digest of the reviewed plan; nothing is stopped without it")
	}
	// A retried, completed adoption answers from its checkpoint: after it
	// the original may be released and the application exists, so a new plan
	// would no longer match.
	if req.Name != "" {
		if prior, found, err := loadCheckpoint(workspace, req.Name); err == nil && found && prior.OperationID == req.OperationID && prior.PlanDigest == req.PlanDigest && (prior.Phase == "adopted" || prior.Phase == "released") {
			result := emptyAdoptionResult("adopt")
			result.Checkpoint, result.Name, result.ContainerID, result.Outcome, result.Admissible = &prior, prior.Name, prior.ContainerID, "adopted", true
			result.PlanDigest = prior.PlanDigest
			result.SourceImage, result.SourceImages, result.IntegrationOptions = prior.SourceImage, prior.SourceImages, prior.IntegrationOptions
			if !prior.RetainUntil.IsZero() {
				result.RetainUntil = &prior.RetainUntil
			}
			result.Notice = "Already adopted by this operation."
			return result, nil
		}
	}
	planned := req
	planned.Phase = "plan"
	p, err := plan(ctx, workspace, docker, planned)
	if err != nil {
		return AdoptionResult{}, err
	}
	result := p.result
	result.Phase = "adopt"
	app := *result.Application
	if prior, found, err := loadCheckpoint(workspace, app.Name); err != nil {
		return result, err
	} else if found && prior.Phase != "rolled-back" && prior.Phase != "released" && prior.Phase != "restored" {
		if prior.Phase == "adopted" {
			return result, fmt.Errorf("%s is already adopted from container %s; restore or release that adoption first", app.Name, prior.ContainerID[:12])
		}
		return result, fmt.Errorf("adoption %s of %s stopped at %s; recover the original with --restore-original before a new adoption", prior.OperationID, app.Name, prior.Phase)
	}
	if result.PlanDigest != req.PlanDigest {
		result.Outcome = "refused"
		return result, errors.New("the plan is stale: the container, node or options changed since review; plan again (nothing was stopped)")
	}
	if !result.Admissible {
		result.Outcome = "refused"
		return result, errors.New("the plan is not admissible; see the refused rows (nothing was stopped)")
	}
	checkpoint := AdoptionCheckpoint{APIVersion: adoptionCheckpointVersion, Name: app.Name, ContainerID: result.ContainerID, ComposeProject: p.composeProject, PlanDigest: req.PlanDigest, OperationID: req.OperationID, OriginalRunning: p.running, OriginalRestartPolicy: p.restart, Phase: "stopping-original", SourceImage: result.SourceImage, SourceImages: result.SourceImages, IntegrationOptions: result.IntegrationOptions, At: time.Now().UTC()}
	if result.Data != nil {
		checkpoint.DataSource, checkpoint.DataVolume = result.Data.Source, result.Data.Volume
	}
	if len(p.originals) > 0 {
		origs := append([]AdoptionOriginalContainer(nil), p.originals...)
		for idx := range origs {
			origs[idx].Data = slices.Clone(origs[idx].Data)
			for _, sd := range result.ServiceData {
				if sd.Service == origs[idx].Service {
					origs[idx].recordCopy(sd)
				}
			}
		}
		checkpoint.OriginalContainers = origs
	}
	if hooks.BeforeCreate != nil {
		if err := hooks.BeforeCreate(app); err != nil {
			result.Outcome = "refused"
			return result, err
		}
	}
	if err := saveCheckpoint(workspace, checkpoint); err != nil {
		return result, err
	}
	result.Checkpoint = &checkpoint
	created := false
	fail := func(cause error) (AdoptionResult, error) {
		recovery := rollbackAdoption(ctx, workspace, docker, req, app, checkpoint, created, hooks)
		checkpoint.Phase, checkpoint.Error, checkpoint.At = "rolled-back", cause.Error(), time.Now().UTC()
		result.Outcome = "rolled_back"
		if recovery != nil {
			checkpoint.Phase, checkpoint.Error = "rollback-failed", cause.Error()+"; rollback: "+recovery.Error()
			result.Outcome = "rollback_failed"
		}
		_ = saveCheckpoint(workspace, checkpoint)
		result.Checkpoint = &checkpoint
		if recovery != nil {
			return result, fmt.Errorf("rollback_failed: adoption failed (%w) and the rollback is incomplete: %v; the original is retained; retry the recovery with --restore-original", cause, recovery)
		}
		return result, fmt.Errorf("rolled_back: adoption failed and was rolled back; the original runs as before: %w", cause)
	}

	// Stop the original(s) and keep them from returning after a reboot. They
	// are never edited otherwise, and their volumes are never changed or renamed.
	for _, orig := range checkpoint.originals() {
		if err := docker.SetRestartPolicy(ctx, orig.ContainerID, "no"); err != nil {
			return fail(fmt.Errorf("disable the original's restart policy: %w", err))
		}
		if err := docker.Stop(ctx, orig.ContainerID); err != nil {
			return fail(fmt.Errorf("stop the original: %w", err))
		}
	}
	if app.IsProject() && len(result.ServiceData) > 0 {
		checkpoint.Phase = "copying-data"
		if err := saveCheckpoint(workspace, checkpoint); err != nil {
			return fail(err)
		}
		project := localbackuppolicy.StandaloneComposeProjectName(app.WorkloadRef(), req.Installation.NodeRef)
		for idx := range result.ServiceData {
			sd := &result.ServiceData[idx]
			logicalKey := localbackuppolicy.StandaloneComposeLogicalVolumeName(sd.Service, sd.volumeName())
			if _, err := docker.InspectVolume(ctx, sd.Volume); err != nil {
				if err = docker.CreateComposeVolume(ctx, sd.Volume, project, logicalKey); err != nil {
					return fail(fmt.Errorf("create the application volume for %s: %w", sd.key(), err))
				}
			}
			src := p.serviceSources[sd.key()]
			label := "copy-" + app.Name + "-" + sd.key()
			if err := docker.Copy(ctx, req.HelperImage, label, src, sd.Volume); err != nil {
				return fail(fmt.Errorf("copy data for %s: %w", sd.key(), err))
			}
			before, err := docker.Digest(ctx, req.HelperImage, label, src)
			if err != nil {
				return fail(fmt.Errorf("checksum the source for %s: %w", sd.key(), err))
			}
			after, err := docker.Digest(ctx, req.HelperImage, label, nativehost.OwnAdoptionMount{Type: "volume", Source: sd.Volume})
			if err != nil {
				return fail(fmt.Errorf("checksum the copy for %s: %w", sd.key(), err))
			}
			if before != after {
				return fail(fmt.Errorf("the copy for %s differs from its source (%s != %s)", sd.key(), after, before))
			}
			sd.Digest = after
			for j := range checkpoint.OriginalContainers {
				if checkpoint.OriginalContainers[j].Service == sd.Service {
					checkpoint.OriginalContainers[j].recordCopy(*sd)
				}
			}
		}
	} else if p.source != nil {
		checkpoint.Phase = "copying-data"
		if err := saveCheckpoint(workspace, checkpoint); err != nil {
			return fail(err)
		}
		project := localbackuppolicy.StandaloneComposeProjectName(app.WorkloadRef(), req.Installation.NodeRef)
		if _, err := docker.InspectVolume(ctx, result.Data.Volume); err != nil {
			if err = docker.CreateComposeVolume(ctx, result.Data.Volume, project, "app-data"); err != nil {
				return fail(fmt.Errorf("create the application volume: %w", err))
			}
		}
		label := "copy-" + app.Name
		if err := docker.Copy(ctx, req.HelperImage, label, *p.source, result.Data.Volume); err != nil {
			return fail(fmt.Errorf("copy data: %w", err))
		}
		before, err := docker.Digest(ctx, req.HelperImage, label, *p.source)
		if err != nil {
			return fail(fmt.Errorf("checksum the source: %w", err))
		}
		after, err := docker.Digest(ctx, req.HelperImage, label, nativehost.OwnAdoptionMount{Type: "volume", Source: result.Data.Volume})
		if err != nil {
			return fail(fmt.Errorf("checksum the copy: %w", err))
		}
		if before != after {
			return fail(fmt.Errorf("the copy differs from its source (%s != %s)", after, before))
		}
		checkpoint.DataDigest = after
		result.Data.Digest = after
	}

	custody, err := Load(workspace)
	if err != nil {
		return fail(errors.New("read own-application custody: " + err.Error()))
	}
	checkpoint.Phase = "creating-application"
	checkpoint.Generation = createdGeneration(custody.Applications[app.Name].Generation, req.OperationID)
	if err := saveCheckpoint(workspace, checkpoint); err != nil {
		return fail(err)
	}
	created = true
	review, err := Execute(ctx, workspace, req.Installation, Request{Action: "create", Name: app.Name, Application: &app, DryRun: true, SecretMaterial: secretMaterial(p.secrets)})
	if err != nil {
		return fail(fmt.Errorf("review the application: %w", err))
	}
	own, err := Execute(ctx, workspace, req.Installation, Request{Action: "create", Name: app.Name, Application: &app, OperationID: req.OperationID, ReviewDigest: review.ReviewDigest, OwnerApproved: true, SecretMaterial: secretMaterial(p.secrets)})
	if hooks.AfterMutation != nil {
		hooks.AfterMutation()
	}
	if err != nil {
		return fail(fmt.Errorf("create the application: %w", err))
	}
	result.ReviewDigest = review.ReviewDigest

	checkpoint.Phase = "verifying"
	if err := saveCheckpoint(workspace, checkpoint); err != nil {
		return fail(err)
	}
	if err := verifyRebuilt(ctx, workspace, docker, req.Installation, app, adoptionStabilityWindow, &result); err != nil {
		return fail(fmt.Errorf("verify the application: %w", err))
	}
	now := time.Now().UTC()
	checkpoint.Phase, checkpoint.At, checkpoint.RetainUntil = "adopted", now, now.Add(adoptionRetention)
	if err := saveCheckpoint(workspace, checkpoint); err != nil {
		return result, err
	}
	result.Checkpoint, result.OwnApplication, result.Outcome, result.RetainUntil = &checkpoint, &own, "adopted", &checkpoint.RetainUntil
	result.OriginalState = "stopped and retained (restart policy no)"
	result.Notice = "Adopted: the application runs as own-" + app.Name + " with the own-application lifecycle (app own --action update|rollback|stop|remove|status|logs, backup). The original is stopped and retained until " + checkpoint.RetainUntil.Format(time.RFC3339) + " for --restore-original; --release-original removes it after your confirmation. Nothing is deleted automatically."
	return result, nil
}
