package commands

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/kombifyio/stackkits/internal/actionableerror"
	"github.com/kombifyio/stackkits/internal/backuplifecycle"
	"github.com/kombifyio/stackkits/internal/hostdrive"
	"github.com/kombifyio/stackkits/internal/lifecyclemutation"
	"github.com/spf13/cobra"
)

type driveRecoveryOptions struct {
	file, sourceUUID, device, physicalID, testedAt string
	verified                                       bool
}

func addDriveMigrationCommands(group *cobra.Command, asJSON *bool) {
	var recovery driveRecoveryOptions
	var preview bool
	var serverSource string
	migrate := &cobra.Command{
		Use: "migrate <binding-key> <dest-drive|server>", Args: cobra.ExactArgs(2),
		Short: "Move a library or replace a drive and retain the source",
		Long: `Choose a binding key and a mounted drive, or explicitly choose server
to stage on the system disk under the workspace. A plan-owned library needs
--server-source and a key of the form app/component/class. Preview reports
the source filesystem UUID and estimates the pause including verification.
Supply a recovery point tested within 45 days on a third physical disk.
For running containers --rebind must idempotently retarget stopped containers
without starting them. It receives the old path, new path and container names.
The trusted read-only checker runs as root before and after the switch.
After interruption see drive bindings list --json and use migrate-recover
or migrate-rollback with the migration ID. JSON progress goes to stderr.`,
	}
	flags := migrate.Flags()
	flags.BoolVar(&preview, "preview", false, "Measure a library move without changing anything")
	flags.StringVar(&serverSource, "server-source", "", "Absolute folder of an existing server library without a recorded path")
	flags.StringVar(&recovery.sourceUUID, "recovery-source-uuid", "", "Source filesystem UUID covered by the recovery point")
	flags.StringVar(&recovery.device, "recovery-device", "", "Whole disk device of the backup, e.g. /dev/sdc")
	flags.StringVar(&recovery.physicalID, "recovery-physical-id", "", "Backup disk physical ID as reported by drive list --json")
	flags.StringVar(&recovery.testedAt, "recovery-tested-at", "", "Successful recovery test time (RFC3339)")
	flags.BoolVar(&recovery.verified, "recovery-verified", false, "Confirm the recovery test and the backup disk's physical independence")
	flags.StringVar(&recovery.file, "recovery-file", "", "Recovery evidence JSON with sourceUUID, physical, testedAt and verified")

	resume := &cobra.Command{Use: "migrate-recover <migration-id>", Args: cobra.ExactArgs(1), Short: "Resume a journalled library move on its recorded disks"}
	rollback := &cobra.Command{
		Use: "migrate-rollback <migration-id>", Args: cobra.ExactArgs(1),
		Short: "Return a migrated binding to its original drive after checking the data",
	}
	release := &cobra.Command{
		Use: "migrate-release <migration-id>", Args: cobra.ExactArgs(1),
		Short: "Retire rollback without erasing the original drive",
	}
	for _, command := range []*cobra.Command{migrate, resume, rollback, release} {
		var approved bool
		var checker, rebind string
		command.Annotations = map[string]string{noDeployObservabilityAnnotation: "true"}
		command.Flags().BoolVar(&approved, "owner-approve", false, "Approve this drive operation")
		if command != release {
			command.Flags().StringVar(&rebind, "rebind", "", "Trusted absolute executable to retarget stopped writers (from, to, names...)")
			command.Flags().StringVar(&checker, "check", "", "Absolute path to a trusted read-only executable run as root with the data folder as its only argument")
		}
		command.RunE = func(cmd *cobra.Command, args []string) error {
			if !approved && !(cmd == migrate && preview) {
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
			var req hostdrive.MigrationRequest
			var err error
			if cmd == migrate {
				req, err = driveMigrationRequest(cmd, args[0], args[1], serverSource)
				if err != nil {
					return driveCommandError(cmd, *asJSON, err)
				}
				if preview {
					return previewDriveMigration(cmd, *asJSON, req)
				}
				req.Recovery, err = recovery.evidence(cmd)
				if err != nil {
					return driveCommandError(cmd, *asJSON, err)
				}
			}
			check, err := driveMigrationCheck(cmd, checker)
			if err != nil {
				return driveCommandError(cmd, *asJSON, err)
			}
			docker := migrationDocker{hostdrive.MigrationDockerWriters()}
			var control hostdrive.WriterControl = docker
			if rebind != "" {
				if !filepath.IsAbs(rebind) {
					return driveCommandError(cmd, *asJSON, errors.New("--rebind requires an absolute executable path"))
				}
				if _, err := exec.LookPath(rebind); err != nil {
					return driveCommandError(cmd, *asJSON, err)
				}
				control = migrationRebinder{docker, rebind}
			}
			if *asJSON {
				encoder := json.NewEncoder(cmd.ErrOrStderr())
				req.Progress = func(p hostdrive.MigrationProgress) { _ = encoder.Encode(p) }
			}
			var result driveMigrationResult
			var m hostdrive.Migration
			switch cmd {
			case rollback:
				result, err = rollbackDriveMigration(cmd, args[0], control, check)
			case resume:
				m, err = hostdrive.RecoverLibraryMove(cmd.Context(), getWorkDir(), args[0], migrationHost(), control, check, req.Progress)
			default:
				req.OwnerApproved, req.VerifyDestination = approved, check
				m, err = hostdrive.MigrateBinding(cmd.Context(), getWorkDir(), req, migrationHost(), control)
			}
			if err != nil {
				if errors.Is(err, hostdrive.ErrBackupOrRestoreRunning) {
					err = migrationBusy{err}
				}
				if m.Stage != "" {
					err = fmt.Errorf("migration %s interrupted at %s; inspect drive bindings list --json before migrate-recover or migrate-rollback: %w", m.ID, m.Stage, err)
				}
				return driveCommandError(cmd, *asJSON, err)
			}
			if cmd != rollback {
				result = driveMigrationResult{ID: m.ID, Stage: m.Stage, ActivePath: m.Destination.Path, SHA256: m.SHA256, FileCount: m.FileCount, SourceBytes: m.SourceBytes,
					Message: fmt.Sprintf("The old source remains intact and reserved for rollback until stackkit drive migrate-release %s --owner-approve.", m.ID)}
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
	SHA256         string                   `json:"sha256,omitempty"`
	FileCount      int64                    `json:"fileCount"`
	SourceBytes    int64                    `json:"sourceBytes"`
	ID             string                   `json:"id"`
	Stage          hostdrive.MigrationStage `json:"stage"`
	ActivePath     string                   `json:"activePath,omitempty"`
	CleanupPending bool                     `json:"cleanupPending"`
	Message        string                   `json:"message"`
}

type migrationBusy struct{ error }

func (migrationBusy) ActionableError() actionableerror.Contract {
	return actionableerror.New("stackkit_command_failed", "backup_or_restore_running", hostdrive.ErrBackupOrRestoreRunning.Error(), []string{"Wait for the current backup or restore to finish, then retry the move."}, true)
}

type migrationDocker struct{ hostdrive.WriterControl }

func (migrationDocker) RequireIdle(workspace string) error {
	return lifecyclemutation.RequireIdle(workspace)
}

type migrationRebinder struct {
	migrationDocker
	executable string
}

func (r migrationRebinder) Rebind(ctx context.Context, writers []hostdrive.FencedWriter, from, to hostdrive.Binding) error {
	args := []string{from.Path, to.Path}
	for _, w := range writers {
		args = append(args, w.Name)
	}
	if err := exec.CommandContext(ctx, r.executable, args...).Run(); err != nil {
		return fmt.Errorf("retarget stopped writers: %w", err)
	}
	// A successful script exit alone cannot authorize starting a container
	// that still has the old bind mount.
	for _, w := range writers {
		raw, err := exec.CommandContext(ctx, "docker", "inspect", "--format", "{{json .Mounts}}", w.Name).Output()
		if err != nil {
			return err
		}
		var mounts []struct{ Source string }
		if err := json.Unmarshal(raw, &mounts); err != nil {
			return err
		}
		bound := false
		for _, mount := range mounts {
			src := filepath.Clean(mount.Source)
			if strings.HasPrefix(src+"/", from.Path+"/") || strings.HasPrefix(from.Path+"/", src+"/") {
				return hostdrive.ErrChanged
			}
			bound = bound || strings.HasPrefix(src+"/", to.Path+"/")
		}
		if !bound {
			return fmt.Errorf("%s is not bound to the selected library", w.Name)
		}
	}
	return nil
}

func migrationHost() hostdrive.BindingHost {
	return hostdrive.BindingHost{Detect: func(ctx context.Context, _ ...string) ([]hostdrive.Drive, error) {
		return hostdrive.MigrationDrives(ctx, protectedDrivePaths()...)
	}}
}

func driveMigrationRequest(cmd *cobra.Command, key, destination, serverSource string) (hostdrive.MigrationRequest, error) {
	var req hostdrive.MigrationRequest
	records, err := hostdrive.LoadBindings(getWorkDir())
	if err != nil {
		return req, err
	}
	source, ok := records[key]
	if serverSource != "" {
		parts := strings.Split(key, "/")
		if len(parts) != 3 || !filepath.IsAbs(serverSource) || ok && (source.VolumeID != hostdrive.VolumeServer || source.Path != "") {
			return req, errors.New("--server-source needs app/component/class, an absolute folder and no other recorded location")
		}
		source.Binding = hostdrive.Binding{App: parts[0], Component: parts[1], Class: hostdrive.DataClass(parts[2]), State: hostdrive.BindingKept, VolumeID: hostdrive.VolumeServer, Path: serverSource}
	} else if !ok || key != source.App+"/"+source.Component+"/"+string(source.Class) {
		return req, fmt.Errorf("unknown or inconsistent binding %q; see stackkit drive bindings list", key)
	}
	req.Source = source.Binding
	if destination == hostdrive.VolumeServer {
		req.Destination.UUID = hostdrive.VolumeServer
	} else {
		drives, err := migrationHost().Detect(cmd.Context())
		if err != nil {
			return req, err
		}
		dest, err := hostdrive.Find(drives, destination)
		if err != nil {
			return req, err
		}
		if dest.ID == hostdrive.VolumeServer {
			return req, errors.New("choose server explicitly for the system disk")
		}
		req.Destination = dest.Confirmation()
	}
	return req, nil
}

func previewDriveMigration(cmd *cobra.Command, asJSON bool, req hostdrive.MigrationRequest) error {
	p, err := hostdrive.PreviewLibraryMove(cmd.Context(), getWorkDir(), req, migrationHost())
	if err != nil {
		return driveCommandError(cmd, asJSON, err)
	}
	if !p.BackupOrRestoreRunning {
		_, active, err := lifecyclemutation.ActiveRecord(getWorkDir())
		if err != nil {
			return driveCommandError(cmd, asJSON, err)
		}
		p.BackupOrRestoreRunning = active
		if err := backuplifecycle.RequireSettledRuntimeControls(getWorkDir(), ""); err != nil {
			// A pending hold is a preview result. Re-read all authenticated
			// snapshot journals to distinguish a hold from unreadable evidence.
			if _, _, readErr := backuplifecycle.FindInterruptedSnapshot(getWorkDir(), ""); readErr != nil {
				return driveCommandError(cmd, asJSON, readErr)
			}
			p.BackupOrRestoreRunning = true
		}
	}
	if asJSON {
		return writeCommandResult(cmd, cmd.CommandPath(), p)
	}
	_, err = fmt.Fprintf(cmd.OutOrStdout(), "Source %s: %d files, %d bytes\nDestination: %d bytes free, %d reserved, has room: %t\nBackup or restore busy: %t\nEstimated pause: %d s (%.0f%% changed, %d MiB/s including verification; checker time extra)\n", p.SourceUUID, p.FileCount, p.SourceBytes, p.FreeBytes, p.ReserveBytes, p.HasRoom, p.BackupOrRestoreRunning, p.EstimatedPauseSeconds, 100*p.AssumedDeltaFraction, p.AssumedBytesPerSecond>>20)
	return err
}

func rollbackDriveMigration(cmd *cobra.Command, id string, control hostdrive.WriterControl, check func(string) error) (driveMigrationResult, error) {
	var result driveMigrationResult
	workspace := getWorkDir()
	if err := hostdrive.RollbackMigration(cmd.Context(), workspace, id, migrationHost(), control, check); err != nil {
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
