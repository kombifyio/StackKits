package homegraph

import (
	"crypto/sha256"
	"encoding/hex"
	"maps"
	"unicode/utf8"
)

func (r *resolver) deleted(c Conflict, side Side, reimport map[string]bool) {
	if c.DeletedOn == SideHA {
		// kombify has it, Home Assistant lost it.
		switch c.Subject {
		case "floor":
			delete(r.m.Floors, c.KombifyID)
			for i, f := range r.g.Floors {
				if f.ID == c.KombifyID {
					r.g.Floors[i].ExternalRefs = withoutRef(f.ExternalRefs, SystemHomeAssistant)
				}
			}
		case "room":
			delete(r.m.Areas, c.KombifyID)
			for i, room := range r.g.Rooms {
				if room.ID == c.KombifyID {
					r.g.Rooms[i].ExternalRefs = withoutRef(room.ExternalRefs, SystemHomeAssistant)
				}
			}
		case "device":
			delete(r.m.Devices, c.KombifyID)
			for i, device := range r.g.Devices {
				if device.ID == c.KombifyID {
					r.g.Devices[i].ExternalRefs = withoutRef(device.ExternalRefs, SystemHomeAssistant)
				}
			}
		}
		for _, k := range []string{":name", ":level", ":floor", ":area"} {
			delete(r.m.Synced, c.Subject2()+c.KombifyID+k)
		}
		if side == SideHA {
			r.remove(c.Subject, c.KombifyID)
		}
		return
	}
	// Older maps could keep two obsolete ids for the same object. Neither
	// may become the parent of an imported room or device after this decision.
	matches := func(_, native string) bool { return native == c.HAID }
	switch c.Subject {
	case "floor":
		maps.DeleteFunc(r.m.Floors, matches)
	case "room":
		maps.DeleteFunc(r.m.Areas, matches)
	case "device":
		maps.DeleteFunc(r.m.Devices, matches)
	}
	if side == SideHA {
		reimport[c.Subject+":"+c.HAID] = true
	}
}

// remove deletes a kombify object from the merged graph and detaches what
// referenced it.
func (r *resolver) remove(kind, id string) {
	switch kind {
	case "floor":
		out := r.g.Floors[:0:0]
		for _, f := range r.g.Floors {
			if f.ID != id {
				out = append(out, f)
			}
		}
		r.g.Floors = out
		for i := range r.g.Rooms {
			if r.g.Rooms[i].FloorID != nil && *r.g.Rooms[i].FloorID == id {
				r.g.Rooms[i].FloorID = nil
			}
		}
	case "room":
		out := r.g.Rooms[:0:0]
		for _, x := range r.g.Rooms {
			if x.ID != id {
				out = append(out, x)
			}
		}
		r.g.Rooms = out
		for i := range r.g.Devices {
			if r.g.Devices[i].RoomID != nil && *r.g.Devices[i].RoomID == id {
				r.g.Devices[i].RoomID = nil
			}
		}
	case "device":
		// HA can remove its link, never the kombify identity or assignments.
		for i := range r.g.Devices {
			d := &r.g.Devices[i]
			if d.ID == id && d.Identity.Kind != IdentityExt {
				d.ExternalRefs = withoutRef(d.ExternalRefs, SystemHomeAssistant)
				return
			}
		}
		out := r.g.Devices[:0:0]
		for _, x := range r.g.Devices {
			if x.ID != id {
				out = append(out, x)
			}
		}
		r.g.Devices = out
		as := r.g.Assignments[:0:0]
		for _, a := range r.g.Assignments {
			if a.DeviceID != id && a.TargetDeviceID != id {
				as = append(as, a)
			}
		}
		r.g.Assignments = as
	}
}

// importedHAID derives the kombify id of an object imported from Home
// Assistant. The installation is part of it: "kitchen" of one Home Assistant is
// never the room imported as "kitchen" from another.
func importedHAID(prefix, space, installation, id string) string {
	sum := sha256.Sum256([]byte(space + ":" + installation + ":" + prefix + id))
	return prefix + hex.EncodeToString(sum[:12])
}

