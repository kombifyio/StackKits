package imagepreparation

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/kombifyio/stackkits/internal/releaseindex"
)

type ContainerCache interface {
	Run(context.Context, ...string) ([]byte, error)
}

type containerInputCache interface {
	RunInput(context.Context, *os.File, ...string) ([]byte, error)
}

type Options struct {
	SourceKind SourceKind
	Candidate  *CandidateSelection
	Authority  Authority
	CacheRoot  string
	Target     string
	Executable string
	Version    string
	Installer  releaseindex.Installer
	Docker     ContainerCache
	// Host observation is injectable only for package tests. The CLI always
	// supplies ObserveHost and LocalDocker; manifests never supply these facts.
	ObserveHost func() (Platform, error)
}

func ObserveHost() (Platform, error) {
	if runtime.GOOS != "linux" {
		return Platform{}, errors.New("neutral image preparation requires a Linux Ubuntu host")
	}
	raw, err := os.ReadFile("/etc/os-release")
	if err != nil {
		return Platform{}, err
	}
	values := map[string]string{}
	for _, line := range strings.Split(string(raw), "\n") {
		key, value, ok := strings.Cut(line, "=")
		if ok {
			values[key] = strings.Trim(value, "\"'")
		}
	}
	if values["ID"] != "ubuntu" || (values["VERSION_ID"] != "26.04" && values["VERSION_ID"] != "24.04") || (runtime.GOARCH != "amd64" && runtime.GOARCH != "arm64") {
		return Platform{}, errors.New("neutral image profile requires Ubuntu 26.04 or 24.04 on amd64 or arm64")
	}
	return Platform{OS: runtime.GOOS, Arch: runtime.GOARCH, Distribution: values["ID"], Version: values["VERSION_ID"]}, nil
}

// CleanTarget refuses every existing entry, including foreign custody nested
// beneath arbitrary directories. Preparation never scrubs an initialized host.
func CleanTarget(target string) error {
	if err := SafePath(target); err != nil {
		return err
	}
	entries, err := os.ReadDir(target)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if len(entries) != 0 {
		return fmt.Errorf("%w: deployment target must be empty", ErrNotNeutral)
	}
	return nil
}

// SafePath checks every existing ancestor, not just the final directory.
func SafePath(name string) error {
	absolute, err := filepath.Abs(name)
	if err != nil {
		return err
	}
	for current := absolute; ; current = filepath.Dir(current) {
		info, err := os.Lstat(current)
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
		if err == nil && info.Mode()&os.ModeSymlink != 0 {
			return fmt.Errorf("image path cannot traverse a symlink: %s", current)
		}
		parent := filepath.Dir(current)
		if parent == current {
			break
		}
	}
	return nil
}

func validateOptions(options Options) (Platform, error) {
	if err := CleanTarget(options.Target); err != nil {
		return Platform{}, err
	}
	return validateCacheOptions(options)
}

func validateCacheOptions(options Options) (Platform, error) {
	if options.Authority == nil || options.ObserveHost == nil || options.Docker == nil || options.Installer.Attestations == nil {
		return Platform{}, errors.New("trusted host observation, local container cache and release verifier are required")
	}
	if options.Version == "" || options.Version == "dev" || strings.ContainsAny(options.Version, "/\\") {
		return Platform{}, errors.New("an exact published running release is required")
	}
	if options.SourceKind != "" && options.SourceKind != PublicReleaseSource && options.SourceKind != PreviewCandidateSource {
		return Platform{}, errors.New("unknown neutral source kind")
	}
	if options.candidateSource() {
		if _, err := candidateDirectory(options); err != nil {
			return Platform{}, err
		}
	} else if options.Candidate != nil {
		return Platform{}, errors.New("candidate selection requires explicit preview-candidate source kind")
	} else if exact, err := releaseindex.ExactTagForBuildVersion(options.Version); err != nil || exact != options.Version {
		return Platform{}, errors.New("neutral image requires an exact published release tag")
	}
	if err := separateDirectories(options.CacheRoot, options.Target); err != nil {
		return Platform{}, err
	}
	return options.ObserveHost()
}

