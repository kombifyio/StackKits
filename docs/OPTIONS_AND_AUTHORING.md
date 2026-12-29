# StackKit Options and Authoring Matrix

> Last verified: 2026-09-27

This page is the compact contract for adding or promoting StackKit options. CUE
is the technical source of truth. The canonical ResolvedPlan, local Owner
custody, and lifecycle evidence own deployment state. Hosted catalog or
database projections are optional mirrors; standalone operation does not
depend on them.

## Roles

| Role | Meaning | Release requirement |
| --- | --- | --- |
| `default` | Enabled by the kit without user action. | Fresh-target smoke, first-run path, auth/routing, backup classification, upgrade notes, and registry/CUE hash parity. |
| `alternative` | Curated swap for a default in the same group. | Same generated contract shape as the default, documented migration/limits, and explicit user selection. |
| `optional` | Available but off by default. | CUE validation, generate path, documented enablement, and known gaps. |

## Operator-owned configuration surfaces

Some configuration belongs to the person or the agent operating a deployed
stack rather than to the generated artifacts. The StackKit owns the generated
side and never overwrites the operator-owned side.

| Surface | Owner | Contract |
| --- | --- | --- |
| Homepage overlay under `/etc/stackkit/homepage/custom/` | Operator or agent | Declared in `modules/homepage/module.cue`; see [Homepage Start Page](HOMEPAGE_STARTPAGE.md). |
| Homepage live widget credentials | Node-local custody only | Plaintext OpenTofu variables (`HOMEPAGE_VAR_*`) are prohibited so secrets never enter OpenTofu state; only the unauthenticated internal Traefik widget is active by default, while authenticated widgets require node-local `HOMEPAGE_FILE_*` mounts outside OpenTofu state. |

## Platform services

`stackkit use-cases platform --kit basement-kit` prints the release's
`stackkits-platform-catalog/v1` document. The same choices are available
through `stackkit_platform_catalog` in MCP and `catalog.platformCatalog` in
the published catalog. Omit the kit to inspect all entries.

Native `stackkit init` accepts repeated `--platform-service service=option`
arguments. MCP accepts the same pairs as `platform_services`. For example,
`--platform-service dns-filter=adguard-home --platform-service it-wiki=wiki`
selects native workloads with the usual placement and profile checks.
`--platform` still selects an application runtime adapter.

Before generating AdGuard Home, set `workloads.network.settings.dns-policy`
with `selectedClients`, `localResolver` and `blockedDomains`. The client list
and local resolver must come from the owner. Basement Kit also supports
`--platform-service dns-filter=pihole`. Pi-hole reads the administrator
password from node custody. Configure lists in its private dashboard. Leave
`workloads.network.settings.lan-listener` off until the owner approves
a trusted LAN. Opting in enables TCP and UDP on port 53535. Check each
client can reach the filter before changing its resolver.

For the draft personal IT Wiki, select `--platform-service it-wiki=wiki`.
It runs on Linux amd64 and stores `kombify.wiki.v1` in
`/var/lib/wiki/wiki.db` on `wiki/state`. The reader uses a private
`local` or `remote-private` route with native authentication. A local
writer starts with an empty connection and needs no kombify account.
The private image requires a pull grant delivered through Wallet.

On an untouched, empty local writer, `stackkit setup wiki --owner-approve`
can seed three example pages. It preserves existing data and checks the
private HTML reader, search, graph and read-only MCP (`wiki_read`).
Verification on a guest using released artifacts is still pending.

For a file-based wiki, select `--platform-service it-wiki=dokuwiki`.
Follow the [owner setup guide](../use-cases/wiki/agent/file-wiki/SKILL.md)
to initialize closed access and verify the administrator. DokuWiki has its
own storage and offers neither native kombify Wiki MCP nor replication.
Changing the selection does not migrate existing data.

Required services use the kit defaults. Only `install` options are accepted.
Traefik retains ports 80 and 443 and Access Gate routing. A `recorded`
alternative reports its pending requirement and cannot replace the proxy.

