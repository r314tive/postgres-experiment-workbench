package benchmarkdesign

import (
	"fmt"
	"math"
)

// The 0.05 chi-square quantiles for df=4..49 are pinned at 12 decimal places,
// rounded downward. Keeping this small finite table removes platform-specific
// log/gamma last bits from immutable artifact derivation. Tests compare every
// entry to both the raw kernel and the independent quadrature reference.
var sigmaPlanningChiSquareQuantiles = [...]float64{
	0.710723021397,  // df=4
	1.145476226061,  // df=5
	1.635382894327,  // df=6
	2.167349909298,  // df=7
	2.732636793499,  // df=8
	3.325112843066,  // df=9
	3.940299136119,  // df=10
	4.574813079322,  // df=11
	5.226029488392,  // df=12
	5.891864337709,  // df=13
	6.570631383789,  // df=14
	7.260943927670,  // df=15
	7.961645572378,  // df=16
	8.671760204670,  // df=17
	9.390455080688,  // df=18
	10.117013063859, // df=19
	10.850811394182, // df=20
	11.591305208820, // df=21
	12.338014578790, // df=22
	13.090514188172, // df=23
	13.848425027170, // df=24
	14.611407639483, // df=25
	15.379156583261, // df=26
	16.151395849664, // df=27
	16.927875044422, // df=28
	17.708366182824, // df=29
	18.492660981953, // df=30
	19.280568559129, // df=31
	20.071913464548, // df=32
	20.866533990714, // df=33
	21.664280712551, // df=34
	22.465015220882, // df=35
	23.268609018893, // df=36
	24.074942556679, // df=37
	24.883904383335, // df=38
	25.695390399574, // df=39
	26.509303196693, // df=40
	27.325551469994, // df=41
	28.144049496682, // df=42
	28.964716669775, // df=43
	29.787477080861, // df=44
	30.612259145595, // df=45
	31.438995266696, // df=46
	32.267621529973, // df=47
	33.098077429486, // df=48
	33.930305618527, // df=49
}

// canonicalSigmaPlanValues keeps the numerical kernel separate from artifact
// canonicalization. The lower quantile increases the bound conservatively.
// The resulting bound is rounded upward on a 40-bit binary-significand grid,
// with a two-grid-unit guard and one final float64 step toward +Inf. The grid
// scales with magnitude, including very small positive calibration scales.
func canonicalSigmaPlanValues(sampleSD float64, calibrationUnits int) (quantile, upper float64, err error) {
	if calibrationUnits < MinimumUnits || calibrationUnits > MaximumUnits || !finite(sampleSD) || sampleSD < 0 {
		return 0, 0, fmt.Errorf("canonical sigma planning requires 5 to 50 calibration units and finite non-negative SD")
	}
	quantile = sigmaPlanningChiSquareQuantiles[calibrationUnits-MinimumUnits]
	if sampleSD == 0 {
		return quantile, 0, nil
	}
	rawUpper := sampleSD * math.Sqrt(float64(calibrationUnits-1)/quantile)
	if !finite(rawUpper) || rawUpper <= 0 {
		return 0, 0, fmt.Errorf("canonical calibration sigma bound is unrepresentable")
	}
	fraction, exponent := math.Frexp(rawUpper)
	gridCeiling := math.Ceil(math.Ldexp(fraction, 40) + 2)
	upper = math.Nextafter(math.Ldexp(gridCeiling, exponent-40), math.Inf(1))
	if !finite(upper) || upper < rawUpper {
		return 0, 0, fmt.Errorf("canonical calibration sigma bound is unrepresentable")
	}
	return quantile, upper, nil
}
