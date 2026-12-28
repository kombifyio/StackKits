package upgradelifecycle

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"reflect"
	"sort"
	"strings"

	"github.com/kombifyio/stackkits/internal/architecturev2renderer"
	"github.com/kombifyio/stackkits/internal/backuplifecycle"
	"github.com/kombifyio/stackkits/internal/confinedfs"
	"github.com/kombifyio/stackkits/internal/hostconformance"
	"github.com/kombifyio/stackkits/internal/localevidence"
	"github.com/kombifyio/stackkits/internal/ownapplication"
	"github.com/kombifyio/stackkits/internal/releaseindex"
	"github.com/kombifyio/stackkits/internal/runtimeexecutor/opentofu"
	"github.com/kombifyio/stackkits/internal/terramatehost"
	"github.com/kombifyio/stackkits/internal/terramatestackgraph"
	"github.com/kombifyio/stackkits/internal/tofu"
	"gopkg.in/yaml.v3"
)

// ExecutorStateRecoveryResult is the secret-free projection of one verified
// executor-state recovery handoff. Kopia data remains an owner-signed anchor;
// Recover never promotes staged backup data into live volumes.
type ExecutorStateRecoveryResult struct {
	SnapshotID          string                         `json:"snapshotId"`
	OperationID         string                         `json:"operationId"`
	Release             ExecutorStateRelease           `json:"release"`
	KopiaSnapshotAnchor backuplifecycle.SnapshotAnchor `json:"kopiaSnapshotAnchor"`
	RestoredPaths       []string                       `json:"restoredPaths"`
}

// RecoveryCommand receives the exact captured executable in a private,
// process-owned temporary directory after the captured StackSpec and optional
// Inventory have been restored atomically.
type RecoveryCommand func(
	context.Context,
	string,
	ExecutorStateSnapshot,
) error

// Recover verifies a committed executor-state snapshot and every retained
// blob before restoring its StackSpec, optional Inventory, and, for an
// OpenTofu generation target, every captured OpenTofu root. It invokes
// the caller with the exact captured executable and removes that temporary
// executable when the callback returns.
func (store ExecutorStateStore) Recover(
	ctx context.Context,
	workspaceRoot string,
	snapshotID string,
	invoke RecoveryCommand,
) (ExecutorStateRecoveryResult, error) {
	return store.RecoverWith(ctx, workspaceRoot, snapshotID, RecoveryOptions{}, invoke)
}

// RecoveryOptions narrows Recover for the Advanced coordinated rollback
// (docs/ARCHITECTURE.md "Coordinated rollback across stacks (Stage 1)").
type RecoveryOptions struct {
	// Admission transfers an already-held complete preparation lease. Recovery
	// checks its destinations and closes it before invoking the governed child.
	// This joins lifecycle preparation to authority restoration without a gap.
	Admission *opentofu.GenericRestoreAdmission
	// ReplaceAuthority restores the captured StackSpec and Inventory even
	// when they changed after the checkpoint. Only an Owner-approved
	// rollback to this exact checkpoint sets it; a change set promotes its
	// candidate StackSpec before its target runs, so the current StackSpec
	// is expected to differ.
	ReplaceAuthority bool
	// WrittenByTarget reports whether the release being returned wrote the
	// current StackSpec itself, from the captured one. Its Apply may do that,
	// and nobody's decision is lost when the captured one comes back.
	WrittenByTarget func(current, captured []byte) bool
	// SkipOpenTofuRoots leaves the OpenTofu roots to the caller. The
	// coordinated rollback restores and converges them per stack, and a
	// second restore here would overwrite the state its forced apply wrote.
	SkipOpenTofuRoots bool
	// KeepOpenTofuState restores the files of every captured OpenTofu root
	// except its state. After a target Apply the state on disk says what runs,
	// so the prior release plans its way back from there. The captured state
	// would name the prior payload already and plan nothing.
	KeepOpenTofuState bool
	// BeforeRestore runs once every check of the checkpoint, its release and
	// its destinations has passed and before the first workspace file changes.
	// Its error leaves the workspace files as they are.
	BeforeRestore func(context.Context) error
	// Attestations verifies the prior release's archive in workspace release
	// custody. An OpenTofu generation captured from a verified release
	// recovers on the OpenTofu and provider mirror of that archive, and
	// fails closed without a verifier or a verified archive.
	Attestations releaseindex.AttestationVerifier
}

// RecoverWith is Recover with explicit options.
func (store ExecutorStateStore) RecoverWith(
	ctx context.Context,
	workspaceRoot string,
	snapshotID string,
	options RecoveryOptions,
	invoke RecoveryCommand,
) (ExecutorStateRecoveryResult, error) {
	if options.Admission != nil {
		defer options.Admission.Close()
	}
	if ctx == nil {
		return ExecutorStateRecoveryResult{}, errors.New("executor state: recovery requires a context")
	}
	if invoke == nil {
		return ExecutorStateRecoveryResult{}, errors.New("executor state: recovery command is required")
	}
	snapshot, err := store.Load(workspaceRoot, snapshotID)
	if err != nil {
		return ExecutorStateRecoveryResult{}, fmt.Errorf(
			"executor state: load verified recovery snapshot: %w", err,
		)
	}
	if err := ctx.Err(); err != nil {
		return ExecutorStateRecoveryResult{}, err
	}

	tempRoot, err := os.MkdirTemp("", "stackkit-executor-recovery-")
	if err != nil {
		return ExecutorStateRecoveryResult{}, fmt.Errorf(
			"executor state: create private recovery directory: %w", err,
		)
	}
	defer func() { _ = os.RemoveAll(tempRoot) }()
	if err := os.Chmod(tempRoot, 0o700); err != nil {
		return ExecutorStateRecoveryResult{}, fmt.Errorf(
			"executor state: protect private recovery directory: %w", err,
		)
	}
	// Verify and stage the prior release's OpenTofu binary and provider mirror
	// BEFORE suspending outbound access or mutating any workspace file, so an
	// unavailable offline mirror or archive fails closed with nothing changed.
	// The snapshot retains stackkit and stackkit-server only, and the
	// recovered release resolves tofu beside its executable. An OpenTofu
	// generation captured from a verified release therefore stages the tofu
	// and provider mirror record of that release's own verified archive, as
	// an upgrade target does (ReleaseExecutablesWithOpenTofu). A running
	// executable capture recovers on the installation mirror, a verified kept
	// mirror, or a verified release archive in .stackkit/releases whose
	// stackkit digest equals the captured executable.
	openTofu := executorStateTargetExecutesOpenTofu(snapshot.GenerationTarget)
	fromArchive := openTofu && snapshot.Release.Authority != ExecutorStateReleaseRunningExecutable
	var createdKeptMirror string
	cleanupCreatedMirror := func() {
		if createdKeptMirror != "" {
			_ = os.RemoveAll(createdKeptMirror)
		}
	}
	if fromArchive {
		absWorkspace, absErr := filepath.Abs(workspaceRoot)
		if absErr != nil {
			absWorkspace = workspaceRoot
		}
		beforeMirrors := snapshotKeptProviderMirrors(absWorkspace)
		archiveExecutable, err := stagePriorReleaseOpenTofu(ctx, workspaceRoot, snapshot.Release, options.Attestations, tempRoot)
		if err != nil {
			return ExecutorStateRecoveryResult{}, err
		}
		if executorStateDigest(archiveExecutable) != snapshot.Executable.Blob.SHA256 {
			return ExecutorStateRecoveryResult{}, errors.New(
				"executor state: recovery executable differs from its verified release archive",
			)
		}
		if mirror, ok, mirrorErr := releaseProviderMirrorFor(filepath.Join(tempRoot, "stackkit")); mirrorErr == nil && ok {
			if _, existed := beforeMirrors[mirror]; !existed && strings.HasPrefix(mirror, tofu.KeptProviderMirrorsDir(absWorkspace)+string(filepath.Separator)) {
				createdKeptMirror = mirror
			}
		}
	} else if openTofu {
		stagedMirror, stagedTofu, err := stageRunningExecutableRecoveryProviderMirror(ctx, workspaceRoot, snapshot, options.Attestations, tempRoot)
		if err != nil {
			return ExecutorStateRecoveryResult{}, err
		}
		createdKeptMirror = stagedMirror
		if !stagedTofu {
			if packaged, ok := tofu.PackagedBinaryPath(); ok {
				if err := copyPrivateExecutable(packaged, filepath.Join(tempRoot, tofu.BinaryName())); err != nil {
					cleanupCreatedMirror()
					return ExecutorStateRecoveryResult{}, fmt.Errorf(
						"executor state: stage packaged OpenTofu for recovery: %w", err,
					)
				}
			}
		}
	}

	// No recovered executor (including a release predating own-application v2)
	// may inherit an active outbound grant. Keep data, revoke exact runtime/rules.
	if err := ownapplication.SuspendOutboundForKitRollback(ctx, workspaceRoot); err != nil {
		cleanupCreatedMirror()
		return ExecutorStateRecoveryResult{}, fmt.Errorf("executor state: revoke own-application outbound before recovery: %w", err)
	}

	executablePath, restoredPaths, err := store.prepareExecutorStateRecovery(
		ctx, workspaceRoot, snapshot, tempRoot, options,
	)
	if err != nil {
		// Recovery failed before any callback ran: do not leave a newly
		// unpacked prior provider mirror on disk.
		cleanupCreatedMirror()
		return ExecutorStateRecoveryResult{}, err
	}
	result := ExecutorStateRecoveryResult{
		SnapshotID: snapshot.ID, OperationID: snapshot.OperationID,
		Release: snapshot.Release, KopiaSnapshotAnchor: snapshot.KopiaSnapshotAnchor,
		RestoredPaths: append([]string(nil), restoredPaths...),
	}
	if err := invoke(opentofu.WithoutGenericRestoreAdmission(ctx), executablePath, snapshot); err != nil {
		return result, fmt.Errorf(
			"executor state: invoke verified recovery executable: %w", err,
		)
	}
	return result, nil
}

