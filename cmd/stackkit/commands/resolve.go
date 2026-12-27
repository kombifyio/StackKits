package commands

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"strings"

	"github.com/kombifyio/stackkits/internal/architecturev2"
	"github.com/kombifyio/stackkits/internal/confinedfs"
	"github.com/kombifyio/stackkits/internal/lifecyclemutation"
	"github.com/spf13/cobra"
)

const architectureAuthorityRootEnv = "STACKKIT_MODULE_ROOT"

type resolveCLIOptions struct {
	inventoryPath string
	outputPath    string
	moduleRoot    string
	candidate     bool
}

var resolveCmd = newResolveCommand()

func newResolveCommand() *cobra.Command {
	options := &resolveCLIOptions{}
	cmd := &cobra.Command{
		Use:           "resolve [spec-file]",
		Short:         "Resolve Architecture v2 intent into a canonical deployment plan",
		SilenceUsage:  true,
		SilenceErrors: true,
		Long: `Resolve a StackSpec v2 document and optional observed Inventory into the
canonical ResolvedPlan consumed by generators and runtimes.

The command is read-only unless --output is supplied. File output stays beneath
the working directory and can replace only an existing valid ResolvedPlan;
it shares the lifecycle mutation lock. StackSpec v1 is never
silently upgraded or compiled: it returns the shared typed migration report and
requires an explicit migration workflow.`,
		Example: `  # Print the canonical ResolvedPlan for a StackSpec
  stackkit resolve --spec stack-spec.yaml

  # Resolve against an observed Inventory
  stackkit resolve stack-spec.yaml --inventory inventory.yaml

  # Replace the existing plan file beneath the working directory
  stackkit resolve stack-spec.yaml --output deploy/.stackkit/resolved-plan.json`,
		Args: cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			return runResolve(cmd, args, options, getWorkDir())
		},
	}
	cmd.Flags().StringVar(&options.inventoryPath, "inventory", "", "Path to an optional observed Inventory document")
	cmd.Flags().StringVarP(&options.outputPath, "output", "o", "", "Write canonical ResolvedPlan JSON beneath the working directory instead of stdout")
	cmd.Flags().StringVar(&options.moduleRoot, "module-root", "", "Architecture authority root containing cue.mod, base, and all kit definitions")
	cmd.Flags().BoolVar(&options.candidate, "candidate-result", false, "Emit the structured read-only candidate validation result")
	// Machine protocol consumed by pinned Homelab Runtime.
	_ = cmd.Flags().MarkHidden("candidate-result")
	return cmd
}

func runResolve(cmd *cobra.Command, args []string, options *resolveCLIOptions, wd string) error {
	if options == nil {
		return fmt.Errorf("resolve options are not initialized")
	}
	if options.candidate && (options.outputPath != "" || options.moduleRoot != "") {
		return fmt.Errorf("--candidate-result requires the embedded authority and cannot be used with --output or --module-root")
	}
	if strings.TrimSpace(options.outputPath) == "" || options.outputPath == "-" {
		return runResolveLocked(cmd, args, options, wd)
	}
	return lifecyclemutation.WithIdleMutation(wd, lifecyclemutation.JoinRequest{}, func() error {
		return runResolveLocked(cmd, args, options, wd)
	})
}

