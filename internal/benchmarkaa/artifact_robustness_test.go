package benchmarkaa

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/r314tive/postgres-experiment-workbench/internal/benchmarkpaired"
	"github.com/r314tive/postgres-experiment-workbench/internal/benchmarkqualify"
	"github.com/r314tive/postgres-experiment-workbench/internal/benchmarkrun"
	"github.com/r314tive/postgres-experiment-workbench/internal/pathguard"
)

func TestWriteFileAtomicNeverReplacesExistingArtifact(t *testing.T) {
	directory := t.TempDir()
	path := filepath.Join(directory, "result.json")
	want := []byte("original\n")
	if err := os.WriteFile(path, want, aaArtifactFileMode); err != nil {
		t.Fatal(err)
	}
	if err := writeFileAtomic(path, []byte("replacement\n"), aaArtifactFileMode); !errors.Is(err, pathguard.ErrOutputExists) {
		t.Fatalf("writeFileAtomic() error = %v, want ErrOutputExists", err)
	}
	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != string(want) {
		t.Fatalf("existing artifact changed: got %q want %q", got, want)
	}
	entries, err := os.ReadDir(directory)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 || entries[0].Name() != "result.json" {
		t.Fatalf("temporary publication debris remains: %#v", entries)
	}
}

func TestInitializeArtifactDirNeverReplacesExistingTarget(t *testing.T) {
	directory := filepath.Join(t.TempDir(), "existing-aa")
	if err := os.Mkdir(directory, aaArtifactDirectoryMode); err != nil {
		t.Fatal(err)
	}
	sentinel := filepath.Join(directory, "owned-by-another-run")
	if err := os.WriteFile(sentinel, []byte("keep\n"), aaArtifactFileMode); err != nil {
		t.Fatal(err)
	}
	called := false
	err := initializeArtifactDir(directory, func(string) error {
		called = true
		return nil
	})
	if !errors.Is(err, pathguard.ErrOutputExists) {
		t.Fatalf("initializeArtifactDir() error = %v, want ErrOutputExists", err)
	}
	if called {
		t.Fatal("initializer ran after the target reservation failed")
	}
	content, readErr := os.ReadFile(sentinel)
	if readErr != nil || string(content) != "keep\n" {
		t.Fatalf("existing target was changed: content=%q err=%v", content, readErr)
	}
}

func TestDirectoryVerificationRejectsTheFirstEntryBeyondClosedBounds(t *testing.T) {
	directory := t.TempDir()
	if err := os.Chmod(directory, aaArtifactDirectoryMode); err != nil {
		t.Fatal(err)
	}
	for index := 0; index <= maxAAPlannedBlocks; index++ {
		path := filepath.Join(directory, fmt.Sprintf("%03d.json", index))
		if err := os.WriteFile(path, []byte("{}\n"), aaArtifactFileMode); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := readDirectoryEntriesBounded(directory, maxAAPlannedBlocks); err == nil || !strings.Contains(err.Error(), "entry limit exceeded") {
		t.Fatalf("readDirectoryEntriesBounded() error = %v, want fail-closed population bound", err)
	}
}

func TestDeriveBlocksFailsClosedForInvalidProtocolBounds(t *testing.T) {
	wrongOrders := benchmarkpaired.FixedOrders(10)
	wrongOrders[0] = benchmarkpaired.OrderBA
	tests := []struct {
		name   string
		blocks int
		orders []string
	}{
		{name: "negative blocks", blocks: -1, orders: []string{}},
		{name: "excessive blocks", blocks: maxAAPlannedBlocks + 1, orders: []string{}},
		{name: "short order list", blocks: 10, orders: []string{benchmarkpaired.OrderAB}},
		{name: "wrong fixed order", blocks: 10, orders: wrongOrders},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			defer func() {
				if recovered := recover(); recovered != nil {
					t.Fatalf("DeriveBlocks panicked for invalid protocol: %v", recovered)
				}
			}()
			blocks := DeriveBlocks(Protocol{BlocksPlanned: test.blocks, Orders: test.orders}, benchmarkSeriesFixture(), benchmarkSeriesFixture())
			if blocks == nil || len(blocks) != 0 {
				t.Fatalf("DeriveBlocks() = %#v, want a non-nil empty result", blocks)
			}
		})
	}
}

