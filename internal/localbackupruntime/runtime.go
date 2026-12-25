// Package localbackupruntime adapts the owner-bound local backup lifecycle to
// the fixed Kopia container runtime without retaining repository secrets.
package localbackupruntime

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/kombifyio/stackkits/internal/backupcustody"
	"github.com/kombifyio/stackkits/internal/backupexec"
	"github.com/kombifyio/stackkits/internal/backuplifecycle"
	"github.com/kombifyio/stackkits/internal/confinedfs"
	"github.com/kombifyio/stackkits/internal/localbackuppolicy"
	"github.com/kombifyio/stackkits/internal/localevidence"
)

const (
	RepositoryID      = "kopia:local:basement"
	CloudRepositoryID = "kopia:local:cloud"
	Backend           = "filesystem"
)

type engineAPI interface {
	EnsureFilesystemRepository(context.Context, string, []byte) (backupexec.RepositoryStatus, error)
	ConfigureSourcePolicy(context.Context, string, []string, []byte) error
	SourcePolicy(context.Context, string, []string, []byte) (backupexec.SourcePolicy, error)
	RepositoryStatus(context.Context, []byte) (backupexec.RepositoryStatus, error)
	FindSnapshot(context.Context, backupexec.SnapshotRequest, []byte) (backupexec.Snapshot, bool, error)
	CreateSnapshot(context.Context, backupexec.SnapshotRequest, []byte) (backupexec.Snapshot, error)
	DiscardSnapshots(context.Context, backupexec.SnapshotRequest, []byte) error
	RestoreSnapshot(context.Context, backupexec.RestoreRequest, []byte) (backupexec.RestoreResult, error)
}

type engineFactory func() engineAPI

// Runtime is the production RepositoryRuntime for the CUE-owned local Kopia
// service. It retains only a confined workspace name and an engine factory.
type Runtime struct {
	snapshotWorkloads      []string
	transferRuntimes       []localbackuppolicy.ApplicationRuntime
	quiescedSnapshotExport func(context.Context) error
	transferHoldID         func() string
	transferResumeID       string
	workspaceRoot          string
	newEngine              engineFactory
	policy                 *localbackuppolicy.Policy
	quiescer               backupexec.ContainerQuiescer
	snapshotSettler        func(context.Context) error
	componentControl       func(backuplifecycle.SnapshotQuiescedContainer, string) (backuplifecycle.RuntimeControlDriver, error)
	storeControl           func(localbackuppolicy.MarketplaceService, string) (backuplifecycle.RuntimeControlDriver, error)
}

// New binds all current repository operations to the exact policy
// already verified through the Plan, artifact and Apply authority chain.
// Copy through the canonical codec so caller-owned slices cannot change the
// source selection after the runtime is created.
func New(workspaceRoot string, policy localbackuppolicy.Policy, custody backupexec.ApplicationContainerCustodyVerifier, bindings ...backupexec.ApplicationRuntimeBinding) (*Runtime, error) {
	raw, err := localbackuppolicy.ArtifactBytes(policy)
	if err != nil {
		return nil, fmt.Errorf("localbackupruntime: validate held policy: %w", err)
	}
	held, err := localbackuppolicy.Decode(raw)
	if err != nil {
		return nil, err
	}
	engine, err := backupexec.NewDockerV2EngineForPolicyWithApplicationBindings(held, bindings)
	if err != nil {
		return nil, err
	}
	runtime, err := newWithEngine(workspaceRoot, func() engineAPI { return engine })
	if err != nil {
		return nil, err
	}
	runtime.policy = &held
	runtime.quiescer, err = backupexec.NewDockerV2QuiescerWithApplicationBindings(held.SourceProjection(), custody, bindings)
	if err != nil {
		return nil, err
	}
	runtime.snapshotSettler, err = backupexec.NewDockerV2SnapshotSettlerWithApplicationBindings(held.SourceProjection(), bindings)
	if err != nil {
		return nil, err
	}
	return runtime, nil
}

func (r *Runtime) sourceProjection() localbackuppolicy.Source {
	if r.policy != nil {
		return r.policy.SourceProjection()
	}
	return localbackuppolicy.GovernedSource()
}

func (r *Runtime) repositoryID() string {
	return RepositoryIDForCoreModule(r.sourceProjection().CoreModuleRef)
}

// RepositoryIDForCoreModule names the local Kopia repository that the kit
// core owning the source policy writes: the Cloud standalone core its own
// Cloud repository, every Basement core the Basement repository.
func RepositoryIDForCoreModule(coreModuleRef string) string {
	if localbackuppolicy.IsCloudCore(coreModuleRef) {
		return CloudRepositoryID
	}
	return RepositoryID
}

func newWithEngine(workspaceRoot string, factory engineFactory) (*Runtime, error) {
	if factory == nil {
		return nil, errors.New("localbackupruntime: engine factory is required")
	}
	root, err := confinedfs.Open(workspaceRoot)
	if err != nil {
		return nil, fmt.Errorf("localbackupruntime: open workspace: %w", err)
	}
	absolute := root.Name()
	if err := root.Close(); err != nil {
		return nil, fmt.Errorf("localbackupruntime: close workspace validation root: %w", err)
	}
	return &Runtime{workspaceRoot: absolute, newEngine: factory}, nil
}

func (r *Runtime) Configure(ctx context.Context, configuration backuplifecycle.RepositoryConfiguration) (backuplifecycle.RepositoryReceipt, error) {
	if err := r.ready(ctx); err != nil {
		return backuplifecycle.RepositoryReceipt{}, err
	}
	if err := r.validateAuthority(configuration.OwnerRef, configuration.AuthorityRef, configuration.Lineage); err != nil {
		return backuplifecycle.RepositoryReceipt{}, err
	}
	if _, err := localbackuppolicy.ArtifactBytes(configuration.Policy); err != nil {
		return backuplifecycle.RepositoryReceipt{}, fmt.Errorf("localbackupruntime: reject non-governed policy: %w", err)
	}
	if r.policy != nil && !reflect.DeepEqual(configuration.Policy, *r.policy) {
		return backuplifecycle.RepositoryReceipt{}, errors.New("localbackupruntime: repository configuration differs from the held Plan policy")
	}

	if err := r.validateAuthority(configuration.OwnerRef, configuration.AuthorityRef, configuration.Lineage); err != nil {
		return backuplifecycle.RepositoryReceipt{}, err
	}
	custody, establishedSecret, err := backupcustody.Establish(r.workspaceRoot)
	if err != nil {
		return backuplifecycle.RepositoryReceipt{}, fmt.Errorf("localbackupruntime: establish backup custody: %w", err)
	}
	backupcustody.Clear(establishedSecret)
	if custody.OwnerRef != configuration.OwnerRef {
		return backuplifecycle.RepositoryReceipt{}, errors.New("localbackupruntime: backup custody owner differs from repository configuration")
	}

	secret, err := r.loadAuthorizedSecret(configuration.OwnerRef, configuration.AuthorityRef, configuration.Lineage)
	if err != nil {
		return backuplifecycle.RepositoryReceipt{}, fmt.Errorf("localbackupruntime: load backup custody for repository configuration: %w", err)
	}
	status, engineErr := r.newEngine().EnsureFilesystemRepository(ctx, backupexec.DefaultRepositoryPath, secret)
	backupcustody.Clear(secret)
	if engineErr != nil {
		if diagnostic, safe := backupexec.SafeDiagnostic(engineErr); safe {
			return backuplifecycle.RepositoryReceipt{}, fmt.Errorf(
				"localbackupruntime: configure filesystem repository failed: %s",
				diagnostic,
			)
		}
		return backuplifecycle.RepositoryReceipt{}, errors.New("localbackupruntime: configure filesystem repository failed")
	}
	if !repositoryReady(status) {
		return backuplifecycle.RepositoryReceipt{}, errors.New("localbackupruntime: configured filesystem repository did not report its exact runtime identity")
	}

	source := configuration.Policy.SourceProjection()
	secret, err = r.loadAuthorizedSecret(configuration.OwnerRef, configuration.AuthorityRef, configuration.Lineage)
	if err != nil {
		return backuplifecycle.RepositoryReceipt{}, fmt.Errorf("localbackupruntime: load backup custody for source policy: %w", err)
	}
	engineErr = r.newEngine().ConfigureSourcePolicy(ctx, source.ContainerPath, source.ExcludePaths, secret)
	backupcustody.Clear(secret)
	if engineErr != nil {
		if diagnostic, ok := backupexec.SafeDiagnostic(engineErr); ok {
			return backuplifecycle.RepositoryReceipt{}, fmt.Errorf("localbackupruntime: configure source policy failed: %s", diagnostic)
		}
		return backuplifecycle.RepositoryReceipt{}, errors.New("localbackupruntime: configure source policy failed")
	}
	policyStatus, err := r.sourcePolicy(ctx, configuration.OwnerRef, configuration.AuthorityRef, configuration.Lineage, source)
	if err != nil {
		return backuplifecycle.RepositoryReceipt{}, err
	}
	if !policyStatus.Exact {
		return backuplifecycle.RepositoryReceipt{}, errors.New("localbackupruntime: configured source policy did not read back as the exact governed policy")
	}
	return backuplifecycle.RepositoryReceipt{
		APIVersion:          "stackkit.local-backup-repository-receipt/v1",
		RepositoryID:        r.repositoryID(),
		Backend:             Backend,
		ConfigurationDigest: backuplifecycle.RepositoryConfigurationDigest(configuration),
	}, nil
}

