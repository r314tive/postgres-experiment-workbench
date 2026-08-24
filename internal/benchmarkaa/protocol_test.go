package benchmarkaa

import (
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/r314tive/postgres-experiment-workbench/internal/benchmarkpaired"
	"github.com/r314tive/postgres-experiment-workbench/internal/benchmarkplan"
	"github.com/r314tive/postgres-experiment-workbench/internal/benchmarkqualify"
	"github.com/r314tive/postgres-experiment-workbench/internal/benchmarkrun"
	"github.com/r314tive/postgres-experiment-workbench/internal/nativetoolchain"
)

func TestBuildProtocolAcceptsOneIdenticalPlanWithDistinctArmsAndFixedOrders(t *testing.T) {
	plan := aaTestPlan(t)
	options := aaTestOptions()

	protocol, err := BuildProtocol("aa-contract", "docker", plan, options)
	if err != nil {
		t.Fatal(err)
	}
	wantOrders := []string{
		benchmarkpaired.OrderAB, benchmarkpaired.OrderBA,
		benchmarkpaired.OrderAB, benchmarkpaired.OrderBA,
		benchmarkpaired.OrderAB, benchmarkpaired.OrderBA,
		benchmarkpaired.OrderAB, benchmarkpaired.OrderBA,
		benchmarkpaired.OrderAB, benchmarkpaired.OrderBA,
	}
	if !reflect.DeepEqual(protocol.Orders, wantOrders) {
		t.Fatalf("A/A schedule is not fixed and counterbalanced: %v", protocol.Orders)
	}
	if protocol.Subject.ProtocolDigest != plan.ProtocolDigest || protocol.Subject.PGConfigDigest != plan.PGConfigDigest || protocol.Subject.Subject != options.Subject {
		t.Fatalf("single subject identity differs from the input plan: %#v", protocol.Subject)
	}
	if protocol.ArmA.Role != RoleArmA || protocol.ArmB.Role != RoleArmB || protocol.ArmA.Label != options.ArmALabel || protocol.ArmB.Label != options.ArmBLabel || protocol.ArmA.SeriesRunID != "aa-contract-a" || protocol.ArmB.SeriesRunID != "aa-contract-b" {
		t.Fatalf("independent arm identities were not predeclared: arm_a=%#v arm_b=%#v", protocol.ArmA, protocol.ArmB)
	}
	if protocol.EffectiveSettings.RequireCrossArmEquality != true || protocol.Digest == "" {
		t.Fatalf("A/A evidence contract is incomplete: %#v", protocol)
	}
	if err := VerifyProtocol(protocol); err != nil {
		t.Fatalf("built A/A protocol does not verify: %v", err)
	}

	options.ArmBLabel = options.ArmALabel
	if _, err := BuildProtocol("aa-same-arm-label", "docker", plan, options); err == nil || !strings.Contains(err.Error(), "distinct") {
		t.Fatalf("equal A/A arm labels were accepted: %v", err)
	}
}

func TestBuildProtocolUsesJSONSchemaCodePointLengthForLabels(t *testing.T) {
	plan := aaTestPlan(t)
	for _, length := range []int{100, 128} {
		options := aaTestOptions()
		options.Subject = strings.Repeat("я", length)
		if _, err := BuildProtocol(fmt.Sprintf("aa-unicode-%d", length), "docker", plan, options); err != nil {
			t.Fatalf("valid Unicode subject with %d code points was rejected: %v", length, err)
		}
	}
	options := aaTestOptions()
	options.Subject = "x\uFEFFy"
	if _, err := BuildProtocol("aa-internal-unicode-space", "docker", plan, options); err != nil {
		t.Fatalf("internal Unicode format code point was rejected: %v", err)
	}

	for _, value := range []string{strings.Repeat("я", 129), string([]byte{0xff}), "\u0085x", "x\u0085", "\uFEFFx", "x\uFEFF", "x\x1b[31m"} {
		options := aaTestOptions()
		options.Subject = value
		if _, err := BuildProtocol("aa-invalid-unicode", "docker", plan, options); err == nil || !strings.Contains(err.Error(), "subject label is invalid") {
			t.Fatalf("invalid Unicode subject was accepted: code_points=%d bytes=%d err=%v", len([]rune(value)), len(value), err)
		}
	}
}

