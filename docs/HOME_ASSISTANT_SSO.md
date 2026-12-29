# Smart Home sign-in

Implementation status: source and deterministic authentication boundaries are
implemented. Historical guest runs passed native startup/backup/restore at
`v0.39.7` (`rq02lz6q8s`) and candidate OIDC/restore (`0d0wngrtrc`), while
current-release standalone restore, browser/native-client sign-in and private
CA trust qualification remain pending.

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

The phone apps sign in under a personal host name with the code of the
extension's device sign-in; the callback stays the one above. The patch
(`stackkit-owner-binding-v2`) draws those codes securely and without repeats,
limits open sign-ins and drops ended ones, for the normal sign-in as well: at
most 200 are open there at a time. Under a personal host name it accepts only
tokens, sign-ins and webhook addresses of the person the name belongs to. An
account must be linked to that person's passkey sign-in for that, so a local
account nobody linked works at the normal address only. See
`IDENTITY-STACKKITS.md` "Personal app host".

Before claiming runtime support, qualify fresh and existing-owner setup, interrupted
setup/retry, exact callback and PKCE exchange, private-CA trust, owner identity
retention, ordinary household access, demotion, unauthorized/conflicting binding
denials, app-local recovery login, and backup/restore of the persistent HA config.
Capture user IDs, policy outcomes and digests without logging credentials/tokens.

## Connect a managed Home Assistant

In Homelab, open the service, select **Settings**, and find **Local
connection** on the installed Home Assistant component. Review **Connect
to kombify**. No second password, key or URL is needed. The review covers
two effects.

- This server stores and rotates a key with full Home Assistant owner
  rights. Previously enabled Smart Home and Media features can use it
  under their existing access rules.
- If MCP Server is absent, the first enrollment asks Home Assistant to
  add its native integration with Assist. Existing entries and device
  exposure choices are left alone. Check the devices exposed to Assist in
  Home Assistant. The local key can be active even if MCP setup needs work.

In Studio select the offered home, approve read access, then select and
approve each agent separately. A managed connection can read the exposed
device states. Light control requires a separate dedicated connection.
The local setup never grants an agent access.

Choose **Disconnect** in the same service row to retire the local key.
This ends use through that link and preserves the server pairing, Home
Assistant data, MCP Server settings and other credentials. To remove an
agent only, remove its assignment in Studio. Revoking the Studio connection
also leaves the local installation intact.

### When the action is unavailable

- Homelab requires a managed StackKits Compose component, current Guard
  inventory and a host-key-bound worker for this server. The application
  wrapper, external Home Assistant and unmeasured components cannot
  authorize the action. The service must be unlocked.
- Both the pinned release catalog and the Guard must support the reviewed
  connector change. The catalog advertises the optional
  `--enable-assist-if-missing` argument. A source build or an older pin
  cannot establish that support on a customer node.
- The current service, inventory revision, immutable image, container,
  server and worker identity are checked again at approval and dispatch.
  Refresh and review a changed source. An approved change is never applied
  automatically to a different source.
- On a container replacement for the same service Homelab keeps a retirement
  marker, removes the earlier availability claim and offers only withdrawal.
  The node verifies the same Home Assistant owner and deletes only the
  recorded generations. A different user or an empty home cannot inherit
  the key. After confirmed withdrawal, connecting again creates a distinct
  enrollment and requires fresh Studio consent.
- An unconfirmed change stays pending. Check its status without submitting
  another change. Guard reconciles the original operation by verification.
  Only a verified outcome or a recorded refusal before dispatch can release
  that operation. Missing evidence can require operator investigation.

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

The isolated fixtures use local HTTP and WebSocket responses, temporary
node custody and synthetic Linux runtime observations. They exercise key
issuance, rotation, withdrawal and fresh enrollment. Qualification on a
released Guard, a live container and an actual agent remains separate.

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

The approved command uses `stackkit setup connector --workload smart-home
--request-file <relative-file> --operation-id <stable-id> --owner-approve
--json`. A connector-only change uses the already initialized owner's
account. It never completes onboarding, changes OIDC or configures MQTT.
The private owner document must omit its own `connector` selection when
using this separate carrier.

