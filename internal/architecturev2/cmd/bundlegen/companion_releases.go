package main

import (
	"bytes"
	"fmt"
	"sort"

	"github.com/kombifyio/stackkits/internal/resolvedplan"
)

// writeCompanionReleases projects the databases and caches that
// `componentReleases` may move into the renderer table
// workloadCompanionReleases: the default pin and the declared volume targets
// of each. The resolver decides which components qualify, so both sides read
// one rule. Internal-only modules keep their own governed image selection and
// are not listed.
func writeCompanionReleases(out *bytes.Buffer, modules []catalogRendererModule, include func(string) bool) error {
	sorted := append([]catalogRendererModule(nil), modules...)
	sort.Slice(sorted, func(i, j int) bool { return sorted[i].Metadata.ID < sorted[j].Metadata.ID })
	out.WriteString("\n// workloadCompanionReleases lists, per catalog module, every companion database\n// or cache with an official image: its default image and the declared targets\n// of its volumes.\nvar workloadCompanionReleases = map[string]map[string]workloadCompanionRelease{\n")
	for _, module := range sorted {
		if !include(module.Metadata.ID) || module.Runtime.EntryComponentRef == "" {
			continue
		}
		listed := false
		for _, component := range module.Runtime.Components {
			if !resolvedplan.CompanionReleaseAdmitted(component.ID == module.Runtime.EntryComponentRef, component.Role, component.Lifecycle, component.Image.Ref) {
				continue
			}
			release, err := pinnedImageRelease(component.Image)
			if err != nil {
				return fmt.Errorf("module %q companion %q: %w", module.Metadata.ID, component.ID, err)
			}
			if !listed {
				fmt.Fprintf(out, "\t%q: {\n", module.Metadata.ID)
				listed = true
			}
			fmt.Fprintf(out, "\t\t%q: {\n\t\t\tImage: workloadReleaseImage{Release: %q, Ref: %q, Digest: %q},\n", component.ID, release, component.Image.Ref, component.Image.Digest)
			if len(component.Volumes) != 0 {
				out.WriteString("\t\t\tVolumeTargets: map[string]string{")
				for index, volume := range component.Volumes {
					if index != 0 {
						out.WriteString(", ")
					}
					fmt.Fprintf(out, "%q: %q", volume.ID, volume.Target)
				}
				out.WriteString("},\n")
			}
			out.WriteString("\t\t},\n")
		}
		if listed {
			out.WriteString("\t},\n")
		}
	}
	out.WriteString("}\n")
	return nil
}
