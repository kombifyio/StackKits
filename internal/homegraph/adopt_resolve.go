package homegraph

import (
	"fmt"
	"maps"
	"slices"
	"strconv"
)

// Resolve applies the person's decisions (by conflict id) and returns the
// merged graph together with the projection that writes the result to Home
// Assistant. A conflict without a decision follows plan.Leading.
//
// Semantics: matched objects are linked in the mapping and get a Home
// Assistant external_ref; objects only in Home Assistant are imported into the
// graph (devices as external, classified from their Home Assistant entity
// domains with camera, lock and alarm gated on mirror_classes, role control);
// objects only in kombify are projected. For a differing name, level or
// placement the chosen side's value wins in that field alone. A name_collision
// resolved for Home Assistant links the kombify object to the candidate the
// decision names and to nothing without one: the fields that differ on the
// linked pair stay as they are on both sides and are reported as drift, because
// the person has not seen them yet. Resolved for kombify it leaves both
// unlinked and the projection reports the collision as drift. A deletion in
// Home Assistant resolved for Home Assistant removes the kombify object,
// resolved for kombify it is recreated; a deletion in kombify resolved for Home
// Assistant re-imports the object, resolved for kombify leaves the Home
// Assistant object alone (the plan never deletes there). A matched device takes
// its Home Assistant name when Home Assistant leads.
//
// The merged graph is validated; a validation error is returned together with
// the graph and an empty plan, and nothing should be written.
func Resolve(plan AdoptionPlan, decisions map[string]Decision) (Graph, Plan, error) {
	r := &resolver{ap: plan, m: plan.Mapping.Clone(), g: copyGraph(plan.Graph)}
	r.dec = func(id string) Decision {
		if d, ok := decisions[id]; ok && (d.Side == SideKombify || d.Side == SideHA) {
			return d
		}
		if plan.Leading == LeadingHomeAssistant {
			return Decision{Side: SideHA}
		}
		return Decision{Side: SideKombify}
	}
	r.run()
	r.g.LeadingSystem = plan.Leading
	if r.g.LeadingSystem != LeadingKombify && r.g.LeadingSystem != LeadingHomeAssistant {
		r.g.LeadingSystem = LeadingKombify
	}
	if err := r.g.Validate(); err != nil {
		return r.g, Plan{Mapping: r.m}, fmt.Errorf("homegraph: merged graph is invalid: %w", err)
	}
	// Confirmation authorizes the resolved values even when HA changed them
	// since the previous sync. Ordinary drift protection must not override it.
	// The held fields are the exception: nobody chose to change them.
	r.m.Synced = r.heldValues()
	return r.g, projectOnto(r.g, plan.Snapshot, r.m, nil), nil
}

type resolver struct {
	ap  AdoptionPlan
	m   Mapping
	g   Graph
	dec func(string) Decision
	// held names the fields ("area:<id>:floor") that differ and that the
	// projection must not write.
	held map[string]bool
	// overruled holds the Home Assistant value of each name, level and floor
	// the person decided against. Only that admits a shortened name, a level
	// that stands in for none or no floor.
	overruled map[string]string

	haFloor    map[string]HAFloor
	haArea     map[string]HAArea
	haDev      map[string]HADevice
	devClasses map[string]deviceClasses
}

func copyGraph(g Graph) Graph {
	c := g
	c.MirrorClasses = append([]string{}, g.MirrorClasses...)
	c.Floors = append([]Floor{}, g.Floors...)
	c.Rooms = append([]Room{}, g.Rooms...)
	c.Devices = append([]Device{}, g.Devices...)
	c.Assignments = append([]Assignment{}, g.Assignments...)
	return c
}

func (r *resolver) link(kind, kid, hid string) {
	switch kind {
	case "floor":
		r.m.Floors[kid] = hid
		for i := range r.g.Floors {
			if r.g.Floors[i].ID == kid {
				r.g.Floors[i].ExternalRefs = withRef(r.g.Floors[i].ExternalRefs, SystemHomeAssistant, hid)
			}
		}
	case "room":
		r.m.Areas[kid] = hid
		for i := range r.g.Rooms {
			if r.g.Rooms[i].ID == kid {
				r.g.Rooms[i].ExternalRefs = withRef(r.g.Rooms[i].ExternalRefs, SystemHomeAssistant, hid)
			}
		}
	case "device":
		r.m.Devices[kid] = hid
		for i := range r.g.Devices {
			if r.g.Devices[i].ID == kid {
				r.g.Devices[i].ExternalRefs = withRef(r.g.Devices[i].ExternalRefs, SystemHomeAssistant, hid)
				if r.leadHA() {
					if d, ok := r.haDev[hid]; ok {
						r.g.Devices[i].Name = clipName(d.DisplayName())
					}
				}
			}
		}
	}
}

func (r *resolver) leadHA() bool { return r.ap.Leading == LeadingHomeAssistant }

// linkCandidate links an ambiguous object to the counterpart the person named.
// It never picks one: a candidate that is not offered or already linked links
// nothing.
func (r *resolver) linkCandidate(c Conflict, hid string) {
	mapped := map[string]map[string]string{"floor": r.m.Floors, "room": r.m.Areas, "device": r.m.Devices}[c.Subject]
	if hid == "" || !slices.Contains(c.Candidates, hid) || reverse(mapped, hid) != "" {
		return
	}
	r.link(c.Subject, c.KombifyID, hid)
	for _, field := range []string{":name", ":level", ":floor", ":area"} {
		r.held[c.Subject2()+c.KombifyID+field] = true
	}
}

