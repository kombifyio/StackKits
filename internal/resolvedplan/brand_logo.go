package resolvedplan

// Stack Identity logo (BrandProjection.LogoSVG).
//
// The logo is the mark of a stack_identity.v2 projection as a standalone SVG
// file, rendered on the node from the closed projection only: no URL, path,
// colour, CSS or upload reaches it, and the only text a person chose (the one
// or two monogram letters) is escaped. It is byte-for-byte the file kombify
// Cloud serves at /api/v1/stack-identity/logo.svg (renderer "1"), which is
// the light appearance of the StackIdentityMark component translated to SVG:
//   - generated: the layers of the design package's generatedMarkLayers
//     (@kombiverselabs/design/stack-identity/v2), ported below, with the
//     OKLCH tones resolved to sRGB;
//   - monogram: monogramShapePath in its fill style and the letters as text in
//     the wordmark face (needs the projection's wordmark; without it there is
//     no file);
//   - symbol: the form, the material ground and the symbol's stroke path.
//
// The renderer is pure Go and deterministic: the same projection yields the
// same bytes, so personalization readback can re-render and compare. Every
// product that feeds an addition or subtraction here and in brand_logo_math.go
// is wrapped in an explicit float64 conversion: Go may fuse x*y+z into one
// FMA instruction on arm64 (and other FMA targets), which skips the rounding
// JavaScript performs, and an explicit conversion forces that rounding (Go
// spec, "Arithmetic operators"). Keep it on every new product.

import (
	"errors"
	"fmt"
	"math"
	"slices"
	"strconv"
	"strings"
	"unicode/utf16"
	"unicode/utf8"

	"golang.org/x/text/cases"
	"golang.org/x/text/language"
)

const (
	// BrandLogoRenderer names the artwork version; it is Cloud's
	// STACK_IDENTITY_LOGO_RENDERER for the same bytes.
	BrandLogoRenderer = "1"
	// BrandLogoFileName is the managed file name of the logo.
	BrandLogoFileName = "logo.svg"
	// BrandLogoMediaType is the logo's media type.
	BrandLogoMediaType = "image/svg+xml"

	brandLogoSize         = 512
	brandDefaultName      = "My Homelab"
	brandChromeWedgeCount = 180
	brandMaxPathDataSize  = 16384
)

// ErrNoBrandLogo is returned when a projection has no logo file: a
// stack_identity.v1 fallback (no mark), or a monogram without the wordmark
// typography its letters are set in.
var ErrNoBrandLogo = errors.New("brand projection has no logo")

// brandColorHue is FAVOURITE_COLORS[].hue: the only colour input a mark has.
var brandColorHue = map[string]float64{
	"green": 145, "mint": 175, "teal": 210, "blue": 255, "violet": 285,
	"rose": 340, "red": 25, "orange": 45, "yellow": 85,
}

// brandSymbolPaths is SYMBOLS[].path: stroke paths on a 24 unit grid.
var brandSymbolPaths = map[string]string{
	"home":     "M3 10.5 12 3l9 7.5M5 9v12h5v-7h4v7h5V9",
	"tree":     "M12 3 6 10h3l-5 7h16l-5-7h3L12 3ZM12 17v4M9 21h6",
	"cat":      "M5 11V4l5 3a9 9 0 0 1 4 0l5-3v7a7 7 0 0 1-14 0ZM9 11h.01M15 11h.01M11 14h2l-1 1-1-1Z",
	"cloud":    "M7 18.5a4.5 4.5 0 0 1-.6-8.96A6 6 0 0 1 18 10.5a4 4 0 0 1-.5 8H7Z",
	"rocket":   "M12 2.5c3 2.2 4.5 5.4 4.5 9.2V16h-9v-4.3c0-3.8 1.5-7 4.5-9.2ZM7.5 13l-3 3.5V19h3M16.5 13l3 3.5V19h-3M10 19.5c.4 1 1.1 1.7 2 2 .9-.3 1.6-1 2-2M10.4 9.5a1.6 1.6 0 1 0 3.2 0a1.6 1.6 0 1 0-3.2 0",
	"robot":    "M6 8h12a2 2 0 0 1 2 2v7a2 2 0 0 1-2 2H6a2 2 0 0 1-2-2v-7a2 2 0 0 1 2-2ZM12 8V4.5M12 4.5h.01M9 13v1.5M15 13v1.5M2 13v2M22 13v2",
	"ghost":    "M5 21V10a7 7 0 0 1 14 0v11l-2.3-2-2.4 2-2.3-2-2.3 2-2.4-2L5 21ZM9.5 10.5h.01M14.5 10.5h.01",
	"bolt":     "M13 2 4.5 13.5H11L10 22l8.5-11.5H12L13 2Z",
	"mountain": "M2.5 19.5 9 7.5l4 7 2.5-3.5 6 8.5h-19Z",
	"moon":     "M20 14.5A8.5 8.5 0 1 1 9.5 4a7 7 0 0 0 10.5 10.5Z",
	"cube":     "M12 2.5 20.5 7v10L12 21.5 3.5 17V7L12 2.5ZM3.5 7 12 11.5 20.5 7M12 11.5v10",
	"layers":   "M12 3 3 7.5l9 4.5 9-4.5L12 3ZM3 12l9 4.5 9-4.5M3 16.5 12 21l9-4.5",
	"shield":   "M12 2.5 4.5 5.5v6c0 4.8 3.2 8.4 7.5 10 4.3-1.6 7.5-5.2 7.5-10v-6L12 2.5Z",
	"planet":   "M7.5 12a4.5 4.5 0 1 0 9 0a4.5 4.5 0 1 0-9 0M3 14.5a9.35 3.2 -15.5 1 0 18-5a9.35 3.2 -15.5 1 0-18 5Z",
	"leaf":     "M5 19c0-8 5-13.5 14.5-14.5C19 14 13.5 19 5 19ZM5 19l7.5-7.5",
	"spark":    "M12 4c.6 4.6 3.4 7.4 8 8-4.6.6-7.4 3.4-8 8-.6-4.6-3.4-7.4-8-8 4.6-.6 7.4-3.4 8-8Z",
	"wave":     "M2.5 9c2.4-2.6 4.7-2.6 7 0s4.6 2.6 7 0 4.2-2.4 5-1.4M2.5 15c2.4-2.6 4.7-2.6 7 0s4.6 2.6 7 0 4.2-2.4 5-1.4",
	"sun":      "M8 12a4 4 0 1 0 8 0a4 4 0 1 0-8 0M12 2.5v2.5M12 19v2.5M2.5 12H5M19 12h2.5M5.3 5.3 7 7M17 17l1.7 1.7M18.7 5.3 17 7M7 17l-1.7 1.7",
}

