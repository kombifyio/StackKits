package commands

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"path"
	"strings"

	"github.com/kombifyio/stackkits/internal/architecturev2"
	"github.com/kombifyio/stackkits/internal/lifecyclemutation"
	"github.com/kombifyio/stackkits/internal/stackspecmigration"
	"github.com/spf13/cobra"
)

const (
	bootstrapLevelMigrationAPIVersion = "stackkit.bootstrap-level-migration/v1"
	bootstrapLevelMigrationKind       = "StackSpecBootstrapLevelMigration"
	bootstrapLevelMigrationBackupDir  = ".stackkit/migration-backups"
)

// bootstrapLevelMigrationResult is the secret-free, machine-readable result
// of `stackkit migrate --bootstrap-level`.
type bootstrapLevelMigrationResult struct {
	APIVersion                 string                `json:"apiVersion" yaml:"apiVersion"`
	Kind                       string                `json:"kind" yaml:"kind"`
	Status                     string                `json:"status" yaml:"status"`
	Source                     migrationResultSource `json:"source" yaml:"source"`
	InstallMode                string                `json:"installMode" yaml:"installMode"`
	PreviousApplicationDefault string                `json:"previousApplicationDefault,omitempty" yaml:"previousApplicationDefault,omitempty"`
	BootstrapLevel             string                `json:"bootstrapLevel" yaml:"bootstrapLevel"`
	BootstrapLevelSource       string                `json:"bootstrapLevelSource" yaml:"bootstrapLevelSource"`
	CanonicalStackSpec         map[string]any        `json:"canonicalStackSpec" yaml:"canonicalStackSpec"`
	CanonicalStackSpecSHA256   string                `json:"canonicalStackSpecSHA256" yaml:"canonicalStackSpecSHA256"`
	InPlace                    bool                  `json:"inPlace" yaml:"inPlace"`
	Backup                     string                `json:"backup,omitempty" yaml:"backup,omitempty"`
	NextSteps                  []string              `json:"nextSteps" yaml:"nextSteps"`
}

func validateBootstrapLevelMigrationFlags(options *migrateCLIOptions) error {
	var activeFlags []string
	if options.bootstrapLevel {
		activeFlags = append(activeFlags, "--bootstrap-level")
	}
	if options.adminConsolePolicies {
		activeFlags = append(activeFlags, "--admin-console-policies")
	}
	if options.toV2Alpha2 {
		activeFlags = append(activeFlags, "--to-v2alpha2")
	}
	if len(activeFlags) > 1 {
		return fmt.Errorf("%s are exclusive; run one v2-to-v2 cutover at a time", strings.Join(activeFlags, " and "))
	}
	if options.dryRun && !options.toV2Alpha2 {
		return errors.New("--dry-run is valid only with --to-v2alpha2")
	}
	if len(activeFlags) == 0 {
		if options.inPlace {
			return errors.New("--in-place is valid only with --bootstrap-level, --admin-console-policies, or --to-v2alpha2")
		}
		return nil
	}
	activeFlag := activeFlags[0]
	disallowed := map[string]string{"--target-kit": options.targetKit, "--complete-with": options.completeWith}
	if !options.toV2Alpha2 {
		disallowed["--inventory"] = options.inventoryPath
	}
	for name, value := range disallowed {
		if strings.TrimSpace(value) != "" {
			return fmt.Errorf("%s is a v2-to-v2 cutover and cannot be combined with %s", activeFlag, name)
		}
	}
	if options.inPlace && strings.TrimSpace(options.specOutput) != "" {
		return errors.New("--in-place and --spec-output are exclusive: write the migrated spec to a new path or replace the input, not both")
	}
	return nil
}

// runMigrateBootstrapLevel runs the bounded bootstrap-level cutover. Without
// --spec-output, --output or --in-place it only prints the result and never
// mutates disk. --in-place snapshots the input under
// .stackkit/migration-backups and atomically replaces it under the idle
// lifecycle mutation lock.
func runMigrateBootstrapLevel(cmd *cobra.Command, args []string, options *migrateCLIOptions, wd string) error {
	if !options.inPlace && !migrationNeedsOutputSession(options.outputPath, options.specOutput) {
		return runMigrateBootstrapLevelLocked(cmd, args, options, wd)
	}
	return lifecyclemutation.WithIdleMutation(wd, lifecyclemutation.JoinRequest{}, func() error {
		return runMigrateBootstrapLevelLocked(cmd, args, options, wd)
	})
}

