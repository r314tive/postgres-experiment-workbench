#!/usr/bin/env bash
set -euo pipefail

usage() {
  cat <<'USAGE'
Usage:
  scripts/summarize_runs.sh [--output output.md] <series-dir|run-dir> [run-dir...]

Inputs can be:
  - a repeat or matrix directory containing runs.tsv;
  - one or more runs/<run-id>/ directories.

Output is a Markdown statistical summary. Counters use available
per-run deltas. Gauges use per-run maximums.
USAGE
}

# shellcheck source=scripts/report_cli.sh
source "$(dirname "${BASH_SOURCE[0]}")/report_cli.sh"
report_series summary "$@"