func TestProtocolAndProducerRejectExcessiveBlockPopulationBeforeAllocation(t *testing.T) {
	protocol, err := BuildProtocol("aa-bounded-protocol", "docker", aaTestPlan(t), aaTestOptions())
	if err != nil {
		t.Fatal(err)
	}
	protocol.BlocksPlanned = maxAAPlannedBlocks + 2
	protocol.Orders = []string{}
	populationRange := fmt.Sprintf("10..%d", maxAAPlannedBlocks)
	if err := VerifyProtocol(protocol); err == nil || !strings.Contains(err.Error(), populationRange) {
		t.Fatalf("VerifyProtocol() error = %v, want bounded block rejection", err)
	}

	plan := aaTestPlan(t)
	plan.Trials = maxAAPlannedBlocks + 2
	plan.MinValidTrials = plan.Trials
	if _, err := BuildProtocol("aa-bounded-producer", "docker", plan, aaTestOptions()); err == nil || !strings.Contains(err.Error(), populationRange) {
		t.Fatalf("BuildProtocol() error = %v, want pre-allocation trial bound", err)
	}
}

func TestVerifyStopsProtocolDependentChecksWhenProtocolIsInvalid(t *testing.T) {
	root := t.TempDir()
	protocol, err := BuildProtocol("aa-invalid-protocol", "docker", aaTestPlan(t), aaTestOptions())
	if err != nil {
		t.Fatal(err)
	}
	protocol.BlocksPlanned = -1
	protocol.Orders = []string{}

	dir := filepath.Join(root, "runs", "benchmark-aa", protocol.RunID)
	if err := initializeArtifactDir(dir, func(staging string) error {
		if err := writeJSON(filepath.Join(staging, "protocol.json"), protocol); err != nil {
			return err
		}
		result := Result{
			SchemaVersion: RunSchemaVersion, ArtifactType: RunArtifactType, SchedulerVersion: SchedulerVersion,
			RunID: protocol.RunID, RunDir: ".", StartedAt: "2026-08-24T00:00:00Z", FinishedAt: "2026-08-24T00:00:01Z",
			Blocks: []Block{}, Qualification: QualificationResult{
				Assessment: emptyQualificationAssessment(),
			},
			EffectiveSettings: EffectiveSettingsAssessment{Names: []string{}, EffectiveDifferences: []string{}, Reasons: []string{}},
			Diagnostics:       Diagnostics{Reasons: []string{}}, Status: "invalid", Conclusion: DiagnosticConclusion, Reasons: []string{},
			Digest: aaTestDigest("e"),
		}
		if err := writeJSON(filepath.Join(staging, "result.json"), result); err != nil {
			return err
		}
		for _, path := range []string{
			filepath.Join(staging, "blocks.tsv"),
			filepath.Join(staging, "summary.md"),
			filepath.Join(staging, "qualification", "before.json"),
			filepath.Join(staging, "qualification", "after.json"),
		} {
			if err := writeFileAtomic(path, []byte("{}\n"), aaArtifactFileMode); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}

	verification, err := Verify(root, dir)
	if err != nil {
		t.Fatal(err)
	}
	if !aaIssueContains(verification.Issues, "protocol verification failed") {
		t.Fatalf("invalid protocol was not reported: %v", verification.Issues)
	}
	for _, forbidden := range []string{"series reference identity", "series verification", "independently reconstructed A/A series"} {
		if aaIssueContains(verification.Issues, forbidden) {
			t.Fatalf("protocol-dependent verification continued after invalid protocol (%q): %v", forbidden, verification.Issues)
		}
	}
}

func TestSafeExistingJoinAllowsAliasedAncestorButRejectsReferenceSymlink(t *testing.T) {
	realParentLexical := t.TempDir()
	realParent, err := filepath.EvalSymlinks(realParentLexical)
	if err != nil {
		t.Fatal(err)
	}
	realBase := filepath.Join(realParent, "bundle-root")
	if err := os.MkdirAll(filepath.Join(realBase, "nested"), aaArtifactDirectoryMode); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(realBase, aaArtifactDirectoryMode); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(filepath.Join(realBase, "nested"), aaArtifactDirectoryMode); err != nil {
		t.Fatal(err)
	}
	filePath := filepath.Join(realBase, "nested", "result.json")
	if err := os.WriteFile(filePath, []byte("{}\n"), aaArtifactFileMode); err != nil {
		t.Fatal(err)
	}

	alias := filepath.Join(t.TempDir(), "parent-alias")
	if err := os.Symlink(realParent, alias); err != nil {
		t.Skipf("symlink unavailable: %v", err)
	}
	aliasedBase := filepath.Join(alias, "bundle-root")
	resolved, err := safeExistingJoin(aliasedBase, "nested/result.json")
	if err != nil {
		t.Fatalf("valid tree below aliased ancestor was rejected: %v", err)
	}
	if resolved != filePath {
		t.Fatalf("safeExistingJoin() = %q, want canonical %q", resolved, filePath)
	}

	if err := os.Symlink("nested", filepath.Join(realBase, "linked")); err != nil {
		t.Skipf("internal symlink unavailable: %v", err)
	}
	if _, err := safeExistingJoin(aliasedBase, "linked/result.json"); err == nil || !strings.Contains(err.Error(), "traverses a symlink") {
		t.Fatalf("reference-internal symlink was accepted: %v", err)
	}
}

func TestLoadQualificationRejectsAmbiguousJSONFromExactBuffer(t *testing.T) {
	tests := []struct {
		name    string
		content string
		want    string
	}{
		{name: "duplicate", content: `{"schema_version":"first","schema_version":"second"}`, want: "duplicate property"},
		{name: "null", content: `{"schema_version":null}`, want: "null is not allowed"},
		{name: "unknown", content: `{"unknown":true}`, want: "unknown field"},
		{name: "trailing", content: `{} {}`, want: "trailing JSON"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "qualification.json")
			if err := os.WriteFile(path, []byte(test.content), aaArtifactFileMode); err != nil {
				t.Fatal(err)
			}
			verification := VerifyResult{Issues: []string{}}
			if _, ok := loadQualification(&verification, path, "test"); ok || !aaIssueContains(verification.Issues, test.want) {
				t.Fatalf("loadQualification() ok=%t issues=%v, want %q", ok, verification.Issues, test.want)
			}
		})
	}
}

