package warmup

import (
	"encoding/json"
	"fmt"
	"regexp"
	"strings"

	"github.com/r314tive/postgres-experiment-workbench/internal/evidence"
)

// Snapshot covers the four tables used by pgbench at scale 1. Neither the
// ephemeral schema name nor catalog OIDs are part of the portable identity.
type Snapshot struct {
	SchemaDigest    string `json:"schema_digest"`
	IndexDigest     string `json:"index_digest"`
	ExtensionDigest string `json:"extension_digest"`
	InvariantDigest string `json:"invariant_digest"`
	Accounts        int64  `json:"accounts"`
	Branches        int64  `json:"branches"`
	Tellers         int64  `json:"tellers"`
	History         int64  `json:"history"`
}

func (s Snapshot) Rows() int64 { return s.Accounts }

func (s Snapshot) Digest() string {
	data, _ := json.Marshal(s)
	return evidence.DigestBytes(data)
}

// Validate also accepts a well-formed observation of a changed dataset.
func (s Snapshot) Validate() error {
	if s.Accounts < 0 || s.Branches < 0 || s.Tellers < 0 || s.History < 0 {
		return fmt.Errorf("negative pgbench row count")
	}
	for _, d := range []string{s.SchemaDigest, s.IndexDigest, s.ExtensionDigest, s.InvariantDigest} {
		if !evidence.IsDigest(d) {
			return fmt.Errorf("invalid pgbench dataset digest")
		}
	}
	return nil
}

const seedSchema = `pgbench_accounts(aid integer NOT NULL,bid integer,abalance integer,filler character(84))
pgbench_branches(bid integer NOT NULL,bbalance integer,filler character(88))
pgbench_history(tid integer,bid integer,aid integer,delta integer,mtime timestamp without time zone,filler character(22))
pgbench_tellers(tid integer NOT NULL,bid integer,tbalance integer,filler character(84))`

const seedIndexes = `CREATE UNIQUE INDEX pgbench_accounts_pkey ON pgbench_accounts USING btree (aid)
CREATE UNIQUE INDEX pgbench_branches_pkey ON pgbench_branches USING btree (bid)
CREATE UNIQUE INDEX pgbench_tellers_pkey ON pgbench_tellers USING btree (tid)`

// CheckSeed requires the declared pgbench -i -s 1 -I tgp state, not just
// agreement between two possibly incorrect snapshots. Installed extension
// versions are specific to the cluster; the first observation pins them.
func (s Snapshot) CheckSeed() error {
	if err := s.Validate(); err != nil {
		return err
	}
	want := Snapshot{
		SchemaDigest:    evidence.DigestBytes([]byte(seedSchema)),
		IndexDigest:     evidence.DigestBytes([]byte(seedIndexes)),
		ExtensionDigest: s.ExtensionDigest,
		InvariantDigest: evidence.DigestBytes([]byte("[][][][]")),
		Accounts:        100000, Branches: 1, Tellers: 10, History: 0,
	}
	if changes := want.Changes(s); len(changes) != 0 {
		return fmt.Errorf("unexpected pgbench scale-1 seed: %s", strings.Join(changes, ", "))
	}
	return nil
}

func (s Snapshot) Changes(other Snapshot) []string {
	var changes []string
	if s.SchemaDigest != other.SchemaDigest {
		changes = append(changes, "schema")
	}
	if s.IndexDigest != other.IndexDigest {
		changes = append(changes, "indexes")
	}
	if s.ExtensionDigest != other.ExtensionDigest {
		changes = append(changes, "extensions")
	}
	if s.Accounts != other.Accounts || s.Branches != other.Branches || s.Tellers != other.Tellers || s.History != other.History {
		changes = append(changes, "row counts")
	}
	if s.InvariantDigest != other.InvariantDigest {
		changes = append(changes, "data invariants")
	}
	return changes
}

var privateSchema = regexp.MustCompile(`^warmup_[0-9a-f]{32}$`)

