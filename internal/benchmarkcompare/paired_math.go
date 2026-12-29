// Copyright 2009, 2010 The Go Authors. All rights reserved.
// Adapted from Go 1.26.12 src/math/{log,log1p,expm1}.go.
// The BSD license and original Sun notice are reproduced in NOTICE.
//
// Copyright (C) 1993 by Sun Microsystems, Inc. All rights reserved.
//
// Developed at SunPro, a Sun Microsystems, Inc. business.
// Permission to use, copy, modify, and distribute this
// software is freely granted, provided that this notice
// is preserved.

package benchmarkcompare

import "math"

// A/B results include the binary64 log of every unit, not just a rounded
// display value. Even math.Log1p and math.Expm1 round differently across
// architectures. Keep their reduction and polynomial evaluation order fixed
// here, restricted to the inputs reached by paired analysis.
type pairedMath uint8

const (
	separate          pairedMath = iota // 4.1 and historical amd64
	legacyARM64                         // historical arm64, including its contractions
	nativeDiagnostics                   // A/A v1 retains the original type-7 calculation
)

func historicalMath(arch string) pairedMath {
	if arch == "arm64" {
		return legacyARM64
	}
	return separate
}

// The explicit conversion is a rounding barrier even if the compiler
// inlines this function. Do not remove it or rely on native contraction.
func (m pairedMath) madd(a, b, c float64) float64 {
	if m == legacyARM64 {
		return math.FMA(a, b, c)
	}
	return float64(a*b) + c
}

const (
	ln2Hi = 6.93147180369123816490e-01
	ln2Lo = 1.90821492927058770002e-10
	l1    = 6.666666666666735130e-01
	l2    = 3.999999999940941908e-01
	l3    = 2.857142874366239149e-01
	l4    = 2.222219843214978396e-01
	l5    = 1.818357216161805012e-01
	l6    = 1.531383769920937332e-01
	l7    = 1.479819860511658591e-01
)

// log is called only for positive normal products and remaining ratios.
func (m pairedMath) log(x float64) float64 {
	u, k := math.Frexp(x)
	// The amd64 assembly takes the lower branch on equality.
	if u < math.Sqrt2/2 || (m == separate && u == math.Sqrt2/2) {
		u *= 2
		k--
	}
	f := u - 1
	s := f / (2 + f)
	z := s * s
	w := z * z
	odd := m.madd(w, m.madd(w, m.madd(w, l7, l5), l3), l1)
	even := m.madd(w, m.madd(w, l6, l4), l2)
	r := m.madd(z, odd, float64(w*even))
	return m.logSum(f, s, r, float64(k), 0)
}

func (m pairedMath) logSum(f, s, r, k, c float64) float64 {
	h := .5 * f
	v := m.madd(s, m.madd(h, f, r), m.madd(k, ln2Lo, c))
	return m.madd(k, ln2Hi, -(m.madd(h, f, -v) - f))
}

// log1p handles finite x >= -0.5. Reduce 1+x to 2^k*(1+f), retaining
// the correction c for the rounding of the sum.
func (m pairedMath) log1p(x float64) float64 {
	if math.Abs(x) < 0x1p-54 {
		return x
	}
	if math.Abs(x) < 0x1p-29 {
		return m.madd(-x*x, .5, x)
	}
	f := x
	var k, c float64
	if x <= math.Sqrt2/2-1 || x >= math.Sqrt2-1 {
		u := x
		if x < 0x1p53 {
			u = 1 + x
			if u >= 2 {
				c = (1 - (u - x)) / u
			} else {
				c = (x - (u - 1)) / u
			}
		}
		v, exp := math.Frexp(u)
		if v < math.Sqrt2/2 {
			v *= 2
			exp--
		}
		f, k = v-1, float64(exp)
		if f == 0 {
			return m.madd(k, ln2Hi, m.madd(k, ln2Lo, c))
		}
		// The top three mantissas below 1 use the short remainder
		// in Go log1p (the shifted distance to 1 is zero).
		if f < 0 && f >= -3*0x1p-53 {
			r := float64(.5*f*f) * m.madd(-2.0/3, f, 1)
			return m.madd(k, ln2Hi, -((r - m.madd(k, ln2Lo, c)) - f))
		}
	}
	s := f / (2 + f)
	z := s * s
	p := m.madd(z, l7, l6)
	p = m.madd(z, m.madd(z, p, l5), l4)
	p = m.madd(z, m.madd(z, p, l3), l2)
	r := float64(z * m.madd(z, p, l1))
	if k == 0 {
		h := .5 * f
		return f - m.madd(-s, m.madd(h, f, r), float64(h*f))
	}
	return m.logSum(f, s, r, k, c)
}

// expm1 handles finite unit log ratios. Reduction gives x in the primary
// range and c corrects the error in x - k*ln(2).
func (m pairedMath) expm1(x float64) float64 {
	const (
		q1 = -3.33333333333331316428e-02
		q2 = 1.58730158725481460165e-03
		q3 = -7.93650757867487942473e-05
		q4 = 4.00821782732936239552e-06
		q5 = -2.01099218183624371326e-07
	)
	switch {
	case x <= -56*math.Ln2:
		return -1
	case x >= 7.09782712893383973096e+02:
		return math.Inf(1)
	case math.Abs(x) < 0x1p-54:
		return x
	}

	var k int
	var c float64
	if math.Abs(x) > .5*math.Ln2 {
		k = int(math.Copysign(1, x))
		if math.Abs(x) >= 1.5*math.Ln2 {
			k = int(m.madd(1/math.Ln2, x, math.Copysign(.5, x)))
		}
		hi := m.madd(-float64(k), ln2Hi, x)
		lo := float64(float64(k) * ln2Lo)
		x = hi - lo
		c = (hi - x) - lo
	}
	half := .5 * x
	h := float64(x * half)
	r := m.madd(h, q5, q4)
	r = m.madd(h, m.madd(h, r, q3), q2)
	r = m.madd(h, m.madd(h, r, q1), 1)
	t := m.madd(-r, half, 3)
	q := (r - t) / m.madd(-x, t, 6)
	if k == 0 {
		return x - m.madd(-x, half, float64(x*float64(h*q)))
	}
	e := m.madd(-x, half, m.madd(x, m.madd(h, q, -c), -c))
	switch {
	case k == -1:
		return .5*(x-e) - .5
	case k == 1:
		if x < -.25 {
			return -2 * (e - (x + .5))
		}
		return 1 + 2*(x-e)
	case k <= -2 || k > 56:
		return math.Ldexp(1-(e-x), k) - 1
	case k < 20:
		return math.Ldexp((1-math.Ldexp(1, -k))-(e-x), k)
	default:
		return math.Ldexp(1+(x-(e+math.Ldexp(1, -k))), k)
	}
}
