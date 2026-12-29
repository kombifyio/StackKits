package homegraph

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"sort"
	"time"
)

// Wire schema ids of the node adoption (HOME-GRAPH-TARGET.md sections 6 and
// 8): adopting an existing Home Assistant and changing the leading system
// later run the same inventory, plan and confirmation.
const (
	AdoptionRequestSchema = "stackkit.home-graph-adoption-request/v2"
	AdoptionResultSchema  = "stackkit.home-graph-adoption-result/v1"
	// RegistryBackupSchema identifies the Home Assistant registry backup the
	// node writes before an adoption is applied.
	RegistryBackupSchema = "kombify.home_graph.ha_registry_backup.v2"

	// AdoptionInventory reads Home Assistant and returns the plan; it never
	// writes to Home Assistant. AdoptionApply applies a confirmed plan.
	AdoptionInventory = "inventory"
	AdoptionNetwork   = "network"
	AdoptionApply     = "apply"

	// StatusPlanned answers an inventory; StatusMirrored answers an apply
	// while Home Assistant leads after the confirmed decisions converge.
	StatusPlanned  = "planned"
	StatusMirrored = "mirrored"

	// Adoption record states in the stored mapping.
	AdoptionPending   = "pending"
	AdoptionConfirmed = "confirmed"

	maxAdoptionDecisions = 4096
	maxAdoptionList      = 1024
)

var rePlanDigest = regexp.MustCompile(`^sha256:[0-9a-f]{64}$`)

// ErrAdoptionStale means Home Assistant or the graph changed since the
// inventory the person confirmed; the inventory has to run again.
var ErrAdoptionStale = errors.New("homegraph: the adoption plan changed since the inventory")

// ErrAdoptionUndecided means a conflict of the plan carries no decision and
// no side was chosen for all conflicts.
// Neither side nor decideAll answers which of several counterparts is meant.
var ErrAdoptionUndecided = errors.New("homegraph: a conflict of the adoption plan has no decision")

// AdoptionRecord is the adoption state the node keeps in its mapping. A
// pending record (an inventory of a Home Assistant kombify never wrote to)
// keeps every plain sync from writing until the plan is confirmed; a confirmed
// record names the leading system the person chose, so a later leader change
// goes through the same plan.
type AdoptionRecord struct {
	State           string `json:"state"`
	Leading         string `json:"leading_system"`
	PlanDigest      string `json:"plan_digest"`
	At              string `json:"at"`
	Backup          string `json:"backup,omitempty"`
	PreviousMapping string `json:"previous_mapping,omitempty"`
}

// SyncBlocked reports whether a plain sync with the given leading system must
// not run: an adoption is pending, or the leading system differs from the one
// the person confirmed (a leader change runs through the adoption plan).
func (m Mapping) SyncBlocked(leading string) bool {
	if m.Adoption == nil {
		return false
	}
	return m.Adoption.State != AdoptionConfirmed || m.Adoption.Leading != leading
}

// AdoptionDecision is the person's choice for one conflict. HAID is the
// counterpart of a name_collision kept from Home Assistant, one of its
// candidates.
type AdoptionDecision struct {
	ConflictID string `json:"conflictId"`
	Side       Side   `json:"side"`
	HAID       string `json:"haId,omitempty"`
}

// AdoptionRequest is the document Cloud hands to the node through Homelab.
// The graph's leading_system is the leading system the person chose (kombify
// is preselected). Apply carries the planDigest of the inventory the person
// confirmed and a decision for every conflict, or decideAll.
type AdoptionRequest struct {
	// The receipt of the existing Cloud binding, not the new plan.
	AdoptionDigest string `json:"adoptionDigest,omitempty"`
	// Installation scopes the graph references, not the HA being inventoried.
	Installation  InstallationRef    `json:"installation"`
	SchemaVersion string             `json:"schemaVersion"`
	Mode          string             `json:"mode"`
	Graph         Graph              `json:"graph"`
	PlanDigest    string             `json:"planDigest,omitempty"`
	DecideAll     Side               `json:"decideAll,omitempty"`
	Decisions     []AdoptionDecision `json:"decisions,omitempty"`
}