func runResolveLocked(cmd *cobra.Command, args []string, options *resolveCLIOptions, wd string) error {
	specPath := specFile
	if len(args) == 1 {
		specPath = args[0]
	}
	specPath = resolvePathFromWorkDir(wd, specPath)
	specData, err := os.ReadFile(specPath)
	if err != nil {
		return fmt.Errorf("read StackSpec %s: %w", specPath, err)
	}

	var inventoryData []byte
	if strings.TrimSpace(options.inventoryPath) != "" {
		inventoryPath := resolvePathFromWorkDir(wd, options.inventoryPath)
		inventoryData, err = os.ReadFile(inventoryPath) // #nosec G304 -- The operator explicitly selects the local inventory file.
		if err != nil {
			return fmt.Errorf("read Inventory %s: %w", inventoryPath, err)
		}
	}

	environmentRoot := os.Getenv(architectureAuthorityRootEnv)
	if options.candidate {
		environmentRoot = ""
	}
	service, err := newArchitectureV2CLIService(wd, options.moduleRoot, environmentRoot)
	if err != nil {
		return err
	}
	if options.candidate {
		validation, err := service.ValidateCandidate(architecturev2.ResolveInput{
			StackSpec: specData,
			Inventory: inventoryData,
		})
		if err != nil {
			issues := architecturev2.CandidateIssues(err)
			if len(issues) == 0 {
				return err
			}
			validation = architecturev2.CandidateValidation{Errors: issues}
		}
		cmd.SilenceErrors = true
		if encodeErr := json.NewEncoder(cmd.OutOrStdout()).Encode(validation); encodeErr != nil {
			return errors.Join(err, encodeErr)
		}
		return err
	}
	result, err := service.Resolve(architecturev2.ResolveInput{
		StackSpec: specData,
		Inventory: inventoryData,
	})
	if err != nil {
		var resolveErr *architecturev2.ResolveError
		if errors.As(err, &resolveErr) && resolveErr.Report != nil {
			// Migration diagnostics are an adapter contract, not prose. Emit the
			// complete report on stderr while leaving stdout empty and preserving
			// the typed service error for in-process callers.
			encoder := json.NewEncoder(cmd.ErrOrStderr())
			encoder.SetEscapeHTML(false)
			if encodeErr := encoder.Encode(resolveErr); encodeErr != nil {
				return fmt.Errorf("emit structured migration report: %v: %w", encodeErr, err)
			}
		}
		// Keep the service's *architecturev2.ResolveError intact so callers can
		// classify migration_required and migration_blocked with errors.As.
		return err
	}

	if strings.TrimSpace(options.outputPath) == "" || options.outputPath == "-" {
		return writeResolvedPlan(cmd.OutOrStdout(), result.CanonicalPlan)
	}
	target := resolvePathFromWorkDir(wd, options.outputPath)
	if err := persistResolvedPlan(wd, target, service, result.CanonicalPlan); err != nil {
		return fmt.Errorf("persist canonical ResolvedPlan %s: %w", target, err)
	}
	return nil
}

func persistResolvedPlan(workspace, target string, service *architecturev2.Service, canonical []byte) (returnErr error) {
	verified, err := service.VerifyCanonicalPlan(canonical)
	if err != nil {
		return fmt.Errorf("verify canonical ResolvedPlan before persistence: %w", err)
	}
	root, err := confinedfs.Open(workspace)
	if err != nil {
		return fmt.Errorf("open ResolvedPlan output root: %w", err)
	}
	defer func() { returnErr = errors.Join(returnErr, root.Close()) }()
	transaction, err := root.BeginTransaction()
	if err != nil {
		return fmt.Errorf("begin ResolvedPlan output transaction: %w", err)
	}
	defer func() { returnErr = errors.Join(returnErr, transaction.Close()) }()
	absoluteTarget, err := filepath.Abs(target)
	if err != nil {
		return fmt.Errorf("resolve ResolvedPlan output path: %w", err)
	}
	relative, err := filepath.Rel(root.Name(), absoluteTarget)
	if err != nil || relative == "." || relative == ".." || strings.HasPrefix(relative, ".."+string(filepath.Separator)) || filepath.IsAbs(relative) {
		return fmt.Errorf("ResolvedPlan output must stay beneath the working directory: %s", target)
	}
	portable := filepath.ToSlash(relative)
	if err := transaction.MkdirAll(path.Dir(portable), 0o750); err != nil {
		return fmt.Errorf("create ResolvedPlan output directory: %w", err)
	}
	exists, _, err := transaction.Exists(portable)
	if err != nil {
		return fmt.Errorf("inspect ResolvedPlan output %s: %w", target, err)
	}
	if exists {
		current, _, err := transaction.ReadStable(portable)
		if err != nil {
			return fmt.Errorf("read existing ResolvedPlan output %s: %w", target, err)
		}
		if _, err := service.VerifyCanonicalPlan(current); err != nil {
			return fmt.Errorf("refuse replacing ResolvedPlan output %s: existing target is not a valid canonical ResolvedPlan: %w", target, err)
		}
	}
	view, err := root.View(".")
	if err != nil {
		return fmt.Errorf("open ResolvedPlan output view: %w", err)
	}
	var result confinedfs.AtomicWriteResult
	if exists {
		result, err = view.WriteAtomic0600(portable, verified.Canonical())
	} else {
		result, err = view.WriteAtomic0600NoReplace(portable, verified.Canonical())
	}
	if err != nil {
		return fmt.Errorf("atomically install ResolvedPlan output %s: %w", target, err)
	}
	if !result.Installed || !result.FileSynced {
		return fmt.Errorf("atomically install ResolvedPlan output %s returned incomplete evidence: %#v", target, result)
	}
	return nil
}

