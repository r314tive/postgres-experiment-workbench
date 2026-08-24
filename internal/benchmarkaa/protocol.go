package benchmarkaa

import (
	"encoding/json"
	"fmt"
	"path/filepath"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/r314tive/postgres-experiment-workbench/internal/benchmarkcompare"
	"github.com/r314tive/postgres-experiment-workbench/internal/benchmarkpaired"
	"github.com/r314tive/postgres-experiment-workbench/internal/benchmarkplan"
	"github.com/r314tive/postgres-experiment-workbench/internal/benchmarkqualify"
	"github.com/r314tive/postgres-experiment-workbench/internal/benchmarkrun"
	"github.com/r314tive/postgres-experiment-workbench/internal/benchmarksettings"
	"github.com/r314tive/postgres-experiment-workbench/internal/evidence"
	"github.com/r314tive/postgres-experiment-workbench/internal/nativetoolchain"
)

const (
	diagnosticBootstrapMethod   = "percentile-cluster-bootstrap-of-block-median"
	diagnosticDispersionMethod  = "median-absolute-deviation-of-complete-block-effects"
	diagnosticOrderEffectMethod = "median-ab-minus-median-ba-block-effect"
	diagnosticTimeTrendMethod   = "least-squares-slope-of-block-center-relative-to-median-center"
	defaultMaxBookendGapSeconds = int64(4 * 60 * 60)
	maxAAPlannedBlocks          = 100
	maxAAJSONInteger            = uint64(9_007_199_254_740_991)
	// The longest derived identifier is <parent>-<arm>-t100. Keeping the
	// parent at 171 bytes or fewer guarantees every A/A series and trial ID
	// remains within benchmarkrun's 180-byte canonical run-ID contract.
	maxAARunIDLength = 171
)

