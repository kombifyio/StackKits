package homegraph

import (
	"bytes"
	"context"
	"crypto/sha256"
	"crypto/tls"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"time"
	"unicode/utf8"
)

// MaxLoxoneBytes caps both fetched and offline LoxAPP3.json structure inputs.
const MaxLoxoneBytes = 16 << 20

const (
	loxoneIdentityPrefix = "loxone:"
	loxoneStructurePath  = "/data/LoxAPP3.json"
	maxLoxoneSubDepth    = 8
)

var (
	// ErrLoxoneInvalidBaseURL reports a missing, non-HTTPS, or credential-bearing base URL.
	ErrLoxoneInvalidBaseURL = errors.New("homegraph: invalid Loxone base URL")
	// ErrLoxoneStructureTooLarge reports a LoxAPP3.json payload exceeding MaxLoxoneBytes.
	ErrLoxoneStructureTooLarge = errors.New("homegraph: Loxone structure file exceeds 16 MiB")
	// ErrLoxoneRedirectRefused reports that the Miniserver redirected the structure request.
	ErrLoxoneRedirectRefused = errors.New("homegraph: Loxone structure request redirected")
	// ErrLoxoneAuthRejected reports HTTP 401 or 403 from the Miniserver.
	ErrLoxoneAuthRejected = errors.New("homegraph: Loxone Miniserver rejected credentials")
)

var utf8BOM = []byte{0xEF, 0xBB, 0xBF}

// LoxoneMiniserverInfo carries read-only Miniserver metadata from msInfo.
type LoxoneMiniserverInfo struct {
	SerialNumber string
	Name         string
	ProjectName  string
	SWVersion    []int
}

// LoxoneRoom is a room of the Miniserver structure file.
type LoxoneRoom struct {
	Name string
	Ref  string // Loxone room uuid
}

// LoxoneDevice is a control or subControl of the Miniserver structure file,
// mapped to an external device. Loxone actuation is out of scope, so the role
// is always control.
type LoxoneDevice struct {
	Name         string
	Class        string
	Roles        []string
	Ref          string              // Stable external ref (control uuid or normalized subControl ref)
	RawRef       string              // Original Loxone control or subControl identifier
	ParentRef    string              // Parent control Ref for subControls, empty for top-level controls
	RoomRef      string              // Loxone room uuid, empty when the control has none
	Type         string              // Loxone control type
	Category     string              // Loxone category name
	CategoryType string              // Loxone category type
	IsSecured    bool                // Loxone isSecured flag
	States       map[string][]string // Upstream state name to state UUIDs
}

// LoxoneImport is the read-only result of parsing LoxAPP3.json. Loxone has no
// floors.
type LoxoneImport struct {
	LastModified string
	Miniserver   LoxoneMiniserverInfo
	Rooms        []LoxoneRoom
	Devices      []LoxoneDevice
}

type loxMSInfo struct {
	SerialNr    string          `json:"serialNr"`
	MSName      string          `json:"msName"`
	ProjectName string          `json:"projectName"`
	SWVersion   json.RawMessage `json:"swVersion"`
}

type loxRoom struct {
	UUID string `json:"uuid"`
	Name string `json:"name"`
}

type loxCat struct {
	UUID string `json:"uuid"`
	Name string `json:"name"`
	Type string `json:"type"`
}

type loxControl struct {
	Name        string                     `json:"name"`
	Type        string                     `json:"type"`
	UUIDAction  string                     `json:"uuidAction"`
	Room        string                     `json:"room"`
	Cat         string                     `json:"cat"`
	IsSecured   bool                       `json:"isSecured"`
	States      map[string]json.RawMessage `json:"states"`
	SubControls map[string]loxControl      `json:"subControls"`
}

type loxStructure struct {
	LastModified string                `json:"lastModified"`
	MSInfo       loxMSInfo             `json:"msInfo"`
	Rooms        map[string]loxRoom    `json:"rooms"`
	Cats         map[string]loxCat     `json:"cats"`
	Controls     map[string]loxControl `json:"controls"`
}

