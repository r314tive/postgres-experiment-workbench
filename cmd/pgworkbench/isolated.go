package main

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/r314tive/postgres-experiment-workbench/internal/evidence"
	"github.com/r314tive/postgres-experiment-workbench/internal/experimentrun"
	"github.com/r314tive/postgres-experiment-workbench/internal/scenariopack"
	"github.com/r314tive/postgres-experiment-workbench/internal/speccatalog"
)

// The generated spec and trusted assertion are internal to the selected
// diagnostic. Neither accepts connection options or inherits a target.
type isolatedDiagnostic struct {
	name, specID, inputFile string
	input, spec             []byte
	needsPgbench            bool
	finish                  func(string, experimentrun.Result, bool) error
}

func (def isolatedDiagnostic) run(root string, asJSON bool) error {
	root, err := filepath.EvalSymlinks(root)
	if err != nil {
		return err
	}
	binary, err := os.Executable()
	if err != nil {
		return err
	}
	bindir, err := nativeBindir()
	if err != nil {
		return err
	}
	if def.needsPgbench {
		if _, err := exec.LookPath(filepath.Join(bindir, "pgbench")); err != nil {
			return err
		}
	}
	generated := filepath.Join(root, "generated")
	if err := os.Mkdir(generated, 0755); err != nil && !os.IsExist(err) {
		return err
	}
	if info, err := os.Lstat(generated); err != nil || !info.IsDir() {
		return fmt.Errorf("generated must be a real directory")
	}
	workspace, err := os.MkdirTemp(generated, def.name+".")
	if err != nil {
		return err
	}
	fmt.Fprintln(os.Stderr, "Workspace:", workspace)
	pack := filepath.Join(workspace, "pack")
	if _, err := scenariopack.Copy(root, pack); err != nil {
		return err
	}
	if err := diagnosticFile(filepath.Join(pack, def.inputFile), func(w io.Writer) error { _, err := w.Write(def.input); return err }); err != nil {
		return err
	}
	if err := diagnosticFile(filepath.Join(pack, "experiments", def.specID+".env"), func(w io.Writer) error { _, err := w.Write(def.spec); return err }); err != nil {
		return err
	}
	inspection, err := scenariopack.ValidateForEngine(pack, version)
	if err != nil {
		return err
	}
	env, err := isolatedEnv(pack, bindir)
	if err != nil {
		return err
	}
	control, err := evidence.DigestFile(filepath.Join(bindir, "pg_ctl"))
	if err != nil {
		return err
	}
	result, runErr := experimentrun.Run(pack, speccatalog.New(pack), def.specID, experimentrun.Options{
		Runtime: "native", RunID: def.name, BinaryPath: binary, EngineVersion: version, EngineCommit: commit,
		PackID: inspection.ID, PackVersion: inspection.Version, PackDigest: inspection.Digest,
		Env: env, ExactEnvironment: true, ExecutionTimeout: 3 * time.Minute, Stdout: os.Stderr, Stderr: os.Stderr,
	})
	if err := stopIsolated(pack, bindir, env, control); err != nil {
		return errors.Join(runErr, err)
	}
	if result.RunDir == "" {
		return errors.Join(runErr, fmt.Errorf("%s did not start", def.name))
	}
	return errors.Join(runErr, def.finish(workspace, result, asJSON))
}

func diagnosticFile(path string, render func(io.Writer) error) error {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	renderErr := render(f)
	return errors.Join(renderErr, f.Close())
}

func nativeBindir() (string, error) {
	dir := os.Getenv("PGWORKBENCH_NATIVE_BINDIR")
	if dir == "" {
		cmd := exec.Command("pg_config", "--bindir")
		cmd.Env = []string{"PATH=" + os.Getenv("PATH")}
		out, err := cmd.Output()
		if err != nil {
			return "", fmt.Errorf("set PGWORKBENCH_NATIVE_BINDIR to a PostgreSQL server bin directory: %w", err)
		}
		dir = strings.TrimSpace(string(out))
	}
	if !filepath.IsAbs(dir) {
		return "", fmt.Errorf("PGWORKBENCH_NATIVE_BINDIR must be absolute")
	}
	dir, err := filepath.EvalSymlinks(dir)
	if err != nil {
		return "", err
	}
	for _, tool := range []string{"pg_ctl", "initdb", "psql", "postgres"} {
		if _, err := exec.LookPath(filepath.Join(dir, tool)); err != nil {
			return "", err
		}
	}
	return dir, nil
}

func isolatedEnv(pack, bindir string) ([]string, error) {
	ln, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		return nil, err
	}
	port := ln.Addr().(*net.TCPAddr).Port
	if err := ln.Close(); err != nil {
		return nil, err
	}
	// native_runtime.sh independently refuses an occupied port during startup.
	var secret [24]byte
	if _, err := rand.Read(secret[:]); err != nil {
		return nil, err
	}
	return []string{
		"PATH=" + os.Getenv("PATH"), "LC_ALL=C", "PGWORKBENCH_NATIVE_BINDIR=" + bindir,
		"PGWORKBENCH_RUNTIME=native", "PGWORKBENCH_ROOT=" + pack, "ENV_FILE=.env.example",
		"POSTGRES_HOST=127.0.0.1", "POSTGRES_PORT=" + strconv.Itoa(port), "POSTGRES_USER=postgres",
		"POSTGRES_DB=pg_experiment_workbench", "POSTGRES_PASSWORD=" + hex.EncodeToString(secret[:]),
	}, nil
}

func stopIsolated(pack, bindir string, env []string, control string) error {
	if digest, err := evidence.DigestFile(filepath.Join(bindir, "pg_ctl")); err != nil || digest != control {
		return fmt.Errorf("pg_ctl changed; inspect %s/.tmp/native/single with the original tools", pack)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	for _, action := range []string{"down", "status"} {
		cmd := exec.CommandContext(ctx, filepath.Join(pack, "scripts", "runtime.sh"), action, "single")
		cmd.Dir = pack
		cmd.Env = env
		cmd.Stderr = os.Stderr
		out, err := cmd.Output()
		if err != nil {
			return fmt.Errorf("diagnostic server %s failed: %w", action, err)
		}
		if action == "status" {
			status := "\n" + string(out) + "\n"
			if !strings.Contains(status, "\nstate=stopped\n") && !strings.Contains(status, "\nstate=not-initialized\n") {
				return fmt.Errorf("cannot confirm diagnostic server shutdown: %s", out)
			}
		}
	}
	if _, err := os.Lstat(filepath.Join(pack, ".tmp", "native", "single", "data", "postmaster.pid")); !os.IsNotExist(err) {
		return fmt.Errorf("cannot confirm diagnostic server shutdown: check %s/.tmp/native/single", pack)
	}
	return nil
}
