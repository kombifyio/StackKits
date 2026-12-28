// Package stackblueprint exports and parses the versioned portable choices
// document. It has no dependency on inventory, applied state, or backup.
package stackblueprint

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
	"unicode/utf8"

	"cuelang.org/go/cue"
	"cuelang.org/go/cue/cuecontext"
	cuejson "cuelang.org/go/encoding/json"
	"cuelang.org/go/encoding/jsonschema"
	stackkits "github.com/kombifyio/stackkits"
)

const (
	APIVersion = "stackkit.blueprint/v1"
	MaxBytes   = 256 << 10
	MaxNodes   = 32_768
	MaxDepth   = 24
)

func cueContract(file, definition string) (*cue.Context, cue.Value, error) {
	source, err := stackkits.ReadAuthorityCUESource(file, false)
	if err != nil {
		return nil, cue.Value{}, err
	}
	ctx := cuecontext.New()
	value := ctx.CompileBytes(source, cue.Filename(file)).LookupPath(cue.ParsePath(definition))
	return ctx, value, value.Err()
}

// JSONSchema projects the same CUE definition used for parsing.
func JSONSchema() ([]byte, error) {
	return jsonSchema("foundation/stack_blueprint.cue", "#StackBlueprint")
}

// BindingJSONSchema projects the local DeploymentBinding contract.
func BindingJSONSchema() ([]byte, error) {
	return jsonSchema("foundation/deployment_binding.cue", "#DeploymentBinding")
}

// PublicationJSONSchema describes the record a publisher submits for review.
func PublicationJSONSchema() ([]byte, error) {
	return jsonSchema(publicationSchema, "#BlueprintPublication")
}

// IndexJSONSchema describes the canonical document a curator signs.
func IndexJSONSchema() ([]byte, error) {
	return jsonSchema(publicationSchema, "#BlueprintIndex")
}

func jsonSchema(file, definition string) ([]byte, error) {
	ctx, contract, err := cueContract(file, definition)
	if err != nil {
		return nil, err
	}
	expr, err := jsonschema.Generate(contract, &jsonschema.GenerateConfig{
		NameFunc: func(root cue.Value, ref cue.Path) string {
			return strings.TrimPrefix(jsonschema.DefaultNameFunc(root, ref), "#")
		},
	})
	if err != nil {
		return nil, err
	}
	data, err := json.MarshalIndent(ctx.BuildExpr(expr), "", "  ")
	if err != nil {
		return nil, err
	}
	return append(data, '\n'), nil
}

// Parse accepts a single UTF-8 JSON data document. Resource and duplicate-key
// checks run before CUE sees any input. The CUE parser only sees trusted schema
// source and a JSON AST consisting of data values.
func Parse(data []byte) (Blueprint, error) {
	// Some editors prepend a UTF-8 byte order mark. The Wizard uses the
	// same transport normalization and keeps the remaining JSON intact.
	if len(data) <= MaxBytes {
		data = bytes.TrimPrefix(data, []byte{0xef, 0xbb, 0xbf})
	}
	var blueprint Blueprint
	if err := parseDocument(data, "foundation/stack_blueprint.cue", "StackBlueprint", &blueprint); err != nil {
		return Blueprint{}, err
	}
	if err := blueprint.validateReferences(); err != nil {
		return Blueprint{}, fmt.Errorf("invalid StackBlueprint: %w", err)
	}
	return blueprint, nil
}

func parseDocument(data []byte, file, name string, target any) error {
	if len(data) > MaxBytes {
		return fmt.Errorf("%s exceeds %d bytes", name, MaxBytes)
	}
	if !utf8.Valid(data) {
		return fmt.Errorf("%s must be UTF-8 JSON", name)
	}
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.UseNumber()
	nodes := 0
	if err := scanJSON(decoder, 1, &nodes); err != nil {
		return fmt.Errorf("invalid %s JSON: %w", name, err)
	}
	if _, err := decoder.Token(); err != io.EOF {
		return fmt.Errorf("%s requires exactly one JSON document", name)
	}
	ctx, contract, err := cueContract(file, "#"+name)
	if err != nil {
		return err
	}
	expr, err := cuejson.Extract(name+".json", data)
	if err != nil {
		return err
	}
	if err := contract.Unify(ctx.BuildExpr(expr)).Validate(cue.Concrete(true), cue.Final()); err != nil {
		return fmt.Errorf("invalid %s: %w", name, err)
	}
	return json.Unmarshal(data, target)
}

func scanJSON(decoder *json.Decoder, depth int, nodes *int) error {
	return scanBoundedJSON(decoder, depth, nodes, MaxDepth, MaxNodes)
}

func scanBoundedJSON(decoder *json.Decoder, depth int, nodes *int, maxDepth, maxNodes int) error {
	if depth > maxDepth {
		return fmt.Errorf("nesting exceeds %d levels", maxDepth)
	}
	(*nodes)++
	if *nodes > maxNodes {
		return fmt.Errorf("document exceeds %d nodes", maxNodes)
	}
	// More reports false for a closing delimiter. Without the token read
	// below it would also report false at EOF inside an incomplete value.
	token, err := decoder.Token()
	if err != nil {
		return err
	}
	delimiter, ok := token.(json.Delim)
	if !ok {
		return nil
	}
	keys := map[string]struct{}{}
	for decoder.More() {
		if delimiter == '{' {
			token, err := decoder.Token()
			if err != nil {
				return err
			}
			key := token.(string) // Decoder.Token enforces object-key syntax.
			if _, duplicate := keys[key]; duplicate {
				return errors.New("duplicate object key")
			}
			keys[key] = struct{}{}
		}
		if err := scanBoundedJSON(decoder, depth+1, nodes, maxDepth, maxNodes); err != nil {
			return err
		}
	}
	_, err = decoder.Token()
	return err
}
