package benchmarkdesign

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/r314tive/postgres-experiment-workbench/internal/artifactbundle"
	"github.com/r314tive/postgres-experiment-workbench/internal/evidence"
	"github.com/r314tive/postgres-experiment-workbench/internal/pathguard"
)

func TestDesignFilesystemPreflightRejectsOversizedSummary(t *testing.T) {
	dir := t.TempDir()
	if err := os.Chmod(dir, designDirectoryMode); err != nil {
		t.Fatal(err)
	}
	writeDesignFile(t, filepath.Join(dir, "design.json"), "{}\n", designFileMode)
	writeDesignFile(t, filepath.Join(dir, "noise-profile.json"), "{}\n", designFileMode)
	writeDesignFile(t, filepath.Join(dir, "summary.md"), strings.Repeat("x", int(maxSummaryBytes)+1), designFileMode)

	verification := VerifyResult{Dir: dir, Issues: []string{}}
	checkDesignFilesystem(&verification, dir)
	if verification.IsValid() || !designIssuesContain(verification.Issues, "benchmark-design directory closure is invalid") {
		t.Fatalf("oversized summary passed filesystem preflight: %v", verification.Issues)
	}
}

func TestCreateAndIndependentVerifyFromCompletedAA(t *testing.T) {
	fixture := produceDesignAAFixture(t, "design-source-aa")
	options := testDesignOptionsV2("prospective-study")
	created, err := Create(fixture.root, fixture.result.ArtifactDir, options)
	if err != nil {
		t.Fatal(err)
	}

	if created.Dir != filepath.Join(fixture.root, "runs", "benchmark-design", options.DesignID) {
		t.Fatalf("design artifact path is not canonical: %q", created.Dir)
	}
	if created.Profile.Calibration.RunID != fixture.result.RunID || created.Profile.Calibration.ResultDigest != fixture.result.Digest || created.Profile.Calibration.SourceClosureTreeDigest != fixture.result.SourceClosure.TreeDigest {
		t.Fatalf("noise profile does not bind the verified A/A identity: %#v", created.Profile.Calibration)
	}
	if created.Profile.LogEstimate.UnitsN != 5 || len(created.Profile.LogUnits) != 5 || created.Profile.LogEstimate.SampleStddevLogPoints != 0 {
		t.Fatalf("zero-effect A/A was not reduced to five complete AB/BA units: %#v", created.Profile.LogEstimate)
	}
	if created.Design.V2.SampleSize.Noise.Log.MinimumNoiseScalePct != options.MinimumNoiseScalePct || created.Design.V2.SampleSize.FixedUnits != MinimumUnits || created.Design.V2.SampleSize.FixedBlocks != 2*MinimumUnits {
		t.Fatalf("fixed design does not bind the declared zero-noise floor: %#v", created.Design.V2.SampleSize)
	}
	if created.Design.V2.CalibrationOutcomeReuseAllowed || created.Design.V2.PostObservationExtensionAllowed || created.Design.V2.StoppingRule != StoppingRule || created.Design.V2.CalibrationUse != CalibrationUse {
		t.Fatalf("design widened the prospective assurance boundary: %#v", created.Design)
	}

	verification, err := Verify(fixture.root, created.Dir)
	if err != nil {
		t.Fatal(err)
	}
	if !verification.IsValid() || verification.Profile == nil || verification.Design == nil {
		t.Fatalf("created benchmark design does not independently verify: %#v", verification)
	}
	for _, name := range []string{"noise-profile.json", "design.json", "summary.md"} {
		info, err := os.Lstat(filepath.Join(created.Dir, name))
		if err != nil || info.Mode() != 0o644 {
			t.Fatalf("artifact file %s is not canonical 0644: info=%v err=%v", name, info, err)
		}
	}
	if _, err := Create(fixture.root, fixture.result.ArtifactDir, options); !errors.Is(err, pathguard.ErrOutputExists) {
		t.Fatalf("immutable design was overwritten: %v", err)
	}
	secondVerification, err := Verify(fixture.root, created.Dir)
	if err != nil || !secondVerification.IsValid() {
		t.Fatalf("overwrite rejection damaged the design: verification=%#v err=%v", secondVerification, err)
	}
}

