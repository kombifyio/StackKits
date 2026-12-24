package nativehost

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"runtime"
	"slices"
	"strings"
	"time"

	"github.com/google/go-containerregistry/pkg/name"
)

// ReleaseRuntime is a local observation. Never return inspect output, labels,
// application environment, paths, or any of the health check's log entries.
type ReleaseRuntime struct {
	ContainerID            string    `json:"container_id,omitempty"`
	ImageID                string    `json:"image_config_digest,omitempty"`
	StartedAt              time.Time `json:"started_at"`
	PlatformManifestDigest string    `json:"platform_manifest_digest,omitempty"`
	OS                     string    `json:"os,omitempty"`
	Architecture           string    `json:"architecture,omitempty"`
	Health                 string    `json:"health,omitempty"`
}

type releaseContainer struct {
	ID           string `json:"Id"`
	Image        string
	RestartCount int
	Config       struct {
		Image  string
		Labels map[string]string
	}
	State struct {
		Status                            string
		Running, Paused, Restarting, Dead bool
		StartedAt                         time.Time
		Health                            *struct{ Status string }
	}
	ImageManifestDescriptor *struct {
		Digest, MediaType string
		Platform          *struct{ OS, Architecture string }
	}
}

func (d OwnAdoptionDocker) releaseContainerIDs(ctx context.Context, project, entry string) ([]string, error) {
	if !ownAdoptionLabelValue.MatchString(project) || !ownAdoptionLabelValue.MatchString(entry) {
		return nil, errors.New("invalid Compose identity")
	}
	raw, err := d.run(ctx, []string{"ps", "-aq", "--no-trunc", "--filter", "label=com.docker.compose.project=" + project, "--filter", "label=com.docker.compose.service=" + entry})
	return strings.Fields(string(raw)), err
}

// ApplicationContainer reads which image the container of one Compose service
// was created from and whether it runs. Without a container both are empty.
func (d OwnAdoptionDocker) ApplicationContainer(ctx context.Context, project, component string) (image string, running bool, err error) {
	ids, err := d.releaseContainerIDs(ctx, project, component)
	if err != nil || len(ids) == 0 {
		return "", false, err
	}
	c, err := d.releaseContainer(ctx, project, component)
	if err != nil {
		return "", false, err
	}
	return c.Config.Image, c.State.Running && !c.State.Paused && !c.State.Restarting && !c.State.Dead, nil
}

func (d OwnAdoptionDocker) releaseContainer(ctx context.Context, project, entry string) (releaseContainer, error) {
	var zero releaseContainer
	ids, err := d.releaseContainerIDs(ctx, project, entry)
	if err != nil || len(ids) != 1 {
		return zero, errors.New("no unique application container")
	}
	return d.releaseContainerByID(ctx, project, entry, ids[0])
}

func (d OwnAdoptionDocker) releaseContainerByID(ctx context.Context, project, entry, id string) (releaseContainer, error) {
	var zero releaseContainer
	if !validOwnAdoptionContainerID(id) {
		return zero, errors.New("no unique application container")
	}
	raw, err := d.InspectContainer(ctx, id)
	var rows []releaseContainer
	if err != nil || json.Unmarshal(raw, &rows) != nil || len(rows) != 1 {
		return zero, errors.New("container unavailable")
	}
	c := rows[0]
	if c.ID != id || c.Config.Labels["com.docker.compose.project"] != project ||
		c.Config.Labels["com.docker.compose.service"] != entry || !strings.EqualFold(c.Config.Labels["com.docker.compose.oneoff"], "false") {
		return zero, errors.New("container identity mismatch")
	}
	return c, nil
}

// ObserveRelease reads the local Docker engine twice around the image lookup.
// A tag, RepoDigest or configuration ID cannot substitute for the engine's
// platform-specific descriptor of the image that actually created this container.
func (d OwnAdoptionDocker) ObserveRelease(ctx context.Context, project, entry, ref, digest string) (ReleaseRuntime, string) {
	var zero ReleaseRuntime
	c, err := d.releaseContainer(ctx, project, entry)
	if err != nil {
		return zero, "container_unavailable"
	}
	if !c.State.Running || c.State.Status != "running" || c.State.Paused || c.State.Restarting || c.State.Dead || c.State.StartedAt.IsZero() {
		return zero, "container_not_running"
	}
	if c.State.Health == nil || c.State.Health.Status != "healthy" {
		return zero, "health_unconfirmed"
	}
	return d.verifyReleaseImage(ctx, project, entry, ref, digest, c, "healthy")
}

