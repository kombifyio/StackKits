package homegraph

import (
	"context"
	"errors"
	"slices"
	"sort"
	"strings"
)

const (
	maxRemoveAreas  = 256
	maxUnusedAreas  = 256
	maxAreaIDLength = 255
)

// UnusedArea is an empty area kombify created that no room uses any more.
type UnusedArea struct {
	HAID string `json:"haId"`
	Name string `json:"name"`
}

func validateRemoveAreas(ids []string) error {
	if len(ids) > maxRemoveAreas {
		return errors.New("removeAreas: at most 256 area ids")
	}
	seen := map[string]bool{}
	for _, id := range ids {
		if id == "" || len(id) > maxAreaIDLength || strings.ContainsAny(id, "\x00\r\n") || seen[id] {
			return errors.New("removeAreas: area ids must be unique and 1 to 255 bytes")
		}
		seen[id] = true
	}
	return nil
}

// unusedAreas returns the areas that may be removed on the person's request.
// The mapping proves that kombify created the area and the label must still be
// on it: Home Assistant derives area ids from names, so an area the person
// recreates under the old name gets the old id but not the label.
func unusedAreas(g Graph, snap HASnapshot, m Mapping) []UnusedArea {
	used, present := map[string]bool{}, map[string]bool{}
	for _, a := range snap.Areas {
		present[a.AreaID] = true
	}
	for _, r := range g.Rooms {
		if own := m.Areas[r.ID]; present[own] {
			// Two rooms made one keep both references; the projection writes the
			// mapped area only, so the other one is no longer needed.
			used[own] = true
			continue
		}
		for _, ref := range r.ExternalRefs {
			if ref.System == SystemHomeAssistant {
				used[ref.Ref] = true
			}
		}
	}
	for _, d := range snap.Devices {
		if d.AreaID != nil {
			used[*d.AreaID] = true
		}
	}
	for _, e := range snap.Entities {
		if e.AreaID != nil {
			used[*e.AreaID] = true
		}
	}
	var out []UnusedArea
	for _, a := range snap.Areas {
		if !used[a.AreaID] && len(a.AreaID) <= maxAreaIDLength && m.Created["area:"+a.AreaID] &&
			m.LabelID != "" && slices.Contains(a.Labels, m.LabelID) {
			out = append(out, UnusedArea{HAID: a.AreaID, Name: clip(a.Name)})
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].HAID < out[j].HAID })
	return out
}

// removeUnusedAreas deletes the requested areas that are still unused in the
// registry read right before each delete, and drops them from the mapping.
// Every other id is skipped.
func removeUnusedAreas(ctx context.Context, reg Registry, g Graph, m *Mapping, ids []string) (int, error) {
	removed := 0
	for _, id := range ids {
		snap, err := confirmInstallation(ctx, reg, m.Installation)
		if err != nil {
			return removed, err
		}
		if !slices.ContainsFunc(unusedAreas(g, snap, *m), func(a UnusedArea) bool { return a.HAID == id }) {
			continue
		}
		if err := reg.DeleteArea(ctx, id); err != nil {
			return removed, err
		}
		removed++
		delete(m.Created, "area:"+id)
		for room, area := range m.Areas {
			if area == id {
				delete(m.Areas, room)
				delete(m.Synced, "area:"+room+":name")
				delete(m.Synced, "area:"+room+":floor")
			}
		}
	}
	return removed, nil
}
