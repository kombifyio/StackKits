package backuplifecycle

import (
	"context"
	"maps"
	"path"
	"slices"
	"sort"
	"time"

	"github.com/kombifyio/stackkits/internal/confinedfs"
)

// goneSnapshotsPath remembers the recorded backups the repository answered it
// no longer holds. A backup run writes it after retention removed something, so
// that a status needs one listing and no question for each old backup.
const goneSnapshotsPath = CustodyDirectory + "/gone-snapshots/record.json"

const (
	maxGoneChecks    = 40
	goneChecksBudget = 2 * time.Minute
)

type goneSnapshots struct {
	SnapshotAnchorIDs []string `json:"snapshotAnchorIds"`
}

// HeldSnapshotsRuntime is an optional extension of a RepositoryRuntime.
type HeldSnapshotsRuntime interface {
	// SnapshotsHeld says for each request whether one listing of the repository
	// shows it. What it does not show may still be there.
	SnapshotsHeld(context.Context, RepositoryScope, []RepositorySnapshotRequest) ([]bool, error)
	// SnapshotAbsent asks for one backup on its own. Only a clear answer that it
	// is not there is true.
	SnapshotAbsent(context.Context, RepositorySnapshotRequest) (bool, error)
}

// withoutGonePoints leaves out the points that are certainly gone and marks
// every other one the repository did not show. A protected one always stays.
func (s *Service) withoutGonePoints(ctx context.Context, configuration Configuration, points []EvidenceAge, anchors map[string]SnapshotAnchor, repositoryReady bool) []EvidenceAge {
	held := make([]bool, len(points))
	if repositoryReady {
		ordered := make([]SnapshotAnchor, len(points))
		for i, point := range points {
			ordered[i] = anchors[point.EvidenceID]
		}
		held = s.snapshotsHeld(ctx, RepositoryScope{
			OwnerRef: configuration.OwnerRef, AuthorityRef: configuration.AuthorityRef,
			RepositoryID: configuration.Repository.RepositoryID, Lineage: configuration.Lineage,
		}, ordered)
	}
	gone := s.goneSnapshots()
	var kept []EvidenceAge
	var back []string
	for i, point := range points {
		if held[i] && gone[point.EvidenceID] {
			back = append(back, point.EvidenceID)
		}
		if !held[i] && gone[point.EvidenceID] && !anchors[point.EvidenceID].ProtectRecovery {
			continue
		}
		point.Unchecked = !held[i]
		kept = append(kept, point)
	}
	if len(back) > 0 {
		// Seen again: a later listing that fails or lacks it must not hide it.
		_ = s.recordGoneSnapshots(nil, back)
	}
	return kept
}

// snapshotsHeld is false for every anchor when the repository cannot be listed.
func (s *Service) snapshotsHeld(ctx context.Context, scope RepositoryScope, anchors []SnapshotAnchor) []bool {
	none := make([]bool, len(anchors))
	runtime, ok := s.runtime.(HeldSnapshotsRuntime)
	if !ok || len(anchors) == 0 {
		return none
	}
	requests := make([]RepositorySnapshotRequest, len(anchors))
	for i, anchor := range anchors {
		request, err := snapshotRequestFromAnchor(anchor)
		if err != nil {
			return none
		}
		requests[i] = request
	}
	held, err := runtime.SnapshotsHeld(ctx, scope, requests)
	if err != nil || len(held) != len(anchors) {
		return none
	}
	return held
}

// snapshotGone is true only when the repository, asked for this one backup,
// clearly answers that it is not there.
func (s *Service) snapshotGone(ctx context.Context, anchor SnapshotAnchor) bool {
	runtime, ok := s.runtime.(HeldSnapshotsRuntime)
	if !ok || anchor.ProtectRecovery {
		return false
	}
	request, err := snapshotRequestFromAnchor(anchor)
	if err != nil {
		return false
	}
	absent, err := runtime.SnapshotAbsent(ctx, request)
	return err == nil && absent
}

// rememberGoneSnapshots asks for every recorded backup the listing does not
// show, the newest first. latest is the backup just made, which is complete:
// nothing here can fail it, and what is not settled stays "not checked" until the
// next run.
func (s *Service) rememberGoneSnapshots(ctx context.Context, latest SnapshotAnchor) {
	ctx, cancel := context.WithTimeout(ctx, goneChecksBudget)
	defer cancel()
	ids, err := s.historyIDs(ctx, anchorDirectory)
	if err != nil {
		return
	}
	gone := s.goneSnapshots()
	var anchors []SnapshotAnchor
	for _, id := range ids {
		anchor, err := s.loadStoredSnapshotAnchor(id)
		if err != nil || anchor.ProtectRecovery || len(anchor.Workloads) > 0 ||
			anchor.OwnerRef != latest.OwnerRef || anchor.Repository.RepositoryID != latest.Repository.RepositoryID {
			continue
		}
		anchors = append(anchors, anchor)
	}
	sort.Slice(anchors, func(i, j int) bool { return anchors[i].Snapshot.CreatedAt.After(anchors[j].Snapshot.CreatedAt) })
	held := s.snapshotsHeld(ctx, RepositoryScope{
		OwnerRef: latest.OwnerRef, AuthorityRef: latest.AuthorityRef,
		RepositoryID: latest.Repository.RepositoryID, Lineage: latest.Lineage,
	}, anchors)
	// A listing without the backup just made says nothing about what it lacks.
	i := slices.IndexFunc(anchors, func(anchor SnapshotAnchor) bool { return anchor.ID == latest.ID })
	complete := i >= 0 && held[i]
	var absent, back []string
	checks := 0
	for i, anchor := range anchors {
		switch {
		case held[i]:
			if gone[anchor.ID] {
				back = append(back, anchor.ID)
			}
		case complete && !gone[anchor.ID] && checks < maxGoneChecks:
			checks++
			if s.snapshotGone(ctx, anchor) {
				absent = append(absent, anchor.ID)
			}
		}
	}
	if len(absent)+len(back) > 0 {
		_ = s.recordGoneSnapshots(absent, back)
	}
}

// recordGoneSnapshots adds the backups that are certainly gone and deletes
// those the repository listed again. A status and a backup may do so at the same
// time, so each changes the record as it is now.
func (s *Service) recordGoneSnapshots(absent, back []string) error {
	root, err := confinedfs.Open(s.workspaceRoot)
	if err != nil {
		return err
	}
	defer func() { _ = root.Close() }()
	transaction, err := root.BeginTransaction()
	if err != nil {
		return err
	}
	defer func() { _ = transaction.Close() }()
	lock, err := transaction.TryAcquireOutputLock(path.Dir(goneSnapshotsPath))
	for attempt := 0; err != nil && attempt < 20; attempt++ {
		time.Sleep(50 * time.Millisecond)
		lock, err = transaction.TryAcquireOutputLock(path.Dir(goneSnapshotsPath))
	}
	if err != nil {
		return err
	}
	defer func() { _ = lock.Release() }()
	gone := s.goneSnapshots()
	for _, id := range absent {
		gone[id] = true
	}
	for _, id := range back {
		delete(gone, id)
	}
	return s.writeJSON(goneSnapshotsPath, goneSnapshots{SnapshotAnchorIDs: slices.Sorted(maps.Keys(gone))})
}

func (s *Service) goneSnapshots() map[string]bool {
	var record goneSnapshots
	gone := map[string]bool{}
	if s.readJSON(goneSnapshotsPath, &record) == nil {
		for _, id := range record.SnapshotAnchorIDs {
			gone[id] = true
		}
	}
	return gone
}
