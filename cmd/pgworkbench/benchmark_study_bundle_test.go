package main

import (
	"bytes"
	"errors"
	"strings"
	"testing"

	"github.com/r314tive/postgres-experiment-workbench/internal/benchmarkstudy"
)

func TestStudyBundleCLIArguments(t *testing.T) {
	for _, args := range [][]string{{"study"}, {"--json", "study", "output.tar.gz"}, {"study", "output.tar.gz", "--json"}} {
		jsonOutput, inputs, err := parseStudyBundleArgs(args, 2)
		if err != nil || len(inputs) < 1 || len(args) > 1 && !jsonOutput {
			t.Fatalf("parse %v: %t %v %v", args, jsonOutput, inputs, err)
		}
	}
	for _, args := range [][]string{nil, {"--json"}, {"--json", "--json", "study"}, {"--epoch", "0", "study"}, {"--resume", "study"}, {"study", "one", "two"}, {""}, {"--"}} {
		if _, _, err := parseStudyBundleArgs(args, 2); err == nil {
			t.Fatalf("accepted invalid arguments %v", args)
		}
	}
	if _, _, err := parseStudyBundleArgs([]string{"bundle", "extra"}, 1); err == nil {
		t.Fatal("verify accepted output path")
	}
}

func TestStudyBundleCLIDuplicateBundleFlag(t *testing.T) {
	err := runBenchmarkStudyBundleVerify("", []string{"--bundle", "--json", "--bundle", "not-read"})
	if err == nil || !strings.Contains(err.Error(), "duplicate --bundle") {
		t.Fatalf("duplicate mode flag: %v", err)
	}
}

func TestStudyBundleCLIPublicationFailureIsNotSuccess(t *testing.T) {
	sentinel := errors.New("directory persistence failure")
	for _, jsonOutput := range []bool{false, true} {
		var out bytes.Buffer
		if err := renderStudyBundleResult(&out, jsonOutput, benchmarkstudy.BundleResult{}, sentinel); !errors.Is(err, sentinel) || out.Len() != 0 {
			t.Fatalf("precommit failure printed success: %v %s", err, out.String())
		}
		result := benchmarkstudy.BundleResult{Output: "/intended/bundle.tar.gz", Digest: "sha256:example", PublicationStatus: "committed-unconfirmed"}
		if err := renderStudyBundleResult(&out, jsonOutput, result, sentinel); !errors.Is(err, sentinel) || out.Len() == 0 || strings.Contains(out.String(), "BUNDLED:") {
			t.Fatalf("postcommit failure lost or presented as success: %v %s", err, out.String())
		}
		if jsonOutput && !strings.Contains(out.String(), `"publication_status": "committed-unconfirmed"`) {
			t.Fatal("JSON lost unconfirmed publication status")
		}
		out.Reset()
		if err := renderStudyBundleResult(&out, jsonOutput, result, nil); err == nil || out.Len() != 0 {
			t.Fatal("unconfirmed publication without error printed as success")
		}
		result.PublicationStatus = "confirmed"
		if err := renderStudyBundleResult(&out, jsonOutput, result, nil); err != nil || out.Len() == 0 {
			t.Fatalf("confirmed publication was not printed: %v", err)
		}
	}
}