// brandSymbolHarmonyOffsets is SYMBOL_HARMONY_OFFSETS: the hue offsets of the
// second and third emblem colour.
var brandSymbolHarmonyOffsets = map[string][2]float64{
	"tonal":    {18, -18},
	"contrast": {60, -70},
	"spectrum": {115, -110},
}

// brandSymbolFormRadii is the component's border-radius per form, in percent
// of the edge: top left, top right, bottom right, bottom left.
var brandSymbolFormRadii = map[string][4]int{
	"squircle": {28, 28, 28, 28},
	"circle":   {50, 50, 50, 50},
	"tile":     {16, 16, 16, 16},
	"drop":     {50, 50, 50, 14},
}

// brandFamilySalt is FAMILY_SALT: separates the random streams of the families.
var brandFamilySalt = map[string]uint32{
	"layers": 0x8fb7915f,
	"orbit":  0xeb3c9f4f,
	"grid":   0xaf871a91,
	"facets": 0xce697851,
	"arcs":   0xd5d70dac,
}

// brandLetterFaces are the font stacks of the component's two faces.
var brandLetterFaces = map[string]struct {
	family string
	weight int
}{
	"inter":  {"'Inter Variable', Inter, system-ui, sans-serif", 800},
	"nunito": {"'Nunito Sans Variable', 'Nunito Sans', system-ui, sans-serif", 900},
}

// brandMonogramPaths is MONOGRAM_PATHS: monogram containers on the 100 unit square.
var brandMonogramPaths = map[string]string{
	"squircle": "M50 4C82 4 96 18 96 50S82 96 50 96 4 82 4 50 18 4 50 4Z",
	"circle":   "M50 4a46 46 0 1 0 0 92a46 46 0 1 0 0-92Z",
	"square":   "M18 6h64a12 12 0 0 1 12 12v64a12 12 0 0 1-12 12H18a12 12 0 0 1-12-12V18a12 12 0 0 1 12-12Z",
	"hexagon":  brandRoundedPolygon([][2]float64{{50, 3}, {90.7, 26.5}, {90.7, 73.5}, {50, 97}, {9.3, 73.5}, {9.3, 26.5}}, 9),
}

// LogoSVG renders the projection's mark as a 512 by 512 SVG document on a
// 100 unit view box, transparent around the mark and without the name. It
// returns ErrNoBrandLogo when the projection has no logo file.
func (p *BrandProjection) LogoSVG() ([]byte, error) {
	if p == nil || p.Mark == nil {
		return nil, ErrNoBrandLogo
	}
	hue, ok := brandColorHue[p.Color]
	if !ok {
		return nil, fmt.Errorf("brand logo: colour %q is not a Brand favourite colour", p.Color)
	}
	var elements []string
	var err error
	switch p.Mark.Kind {
	case brandMarkGenerated:
		elements, err = brandGeneratedArtwork(p.Mark, p.DisplayName, hue)
	case brandMarkMonogram:
		if p.Wordmark == nil {
			return nil, ErrNoBrandLogo
		}
		elements, err = brandMonogramArtwork(p.Mark, p.Wordmark, hue)
	case brandMarkSymbol:
		elements, err = brandSymbolArtwork(p.Mark, hue)
	default:
		err = fmt.Errorf("brand logo: mark kind %q is not monogram, generated or symbol", p.Mark.Kind)
	}
	if err != nil {
		return nil, err
	}
	var out strings.Builder
	fmt.Fprintf(&out, `<svg xmlns="http://www.w3.org/2000/svg" width="%d" height="%d" viewBox="0 0 100 100">`, brandLogoSize, brandLogoSize)
	for _, element := range elements {
		out.WriteString(element)
	}
	out.WriteString("</svg>\n")
	return []byte(out.String()), nil
}

// --- artwork -----------------------------------------------------------------