func TestCreateAcceptsLexicalAliasesForRootAndAbsoluteCalibrationPath(t *testing.T) {
	fixture := produceDesignAAFixture(t, "aliased-root-aa")
	alias := filepath.Join(t.TempDir(), "artifact-root-alias")
	if err := os.Symlink(fixture.root, alias); err != nil {
		t.Skipf("symlink unavailable: %v", err)
	}
	options := testDesignOptionsV2("aliased-root-study")
	calibrationAlias := filepath.Join(alias, "runs", "benchmark-aa", fixture.result.RunID)
	created, err := Create(alias, calibrationAlias, options)
	if err != nil {
		t.Fatalf("lexically aliased root and absolute A/A path were rejected: %v", err)
	}
	verification, err := Verify(fixture.root, created.Dir)
	if err != nil || !verification.IsValid() {
		t.Fatalf("design produced through an artifact-root alias is invalid: verification=%#v err=%v", verification, err)
	}
}

func TestCreateRejectsIndependentlyValidIncompleteAA(t *testing.T) {
	fixture := produceIncompleteDesignAAFixture(t, "incomplete-design-source")
	options := testDesignOptionsV2("must-not-exist")
	_, err := Create(fixture.root, fixture.result.ArtifactDir, options)
	if err == nil || !strings.Contains(err.Error(), "must be completed and diagnostic-only") {
		t.Fatalf("valid but incomplete A/A entered study design: %v", err)
	}
	finalDir := filepath.Join(fixture.root, "runs", "benchmark-design", options.DesignID)
	if _, statErr := os.Lstat(finalDir); !os.IsNotExist(statErr) {
		t.Fatalf("rejected incomplete A/A left a design artifact: %v", statErr)
	}
	staging, globErr := filepath.Glob(filepath.Join(fixture.root, "runs", "benchmark-design", "."+options.DesignID+".staging-*"))
	if globErr != nil {
		t.Fatal(globErr)
	}
	if len(staging) != 0 {
		t.Fatalf("rejected incomplete A/A left staging debris: %v", staging)
	}
}

func TestVerifierRejectsRedigestedDerivedTampering(t *testing.T) {
	t.Run("noise profile independently rederived from A/A", func(t *testing.T) {
		fixture := produceDesignAAFixture(t, "profile-tamper-aa")
		created, err := Create(fixture.root, fixture.result.ArtifactDir, testDesignOptionsV2("profile-tamper-study"))
		if err != nil {
			t.Fatal(err)
		}
		path := filepath.Join(created.Dir, "noise-profile.json")
		var profile NoiseProfile
		readDesignJSON(t, path, &profile)
		profile.LogUnits[0].ABArmB *= 1.02
		profile.LogUnits[0].CenterLogPoints, err = profile.LogUnits[0].center(profile.Population.Direction)
		if err != nil {
			t.Fatal(err)
		}
		profile.LogEstimate, err = deriveLogEstimate(profile.LogUnits, profile.Population.Direction)
		if err != nil {
			t.Fatal(err)
		}
		profile.Digest, err = profileDigest(profile)
		if err != nil {
			t.Fatal(err)
		}
		writeDesignJSON(t, path, profile)

		verification, err := Verify(fixture.root, created.Dir)
		if err != nil {
			t.Fatal(err)
		}
		if verification.IsValid() || !designIssuesContain(verification.Issues, "noise profile does not match independent A/A derivation") {
			t.Fatalf("internally redigested noise tamper was not independently rejected: %v", verification.Issues)
		}
	})

	t.Run("sample size independently rederived from profile", func(t *testing.T) {
		fixture := produceDesignAAFixture(t, "sample-tamper-aa")
		created, err := Create(fixture.root, fixture.result.ArtifactDir, testDesignOptionsV2("sample-tamper-study"))
		if err != nil {
			t.Fatal(err)
		}
		path := filepath.Join(created.Dir, "design.json")
		var design DesignV2
		readDesignJSON(t, path, &design)
		design.SampleSize.FixedUnits++
		design.SampleSize.FixedBlocks = 2 * design.SampleSize.FixedUnits
		design.SampleSize.RequiredValidUnits = design.SampleSize.FixedUnits
		design.Digest, err = designDigestV2(design)
		if err != nil {
			t.Fatal(err)
		}
		writeDesignJSON(t, path, design)

		verification, err := Verify(fixture.root, created.Dir)
		if err != nil {
			t.Fatal(err)
		}
		if verification.IsValid() || !designIssuesContain(verification.Issues, "benchmark design does not match independent sample-size derivation") {
			t.Fatalf("redigested fixed-unit tamper was not independently rejected: %v", verification.Issues)
		}
	})
}

