# Smart Home sign-in

Implementation status: source and deterministic authentication boundaries are
implemented. Real Home Assistant startup, browser/native-client sign-in, private
CA trust and restore qualification remain pending.

Smart Home keeps Home Assistant 2026.9.4 and packages `auth_oidc` 1.2.1 with the
reviewed StackKits owner-binding patch. The extension, private dependencies and
patch are pinned in CUE and embedded in the CLI; apply performs no extension
network fetch or Python package installation. See the
[artifact provenance and licenses](../internal/hassoidc/README.md).

Apply creates `stackkit-smart-home` as a public PKCE client restricted to the
owners, admins and household Pocket ID groups, with the exact HTTPS callback
`/auth/oidc/callback` on the Smart Home origin. It issues no client secret. The
component trusts the governed public/private CA bundle and retains TLS and issuer
validation. TinyAuth's existing route admission remains in force.

Apply, change-set apply and Advanced reconcile automatically run the admitted
Go owner setup for selected Smart Home workloads. A fresh owner uses the signed
Pocket ID owner identity and a generated recovery password held only in
`.stackkit/setup/home-assistant-owner.json` (owner-only permissions). Existing
custody is reused on retry. Setup verifies a new Plan's identity configuration
even if an older Plan previously completed setup. It never regenerates missing
credentials for an owner with completed setup history.

Repair an interrupted setup with the same custodied credentials:

```sh
stackkit setup smart-home --owner-approve --complete-onboarding
```

For an existing installation without custodied credentials, privately restore
the actual local owner credentials to that file before retrying; setup cannot
recover or reset an unknown password or bypass MFA. The private JSON supplies `username`, `password`, `displayName`, and optionally
`language`. Go authenticates the existing HA owner or completes the existing
onboarding path, reads back owner and administrator status, and then binds the
signed Pocket ID issuer/subject to that same owner through the packaged endpoint.
Only that authenticated HA owner may create this exact binding; conflicts fail
without moving credentials or changing an account's owner flag. Repeating setup
preserves the existing binding, password, user ID and configuration. Temporary
setup sessions are revoked by the existing cleanup path. Automatic setup finishes
HA's remaining onboarding markers using its current core settings and analytics
preferences. It does not opt in to telemetry, change location or add owner-chosen
devices; those remain editable in HA. Its pinned core-config endpoint may start
HA's normal default integration flows. Manual setup without
`--complete-onboarding` retains its owner-verification-only behavior.

OIDC cannot create accounts before the verified owner binding exists. The
extension uses the immutable issuer/subject identity, with automatic username
linking disabled. The owner already belongs to Pocket ID's `admins` group;
`admins` receive HA's administrator group, and `household` receive ordinary user
access. Existing non-owner OIDC users' groups converge on each verified login,
so an administrator demoted to household loses HA administrator privileges.
Neither setup nor sign-in changes HA's `is_owner` flag or local credentials.

Existing `configuration.yaml` files are preserved. If a pre-existing or custom
file does not enable `auth_oidc: !include stackkit-oidc.yaml`, setup reports the
missing component and stops. Retain the existing configuration, enable that
include and restart HA before retrying; setup does not overwrite unrelated YAML.

Local Home Assistant login remains available. The welcome screen does not force
an OIDC redirect. Existing household local accounts are preserved; no username
heuristic silently links them. The upstream authenticated account-link flow can
attach an OIDC identity to a previously existing non-owner account. A changed
issuer changes upstream's subject hash and needs an explicit migration; setup
refuses an ambiguous pre-existing owner OIDC binding.

An IdP membership change alone does not immediately revoke existing HA sessions.
Role convergence happens on the next verified OIDC login; use HA session revocation
when immediate removal is required. Browser SSO does not prove mobile, device or
native-client compatibility through TinyAuth.

Before claiming runtime support, qualify fresh and existing-owner setup, interrupted
setup/retry, exact callback and PKCE exchange, private-CA trust, owner identity
retention, ordinary household access, demotion, unauthorized/conflicting binding
denials, app-local recovery login, and backup/restore of the persistent HA config.
Capture user IDs, policy outcomes and digests without logging credentials/tokens.

