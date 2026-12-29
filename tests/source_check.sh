#!/usr/bin/env bash
set -euo pipefail

repo="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
scratch="$(mktemp -d)"
trap 'rm -rf "$scratch"' EXIT
export GIT_CONFIG_GLOBAL=/dev/null GIT_CONFIG_NOSYSTEM=1
REAL_GIT="$(command -v git)"

# Run real git apply --check but allow the subsequent write to fail separately.
mkdir "$scratch/bin"
# shellcheck disable=SC2016
printf '%s\n' '#!/bin/sh' \
  'if [ "$FAIL" = write ] && [ "$3" = apply ] && [ "$4" != --check ]; then exit 17; fi' \
  'exec "$REAL_GIT" "$@"' > "$scratch/bin/git"
chmod +x "$scratch/bin/git"

# Simulate a reader returning only the first entry before an I/O error.
printf '%s\n' '#!/bin/sh' 'echo 01.patch' 'exit 11' > "$scratch/bin/sed"
chmod +x "$scratch/bin/sed"

patch() {
  printf '%s\n' 'diff --git a/a b/a' '--- a/a' '+++ b/a' '@@ -1 +1 @@' "-$2" "+$3" > "$patches/$1.patch"
}

fail() {
  echo "FAIL: PG_SOURCE_KEEP_GOING=$keep scenario=$scenario: $*" >&2
  sed -n '1,100p' "$run/output" >&2
  exit 1
}

for keep in 0 1; do
  for scenario in first middle write series listing configure all check good; do
    run="$scratch/$keep-$scenario"
    src="$run/src"
    patches="$run/patches"
    mkdir -p "$src" "$patches"
    git init -q "$src"
    printf 'original\n' > "$src/a"
    # shellcheck disable=SC2016
    printf '%s\n' '#!/bin/sh' 'echo configure >> called' '[ "$FAIL" != configure ]' > "$src/configure"
    chmod +x "$src/configure"
    # shellcheck disable=SC2016
    printf 'all check:\n\t@echo $@ >> called\n\t@cat a\n\t@test "$$FAIL" != "$@"\n' > "$src/Makefile"

    patch 01 original changed
    patch 02 changed final
    run_path="$PATH"
    case "$scenario" in
      first) patch 01 absent changed ;;
      middle) patch 02 absent final; patch 03 changed skipped ;;
      write) run_path="$scratch/bin:$PATH" ;;
      series) printf '01.patch\n../outside.patch\n' > "$patches/series" ;;
      listing)
        run_path="$scratch/bin:$PATH"
        printf '01.patch\n02.patch\n' > "$patches/series"
        ;;
    esac

    status=0
    env -i PATH="$run_path" REAL_GIT="$REAL_GIT" GIT_CONFIG_GLOBAL=/dev/null GIT_CONFIG_NOSYSTEM=1 \
      PG_SOURCE_RUN_DIR="$run" PG_SOURCE_DIR="$src" PG_PATCH_DIR="$patches" PG_MAKE_JOBS=1 \
      PG_SOURCE_KEEP_GOING="$keep" FAIL="$scenario" \
      "$repo/scripts/run_pg_source_check.sh" run > "$run/output" 2>&1 || status=$?

    if [[ "$scenario" = good ]]; then
      [[ "$status" = 0 && "$(< "$src/a")" = final ]] || fail "valid series failed"
      grep -qx final "$run/artifacts/check.log" || fail "check did not see both patches"
      grep -qx result=clean "$run/artifacts/scan_pg_failures.log" || fail "missing scan"
      continue
    fi
    [[ "$status" != 0 ]] || fail "unexpected success"
    case "$scenario" in
      first|middle|write|series|listing)
        [[ ! -e "$src/called" ]] || fail "started configure"
        if [[ "$scenario" = middle ]]; then
          [[ "$(< "$src/a")" = changed ]] || fail "wrong tree"
          grep -q 'Checking patch: 02.patch' "$run/output" || fail "missing patch name"
          if grep -q 'Checking patch: 03.patch' "$run/output"; then fail "checked later patch"; fi
        else
          [[ "$(< "$src/a")" = original ]] || fail "unexpected change"
          if [[ "$scenario" = write ]]; then
            grep -q 'Applying patch: 01.patch' "$run/output" || fail "did not reach write"
          elif [[ "$scenario" = first ]]; then
            grep -q 'Checking patch: 01.patch' "$run/output" || fail "missing patch name"
            if grep -q 'Applying patch:' "$run/output"; then fail "applied rejected patch"; fi
          fi
        fi
        ;;
      configure) [[ "$(< "$src/called")" = configure ]] || fail "started build" ;;
      all) [[ "$(< "$src/called")" = $'configure\nall' ]] || fail "started check" ;;
      check)
        [[ -s "$run/artifacts/check.log" ]] || fail "missing check log"
        grep -qx result=clean "$run/artifacts/scan_pg_failures.log" || fail "missing scan"
        ;;
    esac
  done
done
echo "PASS: source check"
