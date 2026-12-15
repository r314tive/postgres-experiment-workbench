package releaseevidence

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"time"

	"github.com/r314tive/postgres-experiment-workbench/internal/strictjson"
)

const (
	RemoteObjectSchema   = "pgworkbench.release-remote-object/v1"
	RemoteObjectType     = "pgworkbench.release-remote-object"
	maxRemoteObjectBytes = 3 << 20
)

// RemoteObject is a portable, unsigned observation. Its embedded bytes can be
// independently checked offline; a claimed HTTPS observation cannot. Neither
// this artifact nor its digest is an authentication or retention proof.
type RemoteObject struct {
	SchemaVersion string                `json:"schema_version"`
	ArtifactType  string                `json:"artifact_type"`
	Gate          string                `json:"gate"`
	ObservedAt    string                `json:"observed_at"`
	Source        RemoteObjectSource    `json:"source"`
	Index         RemoteObjectBytes     `json:"index"`
	Record        RemoteObjectBytes     `json:"record"`
	Assurance     RemoteObjectAssurance `json:"assurance"`
}

type RemoteObjectSource struct {
	Ref           string `json:"ref"`
	AllowedOrigin string `json:"allowed_origin"`
	Method        string `json:"method"`
	Observation   string `json:"observation"`
}

// Base64 preserves exact source bytes, including JSON whitespace. Decoders
// require canonical standard base64 and bound both encoded and decoded sizes.
type RemoteObjectBytes struct {
	Digest string `json:"digest"`
	Size   int64  `json:"size"`
	Base64 string `json:"base64"`
}

type RemoteObjectAssurance struct {
	ProducerAuthenticity  string `json:"producer_authenticity"`
	RemoteRetention       string `json:"remote_retention"`
	NestedEvidence        string `json:"nested_evidence"`
	AuthorizationEligible bool   `json:"authorization_eligible"`
}

type RemoteObjectOptions struct {
	IndexPath     string
	Gate          string
	AllowedOrigin string
	Output        string
}

type RemoteObjectVerification struct {
	Valid             bool                  `json:"valid"`
	Candidate         Candidate             `json:"candidate"`
	Gate              string                `json:"gate"`
	GateStatus        string                `json:"gate_status"`
	RecordDigest      string                `json:"record_digest"`
	IndexDigest       string                `json:"index_digest"`
	Scope             string                `json:"scope"`
	RemoteRechecked   bool                  `json:"remote_rechecked"`
	Assurance         RemoteObjectAssurance `json:"assurance"`
	IndexVerification Verification          `json:"index_verification"`
}

type RemoteObjectCaptureResult struct {
	Output             string                   `json:"output"`
	Digest             string                   `json:"digest"`
	RemoteBytesChecked bool                     `json:"remote_bytes_checked"`
	Verification       RemoteObjectVerification `json:"verification"`
}

// RemoteObjectCommittedError means an output exists but final confirmation
// failed. The requested path is not a confirmed current location; retrying
// against it is not safe. No successful capture claim accompanies this error.
type RemoteObjectCommittedError struct {
	Output string
	Digest string
	Err    error
}

func (e *RemoteObjectCommittedError) Error() string {
	return fmt.Sprintf("remote observation committed but unconfirmed: requested output %s expected digest %s: %v", e.Output, e.Digest, e.Err)
}
func (e *RemoteObjectCommittedError) Unwrap() error { return e.Err }

func remoteObjectAssurance() RemoteObjectAssurance {
	return RemoteObjectAssurance{ProducerAuthenticity: "unverified", RemoteRetention: "unverified", NestedEvidence: "not-fetched", AuthorizationEligible: false}
}

func remoteObjectBytes(content []byte) RemoteObjectBytes {
	return RemoteObjectBytes{Digest: digestExactBytes(content), Size: int64(len(content)), Base64: base64.StdEncoding.EncodeToString(content)}
}

