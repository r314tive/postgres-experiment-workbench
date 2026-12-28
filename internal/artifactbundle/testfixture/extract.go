// Package testfixture relocates benchmark evidence for cross-package tests.
package testfixture

import (
	"path/filepath"
	"testing"

	"github.com/r314tive/postgres-experiment-workbench/internal/artifactbundle"
	"github.com/r314tive/postgres-experiment-workbench/internal/evidencearchive"
)

// Extract checks the tar headers (including modes) before retaining a
// separate copy for relocation and mutation tests. Never rely on umask.
func Extract(t testing.TB, archive, destination string) string {
	t.Helper()
	var name string
	err := evidencearchive.Verify(archive, func(root string) error {
		name = filepath.Base(root)
		return artifactbundle.CopyTree(root, filepath.Join(destination, name))
	})
	if err != nil {
		t.Fatal(err)
	}
	return name
}
