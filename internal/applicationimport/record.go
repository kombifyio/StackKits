// Package applicationimport keeps the record of an import of existing data into
// an installed catalogue application, and the gate that stays closed while an
// import is unfinished. The record holds names, counts and checksums only.
package applicationimport

import (
	"encoding/json"
	"errors"
	"os"
	"path"
	"slices"
	"time"

	"github.com/kombifyio/stackkits/internal/actionableerror"
	"github.com/kombifyio/stackkits/internal/confinedfs"
)

const (
	recordVersion = "stackkit.application-import/v1"
	// Directory holds the import records and, while an import reads a
	// database, its private copy.
	Directory = ".stackkit/own-applications/imports"
	// VaultWorkload is the one application data is imported into.
	VaultWorkload = "vault"
	// ReasonOpen refuses every other change while an import is unfinished.
	ReasonOpen = "application_import_open"
)

// Phases of an import. Every phase outside settledPhases is unfinished.
const (
	PhaseHolding      = "holding-target"
	PhaseStopping     = "stopping-original"
	PhaseReplacing    = "replacing-data"
	PhaseStarting     = "starting-target"
	PhaseAdopted      = "adopted"
	PhaseKeeping      = "keeping-imported-data"
	PhaseReturning    = "returning"
	PhaseRollbackFail = "rollback-failed"
	PhaseRolledBack   = "rolled-back"
	PhaseRestored     = "restored"
	PhaseReleased     = "released"
)

var settledPhases = []string{PhaseAdopted, PhaseRolledBack, PhaseRestored, PhaseReleased}

// Readback is the checksum of one retained copy.
type Readback struct {
	Files  int64  `json:"files"`
	Bytes  int64  `json:"bytes"`
	Digest string `json:"digest"`
}

// Record is everything recovery needs, so it never depends on a Plan.
type Record struct {
	APIVersion  string `json:"apiVersion"`
	OperationID string `json:"operationId"`
	PlanDigest  string `json:"planDigest"`
	Phase       string `json:"phase"`

	// The original: stopped and kept until the owner releases it.
	ContainerID           string `json:"containerId"`
	OriginalRunning       bool   `json:"originalRunning"`
	OriginalRestartPolicy string `json:"originalRestartPolicy"`
	DataSource            string `json:"dataSource"`
	SourceRelease         string `json:"sourceRelease,omitempty"`

	// The installed application and the setup scope of its owner.
	SiteRef        string `json:"siteRef"`
	NodeRef        string `json:"nodeRef"`
	InstanceRef    string `json:"instanceRef"`
	Release        string `json:"release"`
	ComposeProject string `json:"composeProject"`
	ComponentRef   string `json:"componentRef"`
	LogicalName    string `json:"logicalName"`
	PlanHash       string `json:"planHash"`
	HelperImage    string `json:"helperImage"`

	// LiveVolume is the application's own volume. EmptyCopy retains what it
	// held before the import, ImportedCopy what it held before the way back.
	LiveVolume   string    `json:"liveVolume"`
	EmptyCopy    string    `json:"emptyCopy"`
	ImportedCopy string    `json:"importedCopy"`
	Empty        *Readback `json:"empty,omitempty"`
	Imported     *Readback `json:"imported,omitempty"`
	// Replacing says that the live volume may no longer hold either of the
	// two states completely: it is filled again from EmptyCopy before a start.
	Replacing bool `json:"replacing,omitempty"`

	Accounts       int64 `json:"accounts"`
	Organizations  int64 `json:"organizations"`
	Attachments    int64 `json:"attachments"`
	ConfigFileLeft bool  `json:"configFileLeft"`

	At time.Time `json:"at"`
	// AdoptedAt is when the import finished; RetainUntil ends its way back.
	AdoptedAt   time.Time `json:"adoptedAt,omitzero"`
	RetainUntil time.Time `json:"retainUntil,omitzero"`
}

// Open reports an unfinished import.
func (r Record) Open() bool { return !slices.Contains(settledPhases, r.Phase) }

// ResumeOperation names the one caller the closed gate admits: the recovery of
// this import. Its colon keeps it apart from every snapshot operation ID.
func (r Record) ResumeOperation() string { return "application-import:" + r.OperationID }

func recordPath() string { return path.Join(Directory, VaultWorkload+".json") }

// Load returns the import record of the vault, if there is one.
func Load(workspace string) (Record, bool, error) {
	root, err := confinedfs.Open(workspace)
	if err != nil {
		return Record{}, false, err
	}
	defer root.Close()
	t, err := root.BeginTransaction()
	if err != nil {
		return Record{}, false, err
	}
	defer t.Close()
	raw, _, err := t.ReadStableBounded(recordPath(), 64<<10)
	if errors.Is(err, os.ErrNotExist) {
		return Record{}, false, nil
	}
	if err != nil {
		return Record{}, false, err
	}
	var record Record
	if json.Unmarshal(raw, &record) != nil || record.APIVersion != recordVersion || record.OperationID == "" || record.Phase == "" {
		return Record{}, false, errors.New("the application import record is malformed")
	}
	return record, true, nil
}

// Save writes the record. The caller holds the lifecycle lock.
func Save(workspace string, record *Record) error {
	record.APIVersion, record.At = recordVersion, time.Now().UTC()
	raw, err := json.Marshal(record)
	if err != nil {
		return err
	}
	root, err := confinedfs.Open(workspace)
	if err != nil {
		return err
	}
	defer root.Close()
	t, err := root.BeginTransaction()
	if err != nil {
		return err
	}
	err = t.MkdirAll(Directory, 0o700)
	t.Close()
	if err != nil {
		return err
	}
	view, err := root.View(".")
	if err != nil {
		return err
	}
	_, err = view.WriteAtomic0600(recordPath(), raw)
	return err
}

// RequireNoneOpen refuses while an import is unfinished: the application's
// volume may hold a part of the copied data, and no step may start, back up or
// replace it. Only the recovery named by ResumeOperation passes.
func RequireNoneOpen(workspace, resumeOperation string) error {
	record, found, err := Load(workspace)
	if err != nil {
		return err
	}
	if !found || !record.Open() || record.ResumeOperation() == resumeOperation {
		return nil
	}
	return actionableerror.WithObservedDiagnostic(ReasonOpen,
		"It stopped at "+record.Phase+".",
		"Run `stackkit app own --from-container "+record.ContainerID[:min(12, len(record.ContainerID))]+" --into "+VaultWorkload+" --restore-original --operation-id <new-id> --owner-approve`.",
		errors.New(ReasonOpen+": the import of existing data into "+VaultWorkload+" stopped at "+record.Phase))
}
