package warmup

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"

	"github.com/r314tive/postgres-experiment-workbench/internal/evidence"
	"github.com/r314tive/postgres-experiment-workbench/internal/hostseries"
	"github.com/r314tive/postgres-experiment-workbench/internal/runartifact"
	"github.com/r314tive/postgres-experiment-workbench/internal/strictjson"
)

const (
	ID           = "pgworkbench-warmup-v2"
	HostID       = "pgworkbench-warmup-v3"
	legacyID     = "pgworkbench-warmup-v1"
	InputFile    = "warmup-policy.json"
	Path         = "artifacts/warmup.json"
	Schema       = "pgworkbench.warmup/v2"
	hostSchema   = "pgworkbench.warmup/v3"
	legacySchema = "pgworkbench.warmup/v1"
	Failed       = "failed"
)

func IsID(id string) bool { return id == ID || id == legacyID || id == HostID }

// The whole policy is bound before startup. Only a digest is passed
// through the experiment shell; the workload is fixed by the protocol.
func (p Policy) Spec() []byte {
	return p.spec(ID)
}

func (p Policy) HostSpec() []byte {
	return p.spec(HostID)
}

func (p Policy) spec(id string) []byte {
	data, _ := json.Marshal(p)
	name := "Warmup diagnostic with dataset checks"
	switch id {
	case legacyID:
		name = "Warmup diagnostic"
	case HostID:
		name = "Warmup diagnostic with dataset checks and macOS host series"
	}
	return []byte(`EXPERIMENT_NAME="` + name + `"
EXPERIMENT_TOPOLOGY=single
EXPERIMENT_PG_CONFIG=default
EXPERIMENT_PROFILE=smoke
EXPERIMENT_PROFILE_SIZE=small
EXPERIMENT_PROFILE_SETUP=0
EXPERIMENT_PROFILE_RUN=0
EXPERIMENT_METRICS=0
EXPERIMENT_SNAPSHOT=0
EXPERIMENT_TRUSTED_SHELL=1
EXPERIMENT_ASSERT_SHELL='"$PGWORKBENCH_BIN" __warmup_probe ` + evidence.DigestBytes(data) + "'\n")
}

// Raw summaries are authoritative. No cached window, rate or decision can
// survive verification without replaying the original ordered observations.
type record struct {
	SchemaVersion  string        `json:"schema_version"`
	ManifestDigest string        `json:"manifest_digest"`
	Policy         Policy        `json:"policy"`
	Status         string        `json:"status"`
	Trace          *Trace        `json:"trace,omitempty"`
	Journal        *[]Checkpoint `json:"journal,omitempty"`
	Host           *hostEvidence `json:"host,omitempty"`
}

type Observation struct {
	Policy       Policy              `json:"policy"`
	Status       string              `json:"status"`
	Result       *Result             `json:"result,omitempty"`
	Dataset      *Dataset            `json:"dataset,omitempty"`
	Host         *hostseries.Summary `json:"host,omitempty"`
	HostBookends *HostBookends       `json:"host_bookends,omitempty"`
	elapsed      time.Duration
}

// Probe is an assertion hook in a private, supervised run. A failed
// collector never turns into a valid "did not stabilize" decision.
func Probe(root, digest string) error {
	target, err := supervisedTarget(root)
	if err != nil {
		return err
	}
	dir := filepath.Join(root, "runs", "warmup")
	artifacts := filepath.Join(dir, "artifacts")
	if real, err := filepath.EvalSymlinks(artifacts); err != nil || real != artifacts {
		return fmt.Errorf("warmup requires its own supervised run directory")
	}
	data, err := strictjson.ReadFile(filepath.Join(root, InputFile), 4096)
	if err != nil {
		return err
	}
	var p Policy
	if err := strictjson.ParseRequired(data, &p); err != nil {
		return err
	}
	if err := p.Validate(); err != nil {
		return err
	}
	id := os.Getenv("EXPERIMENT_SPEC_ID")
	if id == HostID && runtime.GOOS != "darwin" {
		return fmt.Errorf("host series collection is available only on macOS")
	}
	if evidence.DigestBytes(data) != digest || evidence.DigestBytes(p.spec(id)) != os.Getenv("EXPERIMENT_SPEC_SHA256") {
		return fmt.Errorf("warmup input does not match the execution spec")
	}
	manifestDigest, err := evidence.DigestFile(filepath.Join(dir, "manifest.env"))
	if err != nil {
		return err
	}
	entry := record{SchemaVersion: Schema, ManifestDigest: manifestDigest, Policy: p, Status: Failed}
	journal := make([]Checkpoint, 0, 3)
	entry.Journal = &journal
	var host *hostEvidence
	if id == HostID {
		entry.SchemaVersion, host = hostSchema, &hostEvidence{}
	}
	trace, runErr := target.collect(p, &journal, host)
	if runErr == nil {
		result, err := Replay(p, trace)
		if err != nil {
			return err
		}
		if host != nil {
			_, err = verifyHost(*host, journal, trace)
			if err != nil {
				runErr = err
			}
		}
		if runErr == nil {
			entry.Status, entry.Trace, entry.Host = result.Decision.Status, &trace, host
		}
	}
	f, err := os.OpenFile(filepath.Join(dir, Path), os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return err
	}
	encodeErr := json.NewEncoder(f).Encode(entry)
	closeErr := f.Close()
	if encodeErr != nil {
		return encodeErr
	}
	if closeErr != nil {
		return closeErr
	}
	return runErr
}

