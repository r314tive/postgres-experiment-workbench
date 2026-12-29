package main

import (
	"bytes"
	"compress/gzip"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/r314tive/postgres-experiment-workbench/internal/evidence"
	"github.com/r314tive/postgres-experiment-workbench/internal/runbundle"
	"github.com/r314tive/postgres-experiment-workbench/internal/runstate"
	"github.com/r314tive/postgres-experiment-workbench/internal/sqlreview"
)

const privateReviewMarker = "private-host-user-canary"

func testConditions() *sqlreview.Conditions {
	return &sqlreview.Conditions{Setup: evidence.DigestBytes([]byte("setup")), Settings: evidence.DigestBytes([]byte("MDY"))}
}

func writeReviewRun(t *testing.T, dir string, in sqlreview.Input) {
	t.Helper()
	writeReviewOutcome(t, dir, in, runstate.Verdict{Status: "passed"})
}

func writeReviewOutcome(t *testing.T, dir string, in sqlreview.Input, v runstate.Verdict) {
	t.Helper()
	writeRecordedReview(t, dir, sqlreview.Result{Input: in, Actual: []string{"42"}, Conditions: testConditions()}, v, "")
}

func writeRecordedReview(t *testing.T, dir string, r sqlreview.Result, v runstate.Verdict, commit string) {
	t.Helper()
	const marker = privateReviewMarker
	const stamp = "2026-01-01T10:11:12Z"
	spec := r.Input.Spec()
	m := runstate.Manifest{RunID: "review", StartedAt: stamp, ExperimentSpec: "/private/" + marker, ExperimentSpecID: sqlreview.ID, ExperimentSpecRef: "experiments/review.env", ExperimentSpecDigest: evidence.DigestBytes(spec),
		ExecutionParametersDigest: evidence.DigestBytes([]byte("params")), Runtime: "native", PackID: marker, PackVersion: "1.0.0+" + marker, PackDigest: evidence.DigestBytes([]byte(marker)), RuntimeFingerprintStatus: "observed", RuntimeFingerprintAt: stamp, RuntimeOS: "darwin", RuntimeArch: "arm64", PostgresServerVersionNum: "170007", PostgresServerMajor: "17", ExperimentName: marker, Profile: "smoke", MetricsEnabled: "0"}
	m.EngineCommit = commit
	if err := runstate.WriteManifest(dir, m); err != nil {
		t.Fatal(err)
	}
	v.RunID, v.ExperimentSpecID = "review", sqlreview.ID
	v.StartedAt, v.FinishedAt, v.Message = stamp, stamp, marker
	if err := runstate.WriteVerdict(dir, v); err != nil {
		t.Fatal(err)
	}
	data, _ := json.Marshal(r)
	for path, b := range map[string][]byte{sqlreview.Path: data, "artifacts/provenance/experiment-spec.env": spec, "stdout.log": []byte(marker), "scan.log": []byte(marker), "artifacts/private.txt": []byte(marker)} {
		file := filepath.Join(dir, path)
		if err := os.MkdirAll(filepath.Dir(file), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(file, b, 0600); err != nil {
			t.Fatal(err)
		}
	}
}

func TestPortableReview(t *testing.T) {
	base := t.TempDir()
	dir := filepath.Join(base, "review")
	const marker = privateReviewMarker
	in := sqlreview.Input{Question: "Q", Limits: "synthetic", Steps: []sqlreview.Step{{Name: "Fixture", SQL: "SELECT 42", Expected: "42", Check: "SELECT 42"}}}
	batch := evidence.DigestBytes([]byte("batch"))
	in.TrialBinding = sqlreview.Plan{"fixture": in}.Binding(batch, "fixture")
	// v1/v2 predate the recorded setup. Relabeling one must not upgrade it.
	writeRecordedReview(t, dir, sqlreview.Result{Input: in, Actual: []string{"42"}}, runstate.Verdict{Status: "passed"}, "")
	src := filepath.Join(base, "local.tar.gz")
	if _, err := runbundle.Create(base, dir, src); err != nil {
		t.Fatal(err)
	}
	raw, status, err := portableReview(src)
	if err != nil || status != "passed" {
		t.Fatal(status, err)
	}
	z, err := gzip.NewReader(bytes.NewReader(raw))
	if err != nil {
		t.Fatal(err)
	}
	plain, err := io.ReadAll(z)
	if err != nil {
		t.Fatal(err)
	}
	for _, bad := range []string{marker, "stdout.log", "scan.log", "private.txt"} {
		if bytes.Contains(plain, []byte(bad)) {
			t.Fatal("leaked", bad)
		}
	}
	if !bytes.Contains(plain, []byte("SELECT 42")) {
		t.Fatal("lost original SQL")
	}
	h := handoff{Format: handoffFormat, Batch: batch, Status: status}
	verify := func(b []byte, format string) error {
		h.Format = format
		h.Archives = map[string]archivedTrial{"fixture": {Digest: evidence.DigestBytes(b), Data: b}}
		encoded, _ := json.Marshal(h)
		path := filepath.Join(base, "handoff.json")
		if err := os.WriteFile(path, encoded, 0600); err != nil {
			t.Fatal(err)
		}
		_, err := loadHandoff(path, &handoff{})
		return err
	}
	if err := verify(raw, portableV2Format); err != nil {
		t.Fatal(err)
	}
	if err := verify(raw, handoffFormat); err == nil || !strings.Contains(err.Error(), "conditions") {
		t.Fatal("upgraded v2 with no conditions", err)
	}
	old, err := os.ReadFile(src)
	if err != nil {
		t.Fatal(err)
	}
	if err := verify(old, legacyHandoffFormat); err != nil {
		t.Fatal(err)
	}
	if err := verify(old, portableV2Format); err == nil {
		t.Fatal("accepted private bundle")
	}
	var buf bytes.Buffer
	writer := gzip.NewWriter(&buf)
	writer.Name = marker
	if _, err := writer.Write(plain); err != nil {
		t.Fatal(err)
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	if err := verify(buf.Bytes(), portableV2Format); err == nil {
		t.Fatal("accepted private gzip header")
	}
	if b, err := os.ReadFile(src); err != nil || !bytes.Equal(b, old) {
		t.Fatal("changed original")
	}
}

func TestReviewExamplesPackaged(t *testing.T) {
	root := "../.."
	for _, mode := range []string{"init", "export"} {
		dest := filepath.Join(t.TempDir(), "example")
		if err := runPack(root, []string{mode, "--engine-version", "0.2.7", dest}); err != nil {
			t.Fatal(err)
		}
		err := filepath.WalkDir(filepath.Join(root, "examples", "review"), func(path string, d os.DirEntry, err error) error {
			if err != nil || d.IsDir() {
				return err
			}
			rel, err := filepath.Rel(root, path)
			if err != nil {
				return err
			}
			a, err := os.ReadFile(path)
			if err != nil {
				return err
			}
			b, err := os.ReadFile(filepath.Join(dest, rel))
			if err != nil {
				return err
			}
			if !bytes.Equal(a, b) {
				t.Fatalf("changed %s", rel)
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
}