func (r *Runtime) Status(ctx context.Context, scope backuplifecycle.RepositoryScope) (backuplifecycle.RepositoryStatus, error) {
	if err := r.ready(ctx); err != nil {
		return backuplifecycle.RepositoryStatus{}, err
	}
	if scope.RepositoryID != r.repositoryID() {
		return backuplifecycle.RepositoryStatus{}, errors.New("localbackupruntime: repository scope differs from the fixed local repository")
	}
	if err := r.validateAuthority(scope.OwnerRef, scope.AuthorityRef, scope.Lineage); err != nil {
		return backuplifecycle.RepositoryStatus{}, err
	}
	secret, err := r.loadAuthorizedSecret(scope.OwnerRef, scope.AuthorityRef, scope.Lineage)
	if err != nil {
		return backuplifecycle.RepositoryStatus{}, fmt.Errorf("localbackupruntime: load backup custody for status: %w", err)
	}
	status, engineErr := r.newEngine().RepositoryStatus(ctx, secret)
	backupcustody.Clear(secret)
	if engineErr != nil {
		return backuplifecycle.RepositoryStatus{}, errors.New("localbackupruntime: repository status failed")
	}
	sourcePolicy, err := r.sourcePolicy(ctx, scope.OwnerRef, scope.AuthorityRef, scope.Lineage, r.sourceProjection())
	if err != nil {
		return backuplifecycle.RepositoryStatus{}, err
	}
	return backuplifecycle.RepositoryStatus{
		RepositoryID: r.repositoryID(),
		Ready:        repositoryReady(status) && sourcePolicy.Exact,
		Consistency:  backuplifecycle.ConsistencyCrashConsistent,
	}, nil
}

func (r *Runtime) LookupSnapshot(ctx context.Context, request backuplifecycle.RepositorySnapshotRequest) (backuplifecycle.RepositorySnapshotReceipt, bool, error) {
	receipt, _, found, err := r.LookupSnapshotSize(ctx, request)
	return receipt, found, err
}

// LookupSnapshotSize is LookupSnapshot together with what a restore of that
// snapshot writes, read from the same manifest.
func (r *Runtime) LookupSnapshotSize(ctx context.Context, request backuplifecycle.RepositorySnapshotRequest) (backuplifecycle.RepositorySnapshotReceipt, *backuplifecycle.RestoredSize, bool, error) {
	if err := r.ready(ctx); err != nil {
		return backuplifecycle.RepositorySnapshotReceipt{}, nil, false, err
	}
	engineRequest, err := r.snapshotRequest(request)
	if err != nil {
		return backuplifecycle.RepositorySnapshotReceipt{}, nil, false, err
	}
	policy, err := r.sourcePolicy(ctx, request.OwnerRef, request.AuthorityRef, request.Lineage, r.sourceProjection())
	if err != nil {
		return backuplifecycle.RepositorySnapshotReceipt{}, nil, false, err
	}
	if !policy.Exact {
		return backuplifecycle.RepositorySnapshotReceipt{}, nil, false, errors.New("localbackupruntime: snapshot denied because the effective Kopia policy has drifted")
	}
	secret, err := r.loadAuthorizedSecret(request.OwnerRef, request.AuthorityRef, request.Lineage)
	if err != nil {
		return backuplifecycle.RepositorySnapshotReceipt{}, nil, false, fmt.Errorf("localbackupruntime: load backup custody for snapshot lookup: %w", err)
	}
	snapshot, found, engineErr := r.newEngine().FindSnapshot(ctx, engineRequest, secret)
	backupcustody.Clear(secret)
	if engineErr != nil {
		return backuplifecycle.RepositorySnapshotReceipt{}, nil, false, snapshotFailure("localbackupruntime: snapshot lookup failed", engineErr)
	}
	if !found {
		return backuplifecycle.RepositorySnapshotReceipt{}, nil, false, nil
	}
	receipt, err := snapshotReceipt(request, engineRequest, snapshot)
	if err != nil {
		return backuplifecycle.RepositorySnapshotReceipt{}, nil, false, err
	}
	return receipt, restoredSize(snapshot), true, nil
}

func (r *Runtime) CreateSnapshot(ctx context.Context, request backuplifecycle.RepositorySnapshotRequest) (backuplifecycle.RepositorySnapshotReceipt, error) {
	if err := r.ready(ctx); err != nil {
		return backuplifecycle.RepositorySnapshotReceipt{}, err
	}
	engineRequest, err := r.snapshotRequest(request)
	if err != nil {
		return backuplifecycle.RepositorySnapshotReceipt{}, err
	}
	policy, err := r.sourcePolicy(ctx, request.OwnerRef, request.AuthorityRef, request.Lineage, r.sourceProjection())
	if err != nil {
		return backuplifecycle.RepositorySnapshotReceipt{}, err
	}
	if !policy.Exact {
		return backuplifecycle.RepositorySnapshotReceipt{}, errors.New("localbackupruntime: snapshot denied because the effective Kopia policy has drifted")
	}
	secret, err := r.loadAuthorizedSecret(request.OwnerRef, request.AuthorityRef, request.Lineage)
	if err != nil {
		return backuplifecycle.RepositorySnapshotReceipt{}, fmt.Errorf("localbackupruntime: load backup custody for snapshot creation: %w", err)
	}
	snapshot, engineErr := r.newEngine().CreateSnapshot(ctx, engineRequest, secret)
	backupcustody.Clear(secret)
	if engineErr != nil {
		return backuplifecycle.RepositorySnapshotReceipt{}, snapshotFailure("localbackupruntime: snapshot creation failed", engineErr)
	}
	return snapshotReceipt(request, engineRequest, snapshot)
}

