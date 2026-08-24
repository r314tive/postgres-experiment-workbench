// Package benchmarkaa implements a counterbalanced PostgreSQL A/A calibration
// lifecycle. It runs one immutable benchmark subject as two independent arms
// and reports diagnostics only; it never emits a performance decision.
package benchmarkaa

import (
	"io"
	"time"

	"github.com/r314tive/postgres-experiment-workbench/internal/benchmarkqualify"
	"github.com/r314tive/postgres-experiment-workbench/internal/benchmarkrun"
)

const (
	ProtocolSchemaVersion = "pgworkbench.benchmark-aa-protocol/v1"
	ProtocolArtifactType  = "pgworkbench.benchmark-aa-protocol"
	RunSchemaVersion      = "pgworkbench.benchmark-aa-run/v1"
	RunArtifactType       = "pgworkbench.benchmark-aa-run"
	SchedulerVersion      = "1.0.0"
	DiagnosticsVersion    = "1.0.0"
	DiagnosticConclusion  = "diagnostic-only"
	SourceClosureVersion  = "pgworkbench.benchmark-aa-source-closure/v1"
	SourceClosureScope    = "arm-series-and-distinct-linked-runs"

	RoleArmA = "arm_a"
	RoleArmB = "arm_b"
)

type NativeToolchainIdentity struct {
	ManifestRef     string `json:"manifest_ref"`
	Digest          string `json:"digest"`
	PostgresVersion string `json:"postgres_version"`
	PgbenchVersion  string `json:"pgbench_version"`
	PsqlVersion     string `json:"psql_version"`
	SourceCommit    string `json:"source_commit"`
	BuildProvenance string `json:"build_provenance"`
}

type SubjectIdentity struct {
	Benchmark       string                   `json:"benchmark"`
	Subject         string                   `json:"subject"`
	ProtocolDigest  string                   `json:"protocol_digest"`
	PGConfig        string                   `json:"pg_config"`
	PGConfigDigest  string                   `json:"pg_config_digest"`
	NativeToolchain *NativeToolchainIdentity `json:"native_toolchain,omitempty"`
}

type ArmProtocol struct {
	Role        string `json:"role"`
	Label       string `json:"label"`
	SeriesRunID string `json:"series_run_id"`
}

type AnalysisProtocol struct {
	AlgorithmVersion   string  `json:"algorithm_version"`
	BootstrapMethod    string  `json:"bootstrap_method"`
	BootstrapResamples int     `json:"bootstrap_resamples"`
	ConfidenceLevel    float64 `json:"confidence_level"`
	Seed               uint64  `json:"seed"`
	DispersionMethod   string  `json:"dispersion_method"`
	OrderEffectMethod  string  `json:"order_effect_method"`
	TimeTrendMethod    string  `json:"time_trend_method"`
}

type QualificationProtocol struct {
	Policy          benchmarkqualify.Policy `json:"policy"`
	PolicyDigest    string                  `json:"policy_digest"`
	StorageLabel    string                  `json:"storage_label"`
	ClientPlacement string                  `json:"client_placement"`
}

type EffectiveSettingsProtocol struct {
	ParserVersion           string   `json:"parser_version"`
	SourcePath              string   `json:"source_path"`
	Names                   []string `json:"names"`
	RequireCrossArmEquality bool     `json:"require_cross_arm_equality"`
}

type Protocol struct {
	SchemaVersion        string                    `json:"schema_version"`
	ArtifactType         string                    `json:"artifact_type"`
	SchedulerVersion     string                    `json:"scheduler_version"`
	RunID                string                    `json:"run_id"`
	Runtime              string                    `json:"runtime"`
	Subject              SubjectIdentity           `json:"subject"`
	ArmA                 ArmProtocol               `json:"arm_a"`
	ArmB                 ArmProtocol               `json:"arm_b"`
	ComparisonKeyDigest  string                    `json:"comparison_key_digest"`
	BlocksPlanned        int                       `json:"blocks_planned"`
	MinValidUnits        int                       `json:"min_valid_units"`
	Orders               []string                  `json:"orders"`
	PrimaryMetric        string                    `json:"primary_metric"`
	Direction            string                    `json:"direction"`
	Analysis             AnalysisProtocol          `json:"analysis"`
	Qualification        QualificationProtocol     `json:"qualification"`
	EffectiveSettings    EffectiveSettingsProtocol `json:"effective_settings"`
	MaxBookendGapSeconds int64                     `json:"max_bookend_gap_seconds"`
	Digest               string                    `json:"digest"`
}

