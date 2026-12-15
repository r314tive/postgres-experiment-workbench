package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/r314tive/postgres-experiment-workbench/internal/releaseevidence"
)

func TestEvidenceObjectArguments(t *testing.T) {
	valid := []string{"--index", "index.json", "--gate", "publication", "--allow-origin", "https://evidence.example.org", "--output", "observation.json"}
	jsonOutput, options, err := parseEvidenceObjectCaptureArgs(append(append([]string{}, valid...), "--json"))
	if err != nil || !jsonOutput || options.IndexPath != "index.json" || options.Gate != "publication" || options.Output != "observation.json" {
		t.Fatalf("parse %+v %t %v", options, jsonOutput, err)
	}
	for _, args := range [][]string{nil, {"--index"}, append(append([]string{}, valid...), "--json", "--json"), append(append([]string{}, valid...), "--gate", "publication"), append(append([]string{}, valid...), "--insecure"), append(append([]string{}, valid...), "--evidence-file", "local.json"), append(append([]string{}, valid...), "--digest", "override"), append(append([]string{}, valid...), "--status", "passed")} {
		if _, _, err := parseEvidenceObjectCaptureArgs(args); err == nil {
			t.Fatalf("accepted arguments %q", args)
		}
	}
	for _, args := range [][]string{{"object"}, {"object", "approve"}, {"object", "verify"}, {"object", "verify", "one", "two"}, {"object", "verify", "--online"}} {
		if err := runEvidenceTo(io.Discard, args); err == nil {
			t.Fatalf("accepted command %q", args)
		}
	}
}

func TestEvidenceObjectVerifyStandaloneAndNonAuthorizing(t *testing.T) {
	dir := t.TempDir()
	candidate := releaseevidence.Candidate{Version: "0.3.0", Tag: "v0.3.0", GitCommit: strings.Repeat("a", 40), AssetFingerprint: strings.Repeat("b", 64), ScenarioPack: releaseevidence.ScenarioPack{ID: "pgworkbench-core", Version: "0.3.0", Digest: "sha256:" + strings.Repeat("c", 64)}}
	index, err := releaseevidence.NewIndex(candidate, "2026-08-14T12:34:56Z")
	if err != nil {
		t.Fatal(err)
	}
	initial := filepath.Join(dir, "index-r0.json")
	if _, err := releaseevidence.WriteNew(initial, index); err != nil {
		t.Fatal(err)
	}
	falseValue := false
	record := releaseevidence.AdoptionPilotRecord{
		SchemaVersion: releaseevidence.AdoptionPilotSchema, ArtifactType: releaseevidence.AdoptionPilotType, RecordStatus: "completed", PilotID: "pilot-a-record", RecordedAt: "2026-08-14T12:36:00Z",
		Candidate:           releaseevidence.AdoptionPilotCandidate{Version: candidate.Version, GitCommit: candidate.GitCommit, PackDigest: candidate.ScenarioPack.Digest},
		Participant:         releaseevidence.AdoptionPilotParticipant{Identifier: "pilot-a", Relationship: "external-non-maintainer"},
		Execution:           releaseevidence.AdoptionPilotExecution{GuideRef: "docs/authoring-tutorial.md@v0.3.0", Scenario: "smoke", Runtime: "native", OS: "linux", Arch: "amd64", PostgresMajor: 16, StartedAt: "2026-08-14T12:34:56Z", FinishedAt: "2026-08-14T12:35:56Z", AuthoredOrModifiedScenario: &falseValue, MaintainerShellAccess: &falseValue},
		AcceptancePredicate: "The bounded starter records a verifiable result.", Cleanup: releaseevidence.AdoptionPilotCleanup{Status: "completed", Details: "Owned disposable target stopped."},
		Result:             releaseevidence.AdoptionPilotResult{Status: "passed", Summary: "Starter completed.", BundleEvidence: &releaseevidence.AdoptionPilotEvidence{Ref: "urn:example:bundle", Digest: "sha256:" + strings.Repeat("d", 64)}},
		UnresolvedFriction: []releaseevidence.AdoptionPilotFriction{}, Assurance: releaseevidence.AdoptionPilotAssurance{ProductionSafetyClaim: &falseValue, RepresentativePerformanceClaim: &falseValue, BenchmarkDecisionClaim: &falseValue},
	}
	recordBytes, _ := json.Marshal(record)
	recordPath := filepath.Join(dir, "record.json")
	if err := os.WriteFile(recordPath, recordBytes, 0o644); err != nil {
		t.Fatal(err)
	}
	attached := filepath.Join(dir, "index-r1.json")
	ref := "https://evidence.example.org/pilots/a.json"
	if _, err := releaseevidence.AttachGate(releaseevidence.GateAttachOptions{IndexPath: initial, Gate: "adoption_pilot_1", EvidenceFile: recordPath, EvidenceRef: ref, Output: attached}); err != nil {
		t.Fatal(err)
	}
	indexBytes, err := os.ReadFile(attached)
	if err != nil {
		t.Fatal(err)
	}
	embed := func(b []byte) releaseevidence.RemoteObjectBytes {
		h := sha256.Sum256(b)
		return releaseevidence.RemoteObjectBytes{Digest: "sha256:" + hex.EncodeToString(h[:]), Size: int64(len(b)), Base64: base64.StdEncoding.EncodeToString(b)}
	}
	object := releaseevidence.RemoteObject{SchemaVersion: releaseevidence.RemoteObjectSchema, ArtifactType: releaseevidence.RemoteObjectType, Gate: "adoption_pilot_1", ObservedAt: "2026-09-09T12:00:00Z", Source: releaseevidence.RemoteObjectSource{Ref: ref, AllowedOrigin: "https://evidence.example.org", Method: "https-get", Observation: "unsigned-local-transport-observation"}, Index: embed(indexBytes), Record: embed(recordBytes), Assurance: releaseevidence.RemoteObjectAssurance{ProducerAuthenticity: "unverified", RemoteRetention: "unverified", NestedEvidence: "not-fetched", AuthorizationEligible: false}}
	content, _ := json.Marshal(object)
	output := filepath.Join(t.TempDir(), "observation.json")
	if err := os.WriteFile(output, content, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(output, 0o644); err != nil {
		t.Fatal(err)
	}
	previousDirectory, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chdir(t.TempDir()); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := os.Chdir(previousDirectory); err != nil {
			t.Error(err)
		}
	})
	t.Setenv("PATH", "")
	t.Setenv("PGWORKBENCH_ROOT", "does-not-exist")
	for _, useJSON := range []bool{false, true} {
		args := []string{"object", "verify", output}
		if useJSON {
			args = append(args, "--json")
		}
		var rendered bytes.Buffer
		if err := runEvidenceTo(&rendered, args); err != nil {
			t.Fatal(err)
		}
		if useJSON {
			var checked releaseevidence.RemoteObjectVerification
			if err := json.Unmarshal(rendered.Bytes(), &checked); err != nil {
				t.Fatal(err)
			}
			if !checked.Valid || checked.RemoteRechecked || checked.Assurance.AuthorizationEligible || checked.IndexVerification.Decision != "no-go" {
				t.Fatalf("unsafe output %+v", checked)
			}
		} else {
			for _, expected := range []string{"VALID:", "remote-rechecked=false", "producer=unverified", "retention=unverified", "authorization-eligible=false"} {
				if !strings.Contains(rendered.String(), expected) {
					t.Fatalf("missing %q: %s", expected, rendered.String())
				}
			}
		}
	}
}
