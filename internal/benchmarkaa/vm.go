package benchmarkaa

import (
	"fmt"
	"math/big"
	"path/filepath"
	"slices"
	"strings"

	q "github.com/r314tive/postgres-experiment-workbench/internal/benchmarkqualify"
)

// VMReport describes a past A/A window only. It is never a host credential.
type VMReport struct {
	Profile    string `json:"profile"`
	RunID      string `json:"run_id"`
	Digest     string `json:"aa_digest"`
	StrictHost string `json:"strict_host"`
	StrictAA   string `json:"strict_aa"`
	Clock      string `json:"guest_clocksource"`
	// Repeatable applies only to the 3% band, even when the A/A
	// bootstrap interval excludes zero.
	Warnings   []string           `json:"warnings,omitempty"`
	Repeatable bool               `json:"repeatable"`
	Reasons    []string           `json:"reasons"`
	UnitRatios []float64          `json:"unit_b_over_a,omitempty"`
	Metrics    map[string]float64 `json:"metrics,omitempty"`
}

// VMProfile requires full transitive A/A verification. Bind re-read records
// to the exact digests reconstructed by Verify, even on a mutable filesystem.
func VMProfile(root, input string) (VMReport, error) {
	v, err := Verify(root, input)
	if err != nil {
		return VMReport{}, err
	}
	if !v.Valid || v.Result == nil {
		return VMReport{}, fmt.Errorf("invalid A/A evidence: %s", strings.Join(v.Issues, "; "))
	}
	r := v.Result
	assessment := r.Qualification.Assessment
	report := VMReport{
		Profile: "linux-vm-aa/v1", RunID: r.RunID, Digest: r.Digest,
		StrictHost: assessment.Status, StrictAA: r.Status,
		Reasons: []string{}, Metrics: map[string]float64{},
	}
	for _, item := range []struct{ name, digest string }{{"before", assessment.BeforeArtifactDigest}, {"after", assessment.AfterArtifactDigest}} {
		a, ok := loadQualification(&v, filepath.Join(v.Dir, "qualification", item.name+".json"), item.name)
		if !ok || a.Digest != item.digest {
			return VMReport{}, fmt.Errorf("%s qualification invalid or changed", item.name)
		}
		report.checkHost(item.name, a)
	}
	report.checkRun(*r)
	report.Repeatable = len(report.Reasons) == 0
	return report, nil
}

func (m *VMReport) reject(reason string) { m.Reasons = append(m.Reasons, reason) }

func (m *VMReport) checkHost(label string, a q.Artifact) {
	p := a.Policy
	if !q.DecisionProfileComplete(p) || p.RequiredClocksource != "tsc" || p.RequiredGovernor != "performance" || p.RequiredClientPlacement != "same-host" ||
		*p.MinMemoryAvailablePct < 25 || *p.MinStorageAvailablePct < 30 || *p.MaxLoad1PerCPU > 0.5 {
		m.reject(label + ": strict reference policy required")
	}
	host := q.ProjectStableHostClass(a.Snapshot)
	clock := host.Clocksource.Value
	if label == "before" {
		m.Clock = clock
	}
	if host.OS.Value != "linux" || host.Clocksource.Availability != q.AvailabilityObserved || clock != m.Clock ||
		!slices.Contains([]string{"hyperv_clocksource_tsc_page", "hyperv_clocksource_msr", "kvm-clock"}, clock) ||
		host.Governors.Availability != q.AvailabilityUnavailable {
		m.reject(label + ": expected stable Linux guest clock and unavailable CPUFreq")
	}
	var failed []string
	for _, c := range a.Checks {
		if c.Status != q.CheckPassed {
			failed = append(failed, c.Gate)
		}
	}
	slices.Sort(failed)
	if !slices.Equal(failed, []string{"required_clocksource", "required_governor"}) {
		m.reject(fmt.Sprintf("%s: unexpected failed checks %v", label, failed))
	}
}

