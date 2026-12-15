#!/usr/bin/env bash
set -euo pipefail

usage() {
  cat <<'USAGE'
Usage:
  scripts/report_run.sh <run-dir-or-id> [output.md]

Renders a compact Markdown report from a runs/<run-id>/ directory. When
output.md is omitted the report is printed to stdout.
USAGE
}

if [[ "${1:-}" = "-h" || "${1:-}" = "--help" ]]; then
  usage
  exit 0
fi

if [[ $# -lt 1 || $# -gt 2 ]]; then
  usage
  exit 2
fi

# shellcheck source=scripts/report_cli.sh
source "$(dirname "${BASH_SOURCE[0]}")/report_cli.sh"
report_cli run "$@"
