package releaseevidence

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"testing"
)

// These fixtures use the existing public attachment and bundle writers, never
// the new closure implementation, to construct the expected byte identities.
type independentClosureFixture struct {
	chain, records, head string
	index                Index
	draft                ReleaseAssetVerification
	revision             int
	files                map[string]string
	gateFiles            map[string]string
}

func newIndependentClosureFixture(t *testing.T) *independentClosureFixture {
	t.Helper()
	index, draft := releaseAssetAttachFixture(t, releaseQualificationDraft)
	index, err := NewIndex(index.Candidate, testTime)
	if err != nil {
		t.Fatal(err)
	}
	f := &independentClosureFixture{chain: t.TempDir(), records: t.TempDir(), index: index, draft: draft, files: map[string]string{}, gateFiles: map[string]string{}}
	f.head = filepath.Join(f.chain, "index-r0.json")
	if _, err := WriteNew(f.head, index); err != nil {
		t.Fatal(err)
	}
	return f
}

func independentClosureDigest(content []byte) string {
	sum := sha256.Sum256(content)
	return "sha256:" + hex.EncodeToString(sum[:])
}

func (f *independentClosureFixture) retain(t *testing.T, content []byte) string {
	t.Helper()
	digest := independentClosureDigest(content)
	if name, exists := f.files[digest]; exists {
		return filepath.Join(f.records, name)
	}
	// Original file names need not match a gate or a claimed durable URI.
	name := fmt.Sprintf("operator-original-%02d.json", len(f.files)+1)
	path := filepath.Join(f.records, name)
	if err := os.WriteFile(path, content, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(path, 0o644); err != nil {
		t.Fatal(err)
	}
	f.files[digest] = name
	return path
}

func (f *independentClosureFixture) attachBytes(t *testing.T, gate string, content []byte) {
	t.Helper()
	recordPath := f.retain(t, content)
	f.revision++
	next := filepath.Join(f.chain, fmt.Sprintf("index-r%d.json", f.revision))
	if _, err := AttachGate(GateAttachOptions{IndexPath: f.head, Gate: gate, EvidenceFile: recordPath, EvidenceRef: "urn:pgworkbench:independent-record:" + gate, Output: next}); err != nil {
		t.Fatalf("attach %s: %v", gate, err)
	}
	f.gateFiles[gate] = recordPath
	f.head = next
}

func (f *independentClosureFixture) attach(t *testing.T, gate string, record any) {
	t.Helper()
	f.attachBytes(t, gate, marshalRecord(t, record, true))
}

func (f *independentClosureFixture) controls(t *testing.T) {
	t.Helper()
	path := f.retain(t, marshalRecord(t, controlsAttachRecordFixture(t, f.index.Candidate), true))
	f.revision++
	next := filepath.Join(f.chain, fmt.Sprintf("index-r%d.json", f.revision))
	if _, err := AttachControls(ControlsAttachOptions{IndexPath: f.head, EvidenceFile: path, EvidenceRef: "urn:pgworkbench:independent-record:controls", Output: next}); err != nil {
		t.Fatal(err)
	}
	f.gateFiles["controls"] = path
	f.head = next
}

func (f *independentClosureFixture) bundle(t *testing.T) string {
	t.Helper()
	archive := filepath.Join(t.TempDir(), "closure.tar.gz")
	if _, err := CreateBundle(f.head, archive); err != nil {
		t.Fatal(err)
	}
	return extractBundleForTest(t, archive, t.TempDir())
}

func independentClosureAssertValid(t *testing.T, root, records string, recordCount, attachmentCount int) RecordClosureVerification {
	t.Helper()
	checked, err := VerifyRecordClosure(root, records)
	if err != nil || !checked.Valid || !checked.DirectRecordClosure {
		t.Fatalf("exact record closure: %+v, %v", checked, err)
	}
	if checked.Scope != "offline-direct-record-closure" || checked.RemoteRechecked || checked.Assurance.AuthorizationEligible || checked.Assurance.ProducerAuthenticity != "unverified" || checked.Assurance.RemoteRetention != "unverified" || checked.Assurance.NestedEvidence != "not-fetched" || checked.Bundle.IndexVerification.AuthorizationEligible || checked.Bundle.IndexVerification.Decision != DecisionNoGo {
		t.Fatalf("offline closure promoted its assurance: %+v", checked)
	}
	count := 0
	names := []string{}
	for _, record := range checked.Records {
		names = append(names, record.Name)
		content := mustRead(t, filepath.Join(records, record.Name))
		if record.Digest != independentClosureDigest(content) || record.Size != int64(len(content)) {
			t.Fatalf("record exact byte identity changed: %+v", record)
		}
		count += len(record.Attachments)
	}
	if len(checked.Records) != recordCount || count != attachmentCount || !sort.StringsAreSorted(names) {
		t.Fatalf("record/attachment inventory: files=%d attachments=%d names=%v", len(checked.Records), count, names)
	}
	return checked
}

func fullClosureFixture(t *testing.T, legacyAuthoring bool) (*independentClosureFixture, map[string]int64) {
	t.Helper()
	f := newIndependentClosureFixture(t)
	public := releaseAssetRecordFixture(t, f.index.Candidate, releaseQualificationPublished)
	first := aggregateRecordFixture(t, f.index.Candidate, 1, f.draft, nil)
	firstDigest := independentClosureDigest(marshalRecord(t, first, true))
	pilotA := validAdoptionPilot(f.index.Candidate, "closure-pilot-a", false)
	pilotB := validAdoptionPilot(f.index.Candidate, "closure-pilot-b", true)
	cases := []struct {
		gate   string
		record any
	}{
		{"source_compatibility", compatibilityRecordFixture(t, f.index.Candidate, "source", f.draft)},
		{"aggregate_attempt_1", first},
		{"aggregate_attempt_2", aggregateRecordFixture(t, f.index.Candidate, 2, f.draft, &firstDigest)},
		{"draft_asset_verification", f.draft},
		{"draft_compatibility_7_cells", compatibilityRecordFixture(t, f.index.Candidate, releaseQualificationDraft, f.draft)},
		{"draft_external_drivers", externalDriverRecordFixture(f.index.Candidate)},
		{"publication", releasePublicationRecordFixture(public)},
		{"public_asset_verification", public},
		{"published_compatibility_7_cells", compatibilityRecordFixture(t, f.index.Candidate, releaseQualificationPublished, public)},
		{"critical_finding_review", validCriticalFindingReview(f.index.Candidate)},
		{"adoption_pilot_1", pilotA},
		{"adoption_pilot_2", pilotB},
		{"independent_authoring_reproduction", validReviewedPilot(f.index.Candidate, pilotB.Participant.Identifier, pilotA.Participant.Identifier)},
	}
	want := map[string]int64{}
	for index, item := range cases {
		want["gates."+item.gate] = int64(index + 1)
		if legacyAuthoring && item.gate == "independent_authoring_reproduction" {
			f.legacyAuthoring(t)
		} else {
			f.attach(t, item.gate, item.record)
		}
	}
	f.controls(t)
	return f, want
}

func TestRecordClosureIndependentAllAdaptersAndDeduplicatedSources(t *testing.T) {
	f, want := fullClosureFixture(t, false)
	root := f.bundle(t)
	before := map[string][]byte{}
	for _, dir := range []string{root, f.records} {
		entries, err := os.ReadDir(dir)
		if err != nil {
			t.Fatal(err)
		}
		for _, entry := range entries {
			path := filepath.Join(dir, entry.Name())
			before[path] = mustRead(t, path)
		}
	}
	t.Setenv("PATH", "")
	checked := independentClosureAssertValid(t, root, f.records, 14, 16)
	if len(checked.Bundle.IndexVerification.PassedGates) != 16 || len(checked.Bundle.IndexVerification.UnqualifiedEvidence) != 16 {
		t.Fatalf("all sixteen requirements must remain unqualified: %+v", checked.Bundle.IndexVerification)
	}
	for _, target := range []string{"preventive_controls.tag_ruleset", "preventive_controls.tag_ruleset.bypass_review", "preventive_controls.immutable_releases"} {
		want[target] = 14
	}
	for _, record := range checked.Records {
		for _, attachment := range record.Attachments {
			if attachment.Revision != want[attachment.Target] || attachment.Adapter == "" {
				t.Fatalf("wrong transition association: %+v", attachment)
			}
			delete(want, attachment.Target)
		}
	}
	if len(want) != 0 {
		t.Fatalf("missing typed replay: %v", want)
	}
	again := independentClosureAssertValid(t, root, f.records, 14, 16)
	if !reflect.DeepEqual(checked, again) {
		t.Fatal("unchanged offline verification is nondeterministic")
	}
	for path, content := range before {
		assertFileBytes(t, path, content)
	}
}

func TestBundleInventoryHistoricalReadinessIsNotCurrentAcceptance(t *testing.T) {
	for _, tc := range []struct {
		name        string
		legacy      bool
		recordCount int
	}{
		{"author-only", true, 13},
		{"independently-reviewed", false, 14},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f, _ := fullClosureFixture(t, tc.legacy)
			root := f.bundle(t)
			inventory := readBundleTestInventory(t, root)
			// A fully attached pre-review v3 chain recorded passing readiness
			// but could not authorize release. Freeze that exact wire outcome.
			want := BundleOutcome{
				Status: StatusOpen, Decision: DecisionNoGo,
				ReadinessStatus: StatusPassed, ReadinessDecision: DecisionGo,
				AssuranceStatus: AssuranceOperatorAttested, AuthorizationEligible: false,
			}
			if inventory.Outcome != want {
				t.Fatalf("repacking changed the original inventory outcome: got %+v, want %+v", inventory.Outcome, want)
			}
			current := independentClosureAssertValid(t, root, f.records, tc.recordCount, 16).Bundle.IndexVerification
			if tc.legacy {
				if current.ReadinessStatus != StatusOpen || current.ReadinessDecision != DecisionNoGo ||
					len(current.OpenGates) != 1 || current.OpenGates[0] != "independent_authoring_reproduction" {
					t.Fatalf("legacy outcome leaked into current readiness: %+v", current)
				}
			} else if current.ReadinessStatus != StatusPassed || current.ReadinessDecision != DecisionGo {
				t.Fatalf("independent review did not satisfy current readiness: %+v", current)
			}

			// Even the current result is not a valid replacement for the
			// recorded outcome of the historical chain.
			inventory.Outcome.ReadinessStatus = StatusOpen
			inventory.Outcome.ReadinessDecision = DecisionNoGo
			writeBundleTestInventory(t, root, inventory)
			checked, err := VerifyBundle(root)
			if err != nil || checked.Valid || !sliceContainsSubstring(checked.Issues, "outcome does not match") {
				t.Fatalf("substituted inventory did not fail outcome verification: %+v, %v", checked, err)
			}
		})
	}
}

