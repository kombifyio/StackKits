package resolvedplan

import (
	"math"
	"strconv"
	"strings"
)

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
