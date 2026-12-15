package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"

	"github.com/r314tive/postgres-experiment-workbench/internal/releaseevidence"
)

func runEvidenceObject(writer io.Writer, args []string) error {
	if len(args) == 0 {
		return fmt.Errorf("usage: pgworkbench evidence object <capture|verify> [options]")
	}
	switch args[0] {
	case "capture":
		jsonOutput, options, err := parseEvidenceObjectCaptureArgs(args[1:])
		if err != nil {
			return err
		}
		result, err := releaseevidence.CaptureRemoteObject(context.Background(), options)
		if err != nil {
			var committed *releaseevidence.RemoteObjectCommittedError
			if errors.As(err, &committed) {
				if jsonOutput {
					_ = json.NewEncoder(writer).Encode(struct {
						Status          string `json:"status"`
						RequestedOutput string `json:"requested_output"`
						ExpectedDigest  string `json:"expected_digest"`
						RetrySafe       bool   `json:"retry_safe"`
					}{"committed-unconfirmed", committed.Output, committed.Digest, false})
				} else {
					_, _ = fmt.Fprintf(writer, "COMMITTED-UNCONFIRMED: requested_output=%s expected_digest=%s retry-safe=false\n", committed.Output, committed.Digest)
				}
			}
			return err
		}
		if jsonOutput {
			return encodeEvidenceObjectJSON(writer, result)
		}
		_, err = fmt.Fprintf(writer, "CAPTURED: output=%s digest=%s gate=%s remote-bytes-checked=true producer=unverified retention=unverified authorization-eligible=false\n", result.Output, result.Digest, result.Verification.Gate)
		return err
	case "verify":
		jsonOutput, inputs, err := parseJSONOptionArgs(args[1:])
		if err != nil {
			return err
		}
		if len(inputs) != 1 {
			return fmt.Errorf("usage: pgworkbench evidence object verify [--json] <observation.json>")
		}
		result, err := releaseevidence.VerifyRemoteObjectFile(inputs[0])
		if err != nil {
			return err
		}
		if jsonOutput {
			return encodeEvidenceObjectJSON(writer, result)
		}
		_, err = fmt.Fprintf(writer, "VALID: gate=%s status=%s scope=%s remote-rechecked=false producer=unverified retention=unverified authorization-eligible=false\n", result.Gate, result.GateStatus, result.Scope)
		return err
	default:
		return fmt.Errorf("usage: pgworkbench evidence object <capture|verify> [options]")
	}
}

func parseEvidenceObjectCaptureArgs(args []string) (bool, releaseevidence.RemoteObjectOptions, error) {
	var result releaseevidence.RemoteObjectOptions
	jsonOutput := false
	values := map[string]string{}
	for i := 0; i < len(args); i++ {
		option := args[i]
		if _, seen := values[option]; seen {
			return false, result, fmt.Errorf("duplicate object capture option %s", option)
		}
		switch option {
		case "--json":
			jsonOutput = true
			values[option] = "true"
		case "--index", "--gate", "--allow-origin", "--output":
			if i+1 >= len(args) || strings.HasPrefix(args[i+1], "--") || strings.TrimSpace(args[i+1]) == "" {
				return false, result, fmt.Errorf("%s requires a value", option)
			}
			i++
			values[option] = args[i]
		default:
			return false, result, fmt.Errorf("unsupported object capture option")
		}
	}
	for _, option := range []string{"--index", "--gate", "--allow-origin", "--output"} {
		if values[option] == "" {
			return false, result, fmt.Errorf("%s is required", option)
		}
	}
	result = releaseevidence.RemoteObjectOptions{IndexPath: values["--index"], Gate: values["--gate"], AllowedOrigin: values["--allow-origin"], Output: values["--output"]}
	return jsonOutput, result, nil
}

func encodeEvidenceObjectJSON(writer io.Writer, value any) error {
	encoder := json.NewEncoder(writer)
	encoder.SetIndent("", "  ")
	return encoder.Encode(value)
}
