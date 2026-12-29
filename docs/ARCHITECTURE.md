# Architecture — kombify StackKits

> Last verified: 2026-07-29

Current implementation overview. Normative product and module rules are summarized here and in accepted ADRs.

## System Role

### Non-negotiable product surfaces

- Installers and the `stackkit` CLI invoke the shared rollout core directly. Standard Mode needs no hosted orchestrator; Advanced Mode may add registered external capabilities and orchestration around the same core.
- The State Console is the MCP App for local state review, plan inspection, Owner evidence and operation-approval requests. It invokes only registered MCP operations and owns no lifecycle implementation.
- The Easy/Techie Wizard, Finder, operator-capability scoring, recommendation, guidance and intent drafts belong exclusively to Homelab.

Standard Mode requires no Homelab, kombify Cloud, account, provider credentials or hosted state. Advanced Mode is the only sanctioned Homelab dependency and still leaves final validation and execution with the pinned StackKits CLI. Every Homelab-managed deployment runs Advanced Mode from its first rollout (ADR-0031 amendment 2026-09-24); Standard Mode is the standalone one-shot configuration without Terramate, and Homelab never operates a StackKit in Standard Mode.

StackKits turns CUE-defined contracts into deployable homelab environments. [Neutral image preparation](GOLDEN_IMAGE_PREPARATION.md) may cache the attested release, its provider closure and CUE-pinned core images before per-clone init; the cache holds no Owner, runtime custody, journal or service volumes, and first boot reuses the normal init/apply lifecycle after fresh local admission.

```text
operator intent / optional Homelab-approved intent
        |
        v
canonical StackSpec v2 / versioned API request
 (v1: validation and explicit migration only)
        |
        v
selected KitDefinition + inventory + capability adapters + add-ons
        |
        v
CUE-validated, immutable ResolvedPlan + planHash
        |
        v
generated Compose / OpenTofu / metadata
        |
        v
stackkit apply + stackkit verify
```

CUE is the technical contract source. Lifecycle state and evidence stay bound to the executing Stack, whether custody is local or supplied by an Advanced-mode owner; remote databases may mirror registry or fleet state but replace no live CUE contract and gate no Standard Mode.

### Shared rollout core and orchestration boundary

[ADR-0031](ADR/ADR-0031-stackkits-standalone-lifecycle-boundary.md) defines the boundary: StackKits provides a CLI-manageable Homelab rollout core. Standard Mode executes it directly; Advanced Mode adds registered authority and orchestration. CUE, StackSpec, immutable ResolvedPlan, lifecycle state, Owner custody and evidence stay bound to the same rollout. Attested GitHub Releases are the kombify-account-free distribution source.

Target boundary (v0.9; executable Agent admission is Slice 2, so the channel is not claimed live): Homelab is the Orchestrator UI, Config Unifier and Advanced Day-2/RIL control plane. Homelab Core sends only a closed `StackKitCommand` over its own outbound/reverse mTLS gRPC worker channel to the node-side Homelab Agent, which revalidates the release pin, index, receipt and executable, scrubs Homelab/kombify control environment and starts the published CLI locally. Results return only as bounded `stackkit.command-result/v1` plus `stackkit.rollout-event/v1` JSONL. StackKits has no gRPC server and owns no worker enrollment, certificates or transport.

The Config Unifier emits a review proposal, not a ResolvedPlan; the local Owner approves it and the pinned CLI performs final CUE validation and generation. Advanced Terramate change sets, Advanced reconcile, coordinated rollback and restore drills require a short-lived offline-valid capability before rendering or side effects. Standard CLI apply, verify, upgrade, backup, restore and read-only drift detection need neither Homelab nor that capability (under Homelab management they run in Advanced Mode).

The Owner is local: PocketID holds the human directory, TinyAuth is the local protected-service login and policy broker, and StackKits binds the PocketID subject to `ownerRef` plus the local Ed25519 key and its step-ca certificate. kombify Cloud may offer only a signed, time-bounded desired identity projection for explicit local approval; outage, unlink, expiry, staleness or failed verification withdraws future Cloud mutation authority without deleting or disabling an approved local identity. Passwords, passkeys, sessions, private keys, CA material and recovery secrets never cross this boundary.

## Architecture v2 Keystone

The Keystone decision is the private ADR-0029 decision record; its implementation epic is closed provenance. Milestones live in the [ROADMAP](../ROADMAP.md), executable work in Beads. The runtime still contains transitional global-`context`, independent Go validation and legacy Modern/HA surfaces; new work MUST target the v2 spine, not add consumers to those paths.

1. Kit selection chooses a concrete `#KitDefinition` with required, default, optional and forbidden capabilities.
2. Site locality, trust/failure domains, node hardware, reachability, placement and availability are independent typed axes.
3. Kit definition, user intent, detected inventory, implementation adapters and add-ons compile once into a canonical secret-free `#ResolvedPlan`.
4. CLI, API, generation, apply, Node Hub, registry and downstream consumers use the same schema/compiler version and `planHash`.
5. v0.6 was the sole legacy execution compatibility minor. The migration boundary accepts a complete v2 draft, reconciles it against exact v1 bytes, synthesizes hash-bound `migrated-v1` lineage, resolves the result through CUE and persists canonical v2 intent. From v0.7, raw v1 cannot enter `generate`, `plan`, `apply`, `verify` or the legacy remote verifier; v1 stays readable only for validation and explicit migration.

### Target-bound LAN DNS listeners

LAN DNS declares `bindAddressSource: "node-site"` in the CUE module contract.
The compiler resolves it to `inventory.nodes.<nodeRef>.siteAddress` before
hashing the plan. The listener projection, generated Compose and admission
use that same concrete target IP. Local attestation reuses the kernel route
observation without sending traffic; external inventories supply the target
address. Missing, loopback, wildcard and non-unicast addresses fail closed when
this binding is required. The optional field does not reinterpret old plans.
Binding LAN DNS to the target interface preserves the host's loopback resolver;
StackKits does not stop or reconfigure it.

### Provider-free external-host boundary

StackKits never owns a server-provider resource. Homelab selects and
manages provider accounts, regions, images, sizes, credentials, leases, ownership,
cleanup, and native resource IDs. StackKits receives only an opaque
`ExternalHostBinding` for a host that already exists. The binding is hash-bound to
the Stack, node, normalized Spec, exact host requirements, inventory snapshot, and
a bounded execution channel; it contains no provider name, raw management address,
or lifecycle operation.

Host inspection produces a separate `HostConformanceReceipt`. Its OS tuple is the
only StackKits compatibility claim. Architecture, kernel, virtualization, and
container-runtime observations remain provider-neutral admission diagnostics. A
Shadow Plan may carry empty binding and receipt maps so prerelease development is
not blocked; once evidence is supplied it must match exactly, and a later executor
must reject an expired binding at its recorded apply instant. Absence is reported
as pending/unverified rather than inferred as success.

The CUE catalog type `CapabilityProvider` is retained as implementation-adapter
terminology for host-local, external-service, renderer, mesh, or PaaS realizations.
It is not a server provider and may not acquire server-provider fields by reuse of
that name.

### Service-owned plan authority and rehash boundary

Architecture v2 does not trust a persisted plan to identify its own authority by
labels and hashes alone. At compiler construction, the service CUE-normalizes and
freezes its loaded `KitDefinition` set and catalog. For each persisted plan, the
service selects the Definition for `kit.slug` from that private set and injects the
exact normalized body into `#ResolvedPlanDefinitionBinding`; the plan cannot supply
or replace that validation input. The binding covers every Definition-observable
plan decision, including kit and failure policy, topology and Control Authority,
capability bounds, generation/network posture, access and routes, device
enrollment, and the Modern bridge/data/edge-verifier contract.

The service also checks the selected capabilities, providers, modules, render
units, host/external owners, privileged approvals, compatibility contract, and
catalog-owned gate bodies against the exact normalized catalog bodies, rather than
accepting copied `contractHash` values as proof. Compiler-owned projections are
recomputed and must be exact: provider/module selection and placement, owner and
module-input projections, generation artifacts, health/evidence/apply gates and
owner gate references, privileged-interface approvals, and
`executionReadiness`. In particular, readiness is rebuilt from the exact resolved
provider/module realization, artifacts, evidence, renderer ID, output root, and
Modern publication set. A caller cannot turn a blocked plan into a ready one merely
by editing blockers and recomputing `planHash`.

This is a service-bound structural and derivation check, not a digital signature
or a general proof of source provenance. A plan-only verifier does not possess the
raw StackSpec or inventory body. It can enforce internal source-hash consistency
and every consequence derivable from the loaded Definition/catalog and retained
plan fields, but it cannot generally prove that an otherwise allowed dynamic
setting came from the claimed source, or distinguish an explicit value from a
default, when the document and its untrusted hashes are rewritten together. The
execution seam therefore requires a `CurrentResolution`: the same service
re-resolves the current raw StackSpec and inventory and compares the exact
canonical plan bytes. Offline provenance without those source bodies would require
a trusted external signature or attestation rooted outside the plan; `planHash`,
`catalogHash`, and contract hashes do not provide that property by themselves.

### Definition-owned reachability

Route exposure is part of the selected `KitDefinition`, not a consequence of a
global `context`, a provider name, or the number of nodes. Every definition
declares the allowed access-policy exposures (`local-only`, `remote-private`,
`public`; D-2026-11-02-13) and one rule for each resolved route exposure. Across
all three kits (Basement Kit, Cloud Kit, Modern Homelab), `remote-private`
access secured by publicly trusted TLS certificates, Pocket ID passkeys and
enrolled devices (zero VPN app, zero unauthenticated access) is the standard
default; explicit `local-only` mode (`lab.home`) and EU-Mode are optional
special offerings, and unauthenticated `public` exposure is never default. A rule identifies both the
capabilities that must actually be selected and the site kinds from which the
resolved module may originate.

| Kit | Access policies | `local` route | `remote-private` route | `public` route |
| --- | --- | --- | --- | --- |
| Basement Kit | local-only, remote-private, public | Home; no additional capability | Home + `private-remote-access` | Home + `public-publish-egress` |
| Cloud Kit | remote-private or public; local-only rejected (no LAN listener) | Cloud; no additional capability | Cloud + `private-admin-mesh` | Cloud + `public-edge` |

The CUE binding rejects invalid intent before compilation. The Go compiler repeats
the decision against the effective resolved capability set and the module's exact
resolved origin site. This is deliberate defense in depth: enabling a route in raw
intent is insufficient, and a renderer is never allowed to infer or widen
reachability.

Every resolved non-local route also persists an exact
`capabilityRealizations[]` authority projection for each capability/role required
by that Definition rule. It binds the canonical Capability and provider contract
hashes, the provider's resolved Site scope, and—when the provider is module-backed—
exactly one selected module contract plus its resolved Site/node placement. Local
routes carry an empty projection. Definition binding rejects missing or additional
entries; catalog-body validation rejects copied hashes, foreign or ambiguous module
owners, and placement outside the provider scope. The projection remains provider-
neutral and contains no server-provider, account, region, endpoint, credential, or
lifecycle authority. Basement public routing is explicitly `egress`; Cloud public
routing is explicitly `edge`. Modern ordinary public routes are Cloud-origin only.
A Home workload can reach the Cloud edge only through the separate
`bridge.publications` graph, which already owns exact source/edge Sites, allowlisted
flows, identity, TLS, link and fail-closed behavior; `network.routes` cannot bypass it.

Public TLS custody follows that same architectural boundary. A Basement public
egress route carries `tls.mode: external` and names its exact `egress` capability
owner; CUE requires the matching Home-access requirement for the route's Home Site.
StackKits therefore describes the minimum TLS policy and binds it to the outbound
publication authorization, but does not invent a certificate issuer, endpoint,
credential, DNS provider, or inbound Home edge. Cloud public routes and Modern
Cloud-edge routes instead carry `tls.mode: terminate-at-edge` and remain bound to
the catalog-owned `public-tls` profile and issuer. A Modern Home workload still
reaches that termination point only through `bridge.publications`.

### Topology capabilities are not runtime owners

`site-local` now uses the closed provider realization `kind: topology`. The
selected `stackkits-local` provider must bind exactly the same Site kinds as its
catalog `supportedSiteKinds`, contributes no module, artifact, runtime target,
owner, Health gate, evidence gate, or Apply blocker, and cannot be used to
realize a network or host mutation. The verified StackSpec Home Site is the
fact; a generated JSON handoff cannot make that fact more true.

Operational Home extensions no longer ride on this topology provider.
`lan-dns` is a declarative service-naming contract and creates no runtime.
`private-remote-access`, `public-publish-egress`, and
`encrypted-offsite-backup` each select a different generation-only module with
one exact capability, unbound owner, operation set, Health ref, evidence ref,
and artifact. In the platform catalog (`foundation/platform_catalog.cue`),
`remote-access` is enabled by default (`enabledByDefault: true`, `required: false`
so explicit `local-only` opt-out remains valid) across Basement Kit, Cloud Kit
and Modern Homelab; Modern also requires `private-remote-access` in its
KitDefinition, while Basement enables the underlying capability when a remote
reach path is bound rather than on an explicit `local-only` spec. None of these boundaries
owns transport choice, endpoints, credentials, provider lifecycle, discovery,
or general LAN reachability.

Private remote access and public publication now cross an explicit two-stage
boundary. A Shadow Plan emits one hash-bound `HomeAccessRequirement` per exact
Home Site and selected access capability. The requirement contains only the
target node refs, the catalog contract owner/hash, and a closed default-deny,
Home-outbound, declared-services-only policy. An external platform may return
an `ExternalHomeAccessBinding` bound to that exact requirement, candidate, and
validity window. Its `accessFabricRef` is opaque; transport, endpoint/address,
credentials, server-provider resources, accounts, regions, discovery, and
lifecycle handles are structurally forbidden. Missing bindings preserve useful
Shadow Plan and generation output but add
`external-home-access-binding-missing` to Apply readiness. Backup authority is
deliberately excluded from this access seam and uses separate Home and Cloud
target handshakes. Their infrastructure materialization belongs to the external
Homelab/provider-management layer.

Every native `StackSpecV2` also normalizes one closed
`stackkit.backup-policy/v1` intent into `ResolvedPlan.backupPolicy`. It contains
only a structured UTC cadence, bounded retention counts, a unique non-empty set
of governed data classes, and mandatory restore-verification cadence/evidence
freshness. Arbitrary cron, provider/repository/endpoint/credential selection,
paths, commands, lifecycle handles, and secret material are outside the
contract. The policy participates in spec and plan hashing and is available
only through the finite `backupPolicy` module-plan input. Defaults are resolved
before modules consume that input. The core projects the retention
counts into the local Kopia source policy. The native runtime sets and
reads back all Kopia retention buckets explicitly, including zero hourly/latest
buckets and the `keepYearly` to `keepAnnual` mapping. Kopia stays manual-only:
retention runs when the authorized snapshot operation runs, after its existing
writer-quiescence boundary. A declared schedule or restore cadence alone still
does not establish an executing scheduler or successful restore drill.

Upgrade and restore-activation safety snapshots request recovery protection
before creation. Kopia stores the pin in the initial manifest; the resulting
snapshot ID, protection intent and receipt are bound into the signed lifecycle
anchor. Later pin/unpin operations are not used: Kopia 0.18.2 replaces the
manifest ID when its pins change. Protected anchors therefore remain retained;
ordinary snapshots follow the configured retention. Historical fieldless
policies and anchors retain their original encoding and are not retroactively
rewritten or claimed to be protected. Receipt history reports past events,
not continued availability of expired repository content.

Before creating another retention-bearing snapshot, the local lifecycle reads
the existing restore journals and authenticates their recovery/source anchors.
An unfinished restore of an unprotected source blocks snapshot creation, even
after its approval expires or a policy lineage changes. A later authorized and
successfully verified restore of that same source may supersede the pending
attempt; an older result, a future timestamp or a damaged journal cannot.
Completed history is verified independently of the current source topology.
An incompatible active restore remains blocked until an explicit owner-owned
terminal decision; this guard never deletes journals or changes repository pins.
A restore drill ends its own operation: when it fails or was killed, the drill,
the next one or the next backup run abandons exactly the operation the drill
recorded as its own ([restore drill](BACKUP-RESILIENCE.md#restore-drill)).

Every native spec also normalizes a closed `stackkit.drift-policy/v1` into
`ResolvedPlan.driftPolicy`. The policy carries only an enabled bit, structured
UTC observation cadence, a finite subject set, an evidence-freshness
requirement, and a fixed report-only response whose reconciliation always
requires approval. Arbitrary cron, observer endpoints, credentials, provider
or runtime lifecycle, commands, read channels, and automatic reconciliation
are excluded. It is hash-bound and available only through the finite
`driftPolicy` module-plan input. No current module gains observation or
reconciliation authority from this immutable policy; legacy `DriftDetection`
remains open until a concrete observer binds the policy to Health/evidence and
an authenticated read channel.

Home encrypted offsite backup uses its own
`HomeBackupTargetRequirement` -> `ExternalHomeBackupTargetBinding` handshake.
The compiler binds the exact Basement StackInstance, Home Site/node,
`encrypted-offsite-backup` capability/contract, spec, and policy. Home-side
encryption is mandatory before egress, plaintext egress is forbidden, target
and credential custody remain external, and restore verification is required.
The maximum-24-hour binding carries only opaque target and custody-attestation
references plus exact Candidate/version/hash validity. Provider, account,
region, bucket, repository, endpoint, credential, resource, lease, lifecycle,
transport, address, discovery, and general-LAN details are structurally
excluded. Without the binding generation remains usable and Apply reports
`external-home-backup-target-binding-missing`; no backup executor is claimed.

When Apply becomes eligible, the compiler projects every verified binding into
`ApplyRequirements` and assigns it to exactly one runtime requirement. Node
scope always comes from the StackKits-owned requirement, never from the
external binding. The shared runtime executor carries the upstream binding hash
plus a canonical projection hash, exact Site/node/capability authority, and the
same once-captured UTC instant used for evidence verification and invocation.
All validity instants use the exact canonical `time.RFC3339Nano` UTC wire form:
whole seconds or at most nine fractional digits with no trailing zero. CUE and
Go therefore admit the same bytes; offsets and equivalent but noncanonical
spellings cannot rotate hashes or fail only after compilation.
It rejects expired or replayed authority immediately before the adapter call.
An adapter may consume non-empty Home bindings only when its registry entry
declares the exact owner/provider/module/unit and capability contract; ordinary
executors reject them. Existence and behavior of the opaque external fabric
remain trusted custody/attestation of that explicitly registered Home adapter,
not a fact invented by the shared contract.

### StackInstance, ControlAuthority, and Fleet

A Basement Kit or Cloud Kit is single-Site, not single-node. One
`StackInstance` may contain a controller plus any explicitly placed worker or
storage nodes; every node belongs to one Site and the exact same StackInstance
identity. `single` means one logical and physical ControlAuthority member, not
one compute node. Warm standby and quorum are HA add-on realizations of that
same logical authority, with at least two or exactly 3/5/7 controller members.

The enabled controller set and ControlAuthority member set are identical. A
member at another Site, an unselected extra controller, a disabled controller,
or a controller-count/HA mismatch fails at StackSpec, ResolvedPlan rebound, and
Fleet projection boundaries. In Modern Homelab the authority therefore remains
at the Home Site; a Cloud edge can be a worker/edge but cannot silently become
a second main.

Each selected HA realization is executable only through the shared
member-local Product Runtime Owner. CUE selects one of six exact
`{kit, warm-standby|quorum}` provider/module pairs and emits one immutable
artifact plus one module Health gate per control-plane member. The owner binds
that artifact to the sealed plan/request hashes and the exact
Site/node/execution-channel tuple, then requires apply, obsolete-state removal,
and verify readbacks for the complete member/failure-domain/fencing set.
Provider APIs, credentials, endpoints, transport selection, general LAN
authority, and independent failover authority are not part of this boundary.
Modern additionally rejects WAN quorum and any Cloud promotion; its member set
remains entirely inside the Home ControlAuthority Site.

Several independent mains are several `StackInstance` records in a `Fleet`,
never several mains inside one StackInstance. Fleet is a provider-free
inventory/lifecycle view over exact plan/spec hashes. Stack IDs and physical or
virtual `inventoryRef` identities are Fleet-unique, and its closed isolation
contract grants no implicit network, administrator, identity, secret, quorum,
or federation trust. Fleet membership creates no runtime or provider lifecycle
authority.

Every compiled plan therefore carries one closed
`stackkit.fleet-lifecycle/v1` projection. It binds current membership,
ControlAuthority, and the `add`, `replace`, `drain`, `recover`, and `remove`
operation contracts to the exact Stack, optional Fleet, specification,
inventory, and plan hashes. Each mutation requires a separately compiled target
plan, local Owner approval, resumable checkpoints, explicit recovery, and
immutable local evidence. The projection grants neither provider lifecycle nor
multi-server orchestration or credential custody; an external orchestrator may
prepare infrastructure, but StackKits only validates and executes the bounded
local member transition.

`internal/fleetlifecycle.Service` is the single execution seam for those five
contracts. It admits only the exact current/target membership delta, holds the
local state lock while checkpoint and recovery authority are prepared, and
selects every next phase from the compiled contract. State lives at
`.stackkit/lifecycle/fleet/state.json`; each completed phase is a separate
content-addressed, Owner-signed immutable document below
`.stackkit/lifecycle/fleet/evidence/`. A failed phase becomes
`recovery-required` without manufacturing later evidence, and can continue only
through explicit Owner-approved resume or recovery. `stackkit status` returns
the same contract, state, and current-plan match signal consumed by its MCP
adapter and the State Console; neither surface implements a second lifecycle.

#### Member join (Modern Cloud edge)

A Modern plan always contains its Cloud edge node, so joining that host is not
a membership delta and does not run Fleet `add`: it binds a physical host to a
member the current plan already declares. `add` stays the path for a node the
current plan does not contain. On the Foundation Node, `stackkit fleet
admit-member --node <node>` compiles the current plan from the persisted
StackSpec and Inventory and issues one Owner-signed
`stackkit.member-admission/v1` document (maximum 24-hour join window). It binds
the StackInstance, plan, spec, and inventory hashes, the compiler version, the
Home authority tuple, the member Site/node/execution-channel tuple, the member
roles, the Home owner verification key, and the plan's Home-to-member verifier
distributions, and carries the exact StackSpec and Inventory bytes. Issuance
requires the owner binding to be a Home ControlAuthority member and the member
to be an enabled non-controller at a Cloud Site; each has exactly one Inventory
`executionChannels` entry, and every verifier distribution to the member Site
must exclude signing, enrollment, private-key, and credential material.

On the Cloud host, `stackkit fleet join <admission> --home-key-id <keyId>`
verifies the signature against the key ID compared out of band, recompiles the
plan from the admitted bytes, and requires every admitted fact including the
plan hash to match. It persists the StackSpec, the Inventory, and
`stackkit.local-member-custody/v1` at `.stackkit/custody/member.json`. Member
custody holds no private key and closes enrollment, signing, credential
issuance, and ControlAuthority as `false`; its integrity is the embedded
Owner-signed admission. A workspace holds either owner custody or member
custody. On a member, every owner-custody operation (Owner signing, owner
init, Owner key certification) is denied with reason
`member_custody_verify_only`. A member never merges locally observed facts
into the shared Inventory. Both hosts therefore compute the same plan hash
and the same `stackkit.terramate-stack-graph/v1`, whose host projects carry
each node's execution channel.

#### Member-local execution (Modern Cloud edge)

Member evidence key (integrator decision 2026-09-25, reversible). ADR-0029
keeps enrollment and identity signing at Home, so a member cannot sign Apply
evidence with an Owner key. Instead, `fleet join` also generates a member
evidence key in member custody (`.stackkit/custody/member-evidence-key.json`,
capability `evidence-attestation`) and writes one
`stackkit.member-evidence-key-request/v1` file with a proof of possession.
The Foundation Node runs `stackkit fleet certify-member-key <request>
[--output <file>] [--valid-for 720h]`: it recompiles the current plan,
requires the request tuple to be the member the plan admits under the join
rules and the member plan hash to equal the Home plan hash, and returns one
Owner-signed `stackkit.member-evidence-key/v1` certificate (dedicated
signature domain, at most 90 days). The certificate binds the StackInstance,
plan hash, admission digest, Home and member Site/node/channel tuples, the
member key, and closed grants: no enrollment, identity signing, credential
issuance, ControlAuthority, or Owner authority. The Foundation Node records it
under `.stackkit/fleet/member-evidence-keys/`. On the member, `stackkit fleet
import-member-key <certificate>` verifies it against the Home key pinned at
join and its own key. `fleetmember.VerifyEvidenceKeyCertificate` is the only
acceptance rule for member evidence: exact tuple, StackInstance, plan, and
admission, inside the validity window. The relay is one file each way after
the admission.

Member key pin. The Foundation Node pins the key it certifies first for a
member node in `.stackkit/fleet/member-key-pins/<node>.json`
(`stackkit.member-key-pin/v1`, mode 0600, Home-local and unsigned, changed only
under the `member-key-pins` custody lock). The pin starts
`pinned-first-contact`; certifying the pinned key again (a renewal or a new
plan) keeps it, and any other key, or a pin of another StackInstance or Site,
is refused with `member_key_pinned`. `stackkit fleet revoke-member-key --node
<node>` moves the pin to `revoked`, records the key in the pin's revoked keys
and marks the member's joined server entry `<stackId>/<node>` removed, so its
identity state reads stop; it is idempotent and reports `already-revoked`. A
revoked key is refused with `member_revoked` for good. After a revocation a new
key is certified only when the Owner approves the step-up
`member-key-replace`, bound to the StackInstance, node and both key IDs, with a
passkey in the Hub ("Replace the key of <node> (request <code>)"); the
workspace lock is released during that wait, and the plan, certificate and pin
are decided again afterwards, so a revocation or another certification during
the wait wins. The new pin is `pinned-owner-confirmed`. A revoked member stays
in the Foundation Node's execution scope, so Home never applies its targets.
Restoring the Foundation Node from a backup taken before a revocation restores
the pin and the joined server entry, so Home trusts the revoked key again for
certification, member identity joins and renewals; nothing off Home can
remember the revocation in the first Beta. The restore is therefore not
finished until `fleet revoke-member-key` has run again for every member
revoked after the backup was taken.

Member identity join. A Cloud member joins Home's identity Authority without
an intermediate CA. Its request (`stackkit.homelab-member-join-request/v1`)
names the StackInstance, the member tuple, the member key ID and a state-read
client key, and is signed by the member key under the
`stackkit.member-join-request/v1` domain. `stackkit identity join approve
--member --request <file>` approves it on Home only when Home pins exactly that
key for the StackInstance, Site and node and its own issued certificate for the
key is valid (`member_join_unpinned`, `member_revoked`, `member_key_pinned`,
`member_join_certificate`, then `member_join_signature`), with the hostnames
Home's plan routes from the member. The Owner approves "Join <node> (request
<code>)" with a passkey; after the wait the pin, the certificate and the
hostnames are checked again under the pin and joined-servers locks, the bundle
is signed, and only then the pin becomes `pinned-owner-confirmed` and the entry
`<stackId>/<node>` is recorded with the member key ID and a 90-day expiry.
`stackkit identity join renew --server <stackId>/<node>` re-signs the bundle
without a passkey for the same client key while the entry is current and the
pin is Owner-confirmed for the key the join was approved under; it updates only
the hostnames and the expiry. On the member, `stackkit identity join
install-renewal --bundle <file>` installs a renewal only when the Home key its
fleet custody pinned signed it, it names the same Authority, member, client
key, identity domain and root, carries no intermediate and no request nonce, is
newer in both times, valid now and at most 90 days long.

The member's side. `stackkit identity join request --member` needs Home's valid
certificate for this server's member key (`member_join_uncertified`) and returns
the same bytes and code for 23 hours, so a repeated command does not end an
approval in progress. Request and state-read key wait in
`.stackkit/custody/home-join`, which the core's container does not see.
`identity join install --member --bundle <file>` installs only the answer to
that request signed by the pinned Home key (`member_join_install`), replaces an
earlier trust and needs no new Apply. The member signs a record of each trust it
installed under `stackkit.member-joined-core/v1`; an installed trust that Home
did not sign, that names another server or state-read key, or that is older than
the record is not this member's. Repeating an install succeeds
(`already-installed`). The joined core's `stackkit-server` reads Home's state
only through the node's relay (`--joined-state-relay stackkit-home-link:18087`,
an extra host on Docker's gateway) with the same signed one-use proof as every
joined server, and trusts only Home's signature on the answer.

The two identity owners of Apply. Home proves that it is the Authority, has
joined nobody and that its state listener refuses a read without a proof
(`home_identity_direction`, `home_identity_listener`). The Cloud proves that it
signs nobody in itself. It does not wait for the person or for Home: without a
trust, with an expired one or without a state at most 90 seconds old it admits
nobody, so Apply ends successfully and Verify reports the state. Apply removes a
trust that is not this member's and notes that in `.stackkit/custody/home-join`:
it ends with a warning, and Verify fails with `member_identity_invalid` until
the server is joined again or left.

A Cloud application on a member. The member is its own public edge, so its Apply
writes no signed origin record, for which it has no Owner key. The joined core
serves no Traefik API; the proof of the public certificate reads the routers
from the labels of the running containers on the core's network and then asks
over HTTPS as on Cloud Kit.

Plan update. Running `admit-member` again issues a newer admission for the
same member. On the Cloud host, `stackkit fleet update-plan <admission>`
requires the pinned Home key, the admission window, the same StackInstance,
member and authority tuple and Inventory format, and an `issuedAt` after the
held admission's (`member_plan_update_not_newer`,
`member_plan_update_other_member`, `member_plan_update_inventory_format`). It
recompiles and binds the plan, replaces the StackSpec by compare-and-swap
against the held admission's normalized StackSpec hash, then, under the
workspace lock, verifies the custody again and replaces the Inventory and the
custody last, and writes a new key request for the same member key. The old
certificate names the old plan and is refused until the Foundation Node
certifies the key again. `fleet join` still refuses a changed plan.

