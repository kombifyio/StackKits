package applicationlifecycle

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/kombifyio/stackkits/internal/backupcustody"
	"github.com/kombifyio/stackkits/internal/confinedfs"
	"github.com/kombifyio/stackkits/internal/engine"
)

const (
	BootstrapRecordAPIVersion = "stackkit.bootstrap-lifecycle-record/v1"
	bootstrapRecordDir        = ".stackkit/lifecycle"
	bootstrapRecordFileName   = "bootstrap.json"
	bootstrapRecordRelPath    = bootstrapRecordDir + "/" + bootstrapRecordFileName
)

// BootstrapGlobalResult preserves a global bootstrap/setup outcome that has no
// workload ID (for example, when automatic owner setup failed to start).
type BootstrapGlobalResult struct {
	Scope          string `json:"scope"`
	ActionRef      string `json:"actionRef,omitempty"`
	Category       string `json:"category,omitempty"`
	Status         string `json:"status"`
	ManualRecovery bool   `json:"manualRecovery,omitempty"`
	Detail         string `json:"detail,omitempty"`
	RetryAction    string `json:"retryAction,omitempty"`
}

// BootstrapTargetResult preserves one per-workload or per-target outcome
// (mandatory gate isolation, Tier-2a owner setup, or Tier-2b personalization).
type BootstrapTargetResult struct {
	WorkloadRef    string `json:"workloadRef,omitempty"`
	TargetRef      string `json:"targetRef,omitempty"`
	ActionRef      string `json:"actionRef,omitempty"`
	Category       string `json:"category,omitempty"`
	BootstrapLevel string `json:"bootstrapLevel,omitempty"`
	Status         string `json:"status"`
	Exposure       string `json:"exposure,omitempty"`
	Isolated       bool   `json:"isolated,omitempty"`
	ManualRecovery bool   `json:"manualRecovery,omitempty"`
	Detail         string `json:"detail,omitempty"`
	RetryAction    string `json:"retryAction,omitempty"`
	// Settings is the receipt of a personalization: names and states, never
	// values.
	Settings []engine.PersonalizedSetting `json:"settings,omitempty"`
}

// BootstrapRecord is the durable, digest-verified lifecycle summary of global
// and per-target bootstrap/personalization results.
type BootstrapRecord struct {
	APIVersion           string                  `json:"apiVersion"`
	RunID                string                  `json:"runId,omitempty"`
	PlanHash             string                  `json:"planHash,omitempty"`
	BootstrapLevel       string                  `json:"bootstrapLevel,omitempty"`
	BootstrapLevelSource string                  `json:"bootstrapLevelSource,omitempty"`
	Tier1Status          string                  `json:"tier1Status"`
	Tier2Status          string                  `json:"tier2Status"`
	Global               []BootstrapGlobalResult `json:"global,omitempty"`
	Targets              []BootstrapTargetResult `json:"targets,omitempty"`
	UpdatedAt            time.Time               `json:"updatedAt"`
	RecordDigest         string                  `json:"recordDigest"`
}

// SaveBootstrapRecord persists global and per-target bootstrap results
// atomically under workspace custody so a global start failure without a
// workload ID is never lost.
func (store Store) SaveBootstrapRecord(record BootstrapRecord) (BootstrapRecord, error) {
	if strings.TrimSpace(store.Workspace) == "" {
		return BootstrapRecord{}, errors.New("application lifecycle workspace is required")
	}
	record.APIVersion = BootstrapRecordAPIVersion
	if strings.TrimSpace(record.Tier1Status) == "" {
		record.Tier1Status = "passed"
	}
	if strings.TrimSpace(record.Tier2Status) == "" {
		record.Tier2Status = deriveBootstrapRecordTier2Status(record)
	}
	// Never allow a record containing a non-passing global or target failure to claim passed or skipped-clean-rollout.
	if record.Tier2Status == "passed" || record.Tier2Status == StatusSkippedCleanRollout {
		if derived := deriveBootstrapRecordTier2Status(record); derived != "passed" {
			record.Tier2Status = derived
		}
	}
	record.Global = append([]BootstrapGlobalResult(nil), record.Global...)
	record.Targets = append([]BootstrapTargetResult(nil), record.Targets...)
	sort.SliceStable(record.Global, func(i, j int) bool {
		if record.Global[i].Scope != record.Global[j].Scope {
			return record.Global[i].Scope < record.Global[j].Scope
		}
		return record.Global[i].ActionRef < record.Global[j].ActionRef
	})
	sort.SliceStable(record.Targets, func(i, j int) bool {
		if record.Targets[i].WorkloadRef != record.Targets[j].WorkloadRef {
			return record.Targets[i].WorkloadRef < record.Targets[j].WorkloadRef
		}
		if record.Targets[i].TargetRef != record.Targets[j].TargetRef {
			return record.Targets[i].TargetRef < record.Targets[j].TargetRef
		}
		return record.Targets[i].ActionRef < record.Targets[j].ActionRef
	})
	record.UpdatedAt = normalizedNow(record.UpdatedAt)
	record.RecordDigest = bootstrapRecordDigest(record)

	root, err := confinedfs.Open(filepath.Clean(store.Workspace))
	if err != nil {
		return BootstrapRecord{}, fmt.Errorf("open bootstrap lifecycle workspace: %w", err)
	}
	defer root.Close()
	tx, err := root.BeginTransaction()
	if err != nil {
		return BootstrapRecord{}, fmt.Errorf("begin bootstrap lifecycle transaction: %w", err)
	}
	defer tx.Close()
	if err := tx.MkdirAll(bootstrapRecordDir, 0o700); err != nil {
		return BootstrapRecord{}, fmt.Errorf("create bootstrap lifecycle root: %w", err)
	}
	lock, err := tx.TryAcquireOutputLock(bootstrapRecordDir)
	if err != nil {
		return BootstrapRecord{}, fmt.Errorf("acquire bootstrap lifecycle lock: %w", err)
	}
	defer lock.Release()

	raw, err := json.MarshalIndent(record, "", "  ")
	if err != nil {
		return BootstrapRecord{}, fmt.Errorf("encode bootstrap lifecycle record: %w", err)
	}
	raw = append(raw, '\n')
	view, err := root.View(bootstrapRecordDir)
	if err != nil {
		return BootstrapRecord{}, fmt.Errorf("open bootstrap lifecycle view: %w", err)
	}
	written, err := view.WriteAtomic0600(bootstrapRecordFileName, raw)
	if err != nil || !written.Installed || !written.FileSynced {
		if err == nil {
			err = errors.New("bootstrap lifecycle record was not durably installed")
		}
		return BootstrapRecord{}, fmt.Errorf("persist bootstrap lifecycle record: %w", err)
	}
	absDir := filepath.Join(root.Name(), filepath.FromSlash(bootstrapRecordDir))
	if err := backupcustody.ProtectPrivatePath(absDir, true); err != nil {
		return BootstrapRecord{}, fmt.Errorf("protect bootstrap lifecycle root: %w", err)
	}
	if err := backupcustody.ProtectPrivatePath(filepath.Join(absDir, bootstrapRecordFileName), false); err != nil {
		return BootstrapRecord{}, fmt.Errorf("protect bootstrap lifecycle record: %w", err)
	}
	return record, nil
}