type FileRef struct {
	Path   string `json:"path"`
	Digest string `json:"digest"`
	Size   int64  `json:"size"`
}

type SeriesRef struct {
	Role         string `json:"role"`
	Label        string `json:"label"`
	RunID        string `json:"run_id"`
	Ref          string `json:"ref"`
	ResultDigest string `json:"result_digest"`
}

// SourceClosure is a compact, versioned, relocation-stable commitment to the
// exact trees from which an A/A bundle is built. The detailed sorted inventory
// is streamed while deriving TreeDigest and remains in the bundle inventory,
// rather than expanding result.json in proportion to the trial population.
type SourceClosure struct {
	SchemaVersion  string `json:"schema_version"`
	Scope          string `json:"scope"`
	RootCount      int    `json:"root_count"`
	FileCount      int64  `json:"file_count"`
	DirectoryCount int64  `json:"directory_count"`
	TotalSizeBytes int64  `json:"total_size_bytes"`
	TreeDigest     string `json:"tree_digest"`
}

type BlockExecution struct {
	Position    int    `json:"position"`
	Role        string `json:"role"`
	SeriesRunID string `json:"series_run_id"`
	Trial       int    `json:"trial"`
	TrialRunID  string `json:"trial_run_id"`
	Status      string `json:"status"`
	PhaseDigest string `json:"phase_digest,omitempty"`
}

type Block struct {
	Number       int              `json:"number"`
	Unit         int              `json:"unit"`
	PlannedOrder string           `json:"planned_order"`
	Executions   []BlockExecution `json:"executions"`
	Status       string           `json:"status"`
	Reasons      []string         `json:"reasons"`
	ArmAValue    *float64         `json:"arm_a_value,omitempty"`
	ArmBValue    *float64         `json:"arm_b_value,omitempty"`
	EffectPct    *float64         `json:"effect_pct,omitempty"`
}

type QualificationResult struct {
	Before     FileRef                            `json:"before"`
	After      FileRef                            `json:"after"`
	Assessment benchmarkqualify.BookendAssessment `json:"assessment"`
}

type EffectiveSettingsAssessment struct {
	Status               string   `json:"status"`
	Names                []string `json:"names"`
	ArmAServerVersionNum string   `json:"arm_a_server_version_num,omitempty"`
	ArmBServerVersionNum string   `json:"arm_b_server_version_num,omitempty"`
	EffectiveDifferences []string `json:"effective_differences"`
	Reasons              []string `json:"reasons"`
}

type MissingnessDiagnostics struct {
	PlannedBlocks         int     `json:"planned_blocks"`
	CompleteBlocks        int     `json:"complete_blocks"`
	ArmAMissingBlocks     int     `json:"arm_a_missing_blocks"`
	ArmBMissingBlocks     int     `json:"arm_b_missing_blocks"`
	FirstMissingBlocks    int     `json:"first_missing_blocks"`
	SecondMissingBlocks   int     `json:"second_missing_blocks"`
	BothMissingBlocks     int     `json:"both_missing_blocks"`
	ABIncompleteBlocks    int     `json:"ab_incomplete_blocks"`
	BAIncompleteBlocks    int     `json:"ba_incomplete_blocks"`
	ArmAMissingRate       float64 `json:"arm_a_missing_rate"`
	ArmBMissingRate       float64 `json:"arm_b_missing_rate"`
	FirstMissingRate      float64 `json:"first_missing_rate"`
	SecondMissingRate     float64 `json:"second_missing_rate"`
	RoleAsymmetryRate     float64 `json:"role_asymmetry_rate"`
	PositionAsymmetryRate float64 `json:"position_asymmetry_rate"`
}

