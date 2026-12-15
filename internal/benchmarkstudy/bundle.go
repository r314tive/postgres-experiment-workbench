package benchmarkstudy

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"time"

	"github.com/r314tive/postgres-experiment-workbench/internal/artifactbundle"
	"github.com/r314tive/postgres-experiment-workbench/internal/evidence"
	"github.com/r314tive/postgres-experiment-workbench/internal/pathguard"
	"github.com/r314tive/postgres-experiment-workbench/internal/releasearchive"
	"github.com/r314tive/postgres-experiment-workbench/internal/strictjson"
)

const (
	BundleSchemaVersion = "pgworkbench.benchmark-study-bundle/v1"
	BundleInventoryName = "benchmark-study-bundle.json"
)

type BundleInventory struct {
	SchemaVersion      string                     `json:"schema_version"`
	RunID              string                     `json:"run_id"`
	StudyRef           string                     `json:"study_ref"`
	ResultFileDigest   string                     `json:"result_file_digest"`
	ResultDigest       string                     `json:"result_digest"`
	ProtocolFileDigest string                     `json:"protocol_file_digest"`
	ProtocolDigest     string                     `json:"protocol_digest"`
	FileCount          int                        `json:"file_count"`
	DirectoryCount     int                        `json:"directory_count"`
	TotalSizeBytes     int64                      `json:"total_size_bytes"`
	TreeDigest         string                     `json:"tree_digest"`
	Files              []artifactbundle.File      `json:"files"`
	Directories        []artifactbundle.Directory `json:"directories"`
}

type BundleResult struct {
	RunID             string `json:"run_id"`
	StudyDir          string `json:"study_dir"`
	Output            string `json:"output"`
	RootName          string `json:"root_name"`
	Files             int    `json:"files"`
	Bytes             int64  `json:"bytes"`
	Digest            string `json:"digest"`
	TreeDigest        string `json:"tree_digest"`
	PublicationStatus string `json:"publication_status"`
}

type BundleVerification struct {
	Dir       string           `json:"dir"`
	Valid     bool             `json:"valid"`
	Issues    []string         `json:"issues"`
	Inventory *BundleInventory `json:"inventory,omitempty"`
	Study     *VerifyResult    `json:"study,omitempty"`
}

func (v BundleVerification) IsValid() bool { return v.Valid && len(v.Issues) == 0 }

// CreateBundle transports one finalized, independently verified study. A
// valid incomplete or invalid study is evidence too; a partial reservation is
// not. The inventory closes the complete original self-contained directory.
func CreateBundle(root, input, output string, epoch time.Time) (BundleResult, error) {
	return createStudyBundle(root, input, output, epoch, nil, nil)
}

