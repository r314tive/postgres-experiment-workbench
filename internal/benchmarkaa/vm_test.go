package benchmarkaa

import (
	"math"
	"math/big"
	"os"
	"path/filepath"
	"strings"
	"testing"

	q "github.com/r314tive/postgres-experiment-workbench/internal/benchmarkqualify"
	"github.com/r314tive/postgres-experiment-workbench/internal/speccatalog"
)

func TestVMProfilePreservesStrictFailure(t *testing.T) {
	root := t.TempDir()
	writeAACatalog(t, root)
	file := filepath.Join(root, "benchmarks", "aa", "calibration.env")
	spec, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	writeAAFile(t, file, strings.ReplaceAll(string(spec), "TRIALS=10", "TRIALS=12"))
	opts := syntheticAAOptions(t)
	p := &opts.Qualification.Policy
	*p.MinMemoryAvailablePct = 25
	*p.MinStorageAvailablePct = 30
	*p.MaxLoad1PerCPU = 0.5
	opts.InspectHost = func(in q.InspectOptions) (q.Artifact, error) {
		fixture := syntheticAAOptions(t).Qualification
		fixture.RecordedAt = in.RecordedAt
		a, err := syntheticAAQualification(fixture)
		if err != nil {
			return a, err
		}
		a.Policy = in.Policy
		a.Snapshot.Clock.Clocksource.Value = "hyperv_clocksource_tsc_page"
		a.Snapshot.Power.Governors = q.StringListObservation{Availability: q.AvailabilityUnavailable, Source: "sysfs"}
		a.Checks[0].Requirement = ">= 25"
		a.Checks[1].Requirement = ">= 30"
		a.Checks[2].Requirement = "<= 0.5"
		a.Checks[3].Status = q.CheckFailed
		a.Checks[3].Observation = a.Snapshot.Clock.Clocksource.Value
		a.Checks[4].Status = q.CheckFailed
		a.Checks[4].Observation = "unavailable"
		a.Verdict = q.VerdictUnqualified
		a.Reasons = []string{"required_clocksource failed: observed hyperv_clocksource_tsc_page; require = tsc", "required_governor failed: observed unavailable; require contains performance"}
		a.SnapshotDigest, err = aaJSONDigest(a.Snapshot)
		if err != nil {
			return a, err
		}
		a.Digest = ""
		a.Digest, err = aaJSONDigest(a)
		return a, err
	}
	r, err := Run(root, speccatalog.New(root), "aa/calibration", opts)
	if err == nil || r.Status != "incomplete" {
		t.Fatalf("expected strict failure: %s %v", r.Status, err)
	}
	report, err := VMProfile(root, r.RunID)
	if err != nil || !report.Repeatable || report.StrictHost != "unqualified" || report.StrictAA != "incomplete" || len(report.UnitRatios) != 6 {
		t.Fatalf("%+v %v", report, err)
	}
	low, high := 0.5, 1.5
	r.Diagnostics.CILowPct = &low
	r.Diagnostics.CIHighPct = &high
	warning := VMReport{Metrics: map[string]float64{}}
	warning.checkRun(r)
	if len(warning.Warnings) != 1 || len(warning.Reasons) != 0 {
		t.Fatalf("expected separate directional warning: %+v", warning)
	}
	v, err := Verify(root, r.RunID)
	if err != nil || !v.Valid || v.Result.Digest != r.Digest {
		t.Fatal("profile changed strict evidence")
	}
	writeAAFile(t, filepath.Join(r.ArtifactDir, "blocks.tsv"), "changed")
	if got, err := VMProfile(root, r.RunID); err == nil || got.Repeatable {
		t.Fatal("accepted corrupt evidence")
	}
}

func quietVMWindow() Result {
	r := Result{Status: "incomplete", Reasons: []string{`after recorded verdict is "unqualified", want "qualified"`, `before recorded verdict is "unqualified", want "qualified"`}}
	r.Qualification.Assessment = q.BookendAssessment{Status: "unqualified", Reasons: r.Reasons}
	r.EffectiveSettings.Status = "verified-equal"
	r.Diagnostics.Status = "complete"
	zero := 0.
	r.Diagnostics.CILowPct = &zero
	r.Diagnostics.CIHighPct = &zero
	for i := 0; i < 12; i++ {
		a, b := 100., 100.
		r.Blocks = append(r.Blocks, Block{Status: "complete", PlannedOrder: [2]string{"AB", "BA"}[i%2], ArmAValue: &a, ArmBValue: &b})
	}
	return r
}

func TestVMClosedUnitBoundaries(t *testing.T) {
	// Each first unit is exactly on the limit. The other five are neutral.
	for _, tc := range []struct{ a, b, c, d, limit, outside float64 }{
		{2200, 2037, 2100, 2134, .97, 0},
		{1500, 1442, 1400, 1545, 1.03, math.Inf(1)},
	} {
		r := quietVMWindow()
		for _, x := range r.Blocks {
			*x.ArmAValue, *x.ArmBValue = tc.a, tc.a
		}
		*r.Blocks[0].ArmBValue = tc.b
		*r.Blocks[1].ArmAValue = tc.c
		for _, d := range []float64{tc.d, math.Nextafter(tc.d, tc.outside)} {
			*r.Blocks[1].ArmBValue = d
			m := VMReport{Metrics: map[string]float64{}}
			m.checkRun(r)
			if d == tc.d {
				if len(m.Reasons) != 0 || len(m.UnitRatios) != 6 || m.UnitRatios[0] != tc.limit {
					t.Fatalf("rejected exact %g: %+v", tc.limit, m)
				}
			} else if len(m.Reasons) != 1 || !strings.Contains(m.Reasons[0], "unit 1:") {
				t.Fatalf("wrong result beyond %g: %+v", tc.limit, m)
			}
		}
	}
}

