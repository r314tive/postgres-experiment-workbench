package benchmarkdesign

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/r314tive/postgres-experiment-workbench/internal/artifactbundle"
	"github.com/r314tive/postgres-experiment-workbench/internal/benchmarkaa"
	"github.com/r314tive/postgres-experiment-workbench/internal/benchmarkartifact"
	"github.com/r314tive/postgres-experiment-workbench/internal/benchmarkrun"
	"github.com/r314tive/postgres-experiment-workbench/internal/evidence"
	"github.com/r314tive/postgres-experiment-workbench/internal/pathguard"
	"github.com/r314tive/postgres-experiment-workbench/internal/releasearchive"
	"github.com/r314tive/postgres-experiment-workbench/internal/strictjson"
)

func CreateBundle(root, input, output string, epoch time.Time) (BundleResult, error) {
	return createBundle(root, input, output, epoch, nil)
}

func createBundle(root, input, output string, epoch time.Time, beforeStageVerify func(string) error) (BundleResult, error) {
	return createBundleWithArchiveValidationHook(root, input, output, epoch, beforeStageVerify, nil)
}

func createBundleWithArchiveValidationHook(root, input, output string, epoch time.Time, beforeStageVerify, beforeArchiveSourceValidation func(string) error) (BundleResult, error) {
	verification, err := Verify(root, input)
	if err != nil {
		return BundleResult{}, err
	}
	if !verification.IsValid() || verification.Profile == nil || verification.Design == nil {
		return BundleResult{}, fmt.Errorf("benchmark design is invalid: %s", strings.Join(verification.Issues, "; "))
	}
	profile, design := *verification.Profile, verification.Design.metadata()
	artifactRoot := inferArtifactRoot(root, verification.Dir)
	if output == "" {
		output = verification.Dir + ".tar.gz"
	} else if !filepath.IsAbs(output) {
		output = filepath.Join(root, output)
	}
	output, err = resolveBundleOutput(verification.Dir, output, "benchmark design")
	if err != nil {
		return BundleResult{}, err
	}

	calibrationDir, err := safeExistingJoin(artifactRoot, profile.Calibration.RunRef)
	if err != nil {
		return BundleResult{}, err
	}
	output, err = resolveBundleOutput(calibrationDir, output, "A/A calibration")
	if err != nil {
		return BundleResult{}, err
	}
	verifiedAA, err := benchmarkaa.Verify(artifactRoot, calibrationDir)
	if err != nil || !verifiedAA.IsValid() || verifiedAA.Result == nil {
		if err != nil {
			return BundleResult{}, fmt.Errorf("verify A/A calibration before bundling: %w", err)
		}
		return BundleResult{}, fmt.Errorf("A/A calibration is invalid: %s", strings.Join(verifiedAA.Issues, "; "))
	}
	aaResult := *verifiedAA.Result

	type seriesSource struct {
		reference benchmarkaa.SeriesRef
		source    string
		series    benchmarkrun.Series
	}
	seriesSources := make([]seriesSource, 0, 2)
	linkedByRef := make(map[string]string)
	for _, reference := range []benchmarkaa.SeriesRef{aaResult.ArmA, aaResult.ArmB} {
		source, joinErr := safeExistingJoin(artifactRoot, reference.Ref)
		if joinErr != nil {
			return BundleResult{}, fmt.Errorf("resolve A/A series %s: %w", reference.RunID, joinErr)
		}
		output, err = resolveBundleOutput(source, output, "A/A series "+reference.RunID)
		if err != nil {
			return BundleResult{}, err
		}
		checked, verifyErr := benchmarkartifact.Verify(artifactRoot, source)
		if verifyErr != nil || !checked.IsValid() || checked.Series == nil {
			if verifyErr != nil {
				return BundleResult{}, fmt.Errorf("verify A/A series %s: %w", reference.RunID, verifyErr)
			}
			return BundleResult{}, fmt.Errorf("A/A series %s is invalid: %s", reference.RunID, strings.Join(checked.Issues, "; "))
		}
		series := *checked.Series
		seriesSources = append(seriesSources, seriesSource{reference: reference, source: source, series: series})
		for _, trial := range series.Trials {
			if previous, exists := linkedByRef[trial.RunRef]; exists && previous != trial.RunID {
				return BundleResult{}, fmt.Errorf("linked A/A run reference collision between %s and %s", previous, trial.RunID)
			}
			linkedByRef[trial.RunRef] = trial.RunID
		}
	}
	linkedRefs := make([]string, 0, len(linkedByRef))
	for reference := range linkedByRef {
		linkedRefs = append(linkedRefs, reference)
	}
	sort.Strings(linkedRefs)
	for _, reference := range linkedRefs {
		source, joinErr := safeExistingJoin(artifactRoot, reference)
		if joinErr != nil {
			return BundleResult{}, fmt.Errorf("resolve linked A/A run %s: %w", linkedByRef[reference], joinErr)
		}
		output, err = resolveBundleOutput(source, output, "linked A/A run "+linkedByRef[reference])
		if err != nil {
			return BundleResult{}, err
		}
	}

	stageOuter, err := os.MkdirTemp("", ".pgworkbench-design-bundle-*")
	if err != nil {
		return BundleResult{}, err
	}
	defer os.RemoveAll(stageOuter)
	if err := os.Chmod(stageOuter, 0o700); err != nil {
		return BundleResult{}, err
	}
	stage := filepath.Join(stageOuter, "content")
	if err := os.Mkdir(stage, designDirectoryMode); err != nil {
		return BundleResult{}, err
	}
	if err := os.Chmod(stage, designDirectoryMode); err != nil {
		return BundleResult{}, err
	}
	designRef := filepath.ToSlash(filepath.Join("runs", "benchmark-design", design.DesignID))
	designDestination, err := safeStageJoin(stage, designRef)
	if err != nil {
		return BundleResult{}, err
	}
	if err := artifactbundle.CopyTree(verification.Dir, designDestination); err != nil {
		return BundleResult{}, err
	}
	calibrationDestination, err := safeStageJoin(stage, profile.Calibration.RunRef)
	if err != nil {
		return BundleResult{}, err
	}
	if err := artifactbundle.CopyTree(calibrationDir, calibrationDestination); err != nil {
		return BundleResult{}, err
	}
	for _, item := range seriesSources {
		destination, joinErr := safeStageJoin(stage, item.reference.Ref)
		if joinErr != nil {
			return BundleResult{}, joinErr
		}
		if err := artifactbundle.CopyTree(item.source, destination); err != nil {
			return BundleResult{}, err
		}
	}
	for _, reference := range linkedRefs {
		source, joinErr := safeExistingJoin(artifactRoot, reference)
		if joinErr != nil {
			return BundleResult{}, joinErr
		}
		destination, joinErr := safeStageJoin(stage, reference)
		if joinErr != nil {
			return BundleResult{}, joinErr
		}
		if err := artifactbundle.CopyTree(source, destination); err != nil {
			return BundleResult{}, err
		}
	}

	snapshot, err := artifactbundle.Scan(stage, BundleInventoryName)
	if err != nil {
		return BundleResult{}, err
	}
	treeDigest, err := artifactbundle.TreeDigest(snapshot)
	if err != nil {
		return BundleResult{}, err
	}
	totalSize, ok := totalBundleBytes(snapshot.Files)
	if !ok {
		return BundleResult{}, fmt.Errorf("benchmark-design bundle byte total exceeds its bounded contract")
	}
	designFileDigest, err := evidence.DigestFile(filepath.Join(verification.Dir, "design.json"))
	if err != nil {
		return BundleResult{}, err
	}
	profileFileDigest, err := evidence.DigestFile(filepath.Join(verification.Dir, "noise-profile.json"))
	if err != nil {
		return BundleResult{}, err
	}
	inventory := BundleInventory{
		SchemaVersion: BundleSchemaVersion, ArtifactType: BundleArtifactType,
		DesignID: design.DesignID, DesignRef: designRef, DesignFileDigest: designFileDigest, DesignDigest: design.Digest,
		NoiseProfileFileDigest: profileFileDigest, NoiseProfileDigest: profile.Digest,
		CalibrationRunRef: profile.Calibration.RunRef, CalibrationResultFileDigest: profile.Calibration.ResultFileDigest,
		ArmARef: aaResult.ArmA.Ref, ArmAResultDigest: aaResult.ArmA.ResultDigest,
		ArmBRef: aaResult.ArmB.Ref, ArmBResultDigest: aaResult.ArmB.ResultDigest,
		LinkedRunCount: len(linkedRefs), FileCount: len(snapshot.Files), DirectoryCount: len(snapshot.Directories),
		TotalSizeBytes: totalSize, TreeDigest: treeDigest, Files: snapshot.Files, Directories: snapshot.Directories,
	}
	content, err := json.MarshalIndent(inventory, "", "  ")
	if err != nil {
		return BundleResult{}, err
	}
	if err := writeFileExclusive(filepath.Join(stage, BundleInventoryName), append(content, '\n')); err != nil {
		return BundleResult{}, err
	}
	if beforeStageVerify != nil {
		if err := beforeStageVerify(stage); err != nil {
			return BundleResult{}, fmt.Errorf("prepare staged benchmark-design bundle verification: %w", err)
		}
	}
	staged, err := VerifyBundle(stage, designDestination)
	if err != nil {
		return BundleResult{}, fmt.Errorf("verify staged benchmark-design bundle: %w", err)
	}
	if !staged.IsValid() {
		return BundleResult{}, fmt.Errorf("staged benchmark-design bundle is invalid: %s", strings.Join(staged.Issues, "; "))
	}
	if epoch.IsZero() {
		epoch = time.Unix(0, 0).UTC()
	}
	rootName := "pgworkbench-benchmark-design-" + design.DesignID
	archive, err := releasearchive.CreateWithSourceValidation(stage, output, rootName, epoch, func(sourceRoot string) error {
		if beforeArchiveSourceValidation != nil {
			if err := beforeArchiveSourceValidation(sourceRoot); err != nil {
				return fmt.Errorf("prepare terminal benchmark-design archive source validation: %w", err)
			}
		}
		terminal, verifyErr := VerifyBundle(sourceRoot, designDestination)
		if verifyErr != nil {
			return verifyErr
		}
		if !terminal.IsValid() {
			return fmt.Errorf("terminal benchmark-design archive source is invalid: %s", strings.Join(terminal.Issues, "; "))
		}
		return nil
	})
	if err != nil {
		return BundleResult{}, err
	}
	return BundleResult{
		DesignID: design.DesignID, DesignDir: verification.Dir, Output: archive.Output, RootName: archive.RootName,
		Files: archive.Files, Bytes: archive.Bytes, Digest: archive.SHA256, TreeDigest: treeDigest,
		Series: 2, LinkedRuns: len(linkedRefs),
	}, nil
}

