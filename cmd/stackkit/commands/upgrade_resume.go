package commands

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/kombifyio/stackkits/internal/backuplifecycle"
	"github.com/kombifyio/stackkits/internal/confinedfs"
	"github.com/kombifyio/stackkits/internal/docker"
	"github.com/kombifyio/stackkits/internal/lifecyclemutation"
	"github.com/kombifyio/stackkits/internal/releaseindex"
	"golang.org/x/mod/semver"
)

const (
	// publicUpgradeSettleLimit bounds the wait for what an interrupted run left
	// working: its release command, and the Docker and OpenTofu commands below.
	publicUpgradeSettleLimit    = 30 * time.Minute
	publicUpgradeSettleInterval = 5 * time.Second
)

// resumeInterruptedPublicUpgrade settles what an interrupted upgrade left, so
// that repeating the upgrade command always leads out of it. An operation that
// reached target Apply is finished forward, with the requested release when it
// is newer than the interrupted target. Every earlier one is taken back, and
// the caller starts the fresh upgrade. It reports true when the home runs the
// requested release already.
func resumeInterruptedPublicUpgrade(
	ctx context.Context,
	workspace, requestedSpec, kit string,
	resolution releaseindex.Resolution,
	result *releaseCommandResult,
) (bool, error) {
	record, found, err := lifecyclemutation.InterruptedUpgrade(workspace)
	if err != nil {
		return false, fmt.Errorf("inspect an interrupted upgrade: %w", err)
	}
	if !found {
		completed, reached, err := publicUpgradeAlreadyReached(workspace, requestedSpec, resolution)
		if err != nil {
			return false, err
		}
		if !reached {
			return false, settleInterruptedUpgradeSnapshot(ctx, workspace, kit)
		}
		printInfo("This homelab already runs StackKits %s.", resolution.Asset.Version)
		return true, finishResumedPublicUpgrade(ctx, workspace, resolution, completed, publicUpgradeTransaction{
			APIVersion:  publicUpgradeTransactionAPIVersion,
			OperationID: completed.OperationID,
			Status:      "succeeded",
			Rollback: publicUpgradeRollback{
				Status:              publicUpgradeRollbackNotRequired,
				RecoverySnapshotID:  completed.Checkpoint.ExecutorStateSnapshotID,
				PriorReleaseVersion: completed.Prior.Version,
			},
		}, result)
	}
	if !record.RepeatableUpgrade() {
		return false, settleInterruptedAdvancedMutation(ctx, workspace)
	}
	requested := architectureV2ComponentVersion(resolution.Asset.Version)
	newer := semver.Compare("v"+requested, "v"+record.Target.Version)
	forward, err := interruptedUpgradeForward(ctx, workspace, record)
	if err != nil {
		return false, err
	}
	retargetTo := ""
	if forward {
		switch {
		case newer < 0:
			return false, fmt.Errorf(
				"an interrupted upgrade already started to install %s here, so %s cannot be installed now; finish it with stackkit upgrade --to v%s --owner-approve",
				record.Target.Version, requested, record.Target.Version,
			)
		case newer > 0:
			retargetTo = resolution.Asset.Version
		}
		printInfo("An upgrade to %s was interrupted. Finishing it now.", record.Target.Version)
	} else {
		printInfo("An upgrade to %s was interrupted. Settling it first.", record.Target.Version)
	}
	transaction, err := recoverPublicUpgradeOperation(
		ctx, workspace, requestedSpec, record.OperationID, forward, retargetTo, false,
	)
	if err != nil {
		if forward && transaction.Rollback.Status != publicUpgradeRollbackCommitRequired {
			transaction.Rollback.Status = publicUpgradeRollbackDataRequired
		}
		result.Transaction = &transaction
		result.ApplyInvoked = transaction.Target.ApplyInvoked
		return false, fmt.Errorf("settle the interrupted upgrade %s: %w; %s", record.OperationID, err, publicUpgradeRepeatHint)
	}
	if transaction.Rollback.DataRestored {
		// This run finished a return. The owner reads that first; the release
		// that just failed is not installed again in the same command.
		result.Transaction = &transaction
		return false, &publicUpgradeRolledBackError{
			phase: "an earlier run", cause: errors.New("the interrupted return is complete; start the upgrade again when you want it"),
			data: true, stopped: transaction.Rollback.ContainersNotRestarted,
		}
	}
	if transaction.Status != "succeeded" || (newer != 0 && retargetTo == "") {
		// The home runs one consistent release again; upgrade it from there.
		return false, nil
	}
	if err := finishResumedPublicUpgrade(ctx, workspace, resolution, record, transaction, result); err != nil {
		return false, err
	}
	return true, nil
}

