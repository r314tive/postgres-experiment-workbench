package benchmarkstudy

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/r314tive/postgres-experiment-workbench/internal/artifactbundle"
	"github.com/r314tive/postgres-experiment-workbench/internal/benchmarkrun"
	"github.com/r314tive/postgres-experiment-workbench/internal/evidence"
	"github.com/r314tive/postgres-experiment-workbench/internal/experimentrun"
	"github.com/r314tive/postgres-experiment-workbench/internal/speccatalog"
)

func TestStudyVerifyRejectsTamperedClosuresAndRecomputedClaims(t *testing.T) {
	f := newRuntimeFixture(t)
	result, err := f.run()
	if err != nil {
		t.Fatal(err)
	}
	cases := []struct {
		name   string
		mutate func(*testing.T, string)
	}{
		{"analysis", func(t *testing.T, dir string) {
			mutateResult(t, dir, func(r *Result) { r.Analysis.LogEstimate.MeanEffectPct += 1 })
		}},
		{"decision", func(t *testing.T, dir string) {
			mutateResult(t, dir, func(r *Result) { r.Decision = "regression-not-established" })
		}},
		{"decision-alias", func(t *testing.T, dir string) {
			path := filepath.Join(dir, "result.json")
			b, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			alias := strings.Replace(string(b), "{", `{"Decision":"regression-not-established",`, 1)
			if err := os.WriteFile(path, []byte(alias), 0o644); err != nil {
				t.Fatal(err)
			}
		}},
		{"diagnostic", func(t *testing.T, dir string) {
			mutateResult(t, dir, func(r *Result) { value := 99.0; r.Diagnostics.OrderEffectPct = &value })
		}},
		{"blocks", func(t *testing.T, dir string) {
			mutateResult(t, dir, func(r *Result) { r.Blocks[0].PlannedOrder = "XX" })
		}},
		{"missing-unit", func(t *testing.T, dir string) {
			mutateResult(t, dir, func(r *Result) { r.Blocks = r.Blocks[2:]; r.Analysis.ExpectedUnits-- })
		}},
		{"source-inventory", func(t *testing.T, dir string) {
			mutateResult(t, dir, func(r *Result) {
				r.SourceClosure.Files = r.SourceClosure.Files[1:]
				r.SourceTreeDigest, _ = artifactbundle.TreeDigest(r.SourceClosure)
			})
		}},
		{"schedule-redigested", func(t *testing.T, dir string) {
			mutateProtocol(t, dir, func(p *Protocol) {
				p.Preview.Schedule[0].Orders[0], p.Preview.Schedule[0].Orders[1] = p.Preview.Schedule[0].Orders[1], p.Preview.Schedule[0].Orders[0]
			})
		}},
		{"seed-redigested", func(t *testing.T, dir string) {
			mutateProtocol(t, dir, func(p *Protocol) {
				p.Preview.Randomization.Seed++
				p.Preview.Schedule, _ = BuildSchedule(p.Preview.Randomization.Algorithm, p.Preview.Randomization.Seed, p.Preview.SampleSize.Units)
			})
		}},
		{"threshold-redigested", func(t *testing.T, dir string) {
			mutateProtocol(t, dir, func(p *Protocol) { p.Preview.PracticalRegressionThresholdPct++ })
		}},
		{"method-redigested", func(t *testing.T, dir string) {
			mutateProtocol(t, dir, func(p *Protocol) { p.Analysis.Method = "percentile-cluster-bootstrap-of-block-median" })
		}},
		{"count-redigested", func(t *testing.T, dir string) {
			mutateProtocol(t, dir, func(p *Protocol) { p.Preview.SampleSize.Units++; p.Preview.SampleSize.Blocks += 2 })
		}},
		{"native-calibration-redigested", func(t *testing.T, dir string) {
			mutateProtocol(t, dir, func(p *Protocol) { p.NativeToolchainDigest = "sha256:" + strings.Repeat("9", 64) })
		}},
		{"journal-reorder", func(t *testing.T, dir string) {
			var j ExecutionJournal
			readRuntimeJSON(t, filepath.Join(dir, "execution.json"), &j)
			j.Attempts[0], j.Attempts[1] = j.Attempts[1], j.Attempts[0]
			overwriteStudyJSON(t, filepath.Join(dir, "execution.json"), j)
			refreshResultRef(t, dir, "execution")
		}},
		{"journal-drop", func(t *testing.T, dir string) {
			var j ExecutionJournal
			readRuntimeJSON(t, filepath.Join(dir, "execution.json"), &j)
			j.Attempts = j.Attempts[:len(j.Attempts)-1]
			overwriteStudyJSON(t, filepath.Join(dir, "execution.json"), j)
			refreshResultRef(t, dir, "execution")
		}},
		{"journal-replacement", func(t *testing.T, dir string) {
			var j ExecutionJournal
			readRuntimeJSON(t, filepath.Join(dir, "execution.json"), &j)
			j.Attempts = append(j.Attempts, j.Attempts[0])
			overwriteStudyJSON(t, filepath.Join(dir, "execution.json"), j)
			refreshResultRef(t, dir, "execution")
		}},
		{"study-raw-source", func(t *testing.T, dir string) {
			path := findStudySource(t, dir, "/driver/pgbench-raw/", true)
			appendStudyBytes(t, path, "\ntampered\n")
		}},
		{"calibration-source", func(t *testing.T, dir string) {
			appendStudyBytes(t, filepath.Join(dir, "evidence", "runs", "benchmark-design", f.design.Design.ID(), "design.json"), " ")
		}},
		{"input-source", func(t *testing.T, dir string) {
			appendStudyBytes(t, filepath.Join(dir, "inputs", "benchmarks", "study", "baseline.env"), "\nBENCHMARK_TRIALS=12\n")
		}},
		{"unbound-evidence-redigested", func(t *testing.T, dir string) {
			path := filepath.Join(dir, "evidence", "unbound.txt")
			if err := os.WriteFile(path, []byte("not an outcome"), 0o644); err != nil {
				t.Fatal(err)
			}
			mutateResult(t, dir, func(r *Result) {
				r.SourceClosure, _ = artifactbundle.Scan(filepath.Join(dir, "evidence"), "")
				r.SourceTreeDigest, _ = artifactbundle.TreeDigest(r.SourceClosure)
			})
		}},
		{"extra-root", func(t *testing.T, dir string) {
			if err := os.WriteFile(filepath.Join(dir, "extra"), []byte("x"), 0o644); err != nil {
				t.Fatal(err)
			}
		}},
		{"mode", func(t *testing.T, dir string) {
			if err := os.Chmod(filepath.Join(dir, "result.json"), 0o600); err != nil {
				t.Fatal(err)
			}
		}},
		{"hardlink", func(t *testing.T, dir string) {
			if err := os.Link(filepath.Join(dir, "result.json"), filepath.Join(t.TempDir(), "linked.json")); err != nil {
				t.Fatal(err)
			}
		}},
		{"symlink", func(t *testing.T, dir string) {
			if err := os.Symlink(filepath.Join(dir, "result.json"), filepath.Join(dir, "extra.json")); err != nil {
				t.Fatal(err)
			}
		}},
		{"unknown-field", func(t *testing.T, dir string) {
			mutateRawStudyJSON(t, dir, "protocol.json", func(v map[string]any) { v["unexpected"] = true })
		}},
		{"missing-required", func(t *testing.T, dir string) {
			mutateRawStudyJSON(t, dir, "protocol.json", func(v map[string]any) { delete(v, "native_toolchain_digest") })
		}},
		{"null-required", func(t *testing.T, dir string) {
			mutateRawStudyJSON(t, dir, "result.json", func(v map[string]any) { v["blocks"] = nil })
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			dir := filepath.Join(t.TempDir(), result.RunID)
			if err := artifactbundle.CopyTree(result.ArtifactDir, dir); err != nil {
				t.Fatal(err)
			}
			tc.mutate(t, dir)
			checked, err := Verify(t.TempDir(), dir)
			if err == nil && checked.IsValid() {
				t.Fatal("tampered study verified")
			}
		})
	}
}

