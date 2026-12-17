package warmup

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/r314tive/postgres-experiment-workbench/internal/evidence"
	"github.com/r314tive/postgres-experiment-workbench/internal/runartifact"
)

func recordFixture(t *testing.T) (string, runartifact.Env, record) {
	t.Helper()
	dir := t.TempDir()
	if err := os.Mkdir(filepath.Join(dir, "artifacts"), 0700); err != nil {
		t.Fatal(err)
	}
	p := probePolicy()
	manifest := runartifact.Env{
		"run_id": "warmup", "runtime": "native", "experiment_topology": "single",
		"experiment_spec_id": legacyID, "experiment_spec_digest": evidence.DigestBytes(p.spec(legacyID)),
		"experiment_pg_config": "default", "metrics_enabled": "0", "profile": "smoke", "profile_size": "small",
		"postgres_server_major": "17", "postgres_server_version_num": "170007", "started_at": "2026-03-10T00:00:00Z",
	}
	data := []byte("run_id=warmup\n")
	if err := os.WriteFile(filepath.Join(dir, "manifest.env"), data, 0600); err != nil {
		t.Fatal(err)
	}
	raw, ns := probeSummary(1, 10000)
	measured, measurementNS := probeSummary(2, 20000)
	return dir, manifest, record{
		SchemaVersion: legacySchema, ManifestDigest: evidence.DigestBytes(data), Policy: p, Status: Stable,
		Trace: &Trace{Warmup: []string{raw, raw, raw}, WarmupNS: []int64{ns, ns, ns}, Measurement: measured, MeasurementNS: measurementNS},
	}
}

func writeRecord(t *testing.T, dir string, r record) {
	t.Helper()
	data, err := json.Marshal(r)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, Path), append(data, '\n'), 0600); err != nil {
		t.Fatal(err)
	}
}

func TestWarmupEvidence(t *testing.T) {
	dir, manifest, rec := recordFixture(t)
	writeRecord(t, dir, rec)
	obs, err := Load(dir, manifest)
	if err != nil || obs.Status != Stable || obs.Result == nil || *obs.Result.MeasuredTPS != 20000 {
		t.Fatalf("replay: %+v, %v", obs, err)
	}
	const end = "2026-03-10T00:00:05Z"
	if err := CheckVerdict(dir, manifest, end, 0); err != nil {
		t.Fatal(err)
	}
	for _, stamp := range []string{"invalid", "2026-03-10T00:00:04Z", "2026-03-09T23:59:59Z"} {
		if err := CheckVerdict(dir, manifest, stamp, 0); err == nil {
			t.Errorf("accepted impossible finish %s", stamp)
		}
	}
	if err := CheckVerdict(dir, manifest, end, 1); err == nil {
		t.Fatal("accepted measurement on assertion failure")
	}
	rec.Trace, rec.Status = nil, Failed
	writeRecord(t, dir, rec)
	if err := CheckVerdict(dir, manifest, end, 1); err != nil {
		t.Fatal(err)
	}
	if err := CheckVerdict(dir, manifest, end, 0); err == nil {
		t.Fatal("accepted collector failure as successful diagnostic")
	}
}

func TestWarmupRejectsContradictions(t *testing.T) {
	for name, edit := range map[string]func(*record, runartifact.Env){
		"wrong schema":                    func(r *record, _ runartifact.Env) { r.SchemaVersion += "2" },
		"wrong manifest":                  func(r *record, _ runartifact.Env) { r.ManifestDigest = evidence.DigestBytes(nil) },
		"modified limits":                 func(r *record, _ runartifact.Env) { r.Policy.MaxCVPct = 5 },
		"other decision":                  func(r *record, _ runartifact.Env) { r.Status = Inconclusive },
		"absent trace":                    func(r *record, _ runartifact.Env) { r.Trace = nil },
		"driver failure with measurement": func(r *record, _ runartifact.Env) { r.Status = Failed },
		"truncated":                       func(r *record, _ runartifact.Env) { r.Trace.Warmup[1] = "" },
		"server mismatch":                 func(_ *record, m runartifact.Env) { m["postgres_server_version_num"] = "170008" },
		"other experiment":                func(_ *record, m runartifact.Env) { m["experiment_spec_id"] = "query" },
		"extra workload":                  func(_ *record, m runartifact.Env) { m["background_specs"] = "other" },
	} {
		t.Run(name, func(t *testing.T) {
			dir, m, r := recordFixture(t)
			edit(&r, m)
			writeRecord(t, dir, r)
			if _, err := Load(dir, m); err == nil {
				t.Fatal("accepted inconsistent evidence")
			}
		})
	}
}

func TestWarmupRequiresCanonicalFile(t *testing.T) {
	dir, manifest, rec := recordFixture(t)
	checkInvalid := func() {
		t.Helper()
		if _, err := Load(dir, manifest); err == nil {
			t.Fatal("accepted missing, noncanonical or linked evidence")
		}
	}
	checkInvalid()
	path := filepath.Join(dir, Path)
	data, err := json.Marshal(rec)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, append(data, '\n', '\n'), 0600); err != nil {
		t.Fatal(err)
	}
	checkInvalid()
	writeRecord(t, dir, rec)
	if err := os.Rename(path, path+".moved"); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(path+".moved", path); err != nil {
		t.Fatal(err)
	}
	checkInvalid()
}