// stagePriorReleaseOpenTofu re-verifies the captured release in workspace
// release custody, binds it to the checkpoint's release identity, and stages
// its packaged OpenTofu and provider mirror record in dir. It returns the
// archive's stackkit executable.
func stagePriorReleaseOpenTofu(
	ctx context.Context,
	workspaceRoot string,
	release ExecutorStateRelease,
	attestations releaseindex.AttestationVerifier,
	dir string,
) ([]byte, error) {
	if attestations == nil {
		return nil, errors.New(
			"executor state: recovering an OpenTofu checkpoint requires verifying its release archive",
		)
	}
	workspace, err := filepath.Abs(workspaceRoot)
	if err != nil {
		return nil, err
	}
	installDir, err := releaseindex.CacheInstallationDirectory(
		filepath.Join(workspace, ".stackkit", "releases"), release.Kit, release.Version, release.Platform,
	)
	if err != nil {
		return nil, fmt.Errorf("executor state: locate prior release %s: %w", release.Version, err)
	}
	var executable []byte
	err = (releaseindex.Installer{Attestations: attestations}).InspectInstalled(
		ctx, installDir, func(proof releaseindex.VerifiedInstallation) error {
			verified, cli, _, inspectErr := inspectVerifiedReleaseExecutables(proof, dir)
			if inspectErr != nil {
				return inspectErr
			}
			if verified != release {
				return errors.New("verified release archive differs from the checkpoint release")
			}
			executable = cli
			return nil
		},
	)
	if err != nil {
		return nil, fmt.Errorf(
			"executor state: stage OpenTofu from verified prior release %s: %w", release.Version, err,
		)
	}
	return executable, nil
}

func (store ExecutorStateStore) prepareExecutorStateRecovery(
	ctx context.Context,
	workspaceRoot string,
	snapshot ExecutorStateSnapshot,
	tempRoot string,
	options RecoveryOptions,
) (executablePath string, restoredPaths []string, returnErr error) {
	root, err := confinedfs.Open(workspaceRoot)
	if err != nil {
		return "", nil, err
	}
	defer func() { returnErr = errors.Join(returnErr, root.Close()) }()
	transaction, err := root.BeginTransaction()
	if err != nil {
		return "", nil, err
	}
	defer func() { returnErr = errors.Join(returnErr, transaction.Close()) }()

	// Serialize recovery authority replacement independently from the
	// executor-state CAS. Both locks are released before invoking a child
	// executable.
	outputLock, err := transaction.TryAcquireOutputLock(
		executorStateRoot + "/recovery-workspace",
	)
	if err != nil {
		return "", nil, fmt.Errorf(
			"executor state: acquire recovery workspace lock: %w", err,
		)
	}
	defer func() { returnErr = errors.Join(returnErr, outputLock.Release()) }()
	storeLock, err := transaction.TryAcquireOutputLock(executorStateRoot)
	if err != nil {
		return "", nil, fmt.Errorf(
			"executor state: acquire recovery store lock: %w", err,
		)
	}
	defer func() { returnErr = errors.Join(returnErr, storeLock.Release()) }()

	reloaded, err := store.loadWithTransaction(
		workspaceRoot, transaction, snapshot.ID,
	)
	if err != nil {
		return "", nil, fmt.Errorf(
			"executor state: reverify recovery snapshot under lock: %w", err,
		)
	}
	if !reflect.DeepEqual(reloaded, snapshot) {
		return "", nil, errors.New(
			"executor state: recovery snapshot changed after initial verification",
		)
	}
	executable, err := readExecutorStateRecoveryBlob(
		transaction, snapshot.Executable.Blob,
	)
	if err != nil {
		return "", nil, err
	}
	stackSpec, err := readExecutorStateRecoveryBlob(
		transaction, snapshot.StackSpec,
	)
	if err != nil {
		return "", nil, err
	}
	var inventory []byte
	if snapshot.Inventory != nil {
		inventory, err = readExecutorStateRecoveryBlob(
			transaction, *snapshot.Inventory,
		)
		if err != nil {
			return "", nil, err
		}
	}
	if snapshot.StackSpec.Mode != "0600" ||
		(snapshot.Inventory != nil && snapshot.Inventory.Mode != "0600") {
		return "", nil, errors.New(
			"executor state: recovery authority files must use mode 0600",
		)
	}
	if !options.ReplaceAuthority {
		if err := requireExecutorStateRecoveryInputUnchanged(
			transaction, snapshot.StackSpec, stackSpec, options.WrittenByTarget,
		); err != nil {
			return "", nil, err
		}
		if snapshot.Inventory != nil {
			if err := requireExecutorStateRecoveryInputUnchanged(
				transaction, *snapshot.Inventory, inventory,
				func(current, captured []byte) bool {
					return inventoryEquivalentIgnoringFreeSpace(current, captured, measuredInventoryNode(transaction.Name()))
				},
			); err != nil {
				return "", nil, err
			}
		}
	}
	if err := ctx.Err(); err != nil {
		return "", nil, err
	}

	executablePath, err = materializeExecutorStateRecoveryExecutable(
		tempRoot, snapshot.Executable.Blob, executable,
	)
	if err != nil {
		return "", nil, err
	}
	// The recovered stackkit stages the Core's stackkit-server from beside
	// itself, so the captured server is materialized next to it.
	if snapshot.Executable.Server != nil {
		server, err := readExecutorStateRecoveryBlob(transaction, *snapshot.Executable.Server)
		if err != nil {
			return "", nil, err
		}
		if _, err := materializeExecutorStateRecoveryExecutable(
			tempRoot, *snapshot.Executable.Server, server,
		); err != nil {
			return "", nil, err
		}
	}
	view, err := root.View(".")
	if err != nil {
		return "", nil, err
	}
	// A captured manager can rewrite the runtime even with SkipOpenTofuRoots,
	// or when the checkpoint predates OpenTofu. Admit the actual destination
	// before Inventory, runtime files, StackSpec or the callback can change it.
	admission := options.Admission
	if admission == nil {
		admission, err = opentofu.AcquireGenericRestoreAdmission(workspaceRoot, executorStateOpenTofuRestoreDestinations(snapshot.RuntimeOpenTofu))
	} else {
		err = admission.CheckRoots(workspaceRoot, executorStateOpenTofuRestoreDestinations(snapshot.RuntimeOpenTofu))
	}
	if err != nil {
		return "", nil, err
	}
	// Retain the provider project locks through every recovery write. This
	// function returns before RecoverWith invokes the governed child; that
	// child must acquire its normal manager admission rather than inherit locks.
	defer func() { returnErr = errors.Join(returnErr, admission.Close()) }()
	if options.BeforeRestore != nil {
		if err := options.BeforeRestore(ctx); err != nil {
			return "", nil, err
		}
	}
	// Inventory is installed before the StackSpec, which remains the recovery
	// authority commit point for a workspace that uses both files. The digest of
	// the operations executable stays the current one: the captured digest names
	// a file that an update of the node agent has replaced since.
	if snapshot.Inventory != nil {
		if inventory, err = inventoryWithCurrentOperationsDigests(transaction, snapshot.Inventory.Path, inventory); err != nil {
			return "", nil, err
		}
		if _, err := view.WriteAtomic0600(snapshot.Inventory.Path, inventory); err != nil {
			return "", nil, fmt.Errorf(
				"executor state: atomically restore Inventory: %w", err,
			)
		}
		restoredPaths = append(restoredPaths, snapshot.Inventory.Path)
	}
	// OpenTofu state is the execution state owner (ADR-0045). The captured
	// roots are restored before the StackSpec commit point so the recovered
	// release plans against the checkpoint's state.
	if executorStateTargetExecutesOpenTofu(snapshot.GenerationTarget) && !options.SkipOpenTofuRoots {
		roots, err := restoreExecutorStateOpenTofuRoots(transaction, view, snapshot.RuntimeOpenTofu, snapshot.ID, options.KeepOpenTofuState)
		if err != nil {
			return "", nil, err
		}
		restoredPaths = append(restoredPaths, roots...)
	}
	marketplacePaths, err := restoreExecutorStateMarketplaceRuntime(transaction, view, snapshot)
	if err != nil {
		return "", nil, err
	}
	restoredPaths = append(restoredPaths, marketplacePaths...)
	if _, err := view.WriteAtomic0600(snapshot.StackSpec.Path, stackSpec); err != nil {
		return "", nil, fmt.Errorf(
			"executor state: atomically restore StackSpec: %w", err,
		)
	}
	restoredPaths = append(restoredPaths, snapshot.StackSpec.Path)
	sort.Strings(restoredPaths)
	return executablePath, restoredPaths, nil
}

func readExecutorStateRecoveryBlob(
	transaction *confinedfs.Transaction,
	blob ExecutorStateBlob,
) ([]byte, error) {
	blobPath, err := executorStateBlobPath(blob.SHA256)
	if err != nil {
		return nil, err
	}
	data, info, err := transaction.ReadStableBounded(blobPath, executorStateMaxBlobBytes)
	if err != nil {
		return nil, fmt.Errorf(
			"executor state: read recovery blob %s: %w", blob.ID, err,
		)
	}
	if !info.Mode().IsRegular() ||
		(len(data) == 0 && !executorStateStandaloneEnvironmentBlob(blob.ID, blob.Path, blob.Mode)) ||
		executorStateDigest(data) != blob.SHA256 {
		return nil, fmt.Errorf(
			"executor state: recovery blob %s differs from its identity", blob.ID,
		)
	}
	return append([]byte(nil), data...), nil
}

