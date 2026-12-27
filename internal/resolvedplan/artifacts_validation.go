package resolvedplan

import (
	"fmt"
	"path"
	"sort"
	"strings"
)

func parseModuleArtifactContract(raw map[string]any, contractPath string) (moduleArtifactContract, []string, error) {
	record, targets, err := parseGenerationArtifactMetadata(raw, contractPath, "outputRef")
	if err != nil {
		return moduleArtifactContract{}, nil, err
	}
	unitRef, err := stringField(raw, contractPath, "unitRef")
	if err != nil {
		return moduleArtifactContract{}, nil, err
	}
	outputRef, err := stringField(raw, contractPath, "outputRef")
	if err != nil {
		return moduleArtifactContract{}, nil, err
	}
	if isStackKitControlNamespacePath(outputRef) {
		return moduleArtifactContract{}, nil, fail(ErrContractConflict, contractPath+".outputRef", "module artifact path %q is inside the generator-owned .stackkit namespace", outputRef)
	}
	return moduleArtifactContract{generationArtifactRecord: record, unitRef: unitRef, outputRef: outputRef}, targets, nil
}

func parseGenerationArtifactMetadata(raw map[string]any, artifactPath, pathField string) (generationArtifactRecord, []string, error) {
	var record generationArtifactRecord
	fields := []struct {
		name   string
		target *string
	}{{"id", &record.id}, {"kind", &record.kind}, {pathField, &record.path}, {"format", &record.format}, {"mode", &record.mode}}
	for _, field := range fields {
		value, err := stringField(raw, artifactPath, field.name)
		if err != nil {
			return generationArtifactRecord{}, nil, err
		}
		*field.target = value
	}
	required, err := boolFieldDefault(raw, artifactPath, "required", false)
	if err != nil || !required {
		if err != nil {
			return generationArtifactRecord{}, nil, err
		}
		return generationArtifactRecord{}, nil, fail(ErrContractConflict, artifactPath+".required", "module and plan generation artifacts must be required")
	}
	targets, err := stringListField(raw, artifactPath, "compatibleTargets", true)
	if err != nil {
		return generationArtifactRecord{}, nil, err
	}
	if _, err := uniqueStringSet(targets, artifactPath+".compatibleTargets"); err != nil {
		return generationArtifactRecord{}, nil, err
	}
	record.required = true
	record.compatibleTargets = append([]string(nil), targets...)
	if err := validateGenerationArtifactMetadata(record, targets, artifactPath); err != nil {
		return generationArtifactRecord{}, nil, err
	}
	return record, targets, nil
}

func validateGenerationArtifactMetadata(record generationArtifactRecord, targets []string, artifactPath string) error {
	if !generationArtifactIDPattern.MatchString(record.id) {
		return fail(ErrContractConflict, artifactPath+".id", "invalid generation artifact ID %q", record.id)
	}
	if !contains([]string{"opentofu", "compose", "terramate", "metadata", "script", "native-config"}, record.kind) {
		return fail(ErrContractConflict, artifactPath+".kind", "unsupported generation artifact kind %q", record.kind)
	}
	if !contains([]string{"json", "yaml", "hcl", "shell", "text"}, record.format) {
		return fail(ErrContractConflict, artifactPath+".format", "unsupported generation artifact format %q", record.format)
	}
	if !validArtifactMode(record.mode) {
		return fail(ErrContractConflict, artifactPath+".mode", "artifact mode %q must be a four-digit octal mode", record.mode)
	}
	if !validRelativeGenerationArtifactPath(record.path) {
		return fail(ErrContractConflict, artifactPath, "artifact path escapes or is not a portable relative path")
	}
	if isReservedGenerationControlPath(record.path) {
		return fail(ErrContractConflict, artifactPath, "artifact path %q is reserved for generator transaction control", record.path)
	}
	for _, target := range targets {
		if target != "compose" && target != "opentofu" && target != "terramate" {
			return fail(ErrContractConflict, artifactPath+".compatibleTargets", "unsupported generation target %q", target)
		}
		if (record.kind == "compose" || record.kind == "opentofu" || record.kind == "terramate") && target != record.kind {
			return fail(ErrContractConflict, artifactPath+".compatibleTargets", "artifact kind %q is incompatible with generation target %q", record.kind, target)
		}
	}
	return nil
}

