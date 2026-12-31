package backupexec

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/kombifyio/stackkits/internal/localbackuppolicy"
)

func validOperationID(value string) bool {
	if value == "" || len(value) > 128 {
		return false
	}
	for index, char := range value {
		if (char >= 'a' && char <= 'z') ||
			(char >= 'A' && char <= 'Z') ||
			(char >= '0' && char <= '9') ||
			(index > 0 && (char == '.' || char == '_' || char == '-')) {
			continue
		}
		return false
	}
	return true
}

// CreateSnapshot creates one native-v2 snapshot and parses Kopia's JSON result
// into the stable StackKits snapshot shape. Missing or malformed identity is
// rejected rather than being reported as a successful snapshot.
func (e V2Engine) CreateSnapshot(ctx context.Context, request SnapshotRequest, password []byte) (Snapshot, error) {
	request.Sources = localbackuppolicy.CloneSnapshotSources(request.Sources)
	if err := e.validateSnapshotSelection(request, true); err != nil {
		return Snapshot{}, err
	}
	if len(request.Sources) > 0 {
		return e.createClassSnapshots(ctx, request, password)
	}
	existing, found, err := e.FindSnapshot(ctx, request, password)
	if err != nil {
		return Snapshot{}, err
	}
	if found {
		return existing, nil
	}
	input, err := repositoryPasswordInput(password, 1)
	if err != nil {
		return Snapshot{}, err
	}
	defer clear(input)
	command := []string{
		"snapshot", "create", request.Source,
		"--description", request.Description,
		"--tags", "stackkit.operation:" + request.OperationID,
		"--json",
	}
	if request.ProtectRecovery {
		command = append(command, "--pin", snapshotRecoveryPin(request.OperationID))
	}
	out, err := e.invoke(ctx, command, input)
	if err != nil {
		return Snapshot{}, fmt.Errorf("create kopia snapshot: %w", err)
	}
	snapshot, err := ParseSnapshotCreate(out)
	if err != nil {
		return Snapshot{}, fmt.Errorf("parse kopia snapshot create result: %w", err)
	}
	if snapshot.SourcePath != request.Source {
		return Snapshot{}, fmt.Errorf("kopia snapshot source %q does not match requested source %q", snapshot.SourcePath, request.Source)
	}
	if snapshot.SourceHost != e.hostname {
		return Snapshot{}, fmt.Errorf("kopia snapshot host does not match the governed local backup runtime")
	}
	if snapshot.Description != request.Description {
		return Snapshot{}, fmt.Errorf("kopia snapshot description does not match request")
	}
	if snapshot.OperationID != request.OperationID {
		return Snapshot{}, fmt.Errorf("kopia snapshot operation tag does not match request")
	}
	if !snapshotProtectionMatches(snapshot, request) {
		return Snapshot{}, fmt.Errorf("kopia snapshot recovery protection differs from the exact request")
	}
	return snapshot, nil
}

// FindSnapshot returns the exact typed receipt for a prior operation without
// creating a snapshot. Pending lifecycle recovery uses this read-only seam
// before deciding whether a create side effect is still required.
func (e V2Engine) FindSnapshot(ctx context.Context, request SnapshotRequest, password []byte) (Snapshot, bool, error) {
	request.Sources = localbackuppolicy.CloneSnapshotSources(request.Sources)
	if err := e.validateSnapshotSelection(request, false); err != nil {
		return Snapshot{}, false, err
	}
	if len(request.Sources) > 0 {
		return e.findClassSnapshots(ctx, request, password)
	}
	matched, err := e.operationSnapshots(ctx, request, password)
	if err != nil {
		return Snapshot{}, false, err
	}
	if len(matched) == 0 {
		return Snapshot{}, false, nil
	}
	if len(matched) != 1 {
		return Snapshot{}, false, fmt.Errorf("snapshot operation %q has %d receipts", request.OperationID, len(matched))
	}
	snapshot := matched[0]
	if !snapshotProtectionMatches(snapshot, request) {
		return Snapshot{}, false, fmt.Errorf("kopia snapshot recovery protection differs from the exact request")
	}
	if snapshot.SourcePath != request.Source ||
		snapshot.SourceHost != e.hostname ||
		snapshot.Description != request.Description {
		return Snapshot{}, false, fmt.Errorf("snapshot operation %q conflicts with requested source or description", request.OperationID)
	}
	return snapshot, true, nil
}

