package benchmarkdesign

import (
	"encoding/json"
	"math"
	"os"
	"sort"
	"testing"
)

// These fixtures are computed by a separate Python/NumPy implementation using
// fixed Gauss-Legendre integration. They are not outputs of the Go kernel.
// testdata/student_t_reference.py records its derivation and complete MC plan.
type independentStatisticalReference struct {
	Method     string       `json:"reference_method"`
	Criticals  [][3]float64 `json:"t_critical"`
	Sigma      [][3]float64 `json:"sigma_bound"`
	Powers     [][4]float64 `json:"power"`
	Boundaries [][4]float64 `json:"effect_boundaries"`
	MC         struct {
		Seed       uint64       `json:"seed"`
		Replicates int          `json:"replicates"`
		Cells      [][6]float64 `json:"cells"`
	} `json:"monte_carlo"`
}

func readIndependentReference(t *testing.T) independentStatisticalReference {
	t.Helper()
	data, err := os.ReadFile("testdata/student-t-reference.json")
	if err != nil {
		t.Fatal(err)
	}
	var fixture independentStatisticalReference
	if err := json.Unmarshal(data, &fixture); err != nil {
		t.Fatal(err)
	}
	if fixture.Method != "gauss-legendre-256-with-128-convergence-check" || len(fixture.Criticals) != 184 || len(fixture.Sigma) != 46 || len(fixture.Powers) != 417 || len(fixture.Boundaries) != 46 || len(fixture.MC.Cells) != 138 {
		t.Fatal("independent reference matrix is incomplete")
	}
	return fixture
}

func assertReferenceNear(t *testing.T, label string, got, want, tolerance float64) {
	t.Helper()
	if math.IsNaN(got) || math.IsInf(got, 0) || math.Abs(got-want) > tolerance {
		t.Fatalf("%s: got %.17g, independent reference %.17g, tolerance %g", label, got, want, tolerance)
	}
}

func TestStudentTIndependentNumericalReference(t *testing.T) {
	fixture := readIndependentReference(t)
	for _, row := range fixture.Criticals {
		got, err := studentTCritical(row[1], int(row[0]))
		if err != nil {
			t.Fatalf("critical n=%g confidence=%g: %v", row[0], row[1], err)
		}
		assertReferenceNear(t, "Student-t critical", got, row[2], 2e-10)
	}
	for _, row := range fixture.Sigma {
		for _, sampleSD := range []float64{0.1, 1, 10} {
			quantile, upper, err := upperSigmaBound(sampleSD, int(row[0]), 0.95)
			if err != nil {
				t.Fatalf("upper sigma n=%g sd=%g: %v", row[0], sampleSD, err)
			}
			assertReferenceNear(t, "chi-square lower quantile", quantile, row[1], 2e-10)
			assertReferenceNear(t, "upper sigma bound", upper, sampleSD*row[2], 2e-10)
		}
	}
	for _, row := range fixture.Powers {
		got, err := studentTPower(row[1], row[2], 1, int(row[0]))
		if err != nil {
			t.Fatalf("power n=%g confidence=%g standardized separation=%g: %v", row[0], row[1], row[2], err)
		}
		assertReferenceNear(t, "directional noncentral-t power", got, row[3], 2e-10)
	}
}