// ConfirmExitedRelease admits recovery only for the exact, stopped target.
// Missing, replaced, paused and restarting containers remain indeterminate.
func (d OwnAdoptionDocker) ConfirmExitedRelease(ctx context.Context, project, entry, ref, digest, manifest string) error {
	c, err := d.releaseContainer(ctx, project, entry)
	if err != nil || c.State.Status != "exited" || c.State.Running || c.State.Paused || c.State.Restarting || c.State.Dead || c.State.StartedAt.IsZero() {
		return errors.New("cannot establish that the target container has exited")
	}
	image, reason := d.verifyReleaseImage(ctx, project, entry, ref, digest, c, "")
	if reason != "" || image.PlatformManifestDigest != manifest {
		return errors.New("stopped target image or platform changed")
	}
	return nil
}

// ConfirmNotStartedSince admits recovery of an update that was cut off before
// its target ran: every container of the entry service is off, was created from
// one of the two releases, and none has started since the checkpoint. Compose
// creates the new container beside the old one, so both can be there.
func (d OwnAdoptionDocker) ConfirmNotStartedSince(ctx context.Context, project, entry string, images []string, checkpoint time.Time) error {
	ids, err := d.releaseContainerIDs(ctx, project, entry)
	if err != nil || len(ids) == 0 {
		return errors.New("cannot establish that the target never ran: no application container")
	}
	for _, id := range ids {
		c, err := d.releaseContainerByID(ctx, project, entry, id)
		if err != nil {
			return err
		}
		if c.State.Status != "exited" && c.State.Status != "created" || c.State.Running || c.State.Paused || c.State.Restarting || c.State.Dead {
			return errors.New("cannot establish that the application is off")
		}
		if !slices.Contains(images, c.Config.Image) {
			return errors.New("the application container belongs to neither release")
		}
		if c.State.StartedAt.After(checkpoint) {
			return errors.New("the application ran after the checkpoint")
		}
	}
	return nil
}

func (d OwnAdoptionDocker) verifyReleaseImage(ctx context.Context, project, entry, ref, digest string, c releaseContainer, health string) (ReleaseRuntime, string) {
	var zero ReleaseRuntime
	if c.Config.Image != ref+"@"+digest || !ownAdoptionImageID.MatchString(c.Image) || !ownAdoptionImageID.MatchString(digest) {
		return zero, "image_mismatch"
	}
	repo, err := name.ParseReference(ref, name.StrictValidation)
	if err != nil {
		return zero, "image_mismatch"
	}
	var images []struct {
		ID               string `json:"Id"`
		OS, Architecture string
		RepoDigests      []string
	}
	raw, err := d.InspectImage(ctx, c.Image)
	if err != nil || json.Unmarshal(raw, &images) != nil || len(images) != 1 || images[0].ID != c.Image {
		return zero, "image_unavailable"
	}
	image := images[0]
	if image.OS != runtime.GOOS || image.Architecture != runtime.GOARCH {
		return zero, "platform_mismatch"
	}
	bound := false
	for _, raw := range image.RepoDigests {
		pinned, err := name.NewDigest(raw)
		if err == nil && pinned.Context().Name() == repo.Context().Name() && pinned.DigestStr() == digest {
			bound = true
			break
		}
	}
	if !bound {
		return zero, "image_digest_unconfirmed"
	}
	desc := c.ImageManifestDescriptor
	if desc == nil || !ownAdoptionImageID.MatchString(desc.Digest) ||
		(desc.MediaType != "application/vnd.oci.image.manifest.v1+json" && desc.MediaType != "application/vnd.docker.distribution.manifest.v2+json") {
		return zero, "platform_manifest_unavailable"
	}
	if p := desc.Platform; p != nil && (p.OS != image.OS || p.Architecture != image.Architecture) {
		return zero, "platform_mismatch"
	}
	again, err := d.releaseContainer(ctx, project, entry)
	if err != nil || !reflect.DeepEqual(c, again) {
		return zero, "container_changed"
	}
	return ReleaseRuntime{ContainerID: c.ID, ImageID: c.Image, StartedAt: c.State.StartedAt, PlatformManifestDigest: desc.Digest,
		OS: image.OS, Architecture: image.Architecture, Health: health}, ""
}
