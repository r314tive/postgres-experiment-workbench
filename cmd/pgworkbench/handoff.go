package main

import (
	"bytes"
	"crypto/rand"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"

	"github.com/r314tive/postgres-experiment-workbench/internal/evidence"
	"github.com/r314tive/postgres-experiment-workbench/internal/experimentrun"
	"github.com/r314tive/postgres-experiment-workbench/internal/sqlreview"
	"github.com/r314tive/postgres-experiment-workbench/internal/strictjson"
)

const maxTrialBytes = 4 << 20
const maxHandoffBytes = 48 << 20

type archivedTrial struct {
	Digest string `json:"digest"`
	Data   []byte `json:"tar_gz"`
}

type handoff struct {
	Format   string                   `json:"format"`
	Batch    string                   `json:"batch"`
	Status   string                   `json:"status"`
	Archives map[string]archivedTrial `json:"archives"`
	digest   string                   // computed from the verified envelope, never read from it
}

const (
	legacyHandoffFormat = "pgworkbench-review-handoff-v1"
	portableV2Format    = "pgworkbench-review-handoff-v2"
	handoffFormat       = "pgworkbench-review-handoff-v3"
)

func runHandoff(root, path string, runTrial func(string, sqlreview.Input, reviewFinish) error) error {
	p, err := sqlreview.ReadPlan(path)
	if err != nil {
		return err
	}
	var nonce [32]byte
	if _, err := rand.Read(nonce[:]); err != nil {
		return err
	}
	h := handoff{Format: handoffFormat, Batch: evidence.DigestBytes(nonce[:]), Status: "passed", Archives: map[string]archivedTrial{}}
	for _, id := range p.IDs() {
		in := p[id]
		in.TrialBinding = p.Binding(h.Batch, id)
		if err := in.Validate(); err != nil {
			return fmt.Errorf("%s: %w", id, err)
		}
	}
	var first string
	for _, id := range p.IDs() {
		in := p[id]
		in.TrialBinding = p.Binding(h.Batch, id)
		fmt.Fprintln(os.Stderr, "Trial:", id)
		var failed bool
		finish := func(ws string, run experimentrun.Result, asJSON bool) error {
			if err := finishReview(ws, run, asJSON); err != nil {
				return err
			}
			data, status, err := portableReview(filepath.Join(ws, "review.tar.gz"))
			if err != nil {
				return err
			}
			if first == "" {
				first = ws
			}
			h.Archives[id] = archivedTrial{Digest: evidence.DigestBytes(data), Data: data}
			failed = status == "failed"
			return nil
		}
		err := runTrial(root, in, finish)
		if err != nil && !failed {
			return fmt.Errorf("%s unavailable; no complete handoff: %w", id, err)
		}
		if failed {
			h.Status = "failed"
		}
	}
	archive := filepath.Join(first, "handoff.json")
	report := filepath.Join(first, "handoff.md")
	data, err := json.Marshal(h)
	if err != nil {
		return err
	}
	if err := diagnosticFile(archive, func(w io.Writer) error { _, err := w.Write(data); return err }); err != nil {
		return err
	}
	checked, err := loadHandoff(archive, &h)
	if err != nil {
		return err
	}
	if err := diagnosticFile(report, func(w io.Writer) error { return checked.RenderHandoff(w, h.Batch) }); err != nil {
		return err
	}
	fmt.Printf("Handoff: verified\nRecorded verdict: %s\nSummary: %s\nHandoff archive: %s\n", h.Status, report, archive)
	if h.Status != "passed" {
		return fmt.Errorf("one or more review trials failed")
	}
	return nil
}

