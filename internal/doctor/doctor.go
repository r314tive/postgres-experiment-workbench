package doctor

import (
	"context"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"
)

type Status string

const (
	Pass Status = "PASS"
	Warn Status = "WARN"
	Fail Status = "FAIL"
)

type Check struct {
	Status Status
	Name   string
	Detail string
}

type Result struct {
	Checks []Check
}

func (r Result) Valid() bool {
	for _, check := range r.Checks {
		if check.Status == Fail {
			return false
		}
	}
	return true
}

type Options struct {
	SkipDockerDaemon bool
	Runtime          string
	NativeBindir     string
}

type Deps struct {
	LookupPath func(string) (string, error)
	RunCommand func(Command) (string, error)
	Stat       func(string) (os.FileInfo, error)
	Environ    func() []string
}

// Command binds a read-only prerequisite probe to the selected workspace and
// the same effective configuration that doctor checks.
type Command struct {
	Name string
	Args []string
	Dir  string
	Env  []string
}

type runner struct {
	Deps
	root string
	env  []string
}

func (r runner) run(name string, args ...string) (string, error) {
	return r.RunCommand(Command{Name: name, Args: args, Dir: r.root, Env: r.env})
}

func Run(root string, options Options, deps Deps) Result {
	result := Result{}
	absRoot, err := filepath.Abs(root)
	if err != nil {
		add(&result, Fail, "workspace", "cannot resolve workspace root")
		return result
	}
	root = absRoot
	if deps.Environ == nil {
		deps.Environ = os.Environ
	}
	config, err := resolveConfig(root, options, deps.Environ())
	if err != nil {
		add(&result, Fail, "runtime configuration", err.Error())
		return result
	}
	if _, set := config.Values["PATH"]; !set {
		// Bash supplies a build-specific default for an unset PATH. Do not
		// confuse that with an explicitly empty PATH (workspace-only lookup).
		add(&result, Fail, "runtime configuration", "PATH is unset; export an explicit command search path")
		return result
	}
	runtime := config.Runtime
	if runtime == "docker" {
		if err := validateComposeProbe(config.Compose); err != nil {
			add(&result, Fail, "runtime configuration", err.Error())
			return result
		}
	}
	r := withDefaults(deps, root, config.Values)
	add(&result, Pass, "runtime", runtime)

	checkWorkspace(&result, r, root)
	checkFile(&result, r, filepath.Join(root, "scripts", "runtime.sh"), "runtime dispatcher")
	// Compose itself validates discovery and COMPOSE_FILE overrides below.
	// Requiring compose.yaml here would reject valid configured file sets.
	if runtime == "native" {
		checkFile(&result, r, filepath.Join(root, "scripts", "native_runtime.sh"), "native runtime")
	}

	if config.EnvExists {
		add(&result, Pass, "env file", config.EnvPath)
		if value(config.Values, "PGWORKBENCH_EXACT_ENVIRONMENT", "0") == "1" {
			detail := "env-file sourcing disabled"
			if runtime == "docker" {
				detail += "; Compose still receives the selected file"
			}
			add(&result, Pass, "exact environment", detail)
		}
	} else {
		add(&result, Warn, "env file", "no regular env file; using inherited values and runtime defaults")
	}

	checkLocalTarget(&result, config.Values, runtime)

	requiredCommands := []string{"bash", "awk", "sed", "realpath"}
	dockerPrefix := dockerProbePrefix(config.Compose)
	if runtime == "docker" {
		requiredCommands = append(requiredCommands, dockerPrefix[0], "psql")
	} else {
		for _, command := range []string{"initdb", "pg_ctl", "createdb", "pg_isready", "psql"} {
			checkNativeCommand(&result, r, config.NativeBindir, command)
		}
	}
	for _, command := range requiredCommands {
		checkCommand(&result, r, command, true)
	}
	checkBashVersion(&result, r)
	for _, command := range []string{"go", "make", "rg", "gh"} {
		checkCommand(&result, r, command, false)
	}

	checkOptionalCommandOutput(&result, r, "go version", "go", "version")
	if runtime == "docker" {
		checkCommandOutput(&result, r, "docker version", dockerPrefix[0], append(append([]string{}, dockerPrefix[1:]...), "--version")...)
		composeName := config.Compose[0]
		composeArgs := config.Compose[1:]
		if composeName != dockerPrefix[0] {
			checkCommand(&result, r, composeName, true)
		}
		checkCommandOutput(&result, r, "docker compose version", composeName, append(append([]string{}, composeArgs...), "version")...)
		args := append([]string{}, composeArgs...)
		if config.EnvExists {
			args = append(args, "--env-file", config.EnvPath)
		}
		args = append(args, "config", "--quiet")
		// Compose errors can echo credentials and interpolated configuration.
		// Its exit status is sufficient for this check; never render its output.
		if _, err := r.run(composeName, args...); err != nil {
			add(&result, Fail, "docker compose config", "validation failed; inspect the configured Compose command locally")
		} else {
			add(&result, Pass, "docker compose config", "ok")
		}
		if options.SkipDockerDaemon {
			add(&result, Warn, "docker daemon", "skipped")
		} else {
			args := append(append([]string{}, dockerPrefix[1:]...), "info", "--format", "{{.ServerVersion}}")
			checkCommandOutput(&result, r, "docker daemon", dockerPrefix[0], args...)
		}
	}

	return result
}

