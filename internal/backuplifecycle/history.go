package backuplifecycle

import (
	"context"
	"fmt"
	"path"
	"sort"
	"strings"
	"time"

	"github.com/kombifyio/stackkits/internal/confinedfs"
	"github.com/kombifyio/stackkits/internal/localbackuppolicy"
)

// History reports owner-authenticated receipts for the current source policy.
// Availability separately observes the latest current-authority snapshot
// manifest. Neither observation proves complete blob integrity, successful
// application activation, or compliance with a recovery-time objective.
type History struct {
	PhotoLibraries []PhotoLibrary `json:"photoLibraries,omitempty"`
	ObservedAt     time.Time      `json:"observedAt"`
	Scope          string         `json:"scope"`
	Issue          string         `json:"issue,omitempty"`
	Snapshot       EvidenceAge    `json:"snapshot"`
	// RecoveryPoints are the recorded backups without those that are certainly
	// gone from the repository. A backup its retention removed keeps its signed
	// record.
	RecoveryPoints []EvidenceAge `json:"recoveryPoints,omitempty"`
	StagedRestore  EvidenceAge   `json:"stagedRestore"`
	// OpenRestore is a restore that was started and not finished. Until it is
	// finished or abandoned no backup is made.
	OpenRestore        *OpenRestore                  `json:"openRestore,omitempty"`
	Availability       *SnapshotAvailability         `json:"availability,omitempty"`
	RestoreSize        *RestoreSize                  `json:"restoreSize,omitempty"`
	RecoveryObjectives []RecoveryObjectiveAssessment `json:"recoveryObjectives,omitempty"`
}

// OpenRestore names the restore that holds back the backups and the recovery
// point it was started for. Preparing that point again releases them.
type OpenRestore struct {
	OperationID      string    `json:"operationId"`
	SnapshotAnchorID string    `json:"snapshotAnchorId"`
	StartedAt        time.Time `json:"startedAt"`
}

// RestoreSize is how much data a restore of the newest snapshot writes: the
// size of its files, not the smaller, compressed and shared size they take in
// the repository. It is read together with Availability and absent whenever
// that snapshot was not read or does not say.
type RestoreSize struct {
	Bytes      int64     `json:"bytes"`
	EvidenceID string    `json:"evidenceId"`
	MeasuredAt time.Time `json:"measuredAt"`
}

type EvidenceAge struct {
	State            string     `json:"state"`
	EvidenceID       string     `json:"evidenceId,omitempty"`
	PlanHash         string     `json:"planHash,omitempty"`
	CurrentPlan      bool       `json:"currentPlan"`
	RecordedAt       *time.Time `json:"recordedAt,omitempty"`
	CaptureStartedAt *time.Time `json:"captureStartedAt,omitempty"`
	AgeSeconds       *int64     `json:"ageSeconds,omitempty"`
	// Unchecked marks a recovery point of which it is not certain that the
	// repository still holds it.
	Unchecked bool `json:"unchecked,omitempty"`
}

