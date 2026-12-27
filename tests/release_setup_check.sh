#!/usr/bin/env bash
set -euo pipefail

# A private executable named gh intercepts every request in this test.
if [[ ${0##*/} == gh ]]; then
  : "${expected_repo:?}" "${fixture:?}"
  if [[ $# != 10 || ${*:1:9} != 'api --hostname github.com --method GET --paginate --slurp -H X-GitHub-Api-Version: 2026-03-10' ||
        ${10} != "repos/$expected_repo/"* ]]; then
    echo 'unexpected gh invocation' >&2
    exit 2
  fi
  endpoint=${10#repos/"$expected_repo"/}
  case "$endpoint" in
    environments\?per_page=100)
      jq -cn --arg test "$fixture" '
        def env($name): {
          name:$name, deployment_branch_policy:{custom_branch_policies:true,protected_branches:false},
          protection_rules:[{type:"required_reviewers",prevent_self_review:($test != "self"),
                             reviewers:(if $test == "reviewers" then [] else [{}] end)}]};
        if $test == "empty" then [{environments:[]}]
        else [{environments:[env("release-publication")]},{environments:[env("release-external-drivers")]}] end'
      ;;
    environments/release-*/deployment-branch-policies\?per_page=100)
      case "$fixture" in
        branch) echo '[{"branch_policies":[{"type":"branch","name":"v*"}]}]' ;;
        extra) echo '[{"branch_policies":[{"type":"tag","name":"v*"}]},{"branch_policies":[{"type":"tag","name":"*"}]}]' ;;
        *) echo '[{"branch_policies":[{"type":"tag","name":"v*"}]}]' ;;
      esac
      ;;
    environments/release-publication/secrets\?per_page=100)
      case "$fixture" in
        empty) echo '[{"secrets":[]}]' ;;
        denied) echo 'SECRET_SENTINEL (HTTP 403)' >&2; exit 1 ;;
        hidden) echo 'SECRET_SENTINEL (HTTP 404)' >&2; exit 1 ;;
        offline) echo 'SECRET_SENTINEL connection failed' >&2; exit 1 ;;
        malformed) echo 'SECRET_SENTINEL' ;;
        *) echo '[{"secrets":[]},{"secrets":[{"name":"PGWORKBENCH_ADMIN_READ_TOKEN"}]}]' ;;
      esac
      ;;
    environments/release-publication/variables\?per_page=100)
      jq -cn --arg test "$fixture" --arg field "${review_field:-}" --arg replacement "${review_value:-}" '
        def var($key;$value): {name:("PGWORKBENCH_TAG_RULESET_ADMIN_" + $key),
                              value:(if $key == $field then $replacement else $value end)};
        if $test == "empty" then [{variables:[]}]
        else [{variables:[var("REVIEW_REF";"urn:example:SECRET_SENTINEL"),
                           var("REVIEWER";"SECRET_SENTINEL"),
                           var("REVIEW_DIGEST"; if $test == "blank" then "  " else "sha256:" + ("a"*64) end)]},
              {variables:[var("REVIEWED_ID";if $test == "id" then "7/../unsafe" else "7" end),
                          var("REVIEWED_AT";if $test == "early" then "2020-01-01T00:00:00Z" else "2020-09-10T00:00:00Z" end),
                          var("REVIEWED_UPDATED_AT";"2020-09-09T00:00:00Z")]}] end'
      ;;
    rulesets\?targets=tag\&includes_parents=true\&per_page=100)
      case "$fixture" in
        empty) echo '[[]]' ;;
        other) echo '[[{"id":8,"target":"tag","enforcement":"active"}]]' ;;
        *) echo '[[],[{"id":7,"target":"tag","enforcement":"active"}]]' ;;
      esac
      ;;
    rulesets/7)
      jq -cn --arg test "$fixture" '[{
        id:7,target:"tag",enforcement:"active",updated_at:"2020-09-09T00:00:00Z",
        conditions:{ref_name:{include:["refs/tags/v*"],exclude:[]}},
        rules:[{type:"creation"},{type:"update"},{type:"deletion"}]}
        | if $test == "stale" then .updated_at = "2020-09-09T01:00:00Z"
          elif $test == "exclude" then .conditions.ref_name.exclude = ["refs/tags/v1*"]
          elif $test == "missing-rule" then del(.rules[2])
          elif $test == "similar-rule" then .rules[0].type = "recreation"
          elif $test == "inactive" then .enforcement = "disabled" else . end]'
      ;;
    immutable-releases)
      if [[ $fixture == empty ]]; then
        echo '[{"enabled":false,"enforced_by_owner":false}]'
      else
        echo '[{"enabled":true,"enforced_by_owner":false}]'
      fi
      ;;
    *) exit 2 ;;
  esac
  exit 0