// CreateSnapshotWithQuiescence creates or resumes one native-v2 snapshot while
// all current writers of governed managed volumes are stopped. The lifecycle
// callback atomically records the exact identities before the first stop and
// after each resumable phase in the existing snapshot operation journal.
func (r *Runtime) CreateSnapshotWithQuiescence(
	ctx context.Context,
	request backuplifecycle.RepositorySnapshotRequest,
	journal backuplifecycle.SnapshotQuiescence,
	persist func(backuplifecycle.SnapshotQuiescence) error,
) (receipt backuplifecycle.RepositorySnapshotReceipt, resultErr error) {
	// Registered first so it runs last: the failed step is named after the
	// writer cleanup below has had its say.
	stage := backuplifecycle.RunStageQuiescePrepare
	defer func() { resultErr = backuplifecycle.WithRunStage(stage, resultErr) }()
	if r != nil && journal.ControlVersion == 2 {
		// The only writer of a v2 (app-group) journal was the retired Runtipi
		// app-group adapter. No journal of that form can be produced any more, so
		// a retained one is refused rather than read as core quiescence.
		stage = backuplifecycle.RunStageAppGroups
		return receipt, errors.New("retained v2 snapshot control is no longer supported")
	}
	hasJournal := journal.Phase != "" || len(journal.Containers) > 0
	if hasJournal && persist == nil {
		return backuplifecycle.RepositorySnapshotReceipt{}, errors.New("localbackupruntime: snapshot quiescence journal callback is required for recovery")
	}
	// A supplied journal represents a prior stop boundary. Arm cleanup before
	// readiness and policy gates so a failed resume check cannot leave writers
	// stopped with cleanup silently skipped. restoreQuiescence revalidates the
	// persisted graph and exact identities before it can start anything.
	cleanupNeeded := hasJournal
	resumeSettlementRequired := hasJournal && quiescenceNeedsSettlement(journal.Phase)
	settlementFailed := false
	settlementComplete := false
	snapshotAttempted := false
	defer func() {
		if journal.TransferHoldID != "" {
			return
		}
		if !cleanupNeeded || r == nil || r.quiescer == nil || persist == nil {
			return
		}
		if settlementFailed {
			return
		}
		if (resumeSettlementRequired && !settlementComplete) || (snapshotAttempted && resultErr != nil && !settlementComplete) {
			if r.snapshotSettler == nil {
				settlementFailed = true
				resultErr = combineQuiescenceErrors(resultErr, backuplifecycle.WithRunStage(backuplifecycle.RunStageKopiaSettle, errors.New("localbackupruntime: recovery-required: Kopia runtime settlement is required before writer resume")))
				return
			}
			if err := r.authorizeSnapshotSettlement(request); err != nil {
				settlementFailed = true
				resultErr = combineQuiescenceErrors(resultErr, backuplifecycle.WithRunStage(backuplifecycle.RunStageKopiaSettle, err))
				return
			}
			if err := r.settleSnapshotRuntime(); err != nil {
				settlementFailed = true
				resultErr = combineQuiescenceErrors(resultErr, backuplifecycle.WithRunStage(backuplifecycle.RunStageKopiaSettle, fmt.Errorf("localbackupruntime: settle Kopia runtime before writer resume: %w", err)))
				return
			}
			settlementComplete = true
		}
		var cleanupErr error
		if journal.ControlVersion == 1 {
			cleanupErr = r.restoreControlledQuiescence(request.OperationID, &journal, persist)
		} else {
			cleanupErr = r.restoreQuiescence(journal, persist)
		}
		cleanupErr = backuplifecycle.WithRunStage(backuplifecycle.RunStageQuiesceResume, cleanupErr)
		if resultErr != nil {
			resultErr = combineQuiescenceErrors(resultErr, cleanupErr)
			return
		}
		if cleanupErr != nil {
			receipt = backuplifecycle.RepositorySnapshotReceipt{}
			resultErr = cleanupErr
		}
	}()
	if journal.TransferHoldID != "" {
		if r.transferResumeID == journal.TransferHoldID && journal.TransferOutcomeState == "stopped" {
			journal.TransferHoldID = ""
		} else {
			return backuplifecycle.RepositorySnapshotReceipt{}, backuplifecycle.ErrApplicationTransferHeld
		}
	}
	if err := r.ready(ctx); err != nil {
		return backuplifecycle.RepositorySnapshotReceipt{}, err
	}
	if r.quiescer == nil {
		if hasJournal {
			return backuplifecycle.RepositorySnapshotReceipt{}, errors.New("localbackupruntime: snapshot quiescer is required to recover a journaled operation")
		}
		stage = backuplifecycle.RunStageSnapshotCreate
		return r.CreateSnapshot(ctx, request)
	}
	if persist == nil {
		return backuplifecycle.RepositorySnapshotReceipt{}, errors.New("localbackupruntime: snapshot quiescence journal callback is required")
	}
	engineRequest, err := r.snapshotRequest(request)
	if err != nil {
		return backuplifecycle.RepositorySnapshotReceipt{}, err
	}
	if hasJournal {
		if err := r.validateQuiescence(ctx, journal); err != nil {
			return backuplifecycle.RepositorySnapshotReceipt{}, err
		}
		if journal.Phase == "stopped" || journal.Phase == "snapshot-created" {
			stage = backuplifecycle.RunStageKopiaSettle
			if r.snapshotSettler == nil {
				settlementFailed = true
				return backuplifecycle.RepositorySnapshotReceipt{}, errors.New("localbackupruntime: resumed snapshot requires Kopia runtime settlement")
			}
			if err := r.authorizeSnapshotSettlement(request); err != nil {
				settlementFailed = true
				return backuplifecycle.RepositorySnapshotReceipt{}, err
			}
			if err := r.settleSnapshotRuntime(); err != nil {
				settlementFailed = true
				return backuplifecycle.RepositorySnapshotReceipt{}, fmt.Errorf("localbackupruntime: settle resumed Kopia runtime: %w", err)
			}
			settlementComplete = true
			stage = backuplifecycle.RunStageQuiescePrepare
		}
	}
	policy, err := r.sourcePolicy(ctx, request.OwnerRef, request.AuthorityRef, request.Lineage, r.sourceProjection())
	if err != nil {
		return backuplifecycle.RepositorySnapshotReceipt{}, err
	}
	if !policy.Exact {
		return backuplifecycle.RepositorySnapshotReceipt{}, errors.New("localbackupruntime: snapshot denied because the effective Kopia policy has drifted")
	}
	secret, err := r.loadAuthorizedSecret(request.OwnerRef, request.AuthorityRef, request.Lineage)
	if err != nil {
		return backuplifecycle.RepositorySnapshotReceipt{}, fmt.Errorf("localbackupruntime: load backup custody for snapshot lookup: %w", err)
	}
	existing, found, engineErr := r.newEngine().FindSnapshot(ctx, engineRequest, secret)
	backupcustody.Clear(secret)
	if engineErr != nil {
		return backuplifecycle.RepositorySnapshotReceipt{}, snapshotFailure("localbackupruntime: snapshot lookup failed", engineErr)
	}
	if found && hasJournal {
		// Only the journal proves that the copy was on the disk when it ended: a
		// copy whose process or server died before that may miss its last data.
		found = journal.Phase == "snapshot-created"
	}
	if found && hasJournal {
		if found, err = r.writersStoodStill(ctx, journal, existing); err != nil {
			return backuplifecycle.RepositorySnapshotReceipt{}, err
		}
	}
	if found {
		return snapshotReceipt(request, engineRequest, existing)
	}
	if journal.Phase == "" {
		journal, err = r.prepareQuiescence(ctx)
		if err != nil {
			return backuplifecycle.RepositorySnapshotReceipt{}, err
		}
		if err := persist(journal); err != nil {
			return backuplifecycle.RepositorySnapshotReceipt{}, err
		}
		cleanupNeeded = true
	}

	if journal.Phase != "prepared" {
		journal.Phase = "prepared"
		if err := persist(journal); err != nil {
			return backuplifecycle.RepositorySnapshotReceipt{}, err
		}
	}

	stage = backuplifecycle.RunStageQuiesceStop
	if err := r.stopSnapshotWriters(ctx, request.OperationID, &journal, persist); err != nil {
		return backuplifecycle.RepositorySnapshotReceipt{}, err
	}
	journal.Phase = "stopped"
	if err := persist(journal); err != nil {
		return backuplifecycle.RepositorySnapshotReceipt{}, err
	}

	stage = backuplifecycle.RunStageSnapshotCreate
	secret, err = r.loadAuthorizedSecret(request.OwnerRef, request.AuthorityRef, request.Lineage)
	if err != nil {
		return backuplifecycle.RepositorySnapshotReceipt{}, err
	}
	// A resumed stopped journal may already have settled the previous Kopia
	// attempt. A fresh create below opens a new mutation window and therefore
	// needs its own settlement if that attempt fails before cleanup.
	settlementComplete = false
	snapshotAttempted = true
	if hasJournal {
		if err := r.newEngine().DiscardSnapshots(ctx, engineRequest, secret); err != nil {
			backupcustody.Clear(secret)
			return backuplifecycle.RepositorySnapshotReceipt{}, errors.New("localbackupruntime: the unfinished copy of this operation could not be removed")
		}
	}
	snapshot, engineErr := r.newEngine().CreateSnapshot(ctx, engineRequest, secret)
	backupcustody.Clear(secret)
	if engineErr != nil {
		return backuplifecycle.RepositorySnapshotReceipt{}, snapshotFailure("localbackupruntime: snapshot creation failed", engineErr)
	}

	stage = backuplifecycle.RunStageSnapshotFinalize
	journal.Phase = "snapshot-created"
	if err := persist(journal); err != nil {
		return backuplifecycle.RepositorySnapshotReceipt{}, err
	}
	if r.quiescedSnapshotExport != nil {
		if err := r.quiescedSnapshotExport(ctx); err != nil {
			return backuplifecycle.RepositorySnapshotReceipt{}, err
		}
	}
	if r.transferHoldID != nil {
		for _, expected := range journal.Containers {
			current, err := r.quiescer.InspectContainer(ctx, expected.ID)
			if err != nil {
				return backuplifecycle.RepositorySnapshotReceipt{}, err
			}
			if err = exactQuiescedContainer(expected, current); err != nil {
				return backuplifecycle.RepositorySnapshotReceipt{}, err
			}
			if current.Running || current.Paused || current.Restarting {
				return backuplifecycle.RepositorySnapshotReceipt{}, errors.New("migration source did not remain stopped through final export")
			}
		}
		id := r.transferHoldID()
		if id == "" {
			return backuplifecycle.RepositorySnapshotReceipt{}, errors.New("transfer hold has no authenticated transfer identity")
		}
		journal.TransferHoldID = id
		if err := persist(journal); err != nil {
			journal.TransferHoldID = ""
			return backuplifecycle.RepositorySnapshotReceipt{}, err
		}
		return backuplifecycle.RepositorySnapshotReceipt{}, backuplifecycle.ErrApplicationTransferHeld
	}
	return snapshotReceipt(request, engineRequest, snapshot)
}

