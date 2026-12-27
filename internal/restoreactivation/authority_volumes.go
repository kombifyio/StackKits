package restoreactivation

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"sort"
	"strings"

	"github.com/kombifyio/stackkits/internal/localbackuppolicy"
)

type logicalVolume struct {
	componentRef string
	logicalName  string
}

func deriveVolumes(components []any, coreHoldsNoData bool) ([]logicalVolume, string, string, string, error) {
	seenComponents := make(map[string]struct{}, len(components))
	seenVolumes := make(map[string]struct{})
	var managed []logicalVolume
	var kopiaImage, stagingLogical, stagingRoot string
	for _, raw := range components {
		component, ok := raw.(map[string]any)
		if !ok {
			return nil, "", "", "", errors.New("restoreactivation: core component is not an object")
		}
		componentID := text(component, "id")
		if !portableNamePattern.MatchString(componentID) {
			return nil, "", "", "", errors.New("restoreactivation: core component has invalid identity")
		}
		if _, exists := seenComponents[componentID]; exists {
			return nil, "", "", "", fmt.Errorf("restoreactivation: duplicate core component %q", componentID)
		}
		seenComponents[componentID] = struct{}{}
		if componentID == "kopia-agent" {
			if kopiaImage != "" {
				return nil, "", "", "", errors.New("restoreactivation: Kopia helper component is ambiguous")
			}
			image, imageErr := object(component, "image")
			if imageErr != nil || text(image, "ref") == "" || !digestPattern.MatchString(text(image, "digest")) {
				return nil, "", "", "", errors.New("restoreactivation: Kopia helper image is not digest pinned")
			}
			kopiaImage = text(image, "ref") + "@" + text(image, "digest")
		}
		volumes, _ := array(component, "volumes")
		for _, rawVolume := range volumes {
			volume, ok := rawVolume.(map[string]any)
			if !ok {
				return nil, "", "", "", errors.New("restoreactivation: core component volume is not an object")
			}
			logicalName := text(volume, "id")
			if !portableNamePattern.MatchString(logicalName) {
				return nil, "", "", "", errors.New("restoreactivation: core volume has invalid identity")
			}
			if _, exists := seenVolumes[logicalName]; exists {
				return nil, "", "", "", fmt.Errorf("restoreactivation: duplicate core volume %q", logicalName)
			}
			seenVolumes[logicalName] = struct{}{}
			backup, _ := volume["backup"].(bool)
			class := text(volume, "class")
			target := text(volume, "target")
			if backup {
				if class != "persistent" || componentID == "kopia-agent" {
					return nil, "", "", "", fmt.Errorf("restoreactivation: backup volume %q is not a persistent workload volume", logicalName)
				}
				managed = append(managed, logicalVolume{componentRef: componentID, logicalName: logicalName})
			}
			if componentID == "kopia-agent" && target == "/restore-staging" {
				if backup || class != "persistent" || stagingLogical != "" {
					return nil, "", "", "", errors.New("restoreactivation: restore staging selection is not exact and isolated")
				}
				stagingLogical, stagingRoot = logicalName, target
			}
		}
	}
	if (len(managed) == 0) != coreHoldsNoData || kopiaImage == "" || stagingLogical == "" {
		return nil, "", "", "", errors.New("restoreactivation: the kit core lacks managed volumes, pinned Kopia helper, or isolated staging")
	}
	sort.Slice(managed, func(i, j int) bool { return managed[i].logicalName < managed[j].logicalName })
	return managed, kopiaImage, stagingLogical, stagingRoot, nil
}

