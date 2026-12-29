package homegraph

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"maps"
	"slices"
	"strings"
)

// A mapping counts only for the Home Assistant installation it is bound to.
// Area and floor ids are slugs of a name ("kitchen"), so the ids of one
// installation exist in another one and mean another room there. A run
// therefore uses the stored links only when Home Assistant proves the
// installation they were made in, and binds new ones only when it writes.

// ErrInstallationUnproven means Home Assistant did not name its installation
// (the StackKits integration in it is missing or older). It stays readable;
// nothing is written and no link is made or bound.
var ErrInstallationUnproven = errors.New("homegraph: Home Assistant does not prove which installation it is")

// ErrInstallationChanged means a read around the writes of a run answered for
// another installation than the one the run was planned for.
var ErrInstallationChanged = errors.New("homegraph: Home Assistant answered as another installation during the run")

// empty reports whether the mapping knows no Home Assistant object.
func (m Mapping) empty() bool {
	return m.LabelID == "" && len(m.Floors) == 0 && len(m.Areas) == 0 && len(m.Devices) == 0 && len(m.Created) == 0
}

// Replaces reports whether adopting installation takes the place of links or
// of a confirmed adoption that this mapping holds for another installation, or
// for one it never recorded. Only a completed adoption may do that; the caller
// keeps a copy first.
func (m Mapping) Replaces(installation, space string) bool {
	if installation != "" && m.Installation == installation && m.SpaceID == space {
		return false
	}
	return !m.empty() || (m.Adoption != nil && m.Adoption.State == AdoptionConfirmed)
}

// A caller must explicitly say when the graph has no proven installation.
// Old queued documents lack this field and cannot become bootstrap requests.
const UnboundInstallation InstallationRef = "unbound"

type InstallationRef string

func (id InstallationRef) valid() bool {
	return id == UnboundInstallation || installationID.MatchString(string(id))
}

func (id InstallationRef) admitsReceipt(digest string) bool {
	return id.valid() && (digest == "" || (id != UnboundInstallation && rePlanDigest.MatchString(digest)))
}

func (m Mapping) confirmedDigest() string {
	if m.PendingCommit != "" {
		return m.PendingCommit
	}
	if m.Adoption != nil && m.Adoption.State == AdoptionConfirmed {
		return m.Adoption.PlanDigest
	}
	return ""
}

func (id *InstallationRef) UnmarshalJSON(b []byte) error {
	var text string
	if err := json.Unmarshal(b, &text); err != nil || !InstallationRef(text).valid() {
		return ErrInstallationUnproven
	}
	*id = InstallationRef(text)
	return nil
}

func (m Mapping) hasScope() bool {
	return installationID.MatchString(m.Installation) && reSpace.MatchString(m.SpaceID) && m.MinRevision >= 0 &&
		(m.NativeBackupID == "" || nativeBackupID.MatchString(m.NativeBackupID)) &&
		(m.PendingCommit == "" || (m.TargetRequired && m.MinRevision > 0 && rePlanDigest.MatchString(m.PendingCommit)))
}

func (m Mapping) forInstallation(installation, space string) Mapping {
	if installation != "" && m.Installation == installation && m.SpaceID == space {
		return m.Clone()
	}
	return (Mapping{Installation: installation, SpaceID: space}).Clone()
}

// Track only ids introduced by this attempt, never every link absent
// from a future graph. That graph can include unrelated owner deletions.
func graphIDs(g Graph) map[string]bool {
	ids := make(map[string]bool, len(g.Floors)+len(g.Rooms)+len(g.Devices))
	for _, f := range g.Floors {
		ids[f.ID] = true
	}
	for _, r := range g.Rooms {
		ids[r.ID] = true
	}
	for _, d := range g.Devices {
		ids[d.ID] = true
	}
	return ids
}

func (m *Mapping) rememberImports(before, merged Graph) {
	m.PendingImports = nil
	old := graphIDs(before)
	for id := range graphIDs(merged) {
		if old[id] {
			continue
		}
		for _, links := range []map[string]string{m.Floors, m.Areas, m.Devices} {
			if native := links[id]; native != "" {
				if m.PendingImports == nil {
					m.PendingImports = make(map[string]string)
				}
				m.PendingImports[id] = native
			}
		}
	}
}

