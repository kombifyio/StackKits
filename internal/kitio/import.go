package kitio

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"

	"gopkg.in/yaml.v3"
)

// Import parses stackkit.yaml bytes into a KitDefinition.
func Import(yamlBytes []byte) (KitDefinition, error) {
	var def KitDefinition
	if err := yaml.Unmarshal(yamlBytes, &def); err != nil {
		return KitDefinition{}, fmt.Errorf("yaml.Unmarshal kitdef: %w", err)
	}
	return def, nil
}

// CanonicalHash returns sha256(canonical-json(def)) — same algorithm as the
// kit-import endpoint server-side. Used for drift detection + golden tests.
func CanonicalHash(def KitDefinition) (string, error) {
	canonical, err := canonicalJSON(def)
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(canonical)
	return hex.EncodeToString(sum[:]), nil
}

// canonicalJSON marshals def in deterministic form: map keys sorted,
// no whitespace. Matches the TS endpoint's `canonicalize`.
func canonicalJSON(v interface{}) ([]byte, error) {
	// Round-trip structs into map[string]interface{} so encoding/json emits
	// every object's keys in deterministic lexicographical order.
	raw, err := json.Marshal(v)
	if err != nil {
		return nil, err
	}
	var generic interface{}
	if err := json.Unmarshal(raw, &generic); err != nil {
		return nil, err
	}
	return json.Marshal(generic)
}
