package benchmarkdesign

import (
	"archive/tar"
	"compress/gzip"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/r314tive/postgres-experiment-workbench/internal/benchmarkaa"
	metricstest "github.com/r314tive/postgres-experiment-workbench/internal/benchmarkmetrics/testfixture"
	"github.com/r314tive/postgres-experiment-workbench/internal/benchmarkqualify"
	"github.com/r314tive/postgres-experiment-workbench/internal/benchmarkrun"
	"github.com/r314tive/postgres-experiment-workbench/internal/evidence"
	"github.com/r314tive/postgres-experiment-workbench/internal/experimentrun"
	"github.com/r314tive/postgres-experiment-workbench/internal/nativetoolchain"
	"github.com/r314tive/postgres-experiment-workbench/internal/runstate"
	"github.com/r314tive/postgres-experiment-workbench/internal/runverify"
	"github.com/r314tive/postgres-experiment-workbench/internal/speccatalog"
)

type designAAFixture struct {
	root   string
	result benchmarkaa.Result
}

func testDesignOptionsV2(id string) Options {
	options := testDesignOptions(id)
	options.BootstrapResamples = 0
	options.AnalysisSeed = 0
	options.AssumeIndependentNormalCenters = true
	return options
}

func produceDesignAAFixture(t *testing.T, runID string) designAAFixture {
	t.Helper()
	root := canonicalDesignTempDir(t)
	writeDesignAACatalog(t, root)
	options := syntheticDesignAAOptions(t)
	options.RunID = runID
	result, err := benchmarkaa.Run(root, speccatalog.New(root), "aa/calibration", options)
	if err != nil {
		t.Fatal(err)
	}
	assertValidCompletedDesignAA(t, root, result)
	return designAAFixture{root: root, result: result}
}

func produceAdditionalDesignAAFixture(t *testing.T, root, runID string) designAAFixture {
	t.Helper()
	options := syntheticDesignAAOptions(t)
	options.RunID = runID
	result, err := benchmarkaa.Run(root, speccatalog.New(root), "aa/calibration", options)
	if err != nil {
		t.Fatal(err)
	}
	assertValidCompletedDesignAA(t, root, result)
	return designAAFixture{root: root, result: result}
}

func produceIncompleteDesignAAFixture(t *testing.T, runID string) designAAFixture {
	t.Helper()
	root := canonicalDesignTempDir(t)
	writeDesignAACatalog(t, root)
	options := syntheticDesignAAOptions(t)
	options.RunID = runID
	calls := 0
	options.SeriesOptions.RunExperiment = func(root string, catalog speccatalog.Catalog, input string, runOptions experimentrun.Options) (experimentrun.Result, error) {
		calls++
		if calls == 5 {
			return syntheticDesignAAFailedExperiment(root, catalog, input, runOptions)
		}
		return syntheticDesignAAExperiment(root, catalog, input, runOptions)
	}
	result, runErr := benchmarkaa.Run(root, speccatalog.New(root), "aa/calibration", options)
	if runErr == nil || result.ArtifactDir == "" || result.Status == "completed" {
		t.Fatalf("synthetic incomplete A/A did not retain a terminal artifact: result=%#v err=%v", result, runErr)
	}
	verification, err := benchmarkaa.Verify(root, result.ArtifactDir)
	if err != nil {
		t.Fatal(err)
	}
	if !verification.IsValid() || verification.Result == nil || verification.Result.Status == "completed" {
		t.Fatalf("synthetic incomplete A/A is not independently valid: %#v", verification)
	}
	return designAAFixture{root: root, result: result}
}

func canonicalDesignTempDir(t *testing.T) string {
	t.Helper()
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	return root
}

func assertValidCompletedDesignAA(t *testing.T, root string, result benchmarkaa.Result) {
	t.Helper()
	if result.Status != "completed" || result.Conclusion != benchmarkaa.DiagnosticConclusion || result.Diagnostics.Status != "complete" || len(result.Blocks) != 10 {
		t.Fatalf("synthetic A/A producer did not close the contract: %#v", result)
	}
	verification, err := benchmarkaa.Verify(root, result.ArtifactDir)
	if err != nil {
		t.Fatal(err)
	}
	if !verification.IsValid() {
		t.Fatalf("synthetic A/A fixture is invalid: %v", verification.Issues)
	}
}

