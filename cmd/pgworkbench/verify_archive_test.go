package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"path/filepath"
	"strings"
	"testing"
)

func TestArchiveOptions(t *testing.T) {
	if hasArchiveOption([]string{"--", "--archive"}) || !hasArchiveOption([]string{"--json", "--archive", "file"}) {
		t.Fatal("incorrect archive dispatch")
	}
	for _, args := range [][]string{
		{}, {"--archive"}, {"--archive", "--json"}, {"--archive", " "},
		{"--archive", "a", "b"}, {"--archive", "a", "--archive", "a"},
		{"--bundle", "--archive", "a"}, {"--archive", "a", "--json", "--json"},
	} {
		if err := verifyEvidenceArchive(io.Discard, "run", args); err == nil || !strings.Contains(err.Error(), "--") {
			t.Errorf("expected usage error for %q, got %v", args, err)
		}
	}
}

func TestArchiveFailureOmitsUnverifiedVerdict(t *testing.T) {
	path := filepath.Join(t.TempDir(), "missing.tar.gz")
	args := []string{"--archive", path, "--json"}
	for cmd, kind := range map[string]string{"benchmark": "benchmark-study", "run": "run"} {
		var out bytes.Buffer
		if err := verifyEvidenceArchive(&out, cmd, args); err == nil {
			t.Fatal("accepted missing archive")
		}
		var result map[string]any
		if err := json.Unmarshal(out.Bytes(), &result); err != nil {
			t.Fatal(err)
		}
		issues, ok := result["issues"].([]any)
		if !ok || len(issues) == 0 || result["valid"] != false || result["kind"] != kind || result["archive"] != path || len(result) != 4 {
			t.Fatalf("unexpected failure: %s", out.String())
		}
		if err := verifyEvidenceArchive(archiveBrokenWriter{}, cmd, args); !errors.Is(err, io.ErrClosedPipe) {
			t.Fatalf("lost writer error: %v", err)
		}
	}
}

type archiveBrokenWriter struct{}

func (archiveBrokenWriter) Write([]byte) (int, error) { return 0, io.ErrClosedPipe }
