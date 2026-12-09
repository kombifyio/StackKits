package resolvedplan

// JavaScript Math.sin and Math.cos as V8 computes them: a port of the fdlibm
// routines in V8's src/base/ieee754.cc (__kernel_sin, __kernel_cos and the
// small and medium argument paths of __ieee754_rem_pio2). Go's math.Sin and
// math.Cos differ from them in the last bit for about one input in four, which
// moves a two-decimal coordinate of a mark across its rounding boundary, so
// the logo would not be the file Cloud renders. Every angle a mark uses is far
// below 2^19*pi/2; larger arguments fall back to the Go functions. Products
// that feed an addition or subtraction are wrapped in float64() so arm64 does
// not fuse them into FMA instructions (see brand_logo.go).
//
// The routines are adapted from fdlibm (http://www.netlib.org/fdlibm) as V8
// carries them (BSD-3-Clause, Copyright 2016 the V8 project authors); see
// THIRD-PARTY-NOTICES.md. The fdlibm notice is preserved as required:
//
//	Copyright (C) 1993-2004 by Sun Microsystems, Inc. All rights reserved.
//
//	Developed at SunSoft, a Sun Microsystems, Inc. business.
//	Permission to use, copy, modify, and distribute this
//	software is freely granted, provided that this notice
//	is preserved.

import "math"

func fdlibmWord(bits uint64) float64 { return math.Float64frombits(bits) }

var (
	fdS1 = fdlibmWord(0xBFC5555555555549)
	fdS2 = fdlibmWord(0x3F8111111110F8A6)
	fdS3 = fdlibmWord(0xBF2A01A019C161D5)
	fdS4 = fdlibmWord(0x3EC71DE357B1FE7D)
	fdS5 = fdlibmWord(0xBE5AE5E68A2B9CEB)
	fdS6 = fdlibmWord(0x3DE5D93A5ACFD57C)
	fdC1 = fdlibmWord(0x3FA555555555554C)
	fdC2 = fdlibmWord(0xBF56C16C16C15177)
	fdC3 = fdlibmWord(0x3EFA01A019CB1590)
	fdC4 = fdlibmWord(0xBE927E4F809C52AD)
	fdC5 = fdlibmWord(0x3E21EE9EBDB4B1C4)
	fdC6 = fdlibmWord(0xBDA8FAE9BE8838D4)

	fdInvPio2 = fdlibmWord(0x3FE45F306DC9C883)
	fdPio21   = fdlibmWord(0x3FF921FB54400000)
	fdPio21t  = fdlibmWord(0x3DD0B4611A626331)
	fdPio22   = fdlibmWord(0x3DD0B4611A600000)
	fdPio22t  = fdlibmWord(0x3BA3198A2E037073)
	fdPio23   = fdlibmWord(0x3BA3198A2E000000)
	fdPio23t  = fdlibmWord(0x397B839A252049C1)
)

var fdlibmNpio2HW = func() [32]uint32 {
	var out [32]uint32
	for n := 1; n <= 32; n++ {
		out[n-1] = uint32(math.Float64bits(float64(n)*math.Pi/2) >> 32)
	}
	return out
}()

func fdlibmHigh(x float64) uint32 { return uint32(math.Float64bits(x) >> 32) }

func fdlibmKernelSin(x, y float64, iy int) float64 {
	ix := fdlibmHigh(x) & 0x7fffffff
	if ix < 0x3e400000 && int64(x) == 0 {
		return x
	}
	z := x * x
	v := z * x
	r := fdS2 + float64(z*(fdS3+float64(z*(fdS4+float64(z*(fdS5+float64(z*fdS6)))))))
	if iy == 0 {
		return x + float64(v*(fdS1+float64(z*r)))
	}
	return x - (float64(z*(float64(0.5*y)-float64(v*r))) - y - float64(v*fdS1))
}