func brandGeneratedArtwork(mark *BrandMark, name string, hue float64) ([]string, error) {
	layers, err := brandGeneratedMarkLayers(mark, name, hue)
	if err != nil {
		return nil, err
	}
	paths := make([]string, 0, len(layers))
	for _, layer := range layers {
		if !brandPathData(layer.d) {
			return nil, errors.New("brand logo: unexpected generated artwork")
		}
		if layer.stroke == nil {
			paths = append(paths, fmt.Sprintf(`<path d="%s" fill="%s"/>`, layer.d, layer.fill.hex()))
			continue
		}
		if layer.strokeWidth <= 0 || layer.strokeWidth > 100 || (layer.lineCap != "butt" && layer.lineCap != "round") {
			return nil, errors.New("brand logo: unexpected generated stroke")
		}
		fill := "none"
		if layer.fill != nil {
			fill = layer.fill.hex()
		}
		paths = append(paths, fmt.Sprintf(`<path d="%s" fill="%s" stroke="%s" stroke-width="%s" stroke-linecap="%s"/>`,
			layer.d, fill, layer.stroke.hex(), jsNumber(layer.strokeWidth), layer.lineCap))
	}
	if len(paths) == 0 {
		return nil, errors.New("brand logo: generated mark has no layers")
	}
	return paths, nil
}

func brandMonogramArtwork(mark *BrandMark, wordmark *BrandWordmark, hue float64) ([]string, error) {
	shapePath, ok := brandMonogramPaths[mark.Shape]
	if !ok || !brandPathData(shapePath) {
		return nil, fmt.Errorf("brand logo: monogram shape %q has no path", mark.Shape)
	}
	accent := oklchHex(0.55, 0.16, hue)
	var shape string
	switch mark.Fill {
	case "outline":
		shape = fmt.Sprintf(`<path d="%s" fill="none" stroke="%s" stroke-width="5" stroke-linejoin="round"/>`, shapePath, accent)
	case "soft":
		shape = fmt.Sprintf(`<path d="%s" fill="%s" fill-opacity="0.14"/>`, shapePath, accent)
	case "solid":
		shape = fmt.Sprintf(`<path d="%s" fill="%s"/>`, shapePath, accent)
	default:
		return nil, fmt.Errorf("brand logo: monogram fill %q is not solid, soft or outline", mark.Fill)
	}

	raw := firstRunes(mark.Letters, 2)
	if raw == "" || !utf8.ValidString(raw) || strings.ContainsFunc(raw, notXMLText) {
		return nil, errors.New("brand logo: monogram letters are not XML text")
	}
	var cased string
	if wordmark.Case == "lower" {
		cased = cases.Lower(language.Und).String(raw)
	} else {
		cased = cases.Upper(language.Und).String(raw)
	}
	letters := strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;").Replace(cased)
	size := 52.0
	if utf8.RuneCountInString(raw) > 1 {
		size = 40
	}
	face, ok := brandLetterFaces[wordmark.Face]
	if !ok {
		face = brandLetterFaces["inter"]
	}
	var color string
	switch mark.Fill {
	case "solid":
		color = oklchHex(0.99, 0, 0)
	case "soft":
		color = accent
	default:
		color = oklchHex(0.1572, 0.0039, 229.1)
	}
	text := fmt.Sprintf(`<text x="50" y="50" text-anchor="middle" dominant-baseline="central" font-family="%s" font-weight="%d" font-size="%s" letter-spacing="%s" fill="%s">%s</text>`,
		face.family, face.weight, jsNumber(size), jsNumber(jsRound(float64(-0.03*size)*100)/100), color, letters)
	return []string{shape, text}, nil
}

func brandSymbolArtwork(mark *BrandMark, hue float64) ([]string, error) {
	symbol, okSymbol := brandSymbolPaths[mark.Symbol]
	radii, okForm := brandSymbolFormRadii[mark.Form]
	offsets, okHarmony := brandSymbolHarmonyOffsets[mark.Harmony]
	if !okSymbol || !okForm || !okHarmony || !brandPathData(symbol) {
		return nil, errors.New("brand logo: unexpected symbol artwork")
	}
	hue2 := hue + offsets[0]
	hue3 := hue + offsets[1]
	form := brandRoundedSquare(radii)

	defs := []string{fmt.Sprintf(`<clipPath id="form"><path d="%s"/></clipPath>`, form)}
	var ground []string
	var ink string
	switch mark.Material {
	case "gradient":
		// CSS paints the first background layer on top.
		low := oklchHex(0.4, 0.19, hue3)
		high := oklchHex(0.8, 0.14, hue2)
		defs = append(defs,
			fmt.Sprintf(`<radialGradient id="glow-low" gradientUnits="userSpaceOnUse" cx="88" cy="92" r="120"><stop offset="0" stop-color="%s"/><stop offset="0.6" stop-color="%s" stop-opacity="0"/></radialGradient>`, low, low),
			fmt.Sprintf(`<radialGradient id="glow-high" gradientUnits="userSpaceOnUse" cx="18" cy="12" r="120"><stop offset="0" stop-color="%s"/><stop offset="0.55" stop-color="%s" stop-opacity="0"/></radialGradient>`, high, high),
		)
		ground = append(ground,
			fmt.Sprintf(`<path d="%s" fill="%s"/>`, form, oklchHex(0.55, 0.19, hue)),
			fmt.Sprintf(`<path d="%s" fill="url(#glow-low)"/>`, form),
			fmt.Sprintf(`<path d="%s" fill="url(#glow-high)"/>`, form),
		)
		ink = oklchHex(0.99, 0, 0)
	case "matte":
		ground = append(ground, fmt.Sprintf(`<path d="%s" fill="%s"/>`, form, oklchHex(0.74, 0.15, hue)))
		ink = oklchHex(0.16, 0.04, hue)
	case "glass":
		// linear-gradient(145deg) over a translucent tone, inside a hairline border.
		defs = append(defs, `<linearGradient id="sheen" gradientUnits="userSpaceOnUse" x1="10.05" y1="-7.05" x2="89.95" y2="107.05"><stop offset="0" stop-color="#ffffff" stop-opacity="0.2"/><stop offset="1" stop-color="#ffffff" stop-opacity="0.04"/></linearGradient>`)
		ground = append(ground,
			fmt.Sprintf(`<path d="%s" fill="%s" fill-opacity="0.3"/>`, form, oklchHex(0.7, 0.15, hue)),
			fmt.Sprintf(`<path d="%s" fill="url(#sheen)"/>`, form),
			fmt.Sprintf(`<path d="%s" fill="none" stroke="#000000" stroke-opacity="0.1" stroke-width="0.8" clip-path="url(#form)"/>`, form),
		)
		ink = oklchHex(0.4, 0.15, hue)
	case "chrome":
		ground = append(ground, `<g clip-path="url(#form)">`+strings.Join(brandChromeWedges(hue, hue2, hue3), "")+`</g>`)
		ink = oklchHex(0.2, 0.03, hue)
	default:
		return nil, fmt.Errorf("brand logo: symbol material %q is not matte, gradient, glass or chrome", mark.Material)
	}
	// The symbol takes 56% of the edge, centred, stroked at 1.7 of its 24 unit grid.
	scale := jsRound(float64(56.0/brandFloat(24))*10000) / 10000
	elements := []string{"<defs>" + strings.Join(defs, "") + "</defs>"}
	elements = append(elements, ground...)
	elements = append(elements, fmt.Sprintf(`<path d="%s" transform="translate(22 22) scale(%s)" fill="none" stroke="%s" stroke-width="1.7" stroke-linecap="round" stroke-linejoin="round"/>`,
		symbol, jsNumber(scale), ink))
	return elements, nil
}

