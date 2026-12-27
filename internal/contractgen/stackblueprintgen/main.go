// stackblueprintgen writes or checks the portable blueprint JSON Schema.
package main

import (
	"bytes"
	"flag"
	"fmt"
	"os"

	"github.com/kombifyio/stackkits/internal/stackblueprint"
)

const output = "schemas/stackkit-blueprint-v1.schema.json"

func main() {
	check := flag.Bool("check", false, "verify the generated schema without writing")
	flag.Parse()
	if err := generate(*check); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func generate(check bool) error {
	data, err := stackblueprint.JSONSchema()
	if err != nil {
		return err
	}
	if !check {
		return os.WriteFile(output, data, 0644)
	}
	existing, err := os.ReadFile(output)
	if err != nil {
		return err
	}
	if !bytes.Equal(existing, data) {
		return fmt.Errorf("%s differs from CUE; run mise run contracts:stackblueprint:generate", output)
	}
	return nil
}