func syntheticDesignAAOptions(t *testing.T) benchmarkaa.Options {
	t.Helper()
	memory, storage, load := 10.0, 10.0, 1.0
	return benchmarkaa.Options{
		Runtime:              "native",
		RunID:                "design-aa-calibration",
		Subject:              "default-128mb",
		ArmALabel:            "replicate-a",
		ArmBLabel:            "replicate-b",
		BootstrapResamples:   1000,
		ConfidenceLevel:      0.95,
		Seed:                 42,
		MaxBookendGapSeconds: 7200,
		Qualification: benchmarkqualify.InspectOptions{
			StorageLabel:    "postgres-data",
			ClientPlacement: "same-host",
			Policy: benchmarkqualify.Policy{
				Strict: true, MinMemoryAvailablePct: &memory, MinStorageAvailablePct: &storage,
				MaxLoad1PerCPU: &load, RequiredClocksource: "tsc", RequiredGovernor: "performance",
				RequiredClientPlacement: "same-host",
			},
		},
		InspectHost: syntheticDesignAAQualification,
		StopNativeRuntime: func(string, string, func(string) string, io.Writer, io.Writer) error {
			return nil
		},
		Now:    newDesignAAFixtureClock(time.Date(2026, 8, 12, 0, 0, 0, 0, time.UTC)),
		Stdout: io.Discard,
		Stderr: io.Discard,
		SeriesOptions: benchmarkrun.Options{
			EngineVersion: "0.3.0", EngineCommit: strings.Repeat("a", 40),
			NativeBindir: fakeDesignAAToolchain(t), Getenv: func(string) string { return "" },
			RunExperiment: syntheticDesignAAExperiment, VerifyRun: runverify.Verify,
		},
	}
}

func writeDesignAACatalog(t *testing.T, root string) {
	t.Helper()
	writeDesignFile(t, filepath.Join(root, "topologies", "single.env"), "TOPOLOGY_NAME=single\nTOPOLOGY_SERVICES=postgres\n", 0o644)
	writeDesignFile(t, filepath.Join(root, "experiments", "benchmarks", "pgbench.env"), "EXPERIMENT_NAME=Synthetic_A_A_benchmark\nEXPERIMENT_TOPOLOGY=single\n", 0o644)
	writeDesignFile(t, filepath.Join(root, "workloads", "pgbench", "tpcb.env"), "WORKLOAD_NAME=Synthetic_pgbench\nWORKLOAD_KIND=pgbench\nPGBENCH_MODE=builtin\n", 0o644)
	writeDesignFile(t, filepath.Join(root, "configs", "default", "postgresql.conf"), "shared_buffers = '128MB'\n", 0o644)
	spec := strings.Join([]string{
		"BENCHMARK_NAME=Synthetic_counterbalanced_A_A",
		"BENCHMARK_CLASS=measurement",
		"BENCHMARK_DRIVER=pgbench",
		"BENCHMARK_EXPERIMENT_SPEC=benchmarks/pgbench",
		"BENCHMARK_WORKLOAD_SPEC=pgbench/tpcb",
		"BENCHMARK_MODE=fixed-time",
		"BENCHMARK_SCALE=1",
		"BENCHMARK_CLIENTS=2",
		"BENCHMARK_THREADS=1",
		"BENCHMARK_WARMUP_SECONDS=0",
		"BENCHMARK_MEASURE_SECONDS=30",
		"BENCHMARK_TRIALS=10",
		"BENCHMARK_MIN_VALID_TRIALS=10",
		"BENCHMARK_RESET_POLICY=rebuild-per-trial",
		"BENCHMARK_CACHE_REGIME=uncontrolled",
		"BENCHMARK_STATISTICS_RESET_POLICY=none",
		"BENCHMARK_STATISTICS_RESET_BOUNDARY=none",
		"BENCHMARK_COLLECTORS='pgbench-driver postgresql-sampler-v1'",
		"BENCHMARK_COLLECTOR_INTERVAL_SECONDS=1",
		"BENCHMARK_COLLECTOR_OVERHEAD_MODE=included-unquantified",
		"BENCHMARK_CLIENT_PLACEMENT=same-host",
		"BENCHMARK_RESOURCE_BUDGET_MODE=unbounded",
		"BENCHMARK_PRIMARY_METRIC=pgbench.tps",
		"BENCHMARK_DIRECTION=higher",
		"BENCHMARK_MAX_CV_PCT=100",
		"BENCHMARK_REGRESSION_THRESHOLD_PCT=5",
		"BENCHMARK_CONNECT_PER_TRANSACTION=0",
		"BENCHMARK_PROTOCOL=simple",
		"BENCHMARK_LOG_TRANSACTIONS=1",
		"BENCHMARK_LOG_SAMPLE_RATE=0.001",
		"BENCHMARK_ALLOWED_SUBJECT_DIFFERENCES=pg_config",
		"BENCHMARK_PG_CONFIG=default",
	}, "\n") + "\n"
	writeDesignFile(t, filepath.Join(root, "benchmarks", "aa", "calibration.env"), spec, 0o644)
}

