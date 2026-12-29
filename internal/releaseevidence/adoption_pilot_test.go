package releaseevidence

import (
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"

	"github.com/r314tive/postgres-experiment-workbench/internal/schemavalidation"
)

func TestAdoptionPilotRequiresExactCandidateAndBoundedClaims(t *testing.T) {
	index := openIndex(RecordStatusActive)
	record := validAdoptionPilot(index.Candidate, "external-pilot-a", false)
	if err := validateAdoptionPilotRecord(record, index.Candidate); err != nil {
		t.Fatalf("valid pilot: %v", err)
	}
	registry, err := schemavalidation.CompileDir(filepath.Join("..", "..", "schemas"))
	if err != nil {
		t.Fatal(err)
	}
	if err := registry.ValidateJSON("adoption-pilot-record.schema.json", marshalRecord(t, record, true)); err != nil {
		t.Fatalf("valid pilot schema: %v", err)
	}
	for name, test := range map[string]struct {
		mutate func(*AdoptionPilotRecord)
		want   string
	}{
		"wrong candidate":  {func(value *AdoptionPilotRecord) { value.Candidate.GitCommit = strings.Repeat("b", 40) }, "candidate"},
		"wrong guide tag":  {func(value *AdoptionPilotRecord) { value.Execution.GuideRef = "docs/authoring-tutorial.md@v0.0.1" }, "released guide"},
		"production claim": {func(value *AdoptionPilotRecord) { value.Assurance.ProductionSafetyClaim = boolPointer(true) }, "claims"},
		"authored with shell": {func(value *AdoptionPilotRecord) {
			value.Execution.AuthoredOrModifiedScenario = boolPointer(true)
			value.Execution.MaintainerShellAccess = boolPointer(true)
		}, "maintainer shell"},
	} {
		t.Run(name, func(t *testing.T) {
			copy := record
			test.mutate(&copy)
			if err := validateAdoptionPilotRecord(copy, index.Candidate); err == nil || !strings.Contains(err.Error(), test.want) {
				t.Fatalf("error = %v, want %q", err, test.want)
			}
		})
	}
}

