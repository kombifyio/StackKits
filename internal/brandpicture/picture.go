// Package brandpicture turns the drawings of a Stack Identity (the logo and the
// background picture of resolvedplan.BrandProjection) into PNG and JPEG files,
// for applications and people that cannot use an SVG. It draws on the node in
// pure Go and reads only what the projection itself draws: paths, radial and
// linear gradients, one clip path, groups, and the letters of a monogram. It is
// no general SVG reader and refuses everything else.
package brandpicture

import (
	"bytes"
	"errors"
	"image"
	imagedraw "image/draw"
	"image/jpeg"
	"image/png"

	"github.com/kombifyio/stackkits/internal/resolvedplan"
)

// JPEGQuality keeps the soft light of a background free of visible blocks.
const JPEGQuality = 90

// ErrLetters is returned for a monogram whose letters the bundled typefaces do
// not have. The household then gets the SVG alone, never a wrong letter.
var ErrLetters = errors.New("the bundled typefaces do not have the letters of this monogram")

// Logo draws the logo as a PNG of edge by edge pixels with a transparent ground.
func Logo(brand *resolvedplan.BrandProjection, edge int) ([]byte, error) {
	drawing, err := brand.LogoSVG()
	if err != nil {
		return nil, err
	}
	picture, err := draw(drawing, edge, edge)
	if err != nil {
		return nil, err
	}
	var out bytes.Buffer
	// Eight bits are what every program shows, at a sixth of the size.
	plain := image.NewNRGBA(picture.Bounds())
	imagedraw.Draw(plain, plain.Bounds(), picture, image.Point{}, imagedraw.Src)
	err = png.Encode(&out, plain)
	return out.Bytes(), err
}

// Background draws the background picture as a JPEG.
func Background(brand *resolvedplan.BrandProjection, width, height int, dark bool) ([]byte, error) {
	drawing, err := brand.BackgroundSVG(width, height, dark)
	if err != nil {
		return nil, err
	}
	picture, err := draw(drawing, width, height)
	if err != nil {
		return nil, err
	}
	var out bytes.Buffer
	err = jpeg.Encode(&out, flat(picture), &jpeg.Options{Quality: JPEGQuality})
	return out.Bytes(), err
}

// flat reduces an opaque picture to eight bits. A fixed pattern spreads the
// rounding, so that a dark gradient shows no bands.
func flat(picture *image.NRGBA64) *image.RGBA {
	pattern := [4][4]uint32{{0, 8, 2, 10}, {12, 4, 14, 6}, {3, 11, 1, 9}, {15, 7, 13, 5}}
	bounds := picture.Bounds()
	out := image.NewRGBA(bounds)
	for y := range bounds.Dy() {
		for x := range bounds.Dx() {
			from, to := picture.PixOffset(x, y), out.PixOffset(x, y)
			spread := pattern[y&3][x&3]*16 + 8
			for channel := range 3 {
				value := uint32(picture.Pix[from+2*channel])<<8 | uint32(picture.Pix[from+2*channel+1])
				out.Pix[to+channel] = uint8(min(255, (value+spread)/257)) // #nosec G115 -- bounded to one byte
			}
			out.Pix[to+3] = 0xff
		}
	}
	return out
}
