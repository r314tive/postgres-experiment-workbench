package main

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/r314tive/postgres-experiment-workbench/internal/evidence"
	"github.com/r314tive/postgres-experiment-workbench/internal/experimentrun"
	"github.com/r314tive/postgres-experiment-workbench/internal/sqlreview"
)

func TestHandoffPreflight(t *testing.T) {
	if handoffPlatform("linux", "arm64") || handoffPlatform("darwin", "386") ||
		!handoffPlatform("darwin", "arm64") || !handoffPlatform("darwin", "amd64") {
		t.Fatal("unexpected handoff platforms")
	}
	if runtime.GOOS != "darwin" {
		err := runReview("", []string{"--handoff", "missing.json"})
		if err == nil || !strings.Contains(err.Error(), "requires macOS") {
			t.Fatalf("expected platform rejection before reading the plan, got %v", err)
		}
	}
}

func TestHandoffArchiveLabels(t *testing.T) {
	const trial = `{"question":"Q","limits":"synthetic","steps":[{"name":"Fixture","sql":"SELECT 42","check":"SELECT 42","expected":"42"}]}`
	path := filepath.Join(t.TempDir(), "plan.json")
	if err := os.WriteFile(path, []byte(`{"first":`+trial+`,"second":`+trial+`}`), 0600); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name      string
		interrupt bool
	}{
		{"complete", false},
		{"second trial unavailable", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			first, second := t.TempDir(), t.TempDir()
			interrupted := errors.New("interrupted")
			calls := 0
			run := func(_ string, in sqlreview.Input, finish reviewFinish) error {
				calls++
				ws := first
				if calls == 2 {
					if tc.interrupt {
						return interrupted
					}
					ws = second
				}
				dir := filepath.Join(ws, "pack", "runs", "review")
				writeReviewRun(t, dir, in)
				return finish(ws, experimentrun.Result{RunDir: dir}, false)
			}
			out, err := studyCLICapture(t, func() error { return runHandoff("", path, run) })
			if calls != 2 || strings.Contains(out, "\nArchive:") || !strings.Contains(out, "Private trial archive: "+filepath.Join(first, "review.tar.gz")+"\n") {
				t.Fatalf("unexpected trial output (%v): %s", err, out)
			}
			if tc.interrupt {
				if !errors.Is(err, interrupted) || strings.Contains(out, "\nHandoff:") || strings.Contains(out, "Handoff archive:") {
					t.Fatalf("incomplete handoff (%v): %s", err, out)
				}
				return
			}
			if err != nil || strings.Count(out, "Private trial archive:") != 2 || strings.Count(out, "Handoff archive:") != 1 ||
				!strings.HasSuffix(out, "Handoff archive: "+filepath.Join(first, "handoff.json")+"\n") {
				t.Fatalf("complete handoff (%v): %s", err, out)
			}
		})
	}
}

func TestHandoffRejectInvalid(t *testing.T) {
	for _, s := range []string{"{}", `{"format":"bad","format":"bad"}`, `{"archives":null}`, `{"archives":{},"unknown":0}`} {
		path := filepath.Join(t.TempDir(), "bad.json")
		if err := os.WriteFile(path, []byte(s), 0600); err != nil {
			t.Fatal(err)
		}
		if _, err := loadHandoff(path, &handoff{}); err == nil {
			t.Fatal("invalid envelope accepted")
		}
	}
}

// Use the guide's three-trial handoff and an independent replay.
func TestHandoffArchives(t *testing.T) {
	first, second := os.Getenv("PGWORKBENCH_TEST_HANDOFF"), os.Getenv("PGWORKBENCH_TEST_REPLAY")
	if first == "" || second == "" {
		t.Skip("set PGWORKBENCH_TEST_HANDOFF and PGWORKBENCH_TEST_REPLAY")
	}
	var replay handoff
	if _, err := loadHandoff(second, &replay); err != nil {
		t.Fatal(err)
	}
	for i, mutate := range []func(*handoff){
		func(h *handoff) { delete(h.Archives, "retention") },
		func(h *handoff) { h.Archives["retention"] = h.Archives["backfill"] },
		func(h *handoff) { h.Archives["contention"] = replay.Archives["contention"] },
		func(h *handoff) { h.Status = "failed" },
		func(h *handoff) { h.Batch = replay.Batch },
		func(h *handoff) { h.Archives["backfill"].Data[4] ^= 1 },
		func(h *handoff) {
			a := h.Archives["retention"]
			a.Data[len(a.Data)/2] ^= 1
			a.Digest = evidence.DigestBytes(a.Data)
			h.Archives["retention"] = a
		},
	} {
		var h handoff
		if _, err := loadHandoff(first, &h); err != nil {
			t.Fatal(err)
		}
		if len(h.Archives) != 3 || h.Status != "passed" || h.Batch == replay.Batch {
			t.Fatal("need the guide example and separate replay")
		}
		mutate(&h)
		data, err := json.Marshal(h)
		if err != nil {
			t.Fatal(err)
		}
		path := filepath.Join(t.TempDir(), "changed.json")
		if err := os.WriteFile(path, data, 0600); err != nil {
			t.Fatal(err)
		}
		if _, err := loadHandoff(path, &handoff{}); err == nil {
			t.Fatal("accepted mutation", i)
		}
	}
}