func (m *VMReport) checkRun(r Result) {
	// Fail closed on any additional reason, including chronology, policy,
	// stable-class, series CV or schedule failures. Never edit either verdict.
	expected := []string{`after recorded verdict is "unqualified", want "qualified"`, `before recorded verdict is "unqualified", want "qualified"`}
	if r.Status != "incomplete" || r.Qualification.Assessment.Status != q.BookendStatusUnqualified ||
		!slices.Equal(r.Qualification.Assessment.Reasons, expected) || !slices.Equal(r.Reasons, expected) ||
		r.EffectiveSettings.Status != "verified-equal" || r.Diagnostics.Status != "complete" {
		m.reject("strict A/A failures beyond the expected VM bookends: " + strings.Join(r.Reasons, "; "))
	}
	d := r.Diagnostics
	if d.CILowPct != nil && d.CIHighPct != nil {
		m.Metrics["aa_ci_low_pct"] = *d.CILowPct
		m.Metrics["aa_ci_high_pct"] = *d.CIHighPct
		m.Metrics["aa_confidence_level"] = d.ConfidenceLevel
		if *d.CILowPct > 0 || *d.CIHighPct < 0 {
			m.Warnings = append(m.Warnings, "A/A bootstrap interval excludes zero despite identical treatments. Do not infer small effects from this window.")
		}
	} else {
		m.reject("missing A/A interval")
	}
	if len(r.Blocks) < 12 || len(r.Blocks)%2 != 0 {
		m.reject("need at least six complete AB/BA units")
		return
	}
	var a, b []float64
	var ab, ba []*big.Rat
	for i, x := range r.Blocks {
		if x.Status != "complete" || x.PlannedOrder != [2]string{"AB", "BA"}[i%2] || x.ArmAValue == nil || x.ArmBValue == nil || *x.ArmAValue <= 0 || *x.ArmBValue <= 0 {
			m.reject("incomplete or non-positive block")
			return
		}
		a = append(a, *x.ArmAValue)
		b = append(b, *x.ArmBValue)
		if !finite(a[i]) || !finite(b[i]) {
			m.reject("invalid block ratio")
			return
		}
		ratio := new(big.Rat).Quo(new(big.Rat).SetFloat64(b[i]), new(big.Rat).SetFloat64(a[i]))
		if i%2 == 0 {
			ab = append(ab, ratio)
			continue
		}
		ba = append(ba, ratio)
		// Compare the product with the squared bounds, not a rounded
		// product of square roots. The latter can reject an exact 3% tie.
		product := new(big.Rat).Mul(ab[i/2], ratio)
		root := new(big.Float).SetPrec(128).SetRat(product)
		unit, _ := root.Sqrt(root).Float64()
		if !finite(unit) || unit <= 0 {
			m.reject("invalid unit ratio")
			return
		}
		m.UnitRatios = append(m.UnitRatios, unit)
		if product.Cmp(big.NewRat(97*97, 10000)) < 0 || product.Cmp(big.NewRat(103*103, 10000)) > 0 {
			m.reject(fmt.Sprintf("unit %d: outside [0.97, 1.03]", i/2+1))
		}
	}
	m.checkRatio("ab_median_b_over_a", vmMedian(ab))
	m.checkRatio("ba_median_b_over_a", vmMedian(ba))
	for i, arm := range [][]float64{a, b} {
		name := []string{"a", "b"}[i]
		mid := len(arm) / 2
		values := make([]*big.Rat, len(arm))
		for i, value := range arm {
			values[i] = new(big.Rat).SetFloat64(value)
		}
		m.checkRatio(name+"_late_over_early", new(big.Rat).Quo(vmMedian(values[mid:]), vmMedian(values[:mid])))
		cv2 := vmSquaredCVPct(values)
		root := new(big.Float).SetPrec(128).SetRat(cv2)
		m.Metrics[name+"_cv_pct"], _ = root.Sqrt(root).Float64()
		if cv2.Cmp(big.NewRat(100, 1)) > 0 {
			m.reject(name + ": CV above 10%")
		}
	}
}

// For n positive measurements with sum S and sum of squares Q,
// sample CV squared is n(nQ-S²)/((n-1)S²). Compare in squared percent
// before rounding: a sample exactly at 10% must pass in any order.
func vmSquaredCVPct(values []*big.Rat) *big.Rat {
	var sum, squares, square big.Rat
	for _, v := range values {
		sum.Add(&sum, v)
		squares.Add(&squares, square.Mul(v, v))
	}
	n := int64(len(values))
	sum.Mul(&sum, &sum)
	squares.Mul(&squares, big.NewRat(n, 1))
	squares.Sub(&squares, &sum)
	squares.Quo(&squares, &sum)
	return squares.Mul(&squares, big.NewRat(10000*n, n-1))
}

// The profile owns these nonempty slices. Never reorder the recorded blocks.
func vmMedian(v []*big.Rat) *big.Rat {
	slices.SortFunc(v, (*big.Rat).Cmp)
	i := len(v) / 2
	if len(v)%2 != 0 {
		return v[i]
	}
	sum := new(big.Rat).Add(v[i-1], v[i])
	return sum.Quo(sum, big.NewRat(2, 1))
}

func (m *VMReport) checkRatio(key string, ratio *big.Rat) {
	x, _ := ratio.Float64()
	if !finite(x) || x <= 0 {
		m.reject(key + ": invalid median")
		return
	}
	m.Metrics[key] = x
	if ratio.Cmp(big.NewRat(97, 100)) < 0 || ratio.Cmp(big.NewRat(103, 100)) > 0 {
		m.reject(key + ": outside [0.97, 1.03]")
	}
}