// publicUpgradeAlreadyReached reports whether the last lifecycle operation of
// the home upgraded it to exactly the requested release and its generation is
// still that release's. Repeating the upgrade, for example because its answer
// got lost, has nothing to do then.
func publicUpgradeAlreadyReached(
	workspace, requestedSpec string,
	resolution releaseindex.Resolution,
) (lifecyclemutation.Record, bool, error) {
	record, found, err := lifecyclemutation.CompletedUpgrade(workspace)
	if err != nil {
		return lifecyclemutation.Record{}, false, fmt.Errorf("inspect the last upgrade: %w", err)
	}
	if !found || record.Target.Version != architectureV2ComponentVersion(resolution.Asset.Version) ||
		record.Target.ArchiveSHA256 != "sha256:"+resolution.Asset.Archive.SHA256 {
		return lifecyclemutation.Record{}, false, nil
	}
	tag, err := currentGenerationSourceHint(workspace, requestedSpec)
	if err != nil {
		return lifecyclemutation.Record{}, false, err
	}
	return record, tag == resolution.Asset.Version, nil
}

// finishResumedPublicUpgrade reports the operation that brought the home to the
// requested release.
func finishResumedPublicUpgrade(
	ctx context.Context,
	workspace string,
	resolution releaseindex.Resolution,
	record lifecyclemutation.Record,
	transaction publicUpgradeTransaction,
	result *releaseCommandResult,
) error {
	receipt, err := forwardPublicUpgradeTargetReceipt(ctx, workspace, lifecyclemutation.ReleaseAuthority{
		Version:       architectureV2ComponentVersion(resolution.Asset.Version),
		ArchiveSHA256: "sha256:" + resolution.Asset.Archive.SHA256,
	})
	if err != nil {
		return err
	}
	result.Transaction = &transaction
	result.ApplyInvoked = transaction.Target.ApplyInvoked
	result.Receipt = &receipt
	result.InstallDir = receipt.InstallDir
	result.Checkpoint = &publicUpgradeCheckpoint{
		OperationID:             record.OperationID,
		KopiaAnchorID:           record.Checkpoint.KopiaAnchorID,
		ExecutorStateSnapshotID: record.Checkpoint.ExecutorStateSnapshotID,
	}
	return nil
}

// interruptedUpgradeForward reports whether the signed history of the
// interrupted operation leaves only the way forward.
func interruptedUpgradeForward(
	ctx context.Context,
	workspace string,
	record lifecyclemutation.Record,
) (forward bool, returnErr error) {
	mutation, _, err := openSettledPublicUpgradeRecovery(ctx, workspace, record.OperationID)
	if err != nil {
		return false, err
	}
	defer func() { returnErr = errors.Join(returnErr, mutation.Close()) }()
	admission, ok := mutation.(interface{ ForwardRecoveryAdmitted() (bool, error) })
	if !ok {
		return false, errors.New("an interrupted upgrade requires an explicit lifecycle recovery session")
	}
	return admission.ForwardRecoveryAdmitted()
}

