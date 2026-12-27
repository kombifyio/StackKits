package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
)

func pathIsWithin(root, candidate string) bool {
	relative, err := filepath.Rel(filepath.Clean(root), filepath.Clean(candidate))
	return err == nil && relative != ".." && !strings.HasPrefix(relative, ".."+string(filepath.Separator))
}

func projectRepository(repoRoot string, source sourceManifest, profiles []sourceProfile) error {
	selected := make(map[string]struct{}, len(profiles))
	selectedSources := make(map[string]struct{})
	selectedPackages := make(map[string]struct{}, len(profiles))
	for _, profile := range profiles {
		selected[profile.Slug] = struct{}{}
		selectedPackages[cleanRelativePath(profile.Package)] = struct{}{}
		for _, relativePath := range profile.ContractSources {
			selectedSources[cleanRelativePath(relativePath)] = struct{}{}
		}
	}
	for _, profile := range source.Profiles {
		if _, keep := selected[profile.Slug]; keep {
			continue
		}
		for _, relativePath := range profile.ContractSources {
			clean := filepath.ToSlash(filepath.Clean(filepath.FromSlash(relativePath)))
			if _, sharedWithSelectedProfile := selectedSources[clean]; sharedWithSelectedProfile {
				continue
			}
			if err := removeProjectedSource(repoRoot, relativePath); err != nil {
				return err
			}
		}
		packagePath := cleanRelativePath(profile.Package)
		for selectedPackage := range selectedPackages {
			if relativePathsOverlap(packagePath, selectedPackage) {
				return fmt.Errorf("cannot safely remove unselected profile package %q because it overlaps selected package %q", packagePath, selectedPackage)
			}
		}
		if err := removeProjectedProfilePackage(repoRoot, packagePath); err != nil {
			return err
		}
	}
	for _, relativePath := range source.InternalSources {
		if err := removeProjectedSource(repoRoot, relativePath); err != nil {
			return err
		}
	}
	profileSource, err := renderProfileSource(profiles)
	if err != nil {
		return err
	}
	if err := writeProjectedSource(repoRoot, source.ProfileSource, profileSource); err != nil {
		return err
	}
	if err := projectOpenAPI(repoRoot, source.OpenAPI, profiles); err != nil {
		return err
	}
	projectedManifest, err := renderProjectedSourceManifest(source, profiles)
	if err != nil {
		return err
	}
	return writeProjectedSource(repoRoot, projectedSourceManifestPath, projectedManifest)
}

func cleanRelativePath(relativePath string) string {
	return filepath.ToSlash(filepath.Clean(filepath.FromSlash(relativePath)))
}

func relativePathsOverlap(left, right string) bool {
	return left == right || strings.HasPrefix(left, right+"/") || strings.HasPrefix(right, left+"/")
}

func renderProjectedSourceManifest(source sourceManifest, profiles []sourceProfile) ([]byte, error) {
	if len(profiles) == 0 {
		return nil, fmt.Errorf("cannot render an empty authority source manifest")
	}
	projected := sourceManifest{
		SchemaVersion: source.SchemaVersion,
		ProfileSource: source.ProfileSource,
		BaseSources:   append([]string(nil), source.BaseSources...),
		OpenAPI:       source.OpenAPI,
		Profiles:      make([]sourceProfile, len(profiles)),
	}
	for index, profile := range profiles {
		profile.ContractSources = append([]string(nil), profile.ContractSources...)
		projected.Profiles[index] = profile
	}
	data, err := json.MarshalIndent(projected, "", "  ")
	if err != nil {
		return nil, fmt.Errorf("encode projected authority source manifest: %w", err)
	}
	return append(data, '\n'), nil
}

func renderProfileSource(profiles []sourceProfile) ([]byte, error) {
	if len(profiles) == 0 {
		return nil, fmt.Errorf("cannot render an empty authority profile set")
	}
	var output strings.Builder
	output.WriteString("// Code generated from the governed Architecture v2 authority source; DO NOT EDIT.\n")
	output.WriteString("// Package foundation declares the exact product profiles present in this authority.\n")
	output.WriteString("package foundation\n\n#KitSlug: ")
	for index, profile := range profiles {
		if index > 0 {
			output.WriteString(" | ")
		}
		fmt.Fprintf(&output, "%q", profile.Slug)
	}
	output.WriteString("\n\nArchitectureV2AuthorityProfiles: [\n")
	for _, profile := range profiles {
		fmt.Fprintf(&output, "\t{slug: %q, package: %q},\n", profile.Slug, profile.Package)
	}
	output.WriteString("]\n")
	return []byte(output.String()), nil
}

func removeProjectedSource(repoRoot, relativePath string) error {
	path, err := guardedRepositoryPath(repoRoot, relativePath)
	if err != nil {
		return err
	}
	info, err := os.Lstat(path)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	if info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular() {
		return fmt.Errorf("refusing to remove non-regular projected source %s", relativePath)
	}
	return os.Remove(path)
}