func VerifyBundle(root, input string) (VerifyResult, error) {
	result, err := Verify(root, input)
	if err != nil {
		return result, err
	}
	artifactRoot := inferArtifactRoot(root, result.Dir)
	rootInfo, rootErr := os.Lstat(artifactRoot)
	if rootErr != nil || rootInfo.Mode() != os.ModeDir|designDirectoryMode {
		addIssue(&result, "benchmark-design bundle root is not a real 0755 directory")
	}
	inventoryPath := filepath.Join(artifactRoot, BundleInventoryName)
	inventoryBytes, inventoryReadErr := strictjson.ReadFile(inventoryPath, maxJSONBytes)
	var inventory BundleInventory
	if inventoryReadErr != nil {
		addIssue(&result, "%s read failed: %v", BundleInventoryName, inventoryReadErr)
		result.Issues = uniqueSorted(result.Issues)
		result.Valid = false
		return result, nil
	}
	if err := strictjson.ParseRequired(inventoryBytes, &inventory); err != nil {
		addIssue(&result, "%s parse failed: %v", BundleInventoryName, err)
		result.Issues = uniqueSorted(result.Issues)
		result.Valid = false
		return result, nil
	}
	if canonical, marshalErr := marshalJSON(inventory); marshalErr != nil || !bytes.Equal(canonical, inventoryBytes) {
		addIssue(&result, "%s is not in canonical form", BundleInventoryName)
	}
	if err := validateBundleInventory(inventory); err != nil {
		addIssue(&result, "benchmark-design bundle inventory is invalid: %v", err)
	}
	var expectedRoots []string
	if result.Profile != nil && result.Design != nil {
		designFileDigest, designErr := evidence.DigestFile(filepath.Join(result.Dir, "design.json"))
		profileFileDigest, profileErr := evidence.DigestFile(filepath.Join(result.Dir, "noise-profile.json"))
		wantDesignRef := filepath.ToSlash(filepath.Join("runs", "benchmark-design", result.Design.ID()))
		calibrationPath, calibrationErr := safeExistingJoin(artifactRoot, result.Profile.Calibration.RunRef)
		var aaResult *benchmarkaa.Result
		if calibrationErr == nil {
			checked, verifyErr := benchmarkaa.Verify(artifactRoot, calibrationPath)
			if verifyErr == nil && checked.IsValid() {
				aaResult = checked.Result
			}
		}
		identityOK := designErr == nil && profileErr == nil && inventory.DesignID == result.Design.ID() && inventory.DesignRef == wantDesignRef && inventory.DesignFileDigest == designFileDigest && inventory.DesignDigest == result.Design.DigestValue() && inventory.NoiseProfileFileDigest == profileFileDigest && inventory.NoiseProfileDigest == result.Profile.Digest && inventory.CalibrationRunRef == result.Profile.Calibration.RunRef && inventory.CalibrationResultFileDigest == result.Profile.Calibration.ResultFileDigest
		if aaResult == nil || inventory.ArmARef != aaResult.ArmA.Ref || inventory.ArmAResultDigest != aaResult.ArmA.ResultDigest || inventory.ArmBRef != aaResult.ArmB.Ref || inventory.ArmBResultDigest != aaResult.ArmB.ResultDigest {
			identityOK = false
		} else {
			roots, linkedRunCount, rootsErr := expectedBundleRootRefs(artifactRoot, wantDesignRef, result.Profile.Calibration.RunRef, *aaResult)
			if rootsErr != nil {
				addIssue(&result, "derive benchmark-design bundle evidence roots: %v", rootsErr)
				identityOK = false
			} else {
				expectedRoots = roots
				if inventory.LinkedRunCount != linkedRunCount || aaResult.SourceClosure.RootCount != linkedRunCount+2 {
					identityOK = false
				}
			}
		}
		if !identityOK {
			addIssue(&result, "benchmark-design bundle identity mismatch")
		}
	}
	recorded := artifactbundle.Snapshot{Files: inventory.Files, Directories: inventory.Directories}
	for _, issue := range validateBundleTopology(recorded, expectedRoots) {
		addIssue(&result, "benchmark-design bundle: %s", issue)
	}
	actual, scanErr := artifactbundle.Scan(artifactRoot, BundleInventoryName)
	if scanErr != nil {
		addIssue(&result, "scan benchmark-design bundle closure: %v", scanErr)
	} else {
		for _, issue := range artifactbundle.Compare(recorded, actual) {
			addIssue(&result, "benchmark-design bundle: %s", issue)
		}
	}
	result.Issues = uniqueSorted(result.Issues)
	result.Valid = result.IsValid()
	return result, nil
}