func (m Mapping) retryImports(g Graph) {
	current := graphIDs(g)
	for id, native := range m.PendingImports {
		if current[id] {
			continue
		}
		for _, links := range []map[string]string{m.Floors, m.Areas, m.Devices} {
			if links[id] == native {
				delete(links, id)
			}
		}
	}
}

// A lost response must not turn a deletion into an ordinary one-sided
// import on the next confirmation. Remember the previous pair separately
// from live links. Only a fresh preview without a matching Cloud receipt
// may use it, and the person must decide the conflict again.
type pendingRemoval struct {
	Native    string `json:"native"`
	DeletedOn Side   `json:"deleted_on"`
}

// Both choices matter. Keeping a room can still leave it without a link
// if recreation collided with another name or an earlier write failed.
func (m *Mapping) rememberRemovals(ap AdoptionPlan) {
	m.PendingRemoved = nil
	for _, conflict := range ap.Conflicts {
		if conflict.Kind != ConflictDeletedOnOneSide {
			continue
		}
		var before map[string]string
		switch conflict.Subject {
		case "floor":
			before = ap.Mapping.Floors
		case "room":
			before = ap.Mapping.Areas
		case "device":
			before = ap.Mapping.Devices
		}
		id := conflict.KombifyID
		if id == "" {
			id = reverse(before, conflict.HAID)
		}
		native := before[id]
		if native == "" && conflict.DeletedOn == SideHA {
			// A reused native id stays reserved for its new holder.
			native = ap.Mapping.PendingRemoved[id].Native
		}
		if id != "" && (native != "" || conflict.DeletedOn == SideHA) {
			if m.PendingRemoved == nil {
				m.PendingRemoved = make(map[string]pendingRemoval)
			}
			m.PendingRemoved[id] = pendingRemoval{Native: native, DeletedOn: conflict.DeletedOn}
		}
	}
}

// A replacement may take the same native object as a deleted kombify
// object. Keep the deletion evidence for every other object, but never let
// an obsolete id compete with a current one in a reverse lookup.
func (m Mapping) dropSupersededLinks(g Graph) {
	current := graphIDs(g)
	for _, links := range []map[string]string{m.Floors, m.Areas, m.Devices} {
		claimed := make(map[string]bool)
		for id, native := range links {
			if current[id] {
				claimed[native] = true
			}
		}
		for id, native := range links {
			if !current[id] && claimed[native] {
				delete(links, id)
			}
		}
	}
}

func (m Mapping) recallRemovals() {
	for _, id := range slices.Sorted(maps.Keys(m.PendingRemoved)) {
		prior := m.PendingRemoved[id]
		// Only a deletion in kombify leaves a known HA object. A local
		// removal is evidence of absence, never a link, even when a
		// second lost reply also removed its replacement's link.
		if prior.DeletedOn != SideKombify {
			continue
		}
		native := prior.Native
		var links map[string]string
		switch {
		case strings.HasPrefix(id, "flr_"):
			links = m.Floors
		case strings.HasPrefix(id, "rom_"):
			links = m.Areas
		case strings.HasPrefix(id, "hdv_"):
			links = m.Devices
		default:
			continue
		}
		// Keep any replacement on its own link, even when it too has
		// since been deleted in Cloud. In that case the preview shows
		// both decisions and neither object can take the other's link.
		if links[id] == "" && reverse(links, native) == "" {
			links[id] = native
		}
	}
}

// Until a successful recreation provides a new link, the original
// Cloud object's old reference and name cannot claim a reused slug.
func (m Mapping) replacedDuringAdoption(links map[string]string, id string) bool {
	return m.PendingRemoved[id].DeletedOn == SideHA && links[id] == ""
}

// Without proof these references are only local names in some other registry.
// A legacy mapping is used solely to suggest matches during guided adoption.
func withoutHAReferences(g Graph) Graph {
	out := copyGraph(g)
	for i, f := range out.Floors {
		out.Floors[i].ExternalRefs = withoutRef(f.ExternalRefs, SystemHomeAssistant)
	}
	for i, r := range out.Rooms {
		out.Rooms[i].ExternalRefs = withoutRef(r.ExternalRefs, SystemHomeAssistant)
	}
	for i, d := range out.Devices {
		out.Devices[i].ExternalRefs = withoutRef(d.ExternalRefs, SystemHomeAssistant)
	}
	return out
}