func decodeRemoteObjectBytes(value RemoteObjectBytes, limit int64) ([]byte, error) {
	if value.Size < 1 || value.Size > limit || !validDigest(value.Digest) || len(value.Base64) > base64.StdEncoding.EncodedLen(int(limit)) {
		return nil, fmt.Errorf("embedded object exceeds its size or digest contract")
	}
	content, err := base64.StdEncoding.Strict().DecodeString(value.Base64)
	if err != nil || base64.StdEncoding.EncodeToString(content) != value.Base64 {
		return nil, fmt.Errorf("embedded object must use canonical standard base64")
	}
	if int64(len(content)) != value.Size || digestExactBytes(content) != value.Digest {
		return nil, fmt.Errorf("embedded object size or digest mismatch")
	}
	return content, nil
}

func remoteObjectTarget(index Index, name string) (Gate, error) {
	if checked := Verify(index); !checked.Valid {
		return Gate{}, fmt.Errorf("remote observation requires a valid release index")
	}
	if index.SchemaVersion != SchemaVersionV3 || index.RecordStatus != RecordStatusActive {
		return Gate{}, fmt.Errorf("remote observation requires an active v3 release index")
	}
	gate, err := gatePointer(&index.Gates, name)
	if err != nil {
		return Gate{}, err
	}
	if !oneOf(gate.Status, GateStatusPassed, GateStatusFailed) || gate.Evidence == nil || gate.Evidence.Record == nil || gate.Evidence.Assurance == nil {
		return Gate{}, fmt.Errorf("remote observation requires an attached typed gate record")
	}
	return *gate, nil
}

func verifyRemoteObjectRecord(index Index, name string, content []byte) (Gate, error) {
	gate, err := remoteObjectTarget(index, name)
	if err != nil {
		return Gate{}, err
	}
	if len(content) == 0 || len(content) > maxGateRecordBytes || digestExactBytes(content) != gate.Evidence.Digest {
		return Gate{}, fmt.Errorf("remote record digest or size does not match the attached gate")
	}
	if !json.Valid(content) {
		return Gate{}, fmt.Errorf("remote record must be valid bounded-depth JSON")
	}
	header, err := inspectArtifactHeader(content)
	if err != nil {
		return Gate{}, fmt.Errorf("parse remote record: %w", err)
	}
	derived, err := adaptGateRecord(content, header, index, name)
	if err != nil {
		return Gate{}, fmt.Errorf("verify remote record semantics: %w", err)
	}
	wantRecord := &EvidenceRecord{SchemaVersion: derived.SchemaVersion, ArtifactType: derived.ArtifactType, Adapter: derived.Adapter, Subject: derived.Subject}
	if derived.Gate != name || derived.Status != gate.Status || derived.CapturedAt != gate.Evidence.CapturedAt || !reflect.DeepEqual(derived.RunID, gate.Evidence.RunID) || !reflect.DeepEqual(derived.RunAttempt, gate.Evidence.RunAttempt) || !reflect.DeepEqual(wantRecord, gate.Evidence.Record) {
		return Gate{}, fmt.Errorf("remote typed record does not reproduce the attached gate")
	}
	captured, _ := parseDateTime(derived.CapturedAt)
	created, _ := parseDateTime(index.CreatedAt)
	if captured.Before(created) {
		return Gate{}, fmt.Errorf("remote record predates the candidate")
	}
	return gate, nil
}

