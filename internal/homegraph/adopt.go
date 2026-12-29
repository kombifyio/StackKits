package homegraph

import (
	"strconv"
	"strings"
)

// Side names the system whose value a decision keeps.
type Side string

// Sides.
const (
	SideKombify Side = "kombify"
	SideHA      Side = "home_assistant"
)

// ConflictKind names a contradiction between kombify and Home Assistant.
type ConflictKind string

// Conflict kinds (HOME-GRAPH-TARGET.md section 8).
const (
	ConflictRoomFloorMismatch  ConflictKind = "room_floor_mismatch"
	ConflictDeviceRoomMismatch ConflictKind = "device_room_mismatch"
	ConflictNameCollision      ConflictKind = "name_collision"
	ConflictNameMismatch       ConflictKind = "name_mismatch"
	ConflictLevelMismatch      ConflictKind = "level_mismatch"
	ConflictDeletedOnOneSide   ConflictKind = "deleted_on_one_side"
)

// Decision is the person's answer to one conflict. A name_collision kept from
// Home Assistant names the exact counterpart in HAID; no other conflict has one.
type Decision struct {
	Side Side
	HAID string
}

// Match pairs one kombify object with the Home Assistant object it equals.
type Match struct {
	Kind      string // floor, room, device
	KombifyID string
	HAID      string
	Name      string
}

// Only is an object that exists on one side only; ID is a kombify id for
// OnlyKombify and a Home Assistant id for OnlyHA.
type Only struct {
	Kind string
	ID   string
	Name string
}

// Conflict carries both sides' values so a UI can let the person choose.
type Conflict struct {
	ID        string
	Kind      ConflictKind
	Subject   string // floor, room, device
	KombifyID string
	HAID      string
	Name      string
	// Kombify and HA are the contradicting values as the person reads them
	// (floor name, room name, floor level, or the object's name for the other
	// kinds). An empty HA level means Home Assistant has none.
	Kombify string
	HA      string
	// Candidates are the Home Assistant ids a name_collision is ambiguous
	// between.
	Candidates []string
	// DeletedOn is the side that no longer has the object
	// (deleted_on_one_side only).
	DeletedOn Side
}

// Subject2 is the key prefix the planner uses for the subject's synced state.
func (c Conflict) Subject2() string {
	if c.Subject == "room" {
		return "area:"
	}
	return c.Subject + ":"
}

// AdoptionPlan is the inventory, match and conflict list of an adoption run.
// Nothing is written until the person confirms the plan and Resolve produces
// the projection.
type AdoptionPlan struct {
	Graph    Graph
	Snapshot HASnapshot
	Mapping  Mapping
	FirstRun bool
	// Leading is the leading system the person chose; it starts as the
	// graph's setting (kombify by default) and decides every conflict without
	// an explicit decision.
	Leading string

	Matched     []Match
	OnlyKombify []Only
	OnlyHA      []Only
	Conflicts   []Conflict
}

// deviceClassPriority resolves mixed-domain Home Assistant devices
// deterministically: private classes always win over non-private classes.
var deviceClassPriority = map[string]int{
	ClassCamera:   6,
	ClassLock:     5,
	ClassAlarm:    4,
	ClassSpeaker:  3,
	ClassActuator: 2,
	ClassSensor:   1,
	ClassOther:    0,
}

