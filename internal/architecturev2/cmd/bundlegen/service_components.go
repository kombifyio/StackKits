package main

import (
	"bytes"
	"encoding/json"
	"fmt"
)

// Keep the exact, bounded CUE component for the single-service renderer.
// The registry must never learn its expected graph from a caller's plan.
func (c *catalogRendererComponent) UnmarshalJSON(data []byte) error {
	type fields catalogRendererComponent
	if err := json.Unmarshal(data, (*fields)(c)); err != nil {
		return err
	}
	c.raw = bytes.Clone(data)
	return nil
}

func writeServiceComponents(out *bytes.Buffer, modules []catalogRendererModule, include func(string) bool) error {
	out.WriteString("\n// Single-container choices, projected from the reviewed CUE recipes.\nvar serviceComponents = map[string]string{\n")
	for _, m := range modules {
		id := m.Metadata.ID
		if !include(id) {
			continue
		}
		switch id {
		case "stackkits-openhab-runtime", "stackkits-dokuwiki-runtime", "stackkits-pihole-runtime", "stackkits-papra-runtime", "stackkits-snappymail-runtime":
		default:
			continue
		}
		if len(m.Runtime.Components) != 1 || m.Runtime.Components[0].ID != m.Runtime.EntryComponentRef ||
			m.Runtime.Image == nil || *m.Runtime.Image != m.Runtime.Components[0].Image {
			return fmt.Errorf("single-service module %s must have one matching entry image", id)
		}
		var raw bytes.Buffer
		if err := json.Compact(&raw, m.Runtime.Components[0].raw); err != nil {
			return fmt.Errorf("module %s component: %w", id, err)
		}
		fmt.Fprintf(out, "\t%q: %q,\n", id, raw.String())
	}
	out.WriteString("}\n")
	return nil
}
