package homegraph

import "sort"

type objK struct {
	id, name, ref string
	aliases       []string
	replaced      bool
}

type objH struct {
	id, name string
	aliases  []string
}

type matchRes struct {
	pairs     [][2]string
	coll      map[string][]string
	collOrder []string
	delHA     []string // kombify ids whose mapped HA object is gone
	delK      []string // HA ids whose kombify object is gone
	onlyK     []string
	onlyH     []string
}

func keysOf(name string, aliases []string) map[string]bool {
	m := map[string]bool{normName(name): true}
	for _, a := range aliases {
		if n := normName(a); n != "" {
			m[n] = true
		}
	}
	return m
}

// A live stored link outranks a stale Cloud reference regardless of list
// order. If an old mapping names two live holders, neither can claim the
// object without a decision. Retain one deterministic id for stale lookups.
func linkOwners(mapped map[string]string, current map[string]bool) (map[string]string, map[string]bool) {
	owners := make(map[string]string, len(mapped))
	ambiguous := make(map[string]bool)
	for id, native := range mapped {
		other := owners[native]
		if current[id] && current[other] {
			ambiguous[native] = true
		}
		if other == "" || (current[id] && !current[other]) || (current[id] == current[other] && id < other) {
			owners[native] = id
		}
	}
	return owners, ambiguous
}

func matchObjects(ks []objK, hs []objH, mapped map[string]string, firstRun, byName bool) matchRes {
	res := matchRes{coll: map[string][]string{}}
	hIdx := make(map[string]objH, len(hs))
	for _, h := range hs {
		hIdx[h.id] = h
	}
	kIDs := map[string]bool{}
	for _, k := range ks {
		kIDs[k.id] = true
	}
	rev, ambiguous := linkOwners(mapped, kIDs)
	used := map[string]bool{}
	collided := map[string]bool{}
	var pending []objK
	for _, k := range ks {
		if k.replaced {
			res.delHA = append(res.delHA, k.id)
			continue
		}
		hid := mapped[k.id]
		fromMap := hid != ""
		if hid == "" {
			hid = k.ref
		}
		if hid != "" {
			if !firstRun && (ambiguous[hid] || (rev[hid] != k.id && kIDs[rev[hid]])) {
				res.delHA = append(res.delHA, k.id)
				continue
			}
			_, ok := hIdx[hid]
			if ok && !used[hid] {
				res.pairs = append(res.pairs, [2]string{k.id, hid})
				used[hid] = true
				continue
			}
			if fromMap && !firstRun && !ok {
				res.delHA = append(res.delHA, k.id)
				continue
			}
		}
		pending = append(pending, k)
	}
	if byName {
		// Count every claim before the first pair: an object that two names or
		// aliases mean belongs to neither of them without a decision.
		candidates, claims := map[string][]string{}, map[string]int{}
		for _, k := range pending {
			kk := keysOf(k.name, k.aliases)
			for _, h := range hs {
				if used[h.id] {
					continue
				}
				for key := range keysOf(h.name, h.aliases) {
					if kk[key] {
						candidates[k.id] = append(candidates[k.id], h.id)
						claims[h.id]++
						break
					}
				}
			}
		}
		for _, k := range pending {
			cands := candidates[k.id]
			switch {
			case len(cands) == 0:
				res.onlyK = append(res.onlyK, k.id)
			case len(cands) == 1 && claims[cands[0]] == 1:
				res.pairs = append(res.pairs, [2]string{k.id, cands[0]})
				used[cands[0]] = true
			default:
				sort.Strings(cands)
				res.coll[k.id] = cands
				res.collOrder = append(res.collOrder, k.id)
				for _, c := range cands {
					collided[c] = true
				}
			}
		}
	} else {
		for _, k := range pending {
			res.onlyK = append(res.onlyK, k.id)
		}
	}
	for _, h := range hs {
		if used[h.id] || collided[h.id] {
			continue
		}
		if kid, ok := rev[h.id]; ok && !firstRun && !kIDs[kid] {
			res.delK = append(res.delK, h.id)
			continue
		}
		res.onlyH = append(res.onlyH, h.id)
	}
	return res
}