func TestBuildAndVerifyProtocolEnforceJSONSafeNumericBounds(t *testing.T) {
	plan := aaTestPlan(t)
	options := aaTestOptions()
	options.Seed = maxAAJSONInteger
	options.MaxBookendGapSeconds = int64(maxAAJSONInteger)
	minimumCPUs := maxAAJSONInteger
	options.Qualification.Policy.MinLogicalCPUs = &minimumCPUs
	protocol, err := BuildProtocol("aa-json-safe-numbers", "docker", plan, options)
	if err != nil {
		t.Fatalf("JSON-safe boundary was rejected: %v", err)
	}
	if err := VerifyProtocol(protocol); err != nil {
		t.Fatalf("JSON-safe boundary protocol did not verify: %v", err)
	}

	overflowCPUs := maxAAJSONInteger + 1
	overflowOptions := aaTestOptions()
	overflowOptions.Qualification.Policy.MinLogicalCPUs = &overflowCPUs
	if _, err := BuildProtocol("aa-cpu-overflow", "docker", plan, overflowOptions); err == nil || !strings.Contains(err.Error(), "logical CPU") {
		t.Fatalf("non-portable logical CPU threshold was accepted: %v", err)
	}
	protocol.Qualification.Policy.MinLogicalCPUs = &overflowCPUs
	protocol.Qualification.PolicyDigest, err = benchmarkqualify.PolicyDigest(protocol.Qualification.Policy)
	if err != nil {
		t.Fatal(err)
	}
	protocol.Digest, err = protocolDigest(protocol)
	if err != nil {
		t.Fatal(err)
	}
	if err := VerifyProtocol(protocol); err == nil || !strings.Contains(err.Error(), "logical CPU") {
		t.Fatalf("protocol verifier accepted an oversized logical CPU threshold: %v", err)
	}

	// Restore a valid policy before exercising the remaining independent bounds.
	protocol.Qualification.Policy.MinLogicalCPUs = &minimumCPUs
	protocol.Qualification.PolicyDigest, err = benchmarkqualify.PolicyDigest(protocol.Qualification.Policy)
	if err != nil {
		t.Fatal(err)
	}

	options.Seed = maxAAJSONInteger + 1
	if _, err := BuildProtocol("aa-seed-overflow", "docker", plan, options); err == nil || !strings.Contains(err.Error(), "seed") {
		t.Fatalf("non-portable bootstrap seed was accepted: %v", err)
	}
	options = aaTestOptions()
	options.MaxBookendGapSeconds = int64(maxAAJSONInteger + 1)
	if _, err := BuildProtocol("aa-gap-overflow", "docker", plan, options); err == nil || !strings.Contains(err.Error(), "bookend gap") {
		t.Fatalf("non-portable bookend gap was accepted: %v", err)
	}

	protocol.Analysis.Seed = maxAAJSONInteger + 1
	protocol.Digest, err = protocolDigest(protocol)
	if err != nil {
		t.Fatal(err)
	}
	if err := VerifyProtocol(protocol); err == nil || !strings.Contains(err.Error(), "qualification protocol") && !strings.Contains(err.Error(), "analysis") {
		t.Fatalf("protocol verifier accepted an oversized seed: %v", err)
	}
}

func TestBuildProtocolPreflightsDerivedSeriesAndTrialRunIDs(t *testing.T) {
	plan := aaTestPlan(t)
	plan.Trials = maxAAPlannedBlocks
	plan.MinValidTrials = maxAAPlannedBlocks
	parentRunID := "a" + strings.Repeat("b", maxAARunIDLength-1)

	protocol, err := BuildProtocol(parentRunID, "docker", plan, aaTestOptions())
	if err != nil {
		t.Fatal(err)
	}
	for _, seriesRunID := range []string{protocol.ArmA.SeriesRunID, protocol.ArmB.SeriesRunID} {
		if !benchmarkrun.ValidRunID(seriesRunID) {
			t.Fatalf("derived series run ID is invalid: %q", seriesRunID)
		}
		trialRunID := fmt.Sprintf("%s-t%03d", seriesRunID, plan.Trials)
		if len(trialRunID) > 180 || !benchmarkrun.ValidRunID(trialRunID) {
			t.Fatalf("worst planned trial run ID is invalid: len=%d id=%q", len(trialRunID), trialRunID)
		}
	}

	tooLong := parentRunID + "c"
	if _, err := BuildProtocol(tooLong, "docker", plan, aaTestOptions()); err == nil || !strings.Contains(err.Error(), "at most 171 bytes") {
		t.Fatalf("parent run ID that cannot satisfy the full A/A ID contract passed: %v", err)
	}

	tampered := protocol
	tampered.RunID = tooLong
	tampered.ArmA.SeriesRunID = tooLong + "-a"
	tampered.ArmB.SeriesRunID = tooLong + "-b"
	if err := VerifyProtocol(tampered); err == nil || !strings.Contains(err.Error(), "protocol run id") {
		t.Fatalf("protocol verifier accepted an oversized parent run ID: %v", err)
	}
}