// VerifyRemoteObjectBytes performs no network request. All observation fields
// remain unsigned assertions even when every retained byte and typed claim
// verifies. Existing release-index assurance and NO-GO are never upgraded.
func VerifyRemoteObjectBytes(content []byte) (RemoteObjectVerification, error) {
	if len(content) == 0 || len(content) > maxRemoteObjectBytes {
		return RemoteObjectVerification{}, fmt.Errorf("remote observation exceeds its byte bound")
	}
	// The standard scanner has a nesting limit. Apply it before the strict
	// duplicate/presence walk so bounded bytes cannot force unbounded depth.
	if !json.Valid(content) {
		return RemoteObjectVerification{}, fmt.Errorf("remote observation must be valid bounded-depth JSON")
	}
	var object RemoteObject
	if err := strictjson.ParseRequired(content, &object); err != nil {
		return RemoteObjectVerification{}, err
	}
	if object.SchemaVersion != RemoteObjectSchema || object.ArtifactType != RemoteObjectType || object.Source.Method != "https-get" || object.Source.Observation != "unsigned-local-transport-observation" || object.Assurance != remoteObjectAssurance() {
		return RemoteObjectVerification{}, fmt.Errorf("unsupported remote observation contract or assurance")
	}
	if _, err := validateRemoteRecordReference(object.Source.Ref, object.Source.AllowedOrigin); err != nil {
		return RemoteObjectVerification{}, err
	}
	if !canonicalTimestampPattern.MatchString(object.ObservedAt) || !validDateTime(object.ObservedAt) {
		return RemoteObjectVerification{}, fmt.Errorf("observed_at must be a canonical UTC timestamp")
	}
	indexBytes, err := decodeRemoteObjectBytes(object.Index, maxIndexBytes)
	if err != nil {
		return RemoteObjectVerification{}, fmt.Errorf("index: %w", err)
	}
	if !json.Valid(indexBytes) {
		return RemoteObjectVerification{}, fmt.Errorf("embedded index must be valid bounded-depth JSON")
	}
	index, err := Parse(indexBytes)
	if err != nil {
		return RemoteObjectVerification{}, fmt.Errorf("embedded index: %w", err)
	}
	recordBytes, err := decodeRemoteObjectBytes(object.Record, maxGateRecordBytes)
	if err != nil {
		return RemoteObjectVerification{}, fmt.Errorf("record: %w", err)
	}
	gate, err := verifyRemoteObjectRecord(index, object.Gate, recordBytes)
	if err != nil {
		return RemoteObjectVerification{}, err
	}
	if object.Source.Ref != gate.Evidence.Ref {
		return RemoteObjectVerification{}, fmt.Errorf("remote observation source does not match the attached URI")
	}
	observed, _ := parseDateTime(object.ObservedAt)
	captured, _ := parseDateTime(gate.Evidence.CapturedAt)
	if observed.Before(captured) {
		return RemoteObjectVerification{}, fmt.Errorf("observation precedes record capture")
	}
	return RemoteObjectVerification{Valid: true, Candidate: index.Candidate, Gate: object.Gate, GateStatus: gate.Status, RecordDigest: object.Record.Digest, IndexDigest: object.Index.Digest, Scope: "offline-bytes-and-record-semantics", RemoteRechecked: false, Assurance: remoteObjectAssurance(), IndexVerification: Verify(index)}, nil
}