func (s *Service) history(ctx context.Context, configuration Configuration, now time.Time, repositoryReady bool) (History, error) {
	result := History{
		ObservedAt: now.UTC(), Scope: "current-source-policy-receipts",
		Snapshot: EvidenceAge{State: "unverified"}, StagedRestore: EvidenceAge{State: "unverified"},
	}
	currentSource, err := localbackuppolicy.SourceDigest(configuration.Policy.SourceProjection())
	if err != nil {
		return History{}, err
	}
	// A journal that cannot be read is the business of the next backup, which
	// then says so.
	if lease, err := s.blockingRestore(ctx, configuration, false); err == nil && lease != nil {
		result.OpenRestore = &OpenRestore{OperationID: lease.operationID, SnapshotAnchorID: lease.anchorID, StartedAt: lease.approvedAt}
	}
	result.PhotoLibraries = photoLibraries(s.workspaceRoot, configuration)
	var latest *SnapshotAnchor
	points := map[string]SnapshotAnchor{}
	for _, directory := range []string{anchorDirectory, restoreResultDirectory} {
		ids, err := s.historyIDs(ctx, directory)
		if err != nil {
			return History{}, err
		}
		for _, id := range ids {
			if err := ctx.Err(); err != nil {
				return History{}, err
			}
			if directory == anchorDirectory {
				anchor, err := s.loadStoredSnapshotAnchor(id)
				if err != nil {
					result.Issue = "history-incomplete"
					continue
				}
				if len(anchor.Workloads) > 0 {
					continue
				}
				sourceDigest, err := localbackuppolicy.SourceDigest(anchor.Policy.SourceProjection())
				if err != nil {
					result.Issue = "history-incomplete"
					continue
				}
				if anchor.OwnerRef != configuration.OwnerRef || anchor.AuthorityRef != configuration.AuthorityRef ||
					anchor.PolicyArtifactDigest != configuration.PolicyArtifactDigest || sourceDigest != currentSource || anchor.Repository.RepositoryID != configuration.Repository.RepositoryID {
					continue
				}
				result.Snapshot = newerEvidence(result.Snapshot, id, anchor.Lineage.Binding.PlanHash, anchor.Snapshot.CreatedAt, now)
				if result.Snapshot.EvidenceID == id {
					latest = &anchor
				}
				point := newerEvidence(EvidenceAge{}, id, anchor.Lineage.Binding.PlanHash, anchor.Snapshot.CreatedAt, now)
				point.CurrentPlan = point.PlanHash == configuration.Lineage.Binding.PlanHash
				if anchor.Quiescence != nil && anchor.Quiescence.CaptureStartedAt != nil {
					startedAt := *anchor.Quiescence.CaptureStartedAt
					point.CaptureStartedAt = &startedAt
				}
				result.RecoveryPoints = append(result.RecoveryPoints, point)
				points[id] = anchor
				if result.Snapshot.EvidenceID == id && anchor.Quiescence != nil && anchor.Quiescence.CaptureStartedAt != nil {
					startedAt := *anchor.Quiescence.CaptureStartedAt
					result.Snapshot.CaptureStartedAt = &startedAt
				}
				continue
			}
			restore, err := s.loadStoredRestoreResult(id)
			if err != nil {
				result.Issue = "history-incomplete"
				continue
			}
			if restore.OwnerRef != configuration.OwnerRef || restore.AuthorityRef != configuration.AuthorityRef ||
				restore.Request.PolicyArtifactDigest != configuration.PolicyArtifactDigest || restore.Receipt.RepositoryID != configuration.Repository.RepositoryID {
				continue
			}
			anchor, err := s.loadStoredSnapshotAnchor(restore.SnapshotAnchorID)
			if err != nil {
				result.Issue = "history-incomplete"
				continue
			}
			if err := validateRestoreSource(configuration, anchor); err != nil {
				continue
			}
			if restore.Request.SnapshotSourceDigest != "" && restore.Request.SnapshotSourceDigest != currentSource {
				continue
			}
			s.attachPhotoDrill(result.PhotoLibraries, configuration, anchor, restore)
			result.StagedRestore = newerEvidence(result.StagedRestore, id, restore.AuthorizationLineage.Binding.PlanHash, restore.Verification.VerifiedAt, now)
		}
	}
	// Held says nothing about the content: a restore verifies that.
	sort.Slice(result.RecoveryPoints, func(i, j int) bool {
		left, right := result.RecoveryPoints[i], result.RecoveryPoints[j]
		if !left.RecordedAt.Equal(*right.RecordedAt) {
			return left.RecordedAt.After(*right.RecordedAt)
		}
		return left.EvidenceID < right.EvidenceID
	})
	result.RecoveryPoints = s.withoutGonePoints(ctx, configuration, result.RecoveryPoints, points, repositoryReady)
	if err := ctx.Err(); err != nil {
		return History{}, err
	}
	result.Snapshot.CurrentPlan = result.Snapshot.PlanHash != "" && result.Snapshot.PlanHash == configuration.Lineage.Binding.PlanHash
	result.StagedRestore.CurrentPlan = result.StagedRestore.PlanHash != "" && result.StagedRestore.PlanHash == configuration.Lineage.Binding.PlanHash
	availability, restoreSize, err := s.snapshotAvailability(ctx, configuration, result.Snapshot, now, repositoryReady)
	if err != nil {
		return History{}, err
	}
	result.Availability, result.RestoreSize = &availability, restoreSize
	for i := range result.PhotoLibraries {
		row := &result.PhotoLibraries[i]
		row.ObservedAt = availability.ObservedAt
		if row.Excluded || latest == nil || latest.Repository != configuration.Repository || latest.Lineage != configuration.Lineage || result.Issue != "" {
			continue
		}
		current := photoSnapshot(*latest)
		current.Available = availability.State == "present" && availability.EvidenceID == latest.ID && availability.SnapshotID == latest.Snapshot.SnapshotID
		row.Snapshot = &current
		if row.Drill != nil && row.Drill.Anchor == current.Anchor {
			row.Drill.Available = current.Available
		}
	}
	result.RecoveryObjectives = assessRecoveryObjectives(configuration.Policy.RecoveryObjectives, result)
	return result, nil
}

func newerEvidence(previous EvidenceAge, id, planHash string, recordedAt, now time.Time) EvidenceAge {
	if previous.RecordedAt != nil && !recordedAt.After(*previous.RecordedAt) {
		return previous
	}
	utc := recordedAt.UTC()
	result := EvidenceAge{State: "recorded", EvidenceID: id, PlanHash: planHash, RecordedAt: &utc}
	if recordedAt.After(now) {
		result.State = "clock-skew"
		return result
	}
	seconds := int64(now.Sub(recordedAt) / time.Second)
	result.AgeSeconds = &seconds
	return result
}

func (s *Service) historyIDs(ctx context.Context, directory string) ([]string, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	root, err := confinedfs.Open(s.workspaceRoot)
	if err != nil {
		return nil, err
	}
	defer func() { _ = root.Close() }()
	transaction, err := root.BeginTransaction()
	if err != nil {
		return nil, err
	}
	defer func() { _ = transaction.Close() }()
	exists, _, err := transaction.Exists(directory)
	if err != nil || !exists {
		return nil, err
	}
	entries, err := transaction.Walk(directory)
	if err != nil {
		return nil, err
	}
	var ids []string
	for _, entry := range entries {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if entry.Path == directory {
			continue
		}
		name := path.Base(entry.Path)
		id := "sha256:" + strings.TrimSuffix(name, ".json")
		if path.Dir(entry.Path) != directory || !strings.HasSuffix(name, ".json") || !validDigest(id) {
			return nil, fmt.Errorf("backup history contains an unexpected evidence entry: %s", entry.Path)
		}
		ids = append(ids, id)
	}
	return ids, nil
}