// brandRoundedSquare is a rounded square on the 100 unit grid with one radius
// per corner (top left, top right, bottom right, bottom left).
func brandRoundedSquare(radii [4]int) string {
	tl, tr, br, bl := radii[0], radii[1], radii[2], radii[3]
	var out strings.Builder
	fmt.Fprintf(&out, "M%d 0H%d", tl, 100-tr)
	if tr != 0 {
		fmt.Fprintf(&out, "A%d %d 0 0 1 100 %d", tr, tr, tr)
	}
	fmt.Fprintf(&out, "V%d", 100-br)
	if br != 0 {
		fmt.Fprintf(&out, "A%d %d 0 0 1 %d 100", br, br, 100-br)
	}
	fmt.Fprintf(&out, "H%d", bl)
	if bl != 0 {
		fmt.Fprintf(&out, "A%d %d 0 0 1 0 %d", bl, bl, 100-bl)
	}
	fmt.Fprintf(&out, "V%d", tl)
	if tl != 0 {
		fmt.Fprintf(&out, "A%d %d 0 0 1 %d 0", tl, tl, tl)
	}
	out.WriteString("Z")
	return out.String()
}

// brandChromeWedges draws conic-gradient(from 215deg, ...) as wedges around
// the centre, each in the OKLab mix at its middle angle (CSS interpolates
// gradients of OKLCH stops in OKLab); a thin stroke in the wedge's own tone
// closes the anti-aliased seams between them.
func brandChromeWedges(hue, hue2, hue3 float64) []string {
	stops := [][3]float64{
		oklchToOklab(0.95, 0.02, hue),
		oklchToOklab(0.58, 0.04, hue),
		oklchToOklab(0.9, 0.03, hue2),
		oklchToOklab(0.45, 0.04, hue),
		oklchToOklab(0.84, 0.04, hue3),
		oklchToOklab(0.95, 0.02, hue),
	}
	step := brandFloat(360) / brandChromeWedgeCount
	point := func(degrees float64) string {
		// CSS angles start at the top and turn clockwise.
		radians := float64((215+degrees)*math.Pi) / 180
		x := 50 + float64(75*jsSin(radians))
		y := 50 - float64(75*jsCos(radians))
		return jsNumber(brandFix(x)) + " " + jsNumber(brandFix(y))
	}
	wedges := make([]string, 0, brandChromeWedgeCount)
	for index := range brandChromeWedgeCount {
		position := float64(float64((float64(index)+0.5)/brandChromeWedgeCount) * float64(len(stops)-1))
		lower := min(len(stops)-2, int(math.Floor(position)))
		t := position - float64(lower)
		from, to := stops[lower], stops[lower+1]
		mix := [3]float64{
			from[0] + float64((to[0]-from[0])*t),
			from[1] + float64((to[1]-from[1])*t),
			from[2] + float64((to[2]-from[2])*t),
		}
		hex := oklabHex(mix)
		wedges = append(wedges, fmt.Sprintf(`<path d="M50 50L%sL%sZ" fill="%s" stroke="%s" stroke-width="0.35" stroke-linejoin="round"/>`,
			point(float64(float64(index)*step)), point(float64(float64(index+1)*step)), hex, hex))
	}
	return wedges
}

// --- generated mark geometry (generatedMarkLayers) ------------------------------

// brandTone is one OKLCH tone as the design package writes it: every
// component already rounded to two decimals.
type brandTone struct{ l, c, h float64 }

func (t *brandTone) hex() string { return oklchHex(t.l, t.c, t.h) }

type brandLayer struct {
	d           string
	fill        *brandTone
	stroke      *brandTone
	strokeWidth float64
	lineCap     string
}

type brandGenes struct{ density, air, round float64 }

type brandToneScale func(tone float64, accent bool) *brandTone