Application relocation. An application without secrets moves between Home and
its member inside one StackSpec. `admit-member` and `certify-member-key` take
the relocation as `--candidate-spec`, so the member runs the relocated plan
while Home still runs the current one. Documents of the transfer that the member
signs use `stackkit.member-application-transfer/v1`; Home verifies them against
the confirmed, unrevoked key pin, and the member verifies Home's documents
against the key pinned at `fleet join`. The member leaves or enters a placement
only with Home's admission of exactly that StackSpec, and removes its runtime
only with one Home grant per application.

Host-scoped Apply. `generationartifact.VerifiedPlan.WithExecutionScope`
projects the Apply requirements of a multi-host plan onto one host: its
runtime targets, the health gates the runtime registry assigns to them, the
local host fact only, and the secrets and workloads those targets own. The
generated artifact set is unchanged; only the executable artifacts of the
scoped targets cross to the executor. The scope is part of the requirements
hash, so evidence collection, authorization, execution, recovery, and result
verification all bind to it. On a member, `stackkit apply` executes exactly
the targets on its own tuple whose owner is not a remote-only process owner,
admits them through its own execution channel, and signs the host evidence
and a `stackkit.member-apply-result-receipt/v1` with the certified key; a
verifier accepts that evidence only under a valid certificate for the
member's tuple. Apply and Verify on a member require the admitted plan hash
and the shared Inventory the Home admitted (explicit `--inventory` or the
admitted `.stackkit/inventory.yaml`); a changed plan needs a new admission and
certificate. Once the Foundation Node holds a certificate record, its Apply
executes its own tuple plus the remote-only process owners (federation control
agent, bridge publication, and the other Homelab-bound owners) of every
Site through their execution channels, and no longer runs a certified
member's local owners in-process. A target that belongs to no certified member
and not to the Foundation Node fails closed. Both hosts report the other
host's targets as `out_of_scope` in the Apply outcome ledger and name the
scope in `executionScope` of `stackkit.apply-result/v2`. `stackkit verify` on
a member verifies its own scoped result and reports the member evidence key.
A single-host StackInstance and a Foundation Node without certified members
are unchanged.

A member runs every generation target. It never holds Owner custody, so its
OpenTofu roots use the member evidence key instead
(`internal/localevidence/member_opentofu.go`):

- **State encryption key.** One 256-bit key per root: HKDF-SHA256 over the
  member key seed under `stackkit.member-custodied-opentofu-state-key/v1`,
  bound to the StackInstance, the Site/node/channel tuple and the
  workspace-relative root, each length-prefixed. The Owner derivation of a
  Foundation Node is unchanged. A member that joins again on new hardware gets
  a new key and cannot read the old state; its roots are applied anew.
- **Root receipts.** The preparation receipt of a new root and the registry of
  adopted Compose projects are signed under
  `stackkit.member-opentofu-root/v1`, which nothing else uses. The signature
  covers the same tuple and the record kind.
- **Isolation.** Owner custody decides first. An Owner workspace verifies only
  Owner receipts, a member only its own. Upgrade checkpoints stay Owner-only.
  A member whose evidence key is missing, or names another StackInstance or
  tuple than its member custody, stops with an error and never falls back to
  another key.

`stackkit drift detect` on a Modern node, like Verify, covers the roots of
that node only, because the module roots of both nodes share their relative
paths.

Not covered yet: member change sets (Advanced admission needs Owner custody
and the Owner-approved local trust bundle on the member, and change-set
records are Owner-signed), cross-host ordering of the two hosts' Apply runs
(Homelab), key rotation or revocation before expiry, and runtime evidence.

### Kit-specific workload runtime ownership

`runtime-paas` is only the shared workload-delivery interface. It never selects
an engine or makes Basement, Cloud, and Modern Homelab share one executor.

| Kit | Explicit runtime composition | Current executable truth |
| --- | --- | --- |
| Basement Kit | Concrete workload/runtime modules on Home Sites | The Kit identity does not select a generic Compose owner. |
| Cloud Kit | Dedicated host-security, public-edge, offsite-backup, and optional private-admin-mesh runtimes on Cloud Sites | Each runtime has a distinct exact unbound owner. Public DNS, topology, and placement are declarative provider-neutral authorities. No generic Cloud runtime remains. |
| Modern Homelab | Concrete workload modules on Home Sites + explicit Cloud host-security/public-edge authorities + separate federation modules | There is no generic Modern Home executor: it could not safely apply a workload without that workload's exact artifacts. Modern reuses the shared non-executable `runtime-paas` interface; its kit-specific architecture is the explicit Home+Cloud composition and bounded federation graph. |

An unbound runtime is projected through `runtimeOwnerRequirement`, including an
exact owner ID, owned capability set, target scope, closed operation set,
Health ref, and evidence ref. It adds `runtime-owner-unbound` to Apply
readiness. A generated handoff therefore proves plan completeness only, never
execution. Generic kit-level workload owners are forbidden when they cannot
carry the exact workload artifact closure. In particular, Modern Homelab does
not add a second local runtime merely to differ from Basement; each concrete
Home workload module remains its own generation and later execution authority.

Runtime-adapter selection is part of the Workload alternative, not the Kit or
the shared `runtime-paas` capability. An alternative declares its closed
`allowedAdapterRefs` and one governed default; StackSpec may override only with
one of those refs. Resolution then binds the unique adapter-owning provider and
module plus both versions and canonical contract hashes. Adapter providers use
the separate `runtimeAdapterRefs` namespace and may expose zero Kit
capabilities. Under [ADR-0042](ADR/ADR-0042-standalone-default-and-optional-platforms.md),
OpenTofu Stage 1 over Docker Compose (`#AppModuleV3`) is the single core
execution engine for all curated application selections (`ADR-0054`, `ADR-0055`).
Coolify `4.7.5+` is solely an optional Layer-3 Marketplace / Custom-Apps
extension with zero custody and Kit-Traefik port-80/443 ownership; Komodo,
Dokploy, and Runtipi are retired as Layer-2 PaaS runtime targets. Existing persisted adapter
identities retain their authority. The umbrella delivery class is
`application-adapter`, because the same workload contract may be executed by a
PaaS or by the StackKits-owned no-PaaS Compose adapter. All three adapters are
absent from plans without a workload bound to that exact adapter.

When StackSpec declares routes for a selected Application workload, the
compiler selects exactly one delivery route. When the same service has local,
remote-private, and public routes, it selects the most externally exposed
route (`public`, then `remote-private`, then `local`) and rejects an ambiguous
tie. The workload bundle carries the exact host, ports, protocol, TLS
mode/profile/issuer, and route identity, and adapter observations must return
those fields unchanged. A workload without a declared route remains
internally reachable through its adapter but advertises no StackKits-owned
subdomain. `stackkit init --use-case` selects the workload and its runtime
adapter; it does not invent a StackSpec route or subdomain.

`standalone-compose` persists a private, digest-pinned Compose project and
resolves only owner-signed local secret custody. For a routed workload it
attaches the application to the StackKits routing network and emits the exact
Traefik host/TLS labels; an unrouted workload receives neither. It then
verifies the Compose service/image set, live route-label and network readback,
and an HTTP loopback probe. It does not install Docker, create a server, or own
provider lifecycle. Coolify keeps endpoint and credential custody in its
authenticated external owner. The CUE catalog is also the source for
the read-only per-service compatibility matrix exposed by
`stackkit app compatibility` and MCP.

Native application setup treats the Docker daemon as a trust boundary. It
rechecks the exact persisted Compose bytes, service/image identities, route
readback, container identity, and loopback port before each local API request
and after the action, but those checks cannot make daemon observation and the
subsequent socket dial atomic. A compromised Docker daemon or host can still
substitute the endpoint between checks; setup receipts do not turn that
daemon-level state into independent evidence.

Backup and restore use that same selected-delivery boundary. The local Kopia
snapshot remains one owner-approved, content-addressed snapshot of the local
Docker volume root bound to the exact Plan, manifest, Apply result, and Owner
custody. During restore activation, only Applications whose resolved adapter
is `standalone-compose` and whose CUE compatibility row explicitly enables
`backupRestore` join the mutation authority. Their backup-enabled persistent
allocations become exact Compose-qualified volume names; their private
`compose.yaml` and `.env` custody is digest-bound before mutation. The runtime
quiesces Applications before Basement, prepares deterministic per-volume
rollback copies, activates staged content, starts Basement before Applications,
and records success only after the normal host runtime verification readback.
That readback does not establish client access or application-data recovery.
Coolify-managed applications are outside this node-wide authority: they
activate one at a time through `backup restore activate --workload`, under
their retained manager. Unknown adapters,
missing capability rows, substituted files, and foreign volumes remain
fail-closed.

For a selected `standalone-compose` application, the local source policy also
carries the compiler-selected runtime graph beside the backup-enabled volume
list. The graph is bound to the exact Apply bundle: component IDs, dependency
edges, Compose project/service identity, and pinned image ref/digest are checked
before mutation, while adapter-owned custody resolves one exact container ID
per component. Quiescence includes graph components without a selected
persistent volume, stops them in reverse dependency order, and starts only the
previously running exact IDs in dependency order. With no selected application
graph, the source remains the existing Core-only policy and its legacy
crash-consistent path. An active one-shot initializer prevents a new snapshot
before any container is stopped; snapshot recovery never reruns an initializer.
A persisted stop boundary requires settlement of the previous Kopia process
before writer recovery, including failures at early readiness or policy checks.
Each new snapshot attempt renews that settlement requirement on failure.
This is Docker-level crash-consistency evidence; it does
not establish native database consistency, application recovery, or client/live
reachability.

Modern's `Definition` in `modern-homelab/stackfile.cue` is its sole technical
architecture authority. The adjacent `stackkit.yaml` is metadata-only for the
registry and read-only migration inventory. It cannot declare services,
contexts, PaaS, placement, federation, identity, secrets, or execution. The
former Modern service/default/context schemas were removed rather than kept as
a shadow architecture.

Cloud Site existence is separately owned by `stackkits-cloud-topology` and
creates no runtime target. Optional failure-domain placement selects the
declarative `stackkits-cloud-placement-policy`; it likewise performs no host or
server-provider lifecycle operation. Neither contract is part of the Cloud
executor handoff.

Cloud host security is separately owned by
`stackkits-cloud-host-security-runtime`. Its generation contract contains only
the Cloud module targets and provider-free network/storage/failure-policy
projection. The isolated `stackkits-cloud-host-security-executor` adapter is
restricted to applying the host firewall, applying Internet-host hardening,
and verifying that exact security boundary on one pre-authorized node. It owns
no public edge, DNS provider, backup, mesh, workload runtime, credential, or
server lifecycle. Its Product factory binds the exact Cloud Site/node/channel,
catalog hashes, and Health owner, but can enter a runtime composition only when
an authenticated host-channel implementation supplies the finite firewall,
hardening, and readback Operations.

Cloud public DNS is separately selected through
`stackkits-cloud-public-dns-contract`. It records that the Stack requires a
public DNS capability, but produces no module, provider mutation, credential,
runtime target, Health gate, or evidence claim. Provider-specific DNS
materialization belongs to the external Homelab/provider-management layer.

Cloud public edge is separately owned by
`stackkits-cloud-public-edge-runtime`. Its exact node-local executable contract
is restricted to Cloud targets and the `public-edge` capability, depends on the
Cloud host-security boundary, and binds the
`stackkits-cloud-public-edge-executor`. Its Product factory admits one exact
Cloud Site/node/channel and Health contract and requires an authenticated edge
Operations owner at construction. It does not own DNS, certificate issuance,
credentials, host hardening, backup, mesh, or server lifecycle. The residual
Cloud runtime no longer participates in a default Cloud Kit.

Cloud offsite backup is independently owned by
`stackkits-cloud-offsite-backup-runtime`. The generated contract expresses
the compiler-owned `BackupTargetRequirement` for each exact Cloud Site/node and
may include only a matching, maximum-24-hour `ExternalBackupTargetBinding`.
That binding contains opaque target and custody-attestation refs plus exact
StackInstance, capability/contract, requirement, Candidate, version, spec, and
validity hashes. Provider accounts, regions, buckets, endpoints, credentials,
resource IDs, leases, and lifecycle handles are structurally excluded. Missing
bindings preserve generation; execution still requires a fresh binding at the
actual invocation instant. The node-local Product executor accepts exactly one
binding projection per Runtime target, performs bind and obsolete-binding
reconciliation through a construction-owned authenticated Operations owner,
then verifies both a fresh backup observation and a restore/readback
observation before committing durable evidence. Missing, expired, substituted,
partial, future, clock-regressed, or digest-mismatched authority and evidence
fails closed. The module is therefore `apply-ready` as a StackKits runtime
contract without moving provider choice, object-target lifecycle, transport,
or credential custody into StackKits.

Optional Cloud private administration is independently owned by
`stackkits-cloud-private-admin-mesh-runtime`. The capability is selected only
through explicit Kit intent and produces the exact
`cloud/admin-mesh/executor-contract.json` handoff for the unbound
`stackkits-cloud-private-admin-mesh-executor`. It depends on the Cloud host
security and identity-policy boundaries but owns no transport technology,
endpoint discovery, credentials, identity issuance, server/provider lifecycle,
Modern federation, or general LAN reachability. With this split, the generic
`stackkits-cloud-runtime` provider, module, renderer, artifact, and dependency
have been removed.

Modern federation planning is also independent from its remaining runtime
handoff. `site-federation`, `service-publication`, `cross-site-placement`,
`data-residency`, and `split-horizon-naming` each resolve through a distinct
non-executable contract provider. These authorities describe the graph,
publication decision, placement policy, data policy, and naming intent; they
create no transport, process, DNS mutation, runtime target, Health gate, or
evidence claim. Identity and federation-policy manifests depend on their
direct Home policy authorities rather than a Federation runtime. The former
residual runtime is replaced by four concrete, separately owned modules for
the inter-Site link, outbound control agent, cross-Site backup, and bridge
observability. Each names its own capability, closed operation set, Health ref,
evidence ref, and hash-bound executor contract. The link owner is executable
and node-local; the other three remain explicit generation-ready handoffs.
Their renderers accept only their closed policy projections; credentials,
endpoints, provider lifecycle, lease state, and general LAN authority remain
excluded. Apply therefore advances one owner at a time without reviving a
generic Federation umbrella.

Overlay and remote-control security are catalog authority, not StackSpec
authority. Modern intent supplies only `overlay.contractRef`, `trafficMode`,
`peerSiteRefs`, and an `actionAllowlist`. The compiler resolves the selected
`inter-site-link` and `outbound-control-agent` providers, then projects their
exact provider hash, owner module, implementation, transport, Home-owned issuer,
audience, maximum TTL, approval class, and replay/idempotency requirements.
Unknown contracts and actions, provider/module substitution, broad route
advertisement, and destructive actions without an approval receipt fail closed.
The resulting contract remains provider-neutral: it does not contain a VPS
provider, account, endpoint, credential, lease, or server lifecycle operation.

The inter-Site link now has an explicit external realization boundary. The
compiler emits one `FederationLinkRequirement` that binds the exact
StackInstance, Home and Cloud Sites, Site/node pairs, selected capability and
contract, complete resolved bridge hash, and default-deny outbound policy. An
external fabric authority may return only an
`ExternalFederationLinkBinding` (v2, without a validity window) with opaque
fabric and custody-attestation references. It cannot return transport, address, endpoint, route, credential,
relay, provider-resource, account, region, lease, or lifecycle information.
Generation remains available without that receipt; Apply exposes
`external-federation-link-binding-missing`. Once the receipt exists, the
Product-owned `stackkits-federation-link-executor` receives one exact artifact
per compiler-selected Home or Cloud node. It verifies the sealed request,
artifact digest, Site, node, execution channel and requirement/binding hashes
immediately before calling the injected local operations, which also require
a link lease Home signed (at most 24 hours) to be installed. Apply runs only the link
owner's `EstablishInterSiteLink`, which also installs the node's relay for
the link's one service port (`stackkit-server --mode=federation-dataplane`)
and the unit that restores both after a restart of the node.
It takes down the node's links of earlier bindings, and its readback proves the local half: accepted peer key,
declared flows only, default deny, no default route, no broad/private-subnet
advertisement, no general LAN access, and no Cloud-to-Home inbound authority.
Its result is `configured` and claims nothing about the peer. `stackkit verify`
runs `VerifyInterSiteLink` on each node, which requires the WireGuard
handshake, and then `VerifyInterSiteRelay`, which requires Home's joined-state
listener to answer through the relay. StackKits still does not own the fabric,
transport implementation, endpoints, credentials, provider control plane,
lease, or lifecycle behind the opaque binding.

### Home backup-target ownership

`local-backup-target` is no longer part of the residual
`stackkits-local-runtime` handoff. Basement Kit requires the capability and
therefore selects the dedicated provider/module pair
`stackkits-home-backup-target`; Modern Homelab does not inherit it merely
because its topology contains a Home Site. This is a KitDefinition decision,
not a `context`, target, hostname, or node-count convention.

The module is placed only on declared Control Plane members at the Home Control
Authority Site and receives one exact node-local policy per selected member.
It runs after `stackkits-core-host-bootstrap`: Core creates the declared safe
storage roots, while the Home owner only observes that the exact `backupRoot`
exists as a non-symlink directory with mode `0750`. It cannot create storage,
run backup jobs, discover hosts, access a network, manage a server provider, or
choose an execution channel. Its adapter requires the caller's exact opaque
`(siteRef, nodeRef, executionChannelRef)` binding and returns a matching
per-node Health observation.

This first executable slice establishes the local backup target only. The
shared `backupPolicy` owns schedule/retention/data-class/restore-verification
intent. The local Kopia runtime separately owns repository initialization,
retention execution and owner-custodied encryption; the backup/restore lifecycle
owns signed operation evidence. Scheduling, off-site copies, restore
orchestration and backup success never follow merely from this target
observation. A Modern Homelab may add an explicit
cross-site backup owner later; Home+Cloud topology alone never silently enables
Basement backup semantics.

### Shared Home-site offline-autonomy policy

`offline-autonomy` is a Home-site architecture capability, not a Basement rollout
shortcut and not a consequence of `site.kind: home`. Basement Kit and Modern
Homelab select the same dedicated `stackkits-local-autonomy-policy` provider and
module-single policy manifest because both promise a Home authority that survives
link loss. Cloud Kit does not select this capability. The residual
`stackkits-local-runtime` therefore no longer owns or implicitly supplies it.

The manifest receives only the compiler-owned projection `stackId`, `kit`, safe
`sites`, `controlPlane`, `identity`, `data`, and `failurePolicy`. It contains no
provider lifecycle, management address, credential, socket, network-tunnel, or
general LAN authority. Basement requires local-only enrollment, Home data/control
authority, no Cloud verifier, and zero stale verification. Modern additionally
requires explicit Home and Cloud Sites, exact Cloud verifier coverage, local
continuation during Cloud/link loss, a fail-closed Cloud edge, and explicit policy
for any Cloud data copy.

