//go:build darwin || linux

package releaseevidence

import (
	"os"
	"path/filepath"
	"syscall"
	"testing"
	"time"
)

func TestRecordClosureRejectsFIFOsWithoutWaitingForAWriter(t *testing.T) {
	root, directory, record := recordClosureFixture(t, true)
	if err := os.Remove(record); err != nil {
		t.Fatal(err)
	}
	if err := syscall.Mkfifo(record, 0o644); err != nil {
		t.Fatal(err)
	}
	done := make(chan bool, 1)
	go func() {
		checked, err := VerifyRecordClosure(root, directory)
		done <- err != nil || (!checked.Valid && !checked.DirectRecordClosure && len(checked.Issues) != 0)
	}()
	select {
	case rejected := <-done:
		if !rejected {
			t.Fatal("FIFO record accepted")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("FIFO record verification blocked waiting for a writer")
	}
}

func TestRecordClosureRejectsFIFOReplacementDuringFinalConfirmation(t *testing.T) {
	root, directory, record := recordClosureFixture(t, true)
	checked, err := verifyRecordClosure(root, directory, recordClosureHooks{beforeFinalConfirm: func() error {
		if err := os.Rename(record, filepath.Join(t.TempDir(), "original.json")); err != nil {
			return err
		}
		return syscall.Mkfifo(record, 0o644)
	}})
	if err == nil && (checked.Valid || checked.DirectRecordClosure || len(checked.Issues) == 0) {
		t.Fatalf("FIFO replacement accepted: %+v", checked)
	}
}