func syntheticDesignAAExperiment(root string, _ speccatalog.Catalog, input string, options experimentrun.Options) (experimentrun.Result, error) {
	environment := designEnvMap(options.Env)
	phaseStart := options.Now().UTC()
	phaseFinish := phaseStart.Add(30 * time.Second)
	verdictStart := phaseStart.Add(time.Second)
	verdictFinish := phaseFinish.Add(-time.Second)
	runDir := filepath.Join(root, "runs", options.RunID)
	phasePath := environment["PGWORKBENCH_BENCHMARK_PHASE_FILE"]
	if phasePath == "" {
		return experimentrun.Result{}, fmt.Errorf("synthetic A/A experiment has no phase journal")
	}
	if err := writeSyntheticDesignAAPhases(phasePath, runDir, options.RunID, environment["PGWORKBENCH_BENCHMARK_TRIAL"], phaseStart, phaseFinish); err != nil {
		return experimentrun.Result{}, err
	}
	if err := os.Mkdir(filepath.Join(runDir, "hooks"), 0o755); err != nil {
		return experimentrun.Result{}, err
	}
	effectiveSettings := strings.Join([]string{
		"run_id\tprotocol_digest\ttrial\tcaptured_at\tserver_version_num\tname\tsetting\tunit\tsource\tpending_restart\tcontext",
		strings.Join([]string{options.RunID, environment["PGWORKBENCH_AB_PROTOCOL_DIGEST"], environment["PGWORKBENCH_BENCHMARK_TRIAL"], phaseStart.Format(time.RFC3339Nano), "170009", "shared_buffers", "16384", "8kB", "configuration file", "f", "postmaster"}, "\t"),
	}, "\n") + "\n"
	if err := os.WriteFile(filepath.Join(runDir, "artifacts", "benchmark", "effective-pg-settings.tsv"), []byte(effectiveSettings), 0o600); err != nil {
		return experimentrun.Result{}, err
	}

	experimentPath := filepath.Join(root, "experiments", "benchmarks", "pgbench.env")
	experimentDigest, err := evidence.DigestFile(experimentPath)
	if err != nil {
		return experimentrun.Result{}, err
	}
	manifest := runstate.Manifest{
		RunID: options.RunID, StartedAt: verdictStart.Format(time.RFC3339Nano),
		ExperimentSpec: experimentPath, ExperimentSpecID: input, ExperimentSpecRef: "experiments/benchmarks/pgbench.env", ExperimentSpecDigest: experimentDigest,
		SourceSpecKind: environment["PGWORKBENCH_SOURCE_SPEC_KIND"], SourceSpecID: environment["PGWORKBENCH_SOURCE_SPEC_ID"], SourceSpecRef: environment["PGWORKBENCH_SOURCE_SPEC_REF"], SourceSpecDigest: environment["PGWORKBENCH_SOURCE_SPEC_DIGEST"],
		ExecutionParametersDigest: runstate.EffectiveParametersDigest(func(key string) string { return environment[key] }),
		Runtime:                   options.Runtime, EngineVersion: options.EngineVersion, EngineCommit: options.EngineCommit,
		PackID: options.PackID, PackVersion: options.PackVersion, PackDigest: options.PackDigest,
		RuntimeFingerprintStatus: runstate.RuntimeFingerprintObserved, RuntimeFingerprintTarget: "primary", RuntimeOS: "linux", RuntimeArch: "amd64",
		PostgresServerVersionNum: "170009", PostgresServerMajor: "17", RuntimeFingerprintAt: verdictStart.Format(time.RFC3339Nano),
		ExperimentName: "Synthetic A/A benchmark trial", ExperimentTopology: environment["EXPERIMENT_TOPOLOGY"], ExperimentPGConfig: environment["EXPERIMENT_PG_CONFIG"],
		Profile: environment["EXPERIMENT_PROFILE"], DatasetSpec: environment["EXPERIMENT_DATASET_SPEC"], ProfileSize: environment["EXPERIMENT_PROFILE_SIZE"], WorkloadSpec: environment["EXPERIMENT_WORKLOAD_SPEC"],
		BackgroundSpecs: environment["EXPERIMENT_BACKGROUND_SPECS"], MetricsEnabled: environment["EXPERIMENT_METRICS"], MetricsSamples: environment["EXPERIMENT_METRICS_SAMPLES"],
	}
	if err := runstate.WriteManifest(runDir, manifest); err != nil {
		return experimentrun.Result{}, err
	}
	if err := runstate.WriteVerdict(runDir, runstate.Verdict{RunID: options.RunID, Status: runstate.VerdictStatusPassed, Message: "synthetic A/A benchmark trial passed", StartedAt: verdictStart.Format(time.RFC3339Nano), FinishedAt: verdictFinish.Format(time.RFC3339Nano), ExperimentSpecID: input}); err != nil {
		return experimentrun.Result{}, err
	}
	if err := os.MkdirAll(filepath.Join(runDir, "driver", "pgbench-raw"), 0o755); err != nil {
		return experimentrun.Result{}, err
	}
	metricTimes := make([]string, int(phaseFinish.Sub(phaseStart)/time.Second)+1)
	for index := range metricTimes {
		metricTimes[index] = phaseStart.Add(time.Duration(index) * time.Second).Format(time.RFC3339Nano)
	}
	if err := os.WriteFile(filepath.Join(runDir, "metrics.csv"), metricstest.CSV(metricTimes, "postgres"), 0o644); err != nil {
		return experimentrun.Result{}, err
	}
	summary := strings.Join([]string{
		"pgbench (17.9, server 17.9)",
		"transaction type: <builtin: TPC-B (sort of)>",
		"scaling factor: 1", "query mode: simple", "number of clients: 2", "number of threads: 1", "maximum number of tries: 1", "duration: 30 s",
		"number of transactions actually processed: 3000", "number of failed transactions: 0 (0.000%)", "latency average = 20.000000 ms", "initial connection time = 2.000 ms", "tps = 100.000000 (without initial connection time)",
	}, "\n") + "\n"
	if err := os.WriteFile(filepath.Join(runDir, "driver", "pgbench-summary.log"), []byte(summary), 0o644); err != nil {
		return experimentrun.Result{}, err
	}
	if err := os.WriteFile(filepath.Join(runDir, "stdout.log"), []byte(fmt.Sprintf("pgworkbench_benchmark_target=direct-postgres endpoint_contract=pgworkbench.pgbench-target/direct-postgres/v1 driver_service=native-host endpoint_host=%s endpoint_port=%s driver_image_id=not-applicable target_image_id=not-applicable\n", environment["POSTGRES_HOST"], environment["POSTGRES_PORT"])), 0o644); err != nil {
		return experimentrun.Result{}, err
	}
	rawLog := fmt.Sprintf("0 1 100 0 %d 780769\n1 1 200 0 %d 781111\n", phaseStart.Unix(), phaseStart.Unix())
	if err := os.WriteFile(filepath.Join(runDir, "driver", "pgbench-raw", "pgbench_log.1"), []byte(rawLog), 0o644); err != nil {
		return experimentrun.Result{}, err
	}
	return experimentrun.Result{
		SchemaVersion: experimentrun.SchemaVersion, ExperimentSpec: input, ExperimentName: "Synthetic A/A benchmark trial",
		SpecPath: experimentPath, SpecSHA256: experimentDigest, Runtime: options.Runtime, Topology: "single", RunID: options.RunID, RunDir: runDir,
		EngineVersion: options.EngineVersion, EngineCommit: options.EngineCommit, StartedAt: verdictStart.Format(time.RFC3339Nano), FinishedAt: verdictFinish.Format(time.RFC3339Nano),
		DurationMS: verdictFinish.Sub(verdictStart).Milliseconds(), ExitCode: 0, Status: "passed",
	}, nil
}

