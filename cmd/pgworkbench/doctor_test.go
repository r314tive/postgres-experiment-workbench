package main

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestDoctorCLIHelperProcess(t *testing.T) {
	if os.Getenv("PGWORKBENCH_DOCTOR_TEST_HELPER") != "1" {
		return
	}
	for i, arg := range os.Args {
		if arg == "--" {
			if err := run(os.Args[i+1:]); err != nil {
				fmt.Fprintln(os.Stderr, err)
				os.Exit(1)
			}
			os.Exit(0)
		}
	}
	os.Exit(2)
}

func TestDoctorCLIUsesRuntimeEnvironmentOutsideWorkspace(t *testing.T) {
	for _, tc := range []struct {
		name    string
		env     []string
		args    []string
		wantErr bool
	}{
		{
			name: "process overrides selected file",
			env:  []string{"PGWORKBENCH_RUNTIME=native", "POSTGRES_HOST=localhost", "POSTGRES_DB=cli_regression"},
		},
		{
			name: "empty process values use runtime defaults",
			env:  []string{"PGWORKBENCH_RUNTIME=native", "POSTGRES_HOST=", "POSTGRES_DB="},
		},
		{
			name: "explicit runtime overrides process",
			env:  []string{"PGWORKBENCH_RUNTIME=docker", "POSTGRES_HOST=localhost", "POSTGRES_DB=cli_regression"},
			args: []string{"--runtime", "native"},
		},
		{
			name:    "unsafe process target is rejected",
			env:     []string{"PGWORKBENCH_RUNTIME=native", "POSTGRES_HOST=example.invalid", "POSTGRES_DB=postgres"},
			wantErr: true,
		},
		{
			name:    "native IPv6 remains unsupported despite allow flag",
			env:     []string{"PGWORKBENCH_RUNTIME=native", "POSTGRES_HOST=::1", "POSTGRES_DB=cli_regression", "ALLOW_NONLOCAL_PG=1"},
			wantErr: true,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fixture := newDoctorCLIFixture(t)
			fixture.write(t, "config/runtime.env", "POSTGRES_HOST=example.invalid\nPOSTGRES_DB=postgres\nPG_INSTALL_DIR=toolchains/pg\nPGWORKBENCH_RUNTIME=docker\n", 0o644)
			for _, name := range []string{"initdb", "pg_ctl", "createdb", "pg_isready", "psql"} {
				fixture.write(t, "toolchains/pg/bin/"+name, "#!/bin/sh\nexit 0\n", 0o755)
			}
			env := append([]string{"ENV_FILE=config/runtime.env"}, tc.env...)
			output, err := fixture.run(t, env, tc.args...)
			if (err != nil) != tc.wantErr {
				t.Fatalf("doctor error = %v, want error %v; output:\n%s", err, tc.wantErr, output)
			}
			if !strings.Contains(output, "runtime                  native") {
				t.Fatalf("doctor did not select native runtime:\n%s", output)
			}
			if strings.Contains(output, "command docker") || strings.Contains(output, "docker compose config") {
				t.Fatalf("native doctor unexpectedly probed Docker:\n%s", output)
			}
			if !tc.wantErr && !strings.Contains(output, filepath.Join(fixture.root, "toolchains/pg/bin/initdb")) {
				t.Fatalf("doctor did not resolve file-configured PG_INSTALL_DIR against workspace:\n%s", output)
			}
		})
	}
}

func TestDoctorCLIComposeUsesWorkspaceAndEffectiveEnvironment(t *testing.T) {
	fixture := newDoctorCLIFixture(t)
	fixture.write(t, "config/runtime.env", "COMPOSE=unused-file-command\nCOMPOSE_FILE=overrides/from-file.yaml\nPOSTGRES_HOST=example.invalid\nPOSTGRES_DB=postgres\n", 0o644)
	fixture.write(t, "overrides/from-file.yaml", "services: {}\n", 0o644)
	logPath := filepath.Join(fixture.root, "compose-probes.log")
	output, err := fixture.run(t, []string{
		"ENV_FILE=config/runtime.env",
		"COMPOSE=bin/docker-compose --project-name doctor-test",
		"COMPOSE_FILE=ignored-process.yaml",
		"POSTGRES_HOST=localhost",
		"POSTGRES_DB=cli_regression",
		"DOCTOR_PROBE_LOG=" + logPath,
	}, "--skip-docker-daemon")
	if err != nil {
		t.Fatalf("doctor from unrelated cwd failed: %v\n%s", err, output)
	}
	data, err := os.ReadFile(logPath)
	if err != nil {
		t.Fatalf("configured Compose command was not invoked: %v\n%s", err, output)
	}
	log := string(data)
	for _, want := range []string{
		"cwd=" + fixture.root + "\n",
		"compose_file=overrides/from-file.yaml\n",
		"host=localhost\n",
		"db=cli_regression\n",
		"argv|--project-name|doctor-test|--env-file|" + filepath.Join(fixture.root, "config/runtime.env") + "|config|--quiet\n",
	} {
		if !strings.Contains(log, want) {
			t.Errorf("Compose probe missing %q:\n%s", want, log)
		}
	}
}

