package main

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"time"

	"github.com/r314tive/postgres-experiment-workbench/internal/evidence"
	"github.com/r314tive/postgres-experiment-workbench/internal/evidencearchive"
	"github.com/r314tive/postgres-experiment-workbench/internal/runartifact"
	"github.com/r314tive/postgres-experiment-workbench/internal/runbundle"
	"github.com/r314tive/postgres-experiment-workbench/internal/runstate"
	"github.com/r314tive/postgres-experiment-workbench/internal/runverify"
	"github.com/r314tive/postgres-experiment-workbench/internal/sqlreview"
	"github.com/r314tive/postgres-experiment-workbench/internal/strictjson"
)

// Project only verified evidence. Never copy free-form process output, host
// paths or the pack ID (pack init derives it from the caller's directory).
func portableReview(path string) ([]byte, string, error) {
	var data []byte
	var status string
	err := evidencearchive.Verify(path, func(dir string) error {
		checked, err := runverify.VerifyBundle(filepath.Dir(dir), dir)
		if err != nil {
			return err
		}
		if !checked.Valid() || checked.Verdict == nil {
			return fmt.Errorf("invalid source review bundle")
		}
		m, err := runartifact.LoadOptionalEnv(filepath.Join(dir, "manifest.env"))
		if err != nil {
			return err
		}
		r, err := sqlreview.Load(dir)
		if err != nil {
			return err
		}
		stage, err := os.MkdirTemp("", "review-share-")
		if err != nil {
			return err
		}
		defer os.RemoveAll(stage)
		dest := filepath.Join(stage, "review")
		if err := writeProjection(dest, m, *checked.Verdict, r); err != nil {
			return err
		}
		file := filepath.Join(stage, "portable.tar.gz")
		if _, err := runbundle.Create(stage, dest, file); err != nil {
			return err
		}
		status = checked.Verdict.Status
		data, err = strictjson.ReadFile(file, maxTrialBytes)
		return err
	})
	return data, status, err
}

var numericVersion = regexp.MustCompile(`^[0-9]+\.[0-9]+\.[0-9]+$`)
var serverNumber = regexp.MustCompile(`^[0-9]{6}$`)

func handoffPlatform(osName, arch string) bool {
	return osName == "darwin" && (arch == "arm64" || arch == "amd64")
}

func writeProjection(dir string, m runartifact.Env, v runstate.Verdict, r sqlreview.Result) error {
	if v.RunID != "review" || v.ExperimentSpecID != sqlreview.ID || r.Input.TrialBinding == "" || m["runtime"] != "native" ||
		!handoffPlatform(m["runtime_os"], m["runtime_arch"]) || !serverNumber.MatchString(m["postgres_server_version_num"]) ||
		m["postgres_server_major"] != m["postgres_server_version_num"][:2] || !evidence.IsDigest(m["pack_digest"]) || !evidence.IsDigest(m["execution_parameters_digest"]) {
		return fmt.Errorf("unsupported review provenance")
	}
	for _, stamp := range []string{v.StartedAt, v.FinishedAt, m["runtime_fingerprint_observed_at"]} {
		if _, err := time.Parse(time.RFC3339, stamp); err != nil {
			return fmt.Errorf("invalid review timestamp")
		}
	}
	// Pre-release/build labels can contain private text. Keep the original
	// digest and commit, not arbitrary local labels.
	version := func(s string) string {
		if numericVersion.MatchString(s) {
			return s
		}
		return "unverified"
	}
	const ref = "experiments/" + sqlreview.ID + ".env"
	manifest := runstate.Manifest{
		RunID: "review", StartedAt: v.StartedAt, ExperimentSpec: ref, ExperimentSpecRef: ref, ExperimentSpecID: sqlreview.ID, ExperimentSpecDigest: v.ExperimentSpecDigest,
		ExecutionParametersDigest: m["execution_parameters_digest"], Runtime: "native", EngineVersion: version(m["engine_version"]), EngineCommit: m["engine_commit"],
		PackID: "portable-review", PackVersion: version(m["pack_version"]), PackDigest: m["pack_digest"],
		RuntimeFingerprintStatus: "observed", RuntimeFingerprintTarget: "primary", RuntimeOS: "darwin", RuntimeArch: m["runtime_arch"],
		PostgresServerVersionNum: m["postgres_server_version_num"], PostgresServerMajor: m["postgres_server_major"], RuntimeFingerprintAt: m["runtime_fingerprint_observed_at"],
		ExperimentName: "SQL change review", ExperimentTopology: "single", ExperimentPGConfig: "default", Profile: "smoke", ProfileSize: "small", MetricsEnabled: "0",
	}
	// Do not turn an unexpected runtime/profile into a normal-looking one.
	source := manifest
	source.PackID = m["pack_id"]
	source.PackVersion = m["pack_version"]
	source.EngineVersion = m["engine_version"]
	if source.Identity().Digest() != v.ExperimentIdentityDigest {
		return fmt.Errorf("unexpected review execution identity")
	}
	if err := runstate.WriteManifest(dir, manifest); err != nil {
		return err
	}
	v.ExperimentIdentityDigest = manifest.Identity().Digest()
	v.Message = "SQL review " + v.Status
	if err := runstate.WriteVerdict(dir, v); err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Join(dir, "artifacts", "provenance"), 0700); err != nil {
		return err
	}
	data, err := json.Marshal(r)
	if err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(dir, sqlreview.Path), data, 0600); err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(dir, "artifacts", "provenance", "experiment-spec.env"), r.Input.Spec(), 0600)
}

// In addition to normal bundle verification require the v2 projection to
// be a fixed point: no extra logs, hidden env comments or free-form messages.
func checkPortableReview(raw []byte, m runartifact.Env, v runstate.Verdict, r sqlreview.Result) error {
	stage, err := os.MkdirTemp("", "review-check-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(stage)
	dir := filepath.Join(stage, "review")
	if err := writeProjection(dir, m, v, r); err != nil {
		return err
	}
	// Rebuild the closed inventory, including tar headers and compression.
	// This also rejects extra data hidden outside the verified files.
	bundle, err := runbundle.Create(stage, dir, filepath.Join(stage, "canonical.tar.gz"))
	if err != nil {
		return err
	}
	if bundle.Digest != evidence.DigestBytes(raw) {
		return fmt.Errorf("noncanonical portable review archive")
	}
	return nil
}