func BuildProtocol(runID, runtimeName string, plan benchmarkplan.Plan, options Options) (Protocol, error) {
	if err := validatePlan(plan); err != nil {
		return Protocol{}, err
	}
	if err := validateAAQualificationPolicy(options.Qualification.Policy); err != nil {
		return Protocol{}, fmt.Errorf("invalid A/A qualification policy: %w", err)
	}
	if !benchmarkqualify.DecisionProfileComplete(options.Qualification.Policy) {
		return Protocol{}, fmt.Errorf("A/A calibration requires strict memory, storage, load, clocksource, governor, and client-placement qualification gates")
	}
	if options.Qualification.ClientPlacement == "" || options.Qualification.ClientPlacement != options.Qualification.Policy.RequiredClientPlacement {
		return Protocol{}, fmt.Errorf("client placement must be explicit and equal the required client-placement gate")
	}
	if plan.ClientPlacement != options.Qualification.ClientPlacement {
		return Protocol{}, fmt.Errorf("declared benchmark client placement must equal the qualified client-placement gate")
	}
	if options.Qualification.StorageLabel == "" {
		return Protocol{}, fmt.Errorf("qualification storage label is required")
	}
	if err := validateAARunIDs(runID, plan.Trials); err != nil {
		return Protocol{}, err
	}
	if runtimeName != "docker" && runtimeName != "native" {
		return Protocol{}, fmt.Errorf("unsupported runtime %q: expected docker or native", runtimeName)
	}
	if !ValidLabel(options.Subject) {
		return Protocol{}, fmt.Errorf("A/A subject label is invalid")
	}
	if !ValidLabel(options.ArmALabel) || !ValidLabel(options.ArmBLabel) || options.ArmALabel == options.ArmBLabel {
		return Protocol{}, fmt.Errorf("A/A arm labels must be valid and distinct")
	}
	if options.MaxBookendGapSeconds <= 0 || uint64(options.MaxBookendGapSeconds) > maxAAJSONInteger {
		return Protocol{}, fmt.Errorf("maximum qualification bookend gap must be between 1 and %d seconds", maxAAJSONInteger)
	}
	if options.Seed > maxAAJSONInteger {
		return Protocol{}, fmt.Errorf("A/A bootstrap seed must not exceed %d", maxAAJSONInteger)
	}

	var nativeIdentity *NativeToolchainIdentity
	if runtimeName == "native" {
		installation, err := nativetoolchain.InspectBounded(options.SeriesOptions.NativeBindir)
		if err != nil {
			return Protocol{}, fmt.Errorf("inspect A/A native toolchain: %w", err)
		}
		nativeIdentity = toolchainIdentity(installation.Manifest)
	} else if options.SeriesOptions.NativeBindir != "" {
		return Protocol{}, fmt.Errorf("native bindir is only valid with the native runtime")
	}

	policyDigest, err := benchmarkqualify.PolicyDigest(options.Qualification.Policy)
	if err != nil {
		return Protocol{}, err
	}
	settingNames, err := benchmarksettings.UnionConfigSettingNames(plan.PGConfigPath, plan.PGConfigPath)
	if err != nil {
		return Protocol{}, fmt.Errorf("derive A/A effective pg_settings protocol: %w", err)
	}
	minimumUnits := (plan.MinValidTrials + 1) / 2
	if minimumUnits < benchmarkcompare.MinimumPairedUnits {
		minimumUnits = benchmarkcompare.MinimumPairedUnits
	}
	protocol := Protocol{
		SchemaVersion:    ProtocolSchemaVersion,
		ArtifactType:     ProtocolArtifactType,
		SchedulerVersion: SchedulerVersion,
		RunID:            runID,
		Runtime:          runtimeName,
		Subject: SubjectIdentity{
			Benchmark: plan.Spec, Subject: options.Subject, ProtocolDigest: plan.ProtocolDigest,
			PGConfig: plan.PGConfig, PGConfigDigest: plan.PGConfigDigest, NativeToolchain: nativeIdentity,
		},
		ArmA:                ArmProtocol{Role: RoleArmA, Label: options.ArmALabel, SeriesRunID: runID + "-a"},
		ArmB:                ArmProtocol{Role: RoleArmB, Label: options.ArmBLabel, SeriesRunID: runID + "-b"},
		ComparisonKeyDigest: plan.ComparisonKeyDigest,
		BlocksPlanned:       plan.Trials,
		MinValidUnits:       minimumUnits,
		Orders:              benchmarkpaired.FixedOrders(plan.Trials),
		PrimaryMetric:       plan.PrimaryMetric,
		Direction:           plan.Direction,
		Analysis: AnalysisProtocol{
			AlgorithmVersion: DiagnosticsVersion, BootstrapMethod: diagnosticBootstrapMethod,
			BootstrapResamples: options.BootstrapResamples, ConfidenceLevel: options.ConfidenceLevel, Seed: options.Seed,
			DispersionMethod: diagnosticDispersionMethod, OrderEffectMethod: diagnosticOrderEffectMethod,
			TimeTrendMethod: diagnosticTimeTrendMethod,
		},
		Qualification: QualificationProtocol{
			Policy: options.Qualification.Policy, PolicyDigest: policyDigest,
			StorageLabel: options.Qualification.StorageLabel, ClientPlacement: options.Qualification.ClientPlacement,
		},
		EffectiveSettings: EffectiveSettingsProtocol{
			ParserVersion: benchmarksettings.ParserVersion, SourcePath: benchmarksettings.SourcePath,
			Names: settingNames, RequireCrossArmEquality: true,
		},
		MaxBookendGapSeconds: options.MaxBookendGapSeconds,
	}
	protocol.Digest, err = protocolDigest(protocol)
	if err != nil {
		return Protocol{}, err
	}
	if err := VerifyProtocol(protocol); err != nil {
		return Protocol{}, err
	}
	return protocol, nil
}