func TestVerifierRejectsAValidNoiseProfileTransplant(t *testing.T) {
	targetAA := produceDesignAAFixture(t, "transplant-target-aa")
	donorAA := produceAdditionalDesignAAFixture(t, targetAA.root, "transplant-donor-aa")
	target, err := Create(targetAA.root, targetAA.result.ArtifactDir, testDesignOptionsV2("transplant-target-study"))
	if err != nil {
		t.Fatal(err)
	}
	donor, err := Create(donorAA.root, donorAA.result.ArtifactDir, testDesignOptionsV2("transplant-donor-study"))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(target.Dir, "noise-profile.json"), readDesignFile(t, filepath.Join(donor.Dir, "noise-profile.json")), 0o644); err != nil {
		t.Fatal(err)
	}
	verification, err := Verify(targetAA.root, target.Dir)
	if err != nil {
		t.Fatal(err)
	}
	if verification.IsValid() || !designIssuesContain(verification.Issues, "benchmark-design noise-profile reference mismatch") {
		t.Fatalf("valid donor noise profile was transplanted into another immutable design: %v", verification.Issues)
	}
}

func TestBundleIsDeterministicAndVerifiesAfterOfflineRelocation(t *testing.T) {
	fixture := produceDesignAAFixture(t, "bundle-source-aa")
	created, err := Create(fixture.root, fixture.result.ArtifactDir, testDesignOptionsV2("portable-study"))
	if err != nil {
		t.Fatal(err)
	}
	epoch := time.Unix(1_700_000_000, 0).UTC()
	first, err := CreateBundle(fixture.root, created.Dir, filepath.Join(t.TempDir(), "first.tar.gz"), epoch)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(filepath.Join(created.Dir, "summary.md"), time.Now(), time.Now()); err != nil {
		t.Fatal(err)
	}
	second, err := CreateBundle(fixture.root, created.Dir, filepath.Join(t.TempDir(), "second.tar.gz"), epoch)
	if err != nil {
		t.Fatal(err)
	}
	if first.Digest != second.Digest || first.TreeDigest != second.TreeDigest || first.RootName != second.RootName || first.Series != 2 || first.LinkedRuns != 20 || !evidence.IsDigest(first.Digest) || !evidence.IsDigest(first.TreeDigest) {
		t.Fatalf("bundle identity or closure is not deterministic: first=%#v second=%#v", first, second)
	}
	if !bytes.Equal(readDesignFile(t, first.Output), readDesignFile(t, second.Output)) {
		t.Fatal("same artifact and epoch produced different archive bytes")
	}
	assertCanonicalDesignArchive(t, first.Output, first.RootName, epoch)

	hiddenRoot := fixture.root + "-hidden"
	if err := os.Rename(fixture.root, hiddenRoot); err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := os.Rename(hiddenRoot, fixture.root); err != nil {
			t.Errorf("restore source fixture: %v", err)
		}
	}()
	extractedRoot := extractDesignBundle(t, first.Output, filepath.Join(t.TempDir(), "nested", "relocated"))
	relocatedDesign := filepath.Join(extractedRoot, "runs", "benchmark-design", created.Design.ID())
	verification, err := VerifyBundle(extractedRoot, relocatedDesign)
	if err != nil {
		t.Fatal(err)
	}
	if !verification.IsValid() || verification.Profile == nil || verification.Design == nil {
		t.Fatalf("offline relocated bundle did not independently verify: %#v", verification)
	}
	if filepath.IsAbs(verification.Profile.Calibration.RunRef) || verification.Design.V2.NoiseProfile.Path != "noise-profile.json" {
		t.Fatalf("relocated design retained a producer-local path: profile=%#v design=%#v", verification.Profile, verification.Design)
	}
}

