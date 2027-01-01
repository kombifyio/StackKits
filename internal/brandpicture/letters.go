package brandpicture

import (
	_ "embed"
	"errors"
	"strings"
	"unicode/utf8"

	"golang.org/x/image/font"
	"golang.org/x/image/font/sfnt"
	"golang.org/x/image/math/fixed"
)

// The two typefaces a wordmark may choose, in the weight a monogram uses:
// outlines of Latin, Greek and Cyrillic letters (THIRD-PARTY-NOTICES.md).
var (
	//go:embed inter-800.ttf
	interFont []byte
	//go:embed nunito-sans-900.ttf
	nunitoFont []byte
)

// letters sets the one or two letters of a monogram: centred on x, and on y by
// the middle of the typeface's height, as a browser does for "central".
func letters(element *node) ([]contour, error) {
	if element.attrs["text-anchor"] != "middle" || element.attrs["dominant-baseline"] != "central" {
		return nil, errors.New("the drawing has an unexpected text")
	}
	source := interFont
	if strings.Contains(element.attrs["font-family"], "Nunito") {
		source = nunitoFont
	}
	typeface, err := sfnt.Parse(source)
	if err != nil {
		return nil, err
	}
	var values [4]float64
	for index, name := range []string{"x", "y", "font-size", "letter-spacing"} {
		if values[index], err = number(element, name, 0); err != nil {
			return nil, err
		}
	}
	x, y, size, spacing := values[0], values[1], values[2], values[3]
	var buffer sfnt.Buffer
	units := fixed.I(int(typeface.UnitsPerEm()))
	scale := size / float64(typeface.UnitsPerEm())
	metrics, err := typeface.Metrics(&buffer, units, font.HintingNone)
	if err != nil {
		return nil, err
	}
	baseline := y + (toFloat(metrics.Ascent)-toFloat(metrics.Descent))/2*scale

	type glyph struct {
		index   sfnt.GlyphIndex
		advance float64
	}
	var line []glyph
	width := 0.0
	for _, letter := range element.text {
		index, err := typeface.GlyphIndex(&buffer, letter)
		if err != nil || index == 0 || letter == utf8.RuneError {
			return nil, ErrLetters
		}
		advance, err := typeface.GlyphAdvance(&buffer, index, units, font.HintingNone)
		if err != nil {
			return nil, err
		}
		line = append(line, glyph{index, toFloat(advance)*scale + spacing})
		width += toFloat(advance)*scale + spacing
	}
	if len(line) == 0 {
		return nil, ErrLetters
	}
	pen := x - width/2
	var out []contour
	for _, letter := range line {
		segments, err := typeface.LoadGlyph(&buffer, letter.index, units, nil)
		if err != nil {
			return nil, err
		}
		place := func(where fixed.Point26_6) point {
			return point{pen + toFloat(where.X)*scale, baseline + toFloat(where.Y)*scale}
		}
		var current contour
		for _, segment := range segments {
			switch segment.Op {
			case sfnt.SegmentOpMoveTo:
				if len(current.points) > 0 {
					out = append(out, current)
				}
				current = contour{closed: true, points: []point{place(segment.Args[0])}}
			case sfnt.SegmentOpLineTo:
				current.points = append(current.points, place(segment.Args[0]))
			case sfnt.SegmentOpQuadTo:
				from, middle, to := current.points[len(current.points)-1], place(segment.Args[0]), place(segment.Args[1])
				for step := 1; step <= curveSteps; step++ {
					t := float64(step) / curveSteps
					s := 1 - t
					current.points = append(current.points, point{s*s*from.x + 2*s*t*middle.x + t*t*to.x, s*s*from.y + 2*s*t*middle.y + t*t*to.y})
				}
			case sfnt.SegmentOpCubeTo:
				from, first, second, to := current.points[len(current.points)-1], place(segment.Args[0]), place(segment.Args[1]), place(segment.Args[2])
				for step := 1; step <= curveSteps; step++ {
					current.points = append(current.points, cubic(from, first, second, to, float64(step)/curveSteps))
				}
			}
		}
		if len(current.points) > 0 {
			out = append(out, current)
		}
		pen += letter.advance
	}
	return out, nil
}

func toFloat(value fixed.Int26_6) float64 { return float64(value) / 64 }