type Diagnostics struct {
	AlgorithmVersion     string                 `json:"algorithm_version"`
	Status               string                 `json:"status"`
	Design               string                 `json:"design"`
	Direction            string                 `json:"direction"`
	BootstrapMethod      string                 `json:"bootstrap_method"`
	BootstrapResamples   int                    `json:"bootstrap_resamples"`
	BootstrapSeed        uint64                 `json:"bootstrap_seed"`
	ConfidenceLevel      float64                `json:"confidence_level"`
	MinUnits             int                    `json:"min_units"`
	TotalUnits           int                    `json:"total_units"`
	UnitsN               int                    `json:"units_n"`
	BlocksN              int                    `json:"blocks_n"`
	MedianEffectPct      *float64               `json:"median_effect_pct,omitempty"`
	CILowPct             *float64               `json:"ci_low_pct,omitempty"`
	CIHighPct            *float64               `json:"ci_high_pct,omitempty"`
	CIWidthPct           *float64               `json:"ci_width_pct,omitempty"`
	DispersionMethod     string                 `json:"dispersion_method"`
	DispersionMADPct     *float64               `json:"dispersion_mad_pct,omitempty"`
	OrderEffectMethod    string                 `json:"order_effect_method"`
	OrderEffectPct       *float64               `json:"order_effect_pct,omitempty"`
	TimeTrendMethod      string                 `json:"time_trend_method"`
	TimeTrendPctPerBlock *float64               `json:"time_trend_pct_per_block,omitempty"`
	Missingness          MissingnessDiagnostics `json:"missingness"`
	Reasons              []string               `json:"reasons"`
}

type Result struct {
	SchemaVersion     string                      `json:"schema_version"`
	ArtifactType      string                      `json:"artifact_type"`
	SchedulerVersion  string                      `json:"scheduler_version"`
	RunID             string                      `json:"run_id"`
	RunDir            string                      `json:"run_dir"`
	ProtocolRef       FileRef                     `json:"protocol"`
	StartedAt         string                      `json:"started_at"`
	FinishedAt        string                      `json:"finished_at"`
	ArmA              SeriesRef                   `json:"arm_a"`
	ArmB              SeriesRef                   `json:"arm_b"`
	SourceClosure     SourceClosure               `json:"source_closure"`
	Blocks            []Block                     `json:"blocks"`
	Qualification     QualificationResult         `json:"qualification"`
	EffectiveSettings EffectiveSettingsAssessment `json:"effective_settings"`
	Diagnostics       Diagnostics                 `json:"diagnostics"`
	Status            string                      `json:"status"`
	Conclusion        string                      `json:"conclusion"`
	Reasons           []string                    `json:"reasons"`
	Digest            string                      `json:"digest"`
	ArtifactDir       string                      `json:"-"`
}

type HostInspector func(benchmarkqualify.InspectOptions) (benchmarkqualify.Artifact, error)
type NativeRuntimeStopper func(root, bindir string, getenv func(string) string, stdout, stderr io.Writer) error

type Options struct {
	Runtime              string
	RunID                string
	Subject              string
	ArmALabel            string
	ArmBLabel            string
	BootstrapResamples   int
	ConfidenceLevel      float64
	Seed                 uint64
	Qualification        benchmarkqualify.InspectOptions
	MaxBookendGapSeconds int64
	SeriesOptions        benchmarkrun.Options
	InspectHost          HostInspector
	StopNativeRuntime    NativeRuntimeStopper
	Now                  func() time.Time
	Stdout               io.Writer
	Stderr               io.Writer
}

type VerifyResult struct {
	Dir    string   `json:"dir"`
	Valid  bool     `json:"valid"`
	Issues []string `json:"issues"`
	Result *Result  `json:"result,omitempty"`
}

func (result VerifyResult) IsValid() bool { return len(result.Issues) == 0 }
