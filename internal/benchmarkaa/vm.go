package benchmarkaa

import (
	"fmt"
	"math"
	"path/filepath"
	"slices"
	"strings"

	q "github.com/r314tive/postgres-experiment-workbench/internal/benchmarkqualify"
	"github.com/r314tive/postgres-experiment-workbench/internal/pgbenchresult"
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
	var a, b, ab, ba []float64
	for i, x := range r.Blocks {
		if x.Status != "complete" || x.PlannedOrder != [2]string{"AB", "BA"}[i%2] || x.ArmAValue == nil || x.ArmBValue == nil || *x.ArmAValue <= 0 || *x.ArmBValue <= 0 {
			m.reject("incomplete or non-positive block")
			return
		}
		a = append(a, *x.ArmAValue)
		b = append(b, *x.ArmBValue)
		ratio := b[i] / a[i]
		if !finite(ratio) || ratio <= 0 {
			m.reject("invalid block ratio")
			return
		}
		if i%2 == 0 {
			ab = append(ab, ratio)
			continue
		}
		ba = append(ba, ratio)
		unit := math.Sqrt(ab[i/2]) * math.Sqrt(ratio)
		if !finite(unit) {
			m.reject("invalid unit ratio")
			return
		}
		m.UnitRatios = append(m.UnitRatios, unit)
		m.checkRatio(fmt.Sprintf("unit %d", i/2+1), unit)
	}
	m.checkMedians("ab_median_b_over_a", ab, []float64{1})
	m.checkMedians("ba_median_b_over_a", ba, []float64{1})
	for i, arm := range [][]float64{a, b} {
		name := []string{"a", "b"}[i]
		mid := len(arm) / 2
		m.checkMedians(name+"_late_over_early", arm[mid:], arm[:mid])
		stats, err := pgbenchresult.Summarize(arm)
		if err != nil || stats.CVPct == nil || !finite(*stats.CVPct) {
			m.reject(name + ": unavailable CV")
			continue
		}
		m.Metrics[name+"_cv_pct"] = *stats.CVPct
		if *stats.CVPct > 10 {
			m.reject(name + ": CV above 10%")
		}
	}
}

func (m *VMReport) checkMedians(key string, num, den []float64) {
	x, e1 := median(num)
	y, e2 := median(den)
	if e1 != nil || e2 != nil || y <= 0 || !finite(x/y) {
		m.reject(key + ": invalid median")
		return
	}
	m.Metrics[key] = x / y
	m.checkRatio(key, x/y)
}

func (m *VMReport) checkRatio(key string, x float64) {
	if x < 0.97 || x > 1.03 {
		m.reject(key + ": outside [0.97, 1.03]")
	}
}
