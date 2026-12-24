package main

import (
	"os"
	"path/filepath"
	"testing"
)

func TestReviewCorruptArchive(t *testing.T) {
	path := filepath.Join(t.TempDir(), "review.tar.gz")
	if err := os.WriteFile(path, []byte{0x1f, 0x8b, 8, 0}, 0600); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{{"--archive", path}, {"--archive", path, "--input"}, {"--archive", path, "--run"}} {
		if err := reportReview(args); err == nil {
			t.Fatalf("accepted %v", args)
		}
	}
}

// Optional live regression against an archive produced by the native runner.
func TestReviewArchiveRoundTrip(t *testing.T) {
	path := os.Getenv("PGWORKBENCH_TEST_REVIEW_ARCHIVE")
	if path == "" {
		t.Skip("set PGWORKBENCH_TEST_REVIEW_ARCHIVE to exercise a real run")
	}
	r, status, _, err := loadReview(path)
	if err != nil {
		t.Fatal(err)
	}
	if ok, err := r.Matches(); err != nil || ok != (status == "passed") {
		t.Fatal(status, err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	data[len(data)/2] ^= 1
	broken := filepath.Join(t.TempDir(), "damaged.tar.gz")
	if err := os.WriteFile(broken, data, 0600); err != nil {
		t.Fatal(err)
	}
	if _, _, _, err := loadReview(broken); err == nil {
		t.Fatal("accepted changed archive")
	}
}
