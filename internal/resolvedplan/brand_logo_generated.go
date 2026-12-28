package resolvedplan

import (
	"errors"
	"fmt"
	"math"
	"slices"
	"strings"
	"unicode/utf16"

	"golang.org/x/text/cases"
	"golang.org/x/text/language"
)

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
