package commands

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"

	"github.com/kombifyio/stackkits/internal/applicationrelease"
	"github.com/kombifyio/stackkits/internal/architecturev2"
	"github.com/kombifyio/stackkits/internal/confinedfs"
	"github.com/kombifyio/stackkits/internal/generationartifact"
	"github.com/kombifyio/stackkits/internal/localevidence"
	"github.com/kombifyio/stackkits/internal/runtimeexecutor/nativehost"
	"github.com/kombifyio/stackkits/internal/servicecontrol"
)

var errReleaseRecoveryHeld = errors.New("automatic recovery held, inspect the release with --status")

// Signed as part of the complete checkpoint on each root commit. An operation
// cannot borrow another invocation's plan, request or completed roots.
type releaseApplyProgress struct {
	Operation        string                                         `json:"operation"`
	CapabilityDigest string                                         `json:"capabilityDigest"`
	TargetSpecHash   string                                         `json:"targetSpecHash"`
	OutputRoot       string                                         `json:"outputRoot"`
	Signature        localevidence.OwnerApplicationReleaseSignature `json:"signature"`
}

func verifyReleaseRunningIntent(wd string, record applicationrelease.Record) error {
	intent := record.RunningIntent
	if intent == nil {
		return errors.New("release has no signed running intent")
	}
	return servicecontrol.VerifyReleaseIntent(wd, servicecontrol.UpdateIntent{
		ServiceKey: intent.ServiceKey, Revision: intent.Revision, Digest: intent.Digest, State: servicecontrol.DesiredRunning,
	})
}

// Called before dispatch, under the workspace and output locks. An ordinary
// Apply must never retry a failed automatic target on the way to recovery.
func (cp *applyCheckpoint) bindReleaseProgress(plan generationartifact.VerifiedPlan) error {
	if cp.Release != nil {
		return fmt.Errorf("%w: interrupted release checkpoint requires rollback inspection", errReleaseRecoveryHeld)
	}
	records, err := applicationrelease.List(cp.workspace)
	if err != nil {
		return err
	}
	for _, record := range records {
		if record.RunningIntent == nil || record.NodeRef != cp.node || !record.Open() {
			continue
		}
		if record.State == applicationrelease.StateRolledBack && record.PriorSpecHash == plan.Binding().SpecHash {
			if _, err := os.Lstat(filepath.Join(cp.workspace, filepath.FromSlash(failedReleaseApplyPath(record)))); !errors.Is(err, os.ErrNotExist) {
				if err != nil {
					return err
				}
				if err := verifyReleaseRunningIntent(cp.workspace, record); err != nil {
					return err
				}
			}
			continue
		}
		if record.TargetSpecHash != plan.Binding().SpecHash {
			continue
		}
		if record.State != applicationrelease.StateCheckpointed || record.Managed == nil || cp.existing || cp.Release != nil || record.PlanHash == cp.PlanHash {
			return fmt.Errorf("%w: overlapping or interrupted target Apply", errReleaseRecoveryHeld)
		}
		if err := verifyReleaseRunningIntent(cp.workspace, record); err != nil {
			return err
		}
		cp.Release = &releaseApplyProgress{Operation: record.OperationID, CapabilityDigest: record.Managed.CapabilitySHA256, TargetSpecHash: record.TargetSpecHash, OutputRoot: plan.OutputRoot()}
	}
	return nil
}

func (cp *applyCheckpoint) signReleaseProgress() error {
	if cp.Release == nil {
		return nil
	}
	cp.Release.Signature = localevidence.OwnerApplicationReleaseSignature{}
	raw, err := json.Marshal(cp)
	if err != nil {
		return err
	}
	cp.Release.Signature, err = localevidence.SignOwnerApplicationRelease(cp.workspace, raw)
	return err
}

func verifyReleaseProgress(wd string, record applicationrelease.Record, raw []byte) (applyCheckpoint, error) {
	var cp applyCheckpoint
	if err := json.Unmarshal(raw, &cp); err != nil {
		return cp, err
	}
	p := cp.Release
	if p == nil || p.Operation != record.OperationID || p.CapabilityDigest != record.Managed.CapabilitySHA256 || p.TargetSpecHash != record.TargetSpecHash ||
		cp.PlanHash == "" || cp.PlanHash == record.PlanHash || cp.RequestDigest == "" || len(cp.CompletedRoots) == 0 || !slices.IsSorted(cp.CompletedRoots) {
		return cp, errors.New("missing or unrelated signed target progress")
	}
	for i, root := range cp.CompletedRoots {
		if root == "" || (i > 0 && root == cp.CompletedRoots[i-1]) {
			return cp, errors.New("invalid completed root evidence")
		}
	}
	canonical, err := json.Marshal(cp)
	if err != nil || !bytes.Equal(raw, canonical) {
		return cp, errors.New("target checkpoint bytes changed")
	}
	signature := p.Signature
	p.Signature = localevidence.OwnerApplicationReleaseSignature{}
	unsigned, err := json.Marshal(cp)
	if err != nil {
		return cp, err
	}
	return cp, localevidence.VerifyOwnerApplicationRelease(wd, unsigned, signature)
}

