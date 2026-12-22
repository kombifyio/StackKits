package commands

import (
	"fmt"
	"os"
	"path/filepath"

	"github.com/kombifyio/stackkits/internal/architecturev2"
	"github.com/kombifyio/stackkits/internal/cue"
	"github.com/kombifyio/stackkits/internal/stackspecmigration"
	"github.com/spf13/cobra"
)

var validateAll bool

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

  # Also validate CUE schemas in the working directory
  stackkit validate --all`,
	Args: cobra.MaximumNArgs(1),
	RunE: runValidate,
}

func init() {
	validateCmd.Flags().BoolVar(&validateAll, "all", false, "Validate all configuration files")
}

func runValidate(cmd *cobra.Command, args []string) error {
	wd := getWorkDir()
	validator := cue.NewValidator(wd)

	targetFile := specFile
	if len(args) > 0 {
		targetFile = args[0]
	}
	if err := requireNativeV2StackSpec(wd, targetFile, architectureV2Validate); err != nil {
		return err
	}

	v2Handled, v2Err := validateArchitectureV2Spec(wd, targetFile)
	if v2Handled {
		if v2Err != nil {
			return v2Err
		}
		if validateAll && validateCUESchemas(validator, wd) {
			return fmt.Errorf("validation failed")
		}
		fmt.Println()
		printSuccess("All validations passed!")
		return nil
	}

	return unclassifiedStackSpecError(wd, targetFile, architectureV2Validate)
}

func validateArchitectureV2Spec(wd, targetFile string) (bool, error) {
	rawSpec, sourceVersion, handled, err := classifyArchitectureV2ExecutionSpec(wd, targetFile)
	if err != nil || !handled {
		return handled, err
	}
	gate := newArchitectureV2ExecutionGate()
	if sourceVersion == stackspecmigration.SourceVersionV1 {

		return true, gate.rejectV1Execution(rawSpec, architectureV2Validate)
	}
	// Validation is desired-intent evidence. Target inventory is resolved by
	// prepare/generate, not replaced with an empty document here.
	authority, err := architecturev2.NewEmbeddedService(architecturev2.StackKitsV2Contract(version))
	if err != nil {
		return true, err
	}
	result, err := authority.ValidateStackSpec(rawSpec)
	if err != nil {
		return true, err
	}
	printSuccess("StackSpec v2 is valid (spec %s)", result.SpecHash)
	return true, nil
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
