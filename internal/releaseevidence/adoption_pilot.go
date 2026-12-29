package releaseevidence

import (
	"fmt"
	"strings"
)

const (
	AdoptionPilotSchema                = "pgworkbench.adoption-pilot-record/v1"
	AdoptionPilotSchemaV2              = "pgworkbench.adoption-pilot-record/v2"
	AdoptionPilotType                  = "pgworkbench.adoption-pilot-record"
	AdoptionPilotAdapter               = "pgworkbench.adoption-pilot-record/pilot/v1"
	BoundStarterAdapter                = "pgworkbench.adoption-pilot-record/pilot/v2"
	IndependentAuthoringPilotAdapter   = "pgworkbench.adoption-pilot-record/authoring/v1"
	IndependentAuthoringPilotAdapterV2 = "pgworkbench.adoption-pilot-record/authoring/v2"
)

// AdoptionPilotRecord is bounded external-user evidence. It is intentionally
// not a performance, recovery, or production-safety attestation.
type AdoptionPilotRecord struct {
	SchemaVersion       string                   `json:"schema_version"`
	ArtifactType        string                   `json:"artifact_type"`
	RecordStatus        string                   `json:"record_status"`
	PilotID             string                   `json:"pilot_id"`
	RecordedAt          string                   `json:"recorded_at"`
	Candidate           AdoptionPilotCandidate   `json:"candidate"`
	Participant         AdoptionPilotParticipant `json:"participant"`
	Execution           AdoptionPilotExecution   `json:"execution"`
	AcceptancePredicate string                   `json:"acceptance_predicate"`
	Cleanup             AdoptionPilotCleanup     `json:"cleanup"`
	Result              AdoptionPilotResult      `json:"result"`
	UnresolvedFriction  []AdoptionPilotFriction  `json:"unresolved_friction"`
	Assurance           AdoptionPilotAssurance   `json:"assurance"`
	IndependentReview   *AdoptionPilotReview     `json:"independent_review,omitempty"`
}

// AdoptionPilotReview describes an external handoff of the author's exact
// bundle. These are recorded observations, not proof of reviewer identity or
// authentication of the nested evidence. A missed defect is not an omission.
type AdoptionPilotReview struct {
	Reviewer                AdoptionPilotParticipant `json:"reviewer"`
	ReviewedBundleDigest    string                   `json:"reviewed_bundle_digest"`
	ReviewEvidence          *AdoptionPilotEvidence   `json:"review_evidence"`
	SeededDefect            string                   `json:"seeded_defect"`
	SeededDefectFound       *bool                    `json:"seeded_defect_found"`
	Limitations             string                   `json:"limitations"`
	PrivateLogsUsed         *bool                    `json:"private_logs_used"`
	AuthorIntervention      *bool                    `json:"author_intervention"`
	AuthorCheckoutUsed      *bool                    `json:"author_checkout_used"`
	RelocatedBundleVerified *bool                    `json:"relocated_bundle_verified"`
	LocalSQLMatched         *bool                    `json:"local_sql_matched"`
	ReplayedAfterInspection *bool                    `json:"replayed_after_inspection"`
}

type AdoptionPilotCandidate struct {
	Version          string `json:"version"`
	GitCommit        string `json:"git_commit"`
	PackDigest       string `json:"pack_digest"`
	AssetFingerprint string `json:"asset_fingerprint,omitempty"`
}
type AdoptionPilotParticipant struct {
	Identifier   string `json:"identifier"`
	Relationship string `json:"relationship"`
}
type AdoptionPilotExecution struct {
	GuideRef                   string `json:"guide_ref"`
	Scenario                   string `json:"scenario"`
	Runtime                    string `json:"runtime"`
	OS                         string `json:"os"`
	Arch                       string `json:"arch"`
	PostgresMajor              int64  `json:"postgres_major"`
	StartedAt                  string `json:"started_at"`
	FinishedAt                 string `json:"finished_at"`
	AuthoredOrModifiedScenario *bool  `json:"authored_or_modified_scenario"`
	MaintainerShellAccess      *bool  `json:"maintainer_shell_access"`
}
type AdoptionPilotCleanup struct {
	Status  string `json:"status"`
	Details string `json:"details"`
}
type AdoptionPilotResult struct {
	Status                 string                 `json:"status"`
	Summary                string                 `json:"summary"`
	BundleEvidence         *AdoptionPilotEvidence `json:"bundle_evidence,omitempty"`
	MaintainerVerification *AdoptionPilotEvidence `json:"maintainer_verification,omitempty"`
}
type AdoptionPilotEvidence struct {
	Ref    string `json:"ref"`
	Digest string `json:"digest"`
}
type AdoptionPilotFriction struct {
	Severity string `json:"severity"`
	Summary  string `json:"summary"`
}
type AdoptionPilotAssurance struct {
	ProductionSafetyClaim          *bool `json:"production_safety_claim"`
	RepresentativePerformanceClaim *bool `json:"representative_performance_claim"`
	BenchmarkDecisionClaim         *bool `json:"benchmark_decision_claim"`
}