// The target's Apply ended with a failure of this application, whose container
// ran and has exited.
func confirmFailedTarget(ctx context.Context, journal *architecturev2.ProductApplyFileJournal, plan generationartifact.VerifiedPlan, request string, record applicationrelease.Record) error {
	if err := journal.InspectFailedApplicationApply(ctx, plan, request, record.WorkloadRef); err != nil {
		return err
	}
	image := record.TargetImage
	return nativehost.NewOwnAdoptionDocker().ConfirmExitedRelease(ctx, record.ComposeProject, record.EntryComponent, image.Ref, image.Digest, image.PlatformManifestDigest)
}

// A power cut, a reboot or a kill ended the target's Apply before the target
// ran, so nothing was written since the checkpoint.
func confirmTargetNeverRan(ctx context.Context, journal *architecturev2.ProductApplyFileJournal, plan generationartifact.VerifiedPlan, request string, record applicationrelease.Record) error {
	if err := journal.InspectInterruptedApplicationApply(ctx, plan, request, record.WorkloadRef); err != nil {
		return err
	}
	images := []string{record.PriorImage.Ref + "@" + record.PriorImage.Digest, record.TargetImage.Ref + "@" + record.TargetImage.Digest}
	return nativehost.NewOwnAdoptionDocker().ConfirmNotStartedSince(ctx, record.ComposeProject, record.EntryComponent, images, record.UpdatedAt)
}

// Under the lifecycle lock, before persisting rollback-started or touching
// live data. The surviving supervisor must have joined the signalled child.
// An owner requesting rollback after a restart takes the same locked path.
func prepareFailedReleaseApply(ctx context.Context, wd string, service *architecturev2.Service, specPath string, record applicationrelease.Record, interrupted bool) error {
	if record.TargetImage.PlatformManifestDigest == "" && !interrupted {
		return nil
	}
	if record.Managed == nil {
		return errors.New("missing managed release authority")
	}
	root, err := confinedfs.Open(wd)
	if err != nil {
		return err
	}
	defer root.Close()
	tx, err := root.BeginTransaction()
	if err != nil {
		return err
	}
	defer tx.Close()
	raw, _, err := tx.ReadStableBounded(applyCheckpointPath, 1<<20)
	if errors.Is(err, os.ErrNotExist) && !interrupted {
		return nil
	}
	if err != nil {
		return fmt.Errorf("cannot read target progress: %w", err)
	}
	archive, _, archiveErr := readFailedReleaseApply(tx, wd, record)
	if archiveErr == nil && !bytes.Equal(archive.Checkpoint, raw) {
		return errors.New("release archive differs from active progress")
	}
	if archiveErr != nil && !errors.Is(archiveErr, os.ErrNotExist) {
		return archiveErr
	}
	if record.RunningIntent != nil {
		if err := verifyReleaseRunningIntent(wd, record); err != nil {
			return err
		}
	}
	if archiveErr == nil && !archive.Recovered && !interrupted {
		return nil
	}
	if record.RunningIntent == nil || record.State != applicationrelease.StateCheckpointed && !archive.Recovered {
		return errors.New("missing interrupted release authority")
	}
	if err := requireApplicationReleaseSpecHash(service, specPath, record.TargetSpecHash); err != nil {
		return err
	}
	cp, err := verifyReleaseProgress(wd, record, raw)
	if err != nil {
		return err
	}
	output := cp.Release.OutputRoot
	lock, err := tx.TryAcquireOutputLock(output)
	if err != nil {
		return err
	}
	defer lock.Close()
	plan, err := service.ReadCanonicalPlan(filepath.Join(wd, filepath.FromSlash(output), ".stackkit", "resolved-plan.json"))
	if err != nil {
		return err
	}
	if plan.Binding().PlanHash != cp.PlanHash || plan.Binding().SpecHash != record.TargetSpecHash || plan.OutputRoot() != output {
		return errors.New("current generated plan differs from the interrupted release")
	}
	journal, err := architecturev2.NewProductApplyFileJournal(wd)
	if err != nil {
		return err
	}
	defer journal.Close()
	if err := confirmFailedTarget(ctx, journal, plan, cp.RequestDigest, record); err != nil {
		// While the update still supervises its killed Apply, what that Apply
		// started may live on. Only a later command, which got the locks after
		// everything of the update ended, may take back a target that never ran.
		if interrupted {
			return err
		}
		if cut := confirmTargetNeverRan(ctx, journal, plan, cp.RequestDigest, record); cut != nil {
			return errors.Join(err, cut)
		}
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if archiveErr == nil {
		return nil
	}
	if err := writeFailedReleaseApply(tx, wd, record, raw, true); err != nil {
		return err
	}
	// Reopen before advancing the release state. A partial write or
	// changed file leaves the original checkpoint in place.
	saved, _, err := readFailedReleaseApply(tx, wd, record)
	if err != nil {
		return err
	}
	if !saved.Recovered || !bytes.Equal(saved.Checkpoint, raw) {
		return errors.New("interrupted release evidence changed before rollback")
	}
	return nil
}