func Load(dir string, manifest runartifact.Env) (Observation, error) {
	if info, err := os.Lstat(filepath.Join(dir, "artifacts")); err != nil || !info.IsDir() {
		return Observation{}, fmt.Errorf("expected a real warmup artifacts directory")
	}
	data, err := strictjson.ReadFile(filepath.Join(dir, Path), 1<<20)
	if err != nil {
		return Observation{}, err
	}
	var rec record
	if err := strictjson.ParseRequired(data, &rec); err != nil {
		return Observation{}, err
	}
	canonical, err := json.Marshal(rec)
	if err != nil || !bytes.Equal(append(canonical, '\n'), data) {
		return Observation{}, fmt.Errorf("noncanonical or unsupported warmup record")
	}
	actual, err := evidence.DigestFile(filepath.Join(dir, "manifest.env"))
	if err != nil || actual != rec.ManifestDigest {
		return Observation{}, fmt.Errorf("warmup record belongs to a different manifest")
	}
	return rec.replay(manifest)
}

func (rec record) replay(manifest runartifact.Env) (Observation, error) {
	if err := rec.Policy.Validate(); err != nil {
		return Observation{}, err
	}
	id := manifest["experiment_spec_id"]
	if !(id == ID && rec.SchemaVersion == Schema && rec.Journal != nil && rec.Host == nil ||
		id == legacyID && rec.SchemaVersion == legacySchema && rec.Journal == nil && rec.Host == nil ||
		id == HostID && rec.SchemaVersion == hostSchema && rec.Journal != nil && (rec.Status != Failed) == (rec.Host != nil)) {
		return Observation{}, fmt.Errorf("warmup schema and dataset journal do not match experiment version")
	}
	if manifest["run_id"] != "warmup" || manifest["runtime"] != "native" || manifest["experiment_topology"] != "single" ||
		manifest["experiment_spec_digest"] != evidence.DigestBytes(rec.Policy.spec(id)) ||
		manifest["experiment_pg_config"] != "default" || manifest["metrics_enabled"] != "0" || manifest["source_spec_kind"] != "" ||
		manifest["profile"] != "smoke" || manifest["profile_size"] != "small" || manifest["dataset_spec"] != "" ||
		manifest["workload_spec"] != "" || manifest["background_specs"] != "" {
		return Observation{}, fmt.Errorf("warmup policy or runtime does not match the experiment")
	}
	obs := Observation{Policy: rec.Policy, Status: rec.Status}
	if rec.Status != Failed {
		if rec.Trace == nil {
			return Observation{}, fmt.Errorf("missing warmup trace")
		}
		result, err := Replay(rec.Policy, *rec.Trace)
		if err != nil {
			return Observation{}, err
		}
		if result.Decision.Status != rec.Status {
			return Observation{}, fmt.Errorf("warmup decision disagrees with raw probes")
		}
		version, _, _ := strings.Cut(result.ServerVersion, " ")
		major, minor, _ := strings.Cut(version, ".")
		patch, err := strconv.Atoi(minor)
		if err != nil || patch < 0 || patch > 9999 || major != manifest["postgres_server_major"] || fmt.Sprintf("%s%04d", major, patch) != manifest["postgres_server_version_num"] {
			return Observation{}, fmt.Errorf("warmup server version disagrees with runtime fingerprint")
		}
		obs.Result = &result
	} else if rec.Trace != nil {
		return Observation{}, fmt.Errorf("failed warmup must not publish a trace")
	}
	if rec.Journal != nil {
		var err error
		obs.Dataset, err = checkJournal(*rec.Journal, rec.Status, rec.Trace)
		if err != nil {
			return Observation{}, err
		}
		if n := len(*rec.Journal); n > 0 {
			obs.elapsed = time.Duration((*rec.Journal)[n-1].ElapsedNS)
		}
	} else if rec.Trace != nil {
		obs.elapsed = time.Duration(rec.Trace.MeasurementNS)
		for _, ns := range rec.Trace.WarmupNS {
			obs.elapsed += time.Duration(ns)
		}
	}
	if rec.Host != nil {
		summary, err := verifyHost(*rec.Host, *rec.Journal, *rec.Trace)
		if err != nil {
			return Observation{}, err
		}
		obs.Host = &summary
		obs.HostBookends = &rec.Host.Bookends
		obs.elapsed = time.Duration(rec.Host.Bookends.After.FinishedNS)
	}
	return obs, nil
}

// The verdict timestamps are recorded only to seconds. Even with that
// rounding, a trace cannot run longer than the enclosing experiment.
func CheckVerdict(dir string, manifest runartifact.Env, finished string, assertExit int) error {
	obs, err := Load(dir, manifest)
	if err != nil {
		return err
	}
	if (obs.Status == Failed) != (assertExit != 0) {
		return fmt.Errorf("warmup evidence disagrees with assertion verdict")
	}
	if obs.elapsed == 0 {
		return nil
	}
	started, err := time.Parse(time.RFC3339, manifest["started_at"])
	end, endErr := time.Parse(time.RFC3339, finished)
	if err != nil || endErr != nil || end.Sub(started) < obs.elapsed-time.Second {
		return fmt.Errorf("warmup does not fit the experiment timeline")
	}
	return nil
}