func VerifyProtocol(protocol Protocol) error {
	if protocol.SchemaVersion != ProtocolSchemaVersion || protocol.ArtifactType != ProtocolArtifactType || protocol.SchedulerVersion != SchedulerVersion {
		return fmt.Errorf("unsupported A/A protocol schema, artifact type, or scheduler")
	}
	if protocol.RunID == "" || len(protocol.RunID) > maxAARunIDLength || !benchmarkrun.ValidRunID(protocol.RunID) {
		return fmt.Errorf("invalid A/A protocol run id")
	}
	if protocol.Runtime != "docker" && protocol.Runtime != "native" {
		return fmt.Errorf("unsupported A/A protocol runtime")
	}
	if protocol.Subject.Benchmark == "" || !evidence.IsPortablePath(protocol.Subject.Benchmark) || !ValidLabel(protocol.Subject.Subject) || !evidence.IsDigest(protocol.Subject.ProtocolDigest) || !evidence.IsPortablePath(protocol.Subject.PGConfig) || !evidence.IsDigest(protocol.Subject.PGConfigDigest) {
		return fmt.Errorf("invalid A/A subject identity")
	}
	if protocol.Runtime == "native" {
		if err := verifyToolchainIdentity(protocol.Subject.NativeToolchain); err != nil {
			return err
		}
	} else if protocol.Subject.NativeToolchain != nil {
		return fmt.Errorf("Docker A/A protocol must not contain native toolchain identity")
	}
	if protocol.ArmA.Role != RoleArmA || protocol.ArmB.Role != RoleArmB || !ValidLabel(protocol.ArmA.Label) || !ValidLabel(protocol.ArmB.Label) || protocol.ArmA.Label == protocol.ArmB.Label || protocol.ArmA.SeriesRunID != protocol.RunID+"-a" || protocol.ArmB.SeriesRunID != protocol.RunID+"-b" {
		return fmt.Errorf("invalid A/A arm identities")
	}
	if !evidence.IsDigest(protocol.ComparisonKeyDigest) {
		return fmt.Errorf("A/A comparison identity is invalid")
	}
	if protocol.BlocksPlanned < 2*benchmarkcompare.MinimumPairedUnits || protocol.BlocksPlanned > maxAAPlannedBlocks || protocol.BlocksPlanned%2 != 0 || protocol.MinValidUnits < benchmarkcompare.MinimumPairedUnits || protocol.MinValidUnits > protocol.BlocksPlanned/2 {
		return fmt.Errorf("A/A protocol requires an even schedule of %d..%d blocks and a valid unit minimum", 2*benchmarkcompare.MinimumPairedUnits, maxAAPlannedBlocks)
	}
	if err := validateAARunIDs(protocol.RunID, protocol.BlocksPlanned); err != nil {
		return fmt.Errorf("invalid A/A protocol run identity: %w", err)
	}
	if err := benchmarkpaired.ValidateFixedOrders(protocol.Orders, protocol.BlocksPlanned); err != nil {
		return fmt.Errorf("invalid A/A schedule: %w", err)
	}
	if protocol.PrimaryMetric != "pgbench.tps" && protocol.PrimaryMetric != "pgbench.latency_mean_us" || protocol.Direction != "higher" && protocol.Direction != "lower" {
		return fmt.Errorf("invalid A/A primary metric or direction")
	}
	if protocol.Analysis.AlgorithmVersion != DiagnosticsVersion || protocol.Analysis.BootstrapMethod != diagnosticBootstrapMethod || protocol.Analysis.DispersionMethod != diagnosticDispersionMethod || protocol.Analysis.OrderEffectMethod != diagnosticOrderEffectMethod || protocol.Analysis.TimeTrendMethod != diagnosticTimeTrendMethod {
		return fmt.Errorf("unsupported A/A diagnostic algorithms")
	}
	if protocol.Analysis.Seed > maxAAJSONInteger {
		return fmt.Errorf("invalid A/A diagnostic analysis seed")
	}
	probe := benchmarkcompare.AnalyzePairedDiagnostics(nil, benchmarkcompare.PairedDiagnosticOptions{
		Direction: protocol.Direction, MinUnits: protocol.MinValidUnits,
		BootstrapResamples: protocol.Analysis.BootstrapResamples,
		ConfidenceLevel:    protocol.Analysis.ConfidenceLevel, Seed: protocol.Analysis.Seed,
	})
	if probe.Status == "invalid" {
		return fmt.Errorf("invalid A/A diagnostic analysis protocol: %v", probe.Reasons)
	}
	if err := validateAAQualificationPolicy(protocol.Qualification.Policy); err != nil {
		return fmt.Errorf("invalid A/A qualification policy: %w", err)
	}
	if !benchmarkqualify.DecisionProfileComplete(protocol.Qualification.Policy) {
		return fmt.Errorf("A/A qualification profile is incomplete")
	}
	policyDigest, err := benchmarkqualify.PolicyDigest(protocol.Qualification.Policy)
	if err != nil || policyDigest != protocol.Qualification.PolicyDigest {
		return fmt.Errorf("A/A qualification policy digest mismatch")
	}
	if protocol.Qualification.StorageLabel == "" || protocol.Qualification.ClientPlacement == "" || protocol.Qualification.ClientPlacement != protocol.Qualification.Policy.RequiredClientPlacement || protocol.MaxBookendGapSeconds <= 0 || uint64(protocol.MaxBookendGapSeconds) > maxAAJSONInteger {
		return fmt.Errorf("invalid A/A qualification protocol")
	}
	if protocol.EffectiveSettings.ParserVersion != benchmarksettings.ParserVersion || protocol.EffectiveSettings.SourcePath != benchmarksettings.SourcePath || !protocol.EffectiveSettings.RequireCrossArmEquality {
		return fmt.Errorf("unsupported A/A effective pg_settings protocol")
	}
	if err := benchmarksettings.ValidateNames(protocol.EffectiveSettings.Names); err != nil {
		return fmt.Errorf("invalid A/A effective pg_settings protocol: %w", err)
	}
	digest, err := protocolDigest(protocol)
	if err != nil || digest != protocol.Digest {
		return fmt.Errorf("A/A protocol digest mismatch")
	}
	return nil
}

