package restoreactivation

import (
	"context"
	"errors"
	"fmt"

	"github.com/kombifyio/stackkits/internal/backuplifecycle"
	"github.com/kombifyio/stackkits/internal/lifecyclemutation"
)

func (service *Service) activateLocked(
	ctx context.Context,
	session *lifecyclemutation.Session,
	authority Authority,
	verify func(context.Context) (LiveVerification, error),
) (LiveVerification, error) {
	progress := lifecyclemutation.RestoreActivationProgress{
		RollbackPrepared: []string{}, Activated: []string{},
	}
	phase := lifecyclemutation.PhasePrepared
	transition := func(next string) error {
		if err := session.TransitionRestoreActivation(phase, next, progress); err != nil {
			return err
		}
		phase = next
		return nil
	}
	if err := transition(lifecyclemutation.PhaseQuiesceStarted); err != nil {
		return LiveVerification{}, err
	}
	if err := service.runtime.Stop(ctx, authority); err != nil {
		return LiveVerification{}, err
	}
	if err := transition(lifecyclemutation.PhaseQuiesced); err != nil {
		return LiveVerification{}, err
	}
	for _, volume := range authority.VolumeDetails {
		progress.InFlight = &lifecyclemutation.RestoreActivationStep{Volume: volume.LiveName}
		if err := transition(lifecyclemutation.PhaseRollbackCopyStarted); err != nil {
			return LiveVerification{}, err
		}
		if err := service.runtime.PrepareRollback(ctx, authority, volume); err != nil {
			return LiveVerification{}, err
		}
		progress.RollbackPrepared = append(progress.RollbackPrepared, volume.LiveName)
		progress.InFlight = nil
		if err := transition(lifecyclemutation.PhaseRollbackCopySucceeded); err != nil {
			return LiveVerification{}, err
		}
	}
	if err := transition(lifecyclemutation.PhaseRollbackReady); err != nil {
		return LiveVerification{}, err
	}
	readback := &backuplifecycle.DataReadback{Method: backuplifecycle.DataReadbackMethod}
	for _, volume := range authority.VolumeDetails {
		progress.InFlight = &lifecyclemutation.RestoreActivationStep{Volume: volume.LiveName}
		if err := transition(lifecyclemutation.PhaseActivationCopyStarted); err != nil {
			return LiveVerification{}, err
		}
		volumeReadback, err := ActivateStagedVolume(ctx, service.runtime, authority, volume)
		if err != nil {
			return LiveVerification{}, err
		}
		readback.Volumes = append(readback.Volumes, volumeReadback)
		progress.Activated = append(progress.Activated, volume.LiveName)
		progress.InFlight = nil
		if err := transition(lifecyclemutation.PhaseActivationCopySucceeded); err != nil {
			return LiveVerification{}, err
		}
	}
	if err := transition(lifecyclemutation.PhaseActivationSucceeded); err != nil {
		return LiveVerification{}, err
	}
	if err := transition(lifecyclemutation.PhaseRuntimeStartStarted); err != nil {
		return LiveVerification{}, err
	}
	if err := service.runtime.Start(ctx, authority); err != nil {
		return LiveVerification{}, err
	}
	if err := transition(lifecyclemutation.PhaseRuntimeStartSucceeded); err != nil {
		return LiveVerification{}, err
	}
	if err := transition(lifecyclemutation.PhaseVerifyStarted); err != nil {
		return LiveVerification{}, err
	}
	verification, err := verify(ctx)
	if err != nil {
		return LiveVerification{}, err
	}
	if err := validateLiveVerification(authority, verification); err != nil {
		return LiveVerification{}, err
	}
	verification.DataReadback = readback
	if err := transition(lifecyclemutation.PhaseVerifySucceeded); err != nil {
		return LiveVerification{}, err
	}
	return verification, nil
}

// ActivateStagedVolume replaces one live volume with its staged snapshot
// content and proves that it holds exactly that content. It runs while services
// are stopped, so any difference is a copy fault, not application writes.
func ActivateStagedVolume(
	ctx context.Context,
	runtime Runtime,
	authority Authority,
	volume Volume,
) (backuplifecycle.VolumeReadback, error) {
	if err := runtime.ActivateVolume(ctx, authority, volume); err != nil {
		return backuplifecycle.VolumeReadback{}, err
	}
	staged, err := runtime.DigestVolume(ctx, authority, volume, true)
	if err != nil {
		return backuplifecycle.VolumeReadback{}, err
	}
	live, err := runtime.DigestVolume(ctx, authority, volume, false)
	if err != nil {
		return backuplifecycle.VolumeReadback{}, err
	}
	if staged.Digest == "" || staged != live {
		return backuplifecycle.VolumeReadback{}, fmt.Errorf(
			"restoreactivation: live volume %s differs from the restored snapshot content (staged %d files %s, live %d files %s)",
			volume.LiveName, staged.Files, staged.Digest, live.Files, live.Digest,
		)
	}
	live.LiveName = volume.LiveName
	return live, nil
}

