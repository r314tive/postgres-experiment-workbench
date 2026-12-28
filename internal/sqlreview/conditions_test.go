package sqlreview

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/r314tive/postgres-experiment-workbench/internal/evidence"
)

func TestReviewConditions(t *testing.T) {
	const mdy = `["ISO, MDY","UTC","postgres","on","UTF8","UTF8","C","C"]`
	capture := func(setup, settings string) Conditions {
		t.Helper()
		dir := t.TempDir()
		for _, path := range []string{".env.example", "configs/default/postgresql.conf", "topologies/single.env",
			"profiles/smoke/profile.env", "profiles/smoke/sql/00_setup.sql"} {
			data := path
			if strings.HasSuffix(path, ".sql") {
				data = setup
			}
			file := filepath.Join(dir, path)
			if err := os.MkdirAll(filepath.Dir(file), 0700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(file, []byte(data), 0600); err != nil {
				t.Fatal(err)
			}
		}
		c, err := reviewConditions(dir, []byte(settings))
		if err != nil || !evidence.IsDigest(c.Setup) || !evidence.IsDigest(c.Settings) {
			t.Fatal(c, err)
		}
		return c
	}
	first := capture("SELECT 1", mdy)
	if first != capture("SELECT 1", mdy+"\n") {
		t.Fatal("conditions depend on the directory or output formatting")
	}
	if alt := capture("SELECT 1", strings.Replace(mdy, "MDY", "DMY", 1)); alt.Setup != first.Setup || alt.Settings == first.Settings {
		t.Fatal("DateStyle change missed")
	}
	if alt := capture("SELECT 2", mdy); alt.Setup == first.Setup || alt.Settings != first.Settings {
		t.Fatal("smoke setup change missed")
	}
	if _, err := reviewConditions(t.TempDir(), []byte(mdy)); err == nil {
		t.Fatal("accepted missing setup")
	}
	for _, invalid := range []string{"[]", mdy + mdy, strings.Replace(mdy, "UTC", "", 1), strings.Replace(mdy, `"UTC"`, "null", 1)} {
		if _, err := reviewConditions("../..", []byte(invalid)); err == nil {
			t.Fatalf("accepted %s", invalid)
		}
	}
}
