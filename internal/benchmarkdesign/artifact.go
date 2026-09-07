package benchmarkdesign

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"strings"

	"github.com/r314tive/postgres-experiment-workbench/internal/artifactbundle"
	"github.com/r314tive/postgres-experiment-workbench/internal/benchmarkaa"
	"github.com/r314tive/postgres-experiment-workbench/internal/benchmarkrun"
	"github.com/r314tive/postgres-experiment-workbench/internal/evidence"
	"github.com/r314tive/postgres-experiment-workbench/internal/pathguard"
	"github.com/r314tive/postgres-experiment-workbench/internal/strictjson"
)

const (
	designFileMode      = os.FileMode(0o644)
	designDirectoryMode = os.FileMode(0o755)
	maxSummaryBytes     = int64(64 << 10)
)

func Create(root, calibrationInput string, options Options) (Result, error) {
	root, err := filepath.Abs(root)
	if err != nil {
		return Result{}, err
	}
	root, err = filepath.EvalSymlinks(root)
	if err != nil {
		return Result{}, fmt.Errorf("resolve artifact root: %w", err)
	}
	verifiedAA, err := benchmarkaa.Verify(root, calibrationInput)
	if err != nil {
		return Result{}, fmt.Errorf("verify A/A calibration: %w", err)
	}
	if !verifiedAA.IsValid() || verifiedAA.Result == nil {
		return Result{}, fmt.Errorf("A/A calibration is invalid: %s", strings.Join(verifiedAA.Issues, "; "))
	}
	profile, err := deriveNoiseProfile(root, verifiedAA)
	if err != nil {
		return Result{}, fmt.Errorf("derive noise profile: %w", err)
	}
	profileBytes, err := marshalJSON(profile)
	if err != nil {
		return Result{}, err
	}
	design, err := deriveDesign(options.DesignID, profile, profileBytes, options)
	if err != nil {
		return Result{}, fmt.Errorf("derive benchmark design: %w", err)
	}
	designBytes, err := marshalJSON(design)
	if err != nil {
		return Result{}, err
	}

	parent, err := pathguard.EnsureDirectory(root, filepath.Join("runs", "benchmark-design"), designDirectoryMode)
	if err != nil {
		return Result{}, fmt.Errorf("prepare benchmark-design artifact parent: %w", err)
	}
	finalDir := filepath.Join(parent, options.DesignID)
	if _, statErr := os.Lstat(finalDir); statErr == nil {
		return Result{}, fmt.Errorf("%w: immutable benchmark design %s", pathguard.ErrOutputExists, finalDir)
	} else if !os.IsNotExist(statErr) {
		return Result{}, statErr
	}
	stageOuter, err := os.MkdirTemp(parent, "."+options.DesignID+".staging-")
	if err != nil {
		return Result{}, err
	}
	defer os.RemoveAll(stageOuter)
	if err := os.Chmod(stageOuter, 0o700); err != nil {
		return Result{}, err
	}
	stage := filepath.Join(stageOuter, options.DesignID)
	if err := os.Mkdir(stage, designDirectoryMode); err != nil {
		return Result{}, err
	}
	if err := os.Chmod(stage, designDirectoryMode); err != nil {
		return Result{}, err
	}
	for _, file := range []struct {
		name    string
		content []byte
	}{
		{"noise-profile.json", profileBytes},
		{"design.json", designBytes},
		{"summary.md", summaryBytes(profile, design)},
	} {
		if err := writeFileExclusive(filepath.Join(stage, file.name), file.content); err != nil {
			return Result{}, fmt.Errorf("write %s: %w", file.name, err)
		}
	}
	staged, err := verify(root, stage, true)
	if err != nil {
		return Result{}, fmt.Errorf("verify staged benchmark design: %w", err)
	}
	if !staged.IsValid() {
		return Result{}, fmt.Errorf("staged benchmark design is invalid: %s", strings.Join(staged.Issues, "; "))
	}
	if _, statErr := os.Lstat(finalDir); statErr == nil {
		return Result{}, fmt.Errorf("%w: immutable benchmark design %s", pathguard.ErrOutputExists, finalDir)
	} else if !os.IsNotExist(statErr) {
		return Result{}, statErr
	}
	if err := os.Rename(stage, finalDir); err != nil {
		if _, statErr := os.Lstat(finalDir); statErr == nil {
			return Result{}, fmt.Errorf("%w: immutable benchmark design %s: %v", pathguard.ErrOutputExists, finalDir, err)
		} else if !os.IsNotExist(statErr) {
			return Result{}, errors.Join(err, statErr)
		}
		return Result{}, err
	}
	final, err := Verify(root, finalDir)
	if err != nil || !final.IsValid() {
		cleanupErr := os.RemoveAll(finalDir)
		if err != nil {
			return Result{}, errors.Join(fmt.Errorf("verify published benchmark design: %w", err), cleanupErr)
		}
		return Result{}, errors.Join(fmt.Errorf("published benchmark design is invalid: %s", strings.Join(final.Issues, "; ")), cleanupErr)
	}
	return Result{Dir: finalDir, Profile: profile, Design: design}, nil
}