// inventoryWithCurrentOperationsDigests is the captured Inventory with the
// operations executable digests of the one at name. Whether the restore may
// replace that one was decided before.
func inventoryWithCurrentOperationsDigests(transaction *confinedfs.Transaction, name string, captured []byte) ([]byte, error) {
	current, _, err := transaction.ReadStable(name)
	if errors.Is(err, os.ErrNotExist) {
		return captured, nil
	}
	if err != nil {
		return nil, fmt.Errorf("executor state: read the current Inventory before its restore: %w", err)
	}
	projected, _, err := ProjectExecutionChannelDigests(captured, current)
	if err != nil {
		return nil, fmt.Errorf("executor state: keep the current operations executable digests: %w", err)
	}
	return projected, nil
}

func requireExecutorStateRecoveryInputUnchanged(
	transaction *confinedfs.Transaction,
	blob ExecutorStateBlob,
	captured []byte,
	equivalent func(current, captured []byte) bool,
) error {
	current, info, err := transaction.ReadStable(blob.Path)
	if err != nil {
		return fmt.Errorf(
			"executor state: re-read current recovery input %s: %w", blob.ID, err,
		)
	}
	unchanged := bytes.Equal(current, captured) ||
		(equivalent != nil && equivalent(current, captured))
	if !info.Mode().IsRegular() || !unchanged {
		return fmt.Errorf(
			"executor state: current recovery input %s changed after checkpoint; refusing to overwrite operator authority",
			blob.ID,
		)
	}
	return nil
}

// ChangedWorkspaceInput is a StackSpec or Inventory that differs from the
// snapshot. Data is empty when the file is gone.
type ChangedWorkspaceInput struct {
	Path string
	Data []byte
}

// ChangedWorkspaceInputs returns the StackSpec and Inventory of the workspace
// that are no longer those the snapshot captured. It only reads.
func (store ExecutorStateStore) ChangedWorkspaceInputs(workspaceRoot, snapshotID string) (changed []ChangedWorkspaceInput, returnErr error) {
	root, err := confinedfs.Open(workspaceRoot)
	if err != nil {
		return nil, err
	}
	defer func() { returnErr = errors.Join(returnErr, root.Close()) }()
	transaction, err := root.BeginTransaction()
	if err != nil {
		return nil, err
	}
	defer func() { returnErr = errors.Join(returnErr, transaction.Close()) }()
	snapshot, err := store.loadWithTransaction(workspaceRoot, transaction, snapshotID)
	if err != nil {
		return nil, err
	}
	compare := func(blob ExecutorStateBlob, equivalent func(current, captured []byte) bool) error {
		captured, err := readExecutorStateRecoveryBlob(transaction, blob)
		if err != nil {
			return err
		}
		if requireExecutorStateRecoveryInputUnchanged(transaction, blob, captured, equivalent) == nil {
			return nil
		}
		current, _, err := transaction.ReadStable(blob.Path)
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			return fmt.Errorf("executor state: read current recovery input %s: %w", blob.ID, err)
		}
		changed = append(changed, ChangedWorkspaceInput{Path: blob.Path, Data: current})
		return nil
	}
	if err := compare(snapshot.StackSpec, nil); err != nil {
		return nil, err
	}
	if snapshot.Inventory != nil {
		if err := compare(*snapshot.Inventory, func(current, captured []byte) bool {
			return inventoryEquivalentIgnoringFreeSpace(current, captured, measuredInventoryNode(workspaceRoot))
		}); err != nil {
			return nil, err
		}
	}
	return changed, nil
}

func materializeExecutorStateRecoveryExecutable(
	tempRoot string,
	blob ExecutorStateBlob,
	data []byte,
) (path string, returnErr error) {
	name := executorStateExecutablePathFromBlob(blob)
	path = filepath.Join(tempRoot, name)
	file, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return "", fmt.Errorf(
			"executor state: create recovery executable: %w", err,
		)
	}
	defer func() {
		if file != nil {
			returnErr = errors.Join(returnErr, file.Close())
		}
	}()
	written, err := io.Copy(file, bytes.NewReader(data))
	if err != nil || written != int64(len(data)) {
		return "", fmt.Errorf(
			"executor state: write recovery executable: %w", err,
		)
	}
	if err := file.Chmod(0o700); err != nil {
		return "", fmt.Errorf(
			"executor state: protect recovery executable: %w", err,
		)
	}
	if err := file.Sync(); err != nil {
		return "", fmt.Errorf(
			"executor state: sync recovery executable: %w", err,
		)
	}
	info, err := file.Stat()
	if err != nil || !info.Mode().IsRegular() ||
		executorStateDigest(data) != blob.SHA256 {
		return "", errors.New(
			"executor state: materialized recovery executable does not verify",
		)
	}
	if err := file.Close(); err != nil {
		return "", fmt.Errorf(
			"executor state: close recovery executable: %w", err,
		)
	}
	file = nil
	return path, nil
}

func executorStateExecutablePathFromBlob(blob ExecutorStateBlob) string {
	return filepath.Base(filepath.FromSlash(blob.Path))
}

// ExecutorStateRootPayload is the verified bytes of one captured OpenTofu
// root.
type ExecutorStateRootPayload struct {
	ModuleRef      string
	Root           string
	State          []byte
	Config         []byte
	Lock           []byte
	HasLock        bool
	Compose        []byte
	HasCompose     bool
	Environment    []byte
	HasEnvironment bool
}

// ExecutorStateRollbackCustody is the verified content of one checkpoint that
// the Advanced coordinated rollback restores per stack: every captured
// OpenTofu root and every captured artifact by ID (the Terramate stack graph
// and stack files among them).
type ExecutorStateRollbackCustody struct {
	Snapshot  ExecutorStateSnapshot
	Roots     []ExecutorStateRootPayload
	Artifacts map[string][]byte
}

// LoadRollbackCustody verifies a committed snapshot and returns its OpenTofu
// roots and artifacts. It writes nothing. Only OpenTofu-executing generation
// targets carry roots.
func (store ExecutorStateStore) LoadRollbackCustody(
	workspaceRoot, snapshotID string,
) (custody ExecutorStateRollbackCustody, returnErr error) {
	root, err := confinedfs.Open(workspaceRoot)
	if err != nil {
		return ExecutorStateRollbackCustody{}, err
	}
	defer func() { returnErr = errors.Join(returnErr, root.Close()) }()
	transaction, err := root.BeginTransaction()
	if err != nil {
		return ExecutorStateRollbackCustody{}, err
	}
	defer func() { returnErr = errors.Join(returnErr, transaction.Close()) }()
	snapshot, err := store.loadWithTransaction(workspaceRoot, transaction, snapshotID)
	if err != nil {
		return ExecutorStateRollbackCustody{}, fmt.Errorf("executor state: verify rollback checkpoint: %w", err)
	}
	if !executorStateTargetExecutesOpenTofu(snapshot.GenerationTarget) {
		return ExecutorStateRollbackCustody{}, fmt.Errorf(
			"executor state: checkpoint generation target %q captured no OpenTofu roots", snapshot.GenerationTarget,
		)
	}
	custody = ExecutorStateRollbackCustody{
		Snapshot: snapshot, Roots: make([]ExecutorStateRootPayload, 0, len(snapshot.RuntimeOpenTofu)),
		Artifacts: make(map[string][]byte, len(snapshot.Artifacts)),
	}
	for _, artifact := range snapshot.Artifacts {
		data, err := readExecutorStateRecoveryBlob(transaction, artifact)
		if err != nil {
			return ExecutorStateRollbackCustody{}, err
		}
		custody.Artifacts[artifact.ID] = data
	}
	var activeRoots map[string]bool
	var activeRootsErr error
	activeRootsLoaded := false
	isActiveRoot := func(rootPath string) (bool, error) {
		if !activeRootsLoaded {
			activeRoots, activeRootsErr = checkpointActiveOpenTofuRootSet(workspaceRoot, custody.Artifacts, snapshot)
			activeRootsLoaded = true
		}
		if activeRootsErr != nil {
			return false, activeRootsErr
		}
		return activeRoots[rootPath], nil
	}
	for _, captured := range snapshot.RuntimeOpenTofu {
		payload := ExecutorStateRootPayload{ModuleRef: captured.ModuleRef, Root: captured.Root}
		if payload.State, err = readExecutorStateRecoveryBlob(transaction, captured.State); err != nil {
			return ExecutorStateRollbackCustody{}, err
		}
		if payload.Config, err = readExecutorStateRecoveryBlob(transaction, captured.Config); err != nil {
			return ExecutorStateRollbackCustody{}, err
		}
		if captured.Lock != (ExecutorStateBlob{}) {
			if payload.Lock, err = readExecutorStateRecoveryBlob(transaction, captured.Lock); err != nil {
				return ExecutorStateRollbackCustody{}, err
			}
			payload.HasLock = true
		} else {
			// A valid missing lock can only reach this point through an older
			// Owner-signed checkpoint. Supply the lock from the compiled
			// closure when the provider versions match, otherwise from the
			// checkpoint's verified prior release provider manifest offline.
			// Leftover roots from previously removed workloads outside the
			// checkpoint's target layout are skipped rather than blocking a
			// mixed-version checkpoint.
			lock, lockErr := tofu.CanonicalLockForConfiguration(payload.Config)
			if lockErr != nil {
				active, activeErr := isActiveRoot(captured.Root)
				if activeErr != nil {
					return ExecutorStateRollbackCustody{}, activeErr
				}
				if active {
					manifest, manifestErr := store.loadPriorCheckpointProviderManifest(
						context.Background(), workspaceRoot, transaction, snapshot,
					)
					if manifestErr != nil {
						return ExecutorStateRollbackCustody{}, fmt.Errorf(
							"executor state: lockless checkpoint root %s pins a provider version absent from this release and prior release %s provider manifest is unavailable offline: %w",
							captured.Root, snapshot.Release.Version, errors.Join(lockErr, manifestErr),
						)
					}
					lock, lockErr = tofu.ReleaseLockForConfiguration(payload.Config, manifest)
					if lockErr != nil {
						return ExecutorStateRollbackCustody{}, fmt.Errorf(
							"executor state: synthesize lock for lockless checkpoint root %s from prior release %s manifest: %w",
							captured.Root, snapshot.Release.Version, lockErr,
						)
					}
					payload.Lock = lock
					payload.HasLock = true
				}
			} else {
				payload.Lock = lock
				payload.HasLock = true
			}
		}
		if captured.Compose != (ExecutorStateBlob{}) {
			if payload.Compose, err = readExecutorStateRecoveryBlob(transaction, captured.Compose); err != nil {
				return ExecutorStateRollbackCustody{}, err
			}
			payload.HasCompose = true
		}
		if captured.Environment != (ExecutorStateBlob{}) {
			if payload.Environment, err = readExecutorStateRecoveryBlob(transaction, captured.Environment); err != nil {
				return ExecutorStateRollbackCustody{}, err
			}
			payload.HasEnvironment = true
		}
		custody.Roots = append(custody.Roots, payload)
	}
	return custody, nil
}

