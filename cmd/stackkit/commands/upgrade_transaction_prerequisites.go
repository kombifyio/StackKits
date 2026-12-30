package commands

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"runtime"

	"github.com/kombifyio/stackkits/internal/backuplifecycle"
	"github.com/kombifyio/stackkits/internal/clibinding"
	"github.com/kombifyio/stackkits/internal/releaseindex"
	"github.com/kombifyio/stackkits/internal/upgradelifecycle"
)

func stagePublicUpgradeData(
	ctx context.Context,
	workspace, requestedSpec string,
	checkpoint publicUpgradeCheckpoint,
	snapshot upgradelifecycle.ExecutorStateSnapshot,
) (backuplifecycle.RestoreResult, error) {
	authority, err := inspectPublicUpgradeSnapshotAuthority(
		ctx, workspace, requestedSpec, snapshot,
	)
	if err != nil {
		return backuplifecycle.RestoreResult{}, err
	}
	if err := validatePublicUpgradeCurrentAuthority(authority, snapshot); err != nil {
		return backuplifecycle.RestoreResult{}, err
	}
	if snapshot.KopiaSnapshotAnchor.ID != checkpoint.KopiaAnchorID {
		return backuplifecycle.RestoreResult{}, errors.New(
			"current Kopia anchor differs from the upgrade checkpoint",
		)
	}
	raw, err := continueNativeV2BackupProduction(
		ctx,
		nativeV2BackupRestore,
		authority,
		nativeV2BackupRequest{
			OperationID:      "restore-" + checkpoint.OperationID,
			SnapshotAnchorID: checkpoint.KopiaAnchorID,
			OwnerApproved:    true,
		},
	)
	if err != nil {
		return backuplifecycle.RestoreResult{}, err
	}
	result, ok := raw.(backuplifecycle.RestoreResult)
	if !ok ||
		result.SnapshotAnchorID != checkpoint.KopiaAnchorID ||
		result.RecoveryAnchor.Mode != "verified-staging-only" ||
		!result.Receipt.RepositoryContentVerified ||
		!result.Verification.ServicesVerified {
		return backuplifecycle.RestoreResult{}, errors.New(
			"rollback data staging did not return the exact verified staging-only result",
		)
	}
	return result, nil
}

func revalidatePublicUpgradeAuthority(
	ctx context.Context,
	workspace, requestedSpec string,
	snapshot upgradelifecycle.ExecutorStateSnapshot,
) error {
	authority, err := inspectPublicUpgradeSnapshotAuthority(
		ctx, workspace, requestedSpec, snapshot,
	)
	if err != nil {
		return err
	}
	return validatePublicUpgradeCurrentAuthority(authority, snapshot)
}

func validatePublicUpgradeCurrentAuthority(
	authority nativeV2BackupAuthority,
	snapshot upgradelifecycle.ExecutorStateSnapshot,
) error {
	if authority.Lineage != snapshot.Lineage ||
		authority.OwnerRef != snapshot.OwnerRef {
		return errors.New(
			"current backup authority differs from the verified rollback checkpoint",
		)
	}
	return nil
}

func withVerifiedPublicUpgradeExecutable(
	ctx context.Context,
	receipt releaseindex.Receipt,
	invoke func(string) error,
) error {
	if invoke == nil {
		return errors.New("verified target executable callback is required")
	}
	return (releaseindex.Installer{
		Attestations: newPublicAttestationVerifier(),
	}).InspectInstalled(ctx, receipt.InstallDir, func(proof releaseindex.VerifiedInstallation) error {
		var verifiedReceipt releaseindex.Receipt
		if err := proof.Inspect(func(
			current releaseindex.Receipt,
			_ releaseindex.Asset,
			_ io.Reader,
		) error {
			verifiedReceipt = current
			return nil
		}); err != nil {
			return err
		}
		if !reflect.DeepEqual(verifiedReceipt, receipt) {
			return errors.New("verified installed target receipt changed before execution")
		}
		tempRoot, err := os.MkdirTemp("", clibinding.UpgradeCopyPrefix)
		if err != nil {
			return fmt.Errorf("create private target executable directory: %w", err)
		}
		defer os.RemoveAll(tempRoot)
		// The target Apply stages the v2 Core's stackkit-server from beside
		// its own executable, and every OpenTofu step of the release runs
		// the tofu beside it, so the same verified release supplies all
		// three. Its provider mirror is the installation's when that
		// carries the release's own manifest, else the release's kept
		// verified mirror; ExecRunner rebinds the roots to it.
		executable, server, err := upgradelifecycle.ReleaseExecutablesWithOpenTofu(proof, tempRoot)
		if err != nil {
			return err
		}
		binary := filepath.Join(tempRoot, executorRecoveryBinaryPath(receipt.Platform))
		if err := os.WriteFile(binary, executable, 0o700); err != nil { // #nosec G306 -- These digest-verified release binaries require owner execute permission and grant no group/world access.
			return fmt.Errorf("materialize exact verified target executable: %w", err)
		}
		if runtime.GOOS != "windows" {
			if err := os.Chmod(binary, 0o700); err != nil { // #nosec G302 -- Mode 0700 gives access only to the owner; directories and verified binaries require execute permission.
				return fmt.Errorf("make exact verified target executable private: %w", err)
			}
		}
		if err := requireUpgradeTargetBinary(binary); err != nil {
			return err
		}
		if len(server) > 0 {
			serverName := "stackkit-server"
			if receipt.Platform.OS == "windows" {
				serverName += ".exe"
			}
			if err := os.WriteFile(filepath.Join(tempRoot, serverName), server, 0o700); err != nil { // #nosec G306 -- These digest-verified release binaries require owner execute permission and grant no group/world access.
				return fmt.Errorf("materialize the verified target stackkit-server: %w", err)
			}
		}
		return invoke(binary)
	})
}

func verifyInstalledPublicUpgradeReceipt(
	ctx context.Context,
	receipt releaseindex.Receipt,
) error {
	return (releaseindex.Installer{
		Attestations: newPublicAttestationVerifier(),
	}).InspectInstalled(ctx, receipt.InstallDir, func(proof releaseindex.VerifiedInstallation) error {
		return proof.Inspect(func(
			current releaseindex.Receipt,
			_ releaseindex.Asset,
			_ io.Reader,
		) error {
			if !reflect.DeepEqual(current, receipt) {
				return errors.New(
					"verified installed target receipt changed after execution",
				)
			}
			return nil
		})
	})
}

func requireUpgradeTargetBinary(binary string) error {
	info, err := os.Lstat(binary)
	if err != nil {
		return fmt.Errorf("exact target binary is missing: %w", err)
	}
	if !info.Mode().IsRegular() || info.Mode()&os.ModeSymlink != 0 {
		return errors.New("exact target binary must be a regular non-symlink file")
	}
	if runtime.GOOS != "windows" && info.Mode().Perm()&0o111 == 0 {
		return errors.New("exact target binary is not executable")
	}
	return nil
}
