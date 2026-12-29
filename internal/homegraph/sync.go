package homegraph

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"time"
)

// Wire schema ids of the node sync (StackKits operation
// application.home-graph.sync).
const (
	SyncRequestSchema = "stackkit.home-graph-sync-request/v2"
	SyncResultSchema  = "stackkit.home-graph-sync-result/v1"

	// MaxSyncDocumentBytes bounds the request and the result document.
	MaxSyncDocumentBytes = 512 << 10
	maxRestore           = 256
	maxInventoryFloors   = 32
	maxInventoryAreas    = 256
	maxDrift             = 256
	maxText              = 255
)

// clip bounds a Home Assistant string to the result schema (255 runes).
func clip(s string) string {
	r := []rune(s)
	if len(r) <= maxText {
		return s
	}
	return string(r[:maxText])
}

var ErrAdoptionRequired = errors.New("homegraph: existing Home Assistant requires confirmed adoption")

// PartialSyncError ends an admitted run that stopped after its writes to Home
// Assistant had started. The mapping returned with it holds the links made so
// far in the bound installation, and the caller stores it so the next run
// resumes. No other error of Sync leaves anything to store.
type PartialSyncError struct {
	// Confirmed is set when Home Assistant still proved the bound installation
	// after the run stopped. It is unset when it could not be asked again.
	Confirmed bool
	Err       error
}

func (e *PartialSyncError) Error() string { return e.Err.Error() }

func (e *PartialSyncError) Unwrap() error { return e.Err }

// Sync statuses.
const (
	StatusApplied  = "applied"
	StatusObserved = "observed"
)

// SyncRequest is the document Cloud hands to a node through Homelab.
type SyncRequest struct {
	// AdoptionDigest identifies the apply whose result Cloud committed.
	AdoptionDigest string          `json:"adoptionDigest,omitempty"`
	Installation   InstallationRef `json:"installation"`
	SchemaVersion  string          `json:"schemaVersion"`
	Graph          Graph           `json:"graph"`
	Restore        []Restore       `json:"restore"`
	// Only callers that understand node-issued references request offers.
	ReportAreaRemovalRefs bool     `json:"reportAreaRemovalRefs,omitempty"`
	RemoveAreaRefs        []string `json:"removeAreaRefs,omitempty"`
}

// Validate checks the schema id, the graph, the restore and the removal list.
func (r SyncRequest) Validate() error {
	if r.SchemaVersion != SyncRequestSchema {
		return fmt.Errorf("schemaVersion must be %q", SyncRequestSchema)
	}
	if err := r.Graph.Validate(); err != nil {
		return err
	}
	if !r.Installation.admitsReceipt(r.AdoptionDigest) {
		return ErrInstallationUnproven
	}
	if len(r.Restore) > maxRestore {
		return fmt.Errorf("restore: at most %d items", maxRestore)
	}
	if len(r.RemoveAreaRefs) > 0 && (!r.ReportAreaRemovalRefs || r.Installation == UnboundInstallation || r.Graph.LeadingSystem != LeadingKombify) {
		return errors.New("removeAreaRefs: expected a bound kombify projection with removal reporting")
	}
	if err := validateRemoveAreaRefs(r.RemoveAreaRefs); err != nil {
		return err
	}
	fields := map[string]map[string]bool{
		"floor":  setOf("name", "level"),
		"area":   setOf("name", "floor"),
		"device": setOf("area"),
	}
	seen := map[string]bool{}
	for _, item := range r.Restore {
		allowed, ok := fields[item.Kind]
		if !ok || !allowed[item.Field] {
			return fmt.Errorf("restore: %s field %q is not restorable", item.Kind, item.Field)
		}
		valid := map[string]bool{"floor": reFloor.MatchString(item.KombifyID), "area": reRoom.MatchString(item.KombifyID), "device": reDevice.MatchString(item.KombifyID)}[item.Kind]
		if !valid {
			return errors.New("restore: kombifyId is invalid")
		}
		if seen[item.key()] {
			return errors.New("restore: duplicate item")
		}
		seen[item.key()] = true
	}
	return nil
}

// SyncDrift is one reported difference.
type SyncDrift struct {
	Kind      string `json:"kind"`
	Field     string `json:"field"`
	KombifyID string `json:"kombifyId"`
	HAID      string `json:"haId"`
	Graph     string `json:"graph"`
	HA        string `json:"ha"`
	// Restorable reports that naming this field in restore writes the kombify
	// value while kombify leads.
	Restorable bool `json:"restorable"`
}