func brandGeneratedMarkLayers(mark *BrandMark, name string, hue float64) ([]brandLayer, error) {
	salt, ok := brandFamilySalt[mark.Family]
	if !ok {
		return nil, fmt.Errorf("brand logo: generated family %q is unknown", mark.Family)
	}
	var seed uint32
	if mark.Seed == nil {
		seed = brandHashStackName(name)
	} else {
		if *mark.Seed < 0 || *mark.Seed > math.MaxUint32 {
			return nil, errors.New("brand logo: generated seed is out of range")
		}
		seed = uint32(*mark.Seed)
	}
	if mark.Density < 1 || mark.Density > 5 || mark.Air < 0 || mark.Air > 100 || mark.Round < 0 || mark.Round > 100 ||
		!slices.Contains(brandGeneratedHarmonies, mark.Harmony) {
		return nil, errors.New("brand logo: generated genes are out of range")
	}
	random := brandRandomStream(seed ^ salt)
	genes := brandGenes{density: float64(mark.Density), air: float64(mark.Air), round: float64(mark.Round)}
	tone := brandToneScaleFor(hue, mark.Harmony)
	switch mark.Family {
	case "layers":
		return brandLayersFamily(random, genes, tone), nil
	case "orbit":
		return brandOrbitFamily(random, genes, tone), nil
	case "grid":
		return brandGridFamily(random, genes, tone), nil
	case "facets":
		return brandFacetsFamily(random, genes, tone), nil
	default:
		return brandArcsFamily(random, genes, tone), nil
	}
}

// brandRandomStream is the design package's randomStream (mulberry32).
func brandRandomStream(seed uint32) func() float64 {
	state := seed
	return func() float64 {
		state += 0x6d2b79f5
		mixed := state
		mixed = (mixed ^ (mixed >> 15)) * (mixed | 1)
		mixed ^= mixed + (mixed^(mixed>>7))*(mixed|61)
		return float64(mixed^(mixed>>14)) / 4294967296
	}
}

// brandHashStackName is hashStackName: FNV-1a over the UTF-16 code units of
// the lower-cased display name.
func brandHashStackName(name string) uint32 {
	text := cases.Lower(language.Und).String(brandDisplayStackName(name))
	hash := uint32(2166136261)
	for _, unit := range utf16.Encode([]rune(text)) {
		hash ^= uint32(unit)
		hash *= 16777619
	}
	return hash
}

// brandDisplayStackName is displayStackName: whitespace runs collapse to one
// space (JavaScript's \s), the text is trimmed and capped at 30 code points,
// and an empty name becomes the default.
func brandDisplayStackName(name string) string {
	fields := strings.FieldsFunc(name, jsWhitespace)
	runes := []rune(strings.Join(fields, " "))
	if len(runes) > BrandDisplayNameMaxRunes {
		runes = runes[:BrandDisplayNameMaxRunes]
	}
	cleaned := strings.TrimFunc(string(runes), jsWhitespace)
	if cleaned == "" {
		return brandDefaultName
	}
	return cleaned
}

func jsWhitespace(r rune) bool {
	switch r {
	case '\t', '\n', '\v', '\f', '\r', ' ', 0xa0, 0x1680, 0x2028, 0x2029, 0x202f, 0x205f, 0x3000, 0xfeff:
		return true
	}
	return r >= 0x2000 && r <= 0x200a
}

// brandToneScaleFor is toneScale: tone 0 is the lightest, 1 the darkest.
func brandToneScaleFor(hue float64, harmony string) brandToneScale {
	return func(tone float64, accent bool) *brandTone {
		h := hue
		lightness := 0.86 - float64(0.42*tone)
		chroma := 0.09 + float64(0.08*jsSin(float64(math.Pi*math.Min(1, float64(tone*1.1)))))
		switch {
		case harmony == "analog":
			h = hue + 42 - float64(74*tone)
		case harmony == "spectrum":
			h = hue + 105 - float64(170*tone)
			lightness = 0.8 - float64(0.22*tone)
			chroma = 0.15
		case harmony == "duo" && accent:
			h = hue + 180
			lightness = 0.76
			chroma = 0.16
		}
		return &brandTone{l: brandFix(lightness), c: brandFix(chroma), h: brandFix(math.Mod(math.Mod(h, 360)+360, 360))}
	}
}

func brandFilled(d string, fill *brandTone) brandLayer {
	return brandLayer{d: d, fill: fill, lineCap: "butt"}
}

func brandGrouped(paths [4]string, fills [4]*brandTone) []brandLayer {
	layers := make([]brandLayer, 0, len(paths))
	for index, d := range paths {
		if d != "" {
			layers = append(layers, brandFilled(d, fills[index]))
		}
	}
	return layers
}

func brandLayersFamily(random func() float64, genes brandGenes, tone brandToneScale) []brandLayer {
	count := min(5, int(genes.density)+1)
	gap := 7 + float64(genes.air*0.09)
	half := brandFloat(38)
	profile := int(math.Floor(random() * 4))
	total := float64(float64(count-1)*gap) + half
	if total > 86 {
		gap *= 86 / total
		half *= 86 / total
	}
	accentAt := int(math.Floor(random() * float64(count)))
	out := make([]brandLayer, 0, count)
	for index := range count {
		position := 0.0
		if count > 1 {
			position = float64(index) / float64(count-1)
		}
		scale := 1.0
		switch profile {
		case 1:
			scale = 1 - float64(0.42*position)
		case 2:
			scale = 0.58 + float64(0.42*position)
		case 3:
			scale = 0.6 + float64(0.4*(1-math.Abs(float64(2*position)-1)))
		}
		a := float64(half * scale)
		b := float64(a * 0.5)
		cy := 50 + float64((float64(float64(count-1)/2)-float64(index))*gap)
		polygon := brandRoundedPolygon([][2]float64{{50, cy - b}, {50 + a, cy}, {50, cy + b}, {50 - a, cy}}, float64(float64(genes.round/100)*b)*0.95)
		out = append(out, brandFilled(polygon, tone(0.95-float64(0.9*position), index == accentAt)))
	}
	return out
}

