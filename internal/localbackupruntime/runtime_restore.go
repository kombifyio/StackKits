package localbackupruntime

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"time"

	"github.com/kombifyio/stackkits/internal/backupcustody"
	"github.com/kombifyio/stackkits/internal/backupexec"
	"github.com/kombifyio/stackkits/internal/backuplifecycle"
	"github.com/kombifyio/stackkits/internal/localbackuppolicy"
)

func (r *Runtime) RestoreSnapshot(
	ctx context.Context,
	request backuplifecycle.RepositoryRestoreRequest,
) (backuplifecycle.RepositoryRestoreReceipt, error) {
	snapshot, err := r.observeRestoreSnapshot(ctx, request)
	if err != nil {
		return backuplifecycle.RepositoryRestoreReceipt{}, err
	}
	if r.policy == nil {
		return backuplifecycle.RepositoryRestoreReceipt{}, errors.New("localbackupruntime: staging a restore requires the held policy")
	}
	if err := backupexec.RequireFreshStaging(ctx, *r.policy, request.OperationID); err != nil {
		return backuplifecycle.RepositoryRestoreReceipt{}, fmt.Errorf("localbackupruntime: %w", err)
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

// VerifyRestoreSource proves, without writing anything, that the repository
// holds exactly the snapshot of this request.
func (r *Runtime) VerifyRestoreSource(ctx context.Context, request backuplifecycle.RepositoryRestoreRequest) error {
	_, err := r.observeRestoreSnapshot(ctx, request)
	return err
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
