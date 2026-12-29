package releaseevidence

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

func TestRemoteObjectIndependentAllTypedGateFamilies(t *testing.T) {
	dir := t.TempDir()
	index, draft := releaseAssetAttachFixture(t, releaseQualificationDraft)
	public := releaseAssetRecordFixture(t, index.Candidate, releaseQualificationPublished)
	indexPath := filepath.Join(dir, "index-r0.json")
	writeIndex(t, indexPath, index)
	first := aggregateRecordFixture(t, index.Candidate, 1, draft, nil)
	firstBytes := marshalRecord(t, first, true)
	firstDigest := digestExactBytes(firstBytes)
	pilotA := validAdoptionPilot(index.Candidate, "independent-pilot-a", false)
	pilotB := validAdoptionPilot(index.Candidate, "independent-pilot-b", true)
	cases := []struct {
		gate   string
		record any
	}{
		{"source_compatibility", compatibilityRecordFixture(t, index.Candidate, "source", draft)},
		{"aggregate_attempt_1", first},
		{"aggregate_attempt_2", aggregateRecordFixture(t, index.Candidate, 2, draft, &firstDigest)},
		{"draft_asset_verification", draft},
		{"draft_compatibility_7_cells", compatibilityRecordFixture(t, index.Candidate, releaseQualificationDraft, draft)},
		{"draft_external_drivers", externalDriverRecordFixture(index.Candidate)},
		{"publication", releasePublicationRecordFixture(public)},
		{"public_asset_verification", public},
		{"published_compatibility_7_cells", compatibilityRecordFixture(t, index.Candidate, releaseQualificationPublished, public)},
		{"critical_finding_review", validCriticalFindingReview(index.Candidate)},
		{"adoption_pilot_1", pilotA},
		{"adoption_pilot_2", pilotB},
		{"independent_authoring_reproduction", validReviewedPilot(index.Candidate, pilotB.Participant.Identifier, pilotA.Participant.Identifier)},
	}
	for n, item := range cases {
		recordFile, recordBytes := writeTypedRecord(t, dir, item.gate+".json", item.record)
		next := filepath.Join(dir, fmt.Sprintf("index-r%d.json", n+1))
		_, err := AttachGate(GateAttachOptions{IndexPath: indexPath, Gate: item.gate, EvidenceFile: recordFile, EvidenceRef: "https://evidence.example.test/records/" + item.gate + ".json", Output: next})
		if err != nil {
			t.Fatalf("attach %s: %v", item.gate, err)
		}
		indexPath = next
		t.Run(item.gate, func(t *testing.T) {
			object := independentRemoteObject(t, mustRead(t, indexPath), item.gate, recordBytes)
			checked, err := VerifyRemoteObjectBytes(marshalRecord(t, object, true))
			if err != nil || !checked.Valid || checked.GateStatus != GateStatusPassed || checked.Gate != item.gate || checked.Candidate != index.Candidate {
				t.Fatalf("typed replay: %+v, %v", checked, err)
			}
			if checked.RemoteRechecked || checked.Assurance != remoteObjectAssurance() || checked.IndexVerification.AuthorizationEligible || checked.IndexVerification.Decision != DecisionNoGo {
				t.Fatalf("typed record escalated assurance: %+v", checked)
			}
		})
	}
	// Replay early records against the final index as well, including an
	// attempt-one aggregate after attempt two and pilot A after pilot B.
	for _, item := range cases {
		object := independentRemoteObject(t, mustRead(t, indexPath), item.gate, mustRead(t, filepath.Join(dir, item.gate+".json")))
		if _, err := VerifyRemoteObjectBytes(marshalRecord(t, object, true)); err != nil {
			t.Fatalf("final-index replay %s: %v", item.gate, err)
		}
	}
}

