//go:build publisher

package catalogcmd

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/google/go-containerregistry/pkg/name"
	v1 "github.com/google/go-containerregistry/pkg/v1"
	"github.com/google/go-containerregistry/pkg/v1/remote"
	"github.com/google/go-containerregistry/pkg/v1/remote/transport"
)

// An index can outlive its platform manifests. Check every Linux image in
// the candidate, including the ones reused from an attested previous feed.
// Reject an oversized index as a whole, never qualify a truncated map.
const (
	maxLinuxManifests    = 16
	registryStageTimeout = 3 * time.Minute
)

var linuxManifestPlatform = regexp.MustCompile("^linux/[a-z0-9][a-z0-9_.-]*(/[a-z0-9][a-z0-9_.-]*)?$")

// resolveCandidate reuses the platform map and age from a previously
// verified feed only if the tag still points to the same live image or index.
func (o *releaseObserver) resolveCandidate(ctx context.Context, puller *remote.Puller, reference name.Reference, ref string) (releaseFeedCandidate, error) {
	ctx, cancel := context.WithTimeout(ctx, registryStageTimeout)
	defer cancel()
	if cached, ok := o.previousByRef[ref]; ok && cached.Digest != "" && len(cached.Platforms) > 0 {
		root, err := puller.Head(ctx, reference)
		// Incomplete HEAD metadata or an unsupported method can still be
		// resolved by a full GET. Respect explicit refusals and rate limits.
		var requestErr *url.Error
		var status *transport.Error
		if errors.As(err, &requestErr) || (errors.As(err, &status) && status.StatusCode != http.StatusMethodNotAllowed && status.StatusCode != http.StatusNotImplemented) {
			return releaseFeedCandidate{}, err
		}
		if err == nil && root.Digest.String() == cached.Digest {
			if err := verifyPlatformManifests(ctx, puller, reference.Context(), *root, cached.Platforms, nil); err != nil {
				return releaseFeedCandidate{}, err
			}
			return releaseFeedCandidate{
				Digest: cached.Digest, Platforms: maps.Clone(cached.Platforms),
				PublishedAt: cached.PublishedAt, FirstObservedAt: cached.FirstObservedAt,
			}, nil
		}
	}
	root, err := puller.Get(ctx, reference)
	if err != nil {
		return releaseFeedCandidate{}, err
	}
	candidate := releaseFeedCandidate{Digest: root.Digest.String(), Platforms: make(map[string]string)}
	var descriptors map[string]v1.Descriptor
	switch {
	case root.MediaType.IsIndex():
		index, err := root.ImageIndex()
		if err != nil {
			return releaseFeedCandidate{}, err
		}
		manifest, err := index.IndexManifest()
		if err != nil {
			return releaseFeedCandidate{}, err
		}
		candidate.PublishedAt = manifest.Annotations["org.opencontainers.image.created"]
		descriptors = make(map[string]v1.Descriptor)
		for _, child := range manifest.Manifests {
			p := child.Platform
			if p == nil || p.OS != "linux" {
				continue // includes unknown/unknown attestation descriptors
			}
			platform := platformKey(*p)
			if !child.MediaType.IsImage() || child.Size <= 0 || strings.ContainsAny(p.Architecture+p.Variant, "/") {
				return releaseFeedCandidate{}, fmt.Errorf("invalid Linux image descriptor")
			}
			if _, duplicate := candidate.Platforms[platform]; duplicate {
				return releaseFeedCandidate{}, fmt.Errorf("duplicate Linux image platform")
			}
			if len(candidate.Platforms) >= maxLinuxManifests {
				return releaseFeedCandidate{}, fmt.Errorf("too many Linux image platforms")
			}
			candidate.Platforms[platform] = child.Digest.String()
			descriptors[platform] = child
		}
	case root.MediaType.IsImage():
		image, err := root.Image()
		if err != nil {
			return releaseFeedCandidate{}, err
		}
		config, err := image.ConfigFile()
		if err != nil {
			return releaseFeedCandidate{}, err
		}
		if config.OS != "linux" || strings.ContainsAny(config.Architecture+config.Variant, "/") {
			return releaseFeedCandidate{}, fmt.Errorf("expected a Linux image")
		}
		if !config.Created.IsZero() && config.Created.Year() > 1970 {
			candidate.PublishedAt = config.Created.UTC().Format(time.RFC3339)
		}
		candidate.Platforms[platformKey(v1.Platform{OS: config.OS, Architecture: config.Architecture, Variant: config.Variant})] = candidate.Digest
	default:
		return releaseFeedCandidate{}, fmt.Errorf("unexpected manifest type %q", root.MediaType)
	}
	if err := verifyPlatformManifests(ctx, puller, reference.Context(), root.Descriptor, candidate.Platforms, descriptors); err != nil {
		return releaseFeedCandidate{}, err
	}
	return candidate, nil
}

// The signed cache carries digests, not descriptor sizes. Require a live
// non-empty image manifest and compare all advertised size and type data.
// Never fetch a layer or reuse the parent's availability for a child.
func verifyPlatformManifests(ctx context.Context, puller *remote.Puller, repo name.Repository, root v1.Descriptor, platforms map[string]string, descriptors map[string]v1.Descriptor) error {
	parent := root.Digest.String()
	if !observedImageDigest.MatchString(parent) || root.Size <= 0 || len(platforms) == 0 || len(platforms) > maxLinuxManifests {
		return fmt.Errorf("invalid registry manifest or Linux platform count")
	}
	// A manifest may be intentionally shared across compatible variants.
	// Keep every platform and verify each distinct digest once.
	verified := make(map[string]*v1.Descriptor, len(platforms))
	for _, platform := range slices.Sorted(maps.Keys(platforms)) {
		digest := platforms[platform]
		if !linuxManifestPlatform.MatchString(platform) || strings.Split(platform, "/")[1] == "unknown" || platform == "linux/arm64/v8" ||
			!observedImageDigest.MatchString(digest) {
			return fmt.Errorf("invalid Linux image binding")
		}
		if root.MediaType.IsImage() && len(platforms) == 1 && digest == parent {
			return nil // the live root itself is the single platform
		}
		if !root.MediaType.IsIndex() || digest == parent {
			return fmt.Errorf("invalid registry image hierarchy for %s", platform)
		}
		child, ok := verified[digest]
		if !ok {
			var err error
			child, err = puller.Head(ctx, repo.Digest(digest))
			if err != nil {
				return fmt.Errorf("verify %s image manifest: %w", platform, err)
			}
			if !child.MediaType.IsImage() || child.Digest.String() != digest || child.Size <= 0 {
				return fmt.Errorf("inconsistent image manifest for %s", platform)
			}
			verified[digest] = child
		}
		if descriptors != nil {
			expected := descriptors[platform]
			if child.Size != expected.Size || child.MediaType != expected.MediaType {
				return fmt.Errorf("unexpected image manifest size or type for %s", platform)
			}
		}
	}
	return nil
}

func platformKey(platform v1.Platform) string {
	key := platform.OS + "/" + platform.Architecture
	if platform.Variant != "" && !(platform.Architecture == "arm64" && platform.Variant == "v8") {
		key += "/" + platform.Variant
	}
	return key
}
