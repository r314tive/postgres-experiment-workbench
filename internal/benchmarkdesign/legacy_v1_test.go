package benchmarkdesign

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/r314tive/postgres-experiment-workbench/internal/evidence"
)

const (
	legacyV1ArchiveDigest = "sha256:2760673dbd3bcfad32fee1495a64b0f61a0195a51e1a2843014aeed38e2de3a3"
	legacyV1TreeDigest    = "sha256:1ef2aaab61b2055b8c69dd6b4f147bfb71751df1ce10b363053017fd4e4639b9"
	legacyV1ProfileDigest = "sha256:1f75bc8bb29f7ffcdec2475dfb1e53939ab8a74d7d9dcdd63a57c91467184417"
	legacyV1DesignDigest  = "sha256:1a45cdb4d38bb842ab50da886e055d005cdedeb7eea70c52e7a24d3b25639e34"
)

// This artifact predates the v2 producer. Never create the input through Create:
// doing so would silently replace the legacy contract with the current default.
func TestLegacyV1BundleReadVerifyAndRelocate(t *testing.T) {
	archive, originalBytes := legacyV1Bundle(t)
	root := extractDesignBundle(t, archive, filepath.Join(t.TempDir(), "offline", "relocated"))
	designDir := filepath.Join(root, "runs", "benchmark-design", "legacy-v1-study")
	loaded, err := Load(root, designDir)
	if err != nil {
		t.Fatal(err)
	}
	design := loaded.Design.V1
	if loaded.Profile.SchemaVersion != "pgworkbench.benchmark-noise-profile/v1" || design == nil || design.SchemaVersion != "pgworkbench.benchmark-design/v1" {
		t.Fatalf("legacy schema was silently upgraded: %#v", loaded)
	}
	if loaded.Profile.Digest != legacyV1ProfileDigest || design.Digest != legacyV1DesignDigest {
		t.Fatalf("legacy semantic digests changed: profile=%s design=%s", loaded.Profile.Digest, design.Digest)
	}
	if design.Analysis.Method != "percentile-cluster-bootstrap-of-block-median" || design.SampleSize.Method != "normal-approximation-counterbalanced-cluster-median/v1" || design.SampleSize.MedianEfficiencyFactor != 1.2533141373155001 || design.SampleSize.RawUnits != 0.342471984894 {
		t.Fatalf("legacy numerical or analysis contract changed: %#v", design)
	}
	for _, item := range []struct {
		name  string
		value any
	}{{"noise-profile.json", loaded.Profile}, {"design.json", loaded.Design}} {
		canonical, err := marshalJSON(item.value)
		if err != nil || !bytes.Equal(canonical, readDesignFile(t, filepath.Join(designDir, item.name))) {
			t.Fatalf("legacy %s cannot round-trip without changing bytes: %v", item.name, err)
		}
	}
	verification, err := Verify(root, designDir)
	if err != nil || !verification.IsValid() {
		t.Fatalf("legacy source rederivation failed after relocation: verification=%#v err=%v", verification, err)
	}
	bundleVerification, err := VerifyBundle(root, designDir)
	if err != nil || !bundleVerification.IsValid() {
		t.Fatalf("legacy full-closure bundle failed verification: verification=%#v err=%v", bundleVerification, err)
	}
	var inventory BundleInventory
	readDesignJSON(t, filepath.Join(root, BundleInventoryName), &inventory)
	if inventory.SchemaVersion != "pgworkbench.benchmark-design-bundle/v1" || inventory.TreeDigest != legacyV1TreeDigest || inventory.LinkedRunCount != 20 || inventory.FileCount != 315 {
		t.Fatalf("legacy inventory contract changed: %#v", inventory)
	}
	repacked, err := CreateBundle(root, designDir, filepath.Join(t.TempDir(), "repacked-v1.tar.gz"), time.Unix(1_700_000_000, 0).UTC())
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(originalBytes, readDesignFile(t, repacked.Output)) || repacked.Digest != legacyV1ArchiveDigest {
		t.Fatalf("repacking a relocated legacy bundle changed immutable bytes: %s", repacked.Digest)
	}
}