This is deliberately a generation-only contract. The emitted
`local/autonomy/policy.json` states that runtime enforcement is unverified and
air-gapped installation is not included. A later runtime component must earn the
Apply and evidence claims; the policy renderer cannot manufacture them. Its CUE
contract therefore names `stackkits-local-autonomy-enforcer` as an explicitly
`unbound` future owner, together with the exact artifact, closed operation set,
Home control-authority scope, Health ref, and evidence ref that owner must later
satisfy.

An isolated typed adapter now implements that exact consumption boundary for
both Basement and Modern semantics. It binds the policy to the service-owned
catalog hashes and exact Home Control Authority placement, then separately
denies forbidden cross-Site sessions, enforces link-loss behavior, preserves
local control, and requires a fresh readback of all three under one policy
digest. It rejects Cloud authority widening, an open Modern edge, stale or
partial evidence, and any caller execution channel. The adapter has no product
registration or authenticated operations backend yet, so the CUE owner remains
`unbound` and Apply remains blocked.

### Kit-owned identity authority and verifier distribution

`human-identity-core` and `device-trust-core` remain shared capability
definitions, but no shared Core runtime realizes them. Architecture
v2 uses a separate closed `identityTrust` graph so kit identity cannot be inferred
from legacy `context` or widened through the compatibility `identity` object.
Definitions own logical authorities, credential issuers, audiences, key-set
references, verifier placements, and one-way distribution rules. The compiler
materializes exact Site refs and binds issuer/audience/key-set URNs to `stackId`.
Module inputs never contain selectors, keys, credentials, endpoints, addresses,
provider accounts, or lifecycle authority.

Basement composes a shared Home authority/issuance owner with a Basement-local
trust/verifier owner. Enrollment is LAN-local, all authority and verification
stay Home, and revocation staleness is zero. Cloud owns Cloud human/workload
authority and verification, but its device authority is an explicit external
owner-bound contract; Cloud cannot enroll or issue device credentials. Modern
keeps all enrollment and signing Home-side, places verifier-only instances at
Home and every Cloud Site, and distributes only verification-key references and
revocation state Home-to-Cloud. Reverse distribution, private/signing keys,
credentials, Cloud enrollment/issuance, and general LAN reachability are closed
as `false`.

Enrollment is never granted merely by being on a private subnet.
`#DeviceEnrollmentPolicy` is enrollment by the person: the person signs in with
their own passkey and the entry binds to their Homelab account; home is attested
only by the client's direct reach of the Authority's LAN listener (approved
automatically, with notices and a 24 hour undo), and away enrollment is
confirmed by the person's own enrolled device, otherwise the Owner. It requires a
device-generated key and proof of possession, rate limits, a per-account device
cap, the custody classes `hardware`, `os-protected` and `software`, revocation
that ends sessions, app passes, app OIDC sessions and VPN peers, and the
lifetimes of `#HomelabIdentityLifetimesV1`. Human, device, and workload issuers
remain separate. An enrolled device never removes step-up from a privileged
operation.

The five emitted identity policy artifacts are generation-only. They explicitly
state that runtime enforcement and credential issuance are unverified and that
credential material, JWKS bytes, private keys, endpoints, and transport
realization are not included. Each identity policy module has an exact CUE
`enforcementRequirement` with status `unbound`: Home device authority, Basement
trust verification, Cloud trust/Cloud-owned human and workload issuance, and
Modern Home-to-Cloud verifier distribution all name different future owners,
target scopes, closed operations, Health refs, and evidence refs. Apply carries
`policy-enforcement-owner-unbound` until those owners exist; the requirement is
not itself a runtime target or success claim. HA remains an add-on and must
preserve the chosen kit's trust graph.
These contracts authenticate StackKit access only; they are not a Companion,
SpeechKit, Home Assistant, or general smart-home authority.

The isolated Home device-authority adapter configures the policy behind local
device enrollment, the possession-bound device credential issuer, and device
credential revocation. These are deployment-time configuration operations; an
Apply request does not enroll a particular device or mint/revoke an individual
credential. The CUE operation names say this explicitly. The adapter binds one
exact device issuer to the Home Control Authority, LAN-local enrollment,
bounded credential/session lifetimes, service-owned catalog hashes, and fresh
digest-bound readback. It contains no signing/private key bytes, credentials,
runtime endpoints, remote enrollment, Cloud authority, transport, or provider
lifecycle. Product registration and CUE remain `unbound` until an authenticated
authority backend supplies observable enforcement.

The isolated Basement identity-trust adapter now implements the verifier side
of that boundary without claiming product readiness. It accepts only the exact
`BasementIdentityTrustPolicy`, service-owned provider/module/unit/Health hashes,
the Home Site/node binding, and one device, human, and workload verifier. Its
closed operations configure those three verifier classes and perform a fresh
exact-policy readback; all observations bind one derived policy digest. It has
no enrollment, credential issuance, signing, key bytes, credentials, endpoints,
provider lifecycle, or generic execution capability. The adapter remains
outside product registration and its CUE requirement remains `unbound` until an
authenticated operations backend exists.

Cloud has a separate isolated adapter because its authority is materially
different. It configures only the StackKit-owned human and workload credential
issuers, consumes the external owner-bound device issuer solely as a verifier
reference, configures device/human/workload verification at Cloud Sites, and
requires a fresh digest-bound readback across all five responsibilities. The
artifact now names `cloudDeviceEnrollment: deny` and
`cloudDeviceIssuance: deny` explicitly; it no longer uses an ambiguous blanket
Cloud-issuance label that conflicted with the intentional human/workload issuer
authority. The deployment operation configures issuers; it does not mint an
end-user credential. Device enrollment/issuance, key bytes, credentials,
endpoints, provider lifecycle, Home/LAN authority, and generic signing remain
outside the adapter. Product registration and the CUE owner remain unbound.

Modern uses neither of those adapters. Its isolated two-artifact adapter binds
the jointly hashed trust and verifier-distribution policies, exact Home and
Cloud Sites/nodes, three zero-stale Home verifiers, three partition-bounded
Cloud verifiers, and one Home-to-Cloud distribution per human/device/workload
issuer. The renderer now validates the actual product graph: every principal
must have verifier coverage at every governed Home and Cloud Site, while every
Cloud Site must receive that principal's verification-key reference and
revocation state from Home. This closes an earlier fixture bug that modeled
only one Cloud device verifier and incorrectly rejected the canonical Home
verifiers. The adapter can distribute those two non-secret material classes,
enforce one-way flow, and configure Home/Cloud verification. It cannot sign,
enroll, carry keys or credentials, realize transport, open general LAN access,
or manage a provider. Product registration and CUE remain `unbound` pending an
authenticated backend and fresh operational evidence.

### Shared Home local-ingress and access policy

`local-ingress` and `lan-access-policy` are now owned by the dedicated,
provider-free `stackkits-home-access-policy` provider rather than the residual
`stackkits-local-runtime` umbrella. Basement Kit selects the module-single policy
manifest; Cloud Kit explicitly forbids the Home LAN capabilities and never
selects the module.
Modern Homelab selects the same shared Home module without making it aware of
federation; the Home+Cloud composition rule is carried by Modern's public
native-v2 profile. Its public Preview status does not graduate incomplete
runtime owners.

The compiler does not expose raw `access` or `network` objects to this renderer.
It derives one closed `localReachability` view containing only sorted `local`
routes whose origins are Home Sites, their logical origin refs, the effective
access decision, and non-secret TLS metadata. The projection retains the source
policy exposure (`local-only` versus `remote-private`), authentication class,
Owner remote opt-in, explicit site scope, and default-closed decision. Public, remote-private, and Cloud-origin
routes are omitted. Network configuration, DNS/provider configuration,
credential refs, CIDRs, management addresses, bridge state, runtime networks,
interfaces, and sockets are structurally unreachable.

The deterministic `local/network/access-policy.json` is generation-only. It
does not claim a listening reverse proxy, firewall rule, certificate, interface,
IP selection, DNS/mDNS availability, or runtime policy enforcement. Apply keeps
both the generic `module-apply-support-missing` blocker and the exact
`policy-enforcement-owner-unbound` blocker for
`stackkits-home-access-enforcer`, its Health ref, and its evidence ref until a
separate executor implements those mechanisms.

Every routable v2 service endpoint also declares one catalog-owned
`requiredPrivilege`. Route intent and Modern publication intent must preserve it
exactly. The `admin`, `identity`, `secrets`, `vault`, and `recovery` classes
always compile to human-plus-enrolled-device authentication; a caller cannot
relabel those surfaces as ordinary `user` access. As adopted in
`HOMELAB-IDENTITY-ACCESS-TARGET.md` §6.3, the personal Web Vault accepts a
host-only session issued by the Hub launch of an enrolled device, with the
same device revocation and one-hour away/four-hour home lifetimes. Native Vault
clients that can attach a per-host request header additionally accept a
Hub-issued Pocket ID app OIDC session (`Stackkit-App-OIDC`, a host-scoped
bearer credential minted from a fresh single-use Pocket ID passkey ID token on
an enrolled device, stripped by the router before Vaultwarden while keeping
Vaultwarden's own `Authorization: Bearer` JWT intact, and revoked immediately
with its session, enrolled device, or account; unlike DPoP it is not
possession-bound per request). Both paths work away from home unless
the homelab is local-only, keep Vault administration (`/admin`) excluded, enforce the Vault
household group ceiling (`owners`/`admins`) fail-closed, preserve DPoP
precedence, and retain Owner step-up for privileged actions. Stock Bitwarden
Desktop, Mobile, and Browser Extension builds send no custom header; they carry
the same session in a personal server address from the Hub
(`https://<vault host>/stackkit-app/<session>`, program interfaces only), like the
phone and desktop apps of other applications (`IDENTITY-STACKKITS.md`). This is a
contract and admission guarantee. Replay prevention, revocation enforcement,
session issuance, and the live access decision remain unclaimed until the exact
typed enforcer consumes the artifact and returns fresh bound Health/evidence.

The first isolated `stackkits-home-access-enforcer` adapter now proves that
runtime boundary without changing product readiness. It accepts only the exact
CUE-rendered Home access artifact plus service-owned provider/module/unit/Health
hashes and exact Home Site/node placement. It exposes only the three closed
operations `enforce-lan-access`, `enforce-local-ingress`, and
`enforce-privileged-step-up`, followed by a fresh exact-policy readback. Every
operation and the Health result must bind the same derived policy digest; stale,
partial, substituted, or widened observations fail closed. The adapter remains
outside product registration and the CUE requirement remains `unbound` until an
authenticated operations backend exists, so this is no Apply-graduation claim.

### Explicit Home LAN discovery policy

`lan-discovery` has its own provider-free owner,
`stackkits-home-lan-discovery-policy`, and is no longer supplied by the residual
Local umbrella or the Home access module. Basement Kit and Modern Homelab select
that owner; Cloud Kit forbids it. StackSpec carries the separate
`lanDiscovery.advertiseRouteRefs` allowlist, whose default is empty. A local
route therefore never becomes an mDNS, DNS-SD, or LAN-DNS advertisement merely
because it is reachable.

The compiler resolves only explicitly named routes and requires each one to be
Home-originated, `local`, governed by an effective `local-only` policy, default-closed,
and addressed by a non-`.localhost` host. It then exposes the closed
`homeLANDiscovery` projection: sorted Home Site refs plus route/service/origin,
listener protocol/port/host, and the minimal LAN/default-closed policy proof.
It cannot carry raw network or access objects, providers, credentials, CIDRs,
management addresses, internal target ports, TLS state, bridge data, interfaces,
sockets, or runtime networks.

The deterministic `local/network/discovery-policy.json` is generation-only and
default-deny. LAN DNS ownership, address and interface selection, mDNS/DNS-SD
adapters, runtime enforcement, and runtime evidence are explicitly not included
or unverified. Apply remains blocked until a separate runtime owner earns those
claims.

### Catalog-owned module placement and hardware eligibility

Module placement is no longer equivalent to "every enabled node of a supported
Site kind". A `ModuleContract` may bind a typed `nodeSelection` over Control
Authority Site, Control Plane membership, required roles, and exact labels, plus
`runtimeRequirements` for architecture, minimum CPU/RAM/storage, allowed
virtualization, and mandatory inventory facts. The compiler evaluates these
contracts only against StackSpec topology and the separate attested
`InventoryFacts`; it does not inspect the compiling host or silently downgrade a
requirement. The exact selector and requirement bodies are persisted in the
resolved module and reconstructed from the service-owned catalog during plan
validation.

Native `stackkit/v2alpha2` sizing is module-local. Each selected
resource-bearing module explicitly chooses one declared `computeProfile`; a
module that declares a storage or accelerator dimension explicitly chooses
those profiles too. Profile names such as `low`, `standard`, and `high` are
module-scoped identifiers, not a kit-wide quality promise. They refine an
already selected module and cannot enable another workload, choose a device
class, or be inferred from inventory. The kit-wide `install.computeTier`
graphs remain only in the explicit `stackkit/v2alpha1` compatibility adapter.

The compiler retains the module's architecture, virtualization, and inventory
requirements while applying any stricter profile constraints through this same
placement path. It aggregates only declared CPU, RAM, and storage facts per
target node: host floors use the maximum, reservations add, and recommendation
adds declared recommendation/reservation plus declared headroom. Missing axes
stay unknown and are never manufactured as zero or `standard`. ResolvedPlan
binds the selected profile bodies and hashes plus the aggregate demand so plan
validation detects catalog or plan drift. A declared-capacity browser result is
still not host compatibility; Apply requires the normal attested preflight.

Application profiles now reuse the existing Core floors as a deliberate
Kombify hosting policy. These are absolute requirements for the host, not
benchmarks or storage reserved for user content:

| Selected profile | CPU / RAM / host storage | Basis |
| --- | --- | --- |
| Core Standard/High | 2 / 4 GiB / 20 GiB | Existing platform policy |
| Standalone Core Low | 2 / 2 GiB / 10 GiB | Smaller resource profile of the complete standalone core |
| Immich Standard/High | 2 / 6 GiB / 20 GiB | Pinned upstream CPU/RAM; platform storage policy |
| Immich Lite Low | 2 / 4 GiB / 10 GiB | Pinned upstream RAM with ML omitted; smaller platform storage policy |
| Files, Vault, Smart Home Low | 2 / 2 GiB / 10 GiB | Smaller platform policy |
| Files, Vault, Media, Smart Home Standard/High | 2 / 4 GiB / 20 GiB | Standard platform policy |

