#!/usr/bin/env bash
set -euo pipefail

# The fixture copies this file under each command name, so the test exercises
# the real starter without opening a socket or starting PostgreSQL.
case "${0##*/}" in
  pg_config)
    printf '%s\n' "$(cd "$(dirname "$0")" && pwd -P)"
    exit 0 ;;
  assign_test_ports.sh)
    [[ -z "${PGHOST+x}${POSTGRES_PORT+x}" ]]
    printf 'POSTGRES_PORT=46188\nPOSTGRES_REPLICA_PORT=46189\n'
    exit 0 ;;
  pgworkbench|runtime.sh)
    [[ -z "${PGHOST+x}${PGSERVICE+x}${PGHOSTADDR+x}${PGWORKBENCH_BIN+x}" ]]
    if [[ "$1 $2" != 'experiment plan' ]]; then
      [[ -z "${EXPERIMENT_RUN_ID+x}${PGWORKBENCH_EXECUTION_TIMEOUT+x}" ]]
    fi
    if [[ "$*" == "pack export "* ]]; then
      [[ "$3" == "$PGWORKBENCH_ROOT"/generated/try.*/pack && ! -e "$3" ]]
      mkdir -p "$3/scripts"
      cp "$0" "$3/scripts/runtime.sh"
      cp "$0" "$3/scripts/assign_test_ports.sh"
      cp "$PGWORKBENCH_ROOT/mode" "$3/mode"
      exit 0
    fi
    [[ "$PGWORKBENCH_ROOT" == "$PWD" && "$ENV_FILE" == .env.example ]]
    [[ "$PGWORKBENCH_RUNTIME" == native && "$PGWORKBENCH_NATIVE_BINDIR" == */tools ]]
    [[ "$EXPERIMENT_METRICS" == 0 && "$EXPERIMENT_SNAPSHOT" == 0 ]]
    [[ "${POSTGRES_HOST:?}" == 127.0.0.1 && "$POSTGRES_PORT" == 46188 ]]
    mode="$(< mode)"
    printf '%s %s\n' "$1" "$2" >> calls
    case "$1 $2" in
      'doctor --runtime') [[ "$mode" != doctor-fail ]] ;;
      'experiment plan')
        [[ "$*" == 'experiment plan --expanded smoke' ]]
        [[ "$EXPERIMENT_RUN_ID" == starter-smoke && "$PGWORKBENCH_EXECUTION_TIMEOUT" == 5m ]] ;;
      'experiment run')
        [[ "$*" == 'experiment run --runtime native --timeout 5m --run-id starter-smoke smoke' ]]
        [[ "$POSTGRES_PASSWORD" =~ ^[0-9a-f]{48}$ ]]
        mkdir -p runs/starter-smoke
        case "$mode" in
          run-fail) exit 19 ;;
          pid-left)
            mkdir -p .tmp/native/single/data
            touch .tmp/native/single/data/postmaster.pid ;;
          changed-tools)
            printf '\n# changed\n' >> "$PGWORKBENCH_NATIVE_BINDIR/pg_ctl" ;;
        esac ;;
      'down single') [[ "$mode" != stop-fail ]] ;;
      'status single')
        if [[ "$mode" == still-running ]]; then echo state=running; else echo state=stopped; fi ;;
      'run verify')
        if [[ "$3" == --archive ]]; then
          [[ "$4" == "${PWD%/*}/starter-smoke.tar.gz" ]]
          [[ -f "$4" && "$mode" != archive-fail ]]
        else
          [[ "$3" == "$PWD/runs/starter-smoke" && -d "$3" ]]
        fi ;;
      'report run'|'run bundle')
        [[ "$3" == "$PWD/runs/starter-smoke" && "${4%/*}" == "${PWD%/*}" ]]
        printf 'fixture\n' > "$4" ;;
      *) exit 99 ;;
    esac
    exit 0 ;;
esac

repo="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd -P)"
fixture="$(mktemp -d "${TMPDIR:-/tmp}/workbench-starter.XXXXXXXX")"
fixture="$(cd "$fixture" && pwd -P)"
trap 'rm -rf -- "$fixture"' EXIT
mkdir -p "$fixture/tools"
for command in pg_config initdb pg_ctl; do
  cp "$repo/tests/try_workbench.sh" "$fixture/tools/$command"
done

for mode in source archive doctor-fail run-fail stop-fail still-running pid-left archive-fail changed-tools; do
  root="$fixture/with spaces $mode"
  mkdir -p "$root/scripts" "$root/generated/bin"
  cp "$repo/scripts/try_workbench.sh" "$root/scripts/"
  printf '%s\n' "$mode" > "$root/mode"
  printf 'exit 97\n' > "$root/.env"
  bindir="$fixture/tools"
  args=()
  if [[ "$mode" == source ]]; then
    cp "$repo/tests/try_workbench.sh" "$root/generated/bin/pgworkbench"
    cp /usr/bin/false "$root/pgworkbench"
    args=(--source)
    bindir=""
  else
    cp "$repo/tests/try_workbench.sh" "$root/pgworkbench"
  fi
  result=0
  PATH="$fixture/tools:$PATH" PGWORKBENCH_ROOT=/missing PGWORKBENCH_BIN=/missing \
    PGWORKBENCH_NATIVE_BINDIR="$bindir" PGWORKBENCH_RUNTIME=docker \
    EXPERIMENT_METRICS=1 EXPERIMENT_SNAPSHOT=1 PGWORKBENCH_EXECUTION_TIMEOUT=2s \
    PGHOST=remote PGHOSTADDR=192.0.2.1 PGSERVICE=foreign POSTGRES_PORT=1 \
    POSTGRES_HOST=remote POSTGRES_PASSWORD=inherited ENV_FILE="$root/.env" EXPERIMENT_RUN_ID=foreign \
    "$root/scripts/try_workbench.sh" "${args[@]}" > "$root/output" 2>&1 || result=$?
  workspaces=("$root"/generated/try.*)
  [[ ${#workspaces[@]} == 1 && -f "${workspaces[0]}/pack/calls" ]] || {
    cat "$root/output" >&2
    exit 1
  }
  calls="${workspaces[0]}/pack/calls"
  case "$mode" in
    source|archive)
      [[ "$result" == 0 ]] || { cat "$root/output" >&2; exit 1; }
      grep -q '^PASS: smoke run and bundle verified' "$root/output"
      [[ "$(cut -d' ' -f1 "$calls" | paste -sd ',' -)" == 'doctor,experiment,experiment,down,status,run,report,run,run' ]]
      [[ -f "${workspaces[0]}/report.md" && -f "${workspaces[0]}/starter-smoke.tar.gz" ]] ;;
    doctor-fail)
      [[ "$result" != 0 && "$(< "$calls")" == 'doctor --runtime' ]] ;;
    changed-tools)
      [[ "$result" != 0 ]]
      grep -q 'pg_ctl changed' "$root/output"
      if grep -q '^down single' "$calls"; then exit 1; fi ;;
    *)
      [[ "$result" != 0 ]]
      [[ "$(grep -c '^down single$' "$calls")" == 1 ]]
      if [[ "$mode" == run-fail ]]; then [[ "$result" == 19 ]]; fi
      if grep -q '^PASS:' "$root/output"; then exit 1; fi ;;
  esac
done
echo 'PASS: isolated native starter, evidence export and shutdown on failure'