Remote-private access (publicly trusted TLS certificates, Pocket ID passkey
sign-in and enrolled-device verification via `kombify.me` or an own domain,
with zero VPN app) is enabled by default across Basement Kit, Cloud Kit and
Modern Homelab (`enabledByDefault: true`, `required: false` so explicit
`local-only` opt-out remains valid). Unauthenticated `public` access is never
default. Selecting a reachability option records the desired post-apply tool in
`platformServices` without publishing an unauthenticated route, enrolling a
device or storing credentials. Use the existing `stackkit reach enable`
workflow for a tunnel on a named home server, or `stackkit vpn enable --tool`
for an optional additive VPN. A VPN can reach an explicit `local-only` site
(`lab.home`) and never satisfies a `remote-private` HTTP route; explicit
`local-only` mode refuses tunnels and `kombify.me` fail-closed.

## Current Basement Kit Platform Matrix

| Concern | Release value |
| --- | --- |
| Default core and application realization | Standalone Compose is the complete primary experience. New Basement and Cloud core choices resolve to `standalone-compose`; application delivery defaults to Compose. No Coolify services are installed by the default core. |
| Optional Layer-3 extensibility | Marketplace owns the optional Coolify 4.7.5+ app store and custom-apps extension outside default core (`AUTOUPDATE=false`, behind Kit-Traefik and the required `coolify-cookie-scrubber` sidecar in both modes; never managing curated core apps). Apply bootstraps `kombify-agent-apps` with a scoped `{read, write, deploy}` token behind the engine-agnostic `layer3-extension/v1` deploy seam (used optionally by Dev Gitea/Forgejo Git deploys and Sites Factory Compose custom-domain exports via `stackkit coolify facade --execute` and StackKits MCP; no Dokploy in 1.0). Single-node installs run in `single-node-trusted-owner` mode; `isolated-extension-vm` executor-side isolation (zero Core-host SSH, mandatory cookie-scrubber on private mesh IP) is wired, while multi-host plan-compiler emission and cross-node OIDC/CA handoff remain pending. See ADR-0049 (amended) and ADR-0054. |
| Layer-2 PaaS platforms | Komodo, Dokploy and legacy core Coolify `4.1.2` are removed (ADR-0054); their adapter values are refused. Coolify `4.7.5+` is only the optional Layer-3 Marketplace and custom-apps extension. |
| Legacy PaaS values | Historical `paas: none` is not the native `standalone-compose` alternative. `dockge` is not a native platform alternative. |
| Dockge status | Experimental/constrained Compose manager service only; not a normal Basement Kit PaaS. |
| Native module profiles | `stackkit/v2alpha2` selects each module's `computeProfile` explicitly. The default standalone core supports its declared profiles without becoming a reduced edition. Historical `lite` module IDs remain stable; they do not force Photos or Media to the same profile. Immich Lite is a separate workload alternative. See ADR-0039 and ADR-0042. |
| Legacy low compute tier | Explicit `stackkit/v2alpha1` retains `install.computeTier: low` and CUE `computeTierGraphs.low` for compatibility. Cloud and Modern do not publish that legacy graph. It is not a native module-profile default. |
| Media | Optional Architecture v2 Jellyfin with declared module-local `standard` and `high` profiles (`docker.io/jellyfin/jellyfin:12.1`, digest-pinned). Native Core Lite does not globally exclude Media. The old v2alpha1 `low` graph still excludes it. Separately selected Navidrome music and Audiobookshelf audiobooks have native administrator/library-scan setup. Library bytes are owner-custodied and not a StackKits backup source; application state is covered separately. No `*arr` services. |
| Smart Home | Optional Architecture v2 Home Assistant container (`ghcr.io/home-assistant/home-assistant:2026.12.3`, digest-pinned) on Basement/Cloud/Modern. Native product MCP is `/api/mcp` on `https://smart-home.<domain>`. Generate writes the reverse-proxy baseline and Homelab owner intent (`homelab`). No HA OS/Supervisor parity, no Zigbee/MQTT runtime in this slice. |

The executable selection authority is the CUE workload catalog in
`foundation/architecture_v2_catalog.cue`, combined with the selected kit's
`Definition`. A use-case package can describe planned tools or integration
profiles; that description does not make them selectable through native
`init`, `resolve`, or `apply`. Unknown alternatives fail admission.
Here, native means the StackSpec `workloads` path, including explicit v2alpha2
selections and the retained v2alpha1 graph adapter. Older `application`-based
compatibility composition can describe other tools; it does not establish
their native rollout support.