func TestRelocatedBundleFailsClosedOnInventoryAndSemanticTamper(t *testing.T) {
	fixture := produceDesignAAFixture(t, "bundle-tamper-aa")
	created, err := Create(fixture.root, fixture.result.ArtifactDir, testDesignOptionsV2("bundle-tamper-study"))
	if err != nil {
		t.Fatal(err)
	}
	bundle, err := CreateBundle(fixture.root, created.Dir, filepath.Join(t.TempDir(), "bundle.tar.gz"), time.Unix(1_700_000_000, 0).UTC())
	if err != nil {
		t.Fatal(err)
	}

	t.Run("inventory digest", func(t *testing.T) {
		root := extractDesignBundle(t, bundle.Output, t.TempDir())
		var inventory BundleInventory
		path := filepath.Join(root, BundleInventoryName)
		readDesignJSON(t, path, &inventory)
		inventory.Files[0].Digest = "sha256:" + strings.Repeat("f", 64)
		writeDesignJSON(t, path, inventory)
		verification, err := VerifyBundle(root, filepath.Join(root, "runs", "benchmark-design", created.Design.ID()))
		if err != nil {
			t.Fatal(err)
		}
		if verification.IsValid() || !designIssuesContain(verification.Issues, "bundle tree digest mismatch") {
			t.Fatalf("inventory digest tamper verified: %v", verification.Issues)
		}
	})

	t.Run("semantic design with refreshed inventory", func(t *testing.T) {
		root := extractDesignBundle(t, bundle.Output, t.TempDir())
		designDir := filepath.Join(root, "runs", "benchmark-design", created.Design.ID())
		designPath := filepath.Join(designDir, "design.json")
		var design DesignV2
		readDesignJSON(t, designPath, &design)
		design.SampleSize.FixedUnits++
		design.SampleSize.FixedBlocks = 2 * design.SampleSize.FixedUnits
		design.SampleSize.RequiredValidUnits = design.SampleSize.FixedUnits
		design.Digest, err = designDigestV2(design)
		if err != nil {
			t.Fatal(err)
		}
		writeDesignJSON(t, designPath, design)

		// Refresh the closed file inventory to prove semantic verification is not
		// merely a byte-integrity check.
		refreshDesignBundleInventory(t, root, DesignDocument{V2: &design})
		verification, err := VerifyBundle(root, designDir)
		if err != nil {
			t.Fatal(err)
		}
		if verification.IsValid() || !designIssuesContain(verification.Issues, "benchmark design does not match independent sample-size derivation") {
			t.Fatalf("semantically forged design passed a refreshed inventory: %v", verification.Issues)
		}
	})
}

func TestBundleRejectsReinventoriedContentOutsideClosedTopology(t *testing.T) {
	fixture := produceDesignAAFixture(t, "bundle-topology-aa")
	created, err := Create(fixture.root, fixture.result.ArtifactDir, testDesignOptionsV2("bundle-topology-study"))
	if err != nil {
		t.Fatal(err)
	}
	bundle, err := CreateBundle(fixture.root, created.Dir, filepath.Join(t.TempDir(), "bundle.tar.gz"), time.Unix(1_700_000_000, 0).UTC())
	if err != nil {
		t.Fatal(err)
	}
	tests := []struct {
		name string
		path string
	}{
		{name: "root file", path: "unexpected.txt"},
		{name: "unreferenced run subtree", path: "runs/unreferenced/run/unexpected.txt"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			root := extractDesignBundle(t, bundle.Output, t.TempDir())
			designDir := filepath.Join(root, "runs", "benchmark-design", created.Design.ID())
			writeDesignFile(t, filepath.Join(root, filepath.FromSlash(test.path)), "inventoried but outside the semantic closure\n", 0o644)
			refreshDesignBundleInventory(t, root, created.Design)
			verification, err := VerifyBundle(root, designDir)
			if err != nil {
				t.Fatal(err)
			}
			if verification.IsValid() {
				t.Fatalf("re-inventoried content outside the closed bundle topology verified: %s", test.path)
			}
		})
	}
}