func TestVerifierRequiresCanonicalFileAndDirectoryModes(t *testing.T) {
	directory := filepath.Join(t.TempDir(), "artifact")
	if err := os.Mkdir(directory, aaArtifactDirectoryMode); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(directory, aaArtifactDirectoryMode); err != nil {
		t.Fatal(err)
	}
	filePath := filepath.Join(directory, "result.json")
	if err := os.WriteFile(filePath, []byte("{}\n"), aaArtifactFileMode); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(filePath, aaArtifactFileMode); err != nil {
		t.Fatal(err)
	}

	verification := VerifyResult{Issues: []string{}}
	checkDirectory(&verification, directory, "directory")
	checkRegular(&verification, filePath, "file")
	if len(verification.Issues) != 0 {
		t.Fatalf("canonical filesystem identities were rejected: %v", verification.Issues)
	}

	if err := os.Chmod(directory, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(filePath, 0o600); err != nil {
		t.Fatal(err)
	}
	verification = VerifyResult{Issues: []string{}}
	checkDirectory(&verification, directory, "directory")
	checkRegular(&verification, filePath, "file")
	if !aaIssueContains(verification.Issues, "0755 directory") || !aaIssueContains(verification.Issues, "0644 file") {
		t.Fatalf("mode drift was not rejected: %v", verification.Issues)
	}
}

func benchmarkSeriesFixture() benchmarkrun.Series {
	return benchmarkrun.Series{RunID: "series"}
}

func emptyQualificationAssessment() benchmarkqualify.BookendAssessment {
	return benchmarkqualify.BookendAssessment{Reasons: []string{}}
}

func aaIssueContains(issues []string, want string) bool {
	for _, issue := range issues {
		if strings.Contains(issue, want) {
			return true
		}
	}
	return false
}