func TestRecordClosureIndependentFailedOutcomesRemainValidNoGo(t *testing.T) {
	for _, gate := range []string{"critical_finding_review", "adoption_pilot_1"} {
		t.Run(gate, func(t *testing.T) {
			f := newIndependentClosureFixture(t)
			if gate == "critical_finding_review" {
				r := validCriticalFindingReview(f.index.Candidate)
				r.Decision.Status = DecisionNoGo
				f.attach(t, gate, r)
			} else {
				r := validAdoptionPilot(f.index.Candidate, "closure-failed-pilot", false)
				r.Result.Status = GateStatusFailed
				f.attach(t, gate, r)
			}
			root := f.bundle(t)
			checked := independentClosureAssertValid(t, root, f.records, 1, 1)
			if checked.Bundle.IndexVerification.Status != StatusFailed || checked.Records[0].Attachments[0].Status != GateStatusFailed {
				t.Fatalf("failed source was promoted: %+v", checked)
			}
			// An internally consistent metadata-only chain can lie about the
			// outcome. Original record replay must still reject that lie.
			independentClosureRewriteIndexes(t, root, func(i *Index) {
				g, _ := gatePointer(&i.Gates, gate)
				if g.Evidence != nil {
					g.Status = GateStatusPassed
				}
			})
			independentClosureRejectMetadataLie(t, root, f.records)
		})
	}
}

