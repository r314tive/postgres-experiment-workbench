package experimentplan

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/r314tive/postgres-experiment-workbench/internal/speccatalog"
)

func TestBuildRenderExperimentPlan(t *testing.T) {
	root := t.TempDir()
	writeFile(t, root, "configs/default/postgresql.conf", "# default\n")
	writeFile(t, root, "profiles/smoke/profile.env", "PROFILE_NAME=smoke\nPROFILE_DESCRIPTION=Smoke\n")
	writeFile(t, root, "profiles/smoke/sql/00_setup.sql", "SELECT 1;\n")
	writeFile(t, root, "profiles/smoke/sql/10_run.sql", "SELECT 1;\n")
	writeFile(t, root, "sql/datasets/items.sql", "SELECT 1;\n")
	writeFile(t, root, "datasets/synthetic/items.env", "DATASET_NAME=items\nDATASET_KIND=sql\nDATASET_SQL=sql/datasets/items.sql\n")
	writeFile(t, root, "topologies/single.env", "TOPOLOGY_NAME=single\nTOPOLOGY_DESCRIPTION=Single\n")
	writeFile(t, root, "workloads/sql/smoke-run.env", "WORKLOAD_NAME=smoke\nWORKLOAD_KIND=profile-sql\nPROFILE=smoke\nWORKLOAD_SQL=10_run.sql\n")
	writeFile(t, root, "workloads/profile/background.env", "WORKLOAD_NAME=background\nWORKLOAD_KIND=profile-sql\nPROFILE=smoke\nWORKLOAD_SQL=10_run.sql\n")
	writeFile(t, root, "experiments/smoke.env", `EXPERIMENT_NAME="smoke experiment"
EXPERIMENT_TOPOLOGY="single"
EXPERIMENT_PG_CONFIG="default"
EXPERIMENT_PROFILE="smoke"
EXPERIMENT_PROFILE_SIZE="${EXPERIMENT_PROFILE_SIZE:-small}"
EXPERIMENT_PROFILE_SETUP=1
EXPERIMENT_DATASET_SPEC="synthetic/items"
EXPERIMENT_BACKGROUND_SPECS="profile/background"
EXPERIMENT_BACKGROUND_WARMUP=2
EXPERIMENT_WORKLOAD_SPEC="sql/smoke-run"
EXPERIMENT_METRICS=1
EXPERIMENT_METRICS_SAMPLES=2
EXPERIMENT_SNAPSHOT="${EXPERIMENT_SNAPSHOT:-1}"
EXPERIMENT_ASSERT_SQL="SELECT 1;"
`)

	plan, err := Build(speccatalog.New(root), "smoke")
	if err != nil {
		t.Fatal(err)
	}
	if plan.Fields["name"] != "smoke experiment" || plan.Fields["workload"] != "sql/smoke-run" || plan.Fields["profile_size"] != "small" {
		t.Fatalf("unexpected plan fields: %#v", plan.Fields)
	}

	var out bytes.Buffer
	if err := Render(&out, plan); err != nil {
		t.Fatal(err)
	}
	content := out.String()
	for _, want := range []string{
		"# Experiment Plan",
		"| Topology | single |",
		"| foreground workload | yes | sql/smoke-run |",
		"| assertions | yes | EXPERIMENT_ASSERT_SQL=`SELECT 1;` |",
	} {
		if !strings.Contains(content, want) {
			t.Fatalf("plan output missing %q:\n%s", want, content)
		}
	}

	expanded, err := BuildExpanded(root, speccatalog.New(root), "smoke")
	if err != nil {
		t.Fatal(err)
	}
	if len(expanded.Previews) != 4 {
		t.Fatalf("expected topology, dataset, foreground workload, and background previews, got %#v", expanded.Previews)
	}
	out.Reset()
	if err := Render(&out, expanded); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"## Embedded Previews",
		"### Topology Preview: single",
		"# Dataset Plan",
		"# Workload Plan",
		"### Background Workload Preview: profile/background",
	} {
		if !strings.Contains(out.String(), want) {
			t.Fatalf("expanded plan output missing %q:\n%s", want, out.String())
		}
	}

	out.Reset()
	if err := RenderJSON(&out, expanded); err != nil {
		t.Fatal(err)
	}
	var payload struct {
		Spec     string    `json:"spec"`
		Name     string    `json:"name"`
		Phases   []Phase   `json:"phases"`
		Previews []Preview `json:"previews"`
	}
	if err := json.Unmarshal(out.Bytes(), &payload); err != nil {
		t.Fatal(err)
	}
	if payload.Spec != "smoke" || payload.Name != "smoke experiment" || len(payload.Phases) == 0 || len(payload.Previews) != 4 {
		t.Fatalf("unexpected JSON payload: %#v", payload)
	}
}

