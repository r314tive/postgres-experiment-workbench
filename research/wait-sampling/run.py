"""Run in a private copy of the scenario pack. No connection string input."""

import argparse
import hashlib
import os
from pathlib import Path
import secrets
import shutil
import signal
import subprocess
import sys
import tempfile

HERE = Path(__file__).resolve().parent
ROOT = HERE.parents[1]
CLI = ROOT / "pgworkbench"
if not CLI.is_file():
    CLI = ROOT / "generated/bin/pgworkbench"
PATH = os.pathsep.join(p for p in os.get_exec_path() if os.path.isabs(p))
SOURCE_SHA = "441dfae4280cae3e0425e5f876f80559fb0731c140f1aae22b3e5a54d0411bfd"


def stock():
    selected = os.getenv("PGWORKBENCH_NATIVE_BINDIR")
    if not selected:
        if not shutil.which("pg_config", path=PATH):
            sys.exit("Install PostgreSQL server tools or set PGWORKBENCH_NATIVE_BINDIR.")
        selected = subprocess.check_output(["pg_config", "--bindir"], text=True,
                                           env={"PATH": PATH}).strip()
    directory = Path(selected)
    if not directory.is_absolute() or not all(os.access(directory / name, os.X_OK)
                                              for name in ("initdb", "postgres", "pg_ctl", "psql")):
        sys.exit("Set PGWORKBENCH_NATIVE_BINDIR to the absolute PostgreSQL server bin directory.")
    return directory.resolve()


def traced(workspace, archive):
    if not sys.platform.startswith("linux"):
        sys.exit("The instrumented build is for Linux only.")
    saved = workspace / "source.tar.bz2"
    shutil.copyfile(archive, saved)
    if hashlib.sha256(saved.read_bytes()).hexdigest() != SOURCE_SHA:
        sys.exit("Expected the unmodified postgresql-18.7.tar.bz2 from ftp.postgresql.org.")
    subprocess.run(["bash", HERE / "trace/build.sh"], check=True, cwd=workspace,
                   env={"PATH": PATH, "LC_ALL": "C", "HOME": str(workspace)})
    return workspace / "pg/bin"