func TestLegacyV1NonzeroDesignRederivesExactGolden(t *testing.T) {
	profileBytes := readDesignFile(t, filepath.Join("testdata", "legacy-v1-nonzero-noise-profile.json"))
	designBytes := readDesignFile(t, filepath.Join("testdata", "legacy-v1-nonzero-design.json"))
	var profile NoiseProfile
	var expected Design
	if err := json.Unmarshal(profileBytes, &profile); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(designBytes, &expected); err != nil {
		t.Fatal(err)
	}
	if err := validateNoiseProfile(profile); err != nil {
		t.Fatalf("legacy nonzero noise profile no longer validates: %v", err)
	}
	if err := validateDesign(expected); err != nil {
		t.Fatalf("legacy nonzero design no longer validates: %v", err)
	}
	options := Options{
		DesignID: "legacy-v1-nonzero-study", MinimumDetectableEffectPct: 5,
		PracticalRegressionThresholdPct: 2, ConfidenceLevel: 0.95, PowerTarget: 0.8,
		BootstrapResamples: 10000, AnalysisSeed: 17, RandomizationSeed: 29,
		MinimumNoiseScalePct: 0.5,
	}
	derived, err := deriveDesign(options.DesignID, profile, profileBytes, options)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(derived, expected) {
		t.Fatalf("legacy nonzero plan was reinterpreted: got=%#v want=%#v", derived, expected)
	}
	canonical, err := marshalJSON(derived)
	if err != nil || !bytes.Equal(canonical, designBytes) {
		t.Fatalf("legacy nonzero design bytes changed: %v", err)
	}
	if derived.SampleSize.FixedUnits != 14 || derived.SampleSize.RawUnits != 13.698879395756 || derived.SampleSize.EffectiveSigmaPct != 3.963327297606011 {
		t.Fatalf("legacy numerical golden changed: %#v", derived.SampleSize)
	}
}

func TestLegacyV1VerifierRejectsRedigestedMethodChange(t *testing.T) {
	archive, _ := legacyV1Bundle(t)
	root := extractDesignBundle(t, archive, t.TempDir())
	designDir := filepath.Join(root, "runs", "benchmark-design", "legacy-v1-study")
	loaded, err := Load(root, designDir)
	if err != nil {
		t.Fatal(err)
	}
	design := loaded.Design.V1
	if design == nil {
		t.Fatal("legacy design was not decoded as v1")
	}
	design.Analysis.Method = "percentile-bootstrap-of-unit-center-mean"
	design.Digest, err = designDigest(*design)
	if err != nil {
		t.Fatal(err)
	}
	writeDesignJSON(t, filepath.Join(designDir, "design.json"), design)
	verification, err := Verify(root, designDir)
	if err != nil {
		t.Fatal(err)
	}
	if verification.IsValid() || !designIssuesContain(verification.Issues, "benchmark-design verification failed") {
		t.Fatalf("a re-digested method change entered the legacy contract: %v", verification.Issues)
	}
}

func legacyV1Bundle(t *testing.T) (string, []byte) {
	t.Helper()
	encoded := readDesignFile(t, filepath.Join("testdata", "legacy-v1-bundle.tar.gz.b64"))
	content, err := base64.StdEncoding.DecodeString(strings.Join(strings.Fields(string(encoded)), ""))
	if err != nil {
		t.Fatal(err)
	}
	if digest := evidence.DigestBytes(content); digest != legacyV1ArchiveDigest {
		t.Fatalf("immutable pre-v2 bundle fixture changed: %s", digest)
	}
	path := filepath.Join(t.TempDir(), "legacy-v1.tar.gz")
	writeDesignFile(t, path, string(content), 0o644)
	return path, content
}
