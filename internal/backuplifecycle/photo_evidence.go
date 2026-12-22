package backuplifecycle

import (
	"encoding/json"
	"errors"
	"path"
	"slices"
	"strings"
	"time"

	"github.com/kombifyio/stackkits/internal/hostdrive"
	"github.com/kombifyio/stackkits/internal/localbackuppolicy"
	"github.com/kombifyio/stackkits/internal/localevidence"
)

// PhotoReadback is produced only by an isolated workload drill after cleanup
// and live re-verification. The staged restore alone never signs this claim.
type PhotoReadback struct {
	RestoreID    string    `json:"restoreId"`
	Workload     string    `json:"workload"`
	Volume       string    `json:"volume"`
	TreeDigest   string    `json:"treeDigest"`
	SampleDigest string    `json:"sampleDigest,omitempty"`
	CompletedAt  time.Time `json:"completedAt"`
}

type signedPhotoReadback struct {
	Proof     PhotoReadback                             `json:"proof"`
	Signature localevidence.OwnerPhotoReadbackSignature `json:"signature"`
}

func (r PhotoReadback) canonical() ([]byte, error) {
	if !validDigest(r.RestoreID) || !validDigest(r.TreeDigest) || (r.SampleDigest != "" && !validDigest(r.SampleDigest)) ||
		r.Workload == "" || r.Volume == "" || r.CompletedAt.IsZero() {
		return nil, errors.New("incomplete isolated photo readback")
	}
	return json.Marshal(r)
}

func (r PhotoReadback) file() string {
	return ".stackkit/backups/photo-readbacks/" + strings.TrimPrefix(digestJSON([]string{r.RestoreID, r.Workload, r.Volume}), "sha256:") + ".json"
}

func RecordPhotoReadback(workspace string, proof PhotoReadback) error {
	raw, err := proof.canonical()
	if err != nil {
		return err
	}
	result, err := LoadRestoreResult(workspace, proof.RestoreID)
	if err != nil {
		return err
	}
	anchor, err := LoadSnapshotAnchor(workspace, result.SnapshotAnchorID)
	if err != nil {
		return err
	}
	if anchor.Snapshot != result.Request.SnapshotReceipt || !slices.ContainsFunc(anchor.Policy.Source.ApplicationVolumes, func(v localbackuppolicy.ApplicationVolume) bool {
		return v.WorkloadRef == proof.Workload && v.VolumeName == proof.Volume && v.Backup && v.BackupDataClass == "photos"
	}) {
		return errors.New("isolated photo readback differs from the verified snapshot scope")
	}
	if proof.CompletedAt.Before(result.Verification.VerifiedAt) || proof.CompletedAt.After(time.Now()) {
		return errors.New("photo readback time outside the verified drill")
	}
	signature, err := localevidence.SignOwnerPhotoReadback(workspace, raw)
	if err != nil {
		return err
	}
	return (&Service{workspaceRoot: workspace}).writeJSON(proof.file(), signedPhotoReadback{proof, signature})
}

// PhotoLibrary describes exactly one governed physical volume. References are
// opaque, including the repository configuration and Kopia manifest (or set).
type PhotoLibrary struct {
	App             string    `json:"app"`
	Component       string    `json:"component"`
	Library         string    `json:"library"`
	Storage         string    `json:"storage"`
	ApplyHash       string    `json:"apply_hash"`
	PlanHash        string    `json:"plan_hash"`
	Destination     string    `json:"destination"`
	ObservedAt      time.Time `json:"observed_at"`
	Excluded        bool      `json:"excluded,omitempty"`
	ExcludedFolders []string  `json:"excluded_folders,omitempty"`
	// Copy is the library's own copy when the node snapshot leaves it out.
	Copy     *PhotoCopy     `json:"copy,omitempty"`
	Snapshot *PhotoSnapshot `json:"snapshot,omitempty"`
	Drill    *PhotoDrill    `json:"drill,omitempty"`
}

// PhotoCopy says where the newest separate copy of a library is.
type PhotoCopy struct {
	Place       string    `json:"place"`
	CompletedAt time.Time `json:"completed_at"`
}

type PhotoSnapshot struct {
	Anchor        string    `json:"anchor"`
	SnapshotID    string    `json:"snapshot_id"`
	ObjectVersion string    `json:"object_version"`
	CopySet       bool      `json:"copy_set"`
	CapturedAt    time.Time `json:"captured_at"`
	Available     bool      `json:"available"`
}

type PhotoDrill struct {
	Scope       string `json:"scope"`
	Storage     string `json:"storage"`
	Destination string `json:"destination"`
	App         string `json:"app"`
	Library     string `json:"library"`
	Component   string `json:"component"`
	Result      string `json:"result"`
	PhotoSnapshot
	VerifiedAt   time.Time `json:"verified_at"`
	ResultID     string    `json:"result_id"`
	TreeDigest   string    `json:"tree_digest"`
	SampleDigest string    `json:"sample_digest,omitempty"`
}

