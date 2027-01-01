package resolvedplan

// Brand projection (StackSpec.brandProjection, #StackBrandProjectionV1).
//
// The projection is a derived, non-authoritative render input compiled from
// the authoritative Stack Identity (kombify Cloud's record when connected,
// else Homelab's local copy). It is never a name store of its own. Every value
// is a closed set, a bounded number or a bounded single-line text; there is no
// URL, raw SVG, CSS or upload field anywhere. The compiler re-validates it
// strictly (unknown keys fail closed) and copies the canonical form into the
// ResolvedPlan, where Tier-2b personalization adapters read it through
// ParseBrandProjection and write it only through the sink escapers below.

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"
)

const (
	// BrandProjectionSourceV2 marks a projection of a stack_identity.v2 record.
	BrandProjectionSourceV2 = "stack_identity.v2"
	// BrandProjectionSourceV1 marks the v1 fallback (name and glow colour only).
	BrandProjectionSourceV1 = "stack_identity.v1"
	// BrandDisplayNameMaxRunes is the Stack Identity name bound.
	BrandDisplayNameMaxRunes = 30
	// DefaultBrandAccentHex is the design package's fallback colour
	// (FAVOURITE_COLORS[0], green) for a v1 identity without a glow colour.
	DefaultBrandAccentHex = "#43a84c"

	brandProjectionSpecPath = "spec.brandProjection"
	brandMarkMonogram       = "monogram"
	brandMarkGenerated      = "generated"
	brandMarkSymbol         = "symbol"
)

// BrandColorAccentHex maps the nine closed Brand favourite colours to their
// canonical 6-digit sRGB legacy_hex (@kombiverselabs/design/stack-identity/v2).
var BrandColorAccentHex = map[string]string{
	"green":  "#43a84c",
	"mint":   "#00ad8a",
	"teal":   "#00a7c4",
	"blue":   "#4390ee",
	"violet": "#877deb",
	"rose":   "#cd63ad",
	"red":    "#e0615c",
	"orange": "#dc692e",
	"yellow": "#bb8500",
}

var (
	brandSymbols = []string{
		"home", "tree", "cat", "cloud", "rocket", "robot", "ghost", "bolt", "mountain",
		"moon", "cube", "layers", "shield", "planet", "leaf", "spark", "wave", "sun",
	}
	brandMonogramShapes     = []string{"squircle", "circle", "square", "hexagon"}
	brandMonogramFills      = []string{"solid", "soft", "outline"}
	brandGeneratedFamilies  = []string{"layers", "orbit", "grid", "facets", "arcs"}
	brandGeneratedHarmonies = []string{"mono", "analog", "duo", "spectrum"}
	brandSymbolForms        = []string{"squircle", "circle", "tile", "drop"}
	brandSymbolMaterials    = []string{"matte", "gradient", "glass", "chrome"}
	brandSymbolHarmonies    = []string{"tonal", "contrast", "spectrum"}
	brandWordmarkFaces      = []string{"nunito", "inter"}
	brandWordmarkCases      = []string{"lower", "as_typed", "upper"}
	brandMarkKeys           = map[string][]string{
		brandMarkMonogram:  {"kind", "letters", "shape", "fill"},
		brandMarkGenerated: {"kind", "seed", "family", "density", "air", "round", "harmony"},
		brandMarkSymbol:    {"kind", "symbol", "form", "material", "harmony"},
	}
	// ErrUnsafeBrandText is returned for text that cannot be made a safe
	// single-line value (invalid UTF-8 or nothing left after normalization).
	ErrUnsafeBrandText = errors.New("brand text is not a safe single-line value")
)

// BrandProjection is the typed, validated projection.
type BrandProjection struct {
	Source      string
	DisplayName string
	AccentHex   string
	// Color and Mark are set exactly for a stack_identity.v2 projection.
	Color string
	Mark  *BrandMark
	// Wordmark is the optional typography of a stack_identity.v2
	// projection; a monogram logo sets its letters in it.
	Wordmark *BrandWordmark
}