// inventoryEquivalentIgnoringFreeSpace reports whether two Inventory
// documents carry the same operator authority. Every lifecycle command
// re-attests the measured facts of the node it runs on into the workspace file
// (YAML), while the checkpoint seals the stable projection the current plan was
// generated from (JSON). That projection names every top-level collection, also
// an empty one. On measuredNode the closed list of facts StackKits measures may
// therefore differ, for example after a restart with a new address. Neither
// that, nor the encoding, nor the measured storageCapacity.freeGiB is operator
// authority, nor is the digest of the operations executable in an otherwise
// equal execution channel, which the node agent refreshes after its own update;
// every other added, changed or removed value is an owner's edit.
func inventoryEquivalentIgnoringFreeSpace(current, captured []byte, measuredNode string) bool {
	normalize := func(raw []byte) (any, bool) {
		var decoded any
		if err := yaml.Unmarshal(raw, &decoded); err != nil {
			return nil, false
		}
		encoded, err := json.Marshal(decoded)
		if err != nil {
			return nil, false
		}
		var document map[string]any
		if err := json.Unmarshal(encoded, &document); err != nil || document == nil {
			return nil, false
		}
		for key, value := range document {
			if collection, ok := value.(map[string]any); ok && len(collection) == 0 {
				delete(document, key)
			}
		}
		if nodes, ok := document["nodes"].(map[string]any); ok {
			for _, node := range nodes {
				if fields, ok := node.(map[string]any); ok {
					if capacity, ok := fields["storageCapacity"].(map[string]any); ok {
						delete(capacity, "freeGiB")
					}
				}
			}
		}
		return document, true
	}
	left, ok := normalize(current)
	if !ok {
		return false
	}
	right, ok := normalize(captured)
	if !ok {
		return false
	}
	currentDocument, capturedDocument := left.(map[string]any), right.(map[string]any)
	currentNodes, _ := currentDocument["nodes"].(map[string]any)
	capturedNodes, _ := capturedDocument["nodes"].(map[string]any)
	if measuredNode == "" && len(capturedNodes) == 1 {
		for node := range capturedNodes {
			measuredNode = node
		}
	}
	measured, isNode := currentNodes[measuredNode].(map[string]any)
	recorded, wasNode := capturedNodes[measuredNode].(map[string]any)
	if isNode && wasNode {
		if !hostconformance.OnlyMeasuredFactsDiffer(measured, recorded) {
			return false
		}
		currentNodes[measuredNode] = recorded
	}
	currentChannels, _ := currentDocument["executionChannels"].(map[string]any)
	capturedChannels, _ := capturedDocument["executionChannels"].(map[string]any)
	CopyExecutionChannelDigests(currentChannels, capturedChannels)
	return reflect.DeepEqual(currentDocument, capturedDocument)
}

// measuredInventoryNode is the node whose facts the commands on this server
// measure, or "" when no owner binding names it.
func measuredInventoryNode(workspaceRoot string) string {
	custody, err := localevidence.LoadOwnerCustody(workspaceRoot)
	if err != nil {
		return ""
	}
	return strings.TrimSpace(custody.Binding.NodeRef)
}

// PrepareRollbackRecreatedRoots is the checkpoint-to-current-executor handoff
// after joined generation and before coordinated per-stack execution. It reads
// immutable signed custody again, validates the entire selected batch, restores
// authenticated files and stack definitions, and hands them to their ordinary
// executors under the caller's still-held project locks.
func (store ExecutorStateStore) PrepareRollbackRecreatedRoots(ctx context.Context, workspace, snapshotID string, roots []string, admission *opentofu.GenericRestoreAdmission) error {
	if err := admission.CheckRoots(workspace, roots); err != nil {
		return err
	}
	custody, err := store.LoadRollbackCustody(workspace, snapshotID)
	if err != nil {
		return err
	}
	selectedPayloads, err := selectCustodyRootPayloads(custody, roots)
	if err != nil {
		return err
	}
	providers, err := store.resolveCheckpointProviderClosure(ctx, workspace, custody, selectedPayloads)
	if err != nil {
		return err
	}
	versions := closureProviderVersions(providers)
	batch, err := buildRollbackRecreatedRootsBatch(
		workspace, custody, roots, providers.LockForConfiguration, versions, providers.Directory(),
	)
	if err != nil {
		return err
	}
	// No earlier root is written until every selected identity and closure passed.
	return admission.RecreateOrdinaryRoots(ctx, snapshotID, batch)
}

// PreflightRollbackRecreatedRoots runs the complete validation of
// PrepareRollbackRecreatedRoots read-only before authority restoration or any
// workspace mutation, without unpacking or writing provider mirrors or roots.
func (store ExecutorStateStore) PreflightRollbackRecreatedRoots(ctx context.Context, workspace, snapshotID string, roots []string) error {
	if len(roots) == 0 {
		return nil
	}
	custody, err := store.LoadRollbackCustody(workspace, snapshotID)
	if err != nil {
		return err
	}
	selectedPayloads, err := selectCustodyRootPayloads(custody, roots)
	if err != nil {
		return err
	}
	lockForConfig, versions, err := store.resolveCheckpointProviderManifestValidator(ctx, workspace, custody, selectedPayloads)
	if err != nil {
		return err
	}
	_, err = buildRollbackRecreatedRootsBatch(workspace, custody, roots, lockForConfig, versions, "")
	return err
}

func selectCustodyRootPayloads(custody ExecutorStateRollbackCustody, roots []string) ([]ExecutorStateRootPayload, error) {
	byRoot := make(map[string]ExecutorStateRootPayload, len(custody.Roots))
	for _, candidate := range custody.Roots {
		byRoot[candidate.Root] = candidate
	}
	selected := make([]ExecutorStateRootPayload, 0, len(roots))
	for _, root := range roots {
		payload, found := byRoot[root]
		if !found {
			return nil, fmt.Errorf("checkpoint has no captured OpenTofu root for %s", root)
		}
		selected = append(selected, payload)
	}
	return selected, nil
}

