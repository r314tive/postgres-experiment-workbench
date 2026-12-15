package benchmarkaa

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/r314tive/postgres-experiment-workbench/internal/benchmarkrun"
)

func TestAATransitiveSourceClosureRejectsUntrackedMissingAndChangedSources(t *testing.T) {
	fixture := produceAAFixtureWithRunID(t, "synthetic-aa-source-closure")
	armA := loadAASeriesForTamper(t, fixture.root, fixture.result.ArtifactDir, true)
	if len(armA.Trials) == 0 {
		t.Fatal("source-closure fixture has no linked trial")
	}
	seriesRoot := filepath.Join(fixture.root, filepath.FromSlash(fixture.result.ArmA.Ref))
	linkedRoot := filepath.Join(fixture.root, filepath.FromSlash(armA.Trials[0].RunRef))
	seriesLog := filepath.Join(seriesRoot, "driver-logs", "trial-001.log")
	originalLog := readAAFile(t, seriesLog)
	originalLogInfo, err := os.Lstat(seriesLog)
	if err != nil {
		t.Fatal(err)
	}

	tests := []struct {
		name    string
		mutate  func(t *testing.T)
		restore func(t *testing.T)
	}{
		{
			name: "extra series file",
			mutate: func(t *testing.T) {
				if err := os.WriteFile(filepath.Join(seriesRoot, "untracked-source.txt"), []byte("extra series bytes\n"), 0o644); err != nil {
					t.Fatal(err)
				}
			},
			restore: func(t *testing.T) {
				if err := os.Remove(filepath.Join(seriesRoot, "untracked-source.txt")); err != nil {
					t.Fatal(err)
				}
			},
		},
		{
			name: "extra linked-run file",
			mutate: func(t *testing.T) {
				path := filepath.Join(linkedRoot, "untracked-source.txt")
				if err := os.WriteFile(path, []byte("extra linked bytes\n"), 0o600); err != nil {
					t.Fatal(err)
				}
			},
			restore: func(t *testing.T) {
				if err := os.Remove(filepath.Join(linkedRoot, "untracked-source.txt")); err != nil {
					t.Fatal(err)
				}
			},
		},
		{
			name: "extra empty linked-run directory",
			mutate: func(t *testing.T) {
				if err := os.Mkdir(filepath.Join(linkedRoot, "untracked-empty"), 0o700); err != nil {
					t.Fatal(err)
				}
			},
			restore: func(t *testing.T) {
				if err := os.Remove(filepath.Join(linkedRoot, "untracked-empty")); err != nil {
					t.Fatal(err)
				}
			},
		},
		{
			name: "missing series file",
			mutate: func(t *testing.T) {
				if err := os.Remove(seriesLog); err != nil {
					t.Fatal(err)
				}
			},
			restore: func(t *testing.T) {
				if err := os.WriteFile(seriesLog, originalLog, originalLogInfo.Mode().Perm()); err != nil {
					t.Fatal(err)
				}
			},
		},
		{
			name: "series file content drift",
			mutate: func(t *testing.T) {
				if err := os.WriteFile(seriesLog, append(append([]byte{}, originalLog...), []byte("unbound drift\n")...), originalLogInfo.Mode().Perm()); err != nil {
					t.Fatal(err)
				}
			},
			restore: func(t *testing.T) {
				if err := os.WriteFile(seriesLog, originalLog, originalLogInfo.Mode().Perm()); err != nil {
					t.Fatal(err)
				}
			},
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			test.mutate(t)
			verification, verifyErr := Verify(fixture.root, fixture.result.ArtifactDir)
			if verifyErr != nil {
				t.Fatal(verifyErr)
			}
			if verification.IsValid() || !aaReasonContains(verification.Issues, "source closure") {
				t.Fatalf("source drift was not rejected by the result-bound closure: %v", verification.Issues)
			}
			output := filepath.Join(t.TempDir(), "must-not-exist.tar.gz")
			if _, bundleErr := CreateBundle(fixture.root, fixture.result.ArtifactDir, output, time.Unix(0, 0).UTC()); bundleErr == nil || !strings.Contains(bundleErr.Error(), "A/A benchmark artifact is invalid") {
				t.Fatalf("bundle creation did not fail at live closure verification: %v", bundleErr)
			}
			if _, statErr := os.Lstat(output); !os.IsNotExist(statErr) {
				t.Fatalf("failed source-closure bundle published output: %v", statErr)
			}
			test.restore(t)
			restored, restoredErr := Verify(fixture.root, fixture.result.ArtifactDir)
			if restoredErr != nil {
				t.Fatal(restoredErr)
			}
			if !restored.IsValid() {
				t.Fatalf("restored source closure is invalid: %v", restored.Issues)
			}
		})
	}
}