func Resolve(root, input string) (string, error) {
	candidates := []string{input}
	if !filepath.IsAbs(input) {
		candidates = append(candidates, filepath.Join(root, input), filepath.Join(root, "runs", "benchmark-design", input))
	}
	for _, candidate := range candidates {
		info, err := os.Lstat(candidate)
		if err == nil && info.IsDir() && info.Mode()&os.ModeSymlink == 0 {
			return filepath.Abs(candidate)
		}
		if err != nil && !os.IsNotExist(err) {
			return "", err
		}
	}
	return "", fmt.Errorf("benchmark design directory not found: %s", input)
}

func Load(root, input string) (Result, error) {
	dir, err := Resolve(root, input)
	if err != nil {
		return Result{}, err
	}
	var profile NoiseProfile
	if err := strictjson.LoadFileRequired(filepath.Join(dir, "noise-profile.json"), maxJSONBytes, &profile); err != nil {
		return Result{}, err
	}
	var design Design
	if err := strictjson.LoadFileRequired(filepath.Join(dir, "design.json"), maxJSONBytes, &design); err != nil {
		return Result{}, err
	}
	return Result{Dir: dir, Profile: profile, Design: design}, nil
}

func Verify(root, input string) (VerifyResult, error) {
	return verify(root, input, false)
}

func verify(root, input string, allowStagingPath bool) (VerifyResult, error) {
	dir, err := Resolve(root, input)
	if err != nil {
		return VerifyResult{}, err
	}
	verification := VerifyResult{Dir: dir, Issues: []string{}}
	checkDesignFilesystem(&verification, dir)

	profilePath := filepath.Join(dir, "noise-profile.json")
	profileBytes, profileReadErr := strictjson.ReadFile(profilePath, maxJSONBytes)
	var profile NoiseProfile
	if profileReadErr != nil {
		addIssue(&verification, "noise-profile.json read failed: %v", profileReadErr)
	} else if err := strictjson.ParseRequired(profileBytes, &profile); err != nil {
		addIssue(&verification, "noise-profile.json parse failed: %v", err)
	} else {
		verification.Profile = &profile
		if err := validateNoiseProfile(profile); err != nil {
			addIssue(&verification, "noise-profile verification failed: %v", err)
		}
		if canonical, err := marshalJSON(profile); err != nil || !bytes.Equal(canonical, profileBytes) {
			addIssue(&verification, "noise-profile.json is not in canonical form")
		}
	}

	designPath := filepath.Join(dir, "design.json")
	designBytes, designReadErr := strictjson.ReadFile(designPath, maxJSONBytes)
	var design Design
	if designReadErr != nil {
		addIssue(&verification, "design.json read failed: %v", designReadErr)
	} else if err := strictjson.ParseRequired(designBytes, &design); err != nil {
		addIssue(&verification, "design.json parse failed: %v", err)
	} else {
		verification.Design = &design
		if err := validateDesign(design); err != nil {
			addIssue(&verification, "benchmark-design verification failed: %v", err)
		}
		if design.DesignID != filepath.Base(dir) || !benchmarkrun.ValidRunID(design.DesignID) {
			addIssue(&verification, "benchmark-design directory identity mismatch")
		}
		if canonical, err := marshalJSON(design); err != nil || !bytes.Equal(canonical, designBytes) {
			addIssue(&verification, "design.json is not in canonical form")
		}
	}

	if verification.Profile != nil && verification.Design != nil && profileReadErr == nil {
		if design.NoiseProfile.Path != "noise-profile.json" || design.NoiseProfile.Digest != evidence.DigestBytes(profileBytes) || design.NoiseProfile.Size != int64(len(profileBytes)) || design.NoiseProfile.SemanticDigest != profile.Digest {
			addIssue(&verification, "benchmark-design noise-profile reference mismatch")
		}
		if !reflect.DeepEqual(design.Population, profile.Population) {
			addIssue(&verification, "benchmark-design population differs from noise profile")
		}
	}

	artifactRoot := inferArtifactRoot(root, dir)
	if verification.Design != nil && !allowStagingPath {
		resolvedDir, resolveErr := filepath.EvalSymlinks(dir)
		relative, relativeErr := filepath.Rel(artifactRoot, resolvedDir)
		want := filepath.ToSlash(filepath.Join("runs", "benchmark-design", design.DesignID))
		if resolveErr != nil || relativeErr != nil || filepath.ToSlash(relative) != want {
			addIssue(&verification, "benchmark-design artifact is not at canonical path %s", want)
		}
	}
	var expectedProfile NoiseProfile
	if verification.Profile != nil {
		calibrationPath, joinErr := safeExistingJoin(artifactRoot, profile.Calibration.RunRef)
		if joinErr != nil {
			addIssue(&verification, "A/A calibration reference is unsafe: %v", joinErr)
		} else {
			verifiedAA, verifyErr := benchmarkaa.Verify(artifactRoot, calibrationPath)
			if verifyErr != nil {
				addIssue(&verification, "A/A calibration verification failed: %v", verifyErr)
			} else if !verifiedAA.IsValid() {
				addIssue(&verification, "A/A calibration is invalid: %s", strings.Join(verifiedAA.Issues, "; "))
			} else if derived, deriveErr := deriveNoiseProfile(artifactRoot, verifiedAA); deriveErr != nil {
				addIssue(&verification, "noise profile cannot be independently derived: %v", deriveErr)
			} else {
				expectedProfile = derived
				if !reflect.DeepEqual(profile, derived) {
					addIssue(&verification, "noise profile does not match independent A/A derivation")
				}
			}
		}
	}

	if verification.Design != nil && expectedProfile.Digest != "" {
		expectedProfileBytes, marshalErr := marshalJSON(expectedProfile)
		if marshalErr != nil {
			addIssue(&verification, "marshal independently derived noise profile: %v", marshalErr)
		} else {
			options := Options{
				DesignID:                        design.DesignID,
				MinimumDetectableEffectPct:      design.Effect.MinimumDetectableEffectPct,
				PracticalRegressionThresholdPct: design.Effect.PracticalRegressionThresholdPct,
				ConfidenceLevel:                 design.SampleSize.ConfidenceLevel,
				PowerTarget:                     design.SampleSize.PowerTarget,
				BootstrapResamples:              design.Analysis.BootstrapResamples,
				AnalysisSeed:                    design.Analysis.Seed,
				RandomizationSeed:               design.Randomization.Seed,
				MinimumNoiseScalePct:            design.SampleSize.MinimumNoiseScalePct,
			}
			expectedDesign, deriveErr := deriveDesign(design.DesignID, expectedProfile, expectedProfileBytes, options)
			if deriveErr != nil {
				addIssue(&verification, "benchmark design cannot be independently derived: %v", deriveErr)
			} else if !reflect.DeepEqual(design, expectedDesign) {
				addIssue(&verification, "benchmark design does not match independent sample-size derivation")
			}
		}
	}
	if verification.Profile != nil && verification.Design != nil {
		checkBytes(&verification, filepath.Join(dir, "summary.md"), summaryBytes(profile, design), "summary.md")
	}
	verification.Issues = uniqueSorted(verification.Issues)
	verification.Valid = verification.IsValid()
	return verification, nil
}

