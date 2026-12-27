package homegraph

import "sort"

type objK struct {
	id, name, ref string
	aliases       []string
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
	rev := map[string]string{}
	for k, h := range mapped {
		rev[h] = k
	}
	used := map[string]bool{}
	collided := map[string]bool{}
	var pending []objK
	for _, k := range ks {
		hid := mapped[k.id]
		fromMap := hid != ""
		if hid == "" {
			hid = k.ref
		}
		if hid != "" {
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
		count := map[string]int{}
		for _, k := range pending {
			count[normName(k.name)]++
		}
		for _, k := range pending {
			kk := keysOf(k.name, k.aliases)
			var cands []string
			for _, h := range hs {
				if used[h.id] {
					continue
				}
				for key := range keysOf(h.name, h.aliases) {
					if kk[key] {
						cands = append(cands, h.id)
						break
					}
				}
			}
			switch {
			case len(cands) == 0:
				res.onlyK = append(res.onlyK, k.id)
			case len(cands) == 1 && count[normName(k.name)] == 1:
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

func matchDevices(g Graph, snap HASnapshot, mapped map[string]string, devClasses map[string]deviceClasses, firstRun bool) matchRes {
	res := matchRes{coll: map[string][]string{}}
	hIdx := make(map[string]HADevice, len(snap.Devices))
	for _, h := range snap.Devices {
		hIdx[h.ID] = h
	}
	kIDs := make(map[string]bool, len(g.Devices))
	for _, k := range g.Devices {
		kIDs[k.ID] = true
	}
	rev := make(map[string]string, len(mapped))
	for k, h := range mapped {
		rev[h] = k
	}
	used := map[string]bool{}
	collided := map[string]bool{}

	// 1. Match by stored mapping or explicit Home Assistant external_ref.
	var pending []Device
	for _, k := range g.Devices {
		hid := mapped[k.ID]
		fromMap := hid != ""
		if hid == "" {
			hid = haRef(k.ExternalRefs)
		}
		if hid != "" {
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

	// 2. Match by device identity (kombify id, external id, HA identifiers and connections).
	idCands := make(map[string][]string, len(pending))
	kCountByH := map[string]int{}
	for _, k := range pending {
		kk := deviceIdentityKeys(k)
		directID := k.Identity.Kind == IdentityExt
		for _, h := range snap.Devices {
			if used[h.ID] {
				continue
			}
			for key := range haDeviceIdentityKeys(h, directID) {
				if kk[key] {
					idCands[k.ID] = append(idCands[k.ID], h.ID)
					kCountByH[h.ID]++
					break
				}
			}
		}
	}
	var pendingName []Device
	for _, k := range pending {
		cands := idCands[k.ID]
		switch {
		case len(cands) == 0:
			pendingName = append(pendingName, k)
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

	// 3. Match remaining active external kombify devices by normalized name
	// when unambiguous and class-compatible.
	nameCount := map[string]int{}
	for _, k := range pendingName {
		if k.Identity.Kind == IdentityExt && k.Status == StatusActive {
			nameCount[normName(k.Name)]++
		}
	}
	for _, k := range pendingName {
		if k.Identity.Kind != IdentityExt || k.Status != StatusActive {
			res.onlyK = append(res.onlyK, k.ID)
			continue
		}
		kn := normName(k.Name)
		var cands []string
		for _, h := range snap.Devices {
			if used[h.ID] {
				continue
			}
			if !mirrorClassAllowed(h.ID, devClasses, g.MirrorClasses) {
				continue
			}
			if !deviceClassCompatible(k.Class, classifyHADevice(h.ID, devClasses)) {
				continue
			}
			if normName(h.DisplayName()) == kn {
				cands = append(cands, h.ID)
			}
		}
		switch {
		case len(cands) == 0:
			res.onlyK = append(res.onlyK, k.ID)
		case len(cands) == 1 && nameCount[kn] == 1:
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

	// 4. Unmatched HA devices: private classes (camera, lock, alarm) stay out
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