## Node-owned agent connector credential

For the admitted native Standard Mode Home Assistant workload, the existing
private owner setup JSON can also contain an explicit `connector` object with
`action` (`ensure` or `revoke`) and `binding`:
`resourceId`, `containerId` (64 lowercase hexadecimal characters), `imageDigest`,
`serviceRevision` (positive), and `node` (`siteRef`, `nodeRef`,
`executionChannelRef`). Keep the existing username/password/display-name/language
fields and private file permissions. No URL, token or workspace override is
accepted. Run the existing owner-approved `stackkit setup smart-home` action;
an owner-approved Apply also processes this explicit selection even when the
owner setup has already succeeded. Omitting `connector` preserves ordinary
setup behavior. Reading status never enrolls a credential.

The CLI narrows the current signed Apply to the local workload bundle, verifies
the requested image and node against that source and Owner custody, and reads
the exact container through the existing persisted-Compose/Docker custody
observer before issuance and after result readback. `setup --json` and signed
setup lifecycle projection retain `homeAssistantConnector.issuer` and
`verifiedLocalDeployment` (node, instance, container, image). Only the latter
are independently verified local deployment facts. `issuer.requestedBinding`
keeps `resourceId` and `serviceRevision` as caller-selected external correlation;
it does not prove a Homelab inventory revision. A changed or missing container
withholds a verified result and never authorizes silent replacement enrollment.
External/imported Home Assistant instances have no native workload bundle and
cannot enter this bootstrap path; their preservation-first adoption is unchanged.

The local HTTP/WebSocket source fixture uses generated pinned workload source,
synthetic daemon observations and real signed node/lifecycle custody. It proves
binding denial, enrollment replay/revoke and secret-free receipt projection;
it does not qualify a deployed Docker installation or native MCP tools.
StackKits pins 2026.9.4, the release the separately reviewed native MCP
adapter fixture admits; the pin alone qualifies nothing. Gateway connection
eligibility, equipment assignment, Homelab handoff and actual agent use remain
unavailable until those joins, a released runtime receipt and the current-pin
customer journey are qualified.

### Metadata carrier and signed receipt reconciliation

An orchestrator can select the same local setup with a separate private,
workspace-relative metadata document (at most 64 KiB), without editing the
owner credential file:

```json
{
  "schemaVersion": "stackkit.home-assistant-connector-request/v1",
  "connector": {
    "action": "ensure",
    "binding": {
      "resourceId": "owned-service-reference",
      "containerId": "<current full 64-character container identity>",
      "imageDigest": "sha256:<current immutable image digest>",
      "serviceRevision": 7,
      "node": {
        "siteRef": "<owned site>",
        "nodeRef": "<owned node>",
        "executionChannelRef": "<local owner channel>"
      }
    }
  }
}
```

Use `stackkit setup connector --workload smart-home --request-file <relative-file>
--operation-id <stable-id> --owner-approve --json`. The request contains no
workspace, URL, token, credential file override or account fields. The existing
private owner credential document must omit its own `connector` selection when
using this separate carrier. The node reads its existing owner credentials;
this path never rewrites them or bootstraps an imported application.

The admitted native bundle must declare its secure Pocket ID callback route.
The source fixture uses current v2alpha2 authoring with catalog defaults and
the declared HTTPS route. A compatibility bundle without that route remains
unavailable and reports its admission error; this carrier does not infer or
weaken the route contract.

The command-result data uses `stackkit.home-assistant-connector-result/v1`:
`signatureVerified`, `receiptBase64`, `receiptDigest` and
`currentLocalDeployment`. Base64 retains the exact canonical bytes of the
already signed immutable setup receipt, including the outer lifecycle
signature covering the local deployment facts. Consumers must decode and
verify those bytes and match the authenticated pinned-CLI result to their
current service authority; an inner issuer signature alone does not prove the
local deployment. External resource/revision correlation is still not a
Homelab inventory attestation.

