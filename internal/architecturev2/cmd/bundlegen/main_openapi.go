package main

import (
	"bytes"
	"fmt"
	"os"

	"gopkg.in/yaml.v3"
)

func projectOpenAPI(repoRoot, relativePath string, profiles []sourceProfile) error {
	path, err := guardedRepositoryPath(repoRoot, relativePath)
	if err != nil {
		return err
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return fmt.Errorf("read OpenAPI projection source: %w", err)
	}
	var document yaml.Node
	if err := yaml.Unmarshal(data, &document); err != nil {
		return fmt.Errorf("decode OpenAPI projection source: %w", err)
	}
	kitProfile, err := yamlMappingPath(&document, "components", "schemas", "ArchitectureV2KitProfile")
	if err != nil {
		return err
	}
	enumNode, err := yamlMappingValue(kitProfile, "enum")
	if err != nil {
		return err
	}
	enumNode.Kind = yaml.SequenceNode
	enumNode.Tag = "!!seq"
	enumNode.Content = nil
	for _, profile := range profiles {
		enumNode.Content = append(enumNode.Content, &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: profile.Slug})
	}
	if !selectedProfileExists(profiles, "modern-homelab") {
		if err := projectOpenAPIWithoutModern(&document); err != nil {
			return err
		}
	}
	var output bytes.Buffer
	encoder := yaml.NewEncoder(&output)
	encoder.SetIndent(2)
	if err := encoder.Encode(&document); err != nil {
		return fmt.Errorf("encode projected OpenAPI: %w", err)
	}
	if err := encoder.Close(); err != nil {
		return err
	}
	projected, err := restoreGeneratedOpenAPIRegions(data, output.Bytes())
	if err != nil {
		return err
	}
	return writeProjectedSource(repoRoot, relativePath, projected)
}

func restoreGeneratedOpenAPIRegions(source, projected []byte) ([]byte, error) {
	for _, markers := range stackActionOpenAPIRegions {
		sourceStart, sourceEnd, err := markedLineRegion(source, markers)
		if err != nil {
			return nil, fmt.Errorf("OpenAPI projection source: %w", err)
		}
		projectedStart, projectedEnd, err := markedLineRegion(projected, markers)
		if err != nil {
			return nil, fmt.Errorf("projected OpenAPI: %w", err)
		}
		region := source[sourceStart:sourceEnd]
		if !bytes.Equal(significantYAMLLines(region), significantYAMLLines(projected[projectedStart:projectedEnd])) {
			return nil, fmt.Errorf("OpenAPI projection changed the generated region %q", markers[0])
		}
		restored := make([]byte, 0, len(projected)-(projectedEnd-projectedStart)+len(region))
		restored = append(restored, projected[:projectedStart]...)
		restored = append(restored, region...)
		projected = append(restored, projected[projectedEnd:]...)
	}
	return projected, nil
}

// markedLineRegion returns the byte range from the start of the BEGIN marker
// line through the end of the END marker line; each marker occurs exactly once.
func markedLineRegion(data []byte, markers [2]string) (int, int, error) {
	begin, end := []byte(markers[0]), []byte(markers[1])
	if bytes.Count(data, begin) != 1 || bytes.Count(data, end) != 1 {
		return 0, 0, fmt.Errorf("marker pair %q is not unique", markers[0])
	}
	beginAt, endAt := bytes.Index(data, begin), bytes.Index(data, end)
	if endAt < beginAt {
		return 0, 0, fmt.Errorf("marker pair %q is out of order", markers[0])
	}
	start := bytes.LastIndexByte(data[:beginAt], '\n') + 1
	stop := endAt + len(end)
	if newline := bytes.IndexByte(data[stop:], '\n'); newline >= 0 {
		stop += newline + 1
	} else {
		stop = len(data)
	}
	return start, stop, nil
}

func significantYAMLLines(region []byte) []byte {
	var lines [][]byte
	for _, line := range bytes.Split(region, []byte("\n")) {
		if trimmed := bytes.TrimSpace(line); len(trimmed) != 0 {
			lines = append(lines, trimmed)
		}
	}
	return bytes.Join(lines, []byte("\n"))
}

