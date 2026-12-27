package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

func resolveBundleInputs(repoFlag, sourceFlag, profilesFlag string, project bool) (string, sourceManifest, []sourceProfile, error) {
	repoRoot, err := filepath.Abs(repoFlag)
	if err != nil {
		return "", sourceManifest{}, nil, err
	}
	sourcePath := strings.TrimSpace(sourceFlag)
	if sourcePath == "" {
		sourcePath = filepath.Join(repoRoot, "architecture", "v2", "authority-manifest.json")
	} else if sourcePath, err = filepath.Abs(sourcePath); err != nil {
		return "", sourceManifest{}, nil, err
	}
	source, err := readSourceManifest(sourcePath)
	if err != nil {
		return "", sourceManifest{}, nil, err
	}
	profiles, err := selectProfiles(source.Profiles, profilesFlag)
	if err != nil {
		return "", sourceManifest{}, nil, err
	}
	if !project && len(profiles) != len(source.Profiles) {
		return "", sourceManifest{}, nil, fmt.Errorf("a subset profile bundle requires -project so CUE and OpenAPI are projected consistently")
	}
	if project {
		if pathIsWithin(repoRoot, sourcePath) {
			return "", sourceManifest{}, nil, fmt.Errorf("refusing to project the authority source repository in place; use a separate materialized export tree")
		}
		if err := projectRepository(repoRoot, source, profiles); err != nil {
			return "", sourceManifest{}, nil, err
		}
		source.InternalSources = nil
	}
	return repoRoot, source, profiles, nil
}

func productProfileScope(available, selected []sourceProfile) (string, error) {
	public := make([]sourceProfile, 0, len(available))
	for _, profile := range available {
		if profile.Visibility == "public" {
			public = append(public, profile)
		}
	}
	if sameProfileSet(selected, public) {
		return "oss", nil
	}
	if sameProfileSet(selected, available) {
		return "platform", nil
	}
	slugs := make([]string, 0, len(selected))
	for _, profile := range selected {
		slugs = append(slugs, profile.Slug)
	}
	sort.Strings(slugs)
	return "", fmt.Errorf(
		"unsupported product authority profile set %v; expected all public profiles or the complete platform profile set",
		slugs,
	)
}

func sameProfileSet(left, right []sourceProfile) bool {
	if len(left) != len(right) {
		return false
	}
	expected := make(map[string]struct{}, len(right))
	for _, profile := range right {
		expected[profile.Slug] = struct{}{}
	}
	for _, profile := range left {
		if _, ok := expected[profile.Slug]; !ok {
			return false
		}
	}
	return true
}

func readSourceManifest(path string) (sourceManifest, error) {
	data, err := os.ReadFile(filepath.Clean(path))
	if err != nil {
		return sourceManifest{}, fmt.Errorf("read authority source manifest: %w", err)
	}
	var source sourceManifest
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&source); err != nil {
		return sourceManifest{}, fmt.Errorf("decode authority source manifest: %w", err)
	}
	var trailing any
	if err := decoder.Decode(&trailing); err != io.EOF {
		if err == nil {
			return sourceManifest{}, fmt.Errorf("authority source manifest contains trailing JSON values")
		}
		return sourceManifest{}, fmt.Errorf("decode trailing authority source manifest data: %w", err)
	}
	if source.SchemaVersion != sourceSchemaVersion {
		return sourceManifest{}, fmt.Errorf("unsupported authority source schema %q", source.SchemaVersion)
	}
	if len(source.Profiles) == 0 {
		return sourceManifest{}, fmt.Errorf("authority source manifest has no profiles")
	}
	if err := validateRelativeSourcePath(source.ProfileSource); err != nil {
		return sourceManifest{}, fmt.Errorf("profileSource: %w", err)
	}
	if err := validateRelativeSourcePath(source.OpenAPI); err != nil {
		return sourceManifest{}, fmt.Errorf("openAPI: %w", err)
	}
	seenProfiles := make(map[string]struct{}, len(source.Profiles))
	for index, profile := range source.Profiles {
		if strings.TrimSpace(profile.Slug) == "" || strings.TrimSpace(profile.Package) == "" {
			return sourceManifest{}, fmt.Errorf("profiles[%d] requires slug and package", index)
		}
		if _, exists := seenProfiles[profile.Slug]; exists {
			return sourceManifest{}, fmt.Errorf("duplicate authority profile %q", profile.Slug)
		}
		seenProfiles[profile.Slug] = struct{}{}
		if err := validateRelativeSourcePath(profile.Package); err != nil {
			return sourceManifest{}, fmt.Errorf("profile %s package: %w", profile.Slug, err)
		}
		if profile.Visibility != "public" && profile.Visibility != "private" {
			return sourceManifest{}, fmt.Errorf("profile %s has unsupported visibility %q", profile.Slug, profile.Visibility)
		}
		for _, relativePath := range profile.ContractSources {
			if err := validateRelativeSourcePath(relativePath); err != nil {
				return sourceManifest{}, fmt.Errorf("profile %s contract source: %w", profile.Slug, err)
			}
		}
	}
	for _, relativePath := range source.BaseSources {
		if err := validateRelativeSourcePath(relativePath); err != nil {
			return sourceManifest{}, fmt.Errorf("base source: %w", err)
		}
	}
	for _, relativePath := range source.InternalSources {
		if err := validateRelativeSourcePath(relativePath); err != nil {
			return sourceManifest{}, fmt.Errorf("internal source: %w", err)
		}
	}
	return source, nil
}

