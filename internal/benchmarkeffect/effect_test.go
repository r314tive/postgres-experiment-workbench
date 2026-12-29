package benchmarkeffect

import (
	"math"
	"testing"
)

func TestAntisymmetricRatioAcrossScales(t *testing.T) {
	for _, pair := range [][2]float64{
		{1, math.Nextafter(1, 2)}, {100, 120}, {math.SmallestNonzeroFloat64, 2 * math.SmallestNonzeroFloat64}, {math.SmallestNonzeroFloat64, math.MaxFloat64},
	} {
		a, b := pair[0], pair[1]
		x, e := LogCenter(a, b, 1, 1)
		y, f := LogCenter(b, a, 1, 1)
		if e != nil || f != nil || x <= 0 || x != -y || !finite(x) {
			t.Fatalf("%v: %g %g %v %v", pair, x, y, e, f)
		}
		z, err := LogCenter(a, b, b, a)
		if err != nil || z != 0 {
			t.Fatalf("position-only %v: %g %v", pair, z, err)
		}
	}
	// Unequal multipliers leave a real residual sqrt(120/118)-1.
	z, err := LogCenter(100, 120, 118, 100)
	if err != nil || math.Abs(math.Expm1(z)-0.00843896817922) > 1e-14 {
		t.Fatalf("unexpected residual %g %v", z, err)
	}
}

func TestPercentEndpointsAndBoundaries(t *testing.T) {
	for _, d := range []string{"higher", "lower"} {
		lo, hi, err := Interval(math.Log(.9), math.Log(1.2), d)
		a, b := -10., 20.
		if d == "lower" {
			a, b = -20, 10
		}
		if err != nil || math.Abs(lo-a) > 1e-12 || math.Abs(hi-b) > 1e-12 {
			t.Fatalf("%s: %g %g %v", d, lo, hi, err)
		}
		for _, pct := range []float64{1e-9, 1, 3, 99} {
			p, err := RegressionPoints(pct, d)
			if err != nil {
				t.Fatal(err)
			}
			if d == "higher" {
				p = -p
			}
			got, err := Percent(p/100, d)
			if err != nil || SnapBoundary(got, pct) != -pct {
				t.Fatalf("%s: %g %g %v", d, got, pct, err)
			}
		}
	}
	if SnapBoundary(0, 1e-20) != 0 || SnapBoundary(-1e-20, 1e-15) != -1e-20 {
		t.Fatal("fixed tolerance would erase tiny effects")
	}
}

func TestInvalidLogInputsFailClosed(t *testing.T) {
	for _, x := range []float64{0, -1, math.Inf(1), math.Inf(-1), math.NaN()} {
		for _, p := range [][4]float64{{x, 1, 1, 1}, {1, x, 1, 1}, {1, 1, x, 1}, {1, 1, 1, x}} {
			if _, err := LogCenter(p[0], p[1], p[2], p[3]); err == nil {
				t.Fatal("accepted", p)
			}
		}
	}
	if _, err := RegressionPoints(100, "higher"); err == nil {
		t.Fatal("accepted zero candidate")
	}
	if _, err := Percent(1000, "higher"); err == nil {
		t.Fatal("accepted infinite percent")
	}
	if _, err := Percent(0, ""); err == nil {
		t.Fatal("accepted unknown direction")
	}
	if _, _, err := Interval(1, 0, "lower"); err == nil {
		t.Fatal("accepted reversed interval")
	}
}
