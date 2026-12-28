package commands

import (
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/kombifyio/stackkits/internal/architecturev2"
	"github.com/kombifyio/stackkits/internal/config"
	"github.com/kombifyio/stackkits/internal/runtimeprofile"
	"github.com/kombifyio/stackkits/internal/stackblueprint"
	"github.com/kombifyio/stackkits/internal/stackspecintent"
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
	group.AddCommand(newBlueprintProfileCommand(), newBlueprintPreviewCommand(), newBlueprintAcceptCommand())
	group.AddCommand(newBlueprintPublishCommand(), newBlueprintCurateCommand(), newBlueprintGalleryCommand(false), newBlueprintGalleryCommand(true))
	return group
}

func newBlueprintProfileCommand() *cobra.Command {
	var options []string
	var level string
	command := &cobra.Command{
		Use:     "profile [id]",
		Short:   "List released profiles or write one as a portable StackBlueprint",
		Long:    "List the profiles of this StackKits release as JSON. With an ID, write the application choices of that profile. Optional applications require --with. Preview the file for the receiving home before accepting it.",
		Example: "  stackkit blueprint profile\n  stackkit blueprint profile family --with photos-kiosk --setup-level clean > family.json",
		Args:    cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			var id string
			if len(args) > 0 {
				id = args[0]
			}
			if id == "" && (len(args) > 0 || cmd.Flags().Changed("with") || cmd.Flags().Changed("setup-level")) {
				return fmt.Errorf("choose a released profile ID before setting its options")
			}
			data, err := stackblueprint.Profile(id, level, options)
			if err != nil {
				return err
			}
			_, err = cmd.OutOrStdout().Write(data)
			return err
		},
	}
	command.Flags().StringArrayVar(&options, "with", nil, "Optional workload of this profile to include (repeatable)")
	command.Flags().StringVar(&level, "setup-level", "identity", "Requested setup level (clean, identity or tailored)")
	return command
}

type blueprintInputs struct {
	binding, inventory string
	publication        string
	json               bool
}

func (in *blueprintInputs) flags(command *cobra.Command) {
	command.Flags().StringVar(&in.binding, "binding", "", "Local DeploymentBinding JSON file (required)")
	command.Flags().StringVar(&in.inventory, "inventory", "", "Observed Inventory; defaults to the one this home retains")
	command.Flags().StringVar(&in.publication, "publication", "", "Require this exact public gallery digest and a fresh signed index")
	command.PreRunE = func(cmd *cobra.Command, _ []string) error {
		if cmd.Flags().Changed("publication") && in.publication == "" {
			return fmt.Errorf("provide the publication digest from the gallery")
		}
		return nil
	}
	command.Flags().BoolVar(&in.json, "json", false, "Emit stackkit.command-result/v1 JSON")
	_ = command.MarkFlagRequired("binding")
}

// read loads the current documents for preview or acceptance. The returned path
// is where the native StackSpec is or would be stored.
func (in *blueprintInputs) read(blueprintPath string) (*stackblueprint.Previewer, stackblueprint.PreviewInput, string, error) {
	var input stackblueprint.PreviewInput
	input.PublicationDigest = in.publication
	fail := func(err error) (*stackblueprint.Previewer, stackblueprint.PreviewInput, string, error) {
		return nil, input, "", err
	}
	wd := getWorkDir()
	file := func(path string) (fs.FS, string) {
		path = resolvePathFromWorkDir(wd, path)
		return os.DirFS(filepath.Dir(path)), filepath.Base(path)
	}
	var err error
	if input.Blueprint, err = stackblueprint.ReadFile(file(blueprintPath)); err != nil {
		return fail(err)
	}
	if input.Binding, err = stackblueprint.ReadBindingFile(file(in.binding)); err != nil {
		return fail(err)
	}
	if in.inventory != "" {
		input.Inventory, err = os.ReadFile(resolvePathFromWorkDir(wd, in.inventory))
	} else {
		input.Inventory, _, err = architecturev2.FindWorkspaceInventory(os.DirFS(wd))
	}
	if err != nil {
		return fail(fmt.Errorf("read Inventory: %w", err))
	}
	specPath, _, _, err := config.NewLoader(wd).ResolveStackSpecPathForRead(specFile)
	if err != nil {
		return fail(err)
	}
	if input.DataProfile, err = runtimeprofile.FromBootEnv(); err != nil {
		return fail(err)
	}
	previewer, err := stackblueprint.NewPreviewer(version)
	if err != nil {
		return fail(err)
	}
	if err = previewer.ReadWorkspace(wd, specPath, &input); err != nil {
		return fail(err)
	}
	return previewer, input, specPath, nil
}