// ParseLoxoneStructure reads the bytes of LoxAPP3.json. UTF-8 BOM prefixes are
// stripped and trailing JSON tokens are rejected. Results are sorted by name
// and ref so repeated imports are deterministic.
func ParseLoxoneStructure(data []byte) (LoxoneImport, error) {
	if len(data) > MaxLoxoneBytes {
		return LoxoneImport{}, ErrLoxoneStructureTooLarge
	}
	trimmed := bytes.TrimPrefix(data, utf8BOM)
	var s loxStructure
	dec := json.NewDecoder(bytes.NewReader(trimmed))
	if err := dec.Decode(&s); err != nil {
		return LoxoneImport{}, fmt.Errorf("homegraph: decode Loxone structure: %w", err)
	}
	var trailing any
	if err := dec.Decode(&trailing); !errors.Is(err, io.EOF) {
		return LoxoneImport{}, errors.New("homegraph: trailing data in Loxone structure")
	}
	if s.Rooms == nil && s.Controls == nil {
		return LoxoneImport{}, errors.New("homegraph: not a Loxone structure file (no rooms and no controls)")
	}

	imp := LoxoneImport{
		LastModified: strings.TrimSpace(s.LastModified),
		Miniserver: LoxoneMiniserverInfo{
			SerialNumber: strings.TrimSpace(s.MSInfo.SerialNr),
			Name:         strings.TrimSpace(s.MSInfo.MSName),
			ProjectName:  strings.TrimSpace(s.MSInfo.ProjectName),
			SWVersion:    parseLoxoneSWVersion(s.MSInfo.SWVersion),
		},
	}

	validRooms, rooms := parseLoxoneRooms(s.Rooms)
	imp.Rooms = rooms
	cats := indexLoxoneCategories(s.Cats)
	imp.Devices = parseLoxoneControls(s.Controls, validRooms, cats)

	sort.Slice(imp.Rooms, func(i, j int) bool {
		if imp.Rooms[i].Name != imp.Rooms[j].Name {
			return imp.Rooms[i].Name < imp.Rooms[j].Name
		}
		return imp.Rooms[i].Ref < imp.Rooms[j].Ref
	})
	sort.Slice(imp.Devices, func(i, j int) bool {
		if imp.Devices[i].Name != imp.Devices[j].Name {
			return imp.Devices[i].Name < imp.Devices[j].Name
		}
		return imp.Devices[i].Ref < imp.Devices[j].Ref
	})
	return imp, nil
}

func parseLoxoneSWVersion(raw json.RawMessage) []int {
	if len(bytes.TrimSpace(raw)) == 0 {
		return nil
	}
	var parts []int
	if err := json.Unmarshal(raw, &parts); err != nil || len(parts) == 0 {
		return nil
	}
	return parts
}

func parseLoxoneRooms(raw map[string]loxRoom) (map[string]string, []LoxoneRoom) {
	valid := make(map[string]string, len(raw))
	seenRef := make(map[string]bool, len(raw))
	rooms := make([]LoxoneRoom, 0, len(raw))
	for _, key := range sortedMapKeys(raw) {
		r := raw[key]
		name := clipName(r.Name)
		if name == "" {
			continue
		}
		ref := strings.TrimSpace(r.UUID)
		if ref == "" {
			ref = strings.TrimSpace(key)
		}
		if !validLoxoneRoomRef(ref) {
			continue
		}
		valid[key] = ref
		valid[ref] = ref
		if seenRef[ref] {
			continue
		}
		seenRef[ref] = true
		rooms = append(rooms, LoxoneRoom{Name: name, Ref: ref})
	}
	return valid, rooms
}

func indexLoxoneCategories(raw map[string]loxCat) map[string]loxCat {
	cats := make(map[string]loxCat, len(raw)*2)
	for _, key := range sortedMapKeys(raw) {
		c := raw[key]
		cats[key] = c
		if u := strings.TrimSpace(c.UUID); u != "" {
			cats[u] = c
		}
	}
	return cats
}