func checkDesignFilesystem(verification *VerifyResult, dir string) {
	info, err := os.Lstat(dir)
	if err != nil || info.Mode() != os.ModeDir|designDirectoryMode {
		addIssue(verification, "benchmark-design root is not a real 0755 directory")
	}
	handle, err := os.Open(dir)
	if err != nil {
		addIssue(verification, "open benchmark-design directory: %v", err)
		return
	}
	entries, readErr := handle.ReadDir(4)
	closeErr := handle.Close()
	if (readErr != nil && !errors.Is(readErr, io.EOF)) || closeErr != nil {
		addIssue(verification, "read benchmark-design directory: %v", errors.Join(readErr, closeErr))
		return
	}
	want := []struct {
		name    string
		maximum int64
	}{
		{name: "design.json", maximum: maxJSONBytes},
		{name: "noise-profile.json", maximum: maxJSONBytes},
		{name: "summary.md", maximum: maxSummaryBytes},
	}
	sort.Slice(entries, func(left, right int) bool { return entries[left].Name() < entries[right].Name() })
	if len(entries) != len(want) {
		addIssue(verification, "benchmark-design directory closure is invalid")
		return
	}
	for index, expected := range want {
		entryInfo, statErr := os.Lstat(filepath.Join(dir, entries[index].Name()))
		if statErr != nil || entries[index].Name() != expected.name || entryInfo.Mode() != designFileMode || entryInfo.Size() <= 0 || entryInfo.Size() > expected.maximum {
			addIssue(verification, "benchmark-design directory closure is invalid")
			return
		}
	}
	snapshot, err := artifactbundle.Scan(dir, "")
	if err != nil {
		addIssue(verification, "benchmark-design filesystem scan failed: %v", err)
		return
	}
	if len(snapshot.Directories) != 0 || len(snapshot.Files) != len(want) {
		addIssue(verification, "benchmark-design directory closure is invalid")
		return
	}
	for index, expected := range want {
		if snapshot.Files[index].Path != expected.name || snapshot.Files[index].Mode != artifactbundle.FileMode || snapshot.Files[index].Size <= 0 || snapshot.Files[index].Size > expected.maximum {
			addIssue(verification, "benchmark-design directory closure is invalid")
			break
		}
	}
}