func syntheticDesignAAFailedExperiment(root string, catalog speccatalog.Catalog, input string, options experimentrun.Options) (experimentrun.Result, error) {
	result, err := syntheticDesignAAExperiment(root, catalog, input, options)
	if err != nil {
		return result, err
	}
	environment := designEnvMap(options.Env)
	phasePath := environment["PGWORKBENCH_BENCHMARK_PHASE_FILE"]
	content, err := os.ReadFile(phasePath)
	if err != nil {
		return result, err
	}
	lines := strings.Split(strings.TrimSuffix(string(content), "\n"), "\n")
	found := false
	for index, line := range lines {
		if strings.Contains(line, "\tcleanup\tpassed\t") {
			lines[index] = strings.TrimSuffix(strings.Replace(line, "\tcleanup\tpassed\t", "\tcleanup\tfailed\t", 1), "\t") + "\tsynthetic failure"
			found = true
			break
		}
	}
	if !found {
		return result, fmt.Errorf("synthetic A/A cleanup phase was not found")
	}
	failedPhases := []byte(strings.Join(lines, "\n") + "\n")
	for _, path := range []string{phasePath, filepath.Join(root, "runs", options.RunID, "artifacts", "benchmark", "phases.tsv")} {
		if err := os.WriteFile(path, failedPhases, 0o600); err != nil {
			return result, err
		}
	}
	if err := runstate.WriteVerdict(filepath.Join(root, "runs", options.RunID), runstate.Verdict{
		RunID: options.RunID, Status: runstate.VerdictStatusFailed, Message: "synthetic A/A benchmark trial failed",
		StartedAt: result.StartedAt, FinishedAt: result.FinishedAt, ExperimentSpecID: input, WorkloadExit: 1,
	}); err != nil {
		return result, err
	}
	result.Status = "failed"
	result.ExitCode = 1
	return result, fmt.Errorf("synthetic A/A trial failure")
}

