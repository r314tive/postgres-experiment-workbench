# Check GitHub release setup

Run this before creating a release tag, or after a failure at
`Verify preventive repository release controls`. Use a trusted checkout,
Bash, `jq` and an authenticated GitHub CLI with `gh api --slurp` support.
The current CLI account needs read access to repository administration,
environments, their secret names and their variables.

Choose the approval policy **before** checking the settings:

- `make release-setup-check` (default): the person starting the release
  cannot approve the external-driver job. Have another reviewer available.
- `make release-setup-owner` (personal repositories only): the owner
  starts the release and manually approves the protected jobs. This is
  self-approval, not independent review.

The default repository is `r314tive/postgres-experiment-workbench` on
GitHub.com. To inspect another repository explicitly, use
`./scripts/release_setup_check.sh [--owner-only] owner/repository`.

The command issues only GET requests. It uses the current CLI session,
does not run workflows and does not change repository settings. Secret
metadata contains names only. Environment variable values are processed
locally and never printed. Do not pass a publication token or the protected
environment credential as a command argument.

## Releasing on your own

In Settings → Environments configure **both** `release-publication` and
`release-external-drivers`:

1. Select the repository owner as the only required reviewer.
2. Leave **Prevent self-review** unchecked. Disable **Allow administrators
   to bypass configured protection rules**. Approve the job, don't bypass it.
3. Under **Selected branches and tags**, add only a **Tag** rule for `v*`.

The owner check reads the repository identity from GitHub and checks both
reviewer lists against it. It doesn't switch the workflow into a different
mode. GitHub enforces the [environment settings](https://docs.github.com/en/actions/how-tos/deploy/configure-and-manage-deployments/manage-environments).
Keep the driver job separate from publication credentials. Owner approval
doesn't replace testing the draft, a signed review of tag rules, or an
independent user's experiment.

## What to check when it fails

- Both `release-publication` and `release-external-drivers` need required
  reviewers and a selected deployment policy allowing only tags matching
  `v*`. Verify the publication reviewer is an administrator. In the default
  policy, enable self-review prevention on the drivers environment.
- In `release-publication`, configure `PGWORKBENCH_ADMIN_READ_TOKEN` as a
  dedicated repository-scoped Administration-read secret. The check can
  confirm the name only. The workflow verifies access with that credential.
- Set the six [ruleset review variables](release-evidence.md) in the same
  environment. Use a durable `https:`, `s3:`, `gs:` or `urn:` reference
  (not an Actions run or artifact), and `sha256:` followed by 64 lowercase
  hex digits. The reviewer identifier must match
  `[A-Za-z0-9][A-Za-z0-9._@+:-]{0,127}`.
  The check compares the ruleset ID and last update with GitHub. Give both
  timestamps in UTC to the second (`YYYY-MM-DDTHH:MM:SSZ`). The review must
  be no earlier than the update and no later than the local clock.
  Renew the signed bypass review after any ruleset edit.
- The reviewed tag ruleset must be active, include only `refs/tags/v*`,
  have no exclusions and restrict creation, updates and deletion. Immutable
  releases must be enabled. Check who can actually create the tag:
  [restricting creation](https://docs.github.com/en/repositories/configuring-branches-and-merges-in-your-repository/managing-rulesets/available-rules-for-rulesets#restrict-creations)
  requires a bypass for the creator. If that bypass also covers updates and
  deletion, protect the same tags with an additional update/deletion ruleset
  without bypasses. Review both. The script checks only the reviewed ID.

Exit status `0` means these visible settings passed inspection. Exit `1`
lists missing, inconsistent or unreadable settings. A 404 can also mean the
account lacks visibility. Check access before recreating resources. Exit `2`
indicates invalid arguments or missing tools.

The check does not fetch the review, authenticate a signature, verify
reviewer privileges or confirm that protected credentials work.
The [release workflow](release.md#protected-publication-gates)
still requires the full evidence and approval process. A successful setup
check never grants release authorization.
