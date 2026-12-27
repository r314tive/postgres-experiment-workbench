package releaseevidence

import (
	"bytes"
	"fmt"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/r314tive/postgres-experiment-workbench/internal/releaseassets"
)

func TestPublicationWorkflowAssetIDs(t *testing.T) {
	if _, err := exec.LookPath("jq"); err != nil {
		t.Skipf("system jq unavailable: %v", err)
	}
	// Run only the quoted jq program, not the surrounding publication script.
	workflow := mustRead(t, filepath.Join("..", "..", ".github", "workflows", "release-snapshot.yml"))
	_, publish, _ := strings.Cut(string(workflow), "\n  publish-release:\n")
	publish, _, _ = strings.Cut(publish, "\n  public-verify:\n")
	const start = "def canonical_semver:"
	_, body, found := strings.Cut(publish, "'"+start)
	body, _, closed := strings.Cut(body, "'")
	if !found || !closed || !strings.HasSuffix(body, `((has("status") or has("passed")) | not)`) {
		t.Fatal("cannot locate the full publish-release preventive-controls filter")
	}

	_, record := preventiveControlsVerificationFixture(t)
	check := func(t *testing.T, input any, want bool) {
		t.Helper()
		candidate, run := record.Candidate, record.WorkflowRun
		controls, review := record.Source.ControlsArtifact, record.BypassReview
		cmd := exec.Command("jq",
			"--arg", "version", candidate.Version, "--arg", "tag", candidate.Tag,
			"--arg", "sha", candidate.GitCommit, "--arg", "fingerprint", candidate.AssetFingerprint,
			"--arg", "run_id", run.ID, "--argjson", "run_attempt", strconv.FormatInt(run.Attempt, 10),
			"--arg", "repository", run.Repository, "--arg", "ref", run.Ref,
			"--arg", "controls_id", controls.ID, "--arg", "controls_name", controls.Name,
			"--arg", "controls_digest", controls.Digest,
			"--arg", "repository_controls_digest", record.Source.RepositoryControlsDigest,
			"--arg", "reviewer", review.Reviewer, "--arg", "reviewed_at", review.ReviewedAt,
			"--argjson", "ruleset_id", strconv.FormatInt(review.RulesetID, 10),
			"--arg", "ruleset_updated_at", review.RulesetUpdatedAt,
			"--arg", "evidence_ref", review.EvidenceRef, "--arg", "evidence_digest", review.EvidenceDigest,
			start+body)
		cmd.Stdin = bytes.NewReader(marshalRecord(t, input, false))
		output, err := cmd.CombinedOutput()
		if err != nil || strings.TrimSpace(string(output)) != strconv.FormatBool(want) {
			t.Fatalf("publish-release jq returned %q, err=%v, want %t", output, err, want)
		}
	}

	t.Run("integer", func(t *testing.T) { check(t, record, true) })
	draft := &record.DraftAssetVerification
	for i := range draft.Inventory.Assets {
		id, err := releaseassets.NewStringAssetID(fmt.Sprintf("RA_kwDOExample4Oz7%02d", i))
		if err != nil {
			t.Fatal(err)
		}
		draft.Inventory.Assets[i].ID = id
	}
	fingerprint, err := releaseassets.ComputeFingerprint(draft.Inventory.Assets)
	if err != nil {
		t.Fatal(err)
	}
	record.Candidate.AssetFingerprint = fingerprint
	draft.Candidate.AssetFingerprint = fingerprint
	draft.Inventory.AssetFingerprint = fingerprint
	draft.ProviderObservation.AssetFingerprint = fingerprint
	if err := ValidatePreventiveControlsVerification(record, record.Candidate); err != nil {
		t.Fatal(err)
	}
	t.Run("string", func(t *testing.T) { check(t, record, true) })
	t.Run("mismatched review", func(t *testing.T) {
		input := record
		input.BypassReview.Reviewer = "other-admin"
		check(t, input, false)
	})

	// Invalid IDs cannot be constructed through releaseassets.AssetID.
	for _, test := range []struct {
		name string
		id   any
	}{
		{"NUL", "RA_kwDO\x00Example"},
		{"control", "RA_kwDO\x1fExample"},
		{"DEL", "RA_kwDO\x7fExample"},
		{"duplicate", draft.Inventory.Assets[1].ID.Value()},
		{"empty", ""},
		{"too long", strings.Repeat("a", 257)},
		{"zero", 0},
		{"fractional", 1.5},
	} {
		t.Run(test.name, func(t *testing.T) {
			input := preventiveControlsJSONObject(t, record)
			draft := objectAt(t, input, "draft_asset_verification")
			assets := objectAt(t, draft, "inventory")["assets"].([]any)
			assets[0].(map[string]any)["id"] = test.id
			check(t, input, false)
		})
	}
}