func emptyRuntime(ctx context.Context, docker ContainerCache, platform Platform) error {
	raw, err := docker.Run(ctx, "info", "--format", "{{json .}}")
	if err != nil {
		return err
	}
	var info struct {
		OSType       string
		Architecture string
	}
	if err := json.Unmarshal(raw, &info); err != nil {
		return err
	}
	arch := info.Architecture
	if arch == "x86_64" {
		arch = "amd64"
	}
	if arch == "aarch64" {
		arch = "arm64"
	}
	if info.OSType != platform.OS || arch != platform.Arch {
		return errors.New("local Docker daemon platform does not match observed host")
	}
	for _, args := range [][]string{{"container", "ls", "--all", "--quiet"}, {"volume", "ls", "--quiet"}} {
		raw, err := docker.Run(ctx, args...)
		if err != nil {
			return err
		}
		if len(bytes.TrimSpace(raw)) != 0 {
			return errors.New("image bake requires no Docker containers (including stopped) or volumes")
		}
	}
	return nil
}

func inspectImages(ctx context.Context, docker ContainerCache, manifest Manifest) error {
	for _, image := range manifest.Profile.Images {
		ref := image.Ref + "@" + image.Digest
		raw, err := docker.Run(ctx, "image", "inspect", ref)
		if err != nil {
			return err
		}
		var inspections []struct {
			OS          string `json:"Os"`
			Arch        string `json:"Architecture"`
			RepoDigests []string
		}
		if err := json.Unmarshal(raw, &inspections); err != nil {
			return err
		}
		if len(inspections) != 1 || inspections[0].OS != manifest.Platform.OS || inspections[0].Arch != manifest.Platform.Arch {
			return fmt.Errorf("cached %s does not match observed platform", image.Component)
		}
		found := false
		for _, digest := range inspections[0].RepoDigests {
			if strings.HasSuffix(digest, "@"+image.Digest) {
				found = true
			}
		}
		if !found {
			return fmt.Errorf("cached %s has no authoritative repository digest", image.Component)
		}
	}
	return nil
}

// A bake may contain a partial cache of the selected core profile, but cannot
// capture unrelated image layers or builder caches left by previous workloads.
func neutralContainerCache(ctx context.Context, docker ContainerCache, profile Profile, platform Platform) error {
	allowed := map[string]bool{}
	for _, image := range profile.Images {
		raw, err := docker.Run(ctx, "image", "inspect", image.Ref+"@"+image.Digest)
		if err != nil {
			continue
		} // Not cached yet; preparation will pull this pin.
		var images []struct {
			ID          string `json:"Id"`
			OS          string `json:"Os"`
			Arch        string `json:"Architecture"`
			RepoDigests []string
		}
		if err := json.Unmarshal(raw, &images); err != nil {
			return err
		}
		if len(images) != 1 || images[0].OS != platform.OS || images[0].Arch != platform.Arch {
			return fmt.Errorf("%w: cached profile image has another platform", ErrNotNeutral)
		}
		for _, digest := range images[0].RepoDigests {
			if strings.HasSuffix(digest, "@"+image.Digest) {
				allowed[images[0].ID] = true
			}
		}
	}
	raw, err := docker.Run(ctx, "image", "ls", "--all", "--no-trunc", "--quiet")
	if err != nil {
		return err
	}
	for _, id := range strings.Fields(string(raw)) {
		if !allowed[id] {
			return fmt.Errorf("%w: local Docker contains an image outside the selected core cache", ErrNotNeutral)
		}
	}
	raw, err = docker.Run(ctx, "system", "df", "--format", "{{json .}}")
	if err != nil {
		return err
	}
	decoder := json.NewDecoder(bytes.NewReader(raw))
	found := false
	for {
		var entry struct {
			Type       string
			TotalCount string
		}
		if err := decoder.Decode(&entry); err == io.EOF {
			break
		} else if err != nil {
			return err
		}
		if entry.Type == "Build Cache" {
			found = true
			if entry.TotalCount != "0" {
				return fmt.Errorf("%w: local Docker contains build cache", ErrNotNeutral)
			}
		}
	}
	if !found {
		return errors.New("local Docker did not report build-cache neutrality")
	}
	return nil
}