func TestAASourceClosureSurvivesSafeModeNormalizationAndRelocation(t *testing.T) {
	fixture := produceAAFixtureWithRunID(t, "synthetic-aa-source-modes")
	armA := loadAASeriesForTamper(t, fixture.root, fixture.result.ArtifactDir, true)
	privateLinkedDirectory := filepath.Join(fixture.root, filepath.FromSlash(armA.Trials[0].RunRef), "driver", "pgbench-raw")
	executableSeriesFile := filepath.Join(fixture.root, filepath.FromSlash(fixture.result.ArmA.Ref), "summary.md")
	privateSource := filepath.Join(fixture.root, filepath.FromSlash(armA.Trials[0].RunRef), filepath.FromSlash(armA.Trials[0].EffectiveSettings.Source.Path))
	privateInfo, err := os.Lstat(privateSource)
	if err != nil {
		t.Fatal(err)
	}
	if privateInfo.Mode().Perm() != 0o600 {
		t.Fatalf("fixture private source mode = %04o, want 0600", privateInfo.Mode().Perm())
	}
	if err := os.Chmod(privateLinkedDirectory, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(executableSeriesFile, 0o755); err != nil {
		t.Fatal(err)
	}
	verification, err := Verify(fixture.root, fixture.result.ArtifactDir)
	if err != nil {
		t.Fatal(err)
	}
	if !verification.IsValid() {
		t.Fatalf("safe live private/executable modes changed canonical closure: %v", verification.Issues)
	}

	archivePath := filepath.Join(t.TempDir(), "source-modes.tar.gz")
	bundle, err := CreateBundle(fixture.root, fixture.result.ArtifactDir, archivePath, time.Unix(1_700_000_000, 0).UTC())
	if err != nil {
		t.Fatal(err)
	}
	extractRoot := t.TempDir()
	extractAABundle(t, archivePath, extractRoot)
	bundleRoot := filepath.Join(extractRoot, bundle.RootName)
	relocatedRun := filepath.Join(bundleRoot, "runs", "benchmark-aa", fixture.result.RunID)
	relocated, err := VerifyBundle(bundleRoot, relocatedRun)
	if err != nil {
		t.Fatal(err)
	}
	if !relocated.IsValid() {
		t.Fatalf("normalized relocated source closure is invalid: %v", relocated.Issues)
	}
	for path, want := range map[string]os.FileMode{
		filepath.Join(bundleRoot, filepath.FromSlash(armA.Trials[0].RunRef), "driver", "pgbench-raw"):                                          os.ModeDir | 0o755,
		filepath.Join(bundleRoot, filepath.FromSlash(fixture.result.ArmA.Ref), "summary.md"):                                                   0o644,
		filepath.Join(bundleRoot, filepath.FromSlash(armA.Trials[0].RunRef), filepath.FromSlash(armA.Trials[0].EffectiveSettings.Source.Path)): 0o644,
	} {
		info, statErr := os.Lstat(path)
		if statErr != nil {
			t.Fatal(statErr)
		}
		if info.Mode() != want {
			t.Fatalf("relocated mode for %s = %s, want %s", path, info.Mode(), want)
		}
	}
}

func TestAATransitiveSourceRootsUseBoundedAncestorOverlapCheck(t *testing.T) {
	const linkedRuns = 2 * maxAAPlannedBlocks
	armA := benchmarkrun.Series{Trials: make([]benchmarkrun.Trial, 0, linkedRuns/2)}
	armB := benchmarkrun.Series{Trials: make([]benchmarkrun.Trial, 0, linkedRuns/2)}
	for index := 0; index < linkedRuns; index++ {
		runID := fmt.Sprintf("closure-root-%05d", index)
		trial := benchmarkrun.Trial{RunID: runID, RunRef: "runs/" + runID}
		if index%2 == 0 {
			armA.Trials = append(armA.Trials, trial)
		} else {
			armB.Trials = append(armB.Trials, trial)
		}
	}
	roots, err := transitiveSourceRoots(
		SeriesRef{RunID: "series-a", Ref: "runs/benchmarks/series-a"},
		SeriesRef{RunID: "series-b", Ref: "runs/benchmarks/series-b"},
		armA, armB,
	)
	if err != nil {
		t.Fatal(err)
	}
	if len(roots) != linkedRuns+2 {
		t.Fatalf("transitive roots = %d, want %d", len(roots), linkedRuns+2)
	}
	for index := 1; index < len(roots); index++ {
		if roots[index] <= roots[index-1] {
			t.Fatalf("transitive roots are not strictly sorted at %d", index)
		}
	}
}

func TestAATransitiveSourceRootsDetectAncestorWithLexicalSiblingBetween(t *testing.T) {
	armA := benchmarkrun.Series{Trials: []benchmarkrun.Trial{{RunID: "benchmarks", RunRef: "runs/benchmarks"}}}
	_, err := transitiveSourceRoots(
		SeriesRef{RunID: "series-a", Ref: "runs/benchmarks/series-a"},
		SeriesRef{RunID: "series-b", Ref: "runs/benchmarks-other/series-b"},
		armA, benchmarkrun.Series{},
	)
	if err == nil || !strings.Contains(err.Error(), "roots overlap") {
		t.Fatalf("transitive roots accepted an ancestor hidden by a lexical sibling: %v", err)
	}
}

func TestAASourceClosureCanonicalizesSafePrivateAndExecutableModes(t *testing.T) {
	root := t.TempDir()
	source := filepath.Join(root, "runs", "source")
	privateDir := filepath.Join(source, "private")
	if err := os.MkdirAll(privateDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(source, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(privateDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(privateDir, "private.log"), []byte("private\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(source, "engine"), []byte("#!/bin/sh\nexit 0\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	closure, err := scanSourceClosure(root, aaSourceClosureTestRoots(t, root))
	if err != nil {
		t.Fatal(err)
	}
	if closure.FileCount != 2 || closure.DirectoryCount != 3 || closure.RootCount != 2 || closure.TreeDigest == "" {
		t.Fatalf("unexpected private source closure: %#v", closure)
	}
	if err := os.Chmod(source, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(privateDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(filepath.Join(privateDir, "private.log"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(filepath.Join(source, "engine"), 0o600); err != nil {
		t.Fatal(err)
	}
	normalized, err := scanSourceClosure(root, aaSourceClosureTestRoots(t, root))
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(closure, normalized) {
		t.Fatalf("safe live mode changes altered the canonical commitment:\nprivate=%#v\nnormalized=%#v", closure, normalized)
	}
	if issues := validateSourceClosure(closure); len(issues) != 0 {
		t.Fatalf("canonical private source closure is invalid: %v", issues)
	}
}

func TestAASourceClosureValidationStopsAtHardEntryBounds(t *testing.T) {
	valid := SourceClosure{
		SchemaVersion: SourceClosureVersion, Scope: SourceClosureScope,
		RootCount: 2, FileCount: 1, DirectoryCount: 2,
		TreeDigest: "sha256:" + strings.Repeat("a", 64),
	}
	tests := []struct {
		name      string
		mutate    func(*SourceClosure)
		wantIssue string
	}{
		{"roots", func(value *SourceClosure) { value.RootCount = maxAASourceClosureRoots + 1 }, "root count is invalid"},
		{"files", func(value *SourceClosure) { value.FileCount = maxAASourceClosureFiles + 1 }, "entry counts exceed"},
		{"directories", func(value *SourceClosure) { value.DirectoryCount = maxAASourceClosureDirectories + 1 }, "entry counts exceed"},
		{"bytes", func(value *SourceClosure) { value.TotalSizeBytes = maxAASourceClosureBytes + 1 }, "total bytes exceed"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			closure := valid
			test.mutate(&closure)
			issues := validateSourceClosure(closure)
			if !aaReasonContains(issues, test.wantIssue) {
				t.Fatalf("oversized source closure was not rejected at its hard bound: %v", issues)
			}
		})
	}
}

func TestAASourceClosureExternalSortIsOrderIndependentAcrossChunks(t *testing.T) {
	const records = sourceSortChunkRecords + 17
	digestForOrder := func(reverse bool) string {
		t.Helper()
		sorter, err := newSourceRecordSorter()
		if err != nil {
			t.Fatal(err)
		}
		defer func() {
			if err := sorter.Close(); err != nil {
				t.Fatal(err)
			}
		}()
		for offset := 0; offset < records; offset++ {
			index := offset
			if reverse {
				index = records - 1 - offset
			}
			record := sourceClosureRecord{
				Path:   fmt.Sprintf("runs/source/file-%05d", index),
				Kind:   "file",
				Mode:   sourceFileMode,
				Size:   int64(index),
				Digest: "sha256:" + strings.Repeat("a", 64),
			}
			if err := sorter.Add(record); err != nil {
				t.Fatal(err)
			}
		}
		digest, err := sorter.Digest()
		if err != nil {
			t.Fatal(err)
		}
		return digest
	}
	forward, reverse := digestForOrder(false), digestForOrder(true)
	if forward != reverse {
		t.Fatalf("external source sort depends on enumeration order: %s != %s", forward, reverse)
	}
}

func TestAAMaximumScheduleShapedResultFitsBoundedJSONReader(t *testing.T) {
	fixture := produceAAFixtureWithRunID(t, "synthetic-aa-max-result-shape")
	result := fixture.result
	parentID := "a" + strings.Repeat("b", maxAARunIDLength-1)
	result.RunID = parentID
	result.ArmA.RunID, result.ArmB.RunID = parentID+"-a", parentID+"-b"
	result.ArmA.Ref = filepath.ToSlash(filepath.Join("runs", "benchmarks", result.ArmA.RunID))
	result.ArmB.Ref = filepath.ToSlash(filepath.Join("runs", "benchmarks", result.ArmB.RunID))
	result.SourceClosure.RootCount = maxAASourceClosureRoots
	result.SourceClosure.FileCount = maxAASourceClosureFiles
	result.SourceClosure.DirectoryCount = maxAASourceClosureDirectories
	result.SourceClosure.TotalSizeBytes = maxAASourceClosureBytes
	result.Blocks = make([]Block, maxAAPlannedBlocks)
	for index := range result.Blocks {
		template := fixture.result.Blocks[index%len(fixture.result.Blocks)]
		template.Number = index + 1
		template.Unit = index/2 + 1
		template.Executions = append([]BlockExecution{}, template.Executions...)
		for execution := range template.Executions {
			role := template.Executions[execution].Role
			seriesID := result.ArmA.RunID
			if role == RoleArmB {
				seriesID = result.ArmB.RunID
			}
			template.Executions[execution].SeriesRunID = seriesID
			template.Executions[execution].Trial = index + 1
			template.Executions[execution].TrialRunID = fmt.Sprintf("%s-t%03d", seriesID, index+1)
		}
		result.Blocks[index] = template
	}
	content, err := json.MarshalIndent(result, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	if int64(len(content)+1) >= maxAAJSONBytes {
		t.Fatalf("maximum schedule-shaped result is %d bytes, exceeds bounded reader %d", len(content)+1, maxAAJSONBytes)
	}
	if int64(len(content)+1) >= maxAAJSONBytes/4 {
		t.Fatalf("maximum schedule-shaped result has insufficient reader headroom: %d of %d bytes", len(content)+1, maxAAJSONBytes)
	}
}

func TestAASourceClosureRejectsSymlinksAndHardlinks(t *testing.T) {
	t.Run("symlink", func(t *testing.T) {
		root := t.TempDir()
		source := filepath.Join(root, "runs", "source")
		if err := os.MkdirAll(source, 0o755); err != nil {
			t.Fatal(err)
		}
		target := filepath.Join(source, "target")
		if err := os.WriteFile(target, []byte("target\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink("target", filepath.Join(source, "alias")); err != nil {
			t.Skipf("symlinks unavailable: %v", err)
		}
		if _, err := scanSourceClosure(root, aaSourceClosureTestRoots(t, root)); err == nil || !strings.Contains(err.Error(), "unsafe source file") {
			t.Fatalf("source closure accepted a symlink: %v", err)
		}
	})

	t.Run("hardlink", func(t *testing.T) {
		root := t.TempDir()
		source := filepath.Join(root, "runs", "source")
		if err := os.MkdirAll(source, 0o755); err != nil {
			t.Fatal(err)
		}
		target := filepath.Join(source, "target")
		if err := os.WriteFile(target, []byte("target\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.Link(target, filepath.Join(source, "alias")); err != nil {
			t.Skipf("hard links unavailable: %v", err)
		}
		if _, err := scanSourceClosure(root, aaSourceClosureTestRoots(t, root)); err == nil || !strings.Contains(err.Error(), "link count") {
			t.Fatalf("source closure accepted a hard link: %v", err)
		}
	})
}

func aaSourceClosureTestRoots(t *testing.T, root string) []string {
	t.Helper()
	if err := os.MkdirAll(filepath.Join(root, "runs", "source-2"), 0o755); err != nil {
		t.Fatal(err)
	}
	return []string{"runs/source", "runs/source-2"}
}
