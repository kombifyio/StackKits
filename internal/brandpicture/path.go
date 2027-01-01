package brandpicture

import (
	"errors"
	"fmt"
	"math"
	"strconv"
	"strings"
)

type point struct{ x, y float64 }

type contour struct {
	points []point
	closed bool
}

// curveSteps splits one curve into lines; on the 100 unit grid of a mark a step
// stays far below a pixel of the largest picture.
const curveSteps = 48

var pathArity = map[byte]int{'M': 2, 'L': 2, 'H': 1, 'V': 1, 'C': 6, 'S': 4, 'Q': 4, 'T': 2, 'A': 7, 'Z': 0}

// parsePath reads the path data a mark uses into lines.
func parsePath(data string) ([]contour, error) {
	reader := &pathReader{data: data}
	var out []contour
	var current contour
	var at, start, control point
	var command, previous byte
	flush := func() {
		if len(current.points) > 0 {
			out = append(out, current)
		}
		current = contour{}
	}
	add := func(to point) {
		if len(current.points) == 0 {
			current.points = append(current.points, at)
		}
		current.points = append(current.points, to)
		at = to
	}
	for {
		next, more := reader.command()
		if next != 0 {
			command = next
		} else if !more {
			break
		} else if command == 'M' {
			command = 'L'
		} else if command == 'm' {
			command = 'l'
		}
		upper := command &^ 0x20
		arity, known := pathArity[upper]
		if !known || arity == 0 && next == 0 {
			return nil, errors.New("the drawing has an unexpected path")
		}
		values := make([]float64, arity)
		for index := range values {
			value, err := reader.number(upper == 'A' && (index == 3 || index == 4))
			if err != nil {
				return nil, err
			}
			values[index] = value
		}
		relative := command&0x20 != 0
		place := func(index int) point {
			if relative {
				return point{at.x + values[index], at.y + values[index+1]}
			}
			return point{values[index], values[index+1]}
		}
		mirrored := func(after string) point {
			if strings.IndexByte(after, previous) < 0 {
				return at
			}
			return point{2*at.x - control.x, 2*at.y - control.y}
		}
		switch upper {
		case 'M':
			to := place(0)
			flush()
			at, start = to, to
			current.points = []point{to}
		case 'L':
			add(place(0))
		case 'H':
			to := point{values[0], at.y}
			if relative {
				to.x += at.x
			}
			add(to)
		case 'V':
			to := point{at.x, values[0]}
			if relative {
				to.y += at.y
			}
			add(to)
		case 'C', 'S':
			first, rest := mirrored("CS"), 0
			if upper == 'C' {
				first, rest = place(0), 2
			}
			second, to, from := place(rest), place(rest+2), at
			for step := 1; step <= curveSteps; step++ {
				t := float64(step) / curveSteps
				add(cubic(from, first, second, to, t))
			}
			control = second
		case 'Q', 'T':
			middle, to, from := mirrored("QT"), point{}, at
			if upper == 'Q' {
				middle, to = place(0), place(2)
			} else {
				to = place(0)
			}
			first := point{from.x + (middle.x-from.x)*2/3, from.y + (middle.y-from.y)*2/3}
			second := point{to.x + (middle.x-to.x)*2/3, to.y + (middle.y-to.y)*2/3}
			for step := 1; step <= curveSteps; step++ {
				add(cubic(from, first, second, to, float64(step)/curveSteps))
			}
			control = middle
		case 'A':
			for _, to := range arc(at, place(5), values[0], values[1], values[2], values[3] != 0, values[4] != 0) {
				add(to)
			}
		case 'Z':
			current.closed = true
			flush()
			at = start
		}
		previous = upper
	}
	flush()
	return out, nil
}

func cubic(a, b, c, d point, t float64) point {
	s := 1 - t
	w0, w1, w2, w3 := s*s*s, 3*s*s*t, 3*s*t*t, t*t*t
	return point{w0*a.x + w1*b.x + w2*c.x + w3*d.x, w0*a.y + w1*b.y + w2*c.y + w3*d.y}
}