// writersStoodStill reports whether every writer this journal stopped was
// stopped from before the first byte of the found snapshot until after its last.
// A copy can outlive the process that started it, and a person can start an
// application again meanwhile. Such a copy is not taken over: the operation
// removes it and takes a new one.
func (r *Runtime) writersStoodStill(ctx context.Context, journal backuplifecycle.SnapshotQuiescence, snapshot backupexec.Snapshot) (bool, error) {
	for _, expected := range journal.Containers {
		if !expected.WasRunning {
			continue
		}
		current, err := r.quiescer.InspectContainer(ctx, expected.ID)
		if err != nil {
			return false, err
		}
		if current.FinishedAt.After(snapshot.StartTime) || current.Running && current.StartedAt.Before(snapshot.EndTime) {
			return false, nil
		}
	}
	return true, nil
}

func (r *Runtime) settleSnapshotRuntime() error {
	if r == nil || r.snapshotSettler == nil {
		return errors.New("localbackupruntime: Kopia runtime settlement is unavailable")
	}
	ctx, cancel := context.WithTimeout(context.Background(), backupexec.QuickOperationTimeout)
	defer cancel()
	return r.snapshotSettler(ctx)
}

func quiescenceNeedsSettlement(phase string) bool {
	return phase == "stopped" || phase == "snapshot-created"
}

func (r *Runtime) authorizeSnapshotSettlement(request backuplifecycle.RepositorySnapshotRequest) error {
	secret, err := r.loadAuthorizedSecret(request.OwnerRef, request.AuthorityRef, request.Lineage)
	backupcustody.Clear(secret)
	if err != nil {
		return fmt.Errorf("localbackupruntime: authorize Kopia runtime settlement: %w", err)
	}
	return nil
}

// A service that ended by itself is restarted by Docker and can need more than
// one start: Pocket ID refuses to run until its own earlier registration has
// expired, which takes almost two minutes.
const (
	restartSettleTimeout = 3 * time.Minute
	restartSettlePoll    = 2 * time.Second
	restartSettledAfter  = 10 * time.Second
)

// awaitRestarts gives a managed container that Docker is restarting the time to
// come back, so a short restart does not cost the backup. It decides nothing: a
// container that is still restarting afterwards is refused by the caller.
func (r *Runtime) awaitRestarts(ctx context.Context) error {
	deadline := time.Now().Add(restartSettleTimeout)
	for {
		managed, err := r.quiescer.ManagedContainers(ctx)
		if err != nil {
			return err
		}
		settled := !slices.ContainsFunc(managed, func(container backupexec.QuiesceContainer) bool {
			// Between two attempts a crashing container looks like a running one.
			return container.Restarting || container.Running && time.Since(container.StartedAt) < restartSettledAfter
		})
		if settled || !time.Now().Before(deadline) {
			return nil
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(restartSettlePoll):
		}
	}
}

func (r *Runtime) prepareQuiescence(ctx context.Context) (backuplifecycle.SnapshotQuiescence, error) {
	if err := r.awaitRestarts(ctx); err != nil {
		return backuplifecycle.SnapshotQuiescence{}, err
	}
	observed, err := r.quiescer.ManagedContainers(ctx)
	if err != nil {
		return backuplifecycle.SnapshotQuiescence{}, err
	}
	graphDigest, err := r.quiescenceGraphDigest()
	if err != nil {
		return backuplifecycle.SnapshotQuiescence{}, fmt.Errorf("localbackupruntime: bind application graph to quiescence journal: %w", err)
	}
	// Only a fresh journal receives a capture start. Retries retain their
	// original value, including nil in legacy journals; they cannot refresh age.
	startedAt := time.Now().UTC()
	journal := backuplifecycle.SnapshotQuiescence{Phase: "prepared", GraphDigest: graphDigest, CaptureStartedAt: &startedAt}
	for _, runtime := range r.transferRuntimes {
		journal.TransferWorkloads = append(journal.TransferWorkloads, runtime.WorkloadRef)
	}
	if len(r.sourceProjection().MarketplaceServices) != 0 {
		journal.ControlVersion = 1
	}
	for _, container := range observed {
		if r.transferHoldID != nil && container.RestartPolicy != "no" && container.RestartPolicy != "unless-stopped" {
			return backuplifecycle.SnapshotQuiescence{}, errors.New("migration hold requires observed restart policy no or unless-stopped; unsupported restart behavior was not stopped")
		}
		if container.Paused || container.Restarting {
			return backuplifecycle.SnapshotQuiescence{}, fmt.Errorf("localbackupruntime: managed Docker container %q is paused or restarting", container.ID)
		}
		if !container.Running && journal.ControlVersion == 0 {
			continue
		}
		if container.Running && container.Lifecycle == "one-shot" {
			return backuplifecycle.SnapshotQuiescence{}, fmt.Errorf("localbackupruntime: one-shot Docker component %q must complete before snapshot quiescence", container.ComponentRef)
		}
		if container.Running && !backupexec.SupportedStopSignal(container.StopSignal) {
			return backuplifecycle.SnapshotQuiescence{}, fmt.Errorf("localbackupruntime: Docker component %q declares stop signal %q, which snapshot quiescence cannot use; nothing was stopped", container.ComponentRef, container.StopSignal)
		}
		journal.Containers = append(journal.Containers, backuplifecycle.SnapshotQuiescedContainer{
			ID: container.ID, Name: container.Name, WasRunning: container.Running,
			MarketplaceService: container.MarketplaceService, MarketplaceComponent: container.MarketplaceComponent,
			WorkloadRef: container.WorkloadRef, SiteRef: container.SiteRef, NodeRef: container.NodeRef,
			ComposeProject: container.ComposeProject, ComposeService: container.ComposeService,
			ComponentRef: container.ComponentRef, Image: container.Image, StopOrder: container.StopOrder,
			Mounts: snapshotQuiesceMounts(container.Mounts),
		})
		if r.transferHoldID != nil {
			journal.Containers[len(journal.Containers)-1].RestartPolicy = container.RestartPolicy
		}
		if journal.ControlVersion == 1 {
			journal.Controls = append(journal.Controls, backuplifecycle.RuntimeControl{ComponentRef: container.Name, ContainerID: container.ID, WasRunning: container.Running})
		}
	}
	return journal, nil
}