// SyncLinks maps kombify ids to Home Assistant ids.
type SyncLinks struct {
	Floors  map[string]string `json:"floors"`
	Areas   map[string]string `json:"areas"`
	Devices map[string]string `json:"devices"`
}

// InventoryFloor and InventoryArea are the bounded Home Assistant inventory.
type InventoryFloor struct {
	HAID  string `json:"haId"`
	Name  string `json:"name"`
	Level *int   `json:"level"`
}

// InventoryArea is one Home Assistant area.
type InventoryArea struct {
	HAID      string `json:"haId"`
	Name      string `json:"name"`
	FloorHAID string `json:"floorHaId,omitempty"`
}

// SyncInventory lists floors and areas; devices are only counted.
type SyncInventory struct {
	// Installation names the Home Assistant installation the inventory was read
	// from, as the kombify integration names it. Absent means the installation
	// is unproven, never that it is the one read before.
	Installation    string           `json:"installation,omitempty"`
	Floors          []InventoryFloor `json:"floors"`
	Areas           []InventoryArea  `json:"areas"`
	UnmappedDevices int              `json:"unmappedDevices"`
}

// SyncResult is the document the node returns.
type SyncResult struct {
	SchemaVersion string        `json:"schemaVersion"`
	Revision      int64         `json:"revision"`
	LeadingSystem string        `json:"leadingSystem"`
	Status        string        `json:"status"`
	Operations    int           `json:"operations"`
	Links         SyncLinks     `json:"links"`
	Drift         []SyncDrift   `json:"drift"`
	Inventory     SyncInventory `json:"inventory"`
	SyncedAt      string        `json:"syncedAt"`
	Graph         *Graph        `json:"graph"`
	UnusedAreas   []UnusedArea  `json:"unusedAreas,omitempty"`
	AreaRemoval   *AreaRemoval  `json:"areaRemoval,omitempty"`
}