func TestPilotAttachmentsRequireDistinctParticipantsAndAuthoringProof(t *testing.T) {
	directory := t.TempDir()
	indexPath, _, index := writeAttachIndex(t, directory, true)
	first := validAdoptionPilot(index.Candidate, "external-pilot-a", false)
	firstPath := writePilotRecord(t, directory, "first.json", first)
	firstResult, err := AttachGate(GateAttachOptions{IndexPath: indexPath, Gate: "adoption_pilot_1", EvidenceFile: firstPath, EvidenceRef: "urn:pgworkbench:pilot-a", Output: filepath.Join(directory, "index-r1.json")})
	if err != nil {
		t.Fatal(err)
	}
	if firstResult.GateStatus != GateStatusPassed {
		t.Fatalf("first result = %+v", firstResult)
	}
	if _, err := AttachGate(GateAttachOptions{IndexPath: firstResult.Output, Gate: "adoption_pilot_2", EvidenceFile: firstPath, EvidenceRef: "urn:pgworkbench:pilot-a", Output: filepath.Join(directory, "index-r2.json")}); err == nil || !strings.Contains(err.Error(), "distinct") {
		t.Fatalf("same participant error = %v", err)
	}

	second := validAdoptionPilot(index.Candidate, "external-pilot-b", true)
	secondPath := writePilotRecord(t, directory, "second.json", second)
	secondResult, err := AttachGate(GateAttachOptions{IndexPath: firstResult.Output, Gate: "adoption_pilot_2", EvidenceFile: secondPath, EvidenceRef: "urn:pgworkbench:pilot-b", Output: filepath.Join(directory, "index-r2.json")})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := AttachGate(GateAttachOptions{IndexPath: secondResult.Output, Gate: "independent_authoring_reproduction", EvidenceFile: secondPath, EvidenceRef: "urn:pgworkbench:pilot-b", Output: filepath.Join(directory, "index-r3.json")}); err == nil || !strings.Contains(err.Error(), "independent review") {
		t.Fatalf("two starter smoke records and authoring without independent review accepted: %v", err)
	}
	if _, err := os.Stat(filepath.Join(directory, "index-r3.json")); !os.IsNotExist(err) {
		t.Fatalf("rejected smoke must not publish a successor: %v", err)
	}
	review := validReviewedPilot(index.Candidate, second.Participant.Identifier, first.Participant.Identifier)
	reviewPath := writePilotRecord(t, directory, "review.json", review)
	if _, err := AttachGate(GateAttachOptions{IndexPath: secondResult.Output, Gate: "independent_authoring_reproduction", EvidenceFile: reviewPath, EvidenceRef: "urn:pgworkbench:pilot-review", Output: filepath.Join(directory, "index-r3.json")}); err != nil {
		t.Fatal(err)
	}
	attached, err := LoadFile(filepath.Join(directory, "index-r3.json"))
	if err != nil {
		t.Fatal(err)
	}
	handoff := attached.Gates.IndependentAuthoringReproduction.Evidence.Record
	if attached.Gates.AdoptionPilot1.Evidence.Record.Subject != "external-pilot-a" || attached.Gates.AdoptionPilot2.Evidence.Record.Subject != "external-pilot-b" || handoff.Subject != "external-pilot-b" || handoff.Reviewer != "external-pilot-a" || handoff.Adapter != IndependentAuthoringPilotAdapterV2 {
		t.Fatalf("pilot identities were not retained: %+v", attached.Gates)
	}
	registry, err := schemavalidation.CompileDir(filepath.Join("..", "..", "schemas"))
	if err != nil {
		t.Fatal(err)
	}
	if err := registry.ValidateJSON("release-evidence-index.schema.json", mustRead(t, filepath.Join(directory, "index-r3.json"))); err != nil {
		t.Fatalf("pilot attachment index schema: %v", err)
	}
	if err := registry.ValidateJSON("adoption-pilot-record.schema.json", mustRead(t, reviewPath)); err != nil {
		t.Fatalf("independent review schema: %v", err)
	}
	for _, reviewer := range []string{"", handoff.Subject, "third-party"} {
		handoff.Reviewer = reviewer
		if verified := Verify(attached); verified.Valid || verified.Decision != DecisionNoGo {
			t.Fatalf("invalid reviewer %q accepted: %+v", reviewer, verified)
		}
	}
}

func TestVerifyRejectsTransplantedPilotIdentity(t *testing.T) {
	index := openIndex(RecordStatusActive)
	index.SchemaVersion = SchemaVersionV3
	index.Lineage = &Lineage{Revision: 0}
	index.Gates.AdoptionPilot1 = Gate{Status: GateStatusPassed, Evidence: pilotEvidence("external-pilot-a", AdoptionPilotAdapter)}
	index.Gates.AdoptionPilot2 = Gate{Status: GateStatusPassed, Evidence: pilotEvidence("external-pilot-a", AdoptionPilotAdapter)}
	verification := Verify(index)
	if verification.Valid || !sliceContainsSubstring(verification.Issues, "distinct external participant") {
		t.Fatalf("transplanted pilot identities accepted: %+v", verification)
	}
}

