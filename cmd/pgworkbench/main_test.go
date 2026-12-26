package main

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/r314tive/postgres-experiment-workbench/internal/benchmarkab"
	"github.com/r314tive/postgres-experiment-workbench/internal/benchmarkexternal"
	"github.com/r314tive/postgres-experiment-workbench/internal/benchmarkrun"
	"github.com/r314tive/postgres-experiment-workbench/internal/experimentrun"
	"github.com/r314tive/postgres-experiment-workbench/internal/releaseassets"
	"github.com/r314tive/postgres-experiment-workbench/internal/releaseevidence"
	"github.com/r314tive/postgres-experiment-workbench/internal/speccatalog"
)

func TestRunEvidenceReleaseTemplateStatus(t *testing.T) {
	index := filepath.Join("..", "..", "evidence", "templates", "release-evidence-index.json")
	var output bytes.Buffer
	if err := runEvidenceTo(&output, []string{"release", "status", index}); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"status=open", "decision=no-go", "valid=true", "open=16", "failed=0", "passed=0", "reason: open readiness requirement:"} {
		if !strings.Contains(output.String(), want) {
			t.Fatalf("release evidence status missing %q:\n%s", want, output.String())
		}
	}
}

func TestRunEvidenceReleaseRejectsMalformedIndex(t *testing.T) {
	index := filepath.Join(t.TempDir(), "index.json")
	if err := os.WriteFile(index, []byte(`{"schema_version":"wrong"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	var output bytes.Buffer
	err := runEvidenceTo(&output, []string{"release", "verify", "--json", index})
	if err == nil {
		t.Fatal("malformed release evidence index was accepted")
	}
}

func TestRunEvidenceReleaseRejectsAmbiguousArguments(t *testing.T) {
	for _, args := range [][]string{
		nil,
		{"release"},
		{"pilot", "verify", "index.json"},
		{"release", "unknown", "index.json"},
		{"release", "verify"},
		{"release", "status", "one.json", "two.json"},
	} {
		if err := runEvidenceTo(io.Discard, args); err == nil || !strings.Contains(err.Error(), "usage:") {
			t.Fatalf("runEvidenceTo(%q) error = %v, want usage", args, err)
		}
	}
}

func TestRunEvidenceCandidateInitRejectsAmbiguousArguments(t *testing.T) {
	for _, test := range []struct {
		args []string
		want string
	}{
		{args: []string{"candidate", "init"}, want: "--release-manifest is required"},
		{args: []string{"candidate", "init", "--release-manifest", "manifest.json"}, want: "--asset-inventory is required"},
		{args: []string{"candidate", "init", "--release-manifest", "manifest.json", "--asset-inventory", "assets.json"}, want: "--output is required"},
		{args: []string{"candidate", "init", "--unknown", "value"}, want: "unknown option"},
		{args: []string{"candidate", "init", "--json", "--json"}, want: "duplicate option"},
		{args: []string{"candidate", "init", "--output"}, want: "requires a value"},
		{args: []string{"candidate", "unknown"}, want: "usage:"},
	} {
		if err := runEvidenceTo(io.Discard, test.args); err == nil || !strings.Contains(err.Error(), test.want) {
			t.Fatalf("runEvidenceTo(%q) error = %v, want %q", test.args, err, test.want)
		}
	}
}

func TestRunEvidenceCandidateInitCreatesStandaloneNoGoIndex(t *testing.T) {
	releaseDir, manifestPath, inventoryPath := candidateInitCLIFixture(t)
	output := filepath.Join(t.TempDir(), "evidence", "index-r0.json")
	var rendered bytes.Buffer
	if err := runEvidenceTo(&rendered, []string{
		"candidate", "init",
		"--release-manifest", manifestPath,
		"--asset-inventory", inventoryPath,
		"--output", output,
	}); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"CREATED:", "candidate=v1.0.0", "revision=0", "status=open", "decision=no-go"} {
		if !strings.Contains(rendered.String(), want) {
			t.Fatalf("candidate init output missing %q: %s", want, rendered.String())
		}
	}
	verification, err := releaseevidence.VerifyFile(output)
	if err != nil {
		t.Fatal(err)
	}
	if !verification.Valid || verification.Status != releaseevidence.StatusOpen || verification.Decision != releaseevidence.DecisionNoGo {
		t.Fatalf("created index verification = %+v", verification)
	}
	if _, err := os.Stat(releaseDir); err != nil {
		t.Fatalf("candidate initializer mutated release directory: %v", err)
	}
	if err := runEvidenceTo(io.Discard, []string{
		"candidate", "init",
		"--release-manifest", manifestPath,
		"--asset-inventory", inventoryPath,
		"--output", output,
	}); err == nil || !strings.Contains(err.Error(), "output already exists") {
		t.Fatalf("candidate init replaced immutable output: %v", err)
	}
	insideOutput := filepath.Join(releaseDir, "evidence", "index-r0.json")
	if err := runEvidenceTo(io.Discard, []string{
		"candidate", "init",
		"--release-manifest", manifestPath,
		"--asset-inventory", inventoryPath,
		"--output", insideOutput,
	}); err == nil || !strings.Contains(err.Error(), "output resolves within source directory") {
		t.Fatalf("candidate init accepted output inside immutable release root: %v", err)
	}
	if _, err := os.Lstat(filepath.Join(releaseDir, "evidence")); !os.IsNotExist(err) {
		t.Fatalf("rejected inside output mutated release root: %v", err)
	}
}

func TestCandidateInitCommittedErrorHasMachineReadableNonRetryableOutcome(t *testing.T) {
	sentinel := errors.New("injected directory sync failure")
	result := releaseevidence.CandidateInitResult{
		Output: "/tmp/evidence/index-r0.json",
		Digest: "sha256:" + strings.Repeat("a", 64),
	}
	committed := &releaseevidence.CommittedError{
		Result: releaseevidence.WriteResult{Output: result.Output, Digest: result.Digest},
		Err:    sentinel,
	}
	var rendered bytes.Buffer
	err := renderCandidateInitResult(&rendered, true, result, committed)
	if !errors.Is(err, sentinel) {
		t.Fatalf("render error = %v, want committed sentinel", err)
	}
	var decoded candidateInitCommittedOutput
	if decodeErr := json.Unmarshal(rendered.Bytes(), &decoded); decodeErr != nil {
		t.Fatal(decodeErr)
	}
	if decoded.Status != "committed-unconfirmed" || !decoded.Committed || decoded.Confirmed || decoded.RetrySafe {
		t.Fatalf("unexpected committed outcome: %+v", decoded)
	}
	if decoded.Result.Output != result.Output || decoded.Result.Digest != result.Digest || !strings.Contains(decoded.Error, sentinel.Error()) {
		t.Fatalf("committed outcome lost identity: %+v", decoded)
	}
}

func TestRunEvidenceGateAttachCreatesStandaloneTypedRevision(t *testing.T) {
	directory := t.TempDir()
	candidate := releaseevidence.Candidate{
		Version:          "0.3.0",
		Tag:              "v0.3.0",
		GitCommit:        strings.Repeat("3", 40),
		AssetFingerprint: strings.Repeat("2", 64),
		ScenarioPack: releaseevidence.ScenarioPack{
			ID: "builtin", Version: "0.3.0", Digest: "sha256:" + strings.Repeat("a", 64),
		},
	}
	index, err := releaseevidence.NewIndex(candidate, "2026-08-14T12:34:56Z")
	if err != nil {
		t.Fatal(err)
	}
	indexPath := filepath.Join(directory, "index-r0.json")
	if _, err := releaseevidence.WriteNew(indexPath, index); err != nil {
		t.Fatal(err)
	}
	falseValue := false
	trueValue := true
	record := releaseevidence.ExternalDriverVerification{
		SchemaVersion:     releaseevidence.ExternalDriverVerificationSchema,
		ArtifactType:      releaseevidence.ExternalDriverVerificationType,
		QualificationMode: "draft-release-smoke",
		Candidate:         candidate,
		CapturedAt:        "2026-08-14T12:35:00Z",
		WorkflowRun: releaseevidence.ExternalDriverWorkflowRun{
			ID: "123456", Attempt: 1, HeadSHA: candidate.GitCommit, Repository: "r314tive/postgres-experiment-workbench",
		},
		Source: releaseevidence.ExternalDriverVerificationSource{
			GateDigest:            "sha256:" + strings.Repeat("b", 64),
			MetadataArchiveDigest: "sha256:" + strings.Repeat("c", 64),
			ProviderArtifact: releaseevidence.ExternalDriverProviderArtifact{
				ID: "654321", Name: "draft-external-driver-metadata-v0.3.0-" + candidate.GitCommit + "-1", Digest: "sha256:" + strings.Repeat("d", 64),
			},
			ReleaseArchiveDigest:  "sha256:" + strings.Repeat("e", 64),
			ReleaseManifestDigest: "sha256:" + strings.Repeat("f", 64),
		},
		Drivers: []string{"benchbase-postgresql-33c0047", "hammerdb-postgresql-6.0", "sysbench-postgresql-1.0.20"},
		Assurance: releaseevidence.ExternalDriverAssurance{
			Purpose:                              "adapter-compatibility-release-smoke",
			ArtifactPayload:                      "metadata-only-no-third-party-runtime-bytes",
			VerificationScope:                    "workflow-local-content-and-semantics",
			ThirdPartyRuntimeBytesUploaded:       &falseValue,
			PerformanceClaim:                     &falseValue,
			ProductionDecisionEligible:           &falseValue,
			SourceToBinaryAttested:               &falseValue,
			DriverRuntimeClosureAttested:         &trueValue,
			HostRuntimeDependenciesAttested:      &falseValue,
			BenchmarkComparabilityClaim:          &falseValue,
			ProjectRedistribution:                &falseValue,
			AllExecutionsLocallyVerified:         &trueValue,
			ExactSourceToStagedFileMatch:         &trueValue,
			DisposableLoopbackTargetAcknowledged: &trueValue,
			SystemDatabasesDenied:                &trueValue,
			CandidateIdentityReverified:          &trueValue,
			ProviderArtifactReverified:           &trueValue,
			ReleaseArchiveProvenanceVerified:     &trueValue,
			ReleaseManifestProvenanceVerified:    &trueValue,
		},
	}
	recordContent, err := json.MarshalIndent(record, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	recordPath := filepath.Join(directory, "verification.json")
	if err := os.WriteFile(recordPath, append(recordContent, '\n'), 0o600); err != nil {
		t.Fatal(err)
	}
	output := filepath.Join(directory, "index-r1.json")
	var rendered bytes.Buffer
	if err := runEvidenceTo(&rendered, []string{
		"gate", "attach",
		"--index", indexPath,
		"--gate", "draft_external_drivers",
		"--evidence-file", recordPath,
		"--evidence-ref", "urn:pgworkbench:evidence:cli",
		"--output", output,
	}); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"ATTACHED:", "gate=draft_external_drivers", "outcome=passed", "revision=1", "durability=operator-asserted-not-verified", "authenticity=record-semantics-verified-remote-authenticity-not-verified", "unqualified=1", "assurance=operator-attested-not-verified", "authorization_eligible=false", "release_status=open", "decision=no-go"} {
		if !strings.Contains(rendered.String(), want) {
			t.Fatalf("gate attach output missing %q: %s", want, rendered.String())
		}
	}
	if strings.Contains(strings.ToLower(rendered.String()), "authorized") {
		t.Fatalf("gate attach overstated release authorization: %s", rendered.String())
	}
	verification, err := releaseevidence.VerifyFile(output)
	if err != nil || !verification.Valid || verification.Status != releaseevidence.StatusOpen || verification.Decision != releaseevidence.DecisionNoGo || len(verification.PassedGates) != 1 || !reflect.DeepEqual(verification.UnqualifiedEvidence, []string{"draft_external_drivers"}) || verification.AuthorizationEligible {
		t.Fatalf("standalone attached index = %+v, %v", verification, err)
	}
}

func TestRunEvidenceControlsAttachCreatesAtomicTypedRevision(t *testing.T) {
	directory := t.TempDir()
	candidate := releaseevidence.Candidate{
		Version:   "0.3.0",
		Tag:       "v0.3.0",
		GitCommit: strings.Repeat("3", 40),
		ScenarioPack: releaseevidence.ScenarioPack{
			ID: "builtin", Version: "0.3.0", Digest: "sha256:" + strings.Repeat("a", 64),
		},
	}
	inventory := controlsAttachCLIInventory(t, candidate)
	candidate.AssetFingerprint = inventory.AssetFingerprint
	index, err := releaseevidence.NewIndex(candidate, "2026-08-14T12:34:56Z")
	if err != nil {
		t.Fatal(err)
	}
	indexPath := filepath.Join(directory, "index-r0.json")
	if _, err := releaseevidence.WriteNew(indexPath, index); err != nil {
		t.Fatal(err)
	}

	manifestDigest := ""
	for _, asset := range inventory.Assets {
		if asset.Name == "pgworkbench-0.3.0-release-manifest.json" {
			manifestDigest = asset.Digest
			break
		}
	}
	if manifestDigest == "" {
		t.Fatal("controls CLI inventory has no release manifest")
	}
	falseValue, trueValue := false, true
	draftRun := releaseevidence.ReleaseVerificationWorkflowRun{
		ID: "123456789", Attempt: 2, HeadSHA: candidate.GitCommit,
		Repository: "r314tive/postgres-experiment-workbench", Workflow: "release-snapshot",
		Job: "draft-verify", Ref: "refs/tags/" + candidate.Tag,
	}
	draft := releaseevidence.ReleaseAssetVerification{
		SchemaVersion:     releaseevidence.ReleaseAssetVerificationSchema,
		ArtifactType:      releaseevidence.ReleaseAssetVerificationType,
		QualificationMode: "draft", Candidate: candidate, CapturedAt: "2026-08-14T12:35:00Z",
		WorkflowRun: draftRun, Inventory: inventory,
		ProviderObservation: releaseevidence.ReleaseAssetProviderObservation{
			Tag: candidate.Tag, TagTargetSHA: candidate.GitCommit, ReleaseState: "draft",
			IsDraft: &trueValue, AssetCount: 16, AssetFingerprint: candidate.AssetFingerprint,
		},
		Source: releaseevidence.ReleaseAssetVerificationSource{
			AssetInventoryDigest: "sha256:" + strings.Repeat("b", 64), ReleaseManifestDigest: manifestDigest,
		},
		Checks: releaseevidence.ReleaseAssetVerificationChecks{
			TagTarget: "verified", ClosedAssetSet: "verified", DownloadedAssetBytes: "verified",
			ArchiveChecksums: "verified", MetadataChecksums: "verified", ReleaseManifest: "verified",
			CandidateBinaryIdentity: "verified", ProvenanceAttestations: "verified",
			SBOMAttestations: "verified", SBOMContents: "verified",
			ImmutableRelease: "not-applicable", ReleaseAttestation: "not-applicable",
		},
		Assurance: releaseevidence.ReleaseAssetVerificationAssurance{
			Purpose: "release-asset-authenticity-and-integrity", VerificationScope: "workflow-local-provider-and-content",
			ActionsArtifactDurable: &falseValue, CandidateIdentityReverified: &trueValue,
			ProviderAssetSetRecomputed: &trueValue, AllDownloadedBytesVerified: &trueValue,
			PerformanceClaim: &falseValue, BenchmarkComparabilityClaim: &falseValue,
			RecoveryClaim: &falseValue, ProductionDecisionEligible: &falseValue,
		},
	}
	controlsRun := draftRun
	controlsRun.Job = releaseevidence.PreventiveControlsSealJob
	record := releaseevidence.PreventiveControlsVerification{
		SchemaVersion: releaseevidence.PreventiveControlsVerificationSchema,
		ArtifactType:  releaseevidence.PreventiveControlsVerificationType,
		Candidate:     candidate, CapturedAt: "2026-08-14T12:36:00Z", WorkflowRun: controlsRun,
		DraftAssetVerification: draft,
		Source: releaseevidence.PreventiveControlsVerificationSource{
			ControlsArtifact: releaseevidence.QualificationArtifact{
				ID: "246813579", Name: "release-controls-" + candidate.Tag + "-" + candidate.GitCommit + "-2",
				Digest: "sha256:" + strings.Repeat("c", 64),
			},
			RepositoryControlsDigest:   "sha256:" + strings.Repeat("d", 64),
			TagRulesetAPIDigest:        "sha256:" + strings.Repeat("e", 64),
			ImmutableReleasesAPIDigest: "sha256:" + strings.Repeat("f", 64),
		},
		TagRuleset: releaseevidence.PreventiveControlsTagRuleset{
			ID: 42, UpdatedAt: "2026-08-14T12:35:10Z", Target: "tag", Enforcement: "active",
			IncludePattern: "refs/tags/v*", Excludes: []string{}, CreationRestricted: &trueValue,
			UpdateProhibited: &trueValue, DeletionProhibited: &trueValue,
		},
		BypassReview: releaseevidence.PreventiveControlsBypassReview{
			Reviewer: "release-admin@example.test", ReviewedAt: "2026-08-14T12:35:20Z",
			RulesetID: 42, RulesetUpdatedAt: "2026-08-14T12:35:10Z",
			EvidenceRef:    "urn:pgworkbench:release-controls:bypass-review:v0.3.0",
			EvidenceDigest: "sha256:" + strings.Repeat("1", 64),
		},
		ImmutableReleases: releaseevidence.PreventiveControlsImmutableReleases{
			Enabled: &trueValue, EnforcedByOwner: &falseValue,
		},
		Assurance: releaseevidence.PreventiveControlsVerificationAssurance{
			Purpose:                "prepublication-preventive-controls-observation",
			VerificationScope:      "workflow-local-github-api-and-source-binding",
			ActionsArtifactDurable: &falseValue, CandidateIdentityReverified: &trueValue,
			BypassReviewRemoteObjectFetched: &falseValue, BypassReviewSignatureVerified: &falseValue,
			PerformanceClaim: &falseValue, BenchmarkComparabilityClaim: &falseValue,
			RecoveryClaim: &falseValue, ProductionDecisionEligible: &falseValue,
		},
	}
	recordContent, err := json.MarshalIndent(record, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	recordPath := filepath.Join(directory, "preventive-controls.json")
	if err := os.WriteFile(recordPath, append(recordContent, '\n'), 0o600); err != nil {
		t.Fatal(err)
	}

	output := filepath.Join(directory, "index-r1.json")
	var rendered bytes.Buffer
	if err := runEvidenceTo(&rendered, []string{
		"controls", "attach",
		"--index", indexPath,
		"--evidence-file", recordPath,
		"--evidence-ref", "urn:pgworkbench:evidence:preventive-controls-cli",
		"--output", output,
	}); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"ATTACHED:",
		"controls=preventive_controls.tag_ruleset,preventive_controls.tag_ruleset.bypass_review,preventive_controls.immutable_releases",
		"revision=1", "unqualified=3", "assurance=operator-attested-not-verified",
		"authorization_eligible=false", "release_status=open", "decision=no-go",
	} {
		if !strings.Contains(rendered.String(), want) {
			t.Fatalf("controls attach output missing %q: %s", want, rendered.String())
		}
	}
	attached, err := releaseevidence.LoadFile(output)
	if err != nil {
		t.Fatal(err)
	}
	if attached.Lineage == nil || attached.Lineage.Revision != 1 ||
		attached.PreventiveControls.TagRuleset.Status != releaseevidence.ControlStatusVerified ||
		attached.PreventiveControls.TagRuleset.BypassReview.Status != releaseevidence.ReviewStatusAdminReviewed ||
		attached.PreventiveControls.ImmutableReleases.Status != releaseevidence.ControlStatusVerified ||
		attached.PreventiveControls.ImmutableReleases.Enabled == nil || !*attached.PreventiveControls.ImmutableReleases.Enabled {
		t.Fatalf("persisted preventive controls = %+v, lineage = %+v", attached.PreventiveControls, attached.Lineage)
	}
	verification, err := releaseevidence.VerifyFile(output)
	wantControls := []string{
		"preventive_controls.immutable_releases",
		"preventive_controls.tag_ruleset",
		"preventive_controls.tag_ruleset.bypass_review",
	}
	if err != nil || !verification.Valid || verification.Status != releaseevidence.StatusOpen ||
		verification.Decision != releaseevidence.DecisionNoGo || verification.AuthorizationEligible ||
		!reflect.DeepEqual(verification.PassedGates, wantControls) ||
		!reflect.DeepEqual(verification.UnqualifiedEvidence, wantControls) {
		t.Fatalf("standalone preventive-controls index = %+v, %v", verification, err)
	}
}

func controlsAttachCLIInventory(t *testing.T, candidate releaseevidence.Candidate) releaseassets.Inventory {
	t.Helper()
	names := make([]string, 0, 16)
	for _, platform := range []string{"darwin-amd64", "darwin-arm64", "linux-amd64", "linux-arm64"} {
		prefix := "pgworkbench-" + candidate.Version + "-" + platform
		names = append(names, prefix+".tar.gz", prefix+".spdx.json", prefix+"-sbom.sigstore.json")
	}
	names = append(names,
		"pgworkbench-"+candidate.Version+"-SHA256SUMS.txt",
		"pgworkbench-"+candidate.Version+"-METADATA-SHA256SUMS.txt",
		"pgworkbench-"+candidate.Version+"-release-manifest.json",
		"pgworkbench-"+candidate.Version+"-provenance.sigstore.json",
	)
	sort.Strings(names)
	assets := make([]releaseassets.Asset, len(names))
	for index, name := range names {
		id, err := releaseassets.NewIntegerAssetID(uint64(index + 1))
		if err != nil {
			t.Fatal(err)
		}
		assets[index] = releaseassets.Asset{
			ID: id, Name: name, Size: int64(index + 1), Digest: "sha256:" + strings.Repeat("9", 64),
		}
	}
	fingerprint, err := releaseassets.ComputeFingerprint(assets)
	if err != nil {
		t.Fatal(err)
	}
	return releaseassets.Inventory{
		SchemaVersion: releaseassets.SchemaVersion, ArtifactType: releaseassets.ArtifactType,
		ReleaseState: releaseassets.ReleaseStateDraft, Tag: candidate.Tag, GitCommit: candidate.GitCommit,
		CapturedAt: "2026-08-14T12:34:58Z", FingerprintAlgorithm: releaseassets.FingerprintAlgorithm,
		AssetFingerprint: fingerprint, Assets: assets,
	}
}

func TestRenderGateAttachResultJSONIncludesEvidenceTrustBoundaries(t *testing.T) {
	result := releaseevidence.GateAttachResult{
		Output:               "/tmp/evidence/index-r1.json",
		Digest:               "sha256:" + strings.Repeat("a", 64),
		Gate:                 "draft_external_drivers",
		GateStatus:           "passed",
		EvidenceDurability:   releaseevidence.EvidenceDurabilityAsserted,
		EvidenceAuthenticity: releaseevidence.EvidenceAuthenticityUnverified,
	}
	var rendered bytes.Buffer
	if err := renderGateAttachResult(&rendered, true, result, nil); err != nil {
		t.Fatal(err)
	}
	var decoded releaseevidence.GateAttachResult
	if err := json.Unmarshal(rendered.Bytes(), &decoded); err != nil {
		t.Fatal(err)
	}
	if decoded.EvidenceDurability != releaseevidence.EvidenceDurabilityAsserted || decoded.EvidenceAuthenticity != releaseevidence.EvidenceAuthenticityUnverified {
		t.Fatalf("machine-readable trust boundaries missing: %+v", decoded)
	}
}

func TestRunEvidenceGateAttachRejectsAmbiguousArguments(t *testing.T) {
	for _, test := range []struct {
		args []string
		want string
	}{
		{args: []string{"gate", "attach"}, want: "--index is required"},
		{args: []string{"gate", "attach", "--index", "index.json"}, want: "--gate is required"},
		{args: []string{"gate", "attach", "--unknown", "value"}, want: "unknown option"},
		{args: []string{"gate", "attach", "--json", "--json"}, want: "duplicate option"},
		{args: []string{"gate", "attach", "--output"}, want: "requires a value"},
		{args: []string{"gate", "unknown"}, want: "usage:"},
	} {
		if err := runEvidenceTo(io.Discard, test.args); err == nil || !strings.Contains(err.Error(), test.want) {
			t.Fatalf("runEvidenceTo(%q) error = %v, want %q", test.args, err, test.want)
		}
	}
}

func TestRunEvidenceControlsAttachRejectsAmbiguousArguments(t *testing.T) {
	for _, test := range []struct {
		args []string
		want string
	}{
		{args: []string{"controls", "attach"}, want: "--index is required"},
		{args: []string{"controls", "attach", "--index", "index.json"}, want: "--evidence-file is required"},
		{args: []string{"controls", "attach", "--index", "index.json", "--evidence-file", "controls.json"}, want: "--evidence-ref is required"},
		{args: []string{"controls", "attach", "--index", "index.json", "--evidence-file", "controls.json", "--evidence-ref", "urn:controls"}, want: "--output is required"},
		{args: []string{"controls", "attach", "--gate", "tag_ruleset"}, want: "unknown option"},
		{args: []string{"controls", "attach", "--json", "--json"}, want: "duplicate option"},
		{args: []string{"controls", "attach", "--index", "one.json", "--index", "two.json"}, want: "duplicate option"},
		{args: []string{"controls", "attach", "--output"}, want: "requires a value"},
		{args: []string{"controls", "unknown"}, want: "usage:"},
	} {
		if err := runEvidenceTo(io.Discard, test.args); err == nil || !strings.Contains(err.Error(), test.want) {
			t.Fatalf("runEvidenceTo(%q) error = %v, want %q", test.args, err, test.want)
		}
	}
}

func TestRenderControlsAttachResultPreservesAtomicTrustBoundary(t *testing.T) {
	result := releaseevidence.ControlsAttachResult{
		Output:   "/tmp/evidence/index-r1.json",
		Digest:   "sha256:" + strings.Repeat("a", 64),
		Revision: 1,
		Controls: []string{
			"preventive_controls.tag_ruleset",
			"preventive_controls.tag_ruleset.bypass_review",
			"preventive_controls.immutable_releases",
		},
		EvidenceDigest:       "sha256:" + strings.Repeat("b", 64),
		EvidenceDurability:   releaseevidence.EvidenceDurabilityAsserted,
		EvidenceAuthenticity: releaseevidence.EvidenceAuthenticityUnverified,
		IndexVerification: releaseevidence.Verification{
			Status: releaseevidence.StatusOpen, Decision: releaseevidence.DecisionNoGo,
			AssuranceStatus: releaseevidence.AssuranceOperatorAttested,
			UnqualifiedEvidence: []string{
				"preventive_controls.immutable_releases",
				"preventive_controls.tag_ruleset",
				"preventive_controls.tag_ruleset.bypass_review",
			},
		},
	}
	var plain bytes.Buffer
	if err := renderControlsAttachResult(&plain, false, result, nil); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"ATTACHED:",
		"controls=preventive_controls.tag_ruleset,preventive_controls.tag_ruleset.bypass_review,preventive_controls.immutable_releases",
		"unqualified=3",
		"assurance=operator-attested-not-verified",
		"authorization_eligible=false",
		"release_status=open",
		"decision=no-go",
	} {
		if !strings.Contains(plain.String(), want) {
			t.Fatalf("controls attach output missing %q: %s", want, plain.String())
		}
	}

	var machine bytes.Buffer
	if err := renderControlsAttachResult(&machine, true, result, nil); err != nil {
		t.Fatal(err)
	}
	var decoded releaseevidence.ControlsAttachResult
	if err := json.Unmarshal(machine.Bytes(), &decoded); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(decoded.Controls, result.Controls) || decoded.EvidenceDigest != result.EvidenceDigest || decoded.EvidenceDurability != releaseevidence.EvidenceDurabilityAsserted || decoded.EvidenceAuthenticity != releaseevidence.EvidenceAuthenticityUnverified {
		t.Fatalf("machine-readable atomic controls result = %+v", decoded)
	}
}

func TestControlsAttachRendererPropagatesWriterErrors(t *testing.T) {
	result := releaseevidence.ControlsAttachResult{
		Output: "/tmp/evidence/index-r1.json",
		Digest: "sha256:" + strings.Repeat("a", 64),
	}
	writer := evidenceBundleFailingWriter{}
	for _, jsonOutput := range []bool{false, true} {
		if err := renderControlsAttachResult(writer, jsonOutput, result, nil); err == nil || !strings.Contains(err.Error(), "injected writer failure") {
			t.Fatalf("success renderer json=%t writer error = %v", jsonOutput, err)
		}
	}
	sentinel := errors.New("injected directory sync failure")
	committed := &releaseevidence.CommittedError{
		Result: releaseevidence.WriteResult{Output: result.Output, Digest: result.Digest},
		Err:    sentinel,
	}
	for _, jsonOutput := range []bool{false, true} {
		err := renderControlsAttachResult(writer, jsonOutput, result, committed)
		if !errors.Is(err, sentinel) || !strings.Contains(err.Error(), "injected writer failure") {
			t.Fatalf("committed renderer json=%t error = %v", jsonOutput, err)
		}
	}
}

func TestRunEvidenceBundleCreateAndVerifyStandaloneNoGo(t *testing.T) {
	chain := t.TempDir()
	candidate := releaseevidence.Candidate{
		Version:          "0.2.6",
		Tag:              "v0.2.6",
		GitCommit:        strings.Repeat("a", 40),
		AssetFingerprint: strings.Repeat("b", 64),
		ScenarioPack: releaseevidence.ScenarioPack{
			ID:      "builtin",
			Version: "0.2.6",
			Digest:  "sha256:" + strings.Repeat("c", 64),
		},
	}
	index, err := releaseevidence.NewIndex(candidate, "2026-08-18T12:00:00Z")
	if err != nil {
		t.Fatal(err)
	}
	head := filepath.Join(chain, "index-r0.json")
	if _, err := releaseevidence.WriteNew(head, index); err != nil {
		t.Fatal(err)
	}

	archive := filepath.Join(t.TempDir(), "evidence.tar.gz")
	var createOutput bytes.Buffer
	if err := runEvidenceTo(&createOutput, []string{"bundle", "create", head, archive}); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"CREATED:", "candidate=v0.2.6", "revision=0", "records=1", "status=open", "decision=no-go", "authorization_eligible=false"} {
		if !strings.Contains(createOutput.String(), want) {
			t.Fatalf("bundle create output missing %q: %s", want, createOutput.String())
		}
	}

	extracted := extractEvidenceBundleCLI(t, archive, t.TempDir())
	var direct bytes.Buffer
	if err := runEvidenceTo(&direct, []string{"bundle", "verify", "--archive", archive, "--json"}); err != nil {
		t.Fatal(err)
	}
	var result struct {
		Archive string `json:"archive"`
		releaseevidence.BundleVerification
	}
	if err := json.Unmarshal(direct.Bytes(), &result); err != nil || !result.Valid ||
		result.Archive != archive || result.Root != "" || result.Records != 1 ||
		result.IndexVerification.Decision != releaseevidence.DecisionNoGo || result.IndexVerification.AuthorizationEligible {
		t.Fatalf("unexpected archive verification: %v %s", err, direct.String())
	}
	direct.Reset()
	if err := runEvidenceTo(&direct, []string{"bundle", "verify", "--archive", archive}); err != nil ||
		!strings.Contains(direct.String(), "decision=no-go") || !strings.Contains(direct.String(), "authorization_eligible=false") {
		t.Fatalf("expected no-go archive: %v %s", err, direct.String())
	}
	if err := runEvidenceTo(&direct, []string{"bundle", "verify", "--archive", archive, extracted}); err == nil {
		t.Fatal("accepted both extracted root and archive")
	}
	var verifyOutput bytes.Buffer
	if err := runEvidenceTo(&verifyOutput, []string{"bundle", "verify", extracted}); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"VALID:", "candidate=v0.2.6", "status=open", "decision=no-go", "authorization_eligible=false"} {
		if !strings.Contains(verifyOutput.String(), want) {
			t.Fatalf("bundle verify output missing %q: %s", want, verifyOutput.String())
		}
	}

	jsonArchive := filepath.Join(t.TempDir(), "evidence-json.tar.gz")
	var jsonCreate bytes.Buffer
	if err := runEvidenceTo(&jsonCreate, []string{"bundle", "create", "--json", head, jsonArchive}); err != nil {
		t.Fatal(err)
	}
	var created releaseevidence.BundleCreateResult
	if err := json.Unmarshal(jsonCreate.Bytes(), &created); err != nil {
		t.Fatal(err)
	}
	if created.HeadRevision != 0 || created.IndexVerification.Decision != releaseevidence.DecisionNoGo || created.IndexVerification.AuthorizationEligible {
		t.Fatalf("unexpected JSON create result: %+v", created)
	}

	var jsonVerify bytes.Buffer
	if err := runEvidenceTo(&jsonVerify, []string{"bundle", "verify", "--json", extracted}); err != nil {
		t.Fatal(err)
	}
	var verified releaseevidence.BundleVerification
	if err := json.Unmarshal(jsonVerify.Bytes(), &verified); err != nil {
		t.Fatal(err)
	}
	if !verified.Valid || verified.IndexVerification.Decision != releaseevidence.DecisionNoGo || verified.IndexVerification.AuthorizationEligible || verified.Issues == nil {
		t.Fatalf("unexpected JSON verification: %+v", verified)
	}

	if err := os.WriteFile(filepath.Join(extracted, "extra.json"), []byte("{}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	var invalidJSON bytes.Buffer
	err = runEvidenceTo(&invalidJSON, []string{"bundle", "verify", "--json", extracted})
	if err == nil {
		t.Fatal("tampered bundle verification succeeded")
	}
	var invalid releaseevidence.BundleVerification
	if decodeErr := json.Unmarshal(invalidJSON.Bytes(), &invalid); decodeErr != nil {
		t.Fatal(decodeErr)
	}
	if invalid.Valid || len(invalid.Issues) == 0 {
		t.Fatalf("invalid JSON result lost issues: %+v", invalid)
	}
}

func TestRunEvidenceBundleRejectsAmbiguousArguments(t *testing.T) {
	for _, test := range []struct {
		args []string
		want string
	}{
		{args: []string{"bundle"}, want: "usage:"},
		{args: []string{"bundle", "unknown"}, want: "usage:"},
		{args: []string{"bundle", "create"}, want: "usage:"},
		{args: []string{"bundle", "create", "index-r0.json"}, want: "usage:"},
		{args: []string{"bundle", "create", "one", "two", "three"}, want: "usage:"},
		{args: []string{"bundle", "verify"}, want: "usage:"},
		{args: []string{"bundle", "verify", "one", "two"}, want: "usage:"},
		{args: []string{"bundle", "verify", "--unknown", "root"}, want: "unknown option"},
		{args: []string{"bundle", "verify", "--json", "--json", "root"}, want: "duplicate option"},
	} {
		if err := runEvidenceTo(io.Discard, test.args); err == nil || !strings.Contains(err.Error(), test.want) {
			t.Fatalf("runEvidenceTo(%q) error = %v, want %q", test.args, err, test.want)
		}
	}
}

func TestRenderEvidenceBundleCreateCommittedErrorIsMachineReadableAndNonRetryable(t *testing.T) {
	result := releaseevidence.BundleCreateResult{
		Output: "/tmp/evidence.tar.gz",
		Digest: "sha256:" + strings.Repeat("a", 64),
	}
	committed := &releaseevidence.BundleCommittedError{Result: result, Err: errors.New("injected directory sync failure")}
	var output bytes.Buffer
	err := renderEvidenceBundleCreateResult(&output, true, result, committed)
	if !errors.Is(err, committed) {
		t.Fatalf("render error = %v, want committed error", err)
	}
	var decoded evidenceBundleCommittedOutput
	if decodeErr := json.Unmarshal(output.Bytes(), &decoded); decodeErr != nil {
		t.Fatal(decodeErr)
	}
	if decoded.Status != "committed-unconfirmed" || !decoded.Committed || decoded.Confirmed || decoded.RetrySafe || decoded.Result.Digest != result.Digest {
		t.Fatalf("committed bundle output lost publication state: %+v", decoded)
	}
}

func TestEvidenceBundlePlainRenderingPropagatesWriterFailure(t *testing.T) {
	writer := evidenceBundleFailingWriter{}
	result := releaseevidence.BundleCreateResult{
		Candidate:         releaseevidence.Candidate{Tag: "v0.2.6"},
		Digest:            "sha256:" + strings.Repeat("a", 64),
		IndexVerification: releaseevidence.Verification{Status: releaseevidence.StatusOpen, Decision: releaseevidence.DecisionNoGo},
	}
	if err := renderEvidenceBundleCreateResult(writer, false, result, nil); err == nil || !strings.Contains(err.Error(), "injected writer failure") {
		t.Fatalf("plain create writer failure = %v", err)
	}
}

type evidenceBundleFailingWriter struct{}

func (evidenceBundleFailingWriter) Write([]byte) (int, error) {
	return 0, errors.New("injected writer failure")
}

func extractEvidenceBundleCLI(t *testing.T, archivePath, destination string) string {
	t.Helper()
	input, err := os.Open(archivePath)
	if err != nil {
		t.Fatal(err)
	}
	defer input.Close()
	gzipReader, err := gzip.NewReader(input)
	if err != nil {
		t.Fatal(err)
	}
	defer gzipReader.Close()
	tarReader := tar.NewReader(gzipReader)
	root := ""
	for {
		header, err := tarReader.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		clean := filepath.Clean(filepath.FromSlash(header.Name))
		if filepath.IsAbs(clean) || clean == ".." || strings.HasPrefix(clean, ".."+string(filepath.Separator)) {
			t.Fatalf("unsafe archive entry: %s", header.Name)
		}
		parts := strings.Split(filepath.ToSlash(clean), "/")
		if root == "" {
			root = parts[0]
		}
		target := filepath.Join(destination, clean)
		switch header.Typeflag {
		case tar.TypeDir:
			if err := os.MkdirAll(target, os.FileMode(header.Mode)); err != nil {
				t.Fatal(err)
			}
		case tar.TypeReg:
			if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
				t.Fatal(err)
			}
			file, err := os.OpenFile(target, os.O_CREATE|os.O_EXCL|os.O_WRONLY, os.FileMode(header.Mode))
			if err != nil {
				t.Fatal(err)
			}
			_, copyErr := io.Copy(file, tarReader)
			closeErr := file.Close()
			if copyErr != nil || closeErr != nil {
				t.Fatal(errors.Join(copyErr, closeErr))
			}
			if err := os.Chmod(target, os.FileMode(header.Mode)); err != nil {
				t.Fatal(err)
			}
		default:
			t.Fatalf("unsupported archive entry type %d", header.Typeflag)
		}
	}
	return filepath.Join(destination, root)
}

func TestGateAttachCommittedErrorHasMachineReadableNonRetryableOutcome(t *testing.T) {
	sentinel := errors.New("injected directory sync failure")
	result := releaseevidence.GateAttachResult{
		Output: "/tmp/evidence/index-r1.json",
		Digest: "sha256:" + strings.Repeat("a", 64),
		Gate:   "draft_external_drivers",
	}
	committed := &releaseevidence.CommittedError{
		Result: releaseevidence.WriteResult{Output: result.Output, Digest: result.Digest},
		Err:    sentinel,
	}
	var rendered bytes.Buffer
	err := renderGateAttachResult(&rendered, true, result, committed)
	if !errors.Is(err, sentinel) {
		t.Fatalf("render error = %v, want committed sentinel", err)
	}
	var decoded gateAttachCommittedOutput
	if decodeErr := json.Unmarshal(rendered.Bytes(), &decoded); decodeErr != nil {
		t.Fatal(decodeErr)
	}
	if decoded.Status != "committed-unconfirmed" || !decoded.Committed || decoded.Confirmed || decoded.RetrySafe {
		t.Fatalf("unexpected committed outcome: %+v", decoded)
	}
	if decoded.Result.Output != result.Output || decoded.Result.Digest != result.Digest || !strings.Contains(decoded.Error, sentinel.Error()) {
		t.Fatalf("committed outcome lost identity: %+v", decoded)
	}
}

func TestControlsAttachCommittedErrorHasMachineReadableNonRetryableOutcome(t *testing.T) {
	sentinel := errors.New("injected directory sync failure")
	result := releaseevidence.ControlsAttachResult{
		Output:   "/tmp/evidence/index-r1.json",
		Digest:   "sha256:" + strings.Repeat("a", 64),
		Revision: 1,
		Controls: []string{
			"preventive_controls.tag_ruleset",
			"preventive_controls.tag_ruleset.bypass_review",
			"preventive_controls.immutable_releases",
		},
	}
	committed := &releaseevidence.CommittedError{
		Result: releaseevidence.WriteResult{Output: result.Output, Digest: result.Digest},
		Err:    sentinel,
	}
	var rendered bytes.Buffer
	err := renderControlsAttachResult(&rendered, true, result, committed)
	if !errors.Is(err, sentinel) {
		t.Fatalf("render error = %v, want committed sentinel", err)
	}
	var decoded controlsAttachCommittedOutput
	if decodeErr := json.Unmarshal(rendered.Bytes(), &decoded); decodeErr != nil {
		t.Fatal(decodeErr)
	}
	if decoded.Status != "committed-unconfirmed" || !decoded.Committed || decoded.Confirmed || decoded.RetrySafe {
		t.Fatalf("unexpected committed outcome: %+v", decoded)
	}
	if decoded.Result.Output != result.Output || decoded.Result.Digest != result.Digest || !reflect.DeepEqual(decoded.Result.Controls, result.Controls) || !strings.Contains(decoded.Error, sentinel.Error()) {
		t.Fatalf("committed outcome lost identity: %+v", decoded)
	}
}

func TestReportCommandsRejectExistingOutputWithoutMutation(t *testing.T) {
	commands := []struct {
		name string
		args func(string) []string
	}{
		{name: "run", args: func(output string) []string { return []string{"run", "missing-run", output} }},
		{name: "summary", args: func(output string) []string { return []string{"summary", "--output", output, "missing-run"} }},
		{name: "history", args: func(output string) []string { return []string{"history", "--output", output, "missing-run"} }},
	}
	types := []string{"regular", "symlink", "directory"}
	for _, command := range commands {
		for _, outputType := range types {
			t.Run(command.name+"/"+outputType, func(t *testing.T) {
				root := t.TempDir()
				output := filepath.Join(root, "reports", "report.md")
				if err := os.MkdirAll(filepath.Dir(output), 0o755); err != nil {
					t.Fatal(err)
				}
				const sentinel = "do not replace\n"
				var sentinelPath string
				switch outputType {
				case "regular":
					sentinelPath = output
					if err := os.WriteFile(output, []byte(sentinel), 0o600); err != nil {
						t.Fatal(err)
					}
				case "symlink":
					sentinelPath = filepath.Join(root, "sentinel.md")
					if err := os.WriteFile(sentinelPath, []byte(sentinel), 0o600); err != nil {
						t.Fatal(err)
					}
					if err := os.Symlink(sentinelPath, output); err != nil {
						t.Skipf("symlinks unavailable: %v", err)
					}
				case "directory":
					if err := os.Mkdir(output, 0o755); err != nil {
						t.Fatal(err)
					}
				}

				if err := runReport(root, command.args(output)); err == nil {
					t.Fatal("existing output was accepted")
				}
				if outputType == "directory" {
					info, err := os.Lstat(output)
					if err != nil || !info.IsDir() {
						t.Fatalf("existing directory was replaced: info=%v err=%v", info, err)
					}
					return
				}
				content, err := os.ReadFile(sentinelPath)
				if err != nil {
					t.Fatal(err)
				}
				if string(content) != sentinel {
					t.Fatalf("existing sentinel changed: %q", content)
				}
				if outputType == "symlink" {
					info, err := os.Lstat(output)
					if err != nil || info.Mode()&os.ModeSymlink == 0 {
						t.Fatalf("existing symlink was replaced: info=%v err=%v", info, err)
					}
				}
			})
		}
	}
}

func TestReportCommandsRejectOutputInsideImmutableInput(t *testing.T) {
	commands := []struct {
		name string
		args func(string, string) []string
	}{
		{name: "run", args: func(input, output string) []string { return []string{"run", input, output} }},
		{name: "summary", args: func(input, output string) []string { return []string{"summary", "--output", output, input} }},
		{name: "history", args: func(input, output string) []string { return []string{"history", "--output", output, input} }},
	}
	for _, command := range commands {
		t.Run(command.name, func(t *testing.T) {
			root := t.TempDir()
			runDir := filepath.Join(root, "runs", "run-a")
			if err := os.MkdirAll(runDir, 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(runDir, "manifest.env"), []byte("run_id=run-a\n"), 0o644); err != nil {
				t.Fatal(err)
			}
			output := filepath.Join(runDir, "derived", "report.md")
			if err := runReport(root, command.args(runDir, output)); err == nil {
				t.Fatal("report output inside immutable input was accepted")
			}
			if _, err := os.Lstat(filepath.Join(runDir, "derived")); !os.IsNotExist(err) {
				t.Fatalf("report command modified immutable input: %v", err)
			}
		})
	}
}

func TestRenderMaybeFileDoesNotPublishPartialOutput(t *testing.T) {
	root := t.TempDir()
	output := filepath.Join("reports", "failed.md")
	wantErr := errors.New("render failed")
	err := renderMaybeFile(root, output, "test report", func(file *os.File) error {
		if _, err := io.WriteString(file, "partial output\n"); err != nil {
			return err
		}
		return wantErr
	})
	if !errors.Is(err, wantErr) {
		t.Fatalf("renderMaybeFile() error = %v, want %v", err, wantErr)
	}
	absolute := filepath.Join(root, output)
	if _, err := os.Lstat(absolute); !os.IsNotExist(err) {
		t.Fatalf("failed render published output: %v", err)
	}
	entries, err := os.ReadDir(filepath.Dir(absolute))
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 0 {
		t.Fatalf("failed render left temporary files: %#v", entries)
	}
}

func TestRenderMaybeFilePublishesWithoutReplacingConcurrentOutput(t *testing.T) {
	root := t.TempDir()
	output := filepath.Join(root, "reports", "report.md")
	const sentinel = "concurrent writer wins\n"
	err := renderMaybeFile(root, output, "test report", func(file *os.File) error {
		if _, err := io.WriteString(file, "candidate output\n"); err != nil {
			return err
		}
		return os.WriteFile(output, []byte(sentinel), 0o600)
	})
	if err == nil {
		t.Fatal("concurrent output creation was overwritten")
	}
	content, readErr := os.ReadFile(output)
	if readErr != nil {
		t.Fatal(readErr)
	}
	if string(content) != sentinel {
		t.Fatalf("concurrent output changed: %q", content)
	}
	entries, readDirErr := os.ReadDir(filepath.Dir(output))
	if readDirErr != nil {
		t.Fatal(readDirErr)
	}
	if len(entries) != 1 || entries[0].Name() != filepath.Base(output) {
		t.Fatalf("exclusive publication left temporary files: %#v", entries)
	}
}

func TestRenderMaybeFilePublishesNewRegularFile(t *testing.T) {
	root := t.TempDir()
	output := filepath.Join(root, "nested", "report.md")
	if err := renderMaybeFile(root, output, "test report", func(file *os.File) error {
		_, err := io.WriteString(file, "complete report\n")
		return err
	}); err != nil {
		t.Fatal(err)
	}
	info, err := os.Lstat(output)
	if err != nil {
		t.Fatal(err)
	}
	if !info.Mode().IsRegular() || info.Mode().Perm() != 0o644 {
		t.Fatalf("published output mode = %v, want regular 0644", info.Mode())
	}
	content, err := os.ReadFile(output)
	if err != nil {
		t.Fatal(err)
	}
	if string(content) != "complete report\n" {
		t.Fatalf("published output = %q", content)
	}
}

func TestPackExportRejectsIncompatibleEngineBeforeCreatingDestination(t *testing.T) {
	root := testScenarioPack(t, ">=0.3.0")
	destination := filepath.Join(t.TempDir(), "export")

	err := runPack(root, []string{"export", "--engine-version", "0.2.9", destination})
	if err == nil || !strings.Contains(err.Error(), "migrate and retest") {
		t.Fatalf("expected migration diagnostic, got %v", err)
	}
	if _, statErr := os.Stat(destination); !os.IsNotExist(statErr) {
		t.Fatalf("incompatible export mutated destination: %v", statErr)
	}
}

func TestPackExportRejectsExplicitDevelopmentEngineGate(t *testing.T) {
	root := testScenarioPack(t, ">=0.2.0")
	destination := filepath.Join(t.TempDir(), "export")

	err := runPack(root, []string{"export", "--engine-version", "0.2.0-dev", destination})
	if err == nil || !strings.Contains(err.Error(), "cannot use development engine version") {
		t.Fatalf("expected development release-gate rejection, got %v", err)
	}
	if _, statErr := os.Stat(destination); !os.IsNotExist(statErr) {
		t.Fatalf("development-gated export mutated destination: %v", statErr)
	}
}

func TestReleaseSnapshotPinsCandidateAsEngineVersion(t *testing.T) {
	content, err := os.ReadFile(filepath.Join("..", "..", "Makefile"))
	if err != nil {
		t.Fatal(err)
	}
	want := `pack export --engine-version "$(VERSION)" "$$out_dir"`
	if !strings.Contains(string(content), want) {
		t.Fatalf("release-snapshot must validate the pack against the exact candidate: missing %s", want)
	}
	if !strings.Contains(string(content), `sort -k2,2 -o "$(RELEASE_CHECKSUM_FILE)"`) {
		t.Fatal("release checksum file must be sorted by artifact path, not digest")
	}
}

func TestExperimentRunRejectsIncompatiblePackBeforeRuntime(t *testing.T) {
	root := testScenarioPack(t, "^0.3.0")
	previousVersion := version
	version = "0.2.9"
	t.Cleanup(func() { version = previousVersion })

	err := runExperiment(root, speccatalog.New(root), []string{"run", "smoke"})
	if err == nil || !strings.Contains(err.Error(), "scenario pack test-pack requires pgworkbench ^0.3.0") {
		t.Fatalf("expected pre-runtime engine incompatibility, got %v", err)
	}
}

func TestExperimentRunJSONOmitsUninitializedResult(t *testing.T) {
	var output strings.Builder
	if err := renderExperimentRunResult(&output, true, experimentrun.Result{}); err != nil {
		t.Fatal(err)
	}
	if output.Len() != 0 {
		t.Fatalf("pre-result failure emitted invalid schema JSON: %q", output.String())
	}

	initialized := experimentrun.Result{SchemaVersion: experimentrun.SchemaVersion}
	if err := renderExperimentRunResult(&output, true, initialized); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(output.String(), `"schema_version": "`+experimentrun.SchemaVersion+`"`) {
		t.Fatalf("initialized experiment result was not rendered: %q", output.String())
	}
}

func TestReleaseArchiveCreateCLI(t *testing.T) {
	source := t.TempDir()
	if err := os.WriteFile(filepath.Join(source, "README.md"), []byte("release\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	output := filepath.Join(t.TempDir(), "pgworkbench-1.0.0-linux-amd64.tar.gz")
	err := runRelease("", []string{
		"archive", "create",
		"--source", source,
		"--output", output,
		"--root-name", "pgworkbench-1.0.0-linux-amd64",
		"--epoch", "1700000000",
	})
	if err != nil {
		t.Fatal(err)
	}
	if info, err := os.Stat(output); err != nil || info.Size() == 0 {
		t.Fatalf("release archive was not created: info=%v err=%v", info, err)
	}
}

func TestParseRunVerifyArgs(t *testing.T) {
	jsonOutput, requireBundleInventory, inputs, err := parseRunVerifyArgs([]string{"--bundle", "--json", "imported/run-a"})
	if err != nil {
		t.Fatal(err)
	}
	if !jsonOutput || !requireBundleInventory || len(inputs) != 1 || inputs[0] != "imported/run-a" {
		t.Fatalf("unexpected parsed verification args: json=%t bundle=%t inputs=%#v", jsonOutput, requireBundleInventory, inputs)
	}

	if _, _, _, err := parseRunVerifyArgs([]string{"--inventory-optional", "run-a"}); err == nil {
		t.Fatal("unknown verification option was accepted")
	}
}

func TestParseMatrixCandidateVerifyArgs(t *testing.T) {
	options, jsonOutput, input, err := parseMatrixCandidateVerifyArgs([]string{
		"--json",
		"--version", "0.2.0",
		"--commit", "0123456789abcdef0123456789abcdef01234567",
		"--expected-runs", "9",
		"runs/matrices/release-matrix",
	})
	if err != nil {
		t.Fatal(err)
	}
	if !jsonOutput || input != "runs/matrices/release-matrix" || options.ExpectedVersion != "0.2.0" || options.ExpectedCommit != "0123456789abcdef0123456789abcdef01234567" || options.ExpectedRuns != 9 {
		t.Fatalf("unexpected parsed matrix candidate options: options=%#v json=%t input=%q", options, jsonOutput, input)
	}

	for _, test := range []struct {
		args []string
		want string
	}{
		{[]string{"--version", "0.2.0", "--commit", "abc", "matrix"}, "usage:"},
		{[]string{"--version", "0.2.0", "--version", "0.2.1", "--commit", "abc", "--expected-runs", "1", "matrix"}, "duplicate option"},
		{[]string{"--version", "0.2.0", "--commit", "abc", "--expected-runs", "01", "matrix"}, "canonical positive integer"},
		{[]string{"--version", "0.2.0", "--commit", "abc", "--expected-runs", "1", "--latest", "matrix"}, "unknown option"},
	} {
		if _, _, _, err := parseMatrixCandidateVerifyArgs(test.args); err == nil || !strings.Contains(err.Error(), test.want) {
			t.Fatalf("args %#v: got %v, want %q", test.args, err, test.want)
		}
	}
}

func TestParseBenchmarkHostInspectArgs(t *testing.T) {
	options, err := parseBenchmarkHostInspectArgs([]string{
		"--json",
		"--output", "host.json",
		"--storage-path", "/data/postgres",
		"--storage-label", "postgres-data",
		"--client-placement", "separate-host",
		"--strict",
		"--min-logical-cpus", "8",
		"--min-memory-available-pct", "25",
		"--min-storage-available-pct", "30",
		"--max-load-1m-per-cpu", "0.5",
		"--required-clocksource", "tsc",
		"--required-governor", "performance",
		"--max-temperature-celsius", "70",
		"--required-client-placement", "separate-host",
	})
	if err != nil {
		t.Fatal(err)
	}
	policy := options.Inspect.Policy
	if !options.JSON || options.Output != "host.json" || options.Inspect.StoragePath != "/data/postgres" || options.Inspect.StorageLabel != "postgres-data" || options.Inspect.ClientPlacement != "separate-host" || !policy.Strict {
		t.Fatalf("unexpected host inspection options: %#v", options)
	}
	if policy.MinLogicalCPUs == nil || *policy.MinLogicalCPUs != 8 || policy.MinMemoryAvailablePct == nil || *policy.MinMemoryAvailablePct != 25 || policy.MinStorageAvailablePct == nil || *policy.MinStorageAvailablePct != 30 || policy.MaxLoad1PerCPU == nil || *policy.MaxLoad1PerCPU != 0.5 || policy.MaxTemperatureCelsius == nil || *policy.MaxTemperatureCelsius != 70 {
		t.Fatalf("numeric host qualification gates were not parsed: %#v", policy)
	}
	if policy.RequiredClocksource != "tsc" || policy.RequiredGovernor != "performance" || policy.RequiredClientPlacement != "separate-host" {
		t.Fatalf("string host qualification gates were not parsed: %#v", policy)
	}
}

func TestParseBenchmarkImportArgs(t *testing.T) {
	options, inputs, err := parseBenchmarkImportArgs([]string{
		"hammerdb6", "--json", "--manifest", "mapping.json", "source.json", "imported",
	})
	if err != nil {
		t.Fatal(err)
	}
	if !options.JSON || options.Adapter != "hammerdb6" || options.Import.MappingPath != "mapping.json" || len(inputs) != 2 || inputs[0] != "source.json" || inputs[1] != "imported" {
		t.Fatalf("unexpected benchmark import options: options=%#v inputs=%#v", options, inputs)
	}
	for _, adapter := range []string{"hammerdb6report", "benchbase33c0047"} {
		options, inputs, err := parseBenchmarkImportArgs([]string{adapter, "source.json", "imported"})
		if err != nil {
			t.Fatalf("parse pinned adapter %s: %v", adapter, err)
		}
		if options.Adapter != adapter || len(inputs) != 2 {
			t.Fatalf("unexpected pinned adapter options: options=%#v inputs=%#v", options, inputs)
		}
	}

	for _, test := range []struct {
		args []string
		want string
	}{
		{[]string{"unknown", "source", "out"}, "unsupported benchmark import adapter"},
		{[]string{"sysbench1", "--manifest"}, "requires a value"},
		{[]string{"sysbench1", "--json", "--json", "source", "out"}, "duplicate option"},
		{[]string{"sysbench1", "--execute", "source", "out"}, "unknown option"},
	} {
		if _, _, err := parseBenchmarkImportArgs(test.args); err == nil || !strings.Contains(err.Error(), test.want) {
			t.Fatalf("args %#v: got %v, want %q", test.args, err, test.want)
		}
	}
}

func TestParseBenchmarkDriverRunArgs(t *testing.T) {
	options, jsonOutput, err := parseBenchmarkDriverRunArgs([]string{
		"--json", "--acknowledge-external-disposable-target", "--driver", "sysbench-postgresql-1.0.20",
		"--runtime-root", "/opt/sysbench-runtime",
		"--binary", "/opt/sysbench", "--config", "run.json",
		"--script", "oltp.lua", "--workload", "oltp_read_write/postgresql",
		"--timeout", "45m", "execution",
	})
	if err != nil {
		t.Fatal(err)
	}
	if !jsonOutput || !options.AcknowledgeExternalDisposableTarget || options.DriverID != "sysbench-postgresql-1.0.20" || options.RuntimeRoot != "/opt/sysbench-runtime" || options.BinaryPath != "/opt/sysbench" || options.ConfigPath != "run.json" || options.ScriptPath != "oltp.lua" || options.Workload != "oltp_read_write/postgresql" || options.Timeout != 45*time.Minute || options.OutputDir != "execution" {
		t.Fatalf("unexpected external driver run options: %#v json=%t", options, jsonOutput)
	}
	for _, test := range []struct {
		args []string
		want string
	}{
		{[]string{"--driver", "id", "--binary", "bin", "--config", "cfg", "--script", "script", "out"}, "usage"},
		{[]string{"--driver", "id", "--runtime-root", "root", "--binary", "bin", "--config", "cfg", "--script", "script", "--workload", "work", "out"}, "usage"},
		{[]string{"--driver", "id", "--driver", "other", "--runtime-root", "root", "--binary", "bin", "--config", "cfg", "--script", "script", "--workload", "work", "out"}, "duplicate option"},
		{[]string{"--driver", "id", "--runtime-root", "root", "--binary", "bin", "--config", "cfg", "--script", "script", "--workload", "work", "--timeout", "later", "out"}, "invalid --timeout"},
		{[]string{"--driver", "id", "--runtime-root", "root", "--binary", "bin", "--config", "cfg", "--script", "script", "--workload", "work", "--arg", "unsafe", "out"}, "unknown option"},
	} {
		if _, _, err := parseBenchmarkDriverRunArgs(test.args); err == nil || !strings.Contains(err.Error(), test.want) {
			t.Fatalf("args %#v: got %v, want %q", test.args, err, test.want)
		}
	}
}

func TestBenchmarkDriverRunCLIProducesVerifiableExecution(t *testing.T) {
	root, err := filepath.Abs(filepath.Join("..", ".."))
	if err != nil {
		t.Fatal(err)
	}
	fixture := t.TempDir()
	runtimeRoot := filepath.Join(fixture, "sysbench-runtime")
	binary := filepath.Join(runtimeRoot, "bin", "sysbench")
	config := filepath.Join(fixture, "config.json")
	script := filepath.Join(runtimeRoot, "share", "sysbench", "oltp_read_write.lua")
	common := filepath.Join(runtimeRoot, "share", "sysbench", "oltp_common.lua")
	output := filepath.Join(fixture, "execution")
	fake := `#!/bin/sh
cat <<'PGWORKBENCH_RESULT'
sysbench 1.0.20
SQL statistics:
    transactions:                        1000   (100.00 per sec.)
    ignored errors:                      0      (0.00 per sec.)
General statistics:
    total time:                          10.0000s
    total number of events:              1000
Latency (ms):
    avg:                                 1.00
    95th percentile:                     1.10
PGWORKBENCH_RESULT
`
	if err := os.MkdirAll(filepath.Dir(binary), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(script), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(binary, []byte(fake), 0o755); err != nil {
		t.Fatal(err)
	}
	configuration := `{
  "schema_version":"pgworkbench.sysbench-native-run-config/v1",
  "artifact_type":"pgworkbench.sysbench-native-run-config",
  "threads":1,"duration_seconds":10,"report_interval_seconds":1,"rate":0,"random_seed":7,
  "postgresql":{"host":"127.0.0.1","port":5432,"user":"postgres","database":"bench"}
}`
	if err := os.WriteFile(config, []byte(configuration), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(script, []byte("-- retained workload\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(common, []byte("-- pinned common runtime\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv(benchmarkexternal.SecretPasswordEnv, "")
	err = runBenchmark(root, speccatalog.New(root), []string{
		"driver-run", "--acknowledge-external-disposable-target", "--driver", "sysbench-postgresql-1.0.20",
		"--runtime-root", runtimeRoot, "--binary", binary, "--config", config, "--script", script,
		"--workload", "oltp_read_write/postgresql", "--timeout", "30s", output,
	})
	if err != nil {
		t.Fatal(err)
	}
	verification, err := benchmarkexternal.Verify(output)
	if err != nil || !verification.IsValid() {
		t.Fatalf("driver-run CLI produced an invalid artifact: verification=%#v err=%v", verification, err)
	}
	if err := runBenchmark(root, speccatalog.New(root), []string{"driver-run-verify", output}); err != nil {
		t.Fatalf("driver-run-verify CLI rejected its artifact: %v", err)
	}
}

func TestParseBenchmarkSamplerV2Args(t *testing.T) {
	options, err := parseBenchmarkSamplerV2Args([]string{
		"--run-dir", "/pack/runs/series-t001",
		"--interval-seconds", "2",
		"--duration-seconds", "30",
	})
	if err != nil {
		t.Fatal(err)
	}
	if options.RunDir != "/pack/runs/series-t001" || options.Interval != 2*time.Second || options.Duration != 30*time.Second || options.Samples != 0 {
		t.Fatalf("unexpected sampler options: %#v", options)
	}
	for _, test := range []struct {
		args []string
		want string
	}{
		{[]string{"--run-dir", "relative", "--interval-seconds", "1", "--samples", "1"}, "must be absolute"},
		{[]string{"--run-dir", "/pack/runs/id", "--interval-seconds", "1"}, "usage:"},
		{[]string{"--run-dir", "/pack/runs/id", "--interval-seconds", "1", "--samples", "1", "--duration-seconds", "1"}, "usage:"},
		{[]string{"--run-dir", "/pack/runs/id", "--interval-seconds", "0", "--samples", "1"}, "between 1 and 3600"},
		{[]string{"--run-dir", "/pack/runs/id", "--interval-seconds", "1", "--samples", "1", "extra"}, "unknown option"},
	} {
		if _, err := parseBenchmarkSamplerV2Args(test.args); err == nil || !strings.Contains(err.Error(), test.want) {
			t.Fatalf("args %#v: error=%v, want %q", test.args, err, test.want)
		}
	}
}

func TestParseBenchmarkControlMaterializerV2Args(t *testing.T) {
	runDir, err := parseBenchmarkControlMaterializerV2Args([]string{"--run-dir", "/pack/runs/series-t001"})
	if err != nil {
		t.Fatal(err)
	}
	if runDir != "/pack/runs/series-t001" {
		t.Fatalf("unexpected materializer run directory: %q", runDir)
	}
	for _, args := range [][]string{
		{"--run-dir", "relative"},
		{"--run-dir"},
		{"--run-dir", "/pack/runs/id", "extra"},
		{"--output", "/pack/runs/id"},
	} {
		if _, err := parseBenchmarkControlMaterializerV2Args(args); err == nil || !strings.Contains(err.Error(), "usage:") {
			t.Fatalf("args %#v: error=%v, want exact usage rejection", args, err)
		}
	}
}

func TestBenchmarkControlMaterializerV2CLIDispatchesToBoundProducer(t *testing.T) {
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{
		"PGWORKBENCH_BENCHMARK_RUN_ID", "PGWORKBENCH_BENCHMARK_SERIES_ID", "PGWORKBENCH_BENCHMARK_TRIAL",
	} {
		t.Setenv(key, "")
	}
	err = runBenchmark(root, speccatalog.New(root), []string{"materialize-controls-v2", "--run-dir", root})
	if err == nil || !strings.Contains(err.Error(), "canonical series/run/trial bindings") {
		t.Fatalf("materializer CLI dispatch error = %v, want producer binding rejection", err)
	}
}

func TestParsePGDrillBridgeArgs(t *testing.T) {
	exportOptions, exportInputs, err := parsePGDrillBridgeExportArgs([]string{
		"--json", "--bundle", "--reviewed-predicate-file", "predicate.sql", "run-a", "baseline.json",
	})
	if err != nil {
		t.Fatal(err)
	}
	if exportOptions["json"] != "1" || exportOptions["bundle"] != "1" || exportOptions["reviewed-predicate-file"] != "predicate.sql" || len(exportInputs) != 2 {
		t.Fatalf("unexpected pgdrill bridge export parse: options=%#v inputs=%#v", exportOptions, exportInputs)
	}
	verifyOptions, verifyInputs, err := parsePGDrillBridgeVerifyArgs([]string{"--json", "--source", "run-a", "baseline.json"})
	if err != nil {
		t.Fatal(err)
	}
	if verifyOptions["json"] != "1" || verifyOptions["source"] != "run-a" || len(verifyInputs) != 1 || verifyInputs[0] != "baseline.json" {
		t.Fatalf("unexpected pgdrill bridge verify parse: options=%#v inputs=%#v", verifyOptions, verifyInputs)
	}

	for _, args := range [][]string{
		{"--bundle", "--bundle", "run-a", "baseline.json"},
		{"--reviewed-predicate-file"},
		{"--predicate", "SELECT true", "run-a", "baseline.json"},
	} {
		if _, _, err := parsePGDrillBridgeExportArgs(args); err == nil {
			t.Fatalf("unsafe or ambiguous bridge export options were accepted: %#v", args)
		}
	}
	for _, args := range [][]string{
		{"--source", "a", "--source", "b", "baseline.json"},
		{"--source"},
		{"--execute", "baseline.json"},
	} {
		if _, _, err := parsePGDrillBridgeVerifyArgs(args); err == nil {
			t.Fatalf("unsafe or ambiguous bridge verify options were accepted: %#v", args)
		}
	}
}

func TestParseBenchmarkCampaignRunArgs(t *testing.T) {
	options, inputs, err := parseBenchmarkCampaignRunArgs([]string{
		"--json", "--runtime", "native", "--campaign-id", "client-sweep", "--subject", "postgres-17", "clients-1", "clients-8",
	})
	if err != nil {
		t.Fatal(err)
	}
	if !options.JSON || options.Run.Runtime != "native" || options.Run.CampaignID != "client-sweep" || options.Run.Subject != "postgres-17" || len(inputs) != 2 || inputs[0] != "clients-1" || inputs[1] != "clients-8" {
		t.Fatalf("unexpected benchmark campaign options: options=%#v inputs=%#v", options, inputs)
	}
	for _, test := range []struct {
		args []string
		want string
	}{
		{[]string{"--runtime", "remote", "one"}, "unsupported runtime"},
		{[]string{"--campaign-id", strings.Repeat("a", 176), "one"}, "invalid benchmark campaign id"},
		{[]string{"--subject"}, "requires a value"},
		{[]string{"--json", "--json", "one"}, "duplicate option"},
		{[]string{"--score", "one"}, "unknown option"},
	} {
		if _, _, err := parseBenchmarkCampaignRunArgs(test.args); err == nil || !strings.Contains(err.Error(), test.want) {
			t.Fatalf("args %#v: got %v, want %q", test.args, err, test.want)
		}
	}
}

func TestBenchmarkImportWorksOutsideScenarioPack(t *testing.T) {
	source, err := filepath.Abs(filepath.Join("..", "..", "internal", "benchmarkimport", "testdata", "sysbench-1.0-oltp.txt"))
	if err != nil {
		t.Fatal(err)
	}
	outside := t.TempDir()
	originalDirectory, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chdir(outside); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chdir(originalDirectory) })
	output := filepath.Join(outside, "sysbench-import")
	if err := run([]string{"benchmark", "import", "sysbench1", "--workload", "oltp_read_write/postgresql", source, output}); err != nil {
		t.Fatal(err)
	}
	if err := run([]string{"benchmark", "import-verify", filepath.Join(output, "result.json")}); err != nil {
		t.Fatal(err)
	}
	if err := run([]string{"benchmark", "import-verify", "--bundle", filepath.Join(output, "result.json")}); err == nil || !strings.Contains(err.Error(), "verification failed") {
		t.Fatalf("--bundle did not require the enclosing portable inventory: %v", err)
	}
	bundle := filepath.Join(outside, "sysbench-import.tar.gz")
	if err := run([]string{"benchmark", "import-bundle", filepath.Join(output, "result.json"), bundle}); err != nil {
		t.Fatal(err)
	}
	if info, err := os.Stat(bundle); err != nil || !info.Mode().IsRegular() || info.Size() == 0 {
		t.Fatalf("benchmark import bundle was not created: info=%v err=%v", info, err)
	}
}

func TestParseBenchmarkHostInspectArgsRejectsAmbiguity(t *testing.T) {
	tests := []struct {
		name string
		args []string
		want string
	}{
		{name: "duplicate", args: []string{"--output", "a.json", "--output", "b.json"}, want: "duplicate option"},
		{name: "missing value", args: []string{"--storage-label"}, want: "requires a value"},
		{name: "unknown", args: []string{"--attest"}, want: "unknown option"},
		{name: "positional", args: []string{"host-a"}, want: "does not accept positional"},
		{name: "trailing positional", args: []string{"--", "host-a"}, want: "does not accept positional"},
		{name: "zero cpus", args: []string{"--min-logical-cpus", "0"}, want: "positive integer"},
		{name: "bad number", args: []string{"--max-load-1m-per-cpu", "many"}, want: "must be a number"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			_, err := parseBenchmarkHostInspectArgs(test.args)
			if err == nil || !strings.Contains(err.Error(), test.want) {
				t.Fatalf("got %v, want error containing %q", err, test.want)
			}
		})
	}
}

func TestParseBenchmarkABRunArgsBindsAnalysisAndQualification(t *testing.T) {
	options, inputs, err := parseBenchmarkABRunArgs([]string{
		"--json",
		"--runtime", "native",
		"--run-id", "ab-contract",
		"--baseline-subject", "default",
		"--candidate-subject", "tuned",
		"--bootstrap-resamples", "2000",
		"--confidence", "0.99",
		"--seed", "42",
		"--max-bookend-gap-seconds", "1800",
		"--storage-path", "/data/postgres",
		"--storage-label", "postgres-data",
		"--client-placement", "separate-host",
		"--strict",
		"--min-memory-available-pct", "20",
		"--min-storage-available-pct", "25",
		"--max-load-1m-per-cpu", "0.5",
		"--required-clocksource", "tsc",
		"--required-governor", "performance",
		"--required-client-placement", "separate-host",
		"pgbench/default", "pgbench/tuned",
	})
	if err != nil {
		t.Fatal(err)
	}
	if !options.JSON || options.Run.Runtime != "native" || options.Run.RunID != "ab-contract" || options.Run.BaselineSubject != "default" || options.Run.CandidateSubject != "tuned" || options.Run.BootstrapResamples != 2000 || options.Run.ConfidenceLevel != 0.99 || options.Run.Seed != 42 || options.Run.MaxBookendGapSeconds != 1800 {
		t.Fatalf("unexpected A/B options: %#v", options)
	}
	if len(inputs) != 2 || inputs[0] != "pgbench/default" || inputs[1] != "pgbench/tuned" {
		t.Fatalf("unexpected A/B inputs: %#v", inputs)
	}
	policy := options.Run.Qualification.Policy
	if !policy.Strict || policy.MinMemoryAvailablePct == nil || *policy.MinMemoryAvailablePct != 20 || policy.MinStorageAvailablePct == nil || *policy.MinStorageAvailablePct != 25 || policy.MaxLoad1PerCPU == nil || *policy.MaxLoad1PerCPU != 0.5 || policy.RequiredClocksource != "tsc" || policy.RequiredGovernor != "performance" || policy.RequiredClientPlacement != "separate-host" {
		t.Fatalf("A/B qualification policy was not bound: %#v", policy)
	}
}

func TestParseBenchmarkABRunArgsRejectsUnsafeOrAmbiguousOptions(t *testing.T) {
	for _, test := range []struct {
		args []string
		want string
	}{
		{[]string{"--runtime", "remote"}, "expected docker or native"},
		{[]string{"--run-id", "../escape"}, "invalid counterbalanced"},
		{[]string{"--confidence", "1"}, "greater than 0.5"},
		{[]string{"--bootstrap-resamples", "10"}, "between 1000"},
		{[]string{"--max-bookend-gap-seconds", "0"}, "positive integer"},
		{[]string{"--seed", "negative"}, "uint64"},
		{[]string{"--strict", "--strict"}, "duplicate option"},
		{[]string{"--subject-dimension", "native_toolchain", "--runtime", "native"}, "requires both"},
		{[]string{"--subject-dimension", "native_toolchain", "--runtime", "docker", "--baseline-native-bindir", "/a", "--candidate-native-bindir", "/b"}, "requires --runtime native"},
		{[]string{"--baseline-native-bindir", "/a"}, "require --subject-dimension"},
		{[]string{"--subject-dimension", "native_toolchain", "--runtime", "native", "--baseline-native-bindir", "relative", "--candidate-native-bindir", "/b"}, "clean absolute"},
		{[]string{"--attest"}, "unknown option"},
	} {
		if _, _, err := parseBenchmarkABRunArgs(test.args); err == nil || !strings.Contains(err.Error(), test.want) {
			t.Fatalf("args %#v: got %v, want %q", test.args, err, test.want)
		}
	}
}

func TestConfigureBenchmarkABRunRuntime(t *testing.T) {
	dir := t.TempDir()
	canonical, err := filepath.EvalSymlinks(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("PGWORKBENCH_NATIVE_BINDIR", dir)
	for _, tc := range []struct {
		name, env string
		flags     []string
		runtime   string
		bindir    string
		wantErr   string
	}{
		{"default", "", nil, "docker", "", ""},
		{"env only", "native", nil, "native", canonical, ""},
		{"explicit Docker", "native", []string{"--runtime", "docker"}, "docker", "", ""},
		{"explicit native", "docker", []string{"--runtime", "native"}, "native", canonical, ""},
		{"invalid env", "remote", nil, "", "", "unsupported runtime"},
		{"bindir with Docker", "docker", []string{"--native-bindir", dir}, "", "", "requires --runtime native"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("PGWORKBENCH_RUNTIME", tc.env)
			opts, _, err := parseBenchmarkABRunArgs(append(tc.flags, "pgbench/default", "pgbench/tuned"))
			if err != nil {
				t.Fatal(err)
			}
			err = configureBenchmarkABRunRuntime(&opts.Run, benchmarkrun.Options{EngineVersion: "test"})
			if tc.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
					t.Fatalf("got %v, want %q", err, tc.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			series := opts.Run.SeriesOptions
			if opts.Run.Runtime != tc.runtime || series.Runtime != tc.runtime || series.NativeBindir != tc.bindir || series.EngineVersion != "test" {
				t.Fatalf("run=%q series=%q bindir=%q engine=%q", opts.Run.Runtime, series.Runtime, series.NativeBindir, series.EngineVersion)
			}
		})
	}
}

func TestParseBenchmarkABRunArgsBindsNativeToolchains(t *testing.T) {
	t.Setenv("PGWORKBENCH_RUNTIME", "native")
	t.Setenv("PGWORKBENCH_NATIVE_BINDIR", filepath.Join(t.TempDir(), "missing"))
	if _, _, err := parseBenchmarkABRunArgs([]string{
		"--subject-dimension", "native_toolchain", "--baseline-native-bindir", "/a", "--candidate-native-bindir", "/b",
	}); err == nil || !strings.Contains(err.Error(), "requires --runtime native") {
		t.Fatalf("expected explicit runtime requirement, got %v", err)
	}
	options, inputs, err := parseBenchmarkABRunArgs([]string{
		"--runtime", "native", "--subject-dimension", "native_toolchain",
		"--baseline-native-bindir", "/opt/postgres-a/bin",
		"--candidate-native-bindir", "/opt/postgres-b/bin",
		"pgbench/source-patch", "pgbench/source-patch",
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := configureBenchmarkABRunRuntime(&options.Run, benchmarkrun.Options{}); err != nil {
		t.Fatal(err)
	}
	if options.Run.SeriesOptions.Runtime != "native" || options.Run.SeriesOptions.NativeBindir != "" {
		t.Fatal("native toolchain must use only the two arm-specific bindirs")
	}
	if options.Run.SubjectDimension != benchmarkab.SubjectNativeToolchain || options.Run.BaselineNativeBindir != "/opt/postgres-a/bin" || options.Run.CandidateNativeBindir != "/opt/postgres-b/bin" {
		t.Fatalf("native toolchain options were not bound: %#v", options.Run)
	}
	if len(inputs) != 2 || inputs[0] != inputs[1] {
		t.Fatalf("unexpected native toolchain inputs: %#v", inputs)
	}
}

func TestParseBenchmarkHistoryCreateArgs(t *testing.T) {
	jsonOutput, historyID, inputs, err := parseBenchmarkHistoryCreateArgs([]string{
		"--json", "--history-id", "nightly-history", "series-a", "series-b",
	})
	if err != nil {
		t.Fatal(err)
	}
	if !jsonOutput || historyID != "nightly-history" || len(inputs) != 2 || inputs[0] != "series-a" || inputs[1] != "series-b" {
		t.Fatalf("unexpected benchmark history options: json=%t id=%q inputs=%#v", jsonOutput, historyID, inputs)
	}
	for _, args := range [][]string{
		{"--history-id"},
		{"--history-id", "../escape"},
		{"--history-id", "one", "--history-id", "two"},
		{"--publish"},
	} {
		if _, _, _, err := parseBenchmarkHistoryCreateArgs(args); err == nil {
			t.Fatalf("unsafe or ambiguous history options were accepted: %#v", args)
		}
	}
}

func TestReleaseArchiveTopLevelDoesNotRequireWorkspace(t *testing.T) {
	outside := t.TempDir()
	source := filepath.Join(outside, "source")
	if err := os.Mkdir(source, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(source, "README.md"), []byte("release\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	output := filepath.Join(outside, "pgworkbench-1.0.0-linux-amd64.tar.gz")
	originalDirectory, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chdir(outside); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chdir(originalDirectory) })
	err = run([]string{
		"release", "archive", "create",
		"--source", source,
		"--output", output,
		"--root-name", "pgworkbench-1.0.0-linux-amd64",
		"--epoch", "1700000000",
	})
	if err != nil {
		t.Fatal(err)
	}
}

func TestReleaseSBOMCreateAndVerifyCLI(t *testing.T) {
	root := t.TempDir()
	addCLISupplyChainFixture(t, root)
	output := filepath.Join(t.TempDir(), "pgworkbench.spdx.json")
	err := runRelease("", []string{
		"sbom", "create",
		"--root", root,
		"--output", output,
		"--name", "pgworkbench-1.0.0-linux-amd64",
		"--version", "1.0.0",
		"--commit", "0123456789abcdef0123456789abcdef01234567",
		"--epoch", "1700000000",
	})
	if err != nil {
		t.Fatal(err)
	}
	content, err := os.ReadFile(output)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(content), `"spdxVersion": "SPDX-2.3"`) {
		t.Fatalf("unexpected SPDX document: %s", content)
	}
	if err := runRelease("", []string{"sbom", "verify", "--package-root", root, output}); err != nil {
		t.Fatal(err)
	}
	if err := runRelease("", []string{"sbom", "verify", output}); err == nil || !strings.Contains(err.Error(), "--package-root") {
		t.Fatalf("SBOM verify unexpectedly accepted an unbound document: %v", err)
	}
}

func TestReleaseManifestCreateAndVerifyCLI(t *testing.T) {
	root := testScenarioPack(t, ">=0.2.0")
	addCLISupplyChainFixture(t, root)
	releaseDir := t.TempDir()
	archiveName := "pgworkbench-1.0.0-linux-amd64.tar.gz"
	archivePath := filepath.Join(releaseDir, archiveName)
	rootName := strings.TrimSuffix(archiveName, ".tar.gz")
	sbomPath := filepath.Join(releaseDir, rootName+".spdx.json")
	if err := runRelease("", []string{
		"sbom", "create",
		"--root", root,
		"--output", sbomPath,
		"--name", rootName,
		"--version", "1.0.0",
		"--commit", "0123456789abcdef0123456789abcdef01234567",
		"--epoch", "1700000000",
	}); err != nil {
		t.Fatal(err)
	}
	if err := runRelease("", []string{
		"archive", "create",
		"--source", root,
		"--output", archivePath,
		"--root-name", rootName,
		"--epoch", "1700000000",
	}); err != nil {
		t.Fatal(err)
	}
	archiveContent, err := os.ReadFile(archivePath)
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(archiveContent)
	checksum := hex.EncodeToString(sum[:]) + "  " + archiveName + "\n"
	if err := os.WriteFile(filepath.Join(releaseDir, "pgworkbench-1.0.0-SHA256SUMS.txt"), []byte(checksum), 0o644); err != nil {
		t.Fatal(err)
	}
	manifestName := "release.json"
	err = runRelease(root, []string{
		"manifest", "create",
		"--release-dir", releaseDir,
		"--version", "1.0.0",
		"--commit", "0123456789abcdef0123456789abcdef01234567",
		"--source-date-epoch", "1700000000",
		"--output", manifestName,
	})
	if err != nil {
		t.Fatal(err)
	}
	content, err := os.ReadFile(filepath.Join(releaseDir, manifestName))
	if err != nil {
		t.Fatal(err)
	}
	for _, expected := range []string{`"schema_version": "pgworkbench.release-manifest/v1"`, `"go_toolchain": "go`, `"source_date_epoch": 1700000000`, archiveName} {
		if !strings.Contains(string(content), expected) {
			t.Fatalf("release manifest missing %s: %s", expected, content)
		}
	}
	if err := runRelease(root, []string{"manifest", "verify", "--release-dir", releaseDir, "--manifest", manifestName}); err != nil {
		t.Fatal(err)
	}
}

func candidateInitCLIFixture(t *testing.T) (string, string, string) {
	t.Helper()
	const (
		fixtureVersion = "1.0.0"
		fixtureCommit  = "0123456789abcdef0123456789abcdef01234567"
	)
	root := testScenarioPack(t, ">=0.2.0")
	addCLISupplyChainFixture(t, root)
	releaseDir := t.TempDir()
	platforms := []string{"darwin-amd64", "darwin-arm64", "linux-amd64", "linux-arm64"}
	sbomNames := make([]string, 0, len(platforms))
	bundleNames := make([]string, 0, len(platforms))
	var checksum strings.Builder
	for _, platform := range platforms {
		rootName := "pgworkbench-" + fixtureVersion + "-" + platform
		archiveName := rootName + ".tar.gz"
		archivePath := filepath.Join(releaseDir, archiveName)
		sbomName := rootName + ".spdx.json"
		sbomNames = append(sbomNames, sbomName)
		bundleNames = append(bundleNames, rootName+"-sbom.sigstore.json")
		if err := runRelease("", []string{
			"sbom", "create",
			"--root", root,
			"--output", filepath.Join(releaseDir, sbomName),
			"--name", rootName,
			"--version", fixtureVersion,
			"--commit", fixtureCommit,
			"--epoch", "1700000000",
		}); err != nil {
			t.Fatal(err)
		}
		if err := runRelease("", []string{
			"archive", "create",
			"--source", root,
			"--output", archivePath,
			"--root-name", rootName,
			"--epoch", "1700000000",
		}); err != nil {
			t.Fatal(err)
		}
		checksum.WriteString(fileSHA256Hex(t, archivePath))
		checksum.WriteString("  ")
		checksum.WriteString(archiveName)
		checksum.WriteByte('\n')
	}
	checksumName := "pgworkbench-" + fixtureVersion + "-SHA256SUMS.txt"
	if err := os.WriteFile(filepath.Join(releaseDir, checksumName), []byte(checksum.String()), 0o644); err != nil {
		t.Fatal(err)
	}
	manifestName := "pgworkbench-" + fixtureVersion + "-release-manifest.json"
	if err := runRelease(root, []string{
		"manifest", "create",
		"--release-dir", releaseDir,
		"--version", fixtureVersion,
		"--commit", fixtureCommit,
		"--source-date-epoch", "1700000000",
		"--output", manifestName,
	}); err != nil {
		t.Fatal(err)
	}

	provenanceName := "pgworkbench-" + fixtureVersion + "-provenance.sigstore.json"
	for _, name := range bundleNames {
		if err := os.WriteFile(filepath.Join(releaseDir, name), []byte("fixture sbom attestation\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(releaseDir, provenanceName), []byte("fixture provenance attestation\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	metadataName := "pgworkbench-" + fixtureVersion + "-METADATA-SHA256SUMS.txt"
	metadataOrder := append([]string(nil), sbomNames...)
	metadataOrder = append(metadataOrder, bundleNames...)
	metadataOrder = append(metadataOrder, provenanceName, manifestName)
	var metadata strings.Builder
	for _, name := range metadataOrder {
		metadata.WriteString(fileSHA256Hex(t, filepath.Join(releaseDir, name)))
		metadata.WriteString("  ./")
		metadata.WriteString(name)
		metadata.WriteByte('\n')
	}
	if err := os.WriteFile(filepath.Join(releaseDir, metadataName), []byte(metadata.String()), 0o644); err != nil {
		t.Fatal(err)
	}

	entries, err := os.ReadDir(releaseDir)
	if err != nil {
		t.Fatal(err)
	}
	assets := make([]releaseassets.Asset, 0, len(entries))
	for index, entry := range entries {
		if !entry.Type().IsRegular() {
			t.Fatalf("unexpected release fixture entry: %s", entry.Name())
		}
		info, err := entry.Info()
		if err != nil {
			t.Fatal(err)
		}
		id, err := releaseassets.NewIntegerAssetID(uint64(index + 1))
		if err != nil {
			t.Fatal(err)
		}
		assets = append(assets, releaseassets.Asset{
			ID:     id,
			Name:   entry.Name(),
			Size:   info.Size(),
			Digest: "sha256:" + fileSHA256Hex(t, filepath.Join(releaseDir, entry.Name())),
		})
	}
	sort.Slice(assets, func(left, right int) bool { return assets[left].Name < assets[right].Name })
	fingerprint, err := releaseassets.ComputeFingerprint(assets)
	if err != nil {
		t.Fatal(err)
	}
	inventory := releaseassets.Inventory{
		SchemaVersion:        releaseassets.SchemaVersion,
		ArtifactType:         releaseassets.ArtifactType,
		ReleaseState:         releaseassets.ReleaseStateDraft,
		Tag:                  "v" + fixtureVersion,
		GitCommit:            fixtureCommit,
		CapturedAt:           "2026-08-14T00:00:00Z",
		FingerprintAlgorithm: releaseassets.FingerprintAlgorithm,
		AssetFingerprint:     fingerprint,
		Assets:               assets,
	}
	inventoryContent, err := json.MarshalIndent(inventory, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	inventoryPath := filepath.Join(t.TempDir(), "asset-inventory.json")
	if err := os.WriteFile(inventoryPath, append(inventoryContent, '\n'), 0o644); err != nil {
		t.Fatal(err)
	}
	return releaseDir, filepath.Join(releaseDir, manifestName), inventoryPath
}

func fileSHA256Hex(t *testing.T, path string) string {
	t.Helper()
	content, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	digest := sha256.Sum256(content)
	return hex.EncodeToString(digest[:])
}

func TestUtilityRunCLIForwardsRuntimeAndRunID(t *testing.T) {
	root := testUtilityCLIWorkspace(t)
	previousVersion, previousCommit := version, commit
	version = "0.2.0"
	commit = "0123456789abcdef0123456789abcdef01234567"
	t.Cleanup(func() {
		version, commit = previousVersion, previousCommit
	})
	t.Setenv("PGWORKBENCH_RUNTIME", "docker")
	t.Setenv("UTILITY_TEST_RUN_ID", "ambient-run")
	t.Setenv("ENV_FILE", ".env.example")
	t.Setenv("COMPOSE", "docker compose --ansi never")
	t.Setenv("PGWORKBENCH_NATIVE_BINDIR", "/opt/postgres/bin")
	t.Setenv("PG_INSTALL_DIR", "/opt/postgres")
	t.Setenv("POSTGRES_HOST", "127.0.0.1")
	t.Setenv("POSTGRES_PORT", "59433")
	t.Setenv("POSTGRES_DB", "pg_experiment_workbench")
	t.Setenv("POSTGRES_USER", "postgres")
	t.Setenv("POSTGRES_PASSWORD", "test-password")
	t.Setenv("PROFILE_SIZE", "medium")
	t.Setenv("PROFILE_SECONDS", "45")
	t.Setenv("METRICS_INTERVAL", "2")
	t.Setenv("METRICS_DURATION", "10")
	t.Setenv("METRICS_SAMPLES", "3")
	t.Setenv("UTILITY_TEST_SNAPSHOT", "0")
	t.Setenv("PGWORKBENCH_NATIVE_TOOLCHAIN_DIGEST", "sha256:"+strings.Repeat("a", 64))
	t.Setenv("PGWORKBENCH_BENCHMARK_CAPSULE_ROOT", "/tmp/hostile-capsule")

	err := runUtility(root, speccatalog.New(root), []string{
		"run", "--runtime", "native", "--run-id", "cli-run", "smoke",
	})
	if err != nil {
		t.Fatal(err)
	}

	content, err := os.ReadFile(filepath.Join(root, "seen.env"))
	if err != nil {
		t.Fatal(err)
	}
	executable, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	for _, expected := range []string{
		"PGWORKBENCH_RUNTIME=native\n",
		"UTILITY_TEST_RUN_ID=cli-run\n",
		"PGWORKBENCH_ENGINE_VERSION=0.2.0\n",
		"PGWORKBENCH_ENGINE_COMMIT=0123456789abcdef0123456789abcdef01234567\n",
		"PGWORKBENCH_BIN=" + executable + "\n",
		"ENV_FILE=.env.example\n",
		"COMPOSE=docker compose --ansi never\n",
		"PGWORKBENCH_NATIVE_BINDIR=/opt/postgres/bin\n",
		"PG_INSTALL_DIR=/opt/postgres\n",
		"POSTGRES_HOST=127.0.0.1\n",
		"POSTGRES_PORT=59433\n",
		"POSTGRES_DB=pg_experiment_workbench\n",
		"POSTGRES_USER=postgres\n",
		"POSTGRES_PASSWORD=test-password\n",
		"PROFILE_SIZE=medium\n",
		"PROFILE_SECONDS=45\n",
		"METRICS_INTERVAL=2\n",
		"METRICS_DURATION=10\n",
		"METRICS_SAMPLES=3\n",
		"UTILITY_TEST_SNAPSHOT=0\n",
		"PGWORKBENCH_NATIVE_TOOLCHAIN_DIGEST=\n",
		"PGWORKBENCH_BENCHMARK_CAPSULE_ROOT=\n",
	} {
		if !strings.Contains(string(content), expected) {
			t.Fatalf("utility CLI did not forward %q: %s", expected, content)
		}
	}
	generated, err := os.ReadFile(filepath.Join(root, ".tmp", "utility-tests", "cli-run.env"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(generated), "EXPERIMENT_RUN_ID='cli-run'") {
		t.Fatalf("generated experiment did not receive CLI run id: %s", generated)
	}
}

func TestUtilityRunCLIRejectsUnsafeOptionsBeforeGeneratingSpec(t *testing.T) {
	for _, args := range [][]string{
		{"run", "--runtime", "remote", "smoke"},
		{"run", "--runtime", "native", "--run-id", "../escape", "smoke"},
	} {
		root := testUtilityCLIWorkspace(t)
		err := runUtility(root, speccatalog.New(root), args)
		if err == nil {
			t.Fatalf("unsafe utility CLI options were accepted: %#v", args)
		}
		if _, statErr := os.Lstat(filepath.Join(root, ".tmp")); !os.IsNotExist(statErr) {
			t.Fatalf("rejected utility CLI options created .tmp: %v", statErr)
		}
		if _, statErr := os.Lstat(filepath.Join(root, "seen.env")); !os.IsNotExist(statErr) {
			t.Fatalf("rejected utility CLI options invoked runner: %v", statErr)
		}
	}
}

func TestExperimentRunTimingOptions(t *testing.T) {
	options, inputs, err := parseExperimentRunArgs([]string{"--timeout", "45m", "--cleanup-grace", "20s", "smoke"})
	if err != nil {
		t.Fatal(err)
	}
	if len(inputs) != 1 || inputs[0] != "smoke" || options["timeout"] != "45m" || options["cleanup-grace"] != "20s" {
		t.Fatalf("unexpected parsed timing options: options=%#v inputs=%#v", options, inputs)
	}
	for _, test := range []struct {
		name  string
		value string
	}{
		{name: "--timeout", value: "0s"},
		{name: "--cleanup-grace", value: "-1s"},
		{name: "--timeout", value: "later"},
	} {
		if _, err := parsePositiveDurationFlag(test.name, test.value); err == nil {
			t.Fatalf("accepted invalid %s %q", test.name, test.value)
		}
	}
	if _, _, err := parseUtilityRunArgs([]string{"--timeout", "1m", "smoke"}); err == nil {
		t.Fatal("utility parser unexpectedly accepted experiment-only timeout flag")
	}
}

func testUtilityCLIWorkspace(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	files := map[string]struct {
		content string
		mode    os.FileMode
	}{
		"utility-tests/smoke.env": {
			content: "UTILITY_TEST_NAME=smoke\nUTILITY_TEST_WORKLOAD_SPEC=utility/smoke\n",
			mode:    0o644,
		},
		"workloads/utility/smoke.env": {
			content: "WORKLOAD_NAME=smoke\nWORKLOAD_KIND=shell\nWORKLOAD_CMD='echo smoke'\n",
			mode:    0o644,
		},
		"scripts/run_experiment.sh": {
			content: `#!/bin/sh
printf 'PGWORKBENCH_RUNTIME=%s\nUTILITY_TEST_RUN_ID=%s\nPGWORKBENCH_ENGINE_VERSION=%s\nPGWORKBENCH_ENGINE_COMMIT=%s\nPGWORKBENCH_BIN=%s\nENV_FILE=%s\nCOMPOSE=%s\nPGWORKBENCH_NATIVE_BINDIR=%s\nPG_INSTALL_DIR=%s\nPOSTGRES_HOST=%s\nPOSTGRES_PORT=%s\nPOSTGRES_DB=%s\nPOSTGRES_USER=%s\nPOSTGRES_PASSWORD=%s\nPROFILE_SIZE=%s\nPROFILE_SECONDS=%s\nMETRICS_INTERVAL=%s\nMETRICS_DURATION=%s\nMETRICS_SAMPLES=%s\nUTILITY_TEST_SNAPSHOT=%s\nPGWORKBENCH_NATIVE_TOOLCHAIN_DIGEST=%s\nPGWORKBENCH_BENCHMARK_CAPSULE_ROOT=%s\n' "$PGWORKBENCH_RUNTIME" "$UTILITY_TEST_RUN_ID" "$PGWORKBENCH_ENGINE_VERSION" "$PGWORKBENCH_ENGINE_COMMIT" "$PGWORKBENCH_BIN" "$ENV_FILE" "$COMPOSE" "$PGWORKBENCH_NATIVE_BINDIR" "$PG_INSTALL_DIR" "$POSTGRES_HOST" "$POSTGRES_PORT" "$POSTGRES_DB" "$POSTGRES_USER" "$POSTGRES_PASSWORD" "$PROFILE_SIZE" "$PROFILE_SECONDS" "$METRICS_INTERVAL" "$METRICS_DURATION" "$METRICS_SAMPLES" "$UTILITY_TEST_SNAPSHOT" "$PGWORKBENCH_NATIVE_TOOLCHAIN_DIGEST" "$PGWORKBENCH_BENCHMARK_CAPSULE_ROOT" > seen.env
`,
			mode: 0o755,
		},
	}
	for name, file := range files {
		path := filepath.Join(root, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(file.content), file.mode); err != nil {
			t.Fatal(err)
		}
	}
	return root
}

func testScenarioPack(t *testing.T, constraint string) string {
	t.Helper()
	root := t.TempDir()
	manifest := `{
  "schema_version": "pgworkbench.scenario-pack/v1",
  "id": "test-pack",
  "version": "1.0.0",
  "engine_constraint": "` + constraint + `",
  "assets": ["profiles"]
}`
	if err := os.WriteFile(filepath.Join(root, "pgworkbench-pack.json"), []byte(manifest), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(root, "profiles"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "profiles", "fixture.txt"), []byte("fixture\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	return root
}

func addCLISupplyChainFixture(t *testing.T, root string) {
	t.Helper()
	repositoryRoot := filepath.Clean(filepath.Join("..", ".."))
	for _, relative := range []string{
		"go.mod",
		"go.sum",
		"third_party/go-modules.json",
		"third_party/licenses/github.com/dlclark/regexp2/v1.11.0/ATTRIB",
		"third_party/licenses/github.com/dlclark/regexp2/v1.11.0/LICENSE",
		"third_party/licenses/github.com/santhosh-tekuri/jsonschema/v6/v6.0.2/LICENSE",
		"third_party/licenses/golang.org/x/text/v0.14.0/LICENSE",
		"third_party/licenses/golang.org/x/text/v0.14.0/PATENTS",
	} {
		content, err := os.ReadFile(filepath.Join(repositoryRoot, filepath.FromSlash(relative)))
		if err != nil {
			t.Fatal(err)
		}
		path := filepath.Join(root, filepath.FromSlash(relative))
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, content, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	executable, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	source, err := os.Open(executable)
	if err != nil {
		t.Fatal(err)
	}
	defer source.Close()
	destination, err := os.OpenFile(filepath.Join(root, "pgworkbench"), os.O_CREATE|os.O_WRONLY|os.O_EXCL, 0o755)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := io.Copy(destination, source); err != nil {
		_ = destination.Close()
		t.Fatal(err)
	}
	if err := destination.Close(); err != nil {
		t.Fatal(err)
	}
}