func TestRemoteObjectIndependentFailedRecordAndDependencyReplay(t *testing.T) {
	for _, kind := range []string{"review", "pilot"} {
		t.Run(kind, func(t *testing.T) {
			dir := t.TempDir()
			initial, _, index := writeAttachIndex(t, dir, true)
			var record any
			gate := "critical_finding_review"
			if kind == "review" {
				r := validCriticalFindingReview(index.Candidate)
				r.Decision.Status = DecisionNoGo
				record = r
			} else {
				gate = "adoption_pilot_1"
				r := validAdoptionPilot(index.Candidate, "failed-pilot", false)
				r.Result.Status = GateStatusFailed
				record = r
			}
			path, content := writeTypedRecord(t, dir, "record.json", record)
			attached := filepath.Join(dir, "index-r1.json")
			if _, err := AttachGate(GateAttachOptions{IndexPath: initial, Gate: gate, EvidenceFile: path, EvidenceRef: "https://evidence.example.test/failed.json", Output: attached}); err != nil {
				t.Fatal(err)
			}
			object := independentRemoteObject(t, mustRead(t, attached), gate, content)
			checked, err := VerifyRemoteObjectBytes(marshalRecord(t, object, false))
			if err != nil || !checked.Valid || checked.GateStatus != GateStatusFailed || checked.IndexVerification.Decision != DecisionNoGo {
				t.Fatalf("failed outcome replay: %+v %v", checked, err)
			}
		})
	}

	index, asset := releaseAssetAttachFixture(t, releaseQualificationDraft)
	first := aggregateRecordFixture(t, index.Candidate, 1, asset, nil)
	firstBytes := marshalRecord(t, first, true)
	firstDigest := digestExactBytes(firstBytes)
	second := aggregateRecordFixture(t, index.Candidate, 2, asset, &firstDigest)
	secondBytes := marshalRecord(t, second, true)
	for _, item := range []struct {
		name    string
		content []byte
	}{
		{"aggregate_attempt_1", firstBytes},
		{"aggregate_attempt_2", secondBytes},
	} {
		header, err := inspectArtifactHeader(item.content)
		if err != nil {
			t.Fatal(err)
		}
		derived, err := adaptGateRecord(item.content, header, index, item.name)
		if err != nil {
			t.Fatal(err)
		}
		gate, _ := gatePointer(&index.Gates, item.name)
		*gate = Gate{Status: derived.Status, Evidence: &Evidence{Ref: "https://evidence.example.test/" + item.name + ".json", Digest: digestExactBytes(item.content), CapturedAt: derived.CapturedAt, RunID: derived.RunID, RunAttempt: derived.RunAttempt, Record: &EvidenceRecord{SchemaVersion: derived.SchemaVersion, ArtifactType: derived.ArtifactType, Adapter: derived.Adapter}, Assurance: &EvidenceAssurance{Durability: EvidenceDurabilityAsserted, Authenticity: EvidenceAuthenticityUnverified}}}
	}
	object := independentRemoteObject(t, marshalRecord(t, index, true), "aggregate_attempt_2", secondBytes)
	if _, err := VerifyRemoteObjectBytes(marshalRecord(t, object, true)); err != nil {
		t.Fatalf("valid dependent aggregate: %v", err)
	}
	index.Gates.AggregateAttempt1.Evidence.Digest = "sha256:" + strings.Repeat("b", 64)
	object.Index = remoteObjectBytes(marshalRecord(t, index, true))
	if _, err := VerifyRemoteObjectBytes(marshalRecord(t, object, true)); err == nil {
		t.Fatal("attempt two survived a changed attached attempt-one digest")
	}
}