func validateAARunIDs(runID string, blocksPlanned int) error {
	if runID == "" || len(runID) > maxAARunIDLength || !benchmarkrun.ValidRunID(runID) {
		return fmt.Errorf("invalid A/A benchmark run id %q: expected a canonical ID of at most %d bytes", runID, maxAARunIDLength)
	}
	for _, suffix := range []string{"-a", "-b"} {
		seriesRunID := runID + suffix
		if !benchmarkrun.ValidRunID(seriesRunID) {
			return fmt.Errorf("A/A benchmark run id %q derives invalid series run id %q", runID, seriesRunID)
		}
		trialRunID := fmt.Sprintf("%s-t%03d", seriesRunID, blocksPlanned)
		if !benchmarkrun.ValidRunID(trialRunID) {
			return fmt.Errorf("A/A benchmark run id %q derives invalid planned trial run id %q", runID, trialRunID)
		}
	}
	return nil
}

// ValidRunID reports whether runID can safely derive every A/A arm and trial
// identifier at the maximum supported schedule size.
func ValidRunID(runID string) bool {
	return validateAARunIDs(runID, maxAAPlannedBlocks) == nil
}

func validateAAQualificationPolicy(policy benchmarkqualify.Policy) error {
	if err := benchmarkqualify.ValidatePolicy(policy); err != nil {
		return err
	}
	if policy.MinLogicalCPUs != nil && *policy.MinLogicalCPUs > maxAAJSONInteger {
		return fmt.Errorf("minimum logical CPU threshold must not exceed %d", maxAAJSONInteger)
	}
	for name, value := range map[string]string{
		"required clocksource": policy.RequiredClocksource,
		"required governor":    policy.RequiredGovernor,
	} {
		if value != "" && !validAASchemaToken(value) {
			return fmt.Errorf("%s must be a portable token", name)
		}
	}
	return nil
}

