package benchmarkpaired

import (
	"strings"
	"testing"

	"github.com/r314tive/postgres-experiment-workbench/internal/benchmarkrun"
	"github.com/r314tive/postgres-experiment-workbench/internal/benchmarksettings"
)

func TestAssessEffectiveSettingsCrossArmRules(t *testing.T) {
	contract := EffectiveSettingsContract{
		ProtocolDigest: pairedTestDigest("1"),
		Names:          []string{"shared_buffers"},
		TrialsPlanned:  2,
	}
	armA := pairedSettingsSeries(t, "aa-arm-a", contract, "16384")
	armB := pairedSettingsSeries(t, "aa-arm-b", contract, "16384")

	contract.CrossArmRule = SettingsRequireDifference
	if got := AssessEffectiveSettings(contract, SeriesArm{Role: "baseline", Series: armA}, SeriesArm{Role: "candidate", Series: armB}); got.Status != "equivalent" || !pairedReasonContains(got.Reasons, "no effective value-and-unit") {
		t.Fatalf("required difference accepted equal settings: %#v", got)
	}
	contract.CrossArmRule = SettingsAllowDifference
	if got := AssessEffectiveSettings(contract, SeriesArm{Role: "baseline", Series: armA}, SeriesArm{Role: "candidate", Series: armB}); got.Status != "verified-stable" {
		t.Fatalf("allowed difference rejected stable settings: %#v", got)
	}
	contract.CrossArmRule = SettingsRequireEquality
	if got := AssessEffectiveSettings(contract, SeriesArm{Role: "arm_a", Series: armA}, SeriesArm{Role: "arm_b", Series: armB}); got.Status != "verified-equal" {
		t.Fatalf("required equality rejected equal settings: %#v", got)
	}

	armB = pairedSettingsSeries(t, "aa-arm-b", contract, "32768")
	if got := AssessEffectiveSettings(contract, SeriesArm{Role: "arm_a", Series: armA}, SeriesArm{Role: "arm_b", Series: armB}); got.Status != "different" || len(got.EffectiveDifferences) != 1 || got.EffectiveDifferences[0] != "shared_buffers" {
		t.Fatalf("required equality accepted different settings: %#v", got)
	}
	contract.CrossArmRule = SettingsRequireDifference
	if got := AssessEffectiveSettings(contract, SeriesArm{Role: "baseline", Series: armA}, SeriesArm{Role: "candidate", Series: armB}); got.Status != "verified-different" {
		t.Fatalf("required difference rejected different settings: %#v", got)
	}
}

func TestAssessEffectiveSettingsFailsClosedOnMissingEvidence(t *testing.T) {
	contract := EffectiveSettingsContract{
		ProtocolDigest: pairedTestDigest("2"),
		Names:          []string{"shared_buffers"},
		TrialsPlanned:  2,
		CrossArmRule:   SettingsRequireEquality,
	}
	armA := pairedSettingsSeries(t, "aa-arm-a", contract, "16384")
	armB := pairedSettingsSeries(t, "aa-arm-b", contract, "16384")
	armB.Trials[0].EffectiveSettings = nil
	got := AssessEffectiveSettings(contract, SeriesArm{Role: "arm_a", Series: armA}, SeriesArm{Role: "arm_b", Series: armB})
	if got.Status != "invalid" || !pairedReasonContains(got.Reasons, "arm_b trial 1 has no passed") {
		t.Fatalf("missing evidence did not fail closed: %#v", got)
	}
}

func pairedSettingsSeries(t *testing.T, runID string, contract EffectiveSettingsContract, value string) benchmarkrun.Series {
	t.Helper()
	series := benchmarkrun.Series{RunID: runID, TrialsPlanned: contract.TrialsPlanned, Status: "passed"}
	for index := 0; index < contract.TrialsPlanned; index++ {
		trial := benchmarkrun.Trial{Trial: index + 1, RunID: runID + "-t" + string(rune('a'+index)), Status: "passed"}
		recorded := benchmarksettings.Evidence{
			SchemaVersion:    benchmarksettings.SchemaVersion,
			ArtifactType:     benchmarksettings.ArtifactType,
			ParserVersion:    benchmarksettings.ParserVersion,
			RunID:            trial.RunID,
			ProtocolDigest:   contract.ProtocolDigest,
			Trial:            trial.Trial,
			CapturedAt:       "2026-08-12T00:00:01Z",
			ServerVersionNum: "170009",
			Names:            append([]string(nil), contract.Names...),
			Settings: []benchmarksettings.Setting{{
				Name: "shared_buffers", Setting: value, Unit: "8kB", Source: "configuration file", Context: "postmaster",
			}},
			Source: benchmarksettings.SourceRef{Path: benchmarksettings.SourcePath, Digest: pairedTestDigest("3"), Size: 100},
			Phase: benchmarksettings.PhaseBinding{
				Name: "prepare", JournalDigest: pairedTestDigest("4"), StartedAt: "2026-08-12T00:00:00Z", FinishedAt: "2026-08-12T00:00:02Z",
			},
		}
		var err error
		recorded.Digest, err = benchmarksettings.Digest(recorded)
		if err != nil {
			t.Fatal(err)
		}
		trial.EffectiveSettings = &recorded
		series.Trials = append(series.Trials, trial)
	}
	return series
}

func pairedTestDigest(character string) string {
	return "sha256:" + strings.Repeat(character, 64)
}