// Validate checks the schema id, the mode, the graph and the decisions.
func (r AdoptionRequest) Validate() error {
	if r.SchemaVersion != AdoptionRequestSchema {
		return fmt.Errorf("schemaVersion must be %q", AdoptionRequestSchema)
	}
	if err := r.Graph.Validate(); err != nil {
		return err
	}
	if !r.Installation.admitsReceipt(r.AdoptionDigest) {
		return ErrInstallationUnproven
	}
	switch r.Mode {
	case AdoptionInventory, AdoptionNetwork:
		if r.PlanDigest != "" || r.DecideAll != "" || len(r.Decisions) > 0 {
			return errors.New("an inventory carries no planDigest, decideAll or decisions")
		}
		return nil
	case AdoptionApply:
	default:
		return fmt.Errorf("mode must be %q, %q or %q", AdoptionInventory, AdoptionNetwork, AdoptionApply)
	}
	if !rePlanDigest.MatchString(r.PlanDigest) {
		return errors.New("planDigest must be the sha256 digest of the confirmed inventory")
	}
	if r.DecideAll != "" && r.DecideAll != SideKombify && r.DecideAll != SideHA {
		return fmt.Errorf("decideAll %q", r.DecideAll)
	}
	if len(r.Decisions) > maxAdoptionDecisions {
		return fmt.Errorf("decisions: at most %d items", maxAdoptionDecisions)
	}
	seen := map[string]bool{}
	for _, d := range r.Decisions {
		if d.ConflictID == "" || len(d.ConflictID) > 512 {
			return errors.New("decisions: conflictId is invalid")
		}
		if d.Side != SideKombify && d.Side != SideHA {
			return fmt.Errorf("decisions: side %q", d.Side)
		}
		if d.HAID != "" && (d.Side != SideHA || len(d.HAID) > 255) {
			return errors.New("decisions: haId is invalid")
		}
		if seen[d.ConflictID] {
			return errors.New("decisions: duplicate conflictId")
		}
		seen[d.ConflictID] = true
	}
	return nil
}

// AdoptionItem is one matched or one-sided object of the plan.
type AdoptionItem struct {
	Kind      string `json:"kind"`
	KombifyID string `json:"kombifyId"`
	HAID      string `json:"haId"`
	Name      string `json:"name"`
}

// AdoptionConflict is one conflict the person decides.
type AdoptionConflict struct {
	ID         string   `json:"id"`
	Kind       string   `json:"kind"`
	Subject    string   `json:"subject"`
	KombifyID  string   `json:"kombifyId"`
	HAID       string   `json:"haId"`
	Name       string   `json:"name"`
	Kombify    string   `json:"kombify"`
	HA         string   `json:"ha"`
	Candidates []string `json:"candidates"`
	DeletedOn  string   `json:"deletedOn"`
}

// AdoptionBackup names the Home Assistant registry backup written before an
// apply. File is workspace-relative.
type AdoptionBackup struct {
	File    string `json:"file"`
	TakenAt string `json:"takenAt"`
	Floors  int    `json:"floors"`
	Areas   int    `json:"areas"`
	Labels  int    `json:"labels"`
	Devices int    `json:"devices"`
}

// RegistryBackup is the stored Home Assistant registry backup document.
type RegistryBackup struct {
	NativeBackupID string     `json:"native_backup_id"`
	Installation   string     `json:"installation"`
	Schema         string     `json:"schema"`
	TakenAt        string     `json:"taken_at"`
	Floors         []HAFloor  `json:"floors"`
	Areas          []HAArea   `json:"areas"`
	Labels         []HALabel  `json:"labels"`
	Devices        []HADevice `json:"devices"`
}

// NewRegistryBackup wraps a snapshot as a backup document.
func NewRegistryBackup(snap HASnapshot, backupID string, now time.Time) RegistryBackup {
	return RegistryBackup{Schema: RegistryBackupSchema, NativeBackupID: backupID, Installation: snap.Installation, TakenAt: now.UTC().Format(time.RFC3339),
		Floors: nonNil(snap.Floors), Areas: nonNil(snap.Areas), Labels: nonNil(snap.Labels), Devices: nonNil(snap.Devices)}
}

