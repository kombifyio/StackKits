// stackblueprintgen writes or checks the portable, local and gallery JSON Schemas.
package main

import (
	"bytes"
	"flag"
	"fmt"
	"os"

	"github.com/kombifyio/stackkits/internal/stackblueprint"
)

var outputs = []struct {
	path   string
	schema func() ([]byte, error)
}{
	{"schemas/stackkit-blueprint-v1.schema.json", stackblueprint.JSONSchema},
	{"schemas/stackkit-binding-v1.schema.json", stackblueprint.BindingJSONSchema},
	{"schemas/stackkit-blueprint-publication-v1.schema.json", stackblueprint.PublicationJSONSchema},
	{"schemas/stackkit-blueprint-index-v1.schema.json", stackblueprint.IndexJSONSchema},
}

func main() {
	check := flag.Bool("check", false, "verify the generated schema without writing")
	flag.Parse()
	for _, output := range outputs {
		if err := generate(output.path, output.schema, *check); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
	}
}

func generate(output string, schema func() ([]byte, error), check bool) error {
	data, err := schema()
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
