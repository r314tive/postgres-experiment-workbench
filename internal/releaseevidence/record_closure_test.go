package releaseevidence

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func recordClosureFixture(t *testing.T, attach bool) (string, string, string) {
	t.Helper()
	index, draft := releaseAssetAttachFixture(t, releaseQualificationDraft)
	index, err := NewIndex(index.Candidate, testTime)
	if err != nil {
		t.Fatal(err)
	}
	chain, records := t.TempDir(), t.TempDir()
	head := filepath.Join(chain, "index-r0.json")
	if _, err := WriteNew(head, index); err != nil {
		t.Fatal(err)
	}
	recordPath := filepath.Join(records, "draft-assets.original.json")
	if attach {
		content := marshalRecord(t, draft, true)
		if err := os.WriteFile(recordPath, content, 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.Chmod(recordPath, 0o644); err != nil {
			t.Fatal(err)
		}
		result, err := AttachGate(GateAttachOptions{IndexPath: head, Gate: "draft_asset_verification", EvidenceFile: recordPath, EvidenceRef: "urn:release:original-draft-assets", Output: filepath.Join(chain, "index-r1.json")})
		if err != nil {
			t.Fatal(err)
		}
		head = result.Output
	}
	archive := filepath.Join(t.TempDir(), "evidence.tar.gz")
	if _, err := CreateBundle(head, archive); err != nil {
		t.Fatal(err)
	}
	return extractBundleForTest(t, archive, t.TempDir()), records, recordPath
}

func TestRecordClosureRetainsOriginalNamesAndExactBytes(t *testing.T) {
	root, records, record := recordClosureFixture(t, true)
	before := mustRead(t, record)
	first, err := VerifyRecordClosure(root, records)
	if err != nil {
		t.Fatal(err)
	}
	second, err := VerifyRecordClosure(root, records)
	if err != nil || !reflect.DeepEqual(first, second) {
		t.Fatalf("verification is not deterministic: err=%v first=%+v second=%+v", err, first, second)
	}
	if !first.Valid || !first.DirectRecordClosure || first.Scope != "offline-direct-record-closure" || !first.Bundle.Valid || len(first.Records) != 1 || len(first.Issues) != 0 {
		t.Fatalf("original record closure failed: %+v", first)
	}
	want := RecordClosureRecord{Name: filepath.Base(record), Digest: digestExactBytes(before), Size: int64(len(before)), Attachments: []RecordClosureAttachment{{Revision: 1, Target: "gates.draft_asset_verification", Status: GateStatusPassed, Adapter: ReleaseAssetDraftAdapter}}}
	if !reflect.DeepEqual(first.Records[0], want) || !bytes.Equal(before, mustRead(t, record)) {
		t.Fatalf("original identity or associations changed: got=%+v want=%+v", first.Records[0], want)
	}
	if first.RemoteRechecked || first.Assurance != remoteObjectAssurance() || first.Bundle.IndexVerification.Decision != DecisionNoGo || first.Bundle.IndexVerification.AuthorizationEligible {
		t.Fatalf("local closure promoted trust: %+v", first)
	}
}

func TestRecordClosureEmptyInitialChainIsClosedButNotReady(t *testing.T) {
	root, records, _ := recordClosureFixture(t, false)
	checked, err := VerifyRecordClosure(root, records)
	if err != nil || !checked.Valid || !checked.DirectRecordClosure || checked.Records == nil || len(checked.Records) != 0 || checked.Bundle.IndexVerification.Status != StatusOpen || checked.Bundle.IndexVerification.Decision != DecisionNoGo {
		t.Fatalf("empty direct-record set: result=%+v err=%v", checked, err)
	}
}

func TestRecordClosureRejectsNonClosedRecordDirectories(t *testing.T) {
	tests := []struct {
		name string
		edit func(*testing.T, string, string)
	}{
		{"missing", func(t *testing.T, _, path string) {
			t.Helper()
			if err := os.Remove(path); err != nil {
				t.Fatal(err)
			}
		}},
		{"duplicate", func(t *testing.T, dir, path string) {
			t.Helper()
			if err := os.WriteFile(filepath.Join(dir, "copy.json"), mustRead(t, path), 0o644); err != nil {
				t.Fatal(err)
			}
		}},
		{"extra", func(t *testing.T, dir, _ string) {
			t.Helper()
			if err := os.WriteFile(filepath.Join(dir, "unattached.json"), []byte("{}\n"), 0o644); err != nil {
				t.Fatal(err)
			}
		}},
		{"mode", func(t *testing.T, _, path string) {
			t.Helper()
			if err := os.Chmod(path, 0o600); err != nil {
				t.Fatal(err)
			}
		}},
		{"hardlink", func(t *testing.T, _, path string) {
			t.Helper()
			if err := os.Link(path, filepath.Join(t.TempDir(), "linked.json")); err != nil {
				t.Fatal(err)
			}
		}},
		{"symlink", func(t *testing.T, dir, path string) {
			t.Helper()
			moved := filepath.Join(t.TempDir(), "original.json")
			if err := os.Rename(path, moved); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(moved, filepath.Join(dir, filepath.Base(path))); err != nil {
				t.Fatal(err)
			}
		}},
		{"directory", func(t *testing.T, dir, _ string) {
			t.Helper()
			if err := os.Mkdir(filepath.Join(dir, "extra.json"), 0o755); err != nil {
				t.Fatal(err)
			}
		}},
		{"hidden basename", func(t *testing.T, dir, path string) {
			t.Helper()
			if err := os.Rename(path, filepath.Join(dir, ".hidden.json")); err != nil {
				t.Fatal(err)
			}
		}},
		{"unsafe basename", func(t *testing.T, dir, path string) {
			t.Helper()
			if err := os.Rename(path, filepath.Join(dir, "record with space.json")); err != nil {
				t.Fatal(err)
			}
		}},
		{"long basename", func(t *testing.T, dir, path string) {
			t.Helper()
			if err := os.Rename(path, filepath.Join(dir, strings.Repeat("x", 125)+".json")); err != nil {
				t.Fatal(err)
			}
		}},
		{"wrong extension", func(t *testing.T, dir, path string) {
			t.Helper()
			if err := os.Rename(path, filepath.Join(dir, "record.txt")); err != nil {
				t.Fatal(err)
			}
		}},
		{"size bound", func(t *testing.T, _, path string) {
			t.Helper()
			if err := os.WriteFile(path, bytes.Repeat([]byte(" "), maxGateRecordBytes+1), 0o644); err != nil {
				t.Fatal(err)
			}
		}},
		{"depth bound", func(t *testing.T, _, path string) {
			t.Helper()
			if err := os.WriteFile(path, []byte(strings.Repeat("[", 10001)+strings.Repeat("]", 10001)), 0o644); err != nil {
				t.Fatal(err)
			}
		}},
		{"entry bound", func(t *testing.T, dir, _ string) {
			t.Helper()
			for i := 0; i < maxClosureRecords; i++ {
				if err := os.WriteFile(filepath.Join(dir, fmt.Sprintf("extra-%02d.json", i)), []byte(fmt.Sprintf(`{"n":%d}`, i)), 0o644); err != nil {
					t.Fatal(err)
				}
			}
		}},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			root, dir, path := recordClosureFixture(t, true)
			test.edit(t, dir, path)
			checked, err := VerifyRecordClosure(root, dir)
			if err == nil && (checked.Valid || checked.DirectRecordClosure || len(checked.Issues) == 0) {
				t.Fatalf("non-closed records accepted: %+v", checked)
			}
		})
	}
}

