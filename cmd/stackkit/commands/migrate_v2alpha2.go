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
	v2Alpha2MigrationAPIVersion = "stackkit.v2alpha2-migration/v1"
	v2Alpha2MigrationKind       = "StackSpecV2Alpha2Migration"
)

type v2Alpha2ReissuedExternalBindingSummary struct {
	Kind          string `json:"kind" yaml:"kind"`
	SiteRef       string `json:"siteRef,omitempty" yaml:"siteRef,omitempty"`
	CapabilityRef string `json:"capabilityRef" yaml:"capabilityRef"`
	PreviousHash  string `json:"previousHash" yaml:"previousHash"`
	BindingRef    string `json:"bindingRef,omitempty" yaml:"bindingRef,omitempty"`
	BindingHash   string `json:"bindingHash,omitempty" yaml:"bindingHash,omitempty"`
}

// v2Alpha2MigrationResult is the secret-free, machine-readable result of
// `stackkit migrate --to-v2alpha2`.
type v2Alpha2MigrationResult struct {
	APIVersion                 string                                   `json:"apiVersion" yaml:"apiVersion"`
	Kind                       string                                   `json:"kind" yaml:"kind"`
	Status                     string                                   `json:"status" yaml:"status"`
	Source                     migrationResultSource                    `json:"source" yaml:"source"`
	KitProfile                 string                                   `json:"kitProfile" yaml:"kitProfile"`
	SourceAPIVersion           string                                   `json:"sourceAPIVersion" yaml:"sourceAPIVersion"`
	TargetAPIVersion           string                                   `json:"targetAPIVersion" yaml:"targetAPIVersion"`
	PreviousComputeTier        string                                   `json:"previousComputeTier,omitempty" yaml:"previousComputeTier,omitempty"`
	PlatformManagementChanged  bool                                     `json:"platformManagementChanged,omitempty" yaml:"platformManagementChanged,omitempty"`
	PreviousPlatformManagement string                                   `json:"previousPlatformManagement,omitempty" yaml:"previousPlatformManagement,omitempty"`
	PlatformManagement         string                                   `json:"platformManagement,omitempty" yaml:"platformManagement,omitempty"`
	MaterializedWorkloads      []string                                 `json:"materializedWorkloads" yaml:"materializedWorkloads"`
	SubstitutedWorkloads       map[string]string                        `json:"substitutedWorkloads,omitempty" yaml:"substitutedWorkloads,omitempty"`
	MaterializedModuleProfiles map[string]string                        `json:"materializedModuleProfiles" yaml:"materializedModuleProfiles"`
	SourcePlanHash             string                                   `json:"sourcePlanHash,omitempty" yaml:"sourcePlanHash,omitempty"`
	MigratedPlanHash           string                                   `json:"migratedPlanHash,omitempty" yaml:"migratedPlanHash,omitempty"`
	CanonicalStackSpec         map[string]any                           `json:"canonicalStackSpec" yaml:"canonicalStackSpec"`
	CanonicalStackSpecSHA256   string                                   `json:"canonicalStackSpecSHA256" yaml:"canonicalStackSpecSHA256"`
	ReissuedExternalBindings   []v2Alpha2ReissuedExternalBindingSummary `json:"reissuedExternalBindings,omitempty" yaml:"reissuedExternalBindings,omitempty"`
	ReissuedInventory          map[string]any                           `json:"reissuedInventory,omitempty" yaml:"reissuedInventory,omitempty"`
	InventoryUpdated           bool                                     `json:"inventoryUpdated,omitempty" yaml:"inventoryUpdated,omitempty"`
	InventoryPath              string                                   `json:"inventoryPath,omitempty" yaml:"inventoryPath,omitempty"`
	InventoryBackup            string                                   `json:"inventoryBackup,omitempty" yaml:"inventoryBackup,omitempty"`
	DryRun                     bool                                     `json:"dryRun" yaml:"dryRun"`
	InPlace                    bool                                     `json:"inPlace" yaml:"inPlace"`
	Backup                     string                                   `json:"backup,omitempty" yaml:"backup,omitempty"`
	NextSteps                  []string                                 `json:"nextSteps" yaml:"nextSteps"`
}

