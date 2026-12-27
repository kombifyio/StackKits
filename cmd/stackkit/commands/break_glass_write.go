package commands

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"time"

	"github.com/kombifyio/stackkits/internal/identity"
	"github.com/spf13/cobra"
)

type recoverySetDestinations struct {
	target       string
	backupTarget bool
	// backupTargetIfBound uploads only when a target is bound; a failed upload
	// is then reported and leaves the local set valid.
	backupTargetIfBound bool
}

func (d *recoverySetDestinations) flags(command *cobra.Command) {
	command.Flags().StringVar(&d.target, "target", "", "Also copy the set into this directory of the Owner's backup target (mounted disk, NAS)")
	command.Flags().BoolVar(&d.backupTarget, "backup-target", false, "Also upload the set to the S3 backup target bound with 'stackkit backup target import'")
	command.Flags().BoolVar(&d.backupTargetIfBound, "backup-target-if-bound", false, "Like --backup-target when a target is bound; otherwise, or when the upload fails, keep the local set and report it")
	command.MarkFlagsMutuallyExclusive("backup-target", "backup-target-if-bound")
}

func newBreakGlassWriteCommand() *cobra.Command {
	var asJSON bool
	var destinations recoverySetDestinations
	command := &cobra.Command{
		Use:   "write",
		Short: "Write a new recovery set of the Authority's identity custody",
		Long: `Write a new recovery set: the local copy in the bundle directory and,
when given, a copy in a backup target directory and an upload to the bound S3
backup target (object StackKitsRecoverySet/<site>/<node>.age below its
prefix). Pocket ID and step-ca are paused for the few seconds the databases
are read, so the set is crash-consistent. Write a new set after identity
changes such as new members or devices.`,
		Example: `  # Write the set and upload it to the bound S3 backup target
  stackkit break-glass write --backup-target`,
		Args:        cobra.NoArgs,
		Annotations: map[string]string{noDeployObservabilityAnnotation: "true"},
		RunE: func(cmd *cobra.Command, _ []string) error {
			written, err := writeRecoverySetEverywhere(cmd.Context(), getWorkDir(), destinations, "")
			if err != nil {
				return err
			}
			if asJSON {
				return writeCommandResult(cmd, cmd.CommandPath(), written)
			}
			printRecoverySetWrite(cmd, written)
			return nil
		},
	}
	command.Flags().BoolVar(&asJSON, "json", false, "Print a JSON result")
	destinations.flags(command)
	return command
}

type recoverySetWrite struct {
	BundlePath         string    `json:"bundlePath"`
	TargetPath         string    `json:"targetPath,omitempty"`
	BackupTargetObject string    `json:"backupTargetObject,omitempty"`
	IdentityOrigin     string    `json:"identityOrigin"`
	Node               string    `json:"node"`
	Volumes            []string  `json:"volumes"`
	CreatedAt          time.Time `json:"createdAt"`
	// Verification is what was proven about the local file after writing.
	Verification string `json:"verification"`
	// OffServerCopy: the bound backup target accepted this set. A --target
	// directory does not count, because StackKits cannot tell where it lives.
	OffServerCopy       bool `json:"offServerCopy"`
	OffServerCopyFailed bool `json:"offServerCopyFailed,omitempty"`
}

func printRecoverySetWrite(cmd *cobra.Command, written recoverySetWrite) {
	cmd.Printf("Recovery set for %s (%s) written:\n  %s\n", written.Node, written.IdentityOrigin, written.BundlePath)
	if written.TargetPath != "" {
		cmd.Printf("  %s\n", written.TargetPath)
	}
	if written.BackupTargetObject != "" {
		cmd.Printf("  %s\n", written.BackupTargetObject)
	}
	if !written.OffServerCopy {
		cmd.Println("StackKits knows of no copy off this server. Bind a backup target (stackkit backup target import) or copy the set to another place yourself.")
	}
}

// writeRecoverySetEverywhere writes and verifies the local set, records it, and
// then copies it to the destinations. With the recovery key, which only a setup
// holds, the file is opened as a restore would open it before it replaces the
// previous set; without it the bytes on disk are compared with those encrypted.
func writeRecoverySetEverywhere(ctx context.Context, root string, destinations recoverySetDestinations, recoveryKey string) (recoverySetWrite, error) {
	var local localRecoverySet
	err := withLifecycleMutation(root, "break-glass write", func() error {
		var err error
		if local, err = writeLocalRecoverySet(ctx, root, recoveryKey); err != nil {
			return err
		}
		return copyRecoverySet(ctx, root, destinations, &local)
	})
	return local.recoverySetWrite, err
}

type localRecoverySet struct {
	recoverySetWrite
	manifest identity.RecoverySetManifest
	set      []byte
}