func parseLoxoneControls(raw map[string]loxControl, validRooms map[string]string, cats map[string]loxCat) []LoxoneDevice {
	devices := make([]LoxoneDevice, 0, len(raw))
	children := make([]map[string]loxControl, 0, len(raw))
	seenRef := make(map[string]bool, len(raw))
	for _, key := range sortedMapKeys(raw) {
		c := raw[key]
		name := clipName(c.Name)
		if name == "" {
			continue
		}
		rawRef := strings.TrimSpace(c.UUIDAction)
		if rawRef == "" {
			rawRef = strings.TrimSpace(key)
		}
		if !validLoxoneDeviceRef(rawRef) || seenRef[rawRef] {
			continue
		}
		seenRef[rawRef] = true
		cat := cats[strings.TrimSpace(c.Cat)]
		parent := LoxoneDevice{
			Name:         name,
			Class:        loxoneClass(c.Type),
			Roles:        []string{RoleControl},
			Ref:          rawRef,
			RawRef:       rawRef,
			RoomRef:      validRooms[strings.TrimSpace(c.Room)],
			Type:         strings.TrimSpace(c.Type),
			Category:     strings.TrimSpace(cat.Name),
			CategoryType: strings.TrimSpace(cat.Type),
			IsSecured:    c.IsSecured,
			States:       parseLoxoneStates(c.States),
		}
		devices = append(devices, parent)
		children = append(children, c.SubControls)
	}
	// Real action IDs take precedence over derived child IDs, regardless
	// of the order of the controls in a Miniserver export.
	for i, subs := range children {
		devices = appendLoxoneSubControls(devices, devices[i], subs, validRooms, cats, seenRef, 1)
	}
	return devices
}

func appendLoxoneSubControls(devices []LoxoneDevice, parent LoxoneDevice, subs map[string]loxControl, validRooms map[string]string, cats map[string]loxCat, seenRef map[string]bool, depth int) []LoxoneDevice {
	if len(subs) == 0 || depth > maxLoxoneSubDepth {
		return devices
	}
	for _, key := range sortedMapKeys(subs) {
		sc := subs[key]
		name := clipName(sc.Name)
		if name == "" {
			continue
		}
		rawSub := strings.TrimSpace(sc.UUIDAction)
		if rawSub == "" {
			rawSub = strings.TrimSpace(key)
		}
		subRef, ok := normalizeLoxoneSubRef(parent.Ref, rawSub, key)
		if !ok || seenRef[subRef] {
			continue
		}
		seenRef[subRef] = true

		roomRef := parent.RoomRef
		if explicitRoom := strings.TrimSpace(sc.Room); explicitRoom != "" {
			roomRef = validRooms[explicitRoom]
		}
		catName, catType := parent.Category, parent.CategoryType
		if explicitCat := strings.TrimSpace(sc.Cat); explicitCat != "" {
			c := cats[explicitCat]
			catName = strings.TrimSpace(c.Name)
			catType = strings.TrimSpace(c.Type)
		}

		child := LoxoneDevice{
			Name:         name,
			Class:        loxoneClass(sc.Type),
			Roles:        []string{RoleControl},
			Ref:          subRef,
			RawRef:       rawSub,
			ParentRef:    parent.Ref,
			RoomRef:      roomRef,
			Type:         strings.TrimSpace(sc.Type),
			Category:     catName,
			CategoryType: catType,
			IsSecured:    sc.IsSecured,
			States:       parseLoxoneStates(sc.States),
		}
		devices = append(devices, child)
		devices = appendLoxoneSubControls(devices, child, sc.SubControls, validRooms, cats, seenRef, depth+1)
	}
	return devices
}

func normalizeLoxoneSubRef(parentRef, rawSub, key string) (string, bool) {
	source := strings.TrimSpace(rawSub)
	if source == "" {
		source = strings.TrimSpace(key)
	}
	if source == "" {
		return "", false
	}

	var candidate string
	switch {
	case strings.HasPrefix(source, parentRef+"/"):
		suffix := strings.TrimPrefix(source, parentRef+"/")
		candidate = parentRef + ":" + strings.ReplaceAll(suffix, "/", ":")
	case strings.HasPrefix(source, parentRef+":"):
		candidate = strings.ReplaceAll(source, "/", ":")
	default:
		candidate = parentRef + ":" + strings.ReplaceAll(source, "/", ":")
	}
	if candidate != parentRef && validLoxoneDeviceRef(candidate) {
		return candidate, true
	}

	sum := sha256.Sum256([]byte(parentRef + "\x00" + source))
	fallback := parentRef + ":sub:" + hex.EncodeToString(sum[:8])
	if validLoxoneDeviceRef(fallback) {
		return fallback, true
	}
	compact := "sub:" + hex.EncodeToString(sum[:12])
	if validLoxoneDeviceRef(compact) {
		return compact, true
	}
	return "", false
}

