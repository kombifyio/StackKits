# advancedcapability

Generated wire contract for `stackkit.advanced-capability/v1` (short-lived,
secret-free capability authorizing one StackKits Advanced operation) and
`stackkit.advanced-trust-bundle/v1` (Owner-imported trust bundle verified
offline).

## Generation

`contract.json` is the only hand-edited source (constants, limits, the operation identifiers, field patterns, document field model in RFC 8785 (JCS)
member order, fixture inputs). `mise run contracts:advancedcapability:generate`
writes:

- `advancedcapability_gen.go`: constants, `Operations`/`IsOperation`,
  `Capability`, `BackupRenewal`, `TransferRetirement`, `TrustBundle`, `TrustBundleKey`, JCS encoders,
  constant/pattern checks;
- `schema.json`: JSON Schema 2020-12 projection;
- `testdata/*.json`: signed conformance capabilities and trust bundles from
  fixed public test seeds, via an encoder independent of the Go one;
- `manifest.json`: generator version, wire version, source and output SHA-256.

`contracts:advancedcapability:verify` (in `check` and `ci:fast`) regenerates in
memory and fails on any difference. `wire.go` holds the hand-written rules:
strict exact-bytes decoding, time and lifetime rules, logical-reference rules,
signing digest `SHA-256(schemaVersion || 0x00 || unsigned JCS)`, signature
checks. The existing conformance capabilities are byte-identical to the Homelab
(`internal/advancedissuer/testdata`) and StackKits
(`internal/advancedcapability/testdata`) vectors.

## Issuer pin

Advanced Mode is Homelab-only. A capability's `issuerId` and every
trust-bundle key's `issuerId` must be `homelab` or `homelab.<suffix>`
(`IssuerClass`, `IsHomelabIssuerID`); `ValidateClaims`, `DecodeCapability`,
`TrustBundle.Validate` and `DecodeTrustBundle` enforce it, so a bundle naming
another issuer is rejected before its digest can be approved. The verifier also
keeps the Owner-approved bundle digest, issuer/key binding, trusted time and
local stack, Owner and operation scope.

## Ownership

In-memory validation and encoding only. Homelab owns key custody, issuance and
trust-binding records; StackKits owns trust import, Owner approval, trusted
time, scope admission and CLI reason codes. Both consume this package.

## Held application transfer retirement

`application-transfer.retire` requires exactly one `transferRetirement` scope
and a lifetime of at most 15 minutes. It cannot share a capability with another
operation or a backup renewal. The scope binds the original snapshot operation,
transfer ID, signed peer outcome digest, source or destination role, and exact
baseline and candidate StackSpec hashes. A consumer reconstructs all fields
from its authenticated local journal and canonical removal candidate before
committing under the existing snapshot lease. The grant permits no runtime
activation, restart, volume deletion or provider operation. Older consumers
reject the new operation; existing conformance bytes remain unchanged.

## Scoped application release update

`application-release.update` requires exactly one `applicationRelease` scope
and a lifetime of at most 15 minutes. It cannot share a capability with another
operation, a transfer scope or a backup renewal. The scope binds the catalog
use case (`useCaseRef`), the exact release tag (`targetRelease`), its manifest
digest (`targetDigest`) and the tested or untested release kind
(`releaseKind`). A managed node reconstructs those fields from its own
`stackkit use-cases upgrade` command and its catalog before it stops the
application. The grant permits that one release override and the automatic
rollback of the same operation.

The catalog dispatch ID `application-release.update.automatic` uses that same
signed operation. Only the issuer may supply `executeBefore` and
`expectedOldPlatformManifestDigest`. The automatic command requires both,
an exact tested target and no `testFault`. The node refuses the change at
or after the earlier of the signed deadline and capability expiry, or if the
installed platform manifest is unknown or differs. A manual command requires
both policy fields to be absent. A partial pair authorizes neither mode.
Dispatchers must require the automatic entry in the installed catalog before
using this mode. Support for the two wire fields alone is insufficient.

The optional `componentRef` member turns the same operation into a move of one
companion database or cache of the application: `targetRelease` and
`targetDigest` then name that component's image and the entry image stays as it
is. The value is the component's ID in the application's catalog module. The
node reconstructs it from `--component`, so a capability with the member never
authorizes an application update and one without it never moves a database. The
catalog lists no tested database release, so `releaseKind` is always
`untested`. The member cannot be combined with the two automatic policy fields.
The catalog dispatch ID is `application-release.database-move`; dispatchers
must require that entry in the installed catalog. A consumer that predates the
member rejects the capability as an unknown member before anything stops.
Capabilities without it keep their bytes.

The optional `testFault` member (`{"stage": "verify" | "rollback"}`) is for
fixture journeys only: Homelab adds it only for a test identity in a test
tenant. It is not part of the locally reconstructed scope; the node reads it
from the verified grant, runs the real update and then fails it at the named
stage (`verify`: after the live verify passed, so the automatic rollback runs;
`rollback`: after that rollback restored the prior data and before the prior
release is applied, so the node reports `rollback_failed`). A consumer that
predates the member rejects such a capability as an unknown member, so the
update is refused before anything stops. Capabilities without it keep their
bytes. The fault applies only to an uninterrupted `--apply`: a run that stops
after its checkpoint completed is not resumed by `--operation-id` (which resumes
only an unfinished checkpoint), and a node whose release record carries
`managed.testFault` must not go back to a CLI that predates it, because that
CLI cannot read its release records. Both are lab-node constraints.