func TestDoctorCLIRejectsDynamicEnvironmentWithoutExecutionOrSecretOutput(t *testing.T) {
	fixture := newDoctorCLIFixture(t)
	marker := filepath.Join(fixture.root, "must-not-be-created")
	secret := "doctor-dynamic-env-private-value"
	fixture.write(t, "config/runtime.env", fmt.Sprintf("POSTGRES_PASSWORD=%s\nPOSTGRES_HOST=$(printf '%%s' '%s' > '%s')\n", secret, secret, strings.ReplaceAll(marker, "'", "'\\''")), 0o644)
	output, err := fixture.run(t, []string{"ENV_FILE=config/runtime.env", "PGWORKBENCH_RUNTIME=native"})
	if err == nil {
		t.Fatalf("dynamic environment unexpectedly accepted:\n%s", output)
	}
	if !strings.Contains(output, "FAIL runtime configuration") {
		t.Fatalf("doctor did not reject dynamic configuration before running checks:\n%s", output)
	}
	if _, err := os.Stat(marker); !os.IsNotExist(err) {
		t.Fatalf("doctor executed dynamic environment: marker stat returned %v", err)
	}
	if strings.Contains(output, secret) {
		t.Fatal("doctor printed secret data from the rejected environment")
	}
}

func TestDoctorCLIRejectsQuotedFallbackBeforeProbes(t *testing.T) {
	for _, runtime := range []string{"docker", "native"} {
		t.Run(runtime, func(t *testing.T) {
			fixture := newDoctorCLIFixture(t)
			secret := "fallback-private-value"
			fixture.write(t, "config/runtime.env", "A=postgres\nPOSTGRES_DB=\"${A:-'"+secret+"}b'}\"\n", 0o644)
			logPath := filepath.Join(fixture.root, "must-not-probe.log")
			output, err := fixture.run(t, []string{
				"ENV_FILE=config/runtime.env", "PGWORKBENCH_RUNTIME=" + runtime,
				"DOCTOR_COMMAND_LOG=" + logPath,
			})
			exitErr, ok := err.(*exec.ExitError)
			if !ok || exitErr.ExitCode() != 1 {
				t.Fatalf("doctor must exit 1 for unsupported fallback: %v\n%s", err, output)
			}
			if !strings.Contains(output, "FAIL runtime configuration") || !strings.Contains(output, "env file line 2") || !strings.Contains(output, "quotes and escapes in parameter defaults are unsupported") {
				t.Fatalf("missing actionable configuration failure:\n%s", output)
			}
			if strings.Contains(output, "PASS") || strings.Contains(output, secret) {
				t.Fatal("doctor reported a passing check or disclosed the rejected value")
			}
			if _, err := os.Stat(logPath); !os.IsNotExist(err) {
				t.Fatalf("doctor ran a command before rejecting the configuration: %v", err)
			}
		})
	}
}

func TestDoctorCLIComposeFailureDoesNotPrintCredentials(t *testing.T) {
	for _, phase := range []string{"version", "config"} {
		t.Run(phase, func(t *testing.T) {
			fixture := newDoctorCLIFixture(t)
			secret := "doctor-compose-private-value"
			output, err := fixture.run(t, []string{
				"COMPOSE=docker-compose",
				"POSTGRES_PASSWORD=" + secret,
				"DOCTOR_PROBE_FAIL=" + phase,
			}, "--skip-docker-daemon")
			if err == nil {
				t.Fatalf("failed Compose probe unexpectedly accepted:\n%s", output)
			}
			if strings.Contains(output, secret) {
				t.Fatal("doctor printed credential data from a failed Compose probe")
			}
			if !strings.Contains(output, "FAIL docker compose "+phase) {
				t.Fatalf("doctor did not report the failed Compose %s check:\n%s", phase, output)
			}
		})
	}
}

func TestDoctorCLIRejectsUnsafeComposePrefixBeforeProbes(t *testing.T) {
	for _, compose := range []string{"touch marker", "docker compose up"} {
		t.Run(compose, func(t *testing.T) {
			fixture := newDoctorCLIFixture(t)
			logPath := filepath.Join(fixture.root, "command-probes.log")
			fixture.write(t, "bin/touch", "#!/bin/sh\n: > \"$1\"\n", 0o755)
			output, err := fixture.run(t, []string{
				"COMPOSE=" + compose,
				"DOCTOR_COMMAND_LOG=" + logPath,
			}, "--skip-docker-daemon")
			if err == nil {
				t.Fatalf("unsafe Compose prefix unexpectedly accepted:\n%s", output)
			}
			for _, path := range []string{logPath, filepath.Join(fixture.root, "marker")} {
				if _, err := os.Stat(path); !os.IsNotExist(err) {
					t.Fatalf("doctor executed a probe before rejecting COMPOSE: %s stat returned %v\n%s", filepath.Base(path), err, output)
				}
			}
		})
	}
}