func parseLoxoneStates(raw map[string]json.RawMessage) map[string][]string {
	if len(raw) == 0 {
		return nil
	}
	var out map[string][]string
	for _, name := range sortedMapKeys(raw) {
		val := bytes.TrimSpace(raw[name])
		if len(val) == 0 || bytes.Equal(val, []byte("null")) {
			continue
		}
		ids := decodeLoxoneStateValue(val)
		if len(ids) == 0 {
			continue
		}
		if out == nil {
			out = make(map[string][]string, len(raw))
		}
		out[name] = ids
	}
	return out
}

func decodeLoxoneStateValue(val []byte) []string {
	switch val[0] {
	case '"':
		var single string
		if err := json.Unmarshal(val, &single); err != nil {
			return nil
		}
		single = strings.TrimSpace(single)
		if single == "" {
			return nil
		}
		return []string{single}
	case '[':
		var rawItems []json.RawMessage
		if err := json.Unmarshal(val, &rawItems); err != nil {
			return nil
		}
		ids := make([]string, 0, len(rawItems))
		for _, item := range rawItems {
			var s string
			if err := json.Unmarshal(item, &s); err != nil {
				continue
			}
			s = strings.TrimSpace(s)
			if s != "" {
				ids = append(ids, s)
			}
		}
		return ids
	default:
		return nil
	}
}

func sortedMapKeys[V any](m map[string]V) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

func validLoxoneRoomRef(ref string) bool {
	return len(ref) >= 1 && len(ref) <= 255 && reExtRef.MatchString(ref)
}

func validLoxoneDeviceRef(ref string) bool {
	return len(ref) >= 1 && len(loxoneIdentityPrefix)+len(ref) <= 255 && reExtRef.MatchString(ref)
}

func clipName(s string) string {
	s = strings.TrimSpace(s)
	if utf8.RuneCountInString(s) <= 80 {
		return s
	}
	return strings.TrimSpace(string([]rune(s)[:80]))
}

func loxoneClass(typ string) string {
	t := strings.ToLower(strings.TrimSpace(typ))
	switch {
	case strings.Contains(t, "intercom"):
		return ClassIntercom
	case strings.Contains(t, "camera"):
		return ClassCamera
	case strings.Contains(t, "audiozone"), strings.Contains(t, "audioplayer"), t == "musicserverzone":
		return ClassSpeaker
	case isLoxoneLockType(t):
		return ClassLock
	case isLoxoneAlarmType(t):
		return ClassAlarm
	case isLoxoneSensorType(t):
		return ClassSensor
	case isLoxoneActuatorType(t):
		return ClassActuator
	default:
		return ClassOther
	}
}

func isLoxoneLockType(t string) bool {
	return t == "lock" ||
		t == "access" ||
		t == "accesscontrol" ||
		strings.HasPrefix(t, "lock") ||
		strings.HasSuffix(t, "doorlock") ||
		strings.Contains(t, "nfccodetouch") ||
		strings.Contains(t, "codetouch") ||
		strings.Contains(t, "smartlock")
}

func isLoxoneAlarmType(t string) bool {
	if strings.Contains(t, "clock") {
		return false
	}
	return t == "alarm" ||
		t == "centralalarm" ||
		strings.HasPrefix(t, "smokealarm") ||
		strings.HasPrefix(t, "firealarm") ||
		strings.HasPrefix(t, "wateralarm") ||
		strings.HasPrefix(t, "burglaralarm") ||
		strings.Contains(t, "alarm")
}

func isLoxoneSensorType(t string) bool {
	return strings.HasPrefix(t, "infoonly") ||
		t == "fronius" ||
		t == "meter" ||
		strings.HasSuffix(t, "meter") ||
		strings.HasSuffix(t, "monitor") ||
		strings.HasPrefix(t, "presence") ||
		strings.HasPrefix(t, "weather") ||
		strings.Contains(t, "sensor") ||
		strings.Contains(t, "detector")
}

var (
	loxoneActuatorPrefixes = []string{
		"lightcontroller",
		"centrallight",
		"lightv",
		"colorpicker",
		"dimmer",
		"pushbutton",
		"slider",
		"jalousie",
		"centraljalousie",
		"centralgate",
		"iroomcontroller",
		"intelligentroomcontroller",
		"irc",
		"ventilation",
		"accontrol",
		"heatmix",
		"poolcontroller",
		"sauna",
		"wallbox",
		"irrigation",
		"leftright",
		"updown",
	}
	loxoneActuatorSuffixes = []string{"dimmer", "switch"}
)

