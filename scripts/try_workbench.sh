#!/usr/bin/env bash
set -euo pipefail

fail() {
  printf 'FAIL: %s\n' "$*" >&2
  exit 1
}

if (( $# > 1 )) || [[ $# == 1 && $1 != --source ]]; then
  echo 'Usage: [PGWORKBENCH_NATIVE_BINDIR=/path/to/bin] ./scripts/try_workbench.sh [--source]' >&2
  exit 2
fi

unset CDPATH
source_root="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd -P)"
binary="$source_root/pgworkbench"
if [[ ${1:-} == --source || ! -x "$binary" ]]; then
  binary="$source_root/generated/bin/pgworkbench"
fi
[[ -x "$binary" && -f "$binary" ]] || fail 'Build the CLI with make pgworkbench or run this script from a release archive.'
(( BASH_VERSINFO[0] >= 4 )) || fail 'Put Bash 4 or newer first on PATH.'
command -v python3 >/dev/null || fail 'Python 3 is required to choose a loopback port.'
bindir="${PGWORKBENCH_NATIVE_BINDIR:-}"
if [[ -z "$bindir" ]]; then
  command -v pg_config >/dev/null || fail 'Set PGWORKBENCH_NATIVE_BINDIR to your PostgreSQL server bin directory.'
  bindir="$(env -i PATH="$PATH" pg_config --bindir)"
fi
[[ "$bindir" = /* && -x "$bindir/initdb" && -x "$bindir/pg_ctl" ]] ||
  fail 'PGWORKBENCH_NATIVE_BINDIR must be an absolute path to a PostgreSQL server installation.'
bindir="$(cd "$bindir" && pwd -P)"

[[ ! -L "$source_root/generated" ]] || fail 'Refusing a symlinked generated directory.'
mkdir -p "$source_root/generated"
workspace="$(mktemp -d "$source_root/generated/try.XXXXXXXX")"
pack="$workspace/pack"
run_id=starter-smoke
run_timeout=5m
run="$pack/runs/$run_id"
printf 'Workspace: %s\nPostgreSQL tools: %s\n' "$workspace" "$bindir"
env -i PATH="$PATH" PGWORKBENCH_ROOT="$source_root" "$binary" pack export "$pack"
cd "$pack"
ports="$(env -i PATH="$PATH" ./scripts/assign_test_ports.sh)"
port="$(awk -F= '$1 == "POSTGRES_PORT" { print $2 }' <<< "$ports")"
if [[ ! "$port" =~ ^[1-9][0-9]{3,4}$ ]] || (( port < 1024 || port > 65535 )); then
  fail 'Could not choose a loopback port.'
fi
printf 'Loopback port: %s\n' "$port"

# Do not inherit a developer's database, service file, environment file or
# experiment overrides. The exported pack has its own runtime and defaults.
isolated() {
  env -i PATH="$PATH" LC_ALL=C PGWORKBENCH_ROOT="$pack" ENV_FILE=.env.example \
    PGWORKBENCH_RUNTIME=native PGWORKBENCH_NATIVE_BINDIR="$bindir" \
    POSTGRES_HOST=127.0.0.1 POSTGRES_PORT="$port" \
    EXPERIMENT_METRICS=0 EXPERIMENT_SNAPSHOT=0 "$@"
}

control_digest() {
  isolated python3 -I -c 'import hashlib, pathlib, sys
print(hashlib.sha256(pathlib.Path(sys.argv[1]).read_bytes()).hexdigest())' "$bindir/pg_ctl"
}

stop_runtime() {
  trap - EXIT
  local status pid="$pack/.tmp/native/single/data/postmaster.pid"
  if [[ ! -x "$bindir/pg_ctl" || "$(control_digest)" != "$original_digest" ]]; then
    fail "pg_ctl changed. Refusing cleanup with different tools. Inspect $pack/.tmp/native/single."
  fi
  if isolated ./scripts/runtime.sh down single &&
     status="$(isolated ./scripts/runtime.sh status single)" &&
     grep -Eq '^state=(stopped|not-initialized)$' <<< "$status" &&
     [[ ! -e "$pid" && ! -L "$pid" ]]; then
    printf '%s\n' "$status"
  else
    fail "Unable to confirm shutdown. Inspect $pack/.tmp/native/single with the original PostgreSQL tools."
  fi
}

original_digest="$(control_digest)"
isolated "$binary" doctor --runtime native
isolated env EXPERIMENT_RUN_ID="$run_id" PGWORKBENCH_EXECUTION_TIMEOUT="$run_timeout" \
  "$binary" experiment plan --expanded smoke
trap stop_runtime EXIT
trap 'exit 130' INT
trap 'exit 143' TERM
trap 'exit 129' HUP
# Generate a one-use loopback password inside the clean subprocess, keeping it
# out of command arguments, output and the user's shell environment.
isolated python3 -I -c '
import os, secrets, sys
os.environ["POSTGRES_PASSWORD"] = secrets.token_hex(24)
os.execv(sys.argv[1], sys.argv[1:])
' "$binary" experiment run --runtime native --timeout "$run_timeout" --run-id "$run_id" smoke
stop_runtime
isolated "$binary" run verify "$run"
isolated "$binary" report run "$run" "$workspace/report.md"
isolated "$binary" run bundle "$run" "$workspace/starter-smoke.tar.gz"
isolated "$binary" run verify --archive "$workspace/starter-smoke.tar.gz"
printf 'PASS: smoke run and bundle verified\nReport: %s/report.md\nBundle: %s/starter-smoke.tar.gz\n' "$workspace" "$workspace"
