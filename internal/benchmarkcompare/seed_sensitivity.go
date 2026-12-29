package benchmarkcompare

import (
	"fmt"
	"math"
	"slices"
	"strings"

	"github.com/r314tive/postgres-experiment-workbench/internal/benchmarkeffect"
)

const maxSeedUnits = 256

type seedRisk struct {
	status, decision                riskRange
	adverse, nonpositive, aboveBand []int
}

// seedRisk conditions on the recorded comparison, not on a hypothetical
// infinite-resample verdict. Its model makes fresh independent draws of
// whole units. No seeds are tried and no result is reclassified.
func (a PairedAnalysis) seedRisk() (seedRisk, bool) {
	var r seedRisk
	if a.Design != pairedDesign || a.BootstrapMethod != PairedBootstrapMethod ||
		!a.HasEstimate() || a.RegressionThresholdPct == nil ||
		a.UnitsN > maxSeedUnits || a.TotalUnits != len(a.UnitEffects) || a.BlocksN != 2*a.UnitsN {
		return r, false
	}
	options := PairedOptions{
		Direction: a.Direction, RegressionThresholdPct: a.RegressionThresholdPct,
		MinUnits: a.MinUnits, BootstrapResamples: a.BootstrapResamples, ConfidenceLevel: a.ConfidenceLevel,
	}
	if len(validatePairedOptions(options)) != 0 {
		return r, false
	}
	reverse := a.Direction == "lower"
	adverse, favorable := pairedLogBounds(*a.RegressionThresholdPct, a.Direction)
	points := func(z float64) float64 {
		x := 100 * z
		if reverse {
			x = -x
		}
		if x < 0 {
			return benchmarkeffect.SnapBoundary(x, -adverse)
		}
		return benchmarkeffect.SnapBoundary(x, favorable)
	}
	bad := func(z float64) bool { return points(z) < adverse }
	nonpositive := func(z float64) bool { return points(z) <= 0 }
	inBandOrBelow := func(z float64) bool { return points(z) <= favorable }
	values := make([]float64, 0, a.UnitsN)
	for i, u := range a.UnitEffects {
		if u.UnitIndex != i+1 {
			return seedRisk{}, false
		}
		if !u.Eligible {
			continue
		}
		if u.LogRatio == nil || !finitePaired(100*(*u.LogRatio)) || len(values) == a.UnitsN {
			return seedRisk{}, false
		}
		z := *u.LogRatio
		values = append(values, z)
		if bad(z) {
			r.adverse = append(r.adverse, u.UnitIndex)
		}
		if nonpositive(z) {
			r.nonpositive = append(r.nonpositive, u.UnitIndex)
		}
		if !inBandOrBelow(z) {
			r.aboveBand = append(r.aboveBand, u.UnitIndex)
		}
	}
	if len(values) != a.UnitsN {
		return seedRisk{}, false
	}
	slices.Sort(values)
	if reverse {
		slices.Reverse(values)
	}

	low, high := (1-a.ConfidenceLevel)/2, 1-(1-a.ConfidenceLevel)/2
	if reverse {
		low, high = high, low
	}
	atCut := func(hit func(float64) bool) func(float64) riskRange {
		p := medianMass(values, hit)
		return func(q float64) riskRange {
			risk := endpointRisk(a.BootstrapResamples, p, q, reverse)
			return resolveCrossing(risk, values, hit, a.BootstrapResamples, q)
		}
	}
	loss := atCut(bad)
	lowBad := loss(low)
	highBad := loss(high)
	switch a.Status {
	case "failed":
		if a.Decision != "regressed" {
			return seedRisk{}, false
		}
		r.status = highBad.complement()
		r.decision = r.status
	case "inconclusive":
		if a.Decision != "inconclusive" {
			return seedRisk{}, false
		}
		// A pass (low not adverse) and a failure (high adverse) are disjoint.
		r.status = disjointRisk(lowBad.complement(), highBad)
		r.decision = r.status
	case "passed":
		r.status = lowBad
		notImproved := atCut(nonpositive)(low)
		switch a.Decision {
		case "improved":
			r.decision = notImproved
		case "equivalent-within-threshold", "no-regression":
			// A change of status or a positive low endpoint already
			// changes the name. The high endpoint can also change the
			// name. Bound the union without assuming independence.
			first := disjointRisk(lowBad, notImproved.complement())
			second := atCut(inBandOrBelow)(high)
			if a.Decision == "equivalent-within-threshold" {
				second = second.complement()
			}
			r.decision = riskRange{max(first.low, second.low), min(1, first.high+second.high)}
		default:
			return seedRisk{}, false
		}
	default:
		return seedRisk{}, false
	}
	return r, true
}

func disjointRisk(a, b riskRange) riskRange {
	return riskRange{min(1, a.low+b.low), min(1, a.high+b.high)}
}

func (r riskRange) String() string {
	if r.high < 0.0001 {
		return "<0.01%"
	}
	if r.low > 0.9999 {
		return ">99.99%"
	}
	if r.low == r.high {
		return fmt.Sprintf("~%.2f%%", 100*r.low)
	}
	// Round the numerical bounds outwards.
	return fmt.Sprintf("%.2f..%.2f%%", math.Floor(10000*r.low)/100, math.Ceil(10000*r.high)/100)
}

func unitIDs(ids []int) string {
	if len(ids) == 0 {
		return ""
	}
	const limit = 8
	var s strings.Builder
	for i, id := range ids[:min(len(ids), limit)] {
		if i > 0 {
			s.WriteString(",")
		}
		fmt.Fprint(&s, id)
	}
	if len(ids) > limit {
		s.WriteString(",...")
	}
	return " (units " + s.String() + ")"
}

// SeedSensitivity describes Monte Carlo variability for a verified 4.1
// analysis. The caller must check the version: 4.0 used the same method
// identifier with platform-dependent rounding.
func (a PairedAnalysis) SeedSensitivity() string {
	if a.HasEstimate() && a.BootstrapMethod == PairedBootstrapMethod && a.RegressionThresholdPct != nil && a.UnitsN > maxSeedUnits {
		return fmt.Sprintf("unavailable above %d eligible units", maxSeedUnits)
	}
	r, ok := a.seedRisk()
	if !ok {
		return ""
	}
	s := fmt.Sprintf("fixed units, B=%d, independent resampling: status change %s; decision change (including status) %s\n  Loss > %g%% in %d/%d%s",
		a.BootstrapResamples, r.status, r.decision, *a.RegressionThresholdPct, len(r.adverse), a.UnitsN, unitIDs(r.adverse))
	if r.decision.high > r.status.high+0.0001 {
		s += fmt.Sprintf("; no gain in %d/%d%s", len(r.nonpositive), a.UnitsN, unitIDs(r.nonpositive))
		if a.Decision != "improved" {
			s += fmt.Sprintf("; gain above margin in %d/%d%s", len(r.aboveBand), a.UnitsN, unitIDs(r.aboveBand))
		}
	}
	return s
}