func removeProjectedProfilePackage(repoRoot, relativePath string) error {
	path, err := guardedRepositoryPath(repoRoot, relativePath)
	if err != nil {
		return err
	}
	info, err := os.Lstat(path)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	if info.Mode()&os.ModeSymlink != 0 || !info.IsDir() {
		return fmt.Errorf("refusing to remove non-directory projected profile package %s", relativePath)
	}
	if err := ensureProjectedDirectory(repoRoot, filepath.Dir(path)); err != nil {
		return err
	}
	if err := validateRegularProjectedTree(path); err != nil {
		return err
	}
	return os.RemoveAll(path)
}

func validateRegularProjectedTree(root string) error {
	return filepath.WalkDir(root, func(path string, entry fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if entry.Type()&os.ModeSymlink != 0 {
			return fmt.Errorf("refusing projected profile package containing symlink or junction %s", path)
		}
		info, err := entry.Info()
		if err != nil {
			return err
		}
		if !info.IsDir() && !info.Mode().IsRegular() {
			return fmt.Errorf("refusing projected profile package containing non-regular entry %s", path)
		}
		return nil
	})
}

func writeProjectedSource(repoRoot, relativePath string, data []byte) error {
	path, err := guardedRepositoryPath(repoRoot, relativePath)
	if err != nil {
		return err
	}
	if err := ensureProjectedDirectory(repoRoot, filepath.Dir(path)); err != nil {
		return err
	}
	if info, statErr := os.Lstat(path); statErr == nil && info.Mode()&os.ModeSymlink != 0 { // #nosec G703 -- path came from guardedRepositoryPath, which refuses any path outside the repository root; this generator runs on the developer or CI checkout
		return fmt.Errorf("refusing to replace symlinked projected source %s", relativePath)
	} else if statErr != nil && !os.IsNotExist(statErr) {
		return statErr
	}
	// The catalog scaffold owns Contract. ADR-0055 declarations following
	// it are authored by each module and must survive an image refresh.
	if filepath.Base(path) == "module.cue" {
		if info, err := os.Lstat(path); err == nil {
			if !info.Mode().IsRegular() {
				return fmt.Errorf("expected a regular module file: %s", relativePath)
			}
			current, err := os.ReadFile(path)
			if err != nil {
				return err
			}
			if bytes.Contains(current, []byte("\nAppModuleV3:")) {
				start := bytes.Index(current, []byte("\n// AppModuleV3 "))
				if start < 0 || !bytes.Contains(current[start:], []byte("\nAppModuleV3:")) {
					return fmt.Errorf("cannot locate the authored AppModuleV3 section in %s", relativePath)
				}
				data = append(data, current[start:]...)
			}
		} else if !os.IsNotExist(err) {
			return err
		}
	}
	temporary, err := os.CreateTemp(filepath.Dir(path), ".authority-projection-*")
	if err != nil {
		return err
	}
	temporaryPath := temporary.Name()
	installed := false
	defer func() {
		_ = temporary.Close()
		if !installed {
			_ = os.Remove(temporaryPath) // #nosec G703 -- temporaryPath is the name of the temp file os.CreateTemp created beside the guarded target a few lines above
		}
	}()
	if err := temporary.Chmod(0o644); err != nil {
		return err
	}
	if _, err := temporary.Write(data); err != nil {
		return err
	}
	if err := temporary.Close(); err != nil {
		return err
	}
	if err := atomicReplaceProjectedSource(temporaryPath, path); err != nil {
		return err
	}
	installed = true
	return nil
}

func ensureProjectedDirectory(repoRoot, directory string) error {
	root := filepath.Clean(repoRoot)
	relative, err := filepath.Rel(root, filepath.Clean(directory))
	if err != nil || relative == ".." || strings.HasPrefix(relative, ".."+string(filepath.Separator)) {
		return fmt.Errorf("projected directory escapes repository: %q", directory)
	}
	rootInfo, err := os.Lstat(root)
	if err != nil {
		return err
	}
	if rootInfo.Mode()&os.ModeSymlink != 0 || !rootInfo.IsDir() {
		return fmt.Errorf("projected repository root is not a regular directory: %s", root)
	}
	current := root
	if relative == "." {
		return nil
	}
	for _, component := range strings.Split(relative, string(filepath.Separator)) {
		current = filepath.Join(current, component)
		info, statErr := os.Lstat(current)
		if os.IsNotExist(statErr) {
			if err := os.Mkdir(current, 0o755); err != nil {
				return err
			}
			continue
		}
		if statErr != nil {
			return statErr
		}
		if info.Mode()&os.ModeSymlink != 0 || !info.IsDir() {
			return fmt.Errorf("refusing projected output through non-directory path %s", current)
		}
	}
	return nil
}

func guardedRepositoryPath(repoRoot, relativePath string) (string, error) {
	if err := validateRelativeSourcePath(relativePath); err != nil {
		return "", err
	}
	root := filepath.Clean(repoRoot)
	target := filepath.Clean(filepath.Join(root, filepath.FromSlash(relativePath)))
	relative, err := filepath.Rel(root, target)
	if err != nil || relative == ".." || strings.HasPrefix(relative, ".."+string(filepath.Separator)) {
		return "", fmt.Errorf("projected source escapes repository: %q", relativePath)
	}
	return target, nil
}
