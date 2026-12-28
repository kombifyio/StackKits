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

// MaxLoxoneBytes caps the fetched LoxAPP3.json structure.
const MaxLoxoneBytes = 16 << 20

const (
	loxoneStructurePath = "/data/LoxAPP3.json"
	maxLoxoneSubDepth   = 8
	// maxLoxoneDeviceRef bounds a control ref, so that "loxone:"+ref stays an
	// identity ref of at most 255 bytes.
	maxLoxoneDeviceRef = 248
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

// LoxoneCounts is what the read-only observation of LoxAPP3.json reports: the
// named rooms and the named controls including their subControls.
type LoxoneCounts struct {
	Rooms    int
	Controls int
}

type loxRoom struct {
	UUID string `json:"uuid"`
	Name string `json:"name"`
}

type loxControl struct {
	Name        string                `json:"name"`
	UUIDAction  string                `json:"uuidAction"`
	SubControls map[string]loxControl `json:"subControls"`
}

type loxStructure struct {
	Rooms    map[string]loxRoom    `json:"rooms"`
	Controls map[string]loxControl `json:"controls"`
}

// ParseLoxoneStructure reads the bytes of LoxAPP3.json and counts its rooms and
// controls. UTF-8 BOM prefixes are stripped and trailing JSON tokens are
// rejected.
func ParseLoxoneStructure(data []byte) (LoxoneCounts, error) {
	if len(data) > MaxLoxoneBytes {
		return LoxoneCounts{}, ErrLoxoneStructureTooLarge
	}
	trimmed := bytes.TrimPrefix(data, utf8BOM)
	var s loxStructure
	dec := json.NewDecoder(bytes.NewReader(trimmed))
	if err := dec.Decode(&s); err != nil {
		return LoxoneCounts{}, fmt.Errorf("homegraph: decode Loxone structure: %w", err)
	}
	var trailing any
	if err := dec.Decode(&trailing); !errors.Is(err, io.EOF) {
		return LoxoneCounts{}, errors.New("homegraph: trailing data in Loxone structure")
	}
	if s.Rooms == nil && s.Controls == nil {
		return LoxoneCounts{}, errors.New("homegraph: not a Loxone structure file (no rooms and no controls)")
	}
	return LoxoneCounts{Rooms: countLoxoneRooms(s.Rooms), Controls: countLoxoneControls(s.Controls)}, nil
}

func countLoxoneRooms(raw map[string]loxRoom) int {
	seenRef := make(map[string]bool, len(raw))
	for key, r := range raw {
		ref := strings.TrimSpace(r.UUID)
		if ref == "" {
			ref = strings.TrimSpace(key)
		}
		if strings.TrimSpace(r.Name) != "" && validLoxoneRoomRef(ref) {
			seenRef[ref] = true
		}
	}
	return len(seenRef)
}

func countLoxoneControls(raw map[string]loxControl) int {
	seenRef := make(map[string]bool, len(raw))
	parents := make([]string, 0, len(raw))
	children := make([]map[string]loxControl, 0, len(raw))
	for _, key := range sortedMapKeys(raw) {
		c := raw[key]
		if strings.TrimSpace(c.Name) == "" {
			continue
		}
		ref := strings.TrimSpace(c.UUIDAction)
		if ref == "" {
			ref = strings.TrimSpace(key)
		}
		if !validLoxoneDeviceRef(ref) || seenRef[ref] {
			continue
		}
		seenRef[ref] = true
		parents = append(parents, ref)
		children = append(children, c.SubControls)
	}
	// Real action IDs take precedence over derived child IDs, regardless
	// of the order of the controls in a Miniserver export.
	for i, subs := range children {
		countLoxoneSubControls(parents[i], subs, seenRef, 1)
	}
	return len(seenRef)
}

func countLoxoneSubControls(parentRef string, subs map[string]loxControl, seenRef map[string]bool, depth int) {
	if depth > maxLoxoneSubDepth {
		return
	}
	for _, key := range sortedMapKeys(subs) {
		sc := subs[key]
		if strings.TrimSpace(sc.Name) == "" {
			continue
		}
		ref, ok := normalizeLoxoneSubRef(parentRef, sc.UUIDAction, key)
		if !ok || seenRef[ref] {
			continue
		}
		seenRef[ref] = true
		countLoxoneSubControls(ref, sc.SubControls, seenRef, depth+1)
	}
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
	return len(ref) >= 1 && len(ref) <= maxLoxoneDeviceRef && reExtRef.MatchString(ref)
}

func clipName(s string) string {
	s = strings.TrimSpace(s)
	if utf8.RuneCountInString(s) <= 80 {
		return s
	}
	return strings.TrimSpace(string([]rune(s)[:80]))
}
