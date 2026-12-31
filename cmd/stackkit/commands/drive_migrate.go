package commands

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/kombifyio/stackkits/internal/hostdrive"
	"github.com/spf13/cobra"
)

type driveRecoveryOptions struct {
	file, sourceUUID, device, physicalID, testedAt string
	verified                                       bool
}

func addDriveMigrationCommands(group *cobra.Command, asJSON *bool) {
	var recovery driveRecoveryOptions
	migrate := &cobra.Command{
		Use: "migrate <binding-key> <dest-drive>", Args: cobra.ExactArgs(2),
		Short: "Copy a binding to a mounted replacement drive and retain the source",
		Long: `Choose a key from drive bindings list and a mounted drive from drive list.
Stop application writers first. Supply a recovery point tested within 45 days
on a third physical disk, using either the recovery flags or --recovery-file.
The trusted read-only checker runs as root with the data folder as its only
argument, before and after the switch. On interruption, drive bindings list
--json shows the migration ID for drive migrate-rollback.`,
	}
	flags := migrate.Flags()
	flags.StringVar(&recovery.sourceUUID, "recovery-source-uuid", "", "Source filesystem UUID covered by the recovery point")
	flags.StringVar(&recovery.device, "recovery-device", "", "Whole disk device of the backup, e.g. /dev/sdc")
	flags.StringVar(&recovery.physicalID, "recovery-physical-id", "", "Backup disk physical ID as reported by drive list --json")
	flags.StringVar(&recovery.testedAt, "recovery-tested-at", "", "Successful recovery test time (RFC3339)")
	flags.BoolVar(&recovery.verified, "recovery-verified", false, "Confirm the recovery test and the backup disk's physical independence")
	flags.StringVar(&recovery.file, "recovery-file", "", "Recovery evidence JSON with sourceUUID, physical, testedAt and verified")

	rollback := &cobra.Command{
		Use: "migrate-rollback <migration-id>", Args: cobra.ExactArgs(1),
		Short: "Return a migrated binding to its original drive after checking the data",
	}
	release := &cobra.Command{
		Use: "migrate-release <migration-id>", Args: cobra.ExactArgs(1),
		Short: "Retire rollback without erasing the original drive",
	}
	for _, command := range []*cobra.Command{migrate, rollback, release} {
		var approved bool
		var checker string
		command.Annotations = map[string]string{noDeployObservabilityAnnotation: "true"}
		command.Flags().BoolVar(&approved, "owner-approve", false, "Approve this drive operation")
		if command != release {
			command.Flags().StringVar(&checker, "check", "", "Absolute path to a trusted read-only executable run as root with the data folder as its only argument")
		}
		command.RunE = func(cmd *cobra.Command, args []string) error {
			if !approved {
				return driveCommandError(cmd, *asJSON, fmt.Errorf("drive %s requires --owner-approve", cmd.Name()))
			}
			if err := requireDriveAccess(); err != nil {
				return driveCommandError(cmd, *asJSON, err)
			}
			if cmd == release {
				if err := hostdrive.ReleaseMigrationSource(getWorkDir(), args[0], approved); err != nil {
					return driveCommandError(cmd, *asJSON, err)
				}
				return writeDriveMigration(cmd, *asJSON, driveMigrationResult{
					ID: args[0], Stage: hostdrive.StageSourceReleased,
					Message: "Rollback is retired. Data on the old disk was not erased.",
				})
			}
			check, err := driveMigrationCheck(cmd, checker)
			if err != nil {
				return driveCommandError(cmd, *asJSON, err)
			}
			var result driveMigrationResult
			if cmd == rollback {
				result, err = rollbackDriveMigration(cmd, args[0], check)
			} else {
				result, err = migrateDriveBinding(cmd, args[0], args[1], approved, recovery, check)
			}
			if err != nil {
				return driveCommandError(cmd, *asJSON, err)
			}
			return writeDriveMigration(cmd, *asJSON, result)
		}
		group.AddCommand(command)
	}
}

func driveMigrationCheck(cmd *cobra.Command, checker string) (func(string) error, error) {
	if !filepath.IsAbs(checker) {
		return nil, errors.New("--check requires an absolute executable path")
	}
	info, err := os.Stat(checker)
	if err != nil {
		return nil, fmt.Errorf("--check: %w", err)
	}
	if !info.Mode().IsRegular() {
		return nil, errors.New("--check must name a regular executable file")
	}
	if _, err := exec.LookPath(checker); err != nil {
		return nil, fmt.Errorf("--check: %w", err)
	}
	return func(folder string) error {
		program := exec.CommandContext(cmd.Context(), checker, folder) // #nosec G204 -- explicit local root CLI argument, no shell.
		program.Stdout, program.Stderr = cmd.ErrOrStderr(), cmd.ErrOrStderr()
		return program.Run()
	}, nil
}