func (r *Runtime) validateQuiescence(ctx context.Context, journal backuplifecycle.SnapshotQuiescence) error {
	if err := validateQuiescencePhase(journal.Phase); err != nil {
		return err
	}
	if journal.Phase == "" && len(journal.Containers) > 0 {
		return errors.New("localbackupruntime: snapshot quiescence journal has containers but no recovery phase")
	}
	if err := r.validateQuiescenceGraph(journal); err != nil {
		return err
	}
	if err := r.awaitRestarts(ctx); err != nil {
		return err
	}
	byID := make(map[string]backuplifecycle.SnapshotQuiescedContainer, len(journal.Containers))
	for _, expected := range quiescenceStopOrder(journal) {
		if journal.ControlVersion == 0 && !expected.WasRunning || expected.ID == "" || expected.Name == "" {
			return errors.New("localbackupruntime: snapshot quiescence journal has incomplete container identity")
		}
		if _, exists := byID[expected.ID]; exists {
			return fmt.Errorf("localbackupruntime: snapshot quiescence journal repeats container %q", expected.ID)
		}
		byID[expected.ID] = expected
		current, err := r.quiescer.InspectContainer(ctx, expected.ID)
		if err != nil {
			return err
		}
		if err := exactQuiescedContainer(expected, current); err != nil {
			return err
		}
		if current.Paused || current.Restarting {
			return fmt.Errorf("localbackupruntime: managed Docker container %q is paused or restarting", current.ID)
		}
	}
	managed, err := r.quiescer.ManagedContainers(ctx)
	if err != nil {
		return err
	}
	managedByID := make(map[string]struct{}, len(managed))
	for _, current := range managed {
		managedByID[current.ID] = struct{}{}
		if current.Paused || current.Restarting {
			return fmt.Errorf("localbackupruntime: managed Docker container %q is paused or restarting", current.ID)
		}
		if current.Running {
			if _, expected := byID[current.ID]; !expected {
				return fmt.Errorf("localbackupruntime: running managed Docker container %q was not in the persisted quiescence set", current.ID)
			}
		}
	}
	for expectedID := range byID {
		if _, present := managedByID[expectedID]; !present {
			return fmt.Errorf("localbackupruntime: persisted container %q no longer has its governed writable volume identity", expectedID)
		}
	}
	return nil
}

func (r *Runtime) stopQuiescence(ctx context.Context, journal backuplifecycle.SnapshotQuiescence) error {
	if err := r.validateQuiescence(ctx, journal); err != nil {
		return err
	}
	for _, expected := range quiescenceStopOrder(journal) {
		current, err := r.quiescer.InspectContainer(ctx, expected.ID)
		if err != nil {
			return err
		}
		if current.Running {
			if err := r.quiescer.StopContainer(ctx, current.ID); err != nil {
				return err
			}
		} else if err := backupexec.ValidateCleanDockerStop(current); err != nil {
			return fmt.Errorf("localbackupruntime: journaled writer %q is not cleanly stopped: %w", current.ID, err)
		}
	}
	managed, err := r.quiescer.ManagedContainers(ctx)
	if err != nil {
		return err
	}
	for _, current := range managed {
		if current.Paused || current.Restarting {
			return fmt.Errorf("localbackupruntime: managed Docker container %q is paused or restarting", current.ID)
		}
		if current.Running {
			return fmt.Errorf("localbackupruntime: managed Docker container %q remains running during snapshot", current.ID)
		}
	}
	return nil
}

func (r *Runtime) restoreQuiescence(journal backuplifecycle.SnapshotQuiescence, persist func(backuplifecycle.SnapshotQuiescence) error) error {
	if err := validateQuiescencePhase(journal.Phase); err != nil {
		return err
	}
	if journal.Phase == "" {
		if len(journal.Containers) > 0 {
			return errors.New("localbackupruntime: snapshot quiescence journal has containers but no recovery phase")
		}
		return nil
	}
	if r == nil || r.quiescer == nil {
		return errors.New("localbackupruntime: snapshot quiescer is unavailable for cleanup")
	}
	if persist == nil {
		return errors.New("localbackupruntime: snapshot quiescence journal callback is required for cleanup")
	}
	if err := r.validateQuiescenceGraph(journal); err != nil {
		return err
	}
	// Manager-owned starts can wait for declared component health. Resuming the
	// writer graph needs the lifecycle budget, not one quick engine-call budget.
	ctx, cancel := context.WithTimeout(context.Background(), backupexec.LongOperationTimeout)
	defer cancel()
	if err := r.awaitRestarts(ctx); err != nil {
		return err
	}
	expectedByID := make(map[string]backuplifecycle.SnapshotQuiescedContainer, len(journal.Containers))
	for _, expected := range journal.Containers {
		expectedByID[expected.ID] = expected
	}
	managed, err := r.quiescer.ManagedContainers(ctx)
	if err != nil {
		return err
	}
	managedByID := make(map[string]backupexec.QuiesceContainer, len(managed))
	for _, current := range managed {
		if current.Paused || current.Restarting {
			return fmt.Errorf("localbackupruntime: managed Docker container %q is paused or restarting", current.ID)
		}
		managedByID[current.ID] = current
		if current.Running {
			if _, expected := expectedByID[current.ID]; !expected {
				return fmt.Errorf("localbackupruntime: running managed Docker container %q was not in the persisted quiescence set", current.ID)
			}
		}
	}
	for expectedID := range expectedByID {
		if _, present := managedByID[expectedID]; !present {
			return fmt.Errorf("localbackupruntime: persisted container %q no longer has its governed writable volume identity", expectedID)
		}
	}
	currentByID := make(map[string]backupexec.QuiesceContainer, len(journal.Containers))
	for _, expected := range journal.Containers {
		current, err := r.quiescer.InspectContainer(ctx, expected.ID)
		if err != nil {
			return err
		}
		if err := exactQuiescedContainer(expected, current); err != nil {
			return err
		}
		if current.Paused || current.Restarting {
			return fmt.Errorf("localbackupruntime: managed Docker container %q is paused or restarting", current.ID)
		}
		currentByID[expected.ID] = current
	}
	if journal.Phase == "prepared" {
		for _, expected := range quiescenceStopOrder(journal) {
			current := currentByID[expected.ID]
			if !current.Running {
				continue
			}
			settled, err := r.settleQuiescenceStop(ctx, expected)
			if err != nil {
				return err
			}
			currentByID[expected.ID] = settled
		}
	}
	// One application that does not start keeps no other one stopped.
	var failed error
	for _, expected := range quiescenceRestoreOrder(journal) {
		current := currentByID[expected.ID]
		if expected.WasRunning && !current.Running {
			if backupexec.IsSuccessfulOneShotCompletion(current) {
				continue
			}
			if current.Lifecycle == "one-shot" {
				failed = errors.Join(failed, fmt.Errorf("localbackupruntime: recovery-required: one-shot Docker component %q cannot be restarted from the quiescence journal", current.ComponentRef))
				continue
			}
			failed = errors.Join(failed, r.quiescer.StartContainer(ctx, current.ID))
		}
	}
	if failed != nil {
		return failed
	}
	journal.Phase = "restored"
	if err := persist(journal); err != nil {
		return err
	}
	return nil
}