func TestStudentTIndependentUnitSelectionBoundaries(t *testing.T) {
	fixture := readIndependentReference(t)
	for _, row := range fixture.Boundaries {
		n, confidence, target, boundary := int(row[0]), row[1], row[2], row[3]
		for _, direction := range []float64{-1, 0, 1} {
			d := boundary + direction*1e-6
			want := n
			// Exact mathematical power equality is deliberately insufficient:
			// the versioned numerical margin requires the following unit.
			if direction <= 0 {
				want++
				if want > 50 {
					want = 0
				}
			}
			plan, err := deriveSampleSizeV2(0, 5, independentDesignOptions(confidence, target, d))
			if want == 0 {
				if err == nil {
					t.Fatalf("n=%d boundary=%g direction=%g: beyond-cap design accepted", n, boundary, direction)
				}
				continue
			}
			if err != nil || plan.FixedUnits != want || plan.FixedBlocks != 2*want || plan.RequiredValidUnits != want || len(plan.Candidates) != want-4 {
				t.Fatalf("n=%d boundary=%g direction=%g: selected %d, want %d, error %v", n, boundary, direction, plan.FixedUnits, want, err)
			}
		}
	}
	for _, example := range []struct {
		confidence, effect float64
		want               int
	}{
		{0.95, 0.4, 0}, {0.95, 0.5, 34}, {0.95, 0.75, 16},
		{0.95, 1, 10}, {0.95, 1.5, 6}, {0.95, 2, 5}, {0.99, 0.5, 0},
	} {
		plan, err := deriveSampleSizeV2(0, 5, independentDesignOptions(example.confidence, 0.8, example.effect))
		if example.want == 0 {
			if err == nil {
				t.Fatalf("independent cap rejection accepted: %+v", example)
			}
		} else if err != nil || plan.FixedUnits != example.want {
			t.Fatalf("independent selection %+v: units %d, error %v", example, plan.FixedUnits, err)
		}
	}
}

func independentDesignOptions(confidence, target, effect float64) Options {
	return Options{
		DesignID: "statistical-reference", ConfidenceLevel: confidence, PowerTarget: target,
		MinimumDetectableEffectPct: effect, MinimumNoiseScalePct: 1,
		AssumeIndependentNormalCenters: true,
	}
}

func TestStudentTIndependentConservativeNumericalPolicy(t *testing.T) {
	fixture := readIndependentReference(t)
	// This target reaches exactly n=50 and exposes the whole production trace.
	plan, err := deriveSampleSizeV2(0, 5, independentDesignOptions(0.95, 0.93, 0.5))
	if err != nil || plan.FixedUnits != 50 || len(plan.Candidates) != 46 {
		t.Fatalf("full-range numerical trace: units=%d error=%v", plan.FixedUnits, err)
	}
	if plan.NumericalPowerMargin != 1e-8 {
		t.Fatal("versioned numerical margin changed")
	}
	for _, row := range fixture.Powers {
		if row[1] != 0.95 || row[2] != 0.5 {
			continue
		}
		candidate := plan.Candidates[int(row[0])-5]
		difference := row[3] - candidate.PlanningPower
		// The 1e-8 subtraction and downward 1e-10 grid must never inflate
		// oracle power. Allow 5e-13 for quadrature/kernel differences.
		if difference < 1e-8-5e-13 || difference > 1.01e-8+5e-13 {
			t.Fatalf("n=%g: power %g is not conservative relative to oracle %g (gap %g)", row[0], candidate.PlanningPower, row[3], difference)
		}
		if candidate.Units != int(row[0]) || candidate.DegreesOfFreedom != int(row[0])-1 {
			t.Fatal("production trace does not enumerate complete independent units")
		}
	}
}

// A test-only PRNG, unrelated to the benchmark randomization implementation.
// Its exact integer sequence and open-interval uniform mapping are shared by
// the Python reference; Box-Muller supplies independent normal unit centers.
type independentNormals struct {
	state uint64
	spare float64
	has   bool
}

func (r *independentNormals) uniform() float64 {
	r.state += 0x9e3779b97f4a7c15
	z := r.state
	z = (z ^ (z >> 30)) * 0xbf58476d1ce4e5b9
	z = (z ^ (z >> 27)) * 0x94d049bb133111eb
	z ^= z >> 31
	return (float64(z>>11) + 0.5) / 9007199254740992
}

func (r *independentNormals) normal() float64 {
	if r.has {
		r.has = false
		return r.spare
	}
	radius := math.Sqrt(-2 * math.Log(r.uniform()))
	angle := 2 * math.Pi * r.uniform()
	r.spare = radius * math.Sin(angle)
	r.has = true
	return radius * math.Cos(angle)
}