func newBlueprintPreviewCommand() *cobra.Command {
	var in blueprintInputs
	command := &cobra.Command{
		Use:   "preview <file>",
		Short: "Show what a blueprint would change on this home",
		Long: "Bind the portable choices to the local kit, nodes and storage, resolve the native plan and check it against the measured nodes. " +
			"The report names the status, node and repairs of every choice, each wider access that needs your consent and the exact StackSpec changes. " +
			"On a home that accepted a blueprint before, it compares the accepted version, your own changes and the new version, and names who decided each value. " +
			"The command writes nothing. A ready preview carries the approval digest for stackkit blueprint accept.",
		Example: "  stackkit blueprint preview family-blueprint.json --binding binding.json --inventory inventory.yaml --json",
		Args:    cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			previewer, input, _, err := in.read(args[0])
			if err != nil {
				return err
			}
			preview, err := previewer.Preview(input)
			if err != nil {
				return err
			}
			if in.json {
				return writeCommandResult(cmd, "blueprint.preview", preview)
			}
			return writeBlueprintPreview(cmd.OutOrStdout(), preview)
		},
	}
	in.flags(command)
	return command
}

func newBlueprintAcceptCommand() *cobra.Command {
	var in blueprintInputs
	var approval string
	command := &cobra.Command{
		Use:   "accept <file>",
		Short: "Save the previewed choices as this home's desired configuration",
		Long: "Compute the preview again and save its StackSpec only when the approval digest still matches. " +
			"Any change to the blueprint, binding, StackSpec, plan, policy, catalog or measured nodes makes the approval stale, and nothing is written. " +
			"If saving was interrupted, repeat the same command with the original approval. Preview again if any input changed. " +
			"The command installs nothing. On an existing home, run stackkit secrets materialize locally before generate and plan. Review the plan before applying.",
		Example: "  stackkit blueprint accept family-blueprint.json --binding binding.json --inventory inventory.yaml --approval sha256:...",
		Args:    cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			previewer, input, specPath, err := in.read(args[0])
			if err != nil {
				return err
			}
			accepted, err := previewer.Accept(getWorkDir(), specPath, approval, input)
			if err != nil {
				return err
			}
			steps := blueprintNextCommands(accepted)
			if in.json {
				return writeCommandResult(cmd, "blueprint.accept", struct {
					stackblueprint.Accepted
					NextCommands []string `json:"nextCommands"`
				}{accepted, steps})
			}
			cmd.Printf("Configuration saved: %s (%s)\nNo services have been installed.\n", specPath, accepted.Outcome)
			if len(steps) != 0 {
				cmd.Println("Next steps in this home")
				if steps[0] == "init" {
					cmd.Println("Replace owner@home.test with your local owner email address.")
				}
				for _, step := range steps {
					cmd.Println("  " + blueprintCommandExample(step, input.Binding.Kit, specPath))
				}
			}
			return nil
		},
	}
	in.flags(command)
	command.Flags().StringVar(&approval, "approval", "", "Approval digest of the preview you accept (required)")
	_ = command.MarkFlagRequired("approval")
	return command
}

// The original approval distinguishes a new home from an update, even after
// a lost response. Only local init creates custody for a new owner. On an
// existing home this remains a separate, explicit, idempotent operation.
func blueprintNextCommands(accepted stackblueprint.Accepted) []string {
	if accepted.Approval.Binds["baseSpec"] == "" {
		return []string{"init"}
	}
	if !accepted.Resumed && accepted.Outcome == string(stackspecintent.OutcomeAlreadyApplied) {
		return []string{}
	}
	return []string{"secrets materialize", "generate", "plan"}
}

// The machine result carries command names only. Keep local paths out of it.
func blueprintCommandExample(step, kit, specPath string) string {
	command := "stackkit"
	if workDir != "" && workDir != "." {
		command += " --chdir=" + shellArgument(workDir)
	}
	if specFile != "" && specFile != "stack-spec.yaml" {
		command += " --spec=" + shellArgument(specFile)
	}
	command += " " + step
	if step == "init" {
		command += " " + kit + " --candidate-spec " + shellArgument(specPath) + " --owner-source=local --owner-email owner@home.test"
	}
	return command
}

