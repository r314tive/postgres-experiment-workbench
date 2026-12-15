#!/usr/bin/env bash
# Read-only operator diagnostic. Never emit response bodies or variable values.
set +x
set -euo pipefail

repo=${1-r314tive/postgres-experiment-workbench}
if (( $# > 1 )) || [[ ! $repo =~ ^[[:alnum:]][[:alnum:]-]*/[[:alnum:]_.-]+$ || ${repo#*/} == . || ${repo#*/} == .. ]]; then
  echo 'Usage: scripts/release_setup_check.sh [owner/repository]' >&2
  exit 2
fi
for tool in gh jq; do
  command -v "$tool" >/dev/null || { echo "Install $tool to inspect GitHub release setup." >&2; exit 2; }
done

errors=0
problem() {
  printf 'FAIL  %s\n' "$*" >&2
  errors=$((errors + 1))
}

# Keep both output channels private, even if gh prints a response on failure.
# Empty lists from a successful read establish absence. A 404 alone cannot.
read_pages() {
  local label=$1 path=$2 reason
  if ! pages=$(gh api --hostname github.com --method GET --paginate --slurp \
      -H 'X-GitHub-Api-Version: 2026-03-10' "repos/$repo/$path" 2>&1); then
    case "$pages" in
      *'HTTP 401'*|*'HTTP 403'*) reason='access denied, check gh authentication, permissions and rate limits' ;;
      *'HTTP 404'*) reason='not found or hidden from the current gh account' ;;
      *) reason='request failed, check gh authentication and connectivity' ;;
    esac
    problem "$label unavailable ($reason)"
    return 1
  fi
  if ! jq -se 'length == 1 and (.[0] | type == "array" and length > 0)' <<<"$pages" >/dev/null 2>&1; then
    problem "$label returned an invalid response"
    return 1
  fi
}

check_environment() {
  local name=$1
  if ! jq -e --arg env "$name" '[.[].environments[] | select(.name == $env)] | length == 1' \
      <<<"$environments" >/dev/null 2>&1; then
    problem "configure the $name environment with required reviewers and selected v* tags"
    return
  fi
  if ! jq -e --arg env "$name" '
      .[].environments[] | select(.name == $env) |
      any(.protection_rules[]; .type == "required_reviewers" and
        (.reviewers | type == "array" and length > 0) and
        ($env != "release-external-drivers" or .prevent_self_review == true))
    ' <<<"$environments" >/dev/null 2>&1; then
    problem "$name requires reviewers (administrator for publication, prevent self-review for drivers)"
  fi
  if ! jq -e --arg env "$name" '
      .[].environments[] | select(.name == $env) |
      .deployment_branch_policy | .custom_branch_policies == true and .protected_branches == false
    ' <<<"$environments" >/dev/null 2>&1; then
    problem "$name must restrict deployments to selected v* tags"
  elif read_pages "$name deployment policies" "environments/$name/deployment-branch-policies?per_page=100"; then
    if ! jq -e '[.[].branch_policies[] | {type,name}] == [{"type":"tag","name":"v*"}]' \
        <<<"$pages" >/dev/null 2>&1; then
      problem "$name deployment policies must allow only tags matching v*"
    fi
  fi
}

printf 'Checking GitHub release setup for %s (read-only)\n' "$repo"
if read_pages 'environment list' 'environments?per_page=100'; then
  environments=$pages
  if jq -e 'all(.[]; .environments | type == "array")' <<<"$environments" >/dev/null 2>&1; then
    check_environment release-publication
    check_environment release-external-drivers
  else
    problem 'invalid environment list'
  fi
fi

if read_pages 'release-publication secret names' 'environments/release-publication/secrets?per_page=100'; then
  if ! jq -e 'all(.[]; .secrets | type == "array")' <<<"$pages" >/dev/null 2>&1; then
    problem 'invalid release-publication secret list'
  elif ! jq -e 'any(.[].secrets[]; .name == "PGWORKBENCH_ADMIN_READ_TOKEN")' <<<"$pages" >/dev/null 2>&1; then
    problem 'release-publication needs the PGWORKBENCH_ADMIN_READ_TOKEN secret (Administration read)'
  fi
fi