func TestRecordClosureIndependentExactWhitespaceNotCanonicalized(t *testing.T) {
	f := newIndependentClosureFixture(t)
	content := marshalRecord(t, externalDriverRecordFixture(f.index.Candidate), true)
	content = append(content, bytes.Repeat([]byte(" \t\n"), (64*1024-len(content))/3)...)
	content = append(content, bytes.Repeat([]byte(" "), 64*1024-len(content))...)
	f.attachBytes(t, "draft_external_drivers", content)
	root := f.bundle(t)
	independentClosureAssertValid(t, root, f.records, 1, 1)
	path := f.gateFiles["draft_external_drivers"]
	if err := os.WriteFile(path, bytes.TrimSpace(content), 0o644); err != nil {
		t.Fatal(err)
	}
	checked, err := VerifyRecordClosure(root, f.records)
	if err == nil && checked.Valid || checked.DirectRecordClosure {
		t.Fatalf("semantically identical but different original bytes passed: %+v %v", checked, err)
	}
}

// Recompute hashes and canonical derived decisions so the older verifier sees
// a legal revision chain. The new tests must fail on retained record semantics,
// not on an intentionally stale inventory or predecessor digest.
func independentClosureRewriteIndexes(t *testing.T, root string, mutate func(*Index)) {
	t.Helper()
	inventory := readBundleTestInventory(t, root)
	previousDigest := ""
	for revision := int64(0); revision <= inventory.HeadRevision; revision++ {
		path := filepath.Join(root, fmt.Sprintf("index-r%d.json", revision))
		index := readBundleTestIndex(t, path)
		mutate(&index)
		if revision > 0 {
			index.Lineage.PreviousIndexDigest = stringPointer(previousDigest)
			if err := finalizeDerivedDecision(&index, index.Decision.RecordedAt); err != nil {
				t.Fatal(err)
			}
		}
		writeCanonicalBundleTestIndex(t, path, index)
		previousDigest = independentClosureDigest(mustRead(t, path))
	}
	refreshBundleTestInventory(t, root)
}