Homelab supplies `expectedGuard` from the registered server and worker on
ensure. It also sets `enableAssistIfMissing` to true and selects the
matching CLI argument for the reviewed enrollment. Neither option comes
from a free-form endpoint or key. A verification keeps the original
request and omits the Assist argument. Revoke omits both options.
On split hosts the Guard executor
matches its locally pinned server and worker to the signed command.

The [pinned MCP Server flow](https://github.com/home-assistant/core/blob/2026.9.4/homeassistant/components/mcp_server/config_flow.py)
must offer Assist. The node only submits the recognized form after a
second check for concurrent setup. It records `created` after readback,
`present` for an existing loaded entry, or `setup_required` if setup
could not be confirmed. No existing integration is enabled, replaced or
reconfigured. A repeat check cannot recreate one the owner has removed.
An owner-approved application update in the supported track may keep
local key access. Only the reviewed version can invoke this configuration
flow. Other admitted versions report `setup_required` without contacting
the integration API. The local relay verifies native tool readiness
separately. A local key does not install or pair that relay.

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
with `--verify-only --observe-only`. This signed read does not issue,
renew, deliver or revoke a key or change Home Assistant. It checks current signed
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
`stackkit.home-graph-sync-request/v2` document of at most 512 KiB with the graph,
the required `installation` and an optional `restore` list
(at most 256 `kind`, `kombifyId`, `field` items)
naming drifted fields whose kombify value overwrites Home Assistant in this
run.

With `leading_system: kombify` the command plans the floors, areas (labelled
`kombify`) and device placement, applies them and keeps the kombify-to-Home
Assistant id mapping on the node in `.stackkit/home-graph/home-graph-mapping.json`
(mode 0600, written atomically). A field that changed in Home Assistant since
the last sync is reported as drift and left alone unless it is in `restore`.
Each drift item says in `restorable` whether a restore writes it. It is false for a
value kombify only made up or shortened at import, for a room without a floor in
kombify when both sides never agreed on one, and for a parent that is missing in
Home Assistant.
With `reportAreaRemovalRefs: true` the node can offer up to 256 empty areas
in `unusedAreas`. The owner selects areas by name from the current report.
Cloud forwards only their node-issued references in `removeAreaRefs`.
The next report replaces the choices, normally at the 15-minute drift
check. Each reference expires after at most 45 minutes
and belongs to one installation, space, graph revision and native area.
Homelab checks the age of both the observation and its database receipt
when offering the choices, accepting a selection and preparing the job.
Keep the clocks on the node and Homelab synchronized.
The node needs both the original creation timestamp from the create response
and the `kombify` label. Older mappings without that receipt leave the area
in Home Assistant. The owner can inspect it there.

The node keeps changed areas, areas used by a room, device or entity, and
areas whose related items it cannot verify. It asks Home Assistant for related
items only on a removal request. This catches indexed automation and script
references. Home Assistant cannot expose every dashboard or dynamic template reference
or make the final read and delete atomic. Avoid editing areas or moving
devices during removal. The result reports `areaRemoval.removed` and
`areaRemoval.unconfirmed` for that run. After an interrupted operation,
refresh the report and inspect Home Assistant before acting again.
With `leading_system:
home_assistant` the command forwards changed kombify fields only when HA still
holds their last mirrored values, then returns the HA graph in `graph`. Concurrent
HA changes win in the mirror. A populated, unadopted registry requires the adoption
plan before any ordinary synchronization.

The command-result data uses `stackkit.home-graph-sync-result/v1`: `revision`,
`leadingSystem`, `status` (`applied` or `observed`), `operations`, `links`,
`drift`, a bounded `inventory` of floors and areas with a count of unmapped
devices, a nullable `graph` (the HA-leading mirror), and `syncedAt`. Failures carry the stable reason codes
`home_graph_connector_unavailable`, `home_graph_request_invalid`,
`home_graph_apply_failed`, `home_graph_adoption_pending`,
`home_graph_backup_pending`, `home_graph_backup_failed`,
`home_graph_installation_changed` and
`home_graph_installation_unproven`. The release catalog exposes the operation as
`application.home-graph.sync`.

`inventory.installation` names the Home Assistant the inventory was read from:
`home-assistant-` and the first 32 hex digits of the SHA-256 of its instance ID,
the same name the kombify integration reports. The `stackkits` integration in
Home Assistant answers it to an administrator over the WebSocket connection that
also reads the registries, and the instance ID itself stays in Home Assistant.
The field is absent while Home Assistant does not run a `stackkits` integration
that knows the command, for example until the next Apply after an update.
`mode: network` never carries the field.

Both request types name the installation the graph references belong to.
Use `unbound` only before binding. An unbound sync can project plain rooms
into an empty installation. It refuses graphs with HA references, restores
and area removals. Homelab binds the installation and the service together
at a new revision. Restores and removals require the stored pair and exact
revision. Selecting another service or installation discards waiting actions
and previous results. The stored destination alone cannot confirm a live
installation. Restoring a full HA backup onto another machine may also
restore the instance ID. This identifier cannot distinguish such clones.

The mapping on the node belongs to one installation (`installation` in the
mapping file), because floor and area ids are slugs of a name and exist in more
than one Home Assistant:

- **Home Assistant proves the installation the mapping belongs to:** the
  synchronization runs.
- **No proof:** nothing is written and no link is made. `setup home-graph` and an
  adoption apply fail with `home_graph_installation_unproven`; the adoption
  `inventory` and `network` modes keep reading.
- **Another installation, or a populated mapping that records none** (written
  before installations were proven): `setup home-graph` fails with
  `home_graph_adoption_pending`. The adoption plan starts as a first run
  (`firstRun`, no `links`). A mapping with no recorded installation can
  suggest floors and rooms in the preview. It grants no ownership or device
  roles. Links from a different installation are ignored. The old
  mapping stays in use for its own installation until an apply for the new one
  has completed; that apply first copies it to
  `.stackkit/home-graph/backups/home-graph-mapping-<time>-<pid>.json`.
- **A new, empty Home Assistant on a node without links** gets its first
  changes only after the native backup below. The same applies to a home
  linked by an older release that has no record of that backup. The node
  remembers the backup id with this installation and household, so later
  syncs do not keep making copies. Reading the inventory makes no backup.

The installation is read again right before the first write and after the last
one. A run in which it changed never counts as a success.

### Backups before room changes in the managed container

The node requests a manual Core backup over its administrator connection
to the verified installation. Look for **StackKits rooms** in Home Assistant
under **Settings → System → Backups**. Home Assistant keeps it locally in
`/config/backups` until you delete it. Keep the backup private and keep the
emergency kit separately if you use encryption. StackKits checks the actual
archive, including the installation record and configuration, on that same
Home Assistant. No backup file, key or instance ID travels to Cloud.

Before creating an archive, StackKits checks the available space against
the uncompressed files Core includes, an allowance for archive overhead
and 64 MiB of headroom. It cannot reserve the space against other writers.
Required configuration, registry and database files must be ordinary files
with their own names. Additional files may share a hard link or use a
relative symbolic link to a file included in the archive. Check for broken
links, directory links, external targets, named pipes or special devices if
the backup cannot start.

Before asking Core, the node saves an operation reference under
`.stackkit/home-graph/backup-requests/` with mode 0600. It is bound to the
installation and request, including the household, revision and any
confirmed choices. The reference stays on the node after an interruption.
A retry for the same operation can finish checking its existing archive.
Core's creation time must include a time zone and be within the last 24
hours, even when a caller reconnects after the check finished. Copying or
touching an old file does not renew it. The node verifies the installation
and the plan again before any change.

With `home_graph_backup_pending`, no rooms have changed. The backup may
still be running or Home Assistant may be starting up. The next sync
resumes the request. For adoption, wait for the backup to finish and retry
the same plan. Confirming it again resumes the same backup. Concurrent
confirmations of that attempt share a job. A lost response, cancellation
or other failure never authorizes another write. If the backup never
starts, check storage and make sure the updated
StackKits integration and Home Assistant's Backup integration are running.
If Backup fails to start, StackKits can still set up sign-in and voice.

With `home_graph_backup_failed`, no rooms have changed. Core could not
confirm success, the local data could not be verified or the node could
not save its record. Check the backup list, disk space, backup settings
and node permissions. Check the system clock and the archive date if the
node was offline. Keep confirmed copies. Inspect any incomplete copy in
Home Assistant and remove it only after checking that it is safe to
discard. After resolving the cause, submit an updated home revision or
compare and confirm a changed inventory. Confirming the same unchanged
plan will keep the failed result. Scheduled sync will not replace an
expired or unverifiable archive on its own.

The native archive covers Home Assistant configuration and its local
database. External databases, services and files mounted outside the
configuration directory need separate recovery. Never run Home Assistant's
in-place restore on the managed container. Use the
[stopped-volume recovery procedure](CLI.md#stackkit-backup).
Core can report a successful restore while omitting a relative symbolic
link. When inspecting a native archive, extract it to a new isolated
directory with Core's securetar reader and the data extraction filter.
Check the links and their targets against the stopped volume before using
the recovered files.
Inspect a native backup only in a separate, isolated, writable directory.
Recreate external mounts such as the private notification header through
StackKits before bringing a recovered installation online.

### Updating an existing household

Install Homelab migration 263 and its reader before sending bound graphs.
The Guard reports `stackkit.home-graph-installation.v1` only if the pinned
CLI catalog declares both version 2 request schemas. The two operation names
also appear on older releases and cannot prove that the CLI validates a
destination. A release number alone cannot prove this either. Reapply
the StackKit through the normal owner-approved flow to load the updated
integration. Existing populated mappings require a fresh inventory and
confirmation. Review the proposed room matches and any unlinked devices.
Old external device ids alone cannot transfer assignments. Until confirmation
the projection pauses and the previous voice snapshot expires after 45 minutes.
Keep the backup when replacing a mapping. The previous CLI refuses a bound
mapping, and an older Homelab cannot read the new request fields.

For area removal update Homelab and Guard before installing the new CLI.
Guard advertises `stackkit.home-graph-area-removal.v1` when its executor and
the signed CLI catalog support `area-removal-refs` on the graph input.
Homelab checks its pinned catalog as well. Without both proofs it sends
ordinary projections only. The updated Guard also verifies the installed
catalog immediately before preparing the command. Previously queued area
ids never become deletion references. Drain any already dispatched commands
before enabling the new flow. A previous
Homelab and Guard pair can still send the obsolete fields to a new CLI.
That combination refuses the request and needs the updated pair.

### Adopting an existing Home Assistant and changing the leading system

`stackkit setup home-graph-adopt --workload smart-home --request-file
<relative-file> --operation-id <connector-operation-id> --adoption-file
<relative-file> --json` adopts a Home Assistant that already has floors, areas
and devices, and runs the same plan when the leading system changes later or a
second Home Assistant is connected. It runs under the same authority and
credential handling as `setup home-graph`. `--adoption-file` is a
`stackkit.home-graph-adoption-request/v2` document of at most 512 KiB with `mode`, `installation`,
the graph (its `leading_system` is the system the person chose; kombify is
preselected) and, for an apply, the confirmed `planDigest` with `decisions`
(`conflictId`, `side`, and `haId` for an ambiguous object) or `decideAll`
(one side for all).

- `mode: inventory` reads the registries and writes nothing to Home Assistant.
  The first preview and its confirmation can run on a graph explicitly
  marked `unbound` before the first projection. Preview never queues a
  projection. If a projection exists, admission and dispatch both check its
  revision, content and installation. A truncated preview cannot be applied.
  Floors and rooms match by stored link, scoped reference, then name and
  alias. Devices need a proven link, scoped import or an independent hardware
  or kombify identity. An imported HA device keeps `<installation>:<native id>`
  in its identity and the native id in its projected HA reference.
  References the plan does not confirm are removed from the merged
  graph. The result lists the
  matched objects, the objects only one side has and the conflicts
  (`name_mismatch`, `level_mismatch`, `room_floor_mismatch`,
  `device_room_mismatch`, `name_collision`, and on a leader change
  `deleted_on_one_side`) with both sides' values, and the `planDigest`.
  Each decision changes its own field only. Device names are not listed because
  kombify never writes them to Home Assistant.
  A `name_collision` lists its possible counterparts in `candidates`. Keeping
  Home Assistant needs the chosen one as `haId`; `decideAll` does not choose one.
  An object that several names or aliases mean is offered to each of them.
  A Home Assistant floor without a counterpart in kombify stays on its areas:
  the room has no floor in kombify and the difference is reported as drift. Only
  a `room_floor_mismatch` decided for a kombify room without a floor, or a floor
  removed in kombify after both sides agreed on it, removes it there.
  The same holds for values kombify cannot store: a shortened name and the level
  0 of an imported floor without a usable level are never written back, neither
  by a sync nor by a restore. A new name or level set in kombify is, unless Home
  Assistant changed the field meanwhile. Then both values stay and the
  difference is reported as drift.
  The pair is linked, and fields that differ on it stay unchanged and are
  reported as drift. On a Home Assistant kombify never wrote to, the node records the
  adoption as pending: every `setup home-graph` run then fails with
  `home_graph_adoption_pending` until the plan is confirmed, so the existing
  installation stays observed.
- `mode: apply` plans again and refuses with `home_graph_adoption_stale` when
  the plan differs from the confirmed digest (checked before the backup and
  again right before the first write), and with
  `home_graph_request_invalid` when a conflict has no decision or an ambiguous
  object no unused counterpart. Every
  confirmed adoption and leader change takes a fresh native backup. The node
  saves its id and the registry snapshot together in
  `.stackkit/home-graph/backups/ha-registry-<time>-<pid>.json`
  (`kombify.home_graph.ha_registry_backup.v2`, mode 0600) and checks the
  confirmed plan again before the first write. An apply that fails part-way
  leaves the adoption pending. Confirm a new inventory to finish it. It applies the resolved projection so confirmed conflict values
  converge, then mirrors the selected leader (status `applied` for kombify or
  `mirrored` for Home Assistant). The result carries the merged
  graph Cloud stores as the next revision, the links, the drift and the backup.
  The node records the confirmed leading system; a `setup home-graph` run with
  another leading system fails with `home_graph_adoption_pending`, so a leader
  change goes through the same plan. Nothing is deleted in Home Assistant.

An apply consumes its confirmation even when the registries needed no changes.
Cloud stores the plan digest with the adopted graph and sends it back as
`adoptionDigest` on all subsequent requests. Until the node receives the
matching receipt, even a later revision from an unrelated edit cannot
authorize a sync, a device link or a new playback snapshot.
If the acknowledgement was lost, read and review a new inventory at the
current Cloud revision. Confirm that plan again only if it still matches the intended
home. If an object is still missing on the side whose deletion was accepted,
the new preview asks for that decision again. A partial write may
leave new conflicts to resolve. Changing the leader or adopting another
household invalidates the old preview. Ordinary synchronization resumes
once Cloud stores the proposal at a higher revision.

The command-result data uses `stackkit.home-graph-adoption-result/v1`.

The owner can also request `mode: network` to suggest devices from the
paired Home Assistant registry. This reads the snapshot without starting
adoption, persisting links, queuing a sync or contacting devices. An empty
revision-zero home may request suggestions before its first graph write.
A stored graph must match at admission and again before dispatch. For an
adopted home the lookup must confirm that installation and returns its
identifier under `inventory.installation`. An unbound lookup omits this
field. Its suggestions cannot authorize a registry link.

Only unmatched speakers, sensors and actuators with a registered network
connection qualify. Disabled devices, trackers and private classes stay out.
The node returns up to 256 display names, classes, provider device IDs and
matched room IDs. It omits network addresses and reports truncation. A
registry entry gives no proof of current reachability. The list digest
cannot authorize an apply. Older CLI pins do not support this request.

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
and established local node binding. StackKits sets the lifetime. The
installed version must be admitted by the selected application track.
Automatic setup of a missing MCP Server with Assist is limited to Home
Assistant 2026.9.4. Other admitted versions report `setup_required` and
leave integrations alone. Each agent still needs its own approval in
Studio and the relay checks the actual tools before use.

The issuer uses the pinned upstream authenticated WebSocket commands
`auth/long_lived_access_token`, `auth/refresh_tokens`, and
`auth/delete_refresh_token`. A long-lived token carries the authenticated
owner's full authority. The native local relay and the current Gateway
lease limit agent access. An enrolled Homelab connection offers only the
reviewed read of state exposed to Assist.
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
Guard identity and secret reference equal the receipt's). Scheduled
verification (`--verify-only`) can renew that generation and refresh the
local handover. The Guard serializes this work with other host changes.
An owner requesting it manually needs permission to operate the server.
It cannot establish a first key or rebind a home. Reading the proposed
change, approving it and triggering maintenance use the owner API.
Homelab excludes all three from its agent tool catalogue. The connection
does not give agents authority to manage the local key.

### Maintenance and recovery

The authenticated full Guard inventory normally runs every 15 minutes.
Unchanged inventory heartbeats keep the observed service current without
starting a renewal. A matching handover is current for 90 seconds.
Homelab can show when it last confirmed the local key for up to 30 minutes
while the same server and service remain current and the key is unexpired.
That timestamp never makes a connection dispatchable. An older or expired
key can still be withdrawn after a fresh owner review.

A completed setup receipt is checked against its original release and
completion time. That historical check only identifies the receipt to
look for. Each new job needs the currently admitted StackKits release
and fresh evidence from the node for the exact same receipt. An upgrade
or rollback starts with observation only. A later maintenance job may
renew the key after the observation succeeds. The job ID includes the
release, intent and 15-minute window so repeated triggers share one
attempt and a failed attempt cannot suppress all future maintenance.
Setup records from before the reviewed Guard and Assist fields cannot
authorize maintenance. Withdraw the old connection and approve a new one.

After a lost response to setup, withdrawal or maintenance, Homelab sends
a separately signed `--verify-only --observe-only` request. The Guard
checks the server and worker, excludes an earlier executor and compares
the entire original command digest, including its plan and deployment.
The read neither renews nor delivers a key. Fresh evidence of the original
operation settles the Guard journal and the control plane in revision
order. Only a durable refusal before the first change can establish that
the owner action never started. Missing or contradictory evidence keeps
the change fenced. If a check fails while the original command is still
in flight, the same job requests another signed observation. It keeps
the original release pin and backs off to one attempt per 30 minutes.
If the original pin is no longer available, a different release cannot
settle the command. The existing operator resolution procedure applies
when that pin cannot be restored. A terminal maintenance refusal or
cancellation before delivery needs no more checks.

After an interrupted renewal the read establishes current custody. It
reports whether the current key reached the local relay file separately.
The next scheduled maintenance can finish renewal, delivery or retirement
of an old key. A receipt alone grants no agent access.

A record of the retired v1 schema
(caller-chosen lifespan of up to 365 days) is opened only by `revoke`, which
deletes its token and keeps a v2 tombstone; `ensure` and verification refuse
it with `home_assistant_connector_legacy_record`. When the current token has
disappeared, the whole record is revoked, its pending and retired tokens
included.

### Local handover and runtime identity

On Linux the issuer writes the current generation atomically to
`/var/lib/stackkit/handover/kombify-connect/home-assistant.json`. Both
processes must run under the same account. The containing directory must
be 0700 and the regular file 0600. The file contains a bearer key and must
stay out of logs, off-node backups and diagnostics.

The handover binds a loopback HTTP endpoint with an explicit port, expiry,
an opaque enrollment reference, Guard identity, full container ID and the
observed container generation. The enrollment reference survives rotation
and changes after a new enrollment. The issuer and relay check the local
Guard enrollment, preferring the most recently written Guard file. The
relay also requires the paired server to match. A server resource ID and
a Homelab service ID belong to separate namespaces.

The live check requires a populated Docker cgroup v2 scope on the Linux
host, using the systemd or cgroupfs layout. The boot ID, container ID and
cgroup inode distinguish runtime generations. This detects a stopped or
replaced container. It cannot authenticate the process on a TCP connection.
StackKits observes the deployment again during verification. A fresh
verified handover can restore delivery after a restart. Missing or
unreadable host evidence disables use.

The signed `handedOver` result confirms local readback of that generation.
A failed delivery preserves encrypted custody but withholds availability
until verification confirms delivery. Signed receipts contain neither the
key nor its endpoint. Withdrawal removes only a matching local handover.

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

The relay rechecks the approved enrollment on each use. A local receipt
cannot replace a current Gateway grant and per-agent authorization.
No plaintext credential may enter Homelab, Gateway, UI, logs, or receipts.
