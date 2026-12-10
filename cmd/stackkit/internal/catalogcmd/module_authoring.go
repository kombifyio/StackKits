package catalogcmd

import "github.com/spf13/cobra"

// Local authoring is part of the public CLI. Publisher builds attach their
// release operations to this same command without making authoring depend on
// private publisher capabilities.
var moduleCmd = &cobra.Command{
	Use:   "module",
	Short: "Author and validate local CUE modules",
	Long:  "Render module facts into CUE contracts and validate their deployment configuration.",
}

// Output keeps catalog commands on the CLI's existing quiet, color and machine-output policy.
type Output struct {
	Success func(string, ...interface{})
	Warning func(string, ...interface{})
	Error   func(string, ...interface{})
	Info    func(string, ...interface{})
}

var output Output

// Register attaches the catalog authoring and inspection commands once during CLI initialization.
func Register(root *cobra.Command, out Output) {
	output = out
	root.AddCommand(moduleCmd, registryCmd)
}

func shortHash(value string) string {
	if len(value) > 12 {
		return value[:12]
	}
	return value
}