// Sync runs one synchronization. Leading kombify: plan (with the restore
// items), apply and return the updated mapping. Leading Home Assistant:
// forward edits of unchanged HA fields, then mirror the registries. Only a
// kombify-led projection may remove explicitly requested unused areas.
// Check the installation at admission, around the writes and again at each
// removal. An error returns no inventory. Only PartialSyncError carries new
// links that can be kept for the next sync.
func Sync(ctx context.Context, reg Registry, req SyncRequest, mapping Mapping, now time.Time) (SyncResult, Mapping, error) {
	started := time.Now()
	currentTime := func() time.Time { return now.Add(time.Since(started)) }
	snap, err := reg.Snapshot(ctx)
	if err != nil {
		return SyncResult{}, mapping, err
	}
	if err := mapping.admitSync(req, snap); err != nil {
		return SyncResult{}, mapping, err
	}
	bound := mapping.forInstallation(snap.Installation, req.Graph.SpaceID)
	// Do not save an earlier offer with partial projection progress,
	// even if the command stops before reaching the removal phase.
	offers := bound.AreaOffers
	bound.AreaOffers = nil
	bound.MinRevision = req.Graph.Revision
	bound.PendingCommit = ""
	bound.PendingRemoved = nil
	bound.PendingImports = nil
	bound.LinkHeld, bound.VoiceHeld = mapping.exclusions(req, snap)
	if req.Installation == UnboundInstallation {
		req.Graph = withoutHAReferences(req.Graph)
	} else {
		bound.TargetRequired = true
		// The mirror must not promote a bare device reference to a confirmed
		// link during an ordinary sync. Only adoption can accept such a link.
		req.Graph = bound.deviceGraph(req, false)
	}
	result := SyncResult{SchemaVersion: SyncResultSchema, Revision: req.Graph.Revision, LeadingSystem: req.Graph.LeadingSystem, Status: StatusObserved, Drift: []SyncDrift{}}
	next := bound
	if req.Graph.LeadingSystem == LeadingKombify {
		plan := PlanProjectionRestore(req.Graph, snap, bound, req.Restore)
		var before HASnapshot
		if !plan.Empty() || len(req.RemoveAreaRefs) > 0 {
			before, err = prepareSyncWrites(ctx, reg, snap, &plan)
			if err != nil {
				return SyncResult{}, mapping, err
			}
		}
		next = plan.Mapping
		var skipped []Drift
		if !plan.Empty() {
			if next, skipped, err = ApplyPlan(ctx, reg, before, plan); err != nil {
				return stoppedSync(ctx, reg, snap.Installation, mapping, next, err)
			}
		}
		removed, removeErr := removeUnusedAreas(ctx, reg, req.Graph, snap, &next, offers, req.RemoveAreaRefs, currentTime)
		if errors.Is(removeErr, ErrInstallationChanged) {
			return SyncResult{}, mapping, removeErr
		}
		if removeErr != nil {
			return stoppedSync(ctx, reg, snap.Installation, mapping, next, removeErr)
		}
		result.Operations = len(plan.Ops) + removed
		if len(req.RemoveAreaRefs) > 0 {
			result.AreaRemoval = &AreaRemoval{Removed: removed, Unconfirmed: len(req.RemoveAreaRefs) - removed}
		}
		if result.Operations > 0 || len(req.RemoveAreaRefs) > 0 {
			after, err := confirmInstallation(ctx, reg, snap.Installation)
			if err != nil {
				return unconfirmedSync(mapping, next, err)
			}
			snap = after
		}
		result.Status = StatusApplied
		result.addDrift(snap, plan.Drift, skipped)
	}
	if req.Graph.LeadingSystem == LeadingHomeAssistant {
		// First forward edits whose HA value is still the last mirrored value.
		// Concurrent HA edits become drift and are mirrored back below.
		projection := projectOnto(req.Graph, snap, bound, nil)
		next = projection.Mapping
		var skipped []Drift
		result.Operations = len(projection.Ops)
		if !projection.Empty() {
			result.Status = StatusApplied
			before, err := prepareSyncWrites(ctx, reg, snap, &projection)
			if err != nil {
				return SyncResult{}, mapping, err
			}
			if next, skipped, err = ApplyPlan(ctx, reg, before, projection); err != nil {
				return stoppedSync(ctx, reg, snap.Installation, mapping, next, err)
			}
			after, err := confirmInstallation(ctx, reg, snap.Installation)
			if err != nil {
				return unconfirmedSync(mapping, next, err)
			}
			snap = after
		}
		plan := planAdoption(req.Graph, snap, next, false, Mapping{})
		decisions := map[string]Decision{}
		for _, c := range plan.Conflicts {
			// Without a named counterpart an ambiguous object stays
			// unlinked: a sync never chooses for the person.
			decisions[c.ID] = Decision{Side: SideHA}
		}
		merged, resolved, resolveErr := Resolve(plan, decisions)
		if resolveErr != nil {
			// Home Assistant proved the installation after the last write.
			return SyncResult{}, next, &PartialSyncError{Confirmed: true, Err: resolveErr}
		}
		next = resolved.Mapping
		// Mirroring settled every difference between linked objects. What
		// could not be written and still has no link stays a difference.
		result.addDrift(snap, unlinked(merged, next, projection.Drift), unlinked(merged, next, skipped))
		result.Graph = &merged
	}
	next.normalize()
	result.Links = SyncLinks{Floors: cloneMap(next.Floors), Areas: cloneMap(next.Areas), Devices: cloneMap(next.Devices)}
	result.Inventory = inventoryOf(snap, next)
	if req.ReportAreaRemovalRefs && req.Installation != UnboundInstallation && req.Graph.LeadingSystem == LeadingKombify {
		result.UnusedAreas = offerUnusedAreas(req.Graph, snap, &next, now)
	}
	result.SyncedAt = now.UTC().Format(time.RFC3339)
	return result, next, nil
}

// prepareSyncWrites also covers a new, empty installation and mappings
// written before the native backup requirement. No backup on a read, and
// no new archive on every subsequent drift check of the same installation.
func prepareSyncWrites(ctx context.Context, reg Registry, snap HASnapshot, plan *Plan) (HASnapshot, error) {
	first := plan.Mapping.NativeBackupID == ""
	if first {
		id, err := verifiedBackup(ctx, reg, snap.Installation)
		if err != nil {
			return HASnapshot{}, err
		}
		plan.Mapping.NativeBackupID = id
	}
	before, err := confirmInstallation(ctx, reg, snap.Installation)
	if err != nil {
		return HASnapshot{}, err
	}
	// A backup can outlast an ordinary sync. In particular a home first
	// seen empty may now contain the owner's rooms. Re-plan on a new run.
	if first && (AdoptionPlan{Snapshot: snap}).Digest() != (AdoptionPlan{Snapshot: before}).Digest() {
		return HASnapshot{}, ErrInstallationChanged
	}
	return before, nil
}