func validArtifactMode(mode string) bool {
	if len(mode) != 4 || mode[0] != '0' {
		return false
	}
	for _, digit := range mode[1:] {
		if digit < '0' || digit > '7' {
			return false
		}
	}
	return true
}

func validRelativeGenerationArtifactPath(value string) bool {
	clean := path.Clean(value)
	if value == "" || clean == "." || clean != value || path.IsAbs(clean) || strings.HasPrefix(clean, "../") || !generationArtifactPathPattern.MatchString(value) {
		return false
	}
	for _, segment := range strings.Split(value, "/") {
		if strings.HasSuffix(segment, ".") {
			return false
		}
		base := segment
		if extension := strings.IndexByte(segment, '.'); extension >= 0 {
			base = segment[:extension]
		}
		if windowsReservedArtifactBase.MatchString(base) {
			return false
		}
	}
	return true
}

func validGenerationOutputRoot(value string) bool {
	return value == "." || (validRelativeGenerationArtifactPath(value) && !isStackKitControlNamespacePath(value))
}

func isReservedGenerationControlPath(value string) bool {
	switch strings.ToLower(value) {
	case ".stackkit/generation-manifest.json", ".stackkit/generation-receipt.json":
		return true
	default:
		return false
	}
}

func isStackKitControlNamespacePath(value string) bool {
	lower := strings.ToLower(value)
	return lower == ".stackkit" || strings.HasPrefix(lower, ".stackkit/")
}

func validateReservedGenerationControlPaths(records []generationArtifactRecord, outputRoot string) error {
	reserved := map[string]struct{}{
		strings.ToLower(path.Join(outputRoot, ".stackkit/generation-manifest.json")): {},
		strings.ToLower(path.Join(outputRoot, ".stackkit/generation-receipt.json")):  {},
	}
	for index, record := range records {
		if _, conflict := reserved[strings.ToLower(record.path)]; conflict {
			return fail(ErrContractConflict, fmt.Sprintf("generation.artifacts[%d].path", index), "generation artifact path %q is reserved for generator transaction control", record.path)
		}
	}
	return nil
}

func validateGenerationArtifactUniqueness(records []generationArtifactRecord) error {
	ids := make(map[string]struct{}, len(records))
	pathsByTarget := make(map[string]map[string]string)
	for index, record := range records {
		artifactPath := fmt.Sprintf("generation.artifacts[%d]", index)
		if _, duplicate := ids[record.id]; duplicate {
			return fail(ErrContractConflict, artifactPath+".id", "generation artifact ID %q is owned more than once", record.id)
		}
		ids[record.id] = struct{}{}
		for _, target := range record.compatibleTargets {
			paths := pathsByTarget[target]
			if paths == nil {
				paths = make(map[string]string)
				pathsByTarget[target] = paths
			}
			pathKey := strings.ToLower(path.Clean(record.path))
			if owner, duplicate := paths[pathKey]; duplicate {
				return fail(ErrContractConflict, artifactPath+".path", "generation artifact path %q conflicts with artifact %q for target %q", record.path, owner, target)
			}
			paths[pathKey] = record.id
		}
	}
	for target, paths := range pathsByTarget {
		pathKeys := make([]string, 0, len(paths))
		for pathKey := range paths {
			pathKeys = append(pathKeys, pathKey)
		}
		sort.Strings(pathKeys)
		for _, descendantPath := range pathKeys {
			segments := strings.Split(descendantPath, "/")
			for boundary := 1; boundary < len(segments); boundary++ {
				ancestorPath := strings.Join(segments[:boundary], "/")
				if owner, conflict := paths[ancestorPath]; conflict {
					return fail(ErrContractConflict, "generation.artifacts", "generation artifact path %q descends from file artifact %q at %q for target %q", descendantPath, owner, ancestorPath, target)
				}
			}
		}
	}
	return nil
}
