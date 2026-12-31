package commands

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/netip"
	"net/url"
	"os"
	"strings"
	"time"

	"github.com/kombifyio/stackkits/internal/backupcustody"
	"github.com/kombifyio/stackkits/internal/localbackupruntime"
	"github.com/spf13/cobra"
)

func init() {
	group := &cobra.Command{
		Use:   "recovery-key",
		Short: "Check the owner's recovery key against the backup",
		Args:  cobra.NoArgs,
		RunE:  func(cmd *cobra.Command, _ []string) error { return cmd.Help() },
	}
	group.AddCommand(newBackupRecoveryKeyVerifyCommand())
	backupCmd.AddCommand(group)
}

func newBackupRecoveryKeyVerifyCommand() *cobra.Command {
	var approved bool
	var keyFile string
	command := &cobra.Command{
		Use:   "verify",
		Short: "Prove that the separately saved recovery key opens the backup copies",
		Long: `Read the recovery key you saved outside this server and prove that it opens
the backup copies. Until then 'stackkit backup status' does not call any data
protected against the loss of this server.

Type or paste the key, or name a file on another disk with --key-file. A file
on this server's own disk, inside the backup or on the drive with the backup
copies is refused: it would be lost or found together with them. The key is
only used in memory; it is never stored, logged or sent anywhere. A wrong key
changes nothing, and backups keep running.`,
		Example: `  # Enter the saved key
  stackkit backup recovery-key verify --owner-approve

  # Read it from a separate stick
  stackkit backup recovery-key verify --key-file /media/keys/kombify-recovery.txt --owner-approve`,
		Args:        cobra.NoArgs,
		Annotations: map[string]string{noDeployObservabilityAnnotation: "true"},
		RunE: func(cmd *cobra.Command, _ []string) error {
			if !approved {
				return errors.New("backup recovery-key verify requires --owner-approve")
			}
			check, err := verifyOwnerRecoveryKey(cmd, keyFile)
			if err != nil {
				return err
			}
			if backupOutputJSON {
				return writeCommandResult(cmd, cmd.CommandPath(), map[string]any{"verifiedAt": check.VerifiedAt, "setupId": check.SetupID, "readFrom": check.ReadFrom})
			}
			cmd.Println("The saved recovery key opens the backup copies of this server.")
			return nil
		},
	}
	command.Flags().BoolVar(&approved, "owner-approve", false, "Authorize checking the recovery key")
	command.Flags().BoolVar(&backupOutputJSON, "json", false, "Print a JSON result")
	command.Flags().StringVar(&keyFile, "key-file", "", "Read the key from this file on another disk instead of asking for it")
	return command
}

func verifyOwnerRecoveryKey(cmd *cobra.Command, keyFile string) (localbackupruntime.RecoveryKeyCheck, error) {
	workspace, readFrom := getWorkDir(), localbackupruntime.RecoveryKeyEntered
	if keyFile == "-" {
		keyFile = ""
	}
	if keyFile != "" {
		current, err := inspectHomeBackupAuthority(commandContext(cmd), workspace, specFile)
		if err != nil {
			return localbackupruntime.RecoveryKeyCheck{}, err
		}
		if err := localbackupruntime.RequireIndependentRecoveryKeyFile(workspace, current.Policy, keyFile); err != nil {
			return localbackupruntime.RecoveryKeyCheck{}, err
		}
		readFrom = localbackupruntime.RecoveryKeyOtherDisk
	} else if input, ok := cmd.InOrStdin().(*os.File); ok {
		// A redirected file would pass as typed in wherever it lies.
		if info, err := input.Stat(); err == nil && info.Mode().IsRegular() {
			return localbackupruntime.RecoveryKeyCheck{}, errors.New("name the file with --key-file, so its place can be checked")
		}
	}
	secret, err := readRecoverySecret(cmd, keyFile, "Saved recovery key: ")
	if err != nil {
		return localbackupruntime.RecoveryKeyCheck{}, err
	}
	saved, err := parseRecoveryIdentity(secret)
	if err != nil {
		return localbackupruntime.RecoveryKeyCheck{}, err
	}
	return localbackupruntime.CheckOwnerRecoveryKey(workspace, saved, readFrom, time.Now())
}

// inspectRecoveryReceipts never fails the status: without receipts nothing is
// claimed about any kind of data.
func inspectRecoveryReceipts(ctx context.Context, current nativeV2BackupAuthority, offsite *attachedCopyStatus) *localbackupruntime.RecoveryReceipts {
	runtime, err := newNativeV2BackupRuntime(current)
	if err != nil {
		return nil
	}
	receipts, err := runtime.RecoveryReceipts(ctx, localbackupruntime.RecoveryScope{
		Policy: current.Policy, OwnerRef: current.OwnerRef, AuthorityRef: current.AuthorityRef, Lineage: current.Lineage,
		Offsite: offsiteRecord(current.WorkspaceRoot, offsite), LeftOut: current.Unsettled,
	})
	if err != nil {
		return nil
	}
	return &receipts
}