If the command acknowledgement is lost, use the same request and operation
with `--verify-only` instead of `--owner-approve`. Verification does not issue,
revoke, initialize or reconfigure the application. It checks current signed
Apply, node/source/container identity, the signed receipt and encrypted local
credential state; active credentials also undergo the existing native owner
and version read. A changed request conflicts with the retained operation
intent. A completed operation cannot be submitted as another mutation. A
missing/nonterminal receipt, changed deployment, expired active credential or
older active receipt after revocation fails closed. Do not retry uncertain
issuance under a new operation identity. A new explicit revoke request uses
`action: revoke` and a new stable operation ID, retaining its own signed
receipt. Revoked verification reports retained node revocation; it does not
claim independent MCP reachability or current tool qualification.

The release catalog exposes `application.connector` and
`application.connector.verify` with fixed argv and the request/result schemas.
These local lifecycle operations can be dispatched within an existing
Homelab Advanced deployment once the normally published pinned release and
its capability have been admitted; they do not introduce a standalone Advanced
executor. Current source qualification does not activate a Gateway grant or
agent equipment.

## Home graph sync

`stackkit setup home-graph --workload smart-home --request-file <relative-file>
--operation-id <connector-operation-id> --graph-file <relative-file> --json`
projects the household home graph (`kombify.home_graph.v1`) onto the exact local
Home Assistant. It runs under the same authority as `setup connector
--verify-only` (signed Apply, retained receipt, independently observed
container, node custody) and opens the node's connector credential only
inside the command; the credential never reaches the request, the result or a
log. `--request-file` is the connector `ensure` request, `--graph-file` a
`stackkit.home-graph-sync-request/v1` document of at most 512 KiB: the graph and
an optional `restore` list (at most 256 `kind`, `kombifyId`, `field` items)
naming drifted fields whose kombify value overwrites Home Assistant in this
run.

With `leading_system: kombify` the command plans the floors, areas (labelled
`kombify`) and device placement, applies them and keeps the kombify-to-Home
Assistant id mapping on the node in `.stackkit/home-graph/home-graph-mapping.json`
(mode 0600, written atomically). A field that changed in Home Assistant since
the last sync is reported as drift and left alone unless it is in `restore`.
Nothing is ever deleted in Home Assistant. With `leading_system:
home_assistant` the command forwards changed kombify fields only when HA still
holds their last mirrored values, then returns the HA graph in `graph`. Concurrent
HA changes win in the mirror. A populated, unadopted registry requires the adoption
plan before any ordinary synchronization.

The command-result data uses `stackkit.home-graph-sync-result/v1`: `revision`,
`leadingSystem`, `status` (`applied` or `observed`), `operations`, `links`,
`drift`, a bounded `inventory` of floors and areas with a count of unmapped
devices, a nullable `graph` (the HA-leading mirror), and `syncedAt`. Failures carry the stable reason codes
`home_graph_connector_unavailable`, `home_graph_request_invalid` and
`home_graph_apply_failed` and `home_graph_adoption_pending`. The release catalog exposes the operation as
`application.home-graph.sync`.

### Adopting an existing Home Assistant and changing the leading system

`stackkit setup home-graph-adopt --workload smart-home --request-file
<relative-file> --operation-id <connector-operation-id> --adoption-file
<relative-file> --json` adopts a Home Assistant that already has floors, areas
and devices, and runs the same plan when the leading system changes later or a
second Home Assistant is connected. It runs under the same authority and
credential handling as `setup home-graph`. `--adoption-file` is a
`stackkit.home-graph-adoption-request/v1` document of at most 512 KiB: `mode`,
the graph (its `leading_system` is the system the person chose; kombify is
preselected) and, for an apply, the confirmed `planDigest` with `decisions`
(`conflictId`, `side`) or `decideAll` (one side for all).

- `mode: inventory` reads the registries and writes nothing to Home Assistant.
  Floors and rooms match by stored link, external reference, then name and
  alias; devices match by their Home Assistant device id. The result lists the
  matched objects, the objects only one side has and the conflicts
  (`room_floor_mismatch`, `device_room_mismatch`, `name_collision`, and on a
  leader change `deleted_on_one_side`) with both sides' values, and the
  `planDigest`. On a Home Assistant kombify never wrote to, the node records the
  adoption as pending: every `setup home-graph` run then fails with
  `home_graph_adoption_pending` until the plan is confirmed, so the existing
  installation stays observed.