func nonNil[T any](s []T) []T {
	if s == nil {
		return []T{}
	}
	return s
}

// AdoptionResult is the document the node returns. An inventory carries the
// plan only; an apply also carries the merged graph Cloud stores, the links,
// the drift and the backup.
type AdoptionResult struct {
	SchemaVersion  string             `json:"schemaVersion"`
	Mode           string             `json:"mode"`
	Status         string             `json:"status"`
	Revision       int64              `json:"revision"`
	LeadingSystem  string             `json:"leadingSystem"`
	FirstRun       bool               `json:"firstRun"`
	PlanDigest     string             `json:"planDigest"`
	Matched        []AdoptionItem     `json:"matched"`
	OnlyKombify    []AdoptionItem     `json:"onlyKombify"`
	OnlyHA         []AdoptionItem     `json:"onlyHomeAssistant"`
	NetworkDevices []NetworkDevice    `json:"networkDevices,omitempty"`
	Conflicts      []AdoptionConflict `json:"conflicts"`
	// An incomplete preview is for inspection only. Even decideAll cannot
	// approve a decision that the person could not see.
	Truncated  bool            `json:"truncated"`
	Graph      *Graph          `json:"graph"`
	Operations int             `json:"operations"`
	Links      SyncLinks       `json:"links"`
	Drift      []SyncDrift     `json:"drift"`
	Backup     *AdoptionBackup `json:"backup"`
	Inventory  SyncInventory   `json:"inventory"`
	SyncedAt   string          `json:"syncedAt"`
}

// Digest is the content address of the plan the person sees: matches,
// one-sided objects and conflicts with both sides' values, at one revision.
// The confirmation additionally fixes the selected leader and the node mapping.
func (ap AdoptionPlan) Digest() string {
	matched := append([]Match(nil), ap.Matched...)
	sort.Slice(matched, func(i, j int) bool {
		if matched[i].Kind != matched[j].Kind {
			return matched[i].Kind < matched[j].Kind
		}
		return matched[i].KombifyID < matched[j].KombifyID
	})
	sortOnly := func(in []Only) []Only {
		out := append([]Only(nil), in...)
		sort.Slice(out, func(i, j int) bool {
			if out[i].Kind != out[j].Kind {
				return out[i].Kind < out[j].Kind
			}
			return out[i].ID < out[j].ID
		})
		return out
	}
	conflicts := append([]Conflict(nil), ap.Conflicts...)
	sort.Slice(conflicts, func(i, j int) bool {
		if conflicts[i].ID != conflicts[j].ID {
			return conflicts[i].ID < conflicts[j].ID
		}
		return conflicts[i].HAID < conflicts[j].HAID
	})
	graph := ap.Graph
	graph.LeadingSystem = ""
	snapshot := ap.Snapshot
	snapshot.Floors = append([]HAFloor{}, snapshot.Floors...)
	snapshot.Areas = append([]HAArea{}, snapshot.Areas...)
	for i := range snapshot.Areas {
		// Native timestamps and area sensors are for removal checks only.
		// They do not change the owner's adoption choices.
		snapshot.Areas[i].CreatedAt, snapshot.Areas[i].ModifiedAt = 0, 0
		snapshot.Areas[i].HumidityEntityID, snapshot.Areas[i].TemperatureEntityID = nil, nil
	}
	snapshot.Devices = append([]HADevice{}, snapshot.Devices...)
	for i := range snapshot.Devices {
		snapshot.Devices[i].Identifiers = sortedPairs(snapshot.Devices[i].Identifiers)
		snapshot.Devices[i].Connections = sortedPairs(snapshot.Devices[i].Connections)
	}
	snapshot.Labels = append([]HALabel{}, snapshot.Labels...)
	snapshot.Entities = append([]HAEntity{}, snapshot.Entities...)
	for i := range snapshot.Entities {
		snapshot.Entities[i].AreaID = nil // adoption does not use it
	}
	sort.Slice(snapshot.Floors, func(i, j int) bool { return snapshot.Floors[i].FloorID < snapshot.Floors[j].FloorID })
	sort.Slice(snapshot.Areas, func(i, j int) bool { return snapshot.Areas[i].AreaID < snapshot.Areas[j].AreaID })
	sort.Slice(snapshot.Devices, func(i, j int) bool { return snapshot.Devices[i].ID < snapshot.Devices[j].ID })
	sort.Slice(snapshot.Labels, func(i, j int) bool { return snapshot.Labels[i].LabelID < snapshot.Labels[j].LabelID })
	sort.Slice(snapshot.Entities, func(i, j int) bool {
		if snapshot.Entities[i].EntityID != snapshot.Entities[j].EntityID {
			return snapshot.Entities[i].EntityID < snapshot.Entities[j].EntityID
		}
		return deref(snapshot.Entities[i].DeviceID) < deref(snapshot.Entities[j].DeviceID)
	})
	raw, _ := json.Marshal(struct {
		Graph       Graph
		Snapshot    HASnapshot
		FirstRun    bool
		Matched     []Match
		OnlyKombify []Only
		OnlyHA      []Only
		Conflicts   []Conflict
	}{graph, snapshot, ap.FirstRun, matched, sortOnly(ap.OnlyKombify), sortOnly(ap.OnlyHA), conflicts})
	sum := sha256.Sum256(raw)
	return "sha256:" + hex.EncodeToString(sum[:])
}