func TestPilotReviewRequiresExplicitUnaidedHandoff(t *testing.T) {
	registry, err := schemavalidation.CompileDir(filepath.Join("..", "..", "schemas"))
	if err != nil {
		t.Fatal(err)
	}
	index := openIndex(RecordStatusActive)
	index.Gates.AdoptionPilot1 = Gate{Status: GateStatusPassed, Evidence: pilotEvidence("author", BoundStarterAdapter)}
	index.Gates.AdoptionPilot2 = Gate{Status: GateStatusPassed, Evidence: pilotEvidence("reviewer", BoundStarterAdapter)}
	for name, mutate := range map[string]func(*AdoptionPilotRecord){
		"missing review":    func(p *AdoptionPilotRecord) { p.IndependentReview = nil },
		"tag without guide": func(p *AdoptionPilotRecord) { p.Execution.GuideRef = "@" + index.Candidate.Tag },
		"repeated tag":      func(p *AdoptionPilotRecord) { p.Execution.GuideRef += "@" + index.Candidate.Tag },
		"starter guide": func(p *AdoptionPilotRecord) {
			p.Execution.GuideRef = "docs/authoring-tutorial.md@" + index.Candidate.Tag
		},
		"unsupported handoff OS":      func(p *AdoptionPilotRecord) { p.Execution.OS = "linux" },
		"unsupported handoff runtime": func(p *AdoptionPilotRecord) { p.Execution.Runtime = "docker" },
		"missing asset":               func(p *AdoptionPilotRecord) { p.Candidate.AssetFingerprint = "" },
		"review on v1":                func(p *AdoptionPilotRecord) { p.SchemaVersion = AdoptionPilotSchema },
		"not authored":                func(p *AdoptionPilotRecord) { p.Execution.AuthoredOrModifiedScenario = boolPointer(false) },
		"maintainer shell":            func(p *AdoptionPilotRecord) { p.Execution.MaintainerShellAccess = boolPointer(true) },
		"no verification":             func(p *AdoptionPilotRecord) { p.Result.MaintainerVerification = nil },
		"maintainer review":           func(p *AdoptionPilotRecord) { p.IndependentReview.Reviewer.Relationship = "maintainer" },
		"missing report":              func(p *AdoptionPilotRecord) { p.IndependentReview.ReviewEvidence = nil },
		"no defect":                   func(p *AdoptionPilotRecord) { p.IndependentReview.SeededDefect = " " },
		"missing outcome":             func(p *AdoptionPilotRecord) { p.IndependentReview.SeededDefectFound = nil },
		"miss claimed pass":           func(p *AdoptionPilotRecord) { p.IndependentReview.SeededDefectFound = boolPointer(false) },
		"no limits":                   func(p *AdoptionPilotRecord) { p.IndependentReview.Limitations = "\t" },
		"author helped":               func(p *AdoptionPilotRecord) { p.IndependentReview.AuthorIntervention = boolPointer(true) },
		"author checkout":             func(p *AdoptionPilotRecord) { p.IndependentReview.AuthorCheckoutUsed = boolPointer(true) },
		"private logs":                func(p *AdoptionPilotRecord) { p.IndependentReview.PrivateLogsUsed = boolPointer(true) },
		"missing logs flag":           func(p *AdoptionPilotRecord) { p.IndependentReview.PrivateLogsUsed = nil },
		"no relocation":               func(p *AdoptionPilotRecord) { p.IndependentReview.RelocatedBundleVerified = boolPointer(false) },
		"SQL differs":                 func(p *AdoptionPilotRecord) { p.IndependentReview.LocalSQLMatched = boolPointer(false) },
		"no replay":                   func(p *AdoptionPilotRecord) { p.IndependentReview.ReplayedAfterInspection = boolPointer(false) },
	} {
		t.Run(name, func(t *testing.T) {
			record := validReviewedPilot(index.Candidate, "author", "reviewer")
			mutate(&record)
			if err := registry.ValidateJSON("adoption-pilot-record.schema.json", marshalRecord(t, record, true)); err == nil {
				t.Fatal("invalid review passed the schema")
			}
			if _, err := pilotAttachment(record, index, "independent_authoring_reproduction"); err == nil {
				t.Fatal("invalid review passed the adapter")
			}
		})
	}
	for name, mutate := range map[string]func(*AdoptionPilotRecord){
		"candidate":      func(p *AdoptionPilotRecord) { p.Candidate.GitCommit = strings.Repeat("f", 40) },
		"rebuilt asset":  func(p *AdoptionPilotRecord) { p.Candidate.AssetFingerprint = strings.Repeat("f", 64) },
		"other version":  func(p *AdoptionPilotRecord) { p.Execution.GuideRef = "docs/sql-review.md@v0.0.1" },
		"self review":    func(p *AdoptionPilotRecord) { p.IndependentReview.Reviewer = p.Participant },
		"third reviewer": func(p *AdoptionPilotRecord) { p.IndependentReview.Reviewer.Identifier = "outsider" },
		"third author":   func(p *AdoptionPilotRecord) { p.Participant.Identifier = "outsider" },
		"different archive": func(p *AdoptionPilotRecord) {
			p.IndependentReview.ReviewedBundleDigest = strings.ReplaceAll(p.Result.BundleEvidence.Digest, "aa", "dd")
		},
		"same bundle ref": func(p *AdoptionPilotRecord) { p.IndependentReview.ReviewEvidence.Ref = p.Result.BundleEvidence.Ref },
		"same bundle bytes": func(p *AdoptionPilotRecord) {
			p.IndependentReview.ReviewEvidence.Digest = p.Result.BundleEvidence.Digest
		},
		"same maintainer":   func(p *AdoptionPilotRecord) { p.IndependentReview.ReviewEvidence = p.Result.MaintainerVerification },
		"same verification": func(p *AdoptionPilotRecord) { p.Result.MaintainerVerification = p.Result.BundleEvidence },
	} {
		t.Run(name, func(t *testing.T) {
			record := validReviewedPilot(index.Candidate, "author", "reviewer")
			mutate(&record)
			if _, err := pilotAttachment(record, index, "independent_authoring_reproduction"); err == nil {
				t.Fatal("cross-record mismatch passed the adapter")
			}
		})
	}
	record := validReviewedPilot(index.Candidate, "author", "reviewer")
	starter := index.Gates.AdoptionPilot2.Evidence
	previous := starter.CapturedAt
	starter.CapturedAt = "2026-08-14T12:35:01Z"
	if _, err := pilotAttachment(record, index, "independent_authoring_reproduction"); err == nil {
		t.Fatal("review recorded before its starter passed")
	}
	starter.CapturedAt = previous
	if _, err := pilotAttachment(record, index, "adoption_pilot_1"); err == nil {
		t.Fatal("review record reused as starter")
	}
	for _, status := range []string{GateStatusOpen, GateStatusFailed} {
		index.Gates.AdoptionPilot2.Status = status
		if _, err := pilotAttachment(record, index, "independent_authoring_reproduction"); err == nil {
			t.Fatalf("review attached before both starters passed: %s", status)
		}
	}
}