func TestBundleRejectsDesignMovedFromItsCanonicalLocation(t *testing.T) {
	fixture := produceDesignAAFixture(t, "bundle-design-location-aa")
	created, err := Create(fixture.root, fixture.result.ArtifactDir, testDesignOptionsV2("bundle-design-location-study"))
	if err != nil {
		t.Fatal(err)
	}
	bundle, err := CreateBundle(fixture.root, created.Dir, filepath.Join(t.TempDir(), "bundle.tar.gz"), time.Unix(1_700_000_000, 0).UTC())
	if err != nil {
		t.Fatal(err)
	}
	root := extractDesignBundle(t, bundle.Output, t.TempDir())
	original := filepath.Join(root, "runs", "benchmark-design", created.Design.ID())
	moved := filepath.Join(root, "another", created.Design.ID())
	if err := os.Mkdir(filepath.Dir(moved), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(original, moved); err != nil {
		t.Fatal(err)
	}
	refreshDesignBundleInventoryAt(t, root, moved, created.Design)
	verification, err := VerifyBundle(root, moved)
	if err != nil {
		t.Fatal(err)
	}
	if verification.IsValid() {
		t.Fatal("design moved away from inventory.design_ref verified")
	}
}

func TestBundleInventoryAndFilesystemTamperMatrix(t *testing.T) {
	fixture := produceDesignAAFixture(t, "inventory-matrix-aa")
	created, err := Create(fixture.root, fixture.result.ArtifactDir, testDesignOptionsV2("inventory-matrix-study"))
	if err != nil {
		t.Fatal(err)
	}
	bundle, err := CreateBundle(fixture.root, created.Dir, filepath.Join(t.TempDir(), "bundle.tar.gz"), time.Unix(1_700_000_000, 0).UTC())
	if err != nil {
		t.Fatal(err)
	}
	tests := []struct {
		name   string
		mutate func(*testing.T, string, string)
		want   string
	}{
		{
			name: "inventory missing",
			mutate: func(t *testing.T, root, _ string) {
				if err := os.Remove(filepath.Join(root, BundleInventoryName)); err != nil {
					t.Fatal(err)
				}
			},
			want: "benchmark-design-bundle.json read failed",
		},
		{
			name: "noncanonical inventory whitespace",
			mutate: func(t *testing.T, root, _ string) {
				path := filepath.Join(root, BundleInventoryName)
				if err := os.WriteFile(path, append(readDesignFile(t, path), []byte(" \n")...), 0o644); err != nil {
					t.Fatal(err)
				}
			},
			want: "benchmark-design-bundle.json is not in canonical form",
		},
		{
			name: "wrong inventory digest",
			mutate: func(t *testing.T, root, _ string) {
				mutateDesignInventory(t, root, func(inventory *BundleInventory) {
					inventory.Files[0].Digest = "sha256:" + strings.Repeat("f", 64)
				})
			},
			want: "bundle tree digest mismatch",
		},
		{
			name: "wrong inventory count",
			mutate: func(t *testing.T, root, _ string) {
				mutateDesignInventory(t, root, func(inventory *BundleInventory) { inventory.FileCount++ })
			},
			want: "invalid bundle population summary",
		},
		{
			name: "wrong inventory total bytes",
			mutate: func(t *testing.T, root, _ string) {
				mutateDesignInventory(t, root, func(inventory *BundleInventory) { inventory.TotalSizeBytes++ })
			},
			want: "invalid bundle population summary",
		},
		{
			name: "wrong tree digest",
			mutate: func(t *testing.T, root, _ string) {
				mutateDesignInventory(t, root, func(inventory *BundleInventory) { inventory.TreeDigest = "sha256:" + strings.Repeat("f", 64) })
			},
			want: "bundle tree digest mismatch",
		},
		{
			name: "extra file",
			mutate: func(t *testing.T, root, _ string) {
				writeDesignFile(t, filepath.Join(root, "unexpected.txt"), "unlisted\n", 0o644)
			},
			want: "file count mismatch",
		},
		{
			name: "missing file",
			mutate: func(t *testing.T, root, _ string) {
				inventory := loadDesignInventory(t, root)
				if err := os.Remove(filepath.Join(root, filepath.FromSlash(inventory.Files[0].Path))); err != nil {
					t.Fatal(err)
				}
			},
			want: "references missing file",
		},
		{
			name: "duplicate file path",
			mutate: func(t *testing.T, root, _ string) {
				mutateDesignInventory(t, root, func(inventory *BundleInventory) { inventory.Files = append(inventory.Files, inventory.Files[0]) })
			},
			want: "duplicate path",
		},
		{
			name: "traversal file path",
			mutate: func(t *testing.T, root, _ string) {
				mutateDesignInventory(t, root, func(inventory *BundleInventory) { inventory.Files[0].Path = "../outside" })
			},
			want: "bundle tree digest mismatch",
		},
		{
			name: "unsorted file inventory",
			mutate: func(t *testing.T, root, _ string) {
				mutateDesignInventory(t, root, func(inventory *BundleInventory) {
					inventory.Files[0], inventory.Files[1] = inventory.Files[1], inventory.Files[0]
				})
			},
			want: "inventory is not sorted",
		},
		{
			name: "recorded file mode",
			mutate: func(t *testing.T, root, _ string) {
				mutateDesignInventory(t, root, func(inventory *BundleInventory) { inventory.Files[0].Mode = 0o600 })
			},
			want: "bundle tree digest mismatch",
		},
		{
			name: "extra empty directory",
			mutate: func(t *testing.T, root, _ string) {
				if err := os.Mkdir(filepath.Join(root, "unexpected-empty"), 0o755); err != nil {
					t.Fatal(err)
				}
			},
			want: "directory count mismatch",
		},
		{
			name: "missing empty directory",
			mutate: func(t *testing.T, root, _ string) {
				empty := findEmptyInventoriedDirectory(t, root)
				if err := os.Remove(empty); err != nil {
					t.Fatal(err)
				}
			},
			want: "references missing directory",
		},
		{
			name: "duplicate directory path",
			mutate: func(t *testing.T, root, _ string) {
				mutateDesignInventory(t, root, func(inventory *BundleInventory) {
					inventory.Directories = append(inventory.Directories, inventory.Directories[0])
				})
			},
			want: "duplicate directory",
		},
		{
			name: "unsorted directory inventory",
			mutate: func(t *testing.T, root, _ string) {
				mutateDesignInventory(t, root, func(inventory *BundleInventory) {
					inventory.Directories[0], inventory.Directories[1] = inventory.Directories[1], inventory.Directories[0]
				})
			},
			want: "directory inventory is not sorted",
		},
		{
			name: "recorded directory mode",
			mutate: func(t *testing.T, root, _ string) {
				mutateDesignInventory(t, root, func(inventory *BundleInventory) { inventory.Directories[0].Mode = 0o700 })
			},
			want: "bundle tree digest mismatch",
		},
		{
			name: "actual file mode",
			mutate: func(t *testing.T, _, designDir string) {
				if err := os.Chmod(filepath.Join(designDir, "summary.md"), 0o600); err != nil {
					t.Fatal(err)
				}
			},
			want: "file mode is not 0644",
		},
		{
			name: "actual directory mode",
			mutate: func(t *testing.T, root, _ string) {
				if err := os.Chmod(findEmptyInventoriedDirectory(t, root), 0o700); err != nil {
					t.Fatal(err)
				}
			},
			want: "directory mode is not 0755",
		},
		{
			name: "bundle root mode",
			mutate: func(t *testing.T, root, _ string) {
				if err := os.Chmod(root, 0o700); err != nil {
					t.Fatal(err)
				}
			},
			want: "bundle root is not a real 0755 directory",
		},
		{
			name: "symlink",
			mutate: func(t *testing.T, root, _ string) {
				if err := os.Symlink(BundleInventoryName, filepath.Join(root, "unsafe-link")); err != nil {
					t.Skipf("symlink unavailable: %v", err)
				}
			},
			want: "contains symlink",
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			root := extractDesignBundle(t, bundle.Output, t.TempDir())
			designDir := filepath.Join(root, "runs", "benchmark-design", created.Design.ID())
			test.mutate(t, root, designDir)
			verification, err := VerifyBundle(root, designDir)
			if err != nil {
				t.Fatal(err)
			}
			if verification.IsValid() || !designIssuesContain(verification.Issues, test.want) {
				t.Fatalf("tamper passed or omitted %q: %v", test.want, verification.Issues)
			}
		})
	}
}