func independentMoments(values []float64) (mean, sd float64) {
	for _, value := range values {
		mean += value
	}
	mean /= float64(len(values))
	// Two-pass centered arithmetic is independent of the prefix-sum MC kernel.
	for _, value := range values {
		sd += (value - mean) * (value - mean)
	}
	sd = math.Sqrt(sd / float64(len(values)-1))
	return mean, sd
}

func assertMonteCarloRate(t *testing.T, label string, count, replicates int, probability float64) {
	t.Helper()
	// Fixed in advance, including the family of all n=5..50 and confidence
	// levels: six binomial standard errors plus two observations. This tests
	// Monte Carlo consistency, not a universal or achieved-power guarantee.
	tolerance := 6*math.Sqrt(probability*(1-probability)/float64(replicates)) + 2/float64(replicates)
	assertReferenceNear(t, label, float64(count)/float64(replicates), probability, tolerance)
}

func TestUnitCenterMeanIndependentCoverageAndPower(t *testing.T) {
	fixture := readIndependentReference(t)
	if fixture.MC.Seed != 20260908 || fixture.MC.Replicates != 20000 {
		t.Fatal("Monte Carlo plan changed without an explicit test update")
	}
	const replicates = 20000
	confidences := [...]float64{0.8, 0.95, 0.99}
	effects := [...]float64{0, 0.5, 1}
	var critical [46][3]float64
	var upperFactor [46]float64
	var counts [46][3][4]int
	var upperCovered [46]int
	powers := make(map[[3]float64]float64)
	for _, row := range fixture.Powers {
		powers[[3]float64{row[0], row[1], row[2]}] = row[3]
	}
	for index := range critical {
		n := index + 5
		for c, confidence := range confidences {
			var err error
			critical[index][c], err = studentTCritical(confidence, n)
			if err != nil {
				t.Fatal(err)
			}
		}
		_, upper, err := upperSigmaBound(1, n, 0.95)
		if err != nil {
			t.Fatal(err)
		}
		upperFactor[index] = upper
	}
	rng := independentNormals{state: fixture.MC.Seed}
	var center, correlated [50]float64
	var meanSamples, blockMedians, centerMedians [replicates]float64
	badDependence, badSkewness := 0, 0
	for repetition := 0; repetition < replicates; repetition++ {
		for j := range center {
			center[j] = rng.normal()
		}
		sum, squares := 0.0, 0.0
		for j, value := range center {
			sum += value
			squares += value * value
			n := j + 1
			if n < 5 {
				continue
			}
			index := n - 5
			mean := sum / float64(n)
			sd := math.Sqrt((squares - float64(n)*mean*mean) / float64(n-1))
			se := sd / math.Sqrt(float64(n))
			if sd*upperFactor[index] >= 1 {
				upperCovered[index]++
			}
			for c, confidence := range confidences {
				margin := critical[index][c] * se
				if math.Abs(mean) <= margin {
					counts[index][c][0]++
				}
				for d, effect := range effects {
					// Source effects are positive for improvement. Regression
					// rejects when the upper CI is below the negative boundary.
					if mean-effect+margin < 0 {
						counts[index][c][d+1]++
					}
				}
				// Exercise the exported analysis on independent sample realizations
				// across every n/confidence, including correlated block effects.
				if repetition < 3 {
					units := make([]NoiseUnit, n)
					for k := range units {
						anti := 10 + 3*math.Sin(float64(k))
						units[k] = NoiseUnit{Unit: k + 1, ABEffectPct: center[k] + anti, BAEffectPct: center[k] - anti, CenterEffectPct: ((center[k] + anti) + (center[k] - anti)) / 2}
					}
					analysis, err := AnalyzeUnitCenters(units, confidence)
					if err != nil {
						t.Fatal(err)
					}
					if analysis.UnitsN != n {
						t.Fatal("analysis counted blocks instead of independent units")
					}
					assertReferenceNear(t, "analysis mean", analysis.MeanEffectPct, mean, 2e-10)
					assertReferenceNear(t, "analysis sample sd", analysis.SampleStddevPct, sd, 2e-10)
					assertReferenceNear(t, "analysis se", analysis.SEPct, se, 2e-10)
					assertReferenceNear(t, "analysis lower bound", analysis.CILowPct, mean-margin, 2e-10)
					assertReferenceNear(t, "analysis upper bound", analysis.CIHighPct, mean+margin, 2e-10)
					for k := range units {
						ab, ba := units[k].ABEffectPct-1, units[k].BAEffectPct-1
						units[k].ABEffectPct, units[k].BAEffectPct = ab, ba
						units[k].CenterEffectPct = (ab + ba) / 2
					}
					regression, err := AnalyzeUnitCenters(units, confidence)
					if err != nil {
						t.Fatal(err)
					}
					assertReferenceNear(t, "negative regression upper bound", regression.CIHighPct, mean-1+margin, 2e-10)
				}
			}
		}
		meanSamples[repetition] = sum / 50
		blocks := make([]float64, 0, 100)
		orderedCenters := append([]float64(nil), center[:]...)
		for _, value := range center {
			blocks = append(blocks, value+10, value-10)
		}
		sort.Float64s(blocks)
		sort.Float64s(orderedCenters)
		blockMedians[repetition] = (blocks[49] + blocks[50]) / 2
		centerMedians[repetition] = (orderedCenters[24] + orderedCenters[25]) / 2
		for j, value := range center {
			correlated[j] = value
			if j > 0 {
				correlated[j] = 0.7*correlated[j-1] + math.Sqrt(0.51)*value
			}
		}
		badMean, badSD := independentMoments(correlated[:])
		if math.Abs(badMean) <= critical[45][1]*badSD/math.Sqrt(50) {
			badDependence++
		}
		var skewed [5]float64
		for j := range skewed {
			skewed[j] = math.Exp(center[j]) - math.Exp(0.5)
		}
		badMean, badSD = independentMoments(skewed[:])
		if math.Abs(badMean) <= critical[0][1]*badSD/math.Sqrt(5) {
			badSkewness++
		}
	}
	for index := range critical {
		assertMonteCarloRate(t, "95 percent upper sigma coverage", upperCovered[index], replicates, 0.95)
		for c, confidence := range confidences {
			assertMonteCarloRate(t, "mean CI coverage", counts[index][c][0], replicates, confidence)
			for d, effect := range effects {
				p, ok := powers[[3]float64{float64(index + 5), confidence, effect}]
				if !ok {
					t.Fatal("independent power reference missing")
				}
				assertMonteCarloRate(t, "directional rejection power", counts[index][c][d+1], replicates, p)
			}
		}
	}
	_, observedMeanSD := independentMoments(meanSamples[:])
	_, blockMedianSD := independentMoments(blockMedians[:])
	_, centerMedianSD := independentMoments(centerMedians[:])
	// Counterexample from the audit: offsets cancel for center means, while
	// the flattened-block median has over 2.5 times the legacy assumed variance.
	assertReferenceNear(t, "normal center-mean sampling sd", observedMeanSD, 1/math.Sqrt(50), 0.004)
	legacySE := math.Sqrt(math.Pi / 100)
	if math.Pow(blockMedianSD/legacySE, 2) <= 2.5 || blockMedianSD <= 1.5*centerMedianSD {
		t.Fatal("the audit's flattened-block median counterexample was not reproduced")
	}
	if float64(badDependence)/replicates >= 0.8 || float64(badSkewness)/replicates >= 0.93 {
		t.Fatal("out-of-model controls did not demonstrate their coverage failures")
	}
	t.Logf("seed=%d replicates=%d: 552 iid-normal coverage/power cells and 46 sigma-bound cells; order counterexample variance ratio %.6f; outside-model AR1 coverage %.5f, skewed n5 coverage %.5f", fixture.MC.Seed, replicates, math.Pow(blockMedianSD/legacySE, 2), float64(badDependence)/replicates, float64(badSkewness)/replicates)
}