func brandOrbitFamily(random func() float64, genes brandGenes, tone brandToneScale) []brandLayer {
	count := min(5, int(genes.density)+1)
	outer := brandFloat(41)
	inner := brandFloat(15)
	if count > 3 {
		inner = 11
	}
	band := (outer - inner) / float64(max(1, count-1))
	strokeWidth := math.Max(2.2, band*(0.74-float64(genes.air*0.0042)))
	lineCap := "butt"
	if genes.round >= 40 {
		lineCap = "round"
	}
	inverted := random() < 0.5
	accentAt := int(math.Floor(random() * float64(count)))
	out := make([]brandLayer, 0, count+1)
	for index := range count {
		r := inner + float64(band*float64(index))
		position := 0.0
		if count > 1 {
			position = float64(index) / float64(count-1)
		}
		closed := random() < 0.18
		start := float64(math.Floor(random()*24) * 15)
		sweep := math.Max(140, math.Min(325, 360-float64((50+float64(random()*120))*(0.55+genes.air/110))))
		var d string
		if closed {
			d = brandDisc(50, 50, r)
		} else {
			from := float64(start*math.Pi) / 180
			to := float64((start+sweep)*math.Pi) / 180
			large := 0
			if sweep > 180 {
				large = 1
			}
			d = fmt.Sprintf("M%s %sA%s %s 0 %d 1 %s %s",
				brandNum(50+float64(r*jsCos(from))), brandNum(50+float64(r*jsSin(from))),
				brandNum(r), brandNum(r), large,
				brandNum(50+float64(r*jsCos(to))), brandNum(50+float64(r*jsSin(to))))
		}
		level := 0.1 + float64(0.8*position)
		if inverted {
			level = 0.9 - float64(0.8*position)
		}
		out = append(out, brandLayer{d: d, stroke: tone(level, index == accentAt), strokeWidth: brandFix(strokeWidth), lineCap: lineCap})
	}
	core := inner - float64(strokeWidth*0.5) - 2.5 - float64(genes.air*0.02)
	if core > 2.5 && random() < 0.7 {
		level := 0.05
		if inverted {
			level = 0.95
		}
		out = append(out, brandFilled(brandDisc(50, 50, core), tone(level, false)))
	}
	return out
}

func brandGridFamily(random func() float64, genes brandGenes, tone brandToneScale) []brandLayer {
	size := [5]int{3, 4, 5, 5, 6}[int(genes.density)-1]
	gap := float64(genes.air * 0.05)
	cell := (84 - float64(float64(size-1)*gap)) / float64(size)
	radius := float64(float64(genes.round/100)*cell) / 2
	half := int(math.Ceil(float64(size) / 2))
	type gridCell struct{ x, y, tone int }
	var cells []gridCell
	for range 8 {
		cells = cells[:0]
		for y := range size {
			for x := range half {
				if random() < 0.6 {
					cells = append(cells, gridCell{x: x, y: y, tone: int(math.Floor(random() * 3))})
				}
			}
		}
		ratio := float64(len(cells)) / float64(size*half)
		if ratio > 0.4 && ratio < 0.85 {
			break
		}
	}
	accent := -1
	if len(cells) > 0 {
		accent = int(math.Floor(random() * float64(len(cells))))
	}
	var paths [4]string
	for index, entry := range cells {
		slot := entry.tone
		if index == accent {
			slot = 3
		}
		mirrored := size - 1 - entry.x
		xs := []int{entry.x, mirrored}
		if entry.x == mirrored {
			xs = xs[:1]
		}
		for _, x := range xs {
			paths[slot] += brandRoundedRect(8+float64(float64(x)*(cell+gap)), 8+float64(float64(entry.y)*(cell+gap)), cell, cell, radius)
		}
	}
	return brandGrouped(paths, [4]*brandTone{tone(0.12, false), tone(0.5, false), tone(0.88, false), tone(0.34, true)})
}

