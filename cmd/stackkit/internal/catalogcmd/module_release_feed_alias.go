//go:build publisher

package catalogcmd

import (
	"context"
	"fmt"
	"regexp"
	"strings"

	"github.com/google/go-containerregistry/pkg/authn"
	v1 "github.com/google/go-containerregistry/pkg/v1"
	"github.com/google/go-containerregistry/pkg/v1/remote"
)

// A moving major (v3) cannot be compared to a release (v3.7.9).
// Do not broaden this to two-part release schemes or suffixes.
var majorTag = regexp.MustCompile(`^v[0-9]+$`)

// exactMajorTag reads the config of the pinned bytes, never the moving tag.
// A version label is only a hint. Require the exact tag in the same repository
// to point at the same complete digest, including all platform manifests.
func exactMajorTag(ctx context.Context, target releaseWatchTarget) (string, error) {
	if !observedImageDigest.MatchString(target.currentDigest) {
		return "", fmt.Errorf("major alias %s lacks an immutable digest", target.currentTag)
	}
	opts := []remote.Option{remote.WithContext(ctx), remote.WithAuthFromKeychain(authn.DefaultKeychain)}
	pin, err := remote.Get(target.repository.Digest(target.currentDigest), opts...)
	if err != nil {
		return "", fmt.Errorf("read pinned image for %s: %w", target.currentTag, registryError(err))
	}
	image, err := aliasLabelImage(pin)
	if err != nil {
		return "", fmt.Errorf("select pinned image for %s: %w", target.currentTag, registryError(err))
	}
	config, err := image.ConfigFile()
	if err != nil {
		return "", fmt.Errorf("read pinned config for %s: %w", target.currentTag, registryError(err))
	}
	if config.OS != "linux" {
		return "", fmt.Errorf("no linux image for %s", target.currentTag)
	}
	tag := "v" + strings.TrimPrefix(config.Config.Labels["org.opencontainers.image.version"], "v")
	version, ok := parseReleaseVersion(tag)
	if !ok || len(version.core) != 3 || version.shape != "" || !strings.HasPrefix(tag, target.currentTag+".") || !observedImageTag.MatchString(tag) {
		return "", fmt.Errorf("major alias %s has no exact release label in its line", target.currentTag)
	}
	descriptor, err := remote.Head(target.repository.Tag(tag), opts...)
	if err != nil {
		return "", fmt.Errorf("verify pinned release %s: %w", tag, registryError(err))
	}
	if descriptor.Digest.String() != target.currentDigest {
		return "", fmt.Errorf("release %s does not match the digest pinned by %s", tag, target.currentTag)
	}
	return tag, nil
}

// Only the label hint comes from one Linux image. Version proof always
// compares the complete digest, regardless of the publisher's architecture.
func aliasLabelImage(pin *remote.Descriptor) (v1.Image, error) {
	if !pin.MediaType.IsIndex() {
		return pin.Image()
	}
	index, err := pin.ImageIndex()
	if err != nil {
		return nil, err
	}
	return firstLinuxImage(index)
}

func firstLinuxImage(index v1.ImageIndex) (v1.Image, error) {
	manifest, err := index.IndexManifest()
	if err != nil {
		return nil, err
	}
	for _, child := range manifest.Manifests {
		if p := child.Platform; p != nil && p.OS == "linux" && p.Architecture != "" && p.Architecture != "unknown" && child.MediaType.IsImage() {
			return index.Image(child.Digest)
		}
	}
	return nil, fmt.Errorf("no linux platform image in pinned index")
}
