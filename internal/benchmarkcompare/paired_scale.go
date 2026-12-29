package benchmarkcompare

import (
	"fmt"
	"math"
	"sort"

	"github.com/r314tive/postgres-experiment-workbench/internal/benchmarkeffect"
	"github.com/r314tive/postgres-experiment-workbench/internal/pgbenchresult"
)

// logCenter is benchmarkeffect.LogCenter for validated paired observations,
// with a fixed rounding rule for each operation in the report.
func (m pairedMath) logCenter(unit CounterbalanceUnit) float64 {
	a, ae := math.Frexp(unit.AB.Baseline)
	b, be := math.Frexp(unit.BA.Baseline)
	c, ce := math.Frexp(unit.AB.Candidate)
	d, de := math.Frexp(unit.BA.Candidate)
	shift := ce + de - ae - be
	if shift > 2 || shift < -2 {
		return m.madd(float64(shift), math.Ln2, m.log(c*d)-m.log(a*b)) / 2
	}
	c = math.Ldexp(c, shift)
	x, y := float64(a*b), float64(c*d)
	// Historical arm64 contracted y-a*b before adding both residuals,
	// counting the baseline residual twice even for identical observations.
	diff := y - x
	if m == legacyARM64 {
		diff = math.FMA(-a, b, y)
	}
	diff += math.FMA(c, d, -y) - math.FMA(a, b, -x)
	if diff < 0 {
		return -m.log1p(-diff/y) / 2
	}
	return m.log1p(diff/x) / 2
}

func (m pairedMath) percent(z float64, direction string) (float64, error) {
	return benchmarkeffect.DirectedPoints(m.expm1(z), direction)
}

func (m pairedMath) interval(low, high float64, direction string) (float64, float64, error) {
	if low > high {
		return 0, 0, fmt.Errorf("reversed log interval")
	}
	if direction == "lower" {
		low, high = high, low
	}
	a, err := m.percent(low, direction)
	if err != nil {
		return 0, 0, err
	}
	b, err := m.percent(high, direction)
	return a, b, err
}

// All samples passed here are nonempty and finite. Sorting a copy keeps
// the original index order intact for the seeded cluster draws.
func (m pairedMath) percentile(values []float64, p float64) (float64, error) {
	if m == nativeDiagnostics {
		return pgbenchresult.PercentileType7(values, p)
	}
	sorted := append([]float64(nil), values...)
	sort.Float64s(sorted)
	n := float64(len(sorted) - 1)
	position := float64(p * n)
	lo, hi := int(math.Floor(position)), int(math.Ceil(position))
	if lo == hi {
		return sorted[lo], nil
	}
	fraction := m.madd(p, n, -float64(lo))
	value := m.madd(fraction, sorted[hi]-sorted[lo], sorted[lo])
	if !finitePaired(value) {
		return 0, fmt.Errorf("percentile interpolation overflowed finite float64 range")
	}
	return value, nil
}