func validAASchemaToken(value string) bool {
	if len(value) == 0 || len(value) > 128 {
		return false
	}
	for index, char := range value {
		if char >= 'a' && char <= 'z' || char >= 'A' && char <= 'Z' || char >= '0' && char <= '9' || index > 0 && strings.ContainsRune("._+-", char) {
			continue
		}
		return false
	}
	return true
}

func validatePlan(plan benchmarkplan.Plan) error {
	if plan.Class != "measurement" {
		return fmt.Errorf("A/A calibration requires a measurement-class benchmark plan")
	}
	if !evidence.IsDigest(plan.ComparisonKeyDigest) || !evidence.IsDigest(plan.ProtocolDigest) || !evidence.IsDigest(plan.PGConfigDigest) {
		return fmt.Errorf("A/A benchmark plan identity is incomplete")
	}
	if plan.Trials < 2*benchmarkcompare.MinimumPairedUnits || plan.Trials > maxAAPlannedBlocks || plan.Trials%2 != 0 {
		return fmt.Errorf("A/A benchmark requires an even trial count of %d..%d", 2*benchmarkcompare.MinimumPairedUnits, maxAAPlannedBlocks)
	}
	if plan.MinValidTrials < 1 || plan.MinValidTrials > plan.Trials {
		return fmt.Errorf("A/A benchmark plan has an invalid minimum-valid trial count")
	}
	return nil
}

func toolchainIdentity(manifest nativetoolchain.Manifest) *NativeToolchainIdentity {
	return &NativeToolchainIdentity{
		ManifestRef: filepath.ToSlash(filepath.Join("toolchain", nativetoolchain.ManifestName)),
		Digest:      manifest.Digest, PostgresVersion: nativetoolchain.Version(manifest, "postgres"),
		PgbenchVersion: nativetoolchain.Version(manifest, "pgbench"), PsqlVersion: nativetoolchain.Version(manifest, "psql"),
		SourceCommit: manifest.SourceCommit, BuildProvenance: manifest.BuildProvenance,
	}
}

func verifyToolchainIdentity(identity *NativeToolchainIdentity) error {
	wantRef := filepath.ToSlash(filepath.Join("toolchain", nativetoolchain.ManifestName))
	if identity == nil || identity.ManifestRef != wantRef || !evidence.IsPortablePath(identity.ManifestRef) || !evidence.IsDigest(identity.Digest) || !validToolchainVersion(identity.PostgresVersion) || !validToolchainVersion(identity.PgbenchVersion) || !validToolchainVersion(identity.PsqlVersion) || identity.SourceCommit != nativetoolchain.Unattested || identity.BuildProvenance != nativetoolchain.Unattested {
		return fmt.Errorf("invalid A/A native toolchain identity")
	}
	return nil
}

func ValidLabel(value string) bool {
	if value == "" || !utf8.ValidString(value) || utf8.RuneCountInString(value) > 128 {
		return false
	}
	for _, char := range value {
		if unicode.IsControl(char) {
			return false
		}
	}
	first, _ := utf8.DecodeRuneInString(value)
	last, _ := utf8.DecodeLastRuneInString(value)
	return !unicode.IsSpace(first) && first != '\uFEFF' && !unicode.IsSpace(last) && last != '\uFEFF'
}

func validToolchainVersion(value string) bool {
	return value != "" && utf8.ValidString(value) && utf8.RuneCountInString(value) <= 1024 && !strings.ContainsAny(value, "\r\n\x00")
}

func protocolDigest(protocol Protocol) (string, error) {
	copy := protocol
	copy.Digest = ""
	content, err := json.Marshal(copy)
	if err != nil {
		return "", err
	}
	return evidence.DigestBytes(content), nil
}