review_id=
if read_pages 'release-publication variables' 'environments/release-publication/variables?per_page=100'; then
  if ! variables=$(jq -ce '
      if all(.[]; .variables | type == "array") then
        [.[].variables[] | select(.name | startswith("PGWORKBENCH_TAG_RULESET_ADMIN_"))] |
        if length == (unique_by(.name) | length) then map({key:.name,value}) | from_entries else error("duplicates") end
      else error("invalid") end' <<<"$pages" 2>/dev/null); then
    problem 'invalid release-publication variable list'
  else
    for field in REVIEW_REF REVIEW_DIGEST REVIEWER REVIEWED_AT REVIEWED_ID REVIEWED_UPDATED_AT; do
      key="PGWORKBENCH_TAG_RULESET_ADMIN_$field"
      if ! jq -e --arg key "$key" '.[$key] | type == "string" and test("\\S")' <<<"$variables" >/dev/null 2>&1; then
        problem "set a nonempty $key in release-publication"
      fi
    done
    if ! review_id=$(jq -er '.PGWORKBENCH_TAG_RULESET_ADMIN_REVIEWED_ID |
        select(type == "string" and test("^[1-9][0-9]*\\z") and (tonumber <= 9007199254740991))' \
        <<<"$variables" 2>/dev/null); then
      problem 'reviewed ruleset ID must be a positive JSON-safe integer'
    fi
    if ! jq -e '
        def instant: . as $text | fromdateiso8601 | select(todateiso8601 == $text);
        (.PGWORKBENCH_TAG_RULESET_ADMIN_REVIEWED_AT | instant) >=
        (.PGWORKBENCH_TAG_RULESET_ADMIN_REVIEWED_UPDATED_AT | instant)
      ' <<<"$variables" >/dev/null 2>&1; then
      problem 'use UTC timestamps to seconds and review the current ruleset revision after its last update'
    fi
  fi
fi

if read_pages 'tag rulesets' 'rulesets?targets=tag&includes_parents=true&per_page=100'; then
  if ! jq -e 'all(.[]; type == "array")' <<<"$pages" >/dev/null 2>&1; then
    problem 'invalid tag ruleset list'
  elif ! jq -e --arg id "$review_id" '
      any(.[][]; .target == "tag" and .enforcement == "active" and
        ($id == "" or (.id | tostring) == $id))
    ' <<<"$pages" >/dev/null 2>&1; then
    problem 'an active tag ruleset matching the reviewed ID is required'
  elif [[ -n $review_id ]] && read_pages 'reviewed ruleset' "rulesets/$review_id"; then
    if ! printf '%s\n' "$pages" "$variables" | jq -se '
        .[1] as $v | .[0] | length == 1 and (.[0] |
          (.id | tostring) == $v.PGWORKBENCH_TAG_RULESET_ADMIN_REVIEWED_ID and
          .updated_at == $v.PGWORKBENCH_TAG_RULESET_ADMIN_REVIEWED_UPDATED_AT and
          .target == "tag" and .enforcement == "active" and
          .conditions.ref_name.include == ["refs/tags/v*"] and .conditions.ref_name.exclude == [] and
          ([.rules[].type] | index("creation") != null and index("update") != null and index("deletion") != null))
      ' >/dev/null 2>&1; then
      problem 'reviewed tag ruleset must match its ID and updated_at, cover only refs/tags/v* without exclusions, and restrict creation, update and deletion'
    fi
  fi
fi

if read_pages 'immutable releases' 'immutable-releases'; then
  if ! jq -e 'length == 1 and (.[0] | keys == ["enabled","enforced_by_owner"] and
      (.enabled | type) == "boolean" and (.enforced_by_owner | type) == "boolean")' <<<"$pages" >/dev/null 2>&1; then
    problem 'invalid immutable releases response'
  elif ! jq -e '.[0].enabled' <<<"$pages" >/dev/null; then
    problem 'enable immutable releases for the repository'
  fi
fi

if (( errors )); then
  printf '%d release setup checks failed or could not be verified. See docs/release-setup-check.md.\n' "$errors" >&2
  exit 1
fi
echo 'PASS  Visible release settings checked. Credential access, review authenticity and release approval still require independent verification.'
