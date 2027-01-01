package brandpicture

import (
	"bytes"
	"encoding/xml"
	"errors"
	"fmt"
	"image"
	"io"
	"math"
	"strconv"
	"strings"

	"golang.org/x/image/vector"
)

// matrix maps (x, y) to (a*x + c*y + e, b*x + d*y + f).
type matrix struct{ a, b, c, d, e, f float64 }

func (m matrix) apply(p point) point {
	return point{m.a*p.x + m.c*p.y + m.e, m.b*p.x + m.d*p.y + m.f}
}

// then returns the map that applies inner first and m after it.
func (m matrix) then(inner matrix) matrix {
	return matrix{
		m.a*inner.a + m.c*inner.b, m.b*inner.a + m.d*inner.b,
		m.a*inner.c + m.c*inner.d, m.b*inner.c + m.d*inner.d,
		m.a*inner.e + m.c*inner.f + m.e, m.b*inner.e + m.d*inner.f + m.f,
	}
}

func (m matrix) scale() float64 { return math.Sqrt(math.Abs(m.a*m.d - m.b*m.c)) }

func (m matrix) inverse() matrix {
	det := m.a*m.d - m.b*m.c
	return matrix{m.d / det, -m.b / det, -m.c / det, m.a / det, (m.c*m.f - m.d*m.e) / det, (m.b*m.e - m.a*m.f) / det}
}

type node struct {
	name     string
	attrs    map[string]string
	text     string
	children []*node
}

func parse(drawing []byte) (*node, error) {
	decoder := xml.NewDecoder(bytes.NewReader(drawing))
	root := &node{}
	stack := []*node{root}
	for {
		token, err := decoder.Token()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, fmt.Errorf("read the drawing: %w", err)
		}
		top := stack[len(stack)-1]
		switch typed := token.(type) {
		case xml.StartElement:
			child := &node{name: typed.Name.Local, attrs: map[string]string{}}
			for _, attr := range typed.Attr {
				child.attrs[attr.Name.Local] = attr.Value
			}
			top.children = append(top.children, child)
			stack = append(stack, child)
		case xml.EndElement:
			stack = stack[:len(stack)-1]
		case xml.CharData:
			top.text += string(typed)
		}
	}
	if len(root.children) != 1 || root.children[0].name != "svg" {
		return nil, errors.New("the drawing is no single svg")
	}
	return root.children[0], nil
}

// layer is a picture in linear steps of straight colour: three channels and
// the coverage, each premultiplied.
type layer struct {
	width, height int
	pix           []float32
}

func newLayer(width, height int) *layer {
	return &layer{width: width, height: height, pix: make([]float32, 4*width*height)}
}

func (l *layer) over(index int, r, g, b, a float32) {
	rest := 1 - a
	l.pix[index] = r + l.pix[index]*rest
	l.pix[index+1] = g + l.pix[index+1]*rest
	l.pix[index+2] = b + l.pix[index+2]*rest
	l.pix[index+3] = a + l.pix[index+3]*rest
}

func (l *layer) image() *image.NRGBA64 {
	out := image.NewNRGBA64(image.Rect(0, 0, l.width, l.height))
	put := func(at int, value float32) {
		word := uint16(max(0, min(1, value))*65535 + 0.5)
		out.Pix[at], out.Pix[at+1] = uint8(word>>8), uint8(word&0xff) // #nosec G115 -- the two bytes of a word
	}
	for pixel := 0; pixel < len(l.pix); pixel += 4 {
		alpha := l.pix[pixel+3]
		if alpha <= 0 {
			continue
		}
		for channel := range 3 {
			put(2*(pixel+channel), l.pix[pixel+channel]/alpha)
		}
		put(2*(pixel+3), alpha)
	}
	return out
}

type stop struct {
	offset  float64
	r, g, b float64
	alpha   float64
}

type paint struct {
	radial         bool
	x1, y1, x2, y2 float64
	radius         float64
	stops          []stop
}