func buildRollbackRecreatedRootsBatch(
	workspace string,
	custody ExecutorStateRollbackCustody,
	roots []string,
	lockForConfig func([]byte) ([]byte, error),
	versions opentofu.CheckpointProviderVersions,
	mirrorDir string,
) ([]opentofu.OrdinaryRootRecreation, error) {
	if custody.Snapshot.GenerationTarget != executorStateTargetTerramate {
		return nil, errors.New("coordinated recreation requires a Terramate checkpoint")
	}
	owner, err := localevidence.LoadOwnerCustody(workspace)
	if err != nil {
		return nil, err
	}
	graph, err := terramatestackgraph.Parse(custody.Artifacts[terramatestackgraph.ArtifactID])
	if err != nil {
		return nil, err
	}
	if graph.PlanHash != custody.Snapshot.Lineage.Binding.PlanHash {
		return nil, errors.New("checkpoint stack graph differs from captured generation authority")
	}
	layout, err := terramatehost.Plan(graph, custody.Artifacts, owner.Binding.SiteRef, owner.Binding.NodeRef)
	if err != nil {
		return nil, err
	}
	batch := make([]opentofu.OrdinaryRootRecreation, 0, len(roots))
	for _, root := range roots {
		var stack terramatestackgraph.Stack
		found := false
		for _, id := range layout.Host.RunOrder {
			candidate, ok := layout.Stack(id)
			if ok && candidate.RuntimeRoot == root && candidate.Role != terramatestackgraph.RoleHost {
				stack, found = candidate, true
				break
			}
		}
		if !found {
			return nil, fmt.Errorf("checkpoint has no local executor stack for %s", root)
		}
		var payload ExecutorStateRootPayload
		found = false
		for _, candidate := range custody.Roots {
			if candidate.Root == root {
				payload, found = candidate, true
				break
			}
		}
		if !found || payload.ModuleRef != stack.ModuleRef || stack.InstanceRef == "" {
			return nil, fmt.Errorf("checkpoint root %s differs from its executor generation identity", root)
		}
		marker := opentofu.RootMarker{SchemaVersion: opentofu.RootMarkerSchemaVersion, ModuleRef: stack.ModuleRef, InstanceRef: stack.InstanceRef, RuntimeDir: path.Base(path.Dir(root))}
		switch stack.Role {
		case terramatestackgraph.RoleCore:
			matched := false
			for _, binding := range opentofu.DefaultModuleBindings() {
				if binding.ModuleRef == stack.ModuleRef {
					expected, err := opentofu.RootRelativePath(binding.RuntimeDir)
					if err != nil {
						return nil, err
					}
					if expected == root {
						marker.ComposeProject = binding.ComposeProject
						matched = true
					}
				}
			}
			if !matched || !bytes.Equal(payload.Config, custody.Artifacts[stack.Artifacts.OpenTofu]) {
				return nil, errors.New("checkpoint Core root does not match its ordinary executor artifact")
			}
		case terramatestackgraph.RoleWorkload:
			matched := false
			for _, raw := range custody.Artifacts {
				bundle, err := architecturev2renderer.ParseApplicationDeliveryWorkloadBundle(raw)
				if err != nil || bundle.ModuleRef != stack.ModuleRef || bundle.WorkloadRef != stack.WorkloadRef {
					continue
				}
				project := "stackkit-" + bundle.WorkloadRef + "-" + bundle.NodeRef
				expected, err := opentofu.WorkloadRootRelativePath(project)
				if err != nil {
					return nil, err
				}
				if expected == root && bundle.WorkloadRef == stack.WorkloadRef && bundle.SiteRef == stack.SiteRef && bundle.NodeRef == stack.NodeRef {
					// The Terramate unit and delivery runtime unit have different
					// instance IDs. Ownership belongs to the verified delivery executor.
					if matched && marker.InstanceRef != bundle.InstanceRef {
						return nil, errors.New("checkpoint workload delivery identity is ambiguous")
					}
					marker.Kind, marker.ComposeProject, marker.InstanceRef = opentofu.RootKindWorkload, project, bundle.InstanceRef
					matched = true
				}
			}
			if !matched {
				return nil, errors.New("checkpoint workload has no matching ordinary delivery identity")
			}
			if !payload.HasCompose || !payload.HasEnvironment {
				return nil, errors.New("checkpoint workload lacks its captured Compose/environment ownership")
			}
			marker.Execution, err = opentofu.ValidateOrdinaryWorkloadCheckpoint(marker.ModuleRef, marker.ComposeProject, versions, payload.Config, payload.Compose)
			if err != nil {
				return nil, err
			}
		case terramatestackgraph.RoleEdge, terramatestackgraph.RoleFederation:
			expected, err := opentofu.ModuleRootRelativePath(stack.ModuleRef)
			if err != nil {
				return nil, err
			}
			if expected != root {
				return nil, errors.New("checkpoint contract root differs from its ordinary executor")
			}
			marker.Kind = opentofu.RootKindModule
			marker.InstanceRef, err = checkpointRuntimeInstance(custody.Artifacts["resolved-plan"], stack)
			if err != nil {
				return nil, err
			}
		default:
			return nil, errors.New("checkpoint stack has no ordinary executor recreation")
		}
		stackFile, ok := custody.Artifacts[stack.Artifacts.Stack]
		if !ok || len(stackFile) == 0 {
			return nil, errors.New("checkpoint executor has no runnable stack definition")
		}
		synthesizedLock, err := lockForConfig(payload.Config)
		if err != nil {
			return nil, fmt.Errorf("checkpoint root %s requires providers absent from the verified checkpoint mirror: %w", root, err)
		}
		files := map[string][]byte{path.Join(root, opentofu.StateFile): payload.State, path.Join(root, opentofu.ConfigFile): payload.Config,
			path.Join(root, opentofu.StackFile): stackFile}
		if mirrorDir != "" {
			files[path.Join(root, opentofu.CLIConfigFile)] = tofu.OfflineCLIConfig(mirrorDir)
		}
		if payload.HasLock {
			files[path.Join(root, opentofu.LockFile)] = payload.Lock
		} else {
			files[path.Join(root, opentofu.LockFile)] = synthesizedLock
		}
		if payload.HasCompose {
			files[path.Join(path.Dir(root), opentofu.ComposeFile)] = payload.Compose
		}
		if payload.HasEnvironment {
			files[path.Join(path.Dir(root), opentofu.EnvFile)] = payload.Environment
		}
		batch = append(batch, opentofu.OrdinaryRootRecreation{RuntimeRoot: root, Marker: marker, Files: files})
	}
	return batch, nil
}

// Contract roots belong to the runtime unit, not the separate Terramate unit.
// The captured canonical plan is already covered by the checkpoint signature
// and blob digests. Ambiguous runtime ownership is refused.
func checkpointRuntimeInstance(canonical []byte, stack terramatestackgraph.Stack) (string, error) {
	var plan struct {
		Modules []struct {
			ID          string `json:"id"`
			RenderUnits []struct {
				ApplyMode string `json:"applyMode"`
				Instances []struct {
					ID      string `json:"id"`
					SiteRef string `json:"siteRef"`
					NodeRef string `json:"nodeRef"`
				} `json:"instances"`
			} `json:"renderUnits"`
		} `json:"modules"`
	}
	if err := json.Unmarshal(canonical, &plan); err != nil {
		return "", err
	}
	instance := ""
	for _, module := range plan.Modules {
		if module.ID != stack.ModuleRef {
			continue
		}
		for _, unit := range module.RenderUnits {
			if unit.ApplyMode != "" && unit.ApplyMode != "runtime" {
				continue
			}
			for _, candidate := range unit.Instances {
				if candidate.SiteRef != stack.SiteRef || candidate.NodeRef != stack.NodeRef {
					continue
				}
				if instance != "" && instance != candidate.ID {
					return "", errors.New("checkpoint contract runtime identity is ambiguous")
				}
				instance = candidate.ID
			}
		}
	}
	if instance == "" {
		return "", errors.New("checkpoint contract has no matching runtime executor")
	}
	return instance, nil
}

func snapshotKeptProviderMirrors(workspace string) map[string]struct{} {
	existing := map[string]struct{}{}
	entries, err := os.ReadDir(tofu.KeptProviderMirrorsDir(workspace))
	if err != nil {
		return existing
	}
	for _, entry := range entries {
		if entry.IsDir() && strings.HasPrefix(entry.Name(), "sha256-") {
			existing[filepath.Join(tofu.KeptProviderMirrorsDir(workspace), entry.Name())] = struct{}{}
		}
	}
	return existing
}

// checkpointActiveOpenTofuRootSet returns the set of workspace-relative
// OpenTofu roots that snapshot's target stack layout actually uses.
// CollectOpenTofuRootStates captures every marked root on disk, including
// leftover roots of previously removed workloads that stay pinned to an older
// provider version after an upgrade; provider checks must inspect only active
// target-layout roots so a mixed checkpoint remains recoverable.
func checkpointActiveOpenTofuRootSet(
	workspaceRoot string,
	artifacts map[string][]byte,
	snapshot ExecutorStateSnapshot,
) (map[string]bool, error) {
	active := make(map[string]bool, len(snapshot.RuntimeOpenTofu))
	if snapshot.GenerationTarget == executorStateTargetTerramate {
		rawGraph, ok := artifacts[terramatestackgraph.ArtifactID]
		if !ok || len(rawGraph) == 0 {
			return nil, errors.New("executor state: Terramate checkpoint lacks its stack graph artifact")
		}
		graph, err := terramatestackgraph.Parse(rawGraph)
		if err != nil {
			return nil, fmt.Errorf("executor state: parse checkpoint stack graph: %w", err)
		}
		owner, err := localevidence.LoadOwnerCustody(workspaceRoot)
		if err != nil {
			return nil, fmt.Errorf("executor state: verify Owner custody for checkpoint layout: %w", err)
		}
		layout, err := terramatehost.Plan(graph, artifacts, owner.Binding.SiteRef, owner.Binding.NodeRef)
		if err != nil {
			return nil, fmt.Errorf("executor state: derive checkpoint host layout: %w", err)
		}
		for _, root := range terramatehost.LayoutRuntimeRoots(layout) {
			active[root] = true
		}
		return active, nil
	}
	// Non-Terramate OpenTofu checkpoint: Core roots and contract roots stay
	// active, while workload roots under applications/ are active only when
	// snapshot.Artifacts carries their matching workload delivery bundle.
	activeWorkloads := make(map[string]bool)
	for _, raw := range artifacts {
		bundle, err := architecturev2renderer.ParseApplicationDeliveryWorkloadBundle(raw)
		if err != nil || bundle.WorkloadRef == "" || bundle.NodeRef == "" {
			continue
		}
		project := "stackkit-" + bundle.WorkloadRef + "-" + bundle.NodeRef
		if rel, err := opentofu.WorkloadRootRelativePath(project); err == nil {
			activeWorkloads[rel] = true
		}
	}
	for _, captured := range snapshot.RuntimeOpenTofu {
		match := executorStateOpenTofuRootPattern.FindStringSubmatch(captured.Root)
		if match == nil {
			continue
		}
		if match[1] == opentofu.ApplicationsDir {
			if activeWorkloads[captured.Root] {
				active[captured.Root] = true
			}
			continue
		}
		active[captured.Root] = true
	}
	return active, nil
}

func readCheckpointArtifacts(transaction *confinedfs.Transaction, snapshot ExecutorStateSnapshot) (map[string][]byte, error) {
	artifacts := make(map[string][]byte, len(snapshot.Artifacts))
	for _, artifact := range snapshot.Artifacts {
		data, err := readExecutorStateRecoveryBlob(transaction, artifact)
		if err != nil {
			return nil, err
		}
		artifacts[artifact.ID] = data
	}
	return artifacts, nil
}

func filterActiveRoots[T any](
	workspaceRoot string,
	artifacts map[string][]byte,
	snapshot ExecutorStateSnapshot,
	roots []T,
	rootPath func(T) string,
) ([]T, error) {
	activeSet, err := checkpointActiveOpenTofuRootSet(workspaceRoot, artifacts, snapshot)
	if err != nil {
		return nil, err
	}
	filtered := make([]T, 0, len(roots))
	for _, root := range roots {
		if activeSet[rootPath(root)] {
			filtered = append(filtered, root)
		}
	}
	return filtered, nil
}

var errOtherProviderSet = errors.New("the captured executable ships another OpenTofu provider set than this installation")

// shipsCurrentProviderSet reports whether a captured executable embeds exactly
// this CLI's provider manifest. Only then can it run on this installation's
// mirror: a release accepts no mirror whose manifest differs from its own, also
// when the roots of the home use none of the providers that changed.
func shipsCurrentProviderSet(executable []byte) bool {
	return bytes.Contains(executable, tofu.CanonicalProviderManifest())
}