// stoppedSync ends a run whose writes failed part-way. A refused write leaves
// the connection usable, so Home Assistant is asked once more which
// installation took the writes made before it.
func stoppedSync(ctx context.Context, reg Registry, installation string, stored, progress Mapping, cause error) (SyncResult, Mapping, error) {
	_, err := confirmInstallation(ctx, reg, installation)
	if errors.Is(err, ErrInstallationChanged) {
		return SyncResult{}, stored, errors.Join(err, cause)
	}
	return SyncResult{}, progress, &PartialSyncError{Confirmed: err == nil, Err: cause}
}

// unconfirmedSync ends a run whose writes succeeded but whose last installation
// check did not. Links that may belong to another installation are dropped. When
// Home Assistant could not be asked, the check before the writes still holds
// for the links, and the next run confirms them.
func unconfirmedSync(stored, progress Mapping, err error) (SyncResult, Mapping, error) {
	if errors.Is(err, ErrInstallationChanged) {
		return SyncResult{}, stored, err
	}
	return SyncResult{}, progress, &PartialSyncError{Err: err}
}

// unlinked keeps the drift of floors and rooms the merged graph still holds and
// Home Assistant still lacks.
func unlinked(merged Graph, m Mapping, drift []Drift) []Drift {
	missing := map[string]bool{}
	for _, f := range merged.Floors {
		missing["floor:"+f.ID] = m.Floors[f.ID] == ""
	}
	for _, r := range merged.Rooms {
		missing["area:"+r.ID] = m.Areas[r.ID] == ""
	}
	var open []Drift
	for _, d := range drift {
		if missing[d.Kind+":"+d.KombifyID] {
			open = append(open, d)
		}
	}
	return open
}

// addDrift reports differences up to the bound of the result document.
func (r *SyncResult) addDrift(snap HASnapshot, lists ...[]Drift) {
	for _, list := range lists {
		for _, d := range list {
			if len(r.Drift) == maxDrift {
				return
			}
			r.Drift = append(r.Drift, syncDrift(snap, d))
		}
	}
}

func syncDrift(snap HASnapshot, d Drift) SyncDrift {
	d = reportedDrift(snap, d)
	return SyncDrift{Kind: d.Kind, Field: d.Field, KombifyID: d.KombifyID, HAID: clip(d.HAID), Graph: clip(d.Graph), HA: clip(d.HA), Restorable: d.Restorable}
}

// reportedDrift turns "parent_skipped", which only the planner knows, into the
// placement that was not written: the floor of a room or the room of a device.
// Homelab and Cloud refuse a whole result that names any other field.
func reportedDrift(snap HASnapshot, d Drift) Drift {
	if d.Field != "parent_skipped" {
		return d
	}
	parent := d.HA
	d.HA = ""
	if d.Kind == "device" {
		if parent == "" { // the planner names the room on the graph side
			parent = d.Graph
		}
		d.Field = "area"
		for _, h := range snap.Devices {
			if h.ID == d.HAID {
				d.HA = deref(h.AreaID)
			}
		}
	} else {
		d.Field = "floor"
		for _, a := range snap.Areas {
			if a.AreaID == d.HAID {
				d.HA = deref(a.FloorID)
			}
		}
	}
	d.Graph = "kombify:" + parent
	return d
}

func inventoryOf(snap HASnapshot, m Mapping) SyncInventory {
	inv := SyncInventory{Installation: snap.Installation, Floors: []InventoryFloor{}, Areas: []InventoryArea{}}
	floors := append([]HAFloor{}, snap.Floors...)
	sort.Slice(floors, func(i, j int) bool { return floors[i].FloorID < floors[j].FloorID })
	for i, f := range floors {
		if i == maxInventoryFloors {
			break
		}
		inv.Floors = append(inv.Floors, InventoryFloor{HAID: clip(f.FloorID), Name: clip(f.Name), Level: f.Level})
	}
	areas := append([]HAArea{}, snap.Areas...)
	sort.Slice(areas, func(i, j int) bool { return areas[i].AreaID < areas[j].AreaID })
	for i, a := range areas {
		if i == maxInventoryAreas {
			break
		}
		area := InventoryArea{HAID: clip(a.AreaID), Name: clip(a.Name)}
		if a.FloorID != nil {
			area.FloorHAID = clip(*a.FloorID)
		}
		inv.Areas = append(inv.Areas, area)
	}
	mapped := map[string]bool{}
	for _, id := range m.Devices {
		mapped[id] = true
	}
	for _, d := range snap.Devices {
		if !mapped[d.ID] {
			inv.UnmappedDevices++
		}
	}
	return inv
}
