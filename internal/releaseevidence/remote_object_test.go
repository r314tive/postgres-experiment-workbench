package releaseevidence

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/r314tive/postgres-experiment-workbench/internal/schemavalidation"
)

func remoteObjectFixture(t *testing.T) (RemoteObjectOptions, []byte, []byte) {
	t.Helper()
	dir := t.TempDir()
	initial, _, index := writeAttachIndex(t, dir, true)
	recordFile, content, _ := writeExternalDriverRecord(t, dir, externalDriverRecordFixture(index.Candidate), true)
	attached := filepath.Join(dir, "index-r1.json")
	_, err := AttachGate(GateAttachOptions{IndexPath: initial, Gate: "draft_external_drivers", EvidenceFile: recordFile, EvidenceRef: "https://evidence.example.test/releases/drivers.json", Output: attached})
	if err != nil {
		t.Fatal(err)
	}
	return RemoteObjectOptions{IndexPath: attached, Gate: "draft_external_drivers", AllowedOrigin: "https://evidence.example.test", Output: filepath.Join(dir, "observation.json")}, mustRead(t, attached), content
}

func captureRemoteObjectFixture(t *testing.T) (RemoteObjectOptions, RemoteObjectCaptureResult, []byte) {
	t.Helper()
	options, indexBytes, record := remoteObjectFixture(t)
	calls := 0
	fetch := func(_ context.Context, ref, origin string) ([]byte, error) {
		calls++
		if ref != "https://evidence.example.test/releases/drivers.json" || origin != options.AllowedOrigin {
			t.Fatalf("unexpected fetch target %q %q", ref, origin)
		}
		return record, nil
	}
	now := func() time.Time { return time.Date(2026, 9, 9, 12, 0, 0, 0, time.UTC) }
	result, err := captureRemoteObject(context.Background(), options, fetch, now, publishRemoteObjectAt)
	if err != nil {
		t.Fatal(err)
	}
	if calls != 1 || !result.RemoteBytesChecked || !result.Verification.Valid || result.Verification.RemoteRechecked || result.Verification.Assurance != remoteObjectAssurance() || result.Verification.IndexVerification.Decision != DecisionNoGo || result.Verification.IndexVerification.AuthorizationEligible {
		t.Fatalf("capture assurance: %+v calls=%d", result, calls)
	}
	if !bytes.Equal(indexBytes, mustRead(t, options.IndexPath)) {
		t.Fatal("capture changed index")
	}
	content := mustRead(t, options.Output)
	if digestExactBytes(content) != result.Digest {
		t.Fatal("wrong output digest")
	}
	return options, result, content
}

