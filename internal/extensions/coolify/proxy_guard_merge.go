package coolify

import (
	"bytes"
	"errors"
	"fmt"

	"gopkg.in/yaml.v3"
)

// MergeComposeDocuments merges baseYAML with zero or more overlay YAML
// documents following Docker Compose merge semantics and returns the effective
// merged Compose YAML.
func MergeComposeDocuments(baseYAML []byte, overlays ...[]byte) ([]byte, error) {
	if len(bytes.TrimSpace(baseYAML)) == 0 {
		return nil, errors.New("coolify proxy guard: base compose document is empty")
	}
	effective, err := parseComposeMappingNode(baseYAML)
	if err != nil {
		return nil, fmt.Errorf("coolify proxy guard: failed to parse base compose YAML: %w", err)
	}
	for i, overlay := range overlays {
		if len(bytes.TrimSpace(overlay)) == 0 {
			continue
		}
		ovNode, err := parseComposeMappingNode(overlay)
		if err != nil {
			return nil, fmt.Errorf("coolify proxy guard: failed to parse overlay compose YAML #%d: %w", i+1, err)
		}
		var mergeErr error
		effective, mergeErr = mergeTopLevelCompose(effective, ovNode)
		if mergeErr != nil {
			return nil, mergeErr
		}
	}
	var out bytes.Buffer
	enc := yaml.NewEncoder(&out)
	enc.SetIndent(2)
	if err := enc.Encode(effective); err != nil {
		_ = enc.Close()
		return nil, fmt.Errorf("coolify proxy guard: failed to encode merged compose YAML: %w", err)
	}
	if err := enc.Close(); err != nil {
		return nil, err
	}
	return out.Bytes(), nil
}

func mergeTopLevelCompose(base, overlay *yaml.Node) (*yaml.Node, error) {
	merged := cloneYAMLNode(base)
	for i := 0; i+1 < len(overlay.Content); i += 2 {
		key := overlay.Content[i].Value
		ovVal := overlay.Content[i+1]
		baseVal, _ := mappingGet(merged, key)
		switch key {
		case "services":
			if baseVal != nil && baseVal.Kind == yaml.MappingNode && ovVal.Kind == yaml.MappingNode && !isResetOrOverrideNode(ovVal) {
				mergedServices, err := mergeServicesMap(baseVal, ovVal)
				if err != nil {
					return nil, err
				}
				mappingSet(merged, key, mergedServices)
			} else {
				mappingSet(merged, key, clearComposeResetTag(ovVal))
			}
		case "networks":
			if baseVal != nil && baseVal.Kind == yaml.MappingNode && ovVal.Kind == yaml.MappingNode && !isResetOrOverrideNode(ovVal) {
				mappingSet(merged, key, mergeGenericMapping(baseVal, ovVal))
			} else {
				mappingSet(merged, key, clearComposeResetTag(ovVal))
			}
		case "include":
			if baseVal != nil && !isResetOrOverrideNode(ovVal) {
				mappingSet(merged, key, mergeAdditiveSequence(baseVal, ovVal))
			} else {
				mappingSet(merged, key, clearComposeResetTag(ovVal))
			}
		default:
			mappingSet(merged, key, clearComposeResetTag(ovVal))
		}
	}
	return merged, nil
}

func mergeServicesMap(base, overlay *yaml.Node) (*yaml.Node, error) {
	merged := cloneYAMLNode(base)
	for i := 0; i+1 < len(overlay.Content); i += 2 {
		svcName := overlay.Content[i].Value
		ovSvc := overlay.Content[i+1]
		baseSvc, _ := mappingGet(merged, svcName)
		if baseSvc != nil && baseSvc.Kind == yaml.MappingNode && ovSvc.Kind == yaml.MappingNode && !isResetOrOverrideNode(ovSvc) {
			mergedSvc, err := mergeSingleService(svcName, baseSvc, ovSvc)
			if err != nil {
				return nil, err
			}
			mappingSet(merged, svcName, mergedSvc)
		} else {
			mappingSet(merged, svcName, clearComposeResetTag(ovSvc))
		}
	}
	return merged, nil
}

func mergeSingleService(svcName string, base, overlay *yaml.Node) (*yaml.Node, error) {
	merged := cloneYAMLNode(base)
	for i := 0; i+1 < len(overlay.Content); i += 2 {
		field := overlay.Content[i].Value
		ovVal := overlay.Content[i+1]
		baseVal, _ := mappingGet(merged, field)

		if isResetOrOverrideNode(ovVal) {
			mappingSet(merged, field, clearComposeResetTag(ovVal))
			continue
		}

		switch field {
		case "ports", "volumes", "env_file", "configs", "secrets", "cap_drop", "security_opt", "expose":
			if baseVal != nil {
				mappingSet(merged, field, mergeAdditiveSequence(baseVal, ovVal))
			} else {
				mappingSet(merged, field, cloneYAMLNode(ovVal))
			}
		case "environment", "labels":
			if baseVal != nil {
				mergedKV, err := mergeKeyValueNodes(svcName, field, baseVal, ovVal)
				if err != nil {
					return nil, err
				}
				mappingSet(merged, field, mergedKV)
			} else {
				mappingSet(merged, field, cloneYAMLNode(ovVal))
			}
		case "networks":
			if baseVal != nil {
				if baseVal.Kind == yaml.MappingNode && ovVal.Kind == yaml.MappingNode {
					mappingSet(merged, field, mergeGenericMapping(baseVal, ovVal))
				} else {
					mappingSet(merged, field, mergeAdditiveSequence(baseVal, ovVal))
				}
			} else {
				mappingSet(merged, field, cloneYAMLNode(ovVal))
			}
		default:
			mappingSet(merged, field, cloneYAMLNode(ovVal))
		}
	}
	return merged, nil
}
