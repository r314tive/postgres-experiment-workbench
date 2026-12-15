package benchmarkab

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/r314tive/postgres-experiment-workbench/internal/benchmarkphase"
	"github.com/r314tive/postgres-experiment-workbench/internal/benchmarkqualify"
	"github.com/r314tive/postgres-experiment-workbench/internal/benchmarkrun"
)

// This is the exact v3 protocol encoding produced by the pre-M2.1 baseline
// 207d6a764680028ecdd46ab0d04ee3849e6d8c99. It prevents shared paired
// primitives from silently changing the existing A/B wire contract or digest.
const preM21ProtocolV3Golden = `{"schema_version":"pgworkbench.benchmark-ab-protocol/v3","artifact_type":"pgworkbench.benchmark-ab-protocol","scheduler_version":"3.0.0","run_id":"ab-contract","runtime":"native","subject_dimension":"pg_config","baseline":{"role":"baseline","benchmark":"pgbench/baseline","subject":"default","protocol_digest":"sha256:2222222222222222222222222222222222222222222222222222222222222222","pg_config":"default","pg_config_digest":"sha256:1111111111111111111111111111111111111111111111111111111111111111"},"candidate":{"role":"candidate","benchmark":"pgbench/candidate","subject":"candidate","protocol_digest":"sha256:5555555555555555555555555555555555555555555555555555555555555555","pg_config":"candidate","pg_config_digest":"sha256:4444444444444444444444444444444444444444444444444444444444444444"},"comparison_key_digest":"sha256:3333333333333333333333333333333333333333333333333333333333333333","blocks_planned":10,"min_valid_units":5,"orders":["AB","BA","AB","BA","AB","BA","AB","BA","AB","BA"],"primary_metric":"pgbench.tps","direction":"higher","regression_threshold_pct":5,"analysis":{"bootstrap_method":"percentile-cluster-bootstrap-of-block-median","bootstrap_resamples":1000,"confidence_level":0.95,"seed":42},"qualification":{"policy":{"strict":true,"min_memory_available_pct":10,"min_storage_available_pct":10,"max_load_1m_per_cpu":1,"required_clocksource":"tsc","required_governor":"performance","required_client_placement":"same-host"},"policy_digest":"sha256:f5b5e6eb790bc9b6626968052cf3fb90c9f547994cbbc28196badeef1a08fe84","storage_label":"postgres-data","client_placement":"same-host"},"effective_settings":{"parser_version":"1.0.0","source_path":"artifacts/benchmark/effective-pg-settings.tsv","names":["shared_buffers"],"require_cross_arm_difference":true},"max_bookend_gap_seconds":3600,"digest":"sha256:cbc5ebad14a49f62814ed565baeb1e2dd7f76e774d8f5054f381e8c835318ccb"}`

func TestProtocolV3MatchesPreM21WireGolden(t *testing.T) {
	baseline, candidate := testPlanPairWithConfigs(t)
	protocol, err := BuildProtocol("ab-contract", "native", "default", "candidate", baseline, candidate, testOptions())
	if err != nil {
		t.Fatal(err)
	}
	content, err := json.Marshal(protocol)
	if err != nil {
		t.Fatal(err)
	}
	if string(content) != preM21ProtocolV3Golden {
		t.Fatalf("A/B v3 protocol encoding changed\ngot:  %s\nwant: %s", content, preM21ProtocolV3Golden)
	}
}

func TestQualificationPreservesPreM21DurationOverflow(t *testing.T) {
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
	series := benchmarkrun.Series{Trials: []benchmarkrun.Trial{{PhaseTimeline: &benchmarkphase.Timeline{
		StartedAt:  "2026-08-12T00:01:00Z",
		FinishedAt: "2026-08-12T00:09:00Z",
	}}}}
	protocol := Protocol{
		Qualification: QualificationProtocol{
			Policy:          policy,
			PolicyDigest:    policyDigest,
			StorageLabel:    "postgres-data",
			ClientPlacement: "same-host",
		},
		MaxBookendGapSeconds: 9_223_372_037,
	}

	assessment := assessQualification(
		protocol,
		artifact("2026-08-12T00:00:00Z"),
		artifact("2026-08-12T00:10:00Z"),
		series,
		series,
	)
	for _, reason := range assessment.Reasons {
		if strings.Contains(reason, "interval exceeds protocol maximum") {
			return
		}
	}
	t.Fatalf("pre-M2.1 duration-overflow behavior changed: %v", assessment.Reasons)
}