func TestRemoteObjectCaptureSchemaAndRelocation(t *testing.T) {
	options, result, content := captureRemoteObjectFixture(t)
	registry, err := schemavalidation.CompileDir(filepath.Join("..", "..", "schemas"))
	if err != nil {
		t.Fatal(err)
	}
	if err := registry.ValidateJSON("release-remote-object.schema.json", content); err != nil {
		t.Fatal(err)
	}
	relocated := filepath.Join(t.TempDir(), "portable.json")
	if err := os.WriteFile(relocated, content, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(relocated, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(options.IndexPath); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(options.Output); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", "")
	checked, err := VerifyRemoteObjectFile(relocated)
	if err != nil || !reflect.DeepEqual(checked, result.Verification) {
		t.Fatalf("relocation changed outcome %+v %v", checked, err)
	}
	if bytes.Contains(content, []byte(filepath.Dir(options.Output))) {
		t.Fatal("host local path persisted")
	}
}

func TestRemoteObjectTamperAndNoAssuranceUpgrade(t *testing.T) {
	_, _, content := captureRemoteObjectFixture(t)
	for name, mutate := range map[string]func(*RemoteObject){
		"candidate": func(o *RemoteObject) {
			b, _ := decodeRemoteObjectBytes(o.Index, maxIndexBytes)
			i, _ := Parse(b)
			i.Candidate.GitCommit = strings.Repeat("b", 40)
			b, _ = json.Marshal(i)
			o.Index = remoteObjectBytes(b)
		},
		"gate":                  func(o *RemoteObject) { o.Gate = "publication" },
		"schema":                func(o *RemoteObject) { o.SchemaVersion = "pgworkbench.release-remote-object/v2" },
		"record digest":         func(o *RemoteObject) { o.Record.Digest = "sha256:" + strings.Repeat("f", 64) },
		"record bytes rehashed": func(o *RemoteObject) { o.Record = remoteObjectBytes([]byte("{}")) },
		"source":                func(o *RemoteObject) { o.Source.Ref = "https://evidence.example.test/elsewhere.json" },
		"origin":                func(o *RemoteObject) { o.Source.AllowedOrigin = "https://other.example.test" },
		"timestamp":             func(o *RemoteObject) { o.ObservedAt = "2020-01-01T00:00:00Z" },
		"producer":              func(o *RemoteObject) { o.Assurance.ProducerAuthenticity = "verified" },
		"retention":             func(o *RemoteObject) { o.Assurance.RemoteRetention = "verified" },
		"authorization":         func(o *RemoteObject) { o.Assurance.AuthorizationEligible = true },
		"nested":                func(o *RemoteObject) { o.Assurance.NestedEvidence = "verified" },
		"base64 newlines":       func(o *RemoteObject) { o.Index.Base64 += "\n" },
		"size":                  func(o *RemoteObject) { o.Record.Size++ },
	} {
		t.Run(name, func(t *testing.T) {
			var object RemoteObject
			if err := json.Unmarshal(content, &object); err != nil {
				t.Fatal(err)
			}
			mutate(&object)
			changed, _ := json.Marshal(object)
			if v, err := VerifyRemoteObjectBytes(changed); err == nil || v.Valid {
				t.Fatalf("accepted tamper: %+v %v", v, err)
			}
		})
	}
	// A rehashed timestamp assertion can be locally consistent, but it is not
	// proof of when/where bytes were fetched, let alone producer or retention.
	var object RemoteObject
	_ = json.Unmarshal(content, &object)
	object.ObservedAt = "2027-01-01T00:00:00Z"
	changed, _ := json.Marshal(object)
	v, err := VerifyRemoteObjectBytes(changed)
	if err != nil || !v.Valid || v.RemoteRechecked || v.Assurance.AuthorizationEligible || v.IndexVerification.Decision != DecisionNoGo {
		t.Fatalf("unsigned observation boundary: %+v %v", v, err)
	}
}

func TestRemoteObjectStrictJSONAndSchema(t *testing.T) {
	_, _, content := captureRemoteObjectFixture(t)
	registry, err := schemavalidation.CompileDir(filepath.Join("..", "..", "schemas"))
	if err != nil {
		t.Fatal(err)
	}
	var original map[string]any
	_ = json.Unmarshal(content, &original)
	for _, key := range []string{"schema_version", "artifact_type", "gate", "observed_at", "source", "index", "record", "assurance"} {
		t.Run("missing "+key, func(t *testing.T) {
			var object map[string]any
			_ = json.Unmarshal(content, &object)
			delete(object, key)
			b, _ := json.Marshal(object)
			if _, err := VerifyRemoteObjectBytes(b); err == nil {
				t.Fatal("missing accepted")
			}
			if err := registry.ValidateJSON("release-remote-object.schema.json", b); err == nil {
				t.Fatal("schema accepted missing")
			}
		})
	}
	for _, b := range [][]byte{append(append([]byte(nil), content...), []byte(" {}")...), bytes.Replace(content, []byte(`"gate":`), []byte(`"gate":"publication","gate":`), 1), bytes.Replace(content, []byte(`"authorization_eligible": false`), []byte(`"authorization_eligible": null`), 1), bytes.Replace(content, []byte(`"artifact_type":`), []byte(`"unexpected":true,"artifact_type":`), 1)} {
		if _, err := VerifyRemoteObjectBytes(b); err == nil {
			t.Fatal("ambiguous JSON accepted")
		}
	}
}

func TestRemoteObjectCaptureFailuresDoNotPublishOrFetchOnBadInput(t *testing.T) {
	for _, name := range []string{"bad origin", "open gate", "existing output", "fetch failure", "wrong fetched bytes", "context canceled", "publish failure", "committed failure"} {
		t.Run(name, func(t *testing.T) {
			options, _, record := remoteObjectFixture(t)
			calls := 0
			ctx := context.Background()
			fetch := func(context.Context, string, string) ([]byte, error) {
				calls++
				if name == "fetch failure" {
					return nil, errors.New("offline")
				}
				if name == "wrong fetched bytes" {
					return []byte("{}"), nil
				}
				return record, nil
			}
			publish := publishRemoteObjectAt
			switch name {
			case "bad origin":
				options.AllowedOrigin = "http://evidence.example.test"
			case "open gate":
				options.Gate = "publication"
			case "existing output":
				if err := os.WriteFile(options.Output, []byte("sentinel"), 0o644); err != nil {
					t.Fatal(err)
				}
			case "context canceled":
				var cancel context.CancelFunc
				ctx, cancel = context.WithCancel(ctx)
				cancel()
			case "publish failure":
				publish = func(*os.File, string, string, []byte) error { return errors.New("write failed") }
			case "committed failure":
				publish = func(*os.File, string, string, []byte) error {
					return &RemoteObjectCommittedError{Output: options.Output, Digest: testDigest(), Err: errors.New("sync failed")}
				}
			}
			result, err := captureRemoteObject(ctx, options, fetch, time.Now, publish)
			if err == nil || result.RemoteBytesChecked || result.Verification.Valid {
				t.Fatalf("failure leaked success: %+v %v", result, err)
			}
			if (name == "bad origin" || name == "open gate" || name == "existing output") && calls != 0 {
				t.Fatal("fetched despite invalid input")
			}
			if name == "existing output" {
				if string(mustRead(t, options.Output)) != "sentinel" {
					t.Fatal("overwrote existing output")
				}
			} else if _, err := os.Lstat(options.Output); !os.IsNotExist(err) {
				t.Fatalf("unexpected output %v", err)
			}
		})
	}
}

func TestRemoteObjectRejectsLinksAndModeDrift(t *testing.T) {
	options, _, _ := captureRemoteObjectFixture(t)
	alias := filepath.Join(t.TempDir(), "alias.json")
	if err := os.Symlink(options.Output, alias); err != nil {
		t.Fatal(err)
	}
	if _, err := VerifyRemoteObjectFile(alias); err == nil {
		t.Fatal("accepted symlink")
	}
	if err := os.Remove(alias); err != nil {
		t.Fatal(err)
	}
	if err := os.Link(options.Output, alias); err != nil {
		t.Fatal(err)
	}
	if _, err := VerifyRemoteObjectFile(options.Output); err == nil {
		t.Fatal("accepted hardlink")
	}
	if err := os.Remove(alias); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(options.Output, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := VerifyRemoteObjectFile(options.Output); err == nil {
		t.Fatal("accepted mode drift")
	}
}

func TestRemoteObjectRejectsExcessiveJSONDepth(t *testing.T) {
	deep := []byte(strings.Repeat("[", 10001) + "0" + strings.Repeat("]", 10001))
	if _, err := VerifyRemoteObjectBytes(deep); err == nil {
		t.Fatal("accepted excessive outer depth")
	}
	_, _, content := captureRemoteObjectFixture(t)
	var object RemoteObject
	if err := json.Unmarshal(content, &object); err != nil {
		t.Fatal(err)
	}
	object.Index = remoteObjectBytes(deep)
	encoded, err := json.Marshal(object)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := VerifyRemoteObjectBytes(encoded); err == nil {
		t.Fatal("accepted excessive embedded index depth")
	}
	options, indexBytes, _ := remoteObjectFixture(t)
	index, err := Parse(indexBytes)
	if err != nil {
		t.Fatal(err)
	}
	index.Gates.DraftExternalDrivers.Evidence.Digest = digestExactBytes(deep)
	if _, err := verifyRemoteObjectRecord(index, options.Gate, deep); err == nil {
		t.Fatal("accepted excessive remote record depth")
	}
	if err := os.WriteFile(options.IndexPath, deep, 0o644); err != nil {
		t.Fatal(err)
	}
	fetched := false
	_, err = captureRemoteObject(context.Background(), options, func(context.Context, string, string) ([]byte, error) { fetched = true; return nil, nil }, time.Now, publishRemoteObjectAt)
	if err == nil || fetched {
		t.Fatal("excessively deep input index reached network capture")
	}
}