// heldValues is the sync state that makes the projection report the held fields
// as drift instead of writing them and lets it overwrite what the person
// decided against.
func (r *resolver) heldValues() map[string]string {
	synced := maps.Clone(r.overruled)
	hold := func(key, value string) {
		if r.held[key] {
			synced[key] = value
		}
	}
	target := func(links map[string]string, id *string) string {
		if id == nil {
			return ""
		}
		if native := links[*id]; native != "" {
			return native
		}
		return "kombify:" + *id
	}
	for _, f := range r.g.Floors {
		hold("floor:"+f.ID+":name", f.Name)
		hold("floor:"+f.ID+":level", strconv.Itoa(f.Level))
	}
	for _, x := range r.g.Rooms {
		hold("area:"+x.ID+":name", x.Name)
		hold("area:"+x.ID+":floor", target(r.m.Floors, x.FloorID))
	}
	for _, d := range r.g.Devices {
		hold("device:"+d.ID+":area", target(r.m.Areas, d.RoomID))
	}
	return synced
}

// takeName gives the kombify floor or room its Home Assistant name.
func (r *resolver) takeName(c Conflict) {
	name := clipName(c.HA)
	if name == "" {
		r.held[c.Subject2()+c.KombifyID+":name"] = true
		return
	}
	for i := range r.g.Floors {
		if c.Subject == "floor" && r.g.Floors[i].ID == c.KombifyID {
			r.g.Floors[i].Name = name
		}
	}
	for i := range r.g.Rooms {
		if c.Subject == "room" && r.g.Rooms[i].ID == c.KombifyID {
			r.g.Rooms[i].Name = name
		}
	}
}

// takeLevel gives the kombify floor its Home Assistant level. kombify cannot
// store a missing or out-of-range level, so both sides keep what they have.
func (r *resolver) takeLevel(c Conflict) {
	level := r.haFloor[c.HAID].Level
	if !storableLevel(level) {
		// The projection takes the level an import would give for a stand-in.
		if c.Kombify != shownLevel(c.HA) {
			r.held["floor:"+c.KombifyID+":level"] = true
		}
		return
	}
	for i := range r.g.Floors {
		if r.g.Floors[i].ID == c.KombifyID {
			r.g.Floors[i].Level = *level
		}
	}
}

func (r *resolver) run() {
	r.held, r.overruled = map[string]bool{}, map[string]string{}
	r.haFloor, r.haArea, r.haDev = map[string]HAFloor{}, map[string]HAArea{}, map[string]HADevice{}
	r.devClasses = indexDeviceClasses(r.ap.Snapshot.Entities)
	for _, f := range r.ap.Snapshot.Floors {
		r.haFloor[f.FloorID] = f
	}
	for _, a := range r.ap.Snapshot.Areas {
		r.haArea[a.AreaID] = a
	}
	for _, d := range r.ap.Snapshot.Devices {
		r.haDev[d.ID] = d
	}

	// 1. Links of matched objects.
	for _, mt := range r.ap.Matched {
		r.link(mt.Kind, mt.KombifyID, mt.HAID)
	}

	reimport := map[string]bool{} // HA ids to import again (deleted in kombify, decided for HA)
	for _, c := range r.ap.Conflicts {
		d := r.dec(c.ID)
		switch c.Kind {
		case ConflictNameCollision:
			if d.Side == SideHA {
				r.linkCandidate(c, d.HAID)
			}
		case ConflictNameMismatch:
			if d.Side == SideHA {
				r.takeName(c)
			} else {
				r.overruled[c.Subject2()+c.KombifyID+":name"] = c.HA
			}
		case ConflictLevelMismatch:
			if d.Side == SideHA {
				r.takeLevel(c)
			} else {
				r.overruled["floor:"+c.KombifyID+":level"] = c.HA
			}
		case ConflictDeletedOnOneSide:
			r.deleted(c, d.Side, reimport)
		}
	}

	// 2. Imports of Home Assistant objects kombify does not know.
	r.m.dropSupersededLinks(r.g)
	r.importHA(reimport)

	// 3. Placement conflicts.
	for _, c := range r.ap.Conflicts {
		side := r.dec(c.ID).Side
		switch c.Kind {
		case ConflictRoomFloorMismatch:
			if side == SideKombify {
				for _, room := range r.ap.Graph.Rooms {
					if room.ID == c.KombifyID && room.FloorID == nil {
						r.overruled["area:"+c.KombifyID+":floor"] = deref(r.haArea[c.HAID].FloorID)
					}
				}
				continue
			}
			// A floor kombify is not linked to leaves the room without one
			// here; the projection keeps it in Home Assistant.
			var fid *string
			if a := r.haArea[c.HAID]; a.FloorID != nil {
				if k := reverse(r.m.Floors, *a.FloorID); k != "" {
					fid = &k
				}
			}
			for i := range r.g.Rooms {
				if r.g.Rooms[i].ID == c.KombifyID {
					r.g.Rooms[i].FloorID = fid
				}
			}
		case ConflictDeviceRoomMismatch:
			if side == SideKombify {
				continue
			}
			var rid *string
			if d := r.haDev[c.HAID]; d.AreaID != nil {
				if k := reverse(r.m.Areas, *d.AreaID); k != "" {
					rid = &k
				}
			}
			for i := range r.g.Devices {
				if r.g.Devices[i].ID == c.KombifyID {
					r.g.Devices[i].RoomID = rid
				}
			}
		}
	}
}

func deref(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}

func reverse(m map[string]string, hid string) string {
	var selected string
	for k, v := range m {
		if v == hid && (selected == "" || k < selected) {
			selected = k
		}
	}
	return selected
}
