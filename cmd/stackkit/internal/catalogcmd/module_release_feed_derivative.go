//go:build publisher

package catalogcmd

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/google/go-containerregistry/pkg/authn"
	"github.com/google/go-containerregistry/pkg/name"
	"github.com/google/go-containerregistry/pkg/v1/remote"
)

// releaseDerivative is the catalog pin of an image this repository builds from
// a module's upstream source with a patch (modules/<slug>/compat). Its tag
// names the StackKits release that published it, not the upstream version.
type releaseDerivative struct{ ref, digest string }

var derivativeVersion = regexp.MustCompile(`^([0-9]+\.[0-9]+\.[0-9]+)-kombify-cas\.[0-9]+$`)

// releaseDerivativePin finds the pin the module's build recipe publishes to;
// nil for a module without a recipe or without such a pin.
func releaseDerivativePin(modulesDir, slug string, pins map[string]string) (*releaseDerivative, error) {
	// #nosec G304 -- A fixed recipe path under the publisher's module directory; the slug is a validated local name.
	raw, err := os.ReadFile(filepath.Join(modulesDir, slug, "compat", "build-recipe.json"))
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var recipe struct {
		Registry  string `json:"registry"`
		TagPrefix string `json:"image_tag_prefix"`
	}
	if err := json.Unmarshal(raw, &recipe); err != nil || recipe.Registry == "" || recipe.TagPrefix == "" {
		return nil, fmt.Errorf("the build recipe of %s names no published image", slug)
	}
	var found *releaseDerivative
	for ref, digest := range pins {
		if !strings.HasPrefix(ref, recipe.Registry+":"+recipe.TagPrefix) {
			continue
		}
		if found != nil {
			return nil, fmt.Errorf("the catalog pins two derivatives of %s", slug)
		}
		found = &releaseDerivative{ref: ref, digest: digest}
	}
	return found, nil
}

// derivativeUpstreamVersion reads the upstream version from the label of the
// pinned bytes. The provenance.json of this tree can already describe the next
// image, which no home runs before the pin moves.
func derivativeUpstreamVersion(ctx context.Context, derivative releaseDerivative) (string, error) {
	reference, err := name.ParseReference(derivative.ref)
	if err != nil || !observedImageDigest.MatchString(derivative.digest) {
		return "", fmt.Errorf("incomplete derivative pin %s", derivative.ref)
	}
	pin, err := remote.Get(reference.Context().Digest(derivative.digest), remote.WithContext(ctx), remote.WithAuthFromKeychain(authn.DefaultKeychain))
	if err != nil {
		return "", fmt.Errorf("read derivative %s: %w", derivative.ref, registryError(err))
	}
	image, err := aliasLabelImage(pin)
	if err != nil {
		return "", fmt.Errorf("select derivative %s: %w", derivative.ref, registryError(err))
	}
	config, err := image.ConfigFile()
	if err != nil {
		return "", fmt.Errorf("read derivative %s: %w", derivative.ref, registryError(err))
	}
	match := derivativeVersion.FindStringSubmatch(config.Config.Labels["org.opencontainers.image.version"])
	if match == nil {
		return "", fmt.Errorf("derivative %s names no upstream version", derivative.ref)
	}
	return match[1], nil
}