The Immich CPU/RAM requirements come from the
[v3.3.4 requirements](https://github.com/immich-app/immich/blob/v3.3.4/docs/docs/install/requirements.md).
The other application floors are Kombify starting configurations, not numeric
manufacturer minima. Module RAM reservations remain additive. A Core Standard
plus Immich host therefore has a floor of 6 GiB rather than 10 GiB; observed
capacity must still satisfy the aggregate reservations. No profile promises
transcoding concurrency or photo-import throughput. Immich's 8 GiB whole-host
recommendation is not encoded as an additive app recommendation.

**Resource evidence.** Every profile resource block carries `provenance`
(`measured | upstream | policy`, `#ResourceProvenanceV1`). Measured values come
only from lifecycle receipts: a producer lane samples per-container memory and
CPU after named phases and writes a `resources` object
(`schemas/stackkits-resource-sample-v1.schema.json`) into the cell receipt;
cells that only measure carry `evidenceScope: "resource-measurement"` and never
grade OS support. Every import validates `resources` and drops a malformed
object with a warning. `scripts/compat/resource-evidence.mjs` maps each
container to the planned module profile whose workload owns its Compose project
(`stackkit-<workloadRef>[-<nodeRef>]`) and whose `components` list its Compose
service, reports every other container as unmatched in
`docs/data/resource-evidence/index.json`, and writes per-profile observations
and a summary to `docs/data/resource-evidence/<moduleId>/<profile>.json`.
`mise run compat:resource-proposals` refreshes that evidence and proposes
measured `reservation` and `recommended` budgets in
`docs/data/resource-evidence/proposals.json` (rule in
`scripts/compat/bind-resource-evidence.mjs`), printing the CUE lines to apply;
it never edits CUE. `mise run compat:check` fails when the committed evidence
or proposals are stale. The bundlegen provenance gate requires a supported
application profile to back `reservation` and `recommended` with `measured` or
`upstream` provenance; `hostFloor` stays the Kombify support floor and may be
`policy`. The gate warns until the measured values are bound, then it fails
the bundle.

Admission also needs the applicable CPU instruction-set and filesystem
requirements; numeric floors alone do not establish runtime compatibility.
For Full Immich on amd64, every observed CPU must provide x86-64-v2. Linux
inventory reads the exposed CPU flags; incomplete observations stay unknown and
a fresh unknown observation clears a previous level. Arm64 does not acquire an
x86 requirement, and Immich Lite omits the ML component that requires it.
Both Immich profiles require persistent local POSIX storage with Unix ownership
for their PostgreSQL data. The host observer resolves the exact data path and
reads its Linux mount; unresolved paths and ambiguous mounts stay unverified,
while known network, non-POSIX, or ephemeral filesystems cannot satisfy this
profile. This filesystem classification does not prove available capacity or
writability. The Core host-bootstrap adapter also observes the actual Docker
data root on the fixed local socket before preparing storage directories; a
different daemon data root cannot reuse the declared path's admission facts.
This adapter's `host.bootstrapRuntime` contract explicitly requires rootful
Docker. A rootless request is rejected during projection rather than inspected
through the rootful socket. The Docker executable still belongs to the local
operator's trusted tool installation; this observation is not binary attestation.
The native Core renderer and its local Kopia source use the opinionated
`/var/lib/docker` data root and `/var/lib/docker/volumes` mount layout. A
separate local disk may be mounted there, but an alternate Docker data root is
outside this native bootstrap contract and is rejected; this does not narrow
the generic `system.container` schema or other adapters.
The public profile catalog exposes these declarations through the existing
planner, CLI and MCP surfaces; only target inventory can satisfy them.
The storage column excludes photo libraries, media, data growth, backup copies,
and restore staging. Those need their own explicit capacity budgets.

An explicit `DataBinding.capacityDemand` is a CUE-owned additional/new-data
budget. Its `initialGiB`, monthly growth, horizon, and reserve produce the
projected and required GiB values; omitted demand stays unknown. ResolvedPlan
admission reserves that budget once per actual `(binding, node)` placement and
does not multiply it by data classes, declared replicas, or duplicate workloads.
For local storage, the attested `storageCapacity` fact must identify the exact
resolved `storage.dataRoot` or container `system.container.dataRoot` filesystem;
generic root-filesystem free space and remote/NFS storage remain unverified.
This is a data-budget check in addition to module minima and does not claim
capacity for backup snapshots, staging, rollback, or restore copies.

This boundary is the foundation for the provider- and device-neutral OS
compatibility matrix: a matrix result names the same normalized OS facts used for
host admission, while architecture, kernel, runtime, virtualization, and hardware
remain diagnostics. Plan-only validation retains the inventory hash, not the raw
inventory document, so apply still requires an exact `CurrentResolution`
recompile when source provenance matters.

The OS-only public status document and its closed unverified reason codes are documented in
[OS_COMPATIBILITY.md](OS_COMPATIBILITY.md).

### Logical workload selection

Application choice is not a KitProfile capability and is not a caller-selected
module. Each KitDefinition declares which logical workloads are required,
defaulted, optional, or forbidden. StackSpec may select only the logical
workload ID, one catalog-owned alternative, typed placement, declared public
settings, and secret references. Provider, module, runtime, route, health, and
setup implementation identity remain internal catalog authority.

Legacy bootstrap intent has no separate ResolvedPlan bag. The L1/L2 platform
lifecycle maps only to `install.platform.setupPolicy.platform`. Application
setup depth is the required `install.bootstrapLevel` (`clean`, `identity` or
`tailored`, no CUE default) with optional provenance
`install.bootstrapLevelSource`, overridable per workload through
`workloads.<id>.bootstrapLevel`; `install.mode: bare` clamps every level to
`clean`. The ResolvedPlan records the applied level and its provenance on
`install` and on every workload, and that applied plan is the only authority
automatic setup reads. The selected workload then binds its exact
catalog-owned `alternative.setup` mode, owner, and action allowlist; the
catalog mode is a module capability fact, the bootstrap level the execution
gate. A spec written before this cutover carries the retired
`install.platform.setupPolicy.applicationDefault` and fails validation until
`stackkit migrate --bootstrap-level` maps it (`bare`/`manual` to `clean`,
anything else to `identity`, source `upgrade_migrated`). A Cloud Kit spec of
that age also names the access policy of its Pocket ID and TinyAuth routes
privilege `identity`; once the Owner has set `ownerRemoteOptIn` on it, the same
command moves it to `sign-in`. When such a spec still waits for the Owner's
decision on a privileged route, `stackkit init <kit> --candidate-spec` accepts
exactly one replacement per choice: the settled policies, no
`access.<policy>.lanStepDown` and the result of that migration. Every other
difference is refused. Legacy `full_auto`, `guided`, and `minimal` selectors, arbitrary
commands, credential envelopes, and provider bootstrap lifecycle are not
native-v2 authority.

Legacy branding is likewise not a stack-global or provider-facing settings
bag. Only the public `brand-color` and `dashboard-title` keys may be selected,
and only when the chosen UI workload alternative declares them in its settings
allowlist. The compiler binds those same values to that alternative's exact
catalog-owned workload module and render units. They cannot select another
module, carry secret material, or affect runtime/provider ownership.

Every module has one closed role: `foundation`, `platform`, `workload`, or
`operations`. A workload alternative must bind exactly one `workload` module
owned by its catalog adapter, an allowed runtime kind and delivery, one service
endpoint and health contract, compatible Site kinds and data classes, and only
inputs declared by that module. Photos declares `immich-owner-bootstrap`,
Files declares `cloudreve-owner-bootstrap`, Media declares
`jellyfin-owner-bootstrap`, Vault declares `vault-owner-invite`, and Smart Home declares
`home-assistant-owner-bootstrap` as module-owned,
on-demand actions through the same setup lifecycle stage. An action is
executable only when its selected adapter registers native support; declaration
alone does not make other adapter handoffs executable.

The compiler selects the declared workload and persists its placement and
module-local profile in the ResolvedPlan. Generated bundles and distribution
hashes carry that same contract. Apply readiness additionally requires the
observed host and capacity facts. Native Photos, Files, Media, Vault and Smart Home setup use the
exact signed Apply, application bundle and local Owner binding. Their shared
CLI/MCP operation and State Console action read the same setup metadata, and
credentials stay in a private local file. Home Assistant requires an actual
owner/admin credential login, version and running-state readback; personal
onboarding remains separate. A completed receipt from an earlier Plan or Apply
remains historical evidence.

The Console prepares an unapproved setup request with the application's
credential-file path. It cannot manufacture Owner approval: the registered
operation still requires explicit confirmation and Owner approval before CLI
dispatch. Missing or failed connector results remain unavailable. Photos checks
the applied API version both before setup and after owner readback, so a missing
or changed final version cannot become a signed success receipt.
Home Assistant's setup adapter is pinned to the deployed release's
[login-flow implementation](https://github.com/home-assistant/core/blob/2026.9.4/homeassistant/components/auth/login_flow.py)
and [token revocation contract](https://github.com/home-assistant/core/blob/2026.9.4/homeassistant/components/auth/__init__.py).
Its onboarding and credential-login sessions are temporary and both are revoked
through the bounded cleanup path.
Immich setup similarly owns its temporary session: failed bootstrap closes it,
and native setup or the legacy identity handoff closes it after its last use.
A cleanup failure remains an explicit setup failure rather than a success
receipt.

Files shares the pinned Cloudreve owner adapter with the legacy Files session
bridge, while native setup does not require that bridge or PocketID handoff.
It verifies version, password login, current-user identity and an admin-only
API readback before revoking its temporary session. Its receipt establishes the
administrator account; storage policy, quotas, registration and sharing choices
remain application settings. The [Files owner guide](../use-cases/files/agent/owner-setup/SKILL.md)
uses the same credential fields and native command as the Console metadata.

Media prepares or verifies an explicit Jellyfin administrator through the pinned
startup and login APIs. Password login always identifies the temporary StackKit
client, and authenticated user-policy and server-info readback precede session
revocation. Only an explicit completion request closes the startup wizard. The
[Media owner guide](../use-cases/media/agent/owner-setup/SKILL.md) keeps library
paths, household viewer permissions and client playback separate from the
administrator receipt. Backup of server configuration does not prove that every
external media library is protected.

Vault uses its signed Apply-bound administrator-token custody to prepare the
owner's invitation on the pinned Vaultwarden API with public signups closed.
Only a bounded identity/status readback is retained. The signed setup receipt
records preparation; it cannot complete the personal account, handle client
encryption keys or claim usability. The temporary admin cookie is logged out
and cleared, without claiming revocation of Vaultwarden's stateless JWT.
The [Vault owner guide](../use-cases/vault/agent/owner-setup/SKILL.md) places
master-password creation and the save/sync/lock/unlock/read check in the official
client, followed by separate backup and isolated-recovery evidence.

### Service endpoints and Modern publication backends

A route or Modern publication cannot invent an upstream from a module name and
port. Routable render units declare catalog-owned service endpoints with service
identity, allowed ingress protocols/exposures, upstream protocol and target port,
origin selector, data-class/locality requirements, and health contract. The
compiler resolves that endpoint to exact Sites, nodes, and render instances.
Each ordinary service route now references a compiler-owned backend pool whose
identity is derived from the complete selected membership. The pool persists the
catalog module/unit, selector, upstream protocol, target port, and only logical
`siteRef`/`nodeRef`/`instanceRef` members. Current renderers receive only the
closed `authority-bound-service-route-list-v4` projection. It includes the exact
capability ID and route-relative `access`, `transport`, `edge`, or `egress` role,
plus safe TLS profile/issuer IDs or the external-custody owner. Provider/module
realization metadata, addresses, daemon or socket bindings, TLS credentials, and
observed health evidence are excluded.
Changing, omitting, or relabelling a backend member rotates or invalidates the
pool identity and is rejected even when an altered plan is rehashed.

Origin selection is a catalog policy, never a context or provider decision.
`single-site` and `control-authority-site` retain one exact Site anchor.
`multi-zone` selects every matching resolved node-local instance across the
declared Site kinds and requires at least two site-scoped node failure domains;
it may therefore span several nodes inside one Basement or Cloud Site.
`edge-pool` selects every matching instance whose node has the explicit `edge`
role; it does not imply Cloud placement. The policy declares minimum Site,
Site-failure-domain, and node-failure-domain spread, and the resolved route
persists the exact sorted Site set plus compiler-observed failure-domain set.
Only Modern Homelab may use a selector with `minSites > 1`; Basement and Cloud
remain single-Site but multi-node. Data locality, reachability, health gates,
and backend membership are validated for every selected Site and member.

Each ordinary route also owns a compiler-derived health gate bound to that exact
route, backend pool, source module health contract, upstream protocol/port, and
every selected backend member. A matching HTTP or TCP source contract becomes a
closed probe descriptor; unsupported or mismatched contracts remain resolvable
as `contract-only` and never imply execution. The older unbound v2/v3 route input
types are no longer accepted by the CUE, compiler, API, or renderer boundary.
The current v4 projection always carries the narrow `healthProbe` and reachability
authority together, so an external egress cannot be relabelled as a Cloud edge
and an edge cannot acquire external Home custody. Internal gate identities,
provider/address/credential data, and observed status remain unreachable.

For Apply, an executable aggregate route gate is deterministically partitioned
into one Health requirement per exact backend member and bound to that member's
existing Runtime requirement. The shared provider-free executor contract carries
only that Runtime ID, exact Site/node placement, route and pool identity, and the
address-free HTTP/TCP probe. It cannot discover an endpoint or choose a runtime.
Each Runtime owner must explicitly accept and verify its route probe; the Immich
selected-PaaS owner is the first concrete consumer. Other owners stay fail-closed
until they implement the same explicit contract. HTTPS remains `contract-only`
until an executor-private contract can bind SNI, peer identity, and trust roots;
StackKits does not weaken it to a generic TCP check. Contract-only descriptors
continue to block Apply with `health-gate-not-executable`.
The current `authority-bound-service-route-list-v4` projection carries
`originSelector`, the exact `originSiteRefs`, the closed resolved selection
proof, and the route-relative capability authorities. Older route-list value
types are not accepted at this renderer boundary; a consumer cannot downgrade
a multi-Site route by fabricating a legacy `originSiteRef`.

For Modern Homelab the public listener and protected backend are deliberately
different contracts. For example, an edge listener may expose `https:443` while
the only allowed edge-to-home flow is the selected endpoint's `http:2283` plus
its exact data classes. The ResolvedPlan publication records both sides and its
module/unit/backend pool. `management-only` overlays cannot carry publications or
data flows, broad routes remain forbidden, and TLS passthrough is unavailable
while edge authorization or rate limiting depends on edge termination.
Bridge publications intentionally remain single-source-Site contracts and fail
closed for multi-zone or edge-pool service endpoints until the bridge contract
is separately versioned; a route pool never widens cross-Site authority.

Each publication also carries a compiler-derived access decision. It must bind a
public, authenticated policy and the exact allowed HTTP method set. Every selected
edge-to-origin flow is a subset of that method set; a private/LAN policy,
`authentication: none`, or a widened method fails before rendering. Endpoint data
authority intentionally uses the same stable `serviceRef` as the endpoint identity,
so a publication cannot silently switch to a second data binding.

Public WebPKI is a separate catalog-owned capability/provider/module chain with
an authenticated node-local runtime seam. Its operation-shaped artifact
contains the exact TLS profile, ACME issuer policy, renewal health reference,
sensitivity-typed logical material slots, Cloud target, and matching public
HTTPS routes. The Product Runtime binds the sealed request and artifact
digests, Site, node, and execution channel into a stable idempotency policy
digest, then captures one evaluation time before it admits materialization,
renewal, and fresh readback. ACME credentials,
certificate/private-key bytes, DNS mutation, provider resources, and
server-provider lifecycle remain construction-owned by the external Operations
implementation and cannot enter the artifact or caller request.

Home-internal PKI follows the same separation without importing Cloud/WebPKI
semantics. It is selected only by explicit `internal-pki` capability intent and
generates a Home-scoped contract with exactly one root-CA authority on the
single explicit control member. The authority binds the Stack trust domain,
root role, CA/path-length constraints, signing usages, and key algorithm.
Every governed Home target receives only the public trust-root slot; CA signing
custody is never fanned out to workers. Leaf issuance remains a separate,
explicitly unbound contract whose subjects and SANs must be compiler-derived
from exact services and routes, with `CA=false`, bounded usages, and fresh
fingerprint/serial/validity evidence. The artifact contains no material bytes,
credentials, endpoints, or host inventory. Multi-controller Home PKI therefore
fails closed until a distinct CA-authority selection/HA realization is defined,
and Apply remains blocked until authenticated root, leaf, rotation, and
postcondition owners are bound.

Modern origin mTLS has an exact provider-free, authenticated node-local Runtime
owner. For every publication, the compiler binds explicit
`{nodeRef, instanceRef}` pairs rather than independently sorted node and
instance sets. One artifact per Home origin node carries only that node's
selected local backend, TLS 1.3 SNI, possession-bound Home workload issuer, and
the configured one-way Cloud-verifier references. The executor binds the
sealed request and artifact digests, Site, node, and execution channel before
calling the closed bind/remove/verify operations. Fresh local readback must
match the exact module, unit, backend instance, protocol/port, SNI, issuer,
audience, verification key set, certificate/public-key/serial identity,
credential lifetime, and local configuration/revocation state.

This owner proves only the Home-side proxy and credential postcondition. It
does not prove Cloud-verifier readiness and cannot carry private/signing
material, reverse authority, endpoints, credentials, provider lifecycle,
leases, proxy implementation, or general LAN access.

The matching Cloud-side service-publication owner is separately executable on
the exact compiler-selected Cloud edge nodes. Its one-per-node artifact carries
only the closed public host/path/method, access, TLS, rate-limit, backend
module/unit/node/instance, origin-identity, data-binding, and Health-gate
references. When the selected endpoint exposes a matching executable HTTP or
TCP health contract, the compiler also adds an address- and credential-free
probe derived from that exact contract. The Product Runtime binds the sealed
request and artifact digests, Site, node, and execution channel to a captured
UTC evaluation time, then admits only apply, obsolete-removal, and verification
operations. Fresh readback must prove that the exact publication is configured
default-closed with origin mTLS, origin identity, TLS, authentication, and rate
limiting bound. Verification additionally requires exactly one fresh healthy
edge-to-origin readback for every declared `{nodeRef, instanceRef}` pair.
Missing, additional, foreign, stale, or unhealthy backends fail closed; Apply
or obsolete-removal observations cannot satisfy the Health gate. HTTPS
backends remain contract-only until an executor-private binding supplies SNI,
peer identity, and trust roots.

Both former publication `runtime-owner-unbound` blockers are therefore
retired. DNS mutation, certificate issuance, credentials, provider lifecycle,
leases, endpoints, transport implementation, general LAN access, Cloud
verifier readiness, and unsupported backend Health remain separate fail-closed
authorities. Public edge TLS materialization is likewise a separate hash-bound
authority; a generic module contract cannot hide or replace any of these
boundaries.

### Executable render instances

The resolved plan keeps each logical render-unit contract and its logical output
bindings unchanged, but materializes the exact executions that a renderer is
allowed to perform:

- A `module`/`single` unit has exactly one locality-free instance named
  `<unitID>-logical`. It retains the logical artifact ID and output path and MUST
  NOT invent a site, node, daemon, or implicit first-node placement.
- A `node-local` unit has an exact instance for its resolved placement: one exact
  node for `single`, one instance for every resolved node for `one-per-node`, or
  one instance for every resolved daemon binding for `one-per-daemon`. Node-local
  instance IDs and locality fields are plan-owned, not renderer choices.
- Every instance output maps one-to-one to a concrete generation artifact.
  Node-local artifact IDs use
  `<logicalArtifactID>-instance-<instanceID>` and their paths are
  `instances/<moduleID>/<instanceID>/<logicalOutput>` relative to
  `generation.outputRoot`. Every generated artifact has an exact owner: either
  `{kind: "plan"}` or `{kind: "render-instance", moduleRef, unitRef,
  instanceRef, outputRef}`.

The renderer is invoked exactly once for each explicit instance and receives its
immutable ID, scope, output contracts, and optional locality. It may read the
defensive logical site/node sets needed by a module-scoped aggregate renderer, but
it MUST NOT derive execution cardinality, select a first node, reinterpret daemon
bindings, change artifact identity or paths, or widen placement.

### Stage 1 OpenTofu wrapper roots

ADR-0045 Stage 1 executes every generation-time Compose artifact through an
OpenTofu root that embeds the byte-identical Compose payload.
`internal/architecturev2renderer/compose_payload_opentofu.go`
(`RenderComposePayloadOpenTofu`) is the one generic wrapper; the Basement core,
Basement core Lite, Cloud core, Cloud standalone core and joined Cloud core
`opentofu` units (and the Basement Terramate `main.tf`) run their module's
unchanged Compose pipeline for the same unit and wrap its bytes. The joined
Cloud core renders its root with project `stackkit-cloud-core-joined` and
resource prefix `cloud_core_joined`.

- Root location: the executor installs the generated `main.tf` at
  `.stackkit/runtime/<runtime>/opentofu/main.tf`, where `<runtime>` is the
  native runtime directory of the module (`basement-core` for Basement core
  and Lite, `cloud-core`, `cloud-core-standalone`). OpenTofu state lives in
  that directory and is captured by the executor-state checkpoint store.
- The root writes `../compose.yaml` (mode `0600`) and runs
  `docker compose --project-name <project> -f <runtime>/compose.yaml up -d
  --wait --wait-timeout 600` from `<runtime>`, with the project names the
  earlier releases used (`stackkit-basement-core`, `stackkit-cloud-core`,
  `stackkit-cloud-core-standalone`). Destroy runs `down` without volumes.
- Resources (deterministic names, `<prefix>` is the unit's resource prefix,
  for example `basement_core`, `cloud_core`, `cloud_core_standalone`):
  `local_file.<prefix>_compose` writes the payload;
  `terraform_data.<prefix>_up` holds the payload (and `.env`) digests in
  `triggers_replace` and runs only the create-time `up`;
  `terraform_data.<prefix>_lifecycle` has no triggers, depends on
  `<prefix>_up` and runs `down` only on destroy. A payload or `.env` change
  therefore replaces only `<prefix>_up` and runs one `up`, which recreates
  only the changed services; `down` runs only on
  `tofu destroy`, before any other resource goes. Rollback replays a payload
  with `-replace=terraform_data.<prefix>_up`. A state from the earlier
  single-resource root (`terraform_data.<prefix>`) upgrades without `down`:
  the removed block has no destroy provisioner left, so the old resource is
  dropped and the new `up` is a no-op.
- Adoption: on an existing native install the root rewrites identical bytes to
  the same file and project, so `up` is a no-op and no container is recreated.
- Environment: the root sets `STACKKIT_CUSTODY_DIR`
  (`<runtime>/../../custody`); every other Compose interpolation variable
  (owner email, stackkit-server user) must come from the environment the
  executor gives the `tofu` process (`NativeComposeRuntime.ComposeEnvironment`).
- Provider pin: `hashicorp/local` `= 2.9.1`. The root carries
  `required_version = "~> 1.12.0"`, which OpenTofu 1.12 and later ignore in
  `.tf` files. The packaged `tofu` (`scripts/release/fetch-opentofu.sh`) decides
  the version, and the line stays fixed so that a new bundled OpenTofu does not
  change existing roots.
- Workload bundles (Immich, Jellyfin and the other selected-PaaS bundles),
  the Kopia source policy and the runtime adapters are target-neutral
  `native-config` units; their Compose projects are materialized by the
  executor at apply time under `.stackkit/runtime/applications/<project>/`
  with a `.env` file. The executor wraps those with the same function, not
  the generator: `ComposePayloadSpec.EnvFile` passes `--env-file` and adds
  `filesha256` of the `.env` to `triggers_replace`, so a changed secret
  reapplies the project while the `.env` content never enters `main.tf` or
  OpenTofu state. `ComposePayloadSpec.NoWait` drops `--wait` for a project
  with a component that may run degraded, as the native `up` does. Generated
  core roots set neither field and are unchanged.
- `TestComposePayloadOpenTofuEmbedsTheByteIdenticalComposeArtifact` parses each
  twin with the HCL parser and asserts the evaluated `local_file` content
  equals the Compose artifact rendered from the same canonical-plan unit.
- `TestComposePayloadOpenTofuPayloadChangeRunsUpWithoutDown` applies a root
  with a real OpenTofu and a recording stand-in `docker`, changes the payload
  and asserts the plan replaces only `<prefix>_up`, `docker` saw `up` twice
  and `down` never, and `tofu destroy` runs `down` once. It runs when
  `STACKKIT_TOFU_BINARY` and `STACKKIT_TOFU_PROVIDERS_DIR` are set.

### OpenTofu runtime executor (Stage 1)

ADR-0045 makes OpenTofu the execution standard.
`internal/runtimeexecutor/opentofu` is that executor for the wrapper roots
described above and the only one that applies a generated plan.
`internal/runtimeexecutor/nativehost` holds the host steps around it (see
[Execution folders](#execution-folders-adr-0045-structure-rule)).

- **The `compose` target is not applied.** `stackkit generate` and
  `stackkit apply` refuse it with `generation_target_not_applied` before the
  generated files or the homelab change, and the workload, edge and federation owners refuse
  it again on their own (`opentofu.RequireAppliedGenerationTarget`). `resolve`
  and `plan` still accept it, and `status`, `verify`, `drift detect`, backup,
  restore and `remove` still read a homelab that an earlier release applied
  with it. Such a homelab moves by setting `generation.target: opentofu` and
  running `generate` and `apply` with the installed release, then upgrading.
  The first OpenTofu Apply takes over the same Compose project, so containers
  with unchanged definitions and all data stay.

- **Selection.** Two registrations per Core module match the runtime target
  whose `unitRef` is `opentofu` (target `opentofu`) or `terramate` (target
  `terramate`). The registry matches whole selectors, so
  `opentofu.DefaultModuleBindings` is the closed module list
  (Basement core Lite, Cloud standalone core, Cloud joined core); new
  OpenTofu units extend it. No registration has `unitRef: compose`.
  Workload, edge and federation owners have one selector under every target,
  so they read the generation target from the request's plan-owned
  `resolved-plan` artifact (`nativehost.GenerationTargetFromArtifacts`) and
  refuse a target that is not applied.
- **Root.** The executor accepts exactly one `opentofu`/`hcl` artifact owned
  by the target (under `terramate`: the `main.tf` and `stack.tm.hcl`
  `terramate`/`hcl` artifacts of the unit) and installs it as `main.tf` (mode
  0640, the stack file beside it) in `.stackkit/runtime/<runtime>/opentofu/`.
  The `tofu` process gets the native Compose interpolation environment, so
  `local-exec` resolves the same variables the native executor supplies.
- **Run.** Through `internal/tofu` with the packaged binary: `tofu init
  -input=false -lockfile=readonly`, `tofu plan -input=false
  -detailed-exitcode -out=tfplan`, and
  `tofu apply -input=false tfplan` when the plan has changes. State stays in the
  root as the local-backend `terraform.tfstate` (0600). A distinct key derived
  from stable Owner custody and the portable root identity encrypts state and
  saved plans with AES-GCM; host `TF_ENCRYPTION` is removed. Existing plaintext
  state and its local backup are encrypted through an isolated temporary local
  backend and atomically replaced before the enforced plan, including when the
  resource graph has no diff. A cancelled migration leaves the old bytes for a
  retry, while missing or different custody fails before native mutation. The
  executor never writes the key to HCL, state, observations, receipts or error
  diagnostics. Executor-state checkpoints therefore capture and restore the
  encrypted bytes without needing to decrypt them. Checkpoints made by the
  earlier 1.11.5 runtime can still restore plaintext state; the current
  executor performs the same migration before its next plan. Binary
  downgrade is outside the supported recovery path. The executor never runs
  a refresh-only plan, `-replace`, or destroy. The apply observation (exit
  codes, plan summary, state digest, verify result) is written to
  `stackkit-apply-observation.json`; its digest is the runtime observation
  digest.
- **Native side steps.** The Core Apply has steps a Compose payload cannot
  express. Before `tofu` runs, the executor runs the native preparation
  (origin provisioner check, stackkit-server staging); after apply it runs the
  native completion against the Compose file OpenTofu wrote (stackkit-server
  recreation, step-ca reload, PocketID owner realization, and the reconciling
  `up` that binds TinyAuth). Both come from the native operations
  (`nativehost.NativeComposeRuntime`).
- **Verify.** The native Verify of the module runs against
  `.stackkit/runtime/<runtime>/compose.yaml` after the executor proves it holds
  exactly the root's `local_file` payload: the pinned service set through
  `docker compose ps`, every governed probe, and the PocketID owner binding.
  Public `stackkit verify` (and the backup and restore post-verify that reuse
  it) accepts the Basement and Cloud Core runtimes on the `opentofu` and
  `terramate` units: it derives the Compose payload from the governed `main.tf`
  with `ExtractComposePayload` and requires the installed root `main.tf` to
  equal that artifact, the runtime `compose.yaml` to equal the payload, and
  the root to hold state.
- **Offline providers.** Release archives ship a filesystem mirror in
  `providers/` beside `tofu` (`scripts/release/fetch-opentofu-providers.sh`;
  the Debian package installs it at `/usr/local/lib/stackkit/providers`). Its
  canonical manifest pins `hashicorp/local` 2.9.1, `coolify-terraform/coolify`
  0.1.42 and `kreuzwerker/docker` 4.7.0 (used only by roots of modules opted
  in to ADR-0045 Stage 2 native rendering through `STACKKIT_OPENTOFU_NATIVE_MODULES`)
  for the five release platforms, verifies each upstream archive `zh:` against the published
  SHA256SUMS, and verifies the unpacked package's whole-directory `h1:`. The
  bundle carries a deterministic lock with all five `h1:` and `zh:` hashes.
  Before any root write or process, the executor validates the installed
  manifest, lock, and current-platform package, then imports that lock into
  provider roots. Provider-free `terraform_data` contract roots receive a
  stable comment-only lock. The generated CLI configuration declares only
  the filesystem mirror, so no direct installation method exists, and it removes host
  `TF_PLUGIN_CACHE_DIR`, `TF_CLI_ARGS*`, and CLI-config overrides. The mirror
  resolves from `STACKKIT_TOFU_PROVIDERS_DIR`, else `providers/` beside the
  executable. A missing or altered manifest, lock, package, mirror, or binary
  fails closed before any root write.
- **Workload roots.** Under `opentofu` and `terramate` the ten selected-PaaS
  workload bundles run through `opentofu.WorkloadOperations`,
  which wraps the native standalone Compose owner. The native preparation
  (`PrepareWorkloadCompose`) validates the bundle and persists `compose.yaml`
  and the private `.env` (0600) under
  `.stackkit/runtime/applications/stackkit-<workloadRef>-<nodeRef>/`. The
  executor renders `main.tf` around that Compose
  file (`RenderComposePayloadOpenTofu` with `EnvFile: ".env"`) in the graph's
  runtime root `.../applications/<project>/opentofu/`, runs init, plan and
  apply there, proves the runtime
  Compose file holds the payload, and runs the native completion
  (`CompleteWorkloadCompose`: Wings recreation for the game node, blocking
  component and HTTP readiness) and the native observation unchanged. The
  `tofu` process gets `LANG=C`, `LC_ALL=C` and the native project name.
- **Edge and federation contract roots.** The Cloud public edge, federation
  link and bridge origin mTLS owners have no Compose project. Under `opentofu`
  and `terramate` their registrations wrap the native executor
  (`WithProductOpenTofuContractRoot`, `ContractRootExecutor`): the native
  owner operation runs first, byte for byte; after it succeeds the executor
  writes `.stackkit/runtime/modules/<moduleRef>/opentofu/main.tf`, one
  `terraform_data` resource whose `triggers_replace` is the digest of the
  owner's contract artifact, and applies it, so OpenTofu state records the
  contract the owner applied. The root starts no process because no CLI
  entrypoint re-applies a single owner safely from `local-exec`. The
  federation control agent and bridge publication are Homelab process
  owners, registered only through a bound execution channel; their roots are
  not materialized by this executor.
- **State custody.** Executor-state snapshots for the `opentofu` and
  `terramate` targets capture every root's `terraform.tfstate`, `main.tf`, and
  `.terraform.lock.hcl` as signed blobs (`runtimeOpenTofu`): Core roots with the runtime
  `compose.yaml`, verified against the governed artifacts; workload roots
  (`applications/<project>/opentofu`) with the runtime `compose.yaml` and the
  private `.env`; contract roots (`modules/<moduleRef>/opentofu`) with state
  configuration and provider-free lock only. Older Owner-signed checkpoints
  without a lock remain admissible; coordinated rollback derives the compiled
  provider or provider-free lock from their captured configuration before its
  readonly init. A missing lock in every new capture is rejected.
  `CollectOpenTofuRootStates` finds every root through
  the root marker (`kind` is `workload` or `module` for executor-materialized
  roots, absent for Core roots) and `Recover` restores them before the
  StackSpec commit point. Compose snapshots are byte-identical to before. The
  upgrade checkpoint derives its target from the plan and now seals for
  `opentofu` and `terramate` installs too: the Core profile selects the Core
  root `main.tf` as the governed Core artifact and
  `architecturev2renderer.ExtractComposePayload` recovers the embedded Compose
  payload from it, so the Kopia managed-volume check and the Core profile are
  exactly those of the `compose` target for the same plan. The managed-volume
  check compares the Kopia allowlist with the union of the managed volumes the
  Core Compose project and every selected workload project (the policy's
  application volumes, read from the applied
  `.stackkit/runtime/applications/<project>/compose.yaml`) declare and mount,
  so a checkpoint on a host with workloads seals. The capture binds
  the Core root configuration to that artifact and its runtime `compose.yaml`
  to the payload. The restore activation recovery graph carries
  `renderTarget`, points each Compose runtime at the runtime `compose.yaml` its
  root writes and binds that root's `terraform.tfstate` digest
  (`statePath`, `stateDigest`); activation verifies the state beside the data
  and the checkpoint `Recover` restores it. Compose graphs stay byte-identical.
  A historical generation without its attested plan checkpoints only the
  `compose` target.
- **Not wrapped.** The Kopia runtime, the runtime adapter projects, the
  Marketplace Coolify installation and own applications have no OpenTofu root;
  their native owners run them under every target.

### Execution folders (ADR-0045 structure rule)

The runtime-target seam is the Product runtime-owner registry
(`ProductRuntimeOwnerRegistry` in `internal/architecturev2`). Registrations
match whole selectors, and the selector's `unitRef` names the runtime target
(`opentofu`, `terramate`); the CLI binds every registration in
`cmd/stackkit/commands/architecture_v2_product_runtime.go`. There is no second
target registry. Executor code lives in named folders:

| Folder | Role |
| --- | --- |
| `internal/runtimeexecutor/opentofu` | The executor of generated plans (ADR-0045): the `opentofu` and `terramate` units, workload roots and contract roots. |
| `internal/runtimeexecutor/nativehost` | Host operations around it: the shared halves (Compose prepare and complete, native Verify, project naming, generation-target reading), the native host owners that have no OpenTofu counterpart, and the start of own applications. It does not apply a generated plan. |
| `internal/extensions/coolify/platformdeploy` | Coolify API client of the optional Layer-3 extension (`ADR-0054`), used for the Marketplace, `servicecontrol` and the StackAction supplemental-node and platform-app paths. Shared deployment contracts live in `internal/deploymentcontract`. It uses only inline SSH keys from the resolved access profile and never reads a key file. Curated workloads never pass through it: they run via OpenTofu Stage 1 over Docker Compose (`#AppModuleV3`). |

The native Compose Apply that `nativehost` held as fallback S-F is retired
(ADR-0045 section 6). Retirement of the Coolify API client stays a separate P4
slice with parity evidence.

### Terramate stack graph (Stage 1)

ADR-0045 section 2 and section 5 run Advanced Mode as Terramate over the
Stage 1 OpenTofu roots. Under the `terramate` generation target the plan
renders one stack per stack-bearing module instance (one module on one node)
and one stack graph per plan. `internal/terramatestackgraph` is the single
authority for stack identity, tags and ordering. The renderer and the graph
both use it, so the files and the graph cannot disagree.

- Project root: every host is one self-contained Terramate project rooted at
  the executor-managed runtime tree `.stackkit/runtime`. The Core host
  bootstrap module emits its `terramate.tm.hcl` once per node
  (`required_version = "~> 0.17"`, the release pins 0.17.4). The runtime tree
  is not a Git repository, so ordering is explicit and no Git change detection
  is assumed.
- Stacks and roles: `core` for Basement core, Basement core Lite, Cloud core,
  Cloud standalone core and joined Cloud core (their Terramate unit emits
  `main.tf` and `stack.tm.hcl`); `workload` for the ten selected-PaaS bundles (Immich,
  Immich Lite, Cloudreve, Vaultwarden, Pterodactyl, Private AI, Gitea,
  Paperless-ngx, Jellyfin, Home Assistant) at
  `platform/applications/<slug>/stack.tm.hcl`; `edge` for the Cloud public
  edge; `federation` for the Modern federation link, federation control agent,
  bridge publication and bridge origin mTLS owners. Stack units other than the
  cores are artifact-only companion units, so their files never reach a
  runtime executor. The local Kopia runtime is a component of the core Compose
  payload and belongs to the core stack.
- Identity: the stack ID is `stackkit-` plus the first 20 hex characters of
  `sha256("stackkit.terramate-stack/v1\n<moduleRef>\n<siteRef>\n<nodeRef>")`.
  It is stable across plan revisions of the same module, Site and node. Tags
  are `stackkit`, `role/<role>`, `site/<siteRef>`, `node/<nodeRef>` and
  `module/<moduleRef>`; Terramate 0.17 rejects `:` in tags, so the namespace
  separator is `/`.
- Order: the site core first; the edge and the workloads of a host after that
  host's cores; federation and bridge stacks after every core and edge of
  every Site, so a Modern link starts only when the Home core and the Cloud
  edge exist. In `stack.tm.hcl` this is expressed with Terramate tag queries
  (`after = ["tag:role/core"]`, and `tag:role/edge` for federation), which
  resolve inside one host project. Euro-Office also waits for
  `tag:module/stackkits-nextcloud-runtime` on its own host. Nextcloud creates
  the private network that the editor joins. The graph requires this local
  dependency even when another node has a Nextcloud stack. Cross-host order
  exists only in the graph.
  Only the host pre-step below is a stack among the host owners; the other
  host owners (PKI, TLS, backup, edge, federation, policy manifests) are not.
- Host pre-step (owner decision O1, ADR-0045 addendum A4): host preparation and
  host security are exempt from the provider-resource standard, not from the
  execution standard. Every host of the graph has one synthesized `host` stack
  (module `stackkits-host`, runtime root `.stackkit/runtime/host`, no render
  unit and no OpenTofu root; `openTofuRoot: "none"`). It runs before every
  other stack of its host: the graph gives each of them `after` the host stack,
  and its own `stack.tm.hcl` carries `before` tag queries for the other roles,
  so no existing stack file changes. Terramate runs the pinned StackKits CLI
  in its stack directory: `host security verify --mode advanced --fail-on-drift
  --drift-scope enforced` is the drift signal (exit 5 drifted, 6 unknown) and
  judges only the controls the baseline enforces, so patch lag, a pending
  reboot and exposure never drift the stack (they stay in the recorded
  evidence and under kombify Guard's continuous supervision), `host security repair
  --apply --mode advanced` is the reconcile and the rollback restore, and
  repair keeps refusing a change that would cut the SSH management channel.
  A change that touches the host bootstrap or security baseline module affects
  the host stack. The recorded host-security evidence is a signed control blob
  of every executor-state checkpoint of a Terramate install, so a coordinated
  rollback restores it with the other stacks' state. Guard bootstrap stays
  Homelab-owned, and Standard Mode is unchanged.
- Runtime roots: `.stackkit/runtime/<runtime>/opentofu` for cores (the P1.2
  wrapper roots), `.stackkit/runtime/applications/stackkit-<workloadRef>-<nodeRef>/opentofu`
  for workloads and `.stackkit/runtime/modules/<moduleRef>/opentofu` for
  edge and federation stacks. Only core roots are generated. For the other
  stacks the executor materializes `main.tf` at apply time: the Compose
  project for workloads, a contract root recording the native owner's applied
  contract digest for edge and federation (see "OpenTofu runtime executor
  (Stage 1)").
- Graph: the plan-owned metadata artifact `terramate-stack-graph` at
  `<outputRoot>/.stackkit/terramate-stack-graph.json`
  (`stackkit.terramate-stack-graph/v1`, schema
  `schemas/stackkit-terramate-stack-graph-v1.schema.json`) exists only under
  the `terramate` target and is derived from plan facts only
  (`terramatestackgraph.Build`). It lists every host (Site, node, execution
  channel, project root artifact, run order) and every stack (ID, role,
  module, unit, instance, Site, node, workload, runtime root, `main.tf`
  provenance, `after`, tags, artifact IDs). Every list is sorted and the run
  order breaks ties by runtime root, which is the order
  `terramate list --run-order` prints. `terramatestackgraph.Parse` accepts only
  the canonical form whose identities and ordering equal the rules.

### Advanced change sets through Terramate (Stage 1)

ADR-0045 section 2 runs Advanced Mode Day-2 changes as Terramate over the
Stage 1 OpenTofu roots. `stackkit advanced change-set create` and
`stackkit advanced change-set apply` are that path; Standard Mode never runs
Terramate (`stackkit apply` under `opentofu` is unchanged).

- Host project: `internal/terramatehost` derives the host layout of the local
  node (Site and node of the Owner custody binding; a one-host graph needs
  neither) from the candidate render and its stack graph. It places the Core
  host bootstrap `terramate.tm.hcl` at `.stackkit/runtime/terramate.tm.hcl`
  and every stack's `stack.tm.hcl` in that stack's graph runtime root, creating
  a missing workload, edge or federation root directory. A missing core root
  fails before any write, because only the runtime executor may create a core
  root (it writes the root marker the executor-state checkpoint requires).
  Files are rewritten only when their bytes differ, and the
  `stackkit.terramate-host-manifest/v1` record at
  `.stackkit/terramate-host-manifest.json` (schema
  `schemas/stackkit-terramate-host-manifest-v1.schema.json`) lists the stack
  IDs, roles, roots and file digests without time or machine facts, so its
  digest is known before any write.
- Terramate process: the release-packaged binary (`STACKKIT_TERRAMATE_BINARY`
  overrides it; there is no PATH fallback) runs with the working directory in
  the runtime tree, `GIT_CEILING_DIRECTORIES=<workspace>/.stackkit` so a
  surrounding Git work tree does not become the project root, the packaged
  `tofu` directory first on `PATH`, `CHECKPOINT_DISABLE=1`, and the host
  OpenTofu CLI overrides removed (`tofu.OfflineInheritedEnv`). A root that
  holds the executor's `stackkit.tofurc` gets it as `TF_CLI_CONFIG_FILE`.
- Create: `advancedchangeset.DeriveTerramateScope` maps the artifact diff to
  stacks through the candidate graph. A changed, added or removed artifact
  affects every stack whose module owns it (the candidate owner, or the
  baseline owner for a removed path); plan-owned artifacts and modules that
  are not stacks affect none. The record (`stackkit.advanced-change-set/v2`;
  the strict verifier rejects unknown fields, so v1 moved) adds
  `affectedStacks`, ordered by `terramatestackgraph.RunOrder` (the global
  graph order across hosts), and `terramateHostManifestSha256`. Apply
  re-derives both from the fresh renders and treats a difference as a stale
  change set. A candidate equal to the applied StackSpec yields no artifact
  change; that empty change set (empty `changes` and `affectedStacks`, equal
  render digests allowed) is created only when the capability also allows
  `drift.reconcile.advanced`, because only an Advanced drift reconcile runs
  through it, and `advanced change-set apply` refuses it with
  `advanced_change_set_invalid`.
- Admission memory: create, apply and Advanced reconcile resolve baseline and
  candidate through one embedded authority (each in its own authority scope,
  because both carry the same Stack ID) and render them one after the other.
  The pre-lock admission keeps only a comparable fingerprint, so the locked
  revalidation never holds two authorities. Each heavy phase first emits an
  `advanced.change-set.prepare.<phase>` `started` rollout event
  (`resolve-baseline`, `resolve-candidate`, `render-baseline`,
  `render-candidate`, and `diff` for create), so a stuck or killed run names
  its phase. Peak memory stays within one `generate`.
- Backup target binding: the node-issued `ExternalBackupTargetBinding` binds
  the spec hash through its requirement hash, so the persisted binding never
  satisfies a candidate spec. When the candidate resolution is rejected for
  exactly that reason, admission has the node re-issue its own binding for the
  candidate requirement (`resolvedplan.ReissueExternalBackupTargetBinding`):
  same target and custody attestation as the owner custody, same release,
  Candidate and validity window as the binding it succeeds, so nothing is
  renewed, the credentials never move, the same inputs give the same bytes at
  create and at apply, and the signed candidate plan hash covers it. A
  requirement naming another Stack, Site, capability, contract owner or
  contract is refused. Create persists nothing. Apply derives the candidate
  custody authority during admission (the candidate plan's projection of the
  binding and the digest of the candidate's rendered backup source policy) and,
  before the target generate, attaches the binding to the node Inventory and
  moves the custody authority with the credentials already in custody
  (`backupcustody.RebindStoredS3Target`). A failed target restores the prior
  custody authority before the rollback regenerates the baseline; the
  checkpoint recovery restores the Inventory, and a coordinated rollback to a
  checkpoint (after a failed or a successful change set) moves the custody
  authority to the checkpoint's own (see Coordinated rollback across stacks).
  A candidate equal to the baseline (drift reconcile) keeps the persisted
  binding.
- Apply: the mutation skeleton stays generate, plan, apply, verify through the
  target release (see Release authority) under the lifecycle journal. Missing packaged Terramate or
  OpenTofu fails before the checkpoint. After the target apply succeeds and
  before verify starts, the parent process materializes the host project,
  requires `terramate list --run-order --tags stackkit` to equal the host run
  order of the graph (and the affected local stacks to follow it), then runs
  `terramate run --no-recursive --tags stackkit -- tofu plan
  -detailed-exitcode -input=false -no-color` in each affected local stack
  root in that order. Terramate reports every failed command as exit 1; the
  stack's OpenTofu exit code is taken from its `(in /<stack>): exit status
  <n>` line. The plan only reads state; the apply already ran through the
  runtime executor.
- Application lifecycle: apply and `stackkit drift reconcile --mode advanced`
  open the application lifecycle of every workload of the candidate plan in
  the `upgrade` stage as `stackkit.upgrade`, before the rollback checkpoint.
  Both run the public upgrade mutation (release-authority target, mandatory
  checkpoint, lifecycle journal) and bind the same `snapshot-anchor`,
  `upgrade-result` and `owner-observation` evidence as `stackkit upgrade`. The
  standalone lifecycle admits only operations of the standalone operation
  registry, so the upgrade stage lists `stackkit.upgrade` alone (95p5 removed
  the Advanced operation IDs that #554 had added to the CUE only); the Advanced
  sub-kind, capability operation and change set are recorded in the
  `upgrade-result` evidence, the `stackkit.advanced-mutation/v1` result under
  `.stackkit/advanced/results/`. A workload the change set adds (for example
  Files) starts its lifecycle history with that upgrade operation.
- Release authority: change-set apply, Advanced reconcile and coordinated
  rollback target the release that is already executing, so the running
  executable can be that release. When the target is the running release
  (exact tag and platform) and the workspace holds no release cache entry for
  it under `.stackkit/releases/<kit>/<version>/<os>-<arch>/`, the authority is
  the running executable itself: its path comes from `os.Executable()`, its
  sha256 is re-checked before each use (a replaced binary fails closed), the
  lifecycle journal records it as `authority: running-executable` with the
  executable digest and no archive digest, and the joined children run that
  same binary. This is the normal case on a Homelab-managed host: `stackkit
  init` creates no release cache, and the Homelab Agent already verified
  the pinned release, archive, index and executable before starting the CLI
  (ADR-0031 section 5). The rollback checkpoint follows the same rule for the
  prior release: when the applied release is the running one and no cache
  entry exists, the executor-state snapshot captures the running executable
  (and the `stackkit-server` beside it) with release authority
  `running-executable` instead of an attested archive identity. Rolling back a
  `running-executable` checkpoint across an OpenTofu provider version change
  works offline when a Sigstore-verified release archive under
  `.stackkit/releases/<kit>/<version>/<os>-<arch>/` carries a `stackkit`
  executable whose sha256 equals the captured executable (and matching
  `stackkit-server` when captured), or when an already-verified kept mirror in
  `.stackkit/provider-mirrors/` matches the captured executable; without either,
  rollback refuses before mutating the workspace and changes nothing. Kept
  verified mirrors under `.stackkit/provider-mirrors/` remain on disk after
  upgrades and are not pruned, because active OpenTofu roots can retain links
  into them and rollback paths may reuse them. An existing
  cache entry must still verify, and a cross-version target (`stackkit
  upgrade --to`, or any target that is not the running release) always
  requires the Sigstore-verified workspace release cache and fails closed
  without it. The `stackkit.advanced-mutation/v1` result records the choice
  as `releaseAuthority` (`kind` `running-executable` or
  `workspace-release-cache`, `version`, `platform`, `sha256`). A target
  verify of a running-executable target reports no release receipt; the
  lifecycle join binds the verifying executable by digest instead.
- Results: per stack `converged` (exit 0), `drifted` (exit 2 after apply),
  `failed` (the plan could not run), `pending_root` (no `main.tf` in the root)
  or `other_host` (the stack belongs to another host and runs through that
  host's execution channel). `pending_root` fails the change set for every
  stack whose owner runs on the host: core, workload, and the edge and
  federation contract roots (Cloud public edge, federation link, bridge origin
  mTLS). It is tolerated only for a remote-owned module, whose owner runs as a
  process-dispatched operations process (bridge publication, federation
  control agent), so no host materializes its root; the CLI derives that set
  from its remote-only owner registrations. Any drifted, failed or required
  pending stack fails the change set with
  `advanced_change_set_not_converged`, `failedPhase: advanced-terramate`, and
  the same rollback path as a failed verify. The
  `stackkit.change-set-result/v1` report (schema
  `schemas/stackkit-change-set-result-v1.schema.json`) is
  `data.changeSetResult` of the `stackkit.advanced-mutation/v1` result on
  success and failure, and each step emits `advanced.change-set.materialize-host`,
  `advanced.change-set.run-order` and per-stack `advanced.change-set.converge`
  rollout events.
- Not yet covered: cross-host dispatch of `other_host` stacks (Homelab,
  P2). A failed change set whose checkpoint belongs to a `terramate` install
  rolls back per stack ("Coordinated rollback across stacks (Stage 1)"); every
  other checkpoint keeps the existing rollback, which after the target apply
  requires explicit upgrade recovery. Per-stack drift outside a change set is
  described in the next subsection.

### Advanced drift per stack (Stage 1)

ADR-0045 section 2 and section 3 give Advanced Mode per-stack drift detection
and reconciliation; section 5 keeps container-level changes under the native
drift detection. `stackkit drift detect` combines both in one
`stackkit.drift-report/v1` document (schema
`schemas/stackkit-drift-report-v1.schema.json`).

- Native part: the existing fields (`mode`, `generationTarget`, `hasDrift`,
  `planHash`, Owner binding, `runtime`, `subjects`) are unchanged for every
  target, and `hasDrift` still means native drift only. Under `compose` and
  `opentofu` the report is byte-identical to the report before this section
  existed.
- Per-stack part, `terramate` target only: the command renders the verified
  plan, derives the local host layout through `internal/terramatehost` (Owner
  custody Site and node) and hands it to `internal/advanceddrift`. When every
  core root holds its `main.tf`, the host project is materialized as for a
  change set (same files, same manifest, rewritten only on byte change) and
  every stack of the host runs, in host run order, `terramate run
  --no-recursive --tags stackkit -- tofu plan -detailed-exitcode -input=false
  -no-color` with the change-set process environment. The plans run under the
  exclusive lifecycle lock, only read OpenTofu state, and never apply. A
  missing core root leaves the project unmaterialized and every stack
  `pending_root`; missing packaged binaries make every stack `failed`.
- Entries: `stacks[]` holds `stackId`, `role`, `moduleRef`, `siteRef`,
  `nodeRef`, `runtimeRoot`, `status` (`converged` exit 0, `drifted` exit 2,
  `failed` any other result, `pending_root` no `main.tf`), `planExitCode`
  (taken from Terramate's `(in /<stack>): exit status <n>` line), `summary`
  (`add`, `change`, `destroy` from the `Plan:` line, zero for `No changes.`),
  `durationMs` and `detail`. The report adds `mode: advanced`, `stackId`,
  `detectedAt` and an overall `status`: `drifted` when a native subject or a
  stack drifted, otherwise `unknown` when a stack failed or a
  root that must exist on the host is pending, otherwise `clean`. As in a
  change set, only a remote-owned module's pending root does not block
  `clean`.
- Streaming: every stack entry is also one `advanced.drift.stack` rollout event
  (status is the stack status; attributes carry the entry fields), so
  Homelab can map each stack to one drift subject.
- Reconcile: `stackkit drift reconcile --mode advanced` keeps the capability,
  candidate and Owner-signed change-set admission of `runAdvancedMutation`;
  a denial happens before any Terramate or OpenTofu process. Runtime drift (a
  stopped container, an edited `compose.yaml`) leaves the desired StackSpec
  unchanged, so Homelab's `drift_reconcile` creates an empty change set
  from the applied StackSpec (allowed by the `drift.reconcile.advanced`
  capability, see the change-set create rule above) and reconciles through
  it. After admission and before the checkpoint the command observes the
  drift report (native part and per-stack plans, under the lifecycle lock).
  `advanceddrift.ReconcileTargets` selects the drifted stacks; native drift
  that no stack plan attributes (a stopped container is not in OpenTofu
  state) selects every core and workload stack with a root. Still before the
  checkpoint and under the lifecycle lock, the command restores the governed
  runtime files of every selected local stack from the Owner-approved
  baseline render, with the bytes Apply writes
  (`restoreAdvancedReconcileRuntimeFiles`): for a Core root its governed
  `main.tf` and the `compose.yaml` payload it embeds, for a workload root its
  `compose.yaml`, `.env` and configuration files as the native preparation
  renders them from the workload bundle and the `main.tf` rendered around
  them. A drifted runtime file is what the reconcile repairs, yet the
  checkpoint refuses it: its Kopia snapshot quiesces every selected workload
  through the adapter custody check, which requires the runtime Compose
  files to equal the authorized workload, and its executor-state capture
  binds every root to its governed bytes (Basement run 23494c81 failed
  there). Only files that differ are written, so an unchanged `.env` is
  never rewritten; a restored `.env` carries the secret values resolved from
  the workspace's owner-signed secret custody, the same values Apply and
  every re-apply resolve, never newly generated ones. Nothing restarts and
  no data changes. The checkpoint seal binds each workload root's captured
  `compose.yaml` and `.env` to the standalone runtime custody it derives
  (Basement run c645073d failed there because the seal's copy of the
  captured roots lost the `.env`). Each restored file is reported in `data.restoredRuntimeFiles`
  with its path and the digests of the drifted and the restored bytes. A
  stack whose drift is not in its files (a stopped container) has nothing
  to restore. Contract roots of edge and federation owners are left to the
  forced convergence. The custody check itself stays strict for every
  caller (`backup run`, upgrade, change set). The order is therefore:
  admission, drift observation, governed file restore, mandatory rollback
  checkpoint, forced convergence, target generate, plan, apply, verify.
  Inside the governed transaction, before the target generate, each selected local
  stack runs `terramate run --no-recursive --tags stackkit -- tofu apply
  -auto-approve -input=false -no-color -replace=<wrapper trigger>`
  (`terramatehost.ForceConverge`, trigger from
  `terramatehost.ReplaceTriggerAddress`, so the `_up` resource and never the
  destroy-time `down`), with the rollback's stack environment (Compose
  project name, Core interpolation environment). A plain `tofu apply` of an
  unchanged wrapper root is a no-op for its containers, and the target
  apply's health observation would fail on a stopped container, so the
  forced replacement runs first: its create-time `docker compose up`
  restarts what stopped, and the same apply rewrites an edited payload file.
  A native Docker-provider workload root (ADR-0045 Stage 2, opt-in) keeps its
  execution through the governed restore (`opentofu.RestoreWorkloadRoot`
  re-renders it natively and rewrites its owner-only secret env files from
  the restored `.env`) and is forced with a plain `tofu apply`
  (`terramatehost.ForcedApplyArgs`): the refresh of its containers shows the
  drift, so no trigger exists or is needed.
  Each forced stack emits an `advanced.change-set.reconcile` rollout event and
  is reported in `data.reconciledStacks`. Generate, plan, apply and verify
  then run as for a change set, and after the target apply the convergence
  plan covers the change set's affected stacks plus the forced ones. A failed
  forced stack or convergence plan fails the reconcile and rolls back like a
  failed change set (coordinated for a `terramate` checkpoint). After the
  mutation succeeds the command observes the full drift report again and
  returns it as `data.driftReport` next to the `stackkit.advanced-mutation/v1`
  fields. A post-reconcile status other than `clean` fails the command; the
  applied change is not rolled back automatically. Standard reconcile is
  unchanged.
- Not yet covered: the `opentofu` target has no stack graph, so its wrapper
  roots have no per-root plan yet; the saved-plan `tofu show -json` resource
  diff is not captured; stacks of other hosts are reported by their own host
  (Homelab dispatch); automatic rollback of a non-converged Advanced
  reconcile belongs to P1.6.

### Advanced operations catalog

ADR-0031 section 5 has Homelab consume an exactly pinned StackKits release
plus versioned CLI JSON contracts. `internal/advancedcatalog` is the single
source of the `stackkit.advanced-operations/v1` catalog
(`docs/data/advanced-operations/latest.json`, schema
`schemas/stackkit-advanced-operations-v1.schema.json`), rendered by
`stackkit docs emit-advanced-operations` and checked by
`mise run docs:advanced-ops:check`.

- One entry per dispatchable operation: the capability operations of
  `internal/advancedcapability` (`terramate.change-set.create`,
  `terramate.change-set.apply`, `drift.reconcile.advanced`, `restore.drill`,
  `rollback.coordinated`) plus `advanced.trust.import`,
  `advanced.trust.inspect` and the read-only `drift.detect.advanced`.
- Each entry carries the exact argv after the program name with
  `{placeholder}` words, optional argv, requirements (capability and its
  operation ID, imported trust, Owner approval, candidate spec, change set),
  input contracts, the data payload per command-result status, rollout event
  phases with their statuses, admission per mode (standard `denied`, advanced
  `capability` for the capability operations) and `sinceRelease`, the first
  release whose CLI accepts the argv (`pending` before a release carries it).
  Only `available` entries may be dispatched; `rollback.coordinated` is
  `available` as `stackkit advanced rollback run` with `sinceRelease:
  pending` until a release carries it.
- `stackkit.command-result/v1` binds the data payload of every Advanced
  command and status to its schema (`allOf` of `if`/`then` on `command` and
  `status`); `stackkit.operation-denial/v1` and its reason codes are part of
  the catalog. A nonzero exit without an envelope is an unclassified failure.
- Drift guard: a command-package test resolves every available argv against
  the Cobra tree and its flags and validates writer output of every Advanced
  command against the schemas; the release archive validation runs the
  packaged `stackkit docs emit-advanced-operations --check` against the
  archived catalog.
- Pinning: the catalog and its schemas ship in every release archive. The
  release index does not name the catalog, because Homelab and installed
  StackKits CLIs decode `stackkits-release-index/v1` with unknown fields
  rejected; the index pins the archive digest, which pins the catalog.

### Coordinated rollback across stacks (Stage 1)

ADR-0045 section 1 makes OpenTofu state the execution state owner and section
3 lists coordinated rollback as an Advanced operation. `stackkit advanced
rollback run` is that operation (`rollback.coordinated`); the failure branch
of `stackkit advanced change-set apply` runs the same path.

- Admission: an offline capability that allows `rollback.coordinated`, the
  Owner-approved issuer trust, explicit `--owner-approve`, and the packaged
  Terramate and OpenTofu binaries, all before any lock, journal or runtime
  side effect. The capability is revalidated under the lifecycle lock.
- Target: `--to` is an executor-state snapshot ID, or a stored change-set ID
  that resolves to the checkpoint sealed before its apply (recorded by its
  rollback journal or its `stackkit.advanced-mutation/v1` result). The
  checkpoint is verified and must belong to a `generation.target=terramate`
  install: its captured stack graph and stack files give the checkpoint's
  host layout, and its `runtimeOpenTofu` roots give each stack's
  `terraform.tfstate`, `main.tf`, `compose.yaml` and workload `.env`
  (`upgradelifecycle.ExecutorStateStore.LoadRollbackCustody`).
- Interruption: every step has its own time limit; a limit for the whole command
  exists only when the caller names one in `STACKKIT_COMMAND_DEADLINE`, as the
  Homelab agent does. A change then ends 30 minutes before it, so that its
  rollback still fits. The
  same command continues its journal from the first step that is not done, and
  `stackkit upgrade --recover <operation-id>` or any other Advanced command
  finishes it. An interrupted change set or drift reconcile is taken back by
  the same rollback. What an interrupted run did is read from the home: the
  roots are compared with the checkpoint's bytes, and a root that matches is
  still applied again, because its containers can be those of the change. A
  StackSpec or Inventory that differs from the checkpoint, through the change or
  by hand, is copied to `.stackkit/advanced/replaced-inputs/<operation-id>/`
  and named before the rollback of an interrupted run replaces it.
- Plan (`internal/advancedrollback`): the current generation's host layout is
  compared with the checkpoint's by runtime root. Stacks of the current graph
  run first in reverse run order: absent from the checkpoint graph is
  `destroyed`; a root that differs from the checkpoint bytes is `restored`; a
  checkpoint root without an applied root on disk is `recreated`; equal bytes,
  or a stack the checkpoint graph has without a captured root, is `unchanged`
  (a stack the checkpoint ran natively is never destroyed). Stacks only the
  checkpoint graph has are then `recreated` in run order, because they run
  after the restored cores. The host pre-step owns no OpenTofu root: it is
  always `restored`, runs last (it runs first in the graph) and its journal
  runtime root is the host stack directory `.stackkit/runtime/host`, the only
  root a step may have without ending in `opentofu`. The plan is persisted in
  the rollback journal `.stackkit/advanced/rollbacks/<snapshot>.json` before
  any runtime change.
- Execution per local stack, through `terramate run --no-recursive --tags
  stackkit -- tofu ...` in the stack root with the change-set process
  environment plus the root's Compose project name and, for a Core root, the
  native Compose interpolation environment:
  - `destroyed`: `tofu destroy -auto-approve -input=false
    -suppress-forget-errors`, whose wrapper destroy-time provisioner runs
    `docker compose down` without `-v`; a native Docker-provider root (ADR-0045
    Stage 2) removes its containers and networks and forgets its
    `destroy = false` data volumes. Data volumes stay either way; then the
    root (and a workload's or module's project directory with its `.env`) is
    removed. The `compose.yaml` of a workload stays, as after a removal
    that keeps the data: it names the release that wrote the kept data, so
    the same application can be added again. The wrapper root owns that file
    and deletes it, so the rollback copies it before the destroy.
  - `restored` and `recreated`: the checkpoint `.env`, `compose.yaml`,
    `main.tf` and `terraform.tfstate` are written back (a recreated root must
    still hold the executor's root marker), then `tofu apply -replace` on the
    wrapper trigger forces convergence, and `tofu plan -detailed-exitcode`
    must exit 0. The trigger is read from the restored `main.tf`
    (`terramatehost.ReplaceTriggerAddress`): the `terraform_data` resource
    whose name ends in `_up` when the root splits `up` from its lifecycle
    resource, so the trigger never runs `down`; otherwise the single
    `terraform_data` resource of an older root, whose replacement runs `down`
    before `up`. Restored state and payload alone plan as a no-op even while
    newer containers run; the explicit replacement is what makes the
    containers converge to the restored payload.
  - Native Docker-provider roots (ADR-0045 Stage 2, opt-in): when the current
    or the checkpoint root of a `restored` stack is native, the current root
    is first destroyed with `-suppress-forget-errors` (data volumes stay),
    because the restored state does not track containers a newer revision
    created and a wrapper and a native root never own the same containers.
    After the files are written, `opentofu.AlignRestoredWorkloadRoot` sets
    the root marker's execution from the restored `main.tf` and, for a native
    checkpoint, renders the owner-only `secrets/<service>.env` files from the
    restored `.env`; it refuses a native `main.tf` that is not the native
    rendering of the restored `compose.yaml`. The root is re-initialized
    (its lock may name other providers) and a native checkpoint converges
    with a plain `tofu apply` (`terramatehost.ForcedApplyArgs`): the refresh
    of its containers shows what changed. The joined apply afterwards follows
    the operator's current `STACKKIT_OPENTOFU_NATIVE_MODULES` opt-in.
- Lifecycle: the rollback runs under an upgrade-kind lifecycle mutation whose
  checkpoint is the target (its own, or the failed change set's):
  `rollback-started` (plan), `rollback-generate` (the checkpoint StackSpec and
  Inventory restored through `ExecutorStateStore.RecoverWith` with
  `ReplaceAuthority` and `SkipOpenTofuRoots`, the backup target custody moved
  to the checkpoint's authority, then a joined `generate`), the
  per-stack execution while the journal is at `rollback-generate-done`,
  `rollback-apply` (a joined `apply --auto-approve` of the regenerated
  checkpoint generation), `rollback-verify` (a joined `verify --json`
  validated against the checkpoint plan hash, release and Owner binding),
  `rollback-succeeded`, status `recovered`. Every joined child phase is
  entered with `BeginJoin` and its one-use nonce goes to that child, exactly
  as in the upgrade rollback; the journal rejects a join phase without that
  authority. The joined apply is required: the regenerated checkpoint
  generation has a new generation receipt (its `generatedAt` is part of the
  receipt hash), so the checkpoint's own Apply result no longer binds to it,
  and verify, drift detection and backup configuration would fail with
  `binding_mismatch` at `apply.result.generation`. The apply records a fresh
  signed Apply result for the converged runtime. The running release
  regenerates, applies and verifies; the checkpoint's captured executable
  does only when its release differs.
- Resume: every step's outcome is written to the journal. A second
  invocation with the same `--to` reopens the recorded lifecycle mutation,
  keeps the original plan and skips converged steps; a restored root whose
  forced apply did not converge keeps its written files and repeats the
  apply. A rollback whose plan was refused stops at `rollback-started` before
  it has a journal; the next run for the same checkpoint finds no journal, sees
  that exact active mutation (upgrade kind, `rollback-started`, same
  checkpoint) and reopens it instead of failing on its lock. An interruption
  inside the joined `generate`, `apply` or `verify`
  child needs explicit upgrade recovery, because the child's one-use
  admission may be consumed.
- Result: `stackkit.rollback-result/v1`
  (`schemas/stackkit-rollback-result-v1.schema.json`) with the rollback ID,
  target checkpoint, change set, per-stack `{stackId, role, action,
  planExitCode, durationMs, status}`, execution order, authority, release and
  verify flags, the checkpoint sealed after a converged standalone rollback,
  and `converged` or `failed`. A failed change set carries it as
  `data.rollbackResult`. Rollout events: `advanced.rollback.resolve-target`,
  `.plan`, `.restore-authority`, `.restore-backup-custody`, `.generate`,
  per-stack `.stack`, `.verify` and `.seal`.
- Backup target custody: the checkpoint restores the StackSpec and the
  Inventory, whose backup target binding is the one the node issued for the
  checkpoint's spec, but not the owner custody authority of the S3 target. A
  change set that succeeded since the checkpoint moved that authority to its
  candidate's binding, so the rollback apply's offsite owner would refuse the
  restored Inventory (`Cloud offsite target custody does not verify`). Before
  the joined generate, the rollback derives the authority the checkpoint's
  verified ResolvedPlan and generated backup source policy carry for the node
  (the derivation a change set uses for its candidate) and moves custody to it
  with the credentials already in custody (`backupcustody.RebindStoredS3Target`;
  nobody supplies material). It refuses any other target: the Stack, Site,
  node, capability, contract owner, contract, backup target and custody
  attestation must equal the custody it replaces, and the restored Inventory
  must hold the binding the checkpoint plan was generated from. It changes
  nothing for a node without backup target custody, for a checkpoint without a
  binding, and when custody already holds the checkpoint's authority, so a
  resumed rollback repeats it harmlessly.
- The upgrade checkpoint seals for `opentofu` and `terramate` installs (see
  State custody under the OpenTofu runtime executor), so a change set on a
  `terramate` install seals its checkpoint before the target apply and the
  rollback reports `sealStatus` `sealed` after it seals the rolled back
  runtime.
- Native side steps: a `restored` or `recreated` stack runs the native
  Apply side steps around its forced apply, through the code the runtime
  executor runs around its own `tofu apply`
  (`advancedrollback.Request.Native`, wired by the command's
  `advancedRollbackNativeSteps`). A Core root runs the Core preparation
  after its checkpoint files are written (origin provisioner check,
  stackkit-server staging of the release being restored, taken from beside
  that release's executable) and the Core completion after the apply
  (stackkit-server recreation, step-ca reload, PocketID owner realization,
  the TinyAuth reconciling `up`); a workload root runs the workload
  completion (Wings recreation for the game node, readiness, origin backend
  record) after proving that its restored `compose.yaml`, `.env` and
  configuration files are what the checkpoint's workload bundle renders.
  The completion runs before the convergence plan; a failure fails the
  stack and a resumed rollback repeats both halves. Health probes stay with
  the joined rollback verify.
- Drifted runtime files: the rollback has no custody tolerance and needs
  none. It takes no pre-mutation snapshot (the target checkpoint is loaded,
  nothing is quiesced), every kept stack gets its checkpoint files written
  before its forced apply and every stack the checkpoint lacks is destroyed
  with its root, so the seal's strict custody check, which covers only the
  checkpoint's stacks, runs after every drifted file of them was rewritten. Basement run 23494c81
  rolled back from a drifted Files `compose.yaml` this way. An Advanced
  reconcile follows the same order by restoring governed files before its
  checkpoint.
- Not yet covered: data volumes are not rolled back (the Kopia anchor stays
  available for an explicit restore), `other_host` stacks need Homelab
  dispatch, and there is no runtime evidence yet (P1.9).

### Bootstrap and configuration parity across execution paths

The product is a homelab whose owner is already signed in and configured in
every tool, not only running containers. Every bootstrap and configuration
step therefore runs the same native Go code on every execution path; ADR-0045
Stage 1 keeps container execution and state in OpenTofu and orchestrates the
native steps around `tofu`. Paths: Standard `opentofu`, Advanced `terramate`
initial apply, an Advanced change set that adds a workload, Advanced
reconcile, coordinated rollback and restore activation. A change set and
Advanced reconcile both run the target apply as a joined `stackkit apply`
child (`advanced_change_set_apply.go:903`, `runAdvancedMutation`), so they run
exactly the executor the plan's target selects; their column equals the
`terramate` column plus the lifecycle difference noted below.

Paths: `nh` is `internal/runtimeexecutor/nativehost`, `ot` is
`internal/runtimeexecutor/opentofu`, `cmd` is `cmd/stackkit/commands`.
"shared" means one registration serves every target
(`cmd/architecture_v2_product_runtime.go`).

| Step | `opentofu` | `terramate` initial | change set adds workload | Advanced reconcile | coordinated rollback | restore activation |
| --- | --- | --- | --- | --- | --- | --- |
| Owner custody (email, username, PocketID trust) | `stackkit init`, before any Apply | same | same | same | restored with the checkpoint authority | restored with the backup |
| Basement: origin provisioner check, stackkit-server staging | runs (`ot/executor.go` via `PrepareCompose`) | runs (same executor) | runs (joined apply) | runs (joined apply) | runs (`nh/restored_root_side_steps.go`, `PrepareNativeComposeRoot`) | runs (same helper, before restore runtime start) |
| Basement: stackkit-server recreate, step-ca reload | runs (`ot/executor.go` via `CompleteCompose`) | runs | runs | runs | runs (`NativeComposeRootSteps.Complete`) | runs (same completion) |
| Basement: PocketID owner realization and TinyAuth OIDC client | runs (same completion) | runs | runs | runs | runs | verifies the restored owner and client against existing custody; never creates or rotates |
| Basement: TinyAuth reconciling `up` | runs | runs | runs | runs | runs | runs (same completion) |
| Cloud: identity address check, stackkit-server staging | runs (`PrepareCompose`) | runs | runs | runs | runs (`PrepareNativeComposeRoot`) | runs (same helper, before restore runtime start) |
| Cloud: stackkit-server recreate, readiness, PocketID owner and TinyAuth client, reconciling `up` | runs (`CompleteCompose`) | runs | runs | runs | runs (readiness by container state; probes in rollback verify) | runs with read-only owner/client custody verification |
| Cloud: public TLS, identity trust policy, host security, offsite backup | runs (shared, `cmd/architecture_v2_product_runtime.go`) | runs (shared) | runs (shared) | runs (shared) | not applicable (not stacks) | not applicable |
| Cloud: public edge | runs (native owner, then contract root) | runs | runs | runs | contract root restored, owner not re-run | not applicable |
| Basement: internal PKI, identity trust, home access, LAN DNS policy | runs (shared) | runs (shared) | runs (shared) | runs (shared) | LAN DNS served by the restored Core payload | Core payload started |
| Workload: `.env` secrets, config files, data directory render and persist | runs (`ot/workload.go` via `PrepareWorkloadCompose`) | runs | runs | runs | checkpoint files restored and proven against the bundle | data restored |
| Workload: Wings recreate, readiness, origin backend record | runs (`ot/workload.go` via `CompleteWorkloadCompose`) | runs | runs | runs | runs (`CompleteRestoredWorkloadCompose`) | runs (same restored-workload completion after the restore runtime start) |
| Workload: owner account and app onboarding (`internal/appsetup`) | runs after the converged Apply (`cmd/setup_automatic.go`, `runAutomaticOwnerSetup` from `cmd/apply.go`) | runs (same) | runs after the change set (`cmd/advanced_change_set_apply.go`) | runs after reconcile (`cmd/drift.go`) | the account lives in the restored application data; `stackkit setup` re-verifies | `stackkit setup` re-verifies |
| Workload: per-application OIDC client | not implemented | not implemented | not implemented | not implemented | not implemented | not implemented |
| Workload: household users | PocketID household group only (`internal/localowner/household.go`), not provisioned inside applications | same | same | same | same | same |
| Workload: Kopia source registration (`stackkit backup configure`) | target-neutral, resolves the Core unit of any target (`cmd/backup_native_v2.go:478`) | same | an existing configuration is rebound after the change set (`runAutomaticBackupRebind`, `cmd/backup_rebind.go`) | rebound after reconcile (same) | same | not applicable |
| Application lifecycle record | `stackkit.apply`, stage `install` (`cmd/architecture_v2_execution.go:977`) | same | `stackkit.upgrade`, stage `upgrade` (`cmd/advanced_change_set_apply.go:267`) | same as change set (`cmd/drift.go:224`) | lifecycle mutation journal, no application record | `stackkit.restore` |

- Owner setup runs automatically after the runtime converged, on every
  path. A top-level `stackkit apply` (standalone, or the Homelab-managed
  rollout), `stackkit advanced change-set apply` and `stackkit drift
  reconcile --mode advanced` end with `runAutomaticOwnerSetup`; a joined
  child apply leaves it to its parent. It runs, per workload whose Plan
  declares one on-demand native owner setup action, the code `stackkit
  setup` runs (`executeNativeSetup`), under the `setup` lifecycle mutation
  and recorded as a `stackkit.setup` operation. Credentials come from the
  private file the action's setup guide names when the owner or
  orchestrator placed one there before Apply; otherwise they are derived
  from the owner custody identity (email, username, display name) plus a
  generated password and written owner-only to that file, so `stackkit
  setup <workload>` repairs with the same account. Owner-account actions
  qualify (Files, Photos, Media, Smart Home, and the Vault invitation
  preparation); the game server (EULA, profile) and mail (mailbox, domain)
  need owner decisions the Plan does not hold and are reported
  `owner-input-required`. A workload with a succeeded setup is not set up
  again. A failure never undoes the converged runtime: it is an
  `owner-setup.workload` rollout event with status `failed`, a failed setup
  operation, and a warning naming `stackkit setup <workload>`; the next
  Apply retries it. Applying the Plan that selects Files is the owner's
  authorization of its first owner registration.
- Setup resolves an `ApplicationSetupAdapter` from the exact verified runtime
  adapter binding and its `application-setup-local-api` capability. A catalog
  label cannot create execution access: the adapter must also register an
  executable setup transport. The standalone Compose implementation
  re-renders the bundle and requires the persisted `compose.yaml`, `.env`
  and configuration files to match. The Coolify adapter registers
  the same loopback transport after verifying its signed manager custody;
  it supplies only its service UUID as the physical Compose project.
  Unknown platform adapters fail closed until they supply a transport. The OpenTofu root writes the identical
  Compose bytes (`local_file`, mode 0600), so the same admission holds after
  every path. `TestOwnerSetupAdmitsTheWorkloadOnEveryExecutionPath` creates
  the Files owner through a stubbed Cloudreve API after the native Apply,
  after the OpenTofu executor halves and after a coordinated-rollback
  restore; `TestAutomaticOwnerSetupRunsOwnerAccountActionsFromTheOwnerIdentity`
  covers the selection and the derived private credentials.
- A workload added by a change set starts its lifecycle history with
  `stackkit.upgrade`, not `stackkit.apply`; its `setup` operation follows
  it as after a Standard install.
- Restore activation wraps its target-neutral Compose start with
  `restoreActivationBootstrapRuntime`: Core preparation runs before `up`, then
  Core and workload completion run from the same native helpers as Apply and
  coordinated rollback. Its restore-specific Core completion uses authenticated
  custody verification instead of identity realization, so it cannot create a
  user, issue an enrollment or rotate TinyAuth credentials. The wrapper also
  serves automatic and explicit recovery, so a restored prior data set receives
  the same idempotent side effects. A completion failure remains inside the
  restore journal and starts recovery; it cannot produce an `activated` result. Runtime files and secret
  custody are admitted from the verified Plan and generation manifest, and
  application owner setup is not rerun against restored application data.
- Other bootstrap rows in the table remain separately scoped.

### Runtime network instances

`networkRef` is only a logical endpoint label. It never proves that two workloads
share a concrete network. The resolved plan therefore materializes each provider
network as an owner-bound runtime object:

- Every exact provider render instance owns a distinct network identity named
  `<providerInstanceRef>-network-<networkRef>-interface-<providerInterfaceRef>`.
  The object carries its exact site, node, daemon contract, observed daemon
  instance, and immutable module/unit/instance/interface owner tuple.
- The network has an explicit closed membership list. Its single provider member
  must equal the owner; every consumer member identifies one exact consumer render
  instance and local requirement. The same logical label under another owner is a
  different network, not an alias.
- Provider requirement bindings carry the provider instance, consumer instance,
  daemon instance, and runtime-network instance IDs. Both render instances carry
  the reciprocal `networkBindings` projection handed to their renderer. Resolution
  and rendering reject missing, orphaned, duplicate, cross-site, cross-node,
  cross-daemon, owner-drifted, or label-only bindings.

`runtimeNetworks`, per-instance `networkBindings`, `instances`, and generated-
artifact `owner` are mandatory resolved-plan fields. Persisted Architecture v2
plans from before these contract changes fail closed and must be re-resolved from
current intent and inventory; there is no compatibility fallback that reconstructs
execution placement or runtime connectivity inside the renderer.

The canonical `contract-two-node` fixture now proves this complete boundary from
raw Basement intent and detected inventory through the current compiler, CUE
verification, canonical plan authorization, and the plan-pure renderer registry.
It expands a rootless Docker daemon on each of two home nodes into exact
`one-per-daemon` proxy instances, binds a consumer on each node to only its local
provider-owned runtime network, and preserves the distinct exact
`/run/user/1000/docker.sock` and `/run/user/1001/docker.sock` backing paths plus
one central evidence-bound approval. The logical direct endpoint declares
`pathSource: daemon-binding`; a fixed `path` remains available only when every
selected daemon binding is required to expose that same path.
Every persisted daemon socket path is canonical portable ASCII and at most 107
UTF-8 bytes, matching Linux `sockaddr_un.sun_path` after reserving its NUL byte.
Reverse node declaration order produces identical canonical bytes and `planHash`;
unknown or wrong same-label networks, duplicate bindings, and orphan bindings fail
the governed CUE verification before a renderer can be constructed.

### Typed resolved-plan field bindings

Concrete render units can consume a small resolved-plan field without receiving
the raw StackSpec or an entire authority subtree. A catalog-owned `inputBindings`
entry binds one declared public input to one member of a closed source enum and
records its exact value type, cardinality, required flag, and typed default.
Bindings are resolved only after identity and network planning, copied unchanged
to every explicit render instance, included in module/catalog/plan authority
hashes, and reconstructed during persisted-plan verification. Module defaults and
StackSpec settings cannot override a bound target.

The governed sources currently include `identity.deviceEnrollment`,
`network.routes`, `host.bootstrapRuntime`, `storage.hostRoots`,
`storage.backupRoot`, and the closed `backupPolicy`. They do not
expose those objects verbatim: enrollment uses a public policy shape whose
lifetime key cannot alias the secret namespace; routes exclude TLS credentials,
provider authority, and undeclared access fields; and Core host bootstrap
receives only the exact bootstrapped-Docker identity plus its container data
root and declared local StackKit storage roots. Host platform selection, host
settings, registry mirrors, external/NFS details, endpoints, credentials, and
provider lifecycle never cross that renderer seam. Home backup-target narrows
this further through `storage.backupRoot`: only one safe local path and its
`local` driver marker cross the boundary; repository, retention, restore,
external/NFS, endpoint, and credential custody remain external. Arbitrary JSONPath,
module/result-derived sources, kit/context conditionals, secret targets,
undeclared targets, type/cardinality coercion, and missing required sources fail
closed in CUE, the compiler, the persisted-plan verifier, and the renderer
parser. Existing coarse `planInputs` remain a compatibility surface while
concrete modules migrate field by field; they are not permission to add new
whole-plan projections.

This proof is intentionally isolated in the separate
`architecture/v2/contractfixture` CUE package, `contractFixtureCatalog`
authority document, and `internal/architecturev2/contract_fixture_bundle`.
Product services load only `authority_bundle`; fixture source drift therefore
cannot break CLI/API product startup. Every plan carries the exact authority
class/document/eligibility tuple plus the order-normalized CUE catalog hash.
Verification binds the selected normalized Definition, catalog-owned bodies,
compiler-derived projections, compiler, renderer, and evidence to that
service-owned namespace; relabeling and rehashing a fixture as a product plan
fails closed. This closes cross-authority substitution, but it does not broaden
the source-provenance guarantee described above: execution still requires the
exact current `CurrentResolution` bytes.
Its manifest entry is `scope: contract` and `graduationEligible: false`; it does
not enter any product catalog, make Basement generation-ready, or weaken the
Apply blockers. Product runtime graduation still requires kit-owned renderers
and same-SHA functional execution evidence. Public OS support is a separate
controlled policy projection and is never inferred from a lab matrix.

All first-party native v2 intent persistence goes through one held-workspace
CAS authority. The candidate and any current document are independently
normalized by the same embedded CUE product authority. Missing intent is
created atomically with no-replace semantics; replacement requires the exact
current normalized `spec_hash`; stale writers, v1 targets, links, traversal,
and lock contention fail before target mutation. CLI init and MCP config
authoring share this implementation, including idempotent already-applied
retries. There is no `--force`. If only the accepted
`kombination.yaml` alias exists, native authoring updates that same authority
instead of creating a competing `stack-spec.yaml`.

The CLI generation boundary is executable for a generation-ready plan whose
exact renderer contracts are present in the product registry: it creates a
fresh `CurrentResolution`, exact-matches the canonical plan persisted beneath
the plan-owned output root, authorizes that one resolution, builds the exact
product renderer registry, and holds the
authorization plus workspace handle across `RenderAndInstall`. Renderer output,
manifest, receipt, and closed-tree replacement commit as one managed
transaction; cancellation reaches the renderer, and close failures remain
visible. Architecture v2 exact-binds an explicit `--output`. Native-v2 Plan performs the same current
resolution, plan authorization, manifest, receipt, and generated-byte checks as
the generation execution gate, then returns a deterministic read-only
inspection. The inspection includes the exact authority binding, renderer,
output root, generation and Apply readiness, Apply blockers, manifest hash, and
artifact hashes. It always reports that no executor was invoked and that an
infrastructure diff is unavailable. Verify retains its separate typed verifier boundary. A kit's
generation readiness remains derived solely from its concrete catalog-owned
module and renderer contracts; the inspection cannot promote readiness or
remove blockers.

Generate, Apply, and Verify share one non-blocking cross-process lock per held
workspace identity and canonical `outputRoot`; a competing mutating command
fails immediately with `output_transaction_busy`. Plan creates no lock or
workspace state. It rejects a pending generation transaction and verifies the
complete closed artifact tree; a concurrent atomic generation swap can make
that verification fail closed but cannot authorize or report unverified bytes.
Generate additionally records each stage/backup/install/rollback/cleanup
boundary as immutable canonical `0600` journal data under
`.stackkits-control`, outside the swappable output tree. The
journal binds the transaction-owned stage, backup, and failed-output names to
the exact plan, manifest, and receipt digests. File contents are synced before
publication and directory metadata is synced on platforms/filesystems that
support it; an unsupported directory-sync primitive is reported as unsupported
rather than claimed as durable. A surviving, partial, forged, or contradictory
journal fails only that output root closed with
`output_transaction_recovery_required`; StackKits never guesses which tree to
delete or restore. A valid pending journal blocks only its governed output;
malformed control authority fails the workspace closed because it cannot be
safely attributed. Recovery classification is deterministic, but automated
recovery execution remains a separately governed operator path.

Completed recovery custody may leave a deliberately retired tombstone under
`.stackkits-control/retired-output-stages/<transaction-id>` and
`.stackkits-control/retired-output-journals/<transaction-id>`. The explicit
`stackkit output-transaction gc-retired --transaction-id <id>` command first
reports one exact, read-only action. Mutation requires repeating that action
with `--apply --action <reported-action>` and removes at most one namespace:
the retired stage first, then the complete immutable journal after the stage is
gone. It never scans active `output-journals`, generated output, devices,
providers, or release state. Missing, partial, malformed, foreign, or symlinked
retired authority fails closed; a completed journal remains durable until stage
GC and its parent metadata sync have succeeded.

Native v2 Apply continues from that same held transaction and output lock into
the service-owned product executor registry. CLI and API callers can provide
only current-resolution context, the already-held filesystem capabilities,
component versions, and the canonical evidence bytes. They cannot select an
adapter, executor identity, capability set, producer trust root, or result path.
The verified result is rehashed and stored idempotently by content hash under
the plan-owned `.stackkit/apply-results/` directory.

The producer-facing Apply-evidence request contains only facts that can be
established before the selected executor mutates state: exact Host
requirements, opaque Secret-custody/materialization requirements, and explicit
`apply`-phase evidence gates. Workload realization, provider-owner realization,
runtime state, `verify`/`release` evidence, and Health are not preconditions for
their own execution. They remain bound by the complete Apply-requirements hash
and are accepted only from the exact post-execution result/readback boundary.
This prevents an executor from being authorized by a circular claim that it
has already completed successfully.

Apply-evidence public trust is operational authority and therefore does not
belong in CUE, StackSpec, ResolvedPlan, generated output, or provider config.
Only the product service reads the fixed `stackkit/apply-producers.json` file
beneath the OS per-user config directory. The canonical document contains an
exact Ed25519 producer identity/public key and sorted allowed requirement kinds;
the service intersects that scope with the verified plan to derive exact receipt
IDs. Product trust scopes can name only the precondition kinds `host`, `secret`,
and `evidence`; they cannot grant runtime, workload, provider-owner, or Health
authority. Private signing material is never accepted or stored by this contract.
Missing trust config means empty trust and fails closed. This trust-store seam
does not itself graduate a signer or make a complete Kit Apply-ready.

A product integration may fix one provider-free evidence collector when it
constructs the embedded service. StackKits constructs the canonical
`applyevidence.CollectionRequest` from `kombify-go-common` `2ef87ff`: it binds
the shared exact expectation request, manifest hash, product-selected executor
identity, one trusted UTC instant, and its own deterministic digest. The same
value-only wire contract can therefore be consumed by a Homelab/host/device
integration without importing or copying StackKits-internal DTOs. StackKits
validates the complete collection digest before invoking the collector and
passes a defensive copy. Host inspection and private signing material stay
inside that integration. When such a collector is installed, request-supplied
evidence bytes are forbidden; its returned canonical bundle is still verified
against the service-owned public trust at the same UTC instant before Apply is
authorized. A product service without a collector retains the separately
signed external-bundle path. No collector can select an executor, change trust,
alter the plan, or turn postconditions into preconditions.

Module runtime authority is explicit in CUE. `runtime.execution: executable`
means that concrete render instances may become Apply runtime targets;
`contract-handoff` means the renderer produces only a governed transition or
policy artifact. Handoff artifacts remain in the generation manifest, closed
artifact tree, plan-owned Apply requirements, and final StackKits artifact-set
hash, but they produce no runtime, health, or runtime-evidence requirement and
are never passed to the shared executor. An `apply-ready` module cannot be a
handoff, and handoffs cannot carry secret inputs, an engine, or an image. This
prevents a locality-free JSON document from being mistaken for permission to
mutate one or more hosts.

Policy enforcement is also kit-explicit. The following refs describe owners
that still have to be implemented; `status: unbound` is intentionally a blocker,
not a service-registration mechanism:

| Policy module | Selected architecture | Target scope | Unbound enforcement owner | Closed responsibility |
| --- | --- | --- | --- | --- |
| `stackkits-home-device-authority-policy-manifest` | Basement, Modern | Home control authority | `stackkits-home-device-authority-enforcer` | Configure device enrollment, credential issuer, and credential revocation policy |
| `stackkits-basement-identity-trust-policy-manifest` | Basement | Home control authority | `stackkits-basement-identity-trust-enforcer` | Device, human, and workload verification under Basement trust |
| `stackkits-cloud-identity-trust-policy-manifest` | Cloud | Cloud Sites | `stackkits-cloud-identity-trust-enforcer` | Configure Cloud human/workload issuers plus device, human, and workload verification; never device enrollment/issue |
| `stackkits-modern-home-identity-trust-policy-manifest` | Modern Home | Home control-authority node | `stackkits-modern-home-identity-trust-enforcer` | Home verification and outbound-only publication of verification-key/revocation references |
| `stackkits-modern-cloud-identity-verifier-policy-manifest` | Modern Cloud | Cloud worker nodes | `stackkits-modern-cloud-identity-verifier-enforcer` | Inbound verifier-state application and Cloud verification; issuance, enrollment, signing, and reverse distribution are denied |
| `stackkits-home-access-policy-manifest` | Basement, Modern | Home Sites | `stackkits-home-access-enforcer` | LAN/local ingress decisions and privileged step-up; LAN presence is not identity |
| `stackkits-local-autonomy-policy-manifest` | Basement, Modern | Home control authority | `stackkits-local-autonomy-enforcer` | Link-loss policy, forbidden cross-Site denial, and preserved local control |

Every row is bound to its exact generated policy artifact set, required Health
ref, and required evidence ref in CUE. A future implementation must replace the
unbound requirement with a typed executable owner and fresh evidence in the same
change; deleting the blocker or attaching a generic no-op adapter is invalid.

#### Basement native-Apply graduation map

The v0.8 single-node Basement plan has a complete local Product Apply composition. Modules outside that closed default graph remain contracts until their own typed runtime owners and evidence exist.

| Module | Current truth | Required independent runtime owner |
| --- | --- | --- |
| `security-baseline` | Exact node-local host adapter; first bounded pilot | Keep the script/contract-bound adapter and evidence path |
| `stackkits-home-host-security-runtime` | Home-only owner of inbound firewall, ssh and brute-force baseline. CUE-owned input-free policy artifact enforced through `internal/hostsecurity` (the engine behind `stackkit host security repair`); reports healthy only when every control is compliant or an owner-approved exception. Never closes the ssh session in use or a configured management network; keeps password logins as an open `no_authorized_key` finding until the owner has proven a key login of their own. In the full runtime-owner registry, not the single-target security-baseline path. Live home-host evidence pending | Declared-service ports are not yet a plan input, so apply-time firewall trusts LAN, overlay interfaces and container bridges on every port; `host security repair --resolved-plan` restricts to declared ports |
| `stackkits-core-host-bootstrap` | Node-local, provider-free pilot: prepares declared StackKit storage roots, observes an already bootstrapped Docker runtime | Bind to an authenticated execution channel before product registration; expand only via new typed operations and evidence |
| `stackkits-core-topology` | Declarative Home/Cloud site-topology authority; selects no runtime module, does no host or provider work | Keep site/node intent in the plan; lower only explicit downstream owners |
| `stackkits-service-catalog` | Declarative catalog authority selected directly into the plan | Keep workload/service selection in CUE; explicit owners consume the resolved catalog |
| `stackkits-access-policy-contract` | Shared declarative access-policy prerequisite; enforces nothing | Bind kit-specific enforcers to the exact policy with their own Health/evidence |
| `stackkits-storage-data-policy`, `stackkits-storage-allocation`, `stackkits-workload-data-binding` | Plan-only storage authority: every Application Kit names its persistent/cache allocation and data binding in ResolvedPlan; render nothing, mount/migrate/back up nothing | Keep allocation and placement facts in CUE/ResolvedPlan; workload and lifecycle owners consume them without product-specific compiler or renderer branches |
| `stackkits-workload-runtime-contract` | Shared delivery interface for workloads; selects no engine | Each workload binds its artifacts to an explicitly registered adapter; no kit-level runtime umbrella |
| `stackkits-basement-core-lite-runtime` | Required Basement-only generation and Apply owner. The CUE catalog fixes the single-node graph (Traefik, socket proxy, PocketID, TinyAuth, step-ca, LAN DNS, Kopia, Hub, StackKits server). The core that also ran Coolify 4.1.2 was removed; Coolify is available only through the Marketplace use case. Hash-bound Compose/OpenTofu artifacts carry pinned images, backup-marked persistent volumes, custody references, Healthchecks and probes. Local Product Apply binds the graph to Site/node/channel custody, realizes the PocketID/TinyAuth Owner binding, records signed evidence; empty workload sets and unregistered or tampered renderers are rejected | Keep the v0.8 graph single-node and local-authority bound; graduate HA and optional workloads independently (v0.9) |
| `stackkits-immich-runtime` | Apply-ready owner for the full Immich v3.3.4 server, machine-learning, PostgreSQL, database-init and Valkey graph. Provider-neutral, target-bound bundle with image digests, dependencies, internal network, opaque secret slots, volumes, backup intent, Health and the compiler-selected route/TLS descriptor; the executor SPI accepts only this closed bundle and requires apply receipt plus component/route readback. Product Runtime factories bind the full selector for Coolify, Komodo or standalone Compose plus Site, node, channel, catalog hashes, agent authority and Health | Provider/PaaS lifecycle stays external for Coolify/Komodo; standalone uses only local Owner custody and the fixed Docker Compose capability |
| `stackkits-cloudreve-runtime`, `stackkits-vaultwarden-runtime` | Apply-ready Files and Vault owners using the CUE catalog's image ref/digest pairs; each has its own closed adapter bundle, parser, executor, Product factory and three adapter registrations, and selects the common Application Lifecycle and shared storage/data/backup/recovery modules | Keep workload-specific validation at the artifact/adapter edge; reuse the common compiler, lifecycle, state and State Console |
| `stackkits-coolify-runtime` | Workload-scoped handoff. Native defaults install no Coolify; Marketplace is its optional owner. Accepts workload-bundle v2 with `apply`/`observe`, external credential/provider-lifecycle custody, mandatory digest, runtime, route and Health readback | Connect authenticated Coolify operations through the shared executor boundary; keep provider/server lifecycle outside |
| `stackkits-standalone-compose-runtime` | StackKits-owned no-PaaS adapter: owner-only digest-pinned Compose and env files, signed local secret custody only, attaches the entry service to `stackkit-basement-core`, emits Traefik host/TLS labels, proves service/image plus loopback HTTP readback | Keep Docker/server lifecycle outside the adapter; never promote the fixed Compose capability into generic command, path, socket or host authority |
| `stackkits-backup-core-contract`, `-backup-source`, `-snapshot`, `-restore`, `-recovery` | Plan-only backup lifecycle authority: backup-enabled persistent allocations flow through `backupSource`; snapshot, staged restore with safety snapshot and recovery bind to the common Application Lifecycle operations, phases, durable state, Owner approval and evidence. Render nothing, own no credential, target, provider lifecycle or multi-server orchestration; Photos/Immich, Files/Cloudreve, Vault/Vaultwarden consume the same chain | Keep the v0.12 Application Lifecycle the only execution/state owner; add target-specific backup implementations only behind its bounded operations |
| `stackkits-secrets-recovery-contract`, `-observability-evidence-contract`, `-lifecycle-update-contract` | Three non-executable shared contracts: no runtime target, artifact, Health or evidence claim, no host operation. Drift intent is the closed provider-free `driftPolicy` in every ResolvedPlan | Bind kit-specific secret recovery, drift, telemetry and update owners independently; no Core executor umbrella |
| `stackkits-home-backup-target` | Node-local Home Control Plane adapter observes the CUE-declared prepared backup root | Stay observation-only; backup jobs, repository lifecycle, retention and restore are separate typed owners |
| `stackkits-monitoring-agent-runtime` | Optional node-local collector intent plus one remote-only Product Runtime target per selected node; the catalog binds apply/reconcile/verify/evidence and post-Apply Health to the same artifact/Site/node without endpoints, credentials, provider details, sockets or management addresses | Supply the authenticated external Operations implementation through an admitted channel; collector/backend lifecycle and credentials stay outside StackKits |
| `stackkits-home-device-authority-policy-manifest` | Policy JSON plus unbound-owner requirement; isolated typed configuration adapter | Bind an authenticated Home authority backend only with pairing, possession proof, revocation and fresh exact-policy readback |
| `stackkits-basement-identity-trust-policy-manifest` | Policy JSON plus unbound-owner requirement; isolated typed verifier adapter | Bind an authenticated backend only with fresh device/human/workload verifier readback; no enrollment, issuance, signing or credential material enters the adapter |
| `stackkits-home-access-policy-manifest` | Policy JSON plus unbound-owner requirement; isolated typed adapter | Bind an authenticated backend only with fresh exact-policy readback; LAN presence never becomes identity |
| `stackkits-local-autonomy-policy-manifest` | Policy JSON plus unbound-owner requirement; isolated typed adapter | Bind an authenticated backend only with observable link-loss and local-control evidence |


`internal/guardproof/attackpath` (Guard B) is a pure read-side library, not a runtime owner: from one `Snapshot` (host-security evidence, access-gate route table, container inspection, backup credential locations) it builds a deterministic, bounded graph whose edges are `open`, `closed` or `unknown` with basis (observed, configured, inferred), source and observation time, and reports `confirmed` paths (every edge open) and `unresolved` paths (exactly one unknown edge). Missing, stale or unreadable evidence stays unknown. `Closure(before, after, path, intents)` reports `repaired` only when an edge of the path is observed closed after the before report and every named intended access is still observed working. It probes, scans and exploits nothing and claims no absence of other paths. Live attack-path repair receipt pending.
These are three implementation classes, not seven bespoke CLI branches: Core host execution is limited to the separately selected Security Baseline and Host Bootstrap; Home-local host execution and policy enforcement stay separate. A generic renderer or no-op policy adapter must never promote generation-only output to Apply-ready (Beads `.8.9`, `.8.10`, `.8.11`; evidence producer/trust graduation `.8.8`). The generation-only `stackkits-local-runtime` and `stackkits-home-extensions` umbrellas are no longer selectable: LAN DNS is contract-only, and private remote access, public publication egress and encrypted offsite backup each have separate generation contracts and typed owners.

Execution mechanics:

- **Node-local pilots.** The Core host-bootstrap and Home backup-target pilots are not registered by the product Apply path yet. Their constructors require one explicit `(siteRef, nodeRef)` binding and reject any other target before a host operation. The shared runtime target carries the opaque `executionChannelRef` from the plan's Host requirement (request-digest-bound; the adapter requires an exact match), with no address, endpoint, credential or provider reference, and the adapter has no generic command, package-manager, network, provider, credential or file-write capability. Target order, hostname, LAN discovery or "current machine" never select a channel; a multi-node Kit stays fail-closed until authenticated transports and their policy are registered.
- **Node-local health.** CUE health contracts with `scope: each-node` materialize one contract-hash-bound gate per selected node (Security Baseline, Core host bootstrap, Home backup target). Aggregate health stays the default. Every node-local runtime target has exactly one independently receipted health target on the same Site and node, so no dispatcher can assign one shared gate to an arbitrary worker or fabricate aggregate success from partial results.
- **Channel dispatcher.** `internal/runtimeexecutordispatch` accepts only a sealed parent request, groups exact single-node Runtime/Health pairs by opaque channel, filters each child to its immutable artifacts, plan metadata and Home access binding subset, re-seals the child under the child executor identity, keeps the parent's captured authorization instant, and verifies every child result through the shared runtime contract. Missing or unknown channels, aggregate health, cross-Site bindings, ambiguous owners, identity panics, partial authority sets and cross-node artifacts fail closed. It holds no transport or credentials. With the provider-neutral `runtimeapply.Journal` SPI fixed at construction, the sealed parent digest is the operation identity and each re-sealed child digest one fenced CAS step: completed children replay without re-execution, failed steps resume, an unresolved running step fails closed per the journal's abandoned-operation policy. A retried `stackkit apply` seals fresh evidence, opens a new operation and re-converges every owner; what a killed Apply strands is its application lifecycle operation, recorded as abandoned by a retry holding the lifecycle-mutation and output-root locks ([CLI.md](CLI.md)). Children report as `apply.channel` / `apply.owner` rollout events; execution is serial and no rollback is inferred.
- **Owner router.** Several executable owners on one node are routed by a service-owned `OwnerRouter` bound at construction to the complete canonical `RuntimeTarget` and one typed executor; it accepts routes for exactly one Site/node and opaque channel, partitions Health/access/artifact authority and re-seals every child. Matching only an owner name, module or requirement ID is forbidden. Channel dispatcher and router compose without learning endpoints, credentials, provider lifecycle, leases, generations or transport; journaled routing records outer and inner operations separately so recovery never repeats a verified owner. Compensation is a closed per-route declaration (`none` or `explicit`); executing it is the owning integration's receipted operation.
- **`ProductRuntimeOwnerRegistry`.** Immutable construction maps one closed CUE/catalog selector to an integration-owned local factory or an explicit `remote-only` registration (no local Operations dependency, no success stub); a request never contributes a factory or executor. It requires one service-owned execution-channel factory and fixes one root executor identity before authorization (a sealed request with another root identity fails). The channel DTO and factory/admission/local-builder interfaces are the canonical `runtimeexecutor.ExecutionChannel*` contract from `kombify-go-common` `791a699` (StackKits keeps Product-prefixed aliases for source compatibility), so Homelab or another authorized service can implement remote routing without importing StackKits internals. Preparation requires a registration and exact Health owner per target, rejects a channel spanning several Site/node authorities, admits every channel/Site/node scope before preparing any owner, and hands the channel admission a one-shot lazy builder for its `OwnerRouter`. Explicit local execution first requires a real local factory for every selected registration; an authenticated remote transport returns its own executor. Direct in-process execution is an explicit adapter choice, never inferred from an opaque channel ref. Repeated or failed local construction, panics, typed nils and missing executors fail closed. Endpoint, credential, transport, provider lifecycle, lease and generation authority stay private to the service-owned channel.
- **Static owner catalog and public facade.** `ProductStaticRuntimeOwnerCatalog` exposes value-only descriptors for every stable static Product factory (typed ID = the CUE/catalog owner ref); `NewProductRemoteStaticRuntimeOwnerRegistrations` resolves only an explicit service-owned allowlist and rejects blank, non-normalized, unknown or duplicate IDs. The Immich selected-PaaS owner needs its adapter ref and adapter-module ref. Cross-repository integrations use `pkg/productruntime`, never `internal/architecturev2`: it aliases the owner ID/selector/descriptor and the go-common channel, Apply-evidence Collector, Journal and recovery-custody interfaces and delegates catalog projections to the internal authority. `NewComposition` fixes an explicit remote-only allowlist, root identity, channel factory, Collector, Journal and Recovery store; `ApplyPrepared` and `ReconcilePrepared` accept an authenticated scope, a generated workspace, the current StackSpec/Inventory and (for reconcile) an exact recovery digest, re-resolve through the embedded CUE authority, require a byte-identical persisted plan, check compatibility, readiness and host-conformance freshness, take the held output lock and call the internal one-shot capability. Caller evidence and implicit local channels are absent from the request shape; evidence and recovery bytes are validated on both sides of the custody seams and only a hash-bound provider-neutral result returns. A continuation need surfaces as a typed `ReconcileRequiredError` with the opaque request digest.
- **Product service and CLI composition.** A journal-required registry form fixes the integration-owned SPI across both dispatcher levels; a product-service constructor fixes root identity, owner set, channel factory and Journal together, and only that service selects the multi-owner registry in `ExecuteProductApply`. The ordinary embedded service keeps the single-owner pilot for compatibility; production `stackkit apply` no longer selects it. The standalone CLI builds the v0.8 single-node Basement authority from local custody (`init --owner-source=local`): signed Owner/runtime binding, exactly one derived Site/node/channel, a local Owner registry, workspace-bound file Journal/recovery custody and evidence signed with the local key. `--local-site`, `--local-node`, `--local-execution-channel` are equality-checked overrides, never routing or authority injection (`generate` takes the first two for the same attest binding); caller evidence and foreign channels are rejected. The authority is host-local and provider-free: it executes only the CUE-selected Basement owners with registered implementations, cannot create servers, discover provider credentials, manage leases or claim provider/PaaS lifecycle, and Homelab invoking the published CLI cannot inject an executor, mint evidence or expand the operation set. The CLI registers all factories and local transport for the closed single-node default graph and opts into the file Journal and local collector explicitly. Optional modules, Modern/HA plans and external adapters stay fail-closed until their owners, channels, compensation and evidence exist.
- **Workload removal** is a destructive protocol, never a negative Apply. `stackkit remove --workload <ref>` verifies the Plan/generation/Apply closure, loads the exact sealed request retained in Apply recovery custody (recovery expiry limits retry authority, not the historical record), reduces it to one workload target with its executable and selected-adapter artifacts, re-seals the child and signs a fresh five-minute authorization with local Owner custody. The digest-pinned Standard process receives `stackkit.standard-workload-removal-request/v1` and returns `-result/v1`; success needs selected-owner readback `absent` bound to the exact requirement, instance and applied artifact digest. The content-addressed request/result pair is local Owner evidence; the opt-in `stackkit.workload-removal-evidence/v1` projection (no applied artifact content, checked by a StackKits-owned parser for workload, Site, node, channel, owner, artifact, window and result equality) may cross a pinned channel. Its digest gives integrity, not authenticity: consumers authenticate the pinned producer channel, compare expected custody identity and verify the authorization bytes only against an Owner key established separately. Legacy `--purge`/`--force`, raw provider deletion, unselected targets and generic commands cannot enter this path.
- **Backup path.** The v0.8 backup reuses that local authority. Before configure, status or snapshot side effects it binds the Plan identity, manifest and generation receipt, current Apply result and signed receipt, and the CUE-generated Kopia policy; the passphrase lives in owner-signed custody and crosses a redacted stdin boundary. Snapshots are journaled under `.stackkit/backups/` as owner-signed, operation-ID-idempotent `stackkit.local-backup-snapshot-anchor/v1` records. Homelab may display or dispatch the CLI but cannot supply repository credentials, rewrite the policy or replace local PocketID/TinyAuth/step-ca authority. Full and Lite Basement Core use the same Kopia implementation with distinct generated source policies: Full keeps its managed volumes and legacy source identity; Lite selects its PocketID, step-ca and TinyAuth volumes plus selected backup-enabled application volumes, with its own artifact path naming the Lite Core module, and admission binds the policy to that exact Core runtime. Neither includes the other's volumes; both share the dependency graph, writer custody, snapshot and restore lifecycle. Restore activation binds the complete source volume set to the selected Core and applications; missing or foreign volumes fail admission. Full and Lite share the runtime owner and verifier, which validate the selected profile's Compose output and health.
- **Upgrade recovery** follows the executor that performed Product Apply: Compose for the v0.8 Basement default, not the alternative OpenTofu renderer. `stackkit.executor-state-snapshot/v1` provides private content-addressed blobs, owner signatures, an operation marker as final commit, an offline-verified installed-release proof, recovery-executable byte matching and re-verification of the persisted Kopia anchor plus the current PocketID Owner binding; CAS objects publish atomically under one non-blocking store lock with directory durability sync where supported. The public upgrade checkpoint reaches it through the sealed current-state constructor, which re-runs the Plan/Generation/Apply gate and binds every captured artifact to its manifest and receipts; Full and Lite take their Compose and source-policy artifacts from the exact Plan-owned runtime and snapshots retain module and artifact identities (older snapshots without profile fields are Full-only). These are implementation and local verification claims; exact-candidate upgrade and rollback on a test host remain pending. OpenTofu state is required only when Apply selects an OpenTofu state owner; unsupported targets fail before side effects.
- **Journal and recovery custody.** `ProductApplyFileJournal` is the provider-free durable option: it opens and validates the held workspace without creating files, lazily creates private control directories on first operation, stores one canonical private record per operation under the workspace control root, serializes each with a non-blocking cross-process advisory lock, atomically replaces and syncs `0600` state and rotates a random fence on every resume (the latest Begin owns recovery; older writers lose CAS; exact final state replays without re-executing). Corrupt or noncanonical records, foreign operations, stale tokens, invalid transitions, unsafe filesystem entries and uncertain atomic writes fail closed. A server may inject a DB-backed implementation of the same SPI. Operation state alone is not restart authority: a configured registry also requires a `ProductApplyRecoveryStore`, and before the first executor call the Shared bridge seals a recovery capsule (verified internal request, reconstructed Shared request, plan-owned output root, earliest evidence expiry) that the store must return byte-identical; missing custody, panics, substitutions or conflicts fail closed. The file Journal implements it beside the Journal record. An access-bound request cannot reuse its old `authorization_time`: the service builds a `stackkits.product-apply-continuation/v1alpha1` contract with freshly collected and verified evidence, keeping the original recovery lookup identity and immutable plan, artifact, executor and requirement bindings. The reconcile core loads one capsule after restart, rejects expired or foreign authority, rebuilds only the construction-owned routing tree and resumes through the fenced Journal; a persisted successful owner is not prepared again. `Service.ReconcileProductApply` wraps it with a fresh CurrentResolution, workspace/output-lock reacquisition and plan/manifest/receipt/artifact revalidation. Access- or backup-target-bound continuations need the service-owned evidence collector; verification time is sampled after collection and admission samples again after loading custody, and both the original authority and fresh evidence must be valid, so slow reads cannot extend an expired authorization (an expired capsule needs a new authorized Apply). A continuation's result binds its own request digest: the registry seals a capsule for it under that digest before the first executor call, valid no longer than the original authority; Verify, upgrade checkpoints and Advanced reconcile load the applied request by that digest.
- **Partial failure** is not collapsed into a generic error: `ProductApplyReconcileRequiredError` exposes defensive copies of every validated `runtimeapply.Operation` and its `reconcile-required` Snapshot (for nested dispatch the outer channel and inner owner operations; the inner ID equals the outer child-step digest). Successful steps carry only their verified Shared Runtime result, failed steps one closed failure code, pending work stays explicit, and the typed executor error is the cause. Provider payloads, logs, endpoints, credentials, leases and handles cannot enter this evidence. Reconciliation itself is an explicit integration-owned operation, never an automatic retry or rollback.

### Approved RIL action and recovery boundary

The Architecture-v2 CUE catalog retains the closed approved-action facts:
primitive identity, operation class, risk, approval and grant requirements,
target scope, recovery relationship, evidence shape, executor identity, and
explicit provider/lease/credential/transport/command prohibitions. Module
extensions remain bound to their exact module and provider contracts.

Exactly thirteen primitives are executor-bound: `verify-stackkit-state`,
`start-service`, `stop-service`, `restart-service`, `update-service`,
`check-backup`, `run-backup` and the six host primitives
`start-host-container`, `stop-host-container`, `restart-host-container`,
`start-host-unit`, `stop-host-unit` and `restart-host-unit`. Each uses the approval class
`agent-equipment` (the acting agent's equipment answers the Gateway Decision),
and the released binary carries one contract-hash marker per primitive that
must equal the normalized catalog. The matching CLI commands (`verify`,
`service start|stop|restart`, `application control` by its `--action`,
`upgrade`, `backup status`, `backup run`) refuse an
`--expected-ril-primitive-hash` that differs from their own primitive's hash.
The service power primitives take an optional `application-ref` input
(`object:application/<container id>`) that names an adopted application; the
node then runs application control of exactly that container with the
primitive's own verb. A host primitive (executor `stackkits-guard-host-executor-v1`,
run by the Guard itself, not by a StackKits command) binds exactly one verb and
one object: `host-container-ref` (`object:container/<container name or id>`) or
`host-unit-ref` (`object:unit/<unit>.service`) on a runtime-instance target; the
Guard refuses a StackKits-managed container and every protected container or
unit. Every other primitive stays contract-only.

`grant.connectorBindingRequired` is `false` for exactly the executor-bound
primitives and `true` for every contract-only one (CUE enforces both). An
executor-bound primitive's authority is the acting agent's equipment receipt
plus the Gateway lease and claim, so the managed service entry
(`run_managed_service_action`) creates its cards without a connector binding.
An agent that creates the card through its ril-ops connector still binds it to
a connector binding, and that binding must carry the primitive's own grant
scope (for example `stackkit-service-restart`); a binding for any other scope
cannot drive the primitive.

Those facts are metadata, not a StackKits-hosted RIL executor. Homelab owns
action cards, admission, durable idempotency, dispatch, transport, runtime
inventory, and provider/server lifecycle. StackKits exposes no RIL HTTP route
or replay ledger. It executes its provider-neutral local behavior through the
CUE-generated StackAction contract or the standalone CLI, revalidating local
authority and producing local lifecycle evidence. Standard Mode remains
independent of Homelab.

### External infrastructure authority

StackKits has no demo/test server-provider lifecycle authority: it defines no
server cardinality, lease, provider-resource ownership, mutation, cleanup, or
second-provider rules.

Homelab owns provider adapters, execution authority, durable allocation and
cleanup ledgers, and native absence proof. Simulate may exercise those contracts
as an optional harness. StackKits receives only an already supplied host through
`ExternalHostBinding` and returns OS/host evidence through
`HostConformanceReceipt`; it neither knows nor reconstructs the resource behind
the opaque references.

The productive on-host flow is `stackkit host conformance --binding <file>`.
The command validates the closed provider-free binding, hashes the exact running
StackKits executable (the running inode on Linux), requires that version and
digest to equal the Candidate authorized by the binding, and performs only
read-only allowlisted local probes of the
Linux OS tuple, architecture, kernel, container-runtime binary, virtualization,
and nested-virtualization flag. It makes no network, SSH, provider, lifecycle,
mount, bridge, container-run, or external-IP probe. Its stdout is exactly one
Receipt JSON document; `--output` creates a new non-overwriting `0600` artifact.
The command is excluded from deploy logging and rollout telemetry so provider,
tenant, and node environment metadata cannot enter this evidence path.

Receipt production does not complete host admission by itself. The orchestrator
attaches the exact Binding and Receipt to the same base Inventory node and then
resolves the final canonical plan. The final `planHash` covers both envelopes.
Architecture v2 Apply requires one fresh `conformant` Receipt for every external
Binding and rejects missing, stale, degraded, incompatible, or unverified
evidence before readiness or executor handoff. A plan with no external Binding
needs no Receipt. This is execution admission for an external handoff, not a
compatibility-matrix or prerelease gate.

Without a versioned CUE-owned OS support policy, the producer deliberately emits
an `unverified` OS check. The future controlled public projector is the only
component allowed to turn admitted, current Receipts into positive OS support
documentation; provider or device runs can never do so directly.

Provider/device runs may be recorded as separate operational evidence, but they
do not define kit compatibility and do not gate pre-beta releases. Concrete
addresses, provider/device locators, credentials, ownership, and cleanup state
remain outside StackKits contracts and public evidence.

Managed dispatch follows the same ownership boundary. Homelab selects and
transports a bounded operation; StackKits accepts only the generated
`/api/v1/internal/stack-actions/*` vocabulary. The former RuntimeAction and RIL
routes and their public Go projections are absent. Shared packages still owned
by StackKits are projected from the exact pinned module during OSS export.

## Major Containers

| Container | Location | Responsibility |
| --- | --- | --- |
| CLI | `cmd/stackkit`, `internal/*` | Standalone operator workflow: init, validate, generate, plan, apply, verify, upgrade, drift, registry inspection, logs, and recovery commands. |
| Catalog CLI | `cmd/stackkit/internal/catalogcmd` | Module authoring and embedded registry inspection; registered by the CLI with its existing output policy. Publisher-only operations keep their build tags. |
| API server | `cmd/stackkit-server`, `internal/api` | HTTP surface for catalog, canonical `stackfile.cue` schemas, versioned validation, logs, capabilities, and OpenAPI, plus the StackKits MCP at `POST /mcp`. Every v2 Core runs it as a component and routes only `/mcp` (see [StackKits MCP on every Core](#stackkits-mcp-on-every-core)). |
| Content Bridge | `cmd/stackkit-content-bridge`, `internal/contentbridge`, `modules/content-bridge` | Opt-in, read-only node component that answers consented `homelab-content/v1` counts (Photos from Immich first) to the Gateway. Separate from kombify Guard; no internet egress; answers only the granted consent tier (decision record: [ADR-0050](ADR/ADR-0050-content-bridge-node.md)). |
| CUE contracts | `foundation/`, `basement-kit/`, `cloud-kit/`, `modern-homelab/`, `modules/`, `use-cases/` | Schemas, defaults, constraints, module and use-case contracts, and deployment shape. |
| Composition/generation | `internal/cue`, `internal/iac`, `internal/tofu`, `internal/terramate` | Bind CUE/spec data into generated deployment artifacts and execution adapters. |
| Public docs | `README.md`, `docs/` | Homelab/BaseKit OSS documentation and CLI install contract. |
| Release automation | `.github/workflows`, `.goreleaser.yaml`, `scripts/public/` | CI, release, server image, private website validation, and curated Homelab/Basement Kit OSS mirror sync. The old `scripts/sync-public.sh` path is intentionally deprecated. |

## Homepage Start Page

No current kit deploys Homepage. The contract for its generated files and for
the overlay a person or an agent owns (`/etc/stackkit/homepage/custom/`) is
declared in `modules/homepage/module.cue` and described in
[Homepage Start Page](HOMEPAGE_STARTPAGE.md).

## Core Data Flow

1. `stackkit init --owner-source=local` verifies the exact published release,
   writes the CUE-governed `stack-spec.yaml`, and establishes owner-only local
   custody plus the desired PocketID/step-ca Owner projection.
2. `stackkit validate` resolves and validates intent without persisting rollout
   state or initializing deploy observability.
3. `stackkit generate` resolves the same intent through the embedded CUE
   authority, atomically persists the canonical ResolvedPlan, and writes only
   hash-bound deterministic Compose/OpenTofu artifacts and generation evidence.
4. `stackkit plan` previews the exact generated OpenTofu change set.
5. `stackkit apply` consumes only the local ResolvedPlan, local Owner custody,
   generated artifacts, and local execution channel. It realizes the Basement
   core, binds the PocketID subject through TinyAuth to `ownerRef` and step-ca,
   and records owner-signed local Apply evidence.
6. `stackkit verify` revalidates release receipt, generation/Apply lineage,
   Owner binding, selected services, Healthchecks, routes, and executable probes.
7. `stackkit upgrade`, backup/restore, and drift operations extend that same
   local evidence chain. Homelab may dispatch the pinned binary and display
   results, but never becomes lifecycle authority.
8. Provider creation, credentials, raw SSH transport, server allocation, and
   host lifecycle are external handoff concerns. They are not StackSpec intent
   and do not enter the standalone lifecycle.
9. `stackkit-server` exposes catalog, canonical schema, versioned validation,
   logs, and capability discovery over HTTP.

## Routing Ownership

The standalone Compose default uses the StackKits-owned router. Each workload
has exactly one execution owner and one routing owner. Enabling an optional
platform does not transfer existing workloads or their routes implicitly.

For a workload explicitly assigned to Coolify, generated routes must be served
by the selected Coolify Traefik/proxy authority; a second StackKits router must
not serve the same route. Any transition must reconcile listener and route
ownership before activation. Under `ADR-0054`, Kit-Traefik owns host ports 80
and 443 unconditionally, including when the optional Coolify `4.7.5+` Layer-3
Marketplace extension is enabled (`coolify-proxy` never claims public ports,
and traffic traverses the zero-custody `coolify-cookie-scrubber`). Dokploy,
Komodo, and Runtipi are retired as Layer-2 PaaS runtime targets.

StackKit must not add a second Traefik instance, an Nginx bridge container, a host-side proxy, or a browser/test-only forwarding workaround to make service URLs appear reachable. Such a path is a routing bypass, not production evidence. If StackKit later supports another PaaS without an integrated router, that adapter contract must explicitly include one StackKit-owned router and the generated dashboard/status output must label it as such.

### Joined Cloud core (Modern Homelab)

A Modern Homelab seeds workload `cloud-core` with alternative `joined` on the
Cloud edge node. Module `stackkits-cloud-core-joined-runtime` runs only
Traefik, the Docker socket proxy and `stackkit-server` with the Access Gate.
It has no Pocket ID, TinyAuth, hub, MCP, client-setup or base-host route: the
Home identity stays the only identity provider. The Cloud Kit cannot select
`joined`, and a Modern plan cannot select the standalone Cloud core.

- Compose project `stackkit-cloud-core-joined`, networks
  `stackkit-cloud-core-joined` (application routing) and the internal
  `stackkit-cloud-control-joined`; the only volume is the public TLS ACME
  store. The artifact does not depend on the domain.
- Public listeners: TCP 80 answers only ACME HTTP-01; TCP 443 carries the
  application routers and the per-host gate launch routers, every one behind
  `stackkit-access-gate-remote@docker`. Without an application route Traefik
  ignores `stackkit-server` (`traefik.enable=false`), so the gate listener is
  not reachable through a default router.
- Loopback only: the Traefik ping listener (no insecure API) and the
  `stackkit-server` API on `127.0.0.1:8082`.
- Until the member identity join installs joined trust, the gate refuses
  every remote request; the server looks for it every five seconds. DBSC POSTs
  pass the gate on a browser-session host and are refused by the identity
  handler behind it. The joined core admits only public human or human+device
  user routes
  (`accessgatetable.JoinedCloudRouteRefusal`): the plan compiler and the
  renderer refuse anonymous, workload, agent, sign-in and remote-opted-in
  administration routes, which the gate would decide without a Homelab
  session. Traefik reads
  `stackkit-server` exactly when the gate table has a route.
- The artifact check rebuilds the expected artifact from its route table
  (no LAN listener) and compares byte for byte, so every launch router keeps
  its full tuple and host.
- The executor, CLI and runtime bindings for this core are not wired yet;
  generation renders its Compose, OpenTofu and Terramate artifacts.

### StackKits MCP on every Core

Every v2 Core module (Basement, Basement lite, Cloud and Cloud standalone)
runs a `stackkit-server` component. The Core's own router publishes its MCP
endpoint at `POST /mcp` on the base host. The joined Cloud core of a Modern
Homelab (see [Joined Cloud core](#joined-cloud-core-modern-homelab)) also runs
`stackkit-server`, but routes no MCP endpoint and no base host. This is the owner principle that
every installation carries the StackKits MCP, just as it carries the CLI
(the private ADR-0044 decision record).

- The container runs the `stackkit-server` binary of the release that applied
  it, on a digest-pinned `alpine` base. Apply stages the binary from beside
  the running CLI. No `stackkit-server` image is published.
- The route matches the base host and the exact `/mcp` path. It has a router
  rate limit and no TinyAuth forward-auth; on a Cloud Kit's public listener
  the remote Access Gate enforces the base host's reach first. The server's
  dedicated MCP token is the only credential, and the REST API is not routed.
- Apply mints the MCP token once, into
  `.stackkit/custody/stackkit-server/mcp/token` (owner-only). The server reads
  it through `STACKKIT_MCP_TOKEN_FILE` on a read-only mount. Re-apply keeps
  it, and `stackkit remove` deletes it.
- `/mcp` inherits the base host's exposure: the site LAN address on
  Basement, the public edge on Cloud. On the host, the server listens only on
  `127.0.0.1:8082`.
- The container runs as the account that owns the credentials, drops every
  capability and has a read-only root filesystem.
- Verify probes `/health` on that listener and the router admin API for the
  `stackkit-mcp` router. Traefik loads that router only from a running,
  healthy server container, so a missing or unrouted endpoint fails Verify.

#### Host repair receipts

The local queue lives in `.stackkit/mcp/spool`. The current `host-exec`
command has no repair executor. An otherwise admitted job therefore returns
a `failed` receipt, consumes no repair attempt and makes the command exit
unsuccessfully. A `succeeded` receipt requires the executor callback to run
and return success. Confirmation that the service recovered requires a
separate observation.

The queue serializes publication and consumption and requires a filesystem
that supports durable directory updates. The worker moves each job from
`pending` to `held` before invoking a callback. It removes the held file
only after saving the matching record in `receipts`. Existing jobs and
receipts keep their original IDs and contents.

If storage fails before the move, repair the storage and let the next drain
pick up the pending job. If a job remains in `held`, compare the matching
receipt with the actual service state. Without a receipt the outcome is
unknown. Keep that evidence for reconciliation and never requeue the held
file. Any subsequent repair needs a new job and the ordinary checks.
Other jobs can still be processed while a held job needs review.
If an old job reappears in `pending` with an ID already held or recorded,
the worker refuses the duplicate. After reconciling its ID and outcome,
archive the duplicate outside the queue and preserve the original evidence.

## Current Technical Stack

| Area | Current source |
| --- | --- |
| Go | `mise.toml` toolchain: `1.26.8`; `go.mod` language minimum: `1.26.5` |
| CUE library | `cuelang.org/go v0.15.4` |
| CLI | Cobra `v1.10.2` |
| HTTP server | Go `net/http` with `ServeMux` |
| IaC engine | OpenTofu, packaged with StackKit release artifacts |
| Task runner | `mise.toml` |
| Public release checks | `scripts/release/*.mjs`, `.github/workflows` |

## StackKit Layers

Every StackKit resolves through the canonical layers:

- `foundation`: host bootstrap, security baseline, owner/break-glass, secrets bootstrap, base network, minimal telemetry, and preflight policy.
- `platform`: runtime, PaaS adapter, reverse proxy, DNS/TLS, identity provider, login gateway, service registration, logs, and health.
- `application`: user-facing use-case modules such as photos, vault, media, files, smart home, dev, and AI.

Layer definitions are enforced by CUE contracts.

## API Surface

The API server registers endpoints in `internal/api/server.go`; the general contract source is [../api/openapi/stackkits-v1.yaml](../api/openapi/stackkits-v1.yaml). Node-operational StackAction fields, vocabularies, and paths are owned by [../foundation/stack_action.cue](../foundation/stack_action.cue), which generates `internal/stackaction` and marked OpenAPI regions. No separate RuntimeAction or RIL HTTP admission surface exists in StackKits. The human summary is [API.md](API.md).

Public unauthenticated endpoints:

- `GET /health`
- `GET /api/v1/health`
- `GET /api/v1/openapi.yaml`

Protected endpoints cover:

- capabilities
- StackKit list/get/schema/defaults
- full and partial validation
- tfvars and preview generation
- deploy log list/get/stream

## CLI Surface

The implemented top-level command groups are documented in [CLI.md](CLI.md):

`init`, `prepare`, `generate`, `plan`, `apply`, `verify`, `remove`, `status`, `validate`, `app`, `break-glass`, `backup`, `compat`, `agent`, `kit`, `logs`, `registry`, `completion`, and `version`.

## Source Of Truth Boundaries

| Concern | Source |
| --- | --- |
| Technical deployment contract | CUE files in this repo |
| Workload Compose rendering | `AppModuleV3` in `modules/<module>/module.cue`, rendered by `internal/engine`; an own application by `internal/runtimeexecutor/nativehost`; Core rendering through `internal/engine/core` |
| Registry and catalog | Embedded CUE-derived public registry snapshot |
| Installed release and lifecycle state | Verified GitHub Release Index cache plus local `.stackkit/` state and evidence |
| API wire shape | `api/openapi/stackkits-v1.yaml` plus server tests |
| CLI behavior | Cobra command definitions and tests |
| Architecture overview | `docs/ARCHITECTURE.md` |
| Cross-repository priorities | GitHub Projects |
| Milestones | Owning `ROADMAP.md`; current projections follow its registered generator |
| Executable work | Repository-bound Cloudflare Beads |

Historical V5/V6 and CUE-audit planning content has been folded into ADRs, Beads, the architecture manifest, and this overview. Do not reintroduce standalone architecture-version or task-tracker Markdown files.


### Basement internal PKI runtime ownership

The native local internal-PKI adapter uses the existing owner-custodied Ed25519
root and online step-ca intermediate. Traefik owns ACME leaf keys, issuance and
renewal. The issuer and ingress explicitly use 24-hour leaves with the native six-hour
renewal window and ten-minute polling interval. The health check requires more
than five hours fifty minutes remaining (21,000 seconds), allowing one polling
interval without accepting an expired certificate; CA lifetime is independent of leaf lifetime. Existing legacy
ACME configuration upgrades through the signed runtime-custody journal without
replacing established CA material or custom provisioner claims.

Apply observes actual ingress certificates using the compiler DNS identity and
regular TLS verification against the custodied root. Exact SANs and acceptable
public-key strength are required. `product-local-owner-root` trust distribution
means verified consumption by the local product using the existing mounted root.
It does not assert OS trust-store installation, remote-node distribution or trust
on a second LAN client. Remote trust targets remain unsupported by this local
adapter. Catalog `native-local` describes this implementation boundary; it is not
live acceptance evidence.

### Stored plans across installed CLI releases

D-2026-12-10-02 supports installed clients across the last ten published releases
of a channel or ninety days, whichever admits more. Stored plans do not carry
publication dates or channel history, so the CLI uses mechanical schema
compatibility: it accepts plans from other releases in the same compiler
namespace if the complete CUE schema, Definition and selected catalog bodies
still validate. This also admits compatible plans beyond the minimum window.
Renderer provenance must agree with the producing compiler, rather than equal
the installed CLI's release. Comparison with a fresh resolution ignores only
the compiler/renderer release labels and their derived plan hash. Execution,
generated artifacts and Owner approval remain bound to the original stored
plan and its exact hash; semantic changes still require regeneration. Unknown
schemas, compiler namespaces and changed semantic contracts retain actionable
diagnostics.