// LoadBootstrapRecord reads and verifies the persisted bootstrap lifecycle
// record. Returns exists=false when none has been recorded yet.
func (store Store) LoadBootstrapRecord() (BootstrapRecord, bool, error) {
	if strings.TrimSpace(store.Workspace) == "" {
		return BootstrapRecord{}, false, errors.New("application lifecycle workspace is required")
	}
	root, err := confinedfs.Open(filepath.Clean(store.Workspace))
	if err != nil {
		return BootstrapRecord{}, false, fmt.Errorf("open bootstrap lifecycle workspace: %w", err)
	}
	defer root.Close()
	tx, err := root.BeginTransaction()
	if err != nil {
		return BootstrapRecord{}, false, fmt.Errorf("begin bootstrap lifecycle read: %w", err)
	}
	defer tx.Close()
	exists, info, err := tx.Exists(bootstrapRecordRelPath)
	if err != nil {
		return BootstrapRecord{}, false, fmt.Errorf("inspect bootstrap lifecycle record: %w", err)
	}
	if !exists {
		return BootstrapRecord{}, false, nil
	}
	if !info.Mode().IsRegular() || info.Size() <= 0 || info.Size() > 1<<20 {
		return BootstrapRecord{}, false, errors.New("bootstrap lifecycle record file is invalid")
	}
	raw, _, err := tx.ReadStable(bootstrapRecordRelPath)
	if err != nil {
		return BootstrapRecord{}, false, fmt.Errorf("read bootstrap lifecycle record: %w", err)
	}
	var record BootstrapRecord
	dec := json.NewDecoder(strings.NewReader(string(raw)))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&record); err != nil {
		return BootstrapRecord{}, false, fmt.Errorf("decode bootstrap lifecycle record: %w", err)
	}
	if record.APIVersion != BootstrapRecordAPIVersion || record.RecordDigest != bootstrapRecordDigest(record) {
		return BootstrapRecord{}, false, errors.New("bootstrap lifecycle record digest is invalid")
	}
	return record, true, nil
}

func bootstrapRecordDigest(record BootstrapRecord) string {
	record.RecordDigest = ""
	raw, _ := json.Marshal(record)
	sum := sha256.Sum256(raw)
	return "sha256:" + hex.EncodeToString(sum[:])
}

func deriveBootstrapRecordTier2Status(record BootstrapRecord) string {
	anyRecovery := false
	anyBootstrapDegraded := false
	anyPersonalizationDegraded := false
	for _, g := range record.Global {
		if g.ManualRecovery || g.Status == StatusRecoveryRequired {
			anyRecovery = true
			continue
		}
		if isDegradedBootstrapStatus(g.Status) {
			if g.Category == "personalization" {
				anyPersonalizationDegraded = true
			} else {
				anyBootstrapDegraded = true
			}
		}
	}
	for _, t := range record.Targets {
		if t.ManualRecovery || t.Status == StatusRecoveryRequired {
			anyRecovery = true
			continue
		}
		if t.Isolated || isDegradedBootstrapStatus(t.Status) {
			if t.Category == "personalization" || t.Status == "personalization_degraded" {
				anyPersonalizationDegraded = true
			} else {
				anyBootstrapDegraded = true
			}
		}
	}
	switch {
	case anyRecovery:
		return StatusRecoveryRequired
	case anyBootstrapDegraded:
		return StatusBootstrapDegraded
	case anyPersonalizationDegraded:
		return "personalization_degraded"
	default:
		return "passed"
	}
}

func isDegradedBootstrapStatus(status string) bool {
	switch strings.ToLower(strings.TrimSpace(status)) {
	case "", "passed", "succeeded", "applied", "already-set-up", "skipped", "skipped-clean-rollout", "skipped-owner-stopped", "setup-pending", "owner-input-required", "cleaned_up":
		return false
	default:
		return true
	}
}