func expectedBundleRootRefs(artifactRoot, designRef, calibrationRef string, aaResult benchmarkaa.Result) ([]string, int, error) {
	roots := []string{designRef, calibrationRef}
	linkedByRef := make(map[string]string)
	for _, reference := range []benchmarkaa.SeriesRef{aaResult.ArmA, aaResult.ArmB} {
		source, err := safeExistingJoin(artifactRoot, reference.Ref)
		if err != nil {
			return nil, 0, fmt.Errorf("resolve A/A series %s: %w", reference.RunID, err)
		}
		checked, err := benchmarkartifact.Verify(artifactRoot, source)
		if err != nil || !checked.IsValid() || checked.Series == nil {
			if err != nil {
				return nil, 0, fmt.Errorf("verify A/A series %s: %w", reference.RunID, err)
			}
			return nil, 0, fmt.Errorf("A/A series %s is invalid: %s", reference.RunID, strings.Join(checked.Issues, "; "))
		}
		seriesDigest, err := evidence.DigestFile(filepath.Join(source, "result.json"))
		if err != nil || checked.Series.RunID != reference.RunID || seriesDigest != reference.ResultDigest {
			return nil, 0, fmt.Errorf("A/A series %s identity changed", reference.RunID)
		}
		roots = append(roots, reference.Ref)
		for _, trial := range checked.Series.Trials {
			want := filepath.ToSlash(filepath.Join("runs", trial.RunID))
			if trial.RunRef != want || !evidence.IsPortablePath(trial.RunRef) {
				return nil, 0, fmt.Errorf("A/A series %s contains a non-canonical linked run reference", reference.RunID)
			}
			if previous, exists := linkedByRef[trial.RunRef]; exists && previous != trial.RunID {
				return nil, 0, fmt.Errorf("linked A/A run reference collision between %s and %s", previous, trial.RunID)
			}
			linkedByRef[trial.RunRef] = trial.RunID
		}
	}
	linkedRefs := make([]string, 0, len(linkedByRef))
	for reference := range linkedByRef {
		linkedRefs = append(linkedRefs, reference)
	}
	sort.Strings(linkedRefs)
	roots = append(roots, linkedRefs...)
	roots = uniqueSorted(roots)
	if len(roots) != 4+len(linkedRefs) {
		return nil, 0, fmt.Errorf("benchmark-design bundle evidence roots collide")
	}
	return roots, len(linkedRefs), nil
}