func TestBundleStageAndPrearchiveTamperingAreNeverPublished(t *testing.T) {
	fixture := produceDesignAAFixture(t, "stage-fault-aa")
	created, err := Create(fixture.root, fixture.result.ArtifactDir, testDesignOptionsV2("stage-fault-study"))
	if err != nil {
		t.Fatal(err)
	}
	epoch := time.Unix(1_700_000_000, 0).UTC()
	t.Run("stage semantic tamper", func(t *testing.T) {
		output := filepath.Join(t.TempDir(), "stage-tamper.tar.gz")
		_, err := createBundle(fixture.root, created.Dir, output, epoch, func(stage string) error {
			path := filepath.Join(stage, "runs", "benchmark-design", created.Design.ID(), "summary.md")
			return os.WriteFile(path, append(readDesignFile(t, path), []byte("forged\n")...), 0o644)
		})
		if err == nil || !strings.Contains(err.Error(), "staged benchmark-design bundle is invalid") {
			t.Fatalf("semantically tampered stage was accepted: %v", err)
		}
		if _, statErr := os.Lstat(output); !os.IsNotExist(statErr) {
			t.Fatalf("archive exists after staged verification failure: %v", statErr)
		}
	})

	t.Run("entry added before terminal source validation", func(t *testing.T) {
		output := filepath.Join(t.TempDir(), "late-entry.tar.gz")
		_, err := createBundleWithArchiveValidationHook(fixture.root, created.Dir, output, epoch, nil, func(stage string) error {
			return os.WriteFile(filepath.Join(stage, "late-entry.txt"), []byte("not inventoried\n"), 0o644)
		})
		if err == nil || !strings.Contains(err.Error(), "terminal benchmark-design archive source is invalid") {
			t.Fatalf("late archive-source entry was accepted: %v", err)
		}
		if _, statErr := os.Lstat(output); !os.IsNotExist(statErr) {
			t.Fatalf("archive exists after terminal source validation failure: %v", statErr)
		}
	})
}

