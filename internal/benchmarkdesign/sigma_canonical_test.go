package benchmarkdesign

import (
	"math"
	"testing"
)

func TestCanonicalSigmaMatchesBothIndependentAndRawQuantiles(t *testing.T) {
	fixture := readIndependentReference(t)
	for _, row := range fixture.Sigma {
		units := int(row[0])
		quantile, upper, err := canonicalSigmaPlanValues(1, units)
		if err != nil {
			t.Fatal(err)
		}
		rawQuantile, rawUpper, err := upperSigmaBound(1, units, 0.95)
		if err != nil {
			t.Fatal(err)
		}
		if quantile > rawQuantile || rawQuantile-quantile > 2e-12 {
			t.Fatalf("n=%d pinned quantile %.17g does not round raw %.17g downward", units, quantile, rawQuantile)
		}
		if quantile > row[1] || row[1]-quantile > 2e-12 {
			t.Fatalf("n=%d pinned quantile %.17g does not round reference %.17g downward", units, quantile, row[1])
		}
		if upper < rawUpper || upper < row[2] || upper-rawUpper > 1e-11*rawUpper || upper-row[2] > 1e-11*row[2] {
			t.Fatalf("n=%d canonical upper %.17g is not a conservative close bound for raw %.17g reference %.17g", units, upper, rawUpper, row[2])
		}
	}
}

func TestCanonicalSigmaBitGoldens(t *testing.T) {
	// Quantile and upper bound at SD=1; independently serialized with Python's
	// IEEE-754 sqrt/frexp/ldexp/nextafter from the reference quantiles.
	want := [...][2]uint64{
		{0x3fe6be3e34ad42f5, 0x4002fa959ee90001}, // n=5
		{0x3ff253dee11470a2, 0x4000b6cc9de32001}, // n=6
		{0x3ffa2a8740f92818, 0x3ffea59825334001}, // n=7
		{0x400156bb8c9b6348, 0x3ffcc12120272001}, // n=8
		{0x4005dc70addf6566, 0x3ffb60522d446001}, // n=9
		{0x400a99d4c323d30c, 0x3ffa52bab1180001}, // n=10
		{0x400f85bb8db0b48c, 0x3ff97d390f908001}, // n=11
		{0x40124c9bccc40112, 0x3ff8cf66f5056001}, // n=12
		{0x4014e77446324d0f, 0x3ff83ec16d620001}, // n=13
		{0x40179144e28bb726, 0x3ff7c4398f22c001}, // n=14
		{0x401a485397edc7a9, 0x3ff75ae35048c001}, // n=15
		{0x401d0b34e28dbad1, 0x3ff6ff340dd64001}, // n=16
		{0x401fd8b99deed3ac, 0x3ff6ae8dfeae2001}, // n=17
		{0x402157f0f41b9fb4, 0x3ff666f7102a2001}, // n=18
		{0x4022c7e9ba743958, 0x3ff626e96174a001}, // n=19
		{0x40243be922e4f555, 0x3ff5ed337402a001}, // n=20
		{0x4025b39d8d1226d6, 0x3ff5b8e25007e001}, // n=21
		{0x40272ebf8e6bac36, 0x3ff5893226a46001}, // n=22
		{0x4028ad103f32f2d3, 0x3ff55d834ba94001}, // n=23
		{0x402a2e57e02c0ba3, 0x3ff5355227e9e001}, // n=24
		{0x402bb264c3e19b2b, 0x3ff510313e820001}, // n=25
		{0x402d390a6c103545, 0x3ff4edc4ab90c001}, // n=26
		{0x402ec220cfca5694, 0x3ff4cdbeb3b86001}, // n=27
		{0x403026c1e0df0e98, 0x3ff4afdd1bb14001}, // n=28
		{0x4030ed89380a9129, 0x3ff493e7149e6001}, // n=29
		{0x4031b5577c74d24a, 0x3ff479ab9862c001}, // n=30
		{0x40327e1f07b580de, 0x3ff461001b3e6001}, // n=31
		{0x403347d35751beb2, 0x3ff449bf7f106001}, // n=32
		{0x40341268ebba602f, 0x3ff433c9399c6001}, // n=33
		{0x4034ddd52beefd2f, 0x3ff41f00a2d1a001}, // n=34
		{0x4035aa0e4cffc527, 0x3ff40b4c62b90001}, // n=35
		{0x4036770b3ccdd496, 0x3ff3f895f89ba001}, // n=36
		{0x403744c38f878e5b, 0x3ff3e6c9566d6001}, // n=37
		{0x4038132f6f7603d3, 0x3ff3d5d48c9a2001}, // n=38
		{0x4038e2478ec33702, 0x3ff3c5a783288001}, // n=39
		{0x4039b2051af01f69, 0x3ff3b633bdc8c001}, // n=40
		{0x403a8261b1bd8b71, 0x3ff3a76c28e36001}, // n=41
		{0x403b53575754c9f9, 0x3ff39944ee1a8001}, // n=42
		{0x403c24e06d854124, 0x3ff38bb34eff8001}, // n=43
		{0x403cf6f7abf296f4, 0x3ff37ead84f80001}, // n=44
		{0x403dc9981914a5c5, 0x3ff3722aa5802001}, // n=45
		{0x403e9cbd03ef01e7, 0x3ff366228a1ac001}, // n=46
		{0x403f7061fe698ee1, 0x3ff35a8dbb5f2001}, // n=47
		{0x404022416c1b7842, 0x3ff34f655eb08001}, // n=48
		{0x40408c8dcd1c0f1e, 0x3ff344a32637c001}, // n=49
		{0x4040f71441276de4, 0x3ff33a4142d0e001}, // n=50
	}
	for index, expected := range want {
		q, upper, err := canonicalSigmaPlanValues(1, index+MinimumUnits)
		if err != nil || math.Float64bits(q) != expected[0] || math.Float64bits(upper) != expected[1] {
			t.Fatalf("n=%d bit golden got [%#x,%#x], want [%#x,%#x]: %v", index+MinimumUnits, math.Float64bits(q), math.Float64bits(upper), expected[0], expected[1], err)
		}
	}
}

func TestCanonicalSigmaTinyLargeAndInvalidScales(t *testing.T) {
	for units := MinimumUnits; units <= MaximumUnits; units++ {
		for _, scale := range []float64{math.SmallestNonzeroFloat64, 1e-320, 1e-300, 1e-100, 0.1, 1, 1e100, 1e300} {
			_, upper, err := canonicalSigmaPlanValues(scale, units)
			_, raw, rawErr := upperSigmaBound(scale, units, 0.95)
			if err != nil || rawErr != nil || upper <= 0 || !finite(upper) || upper < raw || upper-raw > 1e-11*raw+2*math.SmallestNonzeroFloat64 {
				t.Fatalf("n=%d scale=%g upper=%g raw=%g errs=[%v,%v]", units, scale, upper, raw, err, rawErr)
			}
		}
		_, zero, err := canonicalSigmaPlanValues(0, units)
		if err != nil || zero != 0 {
			t.Fatalf("n=%d zero noise=%g err=%v", units, zero, err)
		}
	}
	for _, scale := range []float64{-1, math.NaN(), math.Inf(1), math.MaxFloat64} {
		if _, _, err := canonicalSigmaPlanValues(scale, 5); err == nil {
			t.Fatalf("accepted unrepresentable canonical scale %g", scale)
		}
	}
	for _, units := range []int{4, 51} {
		if _, _, err := canonicalSigmaPlanValues(1, units); err == nil {
			t.Fatalf("accepted unsupported calibration count %d", units)
		}
	}
}
