package benchmarkab

import (
	"math"
	"path/filepath"
	"testing"

	"github.com/r314tive/postgres-experiment-workbench/internal/benchmarkplan"
	"github.com/r314tive/postgres-experiment-workbench/internal/schemavalidation"
	"github.com/r314tive/postgres-experiment-workbench/internal/speccatalog"
)

// Bind the historical protocol before any trial so its digest also
// appears in the raw effective-settings evidence.
func produceABV40Fixture(t *testing.T) counterbalancedABFixture {
	t.Helper()
	root, options := nativeRunFixture(t)
	options = withDefaults(options)
	catalog := speccatalog.New(root)
	plan, err := benchmarkplan.Build(catalog, "ab/baseline")
	if err != nil {
		t.Fatal(err)
	}
	p, err := BuildProtocol(options.RunID, options.Runtime, options.BaselineSubject, options.CandidateSubject, plan, plan, options)
	if err != nil {
		t.Fatal(err)
	}
	p.SchedulerVersion = SchedulerVersionV40
	p.Digest, err = protocolDigest(p)
	if err != nil {
		t.Fatal(err)
	}
	result, err := runProtocol(root, catalog, plan, plan, p, options)
	if err != nil {
		t.Fatal(err)
	}
	return counterbalancedABFixture{root: root, result: result}
}

func TestABV4SchedulerReplay(t *testing.T) {
	registry, err := schemavalidation.CompileDir(filepath.Join("..", "..", "schemas"))
	if err != nil {
		t.Fatal(err)
	}
	for _, version := range []string{"4.0.0", "4.1.0"} {
		t.Run(version, func(t *testing.T) {
			produce := produceCounterbalancedABFixture
			if version == "4.0.0" {
				produce = produceABV40Fixture
			}
			fixture := produce(t)
			result := fixture.result
			dir := result.ArtifactDir
			if result.SchedulerVersion != version {
				t.Fatalf("scheduler %s", result.SchedulerVersion)
			}
			for _, schema := range []struct{ name, file string }{
				{"benchmark-ab-protocol-v4.schema.json", "protocol.json"},
				{"benchmark-ab-run-v4.schema.json", "result.json"},
			} {
				if err := registry.ValidateJSON(schema.name, readABFile(t, filepath.Join(dir, schema.file))); err != nil {
					t.Fatal(err)
				}
			}
			reject := func(changed Result, want string) {
				t.Helper()
				var err error
				changed.Digest, err = resultDigest(changed)
				if err != nil {
					t.Fatal(err)
				}
				if err := writeResultArtifacts(dir, changed); err != nil {
					t.Fatal(err)
				}
				got, err := Verify(fixture.root, dir)
				if err != nil || got.IsValid() || len(got.Issues) != 1 || got.Issues[0] != want {
					t.Fatalf("want only %q, got %v, %v", want, got.Issues, err)
				}
			}
			// The summary and result digest agree with the altered endpoint. The
			// independently recomputed analysis must reject even one float64 step.
			changed := result
			changed.Analysis.CILowPct = math.Nextafter(result.Analysis.CILowPct, math.Inf(-1))
			reject(changed, "paired analysis does not match independent recomputation")
			changed = result
			if version == "4.0.0" {
				changed.SchedulerVersion = "4.1.0"
			} else {
				changed.SchedulerVersion = "4.0.0"
			}
			reject(changed, "protocol and result versions differ")
		})
	}
}

func TestABSchedulerSelectsOneArithmetic(t *testing.T) {
	p := Protocol{
		SchemaVersion: ProtocolSchemaVersion, Direction: "higher", MinValidUnits: 5,
		Analysis: AnalysisProtocol{BootstrapResamples: 1000, ConfidenceLevel: .95},
	}
	blocks := make([]Block, 10)
	for i := range blocks {
		a, b := 3648., 2131.
		if i%2 != 0 {
			a, b = 2558, 7681
		}
		blocks[i] = Block{Status: "passed", BaselineValue: &a, CandidateValue: &b}
	}
	for _, tc := range []struct {
		version, arch string
		want          uint64
	}{
		{"4.0.0", "arm64", 0x4040387765b444fc},
		{"4.0.0", "amd64", 0x4040387765b444fb},
		{"4.1.0", "arm64", 0x4040387765b444fb},
		{"4.1.0", "amd64", 0x4040387765b444fb},
	} {
		p.SchedulerVersion = tc.version
		a := analyzeBlocks(p, blocks, tc.arch)
		if math.Float64bits(a.CIHighPct) != tc.want || a.Decision != "improved" {
			t.Fatalf("%s/%s: %+v", tc.version, tc.arch, a)
		}
	}
}
