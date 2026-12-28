package homegraph

import "fmt"

// Resolve applies the person's decisions (conflict id to side) and returns the
// merged graph together with the projection that writes the result to Home
// Assistant. A conflict without a decision follows plan.Leading.
//
// Semantics: matched objects are linked in the mapping and get a Home
// Assistant external_ref; objects only in Home Assistant are imported into the
// graph (devices as external, classified from their Home Assistant entity
// domains with camera, lock and alarm gated on mirror_classes, role control);
// objects only in kombify are projected. For room/device placement conflicts the
// chosen side's value wins. A name_collision resolved for Home Assistant links
// the kombify object to the first unused candidate; resolved for kombify it
// leaves both unlinked and the projection reports the collision as drift. A
// deletion in Home Assistant resolved for Home Assistant removes the kombify
// object, resolved for kombify it is recreated; a deletion in kombify resolved
// for Home Assistant re-imports the object, resolved for kombify leaves the
// Home Assistant object alone (the plan never deletes there). When Home
// Assistant leads, a matched object's name is taken from Home Assistant; when
// kombify leads, a differing Home Assistant name is renamed by the projection.
//
// The merged graph is validated; a validation error is returned together with
// the graph and an empty plan, and nothing should be written.
func Resolve(plan AdoptionPlan, decisions map[string]Side) (Graph, Plan, error) {
	r := &resolver{ap: plan, m: plan.Mapping.Clone(), g: copyGraph(plan.Graph)}
	r.dec = func(id string) Side {
		if s, ok := decisions[id]; ok && (s == SideKombify || s == SideHA) {
			return s
		}
		if plan.Leading == LeadingHomeAssistant {
			return SideHA
		}
		return SideKombify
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
	r.m.Synced = map[string]string{}
	return r.g, projectOnto(r.g, plan.Snapshot, r.m, nil), nil
}

type resolver struct {
	ap  AdoptionPlan
	m   Mapping
	g   Graph
	dec func(string) Side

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
				if r.leadHA() {
					if f, ok := r.haFloor[hid]; ok && f.Name != "" {
						r.g.Floors[i].Name = clipName(f.Name)
						if f.Level != nil {
							r.g.Floors[i].Level = *f.Level
						}
					}
				}
			}
		}
	case "room":
		r.m.Areas[kid] = hid
		for i := range r.g.Rooms {
			if r.g.Rooms[i].ID == kid {
				r.g.Rooms[i].ExternalRefs = withRef(r.g.Rooms[i].ExternalRefs, SystemHomeAssistant, hid)
				if r.leadHA() {
					if a, ok := r.haArea[hid]; ok && a.Name != "" {
						r.g.Rooms[i].Name = clipName(a.Name)
					}
				}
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

func (r *resolver) firstUnusedCandidate(subject string, candidates []string) string {
	var mapped map[string]string
	switch subject {
	case "floor":
		mapped = r.m.Floors
	case "room":
		mapped = r.m.Areas
	case "device":
		mapped = r.m.Devices
	}
	for _, cand := range candidates {
		if reverse(mapped, cand) == "" {
			return cand
		}
	}
	return ""
}

func (r *resolver) run() {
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
		side := r.dec(c.ID)
		switch c.Kind {
		case ConflictNameCollision:
			if side == SideHA && len(c.Candidates) > 0 {
				if cand := r.firstUnusedCandidate(c.Subject, c.Candidates); cand != "" {
					r.link(c.Subject, c.KombifyID, cand)
				}
			}
		case ConflictDeletedOnOneSide:
			r.deleted(c, side, reimport)
		}
	}

	// 2. Imports of Home Assistant objects kombify does not know.
	r.m.dropSupersededLinks(r.g)
	r.importHA(reimport)

	// 3. Placement conflicts.
	for _, c := range r.ap.Conflicts {
		side := r.dec(c.ID)
		switch c.Kind {
		case ConflictRoomFloorMismatch:
			if side == SideKombify {
				delete(r.m.Synced, "area:"+c.KombifyID+":floor")
				continue
			}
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
			r.m.Synced["area:"+c.KombifyID+":floor"] = deref(r.haArea[c.HAID].FloorID)
		case ConflictDeviceRoomMismatch:
			if side == SideKombify {
				delete(r.m.Synced, "device:"+c.KombifyID+":area")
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
			r.m.Synced["device:"+c.KombifyID+":area"] = deref(r.haDev[c.HAID].AreaID)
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