func hasAnyPrefix(s string, prefixes []string) bool {
	for _, p := range prefixes {
		if strings.HasPrefix(s, p) {
			return true
		}
	}
	return false
}

func hasAnySuffix(s string, suffixes []string) bool {
	for _, suf := range suffixes {
		if strings.HasSuffix(s, suf) {
			return true
		}
	}
	return false
}

func isLoxoneActuatorType(t string) bool {
	return t == "switch" ||
		t == "gate" ||
		hasAnyPrefix(t, loxoneActuatorPrefixes) ||
		hasAnySuffix(t, loxoneActuatorSuffixes)
}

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

// FetchLoxoneStructure reads /data/LoxAPP3.json from the Miniserver at baseURL
// (https only, without embedded credentials) using HTTP basic auth. It only
// reads. Credentials are never logged and never included in returned errors.
func FetchLoxoneStructure(ctx context.Context, baseURL, user, pass string) ([]byte, error) {
	return FetchLoxoneStructureWith(ctx, nil, baseURL, user, pass)
}

// FetchLoxoneStructureWith is FetchLoxoneStructure with a caller-supplied HTTP
// client, for example one that pins the Miniserver's self-signed certificate.
// A nil client uses a TLS 1.2+ client with a 30 s timeout. Redirects are refused.
func FetchLoxoneStructureWith(ctx context.Context, client *http.Client, baseURL, user, pass string) ([]byte, error) {
	targetURL, err := normalizeLoxoneURL(baseURL)
	if err != nil {
		return nil, err
	}
	c := loxoneFetchClient(client)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, targetURL, nil)
	if err != nil {
		return nil, errors.New("homegraph: build Loxone request")
	}
	req.Header.Set("Accept", "application/json")
	req.SetBasicAuth(user, pass)
	resp, err := c.Do(req)
	if err != nil {
		return nil, errors.New("homegraph: fetch Loxone structure failed")
	}
	defer resp.Body.Close()
	if resp.StatusCode >= http.StatusMultipleChoices && resp.StatusCode < http.StatusBadRequest {
		return nil, fmt.Errorf("%w (status %d)", ErrLoxoneRedirectRefused, resp.StatusCode)
	}
	if resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden {
		return nil, fmt.Errorf("%w (status %d)", ErrLoxoneAuthRejected, resp.StatusCode)
	}
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("homegraph: Loxone structure request returned status %d", resp.StatusCode)
	}
	if resp.ContentLength > MaxLoxoneBytes {
		return nil, ErrLoxoneStructureTooLarge
	}
	b, err := io.ReadAll(io.LimitReader(resp.Body, MaxLoxoneBytes+1))
	if err != nil {
		clear(b)
		return nil, errors.New("homegraph: read Loxone structure failed")
	}
	if len(b) > MaxLoxoneBytes {
		clear(b)
		return nil, ErrLoxoneStructureTooLarge
	}
	return b, nil
}

func normalizeLoxoneURL(baseURL string) (string, error) {
	raw := strings.TrimSpace(baseURL)
	if raw == "" {
		return "", ErrLoxoneInvalidBaseURL
	}
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "https" || u.Host == "" || u.Hostname() == "" || u.Opaque != "" || u.User != nil {
		return "", ErrLoxoneInvalidBaseURL
	}
	if u.RawQuery != "" || u.ForceQuery || u.Fragment != "" {
		return "", ErrLoxoneInvalidBaseURL
	}
	cleanPath := strings.TrimRight(u.Path, "/")
	if !strings.HasSuffix(cleanPath, loxoneStructurePath) {
		cleanPath += loxoneStructurePath
	}
	u.Path = cleanPath
	u.RawPath = ""
	return u.String(), nil
}

func loxoneFetchClient(client *http.Client) http.Client {
	var c http.Client
	if client == nil {
		transport := http.DefaultTransport.(*http.Transport).Clone()
		transport.TLSClientConfig = &tls.Config{MinVersion: tls.VersionTLS12}
		c = http.Client{Timeout: 30 * time.Second, Transport: transport}
	} else {
		c = *client
	}
	c.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	return c
}