func validateAdoptionPilotRecord(record AdoptionPilotRecord, candidate Candidate) error {
	if !oneOf(record.SchemaVersion, AdoptionPilotSchema, AdoptionPilotSchemaV2) || record.ArtifactType != AdoptionPilotType || record.RecordStatus != "completed" || !criticalReviewIDPattern.MatchString(record.PilotID) || !canonicalTimestampPattern.MatchString(record.RecordedAt) || !validDateTime(record.RecordedAt) {
		return fmt.Errorf("adoption pilot must be a completed canonical typed record")
	}
	if record.Candidate.Version != candidate.Version || record.Candidate.GitCommit != candidate.GitCommit || record.Candidate.PackDigest != candidate.ScenarioPack.Digest {
		return fmt.Errorf("adoption pilot candidate does not match the predecessor index candidate")
	}
	if record.SchemaVersion == AdoptionPilotSchemaV2 || record.Candidate.AssetFingerprint != "" {
		if !lowerHex64.MatchString(record.Candidate.AssetFingerprint) || record.Candidate.AssetFingerprint != candidate.AssetFingerprint {
			return fmt.Errorf("adoption pilot candidate asset fingerprint does not match the release")
		}
	}
	if !criticalReviewIDPattern.MatchString(record.Participant.Identifier) || record.Participant.Relationship != "external-non-maintainer" {
		return fmt.Errorf("adoption pilot requires a canonical external non-maintainer participant")
	}
	if err := validateAdoptionPilotExecution(record.Execution, candidate); err != nil {
		return err
	}
	recorded, _ := parseDateTime(record.RecordedAt)
	finished, _ := parseDateTime(record.Execution.FinishedAt)
	if recorded.Before(finished) {
		return fmt.Errorf("pilot recorded_at must not precede execution.finished_at")
	}
	if !validLength(record.AcceptancePredicate, 1, 2000) || !oneOf(record.Cleanup.Status, "completed", "not-required") || !validLength(record.Cleanup.Details, 1, 2000) {
		return fmt.Errorf("adoption pilot requires bounded acceptance and cleanup evidence")
	}
	if !oneOf(record.Result.Status, GateStatusPassed, GateStatusFailed) || !validLength(record.Result.Summary, 1, 4000) || !validPilotEvidence(record.Result.BundleEvidence) {
		return fmt.Errorf("completed adoption pilot requires a passed/failed result and durable bundle evidence")
	}
	if requiredBool(record.Execution.AuthoredOrModifiedScenario, true) && (!requiredBool(record.Execution.MaintainerShellAccess, false) || !validPilotEvidence(record.Result.MaintainerVerification)) {
		return fmt.Errorf("authored or modified scenario requires no maintainer shell access and independent maintainer verification")
	}
	if !requiredBool(record.Assurance.ProductionSafetyClaim, false) || !requiredBool(record.Assurance.RepresentativePerformanceClaim, false) || !requiredBool(record.Assurance.BenchmarkDecisionClaim, false) {
		return fmt.Errorf("adoption pilot assurance claims must remain false")
	}
	for index, friction := range record.UnresolvedFriction {
		if !oneOf(friction.Severity, "critical", "high", "medium", "low") || !validLength(friction.Summary, 1, 2000) {
			return fmt.Errorf("unresolved_friction[%d] is invalid", index)
		}
	}
	if record.SchemaVersion == AdoptionPilotSchemaV2 {
		return validatePilotReview(record, candidate.Tag)
	}
	if record.IndependentReview != nil {
		return fmt.Errorf("independent review is reserved for v2 authoring records")
	}
	return nil
}

