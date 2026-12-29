package main

import (
	"bytes"
	"encoding/json"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/r314tive/postgres-experiment-workbench/internal/releaseevidence"
)

func TestEvidenceRecordsArguments(t *testing.T) {
	valid := []string{"--bundle", "bundle root", "--records-dir", "record files"}
	options, err := parseEvidenceRecordsVerifyArgs(append(append([]string{}, valid...), "--json"))
	if err != nil || !options.jsonOutput || options.bundleRoot != "bundle root" || options.recordsDir != "record files" || options.archive != "" {
		t.Fatalf("arguments: %+v %v", options, err)
	}
	for _, args := range [][]string{
		nil, {"--bundle"}, {"--bundle", "root"}, {"--records-dir", "records"},
		{"--archive"}, {"--archive", "file"}, {"--archive", "--records-dir", "records"},
		{"--archive", " ", "--records-dir", "records"},
		{"--archive", "-v", "--records-dir", "records"},
		{"--archive", "file", "--archive", "other", "--records-dir", "records"},
		{"--archive", "file", "--bundle", "root", "--records-dir", "records"},
		{"--bundle", "root", "--records-dir", "records", "--archive", "file"},
		{"--bundle", "--records-dir", "records"}, {"--bundle", " ", "--records-dir", "records"},
		{"--bundle=root", "--records-dir", "records"}, {"root", "records"},
		append(append([]string{}, valid...), "--bundle", "other"),
		append(append([]string{}, valid...), "--records-dir", "other"),
		append(append([]string{}, valid...), "--json", "--json"),
		append(append([]string{}, valid...), "--output", "out.json"),
		append(append([]string{}, valid...), "--online"),
		append(append([]string{}, valid...), "--allow-missing"),
	} {
		if _, err := parseEvidenceRecordsVerifyArgs(args); err == nil {
			t.Fatalf("accepted %q", args)
		}
	}
	for _, args := range [][]string{{"records"}, {"records", "approve"}, {"records", "verify"}, {"records", "capture"}} {
		if err := runEvidenceTo(io.Discard, args); err == nil {
			t.Fatalf("accepted command %q", args)
		}
	}
}

func TestEvidenceRecordsStandaloneAndFailedOutcome(t *testing.T) {
	for _, failed := range []bool{false, true} {
		bundle, records, _ := recordsCLIFixture(t, failed)
		for _, useJSON := range []bool{false, true} {
			args := []string{"records", "verify", "--bundle", bundle, "--records-dir", records}
			if useJSON {
				args = append(args, "--json")
			}
			var output bytes.Buffer
			if err := runEvidenceTo(&output, args); err != nil {
				t.Fatal(err)
			}
			if useJSON {
				var result releaseevidence.RecordClosureVerification
				if err := json.Unmarshal(output.Bytes(), &result); err != nil {
					t.Fatal(err)
				}
				if !result.Valid || !result.DirectRecordClosure || len(result.Records) != 1 || result.RemoteRechecked || result.Assurance.AuthorizationEligible || result.Bundle.IndexVerification.Decision != "no-go" {
					t.Fatalf("unexpected result: %+v", result)
				}
				if failed && result.Bundle.IndexVerification.Status != "failed" {
					t.Fatalf("lost failed pilot outcome: %+v", result)
				}
			} else {
				for _, expected := range []string{"VALID:", "direct-record-closure=complete", "records=1", "decision=no-go", "producer=unverified", "retention=unverified", "nested-evidence=not-fetched", "authorization-eligible=false", "gates.adoption_pilot_1"} {
					if !strings.Contains(output.String(), expected) {
						t.Fatalf("missing %q: %s", expected, output.String())
					}
				}
			}
		}
	}
}