func TestBuildAndVerifyProtocolRejectSchemaInvalidQualificationPolicy(t *testing.T) {
	plan := aaTestPlan(t)
	valid, err := BuildProtocol("aa-policy-validation", "docker", plan, aaTestOptions())
	if err != nil {
		t.Fatal(err)
	}
	overPercent := 100.01
	negativeLoad := -0.01
	tests := []struct {
		name   string
		mutate func(*benchmarkqualify.Policy)
	}{
		{name: "percentage threshold", mutate: func(policy *benchmarkqualify.Policy) { policy.MinMemoryAvailablePct = &overPercent }},
		{name: "load threshold", mutate: func(policy *benchmarkqualify.Policy) { policy.MaxLoad1PerCPU = &negativeLoad }},
		{name: "clocksource token", mutate: func(policy *benchmarkqualify.Policy) { policy.RequiredClocksource = "-tsc" }},
		{name: "governor token", mutate: func(policy *benchmarkqualify.Policy) { policy.RequiredGovernor = "performance/mode" }},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			options := aaTestOptions()
			test.mutate(&options.Qualification.Policy)
			if _, err := BuildProtocol("aa-invalid-policy", "docker", plan, options); err == nil || !strings.Contains(err.Error(), "invalid A/A qualification policy") {
				t.Fatalf("BuildProtocol() error = %v, want policy validation failure", err)
			}

			candidate := valid
			test.mutate(&candidate.Qualification.Policy)
			candidate.Qualification.PolicyDigest, err = benchmarkqualify.PolicyDigest(candidate.Qualification.Policy)
			if err != nil {
				t.Fatal(err)
			}
			candidate.Digest, err = protocolDigest(candidate)
			if err != nil {
				t.Fatal(err)
			}
			if err := VerifyProtocol(candidate); err == nil || !strings.Contains(err.Error(), "invalid A/A qualification policy") {
				t.Fatalf("VerifyProtocol() error = %v, want policy validation failure", err)
			}
		})
	}
}

func TestBuildProtocolBindsDockerAndNativeSubjectIdentity(t *testing.T) {
	plan := aaTestPlan(t)
	dockerOptions := aaTestOptions()
	dockerProtocol, err := BuildProtocol("aa-docker-identity", "docker", plan, dockerOptions)
	if err != nil {
		t.Fatal(err)
	}
	if dockerProtocol.Subject.NativeToolchain != nil {
		t.Fatalf("Docker protocol contains a native toolchain identity: %#v", dockerProtocol.Subject.NativeToolchain)
	}

	nativeOptions := aaTestOptions()
	nativeOptions.SeriesOptions.NativeBindir = aaFakeNativeToolchain(t, "one-aa-subject", "19devel")
	nativeProtocol, err := BuildProtocol("aa-native-identity", "native", plan, nativeOptions)
	if err != nil {
		t.Fatal(err)
	}
	identity := nativeProtocol.Subject.NativeToolchain
	if identity == nil || identity.Digest == "" || identity.PostgresVersion == "" || identity.PgbenchVersion == "" || identity.PsqlVersion == "" {
		t.Fatalf("native A/A subject identity is incomplete: %#v", identity)
	}
	if identity.SourceCommit != nativetoolchain.Unattested || identity.BuildProvenance != nativetoolchain.Unattested {
		t.Fatalf("native A/A protocol invented provenance: %#v", identity)
	}
	if nativeProtocol.Subject.ProtocolDigest != dockerProtocol.Subject.ProtocolDigest || nativeProtocol.Subject.PGConfigDigest != dockerProtocol.Subject.PGConfigDigest || nativeProtocol.Subject.Subject != dockerProtocol.Subject.Subject {
		t.Fatalf("runtime selection changed the benchmark subject: docker=%#v native=%#v", dockerProtocol.Subject, nativeProtocol.Subject)
	}
	if err := VerifyProtocol(nativeProtocol); err != nil {
		t.Fatalf("native A/A protocol does not verify: %v", err)
	}
	unicodeVersion := nativeProtocol
	unicodeIdentity := *identity
	unicodeIdentity.PostgresVersion = strings.Repeat("я", 1024)
	unicodeVersion.Subject.NativeToolchain = &unicodeIdentity
	unicodeVersion.Digest, err = protocolDigest(unicodeVersion)
	if err != nil {
		t.Fatal(err)
	}
	if err := VerifyProtocol(unicodeVersion); err != nil {
		t.Fatalf("schema-valid 1024-code-point tool version was rejected: %v", err)
	}
	unicodeIdentity.PostgresVersion += "я"
	unicodeVersion.Digest, err = protocolDigest(unicodeVersion)
	if err != nil {
		t.Fatal(err)
	}
	if err := VerifyProtocol(unicodeVersion); err == nil || !strings.Contains(err.Error(), "toolchain identity") {
		t.Fatalf("oversized tool version was accepted: %v", err)
	}

	missingNative := nativeProtocol
	missingNative.Subject.NativeToolchain = nil
	if err := VerifyProtocol(missingNative); err == nil || !strings.Contains(err.Error(), "native toolchain identity") {
		t.Fatalf("native protocol without byte identity passed: %v", err)
	}
	dockerWithNative := dockerProtocol
	dockerWithNative.Subject.NativeToolchain = identity
	if err := VerifyProtocol(dockerWithNative); err == nil || !strings.Contains(err.Error(), "Docker A/A protocol") {
		t.Fatalf("Docker protocol with native identity passed: %v", err)
	}
}