// A projection may use a device already linked on this node or a Cloud
// import with an identity that names the same installation and registry id.
func (m Mapping) linkedDevice(d Device, ref string) bool {
	if m.Installation == "" || ref == "" {
		return false
	}
	if mapped := m.Devices[d.ID]; mapped != "" {
		return mapped == ref
	}
	return d.Identity.Kind == IdentityExt && d.Identity.Ref == scopedHADevice(m.Installation, ref) &&
		d.ID == importedHAID("hdv_", m.SpaceID, m.Installation, ref)
}

func (m Mapping) holdLink(req SyncRequest, d Device, ref string) bool {
	return req.Installation == UnboundInstallation || string(req.Installation) != m.Installation ||
		m.SpaceID != req.Graph.SpaceID || (m.MinRevision == req.Graph.Revision && m.LinkHeld[d.ID]) ||
		!m.linkedDevice(d, ref)
}

// VoiceGraph retains only confirmed HA outputs. Both rollback admission
// and publication use the same bytes, including on a replay.
func (m Mapping) VoiceGraph(req SyncRequest) Graph {
	return m.deviceGraph(req, true)
}

func (m Mapping) deviceGraph(req SyncRequest, playback bool) Graph {
	out := copyGraph(req.Graph)
	for i, d := range out.Devices {
		ref := haRef(d.ExternalRefs)
		inactive := playback && m.MinRevision == req.Graph.Revision && m.VoiceHeld[d.ID]
		if ref != "" && (inactive || m.holdLink(req, d, ref)) {
			out.Devices[i].ExternalRefs = withoutRef(d.ExternalRefs, SystemHomeAssistant)
		}
	}
	return out
}

// PlaybackGraph is the local SpeechKit projection only. A native id alone
// cannot select the speaker after the configured HA host changes.
func (m Mapping) PlaybackGraph(req SyncRequest) Graph {
	out := m.VoiceGraph(req)
	for i, d := range out.Devices {
		ref := haRef(d.ExternalRefs)
		if ref == "" {
			continue
		}
		others := withoutRef(d.ExternalRefs, SystemHomeAssistant)
		if !registryID.MatchString(ref) || !installationID.MatchString(m.Installation) || len(d.ExternalRefs) != len(others)+1 {
			out.Devices[i].ExternalRefs = others
			continue
		}
		out.Devices[i].ExternalRefs = withRef(d.ExternalRefs, SystemHomeAssistant, scopedHADevice(m.Installation, ref))
	}
	return out
}

// DropsOnlyVoiceLinks permits the removal of entire HA device links at the
// same revision. Never add, replace or resolve an ambiguous output this way.
// Compare the entire normalized document, including roles and assignments.
func (prior Graph) DropsOnlyVoiceLinks(next Graph, data []byte) bool {
	if prior.SpaceID != next.SpaceID || prior.Revision != next.Revision || len(prior.Devices) != len(next.Devices) {
		return false
	}
	prior.Devices = append([]Device(nil), prior.Devices...)
	removed := false
	for i, d := range prior.Devices {
		if haRef(d.ExternalRefs) != "" && haRef(next.Devices[i].ExternalRefs) == "" {
			prior.Devices[i].ExternalRefs = withoutRef(d.ExternalRefs, SystemHomeAssistant)
			removed = true
		}
	}
	allowed, err := json.Marshal(prior)
	return removed && err == nil && bytes.Equal(allowed, data)
}

// Keep the initial exclusions even when the mirror subsequently discovers
// a device by its independent hardware identity at the same revision.
func (m Mapping) exclusions(req SyncRequest, snap HASnapshot) (links, voice map[string]bool) {
	active := make(map[string]bool, len(snap.Devices))
	for _, d := range snap.Devices {
		active[d.ID] = d.DisabledBy == nil
	}
	for _, d := range req.Graph.Devices {
		ref := haRef(d.ExternalRefs)
		if ref == "" {
			continue
		}
		if m.holdLink(req, d, ref) {
			if links == nil {
				links = make(map[string]bool)
			}
			links[d.ID] = true
		}
		if !active[ref] || (m.MinRevision == req.Graph.Revision && m.VoiceHeld[d.ID]) {
			if voice == nil {
				voice = make(map[string]bool)
			}
			voice[d.ID] = true
		}
	}
	return links, voice
}