// installationClosureFor returns this installation's verified provider closure
// when the checkpoint's release runs on it and it satisfies every given root.
// A nil closure without an error means that the checkpoint needs its own
// release's provider set.
func installationClosureFor(workspace string, snapshot ExecutorStateSnapshot, roots []ExecutorStateRootPayload) (closure *tofu.ProviderClosure, reason, returnErr error) {
	root, err := confinedfs.Open(workspace)
	if err != nil {
		return nil, nil, err
	}
	defer func() { returnErr = errors.Join(returnErr, root.Close()) }()
	transaction, err := root.BeginTransaction()
	if err != nil {
		return nil, nil, err
	}
	defer func() { returnErr = errors.Join(returnErr, transaction.Close()) }()
	executable, err := readExecutorStateRecoveryBlob(transaction, snapshot.Executable.Blob)
	if err != nil {
		return nil, nil, err
	}
	if !shipsCurrentProviderSet(executable) {
		return nil, errOtherProviderSet, nil
	}
	mirror, ok := tofu.PackagedProvidersDir()
	if !ok {
		return nil, tofu.ErrProviderMirrorMissing, nil
	}
	installed, err := tofu.LoadProviderClosure(mirror)
	if err != nil {
		return nil, err, nil
	}
	if err := closureSatisfiesRoots(installed, roots); err != nil {
		return nil, err, nil
	}
	return installed, nil, nil
}

// stageRunningExecutableRecoveryProviderMirror resolves the verified offline
// provider mirror for a RunningExecutable OpenTofu checkpoint before outbound
// suspension or any workspace mutation. It inspects only the active roots of
// the checkpoint's target layout and checks, in order: a verified kept mirror
// matching the captured executable, the running CLI's compiled provider set,
// or a Sigstore-verified release archive in .stackkit/releases whose stackkit
// digest equals the captured executable. Without a matching offline source it
// refuses with a clear message and changes nothing.
func stageRunningExecutableRecoveryProviderMirror(
	ctx context.Context,
	workspaceRoot string,
	snapshot ExecutorStateSnapshot,
	attestations releaseindex.AttestationVerifier,
	tempRoot string,
) (createdKeptMirror string, stagedTofu bool, returnErr error) {
	root, err := confinedfs.Open(workspaceRoot)
	if err != nil {
		return "", false, err
	}
	defer func() { returnErr = errors.Join(returnErr, root.Close()) }()
	transaction, err := root.BeginTransaction()
	if err != nil {
		return "", false, err
	}
	defer func() { returnErr = errors.Join(returnErr, transaction.Close()) }()
	executable, err := readExecutorStateRecoveryBlob(transaction, snapshot.Executable.Blob)
	if err != nil {
		return "", false, err
	}
	artifacts, err := readCheckpointArtifacts(transaction, snapshot)
	if err != nil {
		return "", false, err
	}
	activeRoots, err := filterActiveRoots(workspaceRoot, artifacts, snapshot, snapshot.RuntimeOpenTofu, func(r ExecutorStateOpenTofuRoot) string { return r.Root })
	if err != nil {
		return "", false, err
	}
	activeConfigs := make([]struct {
		root   string
		config []byte
	}, 0, len(activeRoots))
	for _, captured := range activeRoots {
		config, readErr := readExecutorStateRecoveryBlob(transaction, captured.Config)
		if readErr != nil {
			return "", false, readErr
		}
		activeConfigs = append(activeConfigs, struct {
			root   string
			config []byte
		}{root: captured.Root, config: config})
	}
	if mirror, manifest, ok := recoveredReleaseProviderMirrorManifest(workspaceRoot, executable); ok {
		for _, item := range activeConfigs {
			if _, err := tofu.ReleaseLockForConfiguration(item.config, manifest); err != nil {
				return "", false, fmt.Errorf(
					"executor state: verified provider mirror for checkpoint release %s does not satisfy active root %s: %w",
					snapshot.Release.Version, item.root, err,
				)
			}
		}
		return "", false, writeReleaseProviderMirrorFile(tempRoot, mirror)
	}
	var canonicalErr error
	var mismatchRoot string
	if !shipsCurrentProviderSet(executable) {
		canonicalErr, mismatchRoot = errOtherProviderSet, "(any)"
		if len(activeConfigs) > 0 {
			mismatchRoot = activeConfigs[0].root
		}
	}
	for _, item := range activeConfigs {
		if canonicalErr != nil {
			break
		}
		if _, err := tofu.CanonicalLockForConfiguration(item.config); err != nil {
			canonicalErr, mismatchRoot = err, item.root
			break
		}
	}
	if canonicalErr == nil {
		return "", false, nil
	}
	// The checkpoint's release ships another provider set than this CLI and no
	// kept mirror exists. Check for a Sigstore-verified release archive in
	// .stackkit/releases whose stackkit digest equals the captured executable.
	if attestations != nil {
		absWorkspace, absErr := filepath.Abs(workspaceRoot)
		if absErr != nil {
			absWorkspace = workspaceRoot
		}
		beforeMirrors := snapshotKeptProviderMirrors(absWorkspace)
		manifest, hasTofu, archiveErr := stageRunningExecutableFromVerifiedArchive(
			ctx, workspaceRoot, snapshot, attestations, tempRoot,
		)
		if archiveErr == nil {
			var newlyCreated string
			if mirror, ok, mirrorErr := releaseProviderMirrorFor(filepath.Join(tempRoot, "stackkit")); mirrorErr == nil && ok {
				if _, existed := beforeMirrors[mirror]; !existed && strings.HasPrefix(mirror, tofu.KeptProviderMirrorsDir(absWorkspace)+string(filepath.Separator)) {
					newlyCreated = mirror
				}
			}
			for _, item := range activeConfigs {
				if _, err := tofu.ReleaseLockForConfiguration(item.config, manifest); err != nil {
					if newlyCreated != "" {
						_ = os.RemoveAll(newlyCreated)
					}
					return "", false, fmt.Errorf(
						"executor state: verified release archive for %s does not satisfy active root %s: %w",
						snapshot.Release.Version, item.root, err,
					)
				}
			}
			return newlyCreated, hasTofu, nil
		}
		return "", false, fmt.Errorf(
			"executor state: running-executable checkpoint release %s active root %s requires a prior OpenTofu provider version absent from this installation; rolling back requires a verified release archive in .stackkit/releases matching the captured executable digest (or a verified kept mirror): %w",
			snapshot.Release.Version, mismatchRoot, errors.Join(canonicalErr, archiveErr),
		)
	}
	return "", false, fmt.Errorf(
		"executor state: running-executable checkpoint release %s active root %s requires a prior OpenTofu provider version absent from this installation; rolling back requires a verified release archive in .stackkit/releases matching the captured executable digest (or a verified kept mirror): %w",
		snapshot.Release.Version, mismatchRoot, canonicalErr,
	)
}

// stageRunningExecutableFromVerifiedArchive stages OpenTofu and the verified
// provider mirror for a running-executable checkpoint when workspace release
// custody holds a Sigstore-verified archive whose stackkit (and stackkit-server
// when captured) digest equals the checkpoint's captured executable.
func stageRunningExecutableFromVerifiedArchive(
	ctx context.Context,
	workspaceRoot string,
	snapshot ExecutorStateSnapshot,
	attestations releaseindex.AttestationVerifier,
	dir string,
) (manifest []byte, stagedTofu bool, err error) {
	// Verify the archive's Sigstore attestation, receipt consistency, exact
	// stackkit (and stackkit-server) digests, and provider mirror inside a
	// throwaway directory BEFORE staging tofu or persisting a durable mirror.
	manifest, err = readArchiveProviderManifest(ctx, workspaceRoot, snapshot, attestations)
	if err != nil {
		return nil, false, err
	}
	workspace, err := filepath.Abs(workspaceRoot)
	if err != nil {
		return nil, false, err
	}
	release := snapshot.Release
	installDir, err := releaseindex.CacheInstallationDirectory(
		filepath.Join(workspace, ".stackkit", "releases"), release.Kit, release.Version, release.Platform,
	)
	if err != nil {
		return nil, false, fmt.Errorf("locate release %s in .stackkit/releases: %w", release.Version, err)
	}
	err = (releaseindex.Installer{Attestations: attestations}).InspectInstalled(
		ctx, installDir, func(proof releaseindex.VerifiedInstallation) error {
			return proof.Inspect(func(receipt releaseindex.Receipt, asset releaseindex.Asset, archiveReader io.Reader) error {
				if err := validateVerifiedReleaseProofReceipt(receipt, asset); err != nil {
					return err
				}
				if receipt.Kit != release.Kit || receipt.Version != release.Version || receipt.Platform != release.Platform {
					return errors.New("verified release archive kit, version or platform differs from checkpoint")
				}
				archiveExecutable, archiveServer, extractErr := inspectVerifiedArchiveExecutables(
					archiveReader, asset.Archive.Name, asset.Archive.SHA256, release.Platform, dir,
					func(extractRoot string) error {
						return stageReleaseProviderMirror(extractRoot, dir, receipt)
					},
				)
				if extractErr != nil {
					return extractErr
				}
				if executorStateDigest(archiveExecutable) != snapshot.Executable.Blob.SHA256 {
					return errors.New("verified release archive stackkit executable digest differs from checkpoint")
				}
				if snapshot.Executable.Server != nil {
					if archiveServer == nil || executorStateDigest(archiveServer) != snapshot.Executable.Server.SHA256 {
						return errors.New("verified release archive stackkit-server digest differs from checkpoint")
					}
				}
				return nil
			})
		},
	)
	if err != nil {
		return nil, false, err
	}
	_, tofuErr := os.Lstat(filepath.Join(dir, executorStateOpenTofuExecutablePath(release.Platform)))
	return manifest, tofuErr == nil, nil
}

func validateVerifiedReleaseProofReceipt(receipt releaseindex.Receipt, asset releaseindex.Asset) error {
	if asset.Kit != receipt.Kit ||
		asset.Version != receipt.Version ||
		asset.Channel != receipt.Channel ||
		asset.Platform != receipt.Platform ||
		asset.Archive.SHA256 != receipt.ArchiveSHA256 ||
		asset.SBOM.SHA256 != receipt.SBOMSHA256 ||
		asset.Attestation.SHA256 != receipt.AttestationSHA256 {
		return errors.New("executor state: verified installed release proof is internally inconsistent")
	}
	return nil
}

