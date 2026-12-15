# Remote release-record observations

The `evidence object` commands close one narrow gap: obtaining the exact bytes
referenced by an already attached release gate and independently checking their
typed meaning against the retained index. They are M1.5a, not full external
evidence authentication. They are available in the current source candidate;
do not assume an older published binary includes them.

## Capture and verify

First attach a downloaded typed record using the existing
[`evidence gate attach`](release-evidence.md) command. Its durable URI must
serve the exact attached bytes directly over HTTPS. Then:

```bash
pgworkbench evidence object capture --json \
  --index evidence/index-r1.json \
  --gate draft_external_drivers \
  --allow-origin https://evidence.example.org \
  --output evidence/drivers-observation.json

pgworkbench evidence object verify --json evidence/drivers-observation.json
```

The domain above is an example, not a configured service. Substitute an origin
you intend to contact. `capture` takes the object URL and expected digest from
the attached gate; it has no local record input or digest/status override. It
performs one bounded GET, verifies the exact bytes against the attached digest,
and replays the existing typed adapter. Candidate, gate, outcome, capture time,
workflow identity, adapter and pilot subject must agree. An authenticated TLS
connection verifies the serving origin, not the author named inside its JSON.

The source index is read-only and is never upgraded or rewritten. All thirteen
typed readiness gates can be observed, including a well-formed failed review
or pilot. Open/untyped gates, legacy indexes and preventive-control attachments
are not supported by this command. An authoring record's nested bundle and
maintainer verification, administrator signoff, provider artifact and other
nested references are not fetched or authenticated.

The output parent must exist; the output itself must not. Publication uses a
pinned directory and exclusive creation after byte and semantic verification.
Existing destinations are never replaced. An error after publication reports
`committed-unconfirmed` with the requested path and expected digest: inspect
that exact destination instead of blindly retrying or deleting it.

## Transport policy

The explicit allow-origin is one canonical `https://lowercase.dotted.hostname`
with implicit port 443 and no slash. Object paths use unreserved ASCII path
characters and `/`, without empty or dot segments. Explicit ports, query
strings (including presigned URLs), userinfo, fragments, percent escapes,
redirects and trailing slashes are rejected. No cookies, authentication headers,
environment proxy, response decompression or downloaded code is used.

DNS resolves an absolute hostname once per connection. Every answer must pass
the conservative public-address policy before any is dialed; connections then
use those exact IP addresses with the original TLS hostname and normal system
trust roots. Private, loopback, link-local, mapped, transition and special-use
addresses are rejected. This intentionally does not support internal evidence
services, arbitrary authenticated stores, or custom trust bypasses.

Limits are 20 seconds overall, 5 seconds for DNS/connect, TLS handshake and
response headers, 16 KiB of headers, and 64 KiB of record bytes. Only a complete
HTTP 200 response with an identity representation is accepted. Network errors
return no partial bytes or remote-body diagnostics. A local fixture suite checks
these paths without contacting external evidence services.

## Portable single-file contract

[`pgworkbench.release-remote-object/v1`](../schemas/release-remote-object.schema.json)
contains the exact index and fetched record as canonical standard base64,
their byte lengths and SHA-256 digests, selected gate, observation time and
source. The index is bounded to 2 MiB; the entire observation to 3 MiB. Base64
is a byte-preservation encoding, not encryption or a privacy filter: the file
contains everything in the original record and index. Review them before
sharing.

`verify` needs only this regular, single-link, mode-0644 file. It works with an
empty PATH outside the repository, makes no network request, and recomputes
digests, typed semantics and the index's decision from retained bytes. It rejects
unknown/missing/null/duplicate fields, altered bytes, transplanted records,
noncanonical encodings and unsupported assurance values. Moving the file does
not change its meaning; preserve its mode when copying.

It does **not** verify the index's whole revision chain. Use the separate
`evidence bundle` commands for that local lineage contract.

For a joint offline replay of the complete index chain and all directly
attached original gate/control records, use
[`evidence records verify`](release-record-closure.md). It consumes the
original JSON records, not observation envelopes, and makes no network request
or authenticity claim.

## What remains unproven

Only a successful live `capture` result reports `remote_bytes_checked=true`.
Offline `verify` reports `scope=offline-bytes-and-record-semantics` and
`remote_rechecked=false`. The saved observation is unsigned: someone can
recreate an internally consistent observation or edit its claimed time. An
offline verifier cannot prove that its HTTP request ever happened. A digest
detects change only relative to an independently retained expected identity.

Both paths always retain:

- `producer_authenticity=unverified`;
- `remote_retention=unverified`;
- `nested_evidence=not-fetched`;
- `authorization_eligible=false`.

Existing release-index v3 assurance and effective `NO-GO` do not change. Full
M1.5 still requires a chosen producer trust policy, an independently verified
storage/version/retention policy, authenticated nested dependencies and explicit
freshness/revocation rules. Real protected approvals, publication, administrator
review and external pilots cannot be manufactured by local tests.