func VerifyRemoteObjectFile(path string) (RemoteObjectVerification, error) {
	directory, err := openDirectoryPath(filepath.Dir(path))
	if err != nil {
		return RemoteObjectVerification{}, err
	}
	defer directory.Close()
	file, err := openReadOnlyEntryAt(directory, filepath.Base(path), "remote observation")
	if err != nil {
		return RemoteObjectVerification{}, err
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil {
		return RemoteObjectVerification{}, err
	}
	if info.Mode() != 0o644 || bundleFileHasMultipleLinks(info) {
		return RemoteObjectVerification{}, fmt.Errorf("remote observation must be a single-link regular 0644 file")
	}
	content, err := strictjson.ReadOpenedFile(file, maxRemoteObjectBytes)
	if err != nil {
		return RemoteObjectVerification{}, err
	}
	return VerifyRemoteObjectBytes(content)
}

func CaptureRemoteObject(ctx context.Context, options RemoteObjectOptions) (RemoteObjectCaptureResult, error) {
	return captureRemoteObject(ctx, options, FetchRemoteRecord, time.Now, publishRemoteObjectAt)
}

func publishRemoteObjectAt(directory *os.File, name, display string, content []byte) error {
	if _, err := VerifyRemoteObjectBytes(content); err != nil {
		return err
	}
	// The existing pinned byte publisher does not interpret archive contents.
	// Reuse its exclusive inode publication, confirmation and durability checks;
	// interpretation of these bytes remains the remote-object verifier's job.
	_, err := publishBundleArchiveAt(directory, name, display, content, BundleCreateResult{Digest: digestExactBytes(content)}, nil)
	var committed *BundleCommittedError
	if errors.As(err, &committed) {
		return &RemoteObjectCommittedError{Output: display, Digest: digestExactBytes(content), Err: committed.Err}
	}
	return err
}

func captureRemoteObject(ctx context.Context, options RemoteObjectOptions, fetch func(context.Context, string, string) ([]byte, error), now func() time.Time, publish func(*os.File, string, string, []byte) error) (RemoteObjectCaptureResult, error) {
	if options.IndexPath == "" || options.Gate == "" || options.AllowedOrigin == "" || options.Output == "" {
		return RemoteObjectCaptureResult{}, fmt.Errorf("index, gate, allow-origin and output are required")
	}
	indexBytes, err := strictjson.ReadFile(options.IndexPath, maxIndexBytes)
	if err != nil {
		return RemoteObjectCaptureResult{}, err
	}
	if !json.Valid(indexBytes) {
		return RemoteObjectCaptureResult{}, fmt.Errorf("release index must be valid bounded-depth JSON")
	}
	index, err := Parse(indexBytes)
	if err != nil {
		return RemoteObjectCaptureResult{}, err
	}
	gate, err := remoteObjectTarget(index, options.Gate)
	if err != nil {
		return RemoteObjectCaptureResult{}, err
	}
	if _, err := validateRemoteRecordReference(gate.Evidence.Ref, options.AllowedOrigin); err != nil {
		return RemoteObjectCaptureResult{}, err
	}
	output, err := filepath.Abs(options.Output)
	if err != nil {
		return RemoteObjectCaptureResult{}, err
	}
	if err := validateDirectoryEntryName(filepath.Base(output)); err != nil {
		return RemoteObjectCaptureResult{}, err
	}
	directory, err := openDirectoryPath(filepath.Dir(output))
	if err != nil {
		return RemoteObjectCaptureResult{}, err
	}
	defer directory.Close()
	// Refuse known collisions before issuing a remote request. Exclusive publish
	// still enforces this if another writer races after the check.
	if _, err := os.Lstat(output); err == nil {
		return RemoteObjectCaptureResult{}, fmt.Errorf("remote observation output already exists")
	} else if !os.IsNotExist(err) {
		return RemoteObjectCaptureResult{}, err
	}
	recordBytes, err := fetch(ctx, gate.Evidence.Ref, options.AllowedOrigin)
	if err != nil {
		return RemoteObjectCaptureResult{}, err
	}
	if _, err := verifyRemoteObjectRecord(index, options.Gate, recordBytes); err != nil {
		return RemoteObjectCaptureResult{}, err
	}
	object := RemoteObject{SchemaVersion: RemoteObjectSchema, ArtifactType: RemoteObjectType, Gate: options.Gate, ObservedAt: now().UTC().Format(time.RFC3339), Source: RemoteObjectSource{Ref: gate.Evidence.Ref, AllowedOrigin: options.AllowedOrigin, Method: "https-get", Observation: "unsigned-local-transport-observation"}, Index: remoteObjectBytes(indexBytes), Record: remoteObjectBytes(recordBytes), Assurance: remoteObjectAssurance()}
	content, err := json.MarshalIndent(object, "", "  ")
	if err != nil {
		return RemoteObjectCaptureResult{}, err
	}
	content = append(content, '\n')
	checked, err := VerifyRemoteObjectBytes(content)
	if err != nil {
		return RemoteObjectCaptureResult{}, err
	}
	if err := ctx.Err(); err != nil {
		return RemoteObjectCaptureResult{}, err
	}
	if err := confirmPinnedDirectoryPath(directory, filepath.Dir(output), "remote observation output directory"); err != nil {
		return RemoteObjectCaptureResult{}, err
	}
	if err := publish(directory, filepath.Base(output), output, content); err != nil {
		return RemoteObjectCaptureResult{}, err
	}
	if err := confirmPinnedDirectoryPath(directory, filepath.Dir(output), "remote observation output directory"); err != nil {
		return RemoteObjectCaptureResult{}, &RemoteObjectCommittedError{Output: output, Digest: digestExactBytes(content), Err: err}
	}
	return RemoteObjectCaptureResult{Output: output, Digest: digestExactBytes(content), RemoteBytesChecked: true, Verification: checked}, nil
}