func (r *Runtime) settleQuiescenceStop(ctx context.Context, expected backuplifecycle.SnapshotQuiescedContainer) (backupexec.QuiesceContainer, error) {
	var current backupexec.QuiesceContainer
	var lastStopErr error
	for attempt := 0; attempt < 2; attempt++ {
		var err error
		current, err = r.quiescer.InspectContainer(ctx, expected.ID)
		if err != nil {
			return backupexec.QuiesceContainer{}, err
		}
		if err := exactQuiescedContainer(expected, current); err != nil {
			return backupexec.QuiesceContainer{}, err
		}
		if current.Paused || current.Restarting {
			return backupexec.QuiesceContainer{}, fmt.Errorf("localbackupruntime: managed Docker container %q is paused or restarting", current.ID)
		}
		if !current.Running {
			return current, nil
		}
		stopErr := r.quiescer.StopContainer(ctx, current.ID)
		if stopErr != nil {
			lastStopErr = stopErr
		}
		current, err = r.quiescer.InspectContainer(ctx, expected.ID)
		if err != nil {
			return backupexec.QuiesceContainer{}, err
		}
		if err := exactQuiescedContainer(expected, current); err != nil {
			return backupexec.QuiesceContainer{}, err
		}
		if current.Paused || current.Restarting {
			return backupexec.QuiesceContainer{}, fmt.Errorf("localbackupruntime: managed Docker container %q is paused or restarting", current.ID)
		}
		if !current.Running {
			return current, nil
		}
	}
	if lastStopErr != nil {
		return backupexec.QuiesceContainer{}, lastStopErr
	}
	return backupexec.QuiesceContainer{}, fmt.Errorf("localbackupruntime: managed Docker container %q remains running during cleanup", expected.ID)
}

func exactQuiescedContainer(expected backuplifecycle.SnapshotQuiescedContainer, current backupexec.QuiesceContainer) error {
	if expected.RestartPolicy != "" && expected.RestartPolicy != current.RestartPolicy {
		return errors.New("migration source restart policy changed from signed hold")
	}
	if current.ID != expected.ID || current.Name != expected.Name ||
		current.MarketplaceService != expected.MarketplaceService || current.MarketplaceComponent != expected.MarketplaceComponent ||
		!slices.Equal(snapshotQuiesceMounts(current.Mounts), expected.Mounts) {
		return fmt.Errorf("localbackupruntime: Docker container %q identity or mounts differ from the persisted quiescence set", expected.ID)
	}
	if expected.ComposeProject != "" || current.ComposeProject != "" {
		if current.WorkloadRef != expected.WorkloadRef || current.SiteRef != expected.SiteRef || current.NodeRef != expected.NodeRef ||
			current.ComposeProject != expected.ComposeProject || current.ComposeService != expected.ComposeService ||
			current.ComponentRef != expected.ComponentRef || current.Image != expected.Image || current.StopOrder != expected.StopOrder {
			return fmt.Errorf("localbackupruntime: Docker container %q Compose graph identity differs from the persisted quiescence set", expected.ID)
		}
	}
	return nil
}

func (r *Runtime) validateQuiescenceGraph(journal backuplifecycle.SnapshotQuiescence) error {
	graphDigest, err := r.quiescenceGraphDigest()
	if err != nil {
		return fmt.Errorf("localbackupruntime: validate held application graph for quiescence: %w", err)
	}
	if journal.GraphDigest != graphDigest {
		return fmt.Errorf("localbackupruntime: persisted quiescence graph does not match the held application graph")
	}
	return nil
}

func validateQuiescencePhase(phase string) error {
	switch phase {
	case "", "prepared", "stopped", "snapshot-created", "restored":
		return nil
	default:
		return fmt.Errorf("localbackupruntime: snapshot quiescence journal phase %q cannot be recovered", phase)
	}
}

func quiescenceRestoreOrder(journal backuplifecycle.SnapshotQuiescence) []backuplifecycle.SnapshotQuiescedContainer {
	ordered := quiescenceStopOrder(journal)
	if journal.GraphDigest == "" {
		return ordered
	}
	for left, right := 0, len(ordered)-1; left < right; left, right = left+1, right-1 {
		ordered[left], ordered[right] = ordered[right], ordered[left]
	}
	return ordered
}

// quiescenceStopOrder derives the mutation order from the held graph-bound
// component metadata. A persisted journal is an identity record and may be
// replayed after a crash; its incidental slice order must not become a second
// ordering authority. Core-only journals retain their historical order.
func quiescenceStopOrder(journal backuplifecycle.SnapshotQuiescence) []backuplifecycle.SnapshotQuiescedContainer {
	ordered := append([]backuplifecycle.SnapshotQuiescedContainer(nil), journal.Containers...)
	if journal.GraphDigest == "" {
		return ordered
	}
	sort.SliceStable(ordered, func(left, right int) bool {
		leftStore, rightStore := ordered[left].MarketplaceService != "", ordered[right].MarketplaceService != ""
		if leftStore != rightStore {
			return leftStore
		}
		leftGraph := ordered[left].ComposeProject != ""
		rightGraph := ordered[right].ComposeProject != ""
		if leftGraph != rightGraph {
			return leftGraph
		}
		if !leftGraph {
			return false
		}
		if ordered[left].StopOrder/1024 != ordered[right].StopOrder/1024 {
			return ordered[left].StopOrder/1024 < ordered[right].StopOrder/1024
		}
		if ordered[left].ComposeProject != ordered[right].ComposeProject {
			return ordered[left].ComposeProject < ordered[right].ComposeProject
		}
		if ordered[left].StopOrder != ordered[right].StopOrder {
			return ordered[left].StopOrder < ordered[right].StopOrder
		}
		if ordered[left].ComponentRef != ordered[right].ComponentRef {
			return ordered[left].ComponentRef < ordered[right].ComponentRef
		}
		return ordered[left].ID < ordered[right].ID
	})
	return ordered
}

func snapshotQuiesceMounts(mounts []backupexec.QuiesceMount) []backuplifecycle.SnapshotQuiesceMount {
	converted := make([]backuplifecycle.SnapshotQuiesceMount, len(mounts))
	for index, mount := range mounts {
		converted[index] = backuplifecycle.SnapshotQuiesceMount{
			Type: mount.Type, Name: mount.Name, Source: mount.Source,
			Destination: mount.Destination, RW: mount.RW, Propagation: mount.Propagation,
		}
	}
	return converted
}

func combineQuiescenceErrors(primary, cleanup error) error {
	if primary == nil {
		return cleanup
	}
	if cleanup == nil {
		return primary
	}
	return fmt.Errorf("%v; cleanup failed: %w", primary, cleanup)
}

func (r *Runtime) RestoreSnapshot(
	ctx context.Context,
	request backuplifecycle.RepositoryRestoreRequest,
) (backuplifecycle.RepositoryRestoreReceipt, error) {
	snapshot, err := r.observeRestoreSnapshot(ctx, request)
	if err != nil {
		return backuplifecycle.RepositoryRestoreReceipt{}, err
	}

	engineRestore := backupexec.RestoreRequest{
		SnapshotID:  request.SnapshotReceipt.SnapshotID,
		OperationID: request.OperationID,
		StagingPath: request.StagingPath,
	}
	if len(snapshot.Members) > 0 {
		engineRestore.Snapshot = &snapshot
	}
	secret, err := r.loadAuthorizedSecret(request.OwnerRef, request.AuthorityRef, request.AuthorizationLineage)
	if err != nil {
		return backuplifecycle.RepositoryRestoreReceipt{}, fmt.Errorf("localbackupruntime: load backup custody for restore staging: %w", err)
	}
	result, engineErr := r.newEngine().RestoreSnapshot(ctx, engineRestore, secret)
	backupcustody.Clear(secret)
	if engineErr != nil {
		if diagnostic, safe := backupexec.SafeDiagnostic(engineErr); safe {
			return backuplifecycle.RepositoryRestoreReceipt{}, fmt.Errorf("localbackupruntime: verified snapshot staging failed: %s", diagnostic)
		}
		return backuplifecycle.RepositoryRestoreReceipt{}, errors.New("localbackupruntime: verified snapshot staging failed")
	}
	if result.SnapshotID != engineRestore.SnapshotID ||
		result.OperationID != engineRestore.OperationID ||
		result.StagingPath != engineRestore.StagingPath ||
		!result.RepositoryContentVerified {
		return backuplifecycle.RepositoryRestoreReceipt{}, errors.New("localbackupruntime: restore engine result differs from the exact typed request")
	}
	return backuplifecycle.RepositoryRestoreReceipt{
		APIVersion:                "stackkit.local-backup-repository-restore/v1",
		RepositoryID:              r.repositoryID(),
		SnapshotID:                request.SnapshotReceipt.SnapshotID,
		OperationID:               request.OperationID,
		RequestDigest:             backuplifecycle.RepositoryRestoreRequestDigest(request),
		StagingPath:               request.StagingPath,
		SnapshotContentDigest:     request.SnapshotReceipt.ContentDigest,
		RepositoryContentVerified: true,
		CompletedAt:               time.Now().UTC(),
	}, nil
}