// A single statement reads catalogs and rows in one MVCC snapshot. Exact
// counts, primary keys and the per-row constraints together fix every seed
// row. Only exceptions enter the ordered JSON aggregates; no rows leave PG.
func snapshotSQL(schema string) string {
	if !privateSchema.MatchString(schema) {
		return ""
	}
	return strings.ReplaceAll(`WITH rels AS (
  SELECT c.oid, c.relname
  FROM pg_catalog.pg_class c JOIN pg_catalog.pg_namespace n ON n.oid = c.relnamespace
  WHERE n.nspname = '@schema' AND c.relkind = 'r' AND c.relpersistence = 'p'
    AND c.relname IN ('pgbench_accounts','pgbench_branches','pgbench_tellers','pgbench_history')
), layouts AS (
  SELECT r.relname, r.relname || '(' || string_agg(
      quote_ident(a.attname) || ' ' || format_type(a.atttypid, a.atttypmod) ||
      CASE WHEN a.attnotnull THEN ' NOT NULL' ELSE '' END, ',' ORDER BY a.attnum) || ')' AS layout
  FROM rels r JOIN pg_catalog.pg_attribute a ON r.oid = a.attrelid
  WHERE a.attnum > 0 AND NOT a.attisdropped GROUP BY r.relname
), indexes AS (
  SELECT replace(pg_get_indexdef(i.indexrelid), '@schema.', '') ||
         CASE WHEN i.indisprimary AND i.indisvalid AND i.indisready AND i.indislive
              THEN '' ELSE ' (not a usable primary key)' END AS definition
  FROM rels r JOIN pg_catalog.pg_index i ON r.oid = i.indrelid
), extensions AS (
  SELECT json_build_array(e.extname, e.extversion,
         CASE WHEN n.nspname = '@schema' THEN '@private' ELSE n.nspname::text END)::text AS identity
  FROM pg_catalog.pg_extension e JOIN pg_catalog.pg_namespace n ON n.oid = e.extnamespace
), accounts AS (
  SELECT count(*) AS n, json_agg(a ORDER BY aid) FILTER (
    WHERE (aid BETWEEN 1 AND 100000 AND bid = 1 AND abalance = 0 AND filler = '') IS NOT TRUE) AS changes
  FROM @schema.pgbench_accounts a
), branches AS (
  SELECT count(*) AS n, json_agg(b ORDER BY bid) FILTER (
    WHERE (bid = 1 AND bbalance = 0 AND filler IS NULL) IS NOT TRUE) AS changes
  FROM @schema.pgbench_branches b
), tellers AS (
  SELECT count(*) AS n, json_agg(t ORDER BY tid) FILTER (
    WHERE (tid BETWEEN 1 AND 10 AND bid = 1 AND tbalance = 0 AND filler IS NULL) IS NOT TRUE) AS changes
  FROM @schema.pgbench_tellers t
), history AS (
  SELECT count(*) AS n, json_agg(h ORDER BY h::text COLLATE "C") AS changes
  FROM @schema.pgbench_history h
)
SELECT json_build_object(
  'schema_digest', 'sha256:' || encode(sha256(convert_to(coalesce(
    (SELECT string_agg(layout, chr(10) ORDER BY relname COLLATE "C") FROM layouts), ''), 'UTF8')), 'hex'),
  'index_digest', 'sha256:' || encode(sha256(convert_to(coalesce(
    (SELECT string_agg(definition, chr(10) ORDER BY definition COLLATE "C") FROM indexes), ''), 'UTF8')), 'hex'),
  'extension_digest', 'sha256:' || encode(sha256(convert_to(coalesce(
    (SELECT string_agg(identity, chr(10) ORDER BY identity COLLATE "C") FROM extensions), ''), 'UTF8')), 'hex'),
  'invariant_digest', 'sha256:' || encode(sha256(convert_to(
    coalesce(a.changes::text, '[]') || coalesce(b.changes::text, '[]') ||
    coalesce(t.changes::text, '[]') || coalesce(h.changes::text, '[]'), 'UTF8')), 'hex'),
  'accounts', a.n, 'branches', b.n, 'tellers', t.n, 'history', h.n
) FROM accounts a, branches b, tellers t, history h`, "@schema", schema)
}