type doctorCLIFixture struct {
	root string
	bin  string
	cwd  string
}

func newDoctorCLIFixture(t *testing.T) doctorCLIFixture {
	t.Helper()
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	fixture := doctorCLIFixture{root: root, bin: filepath.Join(root, "bin"), cwd: t.TempDir()}
	for name, content := range map[string]string{
		"pgworkbench-pack.json":        "{}\n",
		"compose.yaml":                 "services: {}\n",
		".env.example":                 "POSTGRES_HOST=127.0.0.1\nPOSTGRES_DB=pg_experiment_workbench\n",
		"scripts/runtime.sh":           "#!/bin/sh\nexit 0\n",
		"scripts/native_runtime.sh":    "#!/bin/sh\nexit 0\n",
		"scripts/topology.sh":          "#!/bin/sh\nexit 0\n",
		"scripts/guard_local_pg.sh":    "#!/bin/sh\nexit 0\n",
		"scripts/exact_environment.sh": "#!/bin/sh\nexit 0\n",
	} {
		fixture.write(t, name, content, 0o644)
	}
	probeLog := "if [ -n \"${DOCTOR_COMMAND_LOG:-}\" ]; then printf 'probe\\n' >> \"$DOCTOR_COMMAND_LOG\"; fi\n"
	for _, name := range []string{"awk", "sed", "realpath", "psql", "go", "make", "rg", "gh"} {
		fixture.write(t, "bin/"+name, "#!/bin/sh\n"+probeLog+"printf '%s\\n' 'go version go1.26.5 test/fixture'\n", 0o755)
	}
	fixture.write(t, "bin/bash", "#!/bin/sh\n"+probeLog+"printf '%s\\n' 'GNU bash, version 5.2.0(1)-release'\n", 0o755)
	fixture.write(t, "bin/docker", "#!/bin/sh\n"+probeLog+"if [ \"$*\" = '--version' ]; then\n  printf '%s\\n' 'Docker version 27.0.0'\n  exit 0\nfi\nexit 9\n", 0o755)
	fixture.write(t, "bin/docker-compose", "#!/bin/sh\n"+probeLog+`
if [ -n "${DOCTOR_PROBE_LOG:-}" ]; then
  {
    printf 'cwd=%s\ncompose_file=%s\nhost=%s\ndb=%s\n' "$PWD" "${COMPOSE_FILE:-}" "${POSTGRES_HOST:-}" "${POSTGRES_DB:-}"
    printf 'argv'
    printf '|%s' "$@"
    printf '\n'
  } >> "$DOCTOR_PROBE_LOG"
fi
case "$*" in
  *'config --quiet')
    if [ "${DOCTOR_PROBE_FAIL:-}" = config ]; then
      printf 'could not resolve configuration: %s\n' "$POSTGRES_PASSWORD" >&2
      exit 7
    fi
    ;;
  *version)
    if [ "${DOCTOR_PROBE_FAIL:-}" = version ]; then
      printf 'could not determine Compose version: %s\n' "$POSTGRES_PASSWORD" >&2
      exit 7
    fi
    printf '%s\n' 'Docker Compose version v2.29.0'
    ;;
  *) exit 8 ;;
esac
`, 0o755)
	return fixture
}

func (f doctorCLIFixture) write(t *testing.T, relative, content string, mode os.FileMode) {
	t.Helper()
	path := filepath.Join(f.root, relative)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), mode); err != nil {
		t.Fatal(err)
	}
}

func (f doctorCLIFixture) run(t *testing.T, environment []string, args ...string) (string, error) {
	t.Helper()
	executable, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	commandArgs := append([]string{"-test.run=^TestDoctorCLIHelperProcess$", "--", "doctor"}, args...)
	command := exec.CommandContext(ctx, executable, commandArgs...)
	command.Dir = f.cwd
	command.Env = append([]string{
		"PGWORKBENCH_DOCTOR_TEST_HELPER=1",
		"PGWORKBENCH_ROOT=" + f.root,
		"PATH=" + f.bin,
	}, environment...)
	output, err := command.CombinedOutput()
	if ctx.Err() != nil {
		t.Fatalf("doctor subprocess did not complete: %v\n%s", ctx.Err(), output)
	}
	return string(output), err
}