// arc follows the SVG conversion from endpoints to a centre.
func arc(from, to point, rx, ry, degrees float64, large, sweep bool) []point {
	rx, ry = math.Abs(rx), math.Abs(ry)
	if rx == 0 || ry == 0 || from == to {
		return []point{to}
	}
	sin, cos := math.Sincos(degrees * math.Pi / 180)
	dx, dy := (from.x-to.x)/2, (from.y-to.y)/2
	x, y := cos*dx+sin*dy, -sin*dx+cos*dy
	if grow := x*x/(rx*rx) + y*y/(ry*ry); grow > 1 {
		rx, ry = rx*math.Sqrt(grow), ry*math.Sqrt(grow)
	}
	factor := math.Sqrt(math.Max(0, (rx*rx*ry*ry-rx*rx*y*y-ry*ry*x*x)/(rx*rx*y*y+ry*ry*x*x)))
	if large == sweep {
		factor = -factor
	}
	cx, cy := factor*rx*y/ry, -factor*ry*x/rx
	begin := math.Atan2((y-cy)/ry, (x-cx)/rx)
	turn := math.Atan2((-y-cy)/ry, (-x-cx)/rx) - begin
	if sweep && turn < 0 {
		turn += 2 * math.Pi
	} else if !sweep && turn > 0 {
		turn -= 2 * math.Pi
	}
	steps := max(2, int(math.Ceil(math.Abs(turn)/(2*math.Pi)*4*curveSteps)))
	points := make([]point, steps)
	for step := 1; step <= steps; step++ {
		s, c := math.Sincos(begin + turn*float64(step)/float64(steps))
		px, py := rx*c+cx, ry*s+cy
		points[step-1] = point{cos*px - sin*py + (from.x+to.x)/2, sin*px + cos*py + (from.y+to.y)/2}
	}
	points[steps-1] = to
	return points
}

type pathReader struct {
	data string
	at   int
}

func (r *pathReader) skip() {
	for r.at < len(r.data) && strings.IndexByte(" ,\t\n\r", r.data[r.at]) >= 0 {
		r.at++
	}
}

func (r *pathReader) command() (command byte, more bool) {
	r.skip()
	if r.at >= len(r.data) {
		return 0, false
	}
	if letter := r.data[r.at]; letter >= 'A' && letter <= 'Z' || letter >= 'a' && letter <= 'z' {
		r.at++
		return letter, true
	}
	return 0, true
}

// number reads one number; the two flags of an arc may stand without a space.
func (r *pathReader) number(flag bool) (float64, error) {
	r.skip()
	begin := r.at
	if flag && r.at < len(r.data) && (r.data[r.at] == '0' || r.data[r.at] == '1') {
		r.at++
		return float64(r.data[begin] - '0'), nil
	}
	dot := false
	for r.at < len(r.data) {
		letter := r.data[r.at]
		if letter >= '0' && letter <= '9' || letter == '.' && !dot || (letter == '-' || letter == '+') && r.at == begin {
			dot = dot || letter == '.'
			r.at++
			continue
		}
		break
	}
	value, err := strconv.ParseFloat(r.data[begin:r.at], 64)
	if err != nil {
		return 0, fmt.Errorf("the drawing has an unexpected number in a path")
	}
	return value, nil
}

// stroke outlines lines at half the stroke width with round joins. Every piece
// runs the same way round, so overlapping pieces count once.
func stroke(contours []contour, half float64, roundCap bool, scale float64) []contour {
	var out []contour
	sides := max(12, int(math.Ceil(math.Pi*math.Sqrt(half*scale)*2)))
	disc := func(centre point) {
		circle := contour{closed: true, points: make([]point, sides)}
		for index := range circle.points {
			s, c := math.Sincos(2 * math.Pi * float64(index) / float64(sides))
			circle.points[index] = point{centre.x + half*c, centre.y + half*s}
		}
		out = append(out, circle)
	}
	for _, line := range contours {
		points := line.points
		if line.closed && len(points) > 1 && points[0] != points[len(points)-1] {
			points = append(append([]point(nil), points...), points[0])
		}
		for index := 1; index < len(points); index++ {
			from, to := points[index-1], points[index]
			length := math.Hypot(to.x-from.x, to.y-from.y)
			if length == 0 {
				continue
			}
			nx, ny := -(to.y-from.y)/length*half, (to.x-from.x)/length*half
			out = append(out, contour{closed: true, points: []point{{from.x - nx, from.y - ny}, {to.x - nx, to.y - ny}, {to.x + nx, to.y + ny}, {from.x + nx, from.y + ny}}})
		}
		for index, where := range points {
			if line.closed || roundCap || index > 0 && index < len(points)-1 {
				disc(where)
			}
		}
	}
	return out
}