func fakeDesignAAToolchain(t *testing.T) string {
	t.Helper()
	bindir := filepath.Join(t.TempDir(), "bin")
	if err := os.Mkdir(bindir, 0o755); err != nil {
		t.Fatal(err)
	}
	for _, name := range nativetoolchain.RequiredExecutableNames() {
		if err := os.WriteFile(filepath.Join(bindir, name), []byte("#!/bin/sh\necho '"+name+" (PostgreSQL) synthetic-aa'\n"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	return bindir
}

func syntheticDesignAAQualification(options benchmarkqualify.InspectOptions) (benchmarkqualify.Artifact, error) {
	if options.StorageLabel != "postgres-data" || options.ClientPlacement != "same-host" || options.Policy.MinMemoryAvailablePct == nil || *options.Policy.MinMemoryAvailablePct != 10 || options.Policy.MinStorageAvailablePct == nil || *options.Policy.MinStorageAvailablePct != 10 || options.Policy.MaxLoad1PerCPU == nil || *options.Policy.MaxLoad1PerCPU != 1 || options.Policy.RequiredClocksource != "tsc" || options.Policy.RequiredGovernor != "performance" || options.Policy.RequiredClientPlacement != "same-host" {
		return benchmarkqualify.Artifact{}, fmt.Errorf("unexpected synthetic A/A qualification protocol")
	}
	logicalCPUs, total, available, runnable, processes := uint64(8), uint64(1000), uint64(800), uint64(1), uint64(100)
	memoryPct, storagePct, load, loadPerCPU, loadHeadroom := 80.0, 80.0, 0.8, 0.1, 90.0
	snapshot := benchmarkqualify.Snapshot{
		Platform: benchmarkqualify.PlatformSnapshot{OS: observedDesignString("linux", "runtime"), Architecture: observedDesignString("amd64", "runtime"), Kernel: observedDesignString("6.1.0-synthetic", "procfs")},
		CPU:      benchmarkqualify.CPUSnapshot{Model: observedDesignString("Synthetic-CPU", "procfs"), LogicalCPUs: benchmarkqualify.UintObservation{Availability: benchmarkqualify.AvailabilityObserved, Value: &logicalCPUs, Source: "runtime"}},
		Memory:   benchmarkqualify.CapacitySnapshot{TotalBytes: benchmarkqualify.UintObservation{Availability: benchmarkqualify.AvailabilityObserved, Value: &total, Source: "procfs"}, AvailableBytes: benchmarkqualify.UintObservation{Availability: benchmarkqualify.AvailabilityObserved, Value: &available, Source: "procfs"}, AvailablePct: benchmarkqualify.NumberObservation{Availability: benchmarkqualify.AvailabilityObserved, Value: &memoryPct, Source: "derived"}},
		Storage:  benchmarkqualify.StorageSnapshot{Label: "postgres-data", Filesystem: observedDesignString("ext4", "statfs"), TotalBytes: benchmarkqualify.UintObservation{Availability: benchmarkqualify.AvailabilityObserved, Value: &total, Source: "statfs"}, AvailableBytes: benchmarkqualify.UintObservation{Availability: benchmarkqualify.AvailabilityObserved, Value: &available, Source: "statfs"}, AvailablePct: benchmarkqualify.NumberObservation{Availability: benchmarkqualify.AvailabilityObserved, Value: &storagePct, Source: "derived"}},
		Clock:    benchmarkqualify.ClockSnapshot{Clocksource: observedDesignString("tsc", "sysfs")}, Power: benchmarkqualify.PowerSnapshot{Governors: benchmarkqualify.StringListObservation{Availability: benchmarkqualify.AvailabilityObserved, Values: []string{"performance"}, Source: "sysfs"}},
		Thermal: benchmarkqualify.ThermalSnapshot{MaxCelsius: benchmarkqualify.NumberObservation{Availability: benchmarkqualify.AvailabilityUnavailable, Source: "sysfs"}}, Client: benchmarkqualify.ClientSnapshot{Placement: observedDesignString("same-host", "operator")},
		Interference: benchmarkqualify.InterferenceSnapshot{Load1: benchmarkqualify.NumberObservation{Availability: benchmarkqualify.AvailabilityObserved, Value: &load, Source: "procfs"}, Load1PerCPU: benchmarkqualify.NumberObservation{Availability: benchmarkqualify.AvailabilityObserved, Value: &loadPerCPU, Source: "derived"}, RunnableProcesses: benchmarkqualify.UintObservation{Availability: benchmarkqualify.AvailabilityObserved, Value: &runnable, Source: "procfs"}, ProcessCount: benchmarkqualify.UintObservation{Availability: benchmarkqualify.AvailabilityObserved, Value: &processes, Source: "procfs"}},
		Headroom:     benchmarkqualify.HeadroomSnapshot{LoadCapacityPct: benchmarkqualify.NumberObservation{Availability: benchmarkqualify.AvailabilityObserved, Value: &loadHeadroom, Source: "derived"}, MemoryPct: benchmarkqualify.NumberObservation{Availability: benchmarkqualify.AvailabilityObserved, Value: &memoryPct, Source: "derived"}, StoragePct: benchmarkqualify.NumberObservation{Availability: benchmarkqualify.AvailabilityObserved, Value: &storagePct, Source: "derived"}},
	}
	artifact := benchmarkqualify.Artifact{
		SchemaVersion: benchmarkqualify.SchemaVersion, ArtifactType: benchmarkqualify.ArtifactType, CollectorVersion: benchmarkqualify.CollectorVersion,
		RecordedAt: options.RecordedAt.UTC().Format(time.RFC3339Nano),
		Assurance:  benchmarkqualify.Assurance{EvidenceOrigin: benchmarkqualify.EvidenceOriginOperatorRecorded, Signed: false, DigestPurpose: benchmarkqualify.DigestPurposeIntegrityOnly, VerificationScope: benchmarkqualify.VerificationScopeRecordedOnly},
		Snapshot:   snapshot, Policy: options.Policy,
		Checks: []benchmarkqualify.Check{
			{Gate: "min_memory_available_pct", Status: benchmarkqualify.CheckPassed, Observation: "80", Requirement: ">= 10"},
			{Gate: "min_storage_available_pct", Status: benchmarkqualify.CheckPassed, Observation: "80", Requirement: ">= 10"},
			{Gate: "max_load_1m_per_cpu", Status: benchmarkqualify.CheckPassed, Observation: "0.1", Requirement: "<= 1"},
			{Gate: "required_clocksource", Status: benchmarkqualify.CheckPassed, Observation: "tsc", Requirement: "= tsc"},
			{Gate: "required_governor", Status: benchmarkqualify.CheckPassed, Observation: "[performance]", Requirement: "contains performance"},
			{Gate: "required_client_placement", Status: benchmarkqualify.CheckPassed, Observation: "same-host", Requirement: "= same-host"},
		}, Verdict: benchmarkqualify.VerdictQualified, Reasons: []string{},
	}
	var err error
	artifact.SnapshotDigest, err = designJSONDigest(artifact.Snapshot)
	if err != nil {
		return benchmarkqualify.Artifact{}, err
	}
	digestView := artifact
	digestView.Digest = ""
	artifact.Digest, err = designJSONDigest(digestView)
	if err != nil {
		return benchmarkqualify.Artifact{}, err
	}
	if checked := benchmarkqualify.Verify(artifact); !checked.Valid {
		return benchmarkqualify.Artifact{}, fmt.Errorf("synthetic qualification fixture is invalid: %s", strings.Join(checked.Issues, "; "))
	}
	return artifact, nil
}

func writeSyntheticDesignAAPhases(path, runDir, runID, trial string, started, finished time.Time) error {
	start, finish := started.Format(time.RFC3339Nano), finished.Format(time.RFC3339Nano)
	prefix := runID + "\t" + trial + "\t"
	content := strings.Join([]string{
		fmt.Sprintf("%s1\tpreflight\tpassed\t%s\t%s\t", prefix, start, start),
		fmt.Sprintf("%s2\tprepare\tpassed\t%s\t%s\t", prefix, start, start),
		fmt.Sprintf("%s3\tstabilize\tskipped\t%s\t%s\tno stabilization gate declared", prefix, start, start),
		fmt.Sprintf("%s4\tpre-warmup-control\tskipped\t%s\t%s\tprotocol controls are not enabled", prefix, start, start),
		fmt.Sprintf("%s5\twarmup\tskipped\t%s\t%s\tzero warmup duration", prefix, start, start),
		fmt.Sprintf("%s6\tpre-measure-control\tskipped\t%s\t%s\tprotocol controls are not enabled", prefix, start, start),
		fmt.Sprintf("%s7\tmeasure\tpassed\t%s\t%s\t", prefix, start, finish),
		fmt.Sprintf("%s8\tcooldown\tpassed\t%s\t%s\t", prefix, finish, finish),
		fmt.Sprintf("%s9\tvalidate\tpassed\t%s\t%s\t", prefix, finish, finish),
		fmt.Sprintf("%s10\tcollect\tpassed\t%s\t%s\t", prefix, finish, finish),
		fmt.Sprintf("%s11\tcleanup\tpassed\t%s\t%s\t", prefix, finish, finish),
	}, "\n") + "\n"
	primary := filepath.Join(runDir, "artifacts", "benchmark", "phases.tsv")
	if err := os.MkdirAll(filepath.Dir(primary), 0o755); err != nil {
		return err
	}
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		return err
	}
	return os.WriteFile(primary, []byte(content), 0o600)
}

func newDesignAAFixtureClock(initial time.Time) func() time.Time {
	current := initial
	return func() time.Time {
		value := current
		current = current.Add(time.Minute)
		return value
	}
}

func designEnvMap(values []string) map[string]string {
	result := make(map[string]string, len(values))
	for _, value := range values {
		key, item, ok := strings.Cut(value, "=")
		if ok {
			result[key] = item
		}
	}
	return result
}

func observedDesignString(value, source string) benchmarkqualify.StringObservation {
	return benchmarkqualify.StringObservation{Availability: benchmarkqualify.AvailabilityObserved, Value: value, Source: source}
}

func designJSONDigest(value any) (string, error) {
	content, err := json.Marshal(value)
	if err != nil {
		return "", err
	}
	return evidence.DigestBytes(content), nil
}

func writeDesignFile(t *testing.T, path, content string, mode os.FileMode) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), mode); err != nil {
		t.Fatal(err)
	}
}