func validateBundleTopology(snapshot artifactbundle.Snapshot, expectedRoots []string) []string {
	if len(expectedRoots) == 0 {
		return nil
	}
	rootDirectories := make(map[string]struct{}, len(snapshot.Directories))
	var issues []string
	for _, directory := range snapshot.Directories {
		rootDirectories[directory.Path] = struct{}{}
		if !bundleDirectoryBelongsToExpectedRoots(directory.Path, expectedRoots) {
			issues = append(issues, "directory is outside the expected evidence roots: "+directory.Path)
		}
	}
	for _, file := range snapshot.Files {
		if !bundleFileBelongsToExpectedRoots(file.Path, expectedRoots) {
			issues = append(issues, "file is outside the expected evidence roots: "+file.Path)
		}
	}
	for _, root := range expectedRoots {
		if _, exists := rootDirectories[root]; !exists {
			issues = append(issues, "expected evidence root is missing: "+root)
		}
	}
	return uniqueSorted(issues)
}

func bundleFileBelongsToExpectedRoots(reference string, expectedRoots []string) bool {
	for _, root := range expectedRoots {
		if strings.HasPrefix(reference, root+"/") {
			return true
		}
	}
	return false
}

func bundleDirectoryBelongsToExpectedRoots(reference string, expectedRoots []string) bool {
	for _, root := range expectedRoots {
		if reference == root || strings.HasPrefix(reference, root+"/") || strings.HasPrefix(root, reference+"/") {
			return true
		}
	}
	return false
}