// at is the straight colour of the paint at a point of its own space.
func (p *paint) at(where point) (r, g, b, a float64) {
	if len(p.stops) == 1 {
		only := p.stops[0]
		return only.r, only.g, only.b, only.alpha
	}
	var t float64
	if p.radial {
		t = math.Hypot(where.x-p.x1, where.y-p.y1) / p.radius
	} else {
		dx, dy := p.x2-p.x1, p.y2-p.y1
		t = ((where.x-p.x1)*dx + (where.y-p.y1)*dy) / (dx*dx + dy*dy)
	}
	if t <= p.stops[0].offset {
		first := p.stops[0]
		return first.r, first.g, first.b, first.alpha
	}
	for index := 1; index < len(p.stops); index++ {
		from, to := p.stops[index-1], p.stops[index]
		if t > to.offset {
			continue
		}
		mix := (t - from.offset) / (to.offset - from.offset)
		return from.r + (to.r-from.r)*mix, from.g + (to.g-from.g)*mix, from.b + (to.b-from.b)*mix, from.alpha + (to.alpha-from.alpha)*mix
	}
	last := p.stops[len(p.stops)-1]
	return last.r, last.g, last.b, last.alpha
}

type painter struct {
	paints map[string]*paint
	clips  map[string][]contour
	width  int
	height int
}

func draw(drawing []byte, width, height int) (*image.NRGBA64, error) {
	svg, err := parse(drawing)
	if err != nil {
		return nil, err
	}
	box, err := numbers(svg.attrs["viewBox"])
	if err != nil || len(box) != 4 || box[2] <= 0 || box[3] <= 0 {
		return nil, errors.New("the drawing has no view box")
	}
	painter := &painter{paints: map[string]*paint{}, clips: map[string][]contour{}, width: width, height: height}
	target := newLayer(width, height)
	fit := math.Max(float64(width)/box[2], float64(height)/box[3])
	place := matrix{a: fit, d: fit, e: (float64(width) - fit*box[2]) / 2, f: (float64(height) - fit*box[3]) / 2}
	if err := painter.children(target, svg, place); err != nil {
		return nil, err
	}
	return target.image(), nil
}

func (p *painter) children(target *layer, parent *node, place matrix) error {
	for _, child := range parent.children {
		if err := p.element(target, child, place); err != nil {
			return err
		}
	}
	return nil
}

func (p *painter) element(target *layer, element *node, place matrix) error {
	if own, exists := element.attrs["transform"]; exists {
		transform, err := parseTransform(own)
		if err != nil {
			return err
		}
		place = place.then(transform)
	}
	switch element.name {
	case "defs":
		return p.definitions(element)
	case "g":
		opacity, err := number(element, "opacity", 1)
		if err != nil {
			return err
		}
		group := newLayer(p.width, p.height)
		if err := p.children(group, element, place); err != nil {
			return err
		}
		clip, err := p.clip(element, place)
		if err != nil {
			return err
		}
		for pixel := 0; pixel < len(group.pix); pixel += 4 {
			share := float32(opacity)
			if clip != nil {
				share *= float32(clip.Pix[pixel/4]) / 255
			}
			if share > 0 && group.pix[pixel+3] > 0 {
				target.over(pixel, group.pix[pixel]*share, group.pix[pixel+1]*share, group.pix[pixel+2]*share, group.pix[pixel+3]*share)
			}
		}
		return nil
	case "rect":
		width, err := number(element, "width", 0)
		if err != nil {
			return err
		}
		height, err := number(element, "height", 0)
		if err != nil {
			return err
		}
		return p.shape(target, element, []contour{{points: []point{{0, 0}, {width, 0}, {width, height}, {0, height}}, closed: true}}, place)
	case "path":
		contours, err := parsePath(element.attrs["d"])
		if err != nil {
			return err
		}
		return p.shape(target, element, contours, place)
	case "text":
		contours, err := letters(element)
		if err != nil {
			return err
		}
		return p.shape(target, element, contours, place)
	}
	return fmt.Errorf("the drawing has an unexpected %q", element.name)
}

