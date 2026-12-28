package homegraph

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"sort"
	"strings"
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
