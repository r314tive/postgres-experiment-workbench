package benchmarkplan

// StudyApplicabilitySchemaVersion names an offline calibration-to-study
// projection. It is neither a replacement for the comparison key nor an
// executable benchmark protocol.
const StudyApplicabilitySchemaVersion = "pgworkbench.benchmark-study-applicability/v1"

// StudyApplicabilityDigestV1 retains every protocol-identity dimension except
// the PostgreSQL configuration subject, prospective counts, and decision
// threshold. Those exclusions have separate checks in the study consumer.
// Zero values below are canonical projection sentinels, never runtime values.
// The source plan and the existing protocol/comparison digests are untouched.
func StudyApplicabilityDigestV1(plan Plan) (string, error) {
	if err := VerifyDigests(plan); err != nil {
		return "", err
	}
	identity := plan.protocolIdentity()
	identity.PGConfig = ""
	identity.PGConfigDigest = ""
	identity.Trials = 0
	identity.MinValidTrials = 0
	identity.RegressionThresholdPct = nil
	return digestJSON(struct {
		SchemaVersion string           `json:"schema_version"`
		Protocol      protocolIdentity `json:"protocol"`
	}{StudyApplicabilitySchemaVersion, identity})
}