fi

repo_root=$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)
mock_bin=$(mktemp -d)
trap 'unlink "$mock_bin/gh" && rmdir "$mock_bin"' EXIT
ln -s "$repo_root/tests/release_setup_check.sh" "$mock_bin/gh"
check() {
  local test=$1 want=$2
  shift 2
  local status=0
  report=$(env PATH="$mock_bin:$PATH" fixture="$test" expected_repo="${1-r314tive/postgres-experiment-workbench}" \
    "$repo_root/scripts/release_setup_check.sh" "$@" 2>&1) || status=$?
  if [[ $report == *SECRET_SENTINEL* || $status != "$want" ]]; then
    printf 'FAIL: release setup fixture %s returned %d (expected %s) or leaked a value\n' "$test" "$status" "$want" >&2
    exit 1
  fi
}

check ready 0
check ready 0 example/another-repo
check malformed-repo 2 owner/..
check malformed-repo 2 owner/name extra
check empty 1
for finding in release-publication release-external-drivers PGWORKBENCH_ADMIN_READ_TOKEN \
    REVIEW_REF REVIEW_DIGEST REVIEWER REVIEWED_AT REVIEWED_ID REVIEWED_UPDATED_AT \
    'active tag ruleset' 'enable immutable releases'; do
  [[ $report == *"$finding"* ]] || { echo "FAIL: missing setup diagnostic for $finding" >&2; exit 1; }
done
check denied 1
[[ $report == *'access denied'* && $report != *'needs the PGWORKBENCH_ADMIN_READ_TOKEN'* ]]
check hidden 1
[[ $report == *'not found or hidden'* ]]
for test in offline malformed self reviewers branch extra blank id early other stale exclude missing-rule similar-rule inactive; do
  check "$test" 1
done

check_review() {
  local field=$1 value=$2 want=${3:-1}
  review_field="$field" review_value="$value" check "$field:${BASH_LINENO[0]}" "$want"
  if [[ $report == *"$value"* || ( $want == 1 && $report != *"$field"* ) ]]; then
    echo "FAIL: missing or unredacted $field diagnostic" >&2
    exit 1
  fi
}

check_review REVIEWED_AT '2020-09-09T00:00:00Z' 0
check_review REVIEWED_AT '2999-01-01T00:00:00Z'
check_review REVIEWED_AT '2020-09-10T00:00:00+00:00'
check_review REVIEW_DIGEST "sha256:$(printf '%064d' 0)" 0
check_review REVIEW_DIGEST "sha256:$(printf '%063d' 0)A"
check_review REVIEW_DIGEST 'sha256:abc'
check_review REVIEWER "a+_@.:-$(printf '%0121d' 0)" 0
check_review REVIEWER "a$(printf '%0128d' 0)"
check_review REVIEWER 'Admin Name'
check_review REVIEWER $'Admin\n'
check_review REVIEW_REF 'https://evidence.example.org:443/review%20record?version=1' 0
check_review REVIEW_REF 'gs://bucket/review' 0
check_review REVIEW_REF 's3://bucket/review' 0
check_review REVIEW_REF 'urn:example:review%20record/1' 0
check_review REVIEW_REF "urn:ab:$(printf '%02042d' 0)"
for ref in 'http://example.org/review' 'https://example.org/?query' 'https://user@example.org/review' \
    'https://example.org/review#one' 's3://bucket/bad%0X' 'urn:urn:review' 'urn:example:/review' \
    'https://GitHub.com.:443/a/b/actions/RUNS/1' 'https://github.com/a/b/actions/artifacts/1' \
    'https://github.com/a/b/%41ctions%2fruns/1' \
    'https://api.github.com/repos/a/b/actions/artifacts/1' 'https://objects.githubusercontent.com/obj' \
    'https://pipelines.actions.githubusercontent.com/obj'; do
  check_review REVIEW_REF "$ref"
done
echo 'PASS: read-only release setup diagnostics and redaction'