- `mode: apply` plans again and refuses with `home_graph_adoption_stale` when
  the plan differs from the confirmed digest, and with
  `home_graph_request_invalid` when a conflict has no decision. It then writes
  the Home Assistant registry backup
  (`.stackkit/home-graph/backups/ha-registry-<time>-<pid>.json`,
  `kombify.home_graph.ha_registry_backup.v1`, mode 0600) before any write, and
  fails with `home_graph_backup_failed` without changing anything when it
  cannot. It applies the resolved projection so confirmed conflict values
  converge, then mirrors the selected leader (status `applied` for kombify or
  `mirrored` for Home Assistant). The result carries the merged
  graph Cloud stores as the next revision, the links, the drift and the backup.
  The node records the confirmed leading system; a `setup home-graph` run with
  another leading system fails with `home_graph_adoption_pending`, so a leader
  change goes through the same plan. Nothing is deleted in Home Assistant.

The command-result data uses `stackkit.home-graph-adoption-result/v1`.

The release catalog exposes `application.home-graph.adopt`. Homelab serves
`POST /api/v1/internal/household/home-graph/adoption` with `owner_subject`,
`space_id`, optional `service_id` and the adoption `request`; `GET` with the
owner, space and returned `job_id` reads the plan or apply result. Both calls
require the `household:home_graph` scope on behalf of the owner. Jobs retain the
request and return the validated result; Cloud commits the merged graph with a
revision check, preserving its device roles, identities and assignments. A
second Home Assistant can be selected only from that owner's active smart-home
connectors. The pinned released catalog must advertise the operation before
Homelab admits it.


The local `appsetup.BootstrapHomeAssistantOwner` API accepts an optional
`HomeAssistantOwnerRequest.Connector`. Ordinary owner/OIDC setup does not issue
an agent credential. An authorized local caller explicitly selects `ensure`
or `revoke` and the requested resource/container/image/service-revision tuple
and established local node binding; nobody chooses a lifetime. The API admits only
the existing StackKits HA pin, currently 2026.9.4; this is credential setup
compatibility, **not qualification of that release's native MCP tools**.