func checkBashVersion(result *Result, deps runner) {
	if _, err := deps.LookupPath("bash"); err != nil {
		return
	}
	output, err := deps.run("bash", "--version")
	line := firstLine(output)
	if err != nil {
		add(result, Fail, "bash version", "command failed; inspect Bash locally")
		return
	}
	marker := "version "
	index := strings.Index(line, marker)
	if index < 0 {
		add(result, Fail, "bash version", "could not parse version output")
		return
	}
	versionText := strings.Fields(line[index+len(marker):])
	if len(versionText) == 0 {
		add(result, Fail, "bash version", "could not parse version output")
		return
	}
	majorText, _, _ := strings.Cut(strings.TrimSuffix(versionText[0], "("), ".")
	major, parseErr := strconv.Atoi(majorText)
	if parseErr != nil {
		add(result, Fail, "bash version", "could not parse version output")
		return
	}
	if major < 4 {
		add(result, Fail, "bash version", fmt.Sprintf("%s; Bash 4 or newer is required", line))
		return
	}
	add(result, Pass, "bash version", line)
}

func checkNativeCommand(result *Result, deps runner, bindir string, command string) {
	if bindir == "" {
		checkCommand(result, deps, command, true)
		return
	}
	path := bindir + string(filepath.Separator) + command
	info, err := deps.Stat(path)
	if err != nil || !info.Mode().IsRegular() || info.Mode()&0o111 == 0 {
		add(result, Fail, "command "+command, "not executable: "+path)
		return
	}
	add(result, Pass, "command "+command, path)
}

func checkWorkspace(result *Result, deps runner, root string) {
	for _, marker := range []string{"pgworkbench-pack.json", "Makefile"} {
		info, err := deps.Stat(filepath.Join(root, marker))
		if err == nil && info.Mode().IsRegular() {
			add(result, Pass, "workspace", marker)
			return
		}
	}
	add(result, Fail, "workspace", "missing pgworkbench-pack.json or Makefile")
}

func Render(w io.Writer, result Result) error {
	passCount := 0
	warnCount := 0
	failCount := 0

	if _, err := fmt.Fprintln(w, "# Workbench Doctor"); err != nil {
		return err
	}
	if _, err := fmt.Fprintln(w); err != nil {
		return err
	}
	for _, check := range result.Checks {
		switch check.Status {
		case Pass:
			passCount++
		case Warn:
			warnCount++
		case Fail:
			failCount++
		}
		if _, err := fmt.Fprintf(w, "%s %-24s %s\n", check.Status, check.Name, check.Detail); err != nil {
			return err
		}
	}
	if _, err := fmt.Fprintln(w); err != nil {
		return err
	}
	_, err := fmt.Fprintf(w, "summary: pass=%d warn=%d fail=%d\n", passCount, warnCount, failCount)
	return err
}