func independentClosureRejectMetadataLie(t *testing.T, root, records string) {
	t.Helper()
	old, err := VerifyBundle(root)
	if err != nil || !old.Valid {
		t.Fatalf("test must isolate stronger record replay, not old bundle checks: %+v %v", old, err)
	}
	checked, err := VerifyRecordClosure(root, records)
	if err == nil && checked.Valid || checked.DirectRecordClosure || checked.Assurance.AuthorizationEligible {
		t.Fatalf("original record did not defeat recomputed metadata lie: %+v %v", checked, err)
	}
}

func TestRecordClosureIndependentRejectsRehashedMetadataLies(t *testing.T) {
	for _, change := range []string{"workflow identity", "capture time", "control reviewer", "control ruleset identity"} {
		t.Run(change, func(t *testing.T) {
			f := newIndependentClosureFixture(t)
			if strings.HasPrefix(change, "control") {
				f.controls(t)
			} else {
				f.attach(t, "draft_external_drivers", externalDriverRecordFixture(f.index.Candidate))
			}
			root := f.bundle(t)
			independentClosureRewriteIndexes(t, root, func(index *Index) {
				switch change {
				case "workflow identity":
					if e := index.Gates.DraftExternalDrivers.Evidence; e != nil {
						e.RunID = stringPointer("777777777")
					}
				case "capture time":
					if e := index.Gates.DraftExternalDrivers.Evidence; e != nil {
						e.CapturedAt = "2026-08-14T12:38:00Z"
						index.Decision.RecordedAt = e.CapturedAt
					}
				case "control reviewer":
					if index.PreventiveControls.TagRuleset.BypassReview.Evidence != nil {
						index.PreventiveControls.TagRuleset.BypassReview.Reviewer = stringPointer("different-admin")
					}
				case "control ruleset identity":
					if index.PreventiveControls.TagRuleset.BypassReview.Evidence != nil {
						index.PreventiveControls.TagRuleset.BypassReview.RulesetID = int64Pointer(123456)
					}
				}
			})
			independentClosureRejectMetadataLie(t, root, f.records)
		})
	}
}