func readDesignJSON(t *testing.T, path string, value any) {
	t.Helper()
	content, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(content, value); err != nil {
		t.Fatal(err)
	}
}

func writeDesignJSON(t *testing.T, path string, value any) {
	t.Helper()
	content, err := json.MarshalIndent(value, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, append(content, '\n'), 0o644); err != nil {
		t.Fatal(err)
	}
}

func readDesignFile(t *testing.T, path string) []byte {
	t.Helper()
	content, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return content
}

func extractDesignBundle(t *testing.T, archivePath, destination string) string {
	t.Helper()
	if err := os.MkdirAll(destination, 0o755); err != nil {
		t.Fatal(err)
	}
	input, err := os.Open(archivePath)
	if err != nil {
		t.Fatal(err)
	}
	defer input.Close()
	gzipReader, err := gzip.NewReader(input)
	if err != nil {
		t.Fatal(err)
	}
	defer gzipReader.Close()
	reader := tar.NewReader(gzipReader)
	var rootName string
	for {
		header, err := reader.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		clean := filepath.Clean(filepath.FromSlash(header.Name))
		if filepath.IsAbs(clean) || clean == ".." || strings.HasPrefix(clean, ".."+string(filepath.Separator)) {
			t.Fatalf("archive contains unsafe path %q", header.Name)
		}
		parts := strings.Split(filepath.ToSlash(clean), "/")
		if rootName == "" {
			rootName = parts[0]
		} else if parts[0] != rootName {
			t.Fatalf("archive contains multiple roots: %q and %q", rootName, parts[0])
		}
		path := filepath.Join(destination, clean)
		switch header.Typeflag {
		case tar.TypeDir:
			if err := os.MkdirAll(path, os.FileMode(header.Mode)); err != nil {
				t.Fatal(err)
			}
			if err := os.Chmod(path, os.FileMode(header.Mode)); err != nil {
				t.Fatal(err)
			}
		case tar.TypeReg:
			if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
				t.Fatal(err)
			}
			file, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, os.FileMode(header.Mode))
			if err != nil {
				t.Fatal(err)
			}
			_, copyErr := io.Copy(file, reader)
			closeErr := file.Close()
			if copyErr != nil || closeErr != nil {
				t.Fatalf("extract %s: copy=%v close=%v", header.Name, copyErr, closeErr)
			}
			if err := os.Chmod(path, os.FileMode(header.Mode)); err != nil {
				t.Fatal(err)
			}
		default:
			t.Fatalf("archive contains unsupported entry %q type %d", header.Name, header.Typeflag)
		}
	}
	if rootName == "" {
		t.Fatal("archive is empty")
	}
	return filepath.Join(destination, rootName)
}