func withDefaults(deps Deps, root string, values map[string]string) runner {
	environ := make([]string, 0, len(values))
	for name, value := range values {
		environ = append(environ, name+"="+value)
	}
	sort.Strings(environ)
	if deps.LookupPath == nil {
		deps.LookupPath = func(name string) (string, error) {
			return lookupPath(name, root, values["PATH"])
		}
	}
	if deps.RunCommand == nil {
		deps.RunCommand = runCommand
	}
	if deps.Stat == nil {
		deps.Stat = os.Stat
	}
	return runner{Deps: deps, root: root, env: environ}
}

// Unlike exec.LookPath, lookupPath uses the selected environment, and anchors
// relative PATH entries and explicit executable paths to the workspace root.
func lookupPath(name, root, searchPath string) (string, error) {
	candidates := []string{name}
	if !strings.ContainsRune(name, filepath.Separator) {
		candidates = nil
		// An empty PATH, like an empty entry, means the current directory in Bash.
		for _, dir := range strings.Split(searchPath, string(os.PathListSeparator)) {
			if dir == "" {
				candidates = append(candidates, name)
			} else {
				candidates = append(candidates, dir+string(filepath.Separator)+name)
			}
		}
	}
	for _, candidate := range candidates {
		if !filepath.IsAbs(candidate) {
			candidate = root + string(filepath.Separator) + candidate
		}
		info, err := os.Stat(candidate)
		if err == nil && info.Mode().IsRegular() && info.Mode()&0o111 != 0 {
			return candidate, nil
		}
	}
	return "", fmt.Errorf("command not found")
}

func runCommand(command Command) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	searchPath := ""
	for _, item := range command.Env {
		if path, ok := strings.CutPrefix(item, "PATH="); ok {
			searchPath = path
		}
	}
	path, err := lookupPath(command.Name, command.Dir, searchPath)
	if err != nil {
		return "", err
	}
	cmd := exec.CommandContext(ctx, path, command.Args...)
	cmd.Dir = command.Dir
	cmd.Env = command.Env
	output, err := cmd.CombinedOutput()
	if ctx.Err() == context.DeadlineExceeded {
		return string(output), fmt.Errorf("command timed out")
	}
	return string(output), err
}

func add(result *Result, status Status, name string, detail string) {
	result.Checks = append(result.Checks, Check{
		Status: status,
		Name:   name,
		Detail: strings.TrimSpace(detail),
	})
}

func checkFile(result *Result, deps runner, path string, name string) {
	info, err := deps.Stat(path)
	if err != nil {
		add(result, Fail, name, "missing")
		return
	}
	if !info.Mode().IsRegular() {
		add(result, Fail, name, "not a regular file")
		return
	}
	add(result, Pass, name, filepath.Base(path))
}

func checkCommand(result *Result, deps runner, command string, required bool) {
	path, err := deps.LookupPath(command)
	if err != nil {
		if required {
			add(result, Fail, "command "+command, "not found")
		} else {
			add(result, Warn, "command "+command, "not found")
		}
		return
	}
	add(result, Pass, "command "+command, path)
}

func checkCommandOutput(result *Result, deps runner, name string, command string, args ...string) {
	output, err := deps.run(command, args...)
	output = firstLine(output)
	if err != nil {
		// Failed probes may echo expanded values or credentials. Keep their
		// diagnostics local instead of forwarding arbitrary stderr to reports.
		add(result, Fail, name, "command failed; inspect the configured command locally")
		return
	}
	if output == "" {
		output = "ok"
	}
	add(result, Pass, name, output)
}

func checkOptionalCommandOutput(result *Result, deps runner, name string, command string, args ...string) {
	if _, err := deps.LookupPath(command); err != nil {
		return
	}
	checkCommandOutput(result, deps, name, command, args...)
}

func firstLine(output string) string {
	output = strings.TrimSpace(output)
	if output == "" {
		return ""
	}
	line, _, _ := strings.Cut(output, "\n")
	return strings.TrimSpace(line)
}