// observeRestoreSnapshot proves that a restore request still names one snapshot
// of the governed repository and returns it as the repository holds it.
func (r *Runtime) observeRestoreSnapshot(
	ctx context.Context,
	request backuplifecycle.RepositoryRestoreRequest,
) (backupexec.Snapshot, error) {
	if err := r.ready(ctx); err != nil {
		return backupexec.Snapshot{}, err
	}
	if err := r.validateAuthority(request.OwnerRef, request.AuthorityRef, request.AuthorizationLineage); err != nil {
		return backupexec.Snapshot{}, err
	}
	currentSourceDigest, err := localbackuppolicy.SourceDigest(r.sourceProjection())
	if err != nil {
		return backupexec.Snapshot{}, fmt.Errorf("localbackupruntime: digest held restore source: %w", err)
	}
	if request.SnapshotSourceDigest != currentSourceDigest {
		return backupexec.Snapshot{}, errors.New("localbackupruntime: snapshot volume selection differs from the held Plan policy")
	}
	if request.RepositoryID != r.repositoryID() ||
		request.SnapshotAnchorID == "" ||
		request.SnapshotRequest.RepositoryID != r.repositoryID() ||
		request.SnapshotReceipt.RepositoryID != r.repositoryID() ||
		request.SnapshotReceipt.SnapshotID == "" ||
		request.SnapshotReceipt.RequestDigest != backuplifecycle.RepositorySnapshotRequestDigest(request.SnapshotRequest) ||
		request.OperationID == "" ||
		request.StagingPath != backuplifecycle.RestoreStagingPath(request.OperationID) {
		return backupexec.Snapshot{}, errors.New("localbackupruntime: restore request differs from the fixed owner-authorized staging contract")
	}
	engineSnapshotRequest, err := r.historicalSnapshotRequest(request.SnapshotRequest)
	if err != nil {
		return backupexec.Snapshot{}, err
	}
	policy, err := r.sourcePolicy(
		ctx,
		request.OwnerRef,
		request.AuthorityRef,
		request.AuthorizationLineage,
		r.sourceProjection(),
	)
	if err != nil {
		return backupexec.Snapshot{}, err
	}
	if !policy.Exact {
		return backupexec.Snapshot{}, errors.New("localbackupruntime: restore denied because the effective Kopia policy has drifted")
	}

	secret, err := r.loadAuthorizedSecret(request.OwnerRef, request.AuthorityRef, request.AuthorizationLineage)
	if err != nil {
		return backupexec.Snapshot{}, fmt.Errorf("localbackupruntime: load backup custody for restore lookup: %w", err)
	}
	snapshot, found, engineErr := r.newEngine().FindSnapshot(ctx, engineSnapshotRequest, secret)
	backupcustody.Clear(secret)
	if engineErr != nil {
		if diagnostic, safe := backupexec.SafeDiagnostic(engineErr); safe {
			return backupexec.Snapshot{}, fmt.Errorf("localbackupruntime: exact restore snapshot lookup failed: %s", diagnostic)
		}
		return backupexec.Snapshot{}, errors.New("localbackupruntime: exact restore snapshot lookup failed")
	}
	if !found {
		return backupexec.Snapshot{}, errors.New("localbackupruntime: selected restore snapshot is absent from the governed repository")
	}
	observedReceipt, err := snapshotReceipt(request.SnapshotRequest, engineSnapshotRequest, snapshot)
	if err != nil {
		return backupexec.Snapshot{}, err
	}
	if !reflect.DeepEqual(observedReceipt, request.SnapshotReceipt) {
		return backupexec.Snapshot{}, errors.New("localbackupruntime: selected repository snapshot differs from its owner-signed anchor receipt")
	}
	return snapshot, nil
}

func (r *Runtime) snapshotRequest(request backuplifecycle.RepositorySnapshotRequest) (backupexec.SnapshotRequest, error) {
	if !reflect.DeepEqual(request.Workloads, r.snapshotWorkloads) {
		return backupexec.SnapshotRequest{}, errors.New("application snapshot scope differs from held runtime")
	}
	if request.RepositoryID != r.repositoryID() {
		return backupexec.SnapshotRequest{}, errors.New("backup repository differs from the held runtime profile")
	}
	if err := r.validateAuthority(request.OwnerRef, request.AuthorityRef, request.Lineage); err != nil {
		return backupexec.SnapshotRequest{}, err
	}
	source := r.sourceProjection()
	if !reflect.DeepEqual(request.Excludes, source.ExcludePaths) {
		return backupexec.SnapshotRequest{}, errors.New("localbackupruntime: current snapshot request excludes differ from the governed policy")
	}
	var sources []localbackuppolicy.SnapshotSource
	if r.policy != nil {
		var err error
		sources, err = r.policy.ApplicationSnapshotSources(r.snapshotWorkloads)
		if err != nil {
			return backupexec.SnapshotRequest{}, err
		}
	}
	if !reflect.DeepEqual(request.Sources, sources) {
		return backupexec.SnapshotRequest{}, errors.New("localbackupruntime: class snapshot selection differs from the current policy")
	}
	return snapshotRequestShape(request)
}

func (r *Runtime) historicalSnapshotRequest(
	request backuplifecycle.RepositorySnapshotRequest,
) (backupexec.SnapshotRequest, error) {
	if request.RepositoryID != r.repositoryID() || !localbackuppolicy.IsRecognizedSnapshotSelectionForCoreModule(r.sourceProjection().CoreModuleRef, request.Source, request.Excludes) {
		return backupexec.SnapshotRequest{}, errors.New("localbackupruntime: historical snapshot selection is not recognized")
	}
	if len(request.Sources) > 0 {
		if r.policy == nil {
			return backupexec.SnapshotRequest{}, errors.New("localbackupruntime: historical class selection requires the held topology")
		}
		if err := r.policy.ValidateSnapshotSourceSelection(request.Sources); err != nil {
			return backupexec.SnapshotRequest{}, err
		}
	}
	return snapshotRequestShape(request)
}

func snapshotRequestShape(request backuplifecycle.RepositorySnapshotRequest) (backupexec.SnapshotRequest, error) {
	source := localbackuppolicy.GovernedSource()
	if (request.RepositoryID != RepositoryID && request.RepositoryID != CloudRepositoryID) ||
		request.Consistency != backuplifecycle.ConsistencyCrashConsistent ||
		request.Source != source.ContainerPath ||
		strings.TrimSpace(request.OperationID) == "" {
		return backupexec.SnapshotRequest{}, errors.New("localbackupruntime: snapshot request differs from the fixed crash-consistent local policy")
	}
	return backupexec.SnapshotRequest{
		Source:          source.ContainerPath,
		Description:     "stackkit-local-backup:" + request.OperationID,
		OperationID:     request.OperationID,
		ProtectRecovery: request.ProtectRecovery,
		Sources:         localbackuppolicy.CloneSnapshotSources(request.Sources),
	}, nil
}

func (r *Runtime) sourcePolicy(
	ctx context.Context,
	ownerRef string,
	authorityRef string,
	lineage backuplifecycle.AuthorityLineage,
	source localbackuppolicy.Source,
) (backupexec.SourcePolicy, error) {
	secret, err := r.loadAuthorizedSecret(ownerRef, authorityRef, lineage)
	if err != nil {
		return backupexec.SourcePolicy{}, fmt.Errorf("localbackupruntime: load backup custody for source policy verification: %w", err)
	}
	policy, engineErr := r.newEngine().SourcePolicy(ctx, source.ContainerPath, source.ExcludePaths, secret)
	backupcustody.Clear(secret)
	if engineErr != nil {
		return backupexec.SourcePolicy{}, errors.New("localbackupruntime: effective source policy verification failed")
	}
	return policy, nil
}