func TestStarterPreview(t *testing.T) {
	root := t.TempDir()
	writeFile(t, root, "configs/default/postgresql.conf", "# default\n")
	writeFile(t, root, "topologies/single.env", "TOPOLOGY_NAME=single\nTOPOLOGY_DESCRIPTION=container\n")
	writeFile(t, root, "experiments/smoke.env", "EXPERIMENT_NAME=smoke\nEXPERIMENT_METRICS=1\nEXPERIMENT_SNAPSHOT=\"${EXPERIMENT_SNAPSHOT:-1}\"\n")
	catalog := speccatalog.New(root)
	env := map[string]string{
		"PGWORKBENCH_RUNTIME":           "native",
		"EXPERIMENT_METRICS":            "0",
		"EXPERIMENT_SNAPSHOT":           "0",
		"EXPERIMENT_RUN_ID":             "starter-smoke",
		"PGWORKBENCH_EXECUTION_TIMEOUT": "5m",
		"POSTGRES_PASSWORD":             "not-for-output",
		"EXPERIMENT_ASSERT_SQL":         "not-for-output",
	}
	options := PreviewOptions{Expanded: true, LookupEnv: func(key string) (string, bool) {
		value, ok := env[key]
		return value, ok
	}}
	plan, err := BuildPreview(root, catalog, "smoke", options)
	if err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	if err := Render(&out, plan); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"| Runtime | native |", "| Metrics | 0 |", "| Snapshots | 0 |",
		"| Run id override | starter-smoke |", "| Execution timeout | 5m |",
		"| metrics | no |", "| snapshot before | no |", "| snapshot after | no |",
		"TOPOLOGY_RUNTIME=native", "NATIVE_DATA_DIR=" + filepath.Join(root, ".tmp/native/single/data"),
	} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("missing %q:\n%s", want, out.String())
		}
	}
	var raw bytes.Buffer
	if err := RenderJSON(&raw, plan); err != nil {
		t.Fatal(err)
	}
	var payload struct {
		Fields map[string]string `json:"fields"`
		Phases []Phase           `json:"phases"`
	}
	if err := json.Unmarshal(raw.Bytes(), &payload); err != nil {
		t.Fatal(err)
	}
	if payload.Fields["runtime"] != "native" || payload.Fields["metrics"] != "0" || payload.Fields["snapshot"] != "0" {
		t.Fatalf("unexpected JSON fields: %#v", payload.Fields)
	}
	for _, phase := range payload.Phases {
		switch phase.Name {
		case "snapshot before", "snapshot after", "metrics":
			if phase.Enabled {
				t.Errorf("unexpected enabled phase in JSON: %s", phase.Name)
			}
		}
	}
	for _, unwanted := range []string{"docker compose", "TOPOLOGY_DESCRIPTION=container", "TOPOLOGY_COMPOSE", "not-for-output"} {
		if strings.Contains(out.String(), unwanted) || strings.Contains(raw.String(), unwanted) {
			t.Errorf("unexpected %q in native preview", unwanted)
		}
	}
	if plan.Spec.Values["EXPERIMENT_METRICS"] != "1" {
		t.Fatal("preview changed the spec")
	}
	clear(env)
	plan, err = BuildPreview(root, catalog, "smoke", options)
	if err != nil || plan.Fields["metrics"] != "1" || plan.Fields["snapshot"] != "1" ||
		len(plan.Previews) != 1 || !strings.Contains(plan.Previews[0].Content, "TOPOLOGY_COMPOSE=docker compose") {
		t.Fatalf("default preview changed: %#v, %v", plan, err)
	}
}