func TestPilotMissedDefectRetainsFailedReviewAcrossRelocation(t *testing.T) {
	f := newIndependentClosureFixture(t)
	f.attach(t, "adoption_pilot_1", validAdoptionPilot(f.index.Candidate, "author", false))
	f.attach(t, "adoption_pilot_2", validAdoptionPilot(f.index.Candidate, "reviewer", false))
	record := validReviewedPilot(f.index.Candidate, "author", "reviewer")
	record.IndependentReview.SeededDefectFound = boolPointer(false)
	record.Result.Status = GateStatusFailed
	record.Result.Summary = "Reviewer missed the seeded cutoff defect."
	registry, err := schemavalidation.CompileDir(filepath.Join("..", "..", "schemas"))
	if err != nil {
		t.Fatal(err)
	}
	if err := registry.ValidateJSON("adoption-pilot-record.schema.json", marshalRecord(t, record, true)); err != nil {
		t.Fatalf("explicit negative result failed schema: %v", err)
	}
	f.attach(t, "independent_authoring_reproduction", record)
	root := f.bundle(t)
	checked := independentClosureAssertValid(t, root, f.records, 3, 3).Bundle.IndexVerification
	if checked.ReadinessStatus != StatusFailed || checked.ReadinessDecision != DecisionNoGo || len(checked.FailedGates) != 1 || checked.FailedGates[0] != "independent_authoring_reproduction" {
		t.Fatalf("missed seeded defect must persist as failed, not open or passed: %+v", checked)
	}
	independentClosureRewriteIndexes(t, root, func(index *Index) {
		if gate := &index.Gates.IndependentAuthoringReproduction; gate.Evidence != nil {
			gate.Status = GateStatusPassed
		}
	})
	independentClosureRejectMetadataLie(t, root, f.records)
}

