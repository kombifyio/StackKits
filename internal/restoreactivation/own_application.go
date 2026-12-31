package restoreactivation

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"path"
	"slices"
	"strings"

	"github.com/kombifyio/stackkits/internal/backuplifecycle"
	"github.com/kombifyio/stackkits/internal/generationartifact"
	"github.com/kombifyio/stackkits/internal/resolvedplan"
)

// ErrOwnApplicationVolumes reports a staged restore that does not hold exactly
// the data volumes the own application has now.
var ErrOwnApplicationVolumes = errors.New("restoreactivation: the staged restore does not hold exactly the data volumes this own application has now")

// DeriveOwnApplicationStaging narrows a verified staged restore to the data
// volumes of one own application: project is its Compose project, volumes are
// the live volumes of its signed record. The kit does not manage these
// volumes, so the application's own lifecycle stops, copies and starts it; the
// authority names only the staging and the helper of the kit core.
func DeriveOwnApplicationStaging(workspaceRoot string, plan generationartifact.VerifiedPlan, manifest generationartifact.ArtifactManifest, result backuplifecycle.RestoreResult, operationID, project string, volumes []string) (Authority, error) {
	// An own-application operation ID may hold characters a kit operation ID
	// does not; the graph only names the staging, helper and policy here.
	sum := sha256.Sum256([]byte(operationID))
	graph, err := DeriveRuntimeRecoveryGraph(workspaceRoot, plan, manifest, "own-restore-"+hex.EncodeToString(sum[:8]))
	if err != nil {
		return Authority{}, err
	}
	return bindOwnApplicationStaging(graph, result, operationID, project, volumes)
}

func bindOwnApplicationStaging(graph RuntimeRecoveryGraph, result backuplifecycle.RestoreResult, operationID, project string, volumes []string) (Authority, error) {
	if err := bindRestoreResult(graph, result); err != nil {
		return Authority{}, err
	}
	names := slices.Sorted(slices.Values(volumes))
	// A snapshot without class sources staged every volume; ReadStagedVolumes
	// then proves that each of these is there.
	if sources := result.Request.SnapshotRequest.Sources; len(sources) != 0 {
		staged := []string{}
		for _, source := range sources {
			if strings.HasPrefix(source.VolumeName, project+"_") {
				staged = append(staged, source.VolumeName)
			}
		}
		slices.Sort(staged)
		if !slices.Equal(staged, names) {
			return Authority{}, ErrOwnApplicationVolumes
		}
	}
	if len(names) == 0 {
		return Authority{}, ErrOwnApplicationVolumes
	}
	hash, err := resolvedplan.CanonicalSHA256(names)
	if err != nil {
		return Authority{}, err
	}
	// The prefix selects the readback over the whole tree, as in the data
	// checkpoint of the same operation.
	authority := Authority{
		OperationID: OwnCheckpointOperationPrefix + operationID,
		OwnerRef:    result.OwnerRef, RestoreResultID: result.ID,
		PlanHash: graph.PlanHash, ManifestHash: graph.ManifestHash,
		ApplyResultHash:      result.AuthorizationLineage.ApplyResultHash,
		ManagedVolumeSetHash: hash, StackID: graph.StackID,
		ComposeProject: graph.ComposeProject, KopiaHelperImage: graph.KopiaHelperImage,
		StagingVolume: graph.StagingVolume, StagingPath: result.Request.StagingPath,
		Volumes: names,
	}
	for _, name := range names {
		authority.VolumeDetails = append(authority.VolumeDetails, Volume{
			ComponentRef: strings.TrimPrefix(project, "stackkit-"), LogicalName: strings.TrimPrefix(name, project+"_"),
			ComposeProject: project, LiveName: name,
			StagingPath: path.Join(result.Request.StagingPath, name, "_data"),
		})
	}
	return authority, nil
}

// ReadStagedVolumes proves that the staging is the kit's own and holds every
// volume of the authority, and reads each one back. It writes nothing.
func ReadStagedVolumes(ctx context.Context, workspace string, authority Authority) ([]backuplifecycle.VolumeReadback, error) {
	runtime, err := localDockerRuntime(workspace)
	if err != nil {
		return nil, err
	}
	if err = runtime.inspectStagingVolume(ctx, RuntimeRecoveryGraph{ComposeProject: authority.ComposeProject, StagingVolume: authority.StagingVolume}); err != nil {
		return nil, err
	}
	if err = runtime.ValidateStaging(ctx, authority); err != nil {
		return nil, err
	}
	staged := make([]backuplifecycle.VolumeReadback, 0, len(authority.VolumeDetails))
	for _, volume := range authority.VolumeDetails {
		readback, err := runtime.DigestVolume(ctx, authority, volume, true)
		if err != nil {
			return nil, err
		}
		staged = append(staged, readback)
	}
	return staged, nil
}

// ActivateStagedVolumes copies the staged data into the live volumes of the
// stopped application and proves each equals its staged readback.
func ActivateStagedVolumes(ctx context.Context, workspace string, authority Authority, staged []backuplifecycle.VolumeReadback) error {
	if len(staged) != len(authority.VolumeDetails) {
		return errors.New("restoreactivation: staged volumes were not read back")
	}
	runtime, err := localDockerRuntime(workspace)
	if err != nil {
		return err
	}
	for index, volume := range authority.VolumeDetails {
		if err = runtime.ActivateVolume(ctx, authority, volume); err != nil {
			// A cancelled command leaves its helper copying in the daemon; it must
			// not write beside the copy that brings the earlier data back.
			return errors.Join(err, runtime.stopCopyHelpers(context.WithoutCancel(ctx), authority))
		}
		live, err := runtime.DigestVolume(ctx, authority, volume, false)
		if err != nil {
			return err
		}
		if live.Files != staged[index].Files || live.Bytes != staged[index].Bytes || live.Digest != staged[index].Digest {
			return errors.New("restoreactivation: " + volume.LiveName + " differs from the staged data")
		}
	}
	return nil
}

// RemoveStagedVolumes removes the staged restore after its data went live, as
// an activation does: best effort, the live data is already verified.
func RemoveStagedVolumes(ctx context.Context, workspace string, authority Authority) {
	if runtime, err := localDockerRuntime(workspace); err == nil {
		removeActivatedStaging(ctx, runtime, authority)
	}
}

func localDockerRuntime(workspace string) (*dockerRuntime, error) {
	created, err := NewDockerRuntime(workspace)
	if err != nil {
		return nil, err
	}
	runtime, ok := created.(*dockerRuntime)
	if !ok {
		return nil, errors.New("restoreactivation: the local Docker runtime is unavailable")
	}
	return runtime, nil
}