func loadHandoff(path string, h *handoff) (sqlreview.Trials, error) {
	data, err := strictjson.ReadFile(path, maxHandoffBytes)
	if err != nil {
		return nil, err
	}
	*h = handoff{}
	if err := strictjson.Parse(data, h); err != nil {
		return nil, err
	}
	canonical, err := json.Marshal(h)
	if err != nil || !bytes.Equal(data, canonical) || len(h.Archives) < 1 || len(h.Archives) > sqlreview.MaxTrials {
		return nil, fmt.Errorf("invalid handoff envelope")
	}
	switch h.Format {
	case handoffFormat, portableV2Format, legacyHandoffFormat:
	default:
		return nil, fmt.Errorf("unsupported handoff format")
	}
	dir, err := os.MkdirTemp("", "review-verify-")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(dir)
	trials := sqlreview.Trials{}
	for id, item := range h.Archives {
		raw := item.Data
		if len(raw) > maxTrialBytes || evidence.DigestBytes(raw) != item.Digest {
			return nil, fmt.Errorf("oversized or damaged trial %q", id)
		}
		// Never derive paths from the incoming keys.
		file := filepath.Join(dir, fmt.Sprintf("%d.tar.gz", len(trials)))
		if err := os.WriteFile(file, raw, 0600); err != nil {
			return nil, err
		}
		var portable []byte
		if h.Format != legacyHandoffFormat {
			portable = raw
		}
		trial, err := readReview(file, portable)
		if err != nil {
			return nil, fmt.Errorf("trial %q unavailable or invalid: %w", id, err)
		}
		if (trial.Result.Conditions != nil) != (h.Format == handoffFormat) {
			return nil, fmt.Errorf("trial %q: review conditions do not match handoff format", id)
		}
		trials[id] = trial
	}
	if _, err := trials.Verify(h.Batch); err != nil {
		return nil, err
	}
	if h.Status != trials.Status() {
		return nil, fmt.Errorf("handoff verdict differs from verified trials")
	}
	h.digest = evidence.DigestBytes(data)
	return trials, nil
}

func reportHandoff(args []string) error {
	assess := len(args) >= 3 && args[1] == "--assess" &&
		(len(args) == 3 || len(args) == 4 && args[3] == "--json" || len(args) == 6 && args[3] == "--control")
	if !(len(args) == 1 || len(args) == 2 && args[1] == "--input" || len(args) == 3 && args[1] == "--compare" || assess) {
		return fmt.Errorf("usage: %s", handoffUsage)
	}
	var h handoff
	trials, err := loadHandoff(args[0], &h)
	if err != nil {
		return err
	}
	if h.Format == legacyHandoffFormat {
		if assess && len(args) == 6 {
			return fmt.Errorf("negative control comparison requires two portable v3 handoffs")
		}
		fmt.Fprintln(os.Stderr, "Legacy v1 handoff may contain local paths and logs. Inspect before sharing.")
	}
	if assess {
		return assessHandoff(trials, h, args[2], args[3:])
	}
	p, err := trials.Verify(h.Batch)
	if err != nil {
		return err
	}
	if len(args) == 3 {
		local, err := sqlreview.ReadPlan(args[2])
		if err != nil {
			return err
		}
		if err := p.Compare(local); err != nil {
			return fmt.Errorf("Handoff: verified\nComparison: mismatch\nRecorded verdict: %s\nChanged fields by position (recorded step names):\n%w", trials.Status(), err)
		}
		fmt.Printf("Handoff: verified\nDeclarations and SQL: match\nRecorded verdict: %s\n", trials.Status())
		fmt.Println("The verdict uses the author's expectations. Check the observed values against your own rule.")
		return nil
	}
	if len(args) == 2 {
		return writeReplayPlan(os.Stdout, p.Inline())
	}
	return trials.RenderHandoff(os.Stdout, h.Batch)
}

// Keep SQL operators legible and each expectation on its own line. Indentation
// counts toward both the plan and per-scenario limits enforced by ReadPlan.
func writeReplayPlan(w io.Writer, p sqlreview.Plan) error {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	if err := enc.Encode(p); err != nil {
		return err
	}
	if buf.Len() > sqlreview.MaxInput {
		var trials map[string]json.RawMessage
		if err := json.Unmarshal(buf.Bytes(), &trials); err != nil {
			return err
		}
		for _, data := range trials {
			if len(data) > sqlreview.MaxInput || buf.Len() > sqlreview.MaxTrials*sqlreview.MaxInput {
				compact := json.NewEncoder(w)
				compact.SetEscapeHTML(false)
				return compact.Encode(p)
			}
		}
	}
	_, err := buf.WriteTo(w)
	return err
}
