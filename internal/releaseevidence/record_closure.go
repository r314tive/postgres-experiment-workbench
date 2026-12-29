package releaseevidence

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"sort"

	"github.com/r314tive/postgres-experiment-workbench/internal/strictjson"
)

const maxClosureRecords = 14

var closureRecordName = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]*\.json$`)

// RecordClosureVerification describes only the original records directly
// attached by the retained index chain. It does not authenticate a producer,
// fetch references, or establish the truth of nested evidence claims.
type RecordClosureVerification struct {
	Valid               bool                  `json:"valid"`
	DirectRecordClosure bool                  `json:"direct_record_closure"`
	Scope               string                `json:"scope"`
	Bundle              BundleVerification    `json:"bundle"`
	Records             []RecordClosureRecord `json:"records"`
	RemoteRechecked     bool                  `json:"remote_rechecked"`
	Assurance           RemoteObjectAssurance `json:"assurance"`
	Issues              []string              `json:"issues"`
}

type RecordClosureRecord struct {
	Name        string                    `json:"name"`
	Digest      string                    `json:"digest"`
	Size        int64                     `json:"size"`
	Attachments []RecordClosureAttachment `json:"attachments"`
}

type RecordClosureAttachment struct {
	Revision int64  `json:"revision"`
	Target   string `json:"target"`
	Status   string `json:"status"`
	Adapter  string `json:"adapter"`
}

type closureRecordSnapshot struct {
	record  RecordClosureRecord
	content []byte
	info    os.FileInfo
	file    *os.File
}

type recordClosureHooks struct {
	afterRecordSnapshot      func() error
	beforeFinalConfirm       func() error
	afterEntryConfirm        func() error
	bundleBeforeFinalConfirm func() error
}

// VerifyRecordClosure performs no writes and no network requests. The bundle
// remains a v1 index-only bundle; recordsDir is a separate closed directory of
// original JSON records, with one regular single-link 0644 file per digest.
// Original safe filenames are retained, and no URI is treated as a local path.
func VerifyRecordClosure(bundleRoot, recordsDir string) (RecordClosureVerification, error) {
	return verifyRecordClosure(bundleRoot, recordsDir, recordClosureHooks{})
}

func verifyRecordClosure(bundleRoot, recordsDir string, hooks recordClosureHooks) (result RecordClosureVerification, returnErr error) {
	result = RecordClosureVerification{Scope: "offline-direct-record-closure", Records: []RecordClosureRecord{}, Assurance: remoteObjectAssurance(), Issues: []string{}}
	if bundleRoot == "" || recordsDir == "" {
		return result, fmt.Errorf("bundle root and records directory are required")
	}
	abs, err := filepath.Abs(recordsDir)
	if err != nil {
		return result, fmt.Errorf("resolve record directory: %w", err)
	}
	rootInfo, err := os.Lstat(abs)
	if err != nil {
		return result, fmt.Errorf("inspect record directory: %w", err)
	}
	if !rootInfo.IsDir() || rootInfo.Mode()&os.ModeSymlink != 0 {
		return result, fmt.Errorf("record directory must be a real non-symlink directory")
	}
	directory, err := openDirectoryPath(abs)
	if err != nil {
		return result, err
	}
	snapshots := []*closureRecordSnapshot{}
	defer func() {
		var closeErr error
		for _, snapshot := range snapshots {
			closeErr = errors.Join(closeErr, snapshot.file.Close())
		}
		closeErr = errors.Join(closeErr, directory.Close())
		if closeErr != nil {
			result.Issues = append(result.Issues, "close retained record descriptors: "+closeErr.Error())
			returnErr = errors.Join(returnErr, closeErr)
		}
		if returnErr != nil {
			result.Issues = append(result.Issues, "record closure verification did not complete")
		}
		result = finalizeRecordClosure(result)
	}()
	openedInfo, err := directory.Stat()
	if err != nil || !os.SameFile(rootInfo, openedInfo) || rootInfo.Mode() != openedInfo.Mode() {
		return result, fmt.Errorf("record directory changed while it was opened")
	}
	readRecords := false
	result.Bundle, err = verifyBundle(bundleRoot, bundleVerifyHooks{
		verifiedSnapshots: func(chain []bundleSnapshot) error {
			readRecords = true
			var readIssues []string
			snapshots, readIssues = readClosureRecords(directory)
			result.Issues = append(result.Issues, readIssues...)
			if hooks.afterRecordSnapshot != nil {
				if err := hooks.afterRecordSnapshot(); err != nil {
					return err
				}
			}
			if len(result.Issues) == 0 {
				result.Issues = append(result.Issues, replayClosureRecords(chain, snapshots)...)
			}
			return nil
		},
		beforeFinalConfirm: func() error {
			if hooks.bundleBeforeFinalConfirm != nil {
				if err := hooks.bundleBeforeFinalConfirm(); err != nil {
					return err
				}
			}
			if !readRecords {
				return nil
			}
			if hooks.beforeFinalConfirm != nil {
				if err := hooks.beforeFinalConfirm(); err != nil {
					return err
				}
			}
			result.Issues = append(result.Issues, confirmClosureRecords(directory, abs, rootInfo, snapshots)...)
			return nil
		},
		afterEntryConfirm: func() error {
			if !readRecords {
				return nil
			}
			if hooks.afterEntryConfirm != nil {
				if err := hooks.afterEntryConfirm(); err != nil {
					return err
				}
			}
			result.Issues = append(result.Issues, confirmClosureRecords(directory, abs, rootInfo, snapshots)...)
			return nil
		},
	})
	if err != nil {
		return result, err
	}
	if !result.Bundle.Valid {
		result.Issues = append(result.Issues, "release evidence bundle verification failed")
	}
	for _, snapshot := range snapshots {
		result.Records = append(result.Records, snapshot.record)
	}
	return result, nil
}

func closureDirectoryEntries(directory *os.File) ([]os.DirEntry, error) {
	if _, err := directory.Seek(0, io.SeekStart); err != nil {
		return nil, err
	}
	entries, err := directory.ReadDir(maxClosureRecords + 1)
	if err != nil && err != io.EOF {
		return nil, err
	}
	if len(entries) > maxClosureRecords {
		return nil, fmt.Errorf("record directory contains more than %d entries", maxClosureRecords)
	}
	sort.Slice(entries, func(i, j int) bool { return entries[i].Name() < entries[j].Name() })
	return entries, nil
}

func readClosureRecords(directory *os.File) ([]*closureRecordSnapshot, []string) {
	snapshots := []*closureRecordSnapshot{}
	issues := []string{}
	entries, err := closureDirectoryEntries(directory)
	if err != nil {
		return snapshots, append(issues, "read record directory: "+err.Error())
	}
	seen := map[string]string{}
	for _, entry := range entries {
		name := entry.Name()
		if len(name) > 128 || !closureRecordName.MatchString(name) {
			issues = append(issues, "record filename must be a safe JSON basename of at most 128 bytes: "+name)
			continue
		}
		info, err := entry.Info()
		if err != nil || !info.Mode().IsRegular() || info.Mode() != 0o644 || bundleFileHasMultipleLinks(info) {
			issues = append(issues, name+": record must be a single-link regular 0644 file")
			continue
		}
		file, err := openReadOnlyEntryAt(directory, name, "original release evidence record")
		if err != nil {
			issues = append(issues, name+": "+err.Error())
			continue
		}
		snapshot := &closureRecordSnapshot{record: RecordClosureRecord{Name: name, Attachments: []RecordClosureAttachment{}}, info: info, file: file}
		snapshots = append(snapshots, snapshot)
		opened, err := file.Stat()
		if err != nil || !os.SameFile(info, opened) || opened.Mode() != 0o644 || bundleFileHasMultipleLinks(opened) {
			issues = append(issues, name+": record inode, mode or links changed while opening")
			continue
		}
		content, err := strictjson.ReadOpenedFile(file, maxGateRecordBytes)
		if err != nil {
			issues = append(issues, name+": "+err.Error())
			continue
		}
		snapshot.content = content
		snapshot.record.Digest = digestExactBytes(content)
		snapshot.record.Size = int64(len(content))
		if !json.Valid(content) {
			issues = append(issues, name+": record must be valid bounded-depth JSON")
		}
		if prior, exists := seen[snapshot.record.Digest]; exists {
			issues = append(issues, name+": duplicate exact record digest already supplied by "+prior)
		}
		seen[snapshot.record.Digest] = name
	}
	return snapshots, issues
}

func replayClosureRecords(chain []bundleSnapshot, records []*closureRecordSnapshot) []string {
	issues := []string{}
	byDigest := map[string]*closureRecordSnapshot{}
	for _, record := range records {
		byDigest[record.record.Digest] = record
	}
	for i := 1; i < len(chain); i++ {
		previous, current := chain[i-1], chain[i]
		var evidence *Evidence
		gateName := ""
		controls := !reflect.DeepEqual(previous.index.PreventiveControls, current.index.PreventiveControls)
		if controls {
			evidence = current.index.PreventiveControls.TagRuleset.APIEvidence
		} else {
			before := gateRequirements(previous.index.Gates)
			for j, after := range gateRequirements(current.index.Gates) {
				if !reflect.DeepEqual(before[j].gate, after.gate) {
					gateName, evidence = after.name, after.gate.Evidence
				}
			}
		}
		if evidence == nil {
			issues = append(issues, current.file.Path+": transition has no direct record")
			continue
		}
		record, ok := byDigest[evidence.Digest]
		if !ok {
			issues = append(issues, current.file.Path+": missing original record "+evidence.Digest)
			continue
		}
		expected, attachments, err := replayClosureTransition(previous, current.index, record.content, evidence.Ref, gateName, controls)
		if err != nil {
			issues = append(issues, current.file.Path+": replay original record: "+err.Error())
			continue
		}
		encoded, err := encodeIndex(expected)
		if err != nil || !bytes.Equal(encoded, current.content) {
			issues = append(issues, current.file.Path+": original record does not reproduce the exact successor index")
			continue
		}
		record.record.Attachments = append(record.record.Attachments, attachments...)
	}
	for _, record := range records {
		if len(record.record.Attachments) == 0 {
			issues = append(issues, record.record.Name+": original record has no successfully replayed attachment in the selected chain")
		}
		sort.Slice(record.record.Attachments, func(i, j int) bool {
			a, b := record.record.Attachments[i], record.record.Attachments[j]
			if a.Revision != b.Revision {
				return a.Revision < b.Revision
			}
			return a.Target < b.Target
		})
	}
	return issues
}

func replayClosureTransition(previous bundleSnapshot, current Index, content []byte, ref, gateName string, controls bool) (Index, []RecordClosureAttachment, error) {
	expected := previous.index
	attachments := []RecordClosureAttachment{}
	header, err := inspectArtifactHeader(content)
	if err != nil {
		return Index{}, nil, err
	}
	digest := digestExactBytes(content)
	capturedAt := ""
	newEvidence := func(record *EvidenceRecord, captured string, runID *string, runAttempt *int64) *Evidence {
		return &Evidence{Ref: ref, Digest: digest, CapturedAt: captured, RunID: runID, RunAttempt: runAttempt,
			Record:    record,
			Assurance: &EvidenceAssurance{Durability: EvidenceDurabilityAsserted, Authenticity: EvidenceAuthenticityUnverified}}
	}
	if controls {
		if header.SchemaVersion != PreventiveControlsVerificationSchema || header.ArtifactType != PreventiveControlsVerificationType {
			return Index{}, nil, fmt.Errorf("unsupported preventive-controls record")
		}
		var record PreventiveControlsVerification
		if err := strictjson.Parse(content, &record); err != nil {
			return Index{}, nil, err
		}
		if err := ValidatePreventiveControlsVerification(record, previous.index.Candidate); err != nil {
			return Index{}, nil, err
		}
		controlEvidence := func(adapter string) *Evidence {
			return newEvidence(&EvidenceRecord{SchemaVersion: record.SchemaVersion, ArtifactType: record.ArtifactType, Adapter: adapter}, record.CapturedAt, stringPointer(record.WorkflowRun.ID), int64Pointer(record.WorkflowRun.Attempt))
		}
		expected.PreventiveControls = PreventiveControls{
			TagRuleset: TagRuleset{Status: ControlStatusVerified, Target: record.TagRuleset.Target, Enforcement: record.TagRuleset.Enforcement, IncludePattern: record.TagRuleset.IncludePattern,
				Excludes: append([]string{}, record.TagRuleset.Excludes...), CreationRestricted: boolPointer(*record.TagRuleset.CreationRestricted), UpdateProhibited: boolPointer(*record.TagRuleset.UpdateProhibited), DeletionProhibited: boolPointer(*record.TagRuleset.DeletionProhibited), APIEvidence: controlEvidence(PreventiveControlsTagRulesetAdapter),
				BypassReview: AdminReview{Status: ReviewStatusAdminReviewed, Reviewer: stringPointer(record.BypassReview.Reviewer), ReviewedAt: stringPointer(record.BypassReview.ReviewedAt), RulesetID: int64Pointer(record.BypassReview.RulesetID), RulesetUpdatedAt: stringPointer(record.BypassReview.RulesetUpdatedAt), Evidence: controlEvidence(PreventiveControlsBypassReviewAdapter)}},
			ImmutableReleases: ImmutableReleases{Status: ControlStatusVerified, Enabled: boolPointer(*record.ImmutableReleases.Enabled), APIEvidence: controlEvidence(PreventiveControlsImmutableReleasesAdapter)},
		}
		capturedAt = record.CapturedAt
		for i, adapter := range []string{PreventiveControlsTagRulesetAdapter, PreventiveControlsBypassReviewAdapter, PreventiveControlsImmutableReleasesAdapter} {
			status := ControlStatusVerified
			if i == 1 {
				status = ReviewStatusAdminReviewed
			}
			attachments = append(attachments, RecordClosureAttachment{Revision: current.Lineage.Revision, Target: preventiveControlAttachmentPaths[i], Status: status, Adapter: adapter})
		}
	} else {
		attached, err := gatePointer(&current.Gates, gateName)
		if err != nil || attached.Evidence == nil || attached.Evidence.Record == nil {
			return Index{}, nil, fmt.Errorf("missing attached record for %s", gateName)
		}
		derived, err := replayGateRecord(content, header, previous.index, gateName, attached.Evidence.Record.Adapter)
		if err != nil {
			return Index{}, nil, err
		}
		if derived.Gate != gateName {
			return Index{}, nil, fmt.Errorf("original record derives a different gate")
		}
		target, err := gatePointer(&expected.Gates, gateName)
		if err != nil {
			return Index{}, nil, err
		}
		*target = Gate{Status: derived.Status, Evidence: newEvidence(derived.evidenceRecord(), derived.CapturedAt, derived.RunID, derived.RunAttempt)}
		capturedAt = derived.CapturedAt
		attachments = append(attachments, RecordClosureAttachment{Revision: current.Lineage.Revision, Target: "gates." + gateName, Status: derived.Status, Adapter: derived.Adapter})
	}
	expected.SchemaVersion = SchemaVersionV3
	previousDigest := digestExactBytes(previous.content)
	expected.Lineage = &Lineage{Revision: previous.index.Lineage.Revision + 1, PreviousIndexDigest: &previousDigest}
	if err := finalizeDerivedDecision(&expected, capturedAt); err != nil {
		return Index{}, nil, err
	}
	return expected, attachments, nil
}

func confirmClosureRecords(directory *os.File, root string, rootInfo os.FileInfo, snapshots []*closureRecordSnapshot) []string {
	issues := []string{}
	entries, err := closureDirectoryEntries(directory)
	if err != nil {
		issues = append(issues, "confirm record directory: "+err.Error())
	} else {
		want := map[string]bool{}
		for _, snapshot := range snapshots {
			want[snapshot.record.Name] = true
		}
		for _, entry := range entries {
			if !want[entry.Name()] {
				issues = append(issues, "record directory has an unexpected entry at confirmation: "+entry.Name())
			}
			delete(want, entry.Name())
		}
		for name := range want {
			issues = append(issues, "record directory is missing an entry at confirmation: "+name)
		}
	}
	for _, snapshot := range snapshots {
		if err := confirmBundleEntry(directory, snapshot.record.Name, snapshot.info, snapshot.content, maxGateRecordBytes, "original release evidence record"); err != nil {
			issues = append(issues, err.Error())
		}
		info, err := snapshot.file.Stat()
		if err != nil || !os.SameFile(snapshot.info, info) || info.Mode() != 0o644 || bundleFileHasMultipleLinks(info) || info.Size() != int64(len(snapshot.content)) {
			issues = append(issues, snapshot.record.Name+": retained record inode, mode, links or size changed")
		}
	}
	current, err := os.Lstat(root)
	if err != nil || !os.SameFile(rootInfo, current) || current.Mode() != rootInfo.Mode() {
		issues = append(issues, "record directory no longer identifies the original inode and mode")
	}
	if err := confirmPinnedDirectoryPath(directory, root, "record directory"); err != nil {
		issues = append(issues, err.Error())
	}
	return issues
}

func finalizeRecordClosure(result RecordClosureVerification) RecordClosureVerification {
	sort.Strings(result.Issues)
	unique := result.Issues[:0]
	for _, issue := range result.Issues {
		if len(unique) == 0 || unique[len(unique)-1] != issue {
			unique = append(unique, issue)
		}
	}
	result.Issues = unique
	result.Valid = result.Bundle.Valid && len(result.Issues) == 0
	result.DirectRecordClosure = result.Valid
	return result
}