func (p *painter) shape(target *layer, element *node, contours []contour, place matrix) error {
	clip, err := p.clip(element, place)
	if err != nil {
		return err
	}
	if name := element.attrs["fill"]; name != "none" && name != "" {
		if err := p.fill(target, element, "fill", contours, place, clip); err != nil {
			return err
		}
	}
	if name := element.attrs["stroke"]; name != "none" && name != "" {
		width, err := number(element, "stroke-width", 1)
		if err != nil {
			return err
		}
		outline := stroke(contours, width/2, element.attrs["stroke-linecap"] == "round", place.scale())
		return p.fill(target, element, "stroke", outline, place, clip)
	}
	return nil
}

func (p *painter) fill(target *layer, element *node, kind string, contours []contour, place matrix, clip *image.Alpha) error {
	color, err := p.paint(element.attrs[kind])
	if err != nil {
		return err
	}
	opacity, err := number(element, kind+"-opacity", 1)
	if err != nil {
		return err
	}
	mask, corner := p.mask(contours, place)
	if mask == nil {
		return nil
	}
	back := place.inverse()
	bounds := mask.Bounds()
	for y := range bounds.Dy() {
		for x := range bounds.Dx() {
			coverage := float64(mask.Pix[y*mask.Stride+x]) / 255
			if coverage == 0 {
				continue
			}
			column, row := x+corner.X, y+corner.Y
			if clip != nil {
				coverage *= float64(clip.Pix[row*clip.Stride+column]) / 255
			}
			r, g, b, a := color.at(back.apply(point{float64(column) + 0.5, float64(row) + 0.5}))
			if a *= coverage * opacity; a > 0 {
				target.over(4*(row*p.width+column), float32(r*a), float32(g*a), float32(b*a), float32(a))
			}
		}
	}
	return nil
}

// mask draws the coverage of the contours inside the picture and the corner it
// starts at. Everything overlapping counts once.
func (p *painter) mask(contours []contour, place matrix) (*image.Alpha, image.Point) {
	low, high := point{math.Inf(1), math.Inf(1)}, point{math.Inf(-1), math.Inf(-1)}
	placed := make([][]point, 0, len(contours))
	for _, part := range contours {
		if len(part.points) < 3 {
			continue
		}
		points := make([]point, len(part.points))
		for index, where := range part.points {
			points[index] = place.apply(where)
			low = point{math.Min(low.x, points[index].x), math.Min(low.y, points[index].y)}
			high = point{math.Max(high.x, points[index].x), math.Max(high.y, points[index].y)}
		}
		placed = append(placed, points)
	}
	limit := func(value float64, size int) int { return int(math.Max(0, math.Min(float64(size), value))) }
	box := image.Rect(limit(math.Floor(low.x), p.width), limit(math.Floor(low.y), p.height), limit(math.Ceil(high.x), p.width), limit(math.Ceil(high.y), p.height))
	if len(placed) == 0 || box.Empty() {
		return nil, image.Point{}
	}
	rasterizer := vector.NewRasterizer(box.Dx(), box.Dy())
	for _, points := range placed {
		for index, where := range points {
			x, y := float32(where.x-float64(box.Min.X)), float32(where.y-float64(box.Min.Y))
			if index == 0 {
				rasterizer.MoveTo(x, y)
			} else {
				rasterizer.LineTo(x, y)
			}
		}
		rasterizer.ClosePath()
	}
	mask := image.NewAlpha(image.Rect(0, 0, box.Dx(), box.Dy()))
	rasterizer.Draw(mask, mask.Bounds(), image.Opaque, image.Point{})
	return mask, box.Min
}

func (p *painter) clip(element *node, place matrix) (*image.Alpha, error) {
	name := element.attrs["clip-path"]
	if name == "" {
		return nil, nil
	}
	contours, known := p.clips[reference(name)]
	if !known {
		return nil, fmt.Errorf("the drawing names the unknown clip path %q", name)
	}
	full := image.NewAlpha(image.Rect(0, 0, p.width, p.height))
	mask, corner := p.mask(contours, place)
	if mask == nil {
		return full, nil
	}
	for y := range mask.Bounds().Dy() {
		copy(full.Pix[(y+corner.Y)*full.Stride+corner.X:], mask.Pix[y*mask.Stride:y*mask.Stride+mask.Bounds().Dx()])
	}
	return full, nil
}