func validatePilotReview(record AdoptionPilotRecord, tag string) error {
	review := record.IndependentReview
	if review == nil || !requiredBool(record.Execution.AuthoredOrModifiedScenario, true) {
		return fmt.Errorf("v2 requires independent review of an authored or modified scenario")
	}
	// A starter can use other runtimes. Creating and replaying the SQL
	// handoff in this review currently require the native macOS runner.
	if record.Result.Status == GateStatusPassed {
		if record.Execution.Runtime != "native" || record.Execution.OS != "darwin" {
			return fmt.Errorf("passed SQL handoff review requires native macOS")
		}
		if record.Execution.GuideRef != "docs/sql-review.md@"+tag {
			return fmt.Errorf("passed SQL handoff review requires docs/sql-review.md@%s", tag)
		}
	}
	if !validLength(record.Participant.Identifier, 1, 128) || !validLength(review.Reviewer.Identifier, 1, 128) ||
		!criticalReviewIDPattern.MatchString(review.Reviewer.Identifier) || review.Reviewer.Relationship != "external-non-maintainer" ||
		review.Reviewer.Identifier == record.Participant.Identifier {
		return fmt.Errorf("independent review requires a distinct external non-maintainer reviewer")
	}
	bundle, verification, report := record.Result.BundleEvidence, record.Result.MaintainerVerification, review.ReviewEvidence
	if bundle == nil || verification == nil || !validPilotEvidence(report) || review.ReviewedBundleDigest != bundle.Digest {
		return fmt.Errorf("independent review requires durable evidence bound to the exact authored bundle digest")
	}
	if report.Ref == bundle.Ref || report.Digest == bundle.Digest ||
		report.Ref == verification.Ref || report.Digest == verification.Digest ||
		bundle.Ref == verification.Ref || bundle.Digest == verification.Digest {
		return fmt.Errorf("independent review, maintainer verification and bundle evidence require distinct references and digests")
	}
	if !validLength(review.SeededDefect, 1, 2000) || strings.TrimSpace(review.SeededDefect) == "" ||
		!validLength(review.Limitations, 1, 2000) || strings.TrimSpace(review.Limitations) == "" {
		return fmt.Errorf("independent review requires a seeded defect description and limitations")
	}
	if !requiredBool(review.PrivateLogsUsed, false) || !requiredBool(review.AuthorIntervention, false) || !requiredBool(review.AuthorCheckoutUsed, false) {
		return fmt.Errorf("independent review requires no private logs, author intervention or author checkout")
	}
	if review.SeededDefectFound == nil || review.RelocatedBundleVerified == nil || review.LocalSQLMatched == nil || review.ReplayedAfterInspection == nil {
		return fmt.Errorf("independent review requires explicit seeded defect, relocation, SQL and replay observations")
	}
	if record.Result.Status == GateStatusPassed && (!*review.SeededDefectFound || !*review.RelocatedBundleVerified || !*review.LocalSQLMatched || !*review.ReplayedAfterInspection) {
		return fmt.Errorf("passed independent review requires finding the seeded defect, verifying the relocated bundle, matching local SQL and replaying after inspection")
	}
	return nil
}

func matchPilotRoles(gates Gates, author, reviewer, recordedAt string) bool {
	review, ok := parseDateTime(recordedAt)
	if !ok {
		return false
	}
	for _, starter := range []Gate{gates.AdoptionPilot1, gates.AdoptionPilot2} {
		if starter.Status != GateStatusPassed || starter.Evidence == nil {
			return false
		}
		if passed, ok := parseDateTime(starter.Evidence.CapturedAt); !ok || review.Before(passed) {
			return false
		}
	}
	first, second := pilotSubject(gates.AdoptionPilot1), pilotSubject(gates.AdoptionPilot2)
	return first != "" && second != "" && first != second &&
		((author == first && reviewer == second) || (author == second && reviewer == first))
}

func validateAdoptionPilotExecution(execution AdoptionPilotExecution, candidate Candidate) error {
	if !strings.HasSuffix(execution.GuideRef, "@"+candidate.Tag) || !validLength(execution.Scenario, 1, 128) || !oneOf(execution.Runtime, "docker", "native") || !oneOf(execution.OS, "linux", "darwin") || !oneOf(execution.Arch, "amd64", "arm64") || execution.PostgresMajor < 10 || execution.PostgresMajor > 99 || !canonicalTimestampPattern.MatchString(execution.StartedAt) || !validDateTime(execution.StartedAt) || !canonicalTimestampPattern.MatchString(execution.FinishedAt) || !validDateTime(execution.FinishedAt) || execution.AuthoredOrModifiedScenario == nil || execution.MaintainerShellAccess == nil {
		return fmt.Errorf("pilot execution does not bind the released guide, bounded runtime, and canonical timestamps")
	}
	started, _ := parseDateTime(execution.StartedAt)
	finished, _ := parseDateTime(execution.FinishedAt)
	if finished.Before(started) {
		return fmt.Errorf("pilot execution finished_at must not precede started_at")
	}
	return nil
}

