package benchmarkstudy

import (
	"io"
	"time"

	"github.com/r314tive/postgres-experiment-workbench/internal/artifactbundle"
	"github.com/r314tive/postgres-experiment-workbench/internal/benchmarkdesign"
	"github.com/r314tive/postgres-experiment-workbench/internal/benchmarkpaired"
	"github.com/r314tive/postgres-experiment-workbench/internal/benchmarkplan"
	"github.com/r314tive/postgres-experiment-workbench/internal/benchmarkqualify"
	"github.com/r314tive/postgres-experiment-workbench/internal/benchmarkrun"
	"github.com/r314tive/postgres-experiment-workbench/internal/nativetoolchain"
)

const (
	legacyProtocolSchemaVersion = "pgworkbench.benchmark-study-protocol/v1"
	legacyRunSchemaVersion      = "pgworkbench.benchmark-study-run/v1"
	ProtocolSchemaVersion       = "pgworkbench.benchmark-study-protocol/v2"
	RunSchemaVersion            = "pgworkbench.benchmark-study-run/v2"
	ExecutionSchemaVersion      = "pgworkbench.benchmark-study-execution/v1"
	ExecutionPolicy             = "fixed-schedule-stop-on-error-no-retry-or-replacement/v1"
	maxStudyJSONBytes           = 16 << 20
)

type QualificationProtocol struct {
	Policy          benchmarkqualify.Policy `json:"policy"`
	PolicyDigest    string                  `json:"policy_digest"`
	StorageLabel    string                  `json:"storage_label"`
	ClientPlacement string                  `json:"client_placement"`
}

type Protocol struct {
	SchemaVersion         string                         `json:"schema_version"`
	RunID                 string                         `json:"run_id"`
	Runtime               string                         `json:"runtime"`
	Preview               Preview                        `json:"preview"`
	Analysis              benchmarkdesign.AnalysisPlanV2 `json:"analysis"`
	PlanningAssumption    string                         `json:"planning_assumption"`
	ExecutionPolicy       string                         `json:"execution_policy"`
	Qualification         QualificationProtocol          `json:"qualification"`
	MaxBookendGapSeconds  int64                          `json:"max_bookend_gap_seconds"`
	NativeToolchainDigest string                         `json:"native_toolchain_digest"`
	Inputs                artifactbundle.Snapshot        `json:"inputs"`
	CalibrationSources    artifactbundle.Snapshot        `json:"calibration_sources"`
	Digest                string                         `json:"digest"`
}

type Options struct {
	RunID, Runtime       string
	Qualification        benchmarkqualify.InspectOptions
	MaxBookendGapSeconds int64
	SeriesOptions        benchmarkrun.Options
	Stdout, Stderr       io.Writer
	Now                  func() time.Time
	InspectHost          func(benchmarkqualify.InspectOptions) (benchmarkqualify.Artifact, error)
	StopNativeRuntime    func(string, string, func(string) string, io.Writer, io.Writer) error
}

type ExecutionAttempt struct {
	Sequence    int    `json:"sequence"`
	Block       int    `json:"block"`
	Position    int    `json:"position"`
	Role        string `json:"role"`
	Trial       int    `json:"trial"`
	TrialRunID  string `json:"trial_run_id"`
	TrialStatus string `json:"trial_status"`
	Error       string `json:"error"`
}

// The journal is local producer evidence. Verification binds its exact prefix
// to retained trial sources, but does not provide remote execution attestation.
type ExecutionJournal struct {
	SchemaVersion  string             `json:"schema_version"`
	ProtocolDigest string             `json:"protocol_digest"`
	Attempts       []ExecutionAttempt `json:"attempts"`
	TerminalError  string             `json:"terminal_error"`
}

type FileRef struct {
	Path   string `json:"path"`
	Digest string `json:"digest"`
	Size   int64  `json:"size"`
}

type SeriesRef struct {
	Role         string `json:"role"`
	RunID        string `json:"run_id"`
	Ref          string `json:"ref"`
	ResultDigest string `json:"result_digest"`
}

type QualificationResult struct {
	Before     FileRef                            `json:"before"`
	After      FileRef                            `json:"after"`
	Assessment benchmarkqualify.BookendAssessment `json:"assessment"`
}

type Result struct {
	SchemaVersion     string                                      `json:"schema_version"`
	RunID             string                                      `json:"run_id"`
	RunDir            string                                      `json:"run_dir"`
	Protocol          FileRef                                     `json:"protocol"`
	Execution         FileRef                                     `json:"execution"`
	StartedAt         string                                      `json:"started_at"`
	FinishedAt        string                                      `json:"finished_at"`
	Baseline          SeriesRef                                   `json:"baseline"`
	Candidate         SeriesRef                                   `json:"candidate"`
	SourceClosure     artifactbundle.Snapshot                     `json:"source_closure"`
	SourceTreeDigest  string                                      `json:"source_tree_digest"`
	Blocks            []Block                                     `json:"blocks"`
	Analysis          Analysis                                    `json:"analysis"`
	Diagnostics       Diagnostics                                 `json:"diagnostics"`
	Qualification     QualificationResult                         `json:"qualification"`
	EffectiveSettings benchmarkpaired.EffectiveSettingsAssessment `json:"effective_settings"`
	Status            string                                      `json:"status"`
	Decision          string                                      `json:"decision"`
	Reasons           []string                                    `json:"reasons"`
	Digest            string                                      `json:"digest"`
	ArtifactDir       string                                      `json:"-"`
}

type VerifyResult struct {
	Dir    string   `json:"dir"`
	Valid  bool     `json:"valid"`
	Issues []string `json:"issues"`
	Result *Result  `json:"result,omitempty"`
}

func (v VerifyResult) IsValid() bool { return v.Valid && len(v.Issues) == 0 }

type preparedRun struct {
	Dir                    string
	Protocol               Protocol
	Baseline, Candidate    benchmarkplan.Plan
	Journal                ExecutionJournal
	NativeExpectedManifest *nativetoolchain.Manifest
}