func inferArtifactRoot(root, dir string) string {
	clean, _ := filepath.Abs(dir)
	if resolved, err := filepath.EvalSymlinks(clean); err == nil {
		clean = resolved
	}
	parent := filepath.Dir(clean)
	if filepath.Base(parent) == "benchmark-design" && filepath.Base(filepath.Dir(parent)) == "runs" {
		return filepath.Dir(filepath.Dir(parent))
	}
	absolute, err := filepath.Abs(root)
	if err == nil {
		if resolved, resolveErr := filepath.EvalSymlinks(absolute); resolveErr == nil {
			return resolved
		}
		return absolute
	}
	return root
}

func safeExistingJoin(root, reference string) (string, error) {
	if !evidence.IsPortablePath(reference) {
		return "", fmt.Errorf("reference is not portable")
	}
	base, err := filepath.Abs(root)
	if err != nil {
		return "", err
	}
	base, err = filepath.EvalSymlinks(base)
	if err != nil {
		return "", err
	}
	candidate := filepath.Join(base, filepath.FromSlash(reference))
	relative, err := filepath.Rel(base, candidate)
	if err != nil || relative == ".." || strings.HasPrefix(relative, ".."+string(filepath.Separator)) {
		return "", fmt.Errorf("reference escapes artifact root")
	}
	resolved, err := filepath.EvalSymlinks(candidate)
	if err != nil {
		return "", err
	}
	resolvedRelative, err := filepath.Rel(base, resolved)
	if err != nil || resolvedRelative == ".." || strings.HasPrefix(resolvedRelative, ".."+string(filepath.Separator)) || filepath.Clean(resolved) != filepath.Clean(candidate) {
		return "", fmt.Errorf("reference traverses a symlink or escapes artifact root")
	}
	return candidate, nil
}

func writeFileExclusive(path string, content []byte) error {
	file, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, designFileMode)
	if err != nil {
		return err
	}
	_, writeErr := file.Write(content)
	syncErr := file.Sync()
	closeErr := file.Close()
	chmodErr := os.Chmod(path, designFileMode)
	return errors.Join(writeErr, syncErr, closeErr, chmodErr)
}

func checkBytes(verification *VerifyResult, path string, expected []byte, label string) {
	content, err := strictjson.ReadFile(path, maxSummaryBytes)
	if err != nil {
		addIssue(verification, "%s read failed: %v", label, err)
		return
	}
	if !bytes.Equal(content, expected) {
		addIssue(verification, "%s does not match independent rendering", label)
	}
}

func summaryBytes(profile NoiseProfile, design Design) []byte {
	return []byte(fmt.Sprintf(`# Benchmark study design

Design: %s
Calibration: %s
Metric: %s (%s is better)
Noise scale: %.9g%%
Minimum detectable effect: %.9g%%
Practical regression threshold: %.9g%%
Confidence: %.9g
Power target: %.9g
Fixed counterbalance units: %d
Fixed execution blocks: %d
Randomization: %s (seed %d)
Stopping rule: %s
Conclusion: %s

This is a prospective planning artifact. The A/A calibration remains diagnostic-only, is not an A/B outcome, and the power value is a planning target rather than an achieved-power claim.
`, design.DesignID, profile.Calibration.RunID, design.Population.PrimaryMetric, design.Population.Direction,
		design.SampleSize.EffectiveBaseScalePct, design.Effect.MinimumDetectableEffectPct,
		design.Effect.PracticalRegressionThresholdPct, design.SampleSize.ConfidenceLevel,
		design.SampleSize.PowerTarget, design.SampleSize.FixedUnits, design.SampleSize.FixedBlocks,
		design.Randomization.Algorithm, design.Randomization.Seed, design.StoppingRule, design.Conclusion))
}

func addIssue(result *VerifyResult, format string, values ...any) {
	result.Issues = append(result.Issues, fmt.Sprintf(format, values...))
}

func uniqueSorted(values []string) []string {
	copyValues := append([]string(nil), values...)
	sort.Strings(copyValues)
	result := copyValues[:0]
	for _, value := range copyValues {
		if len(result) == 0 || result[len(result)-1] != value {
			result = append(result, value)
		}
	}
	return result
}