The issuer uses the pinned upstream authenticated WebSocket commands
`auth/long_lived_access_token`, `auth/refresh_tokens`, and
`auth/delete_refresh_token`. A long-lived token carries the authenticated
user's authority; it is not a scoped read-only key. The existing native local
relay and current Gateway read/write lease remain the use-policy boundary.
The upstream implementation is
[HA 2026.9.4 auth](https://github.com/home-assistant/core/blob/2026.9.4/homeassistant/components/auth/__init__.py).

**Rotating credential bound to the Guard identity** (homelab identity target
§10). The connector credential is no 30-day bearer: every token lives seven
days and is replaced at half-life. Rotation runs under the lifecycle lock
whenever the credential is ensured or opened (`WithHomeAssistantConnectorCredential`,
which `setup connector --verify-only` also calls): a new token is issued under
a durable intent (the record's `next` generation), found by its client name
and creation time, verified with an owner/admin readback, stored as current,
and only then is the old token deleted (the record's `retired` generation
until deletion is confirmed). An interrupted rotation's token is deleted on
the next call, never used and never issued again under the same name. The
record (schema `stackkit.home-assistant-connector/v2`) binds the Guard
identity the node reads from its own Guard enrollment
(`/etc/homelab/agent-enrollment.json`: `guard:<server>/<worker>`), never
from a request; `ensure` and opening the credential refuse on a node without a
Guard enrollment or under another Guard identity
(`home_assistant_connector_guard_changed`), while `revoke` still works. The
signed receipt carries `guardIdentity` and the expiry of the generation of
setup; `stackkit.home-assistant-connector-result/v1` adds `currentIssuer`,
Owner-signed issuer evidence of the generation the node holds now (Homelab
takes the current expiry from it only when owner, user, version, binding,
Guard identity and secret reference equal the receipt's). Verification
(`--verify-only`) rotates too and is the periodic driver of the rotation: it issues no first credential, revokes nothing and changes
no binding, owner or state, and its read-only HTTP session means no Compose
identity mutation of the application. A record of the retired v1 schema
(caller-chosen lifespan of up to 365 days) is opened only by `revoke`, which
deletes its token and keeps a v2 tombstone; `ensure` and verification refuse
it with `home_assistant_connector_legacy_record`. When the current token has
disappeared, the whole record is revoked, its pending and retired tokens
included.

**Handover to kombify-connect on the same node.** The connector credential
is issued for the kombify host connector (kombify-connect) that runs on this
node and relays Home Assistant to kombify: the native MCP relay, smart-home
state and commands, media, and the dashboard camera picture it serves on the
home network. The credential is born in node custody, so it needs no Wallet
host delivery (that path brings a secret from the Wallet to a node) and never
leaves the node. The node hands the current generation to kombify-connect in
`/var/lib/stackkit/handover/kombify-connect/home-assistant.json` (Linux only;
file 0600, directory 0700, written under a temporary name and renamed, every
name resolved inside the directory so a symlink cannot redirect it;
`internal/hostcustody/handover.go`):

```json
{"schema":"stackkit.home-assistant-connector-handover/v1","ref":"secret:local/home-assistant-connector/<id>","origin":"http://127.0.0.1:<port>","token":"<credential>","expiresAt":"<RFC 3339>"}
```

It is written when the first credential is active, replaced after every
rotation before the retired token is deleted, and written again whenever the
active credential is ensured or opened (`setup connector --verify-only`, the
home graph commands), which repairs a removed file. `revoke` removes it before
the tokens are deleted, but only while it holds that connector's credential
(`ref`). The handover is best effort: a node that cannot write it (not root)
keeps custody, receipts and results unchanged, and kombify-connect keeps the
owner-written file it falls back to. No receipt, result, log or command
carries the token, and the signed receipts do not mention the handover.
kombify-connect reads the file by default (`--home-assistant-handover-file`
names another path) and uses it only while it is a private regular file of
this schema with a loopback or private origin and an unexpired `expiresAt`.
The file holds the token in plaintext for the node's root user, the same
user that can open the encrypted custody with the node's Owner key; keep
`/var/lib/stackkit/handover` out of copies that leave the node.

Credential lifecycle uses the existing `secret://` local issued-secret store.
The additive encrypted record kind uses the established Owner key, a distinct
owner/node/reference wrapping context, and existing age encryption. Legacy
issued records remain readable; a consumer requiring encrypted custody rejects
a legacy record. There is no Wallet replica, new master key, or backup-key reuse.
Local owner files and recovery remain the existing node custody authority.

A cross-process node lock serializes enrollment and use. An encrypted, synced
intent precedes token creation. Restart verifies the retained token and reuses
it. An uncertain issuance never creates another token: the next invocation
reconciles its unique random client name and creation time against the current
owner's token list, deletes only that exact credential, and retains a revoked
tombstone. Ambiguous identities fail closed. Explicit revoke verifies removal;
restart cannot silently re-enroll. Temporary owner sessions are revoked on
success and failure, including uncertain issuance. A filesystem that cannot
confirm durable encrypted intent installation cannot dispatch issuance.

`HomeAssistantConnectorEvidence` contains no token or endpoint. Its Owner
signature covers JSON with the `Signature` field set to its zero value. It
reports the HA owner/version observed and the **requested** container binding;
this setup API does not observe Docker and must not promote that tuple to a
verified installation. The downstream deployment owner must freshly verify
the container identity/revision before projecting a Gateway connection.
`WithHomeAssistantConnectorCredential` supplies an active credential to a
local callback only, under the same lock and after current authenticated HA
owner/version readback. The caller still owes current relay admission.

Production deployment-to-node handoff, automatic Gateway connection creation,
agent equipment and local relay consumption remain separate integration work.
No plaintext credential may enter Homelab, Gateway, UI, logs, or receipts.