func (o driveRecoveryOptions) evidence(cmd *cobra.Command) (hostdrive.RecoveryPointEvidence, error) {
	var e hostdrive.RecoveryPointEvidence
	if cmd.Flags().Changed("recovery-file") {
		for _, flag := range []string{"recovery-source-uuid", "recovery-device", "recovery-physical-id", "recovery-tested-at", "recovery-verified"} {
			if cmd.Flags().Changed(flag) {
				return e, errors.New("use --recovery-file or individual recovery flags, not both")
			}
		}
		raw, err := os.ReadFile(o.file)
		if err != nil {
			return e, err
		}
		if err := json.Unmarshal(raw, &e); err != nil {
			return e, fmt.Errorf("--recovery-file: %w", err)
		}
	} else {
		if !o.verified {
			return e, hostdrive.ErrRecoveryRequired
		}
		tested, err := time.Parse(time.RFC3339, o.testedAt)
		if err != nil {
			return e, fmt.Errorf("--recovery-tested-at: %w", err)
		}
		e = hostdrive.RecoveryPointEvidence{
			SourceUUID: o.sourceUUID, TestedAt: tested, Verified: o.verified,
			Physical: hostdrive.Physical{Device: o.device, ID: o.physicalID, IndependenceProven: o.verified},
		}
	}
	p := e.Physical
	if !e.Verified || e.SourceUUID == "" || e.TestedAt.IsZero() || !p.IndependenceProven || p.Virtual ||
		p.ID == "" || strings.TrimSpace(p.ID) != p.ID || filepath.Dir(p.Device) != "/dev" || filepath.Clean(p.Device) != p.Device {
		return e, hostdrive.ErrRecoveryRequired
	}
	return e, nil
}

type driveMigrationResult struct {
	ID             string                   `json:"id"`
	Stage          hostdrive.MigrationStage `json:"stage"`
	ActivePath     string                   `json:"activePath,omitempty"`
	CleanupPending bool                     `json:"cleanupPending"`
	Message        string                   `json:"message"`
}

func migrateDriveBinding(cmd *cobra.Command, key, destination string, approved bool, recovery driveRecoveryOptions, check func(string) error) (driveMigrationResult, error) {
	var result driveMigrationResult
	proof, err := recovery.evidence(cmd)
	if err != nil {
		return result, err
	}
	ctx, workspace := cmd.Context(), getWorkDir()
	records, err := hostdrive.LoadBindings(workspace)
	if err != nil {
		return result, err
	}
	source, ok := records[key]
	if !ok || key != source.App+"/"+source.Component+"/"+string(source.Class) {
		return result, fmt.Errorf("unknown or inconsistent binding %q; see stackkit drive bindings list", key)
	}
	inventory, err := hostdrive.Observe(ctx, protectedDrivePaths()...)
	if err != nil {
		return result, err
	}
	dest, err := hostdrive.Find(inventory.Drives, destination)
	if err != nil {
		return result, err
	}
	m, err := hostdrive.MigrateBinding(ctx, workspace, hostdrive.MigrationRequest{
		OwnerApproved: approved, Source: source.Binding, Destination: dest.Confirmation(),
		Recovery: proof, VerifyDestination: check,
	}, hostdrive.BindingHost{}, hostdrive.DockerWriters())
	if err != nil {
		if m.Stage != "" {
			return result, fmt.Errorf("migration %s interrupted; inspect stackkit drive bindings list --json before drive migrate-rollback: %w", m.ID, err)
		}
		return result, err
	}
	return driveMigrationResult{
		ID: m.ID, Stage: m.Stage, ActivePath: m.Destination.Path,
		Message: fmt.Sprintf("The old source remains intact and reserved for rollback until stackkit drive migrate-release %s --owner-approve.", m.ID),
	}, nil
}

func rollbackDriveMigration(cmd *cobra.Command, id string, check func(string) error) (driveMigrationResult, error) {
	var result driveMigrationResult
	workspace := getWorkDir()
	if err := hostdrive.RollbackMigration(cmd.Context(), workspace, id, hostdrive.BindingHost{}, hostdrive.DockerWriters(), check); err != nil {
		return result, err
	}
	// Only the persisted journal knows whether pre-cutover cleanup succeeded.
	records, err := hostdrive.LoadBindings(workspace)
	if err != nil {
		return result, fmt.Errorf("rollback completed but could not read the binding: %w", err)
	}
	for _, record := range records {
		if m := record.Migration; m != nil && m.ID == id && m.Stage == hostdrive.StageRolledBack {
			result = driveMigrationResult{ID: id, Stage: m.Stage, ActivePath: record.Path, CleanupPending: m.CleanupPending, Message: "The original source is active."}
			if m.CleanupPending {
				result.Message += " Cleanup of the staged replacement is pending."
			}
			return result, nil
		}
	}
	return result, errors.New("rollback completed but the migration record has changed")
}

func writeDriveMigration(cmd *cobra.Command, asJSON bool, result driveMigrationResult) error {
	if asJSON {
		return writeCommandResult(cmd, cmd.CommandPath(), result)
	}
	out := cmd.OutOrStdout()
	_, _ = fmt.Fprintf(out, "Migration %s: %s\n", result.ID, result.Stage)
	if result.ActivePath != "" {
		_, _ = fmt.Fprintln(out, "Active folder:", result.ActivePath)
	}
	_, err := fmt.Fprintln(out, result.Message)
	return err
}