func runMigrateBootstrapLevelLocked(cmd *cobra.Command, args []string, options *migrateCLIOptions, wd string) (returnErr error) {
	format, err := normalizeMigrationFormat(options.format)
	if err != nil {
		return err
	}
	inputPath := specFile
	if len(args) == 1 {
		inputPath = args[0]
	}
	inputPath = resolvePathFromWorkDir(wd, inputPath)

	var session *migrationOutputSession
	var reportTarget, specTarget, inputTarget string
	if options.inPlace || migrationNeedsOutputSession(options.outputPath, options.specOutput) {
		if session, err = openMigrationOutputSession(wd); err != nil {
			return err
		}
		defer func() { returnErr = errors.Join(returnErr, session.Close()) }()
		if reportTarget, specTarget, err = session.prepareTargets(inputPath, options.outputPath, options.specOutput, options.force); err != nil {
			return err
		}
	}
	var raw []byte
	if options.inPlace {
		if inputTarget = session.portableTarget(inputPath); inputTarget == "" {
			return fmt.Errorf("--in-place requires the StackSpec %s beneath the working directory", inputPath)
		}
		if raw, _, err = session.transaction.ReadStable(inputTarget); err != nil {
			return fmt.Errorf("read held StackSpec %s: %w", inputTarget, err)
		}
		if len(raw) > maxMigrationInputBytes {
			return fmt.Errorf("StackSpec %s exceeds the %d byte migration limit", inputPath, maxMigrationInputBytes)
		}
	} else if raw, err = readMigrationInput(inputPath); err != nil {
		return err
	}

	migrated, err := stackspecmigration.MigrateBootstrapLevel(raw)
	if err != nil {
		return err
	}
	document, err := json.Marshal(migrated.Spec)
	if err != nil {
		return fmt.Errorf("encode migrated StackSpec: %w", err)
	}
	service, err := architecturev2.NewEmbeddedService(architecturev2.StackKitsV2Contract(version))
	if err != nil {
		return fmt.Errorf("initialize embedded Architecture v2 authority for the bootstrap-level migration: %w", err)
	}
	validation, err := service.ValidateStackSpec(document)
	if err != nil {
		return fmt.Errorf("the migrated StackSpec does not pass the embedded authority: %w", err)
	}
	var canonical map[string]any
	if err := json.Unmarshal(validation.CanonicalStackSpec, &canonical); err != nil {
		return fmt.Errorf("decode canonical migrated StackSpec: %w", err)
	}
	if len(migrated.SignInPolicies) > 0 {
		_, _ = fmt.Fprintf(cmd.ErrOrStderr(), "Access policies moved from privilege identity to sign-in: %s\n", strings.Join(migrated.SignInPolicies, ", "))
	}
	sourceDigest := sha256.Sum256(raw)
	result := bootstrapLevelMigrationResult{
		APIVersion: bootstrapLevelMigrationAPIVersion,
		Kind:       bootstrapLevelMigrationKind,
		Status:     migrated.Status,
		Source: migrationResultSource{
			Ref:             portableMigrationSourceRef(wd, inputPath),
			Classification:  stackspecmigration.SourceVersion(fmt.Sprint(migrated.Spec["apiVersion"])),
			SHA256:          "sha256:" + hex.EncodeToString(sourceDigest[:]),
			UnknownV1Fields: []string{},
		},
		InstallMode:                migrated.InstallMode,
		PreviousApplicationDefault: migrated.PreviousApplicationDefault,
		BootstrapLevel:             migrated.BootstrapLevel,
		BootstrapLevelSource:       migrated.BootstrapLevelSource,
		CanonicalStackSpec:         canonical,
		CanonicalStackSpecSHA256:   validation.SpecHash,
		InPlace:                    options.inPlace && migrated.Status == stackspecmigration.BootstrapLevelMigrationStatusMigrated,
		NextSteps:                  []string{"stackkit generate", "stackkit plan", "stackkit apply"},
	}
	canonicalBytes := append(append([]byte(nil), validation.CanonicalStackSpec...), '\n')
	if result.InPlace {
		backup := path.Join(bootstrapLevelMigrationBackupDir, path.Base(inputTarget)+"."+hex.EncodeToString(sourceDigest[:6])+".pre-bootstrap-level")
		if err := session.transaction.MkdirAll(bootstrapLevelMigrationBackupDir, 0o750); err != nil {
			return fmt.Errorf("create migration backup directory: %w", err)
		}
		if exists, _, err := session.transaction.Exists(backup); err != nil {
			return fmt.Errorf("inspect migration backup %s: %w", backup, err)
		} else if !exists {
			if err := session.write(nil, backup, raw, false, "StackSpec backup snapshot"); err != nil {
				return err
			}
		}
		result.Backup = backup
	}

	encoded, err := encodeBootstrapLevelMigrationResult(result, format)
	if err != nil {
		return err
	}
	if err := session.write(cmd.OutOrStdout(), reportTarget, encoded, options.force, "migration result"); err != nil {
		return err
	}
	if specTarget != "" {
		if err := session.write(nil, specTarget, canonicalBytes, false, "canonical StackSpec v2"); err != nil {
			return err
		}
	}
	if result.InPlace {
		// The backup snapshot is durable before the atomic replacement.
		if err := session.write(nil, inputTarget, canonicalBytes, true, "migrated StackSpec"); err != nil {
			return err
		}
	}
	return nil
}

func encodeBootstrapLevelMigrationResult(result bootstrapLevelMigrationResult, format string) ([]byte, error) {
	if format == "yaml" {
		return encodeMigrationYAML(result)
	}
	data, err := json.MarshalIndent(result, "", "  ")
	if err != nil {
		return nil, fmt.Errorf("encode bootstrap-level migration result: %w", err)
	}
	return append(data, '\n'), nil
}
