package resolvedplan

// The look an application takes over from the Stack Identity: a palette of
// fixed tones around the household's colour, a background picture, and the
// logo, each derived from the closed projection alone. An application module
// names them as placeholders in a template (foundation #AppModuleV3Tailoring
// and #AppModuleV3SettingVariant); only this file fills them in.

import (
	"encoding/base64"
	"errors"
	"fmt"
	"math"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

// Placeholders of an identity template.
const (
	BrandSlotAccent          = "accent"     // the household's colour
	BrandSlotAccentRGB       = "accent-rgb" // its channels, as in "220 105 46"
	BrandSlotAccentHue       = "accent-hue" // its parts as CSS hsl() counts them
	BrandSlotAccentSat       = "accent-saturation"
	BrandSlotAccentLight     = "accent-lightness"
	BrandSlotAccentInk       = "accent-ink"    // text on it
	BrandSlotAccentStrong    = "accent-strong" // deep tone that carries white text
	BrandSlotAccentStrongRGB = "accent-strong-rgb"
	BrandSlotAccentSoft      = "accent-soft" // light tone for text on a dark ground
	BrandSlotAccentSoftRGB   = "accent-soft-rgb"
	BrandSlotGroundDark      = "ground-dark"      // dark ground with a hint of the colour
	BrandSlotSurfaceDark     = "surface-dark"     // a panel on it
	BrandSlotGroundLight     = "ground-light"     // light ground with a hint of the colour
	BrandSlotLogo            = "logo"             // the logo as a data URI
	BrandSlotLogoSVG         = "logo-svg"         // the logo as SVG, for a file
	BrandSlotBackgroundDark  = "background-dark"  // the background pictures as data URIs
	BrandSlotBackgroundLight = "background-light" //
	BrandSlotHomeName        = "home-name"        // the name, escaped for the format
)

// Formats of an identity template. The name a person typed never enters CSS.
const (
	BrandFormatCSS   = "css"
	BrandFormatHTML  = "html"
	BrandFormatJSON  = "json"
	BrandFormatPlain = "plain"
)

var (
	brandSlot  = regexp.MustCompile(`\{([a-z][a-z-]*)\}`)
	brandSlots = []string{
		BrandSlotAccent, BrandSlotAccentRGB, BrandSlotAccentHue, BrandSlotAccentSat, BrandSlotAccentLight, BrandSlotAccentInk, BrandSlotAccentStrong, BrandSlotAccentStrongRGB,
		BrandSlotAccentSoft, BrandSlotAccentSoftRGB, BrandSlotGroundDark,
		BrandSlotSurfaceDark, BrandSlotGroundLight, BrandSlotLogo, BrandSlotLogoSVG, BrandSlotBackgroundDark, BrandSlotBackgroundLight, BrandSlotHomeName,
	}
	brandFormats = []string{BrandFormatCSS, BrandFormatHTML, BrandFormatJSON, BrandFormatPlain}
)

// CheckBrandTemplate refuses a template with an unknown placeholder or format,
// one that puts the name of the homelab into CSS, and one without a placeholder.
func CheckBrandTemplate(format string, parts []string) error {
	if !slices.Contains(brandFormats, format) {
		return fmt.Errorf("identity template has the unknown format %q", format)
	}
	if len(parts) == 0 {
		return errors.New("identity template is empty")
	}
	for _, part := range parts {
		found := brandSlot.FindAllStringSubmatch(part, -1)
		if len(found) == 0 {
			return errors.New("identity template has a part without a placeholder")
		}
		for _, slot := range found {
			if !slices.Contains(brandSlots, slot[1]) {
				return fmt.Errorf("identity template names the unknown placeholder %q", slot[1])
			}
			if slot[1] == BrandSlotHomeName && format == BrandFormatCSS {
				return errors.New("identity template puts the name of the homelab into CSS")
			}
		}
	}
	return nil
}

// FillTemplate fills the parts of a template. A part that names something this
// identity does not have, such as a logo, is left out; nothing left is "".
func (p *BrandProjection) FillTemplate(format string, parts []string) (string, error) {
	if p == nil {
		return "", nil
	}
	if err := CheckBrandTemplate(format, parts); err != nil {
		return "", err
	}
	values := map[string]string{}
	var filled []string
	for _, part := range parts {
		complete := true
		for _, slot := range brandSlot.FindAllStringSubmatch(part, -1) {
			if _, known := values[slot[1]]; known {
				continue
			}
			value, err := p.slot(slot[1], format)
			if errors.Is(err, ErrNoBrandLogo) {
				complete = false
				break
			}
			if err != nil {
				return "", err
			}
			values[slot[1]] = value
		}
		if complete {
			filled = append(filled, brandSlot.ReplaceAllStringFunc(part, func(slot string) string { return values[slot[1:len(slot)-1]] }))
		}
	}
	return strings.Join(filled, "\n"), nil
}

func (p *BrandProjection) slot(name, format string) (string, error) {
	palette, err := p.Palette()
	if err != nil {
		return "", err
	}
	switch name {
	case BrandSlotAccent:
		return palette.Accent, nil
	case BrandSlotAccentStrongRGB:
		return brandColorPart(palette.AccentStrong, BrandSlotAccentRGB), nil
	case BrandSlotAccentSoftRGB:
		return brandColorPart(palette.AccentSoft, BrandSlotAccentRGB), nil
	case BrandSlotAccentRGB, BrandSlotAccentHue, BrandSlotAccentSat, BrandSlotAccentLight:
		return brandColorPart(palette.Accent, name), nil
	case BrandSlotAccentInk:
		return palette.AccentInk, nil
	case BrandSlotAccentStrong:
		return palette.AccentStrong, nil
	case BrandSlotAccentSoft:
		return palette.AccentSoft, nil
	case BrandSlotGroundDark:
		return palette.GroundDark, nil
	case BrandSlotSurfaceDark:
		return palette.SurfaceDark, nil
	case BrandSlotGroundLight:
		return palette.GroundLight, nil
	case BrandSlotLogo:
		logo, err := p.LogoSVG()
		return brandSVGDataURI(logo), err
	case BrandSlotLogoSVG:
		if format != BrandFormatPlain {
			return "", errors.New("identity template puts the logo as SVG only into a plain file")
		}
		logo, err := p.LogoSVG()
		return string(logo), err
	case BrandSlotBackgroundDark, BrandSlotBackgroundLight:
		picture, err := p.BackgroundSVG(1920, 1080, name == BrandSlotBackgroundDark)
		return brandSVGDataURI(picture), err
	case BrandSlotHomeName:
		switch format {
		case BrandFormatHTML:
			return p.HTMLDisplayName()
		case BrandFormatJSON:
			quoted, err := p.JSONDisplayName()
			return strings.TrimSuffix(strings.TrimPrefix(quoted, `"`), `"`), err
		}
		return NormalizeBrandText(p.DisplayName, BrandDisplayNameMaxRunes)
	}
	return "", fmt.Errorf("identity template names the unknown placeholder %q", name)
}

// brandSVGDataURI uses base64: its characters mean nothing in CSS, HTML, JSON
// or a Compose file.
func brandSVGDataURI(svg []byte) string {
	return "data:" + BrandLogoMediaType + ";base64," + base64.StdEncoding.EncodeToString(svg)
}

// BrandPalette holds the tones of one household colour as lowercase hex.
type BrandPalette struct {
	Accent, AccentInk, AccentStrong, AccentSoft string
	GroundDark, SurfaceDark, GroundLight        string
}

// Palette derives the tones from the accent. AccentStrong carries white text
// and AccentSoft stands on the dark ground at a contrast of at least 4.5.
func (p *BrandProjection) Palette() (BrandPalette, error) {
	accent, err := p.CSSColor()
	if err != nil {
		return BrandPalette{}, err
	}
	_, chroma, hue := brandOKLCH(accent)
	tone := func(lightness, limit float64) string { return oklchHex(lightness, math.Min(chroma, limit), hue) }
	palette := BrandPalette{
		Accent: accent, AccentInk: "#ffffff",
		GroundDark: tone(0.18, 0.03), SurfaceDark: tone(0.25, 0.035), GroundLight: tone(0.975, 0.012),
	}
	if dark := tone(0.16, 0.03); brandContrast(accent, dark) > brandContrast(accent, palette.AccentInk) {
		palette.AccentInk = dark
	}
	for lightness := 0.56; ; lightness -= 0.02 {
		if palette.AccentStrong = tone(lightness, 0.16); lightness < 0.3 || brandContrast(palette.AccentStrong, "#ffffff") >= 4.5 {
			break
		}
	}
	for lightness := 0.78; ; lightness += 0.02 {
		if palette.AccentSoft = tone(lightness, 0.13); lightness > 0.94 || brandContrast(palette.AccentSoft, palette.SurfaceDark) >= 4.5 {
			break
		}
	}
	return palette, nil
}

// BackgroundSVG draws the household's background picture: its colour as soft
// light on a calm ground, with the mark large and faint at the lower right.
// width and height only set the proportions; the picture scales.
func (p *BrandProjection) BackgroundSVG(width, height int, dark bool) ([]byte, error) {
	accent, err := p.CSSColor()
	if err != nil {
		return nil, err
	}
	if width < 16 || height < 16 || width > 1<<14 || height > 1<<14 {
		return nil, errors.New("brand background: size is out of range")
	}
	_, chroma, hue := brandOKLCH(accent)
	type light struct {
		id         string
		x, y, r    float64
		l, c, turn float64
		opacity    float64
	}
	base := oklchHex(0.16, math.Min(chroma, 0.02), hue)
	lights := []light{
		{"light-a", 0.10, 0.00, 0.72, 0.58, 0.17, 0, 0.62},
		{"light-b", 1.00, 0.15, 0.48, 0.50, 0.14, 42, 0.36},
		{"light-c", 0.72, 1.12, 0.58, 0.46, 0.14, -38, 0.44},
	}
	markOpacity := 0.14
	if !dark {
		base = oklchHex(0.975, math.Min(chroma, 0.012), hue)
		lights = []light{
			{"light-a", 0.12, 0.05, 0.85, 0.82, 0.10, 0, 0.60},
			{"light-b", 0.95, 0.20, 0.60, 0.86, 0.08, 42, 0.55},
			{"light-c", 0.70, 1.10, 0.75, 0.84, 0.08, -38, 0.55},
		}
		markOpacity = 0.18
	}
	w, h, edge := float64(width), float64(height), float64(max(width, height))
	var out strings.Builder
	fmt.Fprintf(&out, `<svg xmlns="http://www.w3.org/2000/svg" width="%d" height="%d" viewBox="0 0 %d %d" preserveAspectRatio="xMidYMid slice"><defs>`, width, height, width, height)
	for _, light := range lights {
		color := oklchHex(light.l, math.Min(chroma, light.c), hue+light.turn)
		fmt.Fprintf(&out, `<radialGradient id="%s" gradientUnits="userSpaceOnUse" cx="%s" cy="%s" r="%s"><stop offset="0" stop-color="%s" stop-opacity="%s"/><stop offset="0.5" stop-color="%s" stop-opacity="%s"/><stop offset="1" stop-color="%s" stop-opacity="0"/></radialGradient>`,
			light.id, brandNum(float64(light.x*w)), brandNum(float64(light.y*h)), brandNum(float64(light.r*edge)),
			color, jsNumber(light.opacity), color, brandNum(float64(light.opacity*0.34)), color)
	}
	fmt.Fprintf(&out, `</defs><rect width="%d" height="%d" fill="%s"/>`, width, height, base)
	for _, light := range lights {
		fmt.Fprintf(&out, `<rect width="%d" height="%d" fill="url(#%s)"/>`, width, height, light.id)
	}
	logo, err := p.LogoSVG()
	if err != nil && !errors.Is(err, ErrNoBrandLogo) {
		return nil, err
	}
	if err == nil {
		size := float64(0.4 * math.Min(w, h))
		artwork := string(logo)
		artwork = artwork[strings.Index(artwork, ">")+1 : strings.LastIndex(artwork, "</svg>")]
		fmt.Fprintf(&out, `<g opacity="%s" transform="translate(%s %s) scale(%s)">%s</g>`, jsNumber(markOpacity),
			brandNum(w-float64(0.86*size)), brandNum(h-float64(0.82*size)), jsNumber(jsRound(float64(size*100))/10000), artwork)
	}
	out.WriteString("</svg>\n")
	return []byte(out.String()), nil
}

// brandOKLCH is the inverse of oklchHex for a 6-digit sRGB hex colour.
func brandOKLCH(hex string) (lightness, chroma, hueDegrees float64) {
	rgb := brandLinearRGB(hex)
	l := math.Cbrt(float64(0.4122214708*rgb[0]) + float64(0.5363325363*rgb[1]) + float64(0.0514459929*rgb[2]))
	m := math.Cbrt(float64(0.2119034982*rgb[0]) + float64(0.6806995451*rgb[1]) + float64(0.1073969566*rgb[2]))
	s := math.Cbrt(float64(0.0883024619*rgb[0]) + float64(0.2817188376*rgb[1]) + float64(0.6299787005*rgb[2]))
	lightness = float64(0.2104542553*l) + float64(0.7936177850*m) - float64(0.0040720468*s)
	a := float64(1.9779984951*l) - float64(2.4285922050*m) + float64(0.4505937099*s)
	b := float64(0.0259040371*l) + float64(0.7827717662*m) - float64(0.8086757660*s)
	return lightness, math.Hypot(a, b), math.Atan2(b, a) * 180 / math.Pi
}

func brandLinearRGB(hex string) [3]float64 {
	var rgb [3]float64
	for index := range rgb {
		channel, _ := strconv.ParseUint(hex[1+2*index:3+2*index], 16, 8)
		value := float64(channel) / 255
		if value <= 0.04045 {
			rgb[index] = value / 12.92
			continue
		}
		rgb[index] = math.Pow((value+0.055)/1.055, 2.4)
	}
	return rgb
}

// brandColorPart writes a hex colour the way a theme that computes with it
// wants it: as three channels, or as one part of hsl().
func brandColorPart(hex, part string) string {
	var rgb [3]float64
	for index := range rgb {
		channel, _ := strconv.ParseUint(hex[1+2*index:3+2*index], 16, 8)
		rgb[index] = float64(channel)
	}
	if part == BrandSlotAccentRGB {
		return fmt.Sprintf("%.0f %.0f %.0f", rgb[0], rgb[1], rgb[2])
	}
	high, low := max(rgb[0], rgb[1], rgb[2])/255, min(rgb[0], rgb[1], rgb[2])/255
	spread, lightness := high-low, (high+low)/2
	switch {
	case part == BrandSlotAccentLight:
		return fmt.Sprintf("%.1f%%", lightness*100)
	case spread == 0:
		return map[string]string{BrandSlotAccentHue: "0", BrandSlotAccentSat: "0%"}[part]
	case part == BrandSlotAccentSat:
		return fmt.Sprintf("%.1f%%", spread/(1-math.Abs(2*lightness-1))*100)
	}
	r, g, b := rgb[0]/255, rgb[1]/255, rgb[2]/255
	turn := (r-g)/spread + 4
	switch high {
	case r:
		turn = math.Mod((g-b)/spread+6, 6)
	case g:
		turn = (b-r)/spread + 2
	}
	return fmt.Sprintf("%.0f", math.Mod(turn*60, 360))
}

// brandContrast is the WCAG contrast of two hex colours.
func brandContrast(first, second string) float64 {
	luminance := func(hex string) float64 {
		rgb := brandLinearRGB(hex)
		return float64(0.2126*rgb[0]) + float64(0.7152*rgb[1]) + float64(0.0722*rgb[2]) + 0.05
	}
	a, b := luminance(first), luminance(second)
	return math.Max(a, b) / math.Min(a, b)
}