func validateRelativeSourcePath(relativePath string) error {
	clean := filepath.Clean(filepath.FromSlash(strings.TrimSpace(relativePath)))
	if clean == "." || filepath.IsAbs(clean) || clean == ".." || strings.HasPrefix(clean, ".."+string(filepath.Separator)) {
		return fmt.Errorf("unsafe repository-relative path %q", relativePath)
	}
	return nil
}

func selectProfiles(available []sourceProfile, raw string) ([]sourceProfile, error) {
	requested := strings.TrimSpace(raw)
	if requested == "" || requested == "all" {
		return append([]sourceProfile(nil), available...), nil
	}
	if requested == "public" {
		selected := make([]sourceProfile, 0, len(available))
		for _, profile := range available {
			if profile.Visibility == "public" {
				selected = append(selected, profile)
			}
		}
		if len(selected) == 0 {
			return nil, fmt.Errorf("authority source manifest has no public profiles")
		}
		return selected, nil
	}
	bySlug := make(map[string]sourceProfile, len(available))
	for _, profile := range available {
		bySlug[profile.Slug] = profile
	}
	seen := make(map[string]struct{})
	selected := make([]sourceProfile, 0)
	for _, slug := range strings.Split(requested, ",") {
		slug = strings.TrimSpace(slug)
		if slug == "" {
			return nil, fmt.Errorf("profiles contains an empty slug")
		}
		profile, exists := bySlug[slug]
		if !exists {
			return nil, fmt.Errorf("unknown authority profile %q", slug)
		}
		if _, duplicate := seen[slug]; duplicate {
			return nil, fmt.Errorf("duplicate selected authority profile %q", slug)
		}
		seen[slug] = struct{}{}
		selected = append(selected, profile)
	}
	if len(selected) == 0 {
		return nil, fmt.Errorf("at least one authority profile is required")
	}
	sort.Slice(selected, func(i, j int) bool { return selected[i].Slug < selected[j].Slug })
	return selected, nil
}

func selectedSourceFiles(source sourceManifest, profiles []sourceProfile) []string {
	seen := make(map[string]struct{})
	files := make([]string, 0, len(source.BaseSources)+len(profiles))
	appendFile := func(relativePath string) {
		clean := filepath.ToSlash(filepath.Clean(filepath.FromSlash(relativePath)))
		if _, exists := seen[clean]; exists {
			return
		}
		seen[clean] = struct{}{}
		files = append(files, clean)
	}
	for _, relativePath := range source.BaseSources {
		appendFile(relativePath)
	}
	for _, relativePath := range source.InternalSources {
		appendFile(relativePath)
	}
	for _, profile := range profiles {
		for _, relativePath := range profile.ContractSources {
			appendFile(relativePath)
		}
	}
	sort.Strings(files)
	return files
}
