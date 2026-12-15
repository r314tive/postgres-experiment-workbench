package benchmarkstudy

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/r314tive/postgres-experiment-workbench/internal/benchmarkqualify"
	"github.com/r314tive/postgres-experiment-workbench/internal/speccatalog"
)

func TestStudyAdmissionRejectsConflictsBeforeHostOrRuntime(t *testing.T) {
	f := newRuntimeFixture(t)
	base := f.options
	for _, tc := range []struct {
		name   string
		change func(*Options)
	}{
		{"runtime", func(o *Options) { o.Runtime = "docker" }},
		{"strict", func(o *Options) { o.Qualification.Policy.Strict = false }},
		{"policy", func(o *Options) { o.Qualification.Policy.RequiredGovernor = "powersave" }},
		{"storage", func(o *Options) { o.Qualification.StorageLabel = "other" }},
		{"placement", func(o *Options) { o.Qualification.ClientPlacement = "separate-host" }},
		{"gap-negative", func(o *Options) { o.MaxBookendGapSeconds = -1 }},
		{"gap-unsafe-integer", func(o *Options) { o.MaxBookendGapSeconds = 9_007_199_254_740_992 }},
		{"unsafe-id", func(o *Options) { o.RunID = "../escape" }},
		{"trial-id-overflow", func(o *Options) { o.RunID = strings.Repeat("a", 174) }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			options := base
			options.RunID = "rejected-" + tc.name
			tc.change(&options)
			options.InspectHost = func(benchmarkqualify.InspectOptions) (benchmarkqualify.Artifact, error) {
				t.Fatal("rejected plan reached host/runtime phase")
				return benchmarkqualify.Artifact{}, nil
			}
			_, err := Run(f.root, speccatalog.New(f.root), f.design.Dir, "study/baseline", "study/candidate", options)
			if err == nil {
				t.Fatal("conflicting study was admitted")
			}
			if !strings.Contains(options.RunID, "/") {
				if _, err := os.Lstat(filepath.Join(f.root, "runs", "benchmark-study", options.RunID)); !os.IsNotExist(err) {
					t.Fatalf("conflicting protocol reserved an artifact: %v", err)
				}
			}
		})
	}
}

func TestStudyAdmissionNeverOverwritesExistingTrialOutput(t *testing.T) {
	f := newRuntimeFixture(t)
	path := filepath.Join(f.root, "runs", f.options.RunID+"-b-t010")
	if err := os.Mkdir(path, 0o755); err != nil {
		t.Fatal(err)
	}
	marker := filepath.Join(path, "owned.txt")
	if err := os.WriteFile(marker, []byte("keep"), 0o644); err != nil {
		t.Fatal(err)
	}
	_, err := f.run()
	if err == nil {
		t.Fatal("existing trial population was accepted")
	}
	if got, err := os.ReadFile(marker); err != nil || string(got) != "keep" {
		t.Fatal("existing trial output was changed")
	}
	if _, err := os.Lstat(filepath.Join(f.root, "runs", "benchmark-study", f.options.RunID)); !os.IsNotExist(err) {
		t.Fatalf("collision reserved a study: %v", err)
	}
}

func TestStudyTrialIdentityIsExactlyTheReservedNamespace(t *testing.T) {
	for _, tc := range []struct {
		number int
		id     string
		valid  bool
	}{
		{1, "study-a-t001", true}, {100, "study-a-t100", true},
		{1, "unrelated-fresh-trial", false}, {1, "study-b-t001", false},
		{1, "study-a-t1", false}, {1, "study-a-t002", false},
		{0, "study-a-t000", false}, {101, "study-a-t101", false},
	} {
		if actual := validTrialIdentity("study-a", tc.number, tc.id); actual != tc.valid {
			t.Fatalf("trial %d %q: got %t", tc.number, tc.id, actual)
		}
	}
}

func TestStudyInputSnapshotAcceptsCanonicalRootAliasOnly(t *testing.T) {
	f := newRuntimeFixture(t)
	if !strings.HasPrefix(f.root, "/private/") {
		t.Skip("macOS private-directory alias not present")
	}
	alias := strings.TrimPrefix(f.root, "/private")
	prepared, err := prepareRun(alias, speccatalog.New(alias), f.design.Dir, "study/baseline", "study/candidate", f.options)
	if err != nil {
		t.Fatalf("canonical root alias rejected: %v", err)
	}
	if err := VerifyProtocol(prepared.Protocol); err != nil {
		t.Fatal(err)
	}
	// prepare is only a reservation; a missing execution/final result cannot be
	// presented as a valid completed study by the offline verifier.
	checked, err := Verify(alias, prepared.Dir)
	if err == nil && checked.IsValid() {
		t.Fatal("unexecuted reservation verified as a completed artifact")
	}
}