func writeBlueprintPreview(out io.Writer, preview stackblueprint.Preview) error {
	var text strings.Builder
	if public := preview.Publication; public != nil {
		record := public.Publication
		fmt.Fprintf(&text, "Gallery %s/%s %s (%s) — %s\n", record.Publisher, record.ID, record.Version, record.License, public.Status)
		fmt.Fprintf(&text, "Publication %s, signed index #%d, age %ds, expires %s\n", public.Digest, public.Sequence, public.AgeSeconds, public.ExpiresAt)
		for _, parent := range public.Ancestors {
			fmt.Fprintf(&text, "Fork of %s/%s %s (%s) %s\n", parent.Publisher, parent.ID, parent.Version, parent.License, record.ForkOf)
			record = parent
		}
	} else if prior := preview.RetainedPublication; prior != nil {
		fmt.Fprintf(&text, "Private review. Retaining unverified prior attribution %s/%s %s (%s) for notifications. Current gallery trust was not checked.\n",
			prior.Publication.Publisher, prior.Publication.ID, prior.Publication.Version, prior.Publication.License)
	}
	repairs := func(indent string, repairs []stackblueprint.Repair) {
		for _, repair := range repairs {
			fmt.Fprintf(&text, "%s  %s", indent, repair.Kind)
			if repair.Input != "" {
				fmt.Fprintf(&text, " %s", repair.Input)
			}
			for _, op := range repair.Patch {
				fmt.Fprintf(&text, " %s %s", op.Op, op.Path)
				if op.Op != "remove" {
					if value, err := json.Marshal(op.Value); err == nil {
						fmt.Fprintf(&text, "=%s", value)
					}
				}
			}
			text.WriteString("\n")
		}
	}
	issues := func(indent string, issues []stackblueprint.Issue) {
		for _, issue := range issues {
			fmt.Fprintf(&text, "%s%s %s: %s\n", indent, issue.Severity, issue.Code, issue.Message)
			repairs(indent, issue.Repairs)
		}
	}
	gaps := func(indent string, gaps []stackblueprint.Gap) {
		for _, gap := range gaps {
			fmt.Fprintf(&text, "%s%s: %s", indent, gap.Code, gap.Message)
			if gap.Acceptance != "not-allowed" {
				fmt.Fprintf(&text, " (acceptance %s)", gap.Acceptance)
			}
			text.WriteString("\n")
			repairs(indent, gap.Repairs)
		}
	}
	fmt.Fprintf(&text, "Blueprint preview: %s (%s)\n", preview.Status, preview.Kit)
	if fit := preview.Fit; fit != nil {
		fmt.Fprintf(&text, "Technical support: %s (release %s, matrix %s)\n", fit.Support, fit.Release, fit.EvidenceRelease)
		for _, host := range fit.Platforms {
			fmt.Fprintf(&text, "  %s: %s, %s, %s\n", host.NodeRef, host.Zone, observedBlueprintFact(host.Architecture), observedBlueprintFact(host.System))
			gaps("    ", host.Gaps)
		}
		for _, load := range fit.Load {
			fmt.Fprintf(&text, "  %s capacity: %s GiB RAM, %s cores, %s GiB storage\n", load.NodeRef, blueprintAmount(load.Observed.RAMGB), blueprintAmount(load.Observed.CPUCores), blueprintAmount(load.Observed.StorageGB))
			fmt.Fprintf(&text, "    Estimated headroom: %s GiB RAM, %s cores, %s GiB free storage\n", blueprintAmount(load.HeadroomRAMGB), blueprintAmount(load.HeadroomCPUCores), blueprintAmount(load.HeadroomStorageGB))
			for _, phase := range load.Phases {
				fmt.Fprintf(&text, "    %s peak: %.2f GiB RAM, %.2f cores (%s)\n", phase.Phase, phase.RAMGB, phase.CPUCores, strings.Join(phase.Modules, ", "))
			}
			gaps("    ", load.Gaps)
		}
	}
	issues("  ", preview.Issues)
	for _, choice := range preview.Choices {
		fmt.Fprintf(&text, "  %s: %s, %s %s\n", choice.Workload, choice.Status, choice.Disposition, choice.NodeRef)
		if fit := choice.Fit; fit != nil {
			fmt.Fprintf(&text, "    Technical support: %s (setup %s)\n", fit.Support, observedBlueprintFact(fit.SetupLevel))
			gaps("    ", fit.Gaps)
		}
		issues("    ", choice.Issues)
	}
	for _, note := range preview.Update.Migrations {
		fmt.Fprintf(&text, "  %s in %s: %s -> %s\n", note.Kind, note.Document, note.From, strings.Join(note.To, ", "))
	}
	for _, field := range preview.Update.Fields {
		if field.IgnoredSetupLevel != "" {
			fmt.Fprintf(&text, "  %s: the previous setup choice %s no longer applies after a local change.\n", field.Path, field.IgnoredSetupLevel)
		}
		if field.Outcome != stackblueprint.OutcomeUnchanged {
			fmt.Fprintf(&text, "  %s %s: decided by %s (home %v, blueprint %v)\n", field.Outcome, field.Path, field.Owner, field.Home, field.Incoming)
		}
	}
	for _, effect := range preview.Effects {
		if effect.Origin == "blueprint" {
			fmt.Fprintf(&text, "  consent %s: %s (%s)\n", effect.Consent, effect.Detail, effect.ID)
		}
	}
	for _, change := range preview.Changes {
		fmt.Fprintf(&text, "  %s %s\n", change.Op, change.Path)
	}
	if preview.Approval != nil {
		fmt.Fprintf(&text, "Approval: %s\n", preview.Approval.Digest)
	}
	_, err := io.WriteString(out, text.String())
	return err
}

func observedBlueprintFact(value string) string {
	if value == "" {
		return "unknown"
	}
	return value
}

func blueprintAmount(value *float64) string {
	if value == nil {
		return "unknown"
	}
	return fmt.Sprintf("%.2f", *value)
}
