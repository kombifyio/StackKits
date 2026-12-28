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
// product that feeds an addition or subtraction here and in the other
// brand_logo_*.go files is wrapped in an explicit float64 conversion: Go may fuse x*y+z into one
// FMA instruction on arm64 (and other FMA targets), which skips the rounding
// JavaScript performs, and an explicit conversion forces that rounding (Go
// spec, "Arithmetic operators"). Keep it on every new product.

import (
	"errors"
	"fmt"
	"math"
	"strings"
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
