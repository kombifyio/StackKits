package commands

import (
	"context"
	"errors"
	"fmt"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/kombifyio/stackkits/internal/docker"
	"github.com/kombifyio/stackkits/internal/hostpreflight"
	"github.com/kombifyio/stackkits/internal/upgradelifecycle"
)

const (
	publicUpgradeImageAttempts = 3
	// publicUpgradeImageFreeSpace is the free space a download never goes below:
	// the running applications share the disk with it.
	publicUpgradeImageFreeSpace = uint64(1 << 30)
	publicUpgradeImageQuery     = 30 * time.Second
	publicUpgradeRepeatHint     = "run the same stackkit upgrade again"
)

var (
	downloadPublicUpgradeImages = pullPublicUpgradeImages
	errPublicUpgradeDiskFull    = errors.New("not enough free disk space for the new images")
)

// pullPublicUpgradeImages downloads the images of a release before its Apply
// needs them. Apply replaces one application after the other within short
// limits, so a slow line would otherwise stop it halfway with applications
// down. A plan with several nodes downloads only the images whose repository
// this node already runs; the others belong to other nodes.
func pullPublicUpgradeImages(ctx context.Context, generated upgradelifecycle.GeneratedImages) error {
	return pullReleaseImages(ctx, generated, publicUpgradeRepeatHint)
}

func pullReleaseImages(ctx context.Context, generated upgradelifecycle.GeneratedImages, repeat string) error {
	client := docker.NewLocalClient(docker.WithTimeout(publicUpgradeImageLimit))
	if len(generated.Images) == 0 || !client.IsInstalled() || !client.IsRunning(ctx) {
		return nil
	}
	local := map[string]bool{}
	if !generated.SingleNode {
		listed, err := queryPublicUpgradeDocker(ctx, client, "image", "ls", "--format", "{{.Repository}}")
		if err != nil {
			return fmt.Errorf("list the images of this server: %w", err)
		}
		for _, repository := range strings.Fields(string(listed)) {
			local[repository] = true
		}
	}
	var missing []upgradelifecycle.GeneratedImage
	for _, image := range generated.Images {
		repository := publicUpgradeImageRepository(image.Ref)
		if !generated.SingleNode && !local[familiarImageRepository(repository)] {
			continue
		}
		if _, err := queryPublicUpgradeDocker(
			ctx, client, "image", "inspect", "--format", "{{.Id}}", repository+"@"+image.Digest,
		); err == nil {
			continue
		}
		missing = append(missing, image)
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if len(missing) == 0 {
		return nil
	}
	storage := publicUpgradeImageStorage(ctx, client)
	printInfo("Downloading %d new image(s). The applications keep running.", len(missing))
	var pulled []string
	for index, image := range missing {
		printInfo("Image %d of %d: %s", index+1, len(missing), image.Ref)
		err := pullPublicUpgradeImage(ctx, client, image, storage)
		if err == nil {
			pulled = append(pulled, publicUpgradeImageRepository(image.Ref)+"@"+image.Digest)
			continue
		}
		if publicUpgradeImageUnavailable(err) {
			// Apply decides whether it needs an image this registry does not
			// serve; it may be one the release builds on the server.
			printVerbose("%s is not available for download: %v", image.Ref, err)
			continue
		}
		if errors.Is(err, errPublicUpgradeDiskFull) {
			// Give the space back: the home had enough of it before.
			for _, name := range pulled {
				_, _ = queryPublicUpgradeDocker(context.WithoutCancel(ctx), client, "image", "rm", name)
			}
			return fmt.Errorf("%w (%d image(s) are needed); free some space, then %s", err, len(missing), repeat)
		}
		return fmt.Errorf(
			"download image %s: %w; finished downloads are kept, %s to continue", image.Ref, err, repeat,
		)
	}
	return nil
}

// pullPublicUpgradeImage retries a broken download; Docker keeps the layers a
// broken attempt finished.
func pullPublicUpgradeImage(
	ctx context.Context,
	client *docker.Client,
	image upgradelifecycle.GeneratedImage,
	storage []string,
) error {
	for attempt := 1; ; attempt++ {
		err := pullPublicUpgradeImageOnce(ctx, client, image, storage)
		if err == nil || ctx.Err() != nil || attempt == publicUpgradeImageAttempts ||
			errors.Is(err, errPublicUpgradeDiskFull) || publicUpgradeImageUnavailable(err) {
			return err
		}
		select {
		case <-ctx.Done():
			return errors.Join(err, ctx.Err())
		case <-time.After(time.Duration(attempt) * 10 * time.Second):
		}
	}
}

func pullPublicUpgradeImageOnce(
	ctx context.Context,
	client *docker.Client,
	image upgradelifecycle.GeneratedImage,
	storage []string,
) error {
	pullContext, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)
	go func() {
		ticker := time.NewTicker(2 * time.Second)
		defer ticker.Stop()
		for {
			for _, path := range storage {
				if free, ok := hostpreflight.FreeBytes(path); ok && free < publicUpgradeImageFreeSpace {
					cancel(errPublicUpgradeDiskFull)
					return
				}
			}
			select {
			case <-pullContext.Done():
				return
			case <-ticker.C:
			}
		}
	}()
	_, err := client.Output(pullContext, "pull", "--quiet", image.Ref+"@"+image.Digest)
	if err == nil {
		return nil
	}
	if errors.Is(context.Cause(pullContext), errPublicUpgradeDiskFull) {
		return errPublicUpgradeDiskFull
	}
	detail := err.Error()
	var exit *exec.ExitError
	if errors.As(err, &exit) && len(exit.Stderr) != 0 {
		detail = strings.TrimSpace(string(exit.Stderr))
	}
	if strings.Contains(strings.ToLower(detail), "no space left on device") {
		return errPublicUpgradeDiskFull
	}
	return errors.New(detail)
}

func queryPublicUpgradeDocker(ctx context.Context, client *docker.Client, args ...string) ([]byte, error) {
	queryContext, cancel := context.WithTimeout(ctx, publicUpgradeImageQuery)
	defer cancel()
	return client.Output(queryContext, args...)
}

// publicUpgradeImageStorage names the directories image layers are written to.
func publicUpgradeImageStorage(ctx context.Context, client *docker.Client) []string {
	storage := []string{filepath.FromSlash("/var/lib/containerd")}
	root, err := queryPublicUpgradeDocker(ctx, client, "info", "--format", "{{.DockerRootDir}}")
	if directory := strings.TrimSpace(string(root)); err == nil && directory != "" {
		storage = append(storage, directory)
	}
	return storage
}

func publicUpgradeImageRepository(ref string) string {
	if tag := strings.LastIndex(ref, ":"); tag > strings.LastIndex(ref, "/") {
		return ref[:tag]
	}
	return ref
}

// familiarImageRepository is the name Docker lists a repository under.
func familiarImageRepository(repository string) string {
	repository = strings.TrimPrefix(repository, "docker.io/")
	return strings.TrimPrefix(repository, "library/")
}

func publicUpgradeImageUnavailable(err error) bool {
	detail := strings.ToLower(err.Error())
	for _, reason := range []string{
		"manifest unknown", "manifest for ", "not found", "denied", "unauthorized", "no matching manifest",
	} {
		if strings.Contains(detail, reason) {
			return true
		}
	}
	return false
}
