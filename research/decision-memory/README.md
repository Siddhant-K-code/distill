# Decision memory prototype (synthetic only)

This experiment holds one manually authored repository decision for the
fictional `synthetic-greetings` repository. At effective version 1 the
decision calls for a friendlier greeting. At version 2 an explicitly approved
replacement specifies `Hello`. Effective versions order the decisions; both
refer to the same synthetic change head. These are ordinary revisionable JSON
fixtures, not autonomous extraction, production authorization, or company memory.

## Adapter contract

- The trusted caller supplies a principal, concrete repository/decision
  scope, effective version, action, and synchronous sink. An injected current
  permission function must explicitly allow `build-context` before any
  catalog read or selection. `export-context` requires both permissions.
  Missing policy, an error, or a denial fails closed. Permissions are rechecked
  before loading the producer attestation, opening the packet, opening the
  retained intent, and invoking the sink. Build sinks keep bytes internal;
  an external handoff must go through the export action.
- The loader returns a stable catalog snapshot for the exact requested scope.
  This is a submitted ledger, not a draft inbox: malformed or unapproved
  records, including future versions, cause the catalog to fail closed. Links
  must name another record in the same scope at a strictly earlier effective
  version. Multiple effective records not explicitly superseded are a
  conflict, regardless of order or version; no bytes leave the selector.
- The approval loader supplies a signed statement by `approval_ref`. The
  verifier checks an Ed25519 signature over `decision-memory/demo-approval/v1\n`
  plus the canonical statement JSON. The statement binds the approval
  reference, repository/decision scope, reviewer key fingerprint, exact
  record digest, packet digest, source locator, and change revision. The
  record digest remains SHA-256 of `decision-memory/demo-record/v1\n` plus the
  canonical JSON of the entire record. The verifier looks up the public key
  and exact-scope reviewer allowance in trusted configuration, never in the
  approval itself. The demo signs independently pinned statements in memory
  using a freshly generated key; it does not sign bytes from the proposal or
  packet loader. Owner is metadata, not an approval claim.
- The selected record must also have an explicit fixture admission for its
  scope and approved digest/locator pair. Before reading the packet, the
  verifier requires a detached Ed25519 attestation over
  `decision-memory/demo-packet-origin/v1\n` plus canonical JSON containing the
  packet digest, exact repository, PR, task, base, head, and producer key
  fingerprint. Producer keys and exact repository allowances come from separate
  trusted configuration, not the packet, reviewer, or attestation. Registries
  sharing a key ID or key material fail closed. The demo uses a separate fresh
  in-memory producer key to attest independently pinned digests and target.
  The verifier hashes the exact
  `packet.json` bytes, then checks `review-evidence-packet/v0`, `VALID`, and
  the independently configured repository, PR number, task, base, and head.
  The synthetic change revision must equal `synthetic-` plus that head.
  The fixture accepts only an intent source ID with `/summary` or
  `/criteria/<index>` in canonical spelling. It checks that the packet row
  declares the admitted locator and the synthetic source table binds that ID
  to the retained bytes. The retained intent must match the expected schema
  and target, and the pointer must resolve to the value in the packet row.
  The verifier caps packet reads at 512 KiB and intent reads at 128 KiB. Its
  local test adapter opens only `packet.json` and `sources/intent.txt` from a
  trusted immutable directory; no packet content is used to open a path.
- The sink gets only freshly selected synthetic bytes. A test-only sink stages
  one selected file in a fresh private source root and uses unchanged
  `distill lock`, `distill build`, and `distill verify` commands. On revocation,
  the prototype neither invokes those commands nor opens a previous artifact
  for reuse. Direct Lock commands do not enforce these permissions, and
  previously released bytes cannot be recalled. These synchronous mock
  checks do not guarantee atomic revocation across an external sink.

The verifier implements only the Phase A fields needed for this reference; it
does not re-run the assembler, verify every retained file, or treat coverage
or receipt status as an outcome. The producer signature authenticates the
packet digest and target to a configured demo key, not a real producer identity.
The reviewer signature similarly proves possession of an allowed demo key,
not human intent. Neither signature establishes correctness or replaces
current permission to export. Live use would require real producer and
reviewer identity, independent key provisioning and lifecycle, independently
obtained human approval, and production authorization at build, export,
and downstream artifact reuse.
No persistent trust store, repository access check, policy service, provider,
connector, or ingestion is wired.

## Offline verification

From the Distill repository root, use a supported Go toolchain (tested with
Go 1.26) and a populated Go module cache. Leave `DISTILL_DEMO_PHASE_A_PACKET`
unset to use the checked-in stub; no producer checkout is needed for this run.

```bash
export GOTOOLCHAIN=local GOPROXY=off GOSUMDB=off
go test ./research/decision-memory ./pkg/lock ./pkg/handoff ./cmd -count=1
(
  set -e
  work="$(cd "$(mktemp -d)" && pwd -P)"
  trap 'rm -f "$work/distill"; rmdir "$work"' EXIT
  go build -o "$work/distill" .
  DISTILL_DEMO_BINARY="$work/distill" go test ./research/decision-memory \
    -run '^TestDecisionMemoryLockCLI$' -count=1 -v
)
```

The CLI test verifies both signatures and the retained Lock digest and confirms
that Lock inventoried exactly one selected input. It then checks for zero
further CLI invocations, output, or staging when producer proof is missing
despite valid reviewer approval, and again when both proofs are valid but
export permission is revoked. The previously exported artifact is left intact.

### Smoke test with the Phase A producer

Use the public [`agent-trace` evidence-assembler feature branch](https://github.com/Siddhant-K-code/agent-trace/tree/siddhant-k-code-pr-evidence-assembler)
to generate the synthetic interoperability fixture in a fresh local directory.
Set `DISTILL_DEMO_PHASE_A_PACKET` to the absolute path of the producer's
output directory (the directory containing `packet.json` and `sources/intent.txt`,
not the producer checkout or input directory), then rerun the commands above
from the Distill checkout:

```bash
export DISTILL_DEMO_PHASE_A_PACKET=/absolute/path/to/packet-output
```

The consumer accepts only the independently pinned `packet.json` SHA-256
`92c1e896d9ab6b38831709867bdf87f8c5623fa432b73d8e95e0423039ec3019`.
Its target is `demo/greetings`, PR 7, task `friendlier-label`, base `a` repeated
40 times, head `b` repeated 40 times, and locator `intent#/criteria/0`. Other
producer examples are not interchangeable with this fixture. Distill reads
the producer output without modifying it and stages only the selected
decision record for Lock, never the packet or its retained source.