// writeLocalRecoverySet replaces the node's set file. Until the new set is
// recorded the previous file is kept, and it returns to its place when the
// record fails. The caller holds the lifecycle mutation.
func writeLocalRecoverySet(ctx context.Context, root, recoveryKey string) (localRecoverySet, error) {
	var local localRecoverySet
	if err := resumeRecoveryRuntime(ctx, root); err != nil {
		return local, err
	}
	volumes, err := recoveryRuntimeVolumes(ctx, root)
	if err != nil {
		return local, err
	}
	dir := breakGlassDirOrDefault()
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return local, err
	}
	temporary, err := os.CreateTemp(dir, ".break-glass-*.age")
	if err != nil {
		return local, err
	}
	defer func() { _ = os.Remove(temporary.Name()) }()
	digest := sha256.New()
	pauseErr := withRecoveryRuntimePaused(ctx, root, volumes, func(paused context.Context) error {
		local.manifest, err = identity.StreamRecoverySet(root, volumes, contextWriter{paused, io.MultiWriter(temporary, digest)}, time.Now())
		return err
	})
	if pauseErr == nil {
		pauseErr = temporary.Sync()
	}
	if closeErr := temporary.Close(); pauseErr == nil {
		pauseErr = closeErr
	}
	if pauseErr != nil {
		return local, pauseErr
	}
	if err := os.Chmod(temporary.Name(), 0o600); err != nil {
		return local, err
	}
	manifest := local.manifest
	set, verification, err := verifyRecoverySetFile(root, temporary.Name(), digest.Sum(nil), recoveryKey, manifest)
	if err != nil {
		return local, err
	}
	bundle := filepath.Join(dir, identity.RecoveryBundleName(manifest.NodeRef))
	putBack, err := replaceRecoverySetFile(temporary.Name(), bundle)
	if err != nil {
		return local, err
	}
	if err := identity.RecordRecoverySetWritten(root, manifest, verification); err != nil {
		return local, errors.Join(err, putBack())
	}
	_ = os.Remove(previousRecoverySetPath(bundle))
	local.set = set
	local.recoverySetWrite = recoverySetWrite{BundlePath: bundle, IdentityOrigin: manifest.IdentityOrigin, Node: manifest.NodeRef, CreatedAt: manifest.CreatedAt, Volumes: []string{}, Verification: verification}
	for _, volume := range manifest.Volumes {
		local.Volumes = append(local.Volumes, volume.Name)
	}
	return local, nil
}

func previousRecoverySetPath(bundle string) string {
	return filepath.Join(filepath.Dir(bundle), ".previous-"+filepath.Base(bundle))
}

// replaceRecoverySetFile puts the new set at bundle in one step and keeps a copy
// of the previous one beside it. putBack restores what was there before.
func replaceRecoverySetFile(set, bundle string) (putBack func() error, err error) {
	before, err := os.ReadFile(bundle) //nolint:gosec // the node's own set
	switch {
	case errors.Is(err, os.ErrNotExist):
		putBack = func() error { return os.Remove(bundle) }
	case err != nil:
		return nil, err
	default:
		previous := previousRecoverySetPath(bundle)
		if err := writeRecoverySetCopy(previous, before); err != nil {
			return nil, err
		}
		putBack = func() error { return os.Rename(previous, bundle) }
	}
	return putBack, os.Rename(set, bundle)
}

// copyRecoverySet copies the recorded local set to the destinations.
func copyRecoverySet(ctx context.Context, root string, destinations recoverySetDestinations, local *localRecoverySet) error {
	manifest := local.manifest
	if destinations.target != "" {
		target := filepath.Join(destinations.target, filepath.Base(local.BundlePath))
		if err := writeRecoverySetCopy(target, local.set); err != nil {
			return fmt.Errorf("copy the recovery set to %s: %w", destinations.target, err)
		}
		local.TargetPath = target
	}
	if !destinations.backupTarget && !destinations.backupTargetIfBound {
		return nil
	}
	if destinations.backupTargetIfBound {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, recoveryCopyLimit)
		defer cancel()
	}
	object, noTarget, err := putBackupTargetObject(ctx, recoverySetObjectPrefix+manifest.SiteRef+"/"+manifest.NodeRef+".age", local.set)
	if noTarget {
		if destinations.backupTargetIfBound {
			return nil
		}
		return err
	}
	local.BackupTargetObject = object
	if err == nil {
		err = identity.RecordRecoverySetOffServer(root, manifest)
	}
	if err != nil {
		local.OffServerCopyFailed = true
		if destinations.backupTargetIfBound {
			return nil
		}
		return err
	}
	local.OffServerCopy = true
	return nil
}

// verifyRecoverySetFile reads the set just written back from disk.
func verifyRecoverySetFile(root, path string, digest []byte, recoveryKey string, manifest identity.RecoverySetManifest) ([]byte, string, error) {
	set, err := os.ReadFile(path) //nolint:gosec // the set this command just wrote
	if err != nil {
		return nil, "", err
	}
	if read := sha256.Sum256(set); !bytes.Equal(read[:], digest) {
		return nil, "", errors.New("the recovery set on disk differs from what was written; check the disk and write it again")
	}
	if recoveryKey == "" {
		return set, identity.RecoverySetReadBack, nil
	}
	if err := identity.VerifyRecoverySetOpens(root, bytes.NewReader(set), recoveryKey, manifest); err != nil {
		return nil, "", fmt.Errorf("the recovery set does not open with its recovery key: %w", err)
	}
	return set, identity.RecoverySetOpened, nil
}

func writeRecoverySetCopy(path string, set []byte) error {
	temporary, err := os.CreateTemp(filepath.Dir(path), ".break-glass-*.age")
	if err != nil {
		return err
	}
	defer func() { _ = os.Remove(temporary.Name()) }()
	if _, err := temporary.Write(set); err != nil {
		_ = temporary.Close()
		return err
	}
	if err := temporary.Sync(); err != nil {
		_ = temporary.Close()
		return err
	}
	if err := temporary.Close(); err != nil {
		return err
	}
	if err := os.Chmod(temporary.Name(), 0o600); err != nil {
		return err
	}
	return os.Rename(temporary.Name(), path)
}