// BrandWordmark is the closed wordmark typography a logo needs: the face and
// the letter case. The remaining wordmark fields stay in the authority.
type BrandWordmark struct {
	Face string
	Case string
}

// BrandMark is one closed StackMark; only the fields of Kind are meaningful.
type BrandMark struct {
	Kind     string
	Letters  string
	Shape    string
	Fill     string
	Seed     *int64
	Family   string
	Density  int64
	Air      int64
	Round    int64
	Harmony  string
	Symbol   string
	Form     string
	Material string
}

// buildBrandProjection validates spec.brandProjection and returns its
// canonical ResolvedPlan form, or nil when the spec carries none.
func buildBrandProjection(spec map[string]any) (map[string]any, error) {
	raw, exists, err := optionalObjectField(spec, "spec", "brandProjection")
	if err != nil || !exists {
		return nil, err
	}
	projection, err := parseBrandProjectionObject(raw, brandProjectionSpecPath)
	if err != nil {
		return nil, err
	}
	return projection.Object(), nil
}

// ParseBrandProjection reads the brand projection a ResolvedPlan carries. It
// returns nil when the plan has none (the stack has no Stack Identity yet).
func ParseBrandProjection(plan map[string]any) (*BrandProjection, error) {
	raw, exists, err := optionalObjectField(plan, "resolvedPlan", "brandProjection")
	if err != nil || !exists {
		return nil, err
	}
	return parseBrandProjectionObject(raw, "resolvedPlan.brandProjection")
}

// DecodeBrandProjection reads the canonical JSON of a projection, as a workload
// bundle carries it in its identity setting.
func DecodeBrandProjection(text string) (*BrandProjection, error) {
	var raw map[string]any
	decoder := json.NewDecoder(strings.NewReader(text))
	decoder.UseNumber()
	if err := decoder.Decode(&raw); err != nil {
		return nil, fail(ErrInvalidInput, brandProjectionSpecPath, "brand projection is not JSON: %v", err)
	}
	return parseBrandProjectionObject(raw, brandProjectionSpecPath)
}

func parseBrandProjectionObject(raw map[string]any, path string) (*BrandProjection, error) {
	encoded, err := json.Marshal(raw)
	if err != nil {
		return nil, fail(ErrInvalidInput, path, "brand projection is not JSON: %v", err)
	}
	object, err := brandObject(encoded, path, []string{"source", "displayName", "accentHex"}, "color", "mark", "wordmark")
	if err != nil {
		return nil, err
	}
	out := &BrandProjection{}
	if out.Source, err = object.oneOf(path, "source", []string{BrandProjectionSourceV2, BrandProjectionSourceV1}); err != nil {
		return nil, err
	}
	displayName, err := object.str(path, "displayName")
	if err != nil {
		return nil, err
	}
	normalized, err := NormalizeBrandText(displayName, BrandDisplayNameMaxRunes)
	if err != nil || normalized != displayName {
		return nil, fail(ErrInvalidInput, path+".displayName", "display name must be 1 to %d characters of single-line text without control characters or surrounding space", BrandDisplayNameMaxRunes)
	}
	out.DisplayName = displayName
	if out.AccentHex, err = object.str(path, "accentHex"); err != nil {
		return nil, err
	}
	if !lowerHexColor(out.AccentHex) {
		return nil, fail(ErrInvalidInput, path+".accentHex", "accent must be a lowercase 6-digit sRGB hex colour")
	}
	_, hasColor := object["color"]
	_, hasMark := object["mark"]
	_, hasWordmark := object["wordmark"]
	switch out.Source {
	case BrandProjectionSourceV2:
		if !hasColor || !hasMark {
			return nil, fail(ErrInvalidInput, path, "a stack_identity.v2 projection requires color and mark")
		}
		if out.Color, err = object.oneOf(path, "color", brandColorIDs()); err != nil {
			return nil, err
		}
		if want := BrandColorAccentHex[out.Color]; out.AccentHex != want {
			return nil, fail(ErrInvalidInput, path+".accentHex", "accent %q must be the %s legacy colour %q", out.AccentHex, out.Color, want)
		}
		if out.Mark, err = parseBrandMark(object["mark"], path+".mark"); err != nil {
			return nil, err
		}
		if hasWordmark {
			if out.Wordmark, err = parseBrandWordmark(object["wordmark"], path+".wordmark"); err != nil {
				return nil, err
			}
		}
	case BrandProjectionSourceV1:
		if hasColor || hasMark || hasWordmark {
			return nil, fail(ErrInvalidInput, path, "a stack_identity.v1 fallback projection carries no color, mark or wordmark")
		}
	}
	return out, nil
}