func sortedPairs(in [][]string) [][]string {
	if len(in) == 0 {
		return nil
	}
	out := make([][]string, len(in))
	for i, p := range in {
		out[i] = append([]string(nil), p...)
	}
	sort.Slice(out, func(i, j int) bool {
		for k := 0; k < len(out[i]) && k < len(out[j]); k++ {
			if out[i][k] != out[j][k] {
				return out[i][k] < out[j][k]
			}
		}
		return len(out[i]) < len(out[j])
	})
	return out
}

// IsFirstAdoption reports whether kombify has never written, linked or adopted
// anything in this Home Assistant. The label stays when the person has every
// linked area removed again.
func (m Mapping) IsFirstAdoption() bool {
	return !m.partialAdoption() && len(m.PendingRemoved) == 0 && (m.Adoption == nil || m.Adoption.State == AdoptionPending) && m.LabelID == "" && len(m.Floors) == 0 && len(m.Areas) == 0 && len(m.Devices) == 0
}

// A pending preview has no backup. Once an apply started, even a failed
// write consumes the confirmation and the next preview must account for it.
func (m Mapping) partialAdoption() bool {
	return m.Adoption != nil && m.Adoption.State == AdoptionPending && m.Adoption.Backup != ""
}

// adoptionPlan uses the local links of this home only. A matching installation
// on the request is independent proof for references in the Cloud graph. A
// pre-binding map may suggest existing rooms in an explicit preview, never
// ownership, devices or an automatic projection.
func adoptionPlan(req AdoptionRequest, snap HASnapshot, stored Mapping) AdoptionPlan {
	g := req.Graph
	bound := stored.forInstallation(snap.Installation, g.SpaceID)
	if (bound.partialAdoption() || (bound.PendingCommit != "" && req.AdoptionDigest != bound.PendingCommit)) && g.Revision+1 >= bound.MinRevision {
		// An unrelated edit may have advanced the revision without Cloud
		// receiving the imports. Offer them again and recall deletions.
		bound.retryImports(g)
		bound.recallRemovals()
	} else {
		bound.PendingRemoved = nil
		bound.PendingImports = nil
	}
	var proposals Mapping
	if req.Installation == UnboundInstallation || string(req.Installation) != snap.Installation {
		g = withoutHAReferences(g)
		if stored.Installation == "" && req.Installation == UnboundInstallation && req.Mode != AdoptionNetwork {
			proposals = stored
		}
	}
	return planAdoption(g, snap, bound, bound.IsFirstAdoption(), proposals)
}

