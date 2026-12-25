package backuplifecycle

import (
	"context"
	"errors"
	"time"
)

// RestoredSize is what a restore of one snapshot writes.
type RestoredSize struct {
	Bytes   int64
	Entries int64
}

// RestoreSpace compares what a staged restore of one snapshot writes with what
// the staging volume can take now.
type RestoreSpace struct {
	RestoredSize
	FreeBytes  int64
	MeasuredAt time.Time
}

// ErrRestoreSizeUnknown reports a snapshot whose manifest does not say how much
// a restore writes. It is never estimated.
var ErrRestoreSizeUnknown = errors.New("backuplifecycle: the repository does not say how much data a restore of this snapshot writes")

// ErrRestoreRoomUnknown reports that the free space of the staging volume could
// not be read.
var ErrRestoreRoomUnknown = errors.New("backuplifecycle: the free space for a restore could not be read")

// RestoreSizeRuntime is an optional extension of a RepositoryRuntime that knows
// the restored size of a snapshot. The size is nil when it is not known.
type RestoreSizeRuntime interface {
	LookupSnapshotSize(context.Context, RepositorySnapshotRequest) (RepositorySnapshotReceipt, *RestoredSize, bool, error)
	RestoreSpace(context.Context, RepositoryRestoreRequest) (RestoreSpace, error)
}

func (s *Service) lookupSnapshotSize(ctx context.Context, request RepositorySnapshotRequest) (RepositorySnapshotReceipt, *RestoredSize, bool, error) {
	if sized, ok := s.runtime.(RestoreSizeRuntime); ok {
		return sized.LookupSnapshotSize(ctx, request)
	}
	receipt, found, err := s.runtime.LookupSnapshot(ctx, request)
	return receipt, nil, found, err
}

// RestoreSpace measures, without writing anything, whether a staged restore of
// one snapshot anchor fits. It applies the same binding a Restore applies.
func (s *Service) RestoreSpace(ctx context.Context, input StatusInput, snapshotAnchorID, operationID string) (RestoreSpace, error) {
	if err := s.ready(ctx); err != nil {
		return RestoreSpace{}, err
	}
	sized, ok := s.runtime.(RestoreSizeRuntime)
	if !ok {
		return RestoreSpace{}, ErrRestoreSizeUnknown
	}
	if !validOperationID(operationID) || !validDigest(snapshotAnchorID) {
		return RestoreSpace{}, errors.New("backuplifecycle: measuring a restore requires its operation and snapshot anchor ID")
	}
	configuration, err := s.boundConfiguration(input)
	if err != nil {
		return RestoreSpace{}, err
	}
	anchor, err := s.loadStoredSnapshotAnchor(snapshotAnchorID)
	if err != nil {
		return RestoreSpace{}, err
	}
	if err := validateRestoreSource(configuration, anchor); err != nil {
		return RestoreSpace{}, err
	}
	request, err := repositoryRestoreRequest(configuration, anchor, operationID)
	if err != nil {
		return RestoreSpace{}, err
	}
	return sized.RestoreSpace(ctx, request)
}