func (service *Service) rollbackLocked(
	ctx context.Context,
	session *lifecyclemutation.Session,
	authority Authority,
	verify func(context.Context) (LiveVerification, error),
) (LiveVerification, error) {
	record := session.Record()
	if record.Status == lifecyclemutation.StatusRecovered {
		return LiveVerification{}, errors.New("restoreactivation: operation is already recovered")
	}
	if record.Status == lifecyclemutation.StatusSucceeded {
		return LiveVerification{}, errors.New("restoreactivation: committed activation cannot be rolled back by recovery")
	}
	state := record.RestoreActivation
	if state == nil {
		return LiveVerification{}, errors.New("restoreactivation: active journal lacks activation state")
	}
	progress := lifecyclemutation.RestoreActivationProgress{
		RollbackPrepared: append([]string(nil), state.RollbackPrepared...),
		Activated:        append([]string(nil), state.Activated...),
		InFlight:         state.InFlight,
	}
	phase := record.Phase
	transition := func(next string) error {
		if err := session.TransitionRestoreActivation(phase, next, progress); err != nil {
			return err
		}
		phase = next
		return nil
	}
	if !rollbackPhase(phase) {
		if phase == lifecyclemutation.PhaseActivationCopyStarted &&
			state.InFlight != nil {
			progress.Activated = append(
				progress.Activated, state.InFlight.Volume,
			)
		}
		progress.InFlight = nil
		if err := transition(lifecyclemutation.PhaseRollbackStarted); err != nil {
			return LiveVerification{}, err
		}
	}
	// Activation may have started the services before verification failed.
	// Stop again before replacing any live bytes, including after a process
	// restart during rollback. The persisted phase remains resumable on error.
	if phase == lifecyclemutation.PhaseRollbackStarted || phase == lifecyclemutation.PhaseRollbackVolumeStarted || phase == lifecyclemutation.PhaseRollbackVolumeSucceeded {
		if err := service.runtime.Stop(ctx, authority); err != nil {
			return LiveVerification{}, fmt.Errorf("restoreactivation: quiesce before rollback: %w", err)
		}
	}
	byName := make(map[string]Volume, len(authority.VolumeDetails))
	for _, volume := range authority.VolumeDetails {
		byName[volume.LiveName] = volume
	}
	for len(progress.Activated) > 0 {
		name := progress.Activated[len(progress.Activated)-1]
		volume, exists := byName[name]
		if !exists {
			return LiveVerification{}, errors.New("restoreactivation: journal contains a foreign active volume")
		}
		if phase != lifecyclemutation.PhaseRollbackVolumeStarted {
			progress.InFlight = &lifecyclemutation.RestoreActivationStep{Volume: name}
			if err := transition(lifecyclemutation.PhaseRollbackVolumeStarted); err != nil {
				return LiveVerification{}, err
			}
		} else if progress.InFlight == nil || progress.InFlight.Volume != name {
			return LiveVerification{}, errors.New("restoreactivation: in-flight rollback volume differs from journal tail")
		}
		if err := service.runtime.RestoreVolume(ctx, authority, volume); err != nil {
			return LiveVerification{}, err
		}
		progress.Activated = progress.Activated[:len(progress.Activated)-1]
		progress.InFlight = nil
		if err := transition(lifecyclemutation.PhaseRollbackVolumeSucceeded); err != nil {
			return LiveVerification{}, err
		}
	}
	if phase == lifecyclemutation.PhaseRollbackStarted || phase == lifecyclemutation.PhaseRollbackVolumeSucceeded {
		if err := transition(lifecyclemutation.PhaseRollbackRuntimeStarted); err != nil {
			return LiveVerification{}, err
		}
	}
	if phase == lifecyclemutation.PhaseRollbackRuntimeStarted {
		if err := service.runtime.Start(ctx, authority); err != nil {
			return LiveVerification{}, err
		}
		if err := transition(lifecyclemutation.PhaseRollbackRuntimeSucceeded); err != nil {
			return LiveVerification{}, err
		}
	}
	if phase == lifecyclemutation.PhaseRollbackRuntimeSucceeded {
		if err := transition(lifecyclemutation.PhaseRollbackActivationVerifyStarted); err != nil {
			return LiveVerification{}, err
		}
	}
	verification, err := verify(ctx)
	if err != nil {
		return LiveVerification{}, err
	}
	if err := validateLiveVerification(authority, verification); err != nil {
		return LiveVerification{}, err
	}
	if phase == lifecyclemutation.PhaseRollbackActivationVerifyStarted {
		if err := transition(lifecyclemutation.PhaseRollbackActivationVerifyDone); err != nil {
			return LiveVerification{}, err
		}
	}
	if phase == lifecyclemutation.PhaseRollbackActivationVerifyDone {
		if err := transition(lifecyclemutation.PhaseRollbackSucceeded); err != nil {
			return LiveVerification{}, err
		}
	}
	return verification, nil
}

func cleanupRollbackVolumes(ctx context.Context, runtime Runtime, authority Authority) error {
	var result error
	for _, volume := range authority.VolumeDetails {
		if err := runtime.CleanupRollback(ctx, authority, volume); err != nil {
			result = errors.Join(result, fmt.Errorf("cleanup rollback volume %q: %w", volume.RollbackName, err))
		}
	}
	return result
}

// removeActivatedStaging deletes the staged restore tree once its data is the
// live state, so repeated restores do not grow the staging volume. It runs
// only after an activation committed, never after a rollback: a recovered
// activation keeps its staging for another attempt. The activation already
// succeeded, so a failed removal leaves the tree behind rather than turning
// the restore into a failure.
func removeActivatedStaging(ctx context.Context, runtime Runtime, authority Authority) {
	remover, ok := runtime.(StagedRestoreRemover)
	if !ok {
		return
	}
	_ = remover.RemoveStagedRestore(ctx, RuntimeRecoveryGraph{
		OperationID: authority.OperationID, PlanHash: authority.PlanHash,
		ComposeProject: authority.ComposeProject, StagingVolume: authority.StagingVolume,
		KopiaHelperImage: authority.KopiaHelperImage,
	}, authority.StagingPath)
}
