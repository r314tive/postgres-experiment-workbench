#!/usr/bin/env bash
# Read-only operator diagnostic. Never emit response bodies or variable values.
set +x
set -euo pipefail

owner_only=false
if [[ ${1-} == --owner-only ]]; then
  owner_only=true
  shift
fi
repo=${1-r314tive/postgres-experiment-workbench}
if (( $# > 1 )) || [[ ! $repo =~ ^[[:alnum:]][[:alnum:]-]*/[[:alnum:]_.-]+$ || ${repo#*/} == . || ${repo#*/} == .. ]]; then
  echo 'Usage: scripts/release_setup_check.sh [--owner-only] [owner/repository]' >&2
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
      -H 'X-GitHub-Api-Version: 2026-03-10' "repos/$repo${path:+/$path}" 2>&1); then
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
  if [[ $owner_only == true ]]; then
    if ! jq -e --arg env "$name" --argjson id "$owner_id" --arg login "${repo%%/*}" '
        .[].environments[] | select(.name == $env) |
        (.protection_rules | map(select(.type == "required_reviewers"))) as $rules |
        .can_admins_bypass == false and (.protection_rules | type == "array") and
        ($rules | length == 1) and $rules[0].prevent_self_review == false and
        ($rules[0].reviewers | type == "array" and length == 1 and
          .[0].type == "User" and .[0].reviewer.id == $id and
          (.[0].reviewer.login | ascii_downcase) == ($login | ascii_downcase))
      ' <<<"$environments" >/dev/null 2>&1; then
      problem "$name requires the owner as sole reviewer, self-review allowed and administrator bypass disabled"
    fi
  elif ! jq -e --arg env "$name" '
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

# Match the protected workflow's valid_durable_ref without fetching the object.
# Keep the original value in jq, including any trailing whitespace or NULs.
valid_review_ref() {
  jq -e '
    # The Go evidence verifier checks the decoded path. Only ASCII escapes
    # can contribute to /actions/runs/ or /actions/artifacts/.
    def hex: . as $digit | "0123456789abcdef" | index($digit);
    def normalized_path:
      ascii_downcase |
      gsub("%(?<hi>[0-7])(?<lo>[0-9a-f])"; [((.hi | tonumber) * 16 + (.lo | hex))] | implode) |
      ascii_downcase;
    .PGWORKBENCH_TAG_RULESET_ADMIN_REVIEW_REF |
    if type != "string" or length > 2048 or test("[[:cntrl:][:space:]#]|%(?![0-9A-Fa-f]{2})") then false
    elif startswith("urn:") then
      test("\\Aurn:[A-Za-z0-9][A-Za-z0-9-]{0,30}[A-Za-z0-9]:(?!/)[-A-Za-z0-9._~!$&\\x27()*+,;=:@/%]+\\z") and
      (ascii_downcase | startswith("urn:urn:") | not)
    else
      capture("\\A(?<scheme>https|s3|gs)://(?<host>[A-Za-z0-9.-]+)(?::[0-9]{1,5})?(?<path>/[^?]+)(?:\\?.*)?\\z") |
      (.host | ascii_downcase | sub("\\.+\\z"; "")) as $host |
      (.path | normalized_path) as $path |
      .scheme != "https" or (
        $host != "pipelines.actions.githubusercontent.com" and $host != "objects.githubusercontent.com" and
        ($host != "github.com" or ($path | test("/actions/(runs|artifacts)/") | not)) and
        ($host != "api.github.com" or ($path | contains("/actions/artifacts/") | not)))
    end
  ' >/dev/null 2>&1
}

printf 'Checking GitHub release setup for %s (read-only)\n' "$repo"
if [[ $owner_only == true ]]; then
  echo 'Policy: manual owner approval, not independent review.'
  # Resolve the canonical target before inspecting any protected settings.
  # A renamed or transferred repository can redirect a successful GET.
  read_pages 'repository identity' '' || exit 1
  if ! owner_id=$(jq -er --arg repo "$repo" '
      select(length == 1) | .[0] |
      select((.full_name | ascii_downcase) == ($repo | ascii_downcase) and
             .owner.type == "User" and
             (.owner.login | ascii_downcase) == ($repo | split("/")[0] | ascii_downcase)) |
      .owner.id | select(type == "number" and . > 0 and . <= 9007199254740991 and floor == .)
    ' <<<"$pages" 2>/dev/null); then
    problem 'owner-only requires the requested repository name and a verified personal owner ID'
    exit 1
  fi
fi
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
    if ! valid_review_ref <<<"$variables"; then
      problem 'PGWORKBENCH_TAG_RULESET_ADMIN_REVIEW_REF must be a durable https, s3, gs or urn reference, not an Actions run or artifact'
    fi
    if ! jq -e '.PGWORKBENCH_TAG_RULESET_ADMIN_REVIEW_DIGEST | test("\\Asha256:[0-9a-f]{64}\\z")' \
        <<<"$variables" >/dev/null 2>&1; then
      problem 'PGWORKBENCH_TAG_RULESET_ADMIN_REVIEW_DIGEST must be sha256: followed by 64 lowercase hex digits'
    fi
    if ! jq -e '.PGWORKBENCH_TAG_RULESET_ADMIN_REVIEWER | test("\\A[A-Za-z0-9][A-Za-z0-9._@+:-]{0,127}\\z")' \
        <<<"$variables" >/dev/null 2>&1; then
      problem 'PGWORKBENCH_TAG_RULESET_ADMIN_REVIEWER must be a 1-128 character administrator identifier'
    fi
    if ! review_id=$(jq -er '.PGWORKBENCH_TAG_RULESET_ADMIN_REVIEWED_ID |
        select(type == "string" and test("\\A[1-9][0-9]*\\z") and (tonumber <= 9007199254740991))' \
        <<<"$variables" 2>/dev/null); then
      problem 'PGWORKBENCH_TAG_RULESET_ADMIN_REVIEWED_ID must be a positive JSON-safe integer'
    fi
    if ! jq -e '
        def instant: . as $text | fromdateiso8601 | select(todateiso8601 == $text);
        (.PGWORKBENCH_TAG_RULESET_ADMIN_REVIEWED_AT | instant) as $reviewed |
        (.PGWORKBENCH_TAG_RULESET_ADMIN_REVIEWED_UPDATED_AT | instant) <= $reviewed and $reviewed <= now
      ' <<<"$variables" >/dev/null 2>&1; then
      problem 'use UTC timestamps to seconds with REVIEWED_UPDATED_AT <= REVIEWED_AT <= now'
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
if [[ $owner_only == true ]]; then
  echo 'PASS  Manual owner approval settings checked. Credential access, review authenticity and actual approval are not verified.'
else
  echo 'PASS  Visible release settings checked. Credential access, review authenticity and release approval still require independent verification.'
fi