func TestConcurrentCreatePublishesExactlyOneImmutableDesign(t *testing.T) {
	fixture := produceDesignAAFixture(t, "concurrent-create-aa")
	options := testDesignOptionsV2("concurrent-study")
	start := make(chan struct{})
	type outcome struct {
		result Result
		err    error
	}
	outcomes := make(chan outcome, 2)
	var workers sync.WaitGroup
	for index := 0; index < 2; index++ {
		workers.Add(1)
		go func() {
			defer workers.Done()
			<-start
			result, err := Create(fixture.root, fixture.result.ArtifactDir, options)
			outcomes <- outcome{result: result, err: err}
		}()
	}
	close(start)
	workers.Wait()
	close(outcomes)

	successes, failures := 0, 0
	for item := range outcomes {
		if item.err == nil {
			successes++
			if item.result.Design.ID() != options.DesignID {
				t.Fatalf("winner published the wrong design: %#v", item.result)
			}
		} else {
			failures++
			if !errors.Is(item.err, pathguard.ErrOutputExists) {
				t.Fatalf("concurrent create loser returned the wrong boundary: %v", item.err)
			}
		}
	}
	if successes != 1 || failures != 1 {
		t.Fatalf("concurrent immutable create outcomes: successes=%d failures=%d", successes, failures)
	}
	finalDir := filepath.Join(fixture.root, "runs", "benchmark-design", options.DesignID)
	verification, err := Verify(fixture.root, finalDir)
	if err != nil || !verification.IsValid() {
		t.Fatalf("concurrent loser damaged the published design: verification=%#v err=%v", verification, err)
	}
	staging, err := filepath.Glob(filepath.Join(filepath.Dir(finalDir), "."+options.DesignID+".staging-*"))
	if err != nil {
		t.Fatal(err)
	}
	if len(staging) != 0 {
		t.Fatalf("concurrent create left staging debris: %v", staging)
	}
}

func TestConcurrentBundlePublishesExactlyOneImmutableArchive(t *testing.T) {
	fixture := produceDesignAAFixture(t, "concurrent-bundle-aa")
	created, err := Create(fixture.root, fixture.result.ArtifactDir, testDesignOptionsV2("concurrent-bundle-study"))
	if err != nil {
		t.Fatal(err)
	}
	output := filepath.Join(t.TempDir(), "shared.tar.gz")
	epoch := time.Unix(1_700_000_000, 0).UTC()
	start := make(chan struct{})
	type outcome struct {
		result BundleResult
		err    error
	}
	outcomes := make(chan outcome, 2)
	var workers sync.WaitGroup
	for index := 0; index < 2; index++ {
		workers.Add(1)
		go func() {
			defer workers.Done()
			<-start
			result, err := CreateBundle(fixture.root, created.Dir, output, epoch)
			outcomes <- outcome{result: result, err: err}
		}()
	}
	close(start)
	workers.Wait()
	close(outcomes)

	successes, failures := 0, 0
	var winner BundleResult
	for item := range outcomes {
		if item.err == nil {
			successes++
			winner = item.result
		} else {
			failures++
			if !errors.Is(item.err, pathguard.ErrOutputExists) {
				t.Fatalf("concurrent bundle loser returned the wrong boundary: %v", item.err)
			}
		}
	}
	canonicalOutput, err := filepath.EvalSymlinks(output)
	if err != nil {
		t.Fatal(err)
	}
	if successes != 1 || failures != 1 || winner.Output != canonicalOutput {
		t.Fatalf("concurrent immutable bundle outcomes: successes=%d failures=%d winner=%#v", successes, failures, winner)
	}
	extractedRoot := extractDesignBundle(t, output, t.TempDir())
	verification, err := VerifyBundle(extractedRoot, filepath.Join(extractedRoot, "runs", "benchmark-design", created.Design.ID()))
	if err != nil || !verification.IsValid() {
		t.Fatalf("concurrent loser damaged the published archive: verification=%#v err=%v", verification, err)
	}
}

