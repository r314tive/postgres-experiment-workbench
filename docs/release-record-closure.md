# Verify the original release records together

Use this offline check when reviewing a release evidence bundle and the original
typed JSON records attached to its index chain:

```bash
pgworkbench evidence records verify --json \
  --archive transfer/release-evidence.tar.gz \
  --records-dir transfer/records
```

Use exactly one input: `--archive` for direct verification, or
`--bundle transfer/pgworkbench-release-evidence` for an already extracted
directory. Both modes require a separate directory with the original records.
In archive mode the JSON identifies the input in `archive` rather than
returning a disposable extraction path.

The command is available in the current source candidate; an older published
binary may not include it. No Go toolchain, repository, PostgreSQL runtime or
network connection is needed by the built binary.

## What this adds

The existing [release evidence bundle](release-evidence.md#closed-evidence-bundle-contract)
verifies the exact index bytes, inventory, revision lineage and recorded
outcomes. It deliberately does not include the original attached records.
Verifying a [remote observation](release-remote-evidence.md) checks one retained
gate record against one retained index, not that index's complete lineage.

`evidence records verify` joins the first contract with all directly attached
original records. For every revision after initialization it:

1. Finds the exact record digest referenced by that transition.
2. Repeats the typed gate or preventive-control adapter against the **previous**
   index, including dependencies already attached at that point.
3. Derives the next index, including its outcome, metadata and predecessor
   digest, and compares its canonical bytes with the retained successor.

All thirteen readiness gates and the three atomic preventive controls are
covered. The check rejects a chain whose internally consistent metadata does
not agree with its original records, even if its inventory hashes were
recomputed. It does not replace the existing bundle verifier: both checks must
pass.

## Retain originals when attaching records

Keep one candidate's original records in a separate directory from the index
chain. For example:

```text
candidate/
  indexes/
    index-r0.json
    index-r1.json
    ...
  records/
    source-compatibility.json
    aggregate-1.json
    aggregate-2.json
    preventive-controls.json
    pilot-a.json
    pilot-b.json
    ...
```

After the usual candidate initialization, attach using the original file:

```bash
pgworkbench evidence gate attach \
  --index candidate/indexes/index-r0.json \
  --gate source_compatibility \
  --evidence-file candidate/records/source-compatibility.json \
  --evidence-ref urn:example:source-compatibility \
  --output candidate/indexes/index-r1.json
```

The URI is illustrative. Use the actual durable reference selected for your
candidate; this command does not establish that its object is durably retained.
Continue the normal attachments, retaining the exact input bytes. Do not
reformat JSON, remove trailing whitespace or recreate a record from its index
metadata: the attached digest identifies the entire original byte sequence.

The record directory is a candidate-specific closed set, not a general download
directory. It must contain:

- Exactly one file for each distinct digest directly attached anywhere in the
  selected chain. Missing, unrelated and duplicate files fail verification.
- Only regular, single-link files with mode `0644`; no subdirectories, symbolic
  links, hardlinks, sockets or pipes.
- Basenames of at most 128 ASCII bytes, starting with a letter or digit,
  containing only letters, digits, `.`, `_` or `-`, and ending in `.json`.
- At most 14 files, each at most 64 KiB, with valid supported typed JSON.

Names do not determine which gate a file belongs to: its exact digest and typed
contents do. One preventive-control record serves all three control paths.
Current pilots require two v1 starter records attached with the
[`pilot/v2` adapter](release-evidence.md#adoption-and-review-boundaries)
and a separate v2 review record. Replaying a historical `pilot/v1`
attachment checks its bytes but does not award a current starter pass.
Only historical chains can reuse one starter record for authoring; in that
case retain it once, not once per attachment. A second byte-identical copy is an
error even under a different filename. Preserve file modes during transfer.

Keep observations, logs, manifests, checksums and reports outside this directory.
The inputs here are the original typed gate/control JSON, not the outer
`release-remote-object/v1` observation. References nested inside those records
are not part of this direct-record closure.

## Transfer and verify

Create the usual v1 bundle from the selected head, with output outside its
source index directory:

```bash
pgworkbench evidence bundle create \
  candidate/indexes/index-r1.json candidate/index-chain.tar.gz
```

Use your actual final revision instead of `index-r1.json`. Transfer that archive
and the matching `records` directory. The archive format is unchanged: adding
records inside its extracted root violates its closed inventory. The verifier
does not extract archives. Extract only an archive you trust enough to unpack,
into a fresh directory with modes preserved, as described in the bundle guide.
Then run the command at the top of this page against the two relocated inputs.

There is no output-file flag. The command is read-only and prints either text
or JSON; neither input is rewritten, repaired, fetched or executed. Redirect a
report only to a separate location if needed. The verifier checks pinned byte
snapshots and reconfirms names, inodes, modes and directory identities; it does
not lock the filesystem or establish a globally latest release index.

## Interpret the result

Exit zero means the supplied bundle is valid and the complete set of its
directly attached records reproduced every transition. JSON reports
`valid=true`, `direct_record_closure=true`, candidate/head identity under
`bundle`, and each record's digest, size and replayed revision/target/adapter.
The selected head's readiness outcome remains under `bundle.index_verification`.
Missing, extra, modified or semantically contradictory inputs return nonzero.

A correctly recorded failed pilot or review can pass this integrity check while
the candidate remains failed. An initialization-only bundle plus an empty record
directory also has complete direct-record closure: nothing has been attached
yet, and every readiness gate remains open. Neither case is release readiness.

Every successful result retains:

- `scope=offline-direct-record-closure` and `remote_rechecked=false`;
- producer authenticity and remote retention `unverified`;
- nested evidence `not-fetched`;
- `authorization_eligible=false`, with the existing effective `NO-GO`.

Locally consistent records can still be fabricated. This check does not verify
signatures, administrator identity, actual workflow execution, pilot independence,
remote retention, nested bundles or the truth of timestamp claims. An expected
digest is meaningful only when its identity is independently retained or trusted.
Review original records for sensitive content before sharing; this verifier is
not a privacy filter.

Full external-evidence authentication, exact-candidate Linux qualification,
protected publication and real external adoption remain separate requirements.