// loadPriorCheckpointProviderManifest resolves the authenticated provider
// manifest of snapshot's release offline without persisting any unpacked
// provider binaries to disk.
func (store ExecutorStateStore) loadPriorCheckpointProviderManifest(
	ctx context.Context,
	workspaceRoot string,
	transaction *confinedfs.Transaction,
	snapshot ExecutorStateSnapshot,
) ([]byte, error) {
	executable, err := readExecutorStateRecoveryBlob(transaction, snapshot.Executable.Blob)
	if err != nil {
		return nil, err
	}
	if _, manifest, ok := recoveredReleaseProviderMirrorManifest(workspaceRoot, executable); ok {
		return manifest, nil
	}
	if store.Attestations == nil {
		return nil, fmt.Errorf("verifying prior release %s archive requires an attestation verifier", snapshot.Release.Version)
	}
	return readArchiveProviderManifest(ctx, workspaceRoot, snapshot, store.Attestations)
}

// readArchiveProviderManifest verifies the release archive in .stackkit/releases
// against snapshot's release authority and executable digest(s), checks its
// packaged provider mirror inside a private temporary directory, and returns
// only the verified manifest bytes without leaving unpacked binaries on disk.
func readArchiveProviderManifest(
	ctx context.Context,
	workspaceRoot string,
	snapshot ExecutorStateSnapshot,
	attestations releaseindex.AttestationVerifier,
) ([]byte, error) {
	if attestations == nil {
		return nil, errors.New("executor state: verifying a release archive requires an attestation verifier")
	}
	workspace, err := filepath.Abs(workspaceRoot)
	if err != nil {
		return nil, err
	}
	release := snapshot.Release
	runningExec := release.Authority == ExecutorStateReleaseRunningExecutable
	installDir, err := releaseindex.CacheInstallationDirectory(
		filepath.Join(workspace, ".stackkit", "releases"), release.Kit, release.Version, release.Platform,
	)
	if err != nil {
		return nil, fmt.Errorf("locate release %s in .stackkit/releases: %w", release.Version, err)
	}
	tempDir, err := os.MkdirTemp("", "stackkit-archive-manifest-")
	if err != nil {
		return nil, err
	}
	defer func() { _ = os.RemoveAll(tempDir) }()
	var manifest []byte
	err = (releaseindex.Installer{Attestations: attestations}).InspectInstalled(
		ctx, installDir, func(proof releaseindex.VerifiedInstallation) error {
			return proof.Inspect(func(receipt releaseindex.Receipt, asset releaseindex.Asset, archiveReader io.Reader) error {
				if err := validateVerifiedReleaseProofReceipt(receipt, asset); err != nil {
					return err
				}
				if runningExec {
					if receipt.Kit != release.Kit || receipt.Version != release.Version || receipt.Platform != release.Platform {
						return errors.New("verified release archive kit, version or platform differs from checkpoint")
					}
				} else {
					verified := ExecutorStateRelease{
						Kit: receipt.Kit, Version: receipt.Version, Channel: receipt.Channel, Platform: receipt.Platform,
						ArchiveSHA256:          executorStateReleaseDigest(asset.Archive.SHA256),
						SBOMSHA256:             executorStateReleaseDigest(asset.SBOM.SHA256),
						AttestationSHA256:      executorStateReleaseDigest(asset.Attestation.SHA256),
						TrustedRootSHA256:      executorStateReleaseDigest(receipt.TrustedRootSHA256),
						IndexSHA256:            executorStateReleaseDigest(receipt.IndexSHA256),
						IndexAttestationSHA256: executorStateReleaseDigest(receipt.IndexAttestationSHA256),
						AttestationIssuer:      asset.Attestation.Issuer,
						CertificateIdentity:    asset.Attestation.CertificateIdentity,
						AttestationSubject:     asset.Attestation.Subject, PredicateType: asset.Attestation.PredicateType,
					}
					if verified != release {
						return errors.New("verified release archive differs from the checkpoint release")
					}
				}
				archiveExecutable, archiveServer, extractErr := inspectVerifiedArchiveExecutables(
					archiveReader, asset.Archive.Name, asset.Archive.SHA256, release.Platform, tempDir,
					func(extractRoot string) error {
						extracted := filepath.Join(extractRoot, tofu.ProvidersDirName)
						raw, readErr := tofu.ReadProviderManifest(extracted)
						if readErr != nil {
							return fmt.Errorf("read verified release provider manifest: %w", readErr)
						}
						if verifyErr := tofu.VerifyReleaseProviderMirror(extracted, raw); verifyErr != nil {
							return fmt.Errorf("verify release provider mirror: %w", verifyErr)
						}
						manifest = append([]byte(nil), raw...)
						return nil
					},
				)
				if extractErr != nil {
					return extractErr
				}
				if executorStateDigest(archiveExecutable) != snapshot.Executable.Blob.SHA256 {
					return errors.New("verified release archive stackkit executable digest differs from checkpoint")
				}
				if runningExec && snapshot.Executable.Server != nil {
					if archiveServer == nil || executorStateDigest(archiveServer) != snapshot.Executable.Server.SHA256 {
						return errors.New("verified release archive stackkit-server digest differs from checkpoint")
					}
				}
				return nil
			})
		},
	)
	if err != nil {
		if runningExec {
			return nil, fmt.Errorf("no verified release archive in .stackkit/releases matches running-executable checkpoint %s: %w", release.Version, err)
		}
		return nil, fmt.Errorf("verify prior release %s provider manifest: %w", release.Version, err)
	}
	if len(manifest) == 0 {
		return nil, fmt.Errorf("verified release archive %s ships no OpenTofu provider manifest", release.Version)
	}
	return manifest, nil
}

func closureSatisfiesRoots(closure *tofu.ProviderClosure, roots []ExecutorStateRootPayload) error {
	for _, root := range roots {
		if _, err := closure.LockForConfiguration(root.Config); err != nil {
			return fmt.Errorf("root %s: %w", root.Root, err)
		}
	}
	return nil
}

func closureProviderVersions(closure *tofu.ProviderClosure) opentofu.CheckpointProviderVersions {
	local, _ := closure.ProviderVersion("hashicorp/local")
	docker, _ := closure.ProviderVersion("kreuzwerker/docker")
	return opentofu.CheckpointProviderVersions{Local: local, Docker: docker, Release: true}
}

// resolveCheckpointProviderManifestValidator returns a read-only lock validator
// and the provider version pins for selectedRoots without unpacking or
// persisting any provider binaries to disk.
func (store ExecutorStateStore) resolveCheckpointProviderManifestValidator(
	ctx context.Context,
	workspace string,
	custody ExecutorStateRollbackCustody,
	selectedRoots []ExecutorStateRootPayload,
) (lockForConfig func([]byte) ([]byte, error), versions opentofu.CheckpointProviderVersions, returnErr error) {
	installed, _, err := installationClosureFor(workspace, custody.Snapshot, selectedRoots)
	if err != nil {
		return nil, versions, err
	}
	if installed != nil {
		return installed.LockForConfiguration, closureProviderVersions(installed), nil
	}
	root, err := confinedfs.Open(workspace)
	if err != nil {
		return nil, versions, err
	}
	defer func() { returnErr = errors.Join(returnErr, root.Close()) }()
	transaction, err := root.BeginTransaction()
	if err != nil {
		return nil, versions, err
	}
	defer func() { returnErr = errors.Join(returnErr, transaction.Close()) }()
	manifest, err := store.loadPriorCheckpointProviderManifest(ctx, workspace, transaction, custody.Snapshot)
	if err != nil {
		return nil, versions, fmt.Errorf(
			"checkpoint release %s requires an offline OpenTofu provider mirror that is unavailable: %w",
			custody.Snapshot.Release.Version, err,
		)
	}
	for _, payload := range selectedRoots {
		if _, err := tofu.ReleaseLockForConfiguration(payload.Config, manifest); err != nil {
			return nil, versions, fmt.Errorf(
				"verified provider manifest for checkpoint release %s does not satisfy root %s: %w",
				custody.Snapshot.Release.Version, payload.Root, err,
			)
		}
	}
	return func(config []byte) ([]byte, error) {
		return tofu.ReleaseLockForConfiguration(config, manifest)
	}, opentofu.ReleaseCheckpointProviderVersions(manifest), nil
}

// resolveCheckpointProviderClosure returns the verified offline ProviderClosure
// that satisfies every root in selectedRoots: the installation mirror when it
// matches their provider pins, otherwise the verified kept mirror or the
// verified release archive's mirror in workspace release custody.
func (store ExecutorStateStore) resolveCheckpointProviderClosure(
	ctx context.Context,
	workspace string,
	custody ExecutorStateRollbackCustody,
	selectedRoots []ExecutorStateRootPayload,
) (*tofu.ProviderClosure, error) {
	installed, installErr, err := installationClosureFor(workspace, custody.Snapshot, selectedRoots)
	if err != nil {
		return nil, err
	}
	if installed != nil {
		return installed, nil
	}

	readExecutable := func() ([]byte, error) {
		root, err := confinedfs.Open(workspace)
		if err != nil {
			return nil, err
		}
		defer func() { _ = root.Close() }()
		transaction, err := root.BeginTransaction()
		if err != nil {
			return nil, err
		}
		defer func() { _ = transaction.Close() }()
		return readExecutorStateRecoveryBlob(transaction, custody.Snapshot.Executable.Blob)
	}
	executable, err := readExecutable()
	if err != nil {
		return nil, err
	}
	if mirror, manifest, ok := recoveredReleaseProviderMirrorManifest(workspace, executable); ok {
		closure, err := tofu.LoadReleaseProviderClosure(mirror, manifest)
		if err != nil {
			return nil, err
		}
		if err := closureSatisfiesRoots(closure, selectedRoots); err != nil {
			return nil, fmt.Errorf("verified kept provider mirror for release %s does not satisfy selected checkpoint roots: %w", custody.Snapshot.Release.Version, err)
		}
		return closure, nil
	}
	if store.Attestations != nil {
		mirror, manifest, err := stageCheckpointArchiveMirror(ctx, workspace, custody.Snapshot, store.Attestations)
		if err != nil {
			return nil, err
		}
		closure, err := tofu.LoadReleaseProviderClosure(mirror, manifest)
		if err != nil {
			return nil, err
		}
		if err := closureSatisfiesRoots(closure, selectedRoots); err != nil {
			return nil, fmt.Errorf("verified archive provider mirror for release %s does not satisfy selected checkpoint roots: %w", custody.Snapshot.Release.Version, err)
		}
		return closure, nil
	}
	return nil, fmt.Errorf(
		"checkpoint release %s requires an offline OpenTofu provider mirror that is unavailable: %w",
		custody.Snapshot.Release.Version, installErr,
	)
}

