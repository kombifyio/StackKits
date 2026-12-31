package localbackupruntime

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/kombifyio/stackkits/internal/backupcustody"
	"github.com/kombifyio/stackkits/internal/backupexec"
	"github.com/kombifyio/stackkits/internal/backuplifecycle"
	"github.com/kombifyio/stackkits/internal/localbackuppolicy"
)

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

// SnapshotsHeld says for each request whether one listing of the repository
// shows all of its snapshots. It reads no policy, because what is held does not
// depend on it. A listing without any backup of this homelab is an error.
func (r *Runtime) SnapshotsHeld(ctx context.Context, scope backuplifecycle.RepositoryScope, requests []backuplifecycle.RepositorySnapshotRequest) ([]bool, error) {
	if err := r.ready(ctx); err != nil {
		return nil, err
	}
	if scope.RepositoryID != r.repositoryID() {
		return nil, errors.New("localbackupruntime: repository scope differs from the fixed local repository")
	}
	secret, err := r.loadAuthorizedSecret(scope.OwnerRef, scope.AuthorityRef, scope.Lineage)
	if err != nil {
		return nil, fmt.Errorf("localbackupruntime: load backup custody for the snapshot list: %w", err)
	}
	operations, err := r.newEngine().HeldOperations(ctx, secret)
	backupcustody.Clear(secret)
	if err != nil {
		return nil, snapshotFailure("localbackupruntime: snapshot list failed", err)
	}
	if len(operations) == 0 {
		return nil, errors.New("localbackupruntime: the repository lists no backup of this homelab")
	}
	held := make([]bool, len(requests))
	for i, request := range requests {
		held[i] = !slices.ContainsFunc(backupexec.SnapshotOperationIDs(request.OperationID, request.Sources),
			func(member string) bool { return !operations[member] })
	}
	return held, nil
}

// SnapshotAbsent asks for the snapshots of one backup until one of them is
// clearly not there: without it the backup cannot be restored.
func (r *Runtime) SnapshotAbsent(ctx context.Context, request backuplifecycle.RepositorySnapshotRequest) (bool, error) {
	if err := r.ready(ctx); err != nil {
		return false, err
	}
	engineRequest, err := r.historicalSnapshotRequest(request)
	if err != nil {
		return false, err
	}
	secret, err := r.loadAuthorizedSecret(request.OwnerRef, request.AuthorityRef, request.Lineage)
	if err != nil {
		return false, fmt.Errorf("localbackupruntime: load backup custody for one snapshot: %w", err)
	}
	defer backupcustody.Clear(secret)
	absent, err := r.newEngine().SnapshotAbsent(ctx, engineRequest, secret)
	if err != nil {
		return false, snapshotFailure("localbackupruntime: lookup of one snapshot failed", err)
	}
	return absent, nil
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