// planAdoption receives only references the caller has bound to the
// installation in snap. A legacy mapping can offer a floor or area match in
// a guided inventory, but is never authoritative for links or ownership.
func planAdoption(g Graph, snap HASnapshot, m Mapping, firstRun bool, proposals Mapping) AdoptionPlan {
	m = m.Clone()
	m.dropSupersededLinks(g)
	ap := AdoptionPlan{Graph: g, Snapshot: snap, Mapping: m, FirstRun: firstRun, Leading: g.LeadingSystem}
	devClasses := indexDeviceClasses(snap.Entities)

	// An imported place may have been deliberately unlinked and kept.
	// Its id alone must never reestablish a link, including after a lost
	// mapping or when a new room now holds the same native slug.
	refOf := func(refs []ExternalRef, proposed string) string {
		if ref := haRef(refs); ref != "" {
			return ref
		}
		return proposed
	}
	hfName := map[string]string{}
	var fh []objH
	for _, f := range snap.Floors {
		hfName[f.FloorID] = f.Name
		fh = append(fh, objH{id: f.FloorID, name: f.Name, aliases: f.Aliases})
	}
	fName := map[string]string{}
	var fk []objK
	for _, f := range g.Floors {
		fName[f.ID] = f.Name
		fk = append(fk, objK{id: f.ID, name: f.Name, ref: refOf(f.ExternalRefs, proposals.Floors[f.ID]),
			replaced: m.replacedDuringAdoption(m.Floors, f.ID)})
	}
	fr := matchObjects(fk, fh, m.Floors, firstRun, true)
	ap.collect("floor", fr, fName, hfName)
	floorPair := pairMap(fr.pairs)
	ap.floorFields(g.Floors, snap.Floors, floorPair)

	haArea := map[string]HAArea{}
	harName := map[string]string{}
	var rh []objH
	for _, a := range snap.Areas {
		haArea[a.AreaID] = a
		harName[a.AreaID] = a.Name
		rh = append(rh, objH{id: a.AreaID, name: a.Name, aliases: a.Aliases})
	}
	rName := map[string]string{}
	var rk []objK
	roomByID := map[string]Room{}
	for _, r := range g.Rooms {
		rName[r.ID] = r.Name
		roomByID[r.ID] = r
		rk = append(rk, objK{id: r.ID, name: r.Name, aliases: r.Aliases, ref: refOf(r.ExternalRefs, proposals.Areas[r.ID]),
			replaced: m.replacedDuringAdoption(m.Areas, r.ID)})
	}
	rr := matchObjects(rk, rh, m.Areas, firstRun, true)
	ap.collect("room", rr, rName, harName)
	roomPair := pairMap(rr.pairs)

	// Room to floor contradictions.
	for _, p := range rr.pairs {
		r, a := roomByID[p[0]], haArea[p[1]]
		ap.nameMismatch("room", p[0], p[1], r.Name, a.Name)
		kFloorHA, kFloorName := "", ""
		if r.FloorID != nil {
			kFloorHA, kFloorName = floorPair[*r.FloorID], fName[*r.FloorID]
		}
		haFloor, haFloorName := "", ""
		if a.FloorID != nil {
			haFloor, haFloorName = *a.FloorID, hfName[*a.FloorID]
		}
		if kFloorHA == haFloor && (r.FloorID == nil) == (a.FloorID == nil) {
			continue
		}
		ap.Conflicts = append(ap.Conflicts, Conflict{ID: conflictID(ConflictRoomFloorMismatch, p[0]), Kind: ConflictRoomFloorMismatch,
			Subject: "room", KombifyID: p[0], HAID: p[1], Name: r.Name, Kombify: kFloorName, HA: haFloorName})
	}

	devByID := map[string]Device{}
	dName := map[string]string{}
	for _, d := range g.Devices {
		devByID[d.ID] = d
		dName[d.ID] = d.Name
	}
	haDev := map[string]HADevice{}
	hdName := map[string]string{}
	for _, d := range snap.Devices {
		haDev[d.ID] = d
		hdName[d.ID] = d.DisplayName()
	}
	dr := matchDevices(g, snap, m, devClasses, firstRun)
	ap.collect("device", dr, dName, hdName)
	for _, p := range dr.pairs {
		d, hd := devByID[p[0]], haDev[p[1]]
		kRoomHA, kRoomName := "", ""
		if d.RoomID != nil {
			kRoomHA, kRoomName = roomPair[*d.RoomID], rName[*d.RoomID]
		}
		haRoom, haRoomName := "", ""
		if hd.AreaID != nil {
			haRoom, haRoomName = *hd.AreaID, harName[*hd.AreaID]
		}
		if kRoomHA == haRoom && (d.RoomID == nil) == (hd.AreaID == nil) {
			continue
		}
		ap.Conflicts = append(ap.Conflicts, Conflict{ID: conflictID(ConflictDeviceRoomMismatch, p[0]), Kind: ConflictDeviceRoomMismatch,
			Subject: "device", KombifyID: p[0], HAID: p[1], Name: d.Name, Kombify: kRoomName, HA: haRoomName})
	}
	return ap
}