func TestRemoteObjectIndependentMaximumExactBytesAndCanonicalEncoding(t *testing.T) {
	_, indexBytes, recordBytes := remoteObjectFixture(t)
	index, err := Parse(indexBytes)
	if err != nil {
		t.Fatal(err)
	}
	// JSON whitespace is significant to byte identity but not record semantics.
	// Exercise both maximum embedded sizes together inside the outer bound.
	recordBytes = append(recordBytes, bytes.Repeat([]byte(" "), maxGateRecordBytes-len(recordBytes))...)
	index.Gates.DraftExternalDrivers.Evidence.Digest = digestExactBytes(recordBytes)
	indexBytes = marshalRecord(t, index, true)
	indexBytes = append(indexBytes, bytes.Repeat([]byte("\n"), maxIndexBytes-len(indexBytes))...)
	object := independentRemoteObject(t, indexBytes, "draft_external_drivers", recordBytes)
	content := marshalRecord(t, object, true)
	if len(content) >= maxRemoteObjectBytes {
		t.Fatalf("combined legal inputs exceed outer cap: %d", len(content))
	}
	if checked, err := VerifyRemoteObjectBytes(content); err != nil || !checked.Valid {
		t.Fatalf("maximum exact envelope: %+v %v", checked, err)
	}
	for _, part := range []RemoteObjectBytes{object.Index, object.Record} {
		decoded, err := base64.StdEncoding.DecodeString(part.Base64)
		if err != nil || int64(len(decoded)) != part.Size || digestExactBytes(decoded) != part.Digest {
			t.Fatalf("independent exact byte check: %v", err)
		}
	}
	for name, mutate := range map[string]func(*RemoteObject){
		"index over maximum":     func(o *RemoteObject) { o.Index = remoteObjectBytes(append(indexBytes, '\n')) },
		"record over maximum":    func(o *RemoteObject) { o.Record = remoteObjectBytes(append(recordBytes, ' ')) },
		"record carriage return": func(o *RemoteObject) { o.Record.Base64 = o.Record.Base64[:4] + "\r" + o.Record.Base64[4:] },
		"record trailing bytes": func(o *RemoteObject) {
			o.Record = remoteObjectBytes(append(append([]byte(nil), recordBytes...), []byte("{}")...))
		},
		"wrong exact whitespace": func(o *RemoteObject) {
			o.Record.Base64 = base64.StdEncoding.EncodeToString(bytes.Replace(recordBytes, []byte("\n"), []byte("\t"), 1))
		},
	} {
		t.Run(name, func(t *testing.T) {
			changed := object
			mutate(&changed)
			if _, err := VerifyRemoteObjectBytes(marshalRecord(t, changed, false)); err == nil {
				t.Fatal("accepted invalid exact-byte envelope")
			}
		})
	}
	if _, err := VerifyRemoteObjectBytes(bytes.Repeat([]byte(" "), maxRemoteObjectBytes+1)); err == nil {
		t.Fatal("accepted oversized outer object")
	}
}

func TestRemoteObjectIndependentRedigestedRecordReplay(t *testing.T) {
	_, indexBytes, recordBytes := remoteObjectFixture(t)
	var record map[string]json.RawMessage
	if err := json.Unmarshal(recordBytes, &record); err != nil {
		t.Fatal(err)
	}
	for name, mutate := range map[string]func([]byte) []byte{
		"unknown record field": func(b []byte) []byte {
			return bytes.Replace(b, []byte(`"schema_version":`), []byte(`"unrecognized":true,"schema_version":`), 1)
		},
		"duplicate record field": func(b []byte) []byte {
			return bytes.Replace(b, []byte(`"schema_version":`), []byte(`"schema_version":"duplicate","schema_version":`), 1)
		},
		"trailing record": func(b []byte) []byte { return append(b, []byte(` {}`)...) },
		"null record field": func(b []byte) []byte {
			return bytes.Replace(b, record["workflow_run"], []byte("null"), 1)
		},
		"replayed workflow identity": func(b []byte) []byte {
			var fields map[string]any
			if err := json.Unmarshal(b, &fields); err != nil {
				t.Fatal(err)
			}
			fields["workflow_run"].(map[string]any)["id"] = "100000000000"
			return marshalRecord(t, fields, true)
		},
		"replayed capture time": func(b []byte) []byte {
			var fields map[string]any
			if err := json.Unmarshal(b, &fields); err != nil {
				t.Fatal(err)
			}
			fields["captured_at"] = "2026-08-15T12:00:00Z"
			return marshalRecord(t, fields, true)
		},
	} {
		t.Run(name, func(t *testing.T) {
			changed := mutate(append([]byte(nil), recordBytes...))
			if bytes.Equal(changed, recordBytes) {
				t.Fatal("test did not change the record")
			}
			index, err := Parse(indexBytes)
			if err != nil {
				t.Fatal(err)
			}
			index.Gates.DraftExternalDrivers.Evidence.Digest = digestExactBytes(changed)
			object := independentRemoteObject(t, marshalRecord(t, index, true), "draft_external_drivers", changed)
			if checked, err := VerifyRemoteObjectBytes(marshalRecord(t, object, true)); err == nil || checked.Valid {
				t.Fatalf("redigested invalid record bypassed semantic replay: %+v %v", checked, err)
			}
		})
	}
}

