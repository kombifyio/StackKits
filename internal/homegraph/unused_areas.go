package homegraph

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"regexp"
	"slices"
	"sort"
	"strings"
	"time"
	"unicode/utf8"
)

const (
	maxRemoveAreas    = 256
	maxUnusedAreas    = 256
	maxAreaIDLength   = 255
	areaOfferLifetime = 45 * time.Minute
)

var removalRefPattern = regexp.MustCompile(`^ar1:[0-9a-f]{32}$`)

// UnusedArea is an empty area kombify created that no room uses any more.
type UnusedArea struct {
	HAID       string `json:"haId"`
	Name       string `json:"name"`
	RemovalRef string `json:"removalRef"`
}

// AreaRemoval counts only acknowledged deletes. After a lost reply an
// already absent area is unconfirmed, just like a refused deletion.
type AreaRemoval struct {
	Removed     int `json:"removed"`
	Unconfirmed int `json:"unconfirmed"`
}

// areaOffer binds the random reference in one report to one observation
// on this node. There is no authority to delete in a bare area id.
type areaOffer struct {
	AreaID     string    `json:"area_id"`
	Version    string    `json:"version"`
	ObservedAt time.Time `json:"observed_at"`
}

func validateRemoveAreaRefs(refs []string) error {
	if len(refs) > maxRemoveAreas {
		return errors.New("removeAreaRefs: at most 256 references")
	}
	seen := map[string]bool{}
	for _, ref := range refs {
		if !removalRefPattern.MatchString(ref) || seen[ref] {
			return errors.New("removeAreaRefs: expected unique removal references")
		}
		seen[ref] = true
	}
	return nil
}

// HA returns sets in no particular order. Include the native modification
// time so changing an area and then changing it back still voids consent.
func areaVersion(g Graph, m Mapping, area HAArea) string {
	area.Labels = slices.Sorted(slices.Values(area.Labels))
	area.Aliases = slices.Sorted(slices.Values(area.Aliases))
	raw, err := json.Marshal([]any{m.Installation, g.SpaceID, g.Revision, m.LabelID, area})
	if err != nil {
		return ""
	}
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}

// Never offer historical mappings without the creation receipt. HA can
// reuse both the id and the kombify label for a different area.
func unusedAreas(g Graph, snap HASnapshot, m Mapping) []HAArea {
	if g.LeadingSystem != LeadingKombify || m.Installation == "" || m.Installation != snap.Installation ||
		m.SpaceID != g.SpaceID || m.LabelID == "" || !slices.ContainsFunc(snap.Labels, func(l HALabel) bool {
		return l.LabelID == m.LabelID && normName(l.Name) == LabelName
	}) {
		return nil
	}
	used, present := map[string]bool{}, map[string]bool{}
	for _, a := range snap.Areas {
		if present[a.AreaID] {
			return nil
		}
		present[a.AreaID] = true
	}
	for _, r := range g.Rooms {
		if own := m.Areas[r.ID]; present[own] {
			// A merged room can have several external references. The
			// projection writes only its currently mapped area.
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
	var out []HAArea
	for _, a := range snap.Areas {
		if !used[a.AreaID] && a.AreaID != "" && len(a.AreaID) <= maxAreaIDLength && !strings.ContainsAny(a.AreaID, "\x00\r\n") &&
			strings.TrimSpace(a.Name) != "" && !strings.ContainsAny(a.Name, "\x00\r\n") && utf8.RuneCountInString(a.Name) <= maxText &&
			m.Created["area:"+a.AreaID] && a.CreatedAt > 0 && a.CreatedAt == m.CreatedAreaAt[a.AreaID] &&
			a.ModifiedAt >= a.CreatedAt && a.HumidityEntityID == nil && a.TemperatureEntityID == nil &&
			slices.Contains(a.Labels, m.LabelID) {
			out = append(out, a)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].AreaID < out[j].AreaID })
	return out
}

func offerUnusedAreas(g Graph, snap HASnapshot, m *Mapping, now time.Time) []UnusedArea {
	var out []UnusedArea
	m.AreaOffers = make(map[string]areaOffer)
	for _, a := range unusedAreas(g, snap, *m) {
		version := areaVersion(g, *m, a)
		if version == "" {
			continue
		}
		var nonce [16]byte
		rand.Read(nonce[:])
		ref := "ar1:" + hex.EncodeToString(nonce[:])
		m.AreaOffers[ref] = areaOffer{AreaID: a.AreaID, Version: version, ObservedAt: now.UTC()}
		out = append(out, UnusedArea{HAID: a.AreaID, Name: a.Name, RemovalRef: ref})
		if len(out) == maxUnusedAreas {
			break
		}
	}
	return out
}

func (offer areaOffer) current(now time.Time) bool {
	age := now.Sub(offer.ObservedAt)
	return offer.Version != "" && age >= 0 && age < areaOfferLifetime
}

func (offer areaOffer) matches(g Graph, snap HASnapshot, m Mapping) bool {
	return slices.ContainsFunc(unusedAreas(g, snap, m), func(a HAArea) bool {
		return a.AreaID == offer.AreaID && offer.Version == areaVersion(g, m, a)
	})
}

// Recheck the latest report before any projection can move a device
// away, and check again for each delete, including on a partial retry.
func removeUnusedAreas(ctx context.Context, reg Registry, g Graph, snap HASnapshot, m *Mapping, offers map[string]areaOffer, refs []string, now func() time.Time) (int, error) {
	removed := 0
	for _, ref := range refs {
		offer, ok := offers[ref]
		if !ok || !offer.current(now()) || !offer.matches(g, snap, *m) {
			continue
		}
		id := offer.AreaID
		free, err := reg.AreaUnreferenced(ctx, id, m.LabelID)
		if err != nil {
			return removed, err
		}
		if !free {
			continue
		}
		latest, err := confirmInstallation(ctx, reg, m.Installation)
		if err != nil {
			return removed, err
		}
		if !offer.matches(g, latest, *m) || !offer.current(now()) {
			continue
		}
		if err := reg.DeleteArea(ctx, id); err != nil {
			var refused *commandRefusal
			if errors.As(err, &refused) {
				continue
			}
			return removed, err
		}
		removed++
		delete(m.Created, "area:"+id)
		delete(m.CreatedAreaAt, id)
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