func resolvePathFromWorkDir(wd, path string) string {
	path = filepath.Clean(path)
	if filepath.IsAbs(path) {
		return path
	}
	return filepath.Join(wd, path)
}

// newArchitectureV2CLIService keeps authority selection separate from command
// execution. Installed commands always use the generated embedded authority;
// filesystem CUE is available only through an intentional operator override.
func newArchitectureV2CLIService(wd, flagRoot, environmentRoot string) (*architecturev2.Service, error) {
	root, overridden, err := resolveArchitectureAuthorityOverride(wd, flagRoot, environmentRoot)
	if err != nil {
		return nil, err
	}
	contract := architecturev2.StackKitsV2Contract(version)
	if !overridden {
		return architecturev2.NewEmbeddedService(contract)
	}
	return architecturev2.NewFilesystemService(root, contract)
}

func resolveArchitectureAuthorityOverride(wd, flagRoot, environmentRoot string) (string, bool, error) {
	if root := strings.TrimSpace(flagRoot); root != "" {
		root = resolvePathFromWorkDir(wd, root)
		if err := validateArchitectureAuthorityRoot(root); err != nil {
			return "", false, fmt.Errorf("architecture v2 authority bundle from --module-root is invalid: %w", err)
		}
		return filepath.Clean(root), true, nil
	}
	if root := strings.TrimSpace(environmentRoot); root != "" {
		root = resolvePathFromWorkDir(wd, root)
		if err := validateArchitectureAuthorityRoot(root); err != nil {
			return "", false, fmt.Errorf("architecture v2 authority bundle from %s is invalid: %w", architectureAuthorityRootEnv, err)
		}
		return filepath.Clean(root), true, nil
	}
	return "", false, nil
}

func validateArchitectureAuthorityRoot(root string) error {
	root = filepath.Clean(root)
	required := []string{
		filepath.Join("cue.mod", "module.cue"),
		filepath.Join("foundation", "architecture_v2_profiles.cue"),
		filepath.Join("foundation", "architecture_v2.cue"),
		filepath.Join("foundation", "architecture_v2_catalog.cue"),
	}
	for _, relativePath := range required {
		info, err := os.Stat(filepath.Join(root, relativePath)) // #nosec G703 -- relativePath ranges over the fixed required list above; root is the operator-selected StackKits root of this CLI run
		if err != nil {
			return fmt.Errorf("missing %s: %w", filepath.ToSlash(relativePath), err)
		}
		if info.IsDir() {
			return fmt.Errorf("%s is a directory, want a file", filepath.ToSlash(relativePath))
		}
	}
	return nil
}

func writeResolvedPlan(stdout io.Writer, canonical []byte) error {
	_, err := stdout.Write(canonical)
	return err
}