func TestPilotLegacyAuthoringReplaysWithoutSatisfyingIndependentReview(t *testing.T) {
	f := newIndependentClosureFixture(t)
	f.attach(t, "adoption_pilot_1", validAdoptionPilot(f.index.Candidate, "reviewer", false))
	f.attach(t, "adoption_pilot_2", validAdoptionPilot(f.index.Candidate, "author", true))
	f.legacyAuthoring(t)
	historical := mustRead(t, f.head)
	checked := independentClosureAssertValid(t, f.bundle(t), f.records, 2, 3).Bundle.IndexVerification
	if !contains(checked.OpenGates, "independent_authoring_reproduction") || contains(checked.PassedGates, "independent_authoring_reproduction") ||
		!sliceContainsSubstring(checked.Warnings, "lacks independent review") || len(checked.PassedGates) != 2 || checked.ReadinessDecision != DecisionNoGo {
		t.Fatalf("historical authoring upgraded to reviewed handoff: %+v", checked)
	}
	assertFileBytes(t, f.head, historical)
}

func (f *independentClosureFixture) legacyAuthoring(t *testing.T) {
	t.Helper()
	// Reconstruct the historical revision with one v1 record serving both
	// starter and authoring. Its reasons and direct records must not change.
	previous := mustRead(t, f.head)
	index, err := Parse(previous)
	if err != nil {
		t.Fatal(err)
	}
	f.revision++
	index.Lineage = &Lineage{Revision: int64(f.revision), PreviousIndexDigest: stringPointer(independentClosureDigest(previous))}
	authoring := *index.Gates.AdoptionPilot2.Evidence
	authoring.Record = &EvidenceRecord{
		SchemaVersion: AdoptionPilotSchema, ArtifactType: AdoptionPilotType,
		Adapter: IndependentAuthoringPilotAdapter, Subject: authoring.Record.Subject,
	}
	index.Gates.IndependentAuthoringReproduction = Gate{Status: GateStatusPassed, Evidence: &authoring}
	for i, reason := range index.Decision.Reasons {
		if reason == "open readiness requirement: independent_authoring_reproduction" {
			index.Decision.Reasons[i] = "unqualified evidence cannot authorize release: independent_authoring_reproduction"
		}
	}
	sort.Strings(index.Decision.Reasons)
	f.head = filepath.Join(f.chain, bundleIndexName(index.Lineage.Revision))
	if _, err := WriteNew(f.head, index); err != nil {
		t.Fatal(err)
	}
}

func pilotEvidence(subject, adapter string) *Evidence {
	return &Evidence{Ref: "urn:pgworkbench:" + subject, Digest: "sha256:" + strings.Repeat("d", 64), CapturedAt: testTime, Record: &EvidenceRecord{SchemaVersion: AdoptionPilotSchema, ArtifactType: AdoptionPilotType, Adapter: adapter, Subject: subject}, Assurance: &EvidenceAssurance{Durability: EvidenceDurabilityAsserted, Authenticity: EvidenceAuthenticityUnverified}}
}