func TestRecordClosureIndependentReplaysNestedAndPredecessorSemantics(t *testing.T) {
	for _, change := range []string{"aggregate previous digest", "authoring capability", "reviewer", "private logs", "control policy", "duplicate field", "unknown field", "trailing object"} {
		t.Run(change, func(t *testing.T) {
			f := newIndependentClosureFixture(t)
			gate := "draft_external_drivers"
			switch change {
			case "aggregate previous digest":
				gate = "aggregate_attempt_2"
				first := aggregateRecordFixture(t, f.index.Candidate, 1, f.draft, nil)
				f.attach(t, "aggregate_attempt_1", first)
				digest := independentClosureDigest(mustRead(t, f.gateFiles["aggregate_attempt_1"]))
				f.attach(t, gate, aggregateRecordFixture(t, f.index.Candidate, 2, f.draft, &digest))
			case "authoring capability", "reviewer", "private logs":
				f.attach(t, "adoption_pilot_1", validAdoptionPilot(f.index.Candidate, "closure-first", false))
				pilot := validAdoptionPilot(f.index.Candidate, "closure-second", true)
				f.attach(t, "adoption_pilot_2", pilot)
				gate = "independent_authoring_reproduction"
				f.attach(t, gate, validReviewedPilot(f.index.Candidate, pilot.Participant.Identifier, "closure-first"))
			case "control policy":
				gate = "controls"
				f.controls(t)
			default:
				f.attach(t, gate, externalDriverRecordFixture(f.index.Candidate))
			}
			root := f.bundle(t)
			path := f.gateFiles[gate]
			original := mustRead(t, path)
			content := append([]byte(nil), original...)
			var object map[string]any
			if err := json.Unmarshal(content, &object); err != nil {
				t.Fatal(err)
			}
			switch change {
			case "aggregate previous digest":
				object["previous_attempt_record_digest"] = "sha256:" + strings.Repeat("f", 64)
				content = marshalRecord(t, object, true)
			case "authoring capability":
				object["execution"].(map[string]any)["authored_or_modified_scenario"] = false
				content = marshalRecord(t, object, true)
			case "reviewer":
				object["independent_review"].(map[string]any)["reviewer"].(map[string]any)["identifier"] = "closure-outsider"
				content = marshalRecord(t, object, true)
			case "private logs":
				object["independent_review"].(map[string]any)["private_logs_used"] = true
				content = marshalRecord(t, object, true)
			case "control policy":
				object["tag_ruleset"].(map[string]any)["include_pattern"] = "refs/tags/selected*"
				content = marshalRecord(t, object, true)
			case "duplicate field":
				content = bytes.Replace(content, []byte(`"schema_version":`), []byte(`"schema_version":"duplicate","schema_version":`), 1)
			case "unknown field":
				content = bytes.Replace(content, []byte(`"schema_version":`), []byte(`"unrecognized":true,"schema_version":`), 1)
			case "trailing object":
				content = append(content, []byte("{}")...)
			}
			if bytes.Equal(original, content) {
				t.Fatal("record mutation did not change bytes")
			}
			if err := os.WriteFile(path, content, 0o644); err != nil {
				t.Fatal(err)
			}
			oldDigest, newDigest := independentClosureDigest(original), independentClosureDigest(content)
			independentClosureRewriteIndexes(t, root, func(index *Index) {
				for _, requirement := range gateRequirements(index.Gates) {
					if e := requirement.gate.Evidence; e != nil && e.Digest == oldDigest {
						e.Digest = newDigest
					}
				}
				controls := index.PreventiveControls
				for _, e := range []*Evidence{controls.TagRuleset.APIEvidence, controls.TagRuleset.BypassReview.Evidence, controls.ImmutableReleases.APIEvidence} {
					if e != nil && e.Digest == oldDigest {
						e.Digest = newDigest
					}
				}
			})
			independentClosureRejectMetadataLie(t, root, f.records)
		})
	}
}