func TestEvidenceRecordsInvalidJSONAndWriterErrors(t *testing.T) {
	bundle, records, _ := recordsCLIFixture(t, false)
	valid, err := releaseevidence.VerifyRecordClosure(bundle, records)
	if err != nil || !valid.Valid {
		t.Fatalf("fixture: %+v %v", valid, err)
	}
	for _, useJSON := range []bool{false, true} {
		if err := renderEvidenceRecordsVerification(evidenceBundleFailingWriter{}, evidenceRecordsOptions{jsonOutput: useJSON}, valid); err == nil || !strings.Contains(err.Error(), "injected writer failure") {
			t.Fatalf("writer failure: %v", err)
		}
	}
	if err := os.WriteFile(filepath.Join(records, "extra.json"), []byte("{}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	var output bytes.Buffer
	err = runEvidenceTo(&output, []string{"records", "verify", "--json", "--bundle", bundle, "--records-dir", records})
	if err == nil {
		t.Fatal("accepted unreferenced record")
	}
	var invalid releaseevidence.RecordClosureVerification
	if err := json.Unmarshal(output.Bytes(), &invalid); err != nil {
		t.Fatalf("invalid input did not produce structured diagnostics: %v; %s", err, output.String())
	}
	if invalid.Valid || invalid.DirectRecordClosure || len(invalid.Issues) == 0 {
		t.Fatalf("invalid output: %+v", invalid)
	}
	for _, useJSON := range []bool{false, true} {
		if err := renderEvidenceRecordsVerification(evidenceBundleFailingWriter{}, evidenceRecordsOptions{jsonOutput: useJSON}, invalid); err == nil || !strings.Contains(err.Error(), "injected writer failure") {
			t.Fatalf("invalid writer failure: %v", err)
		}
	}
	for _, mutate := range []func(*releaseevidence.RecordClosureVerification){
		func(r *releaseevidence.RecordClosureVerification) { r.DirectRecordClosure = false },
		func(r *releaseevidence.RecordClosureVerification) { r.Bundle.Valid = false },
		func(r *releaseevidence.RecordClosureVerification) { r.Bundle.IndexVerification.Valid = false },
		func(r *releaseevidence.RecordClosureVerification) { r.Bundle.IndexVerification.Decision = "go" },
		func(r *releaseevidence.RecordClosureVerification) {
			r.Bundle.IndexVerification.AuthorizationEligible = true
		},
		func(r *releaseevidence.RecordClosureVerification) { r.Assurance.AuthorizationEligible = true },
		func(r *releaseevidence.RecordClosureVerification) { r.Assurance.ProducerAuthenticity = "verified" },
		func(r *releaseevidence.RecordClosureVerification) { r.Assurance.RemoteRetention = "verified" },
		func(r *releaseevidence.RecordClosureVerification) { r.Assurance.NestedEvidence = "verified" },
		func(r *releaseevidence.RecordClosureVerification) { r.RemoteRechecked = true },
		func(r *releaseevidence.RecordClosureVerification) { r.Scope = "release-authorization" },
		func(r *releaseevidence.RecordClosureVerification) { r.Issues = []string{"injected issue"} },
	} {
		changed := valid
		mutate(&changed)
		var rendered bytes.Buffer
		if err := renderEvidenceRecordsVerification(&rendered, evidenceRecordsOptions{jsonOutput: true}, changed); err == nil || rendered.Len() != 0 {
			t.Fatalf("rendered contradictory success: %v %s", err, rendered.String())
		}
	}
}

func TestEvidenceRecordsArchive(t *testing.T) {
	_, records, archive := recordsCLIFixture(t, true)
	missing := t.TempDir()
	temp := t.TempDir()
	t.Setenv("TMPDIR", temp)
	for _, dir := range []string{records, missing} {
		var output bytes.Buffer
		err := runEvidenceTo(&output, []string{"records", "verify", "--json", "--records-dir", dir, "--archive", archive})
		wantValid := dir == records
		if (err == nil) != wantValid {
			t.Fatalf("expected valid=%t: %v\n%s", wantValid, err, output.String())
		}
		var result struct {
			releaseevidence.RecordClosureVerification
			Archive string `json:"archive"`
		}
		if err := json.Unmarshal(output.Bytes(), &result); err != nil {
			t.Fatalf("archive diagnostics: %v\n%s", err, output.String())
		}
		if result.Valid != wantValid || result.DirectRecordClosure != wantValid || (len(result.Issues) == 0) != wantValid ||
			result.Archive != archive || result.Bundle.Root != "" || !result.Bundle.Valid ||
			result.Bundle.IndexVerification.Decision != "no-go" || result.Bundle.IndexVerification.Status != "failed" ||
			result.RemoteRechecked || result.Assurance.AuthorizationEligible || strings.Contains(output.String(), "pgworkbench-verify-") {
			t.Fatalf("unexpected archive result: %s", output.String())
		}
		if entries, err := os.ReadDir(temp); err != nil || len(entries) != 0 {
			t.Fatalf("verification left temporary files: %v %v", entries, err)
		}
	}
	content, err := os.ReadFile(archive)
	if err != nil {
		t.Fatal(err)
	}
	trailing := filepath.Join(t.TempDir(), "trailing.tar.gz")
	if err := os.WriteFile(trailing, append(content, 1), 0o644); err != nil {
		t.Fatal(err)
	}
	var output bytes.Buffer
	if err := runEvidenceTo(&output, []string{"records", "verify", "--archive", trailing, "--records-dir", records}); err == nil || output.Len() != 0 {
		t.Fatalf("reported a result for a corrupt container: %v\n%s", err, output.String())
	}
}

func TestEvidenceRecordsCompiledCLIRelocation(t *testing.T) {
	bundle, records, archive := recordsCLIFixture(t, true)
	outside := t.TempDir()
	relocatedBundle := filepath.Join(outside, "release chain")
	relocatedRecords := filepath.Join(outside, "original records")
	if err := os.Rename(bundle, relocatedBundle); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(records, relocatedRecords); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(archive, filepath.Join(outside, "release chain.tar.gz")); err != nil {
		t.Fatal(err)
	}
	binary := filepath.Join(t.TempDir(), "pgworkbench")
	build := exec.Command(filepath.Join(runtime.GOROOT(), "bin", "go"), "build", "-o", binary, ".")
	if output, err := build.CombinedOutput(); err != nil {
		t.Fatalf("build standalone CLI: %v\n%s", err, output)
	}
	run := func(flag, input, recordsPath string) ([]byte, error) {
		command := exec.Command(binary, "evidence", "records", "verify", "--json", flag, input, "--records-dir", recordsPath)
		command.Dir = outside
		command.Env = []string{"PATH=", "PGWORKBENCH_ROOT=/missing-pack", "HOME=" + outside, "TMPDIR=" + outside}
		return command.CombinedOutput()
	}
	before, err := run("--bundle", relocatedBundle, relocatedRecords)
	if err != nil {
		t.Fatalf("relocated empty-PATH CLI: %v\n%s", err, before)
	}
	var checked releaseevidence.RecordClosureVerification
	if err := json.Unmarshal(before, &checked); err != nil || !checked.Valid || !checked.DirectRecordClosure || checked.Bundle.IndexVerification.Status != "failed" || checked.Assurance.AuthorizationEligible {
		t.Fatalf("portable result: %+v %v\n%s", checked, err, before)
	}
	after, err := run("--bundle", relocatedBundle, relocatedRecords)
	if err != nil || !bytes.Equal(before, after) {
		t.Fatalf("same-input result is not reproducible: %v\n%s", err, after)
	}
	missing := filepath.Join(outside, "no records")
	if err := os.Mkdir(missing, 0o755); err != nil {
		t.Fatal(err)
	}
	output, err := run("--bundle", relocatedBundle, missing)
	if err == nil || bytes.Contains(output, []byte(`"direct_record_closure": true`)) {
		t.Fatalf("CLI accepted missing originals: %v\n%s", err, output)
	}
	output, err = run("--archive", "release chain.tar.gz", "original records")
	if err != nil || !bytes.Contains(output, []byte(`"archive": "release chain.tar.gz"`)) ||
		!bytes.Contains(output, []byte(`"direct_record_closure": true`)) || bytes.Contains(output, []byte(outside)) {
		t.Fatalf("standalone archive verification: %v\n%s", err, output)
	}
}

func starterPilotFixture(candidate releaseevidence.Candidate) releaseevidence.AdoptionPilotRecord {
	falseValue := false
	return releaseevidence.AdoptionPilotRecord{
		SchemaVersion: releaseevidence.AdoptionPilotSchema,
		ArtifactType:  releaseevidence.AdoptionPilotType,
		RecordStatus:  "completed",
		PilotID:       "pilot-a-record",
		RecordedAt:    "2026-08-14T12:36:00Z",
		Candidate: releaseevidence.AdoptionPilotCandidate{
			Version: candidate.Version, GitCommit: candidate.GitCommit,
			PackDigest: candidate.ScenarioPack.Digest, AssetFingerprint: candidate.AssetFingerprint,
		},
		Participant: releaseevidence.AdoptionPilotParticipant{Identifier: "pilot-a", Relationship: "external-non-maintainer"},
		Execution: releaseevidence.AdoptionPilotExecution{
			GuideRef: "docs/authoring-tutorial.md@" + candidate.Tag, Scenario: "smoke",
			Runtime: "native", OS: "linux", Arch: "amd64", PostgresMajor: 16,
			StartedAt: "2026-08-14T12:34:56Z", FinishedAt: "2026-08-14T12:35:56Z",
			AuthoredOrModifiedScenario: &falseValue, MaintainerShellAccess: &falseValue,
		},
		AcceptancePredicate: "The bounded starter records a verifiable result.",
		Cleanup:             releaseevidence.AdoptionPilotCleanup{Status: "completed", Details: "Owned disposable target stopped."},
		Result: releaseevidence.AdoptionPilotResult{
			Status: "passed", Summary: "Starter completed.",
			BundleEvidence: &releaseevidence.AdoptionPilotEvidence{Ref: "urn:example:bundle", Digest: "sha256:" + strings.Repeat("d", 64)},
		},
		UnresolvedFriction: []releaseevidence.AdoptionPilotFriction{},
		Assurance: releaseevidence.AdoptionPilotAssurance{
			ProductionSafetyClaim: &falseValue, RepresentativePerformanceClaim: &falseValue, BenchmarkDecisionClaim: &falseValue,
		},
	}
}

func recordsCLIFixture(t *testing.T, failed bool) (string, string, string) {
	t.Helper()
	chain, records := t.TempDir(), t.TempDir()
	candidate := releaseevidence.Candidate{Version: "0.3.0", Tag: "v0.3.0", GitCommit: strings.Repeat("a", 40), AssetFingerprint: strings.Repeat("b", 64), ScenarioPack: releaseevidence.ScenarioPack{ID: "pgworkbench-core", Version: "0.3.0", Digest: "sha256:" + strings.Repeat("c", 64)}}
	index, err := releaseevidence.NewIndex(candidate, "2026-08-14T12:34:56Z")
	if err != nil {
		t.Fatal(err)
	}
	initial := filepath.Join(chain, "index-r0.json")
	if _, err := releaseevidence.WriteNew(initial, index); err != nil {
		t.Fatal(err)
	}
	record := starterPilotFixture(candidate)
	if failed {
		record.Result.Status = "failed"
		record.Result.Summary = "Starter did not satisfy its acceptance predicate."
	}
	content, err := json.MarshalIndent(record, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	recordPath := filepath.Join(records, "pilot-a.json")
	if err := os.WriteFile(recordPath, append(content, '\n'), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(recordPath, 0o644); err != nil {
		t.Fatal(err)
	}
	head := filepath.Join(chain, "index-r1.json")
	if _, err := releaseevidence.AttachGate(releaseevidence.GateAttachOptions{IndexPath: initial, Gate: "adoption_pilot_1", EvidenceFile: recordPath, EvidenceRef: "urn:example:pilot-a", Output: head}); err != nil {
		t.Fatal(err)
	}
	archive := filepath.Join(t.TempDir(), "evidence.tar.gz")
	if _, err := releaseevidence.CreateBundle(head, archive); err != nil {
		t.Fatal(err)
	}
	return extractEvidenceBundleCLI(t, archive, t.TempDir()), records, archive
}