func TestVMOrderMedianBeforeRounding(t *testing.T) {
	// Both values round to 1.03. Only one is inside the band.
	for _, n := range []int64{0, 1} {
		values := []*big.Rat{big.NewRat(10600000000000000+n, 10000000000000000), big.NewRat(1, 1)}
		m := VMReport{Metrics: map[string]float64{}}
		m.checkRatio("test", vmMedian(values))
		if m.Metrics["test"] != 1.03 || int64(len(m.Reasons)) != n {
			t.Fatalf("n=%d: %+v", n, m)
		}
	}
}

func TestVMClosedSampleCV(t *testing.T) {
	// With the peak at 120, mean=100, sum of squared deviations=1100
	// and both half medians are 100. Floating updates can put CV above 10%.
	for _, peak := range []float64{math.Nextafter(120, 0), 120, math.Nextafter(120, 121)} {
		r := quietVMWindow()
		for i, v := range []float64{100, 107, 101, 80, 100, 90, peak, 110, 100, 93, 100, 99} {
			*r.Blocks[i].ArmAValue = v
			*r.Blocks[i].ArmBValue = v
		}
		m := VMReport{Metrics: map[string]float64{}}
		m.checkRun(r)
		if peak <= 120 && len(m.Reasons) != 0 ||
			peak == 120 && (m.Metrics["a_cv_pct"] != 10 || m.Metrics["b_cv_pct"] != 10) ||
			peak > 120 && strings.Join(m.Reasons, "; ") != "a: CV above 10%; b: CV above 10%" {
			t.Fatalf("peak %.17g: %+v", peak, m)
		}
	}
}

func TestVMNoiseAndMissingEvidence(t *testing.T) {
	for _, tc := range []struct {
		name, want string
		mutate     func(*Result)
	}{
		{"too few", "six complete", func(r *Result) { r.Blocks = r.Blocks[:10] }},
		{"missing", "incomplete", func(r *Result) { r.Blocks[0].ArmAValue = nil }},
		{"single bad unit", "unit 1:", func(r *Result) { *r.Blocks[0].ArmBValue = 110 }},
		{"order cancels", "ab_median", func(r *Result) {
			for i, x := range r.Blocks {
				if i%2 == 0 {
					*x.ArmBValue = 110
				} else {
					*x.ArmBValue = 100 / 1.1
				}
			}
		}},
		{"common drift", "a_late", func(r *Result) {
			for _, x := range r.Blocks[6:] {
				*x.ArmAValue = 105
				*x.ArmBValue = 105
			}
		}},
		{"joint outlier", "CV above", func(r *Result) { *r.Blocks[0].ArmAValue = 200; *r.Blocks[0].ArmBValue = 200 }},
		{"extra reason", "strict A/A", func(r *Result) { r.Reasons = append(r.Reasons, "trial outside bookends") }},
		{"settings", "strict A/A", func(r *Result) { r.EffectiveSettings.Status = "invalid" }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := quietVMWindow()
			tc.mutate(&r)
			m := VMReport{Metrics: map[string]float64{}}
			m.checkRun(r)
			if !strings.Contains(strings.Join(m.Reasons, " "), tc.want) {
				t.Fatalf("missing %s: %v", tc.want, m.Reasons)
			}
		})
	}
}

func TestVMHostRequiresBothExpectedFailuresOnly(t *testing.T) {
	memory, storage, load := 25., 30., 0.5
	a := q.Artifact{Policy: q.Policy{Strict: true, MinMemoryAvailablePct: &memory, MinStorageAvailablePct: &storage, MaxLoad1PerCPU: &load, RequiredGovernor: "performance", RequiredClocksource: "tsc", RequiredClientPlacement: "same-host"}}
	a.Snapshot.Platform.OS = aaObservedString("linux", "runtime")
	a.Snapshot.Clock.Clocksource = aaObservedString("kvm-clock", "sysfs")
	a.Snapshot.Power.Governors.Availability = q.AvailabilityUnavailable
	a.Checks = []q.Check{{Gate: "required_clocksource", Status: q.CheckFailed}, {Gate: "required_governor", Status: q.CheckFailed}}
	var report VMReport
	report.checkHost("before", a)
	if len(report.Reasons) != 0 {
		t.Fatal(report.Reasons)
	}
	for name, change := range map[string]func(*q.Artifact){
		"weak policy": func(a *q.Artifact) { a.Policy.MaxLoad1PerCPU = nil },
		"load": func(a *q.Artifact) {
			a.Checks = append(a.Checks, q.Check{Gate: "max_load_1m_per_cpu", Status: q.CheckFailed})
		},
		"unstable clock":   func(a *q.Artifact) { a.Snapshot.Clock.Clocksource.Value = "hyperv_clocksource_msr" },
		"visible governor": func(a *q.Artifact) { a.Snapshot.Power.Governors.Availability = q.AvailabilityObserved },
	} {
		t.Run(name, func(t *testing.T) {
			copy := a
			change(&copy)
			m := report
			m.checkHost("after", copy)
			if len(m.Reasons) == 0 {
				t.Fatal("unexpected acceptance")
			}
		})
	}
}
