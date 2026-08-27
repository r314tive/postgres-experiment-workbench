package benchmarkpaired

import (
	"reflect"
	"time"

	"github.com/r314tive/postgres-experiment-workbench/internal/benchmarkqualify"
	"github.com/r314tive/postgres-experiment-workbench/internal/benchmarkrun"
)

// SeriesArm labels one benchmark series for shared paired assessments.
type SeriesArm struct {
	Role   string
	Series benchmarkrun.Series
}

// QualificationContract binds qualification bookends to the paired protocol
// and to the complete trial interval.
type QualificationContract struct {
	Policy               benchmarkqualify.Policy
	PolicyDigest         string
	StorageLabel         string
	ClientPlacement      string
	MaxBookendGapSeconds int64
	// LegacyDurationGap preserves the pre-M2.1 A/B v3 time.Duration
	// conversion, including overflow for schema-valid large second values.
	LegacyDurationGap bool
}

// AssessQualification verifies policy identity, declared storage/client
// placement and temporal coverage for all supplied arm series.
func AssessQualification(contract QualificationContract, before, after benchmarkqualify.Artifact, arms ...SeriesArm) benchmarkqualify.BookendAssessment {
	assessment := benchmarkqualify.AssessBookends(before, after)
	add := func(reason string) {
		assessment.Reasons = append(assessment.Reasons, reason)
		assessment.Status = benchmarkqualify.BookendStatusUnqualified
	}
	beforePolicyDigest, _ := benchmarkqualify.PolicyDigest(before.Policy)
	afterPolicyDigest, _ := benchmarkqualify.PolicyDigest(after.Policy)
	if beforePolicyDigest != contract.PolicyDigest || afterPolicyDigest != contract.PolicyDigest || !reflect.DeepEqual(before.Policy, contract.Policy) || !reflect.DeepEqual(after.Policy, contract.Policy) {
		add("qualification bookends do not use the protocol policy")
	}
	for label, artifact := range map[string]benchmarkqualify.Artifact{"before": before, "after": after} {
		if artifact.Snapshot.Storage.Label != contract.StorageLabel {
			add(label + " storage label differs from protocol")
		}
		placement := artifact.Snapshot.Client.Placement
		if placement.Availability != benchmarkqualify.AvailabilityObserved || placement.Value != contract.ClientPlacement {
			add(label + " client placement differs from protocol")
		}
	}
	beforeTime, beforeErr := time.Parse(time.RFC3339Nano, before.RecordedAt)
	afterTime, afterErr := time.Parse(time.RFC3339Nano, after.RecordedAt)
	if beforeErr == nil && afterErr == nil {
		exceedsMaximum := intervalExceedsWholeSeconds(beforeTime, afterTime, contract.MaxBookendGapSeconds)
		if contract.LegacyDurationGap {
			exceedsMaximum = afterTime.Sub(beforeTime) > time.Duration(contract.MaxBookendGapSeconds)*time.Second
		}
		if exceedsMaximum {
			add("qualification bookend interval exceeds protocol maximum")
		}
	}
	first, last, ok := trialInterval(arms...)
	if !ok {
		add("no complete trial timeline is available for temporal qualification")
	} else {
		if beforeErr != nil || beforeTime.After(first) {
			add("before qualification does not precede all trial phases")
		}
		if afterErr != nil || afterTime.Before(last) {
			add("after qualification does not follow all trial phases")
		}
	}
	assessment.Reasons = uniqueSorted(assessment.Reasons)
	return assessment
}

// intervalExceedsWholeSeconds compares an RFC3339 interval without converting
// the caller's second bound to time.Duration. The conversion overflows for
// otherwise valid int64 values above roughly 292 years.
func intervalExceedsWholeSeconds(before, after time.Time, maximum int64) bool {
	if !after.After(before) {
		return false
	}
	seconds := after.Unix() - before.Unix()
	return seconds > maximum || seconds == maximum && after.Nanosecond() > before.Nanosecond()
}

func trialInterval(arms ...SeriesArm) (time.Time, time.Time, bool) {
	var first, last time.Time
	found := false
	for _, arm := range arms {
		for _, trial := range arm.Series.Trials {
			if trial.PhaseTimeline == nil {
				continue
			}
			started, startErr := time.Parse(time.RFC3339Nano, trial.PhaseTimeline.StartedAt)
			finished, finishErr := time.Parse(time.RFC3339Nano, trial.PhaseTimeline.FinishedAt)
			if startErr != nil || finishErr != nil {
				continue
			}
			if !found || started.Before(first) {
				first = started
			}
			if !found || finished.After(last) {
				last = finished
			}
			found = true
		}
	}
	return first, last, found
}