// runMigrateToV2Alpha2 runs the fail-closed stackkit/v2alpha1 -> stackkit/v2alpha2
// migration. With --dry-run (or without --in-place, --output, and --spec-output)
// it performs full CUE validation and plan-equivalence verification without
// mutating disk. With --in-place it auto-discovers the workspace's stored
// Inventory when --inventory is omitted, snapshots the original spec (and
// Inventory if external bindings are re-issued) under
// .stackkit/migration-backups, and atomically replaces them under the idle
// lifecycle mutation lock.
func runMigrateToV2Alpha2(cmd *cobra.Command, args []string, options *migrateCLIOptions, wd string) error {
	needsDiskWrite := !options.dryRun && (options.inPlace || migrationNeedsOutputSession(options.outputPath, options.specOutput))
	if !needsDiskWrite {
		return runMigrateToV2Alpha2Locked(cmd, args, options, wd)
	}
	return lifecyclemutation.WithIdleMutation(wd, lifecyclemutation.JoinRequest{}, func() error {
		return runMigrateToV2Alpha2Locked(cmd, args, options, wd)
	})
}

func runMigrateToV2Alpha2Locked(cmd *cobra.Command, args []string, options *migrateCLIOptions, wd string) (returnErr error) {
	format, err := normalizeMigrationFormat(options.format)
	if err != nil {
		return err
	}
	inputPath := specFile
	if len(args) == 1 {
		inputPath = args[0]
	}
	inputPath = resolvePathFromWorkDir(wd, inputPath)

	writeToDisk := !options.dryRun && (options.inPlace || migrationNeedsOutputSession(options.outputPath, options.specOutput))
	var session *migrationOutputSession
	var reportTarget, specTarget, inputTarget string
	if writeToDisk {
		if session, err = openMigrationOutputSession(wd); err != nil {
			return err
		}
		defer func() { returnErr = errors.Join(returnErr, session.Close()) }()
		if reportTarget, specTarget, err = session.prepareTargets(inputPath, options.outputPath, options.specOutput, options.force); err != nil {
			return err
		}
	}

	var raw []byte
	if !options.dryRun && options.inPlace {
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

	// Load explicit --inventory, or automatically discover the workspace's stored
	// Inventory when --in-place is requested so real host capacity and issued
	// external bindings are verified and carried over without bricking the home.
	var inventory []byte
	var inventoryPath, inventoryTarget string
	if strings.TrimSpace(options.inventoryPath) != "" {
		inventoryPath = resolvePathFromWorkDir(wd, options.inventoryPath)
		if session != nil {
			inventoryTarget = session.portableTarget(inventoryPath)
		}
		if inventoryTarget != "" {
			if inventory, _, err = session.transaction.ReadStable(inventoryTarget); err != nil {
				return fmt.Errorf("read held Inventory %s: %w", inventoryTarget, err)
			}
			if len(inventory) > maxMigrationInputBytes {
				return fmt.Errorf("Inventory %s exceeds the %d byte migration limit", inventoryPath, maxMigrationInputBytes)
			}
		} else if inventory, err = readMigrationFile(inventoryPath, "Inventory"); err != nil {
			return err
		}
	} else if options.inPlace {
		discoveredData, discoveredPath, locateErr := locateArchitectureV2Inventory(wd, "")
		if locateErr != nil {
			return locateErr
		}
		if discoveredPath != "" {
			inventoryPath = discoveredPath
			if session != nil {
				inventoryTarget = session.portableTarget(discoveredPath)
				if inventoryTarget == "" {
					return fmt.Errorf("discovered Inventory %s is outside the held working directory", discoveredPath)
				}
				if inventory, _, err = session.transaction.ReadStable(inventoryTarget); err != nil {
					return fmt.Errorf("read held Inventory %s: %w", inventoryTarget, err)
				}
				if len(inventory) > maxMigrationInputBytes {
					return fmt.Errorf("Inventory %s exceeds the %d byte migration limit", discoveredPath, maxMigrationInputBytes)
				}
			} else {
				if len(discoveredData) > maxMigrationInputBytes {
					return fmt.Errorf("Inventory %s exceeds the %d byte migration limit", discoveredPath, maxMigrationInputBytes)
				}
				inventory = discoveredData
			}
		}
	}

	service, err := architecturev2.NewEmbeddedService(architecturev2.StackKitsV2Contract(version))
	if err != nil {
		return fmt.Errorf("initialize embedded Architecture v2 authority for v2alpha2 migration: %w", err)
	}
	migrated, err := service.MigrateToV2Alpha2(architecturev2.MigrateToV2Alpha2Input{
		StackSpec: raw,
		Inventory: inventory,
	})
	if err != nil {
		return err
	}

	var canonical map[string]any
	if err := json.Unmarshal(migrated.CanonicalStackSpec, &canonical); err != nil {
		return fmt.Errorf("decode canonical migrated StackSpec: %w", err)
	}

	sourceDigest := sha256.Sum256(raw)
	willReplaceInPlace := !options.dryRun && options.inPlace && migrated.Status == architecturev2.V2Alpha2MigrationStatusMigrated
	willUpdateInventory := willReplaceInPlace && len(migrated.ReissuedExternalBindings) > 0
	if willUpdateInventory && inventoryTarget == "" {
		return fmt.Errorf("migrating %s re-issued %d external Inventory binding(s), but Inventory %s is outside the held working directory and cannot be atomically updated with --in-place", inputPath, len(migrated.ReissuedExternalBindings), inventoryPath)
	}

	var reissuedSummary []v2Alpha2ReissuedExternalBindingSummary
	var reissuedInventoryMap map[string]any
	if len(migrated.ReissuedExternalBindings) > 0 {
		reissuedSummary = make([]v2Alpha2ReissuedExternalBindingSummary, 0, len(migrated.ReissuedExternalBindings))
		for _, item := range migrated.ReissuedExternalBindings {
			ref, _ := item.Binding["bindingRef"].(string)
			hash, _ := item.Binding["bindingHash"].(string)
			reissuedSummary = append(reissuedSummary, v2Alpha2ReissuedExternalBindingSummary{
				Kind:          item.Kind,
				SiteRef:       item.SiteRef,
				CapabilityRef: item.CapabilityRef,
				PreviousHash:  item.PreviousHash,
				BindingRef:    ref,
				BindingHash:   hash,
			})
		}
		if len(migrated.ReissuedInventory) > 0 {
			if err := json.Unmarshal(migrated.ReissuedInventory, &reissuedInventoryMap); err != nil {
				return fmt.Errorf("decode re-issued Inventory: %w", err)
			}
		}
	}

	nextSteps := []string{"stackkit validate", "stackkit generate", "stackkit plan", "stackkit apply"}
	if len(reissuedSummary) > 0 && !willUpdateInventory {
		nextSteps = append([]string{"replace the stored Inventory with reissuedInventory before running stackkit validate/generate/plan/apply"}, nextSteps...)
	}

	result := v2Alpha2MigrationResult{
		APIVersion: v2Alpha2MigrationAPIVersion,
		Kind:       v2Alpha2MigrationKind,
		Status:     migrated.Status,
		Source: migrationResultSource{
			Ref:             portableMigrationSourceRef(wd, inputPath),
			Classification:  stackspecmigration.SourceVersion(migrated.SourceAPIVersion),
			SHA256:          "sha256:" + hex.EncodeToString(sourceDigest[:]),
			UnknownV1Fields: []string{},
		},
		KitProfile:                 string(migrated.KitProfile),
		SourceAPIVersion:           migrated.SourceAPIVersion,
		TargetAPIVersion:           migrated.TargetAPIVersion,
		PreviousComputeTier:        migrated.PreviousComputeTier,
		PlatformManagementChanged:  migrated.PlatformManagementChanged,
		PreviousPlatformManagement: migrated.PreviousPlatformManagement,
		PlatformManagement:         migrated.PlatformManagement,
		MaterializedWorkloads:      migrated.MaterializedWorkloads,
		SubstitutedWorkloads:       migrated.SubstitutedWorkloads,
		MaterializedModuleProfiles: migrated.MaterializedModuleProfiles,
		SourcePlanHash:             migrated.SourcePlanHash,
		MigratedPlanHash:           migrated.MigratedPlanHash,
		CanonicalStackSpec:         canonical,
		CanonicalStackSpecSHA256:   migrated.CanonicalStackSpecSHA256,
		ReissuedExternalBindings:   reissuedSummary,
		ReissuedInventory:          reissuedInventoryMap,
		InventoryUpdated:           willUpdateInventory,
		DryRun:                     options.dryRun,
		InPlace:                    willReplaceInPlace,
		NextSteps:                  nextSteps,
	}
	if inventoryPath != "" {
		result.InventoryPath = portableMigrationSourceRef(wd, inventoryPath)
	}
	canonicalBytes := append(append([]byte(nil), migrated.CanonicalStackSpec...), '\n')
	var reissuedInventoryBytes []byte
	if willUpdateInventory {
		reissuedInventoryBytes = append(append([]byte(nil), migrated.ReissuedInventory...), '\n')
	}

	if willReplaceInPlace {
		if err := session.transaction.MkdirAll(bootstrapLevelMigrationBackupDir, 0o750); err != nil {
			return fmt.Errorf("create migration backup directory: %w", err)
		}
		backup := path.Join(bootstrapLevelMigrationBackupDir, path.Base(inputTarget)+"."+hex.EncodeToString(sourceDigest[:6])+".pre-v2alpha2")
		if exists, _, err := session.transaction.Exists(backup); err != nil {
			return fmt.Errorf("inspect migration backup %s: %w", backup, err)
		} else if !exists {
			if err := session.write(nil, backup, raw, false, "StackSpec backup snapshot"); err != nil {
				return err
			}
		}
		result.Backup = backup

		if willUpdateInventory {
			invDigest := sha256.Sum256(inventory)
			invBackup := path.Join(bootstrapLevelMigrationBackupDir, path.Base(inventoryTarget)+"."+hex.EncodeToString(invDigest[:6])+".pre-v2alpha2")
			if exists, _, err := session.transaction.Exists(invBackup); err != nil {
				return fmt.Errorf("inspect Inventory migration backup %s: %w", invBackup, err)
			} else if !exists {
				if err := session.write(nil, invBackup, inventory, false, "Inventory backup snapshot"); err != nil {
					return err
				}
			}
			result.InventoryBackup = invBackup
		}
	}

	encoded, err := encodeV2Alpha2MigrationResult(result, format)
	if err != nil {
		return err
	}
	if options.dryRun {
		if _, err := cmd.OutOrStdout().Write(encoded); err != nil {
			return err
		}
		return nil
	}
	if specTarget != "" {
		if err := session.write(nil, specTarget, canonicalBytes, false, "canonical StackSpec v2"); err != nil {
			return err
		}
	}
	if willReplaceInPlace {
		// Backup snapshots are durable before atomic replacements. Write the
		// migrated StackSpec first so an unwritable spec directory never
		// touches Inventory; if the subsequent Inventory update fails, restore
		// the StackSpec from the held original bytes and report the backup
		// snapshots explicitly.
		if err := session.write(nil, inputTarget, canonicalBytes, true, "migrated StackSpec"); err != nil {
			return fmt.Errorf("%w (Inventory unchanged; backup snapshot at %s)", err, result.Backup)
		}
		if willUpdateInventory {
			if err := session.write(nil, inventoryTarget, reissuedInventoryBytes, true, "reissued Inventory"); err != nil {
				if rollbackErr := session.write(nil, inputTarget, raw, true, "StackSpec rollback"); rollbackErr != nil {
					return fmt.Errorf("%w; failed to restore original StackSpec (%v); restore manually from backups %s and %s", err, rollbackErr, result.Backup, result.InventoryBackup)
				}
				return fmt.Errorf("%w (restored original StackSpec %s; backup snapshots at %s and %s)", err, inputTarget, result.Backup, result.InventoryBackup)
			}
		}
	}
	if err := session.write(cmd.OutOrStdout(), reportTarget, encoded, options.force, "migration result"); err != nil {
		return err
	}
	return nil
}

func encodeV2Alpha2MigrationResult(result v2Alpha2MigrationResult, format string) ([]byte, error) {
	if format == "yaml" {
		return encodeMigrationYAML(result)
	}
	data, err := json.MarshalIndent(result, "", "  ")
	if err != nil {
		return nil, fmt.Errorf("encode v2alpha2 migration result: %w", err)
	}
	return append(data, '\n'), nil
}