// operationSnapshots lists the finished snapshots one operation took of one source.
func (e V2Engine) operationSnapshots(ctx context.Context, request SnapshotRequest, password []byte) ([]Snapshot, error) {
	out, err := e.listOperation(ctx, request, password)
	if err != nil {
		return nil, err
	}
	snapshots, err := parseSnapshotListPTY(out)
	if err != nil {
		return nil, fmt.Errorf("parse kopia snapshot lookup: %w", err)
	}
	return slices.DeleteFunc(snapshots, func(snapshot Snapshot) bool {
		return snapshot.OperationID != request.OperationID
	}), nil
}

// operationAbsent is true only for a complete answer without a single row. A row
// that is unfinished, or that lacks the tag that was asked for, is no absence.
func (e V2Engine) operationAbsent(ctx context.Context, request SnapshotRequest, password []byte) (bool, error) {
	out, err := e.listOperation(ctx, request, password)
	if err != nil {
		return false, err
	}
	var rows []json.RawMessage
	if err := decodePTYJSONValue(out, '[', &rows); err != nil {
		return false, fmt.Errorf("parse kopia snapshot lookup: %w", err)
	}
	return len(rows) == 0, nil
}

// listOperation asks for the snapshots one operation took of one source.
func (e V2Engine) listOperation(ctx context.Context, request SnapshotRequest, password []byte) (string, error) {
	input, err := repositoryPasswordInput(password, 1)
	if err != nil {
		return "", err
	}
	defer clear(input)
	out, err := e.invoke(ctx, []string{
		"snapshot", "list", request.Source,
		"--tags", "stackkit.operation:" + request.OperationID,
		"--json",
	}, input)
	if err != nil {
		return "", fmt.Errorf("lookup kopia snapshot operation: %w", err)
	}
	return out, nil
}

// HeldOperations lists the repository once and returns the operations of this
// homelab that have a finished snapshot in it. An operation that is not among
// them may still be there: SnapshotAbsent asks for one backup on its own.
func (e V2Engine) HeldOperations(ctx context.Context, password []byte) (map[string]bool, error) {
	input, err := repositoryPasswordInput(password, 1)
	if err != nil {
		return nil, err
	}
	defer clear(input)
	out, err := e.invoke(ctx, []string{"snapshot", "list", "--all", "--json"}, input)
	if err != nil {
		return nil, fmt.Errorf("list kopia snapshots: %w", err)
	}
	snapshots, err := parseSnapshotListPTY(out)
	if err != nil {
		return nil, fmt.Errorf("parse kopia snapshot list: %w", err)
	}
	held := map[string]bool{}
	for _, snapshot := range snapshots {
		if snapshot.OperationID != "" && snapshot.SourceHost == e.hostname {
			held[snapshot.OperationID] = true
		}
	}
	return held, nil
}

// SnapshotAbsent asks for each snapshot of one backup by its exact source and
// operation until one is missing. Only a complete, empty answer is an absence;
// the first question that fails ends it as unknown.
func (e V2Engine) SnapshotAbsent(ctx context.Context, request SnapshotRequest, password []byte) (bool, error) {
	if len(request.Sources) == 0 {
		return e.operationAbsent(ctx, request, password)
	}
	for _, source := range request.Sources {
		engine, err := e.withSnapshotSource(source)
		if err != nil {
			return false, err
		}
		absent, err := engine.operationAbsent(ctx, memberSnapshotRequest(request, source), password)
		if err != nil || absent {
			return absent, err
		}
	}
	return false, nil
}

// DiscardSnapshots removes what an unfinished operation left in the repository,
// so that the operation can take its whole set anew: one volume of several, or a
// copy that ran beside a running application. Only an operation without a signed
// anchor may ask for it; its copies never counted as a backup.
func (e V2Engine) DiscardSnapshots(ctx context.Context, request SnapshotRequest, password []byte) error {
	request.Sources = localbackuppolicy.CloneSnapshotSources(request.Sources)
	if err := e.validateSnapshotSelection(request, false); err != nil {
		return err
	}
	type part struct {
		engine  V2Engine
		request SnapshotRequest
	}
	parts := []part{{engine: e, request: request}}
	if len(request.Sources) > 0 {
		parts = nil
		for _, source := range request.Sources {
			engine, err := e.withSnapshotSource(source)
			if err != nil {
				return err
			}
			parts = append(parts, part{engine: engine, request: memberSnapshotRequest(request, source)})
		}
	}
	for _, part := range parts {
		left, err := part.engine.operationSnapshots(ctx, part.request, password)
		if err != nil {
			return err
		}
		for _, snapshot := range left {
			if !validPortableID(snapshot.ID) || snapshot.SourcePath != part.request.Source || snapshot.SourceHost != part.engine.hostname {
				return errors.New("unfinished snapshot differs from its exact source and operation")
			}
			input, err := repositoryPasswordInput(password, 1)
			if err != nil {
				return err
			}
			_, err = part.engine.invoke(ctx, []string{"snapshot", "delete", snapshot.ID, "--delete"}, input)
			clear(input)
			if err != nil {
				return fmt.Errorf("remove unfinished snapshot: %w", err)
			}
		}
	}
	return nil
}