func mutateResult(t *testing.T, dir string, mutate func(*Result)) {
	t.Helper()
	var r Result
	readRuntimeJSON(t, filepath.Join(dir, "result.json"), &r)
	mutate(&r)
	var err error
	r.Digest, err = resultDigest(r)
	if err != nil {
		t.Fatal(err)
	}
	overwriteStudyJSON(t, filepath.Join(dir, "result.json"), r)
}

func mutateProtocol(t *testing.T, dir string, mutate func(*Protocol)) {
	t.Helper()
	var p Protocol
	readRuntimeJSON(t, filepath.Join(dir, "protocol.json"), &p)
	mutate(&p)
	p.Preview.Digest = ""
	b, err := json.Marshal(p.Preview)
	if err != nil {
		t.Fatal(err)
	}
	p.Preview.Digest = evidence.DigestBytes(b)
	p.Digest, err = protocolDigest(p)
	if err != nil {
		t.Fatal(err)
	}
	overwriteStudyJSON(t, filepath.Join(dir, "protocol.json"), p)
	refreshResultRef(t, dir, "protocol")
}

func refreshResultRef(t *testing.T, dir, name string) {
	t.Helper()
	ref, err := fileRef(dir, name+".json")
	if err != nil {
		t.Fatal(err)
	}
	mutateResult(t, dir, func(r *Result) {
		if name == "protocol" {
			r.Protocol = ref
		} else {
			r.Execution = ref
		}
	})
}

