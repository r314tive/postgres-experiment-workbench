package warmup

import (
	"slices"
	"strings"
	"testing"

	"github.com/r314tive/postgres-experiment-workbench/internal/evidence"
	"github.com/r314tive/postgres-experiment-workbench/internal/strictjson"
)

// Recorded before warmup on PostgreSQL 17.7 (Homebrew), pgbench -i -s 1 -I tgp.
// Keep this independent of the validator's reference layout and seed rules.
func snapshotFixture() Snapshot {
	return Snapshot{
		SchemaDigest:    "sha256:860f78d732e6ae8cde42facd0904cc081bbcdb0603248d7541a00b418f2cd588",
		IndexDigest:     "sha256:089a265774b47766cf0e27ddacc9486098d13b27ab52daf84aaf34e345fe8555",
		ExtensionDigest: "sha256:6bed76235213a51502e8786b429311fdc1f3baf508eae6714251a779d496807f",
		InvariantDigest: "sha256:c7cd5474b7f18fc5a2c1ade1ee92fc95721594bda0cbdf96ce32bb3bbeafcb51",
		Accounts:        100000, Branches: 1, Tellers: 10,
	}
}

func TestSnapshotDrift(t *testing.T) {
	initial := snapshotFixture()
	if err := initial.CheckSeed(); err != nil {
		t.Fatal(err)
	}
	const digest = "sha256:3426d57da9b75557a1f2a61641aad8920e25c4a06bef67141c7dde25d78631a0"
	if initial.Rows() != 100000 || initial.Digest() != digest || len(initial.Changes(initial)) != 0 {
		t.Fatal("invalid seed identity")
	}
	changed := evidence.DigestBytes([]byte("changed"))
	for _, tc := range []struct {
		category string
		edit     func(*Snapshot)
	}{
		{"schema", func(s *Snapshot) { s.SchemaDigest = changed }},
		{"indexes", func(s *Snapshot) { s.IndexDigest = changed }},
		{"extensions", func(s *Snapshot) { s.ExtensionDigest = changed }},
		{"row counts", func(s *Snapshot) { s.Accounts-- }},
		{"row counts", func(s *Snapshot) { s.Tellers-- }},
		{"row counts", func(s *Snapshot) { s.Branches++ }},
		{"row counts", func(s *Snapshot) { s.History++ }},
		{"data invariants", func(s *Snapshot) { s.InvariantDigest = changed }},
	} {
		s := initial
		tc.edit(&s)
		if err := s.Validate(); err != nil {
			t.Fatal(err)
		}
		if !slices.Equal(initial.Changes(s), []string{tc.category}) || s.Digest() == initial.Digest() {
			t.Errorf("missing change: %s", tc.category)
		}
		if (s.CheckSeed() == nil) != (tc.category == "extensions") {
			t.Errorf("incorrect seed acceptance: %s", tc.category)
		}
	}
}

func TestSnapshotRejectsIncompleteEvidence(t *testing.T) {
	for _, edit := range []func(*Snapshot){
		func(s *Snapshot) { s.History = -1 },
		func(s *Snapshot) { s.IndexDigest = "" },
		func(s *Snapshot) { s.SchemaDigest = strings.ToUpper(s.SchemaDigest) },
		func(s *Snapshot) { s.InvariantDigest = "sha256:0" },
		func(s *Snapshot) { s.ExtensionDigest = "unknown" },
	} {
		s := snapshotFixture()
		edit(&s)
		if s.Validate() == nil || s.CheckSeed() == nil {
			t.Fatal("accepted malformed snapshot")
		}
	}
	var missing Snapshot
	if err := strictjson.ParseRequired([]byte(`{"accounts":100000,"branches":1,"tellers":10}`), &missing); err == nil {
		t.Fatal("accepted missing fields")
	}
}

func TestSnapshotSQL(t *testing.T) {
	schema := "warmup_0123456789abcdef0123456789abcdef"
	for _, invalid := range []string{"", "public", "warmup_x", schema[:len(schema)-1], schema + "0", schema + ".other", schema + "';--", schema + "\n"} {
		if sql := snapshotSQL(invalid); sql != "" {
			t.Errorf("accepted schema %q", invalid)
		}
	}
	sql := snapshotSQL(schema)
	if strings.Contains(sql, ";") || strings.Contains(sql, "@schema") {
		t.Fatal("expected a single scalar subquery")
	}
	for _, table := range []string{"accounts", "branches", "tellers", "history"} {
		if !strings.Contains(sql, "FROM "+schema+".pgbench_"+table+" ") {
			t.Errorf("missing qualified table %s", table)
		}
	}
}