func fdlibmKernelCos(x, y float64) float64 {
	ix := fdlibmHigh(x) & 0x7fffffff
	if ix < 0x3e400000 && int64(x) == 0 {
		return 1
	}
	z := x * x
	r := z * (fdC1 + float64(z*(fdC2+float64(z*(fdC3+float64(z*(fdC4+float64(z*(fdC5+float64(z*fdC6))))))))))
	if ix < 0x3fd33333 {
		return 1 - (float64(0.5*z) - (float64(z*r) - float64(x*y)))
	}
	var qx float64
	if ix > 0x3fe90000 {
		qx = 0.28125
	} else {
		qx = math.Float64frombits(uint64(ix-0x00200000) << 32)
	}
	iz := float64(0.5*z) - qx
	a := 1 - qx
	return a - (iz - (float64(z*r) - float64(x*y)))
}

// fdlibmRemPio2 handles |x| <= 2^19*pi/2; ok is false beyond.
func fdlibmRemPio2(x float64) (n int, y0, y1 float64, ok bool) {
	hx := int32(fdlibmHigh(x))    // #nosec G115 -- fdlibm reinterprets the high word of the IEEE-754 bits as signed; the wrap is the specified behaviour
	ix := uint32(hx) & 0x7fffffff // #nosec G115 -- bit reinterpretation of the signed high word, masked to 31 bits
	if ix <= 0x3fe921fb {
		return 0, x, 0, true
	}
	if ix < 0x4002d97c {
		if hx > 0 {
			z := x - fdPio21
			if ix != 0x3ff921fb {
				y0 = z - fdPio21t
				y1 = (z - y0) - fdPio21t
			} else {
				z -= fdPio22
				y0 = z - fdPio22t
				y1 = (z - y0) - fdPio22t
			}
			return 1, y0, y1, true
		}
		z := x + fdPio21
		if ix != 0x3ff921fb {
			y0 = z + fdPio21t
			y1 = (z - y0) + fdPio21t
		} else {
			z += fdPio22
			y0 = z + fdPio22t
			y1 = (z - y0) + fdPio22t
		}
		return -1, y0, y1, true
	}
	if ix > 0x413921fb {
		return 0, 0, 0, false
	}
	t := math.Abs(x)
	n = int(int32(float64(t*fdInvPio2) + 0.5))
	fn := float64(n)
	r := t - float64(fn*fdPio21)
	w := float64(fn * fdPio21t)
	if n < 32 && ix != fdlibmNpio2HW[n-1] {
		y0 = r - w
	} else {
		j := ix >> 20
		y0 = r - w
		i := int(j) - int((fdlibmHigh(y0)>>20)&0x7ff)
		if i > 16 {
			t = r
			w = float64(fn * fdPio22)
			r = t - w
			w = float64(fn*fdPio22t) - ((t - r) - w)
			y0 = r - w
			i = int(j) - int((fdlibmHigh(y0)>>20)&0x7ff)
			if i > 49 {
				t = r
				w = float64(fn * fdPio23)
				r = t - w
				w = float64(fn*fdPio23t) - ((t - r) - w)
				y0 = r - w
			}
		}
	}
	y1 = (r - y0) - w
	if hx < 0 {
		return -n, -y0, -y1, true
	}
	return n, y0, y1, true
}

// jsSin is Math.sin.
func jsSin(x float64) float64 {
	ix := fdlibmHigh(x) & 0x7fffffff
	if ix <= 0x3fe921fb {
		return fdlibmKernelSin(x, 0, 0)
	}
	n, y0, y1, ok := fdlibmRemPio2(x)
	if !ok {
		return math.Sin(x)
	}
	switch n & 3 {
	case 0:
		return fdlibmKernelSin(y0, y1, 1)
	case 1:
		return fdlibmKernelCos(y0, y1)
	case 2:
		return -fdlibmKernelSin(y0, y1, 1)
	default:
		return -fdlibmKernelCos(y0, y1)
	}
}

// jsCos is Math.cos.
func jsCos(x float64) float64 {
	ix := fdlibmHigh(x) & 0x7fffffff
	if ix <= 0x3fe921fb {
		return fdlibmKernelCos(x, 0)
	}
	n, y0, y1, ok := fdlibmRemPio2(x)
	if !ok {
		return math.Cos(x)
	}
	switch n & 3 {
	case 0:
		return fdlibmKernelCos(y0, y1)
	case 1:
		return -fdlibmKernelSin(y0, y1, 1)
	case 2:
		return -fdlibmKernelCos(y0, y1)
	default:
		return fdlibmKernelSin(y0, y1, 1)
	}
}