func TestBundleOutputNeverOverwritesOrAliasesImmutableInputs(t *testing.T) {
	fixture := produceDesignAAFixture(t, "output-guard-aa")
	created, err := Create(fixture.root, fixture.result.ArtifactDir, testDesignOptionsV2("output-guard-study"))
	if err != nil {
		t.Fatal(err)
	}
	epoch := time.Unix(1_700_000_000, 0).UTC()
	existing := filepath.Join(t.TempDir(), "existing.tar.gz")
	writeDesignFile(t, existing, "sentinel\n", 0o644)
	if _, err := CreateBundle(fixture.root, created.Dir, existing, epoch); !errors.Is(err, pathguard.ErrOutputExists) {
		t.Fatalf("existing bundle output was not rejected: %v", err)
	}
	if got := string(readDesignFile(t, existing)); got != "sentinel\n" {
		t.Fatalf("existing bundle output was changed: %q", got)
	}

	inside := filepath.Join(created.Dir, "unsafe.tar.gz")
	if _, err := CreateBundle(fixture.root, created.Dir, inside, epoch); !errors.Is(err, pathguard.ErrOutputWithinSource) {
		t.Fatalf("bundle output inside immutable design was not rejected: %v", err)
	}
	alias := filepath.Join(t.TempDir(), "design-alias")
	if err := os.Symlink(created.Dir, alias); err != nil {
		t.Skipf("symlink unavailable: %v", err)
	}
	aliasedInside := filepath.Join(alias, "unsafe.tar.gz")
	if _, err := CreateBundle(fixture.root, created.Dir, aliasedInside, epoch); !errors.Is(err, pathguard.ErrOutputWithinSource) {
		t.Fatalf("aliased output inside immutable design was not rejected: %v", err)
	}
	if _, statErr := os.Lstat(inside); !os.IsNotExist(statErr) {
		t.Fatalf("unsafe output appeared in immutable design: %v", statErr)
	}
}

func loadDesignInventory(t *testing.T, root string) BundleInventory {
	t.Helper()
	var inventory BundleInventory
	readDesignJSON(t, filepath.Join(root, BundleInventoryName), &inventory)
	if len(inventory.Files) < 2 || len(inventory.Directories) < 2 {
		t.Fatalf("bundle inventory is too small for tamper tests: %#v", inventory)
	}
	return inventory
}

func mutateDesignInventory(t *testing.T, root string, mutate func(*BundleInventory)) {
	t.Helper()
	inventory := loadDesignInventory(t, root)
	mutate(&inventory)
	writeDesignJSON(t, filepath.Join(root, BundleInventoryName), inventory)
}

func findEmptyInventoriedDirectory(t *testing.T, root string) string {
	t.Helper()
	inventory := loadDesignInventory(t, root)
	for _, directory := range inventory.Directories {
		path := filepath.Join(root, filepath.FromSlash(directory.Path))
		entries, err := os.ReadDir(path)
		if err == nil && len(entries) == 0 {
			return path
		}
	}
	t.Fatal("bundle contains no inventoried empty directory")
	return ""
}

func refreshDesignBundleInventory(t *testing.T, root string, design DesignDocument) {
	t.Helper()
	var inventory BundleInventory
	path := filepath.Join(root, BundleInventoryName)
	readDesignJSON(t, path, &inventory)
	refreshDesignBundleInventoryAt(t, root, filepath.Join(root, filepath.FromSlash(inventory.DesignRef)), design)
}

func refreshDesignBundleInventoryAt(t *testing.T, root, designDir string, design DesignDocument) {
	t.Helper()
	var inventory BundleInventory
	path := filepath.Join(root, BundleInventoryName)
	readDesignJSON(t, path, &inventory)
	snapshot, err := artifactbundle.Scan(root, BundleInventoryName)
	if err != nil {
		t.Fatal(err)
	}
	treeDigest, err := artifactbundle.TreeDigest(snapshot)
	if err != nil {
		t.Fatal(err)
	}
	total, ok := totalBundleBytes(snapshot.Files)
	if !ok {
		t.Fatal("refreshed test inventory exceeds bundle byte limit")
	}
	inventory.DesignFileDigest, err = evidence.DigestFile(filepath.Join(designDir, "design.json"))
	if err != nil {
		t.Fatal(err)
	}
	inventory.DesignDigest = design.DigestValue()
	inventory.FileCount = len(snapshot.Files)
	inventory.DirectoryCount = len(snapshot.Directories)
	inventory.TotalSizeBytes = total
	inventory.TreeDigest = treeDigest
	inventory.Files = snapshot.Files
	inventory.Directories = snapshot.Directories
	writeDesignJSON(t, path, inventory)
}

func designIssuesContain(issues []string, want string) bool {
	for _, issue := range issues {
		if strings.Contains(issue, want) {
			return true
		}
	}
	return false
}