func createStudyBundle(root, input, output string, epoch time.Time, beforeStageVerify, beforeArchiveVerify func(string) error) (BundleResult, error) {
	verified, err := Verify(root, input)
	if err != nil {
		return BundleResult{}, err
	}
	if !verified.IsValid() || verified.Result == nil {
		return BundleResult{}, fmt.Errorf("study is not independently valid: %s", strings.Join(verified.Issues, "; "))
	}
	sourceInfo, err := os.Lstat(verified.Dir)
	if err != nil {
		return BundleResult{}, err
	}
	if !sourceInfo.IsDir() || sourceInfo.Mode()&os.ModeSymlink != 0 {
		return BundleResult{}, fmt.Errorf("study source must be a real directory")
	}
	checkSourceIdentity := func() error {
		current, err := os.Lstat(verified.Dir)
		if err != nil {
			return err
		}
		if current.Mode() != sourceInfo.Mode() || !os.SameFile(sourceInfo, current) {
			return fmt.Errorf("original study source changed identity or mode while bundling")
		}
		return nil
	}
	sourceSnapshot, err := artifactbundle.Scan(verified.Dir, "")
	if err != nil {
		return BundleResult{}, err
	}
	if output == "" {
		output = verified.Dir + ".tar.gz"
	} else if !filepath.IsAbs(output) {
		output = filepath.Join(root, output)
	}
	output, err = pathguard.ResolveOutputOutside(verified.Dir, output)
	if err != nil {
		return BundleResult{}, err
	}
	outer, err := os.MkdirTemp("", ".pgworkbench-study-bundle-")
	if err != nil {
		return BundleResult{}, err
	}
	defer os.RemoveAll(outer)
	if err := os.Chmod(outer, 0o700); err != nil {
		return BundleResult{}, err
	}
	stage := filepath.Join(outer, "content")
	if err := os.Mkdir(stage, 0o755); err != nil {
		return BundleResult{}, err
	}
	if err := os.Chmod(stage, 0o755); err != nil {
		return BundleResult{}, err
	}
	studyRef := "runs/benchmark-study/" + verified.Result.RunID
	studyDir := filepath.Join(stage, filepath.FromSlash(studyRef))
	if err := artifactbundle.CopyTree(verified.Dir, studyDir); err != nil {
		return BundleResult{}, err
	}
	copied, err := artifactbundle.Scan(studyDir, "")
	if err != nil {
		return BundleResult{}, err
	}
	if changes := artifactbundle.Compare(sourceSnapshot, copied); len(changes) != 0 {
		return BundleResult{}, fmt.Errorf("study changed while staging bundle: %s", strings.Join(changes, "; "))
	}
	stagedStudy, err := Verify(stage, studyDir)
	if err != nil || !stagedStudy.IsValid() || stagedStudy.Result == nil || stagedStudy.Result.Digest != verified.Result.Digest {
		return BundleResult{}, fmt.Errorf("staged study differs from verified source: %v; %s", err, strings.Join(stagedStudy.Issues, "; "))
	}
	snapshot, err := artifactbundle.Scan(stage, BundleInventoryName)
	if err != nil {
		return BundleResult{}, err
	}
	var protocol Protocol
	if err := readJSON(filepath.Join(studyDir, "protocol.json"), &protocol); err != nil {
		return BundleResult{}, err
	}
	resultFile, err := fileRef(studyDir, "result.json")
	if err != nil {
		return BundleResult{}, err
	}
	protocolFile, err := fileRef(studyDir, "protocol.json")
	if err != nil {
		return BundleResult{}, err
	}
	tree, err := artifactbundle.TreeDigest(snapshot)
	if err != nil {
		return BundleResult{}, err
	}
	total, err := studyBundleBytes(snapshot.Files)
	if err != nil {
		return BundleResult{}, err
	}
	inventory := BundleInventory{SchemaVersion: BundleSchemaVersion, RunID: protocol.RunID, StudyRef: studyRef, ResultFileDigest: resultFile.Digest, ResultDigest: stagedStudy.Result.Digest, ProtocolFileDigest: protocolFile.Digest, ProtocolDigest: protocol.Digest, FileCount: len(snapshot.Files), DirectoryCount: len(snapshot.Directories), TotalSizeBytes: total, TreeDigest: tree, Files: snapshot.Files, Directories: snapshot.Directories}
	content, err := json.MarshalIndent(inventory, "", "  ")
	if err != nil {
		return BundleResult{}, err
	}
	if len(content)+1 > maxStudyJSONBytes {
		return BundleResult{}, fmt.Errorf("study bundle inventory exceeds bounded JSON size")
	}
	if err := writeExclusive(filepath.Join(stage, BundleInventoryName), append(content, '\n')); err != nil {
		return BundleResult{}, err
	}
	if beforeStageVerify != nil {
		if err := beforeStageVerify(stage); err != nil {
			return BundleResult{}, err
		}
	}
	checked, err := VerifyBundle(stage)
	if err != nil || !checked.IsValid() || checked.Inventory == nil || !reflect.DeepEqual(*checked.Inventory, inventory) {
		return BundleResult{}, fmt.Errorf("staged study bundle failed verification: %v; %s", err, strings.Join(checked.Issues, "; "))
	}
	if epoch.IsZero() {
		epoch = time.Unix(0, 0).UTC()
	}
	rootName := "pgworkbench-benchmark-study-" + protocol.RunID
	archive, err := releasearchive.CreateWithSourceValidation(stage, filepath.Join(outer, "archive.tar.gz"), rootName, epoch, func(source string) error {
		if beforeArchiveVerify != nil {
			if err := beforeArchiveVerify(source); err != nil {
				return err
			}
		}
		v, err := VerifyBundle(source)
		if err != nil {
			return err
		}
		if !v.IsValid() || v.Inventory == nil || !reflect.DeepEqual(*v.Inventory, inventory) {
			return fmt.Errorf("terminal study bundle source is invalid: %s", strings.Join(v.Issues, "; "))
		}
		return nil
	})
	if err != nil {
		return BundleResult{}, err
	}
	if err := checkSourceIdentity(); err != nil {
		return BundleResult{}, err
	}
	result := BundleResult{RunID: protocol.RunID, StudyDir: verified.Dir, Output: output, RootName: archive.RootName, Files: archive.Files, Bytes: archive.Bytes, Digest: archive.SHA256, TreeDigest: tree}
	publication, err := pathguard.PublishStagedFileOutside(verified.Dir, archive.Output, output, archive.SHA256, archive.Bytes)
	if err != nil {
		var committed *pathguard.FilePublicationCommittedError
		if errors.As(err, &committed) {
			result.Output = committed.Output
			result.PublicationStatus = "committed-unconfirmed"
			return result, err
		}
		return BundleResult{}, err
	}
	result.Output = publication.Output
	if err := checkSourceIdentity(); err != nil {
		result.PublicationStatus = "committed-unconfirmed"
		return result, &pathguard.FilePublicationCommittedError{Output: result.Output, Digest: result.Digest, Err: err}
	}
	result.PublicationStatus = "confirmed"
	return result, nil
}

