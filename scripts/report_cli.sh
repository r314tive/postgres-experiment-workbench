#!/usr/bin/env bash
# Shared by the report wrappers. The CLI owns CSV parsing and output guards.
set -euo pipefail

report_cli() {
  local root binary
  root="$(CDPATH='' cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd -P)"
  export PGWORKBENCH_ROOT="$root"

  if [[ -n "${PGWORKBENCH_BIN:-}" && -x "$PGWORKBENCH_BIN" && -f "$PGWORKBENCH_BIN" ]]; then
    binary="$PGWORKBENCH_BIN"
    if [[ "$binary" != */* ]]; then binary="./$binary"; fi
  elif [[ -x "$root/pgworkbench" && -f "$root/pgworkbench" ]]; then
    binary="$root/pgworkbench"
  elif [[ -f "$root/go.mod" && -f "$root/cmd/pgworkbench/main.go" ]] && command -v go >/dev/null 2>&1; then
    export GOCACHE="${GOCACHE:-$root/.tmp/go-cache}" GOMODCACHE="${GOMODCACHE:-$root/.tmp/go-mod-cache}"
    if [[ "$PWD" -ef "$root" ]]; then
      exec go run ./cmd/pgworkbench report "$@"
    fi
    # Keep the caller's working directory for relative arguments and runs.tsv
    # entries. Only the build runs in the checkout.
    mkdir -p "$root/.tmp"
    report_build="$(mktemp -d "$root/.tmp/report-cli.XXXXXXXX")"
    trap 'rm -f -- "$report_build/pgworkbench"; rmdir -- "$report_build"' EXIT
    go -C "$root" build -o "$report_build/pgworkbench" ./cmd/pgworkbench
    "$report_build/pgworkbench" report "$@"
    return
  elif [[ -x "$root/generated/bin/pgworkbench" && -f "$root/generated/bin/pgworkbench" ]]; then
    binary="$root/generated/bin/pgworkbench"
  else
    echo "Build pgworkbench or set PGWORKBENCH_BIN to its executable path." >&2
    return 127
  fi
  exec "$binary" report "$@"
}

# Legacy summary/history options stop at the first directory, even if a
# subsequent directory is named --output.
report_series() {
  local action="$1" output=""
  shift
  while (( $# )); do
    case "$1" in
      -h|--help) usage; return 0 ;;
      --output) output="${2:?--output requires a path}"; shift 2 ;;
      --) shift; break ;;
      -*) echo "Unknown option: $1" >&2; usage >&2; return 2 ;;
      *) break ;;
    esac
  done
  if (( $# == 0 )); then
    usage
    return 2
  fi
  if [[ -n "$output" ]]; then
    report_cli "$action" --output "$output" -- "$@"
  else
    report_cli "$action" -- "$@"
  fi
}
