package commands

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/kombifyio/stackkits/internal/applicationrelease"
	"github.com/kombifyio/stackkits/internal/generationartifact"
	"github.com/kombifyio/stackkits/internal/runtimeexecutor/nativehost"
	"github.com/kombifyio/stackkits/internal/servicecontrol"
)

// This comparison stays local. Container IDs, service state and Docker
// inspection documents do not belong in the application update reply.
type automaticReleaseBaseline struct {
	project string
	intent  servicecontrol.UpdateIntent
	runtime nativehost.ReleaseRuntime
}

func installedForAutomaticUpdate(ctx context.Context, wd, planPath string, plan generationartifact.VerifiedPlan, project string, selected releaseWorkload) (automaticReleaseBaseline, error) {
	var zero automaticReleaseBaseline
	controller, err := servicecontrol.NewOSController(wd, planPath, plan)
	if err != nil {
		return zero, err
	}
	intent, err := controller.ObserveUpdateIntent(selected.module)
	if err != nil || intent.State != servicecontrol.DesiredRunning || intent.Revision == 0 || intent.Digest == "" {
		return zero, errors.New("automatic update requires signed running intent")
	}
	live, err := measureApplicationImage(ctx, wd, project, selected.entry, applicationrelease.Image{Ref: selected.current.Ref, Digest: selected.current.Digest})
	if err != nil {
		return zero, err
	}
	again, err := controller.ObserveUpdateIntent(selected.module)
	if err != nil || again != intent {
		return zero, errors.New("service intent changed during inspection")
	}
	return automaticReleaseBaseline{project: project, intent: intent, runtime: live}, nil
}

func measureApplicationImage(ctx context.Context, wd, project, entry string, image applicationrelease.Image) (nativehost.ReleaseRuntime, error) {
	var zero nativehost.ReleaseRuntime
	actual, ok, err := nativehost.PersistedApplicationEntryImage(wd, project, entry)
	if err != nil || !ok || actual != image.Ref+"@"+image.Digest {
		return zero, errors.New("the installed Compose application does not match the release")
	}
	live, reason := nativehost.NewOwnAdoptionDocker().ObserveRelease(ctx, project, entry, image.Ref, image.Digest)
	if reason != "" {
		return zero, fmt.Errorf("cannot verify running application: %s", reason)
	}
	if image.PlatformManifestDigest != "" && live.PlatformManifestDigest != image.PlatformManifestDigest {
		return zero, errors.New("running application platform manifest differs from the release")
	}
	return live, ctx.Err()
}

type verifiedApplicationRuntime struct {
	APIVersion             string    `json:"apiVersion"`
	CapabilityID           string    `json:"capability_id"`
	OperationID            string    `json:"operation_id"`
	WorkloadRef            string    `json:"workload_ref"`
	ImageDigest            string    `json:"image_digest"`
	PlatformManifestDigest string    `json:"platform_manifest_digest"`
	Health                 string    `json:"health"`
	ObservedAt             time.Time `json:"observed_at"`
}

// Only the final sample under the lifecycle lock may enter the receipt.
// Give a newly started container time to pass its first health check
// without holding that lock or blocking an owner stop.
func awaitApplicationHealth(ctx context.Context, record applicationrelease.Record, image applicationrelease.Image) {
	if image.PlatformManifestDigest == "" {
		return
	}
	ctx, cancel := context.WithTimeout(ctx, 75*time.Second)
	defer cancel()
	docker := nativehost.NewOwnAdoptionDocker()
	for {
		_, reason := docker.ObserveRelease(ctx, record.ComposeProject, record.EntryComponent, image.Ref, image.Digest)
		if reason != "health_unconfirmed" {
			return
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(2 * time.Second):
		}
	}
}

func verifyAutomaticRuntimeLocked(ctx context.Context, wd string, record applicationrelease.Record, image applicationrelease.Image) (*verifiedApplicationRuntime, error) {
	if image.PlatformManifestDigest == "" {
		return nil, nil
	}
	if record.Managed == nil {
		return nil, errors.New("automatic release lacks managed authority")
	}
	live, err := measureApplicationImage(ctx, wd, record.ComposeProject, record.EntryComponent, image)
	if err != nil {
		return nil, err
	}
	return &verifiedApplicationRuntime{
		APIVersion: "stackkit.application-update-runtime/v1", CapabilityID: record.Managed.CapabilityID,
		OperationID: record.OperationID, WorkloadRef: record.WorkloadRef, ImageDigest: image.Digest,
		PlatformManifestDigest: live.PlatformManifestDigest, Health: live.Health, ObservedAt: time.Now().UTC(),
	}, nil
}

func verifyAppliedAutomaticTarget(ctx context.Context, expected applicationrelease.Record) (*verifiedApplicationRuntime, error) {
	if expected.TargetImage.PlatformManifestDigest == "" {
		return nil, nil
	}
	awaitApplicationHealth(ctx, expected, expected.TargetImage)
	wd := getWorkDir()
	var proof *verifiedApplicationRuntime
	err := withLifecycleMutation(wd, "use-cases upgrade", func() error {
		current, err := applicationrelease.Read(wd, expected.OperationID)
		if err != nil || current.State != applicationrelease.StateCheckpointed || current.Managed == nil || expected.Managed == nil ||
			*current.Managed != *expected.Managed || current.TargetImage != expected.TargetImage || current.WorkloadRef != expected.WorkloadRef ||
			current.ComposeProject != expected.ComposeProject || current.EntryComponent != expected.EntryComponent {
			return errors.New("application release changed before verification")
		}
		proof, err = verifyAutomaticRuntimeLocked(ctx, wd, current, current.TargetImage)
		return err
	})
	return proof, err
}