// openSettledPublicUpgradeRecovery opens the recovery of one operation once
// nothing of its interrupted run works any more. A killed upgrade can leave its
// release command, and that one its OpenTofu or Compose command, running for
// some minutes; a second Apply beside them would work on the same applications.
func openSettledPublicUpgradeRecovery(
	ctx context.Context,
	workspace, operationID string,
) (publicUpgradeLifecycleSession, lifecyclemutation.Record, error) {
	deadline := time.Now().Add(publicUpgradeSettleLimit)
	announced := false
	for {
		mutation, record, err := openPublicUpgradeRecovery(workspace, operationID)
		switch {
		case err == nil:
			if record.Status != lifecyclemutation.StatusActive || len(leftoverRuntimeCommands(workspace)) == 0 {
				return mutation, record, nil
			}
			if err := mutation.Close(); err != nil {
				return nil, lifecyclemutation.Record{}, err
			}
		case errors.Is(err, lifecyclemutation.ErrRecoveryClaimantAlive):
		case errors.Is(err, confinedfs.ErrOutputLockBusy):
			return nil, lifecyclemutation.Record{}, fmt.Errorf(
				"another stackkit command is working on this server; wait until it has ended: %w", err,
			)
		default:
			return nil, lifecyclemutation.Record{}, err
		}
		if time.Now().After(deadline) {
			return nil, lifecyclemutation.Record{}, errors.Join(errors.New(
				"the interrupted command still works on this server; wait until it has ended, then run this command again",
			), err)
		}
		if !announced {
			announced = true
			printInfo("The interrupted command is still working on this server. Waiting for it to end.")
		}
		select {
		case <-ctx.Done():
			return nil, lifecyclemutation.Record{}, errors.Join(ctx.Err(), err)
		case <-time.After(publicUpgradeSettleInterval):
		}
	}
}

// leftoverRuntimeCommands lists OpenTofu runs and mutating Compose runs that
// work on this workspace. Only Linux names them; the caller holds the
// lifecycle lock, so no other stackkit command can have started them.
func leftoverRuntimeCommands(workspace string) []int {
	entries, err := os.ReadDir("/proc")
	if err != nil {
		return nil
	}
	root := filepath.Join(workspace, ".stackkit") + string(filepath.Separator)
	var leftovers []int
	for _, entry := range entries {
		pid, err := strconv.Atoi(entry.Name())
		if err != nil || pid == os.Getpid() {
			continue
		}
		directory := filepath.Join("/proc", entry.Name())
		name, err := os.ReadFile(filepath.Join(directory, "comm")) // #nosec G304 -- A process directory the kernel listed.
		if err != nil {
			continue
		}
		raw, err := os.ReadFile(filepath.Join(directory, "cmdline")) // #nosec G304 -- A process directory the kernel listed.
		if err != nil {
			continue
		}
		arguments := string(bytes.ReplaceAll(raw, []byte{0}, []byte{' '}))
		switch strings.TrimSpace(string(name)) {
		case "tofu":
		case "docker", "docker-compose":
			if !strings.Contains(arguments, "compose") ||
				!strings.Contains(arguments, " up ") && !strings.Contains(arguments, " pull ") &&
					!strings.Contains(arguments, " down ") && !strings.Contains(arguments, " run ") {
				continue
			}
		default:
			continue
		}
		workdir, _ := os.Readlink(filepath.Join(directory, "cwd"))
		if strings.HasPrefix(workdir+string(filepath.Separator), root) || strings.Contains(arguments, root) {
			leftovers = append(leftovers, pid)
		}
	}
	return leftovers
}

