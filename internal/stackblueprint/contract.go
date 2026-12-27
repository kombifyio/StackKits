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

func cueContract() (*cue.Context, cue.Value, error) {
	source, err := stackkits.ReadAuthorityCUESource("foundation/stack_blueprint.cue", false)
	if err != nil {
		return nil, cue.Value{}, err
	}
	ctx := cuecontext.New()
	value := ctx.CompileBytes(source, cue.Filename("foundation/stack_blueprint.cue")).LookupPath(cue.ParsePath("#StackBlueprint"))
	return ctx, value, value.Err()
}

// JSONSchema projects the same CUE definition used for parsing.
func JSONSchema() ([]byte, error) {
	ctx, contract, err := cueContract()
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
	if len(data) > MaxBytes {
		return Blueprint{}, fmt.Errorf("StackBlueprint exceeds %d bytes", MaxBytes)
	}
	if !utf8.Valid(data) {
		return Blueprint{}, errors.New("StackBlueprint must be UTF-8 JSON")
	}
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.UseNumber()
	nodes := 0
	if err := scanJSON(decoder, 1, &nodes); err != nil {
		return Blueprint{}, fmt.Errorf("invalid StackBlueprint JSON: %w", err)
	}
	if _, err := decoder.Token(); err != io.EOF {
		return Blueprint{}, errors.New("StackBlueprint requires exactly one JSON document")
	}
	ctx, contract, err := cueContract()
	if err != nil {
		return Blueprint{}, err
	}
	expr, err := cuejson.Extract("stack-blueprint.json", data)
	if err != nil {
		return Blueprint{}, err
	}
	if err := contract.Unify(ctx.BuildExpr(expr)).Validate(cue.Concrete(true), cue.Final()); err != nil {
		return Blueprint{}, fmt.Errorf("invalid StackBlueprint: %w", err)
	}

	var blueprint Blueprint
	if err := json.Unmarshal(data, &blueprint); err != nil {
		return Blueprint{}, err
	}
	if err := blueprint.validateReferences(); err != nil {
		return Blueprint{}, fmt.Errorf("invalid StackBlueprint: %w", err)
	}
	return blueprint, nil
}

func scanJSON(decoder *json.Decoder, depth int, nodes *int) error {
	if depth > MaxDepth {
		return fmt.Errorf("nesting exceeds %d levels", MaxDepth)
	}
	(*nodes)++
	if *nodes > MaxNodes {
		return fmt.Errorf("document exceeds %d nodes", MaxNodes)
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
		if err := scanJSON(decoder, depth+1, nodes); err != nil {
			return err
		}
	}
	_, err = decoder.Token()
	return err
}