// Include the mapping being replaced, even when it belongs to a different
// household and contributes no links. Keep the chain of confirmations after
// Cloud acknowledges an apply. A delayed preview for A cannot take the node
// back after B adopted it, even when the two registries look identical.
func (m Mapping) confirmationDigest(req AdoptionRequest, ap AdoptionPlan) string {
	previous := m.PendingCommit
	if m.Adoption != nil && (m.Adoption.State == AdoptionConfirmed || m.partialAdoption()) {
		previous = m.Adoption.PlanDigest
	}
	input, _ := json.Marshal([]any{ap.Digest(), req.Graph.LeadingSystem, req.Installation, req.AdoptionDigest, m.SpaceID, m.Installation, m.MinRevision, previous})
	sum := sha256.Sum256(input)
	return "sha256:" + hex.EncodeToString(sum[:])
}

func (m Mapping) admitsAdoption(g Graph) bool {
	if m.SpaceID != g.SpaceID || g.Revision >= m.MinRevision {
		return true
	}
	return g.Revision+1 == m.MinRevision && rePlanDigest.MatchString(m.PendingCommit)
}

// RunAdoption runs one adoption step against Home Assistant.
//
// The plan uses the stored links and the references in the graph only when the
// mapping is bound to the installation Home Assistant proves. Any other Home
// Assistant is planned as a first run, and the stored mapping is returned
// untouched until an apply for the new installation has completed.
//
// Inventory reads the registries, plans the adoption and writes nothing to
// Home Assistant; on a first adoption the returned mapping carries a pending
// record so plain syncs stay observed until the plan is confirmed.
//
// Apply re-plans, refuses with ErrInstallationUnproven when Home Assistant does
// not name its installation, with ErrAdoptionStale when the plan differs from
// the confirmed digest (checked again right before the first write) and with
// ErrAdoptionUndecided when a conflict has no decision, resolves the decisions,
// verifies a native backup, saves its id with the registry snapshot and applies their
// projection before mirroring the chosen leader. Nothing is ever deleted in
// Home Assistant.
// On an apply error the returned mapping holds the progress made and is
// pending, so no plain sync builds on half an adoption. When the adoption was
// to replace the links of another installation, those stay instead; the next
// plan finds the objects already created by their name.
func RunAdoption(ctx context.Context, reg Registry, req AdoptionRequest, m Mapping, now time.Time, backup func(HASnapshot, string) (AdoptionBackup, error)) (AdoptionResult, Mapping, error) {
	m = m.Clone()
	snap, err := reg.Snapshot(ctx)
	if err != nil {
		return AdoptionResult{}, m, err
	}
	ap := adoptionPlan(req, snap, m)
	bound, firstRun := ap.Mapping, ap.FirstRun
	at := now.UTC().Format(time.RFC3339)

	result := AdoptionResult{SchemaVersion: AdoptionResultSchema, Mode: req.Mode, Status: StatusPlanned, Revision: req.Graph.Revision,
		LeadingSystem: req.Graph.LeadingSystem, FirstRun: firstRun, Drift: []SyncDrift{}, SyncedAt: at}
	if req.Mode == AdoptionNetwork {
		if m.partialAdoption() || (m.SpaceID != "" && (m.SpaceID != req.Graph.SpaceID || req.Graph.Revision < m.MinRevision || req.AdoptionDigest != m.confirmedDigest())) {
			return AdoptionResult{}, m, ErrInstallationChanged
		}
		// A device lookup never starts a pending first adoption.
		result.networkInventory(ap)
		// Only confirm a destination the owner has already adopted. An
		// unbound lookup can suggest names but cannot grant a device link.
		if req.Installation != UnboundInstallation {
			if !installationID.MatchString(snap.Installation) {
				return AdoptionResult{}, m, ErrInstallationUnproven
			}
			if string(req.Installation) != snap.Installation || m.Installation != snap.Installation || m.SpaceID != req.Graph.SpaceID {
				return AdoptionResult{}, m, ErrInstallationChanged
			}
			result.Inventory.Installation = snap.Installation
		}
		// This digest describes the redacted list only. It cannot confirm
		// an adoption or fingerprint unrelated registry data.
		rows, _ := json.Marshal(result.NetworkDevices)
		sum := sha256.Sum256(append([]byte("network:"), rows...))
		result.PlanDigest = "sha256:" + hex.EncodeToString(sum[:])
		return result, m, nil
	}
	digest := m.confirmationDigest(req, ap)
	result.PlanDigest = digest
	result.fillPlan(ap)

	if req.Mode == AdoptionInventory {
		// Only a mapping without links turns pending. Looking at another
		// installation changes nothing for the bound one, and links of an
		// unknown installation block a plain sync by themselves.
		if !m.partialAdoption() && m.IsFirstAdoption() && (m.Installation == "" || m.Installation == snap.Installation) {
			m.Adoption = &AdoptionRecord{State: AdoptionPending, Leading: req.Graph.LeadingSystem, PlanDigest: digest, At: at}
		}
		result.Links = SyncLinks{Floors: cloneMap(bound.Floors), Areas: cloneMap(bound.Areas), Devices: cloneMap(bound.Devices)}
		result.Inventory = inventoryOf(snap, bound)
		return result, m, nil
	}

	if !installationID.MatchString(snap.Installation) {
		return AdoptionResult{}, m, ErrInstallationUnproven
	}
	if result.Truncated || req.PlanDigest != digest || !m.admitsAdoption(req.Graph) || req.Graph.Revision == 9007199254740991 {
		return AdoptionResult{}, m, ErrAdoptionStale
	}
	decisions := map[string]Decision{}
	for _, d := range req.Decisions {
		decisions[d.ConflictID] = Decision{Side: d.Side, HAID: d.HAID}
	}
	known, chosen := map[string]bool{}, map[string]bool{}
	for _, c := range ap.Conflicts {
		known[c.ID] = true
		if _, ok := decisions[c.ID]; !ok {
			if req.DecideAll == "" {
				return AdoptionResult{}, m, ErrAdoptionUndecided
			}
			decisions[c.ID] = Decision{Side: req.DecideAll}
		}
		d := decisions[c.ID]
		if c.Kind != ConflictNameCollision {
			if d.HAID != "" {
				return AdoptionResult{}, m, ErrAdoptionStale
			}
			continue
		}
		if d.Side == SideHA {
			if !slices.Contains(c.Candidates, d.HAID) || chosen[c.Subject+":"+d.HAID] {
				return AdoptionResult{}, m, ErrAdoptionUndecided
			}
			chosen[c.Subject+":"+d.HAID] = true
		}
	}
	for id := range decisions {
		if !known[id] {
			return AdoptionResult{}, m, ErrAdoptionStale
		}
	}

	merged, projection, err := Resolve(ap, decisions)
	if err != nil {
		return AdoptionResult{}, m, err
	}
	// Every confirmed adoption and leader change needs its own native
	// backup, even if a previous mapping already records one.
	backupID, err := verifiedBackup(ctx, reg, snap.Installation)
	if err != nil {
		return AdoptionResult{}, m, err
	}
	projection.Mapping.NativeBackupID = backupID
	ref, err := backup(snap, backupID)
	if err != nil {
		return AdoptionResult{}, m, fmt.Errorf("homegraph: registry backup: %w", err)
	}
	result.Backup = &ref

	// The person confirmed the plan for what Home Assistant held then. Read it
	// once more after the backup: another installation or another content is
	// another plan, and nothing has been written yet.
	before, err := reg.Snapshot(ctx)
	if err != nil {
		return AdoptionResult{}, m, err
	}
	if !installationID.MatchString(before.Installation) {
		return AdoptionResult{}, m, ErrInstallationUnproven
	}
	if before.Installation != snap.Installation || m.confirmationDigest(req, adoptionPlan(req, before, m)) != digest {
		return AdoptionResult{}, m, ErrAdoptionStale
	}
	failed := func(progress Mapping, err error) (AdoptionResult, Mapping, error) {
		if m.Replaces(snap.Installation, req.Graph.SpaceID) || errors.Is(err, ErrInstallationChanged) {
			return AdoptionResult{}, m, err
		}
		progress.PendingCommit = ""
		progress.MinRevision = req.Graph.Revision
		progress.rememberImports(ap.Graph, merged)
		progress.rememberRemovals(ap)
		progress.Adoption = &AdoptionRecord{State: AdoptionPending, Leading: req.Graph.LeadingSystem, PlanDigest: digest, At: at, Backup: ref.File}
		return AdoptionResult{}, progress, err
	}

	result.Status = StatusApplied
	next := projection.Mapping
	var skipped []Drift
	snap = before
	if !projection.Empty() {
		var applyErr error
		next, skipped, applyErr = ApplyPlan(ctx, reg, before, projection)
		after, verifyErr := confirmInstallation(ctx, reg, snap.Installation)
		if applyErr != nil || verifyErr != nil {
			return failed(next, errors.Join(applyErr, verifyErr))
		}
		snap = after
		result.Operations = len(projection.Ops)
	}
	for _, list := range [][]Drift{projection.Drift, skipped} {
		for _, d := range list {
			if len(result.Drift) == maxDrift {
				break
			}
			result.Drift = append(result.Drift, syncDrift(snap, d))
		}
	}
	if merged.LeadingSystem == LeadingHomeAssistant {
		result.Status = StatusMirrored
	}
	next.normalize()
	// Cloud stores an accepted proposal at the following revision. Until
	// that commit is visible even a delayed command for this HA is stale.
	next.MinRevision, next.TargetRequired = req.Graph.Revision+1, true
	next.PendingCommit = digest
	next.rememberImports(ap.Graph, merged)
	next.rememberRemovals(ap)
	next.LinkHeld = nil
	next.VoiceHeld = nil
	next.Adoption = &AdoptionRecord{State: AdoptionConfirmed, Leading: merged.LeadingSystem, PlanDigest: digest, At: at, Backup: ref.File}
	result.LeadingSystem = merged.LeadingSystem
	result.Graph = &merged
	result.Links = SyncLinks{Floors: cloneMap(next.Floors), Areas: cloneMap(next.Areas), Devices: cloneMap(next.Devices)}
	result.Inventory = inventoryOf(snap, next)
	return result, next, nil
}

