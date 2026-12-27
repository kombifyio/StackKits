package commands

import (
	"os"
	"path/filepath"

	"github.com/kombifyio/stackkits/internal/config"
	"github.com/kombifyio/stackkits/internal/stackblueprint"
	"github.com/spf13/cobra"
)

func newBlueprintCommand() *cobra.Command {
	group := &cobra.Command{
		Use:         "blueprint",
		Short:       "Work with portable homelab choices",
		Annotations: map[string]string{noDeployObservabilityAnnotation: "true"},
	}
	group.AddCommand(&cobra.Command{
		Use:     "export",
		Short:   "Export portable choices from the desired StackSpec as JSON",
		Long:    "Write recorded application choices, catalog defaults, and setup preferences to stdout as a StackBlueprint.",
		Example: "  stackkit blueprint export > family-blueprint.json",
		Args:    cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			path, _, _, err := config.NewLoader(getWorkDir()).ResolveStackSpecPathForRead(specFile)
			if err != nil {
				return err
			}
			data, err := stackblueprint.ExportFile(os.DirFS(filepath.Dir(path)), filepath.Base(path), version)
			if err != nil {
				return err
			}
			_, err = cmd.OutOrStdout().Write(data)
			return err
		},
	})
	group.AddCommand(&cobra.Command{
		Use:     "validate <file>",
		Short:   "Validate a portable StackBlueprint JSON document",
		Example: "  stackkit blueprint validate family-blueprint.json",
		Args:    cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			path := args[0]
			if !filepath.IsAbs(path) {
				path = filepath.Join(getWorkDir(), path)
			}
			_, err := stackblueprint.ReadFile(os.DirFS(filepath.Dir(path)), filepath.Base(path))
			if err != nil {
				return err
			}
			cmd.Println("StackBlueprint is valid.")
			return nil
		},
	})
	return group
}