func parseBrandMark(raw json.RawMessage, path string) (*BrandMark, error) {
	var allKeys []string
	for _, keys := range brandMarkKeys {
		allKeys = append(allKeys, keys...)
	}
	probe, err := brandObject(raw, path, []string{"kind"}, allKeys...)
	if err != nil {
		return nil, err
	}
	kind, err := probe.str(path, "kind")
	if err != nil {
		return nil, err
	}
	keys, ok := brandMarkKeys[kind]
	if !ok {
		return nil, fail(ErrInvalidInput, path+".kind", "mark kind %q is not monogram, generated or symbol", kind)
	}
	object, err := brandObject(raw, path, keys)
	if err != nil {
		return nil, err
	}
	mark := &BrandMark{Kind: kind}
	switch kind {
	case brandMarkMonogram:
		letters, err := object.str(path, "letters")
		if err != nil {
			return nil, err
		}
		normalized, err := NormalizeBrandText(letters, 2)
		if err != nil || normalized != letters || strings.ContainsAny(letters, "<>&\"'`") {
			return nil, fail(ErrInvalidInput, path+".letters", "monogram letters must be one or two plain characters")
		}
		mark.Letters = letters
		if mark.Shape, err = object.oneOf(path, "shape", brandMonogramShapes); err != nil {
			return nil, err
		}
		if mark.Fill, err = object.oneOf(path, "fill", brandMonogramFills); err != nil {
			return nil, err
		}
	case brandMarkGenerated:
		if !bytes.Equal(bytes.TrimSpace(object["seed"]), []byte("null")) {
			seed, err := object.integer(path, "seed", 0, 0xffffffff)
			if err != nil {
				return nil, err
			}
			mark.Seed = &seed
		}
		if mark.Family, err = object.oneOf(path, "family", brandGeneratedFamilies); err != nil {
			return nil, err
		}
		if mark.Harmony, err = object.oneOf(path, "harmony", brandGeneratedHarmonies); err != nil {
			return nil, err
		}
		if mark.Density, err = object.integer(path, "density", 1, 5); err != nil {
			return nil, err
		}
		if mark.Air, err = object.integer(path, "air", 0, 100); err != nil {
			return nil, err
		}
		if mark.Round, err = object.integer(path, "round", 0, 100); err != nil {
			return nil, err
		}
	case brandMarkSymbol:
		if mark.Symbol, err = object.oneOf(path, "symbol", brandSymbols); err != nil {
			return nil, err
		}
		if mark.Form, err = object.oneOf(path, "form", brandSymbolForms); err != nil {
			return nil, err
		}
		if mark.Material, err = object.oneOf(path, "material", brandSymbolMaterials); err != nil {
			return nil, err
		}
		if mark.Harmony, err = object.oneOf(path, "harmony", brandSymbolHarmonies); err != nil {
			return nil, err
		}
	}
	return mark, nil
}