func assertCanonicalDesignArchive(t *testing.T, archivePath, rootName string, epoch time.Time) {
	t.Helper()
	input, err := os.Open(archivePath)
	if err != nil {
		t.Fatal(err)
	}
	defer input.Close()
	gzipReader, err := gzip.NewReader(input)
	if err != nil {
		t.Fatal(err)
	}
	defer gzipReader.Close()
	if !gzipReader.ModTime.Equal(epoch) || gzipReader.OS != 255 || gzipReader.Name != "" || gzipReader.Comment != "" {
		t.Fatalf("archive gzip header is not canonical: time=%s os=%d name=%q comment=%q", gzipReader.ModTime, gzipReader.OS, gzipReader.Name, gzipReader.Comment)
	}
	reader := tar.NewReader(gzipReader)
	seen := make(map[string]struct{})
	entries := 0
	for {
		header, err := reader.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		entries++
		if _, duplicate := seen[header.Name]; duplicate {
			t.Fatalf("archive contains duplicate entry %q", header.Name)
		}
		seen[header.Name] = struct{}{}
		clean := filepath.ToSlash(filepath.Clean(filepath.FromSlash(header.Name)))
		if filepath.IsAbs(filepath.FromSlash(header.Name)) || clean == ".." || strings.HasPrefix(clean, "../") || header.Name != rootName && !strings.HasPrefix(header.Name, rootName+"/") {
			t.Fatalf("archive entry is outside its single portable root: %q", header.Name)
		}
		if header.Uid != 0 || header.Gid != 0 || header.Uname != "root" || header.Gname != "root" || !header.ModTime.Equal(epoch) || !header.AccessTime.IsZero() || !header.ChangeTime.IsZero() {
			t.Fatalf("archive metadata is not canonical: %#v", header)
		}
		switch header.Typeflag {
		case tar.TypeDir:
			if header.Mode != 0o755 || header.Size != 0 {
				t.Fatalf("archive directory mode/size is not canonical: %#v", header)
			}
		case tar.TypeReg:
			if header.Mode != 0o644 || header.Size < 0 {
				t.Fatalf("archive file mode/size is not canonical: %#v", header)
			}
		default:
			t.Fatalf("archive contains link or special entry %q type=%d", header.Name, header.Typeflag)
		}
	}
	if entries == 0 {
		t.Fatal("archive contains no entries")
	}
}