func selectedProfileExists(profiles []sourceProfile, slug string) bool {
	for _, profile := range profiles {
		if profile.Slug == slug {
			return true
		}
	}
	return false
}

func projectOpenAPIWithoutModern(document *yaml.Node) error {
	schemas, err := yamlMappingPath(document, "components", "schemas")
	if err != nil {
		return err
	}
	for _, schema := range modernPrivateOpenAPISchemas {
		if err := removeYAMLMappingValue(schemas, schema, true); err != nil {
			return fmt.Errorf("remove private OpenAPI schema %s: %w", schema, err)
		}
	}
	for _, target := range []struct {
		schema     string
		properties []string
	}{
		{schema: "ArchitectureV2Inventory", properties: []string{"externalFederationLinkBindings"}},
		{schema: "ArchitectureV2ResolvedPlan", properties: []string{"federationLinkRequirements", "externalFederationLinkBindings"}},
		{schema: "ArchitectureV2ModulePlanInputs", properties: []string{"bridge"}},
	} {
		for _, property := range target.properties {
			if err := removeOpenAPISchemaProperty(schemas, target.schema, property); err != nil {
				return err
			}
		}
	}
	inputRef, err := yamlMappingValue(schemas, "ArchitectureV2ModulePlanInputRef")
	if err != nil {
		return err
	}
	enumNode, err := yamlMappingValue(inputRef, "enum")
	if err != nil {
		return err
	}
	if err := removeYAMLSequenceValue(enumNode, "bridge", true); err != nil {
		return fmt.Errorf("remove private ModulePlan input ref: %w", err)
	}
	return nil
}

func removeOpenAPISchemaProperty(schemas *yaml.Node, schemaName, property string) error {
	schema, err := yamlMappingValue(schemas, schemaName)
	if err != nil {
		return err
	}
	properties, err := yamlMappingValue(schema, "properties")
	if err != nil {
		return err
	}
	if err := removeYAMLMappingValue(properties, property, true); err != nil {
		return fmt.Errorf("remove %s.properties.%s: %w", schemaName, property, err)
	}
	required, requiredErr := yamlMappingValue(schema, "required")
	if requiredErr == nil {
		if err := removeYAMLSequenceValue(required, property, false); err != nil {
			return fmt.Errorf("remove %s.required %s: %w", schemaName, property, err)
		}
	}
	return nil
}

func removeYAMLMappingValue(mapping *yaml.Node, key string, required bool) error {
	if mapping.Kind != yaml.MappingNode {
		return fmt.Errorf("node containing %q is not a mapping", key)
	}
	for index := 0; index+1 < len(mapping.Content); index += 2 {
		if mapping.Content[index].Value != key {
			continue
		}
		mapping.Content = append(mapping.Content[:index], mapping.Content[index+2:]...)
		return nil
	}
	if required {
		return fmt.Errorf("field %q is missing", key)
	}
	return nil
}

func removeYAMLSequenceValue(sequence *yaml.Node, value string, required bool) error {
	if sequence.Kind != yaml.SequenceNode {
		return fmt.Errorf("node containing %q is not a sequence", value)
	}
	for index, item := range sequence.Content {
		if item.Value != value {
			continue
		}
		sequence.Content = append(sequence.Content[:index], sequence.Content[index+1:]...)
		return nil
	}
	if required {
		return fmt.Errorf("value %q is missing", value)
	}
	return nil
}

func yamlMappingPath(root *yaml.Node, keys ...string) (*yaml.Node, error) {
	current := root
	if current.Kind == yaml.DocumentNode && len(current.Content) == 1 {
		current = current.Content[0]
	}
	var err error
	for _, key := range keys {
		current, err = yamlMappingValue(current, key)
		if err != nil {
			return nil, err
		}
	}
	return current, nil
}

func yamlMappingValue(mapping *yaml.Node, key string) (*yaml.Node, error) {
	if mapping.Kind != yaml.MappingNode {
		return nil, fmt.Errorf("OpenAPI node before %q is not a mapping", key)
	}
	for index := 0; index+1 < len(mapping.Content); index += 2 {
		if mapping.Content[index].Value == key {
			return mapping.Content[index+1], nil
		}
	}
	return nil, fmt.Errorf("OpenAPI projection field %q is missing", key)
}