func brandFacetsFamily(random func() float64, genes brandGenes, tone brandToneScale) []brandLayer {
	sides := [5]int{6, 6, 8, 8, 12}[int(genes.density)-1]
	rings := [5]int{1, 2, 1, 2, 2}[int(genes.density)-1]
	rotation := -math.Pi / 2
	if random() >= 0.5 {
		rotation = math.Pi/float64(sides) - math.Pi/2
	}
	outer := brandFloat(43)
	inner := outer * (0.4 + float64(random()*0.16))
	inset := genes.air * 0.024
	radius := genes.round * 0.05
	alternating := random() < 0.5
	offset := int(math.Floor(random() * 3))
	picks := make([]int, 0, sides*2)
	for range sides * 2 {
		picks = append(picks, int(math.Floor(random()*3)))
	}
	at := func(r, angle float64) [2]float64 {
		return [2]float64{50 + float64(r*jsCos(angle)), 50 + float64(r*jsSin(angle))}
	}
	shrink := func(points [][2]float64) [][2]float64 {
		var sumX, sumY float64
		for _, point := range points {
			sumX += point[0]
			sumY += point[1]
		}
		cx := sumX / float64(len(points))
		cy := sumY / float64(len(points))
		out := make([][2]float64, len(points))
		for index, point := range points {
			dx := cx - point[0]
			dy := cy - point[1]
			length := jsHypot(dx, dy)
			if length == 0 {
				length = 1
			}
			move := math.Min(inset, float64(length*0.45))
			out[index] = [2]float64{point[0] + float64((dx/length)*move), point[1] + float64((dy/length)*move)}
		}
		return out
	}
	var paths [4]string
	accentAt := int(math.Floor(random() * float64(sides)))
	center := [2]float64{50, 50}
	for index := range sides {
		from := rotation + float64(float64(2*math.Pi*float64(index))/float64(sides))
		to := rotation + float64(float64(2*math.Pi*float64(index+1))/float64(sides))
		mirrored := min(index, sides-1-index)
		first, second := picks[mirrored], picks[sides+mirrored]
		if alternating {
			first, second = (index+offset)%3, (index+offset+1)%3
		}
		if rings == 1 {
			slot := first
			if index == accentAt {
				slot = 3
			}
			paths[slot] += brandRoundedPolygon(shrink([][2]float64{center, at(outer, from), at(outer, to)}), radius)
		} else {
			paths[first] += brandRoundedPolygon(shrink([][2]float64{center, at(inner, from), at(inner, to)}), radius)
			slot := second
			if index == accentAt {
				slot = 3
			}
			paths[slot] += brandRoundedPolygon(shrink([][2]float64{at(inner, from), at(outer, from), at(outer, to), at(inner, to)}), radius)
		}
	}
	return brandGrouped(paths, [4]*brandTone{tone(0.1, false), tone(0.48, false), tone(0.86, false), tone(0.3, true)})
}

func brandArcsFamily(random func() float64, genes brandGenes, tone brandToneScale) []brandLayer {
	density := int(genes.density)
	size := 4
	switch {
	case density <= 2:
		size = 2
	case density <= 4:
		size = 3
	}
	maxEmpty := 0
	if density == 1 || density == 3 {
		maxEmpty = size - 1
	}
	gap := float64(genes.air * 0.05)
	tile := (84 - float64(float64(size-1)*gap)) / float64(size)
	roundShare := 0.4 + float64(genes.round*0.005)
	var paths [4]string
	accentAt := int(math.Floor(random() * float64(size) * float64(size)))
	empties := 0
	point := func(px, py float64) string { return brandNum(px) + " " + brandNum(py) }
	arc := func(r, px, py float64) string {
		return "A" + brandNum(r) + " " + brandNum(r) + " 0 0 1 " + point(px, py)
	}
	for y := range size {
		for x := range size {
			left := 8 + float64(float64(x)*(tile+gap))
			top := 8 + float64(float64(y)*(tile+gap))
			right := left + tile
			bottom := top + tile
			slot := 3
			if y*size+x != accentAt {
				slot = int(math.Floor(random() * 3))
			}
			skip := random()
			shape := random()
			turn := int(math.Floor(random() * 4))
			kind := random()
			if skip < 0.14 && empties < maxEmpty {
				empties++
				continue
			}
			var d string
			switch {
			case shape >= roundShare:
				d = brandRoundedRect(left, top, tile, tile, float64(tile*0.06))
			case kind < 0.62:
				// Quarter disc out of one corner of the tile.
				d = [4]string{
					"M" + point(left, top) + "L" + point(right, top) + arc(tile, left, bottom) + "Z",
					"M" + point(right, top) + "L" + point(right, bottom) + arc(tile, left, top) + "Z",
					"M" + point(right, bottom) + "L" + point(left, bottom) + arc(tile, right, top) + "Z",
					"M" + point(left, bottom) + "L" + point(left, top) + arc(tile, right, bottom) + "Z",
				}[turn]
			case kind < 0.84:
				d = brandDisc(left+float64(tile/2), top+float64(tile/2), float64(tile/2))
			default:
				// Half disc on one edge of the tile.
				r := float64(tile / 2)
				d = [4]string{
					"M" + point(left, top) + arc(r, left, bottom) + "Z",
					"M" + point(right, bottom) + arc(r, right, top) + "Z",
					"M" + point(right, top) + arc(r, left, top) + "Z",
					"M" + point(left, bottom) + arc(r, right, bottom) + "Z",
				}[turn]
			}
			paths[slot] += d
		}
	}
	return brandGrouped(paths, [4]*brandTone{tone(0.1, false), tone(0.5, false), tone(0.9, false), tone(0.3, true)})
}

func brandRoundedPolygon(points [][2]float64, radius float64) string {
	count := len(points)
	var out strings.Builder
	for index := range count {
		before := points[(index+count-1)%count]
		at := points[index]
		after := points[(index+1)%count]
		toBefore := [2]float64{before[0] - at[0], before[1] - at[1]}
		toAfter := [2]float64{after[0] - at[0], after[1] - at[1]}
		lengthBefore := jsHypot(toBefore[0], toBefore[1])
		if lengthBefore == 0 {
			lengthBefore = 1
		}
		lengthAfter := jsHypot(toAfter[0], toAfter[1])
		if lengthAfter == 0 {
			lengthAfter = 1
		}
		cut := math.Max(0, math.Min(radius, math.Min(lengthBefore/2, lengthAfter/2)))
		start := [2]float64{at[0] + float64((toBefore[0]/lengthBefore)*cut), at[1] + float64((toBefore[1]/lengthBefore)*cut)}
		end := [2]float64{at[0] + float64((toAfter[0]/lengthAfter)*cut), at[1] + float64((toAfter[1]/lengthAfter)*cut)}
		command := "L"
		if index == 0 {
			command = "M"
		}
		fmt.Fprintf(&out, "%s%s %sQ%s %s %s %s", command, brandNum(start[0]), brandNum(start[1]), brandNum(at[0]), brandNum(at[1]), brandNum(end[0]), brandNum(end[1]))
	}
	out.WriteString("Z")
	return out.String()
}