// settleInterruptedUpgradeSnapshot finishes the data snapshot of an upgrade
// that stopped before its operation was signed. The applications it stopped
// stay down until its own repetition starts them again.
func settleInterruptedUpgradeSnapshot(ctx context.Context, workspace, kit string) error {
	interrupted, found, err := backuplifecycle.FindInterruptedSnapshot(workspace, publicUpgradeSnapshotPrefix+"upgrade-")
	if err != nil {
		return fmt.Errorf("inspect an interrupted upgrade snapshot: %w", err)
	}
	if !found || !interrupted.Blocking && !anyContainerStopped(ctx, interrupted.Stopped) {
		return nil
	}
	printInfo("An earlier upgrade or change was interrupted while it saved the data. Finishing that first.")
	dataContext, cancel := publicUpgradeDataContext(ctx)
	defer cancel()
	err = lifecyclemutation.WithSnapshotMutationContext(
		dataContext, workspace, lifecyclemutation.JoinRequest{}, interrupted.OperationID,
		func(leased context.Context) error {
			authority, err := inspectInterruptedSnapshotAuthority(leased, workspace, kit)
			if err != nil {
				return err
			}
			service, err := newNativeV2BackupService(authority)
			if err != nil {
				return err
			}
			reportUpgradeStep("Finishing the interrupted snapshot. Applications stop while their data is copied, then start again.")
			return withGameServersHeld(leased, authority.WorkspaceRoot, false, func() error {
				_, err := snapshotAfterRestoreDrills(leased, authority, func() (backuplifecycle.SnapshotAnchor, error) {
					return service.Run(leased, publicUpgradeSnapshotInput(authority, interrupted.OperationID))
				})
				return err
			})
		},
	)
	if err == nil {
		return nil
	}
	err = fmt.Errorf("finish the interrupted data snapshot %s: %w", interrupted.OperationID, err)
	_, found, stillErr := backuplifecycle.FindInterruptedSnapshot(workspace, publicUpgradeSnapshotPrefix+"upgrade-")
	if ctx.Err() != nil || stillErr != nil || found || errors.Is(err, confinedfs.ErrOutputLockBusy) {
		// Its applications may still be down, and a new snapshot would take
		// them for stopped by the owner and leave them so.
		return errors.Join(err, stillErr)
	}
	// A snapshot that failed for good still started its applications. Whatever
	// else is wrong with them, the upgrade's own checks name it.
	printWarning("%v", err)
	return nil
}

// inspectInterruptedSnapshotAuthority proves the same authority the checkpoint
// proved, from signed files only: a live verification fails while the snapshot
// holds the applications.
func inspectInterruptedSnapshotAuthority(ctx context.Context, workspace, kit string) (nativeV2BackupAuthority, error) {
	current, currentErr := inspectPublicUpgradeBackupAuthority(ctx, workspace, specFile)
	if currentErr == nil {
		return current, nil
	}
	receipt, err := verifiedGenerationRelease(ctx, workspace, kit)
	if err != nil {
		return nativeV2BackupAuthority{}, errors.Join(currentErr, err)
	}
	bridge, err := inspectAttestedSourceAuthority(ctx, workspace, specFile, receipt, true, true)
	if err != nil {
		return nativeV2BackupAuthority{}, errors.Join(currentErr, err)
	}
	state, err := readPublishedV08CheckpointState(workspace, bridge)
	if err != nil {
		return nativeV2BackupAuthority{}, errors.Join(currentErr, err)
	}
	return state.authority, nil
}

func anyContainerStopped(ctx context.Context, containers []string) bool {
	if len(containers) == 0 {
		return false
	}
	// A removed container makes the command fail; the others are still listed.
	states, err := queryPublicUpgradeDocker(
		ctx, docker.NewLocalClient(docker.WithTimeout(publicUpgradeImageQuery)),
		append([]string{"inspect", "--type", "container", "--format", "{{.State.Status}}"}, containers...)...,
	)
	if err != nil && len(states) == 0 {
		// Docker did not answer: only containers that are all gone are not down.
		var refusal *exec.ExitError
		return !errors.As(err, &refusal) || !bytes.Contains(bytes.ToLower(refusal.Stderr), []byte("no such"))
	}
	return strings.Contains(string(states), "exited")
}