// VerifyRollbackProviderAvailability is a read-only preflight proving that an
// offline rollback to snapshotID has a verified provider mirror for every
// active OpenTofu root in the checkpoint's target layout, before a lifecycle
// mutation or rollback journal is opened. It never unpacks or persists a prior
// provider mirror to disk.
func (store ExecutorStateStore) VerifyRollbackProviderAvailability(
	ctx context.Context,
	workspaceRoot string,
	snapshotID string,
) error {
	snapshot, err := store.Load(workspaceRoot, snapshotID)
	if err != nil {
		return err
	}
	if !executorStateTargetExecutesOpenTofu(snapshot.GenerationTarget) {
		return nil
	}
	custody, err := store.LoadRollbackCustody(workspaceRoot, snapshotID)
	if err != nil {
		return err
	}
	activeRoots, err := filterActiveRoots(workspaceRoot, custody.Artifacts, custody.Snapshot, custody.Roots, func(r ExecutorStateRootPayload) string { return r.Root })
	if err != nil {
		return err
	}
	installed, _, err := installationClosureFor(workspaceRoot, custody.Snapshot, activeRoots)
	if err != nil {
		return err
	}
	if installed != nil {
		return nil
	}
	root, err := confinedfs.Open(workspaceRoot)
	if err != nil {
		return err
	}
	defer func() { _ = root.Close() }()
	transaction, err := root.BeginTransaction()
	if err != nil {
		return err
	}
	defer func() { _ = transaction.Close() }()
	manifest, err := store.loadPriorCheckpointProviderManifest(ctx, workspaceRoot, transaction, custody.Snapshot)
	if err != nil {
		return fmt.Errorf(
			"offline rollback to checkpoint release %s cannot run without its verified OpenTofu provider mirror: %w",
			custody.Snapshot.Release.Version, err,
		)
	}
	for _, payload := range activeRoots {
		if _, err := tofu.ReleaseLockForConfiguration(payload.Config, manifest); err != nil {
			return fmt.Errorf(
				"offline rollback to checkpoint release %s cannot satisfy active root %s with its verified provider manifest: %w",
				custody.Snapshot.Release.Version, payload.Root, err,
			)
		}
	}
	return nil
}

// readAppliedDestroyRoot returns the config and optional lock of an applied
// on-disk OpenTofu root (one with both main.tf and terraform.tfstate). Roots
// without an applied state return applied=false so ActionDestroyed only
// removes the directory without invoking tofu.
func readAppliedDestroyRoot(workspaceRoot, runtimeRoot string) (config, lock []byte, applied bool, err error) {
	root, err := confinedfs.Open(workspaceRoot)
	if err != nil {
		return nil, nil, false, err
	}
	defer func() { _ = root.Close() }()
	tx, err := root.BeginTransaction()
	if err != nil {
		return nil, nil, false, err
	}
	defer func() { _ = tx.Close() }()
	configPath := path.Join(runtimeRoot, opentofu.ConfigFile)
	statePath := path.Join(runtimeRoot, opentofu.StateFile)
	config, _, err = tx.ReadStableBounded(configPath, executorStateMaxBlobBytes)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil, false, nil
	}
	if err != nil {
		return nil, nil, false, err
	}
	if _, _, stateErr := tx.ReadStableBounded(statePath, executorStateMaxBlobBytes); errors.Is(stateErr, os.ErrNotExist) {
		return nil, nil, false, nil
	} else if stateErr != nil {
		return nil, nil, false, stateErr
	}
	lock, _, err = tx.ReadStableBounded(path.Join(runtimeRoot, opentofu.LockFile), executorStateMaxBlobBytes)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, nil, false, err
	}
	return config, lock, true, nil
}

func stageCheckpointArchiveMirror(
	ctx context.Context,
	workspace string,
	snapshot ExecutorStateSnapshot,
	attestations releaseindex.AttestationVerifier,
) (string, []byte, error) {
	stageDir, err := os.MkdirTemp("", "stackkit-checkpoint-mirror-")
	if err != nil {
		return "", nil, err
	}
	defer func() { _ = os.RemoveAll(stageDir) }()
	if snapshot.Release.Authority == ExecutorStateReleaseRunningExecutable {
		if _, _, err := stageRunningExecutableFromVerifiedArchive(ctx, workspace, snapshot, attestations, stageDir); err != nil {
			return "", nil, err
		}
	} else {
		archiveExecutable, err := stagePriorReleaseOpenTofu(ctx, workspace, snapshot.Release, attestations, stageDir)
		if err != nil {
			return "", nil, err
		}
		if executorStateDigest(archiveExecutable) != snapshot.Executable.Blob.SHA256 {
			return "", nil, errors.New("executor state: checkpoint release archive executable differs from checkpoint")
		}
	}
	mirror, ok, err := releaseProviderMirrorFor(filepath.Join(stageDir, "stackkit"))
	if err != nil {
		return "", nil, err
	}
	if !ok {
		return "", nil, fmt.Errorf("prior release %s archive ships no OpenTofu provider mirror", snapshot.Release.Version)
	}
	manifest, err := tofu.ReadProviderManifest(mirror)
	if err != nil {
		return "", nil, err
	}
	return mirror, manifest, nil
}

func matchingVerifiedMirrorOnDisk(workspaceRoot string, config, lock []byte) (string, bool) {
	mirror, _, ok := findVerifiedMirrorOnDisk(workspaceRoot, func(manifest []byte) bool {
		return tofu.ManifestSatisfiesRoot(config, lock, manifest) == nil
	})
	return mirror, ok
}

// PreflightDestroyRoots verifies read-only that every applied on-disk root
// scheduled for ActionDestroyed has a verified offline provider mirror
// matching that root's own configuration and lock, before StackSpec/Inventory
// are restored or outbound is suspended.
func (store ExecutorStateStore) PreflightDestroyRoots(
	ctx context.Context,
	workspaceRoot, snapshotID string,
	roots []string,
) error {
	if len(roots) == 0 {
		return nil
	}
	var checkpointManifest []byte
	var checkpointManifestLoaded bool
	var checkpointManifestErr error
	loadCheckpointManifest := func() ([]byte, error) {
		if checkpointManifestLoaded {
			return checkpointManifest, checkpointManifestErr
		}
		checkpointManifestLoaded = true
		snapshot, err := store.Load(workspaceRoot, snapshotID)
		if err != nil {
			checkpointManifestErr = err
			return nil, err
		}
		root, err := confinedfs.Open(workspaceRoot)
		if err != nil {
			checkpointManifestErr = err
			return nil, err
		}
		defer func() { _ = root.Close() }()
		tx, err := root.BeginTransaction()
		if err != nil {
			checkpointManifestErr = err
			return nil, err
		}
		defer func() { _ = tx.Close() }()
		checkpointManifest, checkpointManifestErr = store.loadPriorCheckpointProviderManifest(ctx, workspaceRoot, tx, snapshot)
		return checkpointManifest, checkpointManifestErr
	}
	for _, runtimeRoot := range roots {
		config, lock, applied, err := readAppliedDestroyRoot(workspaceRoot, runtimeRoot)
		if err != nil {
			return fmt.Errorf("preflight destroyed root %s: %w", runtimeRoot, err)
		}
		if !applied {
			continue
		}
		if _, ok := matchingVerifiedMirrorOnDisk(workspaceRoot, config, lock); ok {
			continue
		}
		manifest, manifestErr := loadCheckpointManifest()
		if manifestErr == nil && tofu.ManifestSatisfiesRoot(config, lock, manifest) == nil {
			continue
		}
		return fmt.Errorf(
			"offline rollback cannot destroy root %s: no verified offline OpenTofu provider mirror matches its configuration and lock",
			runtimeRoot,
		)
	}
	return nil
}

// ResolveDestroyRootProviderMirror returns the verified offline provider mirror
// matching an applied on-disk root's own configuration and lock for ActionDestroyed.
func (store ExecutorStateStore) ResolveDestroyRootProviderMirror(
	ctx context.Context,
	workspaceRoot, snapshotID, runtimeRoot string,
) (string, error) {
	config, lock, applied, err := readAppliedDestroyRoot(workspaceRoot, runtimeRoot)
	if err != nil || !applied {
		return "", err
	}
	if mirror, ok := matchingVerifiedMirrorOnDisk(workspaceRoot, config, lock); ok {
		return mirror, nil
	}
	if store.Attestations != nil {
		if snapshot, err := store.Load(workspaceRoot, snapshotID); err == nil {
			if mirror, manifest, err := stageCheckpointArchiveMirror(ctx, workspaceRoot, snapshot, store.Attestations); err == nil &&
				tofu.ManifestSatisfiesRoot(config, lock, manifest) == nil {
				return mirror, nil
			}
		}
	}
	return "", fmt.Errorf(
		"offline rollback cannot destroy root %s: no verified offline OpenTofu provider mirror matches its configuration and lock",
		runtimeRoot,
	)
}
