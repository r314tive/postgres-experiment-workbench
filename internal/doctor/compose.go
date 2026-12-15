package doctor

import (
	"errors"
	"path/filepath"
	"strings"
)

// validateComposeProbe accepts only command prefixes to which appending version
// or config is safe. Runtime COMPOSE also permits opaque wrappers and commands;
// doctor cannot probe those without possibly running a lifecycle action.
// Executables selected through PATH or explicit paths remain locally trusted.
func validateComposeProbe(command []string) error {
	const detail = "COMPOSE must be docker compose or docker-compose with recognized global options only; inspect other commands manually"
	if len(command) == 0 {
		return errors.New(detail)
	}
	args := command[1:]
	switch filepath.Base(command[0]) {
	case "docker":
		index, ok := dockerComposeIndex(command)
		if !ok {
			return errors.New(detail)
		}
		args = command[index+1:]
	case "docker-compose":
	default:
		return errors.New(detail)
	}
	for len(args) > 0 {
		consumed, ok := consumeProbeFlag(args, composeProbeFlags)
		if !ok {
			return errors.New(detail)
		}
		args = args[consumed:]
	}
	return nil
}

// dockerProbePrefix preserves the executable and Docker connection options for
// client/daemon probes. Standalone Compose uses the environment's Docker CLI.
func dockerProbePrefix(compose []string) []string {
	if len(compose) > 0 && filepath.Base(compose[0]) == "docker" {
		if index, ok := dockerComposeIndex(compose); ok {
			return append([]string(nil), compose[:index]...)
		}
	}
	return []string{"docker"}
}

func dockerComposeIndex(command []string) (int, bool) {
	for index := 1; index < len(command); {
		if command[index] == "compose" {
			return index, true
		}
		consumed, ok := consumeProbeFlag(command[index:], dockerProbeFlags)
		if !ok {
			return 0, false
		}
		index += consumed
	}
	return 0, false
}

// The value records whether an option consumes a separate argument. Unknown
// options are rejected, including flags that bypass the requested probe such
// as --help/--version. New CLI options can be added explicitly as needed.
var dockerProbeFlags = map[string]bool{
	"--config":    true,
	"--context":   true,
	"-c":          true,
	"--host":      true,
	"-H":          true,
	"--log-level": true,
	"-l":          true,
	"--tlscacert": true,
	"--tlscert":   true,
	"--tlskey":    true,
	"--debug":     false,
	"-D":          false,
	"--tls":       false,
	"--tlsverify": false,
}

var composeProbeFlags = map[string]bool{
	"--ansi":              true,
	"--env-file":          true,
	"--file":              true,
	"-f":                  true,
	"--parallel":          true,
	"--profile":           true,
	"--progress":          true,
	"--project-directory": true,
	"--project-name":      true,
	"-p":                  true,
	"--all-resources":     false,
	"--compatibility":     false,
	"--dry-run":           false,
}

func consumeProbeFlag(args []string, flags map[string]bool) (int, bool) {
	if len(args) == 0 {
		return 0, false
	}
	flag, argument, hasArgument := strings.Cut(args[0], "=")
	takesValue, known := flags[flag]
	if !known {
		// Docker and Compose permit attached values for their single-letter
		// options, e.g. -Hunix:///socket, -fcompose.yaml, and -pstudy.
		if len(args[0]) > 2 && args[0][0] == '-' && args[0][1] != '-' {
			if takesValue, known := flags[args[0][:2]]; known && takesValue {
				return 1, true
			}
		}
		return 0, false
	}
	if takesValue {
		if hasArgument {
			return 1, true
		}
		return 2, len(args) >= 2
	}
	if hasArgument && argument != "true" && argument != "false" {
		return 0, false
	}
	return 1, true
}