// An external device identity is unique across installations, while the
// external reference sent to the local HA registry stays its native id.
func scopedHADevice(installation, id string) string {
	return installation + ":" + id
}

func (r *resolver) importHA(reimport map[string]bool) {
	// A deleted imported place may itself have been named after this
	// slug. Reimporting its replacement must not reuse the identity the
	// owner just removed, even if the answer is lost several times.
	occupied := graphIDs(r.ap.Graph)
	placeID := func(prefix, native string) string {
		id := importedHAID(prefix, r.g.SpaceID, r.ap.Snapshot.Installation, native)
		for occupied[id] {
			id = importedHAID(prefix, r.g.SpaceID, r.ap.Snapshot.Installation, native+"\x00"+id)
		}
		occupied[id] = true
		return id
	}
	want := func(kind, hid string) bool {
		if reimport[kind+":"+hid] {
			return true
		}
		for _, o := range r.ap.OnlyHA {
			if o.Kind == kind && o.ID == hid {
				return true
			}
		}
		return false
	}
	for _, f := range r.ap.Snapshot.Floors {
		if !want("floor", f.FloorID) || f.Name == "" {
			continue
		}
		id := placeID("flr_", f.FloorID)
		level := 0
		if f.Level != nil && *f.Level >= -10 && *f.Level <= 100 {
			level = *f.Level
		}
		r.g.Floors = append(r.g.Floors, Floor{ID: id, Name: clipName(f.Name), Level: level,
			ExternalRefs: []ExternalRef{{System: SystemHomeAssistant, Ref: f.FloorID}}})
		r.m.Floors[id] = f.FloorID
	}
	for _, a := range r.ap.Snapshot.Areas {
		if !want("room", a.AreaID) || a.Name == "" {
			continue
		}
		id := placeID("rom_", a.AreaID)
		var fid *string
		if a.FloorID != nil {
			if k := reverse(r.m.Floors, *a.FloorID); k != "" {
				fid = &k
			}
		}
		aliases := []string{}
		seen := map[string]bool{}
		for _, al := range a.Aliases {
			al = clipName(al)
			if al != "" && !seen[al] && len(aliases) < 8 {
				seen[al] = true
				aliases = append(aliases, al)
			}
		}
		r.g.Rooms = append(r.g.Rooms, Room{ID: id, Name: clipName(a.Name), FloorID: fid, Aliases: aliases,
			ExternalRefs: []ExternalRef{{System: SystemHomeAssistant, Ref: a.AreaID}}})
		r.m.Areas[id] = a.AreaID
	}
	for _, d := range r.ap.Snapshot.Devices {
		if !want("device", d.ID) || !registryID.MatchString(d.ID) {
			continue
		}
		if !mirrorClassAllowed(d.ID, r.devClasses, r.g.MirrorClasses) {
			continue
		}
		name := clipName(d.DisplayName())
		if utf8.RuneCountInString(name) == 0 {
			continue
		}
		id := importedHAID("hdv_", r.g.SpaceID, r.ap.Snapshot.Installation, d.ID)
		var rid *string
		if d.AreaID != nil {
			if k := reverse(r.m.Areas, *d.AreaID); k != "" {
				rid = &k
			}
		}
		cls := classifyHADevice(d.ID, r.devClasses)
		r.g.Devices = append(r.g.Devices, Device{ID: id, Name: name, Class: cls, Roles: []string{RoleControl}, RoomID: rid,
			Identity:     Identity{Kind: IdentityExt, Ref: scopedHADevice(r.ap.Snapshot.Installation, d.ID)},
			ExternalRefs: []ExternalRef{{System: SystemHomeAssistant, Ref: d.ID}}, Status: StatusActive})
		r.m.Devices[id] = d.ID
	}
}
