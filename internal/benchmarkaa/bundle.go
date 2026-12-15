package benchmarkaa

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/r314tive/postgres-experiment-workbench/internal/artifactbundle"
	"github.com/r314tive/postgres-experiment-workbench/internal/benchmarkartifact"
	"github.com/r314tive/postgres-experiment-workbench/internal/benchmarkrun"
	"github.com/r314tive/postgres-experiment-workbench/internal/evidence"
	"github.com/r314tive/postgres-experiment-workbench/internal/pathguard"
	"github.com/r314tive/postgres-experiment-workbench/internal/releasearchive"
	"github.com/r314tive/postgres-experiment-workbench/internal/strictjson"
)

const (
	BundleSchemaVersion = "pgworkbench.benchmark-aa-bundle/v1"
	BundleArtifactType  = "pgworkbench.benchmark-aa-bundle"
	BundleInventoryName = "benchmark-aa-bundle.json"
)

type BundleInventory struct {
	SchemaVersion    string                     `json:"schema_version"`
	ArtifactType     string                     `json:"artifact_type"`
	RunID            string                     `json:"run_id"`
	RunRef           string                     `json:"run_ref"`
	RunResultDigest  string                     `json:"run_result_digest"`
	ArmARef          string                     `json:"arm_a_ref"`
	ArmAResultDigest string                     `json:"arm_a_result_digest"`
	ArmBRef          string                     `json:"arm_b_ref"`
	ArmBResultDigest string                     `json:"arm_b_result_digest"`
	FileCount        int                        `json:"file_count"`
	DirectoryCount   int                        `json:"directory_count"`
	TotalSizeBytes   int64                      `json:"total_size_bytes"`
	TreeDigest       string                     `json:"tree_digest"`
	Files            []artifactbundle.File      `json:"files"`
	Directories      []artifactbundle.Directory `json:"directories"`
}