func validAdoptionPilot(candidate Candidate, participant string, authored bool) AdoptionPilotRecord {
	evidence := func(suffix string) *AdoptionPilotEvidence {
		return &AdoptionPilotEvidence{Ref: "urn:pgworkbench:" + suffix, Digest: "sha256:" + strings.Repeat("c", 64)}
	}
	record := AdoptionPilotRecord{SchemaVersion: AdoptionPilotSchema, ArtifactType: AdoptionPilotType, RecordStatus: "completed", PilotID: participant + "-record", RecordedAt: "2026-08-14T12:35:00Z", Candidate: AdoptionPilotCandidate{Version: candidate.Version, GitCommit: candidate.GitCommit, PackDigest: candidate.ScenarioPack.Digest}, Participant: AdoptionPilotParticipant{Identifier: participant, Relationship: "external-non-maintainer"}, Execution: AdoptionPilotExecution{GuideRef: "docs/authoring-tutorial.md@" + candidate.Tag, Scenario: "smoke", Runtime: "native", OS: "linux", Arch: "amd64", PostgresMajor: 16, StartedAt: testTime, FinishedAt: "2026-08-14T12:34:57Z", AuthoredOrModifiedScenario: boolPointer(authored), MaintainerShellAccess: boolPointer(false)}, AcceptancePredicate: "The released starter reaches a terminal verdict and its relocated bundle verifies independently.", Cleanup: AdoptionPilotCleanup{Status: "completed", Details: "The disposable runtime was stopped and removed."}, Result: AdoptionPilotResult{Status: GateStatusPassed, Summary: "Completed bounded starter scenario.", BundleEvidence: evidence(participant + "-bundle")}, UnresolvedFriction: []AdoptionPilotFriction{}, Assurance: AdoptionPilotAssurance{ProductionSafetyClaim: boolPointer(false), RepresentativePerformanceClaim: boolPointer(false), BenchmarkDecisionClaim: boolPointer(false)}}
	record.Candidate.AssetFingerprint = candidate.AssetFingerprint
	if authored {
		record.Result.MaintainerVerification = evidence(participant + "-maintainer")
	}
	return record
}

func validReviewedPilot(candidate Candidate, author, reviewer string) AdoptionPilotRecord {
	record := validAdoptionPilot(candidate, author, true)
	record.SchemaVersion = AdoptionPilotSchemaV2
	record.Candidate.AssetFingerprint = candidate.AssetFingerprint
	record.PilotID = author + "-handoff"
	record.Execution.OS = "darwin"
	record.Execution.GuideRef = "docs/sql-review.md@" + candidate.Tag
	record.Execution.Scenario = "retention-boundary"
	record.AcceptancePredicate = "Rows at the retention boundary must survive."
	record.Result.Summary = "Reviewer reproduced inclusive deletion after inspecting the relocated archive."
	record.Result.BundleEvidence.Ref = "urn:pgworkbench:retention-archive"
	record.Result.BundleEvidence.Digest = "sha256:" + strings.Repeat("a", 64)
	record.Result.MaintainerVerification.Ref = "urn:pgworkbench:retention-verification"
	record.IndependentReview = &AdoptionPilotReview{
		Reviewer:                AdoptionPilotParticipant{Identifier: reviewer, Relationship: "external-non-maintainer"},
		ReviewedBundleDigest:    record.Result.BundleEvidence.Digest,
		ReviewEvidence:          &AdoptionPilotEvidence{Ref: "urn:pgworkbench:retention-review", Digest: "sha256:" + strings.Repeat("b", 64)},
		SeededDefect:            "Inclusive deletion removed the row at the cutoff.",
		SeededDefectFound:       boolPointer(true),
		Limitations:             "Single synthetic cutoff; no concurrent writers or production cost measurements.",
		PrivateLogsUsed:         boolPointer(false),
		AuthorIntervention:      boolPointer(false),
		AuthorCheckoutUsed:      boolPointer(false),
		RelocatedBundleVerified: boolPointer(true),
		LocalSQLMatched:         boolPointer(true),
		ReplayedAfterInspection: boolPointer(true),
	}
	return record
}

func writePilotRecord(t *testing.T, directory, name string, record AdoptionPilotRecord) string {
	t.Helper()
	path := filepath.Join(directory, name)
	if err := os.WriteFile(path, marshalRecord(t, record, true), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}
