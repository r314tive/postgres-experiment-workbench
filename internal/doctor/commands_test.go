package doctor

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestLookupPathUsesWorkspaceAndConfiguredPath(t *testing.T) {
	root := t.TempDir()
	bin := filepath.Join(root, "configured-bin")
	if err := os.Mkdir(bin, 0o755); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"probe", "not-executable"} {
		mode := os.FileMode(0o755)
		if name == "not-executable" {
			mode = 0o644
		}
		if err := os.WriteFile(filepath.Join(bin, name), []byte("#!/bin/sh\nexit 0\n"), mode); err != nil {
			t.Fatal(err)
		}
	}
	for _, test := range []struct{ name, path, want string }{
		{"probe", "configured-bin", filepath.Join(bin, "probe")},
		{"probe", bin, filepath.Join(bin, "probe")},
		{"configured-bin/probe", "missing", filepath.Join(bin, "probe")},
		{filepath.Join(bin, "probe"), "missing", filepath.Join(bin, "probe")},
		{"not-executable", bin, ""},
		{"configured-bin", "", ""},
		{"probe", "missing", ""},
	} {
		t.Run(test.name+"/"+test.path, func(t *testing.T) {
			got, err := lookupPath(test.name, root, test.path)
			if got != test.want || (err != nil) != (test.want == "") {
				t.Fatalf("lookupPath = %q, %v; want %q", got, err, test.want)
			}
		})
	}
	for _, path := range []string{"", ":missing", "missing:"} {
		got, err := lookupPath("probe", bin, path)
		if err != nil || got != filepath.Join(bin, "probe") {
			t.Fatalf("empty PATH entry %q: %q, %v", path, got, err)
		}
	}
}

func TestCommandUsesBoundDirectoryAndEnvironment(t *testing.T) {
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(root, "probe")
	if err := os.WriteFile(path, []byte("#!/bin/sh\nprintf '%s\\n' \"$PWD\" \"$DOCTOR_VALUE\" \"${DOCTOR_AMBIENT-unset}\" \"$PATH\"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("DOCTOR_AMBIENT", "not-forwarded")
	output, err := runCommand(Command{Name: "probe", Dir: root, Env: []string{"PATH=.", "DOCTOR_VALUE=resolved"}})
	if err != nil {
		t.Fatalf("runCommand: %v, %s", err, output)
	}
	if want := root + "\nresolved\nunset\n.\n"; output != want {
		t.Fatalf("got %q, want %q", output, want)
	}
}

func TestDoctorStopsBeforeProbesForUnsupportedConfiguration(t *testing.T) {
	root := testRoot(t, "POSTGRES_PASSWORD=private-sentinel\nPOSTGRES_HOST=$(exit 99)\n")
	deps := fakeDeps(t, root, nil)
	deps.LookupPath = func(string) (string, error) {
		t.Fatal("configuration failure must precede command lookup")
		return "", nil
	}
	deps.RunCommand = func(Command) (string, error) {
		t.Fatal("configuration failure must precede subprocess probes")
		return "", nil
	}
	result := Run(root, Options{}, deps)
	assertCheck(t, result, Fail, "runtime configuration")
	for _, check := range result.Checks {
		if strings.Contains(check.Detail, "private-sentinel") {
			t.Fatal("configuration error disclosed a value")
		}
	}
}

func TestDoctorDoesNotRenderFailedBashProbeOutput(t *testing.T) {
	for _, commandErr := range []error{nil, errors.New("private-sentinel")} {
		root := testRoot(t, "")
		deps := fakeDeps(t, root, map[string]string{"go version": "go version go1.26.5 test/fixture"})
		baseRun := deps.RunCommand
		deps.RunCommand = func(command Command) (string, error) {
			if command.Name == "bash" {
				return "private-sentinel", commandErr
			}
			return baseRun(command)
		}
		result := Run(root, Options{Runtime: "native"}, deps)
		assertCheck(t, result, Fail, "bash version")
		for _, check := range result.Checks {
			if strings.Contains(check.Detail, "private-sentinel") {
				t.Fatal("failed Bash probe disclosed command output or error text")
			}
		}
	}
}

func TestDoctorDoesNotGuessUnsetShellPath(t *testing.T) {
	root := testRoot(t, "")
	deps := fakeDeps(t, root, nil)
	deps.Environ = func() []string { return nil }
	deps.RunCommand = func(Command) (string, error) {
		t.Fatal("unset PATH must fail before subprocess probes")
		return "", nil
	}
	assertCheck(t, Run(root, Options{}, deps), Fail, "runtime configuration")
}