func validateBundleInventory(inventory BundleInventory) error {
	if inventory.SchemaVersion != BundleSchemaVersion || inventory.ArtifactType != BundleArtifactType || !benchmarkrun.ValidRunID(inventory.DesignID) {
		return fmt.Errorf("unsupported schema, artifact type, or design identity")
	}
	wantDesignRef := filepath.ToSlash(filepath.Join("runs", "benchmark-design", inventory.DesignID))
	if inventory.DesignRef != wantDesignRef || !evidence.IsPortablePath(inventory.DesignRef) || !evidence.IsPortablePath(inventory.CalibrationRunRef) || !evidence.IsPortablePath(inventory.ArmARef) || !evidence.IsPortablePath(inventory.ArmBRef) {
		return fmt.Errorf("non-canonical bundle reference")
	}
	for _, digest := range []string{inventory.DesignFileDigest, inventory.DesignDigest, inventory.NoiseProfileFileDigest, inventory.NoiseProfileDigest, inventory.CalibrationResultFileDigest, inventory.ArmAResultDigest, inventory.ArmBResultDigest, inventory.TreeDigest} {
		if !evidence.IsDigest(digest) {
			return fmt.Errorf("invalid bundle digest")
		}
	}
	totalSize, totalOK := totalBundleBytes(inventory.Files)
	if inventory.Files == nil || inventory.Directories == nil || inventory.FileCount != len(inventory.Files) || inventory.FileCount < 1 || inventory.FileCount > artifactbundle.MaxFiles || inventory.DirectoryCount != len(inventory.Directories) || inventory.DirectoryCount < 1 || inventory.DirectoryCount > artifactbundle.MaxDirectories || inventory.LinkedRunCount < 1 || inventory.LinkedRunCount > 4*MaximumUnits || !totalOK || inventory.TotalSizeBytes != totalSize || inventory.TotalSizeBytes < 1 || inventory.TotalSizeBytes > artifactbundle.MaxTotalBytes {
		return fmt.Errorf("invalid bundle population summary")
	}
	snapshot := artifactbundle.Snapshot{Files: inventory.Files, Directories: inventory.Directories}
	digest, err := artifactbundle.TreeDigest(snapshot)
	if err != nil || digest != inventory.TreeDigest {
		return fmt.Errorf("bundle tree digest mismatch")
	}
	return nil
}

func resolveBundleOutput(source, output, label string) (string, error) {
	resolved, err := pathguard.ResolveOutputOutside(source, output)
	if err != nil {
		return "", fmt.Errorf("resolve benchmark-design bundle output outside %s: %w", label, err)
	}
	return resolved, nil
}

func safeStageJoin(root, reference string) (string, error) {
	if !evidence.IsPortablePath(reference) {
		return "", fmt.Errorf("benchmark-design bundle path is not portable: %s", reference)
	}
	path := filepath.Join(root, filepath.FromSlash(reference))
	relative, err := filepath.Rel(root, path)
	if err != nil || relative == ".." || strings.HasPrefix(relative, ".."+string(filepath.Separator)) {
		return "", fmt.Errorf("benchmark-design bundle path escapes staging root")
	}
	return path, nil
}

func totalBundleBytes(files []artifactbundle.File) (int64, bool) {
	var total int64
	for _, file := range files {
		if file.Size < 0 || file.Size > artifactbundle.MaxTotalBytes-total {
			return 0, false
		}
		total += file.Size
	}
	return total, true
}