func TestPreviewRuntimeConstraints(t *testing.T) {
	root := t.TempDir()
	writeFile(t, root, "configs/default/postgresql.conf", "# default\n")
	writeFile(t, root, "topologies/single.env", "TOPOLOGY_NAME=single\n")
	writeFile(t, root, "workloads/client.env", "WORKLOAD_NAME=client\nWORKLOAD_KIND=pgbench\nPGBENCH_RESET=\"${PGBENCH_RESET:-1}\"\nPGBENCH_INIT=1\nPGBENCH_CLIENTS=3\n")
	writeFile(t, root, "workloads/container.env", "WORKLOAD_NAME=container\nWORKLOAD_KIND=noisia\nNOISIA_WORKLOAD=temp-files\n")
	writeFile(t, root, "experiments/client.env", "EXPERIMENT_NAME=client\nEXPERIMENT_WORKLOAD_SPEC=client\nEXPERIMENT_BACKGROUND_SPECS=client\n")
	writeFile(t, root, "experiments/container.env", "EXPERIMENT_NAME=container\nEXPERIMENT_BACKGROUND_SPECS=container\n")
	writeFile(t, root, "experiments/source.env", "EXPERIMENT_NAME=source\nEXPERIMENT_TOPOLOGY=source-tree\n")
	catalog := speccatalog.New(root)
	env := map[string]string{"PGWORKBENCH_RUNTIME": "native"}
	options := PreviewOptions{Expanded: true, LookupEnv: func(key string) (string, bool) {
		value, ok := env[key]
		return value, ok
	}}
	plan, err := BuildPreview(root, catalog, "client", options)
	if err != nil || len(plan.Previews) != 3 {
		t.Fatalf("native pgbench: %#v, %v", plan, err)
	}
	for _, preview := range plan.Previews[1:] {
		if !strings.Contains(preview.Content, "DROP TABLE IF EXISTS") || !strings.Contains(preview.Content, "-i -s 1") ||
			!strings.Contains(preview.Content, "pgbench -h ${POSTGRES_HOST:-127.0.0.1}") || !strings.Contains(preview.Content, "-c 3") ||
			strings.Contains(preview.Content, "docker compose") {
			t.Fatalf("wrong pgbench adapter: %s", preview.Content)
		}
	}
	for _, spec := range []string{"source", "container"} {
		if _, err := BuildPreview(root, catalog, spec, options); err == nil {
			t.Fatalf("accepted native %s", spec)
		}
	}
	env["PGWORKBENCH_RUNTIME"] = "other"
	if _, err := BuildPreview(root, catalog, "client", options); err == nil {
		t.Fatal("unsupported runtime fell back to Docker")
	}
}

func TestBuildRejectsInvalidExperiment(t *testing.T) {
	root := t.TempDir()
	writeFile(t, root, "experiments/broken.env", "EXPERIMENT_NAME=broken\nEXPERIMENT_TOPOLOGY=missing\n")

	if _, err := Build(speccatalog.New(root), "broken"); err == nil {
		t.Fatal("expected validation error")
	}
}

func TestBuildPreparedUsesInternalResolvedSpec(t *testing.T) {
	spec := speccatalog.Spec{
		Kind: "experiment",
		ID:   "utility/smoke",
		Path: "/internal/.tmp/utility-tests/smoke.env",
		Values: map[string]string{
			"EXPERIMENT_NAME":          "utility smoke",
			"EXPERIMENT_WORKLOAD_SPEC": "utility/smoke",
		},
	}
	plan, err := BuildPrepared(spec)
	if err != nil {
		t.Fatal(err)
	}
	if plan.Spec.ID != "utility/smoke" || plan.Spec.Path != spec.Path || plan.Fields["workload"] != "utility/smoke" {
		t.Fatalf("unexpected prepared plan: %#v", plan)
	}
	for _, invalid := range []speccatalog.Spec{
		{Kind: "workload", ID: "utility/smoke", Path: spec.Path, Values: spec.Values},
		{Kind: "experiment", ID: "", Path: spec.Path, Values: spec.Values},
	} {
		if _, err := BuildPrepared(invalid); err == nil {
			t.Fatalf("accepted invalid prepared spec: %#v", invalid)
		}
	}
}

func writeFile(t *testing.T, root string, rel string, content string) {
	t.Helper()
	path := filepath.Join(root, rel)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}
