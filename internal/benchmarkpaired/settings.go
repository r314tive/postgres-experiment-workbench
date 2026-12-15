package benchmarkpaired

import (
	"fmt"
	"reflect"
	"sort"
	"strings"

	"github.com/r314tive/postgres-experiment-workbench/internal/benchmarksettings"
)

// CrossArmSettingsRule declares how the two stable arm projections must
// relate. It is an evidence rule, not a performance decision.
type CrossArmSettingsRule string

const (
	SettingsRequireDifference CrossArmSettingsRule = "require-difference"
	SettingsAllowDifference   CrossArmSettingsRule = "allow-difference"
	SettingsRequireEquality   CrossArmSettingsRule = "require-equality"
)

// EffectiveSettingsContract binds every trial observation to one paired
// protocol and declares its exact expected population.
type EffectiveSettingsContract struct {
	ProtocolDigest string
	Names          []string
	TrialsPlanned  int
	CrossArmRule   CrossArmSettingsRule
}

// EffectiveSettingsAssessment records stable per-arm identities and their
// effective value-and-unit differences. Field names remain compatible with
// the existing A/B assessment; callers may map them to mode-specific wire
// structures.
type EffectiveSettingsAssessment struct {
	Status                    string   `json:"status"`
	Names                     []string `json:"names"`
	BaselineServerVersionNum  string   `json:"baseline_server_version_num,omitempty"`
	CandidateServerVersionNum string   `json:"candidate_server_version_num,omitempty"`
	EffectiveDifferences      []string `json:"effective_differences"`
	Reasons                   []string `json:"reasons"`
}

// AssessEffectiveSettings verifies every trial observation, within-arm
// stability, server-version identity and the declared cross-arm rule.
func AssessEffectiveSettings(contract EffectiveSettingsContract, armA, armB SeriesArm) EffectiveSettingsAssessment {
	assessment := EffectiveSettingsAssessment{
		Status:               "invalid",
		Names:                append([]string(nil), contract.Names...),
		EffectiveDifferences: []string{},
		Reasons:              []string{},
	}
	if !validCrossArmRule(contract.CrossArmRule) {
		assessment.Reasons = []string{"effective pg_settings cross-arm rule is invalid"}
		return assessment
	}

	var armAStable, armBStable *benchmarksettings.Evidence
	var invalid, unqualified []string
	for _, arm := range []struct {
		SeriesArm
		stable **benchmarksettings.Evidence
	}{
		{SeriesArm: armA, stable: &armAStable},
		{SeriesArm: armB, stable: &armBStable},
	} {
		if len(arm.Series.Trials) != contract.TrialsPlanned {
			invalid = append(invalid, arm.Role+" effective pg_settings population is incomplete")
		}
		for index, trial := range arm.Series.Trials {
			if trial.Status != "passed" || trial.EffectiveSettings == nil {
				invalid = append(invalid, fmt.Sprintf("%s trial %d has no passed effective pg_settings evidence", arm.Role, index+1))
				continue
			}
			recorded := trial.EffectiveSettings
			if err := benchmarksettings.Verify(*recorded); err != nil {
				invalid = append(invalid, fmt.Sprintf("%s trial %d effective pg_settings evidence is invalid", arm.Role, index+1))
				continue
			}
			if recorded.RunID != trial.RunID || recorded.Trial != trial.Trial || recorded.ProtocolDigest != contract.ProtocolDigest || !reflect.DeepEqual(recorded.Names, contract.Names) {
				invalid = append(invalid, fmt.Sprintf("%s trial %d effective pg_settings identity differs from protocol", arm.Role, index+1))
				continue
			}
			for _, setting := range recorded.Settings {
				if setting.PendingRestart {
					unqualified = append(unqualified, fmt.Sprintf("%s trial %d setting %s is pending restart", arm.Role, index+1, setting.Name))
				}
			}
			if *arm.stable == nil {
				copy := *recorded
				*arm.stable = &copy
			} else if !benchmarksettings.Equivalent(**arm.stable, *recorded) {
				unqualified = append(unqualified, arm.Role+" effective pg_settings drifted between trials")
			}
		}
	}
	if armAStable != nil {
		assessment.BaselineServerVersionNum = armAStable.ServerVersionNum
	}
	if armBStable != nil {
		assessment.CandidateServerVersionNum = armBStable.ServerVersionNum
	}
	if len(invalid) > 0 || armAStable == nil || armBStable == nil {
		assessment.Reasons = uniqueSorted(append(invalid, unqualified...))
		return assessment
	}
	if armAStable.ServerVersionNum != armBStable.ServerVersionNum {
		unqualified = append(unqualified, "effective pg_settings arms do not share one PostgreSQL server version")
	}
	assessment.EffectiveDifferences = append([]string{}, benchmarksettings.EffectiveDifferenceNames(*armAStable, *armBStable)...)
	if len(unqualified) > 0 {
		assessment.Status = "unstable"
		assessment.Reasons = uniqueSorted(unqualified)
		return assessment
	}

	switch contract.CrossArmRule {
	case SettingsRequireDifference:
		if len(assessment.EffectiveDifferences) == 0 {
			assessment.Status = "equivalent"
			assessment.Reasons = []string{fmt.Sprintf("%s and %s have no effective value-and-unit pg_settings difference", armA.Role, armB.Role)}
			return assessment
		}
		assessment.Status = "verified-different"
	case SettingsAllowDifference:
		assessment.Status = "verified-stable"
	case SettingsRequireEquality:
		if len(assessment.EffectiveDifferences) > 0 {
			assessment.Status = "different"
			assessment.Reasons = []string{fmt.Sprintf("%s and %s have effective value-and-unit pg_settings differences", armA.Role, armB.Role)}
			return assessment
		}
		assessment.Status = "verified-equal"
	}
	return assessment
}

func validCrossArmRule(rule CrossArmSettingsRule) bool {
	switch rule {
	case SettingsRequireDifference, SettingsAllowDifference, SettingsRequireEquality:
		return true
	default:
		return false
	}
}

func uniqueSorted(values []string) []string {
	seen := make(map[string]struct{}, len(values))
	for _, value := range values {
		if value = strings.TrimSpace(value); value != "" {
			seen[value] = struct{}{}
		}
	}
	out := make([]string, 0, len(seen))
	for value := range seen {
		out = append(out, value)
	}
	sort.Strings(out)
	return out
}