func parseBrandWordmark(raw json.RawMessage, path string) (*BrandWordmark, error) {
	object, err := brandObject(raw, path, []string{"face", "case"})
	if err != nil {
		return nil, err
	}
	wordmark := &BrandWordmark{}
	if wordmark.Face, err = object.oneOf(path, "face", brandWordmarkFaces); err != nil {
		return nil, err
	}
	if wordmark.Case, err = object.oneOf(path, "case", brandWordmarkCases); err != nil {
		return nil, err
	}
	return wordmark, nil
}

// Object is the canonical JSON object of the projection.
func (p *BrandProjection) Object() map[string]any {
	object := map[string]any{
		"source":      p.Source,
		"displayName": p.DisplayName,
		"accentHex":   p.AccentHex,
	}
	if p.Source == BrandProjectionSourceV2 {
		object["color"] = p.Color
		object["mark"] = p.Mark.object()
		if p.Wordmark != nil {
			object["wordmark"] = map[string]any{"face": p.Wordmark.Face, "case": p.Wordmark.Case}
		}
	}
	return object
}

func (m *BrandMark) object() map[string]any {
	switch m.Kind {
	case brandMarkMonogram:
		return map[string]any{"kind": m.Kind, "letters": m.Letters, "shape": m.Shape, "fill": m.Fill}
	case brandMarkGenerated:
		var seed any
		if m.Seed != nil {
			seed = *m.Seed
		}
		return map[string]any{"kind": m.Kind, "seed": seed, "family": m.Family, "density": m.Density, "air": m.Air, "round": m.Round, "harmony": m.Harmony}
	default:
		return map[string]any{"kind": m.Kind, "symbol": m.Symbol, "form": m.Form, "material": m.Material, "harmony": m.Harmony}
	}
}

// --- Sink escaping -----------------------------------------------------------
//
// Personalization adapters never write projection text raw. Each sink takes
// the already-validated value through one of these encoders; all of them
// first apply NormalizeBrandText, so a value that bypassed the compiler is
// still reduced to one safe line.

// NormalizeBrandText reduces text to one safe line: invalid UTF-8 is refused;
// control, format (bidi overrides, zero-width), line and paragraph separator
// characters become spaces; whitespace runs collapse; the result is trimmed and
// capped at maxRunes. Nothing left is ErrUnsafeBrandText.
func NormalizeBrandText(raw string, maxRunes int) (string, error) {
	if !utf8.ValidString(raw) {
		return "", ErrUnsafeBrandText
	}
	mapped := strings.Map(func(r rune) rune {
		if unicode.IsControl(r) || unicode.Is(unicode.Cf, r) || unicode.In(r, unicode.Zl, unicode.Zp) {
			return ' '
		}
		return r
	}, raw)
	runes := []rune(strings.Join(strings.FieldsFunc(mapped, unicode.IsSpace), " "))
	if maxRunes > 0 && len(runes) > maxRunes {
		runes = runes[:maxRunes]
	}
	text := strings.TrimSpace(string(runes))
	if text == "" {
		return "", ErrUnsafeBrandText
	}
	return text, nil
}

// EscapeHTML encodes text for an HTML text node or a quoted attribute value
// (Base Hub, TinyAuth). It never produces markup.
func EscapeHTML(raw string) (string, error) {
	text, err := NormalizeBrandText(raw, BrandDisplayNameMaxRunes)
	if err != nil {
		return "", err
	}
	return html.EscapeString(text), nil
}

// EscapeJSON encodes text as one JSON string literal (quotes included), with
// <, > and & escaped so the literal is also safe inside an HTML script block.
func EscapeJSON(raw string) (string, error) {
	text, err := NormalizeBrandText(raw, BrandDisplayNameMaxRunes)
	if err != nil {
		return "", err
	}
	var buffer bytes.Buffer
	encoder := json.NewEncoder(&buffer)
	encoder.SetEscapeHTML(true)
	if err := encoder.Encode(text); err != nil {
		return "", err
	}
	return strings.TrimSuffix(buffer.String(), "\n"), nil
}