func brandRoundedRect(x, y, width, height, radius float64) string {
	r := math.Max(0, math.Min(radius, math.Min(width/2, height/2)))
	if r < 0.05 {
		return fmt.Sprintf("M%s %sh%sv%sh%sZ", brandNum(x), brandNum(y), brandNum(width), brandNum(height), brandNum(-width))
	}
	corner := func(dx, dy float64) string {
		return fmt.Sprintf("a%s %s 0 0 1 %s %s", brandNum(r), brandNum(r), brandNum(dx), brandNum(dy))
	}
	return fmt.Sprintf("M%s %sh%s%sv%s%sh%s%sv%s%sZ",
		brandNum(x+r), brandNum(y), brandNum(width-float64(2*r)), corner(r, r),
		brandNum(height-float64(2*r)), corner(-r, r),
		brandNum(-(width - float64(2*r))), corner(-r, -r),
		brandNum(-(height - float64(2*r))), corner(r, -r))
}

func brandDisc(cx, cy, r float64) string {
	return fmt.Sprintf("M%s %sa%s %s 0 1 0 %s 0a%s %s 0 1 0 %s 0Z",
		brandNum(cx-r), brandNum(cy), brandNum(r), brandNum(r), brandNum(2*r), brandNum(r), brandNum(r), brandNum(-2*r))
}

// --- colour ------------------------------------------------------------------

func oklchToOklab(lightness, chroma, hueDegrees float64) [3]float64 {
	hue := float64(hueDegrees*math.Pi) / 180
	return [3]float64{lightness, float64(chroma * jsCos(hue)), float64(chroma * jsSin(hue))}
}

func oklchHex(lightness, chroma, hueDegrees float64) string {
	return oklabHex(oklchToOklab(lightness, chroma, hueDegrees))
}

var srgbGammaExponent = 1 / brandFloat(2.4)

// oklabHex converts OKLab to a 6-digit sRGB hex colour (Ottosson's OKLab
// matrices), clipping a tone outside sRGB per channel as an sRGB display does.
func oklabHex(lab [3]float64) string {
	lightness, a, b := lab[0], lab[1], lab[2]
	l := math.Pow(lightness+float64(0.3963377774*a)+float64(0.2158037573*b), 3)
	m := math.Pow(lightness-float64(0.1055613458*a)-float64(0.0638541728*b), 3)
	s := math.Pow(lightness-float64(0.0894841775*a)-float64(1.291485548*b), 3)
	linear := [3]float64{
		float64(4.0767416621*l) - float64(3.3077115913*m) + float64(0.2309699292*s),
		float64(-1.2684380046*l) + float64(2.6097574011*m) - float64(0.3413193965*s),
		float64(-0.0041960863*l) - float64(0.7034186147*m) + float64(1.707614701*s),
	}
	var out strings.Builder
	out.WriteByte('#')
	for _, channel := range linear {
		clipped := math.Min(1, math.Max(0, channel))
		encoded := 12.92 * clipped
		if clipped > 0.0031308 {
			encoded = float64(1.055*math.Pow(clipped, srgbGammaExponent)) - 0.055
		}
		fmt.Fprintf(&out, "%02x", int(jsRound(encoded*255)))
	}
	return out.String()
}

// --- JavaScript number semantics ----------------------------------------------

// brandFloat keeps a literal a runtime float64, so arithmetic on it follows
// IEEE 754 double steps as JavaScript does instead of exact constant folding.
func brandFloat(value float64) float64 { return value }

// jsRound is Math.round: halves round towards +Infinity.
func jsRound(value float64) float64 {
	rounded := math.Ceil(value)
	if rounded-0.5 > value {
		rounded--
	}
	return rounded
}

// brandFix is the design package's fix: two decimals.
func brandFix(value float64) float64 { return jsRound(value*100) / 100 }

// brandNum is fix as JavaScript writes it into a template string.
func brandNum(value float64) string { return jsNumber(brandFix(value)) }

// jsNumber writes a finite number as JavaScript's Number#toString does for
// the magnitudes a mark uses: the shortest round-trip decimal, no exponent,
// and "0" for negative zero.
func jsNumber(value float64) string {
	if value == 0 {
		return "0"
	}
	return strconv.FormatFloat(value, 'f', -1, 64)
}

// jsHypot is Math.hypot of two numbers as V8 computes it.
func jsHypot(x, y float64) float64 {
	x, y = math.Abs(x), math.Abs(y)
	if x < y {
		x, y = y, x
	}
	if x == 0 {
		return 0
	}
	q := y / x
	return math.Sqrt(1+float64(q*q)) * x
}

func firstRunes(text string, limit int) string {
	runes := []rune(text)
	if len(runes) > limit {
		runes = runes[:limit]
	}
	return string(runes)
}

// notXMLText reports a character XML 1.0 cannot carry.
func notXMLText(r rune) bool {
	return (r >= 0 && r <= 0x08) || r == 0x0b || r == 0x0c || (r >= 0x0e && r <= 0x1f) || r == 0xfffe || r == 0xffff
}

// brandPathData accepts what the artwork writes into a d attribute: path
// commands and plain decimals.
func brandPathData(d string) bool {
	if d == "" || len(d) > brandMaxPathDataSize {
		return false
	}
	for _, r := range d {
		if !strings.ContainsRune("MmLlHhVvCcSsQqTtAaZz0123456789 .,-", r) {
			return false
		}
	}
	return true
}
