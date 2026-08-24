package benchmarkpaired

import (
	"strings"
	"testing"
	"time"

	"github.com/r314tive/postgres-experiment-workbench/internal/benchmarkphase"
	"github.com/r314tive/postgres-experiment-workbench/internal/benchmarkqualify"
	"github.com/r314tive/postgres-experiment-workbench/internal/benchmarkrun"
)

func TestAssessQualificationAppliesProtocolAndTemporalContract(t *testing.T) {
	policy := benchmarkqualify.Policy{Strict: true}
	policyDigest, err := benchmarkqualify.PolicyDigest(policy)
	if err != nil {
		t.Fatal(err)
	}
	artifact := func(recordedAt string) benchmarkqualify.Artifact {
		return benchmarkqualify.Artifact{
			RecordedAt: recordedAt,
			Policy:     policy,
			Snapshot: benchmarkqualify.Snapshot{
				Storage: benchmarkqualify.StorageSnapshot{Label: "postgres-data"},
				Client: benchmarkqualify.ClientSnapshot{Placement: benchmarkqualify.StringObservation{
					Availability: benchmarkqualify.AvailabilityObserved,
					Value:        "same-host",
				}},
			},
		}
	}
	before := artifact("2026-08-12T00:00:00Z")
	after := artifact("2026-08-12T00:10:00Z")
	series := benchmarkrun.Series{Trials: []benchmarkrun.Trial{{PhaseTimeline: &benchmarkphase.Timeline{
		StartedAt:  "2026-08-12T00:01:00Z",
		FinishedAt: "2026-08-12T00:09:00Z",
	}}}}
	contract := QualificationContract{
		Policy:               policy,
		PolicyDigest:         policyDigest,
		StorageLabel:         "postgres-data",
		ClientPlacement:      "same-host",
		MaxBookendGapSeconds: 900,
	}

	assessment := AssessQualification(contract, before, after, SeriesArm{Role: "arm_a", Series: series})
	for _, forbidden := range []string{"protocol policy", "storage label differs", "client placement differs", "interval exceeds", "does not precede", "does not follow", "no complete trial timeline"} {
		if pairedReasonContains(assessment.Reasons, forbidden) {
			t.Fatalf("valid paired qualification contract added %q: %v", forbidden, assessment.Reasons)
		}
	}

	tampered := after
	tampered.Policy = benchmarkqualify.Policy{}
	tampered.Snapshot.Storage.Label = "other"
	tampered.Snapshot.Client.Placement.Value = "remote"
	tampered.RecordedAt = "2026-08-12T02:00:00Z"
	assessment = AssessQualification(contract, before, tampered, SeriesArm{Role: "arm_a", Series: series})
	for _, want := range []string{"protocol policy", "after storage label differs", "after client placement differs", "interval exceeds protocol maximum"} {
		if !pairedReasonContains(assessment.Reasons, want) {
			t.Fatalf("missing paired qualification reason %q: %v", want, assessment.Reasons)
		}
	}
	earlyAfter := artifact("2026-08-12T00:05:00Z")
	assessment = AssessQualification(contract, before, earlyAfter, SeriesArm{Role: "arm_a", Series: series})
	if !pairedReasonContains(assessment.Reasons, "after qualification does not follow") {
		t.Fatalf("missing temporal coverage reason: %v", assessment.Reasons)
	}
}

func TestIntervalExceedsWholeSecondsDoesNotOverflow(t *testing.T) {
	before := time.Date(2026, 8, 12, 0, 0, 0, 0, time.UTC)
	if intervalExceedsWholeSeconds(before, before.Add(10*time.Minute), 9_223_372_037) {
		t.Fatal("large whole-second bound overflowed")
	}
	if intervalExceedsWholeSeconds(before, before.Add(10*time.Minute), 600) {
		t.Fatal("exact whole-second boundary was rejected")
	}
	if !intervalExceedsWholeSeconds(before, before.Add(10*time.Minute+time.Nanosecond), 600) {
		t.Fatal("sub-second excess was accepted")
	}
}

func pairedReasonContains(reasons []string, want string) bool {
	for _, reason := range reasons {
		if strings.Contains(reason, want) {
			return true
		}
	}
	return false
}