// EscapeYAML encodes text as one YAML double-quoted scalar (Homepage
// settings). A JSON string literal is a valid YAML 1.2 double-quoted scalar,
// so the value can never start a mapping, sequence, anchor, tag, alias,
// comment or document marker, and never spans lines.
func EscapeYAML(raw string) (string, error) {
	return EscapeJSON(raw)
}

// CSSColor returns the accent as a CSS colour. Only a lowercase 6-digit hex
// colour is ever returned, so no CSS declaration, url() or expression can be
// injected through it.
func (p *BrandProjection) CSSColor() (string, error) {
	if p == nil || !lowerHexColor(p.AccentHex) {
		return "", fmt.Errorf("brand accent is not a 6-digit hex colour")
	}
	return p.AccentHex, nil
}

// HTMLDisplayName, JSONDisplayName and YAMLDisplayName are the display name
// for the respective sink.
func (p *BrandProjection) HTMLDisplayName() (string, error) { return EscapeHTML(p.DisplayName) }
func (p *BrandProjection) JSONDisplayName() (string, error) { return EscapeJSON(p.DisplayName) }
func (p *BrandProjection) YAMLDisplayName() (string, error) { return EscapeYAML(p.DisplayName) }

// --- strict object decoding --------------------------------------------------

type brandFields map[string]json.RawMessage

func brandObject(raw []byte, path string, required []string, optional ...string) (brandFields, error) {
	var object brandFields
	decoder := json.NewDecoder(bytes.NewReader(raw))
	if err := decoder.Decode(&object); err != nil || object == nil {
		return nil, fail(ErrInvalidInput, path, "must be an object")
	}
	for key := range object {
		if !slices.Contains(required, key) && !slices.Contains(optional, key) {
			return nil, fail(ErrInvalidInput, path+"."+key, "field is not allowed: a brand projection has no URL, SVG, CSS or free-form field")
		}
	}
	for _, key := range required {
		if _, ok := object[key]; !ok {
			return nil, fail(ErrInvalidInput, path+"."+key, "required field is missing")
		}
	}
	return object, nil
}

func (o brandFields) str(path, key string) (string, error) {
	var value string
	raw := o[key]
	if len(raw) == 0 || bytes.Equal(bytes.TrimSpace(raw), []byte("null")) || json.Unmarshal(raw, &value) != nil {
		return "", fail(ErrInvalidInput, path+"."+key, "must be a string")
	}
	return value, nil
}

func (o brandFields) oneOf(path, key string, allowed []string) (string, error) {
	value, err := o.str(path, key)
	if err != nil {
		return "", err
	}
	if !slices.Contains(allowed, value) {
		return "", fail(ErrInvalidInput, path+"."+key, "%q is not one of %s", value, strings.Join(allowed, ", "))
	}
	return value, nil
}

func (o brandFields) integer(path, key string, minimum, maximum int64) (int64, error) {
	var number json.Number
	decoder := json.NewDecoder(bytes.NewReader(o[key]))
	decoder.UseNumber()
	if err := decoder.Decode(&number); err != nil {
		return 0, fail(ErrInvalidInput, path+"."+key, "must be an integer")
	}
	value, err := number.Int64()
	if err != nil || strings.ContainsAny(number.String(), ".eE") || value < minimum || value > maximum {
		return 0, fail(ErrInvalidInput, path+"."+key, "must be an integer from %d to %d", minimum, maximum)
	}
	return value, nil
}

func lowerHexColor(value string) bool {
	if len(value) != 7 || value[0] != '#' {
		return false
	}
	for _, r := range value[1:] {
		if !(r >= '0' && r <= '9') && !(r >= 'a' && r <= 'f') {
			return false
		}
	}
	return true
}

func brandColorIDs() []string {
	ids := make([]string, 0, len(BrandColorAccentHex))
	for id := range BrandColorAccentHex {
		ids = append(ids, id)
	}
	slices.Sort(ids)
	return ids
}
