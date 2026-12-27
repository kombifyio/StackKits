package homegraph

import (
	"crypto/sha256"
	"encoding/hex"
	"unicode/utf8"
)

func (r *resolver) deleted(c Conflict, side Side, reimport map[string]bool) {
	if c.DeletedOn == SideHA {
		// kombify has it, Home Assistant lost it.
		switch c.Subject {
		case "floor":
			delete(r.m.Floors, c.KombifyID)
		case "room":
			delete(r.m.Areas, c.KombifyID)
		case "device":
			delete(r.m.Devices, c.KombifyID)
		}
		for _, k := range []string{":name", ":level", ":floor", ":area"} {
			delete(r.m.Synced, c.Subject2()+c.KombifyID+k)
		}
		if side == SideHA {
			r.remove(c.Subject, c.KombifyID)
		}
		return
	}
	// Home Assistant has it, kombify lost it.
	switch c.Subject {
	case "floor":
		delete(r.m.Floors, reverse(r.m.Floors, c.HAID))
	case "room":
		delete(r.m.Areas, reverse(r.m.Areas, c.HAID))
	case "device":
		delete(r.m.Devices, reverse(r.m.Devices, c.HAID))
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
				refs := []ExternalRef{}
				for _, ref := range d.ExternalRefs {
					if ref.System != SystemHomeAssistant {
						refs = append(refs, ref)
					}
				}
				d.ExternalRefs = refs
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

func importedHAID(prefix, space, id string) string {
	sum := sha256.Sum256([]byte(space + ":" + prefix + id))
	return prefix + hex.EncodeToString(sum[:12])
}

func (r *resolver) importHA(reimport map[string]bool) {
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
		id := importedHAID("flr_", r.g.SpaceID, f.FloorID)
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
		id := importedHAID("rom_", r.g.SpaceID, a.AreaID)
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
		if !want("device", d.ID) || !reExtRef.MatchString(d.ID) || !reIdentRef.MatchString(d.ID) {
			continue
		}
		if !mirrorClassAllowed(d.ID, r.devClasses, r.g.MirrorClasses) {
			continue
		}
		name := clipName(d.DisplayName())
		if utf8.RuneCountInString(name) == 0 {
			continue
		}
		id := importedHAID("hdv_", r.g.SpaceID, d.ID)
		var rid *string
		if d.AreaID != nil {
			if k := reverse(r.m.Areas, *d.AreaID); k != "" {
				rid = &k
			}
		}
		cls := classifyHADevice(d.ID, r.devClasses)
		r.g.Devices = append(r.g.Devices, Device{ID: id, Name: name, Class: cls, Roles: []string{RoleControl}, RoomID: rid,
			Identity:     Identity{Kind: IdentityExt, Ref: d.ID},
			ExternalRefs: []ExternalRef{{System: SystemHomeAssistant, Ref: d.ID}}, Status: StatusActive})
		r.m.Devices[id] = d.ID
	}
}