// RestoreSnapshot performs a full repository-content verification before and
// after an atomic restore into the fixed isolated staging volume. It never
// receives or writes the live Docker volume root.
func (e V2Engine) RestoreSnapshot(
	ctx context.Context,
	request RestoreRequest,
	password []byte,
) (RestoreResult, error) {
	if err := validateRestoreRequest(request); err != nil {
		return RestoreResult{}, err
	}
	if request.Snapshot != nil && len(request.Snapshot.Members) > 0 {
		return e.restoreClassSnapshots(ctx, request, password)
	}
	if strings.HasPrefix(request.SnapshotID, "stackkit-set.") {
		return RestoreResult{}, fmt.Errorf("class snapshot set requires its exact observed members")
	}
	if err := e.verifySnapshotContent(ctx, request.SnapshotID, password); err != nil {
		return RestoreResult{}, fmt.Errorf("verify Kopia snapshot before restore: %w", err)
	}
	input, err := repositoryPasswordInput(password, 1)
	if err != nil {
		return RestoreResult{}, err
	}
	_, restoreErr := e.invoke(ctx, []string{
		"snapshot", "restore", request.SnapshotID, request.StagingPath,
		"--no-overwrite-symlinks",
		"--write-files-atomically",
		"--no-ignore-permission-errors",
		"--no-ignore-errors",
		"--no-skip-owners",
	}, input)
	clear(input)
	if restoreErr != nil {
		return RestoreResult{}, fmt.Errorf("restore Kopia snapshot to isolated staging: %w", restoreErr)
	}
	if err := e.verifySnapshotContent(ctx, request.SnapshotID, password); err != nil {
		return RestoreResult{}, fmt.Errorf("verify Kopia snapshot after restore: %w", err)
	}
	return RestoreResult{
		SnapshotID:                request.SnapshotID,
		OperationID:               request.OperationID,
		StagingPath:               request.StagingPath,
		RepositoryContentVerified: true,
	}, nil
}

func (e V2Engine) verifySnapshotContent(ctx context.Context, snapshotID string, password []byte) error {
	if !validPortableID(snapshotID) {
		return fmt.Errorf("snapshot id is invalid")
	}
	input, err := repositoryPasswordInput(password, 1)
	if err != nil {
		return err
	}
	defer clear(input)
	if _, err := e.invoke(ctx, []string{
		"snapshot", "verify", snapshotID,
		"--verify-files-percent=100",
		"--max-errors=1",
		// Bounded parallelism keeps the full-content verification inside the
		// kopia-agent memory limit on small hosts; correctness is unchanged.
		"--parallel=4",
		"--file-parallelism=2",
	}, input); err != nil {
		return err
	}
	return nil
}

func validateSnapshotRequest(request SnapshotRequest) error {
	source, err := cleanAbsoluteContainerPath(request.Source)
	if err != nil {
		return fmt.Errorf("invalid snapshot source: %w", err)
	}
	if source != DefaultVolumeSource {
		return fmt.Errorf("snapshot source must be %q", DefaultVolumeSource)
	}
	if strings.TrimSpace(request.Description) == "" {
		return fmt.Errorf("snapshot description is required")
	}
	if !validOperationID(request.OperationID) {
		return fmt.Errorf("snapshot operation id is invalid")
	}
	return nil
}

func snapshotRecoveryPin(operationID string) string { return "stackkit.recovery:" + operationID }

func snapshotProtectionMatches(snapshot Snapshot, request SnapshotRequest) bool {
	if request.ProtectRecovery {
		return len(snapshot.Pins) == 1 && snapshot.Pins[0] == snapshotRecoveryPin(request.OperationID)
	}
	return len(snapshot.Pins) == 0
}

func validateRestoreRequest(request RestoreRequest) error {
	if !validPortableID(request.SnapshotID) {
		return fmt.Errorf("restore snapshot id is invalid")
	}
	if !validOperationID(request.OperationID) {
		return fmt.Errorf("restore operation id is invalid")
	}
	if request.StagingPath != localbackuppolicy.RestorePathForOperation(request.OperationID) {
		return fmt.Errorf("restore staging path differs from the governed operation target")
	}
	return nil
}

func validPortableID(value string) bool {
	return validOperationID(value)
}
