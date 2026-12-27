package commands

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"

	"github.com/kombifyio/stackkits/internal/architecturev2"
	"github.com/kombifyio/stackkits/internal/cue"
	"github.com/kombifyio/stackkits/internal/stackspecmigration"
	"github.com/spf13/cobra"
)

var (
	validateAll  bool
	validateJSON bool
)

var validateCmd = &cobra.Command{
	Use:         "validate [file]",
	Short:       "Validate configuration files",
	Annotations: map[string]string{noDeployObservabilityAnnotation: "true"},
	Long: `Validate spec files and CUE schemas.

This command validates:
  • stack-spec.yaml against the schema
  • StackKit CUE definitions
  • OpenTofu configuration files`,
	Example: `  # Validate stack-spec.yaml in the current directory
  stackkit validate

  # Validate another StackSpec file before replacing stack-spec.yaml with it
  stackkit validate candidate-stack-spec.yaml

  # Emit the typed validation result as machine-readable JSON
  stackkit validate --json

  # Also validate CUE schemas in the working directory
  stackkit validate --all`,
	Args: cobra.MaximumNArgs(1),
	RunE: runValidate,
}

func init() {
	validateCmd.Flags().BoolVar(&validateAll, "all", false, "Validate all configuration files")
	validateCmd.Flags().BoolVar(&validateJSON, "json", false, "Emit the typed validation result as machine-readable JSON")
}

func runValidate(cmd *cobra.Command, args []string) error {
	wd := getWorkDir()
	validator := cue.NewValidator(wd)

	targetFile := specFile
	if len(args) > 0 {
		targetFile = args[0]
	}
	if err := requireNativeV2StackSpec(wd, targetFile, architectureV2Validate); err != nil {
		return machineAwareCommandError(cmd, err)
	}

	validation, v2Handled, v2Err := validateArchitectureV2Spec(wd, targetFile)
	if v2Handled {
		if v2Err != nil {
			return machineAwareCommandError(cmd, v2Err)
		}
		if validateAll && validateCUESchemas(validator, wd) {
			return machineAwareCommandError(cmd, fmt.Errorf("validation failed"))
		}
		if validateJSON {
			return writeCommandResult(cmd, cmd.CommandPath(), validation)
		}
		fmt.Println()
		printSuccess("All validations passed!")
		return nil
	}

	return machineAwareCommandError(cmd, unclassifiedStackSpecError(wd, targetFile, architectureV2Validate))
}

func validateArchitectureV2Spec(wd, targetFile string) (architecturev2.CandidateValidation, bool, error) {
	rawSpec, sourceVersion, handled, err := classifyArchitectureV2ExecutionSpec(wd, targetFile)
	if !handled {
		return architecturev2.CandidateValidation{}, false, err
	}
	gate := newArchitectureV2ExecutionGate()
	if err != nil {
		if len(rawSpec) > 0 {
			if authority, authErr := architecturev2.NewEmbeddedService(architecturev2.StackKitsV2Contract(version)); authErr == nil {
				if _, candErr := authority.ValidateCandidate(architecturev2.ResolveInput{StackSpec: rawSpec}); candErr != nil {
					if len(architecturev2.CandidateIssues(candErr)) != 0 {
						return architecturev2.CandidateValidation{}, true, &applyCandidateRejection{candErr}
					}
					return architecturev2.CandidateValidation{}, true, candErr
				}
			}
		}
		return architecturev2.CandidateValidation{}, true, err
	}
	if sourceVersion == stackspecmigration.SourceVersionV1 {
		v1Err := gate.rejectV1Execution(rawSpec, architectureV2Validate)
		if len(architecturev2.CandidateIssues(v1Err)) != 0 {
			return architecturev2.CandidateValidation{}, true, &applyCandidateRejection{v1Err}
		}
		return architecturev2.CandidateValidation{}, true, v1Err
	}
	inventory, inventoryPath, err := locateArchitectureV2Inventory(wd, "")
	if err != nil {
		return architecturev2.CandidateValidation{}, true, err
	}
	if inventoryPath != "" && len(bytes.TrimSpace(inventory)) == 0 {
		return architecturev2.CandidateValidation{}, true, fmt.Errorf("architecture v2 Inventory %s is empty", inventoryPath)
	}
	authority, err := architecturev2.NewEmbeddedService(architecturev2.StackKitsV2Contract(version))
	if err != nil {
		return architecturev2.CandidateValidation{}, true, err
	}
	result, err := authority.ValidateCandidate(architecturev2.ResolveInput{StackSpec: rawSpec, Inventory: inventory})
	if err != nil {
		if len(architecturev2.CandidateIssues(err)) != 0 {
			return architecturev2.CandidateValidation{}, true, &applyCandidateRejection{err}
		}
		return architecturev2.CandidateValidation{}, true, err
	}
	if !validateJSON {
		printSuccess("StackSpec v2 is valid (spec %s)", result.NormalizedIntentHash)
	}
	return result, true, nil
}

// validateCUESchemas validates all CUE files in the working directory. Returns true if errors were found.
func validateCUESchemas(validator *cue.Validator, wd string) bool {
	fmt.Println()
	printInfo("Validating CUE schemas...")

	cueFiles, err := findCUEFiles(wd)
	if err != nil {
		printWarning("Could not find CUE files: %v", err)
		return false
	}

	hasErrors := false
	for _, cueFile := range cueFiles {
		relPath, _ := filepath.Rel(wd, cueFile)
		result, err := validator.ValidateCUEFile(cueFile)
		if err != nil {
			printError("%s: %v", relPath, err)
			hasErrors = true
		} else if !result.Valid {
			printError("%s:", relPath)
			for _, e := range result.Errors {
				fmt.Printf("  • %s\n", e.Message)
			}
			hasErrors = true
		} else {
			printSuccess("%s is valid", relPath)
		}
	}
	return hasErrors
}

func findCUEFiles(dir string) ([]string, error) {
	var files []string

	err := filepath.Walk(dir, func(path string, info os.FileInfo, err error) error {
		if err != nil {
			return err
		}
		// Skip hidden directories and node_modules
		if info.IsDir() {
			name := info.Name()
			if name == "node_modules" || name == ".git" || name == "cue.mod" {
				return filepath.SkipDir
			}
		}
		// Include .cue files
		if !info.IsDir() && filepath.Ext(path) == ".cue" {
			files = append(files, path)
		}
		return nil
	})

	return files, err
}