func photoSnapshot(anchor SnapshotAnchor) PhotoSnapshot {
	return PhotoSnapshot{Anchor: anchor.ID, SnapshotID: digestBytes([]byte(anchor.Snapshot.SnapshotID)),
		ObjectVersion: anchor.Snapshot.ContentDigest, CopySet: strings.HasPrefix(anchor.Snapshot.SnapshotID, "stackkit-set."),
		CapturedAt: anchor.Snapshot.CreatedAt}
}

func photoLibraries(workspace string, c Configuration) []PhotoLibrary {
	sources, err := c.Policy.SnapshotSources()
	if err != nil {
		return nil
	}
	source := c.Policy.SourceProjection()
	copies := hostdrive.LoadLibraryCopies(workspace)
	var rows []PhotoLibrary
	for _, v := range source.ApplicationVolumes {
		if v.BackupDataClass != "photos" || !slices.ContainsFunc(source.ApplicationRuntimes, func(rt localbackuppolicy.ApplicationRuntime) bool {
			return !rt.Retained && rt.WorkloadRef == v.WorkloadRef && rt.ComposeProject == v.ComposeProject && rt.SiteRef == v.SiteRef && rt.NodeRef == v.NodeRef
		}) {
			continue
		}
		row := PhotoLibrary{App: v.WorkloadRef, Component: v.ComponentRef, Library: v.VolumeRef, Storage: digestJSON(v),
			ApplyHash: c.Lineage.ApplyResultHash, PlanHash: c.Lineage.Binding.PlanHash, Destination: digestJSON(c.Repository)}
		row.Excluded = !v.Backup || !slices.Contains(source.ManagedVolumeNames, v.VolumeName) || (len(sources) > 0 && !slices.ContainsFunc(sources, func(s localbackuppolicy.SnapshotSource) bool {
			return s.VolumeName == v.VolumeName && s.DataClass == "photos"
		}))
		if copied := copies[v.VolumeName]; row.Excluded && !copied.CompletedAt.IsZero() {
			row.Copy = &PhotoCopy{Place: copied.Place, CompletedAt: copied.CompletedAt}
		}
		root := path.Join(source.ContainerPath, v.VolumeName, "_data")
		for _, exclude := range source.ExcludePaths {
			if root == exclude || strings.HasPrefix(root, exclude+"/") {
				row.Excluded = true
			}
			if strings.HasPrefix(exclude, root+"/") {
				row.ExcludedFolders = append(row.ExcludedFolders, strings.TrimPrefix(exclude, root+"/"))
			}
		}
		rows = append(rows, row)
	}
	return rows
}

// Only the exact source, destination and signed restoration chain can supply
// a drill. An older anchor remains history even if another snapshot is present.
func (s *Service) attachPhotoDrill(rows []PhotoLibrary, c Configuration, anchor SnapshotAnchor, r RestoreResult) {
	if anchor.Repository != c.Repository || anchor.Lineage != c.Lineage || anchor.PolicyArtifactDigest != c.PolicyArtifactDigest ||
		r.AuthorizationLineage != c.Lineage || r.SnapshotLineage != anchor.Lineage || r.Request.SnapshotReceipt != anchor.Snapshot {
		return
	}
	for i := range rows {
		row := &rows[i]
		if row.Excluded {
			continue
		}
		for _, v := range anchor.Policy.Source.ApplicationVolumes {
			if digestJSON(v) != row.Storage {
				continue
			}
			key := PhotoReadback{RestoreID: r.ID, Workload: row.App, Volume: v.VolumeName}
			var signed signedPhotoReadback
			if s.readJSON(key.file(), &signed) != nil {
				continue
			}
			proof := signed.Proof
			raw, err := proof.canonical()
			if err != nil || proof.file() != key.file() || proof.CompletedAt.Before(r.Verification.VerifiedAt) ||
				localevidence.VerifyOwnerPhotoReadback(s.workspaceRoot, raw, signed.Signature) != nil {
				continue
			}
			if row.Drill == nil || proof.CompletedAt.After(row.Drill.VerifiedAt) {
				row.Drill = &PhotoDrill{
					App: row.App, Library: row.Library, Component: row.Component, Storage: row.Storage,
					Destination: row.Destination, Result: "passed", Scope: "library", PhotoSnapshot: photoSnapshot(anchor),
					VerifiedAt: proof.CompletedAt, ResultID: r.ID, TreeDigest: proof.TreeDigest, SampleDigest: proof.SampleDigest,
				}
			}
		}
	}
}