func (r *Runtime) validateAuthority(
	ownerRef string,
	authorityRef string,
	lineage backuplifecycle.AuthorityLineage,
) error {
	signer, err := localevidence.LoadLocalSigner(r.workspaceRoot)
	if err != nil {
		return err
	}
	// A Cloud member of a Modern Homelab has no Owner custody and no sign-in
	// account. Its backup is already bound to its member key; the repository
	// check has to accept that same key and nothing else.
	if signer.Member {
		return validateMemberBackupAuthority(signer, ownerRef, authorityRef, lineage)
	}
	owner, err := localevidence.LoadOwnerCustody(r.workspaceRoot)
	if err != nil {
		return err
	}
	if ownerRef != owner.OwnerRef || authorityRef != owner.Trust.HumanAuthorityRef {
		return errors.New("localbackupruntime: request differs from established owner authority")
	}
	binding, err := localevidence.CurrentOwnerRuntimeBinding(r.workspaceRoot)
	if err != nil {
		return errors.New("localbackupruntime: owner runtime binding is unavailable or invalid")
	}
	if binding.OwnerRef != ownerRef ||
		binding.PocketIDSubject != lineage.PocketIDSubject ||
		localevidence.OwnerRuntimeBindingDigest(binding) != lineage.OwnerBindingDigest {
		return errors.New("localbackupruntime: request differs from the signed PocketID owner binding")
	}
	return nil
}

// snapshotFailure keeps the existing prefix and, when the engine error can be
// named without a path or a secret, appends one closed reason.
func snapshotFailure(prefix string, err error) error {
	reason := closedSnapshotReason(err)
	if reason == "" {
		return errors.New(prefix)
	}
	return errors.New(prefix + ": " + reason)
}

// closedSnapshotReason classifies an engine error. SafeDiagnostic text is used
// only to choose a phrase; kopia output is never returned.
func closedSnapshotReason(err error) string {
	if err == nil {
		return ""
	}
	text := err.Error()
	if diagnostic, ok := backupexec.SafeDiagnostic(err); ok {
		text = diagnostic
	}
	lower := strings.ToLower(text)
	switch {
	case strings.Contains(lower, "is not running") || strings.Contains(lower, "no such container"):
		return "the container is not running"
	case strings.Contains(lower, "unable to create format manager") ||
		strings.Contains(lower, "unable to open repository") ||
		strings.Contains(lower, "error connecting to repository") ||
		strings.Contains(lower, "invalid repository password") ||
		strings.Contains(lower, "not connected to a repository"):
		return "the repository could not be opened"
	case strings.Contains(lower, "does not match the governed local backup runtime") ||
		strings.Contains(lower, "deterministic kopia source identity"):
		return "the snapshot host does not match this server"
	case strings.Contains(lower, "no such file") ||
		strings.Contains(lower, "source volume") ||
		strings.Contains(lower, "snapshot source") ||
		strings.Contains(lower, "invalid snapshot source") ||
		strings.Contains(lower, "does not match requested source"):
		return "a source volume is missing"
	}
	if code := snapshotExitCode(text); code != "" {
		return "exit code " + code
	}
	return ""
}

func snapshotExitCode(text string) string {
	const marker = "exit status "
	index := strings.Index(text, marker)
	if index < 0 {
		return ""
	}
	rest := text[index+len(marker):]
	end := 0
	for end < len(rest) && rest[end] >= '0' && rest[end] <= '9' {
		end++
	}
	if end == 0 || end > 3 {
		return ""
	}
	if end < len(rest) {
		switch rest[end] {
		case ' ', ':', '\n', '\r', '\t':
		default:
			return ""
		}
	}
	return rest[:end]
}

// validateMemberBackupAuthority admits only a request bound to this member's
// evidence key. An owner binding, a sign-in account, or another key is refused.
func validateMemberBackupAuthority(signer localevidence.LocalSigner, ownerRef, authorityRef string, lineage backuplifecycle.AuthorityLineage) error {
	digest, ok := localevidence.MemberEvidenceDigest(signer.KeyID)
	if !lineage.Member || lineage.PocketIDSubject != "" ||
		ownerRef != signer.OwnerRef || authorityRef != signer.AuthorityRef ||
		!ok || lineage.OwnerBindingDigest != digest {
		return errors.New("localbackupruntime: request differs from this Cloud server's member key")
	}
	return nil
}

func (r *Runtime) loadAuthorizedSecret(
	ownerRef string,
	authorityRef string,
	lineage backuplifecycle.AuthorityLineage,
) ([]byte, error) {
	if err := r.validateAuthority(ownerRef, authorityRef, lineage); err != nil {
		return nil, err
	}
	_, secret, err := backupcustody.Load(r.workspaceRoot)
	return secret, err
}

func (r *Runtime) ready(ctx context.Context) error {
	if ctx == nil {
		return errors.New("localbackupruntime: context is required")
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if r == nil || r.workspaceRoot == "" || r.newEngine == nil {
		return errors.New("localbackupruntime: runtime is not initialized")
	}
	return nil
}

func repositoryReady(status backupexec.RepositoryStatus) bool {
	return status.Configured &&
		status.ConfigFile == backupexec.DefaultConfigFile &&
		status.Storage == Backend &&
		status.StoragePath == backupexec.DefaultRepositoryPath
}

func snapshotReceipt(
	request backuplifecycle.RepositorySnapshotRequest,
	engineRequest backupexec.SnapshotRequest,
	snapshot backupexec.Snapshot,
) (backuplifecycle.RepositorySnapshotReceipt, error) {
	expectedHost := localbackuppolicy.Hostname
	if request.RepositoryID == CloudRepositoryID {
		expectedHost = (localbackuppolicy.Source{CoreModuleRef: localbackuppolicy.CloudCoreModuleRef}).RuntimeProfile().Hostname
	}
	if snapshot.ID == "" || snapshot.SourceHost == "" ||
		snapshot.SourceHost != expectedHost ||
		snapshot.SourcePath != engineRequest.Source ||
		snapshot.Description != engineRequest.Description ||
		snapshot.OperationID != engineRequest.OperationID ||
		snapshot.StartTime.IsZero() || snapshot.EndTime.IsZero() ||
		snapshot.EndTime.Before(snapshot.StartTime) || snapshot.TotalSize < 0 {
		return backuplifecycle.RepositorySnapshotReceipt{}, errors.New("localbackupruntime: Kopia snapshot differs from the exact typed request")
	}
	snapshot.StartTime = snapshot.StartTime.UTC()
	snapshot.EndTime = snapshot.EndTime.UTC()
	encoded, err := json.Marshal(snapshot)
	if err != nil {
		return backuplifecycle.RepositorySnapshotReceipt{}, errors.New("localbackupruntime: encode typed Kopia snapshot")
	}
	sum := sha256.Sum256(encoded)
	return backuplifecycle.RepositorySnapshotReceipt{
		APIVersion:    "stackkit.local-backup-repository-snapshot/v1",
		RepositoryID:  request.RepositoryID,
		SnapshotID:    snapshot.ID,
		OperationID:   request.OperationID,
		RequestDigest: backuplifecycle.RepositorySnapshotRequestDigest(request),
		ContentDigest: "sha256:" + hex.EncodeToString(sum[:]),
		Consistency:   backuplifecycle.ConsistencyCrashConsistent,
		CreatedAt:     snapshot.EndTime,
	}, nil
}

var _ backuplifecycle.RepositoryRuntime = (*Runtime)(nil)
var _ backuplifecycle.SnapshotQuiesceRuntime = (*Runtime)(nil)

func (r *Runtime) quiescenceGraphDigest() (string, error) {
	if len(r.transferRuntimes) == 0 {
		return localbackuppolicy.ApplicationGraphDigest(r.sourceProjection())
	}
	encoded, err := json.Marshal(r.transferRuntimes)
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(encoded)
	return "sha256:" + hex.EncodeToString(sum[:]), nil
}