type BundleResult struct {
	RunID      string `json:"run_id"`
	RunDir     string `json:"run_dir"`
	Output     string `json:"output"`
	RootName   string `json:"root_name"`
	Files      int    `json:"files"`
	Bytes      int64  `json:"bytes"`
	Digest     string `json:"digest"`
	TreeDigest string `json:"tree_digest"`
	Series     int    `json:"series"`
	LinkedRuns int    `json:"linked_runs"`
}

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
	if !verification.IsValid() || verification.Result == nil {
		return BundleResult{}, fmt.Errorf("A/A benchmark artifact is invalid: %s", strings.Join(verification.Issues, "; "))
	}
	result := *verification.Result
	artifactRoot := inferArtifactRoot(root, verification.Dir)
	if output == "" {
		output = verification.Dir + ".tar.gz"
	} else if !filepath.IsAbs(output) {
		output = filepath.Join(root, output)
	}
	for _, source := range []struct{ path, label string }{
		{verification.Dir, "A/A run"},
	} {
		output, err = resolveBundleOutput(source.path, output, source.label)
		if err != nil {
			return BundleResult{}, err
		}
	}

	seriesRefs := []SeriesRef{result.ArmA, result.ArmB}
	seriesSources := make([]struct {
		reference SeriesRef
		source    string
		series    benchmarkrun.Series
	}, 0, 2)
	linkedByRef := make(map[string]string)
	for _, reference := range seriesRefs {
		source, err := safeExistingJoin(artifactRoot, reference.Ref)
		if err != nil {
			return BundleResult{}, err
		}
		output, err = resolveBundleOutput(source, output, "series "+reference.RunID)
		if err != nil {
			return BundleResult{}, err
		}
		checked, err := benchmarkartifact.Verify(artifactRoot, source)
		if err != nil {
			return BundleResult{}, fmt.Errorf("verify A/A series %s before bundling: %w", reference.RunID, err)
		}
		if checked.Series == nil || !checked.IsValid() {
			return BundleResult{}, fmt.Errorf("verify A/A series %s before bundling: %s", reference.RunID, strings.Join(checked.Issues, "; "))
		}
		series := *checked.Series
		seriesSources = append(seriesSources, struct {
			reference SeriesRef
			source    string
			series    benchmarkrun.Series
		}{reference, source, series})
		for _, trial := range series.Trials {
			if previous, exists := linkedByRef[trial.RunRef]; exists && previous != trial.RunID {
				return BundleResult{}, fmt.Errorf("linked run reference collision between %s and %s", previous, trial.RunID)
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
		source, err := safeExistingJoin(artifactRoot, reference)
		if err != nil {
			return BundleResult{}, fmt.Errorf("resolve linked A/A trial %s: %w", linkedByRef[reference], err)
		}
		output, err = resolveBundleOutput(source, output, "linked trial "+linkedByRef[reference])
		if err != nil {
			return BundleResult{}, err
		}
	}

	stageOuter, err := os.MkdirTemp("", ".pgworkbench-aa-bundle-*")
	if err != nil {
		return BundleResult{}, err
	}
	defer os.RemoveAll(stageOuter)
	if err := os.Chmod(stageOuter, 0o700); err != nil {
		return BundleResult{}, err
	}
	stage := filepath.Join(stageOuter, "content")
	if err := os.Mkdir(stage, aaArtifactDirectoryMode); err != nil {
		return BundleResult{}, err
	}
	if err := os.Chmod(stage, aaArtifactDirectoryMode); err != nil {
		return BundleResult{}, err
	}
	runRef := filepath.ToSlash(filepath.Join("runs", "benchmark-aa", result.RunID))
	runDestination, err := safeStageJoin(stage, runRef)
	if err != nil {
		return BundleResult{}, err
	}
	if err := artifactbundle.CopyTree(verification.Dir, runDestination); err != nil {
		return BundleResult{}, err
	}
	for _, seriesSource := range seriesSources {
		destination, err := safeStageJoin(stage, seriesSource.reference.Ref)
		if err != nil {
			return BundleResult{}, err
		}
		if err := artifactbundle.CopyTree(seriesSource.source, destination); err != nil {
			return BundleResult{}, err
		}
	}
	for _, reference := range linkedRefs {
		source, err := safeExistingJoin(artifactRoot, reference)
		if err != nil {
			return BundleResult{}, err
		}
		destination, err := safeStageJoin(stage, reference)
		if err != nil {
			return BundleResult{}, err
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
	totalSizeBytes, totalOK := totalBundleBytes(snapshot.Files)
	if !totalOK {
		return BundleResult{}, fmt.Errorf("A/A bundle byte total exceeds its bounded contract")
	}
	runResultDigest, err := evidence.DigestFile(filepath.Join(verification.Dir, "result.json"))
	if err != nil {
		return BundleResult{}, err
	}
	inventory := BundleInventory{
		SchemaVersion: BundleSchemaVersion, ArtifactType: BundleArtifactType,
		RunID: result.RunID, RunRef: runRef, RunResultDigest: runResultDigest,
		ArmARef: result.ArmA.Ref, ArmAResultDigest: result.ArmA.ResultDigest,
		ArmBRef: result.ArmB.Ref, ArmBResultDigest: result.ArmB.ResultDigest,
		FileCount: len(snapshot.Files), DirectoryCount: len(snapshot.Directories), TotalSizeBytes: totalSizeBytes,
		TreeDigest: treeDigest, Files: snapshot.Files, Directories: snapshot.Directories,
	}
	content, err := json.MarshalIndent(inventory, "", "  ")
	if err != nil {
		return BundleResult{}, err
	}
	if err := writeFileAtomic(filepath.Join(stage, BundleInventoryName), append(content, '\n'), 0o644); err != nil {
		return BundleResult{}, err
	}
	if beforeStageVerify != nil {
		if err := beforeStageVerify(stage); err != nil {
			return BundleResult{}, fmt.Errorf("prepare staged A/A bundle verification: %w", err)
		}
	}
	staged, err := VerifyBundle(stage, runDestination)
	if err != nil {
		return BundleResult{}, fmt.Errorf("verify staged A/A bundle: %w", err)
	}
	if !staged.IsValid() {
		return BundleResult{}, fmt.Errorf("staged A/A bundle is invalid: %s", strings.Join(staged.Issues, "; "))
	}
	if epoch.IsZero() {
		epoch = time.Unix(0, 0).UTC()
	}
	rootName := "pgworkbench-benchmark-aa-" + result.RunID
	archive, err := releasearchive.CreateWithSourceValidation(stage, output, rootName, epoch, func(sourceRoot string) error {
		if beforeArchiveSourceValidation != nil {
			if err := beforeArchiveSourceValidation(sourceRoot); err != nil {
				return fmt.Errorf("prepare terminal A/A archive source validation: %w", err)
			}
		}
		terminal, err := VerifyBundle(sourceRoot, runDestination)
		if err != nil {
			return err
		}
		if !terminal.IsValid() {
			return fmt.Errorf("terminal A/A archive source is invalid: %s", strings.Join(terminal.Issues, "; "))
		}
		return nil
	})
	if err != nil {
		return BundleResult{}, err
	}
	return BundleResult{RunID: result.RunID, RunDir: verification.Dir, Output: archive.Output, RootName: archive.RootName, Files: archive.Files, Bytes: archive.Bytes, Digest: archive.SHA256, TreeDigest: treeDigest, Series: 2, LinkedRuns: len(linkedRefs)}, nil
}

func VerifyBundle(root, input string) (VerifyResult, error) {
	result, err := Verify(root, input)
	if err != nil {
		return result, err
	}
	artifactRoot := inferArtifactRoot(root, result.Dir)
	rootInfo, rootErr := os.Lstat(artifactRoot)
	if rootErr != nil || rootInfo.Mode() != os.ModeDir|aaArtifactDirectoryMode {
		addIssue(&result, "A/A bundle root is not a real 0755 directory")
	}
	var inventory BundleInventory
	if err := strictjson.LoadFileRequired(filepath.Join(artifactRoot, BundleInventoryName), maxAAJSONBytes, &inventory); err != nil {
		addIssue(&result, "%s parse failed: %v", BundleInventoryName, err)
		result.Valid = false
		return result, nil
	}
	if inventory.SchemaVersion != BundleSchemaVersion || inventory.ArtifactType != BundleArtifactType {
		addIssue(&result, "unsupported A/A bundle schema or artifact type")
	}
	if result.Result != nil {
		wantRunRef := filepath.ToSlash(filepath.Join("runs", "benchmark-aa", result.Result.RunID))
		runDigest, digestErr := evidence.DigestFile(filepath.Join(result.Dir, "result.json"))
		if digestErr != nil || inventory.RunID != result.Result.RunID || inventory.RunRef != wantRunRef || inventory.RunResultDigest != runDigest || inventory.ArmARef != result.Result.ArmA.Ref || inventory.ArmAResultDigest != result.Result.ArmA.ResultDigest || inventory.ArmBRef != result.Result.ArmB.Ref || inventory.ArmBResultDigest != result.Result.ArmB.ResultDigest {
			addIssue(&result, "A/A bundle identity mismatch")
		}
	}
	totalSizeBytes, totalOK := totalBundleBytes(inventory.Files)
	if inventory.Files == nil || inventory.Directories == nil || inventory.FileCount != len(inventory.Files) || inventory.DirectoryCount != len(inventory.Directories) || !totalOK || inventory.TotalSizeBytes != totalSizeBytes || !evidence.IsDigest(inventory.TreeDigest) {
		addIssue(&result, "A/A bundle inventory summary is invalid")
	}
	recorded := artifactbundle.Snapshot{Files: inventory.Files, Directories: inventory.Directories}
	if digest, digestErr := artifactbundle.TreeDigest(recorded); digestErr != nil || digest != inventory.TreeDigest {
		addIssue(&result, "A/A bundle tree digest mismatch")
	}
	actual, scanErr := artifactbundle.Scan(artifactRoot, BundleInventoryName)
	if scanErr != nil {
		addIssue(&result, "scan A/A bundle closure: %v", scanErr)
	} else {
		for _, issue := range artifactbundle.Compare(recorded, actual) {
			addIssue(&result, "A/A bundle: %s", issue)
		}
	}
	result.Valid = result.IsValid()
	return result, nil
}

func resolveBundleOutput(source, output, label string) (string, error) {
	resolved, err := pathguard.ResolveOutputOutside(source, output)
	if err != nil {
		return "", fmt.Errorf("resolve A/A bundle output outside %s: %w", label, err)
	}
	return resolved, nil
}

func safeStageJoin(base, reference string) (string, error) {
	if !evidence.IsPortablePath(reference) {
		return "", fmt.Errorf("A/A bundle destination is not portable: %s", reference)
	}
	path := filepath.Join(base, filepath.FromSlash(reference))
	relative, err := filepath.Rel(base, path)
	if err != nil || relative == ".." || strings.HasPrefix(relative, ".."+string(filepath.Separator)) {
		return "", fmt.Errorf("A/A bundle destination escapes staging root")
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

func RenderBundle(w io.Writer, result BundleResult) error {
	_, err := fmt.Fprintf(w, "CREATED: A/A bundle output=%s digest=%s run=%s files=%d bytes=%d tree_digest=%s\n", result.Output, result.Digest, result.RunID, result.Files, result.Bytes, result.TreeDigest)
	return err
}