def experiment(bindir, output, mode, phase_ms):
    output.mkdir()
    pack = output / "pack"
    env = {"PATH": f"{bindir}:{PATH}", "LC_ALL": "C", "PGWORKBENCH_ROOT": str(ROOT)}
    subprocess.run([CLI, "pack", "init", "--id", "wait-sampling", "--version", "0.1.0", pack],
                   env=env, check=True, cwd=ROOT)
    workload = pack / "workloads/shell"
    for script in ("measure.py", "libpq.py"):
        shutil.copyfile(HERE / script, workload / script)
    shutil.copyfile(HERE / "experiment.env", pack / "experiments/wait-sampling.env")
    (workload / "wait-sampling.env").write_text(
        'WORKLOAD_NAME="Two writers and one pg_stat_activity observer"\n'
        'WORKLOAD_KIND="shell"\n'
        f"""WORKLOAD_CMD='python3 -IB "$REPO_DIR/workloads/shell/measure.py" {mode} {phase_ms}'\n""",
        encoding="utf-8")
    runtime = pack / "scripts/runtime.sh"
    ports = subprocess.check_output([pack / "scripts/assign_test_ports.sh"], cwd=pack,
                                    env={"PATH": PATH}, text=True)
    port = dict(line.split("=", 1) for line in ports.splitlines())["POSTGRES_PORT"]
    if not 1024 <= int(port) <= 65535:
        sys.exit("Invalid loopback port")
    env.update(PGWORKBENCH_ROOT=str(pack), ENV_FILE=".env.example", PGWORKBENCH_RUNTIME="native",
               PGWORKBENCH_NATIVE_BINDIR=str(bindir), POSTGRES_HOST="127.0.0.1", POSTGRES_PORT=port,
               EXPERIMENT_METRICS="0", EXPERIMENT_SNAPSHOT="0")

    def call(*args, capture=False, **variables):
        result = subprocess.run(args, cwd=pack, env={**env, **variables}, check=True, text=True,
                                stdout=subprocess.PIPE if capture else None)
        return result.stdout

    call(CLI, "pack", "validate")
    call(CLI, "spec", "validate", "experiment", "wait-sampling")
    plan = call(CLI, "experiment", "plan", "--expanded", "wait-sampling", capture=True,
                EXPERIMENT_RUN_ID=mode, PGWORKBENCH_EXECUTION_TIMEOUT="45m")
    (output / "plan.txt").write_text(plan, encoding="utf-8")
    data = pack / ".tmp/native/single/data"
    if "TOPOLOGY_RUNTIME=native" not in plan or str(data) not in plan:
        sys.exit("The plan did not select this pack's native cluster.")

    def control_digest():
        return hashlib.sha256((bindir / "pg_ctl").read_bytes()).digest()

    original = control_digest()
    try:
        call(CLI, "experiment", "run", "--runtime", "native", "--timeout", "45m",
             "--run-id", mode, "wait-sampling", POSTGRES_PASSWORD=secrets.token_hex(24))
    finally:
        if control_digest() != original:
            raise RuntimeError(f"pg_ctl changed. Inspect {data} with the original tools.")
        call(runtime, "down", "single")
        status = call(runtime, "status", "single", capture=True)
        stopped = {"state=stopped", "state=not-initialized"} & set(status.splitlines())
        if not stopped or os.path.lexists(data / "postmaster.pid"):
            raise RuntimeError(f"Could not confirm shutdown. Inspect {data}.")

    run = pack / "runs" / mode
    bundle = output / "run.tar.gz"
    call(CLI, "run", "verify", run)
    call(CLI, "report", "run", run, output / "report.md")
    call(CLI, "run", "bundle", run, bundle)
    call(CLI, "run", "verify", "--archive", bundle)
    shutil.copyfile(pack / "observations.jsonl", output / "observations.jsonl")


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    study = parser.add_mutually_exclusive_group()
    study.add_argument("--trace", type=Path, metavar="postgresql-18.7.tar.bz2",
                       help="build the instrumented Linux server and run the longer study")
    study.add_argument("--phase-ms", type=int, choices=range(20), default=10, metavar="0..19",
                       help="sample this far into each 20 ms window on stock Postgres (default 10)")
    args = parser.parse_args()
    if not hasattr(os, "geteuid") or os.geteuid() == 0:
        sys.exit("Use a non-root Linux or macOS account.")
    for sig in (signal.SIGTERM, signal.SIGHUP):
        signal.signal(sig, signal.default_int_handler)
    if not CLI.is_file():
        sys.exit("Build the Workbench CLI first with make pgworkbench.")
    dest = ROOT / "generated"
    if dest.is_symlink() or any(char.isspace() for char in str(ROOT)):
        sys.exit("Use a checkout without whitespace and a non-symlink generated directory.")
    dest.mkdir(exist_ok=True)
    workspace = Path(tempfile.mkdtemp(dir=dest, prefix="wait-sampling."))
    print(f"Workspace: {workspace}", flush=True)
    bindir = traced(workspace, args.trace) if args.trace else stock()
    subprocess.run([bindir / "postgres", "--version"], env={"PATH": PATH}, check=True)
    modes = ["aligned", "gaps-a", "gaps-b", "cost-a", "cost-b"] if args.trace else ["stock"]
    for mode in modes:
        print(f"\nRunning {mode} with {bindir}", flush=True)
        experiment(bindir, workspace / mode, mode, args.phase_ms)
    subprocess.run([sys.executable, "-IB", HERE / "report.py", workspace], check=True)
    print(f"Observations, reports and verified bundles: {workspace}")


if __name__ == "__main__":
    main()
