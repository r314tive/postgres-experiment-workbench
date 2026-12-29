package speccatalog

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

// With external Go caches a new checkout has no .tmp directory. Exercise
// the shell wrapper in that layout; the repository gate tests the real CLI.
func TestSpecDocsCleanCheckout(t *testing.T) {
	root := t.TempDir()
	script, err := os.ReadFile("../../tests/spec_docs.sh")
	if err != nil {
		t.Fatal(err)
	}
	for path, data := range map[string]string{
		"tests/spec_docs.sh":            string(script),
		"docs/spec-reference.md":        "reference\n",
		"schemas/env-specs.schema.json": "schema\n",
		"bin/go":                        "#!/bin/sh\necho \"$4\"\n",
	} {
		dst := filepath.Join(root, path)
		if err := os.MkdirAll(filepath.Dir(dst), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(dst, []byte(data), 0700); err != nil {
			t.Fatal(err)
		}
	}
	cmd := exec.Command("bash", "tests/spec_docs.sh")
	cmd.Dir = root
	cmd.Env = []string{"PATH=" + filepath.Join(root, "bin") + ":" + os.Getenv("PATH"), "TMPDIR=" + t.TempDir()}
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("spec docs: %v\n%s", err, out)
	}
}