// A graph with earlier HA links may have come from a different installation
// even on a freshly installed node with completely empty local registries.
func (g Graph) hasHAReferences() bool {
	for _, floor := range g.Floors {
		if haRef(floor.ExternalRefs) != "" {
			return true
		}
	}
	for _, room := range g.Rooms {
		if haRef(room.ExternalRefs) != "" {
			return true
		}
	}
	for _, device := range g.Devices {
		if haRef(device.ExternalRefs) != "" {
			return true
		}
	}
	return false
}

// A stale reference must not let two current graph objects write to the
// same HA object. A guided adoption is the only way to decide the conflict.
func (m Mapping) ambiguousLinks(g Graph) bool {
	occupied := map[string]bool{}
	duplicate := func(id string, refs []ExternalRef, links map[string]string) bool {
		native := links[id]
		if native == "" {
			native = haRef(refs)
		}
		if native == "" {
			return false
		}
		if occupied[native] {
			return true
		}
		occupied[native] = true
		return false
	}
	for _, f := range g.Floors {
		if duplicate(f.ID, f.ExternalRefs, m.Floors) {
			return true
		}
	}
	clear(occupied)
	for _, r := range g.Rooms {
		if duplicate(r.ID, r.ExternalRefs, m.Areas) {
			return true
		}
	}
	clear(occupied)
	for _, d := range g.Devices {
		if duplicate(d.ID, d.ExternalRefs, m.Devices) {
			return true
		}
	}
	return false
}

// admitSync verifies the intended target before reading any reference. An
// unbound command may only project plain rooms to a fresh HA. No old command
// can restore or delete, even on a freshly adopted node with the same slugs.
func (m Mapping) admitSync(req SyncRequest, snap HASnapshot) error {
	g := req.Graph
	switch {
	case !req.Installation.admitsReceipt(req.AdoptionDigest) || !installationID.MatchString(snap.Installation):
		return ErrInstallationUnproven
	case req.AdoptionDigest != m.confirmedDigest():
		// A later revision can be an unrelated Cloud edit. Only the exact
		// confirmed plan establishes that Cloud accepted this mapping.
		return ErrAdoptionRequired
	case req.Installation != UnboundInstallation && string(req.Installation) != snap.Installation:
		return ErrInstallationChanged
	case req.Installation == UnboundInstallation && (len(req.Restore) != 0 || len(req.RemoveAreaRefs) != 0):
		return ErrInstallationChanged
	case req.Installation == UnboundInstallation && g.hasHAReferences():
		return ErrAdoptionRequired
	case m.SyncBlocked(g.LeadingSystem) || (req.Installation == UnboundInstallation && (m.TargetRequired || m.Adoption != nil || g.LeadingSystem != LeadingKombify)):
		return ErrAdoptionRequired
	case g.LeadingSystem == LeadingHomeAssistant && m.Adoption == nil:
		return ErrAdoptionRequired
	case m.Installation != "" && (m.Installation != snap.Installation || m.SpaceID != g.SpaceID):
		return ErrAdoptionRequired
	case m.Installation == "" && (!m.empty() || m.Adoption != nil):
		return ErrAdoptionRequired
	case m.IsFirstAdoption() && len(snap.Floors)+len(snap.Areas)+len(snap.Devices) > 0:
		return ErrAdoptionRequired
	case g.Revision < m.MinRevision:
		return ErrInstallationChanged
	case m.ambiguousLinks(g):
		return ErrAdoptionRequired
	}
	return nil
}

// confirmInstallation reads Home Assistant again next to the writes of a run
// and refuses unless it still proves the installation the run was planned for.
func confirmInstallation(ctx context.Context, reg Registry, installation string) (HASnapshot, error) {
	snap, err := reg.Snapshot(ctx)
	if err != nil {
		return HASnapshot{}, err
	}
	if !installationID.MatchString(installation) || snap.Installation != installation {
		return HASnapshot{}, ErrInstallationChanged
	}
	return snap, nil
}