// floorFields lists the differing fields of matched floors, each on its own.
func (ap *AdoptionPlan) floorFields(floors []Floor, native []HAFloor, pairs map[string]string) {
	byID := make(map[string]HAFloor, len(native))
	for _, h := range native {
		byID[h.FloorID] = h
	}
	for _, f := range floors {
		hid, ok := pairs[f.ID]
		if !ok {
			continue
		}
		h := byID[hid]
		ap.nameMismatch("floor", f.ID, hid, f.Name, h.Name)
		if ha := levelText(h.Level); ha != strconv.Itoa(f.Level) {
			ap.Conflicts = append(ap.Conflicts, Conflict{ID: conflictID(ConflictLevelMismatch, f.ID), Kind: ConflictLevelMismatch,
				Subject: "floor", KombifyID: f.ID, HAID: hid, Name: f.Name, Kombify: strconv.Itoa(f.Level), HA: ha})
		}
	}
}

// nameMismatch lists a matched floor or room both sides name differently.
// Device names are left out: kombify never writes them to Home Assistant.
func (ap *AdoptionPlan) nameMismatch(kind, kid, hid, name, native string) {
	if native == "" || native == name {
		return
	}
	ap.Conflicts = append(ap.Conflicts, Conflict{ID: conflictID(ConflictNameMismatch, kid), Kind: ConflictNameMismatch,
		Subject: kind, KombifyID: kid, HAID: hid, Name: name, Kombify: name, HA: native})
}

func levelText(level *int) string {
	if level == nil {
		return ""
	}
	return strconv.Itoa(*level)
}

func pairMap(pairs [][2]string) map[string]string {
	m := make(map[string]string, len(pairs))
	for _, p := range pairs {
		m[p[0]] = p[1]
	}
	return m
}

func conflictID(kind ConflictKind, id string) string { return string(kind) + ":" + id }

func (ap *AdoptionPlan) collect(kind string, r matchRes, kName, hName map[string]string) {
	for _, p := range r.pairs {
		ap.Matched = append(ap.Matched, Match{Kind: kind, KombifyID: p[0], HAID: p[1], Name: kName[p[0]]})
	}
	for _, id := range r.onlyK {
		ap.OnlyKombify = append(ap.OnlyKombify, Only{Kind: kind, ID: id, Name: kName[id]})
	}
	for _, id := range r.onlyH {
		ap.OnlyHA = append(ap.OnlyHA, Only{Kind: kind, ID: id, Name: hName[id]})
	}
	for _, kid := range r.collOrder {
		var names []string
		for _, h := range r.coll[kid] {
			names = append(names, hName[h])
		}
		ap.Conflicts = append(ap.Conflicts, Conflict{ID: conflictID(ConflictNameCollision, kid), Kind: ConflictNameCollision,
			Subject: kind, KombifyID: kid, Name: kName[kid], Kombify: kName[kid], HA: strings.Join(names, ", "), Candidates: r.coll[kid]})
	}
	if ap.FirstRun {
		return
	}
	for _, kid := range r.delHA {
		ap.Conflicts = append(ap.Conflicts, Conflict{ID: conflictID(ConflictDeletedOnOneSide, kind+":"+kid), Kind: ConflictDeletedOnOneSide,
			Subject: kind, KombifyID: kid, Name: kName[kid], Kombify: kName[kid], DeletedOn: SideHA})
	}
	for _, hid := range r.delK {
		ap.Conflicts = append(ap.Conflicts, Conflict{ID: conflictID(ConflictDeletedOnOneSide, kind+":"+hid), Kind: ConflictDeletedOnOneSide,
			Subject: kind, HAID: hid, Name: hName[hid], HA: hName[hid], DeletedOn: SideKombify})
	}
}
