# Check GitHub release setup

Run this before creating a release tag, or after a failure at
`Verify preventive repository release controls`. Use a trusted checkout,
Bash, `jq` and an authenticated GitHub CLI with `gh api --slurp` support.
The current CLI account needs read access to repository administration,
environments, their secret names and their variables.

```bash
make release-setup-check
```

The default repository is `r314tive/postgres-experiment-workbench` on
GitHub.com. To inspect another repository explicitly, use
`./scripts/release_setup_check.sh owner/repository`.

The command issues only GET requests. It uses the current CLI session,
does not run workflows and does not change repository settings. Secret
metadata contains names only. Environment variable values are processed
locally and never printed. Do not pass a publication token or the protected
environment credential as a command argument.

## What to check when it fails

- Both `release-publication` and `release-external-drivers` need required
  reviewers and a selected deployment policy allowing only tags matching
  `v*`. Verify the publication reviewer is an administrator. The drivers
  environment must prevent self-review.
- In `release-publication`, configure `PGWORKBENCH_ADMIN_READ_TOKEN` as a
  dedicated repository-scoped Administration-read secret. The check can
  confirm the name only. The workflow verifies access with that credential.
- Set the six [ruleset review variables](release-evidence.md) in the same
  environment. The check looks for nonempty values, checks the reviewed ID
  and UTC timestamps, and compares the ruleset revision with GitHub.
  Renew the signed bypass review after any ruleset edit.
- The reviewed tag ruleset must be active, include only `refs/tags/v*`,
  have no exclusions and restrict creation, updates and deletion. Immutable
  releases must be enabled.

Exit status `0` means these visible settings passed inspection. Exit `1`
lists missing, inconsistent or unreadable settings. A 404 can also mean the
account lacks visibility. Check access before recreating resources. Exit `2`
indicates invalid arguments or missing tools.

The check does not authenticate a signature, validate the contents of a
review reference, verify reviewer privileges or confirm that protected
credentials work. The [release workflow](release.md#protected-publication-gates)
still requires the full evidence and approval process. A successful setup
check never grants release authorization.