func TestVerifyProtocolRejectsTamperDigestAndWrongSchedule(t *testing.T) {
	protocol, err := BuildProtocol("aa-tamper", "docker", aaTestPlan(t), aaTestOptions())
	if err != nil {
		t.Fatal(err)
	}
	tests := []struct {
		name       string
		mutate     func(*Protocol)
		wantReason string
	}{
		{
			name: "content tamper",
			mutate: func(candidate *Protocol) {
				candidate.Subject.Subject = "changed-subject"
			},
			wantReason: "digest mismatch",
		},
		{
			name: "digest tamper",
			mutate: func(candidate *Protocol) {
				candidate.Digest = aaTestDigest("f")
			},
			wantReason: "digest mismatch",
		},
		{
			name: "wrong fixed schedule",
			mutate: func(candidate *Protocol) {
				candidate.Orders[0] = benchmarkpaired.OrderBA
			},
			wantReason: "invalid A/A schedule",
		},
		{
			name: "arm identity tamper",
			mutate: func(candidate *Protocol) {
				candidate.ArmB.Label = candidate.ArmA.Label
			},
			wantReason: "arm identities",
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			candidate := protocol
			candidate.Orders = append([]string(nil), protocol.Orders...)
			test.mutate(&candidate)
			if err := VerifyProtocol(candidate); err == nil || !strings.Contains(err.Error(), test.wantReason) {
				t.Fatalf("tampered A/A protocol passed or returned the wrong boundary: %v", err)
			}
		})
	}
}

func aaTestPlan(t *testing.T) benchmarkplan.Plan {
	t.Helper()
	configPath := filepath.Join(t.TempDir(), "postgresql.conf")
	if err := os.WriteFile(configPath, []byte("shared_buffers = '128MB'\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	return benchmarkplan.Plan{
		Spec:                "pgbench/calibration",
		Class:               "measurement",
		PGConfig:            "default",
		PGConfigPath:        configPath,
		PGConfigDigest:      aaTestDigest("1"),
		ProtocolDigest:      aaTestDigest("2"),
		ComparisonKeyDigest: aaTestDigest("3"),
		Trials:              10,
		MinValidTrials:      10,
		ClientPlacement:     "same-host",
		PrimaryMetric:       "pgbench.tps",
		Direction:           "higher",
	}
}

func aaTestOptions() Options {
	memory, storage, load := 10.0, 10.0, 1.0
	return Options{
		Subject:              "unchanged-postgres",
		ArmALabel:            "repeat-a",
		ArmBLabel:            "repeat-b",
		BootstrapResamples:   1000,
		ConfidenceLevel:      0.95,
		Seed:                 42,
		MaxBookendGapSeconds: 3600,
		Qualification: benchmarkqualify.InspectOptions{
			StorageLabel:    "postgres-data",
			ClientPlacement: "same-host",
			Policy: benchmarkqualify.Policy{
				Strict:                  true,
				MinMemoryAvailablePct:   &memory,
				MinStorageAvailablePct:  &storage,
				MaxLoad1PerCPU:          &load,
				RequiredClocksource:     "tsc",
				RequiredGovernor:        "performance",
				RequiredClientPlacement: "same-host",
			},
		},
	}
}

func aaFakeNativeToolchain(t *testing.T, identity, version string) string {
	t.Helper()
	bindir := filepath.Join(t.TempDir(), "bin")
	if err := os.Mkdir(bindir, 0o755); err != nil {
		t.Fatal(err)
	}
	for _, name := range nativetoolchain.RequiredExecutableNames() {
		content := "#!/bin/sh\n# byte identity: " + identity + "\necho '" + name + " (PostgreSQL) " + version + "'\n"
		if err := os.WriteFile(filepath.Join(bindir, name), []byte(content), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	return bindir
}

func aaTestDigest(character string) string {
	return "sha256:" + strings.Repeat(character, 64)
}