func TestRecordClosureRejectsRebindingDuringVerification(t *testing.T) {
	tests := []struct {
		name string
		edit func(*testing.T, string, string, string) error
	}{
		{"record inode", func(t *testing.T, _, _, path string) error {
			content := mustRead(t, path)
			if err := os.Remove(path); err != nil {
				return err
			}
			return os.WriteFile(path, content, 0o644)
		}},
		{"record bytes", func(t *testing.T, _, _, path string) error {
			content := mustRead(t, path)
			content[len(content)-1] = ' '
			return os.WriteFile(path, content, 0o644)
		}},
		{"record mode", func(_ *testing.T, _, _, path string) error { return os.Chmod(path, 0o600) }},
		{"new entry", func(_ *testing.T, _, dir, _ string) error {
			return os.WriteFile(filepath.Join(dir, "extra.json"), []byte("{}"), 0o644)
		}},
		{"records root", func(t *testing.T, _, dir, path string) error {
			content := mustRead(t, path)
			if err := os.Rename(dir, dir+"-original"); err != nil {
				return err
			}
			if err := os.Mkdir(dir, 0o755); err != nil {
				return err
			}
			return os.WriteFile(path, content, 0o644)
		}},
		{"bundle root", func(_ *testing.T, root, _, _ string) error {
			if err := os.Rename(root, root+"-original"); err != nil {
				return err
			}
			return os.Mkdir(root, 0o755)
		}},
		{"bundle index bytes", func(t *testing.T, root, _, _ string) error {
			path := filepath.Join(root, "index-r1.json")
			content := mustRead(t, path)
			content[len(content)-1] = ' '
			return os.WriteFile(path, content, 0o644)
		}},
	}
	for _, phase := range []string{"snapshot", "final", "terminal"} {
		for _, test := range tests {
			t.Run(phase+"/"+test.name, func(t *testing.T) {
				root, dir, path := recordClosureFixture(t, true)
				mutate := func() error { return test.edit(t, root, dir, path) }
				hooks := recordClosureHooks{}
				switch phase {
				case "snapshot":
					hooks.afterRecordSnapshot = mutate
				case "final":
					hooks.beforeFinalConfirm = mutate
				case "terminal":
					hooks.afterEntryConfirm = mutate
				}
				checked, err := verifyRecordClosure(root, dir, hooks)
				if err == nil && (checked.Valid || checked.DirectRecordClosure || len(checked.Issues) == 0) {
					t.Fatalf("rebinding accepted: %+v", checked)
				}
			})
		}
	}
}

func TestRecordClosureFailuresNeverReturnValid(t *testing.T) {
	root, dir, _ := recordClosureFixture(t, true)
	wantErr := errors.New("injected final check failure")
	checked, err := verifyRecordClosure(root, dir, recordClosureHooks{beforeFinalConfirm: func() error { return wantErr }})
	if !errors.Is(err, wantErr) || checked.Valid || checked.DirectRecordClosure {
		t.Fatalf("incomplete verification marked valid: %+v %v", checked, err)
	}
	for _, inputs := range [][2]string{{"", dir}, {root, ""}, {filepath.Join(t.TempDir(), "missing"), dir}, {root, filepath.Join(t.TempDir(), "missing")}} {
		checked, err := VerifyRecordClosure(inputs[0], inputs[1])
		if err == nil || checked.Valid || checked.DirectRecordClosure {
			t.Fatalf("invalid input accepted: %+v %v", checked, err)
		}
	}
	linked := filepath.Join(t.TempDir(), "records-link")
	if err := os.Symlink(dir, linked); err != nil {
		t.Fatal(err)
	}
	checked, err = VerifyRecordClosure(root, linked)
	if err == nil || checked.Valid || checked.DirectRecordClosure {
		t.Fatalf("symlink root accepted: %+v %v", checked, err)
	}
}
