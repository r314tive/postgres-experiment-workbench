package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/r314tive/postgres-experiment-workbench/internal/evidence"
)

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