func TestRemoteObjectIndependentPublishRacesAndSnapshotIdentity(t *testing.T) {
	for _, action := range []string{"late collision", "index changes during fetch", "directory replaced before publish", "directory moved after publish"} {
		t.Run(action, func(t *testing.T) {
			options, indexBytes, record := remoteObjectFixture(t)
			outputDir := filepath.Join(t.TempDir(), "output")
			if err := os.Mkdir(outputDir, 0o755); err != nil {
				t.Fatal(err)
			}
			options.Output = filepath.Join(outputDir, "capture.json")
			movedDir := outputDir + "-moved"
			fetch := func(context.Context, string, string) ([]byte, error) {
				switch action {
				case "late collision":
					if err := os.WriteFile(options.Output, []byte("other writer"), 0o644); err != nil {
						t.Fatal(err)
					}
				case "index changes during fetch":
					if err := os.WriteFile(options.IndexPath, []byte("{}"), 0o600); err != nil {
						t.Fatal(err)
					}
				case "directory replaced before publish":
					if err := os.Rename(outputDir, movedDir); err != nil {
						t.Fatal(err)
					}
					if err := os.Mkdir(outputDir, 0o755); err != nil {
						t.Fatal(err)
					}
				}
				return record, nil
			}
			publish := publishRemoteObjectAt
			if action == "directory moved after publish" {
				publish = func(directory *os.File, name, display string, content []byte) error {
					if err := publishRemoteObjectAt(directory, name, display, content); err != nil {
						return err
					}
					if err := os.Rename(outputDir, movedDir); err != nil {
						t.Fatal(err)
					}
					return os.Mkdir(outputDir, 0o755)
				}
			}
			now := func() time.Time { return time.Date(2026, 9, 9, 12, 0, 0, 0, time.UTC) }
			result, err := captureRemoteObject(context.Background(), options, fetch, now, publish)
			if action == "index changes during fetch" {
				if err != nil || !result.RemoteBytesChecked {
					t.Fatalf("pinned snapshot capture failed: %+v %v", result, err)
				}
				var captured RemoteObject
				if err := json.Unmarshal(mustRead(t, options.Output), &captured); err != nil {
					t.Fatal(err)
				}
				got, err := base64.StdEncoding.DecodeString(captured.Index.Base64)
				if err != nil || !bytes.Equal(got, indexBytes) {
					t.Fatalf("captured changed index instead of original snapshot: %v", err)
				}
				return
			}
			if err == nil || !reflect.DeepEqual(result, RemoteObjectCaptureResult{}) {
				t.Fatalf("publication failure leaked success: %+v %v", result, err)
			}
			var committed *RemoteObjectCommittedError
			if action == "directory moved after publish" {
				if !errors.As(err, &committed) || committed.Output != options.Output || committed.Digest != digestExactBytes(mustRead(t, filepath.Join(movedDir, "capture.json"))) {
					t.Fatalf("wrong committed outcome: %v", err)
				}
			} else if errors.As(err, &committed) {
				t.Fatalf("pre-publication failure reported committed: %v", err)
			}
			if action == "late collision" {
				if string(mustRead(t, options.Output)) != "other writer" {
					t.Fatal("exclusive publisher overwrote racing writer")
				}
			} else if _, err := os.Lstat(options.Output); !os.IsNotExist(err) {
				t.Fatalf("capture redirected to replacement directory: %v", err)
			}
		})
	}
}

func independentRemoteObject(t *testing.T, indexBytes []byte, name string, record []byte) RemoteObject {
	t.Helper()
	index, err := Parse(indexBytes)
	if err != nil {
		t.Fatal(err)
	}
	gate, err := gatePointer(&index.Gates, name)
	if err != nil || gate.Evidence == nil {
		t.Fatalf("gate %s: %v", name, err)
	}
	return RemoteObject{SchemaVersion: RemoteObjectSchema, ArtifactType: RemoteObjectType, Gate: name, ObservedAt: "2026-09-09T12:00:00Z", Source: RemoteObjectSource{Ref: gate.Evidence.Ref, AllowedOrigin: "https://evidence.example.test", Method: "https-get", Observation: "unsigned-local-transport-observation"}, Index: remoteObjectBytes(indexBytes), Record: remoteObjectBytes(record), Assurance: remoteObjectAssurance()}
}
