package homegraph

import (
	"strings"
)

// MergeLoxone adds the rooms, devices, and subControl part_of assignments from
// imp that the graph does not hold yet (matched by loxone external_ref or
// room name/alias) and returns the new graph. Floors, existing rooms, existing
// active or revoked devices, and existing or deleted assignments stay untouched.
func MergeLoxone(g Graph, imp LoxoneImport) Graph {
	out := cloneGraphSlices(g)
	roomByRef, roomIdx := indexGraphRooms(out.Rooms)

	for _, lr := range imp.Rooms {
		if _, ok := roomByRef[lr.Ref]; ok {
			continue
		}
		if idx, ok := roomIdx[normName(lr.Name)]; ok {
			attachLoxoneRoomRef(&out.Rooms[idx], lr.Ref)
			roomByRef[lr.Ref] = out.Rooms[idx].ID
			continue
		}
		id := NewID("rom_")
		out.Rooms = append(out.Rooms, Room{
			ID:           id,
			Name:         lr.Name,
			Aliases:      []string{},
			ExternalRefs: []ExternalRef{{System: SystemLoxone, Ref: lr.Ref}},
		})
		if k := normName(lr.Name); k != "" {
			roomIdx[k] = len(out.Rooms) - 1
		}
		roomByRef[lr.Ref] = id
	}

	devIDByRef := indexGraphLoxoneDevices(out.Devices)
	addedDevRef := make(map[string]bool)
	for _, ld := range imp.Devices {
		if _, exists := devIDByRef[ld.Ref]; exists {
			continue
		}
		roles := append([]string(nil), ld.Roles...)
		if len(roles) == 0 {
			roles = []string{RoleControl}
		}
		id := NewID("hdv_")
		d := Device{
			ID:           id,
			Name:         ld.Name,
			Class:        ld.Class,
			Roles:        roles,
			Identity:     Identity{Kind: IdentityExt, Ref: loxoneIdentityPrefix + ld.Ref},
			ExternalRefs: []ExternalRef{{System: SystemLoxone, Ref: ld.Ref}},
			Status:       StatusActive,
		}
		if roomID, ok := roomByRef[ld.RoomRef]; ok {
			rid := roomID
			d.RoomID = &rid
		}
		out.Devices = append(out.Devices, d)
		devIDByRef[ld.Ref] = id
		addedDevRef[ld.Ref] = true
	}

	out.Assignments = appendNewPartOfAssignments(out.Assignments, imp.Devices, devIDByRef, addedDevRef)
	return out
}

func cloneGraphSlices(g Graph) Graph {
	out := g
	out.MirrorClasses = append([]string{}, g.MirrorClasses...)
	out.Floors = append([]Floor{}, g.Floors...)
	out.Rooms = append([]Room{}, g.Rooms...)
	out.Devices = append([]Device{}, g.Devices...)
	out.Assignments = append([]Assignment{}, g.Assignments...)
	for i, floor := range g.Floors {
		out.Floors[i].ExternalRefs = append([]ExternalRef{}, floor.ExternalRefs...)
	}
	for i, room := range g.Rooms {
		out.Rooms[i].Aliases = append([]string{}, room.Aliases...)
		out.Rooms[i].ExternalRefs = append([]ExternalRef{}, room.ExternalRefs...)
		if room.FloorID != nil {
			floorID := *room.FloorID
			out.Rooms[i].FloorID = &floorID
		}
	}
	for i, device := range g.Devices {
		out.Devices[i].Roles = append([]string{}, device.Roles...)
		out.Devices[i].ExternalRefs = append([]ExternalRef{}, device.ExternalRefs...)
		if device.RoomID != nil {
			roomID := *device.RoomID
			out.Devices[i].RoomID = &roomID
		}
	}
	return out
}

func indexGraphRooms(rooms []Room) (map[string]string, map[string]int) {
	roomByRef := make(map[string]string, len(rooms))
	roomIdx := make(map[string]int, len(rooms))
	for i, r := range rooms {
		for _, e := range r.ExternalRefs {
			if e.System == SystemLoxone {
				roomByRef[e.Ref] = r.ID
			}
		}
		if k := normName(r.Name); k != "" {
			if _, exists := roomIdx[k]; !exists {
				roomIdx[k] = i
			}
		}
	}
	for i, r := range rooms {
		for _, a := range r.Aliases {
			if k := normName(a); k != "" {
				if _, exists := roomIdx[k]; !exists {
					roomIdx[k] = i
				}
			}
		}
	}
	return roomByRef, roomIdx
}

func attachLoxoneRoomRef(r *Room, ref string) {
	for _, existing := range r.ExternalRefs {
		if existing.System == SystemLoxone && existing.Ref == ref {
			return
		}
	}
	if len(r.ExternalRefs) >= 4 {
		return
	}
	r.ExternalRefs = append(r.ExternalRefs, ExternalRef{System: SystemLoxone, Ref: ref})
}

func indexGraphLoxoneDevices(devices []Device) map[string]string {
	devIDByRef := make(map[string]string, len(devices))
	for _, d := range devices {
		for _, e := range d.ExternalRefs {
			if e.System == SystemLoxone {
				devIDByRef[e.Ref] = d.ID
			}
		}
		if d.Identity.Kind == IdentityExt && strings.HasPrefix(d.Identity.Ref, loxoneIdentityPrefix) {
			ref := strings.TrimPrefix(d.Identity.Ref, loxoneIdentityPrefix)
			if _, exists := devIDByRef[ref]; !exists && ref != "" {
				devIDByRef[ref] = d.ID
			}
		}
	}
	return devIDByRef
}

type partOfKey struct {
	deviceID string
	targetID string
}

func appendNewPartOfAssignments(assignments []Assignment, impDevices []LoxoneDevice, devIDByRef map[string]string, addedDevRef map[string]bool) []Assignment {
	havePartOf := make(map[partOfKey]bool, len(assignments))
	for _, a := range assignments {
		if a.Kind == AssignPartOf {
			havePartOf[partOfKey{deviceID: a.DeviceID, targetID: a.TargetDeviceID}] = true
		}
	}
	for _, ld := range impDevices {
		if ld.ParentRef == "" || !addedDevRef[ld.Ref] {
			continue
		}
		childID, okChild := devIDByRef[ld.Ref]
		parentID, okParent := devIDByRef[ld.ParentRef]
		if !okChild || !okParent || childID == parentID {
			continue
		}
		k := partOfKey{deviceID: childID, targetID: parentID}
		if havePartOf[k] {
			continue
		}
		havePartOf[k] = true
		assignments = append(assignments, Assignment{
			ID:             NewID("asg_"),
			Kind:           AssignPartOf,
			DeviceID:       childID,
			TargetDeviceID: parentID,
		})
	}
	return assignments
}
