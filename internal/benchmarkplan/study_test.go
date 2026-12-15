package benchmarkplan

import (
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/r314tive/postgres-experiment-workbench/internal/speccatalog"
)

func TestStudyApplicabilityProjectionPreservesLegacyIdentity(t *testing.T) {
	root := benchmarkFixture(t)
	writeBenchmarkFile(t, root, "benchmarks/pgbench/read.env", benchmarkSpec("4", "default"))
	plan, err := Build(speccatalog.New(root), "pgbench/read")
	if err != nil {
		t.Fatal(err)
	}
	before := plan
	original, err := StudyApplicabilityDigestV1(plan)
	if err != nil || !strings.HasPrefix(original, "sha256:") {
		t.Fatalf("projection failed: %s: %v", original, err)
	}
	const golden = "sha256:8d3b18a7bb168873bd0e3e7729caeff93523ac8778bcc448594ec371bfbd1bc5"
	if original != golden {
		t.Fatalf("versioned applicability fixture changed: %s, want %s", original, golden)
	}
	if !reflect.DeepEqual(plan, before) {
		t.Fatal("projection mutated the source plan")
	}
	if original == plan.ProtocolDigest || original == plan.ComparisonKeyDigest {
		t.Fatal("study applicability was confused with a legacy identity")
	}
	threshold := 2.0
	prospective := plan
	prospective.Trials, prospective.MinValidTrials = 24, 24
	prospective.RegressionThresholdPct = &threshold
	prospective.PGConfig = "tuned"
	prospective.PGConfigPath = filepath.Join(root, "configs", "tuned", "postgresql.conf")
	prospective.PGConfigDigest = "sha256:" + strings.Repeat("b", 64)
	prospective.ProtocolDigest, prospective.ComparisonKeyDigest, err = IdentityDigests(prospective)
	if err != nil {
		t.Fatal(err)
	}
	got, err := StudyApplicabilityDigestV1(prospective)
	if err != nil || got != original {
		t.Fatalf("explicitly excluded dimensions changed applicability: %s != %s: %v", got, original, err)
	}
	if prospective.ProtocolDigest == plan.ProtocolDigest || prospective.ComparisonKeyDigest == plan.ComparisonKeyDigest {
		t.Fatal("prospective study incorrectly retained legacy keys")
	}
	stale := prospective
	stale.Clients++
	if _, err := StudyApplicabilityDigestV1(stale); err == nil {
		t.Fatal("projection accepted stale plan digests")
	}
}

func TestStudyApplicabilityRetainsAllOtherIdentityDimensions(t *testing.T) {
	root := benchmarkFixture(t)
	writeBenchmarkFile(t, root, "benchmarks/pgbench/read.env", benchmarkSpecV2("4", "default"))
	plan, err := Build(speccatalog.New(root), "pgbench/read")
	if err != nil {
		t.Fatal(err)
	}
	want, err := StudyApplicabilityDigestV1(plan)
	if err != nil {
		t.Fatal(err)
	}
	// Enumerate protocol fields, not a hand-selected set of obvious knobs, so
	// future identity additions cannot silently fall out of this contract.
	identity := reflect.TypeOf(protocolIdentity{})
	for index := 0; index < identity.NumField(); index++ {
		name := identity.Field(index).Name
		if name == "PGConfig" || name == "PGConfigDigest" || name == "Trials" || name == "MinValidTrials" || name == "RegressionThresholdPct" {
			continue
		}
		t.Run(name, func(t *testing.T) {
			changed := plan
			planName := name
			if name == "SchemaVersion" {
				planName = "ProtocolSchemaVersion"
			}
			field := reflect.ValueOf(&changed).Elem().FieldByName(planName)
			mutateStudyIdentityField(t, field)
			changed.ProtocolDigest, changed.ComparisonKeyDigest, err = IdentityDigests(changed)
			if err != nil {
				t.Fatal(err)
			}
			got, err := StudyApplicabilityDigestV1(changed)
			// A declaration error is also a closed gate; no unsupported
			// mutated plan may compare equal to the calibration projection.
			if err == nil && got == want {
				t.Fatalf("identity field %s was silently excluded", name)
			}
		})
	}
}

func mutateStudyIdentityField(t *testing.T, value reflect.Value) {
	t.Helper()
	switch value.Kind() {
	case reflect.String:
		value.SetString(value.String() + "-changed")
	case reflect.Int:
		value.SetInt(value.Int() + 1)
	case reflect.Uint64:
		value.SetUint(value.Uint() + 1)
	case reflect.Float64:
		value.SetFloat(value.Float() + 1)
	case reflect.Bool:
		value.SetBool(!value.Bool())
	case reflect.Slice:
		copy := reflect.MakeSlice(value.Type(), value.Len()+1, value.Len()+1)
		reflect.Copy(copy, value)
		copy.Index(value.Len()).SetString("changed")
		value.Set(copy)
	case reflect.Pointer:
		copy := reflect.New(value.Type().Elem())
		if !value.IsNil() {
			copy.Elem().Set(value.Elem())
		}
		mutateStudyIdentityField(t, copy.Elem())
		value.Set(copy)
	default:
		t.Fatalf("uncovered identity field kind %s", value.Kind())
	}
}
