// Package localbackupruntime adapts the owner-bound local backup lifecycle to
// the fixed Kopia container runtime without retaining repository secrets.
package localbackupruntime

import (
	"context"
	"errors"
	"fmt"
	"reflect"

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
	HeldOperations(context.Context, []byte) (map[string]bool, error)
	SnapshotAbsent(context.Context, backupexec.SnapshotRequest, []byte) (bool, error)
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
		if diagnostic, safe := backupexec.SafeDiagnostic(engineErr); safe {
			return backuplifecycle.RepositoryStatus{}, fmt.Errorf("localbackupruntime: repository status failed: %s", diagnostic)
		}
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

var _ backuplifecycle.RepositoryRuntime = (*Runtime)(nil)
var _ backuplifecycle.SnapshotQuiesceRuntime = (*Runtime)(nil)
