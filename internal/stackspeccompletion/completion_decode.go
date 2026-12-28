package stackspeccompletion

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"strings"

	"github.com/kombifyio/stackkits/internal/resolvedplan"
	"github.com/kombifyio/stackkits/internal/stackspecmigration"
	"github.com/kombifyio/stackkits/pkg/models"
	"gopkg.in/yaml.v3"
)

func generationReady(plan resolvedplan.ResolvedPlan) bool {
	readiness := objectValue(plan["executionReadiness"])
	generation := objectValue(readiness["generation"])
	return stringValue(generation["status"]) == "ready"
}

func decodeCanonicalCandidate(data []byte) (map[string]any, []byte, error) {
	var root yaml.Node
	decoder := yaml.NewDecoder(bytes.NewReader(data))
	if err := decoder.Decode(&root); err != nil {
		return nil, nil, err
	}
	if len(root.Content) != 1 {
		return nil, nil, fmt.Errorf("completion must contain one root value")
	}
	if err := rejectAliasesDuplicatesAndNonStringKeys(root.Content[0], "completion"); err != nil {
		return nil, nil, err
	}
	var trailing yaml.Node
	if err := decoder.Decode(&trailing); err != io.EOF {
		if err == nil {
			return nil, nil, fmt.Errorf("completion contains multiple YAML documents")
		}
		return nil, nil, err
	}
	var generic any
	if err := root.Content[0].Decode(&generic); err != nil {
		return nil, nil, err
	}
	encoded, err := json.Marshal(generic)
	if err != nil {
		return nil, nil, err
	}
	candidate, err := resolvedplan.DecodeDocument[map[string]any](encoded)
	if err != nil {
		return nil, nil, err
	}
	canonical, err := json.Marshal(candidate)
	if err != nil {
		return nil, nil, err
	}
	canonical = append(canonical, '\n')
	return candidate, canonical, nil
}

func rejectAliasesDuplicatesAndNonStringKeys(node *yaml.Node, path string) error {
	if node == nil {
		return fmt.Errorf("%s is empty", path)
	}
	switch node.Kind {
	case yaml.MappingNode:
		seen := make(map[string]struct{}, len(node.Content)/2)
		for index := 0; index < len(node.Content); index += 2 {
			key, value := node.Content[index], node.Content[index+1]
			if key.Kind != yaml.ScalarNode || key.Tag != "!!str" {
				return fmt.Errorf("%s contains a non-string mapping key", path)
			}
			if _, exists := seen[key.Value]; exists {
				return fmt.Errorf("%s contains duplicate field %q", path, key.Value)
			}
			seen[key.Value] = struct{}{}
			if err := rejectAliasesDuplicatesAndNonStringKeys(value, path+"."+key.Value); err != nil {
				return err
			}
		}
	case yaml.SequenceNode:
		for index, child := range node.Content {
			if err := rejectAliasesDuplicatesAndNonStringKeys(child, fmt.Sprintf("%s[%d]", path, index)); err != nil {
				return err
			}
		}
	case yaml.AliasNode:
		return fmt.Errorf("%s uses a YAML alias", path)
	case yaml.ScalarNode:
		return nil
	default:
		return fmt.Errorf("%s has unsupported YAML node kind %d", path, node.Kind)
	}
	return nil
}

func readBlocker(err error) stackspecmigration.Blocker {
	code := "completion.candidate-read-failed"
	message := err.Error()
	if typed, ok := err.(*stackspecmigration.ReadError); ok {
		code = "completion." + typed.Code
		message = typed.Message
	}
	return stackspecmigration.Blocker{
		Code:           code,
		Field:          "completion",
		Message:        message,
		RequiredInputs: []string{"complete StackSpec v2"},
	}
}

func block(result Result, blocker stackspecmigration.Blocker, cause error) (Result, error) {
	result.Report.Status = stackspecmigration.MigrationStatusBlocked
	result.Report.RequiresExplicitAcceptance = true
	if result.Report.SourceVersion == "" {
		result.Report.SourceVersion = stackspecmigration.APIVersionV1
		result.Report.TargetVersion = stackspecmigration.APIVersionV2Alpha1
		result.Report.Decisions = []stackspecmigration.Decision{}
		result.Report.Warnings = []stackspecmigration.Warning{}
		result.Report.ManualActions = []stackspecmigration.ManualAction{}
		result.Report.Blockers = []stackspecmigration.Blocker{}
	}
	result.Report.Blockers = append(result.Report.Blockers, blocker)
	return result, &Error{Blocker: blocker, Cause: cause}
}

func bindingBlocker(code, field, message string, required []string) *stackspecmigration.Blocker {
	return &stackspecmigration.Blocker{Code: code, Field: field, Message: message, RequiredInputs: required}
}

func missingFields(values map[string]any, required []string) []string {
	missing := make([]string, 0)
	for _, field := range required {
		if _, exists := values[field]; !exists {
			missing = append(missing, field)
		}
	}
	return missing
}

func objectValue(value any) map[string]any {
	object, _ := value.(map[string]any)
	return object
}

func objectList(value any) []map[string]any {
	raw, _ := value.([]any)
	result := make([]map[string]any, 0, len(raw))
	for _, item := range raw {
		if object, ok := item.(map[string]any); ok {
			result = append(result, object)
		}
	}
	return result
}

func nestedString(value map[string]any, objectKey, field string) string {
	return stringValue(objectValue(value[objectKey])[field])
}

func stringValue(value any) string {
	text, _ := value.(string)
	return text
}

func containsSiteKind(candidate map[string]any, kind stackspecmigration.SiteKind) bool {
	for _, site := range objectList(candidate["sites"]) {
		if stringValue(site["kind"]) == string(kind) {
			return true
		}
	}
	return false
}

func siteKindsByID(candidate map[string]any) map[string]stackspecmigration.SiteKind {
	result := make(map[string]stackspecmigration.SiteKind)
	for _, site := range objectList(candidate["sites"]) {
		result[stringValue(site["id"])] = stackspecmigration.SiteKind(stringValue(site["kind"]))
	}
	return result
}

func legacyContextBinding(raw string) (stackspecmigration.SiteKind, string, bool) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case string(models.ContextLocal):
		return stackspecmigration.SiteKindHome, "", true
	case string(models.ContextCloud):
		return stackspecmigration.SiteKindCloud, "", true
	case string(models.ContextPi):
		return stackspecmigration.SiteKindHome, "pi", true
	default:
		return "", "", false
	}
}

func siteKindForTarget(target stackspecmigration.KitProfile) stackspecmigration.SiteKind {
	if target == stackspecmigration.KitProfileCloud {
		return stackspecmigration.SiteKindCloud
	}
	if target == stackspecmigration.KitProfileBasement {
		return stackspecmigration.SiteKindHome
	}
	return ""
}

func isCanonicalTarget(target stackspecmigration.KitProfile) bool {
	for _, candidate := range canonicalTargets() {
		if target == candidate {
			return true
		}
	}
	return false
}

func canonicalTargets() []stackspecmigration.KitProfile {
	return []stackspecmigration.KitProfile{
		stackspecmigration.KitProfileBasement,
		stackspecmigration.KitProfileCloud,
		stackspecmigration.KitProfileModern,
	}
}

func sha256Digest(data []byte) string {
	digest := sha256.Sum256(data)
	return "sha256:" + hex.EncodeToString(digest[:])
}
