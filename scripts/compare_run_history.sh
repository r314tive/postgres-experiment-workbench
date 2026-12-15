#!/usr/bin/env bash
set -euo pipefail

usage() {
  cat <<'USAGE'
Usage:
  scripts/compare_run_history.sh [--output output.md] <series-dir|run-dir> [series-dir|run-dir...]

Inputs can be repeat or matrix directories containing runs.tsv, or individual
runs/<run-id>/ directories. Output is a Markdown history/trend comparison.
Series are compared in the order provided.
USAGE
}

# shellcheck source=scripts/report_cli.sh
source "$(dirname "${BASH_SOURCE[0]}")/report_cli.sh"
report_series history "$@"
