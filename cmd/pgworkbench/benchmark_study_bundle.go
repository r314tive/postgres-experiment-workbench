package main

import (
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	"github.com/r314tive/postgres-experiment-workbench/internal/benchmarkstudy"
)

func parseStudyBundleArgs(args []string, maximum int) (bool, []string, error) {
	jsonOutput := false
	inputs := []string{}
	for _, arg := range args {
		if arg == "--json" {
			if jsonOutput {
				return false, nil, fmt.Errorf("duplicate --json")
			}
			jsonOutput = true
			continue
		}
		if strings.HasPrefix(arg, "-") || strings.TrimSpace(arg) == "" {
			return false, nil, fmt.Errorf("unsupported study bundle argument %q", arg)
		}
		inputs = append(inputs, arg)
	}
	if len(inputs) < 1 || len(inputs) > maximum {
		return false, nil, fmt.Errorf("study bundle command requires one study/bundle input and only bundle creation permits one output path")
	}
	return jsonOutput, inputs, nil
}

func runBenchmarkStudyBundle(root string, args []string) error {
	jsonOutput, inputs, err := parseStudyBundleArgs(args, 2)
	if err != nil {
		return err
	}
	output := ""
	if len(inputs) == 2 {
		output = inputs[1]
	}
	result, err := benchmarkstudy.CreateBundle(root, inputs[0], output, time.Time{})
	return renderStudyBundleResult(os.Stdout, jsonOutput, result, err)
}

func renderStudyBundleResult(out io.Writer, jsonOutput bool, result benchmarkstudy.BundleResult, err error) error {
	if err != nil {
		if result.PublicationStatus == "committed-unconfirmed" {
			if jsonOutput {
				if renderErr := benchmarkstudy.RenderResultJSON(out, result); renderErr != nil {
					return fmt.Errorf("%w; render committed publication result: %v", err, renderErr)
				}
			} else {
				fmt.Fprintf(out, "UNCONFIRMED BUNDLE PUBLICATION: intended archive=%s digest=%s; an output was committed but its location or durability could not be confirmed\n", result.Output, result.Digest)
			}
		}
		return err
	}
	if result.PublicationStatus != "confirmed" {
		return fmt.Errorf("study bundle publication confirmation is missing")
	}
	if jsonOutput {
		return benchmarkstudy.RenderResultJSON(out, result)
	}
	_, err = fmt.Fprintf(out, "BUNDLED: study=%s archive=%s digest=%s\n", result.RunID, result.Output, result.Digest)
	return err
}

func runBenchmarkStudyBundleVerify(root string, args []string) error {
	filtered := make([]string, 0, len(args))
	bundleFlag := false
	for _, arg := range args {
		if arg == "--bundle" {
			if bundleFlag {
				return fmt.Errorf("duplicate --bundle")
			}
			bundleFlag = true
			continue
		}
		filtered = append(filtered, arg)
	}
	jsonOutput, inputs, err := parseStudyBundleArgs(filtered, 1)
	if err != nil {
		return err
	}
	checked, err := benchmarkstudy.VerifyBundle(inputs[0])
	if err != nil {
		return err
	}
	if jsonOutput {
		if err := benchmarkstudy.RenderResultJSON(os.Stdout, checked); err != nil {
			return err
		}
	} else if checked.IsValid() && checked.Study != nil && checked.Study.Result != nil {
		result := checked.Study.Result
		fmt.Fprintf(os.Stdout, "VALID BUNDLE: study=%s status=%s decision=%s (local recorded evidence; model-conditional)\n", result.RunID, result.Status, result.Decision)
	} else {
		fmt.Fprintf(os.Stdout, "INVALID BUNDLE: %s\n", strings.Join(checked.Issues, "; "))
	}
	if !checked.IsValid() {
		return fmt.Errorf("study bundle verification failed")
	}
	return nil
}