func offsiteRecord(workspace string, status *attachedCopyStatus) *localbackupruntime.OffsiteRecord {
	if status == nil {
		return nil
	}
	record := localbackupruntime.OffsiteRecord{State: status.State, HomeRecordAt: status.HomeRecordAt, KeyAuthority: localbackupruntime.KeyWithTarget, KeyMissing: status.RecoveryKey == offsiteKeyMissing}
	if status.State == offsiteCopySucceeded {
		// Only then the time is the one of the copied backup.
		record.SnapshotAt = status.Time
	}
	if attached, err := backupcustody.LoadAttachedS3Target(workspace); err == nil {
		if attached.OwnerKey || len(attached.Material.Passphrase) == 0 {
			record.KeyAuthority = localbackupruntime.KeyOwnerOnly
		}
		backupcustody.Clear(attached.Material.Passphrase)
		record.Remote = remoteStore(attached.Material.Endpoint)
	}
	for _, photos := range status.Photos {
		record.Photos = append(record.Photos, localbackupruntime.OffsitePhotos{App: photos.App, Component: photos.Component, State: photos.State, CompletedAt: photos.Time})
	}
	return &record
}

// remoteStore reports whether the address of a store is a public one. A private
// address can be another container on this very server.
func remoteStore(endpoint string) bool {
	host := endpoint
	if parsed, err := url.Parse(endpoint); err == nil && parsed.Hostname() != "" {
		host = parsed.Hostname()
	} else if name, _, err := net.SplitHostPort(endpoint); err == nil {
		host = name
	}
	host = strings.ToLower(strings.Trim(host, "[]."))
	if address, err := netip.ParseAddr(host); err == nil {
		address = address.Unmap()
		return address.IsGlobalUnicast() && !address.IsPrivate()
	}
	if !strings.Contains(host, ".") {
		return false
	}
	for _, suffix := range []string{".local", ".lan", ".home", ".internal", ".localhost", ".home.arpa", ".localdomain", ".test", ".fritz.box"} {
		if strings.HasSuffix(host, suffix) {
			return false
		}
	}
	return true
}

func printRecoveryReceipts(out io.Writer, receipts *localbackupruntime.RecoveryReceipts) error {
	if receipts == nil {
		return nil
	}
	lines := []string{"What each kind of data can be restored from:"}
	for _, class := range receipts.Classes {
		if class.Coverage == "not-present" {
			continue
		}
		line := fmt.Sprintf("  %s: %s", class.Class, class.Coverage)
		if class.LatestBackup.State != "not-applicable" {
			line += "; latest backup " + stateAt(class.LatestBackup.State, class.LatestBackup.At)
			line += "; last tested " + stateAt(class.LastTested.State, class.LastTested.PointAt)
		}
		if points := class.Points; points != nil {
			line += fmt.Sprintf("; points %d daily, %d weekly, %d monthly, %d yearly", points.Daily, points.Weekly, points.Monthly, points.Yearly)
		}
		if class.HostLoss.Protected {
			line += "; survives the loss of this server"
		} else {
			line += "; does not survive the loss of this server (" + strings.Join(class.HostLoss.Reasons, ", ") + ")"
		}
		lines = append(lines, line)
	}
	checkpoint := "Common point of databases, objects and files: " + stateAt(receipts.Checkpoint.State, receipts.Checkpoint.RecordedAt)
	if len(receipts.Checkpoint.Reasons) != 0 {
		checkpoint += " (" + strings.Join(receipts.Checkpoint.Reasons, ", ") + ")"
	}
	lines = append(lines, checkpoint, "Recovery key: "+stateAt(receipts.OwnerKey.State, receipts.OwnerKey.VerifiedAt))
	if receipts.OwnerKey.Next != "" {
		lines = append(lines, "  Next: "+receipts.OwnerKey.Next)
	}
	if receipts.UnfinishedTests != 0 {
		lines = append(lines, fmt.Sprintf("Restore tests without a result: %d", receipts.UnfinishedTests))
	}
	if len(receipts.Issues) != 0 {
		lines = append(lines, "Not readable: "+strings.Join(receipts.Issues, ", "))
	}
	_, err := fmt.Fprintln(out, strings.Join(lines, "\n"))
	return err
}

func stateAt(state string, at *time.Time) string {
	if at == nil {
		return state
	}
	return state + " (" + at.Format(time.RFC3339) + ")"
}