func (p *painter) definitions(defs *node) error {
	for _, definition := range defs.children {
		id := definition.attrs["id"]
		switch definition.name {
		case "clipPath":
			if len(definition.children) != 1 || definition.children[0].name != "path" {
				return errors.New("the drawing has an unexpected clip path")
			}
			contours, err := parsePath(definition.children[0].attrs["d"])
			if err != nil {
				return err
			}
			p.clips[id] = contours
		case "radialGradient", "linearGradient":
			gradient := &paint{radial: definition.name == "radialGradient"}
			fields := map[string]*float64{"x1": &gradient.x1, "y1": &gradient.y1, "x2": &gradient.x2, "y2": &gradient.y2}
			if gradient.radial {
				fields = map[string]*float64{"cx": &gradient.x1, "cy": &gradient.y1, "r": &gradient.radius}
			}
			for name, field := range fields {
				value, err := strconv.ParseFloat(definition.attrs[name], 64)
				if err != nil {
					return fmt.Errorf("the drawing has a gradient without %q", name)
				}
				*field = value
			}
			for _, child := range definition.children {
				offset, err := number(child, "offset", 0)
				if err != nil {
					return err
				}
				alpha, err := number(child, "stop-opacity", 1)
				if err != nil {
					return err
				}
				r, g, b, err := hexColor(child.attrs["stop-color"])
				if err != nil {
					return err
				}
				gradient.stops = append(gradient.stops, stop{offset, r, g, b, alpha})
			}
			if len(gradient.stops) < 2 {
				return errors.New("the drawing has a gradient without colours")
			}
			p.paints[id] = gradient
		default:
			return fmt.Errorf("the drawing defines an unexpected %q", definition.name)
		}
	}
	return nil
}

func (p *painter) paint(value string) (*paint, error) {
	if strings.HasPrefix(value, "url(") {
		known, exists := p.paints[reference(value)]
		if !exists {
			return nil, fmt.Errorf("the drawing names the unknown paint %q", value)
		}
		return known, nil
	}
	r, g, b, err := hexColor(value)
	return &paint{stops: []stop{{0, r, g, b, 1}}}, err
}

func reference(value string) string {
	return strings.TrimSuffix(strings.TrimPrefix(value, "url(#"), ")")
}

func hexColor(value string) (r, g, b float64, err error) {
	parsed, err := strconv.ParseUint(strings.TrimPrefix(value, "#"), 16, 32)
	if err != nil || len(value) != 7 || value[0] != '#' {
		return 0, 0, 0, fmt.Errorf("the drawing has the unexpected colour %q", value)
	}
	return float64(parsed>>16) / 255, float64(parsed>>8&0xff) / 255, float64(parsed&0xff) / 255, nil
}

func number(element *node, name string, fallback float64) (float64, error) {
	raw, exists := element.attrs[name]
	if !exists {
		return fallback, nil
	}
	value, err := strconv.ParseFloat(raw, 64)
	if err != nil {
		return 0, fmt.Errorf("the drawing has an unexpected %s", name)
	}
	return value, nil
}

func parseTransform(value string) (matrix, error) {
	result := matrix{a: 1, d: 1}
	for rest := strings.TrimSpace(value); rest != ""; {
		name, after, opened := strings.Cut(rest, "(")
		inside, next, closed := strings.Cut(after, ")")
		values, err := numbers(inside)
		if err != nil || !opened || !closed {
			return result, fmt.Errorf("the drawing has the unexpected transform %q", value)
		}
		switch {
		case name == "translate" && len(values) == 2:
			result = result.then(matrix{a: 1, d: 1, e: values[0], f: values[1]})
		case name == "scale" && len(values) == 1:
			result = result.then(matrix{a: values[0], d: values[0]})
		default:
			return result, fmt.Errorf("the drawing has the unexpected transform %q", value)
		}
		rest = strings.TrimSpace(next)
	}
	return result, nil
}

func numbers(value string) ([]float64, error) {
	var out []float64
	for _, field := range strings.FieldsFunc(value, func(r rune) bool { return r == ' ' || r == ',' }) {
		parsed, err := strconv.ParseFloat(field, 64)
		if err != nil {
			return nil, err
		}
		out = append(out, parsed)
	}
	return out, nil
}