// VerifyBundle accepts the extracted outer root, not just the enclosed study.
// It checks the inventory before and after the full nested study verifier.
func VerifyBundle(dir string) (BundleVerification, error) {
	abs, err := filepath.Abs(dir)
	if err != nil {
		return BundleVerification{}, err
	}
	v := BundleVerification{Dir: abs, Issues: []string{}}
	fail := func(err error) (BundleVerification, error) { v.Issues = append(v.Issues, err.Error()); return v, nil }
	info, err := os.Lstat(abs)
	if err != nil {
		return v, err
	}
	if info.Mode() != os.ModeDir|0o755 {
		return fail(fmt.Errorf("study bundle root must be a real 0755 directory"))
	}
	initial, err := artifactbundle.Scan(abs, "")
	if err != nil {
		return fail(err)
	}
	content, err := strictjson.ReadFile(filepath.Join(abs, BundleInventoryName), maxStudyJSONBytes)
	if err != nil {
		return fail(err)
	}
	var inventory BundleInventory
	if err := strictjson.ParseRequired(content, &inventory); err != nil {
		return fail(err)
	}
	canonical, err := json.MarshalIndent(inventory, "", "  ")
	if err != nil || !bytes.Equal(content, append(canonical, '\n')) {
		return fail(fmt.Errorf("study bundle inventory is not canonical JSON"))
	}
	if err := validateStudyBundleInventory(inventory); err != nil {
		return fail(err)
	}
	v.Inventory = &inventory
	snapshot, err := artifactbundle.Scan(abs, BundleInventoryName)
	if err != nil {
		return fail(err)
	}
	want := artifactbundle.Snapshot{Files: inventory.Files, Directories: inventory.Directories}
	if changes := artifactbundle.Compare(want, snapshot); len(changes) != 0 {
		return fail(fmt.Errorf("study bundle inventory mismatch: %s", strings.Join(changes, "; ")))
	}
	studyDir, err := safeJoin(abs, inventory.StudyRef)
	if err != nil {
		return fail(err)
	}
	study, err := Verify(abs, studyDir)
	v.Study = &study
	if err != nil {
		return fail(err)
	}
	if !study.IsValid() || study.Result == nil {
		return fail(fmt.Errorf("enclosed study is invalid: %s", strings.Join(study.Issues, "; ")))
	}
	var protocol Protocol
	if err := readJSON(filepath.Join(studyDir, "protocol.json"), &protocol); err != nil {
		return fail(err)
	}
	resultFile, err := fileRef(studyDir, "result.json")
	if err != nil {
		return fail(err)
	}
	protocolFile, err := fileRef(studyDir, "protocol.json")
	if err != nil {
		return fail(err)
	}
	if study.Result.RunID != inventory.RunID || study.Result.Digest != inventory.ResultDigest || resultFile.Digest != inventory.ResultFileDigest || protocol.Digest != inventory.ProtocolDigest || protocolFile.Digest != inventory.ProtocolFileDigest {
		return fail(fmt.Errorf("study bundle identities differ from independently verified evidence"))
	}
	final, err := artifactbundle.Scan(abs, "")
	if err != nil {
		return fail(err)
	}
	if changes := artifactbundle.Compare(initial, final); len(changes) != 0 {
		return fail(fmt.Errorf("study bundle changed during verification: %s", strings.Join(changes, "; ")))
	}
	finalRoot, err := os.Lstat(abs)
	if err != nil {
		return fail(err)
	}
	if finalRoot.Mode() != info.Mode() || !os.SameFile(info, finalRoot) {
		return fail(fmt.Errorf("study bundle root changed identity or mode during verification"))
	}
	v.Valid = true
	return v, nil
}

func validateStudyBundleInventory(i BundleInventory) error {
	if i.SchemaVersion != BundleSchemaVersion || !validTrialIdentity(i.RunID+"-a", 100, i.RunID+"-a-t100") || i.StudyRef != "runs/benchmark-study/"+i.RunID {
		return fmt.Errorf("study bundle identity or study path is invalid")
	}
	for _, digest := range []string{i.ResultFileDigest, i.ResultDigest, i.ProtocolFileDigest, i.ProtocolDigest, i.TreeDigest} {
		if !evidence.IsDigest(digest) {
			return fmt.Errorf("study bundle digest is invalid")
		}
	}
	snapshot := artifactbundle.Snapshot{Files: i.Files, Directories: i.Directories}
	tree, err := artifactbundle.TreeDigest(snapshot)
	if err != nil {
		return err
	}
	if i.FileCount != len(i.Files) || i.DirectoryCount != len(i.Directories) || i.FileCount == 0 || i.DirectoryCount < 3 || i.TreeDigest != tree {
		return fmt.Errorf("study bundle inventory counts or tree digest are inconsistent")
	}
	total, err := studyBundleBytes(i.Files)
	if err != nil {
		return err
	}
	if total != i.TotalSizeBytes {
		return fmt.Errorf("study bundle total byte count is inconsistent")
	}
	if !reflect.DeepEqual(snapshot, filterSnapshot(snapshot, []string{i.StudyRef})) {
		return fmt.Errorf("study bundle includes paths outside its one study closure")
	}
	return nil
}

func studyBundleBytes(files []artifactbundle.File) (int64, error) {
	var total int64
	for _, file := range files {
		if file.Size < 0 || file.Size > artifactbundle.MaxTotalBytes-total {
			return 0, fmt.Errorf("study bundle exceeds its bounded total byte size")
		}
		total += file.Size
	}
	return total, nil
}