func bindManagedVolumes(
	logical []logicalVolume,
	managedNames []string,
	applicationVolumes []Volume,
	operationID string,
	expectedProject string,
) (string, []Volume, []string, error) {
	if len(logical)+len(applicationVolumes) != len(managedNames) {
		return "", nil, nil, errors.New("restoreactivation: source-policy managedVolumeNames does not match the selected persistent backup volumes")
	}
	nameSet := make(map[string]struct{}, len(managedNames))
	applicationNames := make(map[string]struct{}, len(applicationVolumes))
	var project string
	if len(logical) == 0 {
		project = expectedProject
	}
	for _, entry := range managedNames {
		if !portableNamePattern.MatchString(entry) {
			return "", nil, nil, errors.New("restoreactivation: managed Docker volume name is invalid")
		}
		if _, exists := nameSet[entry]; exists {
			return "", nil, nil, fmt.Errorf("restoreactivation: duplicate managed Docker volume %q", entry)
		}
		nameSet[entry] = struct{}{}
	}
	for _, volume := range applicationVolumes {
		if !portableNamePattern.MatchString(volume.LiveName) || (volume.MarketplaceService == "" && (volume.ComposeProject == "" || volume.LogicalName == "" || volume.LiveName != volume.ComposeProject+"_"+volume.LogicalName)) || (volume.MarketplaceService != "" && (volume.MarketplaceComponent == "" || volume.ComposeProject != "" || volume.LogicalName != "" || volume.ComponentRef != "")) {
			return "", nil, nil, errors.New("restoreactivation: selected Application volume identity is invalid")
		}
		if _, duplicate := applicationNames[volume.LiveName]; duplicate {
			return "", nil, nil, fmt.Errorf("restoreactivation: duplicate selected Application volume %q", volume.LiveName)
		}
		applicationNames[volume.LiveName] = struct{}{}
	}
	for _, candidate := range logical {
		suffix := "_" + candidate.logicalName
		matches := make([]string, 0, 1)
		for managed := range nameSet {
			if _, application := applicationNames[managed]; application {
				continue
			}
			if strings.HasSuffix(managed, suffix) {
				matches = append(matches, managed)
			}
		}
		if len(matches) != 1 {
			return "", nil, nil, fmt.Errorf("restoreactivation: logical volume %q has no unique qualified source-policy volume", candidate.logicalName)
		}
		candidateProject := strings.TrimSuffix(matches[0], suffix)
		if candidateProject == "" || (project != "" && candidateProject != project) {
			return "", nil, nil, errors.New("restoreactivation: managed volumes do not share one exact Compose project")
		}
		project = candidateProject
		delete(nameSet, matches[0])
	}
	for applicationName := range applicationNames {
		if _, exists := nameSet[applicationName]; !exists {
			return "", nil, nil, fmt.Errorf("restoreactivation: source-policy omits selected Application volume %q", applicationName)
		}
		delete(nameSet, applicationName)
	}
	if len(nameSet) != 0 || project != expectedProject {
		return "", nil, nil, errors.New("restoreactivation: source-policy contains a substituted managed volume")
	}
	operationHash := sha256.Sum256([]byte(operationID))
	rollbackSuffix := "-rollback-" + hex.EncodeToString(operationHash[:8])
	volumes := make([]Volume, len(logical))
	liveNames := make([]string, len(logical))
	rollbackSeen := make(map[string]struct{}, len(logical))
	for index, candidate := range logical {
		liveName := project + "_" + candidate.logicalName
		rollbackName := liveName + rollbackSuffix
		if _, collision := rollbackSeen[rollbackName]; collision {
			return "", nil, nil, errors.New("restoreactivation: deterministic rollback volume collision")
		}
		rollbackSeen[rollbackName] = struct{}{}
		liveNames[index] = liveName
		volumes[index] = Volume{
			ComponentRef:   candidate.componentRef,
			LogicalName:    candidate.logicalName,
			ComposeProject: project,
			LiveName:       liveName,
			StagingPath:    "",
			RollbackName:   rollbackName,
		}
	}
	sort.Slice(volumes, func(i, j int) bool { return volumes[i].LiveName < volumes[j].LiveName })
	sort.Strings(liveNames)
	return project, volumes, liveNames, nil
}

// optionalComponentVolumes maps each component that the module gates by an
// owner setting to the Compose volumes it uses, sockets included.
func optionalComponentVolumes(plan map[string]any, moduleRef string) (map[string][]string, error) {
	modules, err := array(plan, "modules")
	if err != nil {
		return nil, errors.New("plan modules are absent")
	}
	result := map[string][]string{}
	for _, raw := range modules {
		module, ok := raw.(map[string]any)
		if !ok || text(module, "id") != moduleRef {
			continue
		}
		runtime, err := object(module, "runtime")
		if err != nil {
			return nil, err
		}
		components, err := array(runtime, "components")
		if err != nil {
			return nil, err
		}
		for _, raw := range components {
			component, ok := raw.(map[string]any)
			if !ok {
				return nil, errors.New("module component is not an object")
			}
			if text(component, "enabledBySetting") == "" {
				continue
			}
			componentRef := text(component, "id")
			result[componentRef] = nil
			if component["volumes"] == nil {
				continue
			}
			volumes, err := array(component, "volumes")
			if err != nil {
				return nil, err
			}
			for _, raw := range volumes {
				volume, ok := raw.(map[string]any)
				if !ok {
					return nil, errors.New("module component volume is not an object")
				}
				if text(volume, "hostPath") != "" {
					continue
				}
				owner, volumeRef := componentRef, text(volume, "id")
				if shared, ok := volume["sharedFrom"].(map[string]any); ok {
					owner, volumeRef = text(shared, "componentRef"), text(shared, "volumeRef")
				}
				result[componentRef] = append(result[componentRef], localbackuppolicy.StandaloneComposeLogicalVolumeName(owner, volumeRef))
			}
		}
	}
	return result, nil
}

// holdsBackupEnabledStorage reports whether a selected alternative declares
// any backup-enabled storage, either as a storage allocation or as a
// component volume of its module. Malformed or unresolvable authority counts
// as holding data so the caller fails closed.
func holdsBackupEnabledStorage(plan, alternative map[string]any) bool {
	if rawInfrastructure, exists := alternative["infrastructure"]; exists {
		infrastructure, ok := rawInfrastructure.(map[string]any)
		if !ok {
			return true
		}
		storage, err := object(infrastructure, "storageAllocation")
		if err != nil {
			return true
		}
		allocations, err := array(storage, "allocations")
		if err != nil {
			return true
		}
		for _, raw := range allocations {
			allocation, ok := raw.(map[string]any)
			if !ok {
				return true
			}
			if backup, _ := allocation["backup"].(bool); backup {
				return true
			}
		}
	}
	moduleRef := text(alternative, "moduleRef")
	modules, err := array(plan, "modules")
	if moduleRef == "" || err != nil {
		return true
	}
	matched := 0
	for _, raw := range modules {
		module, ok := raw.(map[string]any)
		if !ok || text(module, "id") != moduleRef {
			continue
		}
		matched++
		runtime, err := object(module, "runtime")
		if err != nil {
			return true
		}
		components, _ := array(runtime, "components")
		for _, rawComponent := range components {
			component, ok := rawComponent.(map[string]any)
			if !ok {
				return true
			}
			volumes, _ := array(component, "volumes")
			for _, rawVolume := range volumes {
				volume, ok := rawVolume.(map[string]any)
				if !ok {
					return true
				}
				if backup, _ := volume["backup"].(bool); backup {
					return true
				}
			}
		}
	}
	return matched != 1
}
