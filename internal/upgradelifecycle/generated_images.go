package upgradelifecycle

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"

	"github.com/kombifyio/stackkits/internal/generationartifact"
)

// GeneratedImage is one container image a generated release pins.
type GeneratedImage struct {
	Ref    string
	Digest string
}

// GeneratedImages are the images the artifacts of one generation pin.
type GeneratedImages struct {
	Images []GeneratedImage
	// SingleNode reports that every image runs on the one node of the plan. A
	// plan with several nodes does not say here which image runs where.
	SingleNode bool
}

const (
	generatedImageRef    = `[a-z0-9][a-z0-9-]*(?:\.[a-z0-9-]+)+(?::[0-9]+)?/[a-z0-9][a-z0-9._/-]*:[A-Za-z0-9_][A-Za-z0-9._-]*`
	generatedImageDigest = `sha256:[0-9a-f]{64}`
)

var (
	generatedImageRefPattern    = regexp.MustCompile(`^` + generatedImageRef + `$`)
	generatedImageDigestPattern = regexp.MustCompile(`^` + generatedImageDigest + `$`)
	generatedImagePinPattern    = regexp.MustCompile(`(` + generatedImageRef + `)@(` + generatedImageDigest + `)`)
)

// ReadGeneratedImages lists the images the artifacts of the generation in
// workspace pin. Artifact paths start at the workspace, not at outputRoot. The
// ResolvedPlan itself is not one of them: it also names the images of
// alternatives the home did not select.
func ReadGeneratedImages(workspace, outputRoot string, artifacts []generationartifact.RenderedArtifact) (GeneratedImages, error) {
	rawPlan, err := os.ReadFile(filepath.Join(workspace, filepath.FromSlash(outputRoot), ".stackkit", "resolved-plan.json")) // #nosec G304 -- This is the admitted generation output root.
	if err != nil {
		return GeneratedImages{}, fmt.Errorf("read the generated plan: %w", err)
	}
	var plan struct {
		Nodes []json.RawMessage `json:"nodes"`
	}
	if err := json.Unmarshal(rawPlan, &plan); err != nil {
		return GeneratedImages{}, fmt.Errorf("decode the generated plan: %w", err)
	}
	result := GeneratedImages{SingleNode: len(plan.Nodes) == 1}
	add := func(ref, digest string) {
		image := GeneratedImage{Ref: ref, Digest: digest}
		if generatedImageRefPattern.MatchString(ref) && generatedImageDigestPattern.MatchString(digest) &&
			!slices.Contains(result.Images, image) {
			result.Images = append(result.Images, image)
		}
	}
	for _, artifact := range artifacts {
		if artifact.ID == "resolved-plan" {
			continue
		}
		relative, err := safeRelative(artifact.Path)
		if err != nil {
			return GeneratedImages{}, fmt.Errorf("generated artifact %q: %w", artifact.ID, err)
		}
		raw, err := os.ReadFile(filepath.Join(workspace, filepath.FromSlash(relative))) // #nosec G304 -- safeRelative keeps the manifest path beneath the workspace.
		if err != nil {
			return GeneratedImages{}, fmt.Errorf("read generated artifact %q: %w", artifact.ID, err)
		}
		for _, match := range generatedImagePinPattern.FindAllSubmatch(raw, -1) {
			add(string(match[1]), string(match[2]))
		}
		var document any
		if json.Unmarshal(raw, &document) == nil {
			walkGeneratedImages(document, add)
		}
	}
	return result, nil
}

func walkGeneratedImages(value any, add func(ref, digest string)) {
	switch typed := value.(type) {
	case map[string]any:
		ref, _ := typed["ref"].(string)
		digest, _ := typed["digest"].(string)
		if ref != "" && digest != "" {
			add(ref, digest)
		}
		for _, child := range typed {
			walkGeneratedImages(child, add)
		}
	case []any:
		for _, child := range typed {
			walkGeneratedImages(child, add)
		}
	}
}