func (r *AdoptionResult) fillPlan(ap AdoptionPlan) {
	r.Matched, r.OnlyKombify, r.OnlyHA, r.Conflicts = []AdoptionItem{}, []AdoptionItem{}, []AdoptionItem{}, []AdoptionConflict{}
	for _, m := range ap.Matched {
		if len(r.Matched) == maxAdoptionList {
			r.Truncated = true
			break
		}
		r.Matched = append(r.Matched, AdoptionItem{Kind: m.Kind, KombifyID: m.KombifyID, HAID: clip(m.HAID), Name: clip(m.Name)})
	}
	for _, o := range ap.OnlyKombify {
		if len(r.OnlyKombify) == maxAdoptionList {
			r.Truncated = true
			break
		}
		r.OnlyKombify = append(r.OnlyKombify, AdoptionItem{Kind: o.Kind, KombifyID: o.ID, Name: clip(o.Name)})
	}
	for _, o := range ap.OnlyHA {
		if len(r.OnlyHA) == maxAdoptionList {
			r.Truncated = true
			break
		}
		r.OnlyHA = append(r.OnlyHA, AdoptionItem{Kind: o.Kind, HAID: clip(o.ID), Name: clip(o.Name)})
	}
	for _, c := range ap.Conflicts {
		if len(r.Conflicts) == maxAdoptionList {
			r.Truncated = true
			break
		}
		cands := make([]string, 0, len(c.Candidates))
		for _, cand := range c.Candidates {
			cands = append(cands, clip(cand))
		}
		r.Conflicts = append(r.Conflicts, AdoptionConflict{ID: c.ID, Kind: string(c.Kind), Subject: c.Subject, KombifyID: c.KombifyID, HAID: clip(c.HAID),
			Name: clip(c.Name), Kombify: clip(c.Kombify), HA: clip(c.HA), Candidates: cands, DeletedOn: string(c.DeletedOn)})
	}
}