func overwriteStudyJSON(t *testing.T, path string, v any) {
	t.Helper()
	b, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, append(b, '\n'), 0o644); err != nil {
		t.Fatal(err)
	}
}
func appendStudyBytes(t *testing.T, path, text string) {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, append(b, []byte(text)...), 0o644); err != nil {
		t.Fatal(err)
	}
}
func mutateRawStudyJSON(t *testing.T, dir, name string, f func(map[string]any)) {
	t.Helper()
	var value map[string]any
	readRuntimeJSON(t, filepath.Join(dir, name), &value)
	f(value)
	overwriteStudyJSON(t, filepath.Join(dir, name), value)
}

func findStudySource(t *testing.T, dir, contains string, outcome bool) string {
	t.Helper()
	snapshot, err := artifactbundle.Scan(filepath.Join(dir, "evidence"), "")
	if err != nil {
		t.Fatal(err)
	}
	for _, file := range snapshot.Files {
		if strings.Contains(file.Path, contains) && (!outcome || strings.Contains(file.Path, "synthetic-study-")) {
			return filepath.Join(dir, "evidence", filepath.FromSlash(file.Path))
		}
	}
	// Raw evidence file names vary across drivers; a trial's manifest is also a
	// source independently verified by the ordinary run verifier.
	for _, file := range snapshot.Files {
		if strings.Contains(file.Path, "synthetic-study-a-t") && strings.HasSuffix(file.Path, "manifest.env") {
			return filepath.Join(dir, "evidence", filepath.FromSlash(file.Path))
		}
	}
	t.Fatal("no retained raw study source found")
	return ""
}

func TestStudyJournalUsesClosedAttemptStatuses(t *testing.T) {
	p := Protocol{RunID: "journal", Digest: evidence.DigestBytes([]byte("protocol")), Preview: Preview{SampleSize: SampleSize{IndividualRuns: 20}, Schedule: []Unit{{Index: 1, Orders: [2]string{"AB", "BA"}}}}}
	for _, status := range []string{"", "invalid", "failed", "passed", "completed", "unknown"} {
		j := ExecutionJournal{SchemaVersion: ExecutionSchemaVersion, ProtocolDigest: p.Digest, TerminalError: "pretrial failure", Attempts: []ExecutionAttempt{{Sequence: 1, Block: 1, Position: 1, Role: "baseline", Trial: 1, TrialStatus: status, Error: "pretrial failure"}}}
		err := checkExecutionJournal(p, j, [2]benchmarkrun.Series{})
		wantValid := status == "" || status == "invalid" || status == "failed"
		if (err == nil) != wantValid {
			t.Fatalf("no-run status %q: %v", status, err)
		}
	}
}

func TestStudyFinalizationFailureNeverReturnsCompletedClaim(t *testing.T) {
	for _, name := range []string{"summary.md", "unexpected-root-file"} {
		t.Run(name, func(t *testing.T) {
			f := newRuntimeFixture(t)
			calls := 0
			f.options.SeriesOptions.RunExperiment = func(root string, catalog speccatalog.Catalog, input string, options experimentrun.Options) (experimentrun.Result, error) {
				r, err := runtimeExperiment(root, catalog, input, options)
				calls++
				if calls == f.design.Design.V2.SampleSize.FixedBlocks*2 {
					path := filepath.Join(root, "runs", "benchmark-study", f.options.RunID, name)
					if writeErr := os.WriteFile(path, []byte("injected finalization conflict"), 0o644); writeErr != nil {
						t.Fatal(writeErr)
					}
				}
				return r, err
			}
			r, err := f.run()
			if err == nil || r.RunID == "" || r.ArtifactDir == "" || r.SchemaVersion != "" || r.Status != "" || r.Decision != "" || r.Analysis.LogEstimate != nil || r.Analysis.Estimate != nil {
				t.Fatalf("unverified completion leaked: err=%v result=%+v", err, r)
			}
			if _, err := os.Stat(filepath.Join(r.ArtifactDir, "execution.json")); err != nil {
				t.Fatal("failure lost retained execution journal")
			}
			checked, err := Verify(f.root, r.ArtifactDir)
			if err == nil && checked.IsValid() {
				t.Fatal("failed finalization verified")
			}
		})
	}
}