func matchDevices(g Graph, snap HASnapshot, m Mapping, devClasses map[string]deviceClasses, firstRun bool) matchRes {
	mapped := m.Devices
	res := matchRes{coll: map[string][]string{}}
	hIdx := make(map[string]HADevice, len(snap.Devices))
	for _, h := range snap.Devices {
		hIdx[h.ID] = h
	}
	kIDs := make(map[string]bool, len(g.Devices))
	for _, k := range g.Devices {
		kIDs[k.ID] = true
	}
	rev, ambiguous := linkOwners(mapped, kIDs)
	used := map[string]bool{}
	collided := map[string]bool{}

	// An installation-scoped import may return after its local mapping was
	// replaced. Its identity survives, while a bare registry id proves nothing.
	imported := map[string]string{}
	for _, h := range snap.Devices {
		imported[importedHAID("hdv_", g.SpaceID, snap.Installation, h.ID)] = h.ID
	}
	// 1. Match by stored mapping, scoped reference or a verified import.
	var pending []Device
	for _, k := range g.Devices {
		hid := mapped[k.ID]
		fromMap := hid != ""
		if hid == "" {
			hid = haRef(k.ExternalRefs)
		}
		id := imported[k.ID]
		scoped := id != "" && k.Identity.Kind == IdentityExt && k.Identity.Ref == scopedHADevice(snap.Installation, id)
		if m.replacedDuringAdoption(mapped, k.ID) {
			// A registry device can return between a lost reply and the
			// next inventory. Only its original scoped identity can be
			// confirmed again without losing the device's assignments.
			if !scoped || m.PendingRemoved[k.ID].Native != id || (hid != "" && hid != id) {
				res.delHA = append(res.delHA, k.ID)
				continue
			}
		}
		if hid == "" && scoped {
			hid = id
		}
		if hid != "" {
			if !firstRun && (ambiguous[hid] || (rev[hid] != k.ID && kIDs[rev[hid]])) {
				res.delHA = append(res.delHA, k.ID)
				continue
			}
			_, ok := hIdx[hid]
			if ok && !used[hid] {
				res.pairs = append(res.pairs, [2]string{k.ID, hid})
				used[hid] = true
				continue
			}
			if fromMap && !firstRun && !ok {
				res.delHA = append(res.delHA, k.ID)
				continue
			}
		}
		pending = append(pending, k)
	}

	// 2. Match by independent identity, never by display name and class.
	idCands := make(map[string][]string, len(pending))
	kCountByH := map[string]int{}
	for _, k := range pending {
		kk := deviceIdentityKeys(k)
		for _, h := range snap.Devices {
			if used[h.ID] || !mirrorClassAllowed(h.ID, devClasses, g.MirrorClasses) {
				continue
			}
			for key := range haDeviceIdentityKeys(h) {
				if kk[key] {
					idCands[k.ID] = append(idCands[k.ID], h.ID)
					kCountByH[h.ID]++
					break
				}
			}
		}
	}
	for _, k := range pending {
		cands := idCands[k.ID]
		switch {
		case len(cands) == 0:
			res.onlyK = append(res.onlyK, k.ID)
		case len(cands) == 1 && kCountByH[cands[0]] == 1 && !used[cands[0]]:
			res.pairs = append(res.pairs, [2]string{k.ID, cands[0]})
			used[cands[0]] = true
		default:
			sort.Strings(cands)
			res.coll[k.ID] = cands
			res.collOrder = append(res.collOrder, k.ID)
			for _, c := range cands {
				collided[c] = true
			}
		}
	}

	// 3. Unmatched HA devices: private classes (camera, lock, alarm) stay out
	// of the mirror unless Graph.MirrorClasses explicitly opts into them.
	for _, h := range snap.Devices {
		if used[h.ID] || collided[h.ID] {
			continue
		}
		if !mirrorClassAllowed(h.ID, devClasses, g.MirrorClasses) {
			continue
		}
		if kid, ok := rev[h.ID]; ok && !firstRun && !kIDs[kid] {
			res.delK = append(res.delK, h.ID)
			continue
		}
		res.onlyH = append(res.onlyH, h.ID)
	}
	return res
}