| Application | Native default alternative | Additional native alternative or limit |
| --- | --- | --- |
| Files | `cloudreve` | We recommend Cloudreve for sharing. Choose `files.storage=nextcloud` with `files.office=euro-office` for browser editing on one node. OpenCloud is also selectable with `--use-case-alternative files=opencloud`. Add OCR with `files.archive=paperless-ngx` or choose `files.archive=papra` for a lightweight archive. |
| Photos | `immich` | `immich-lite` is an explicit alternative without ML search. Core Lite does not select it implicitly. |
| Media | `jellyfin` | No bundled `*arr` stack; the owner supplies and retains custody of the media library. |
| Smart Home | `home-assistant` | Choose `openhab` for Things, Items and rules. Home Assistant Container on a home node can run a local Matter Server (`lan-discovery` + `matter-server`) or an Apple Home LAN bridge (`lan-discovery` + `homekit-bridge-ip`) when explicitly enabled. Cloud placement grants no home LAN access. Use `stackkit setup smart-home-integrations` to inspect and configure supported ecosystems. |
| Game | `calagopus` | `pterodactyl` is the explicit alternative (ADR-0048); existing installations keep their recorded platform. Minecraft Java, Paper and Bedrock, Terraria and Valheim are curated profiles created by `stackkit setup game`. Each Wings holds a governed Docker lifecycle-owner approval (ADR-0043); running game servers are stopped with their own stop command around every snapshot and restore. |
| Mail | `roundcube` | Client-first webmail for an existing external mailbox; no mail server, SMTP listener or DNS. `stackkit setup mail` stores the owner's IMAP and SMTP servers (explicit `ssl`/`starttls`) and verifies a real login; before that Roundcube refuses logins and never offers a free-form server. The route serves autoconfig, autodiscover and an unsigned Apple profile. To host mail, select Stalwart on a separate Cloud node. |
| Mail (dedicated role) | `stalwart` | `--use-case mail --use-case-capability mail.node-role=stalwart` selects the server workload alone. Own mail server on a dedicated Cloud Kit node with a fixed public IPv4 (ADR-0046, amended 2026-09-25): it shares its node with no other application workload, and home nodes are refused. Publishes TCP 25, 465, 587, 993 and 4190; the route host is the mail host name. `stackkit setup mail-server` creates the domain and first mailbox, optionally configures an outbound relay, prints the DNS records and verifies IMAPS and submission. |
| Dev optional host | `workbench-host` | Off by default on all three kits. Exact public Workbench Cloud Linux x64 host archive 0.8.16, verified SHA256, downloaded without a credential. Container UID 10000, persistent isolated home/workspace, explicit Connect/provider setup, no socket mount. Experimental; M13 acceptance pending. |
| Automation workflows | `n8n` | Owner-operated visual workflow editor (`automation-workflows`) with its own PostgreSQL 18 on home nodes (Basement Kit and Modern Homelab). Sustainable Use License: owner hardware only, never a kombify-managed hosted offering. Private HTTPS editor route (`local`/`remote-private`, native auth), `N8N_ENCRYPTION_KEY` and database password via `_FILE` custody secrets, telemetry disabled by default. Backup covers PostgreSQL and `/home/node/.n8n`; single-instance n8n does not auto-pause active triggers on restore. Activepieces (MIT core) is tracked separately (`kombify-StackKits-zibt`). |
| Automation live notifications | `ntfy-live` | Explicit connected-client live relay (`automation-notifications`) on Basement, Cloud and Modern Homelab. Stateless (`--cache-duration 0`, no SQL store, native accounts, Web Push or attachments; `backupRestore: false`). Administrator-only private forward-auth HTTPS route on home kits; no public route on Cloud Kit. Verified via `stackkit setup automation-notifications --owner-approve`. Owner lifecycle and backup digests use `stackkit notify` (`stackkit notify backup-digest --dry-run`). |
| Private AI | `private-ai` (Ollama and Open WebUI) | `anythingllm` (Ollama and AnythingLLM) is the chat alternative, selected with `--use-case-capability ai.chat=anythingllm`; it keeps the Ollama model volume and refuses the Tika/Docling add-ons. Built from capability modules: inference (required) and chat install. Web search (SearXNG, `ai-search`) and document parsing (Tika or Docling, `ai-documents`) install as routeless add-on workloads wired into Open WebUI. Image and video (ComfyUI, `ai-image-video`) installs on the CPU by default, with an optional NVIDIA accelerator profile, behind the kit login and is wired into Open WebUI image generation. The assistant (Hermes Agent, `ai-assistant`, experimental) installs behind the kit login with a pinned policy; its grants are owner toolsets. The agent harness (OpenHands, `ai-harness`) installs in a gVisor-isolated container behind the kit login and needs the host's `runsc` runtime (`stackkit host remediate --apply gvisor-runsc`). The agent control plane (Paperclip with its own PostgreSQL, `ai-control-plane`, experimental) installs the same way behind the kit login and Paperclip's own login, without egress and with budgets at zero. Speech (kombify SpeechKit, `ai-speech`, routeless, wired into both chat modules) is complete but recorded: authoring refuses it until a SpeechKit release ships the OpenAI audio routes in a public image. Observability is recorded and refused until its workload lands. Select them with `--use-case-capability ai.<capability>=<option\|off>`. CPU by default; `--module-accelerator-profile stackkits-private-ai-runtime=nvidia\|amd` runs Ollama on the GPU (see [GPU acceleration](#gpu-acceleration)). |
| Vault | `vaultwarden` | The owner creates the encrypted account through the official client; StackKits does not handle the master password. |

These defaults identify the implementation to select for an enabled application;
they do not enable every application. Native v2alpha2 records the selected
alternative and module profile explicitly.

The CUE compatibility map distinguishes the delivery adapters: standalone
Compose declares support for the native application backup/restore path.
Photos/Immich, Files/Cloudreve and Vault/Vaultwarden on Coolify
declare the native Kopia backup path and workload-scoped restore activation,
retaining the signed manager and exact node volume identities, as ESPHome on
Coolify already did. Every other Coolify row keeps its own declared
capability; a row without backup/restore is refused with
`selected_adapter_backup_restore_unavailable`. Coolify remains Beta. A rendered
backup classification or a fallback adapter list does not establish recovery
parity or authorize an automatic adapter switch. These declarations are not
evidence of a successful live deployment or restore. Existing data stays with its
recorded runtime owner until an explicit migration is supported and approved.

Change native PaaS behavior in that CUE contract and the responsible resolver,
renderer, or runtime owner, then regenerate the affected projections and update
the user-facing documentation. Kit YAML is derived registry/migration metadata;
do not use it to introduce a second native selection authority.

Native profile changes start in the CUE module catalog and its
`computeProfiles`, `storageProfiles`, or `acceleratorProfiles`. The compiler
validates the explicit choices and aggregates declared per-node resource facts;
inventory never chooses a profile. An accelerator profile is optional even
when declared: no selection is the CPU runtime, and a selected profile carries
a device requirement (`accelerator`: vendor, container access, optional
`minVramGiB`, driver floor, image variants) that host admission checks. Regenerate the authority bundle and public
module-profile catalog. Missing resource facts stay unverified, not invented.

## GPU acceleration

Private AI runs on the CPU unless the owner explicitly selects the `nvidia` or
`amd` accelerator profile for `stackkits-private-ai-runtime`. NVIDIA requires
container CDI access and a driver at least as new as the selected profile's
declared floor. AMD requires ROCm device nodes and uses the digest-pinned ROCm
Ollama image. Host admission checks these device requirements before Apply.
On Ubuntu the host remediation `nvidia-driver` installs the NVIDIA driver
(reboot required) and `stackkit host gpu-check` proves the GPU under CUDA
load; other distributions and AMD drivers stay with the owner. Only Ollama
receives device access.

Changes to the retained v2alpha1 graph instead start in
`basement-kit/stackfile.cue` `computeTierGraphs` and
`#WorkloadContractV2.computeTiers`. Label derived legacy YAML and documentation
accordingly. Cloud YAML `low` is kitio roundtrip only and has no legacy graph.

## Comparing installable applications

Run `stackkit use-cases list --kit basement-kit` to compare recommended
alternatives and optional workloads without querying a host. Use
`--kit cloud-kit` or `--kit modern-homelab` for a different placement
policy and `--json` for machine-readable choices. A star identifies the
catalog default. Check actual node capacity, required settings, setup
and recovery separately. Use `stackkit use-cases platform` for platform
services.

## Incremental installation intent

Native `stackkit/v2alpha2` keeps the installed Foundation and each application's
recorded selection. Initializing with `--catalog-defaults` and no `--use-case`
selects only the kit's required Core. Add or configure applications afterward:

```bash
stackkit use-cases add mail
stackkit use-cases configure mail --compute-profile high
stackkit capabilities configure telemetry-collection --enable
stackkit generate
stackkit plan
stackkit apply
```

`add` accepts `--alternative`, `--platform`, and independent `--compute-profile`,
`--storage-profile` and `--accelerator-profile` choices. Omitted new selections
come from CUE; a compatible selected platform is reused for a new application.
`configure` (alias `update`) merges only named settings, secret references and
profiles. Use repeated `--setting 'key="value"'` for public JSON values and
`--secret-ref key=secret://reference` for references already in local custody.
Omitted settings, unrelated applications, data placement, routes and storage
remain intact. An existing alternative, adapter or node change requires explicit
migration and is refused by this configuration operation.

Foundation supplements use the existing capability contract:
`capabilities configure <id> [--enable] [--provider <id>]`, with the same public
settings and secret-reference flags. These commands author desired intent;
the normal resolver, plan and runtime owners determine execution admission.
They do not deploy an application or claim that it is running.

Standard Mode persists through the canonical intent store with the current
spec hash; `--expected-spec-hash` can pin the caller's reviewed baseline.
Advanced or multi-node authoring requires `--output <new-candidate.json>` and
retains the active baseline for Homelab's capability-gated change-set
lifecycle. Use `--node <existing-enabled-node>` when an addition has several
possible nodes. No node is provisioned by these authoring commands.
`--json` returns `stackkit.intent-change/v1` with the previous and candidate
spec hashes, outcome, path and `runtimeApplied: false`.

Remove one optional application with `stackkit remove --workload mail`, or its
complete selected product composition with `stackkit remove --use-case ai`.
Use-case membership comes from the CUE catalog and includes only currently
selected companions. The complete remaining dependency graph must resolve
before removal; a platform used by another application cannot be retired.
Standard removal retains data by default, records each terminal runtime result,
then retires the desired selection with one spec-hash CAS. A concurrent intent
change is retained and reported as pending reconciliation. Required Core
removal keeps its documented reinstall source.
After a successful Standard intent retirement, run `stackkit generate` and
`stackkit apply` before another runtime lifecycle command. The old generation
and Apply proof deliberately cannot authorize the new spec. Use `--use-case`
to remove a complete selected composition together, with one final intent CAS.
Access policies, data bindings and secret custody remain available for reuse.
A workspace Homelab manages (it holds the imported Advanced trust bundle)
is Advanced, like `install.mode: advanced`: a runtime removal never retires
its intent, so each removal of a destroy resolves the plan the rollout
applied, and its intent changes only through the Advanced change set.
`stackkit remove --use-case` there requires `--candidate-output`, and
`stackkit use-cases configure` requires `--output`. A trust record that does
not verify is refused, never treated as a Standard installation.

For managed removal, author a separate candidate with
`stackkit remove --use-case ai --candidate-output without-ai.json` (or
`--workload <id>`). This changes no runtime and retains the active baseline.
The existing capability-gated Advanced change set removes baseline-only local
workloads through their applied runtime owners, retaining data, before adopting
the candidate. Its mandatory rollback checkpoint precedes removal, and the
mutation result includes terminal `removedWorkloads` evidence. Candidate
omission alone is never reported as runtime removal.
Multi-node or multi-site Standard intent also requires a separate candidate;
local runtime removal cannot silently retire another node's desired selection.

## Authoring Flow

The public CLI includes the local module authoring path. From a checkout with
the `foundation/` CUE package, render declared upstream facts and validate the
result using the same CLI:

```bash
stackkit module scaffold --facts path/to/module_facts.json --out modules/my-service
stackkit module lint --module modules/my-service
```

Scaffolding produces a draft `module.cue` and reference smoke artifacts; it
does not activate a workload or claim runtime readiness. When facts use
`imageSource`, supply `--catalog path/to/catalog.json` to resolve the existing
CUE-owned image version. Release preparation remains in the publisher build.
After authoring the atomic module, connect its explicit profiles and lifecycle
to the existing [Use Case Package definitions](../use-cases/) and kit catalog.
The [CUE package contract](../foundation/use_case.cue) defines how a use case
combines atomic modules; executable alternatives and module profiles remain
owned by the [Architecture v2 catalog](../foundation/architecture_v2_catalog.cue).

1. Define or update the CUE/module contract first under `modules/`, the
   relevant kit directory, or `foundation/`.
2. Classify the role in kit metadata with `role`, `defaultTool`, and
   `alternatives` where applicable.
3. Add resolver or generator code only when CUE cannot express the behavior
   yet; keep Go defaults aligned with the CUE contract.
4. Update docs and website copy only after the source contract is decided.
5. Run the affected behavioral gate. Packaging, activation, and stable promotion
   use their separately declared evidence paths.

### Kit audience

A kit manifest may declare its audience in `metadata.audience`
(`consumer` | `business`), defined by
[`schemas.#KitAudience`](../schemas/kit_metadata_document.cue). Omitting it
means `consumer`, so a kit published before the field existed keeps validating
and keeps its behavior. A kit that declares `audience: business` is never
returned by consumer listing or onboarding; it is reachable only when the
business audience is requested explicitly. A business kit composes the
existing foundation modules and never changes a consumer kit default.

### AppModuleV3 declarations

Every curated application module declares a top-level `AppModuleV3` value typed by
[`foundation.#AppModuleV3`](../foundation/app_module_v3.cue). It is the complete
container contract (images by catalog reference, security fields, health,
volumes, networks, secrets by slot, route endpoint, three-tier lifecycle, backup
hook and probe references, generated config files, owner settings and the
governed traits) that `internal/engine` renders into the workload Compose project.
Existing specialized renderers remain until their parity and runtime checks
pass under ADR-0055. The module's `delivery.contract` is
`opentofu-stage1` (the ADR-0045 Stage 1 OpenTofu wrapper) or `compose`.

- `mise run generate:architecture-v2` discovers fields starting with
  `AppModuleV3` in CUE packages rooted at `modules/*/module.cue` and embeds
  the declarations in the CLI. Each variant needs a unique `moduleRef`.
  Apply refuses a curated workload without an embedded declaration.
- Set `backup: true` on each persistent volume to include in a snapshot.
  Supply a registered `backup.hookRef` and `backup.probeRef` on the module.
  CUE derives `backup.volumes` from the owning mounts. A helper using
  `sharedFrom` must match the owner's storage class and backup policy.
  It adds no second snapshot source. Keep the existing component and volume
  IDs on update, since they identify the installed Compose volume. The engine
  rejects colliding names, duplicate mount targets and inconsistent coverage.
- Apply compares the rendered project with the workload bundle of the plan and
  refuses a difference, so a catalog change needs the same change in the
  declaration.
- `modules/<module>/golden/compose.yaml` pins the rendered Compose of the default
  selection; `internal/engine/pilot_golden_test.go` and
  `internal/engine/phase2a_golden_test.go` compare it byte for byte.
- Setup actions, backup hooks, probes and config renderers are references into
  closed engine registries (`setup/*`, `hook/*`, `probe/*`, `config/*`); a new
  reference needs its registry entry first.
- Traits that need workspace custody (home identity, Pocket ID client, bundled
  plugins, kombify notify, Docker lifecycle, own host SSH) are declared for
  completeness and bound by the node adapter at Apply.
- `tmpfs`, `shmSize`, `ulimits` and `readOnly` are typed but fail the render
  closed until the workload Compose model gains those keys.

### Owner settings of an application

What an owner can change on an installed application is declared once per
application as typed fields. The configure page of Homelab Runtime, its agent
tools and `stackkit` read the same fields and write the same values to
`workloads.<id>.settings` in the StackSpec.

Declare the fields as a `#AppModuleV3SettingSet` in
[`foundation/app_settings_*.cue`](../foundation/app_settings_shared.cue):

```cue
ExampleAppSettings: #AppModuleV3SettingSet & {
	fields: [
		_ownerSetting.timeZone & {default: "UTC"},
		{
			id: "history-days", type: "integer"
			label: "Keep past runs"
			help:  "Older runs disappear from the history."
			unit:  "days", min: 1, max: 365, default: 30
		},
	]
}
```

1. The catalog alternative takes `settings: ExampleAppSettings.inputs`, the
   module takes `settings: foundation.ExampleAppSettings.fields`.
2. The module's component gives every field its effect with `settingVariants`:

   | Form | Effect |
   |---|---|
   | `{settingRef, valueEnvironment: "X"}` | the variable holds the value |
   | the same with `factor: 86400` | a whole number in the unit the application reads |
   | `{settingRef, environment: {X: "{value}h"}}` | the value inside a text |
   | `{settingRef, value: "dark", environment: {X: "…"}}` | one entry per option; every option needs one |
   | `{settingRef, arguments: ["--flag={value}"]}` | command arguments, only behind a fully declared `command` |
   | `{settingRef, jsonEnvironment: {name, path}}` | one field of a JSON object in a variable that several settings share |

3. Run `mise run generate:architecture-v2`. It refuses a field that changes
   nothing, an option without an effect, a variable another binding owns, and a
   `default` that differs from what the component declares.

Rules for a field:

- Only declare what the pinned image reads at every start. Check the name and the
  accepted values in the documentation or source of that release. Leave out what
  the application reads only at its first start or keeps in its own database.
- `default` is the value the pinned release runs with while the owner has set
  nothing. An unset field changes neither the plan nor the Compose project.
- `label` and one `help` sentence are customer words. The same `id` means the same
  in every application and carries the same words, because one translation serves
  them all; take shared fields from `_ownerSetting`. The generator enforces it.
- Types are `boolean`, `string`, `integer` (with `min`, `max`, `step`, `unit`),
  `enum` (with `enumValues` and `enumLabels`), `time-zone`, `ipv4` and `url`. A text
  takes `maxLength` and `pattern`.
- A field that opens the application beyond its safe default is a `boolean` that
  is off and names `widens` (rule D4 in `USE_CASE_STANDARD.md`). No field turns off
  sign-in, and no field holds a secret: those are secret slots.
- `planInput: true` marks a value the compiler, the route or a renderer interprets.
  Its render unit names it in `publicInputRefs`.
- An application without any such field says so:
  `settings: notApplicable: reason: "…"`. The generator accepts no installable
  application without either.
- A use-case setting of the Wizard with `realization: "install"` and no
  `workloadRef` reaches the application setting with the same `id`.
  Changing a `realization` changes the portable catalog:
  `stackkit contract-proof` then asks for the new digest and an `Installs` entry in
  `releaseMigrations` (`internal/stackblueprint/migrate.go`), so that saved
  blueprints stay readable.

A value is checked against its field before anything is planned
(`usecasecatalog.ConfigurationSetting.CheckValue`); the refusal names the setting
and the rule. Applying a change recreates the containers of the application and
keeps its volumes. Homelab Runtime words fields in every shipped language under
`configure.setting.<id>` in `homelab/app/messages/`; an unknown field shows the
words of the release.

## Promotion Gates

| Promotion | Minimum tests |
| --- | --- |
| Experimental to optional | `cue vet`, module CUE validation, generate path, docs for known gaps. |
| Optional to alternative | Resolver/generator tests, compatibility with existing defaults, docs for migration and limits. |
| Alternative to default | Fresh-target smoke, release archive smoke, identity/secret checks, `stackkit verify` coverage, rollback/update notes. |
| Kit to release-ready | Public installer smoke, full archive validation, live Basement Kit-style scenario evidence, and no HTML fallback on one-line endpoints. |

## Architecture v2 Home LAN Discovery

LAN discovery is opt-in even when a service already has a local route. Author
only the explicit resolved-route allowlist:

```yaml
lanDiscovery:
  advertiseRouteRefs:
    - dashboard
```

The empty/default list advertises nothing. Every referenced route must resolve
to a Home-originated, local, non-`.localhost`, default-closed LAN policy. This
intent does not select a DNS server, interface, address, mDNS/DNS-SD runtime,
provider, or credential. Those are separate runtime and evidence contracts.

## Required Release Checks

For pre-1.0 changes, run the affected gate (target two minutes, hard limit five):

```bash
mise run check
```

For publication, follow the [public release workflow](https://github.com/kombifyio/stackKits/blob/main/.github/workflows/release.yml). The v0.x path binds a clean
checkout and built/exported artifacts to the exact current main SHA. Target,
browser, compatibility, and restore evidence remain separate diagnostics;
missing evidence is pending, never a fabricated pass. The former in-repository
live-installer harness is retired and must not be recreated as a v0.x gate.
Stable v1.0 publication additionally requires the signed exact-SHA Candidate
receipt. The option-promotion evidence above describes product confidence,
not extra v0.x publication dependencies.

Media browser SSO, device limitations and the pending existing-install release hold
are documented in [Jellyfin SSO and upgrade qualification](JELLYFIN_SSO_AND_UPGRADE.md).
Smart Home's packaged OIDC setup, account-preservation policy and pending runtime
qualification are described in [Home Assistant SSO](HOME_ASSISTANT_SSO.md).
