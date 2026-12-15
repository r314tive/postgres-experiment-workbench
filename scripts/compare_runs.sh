#!/usr/bin/env bash
set -euo pipefail

usage() {
  cat <<'USAGE'
Usage:
  scripts/compare_runs.sh <baseline-run-dir> <candidate-run-dir>

Compares run verdicts and selected metrics deltas. Output is Markdown.
USAGE
}

if [[ "${1:-}" = "-h" || "${1:-}" = "--help" ]]; then
  usage
  exit 0
fi

if [[ $# -ne 2 ]]; then
  usage
  exit 2
fi

# shellcheck source=scripts/report_cli.sh
source "$(dirname "${BASH_SOURCE[0]}")/report_cli.sh"
report_cli compare --raw -- "$@"