func validPilotEvidence(evidence *AdoptionPilotEvidence) bool {
	return evidence != nil && validDurableRef(evidence.Ref) && validDigest(evidence.Digest)
}

func pilotAttachment(record AdoptionPilotRecord, index Index, requestedGate string) (derivedGateAttachment, error) {
	return derivePilot(record, index, requestedGate, false)
}

// Only historical replay may use the old, unbound starter policy.
func derivePilot(record AdoptionPilotRecord, index Index, requestedGate string, historical bool) (derivedGateAttachment, error) {
	if err := validateAdoptionPilotRecord(record, index.Candidate); err != nil {
		return derivedGateAttachment{}, err
	}
	if !oneOf(requestedGate, "adoption_pilot_1", "adoption_pilot_2", "independent_authoring_reproduction") {
		return derivedGateAttachment{}, fmt.Errorf("adoption pilot record may attach only an adoption or independent-authoring gate")
	}
	adapter := BoundStarterAdapter
	reviewer := ""
	if record.SchemaVersion == AdoptionPilotSchemaV2 {
		reviewer = record.IndependentReview.Reviewer.Identifier
		if requestedGate != "independent_authoring_reproduction" || !matchPilotRoles(index.Gates, record.Participant.Identifier, reviewer, record.RecordedAt) {
			return derivedGateAttachment{}, fmt.Errorf("independent review must bind the two passed starter pilots to independent_authoring_reproduction")
		}
		if !historical && (!boundStarter(index.Gates.AdoptionPilot1) || !boundStarter(index.Gates.AdoptionPilot2)) {
			return derivedGateAttachment{}, fmt.Errorf("independent review requires two release-bound starter pilots")
		}
		adapter = IndependentAuthoringPilotAdapterV2
	} else if requestedGate == "independent_authoring_reproduction" {
		return derivedGateAttachment{}, fmt.Errorf("new authoring attachments require a v2 independent review; v1 is starter or historical evidence only")
	} else if otherPilotSubject(index, requestedGate) == record.Participant.Identifier {
		return derivedGateAttachment{}, fmt.Errorf("adoption pilots must have distinct external participant identities")
	} else if historical {
		adapter = AdoptionPilotAdapter
	} else if record.Candidate.AssetFingerprint == "" {
		return derivedGateAttachment{}, fmt.Errorf("starter pilot requires the release asset fingerprint")
	} else if record.Execution.GuideRef != "docs/authoring-tutorial.md@"+index.Candidate.Tag {
		return derivedGateAttachment{}, fmt.Errorf("starter pilot requires docs/authoring-tutorial.md@%s", index.Candidate.Tag)
	}
	if !historical {
		if !validLength(record.Participant.Identifier, 1, 128) {
			return derivedGateAttachment{}, fmt.Errorf("pilot participant identifier must contain 1 to 128 characters")
		}
		for _, field := range []string{record.Execution.Scenario, record.AcceptancePredicate, record.Result.Summary, record.Cleanup.Details} {
			if strings.TrimSpace(field) == "" {
				return derivedGateAttachment{}, fmt.Errorf("pilot requires nonblank scenario, acceptance, result and cleanup details")
			}
		}
		for i, item := range record.UnresolvedFriction {
			if strings.TrimSpace(item.Summary) == "" {
				return derivedGateAttachment{}, fmt.Errorf("unresolved_friction[%d] requires a nonblank summary", i)
			}
		}
	}
	return derivedGateAttachment{Gate: requestedGate, Status: record.Result.Status, CapturedAt: record.RecordedAt, SchemaVersion: record.SchemaVersion, ArtifactType: record.ArtifactType, Adapter: adapter, Subject: record.Participant.Identifier, Reviewer: reviewer}, nil
}

func boundStarter(gate Gate) bool {
	return gate.Evidence != nil && gate.Evidence.Record != nil && gate.Evidence.Record.Adapter == BoundStarterAdapter
}

func otherPilotSubject(index Index, requestedGate string) string {
	var gate Gate
	if requestedGate == "adoption_pilot_1" {
		gate = index.Gates.AdoptionPilot2
	} else {
		gate = index.Gates.AdoptionPilot1
	}
	if gate.Evidence == nil || gate.Evidence.Record == nil {
		return ""
	}
	return gate.Evidence.Record.Subject
}
