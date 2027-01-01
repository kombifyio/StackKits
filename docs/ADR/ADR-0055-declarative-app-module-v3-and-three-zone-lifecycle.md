---
adr: ADR-0055
title: Declarative 1-folder #AppModuleV3 contract, Core renderer placement, graded bootstrap lifecycle, and 3-zone address contract
status: Accepted (amended 2026-12-02 by D-2026-12-02-07)
date: 2026-11-27
last_verified: 2026-12-30
---

# ADR-0055: Declarative 1-folder #AppModuleV3 contract, Core renderer placement, graded bootstrap lifecycle, and 3-zone address contract

**Decision owner:** Marcel (`D-2026-11-27-20`, 5-round Architecture Council Blueprint v5.1; amended by `D-2026-12-02-07`, 9-round Council Platform Primitives v10).
**Related:** ADR-0044, ADR-0045, ADR-0051, ADR-0054, `STACKKITS-PRODUCT-BOUNDARY-STANDARD.md`, `STACKKITS-1.0-TARGET.md`, `internal/plans/2026-12-02-platform-primitives-bootstrap-profile-mcp.md`.

## Context

Curated application workloads were split across monolithic `architecture_v2*.cue` files, 55 Go `product_*_factory.go` files, 41 `*_workload_bundle.go` Go renderers, and ~147k LOC of duplicated embedded CUE bundles (`authority_bundle/`, `contract_fixture_bundle/`). Meanwhile, onboarding leaked eight internal orthogonal axes into UX and coupled Core apply health to optional per-app personalization (`appsetup`).

## Decision

### 1. Clear Split: `use-cases/` (16 Slugs) vs. Core/Platform Go Renderers vs. 1-Folder `#AppModuleV3`
- **`use-cases/<slug>/use-case.cue` (16 slugs across 13 main intents):** Remains the canonical intent, alternative, companion, legacy-slug, and public/private export selector (preserving private `automation`).
- **Core & ~25 Platform Modules (`traefik`, `pocketid`, `tinyauth`, `step-ca`, `unbound`, `socket-proxy`, `crowdsec`, etc.):** Stay typed Go renderers consolidated in `internal/engine/core/` (not forced into `#AppModuleV3` pre-Go-Live).
- **~41 Curated Layer-3 Application Modules (`modules/<app>/`):** Extended in place with `foundation.#AppModuleV3`:
  ```text
  modules/<app>/
  ├── module.cue       # Single canonical CUE contract (foundation.#AppModuleV3)
  ├── templates/       # Optional pure non-secret config templates (<= 4 apps)
  ├── golden/          # Expected rendered compose.yaml snapshot for cutover parity
  └── tests/           # Preserved module journey/fixture tests
  ```
- **Audited Typed Schema & Strict Go Escape-Hatch Cap:** Every retained container/security field from `workload_compose_model.go` and all 8 specialized trait families (`hostNetwork`/`lanListeners`, `publishedPorts`, `devicePassthrough`, `accelerator`, `sandboxRuntime`/`companionEnv`, `peerNetworks`, `bundledPlugin`, `dockerLifecycleOwner`/`ownHostSSH`) are typed, policy-checked CUE fields. Per-app Go code is restricted to two closed registries (`engine.ConfigRenderer` for <= 4 pure non-I/O config renderers and `adapters.Registry` for `setup/*`, `hook/*`, `probe/*`, and — per `D-2026-12-02-07` — `personalize/*` via `#AppModuleV3Lifecycle.optionalPersonalizationRef` for post-apply Tier-2b I/O reconcilers; `hook/*` stays backup-only).
- **Single-Source `go:embed`:** `foundation/` and `modules/` embed directly from repository-root/subtree `embed.go`, retiring the ~147k LOC duplicated `authority_bundle/` and `contract_fixture_bundle/` once parity passes.

A workload using a non-default bundle template selects its own catalog render
unit through `foundation.AppModuleV3CatalogTemplates[moduleRef][unitID]`. This
supplies the unit ID, template reference and version together. Generic and specialized
renderers share this identity. Each renderer still checks its own exact schema
hash. A new application release can keep the same template version.

For a stable `workload-bundle/v2` contract, `catalog.schemaFormat` selects the
wire format and `schemaBoundary` describes the contract after the route type.
The renderer derives the prefix from the bundle kind, adapter and route
contract. It requires the exact hash and verifies the installed release and
each image independently. This format cannot opt into earlier hashes or
declare config files because it has no field for their digests. Both CUE and
the engine enforce that restriction. Passbolt uses this format and declares
its existing secret data class, HTTPS origin and user privilege in the module.

Nextcloud and Forgejo use the shared renderer for their optional add-ons.
Select the wiring from `foundation.AppModuleV3CatalogCompanions`. Only a
selected workload and alternative may override a declared default or add
an internal host to the route's trusted authorities. The parser derives the
complete environment again and compares it before admitting a bundle.
Every binding of the trusted authorities must agree. Each bundle also binds
a non-empty site, node and instance so a restore retains the correct target.
Companions with independent credential custody still use typed adapters.

For applications with catalog images, derive `release` from
`foundation.ArchitectureV2ModuleImages[moduleRef][entryComponent].release`.
The release builder resolves the tag and digest together. When an upstream
service uses a different version convention, select the component that
carries the product version or normalize the tag in the module. Ente uses
the Museum image. The ntfy module strips the numeric tag's leading `v` in
[its own package](../../modules/ntfy-live/release.cue). For modules built
by `foundation.SingleServiceModules`, the image and application release
already come from the same `app.tag`.

A scaffolded service with a catalog image declares `imageSource` in
`module_facts.json`. Its `moduleRef` and `componentRef` select the installed
image, including any variant suffix. After changing a pin, run
`mise run generate:architecture-v2` and `mise run docs:applications:generate`.
Commit the generated `Contract`, reference Compose and application facts
together. Literal image tags in that generated section are output. The
module owns the following `AppModuleV3` section. Keep its extra imports
in companion CUE files because regeneration replaces the scaffold header.

A release-owned component can declare `nativeSecretReader` next to its pinned image.
`file-suffix` supplies one mounted value via each `NAME_FILE` path. `env-file`
supplies a single dotenv file via `ENV_FILE`. Verify the reader when changing
the image. The renderer owns the paths and refuses conflicting variables,
duplicate readers and uncovered secrets. Fixed formats and entrypoint shims
remain typed adapters. StackSpecs and exchanged Blueprints cannot select a reader.

### 2. Three-Axis Onboarding & Zone-Agnostic 3-Zone Address Contract
User-facing onboarding exposes three equal axes (compiled over internal policy axes with zero silent security downgrades):
1. **Workloads & Kit:** Basement Kit, Cloud Kit, or Homelab-managed Modern Homelab + selected use cases.
2. **Address Zone (3 Equal First-Class Modes — Zero `kombify.me` Lock-In):**
   - **Custom Domain (`example.com`):** ACME DNS-01/HTTP-01 directly on Kit-Traefik; PocketID at `id.example.com`, TinyAuth at `auth.example.com` (`Domain=example.com`), zero `kombify.me` dependency.
   - **`kombify.me` (`{base}.kombify.me` or flat `{base}-{app}.kombify.me`):** Zero own domain required; shared-domain TinyAuth SSO on `kombify.me` is gated strictly on effective public-suffix isolation (PSL active or proven equivalent) and defaults to `__Host-` per-host sessions until PSL is active to prevent cross-install cookie shadowing. Tunnel TLS issuance and renewal are probe-first verified before mandating ACM.
   - **Local-Only / Offline (`lab.home`):** Local Owner CA + local resolver; zero internet, cloud, or account dependency.
3. **Bootstrap Level (`D-2026-12-02-07`, replacing 2-value Setup Style & `install.platform.setupPolicy.applicationDefault`):** Three cumulative levels — **`clean`**, **`identity`**, and **`tailored`** (default materialized at `init`/`install`/Unifier; required `install.bootstrapLevel` with **no CUE default** and optional per-workload `workloads.<id>.bootstrapLevel` override, clamped to `clean` in `bare` mode and bound strictly to the applied `ResolvedPlan` with no apply-time override).

#### Binding `bootstrapLevel × dashboard_surface` Interaction Matrix (`D-2026-12-02-03`, `D-2026-12-02-07`)

| `bootstrapLevel` \ `dashboard_surface` | `tool-native` (external deep-links, incl. HA) | `self-hosted-homepage` (Homepage `#AppModuleV3`, `A0.1`/`B5`) | `kombify-native` (Cloud `kombify.dashboard/v1`) |
| --- | --- | --- | --- |
| **`clean`** | Deploys workloads behind Tier-1 Access Gate without deploying Homepage; links open native app first-run wizards untouched. | Deploys Homepage behind Access Gate with Tier-1 static core links only; **skips Tier-2a/2b app owner setup, live API widgets, and branding projections** (Wizard displays plain-language notice that Homepage starts unconfigured without branding or app widgets). | Cloud native dashboards (`/dashboard/household`, `/dashboard/media`, `/dashboard/monitoring`) connect only to Tier-1 host/lifecycle telemetry; app-level widgets stay setup-pending until operator completes per-app setup. |
| **`identity`** | Runs eligible Tier-2a owner/OIDC setup preserving all existing trigger/approval prerequisites without Homepage deployment; native app links land signed-in. | Runs Tier-2a owner/OIDC/Access-Gate wiring + static Use-Case tabs (`A0.1`); skips Tier-2b branding and live API/monitor widgets. | Runs Tier-2a owner/OIDC setup so native Household/Media/Monitoring dashboards receive authenticated service links without Tier-2b local branding rewrites. |
| **`tailored`** | Runs Tier-2a OIDC wiring + Base Hub/TinyAuth and Pocket ID `StackIdentityV2` branding (`personalize/*`) without Homepage deployment; never overwrites upstream Home Assistant dashboards (`D-2026-12-02-03`). | Runs Tier-2a + Tier-2b `StackIdentityV2`/`brandProjection`, curated Use-Case tabs (`A0.1`), and least-privilege `HOMEPAGE_FILE_*` live widgets / `init-kuma` monitors (`B5`), preserving `/etc/stackkit/homepage/custom/*.yaml` (`overlay-wins`). | Runs Tier-2a + Base Hub/TinyAuth branding and pre-binds Cloud `kombify.dashboard/v1` presets (`compact`/`focus`, later `view_embed`) to installed use cases and verified service endpoints. |

**Binding Cross-Surface Onboarding Order (`D-2026-12-02-07`, `D-2026-12-02-08`, `KOMBIFY-DESIGN-SYSTEM-STANDARD.md` §12.0, post-`#4301`):** (1) **Homelab Self-Disclosure** (paired two-axis card `tech_affinity` × `setup_autonomy` at creation entry, 1-click skip writes nothing per `D-2026-10-08-06`) proposing the initial `bootstrapLevel` default → (2) **Homelab Creation `Access` step** (`dashboard_surface` selection across `tool-native | self-hosted-homepage | kombify-native`, showing the honest `clean + self-hosted-homepage` notice when applicable) → (3) **`aiUse` stays owned exclusively by Cloud Setup** (connected accounts only, `kombify` preselected | `own` | `none`, plus additive non-provisioning MCP discovery panel; standalone `selfhost-oss` / `full-local` Homelabs have no Cloud `aiUse` step and surface only the additive local MCP panel in Settings / post-creation).

### 3. Hard Three-Tier Lifecycle (`clean` Is Always Secure)
- **Tier 1 (Mandatory in `clean`, `identity`, and `tailored`):** Core rollout + Required Safety Init (digest-pinned images, private networks, Wallet-delivered secret custody, zero default passwords, closed unsafe registration, PocketID on Authority + Access Gate + joined-node trust bundle, private-by-default routing, host baseline `system.timezone`/`system.locale`, and fail-closed Authority recovery-set readiness reusing `LastSet`/`SetWrittenAt`/`SetIdentityOrigin` cleared by `stackkit break-glass write`). Fails closed on error.
- **Tier 2a (`identity` and `tailored` — Post-Rollout, fail-isolated per workload):** Eligible declared `internal/appsetup/*` `setup.actionRefs` (Owner account bootstrap, PocketID OIDC client wiring, household sync, API keys) preserving every catalog trigger and approval prerequisite. Skipped in `clean` (app stays private behind Access Gate). Tier-2a failure never fails Core/OpenTofu apply: it records `bootstrap_degraded`, keeps the app private behind Access Gate, and is retryable via `stackkit retry-appsetup` (bound to the applied `ResolvedPlan` alongside `apply`, `advanced change-set apply`, and `drift reconcile --mode advanced`).
- **Tier 2b (`tailored` only — Post-Rollout, fail-isolated per target):** Optional `personalize/*` adapters (`#AppModuleV3Lifecycle.optionalPersonalizationRef`) with stable IDs, per-target partial-success isolation, verified readback, and ordered cleanup (`StackIdentityV2` branding on Base Hub / TinyAuth, `A0.1`/`B5` Homepage & Uptime Kuma integration, and secret-preserving Pocket ID live branding, `personalize/pocketid-branding`). Tier-2b failure records `personalization_degraded` without failing Core/OpenTofu apply; downgrading stops future Tier-2b runs without deleting user data or `/etc/stackkit/homepage/custom/*.yaml`.

### 4. Setup dependency graph (`kombify-StackKits-skblue.5`)
The compiler resolves each workload's depth in this order: `bare` clamp, the workload's own `bootstrapLevel`, the explicit level of its use case's primary workload (`group_override`), then `install.bootstrapLevel`. `#AppModuleV3` declares the module's `lifecycle.minFunctionalLevel` and its `capabilities.requiresWorkloads`; setup actions come from the released catalog alternative. The compiler refuses a selection below a minimum, with a missing or unsuitable prerequisite, without a setup action for a required depth, or with a cycle (`setup_conflict`). `stackkit feasibility --json` returns the graph under `setup`: each workload's steps and, per conflict, only edits that were judged again on the whole graph (raise named levels, or leave out optional workloads). It never applies an edit, and `bare` is never raised. `vault-owner-invite` runs at every level and therefore satisfies an identity prerequisite at `clean`. A `tailored` workload whose module has no `personalize/*` adapter reports personalization `unavailable`. Post-apply setup follows the graph order and leaves an add-on untouched until its prerequisite's owner setup is recorded.

### 5. Setting an application up for its household (`tailored`)

An application's own Tier-2b step is declared, not written in Go. Its module fills `lifecycle.tailoring` and names the one shared adapter `personalize/application-settings`. The next application needs only that declaration. [Jellyfin](../../modules/jellyfin/module.cue) uses every part of it.

The declaration covers what an application's documented admin API offers:

- **`documents`**: a JSON document that is read, changed in named fields and written back, whole or as those fields only. Each setting names its field, the value the application ships with, the household fact it takes and, where the application publishes one, the list of values it accepts.
- **`folders`**: entries created from folders that exist, such as media libraries. Folder names are matched in every product language.
- **`pictures`**: the logo or a background of the Stack Identity, uploaded as a file.
- **`starter`**: example content for a library that is still empty, once (see below).

It also names how to sign in with the account the module's setup action keeps on the node. The known facts are the homelab's name (display name, else the stack name), `system.locale` with its language and country, `system.timezone`, and the Stack Identity: its colour and the logo and backgrounds StackKits draws from it on the node (`internal/brandpicture`). A `template` puts them into a text or style sheet the application takes. A setting without a usable fact is reported as `no-source` and left alone. A new fact, or an API that is not JSON over HTTP, needs an engine change.

The step runs after each successful owner setup and with `stackkit retry-appsetup <workload>`. `stackkit setup tailor <workload>` previews it (`--dry-run`) or runs it (`--owner-approve`). These rules hold for every application:

- It writes a setting only while it holds the shipped default or the value set here last. Any other value belongs to the household from then on, even if someone returns it to the default. An entry a person removed is not added again. Once someone adds an entry, the whole list is theirs.
- An application somebody set up before the first run is left as it is. Only `setup tailor --owner-approve` fills in the remaining defaults there.
- The receipt names each setting, its state (`set`, `current`, `kept`, `no-source`, or `planned` in a preview) and the fact used, never a value. `.stackkit/setup/tailoring/<workload>.json` (`0600`) remembers earlier values only as keyed digests.
- An application that does not answer or refuses the account is left alone and recorded as `personalization_degraded`. The apply and the owner setup stay successful.
- Lowering the level later stops the step and undoes nothing.

An application that takes its name or look only when it starts declares it as a setting instead. The setting `stack-identity` (type `identity`) and a setting with `household: "home-name"` are filled by the compiler at `tailored` only, and only where the owner set nothing. A `settingVariants` entry turns them into an environment value or a file the host mounts. No owner can type an identity into `stack-identity`. Raising or lowering the level therefore changes the plan, and the application starts again with its own look at `clean` and `identity`.

| Application | What the household's identity sets | Declared as |
| --- | --- | --- |
| Jellyfin | name, logo, colours, background, sign-in text | `tailoring` |
| Emby | name, sign-in text, style sheet with logo, colours and background | `tailoring` |
| Cloudreve | name, logo, colours, background, starter folder | `tailoring`, setting |
| Immich | style sheet with logo, colours and background, sign-in text, starter album | setting, `tailoring` for the album |
| Nextcloud | name, logo, colours, background, starter folder | setting (a script before each start) |
| Home Assistant | name of the home, theme with colours and background, light and dark | setting |
| Navidrome | sign-in text and background | setting |
| Audiobookshelf | sign-in text | setting |
| Paperless-ngx | title and logo; the colour belongs to each person | setting |
| Gitea, Forgejo | name, logo and browser icon | setting |
| Pocket ID | name, colour, logo, background | `personalize/pocketid-branding` |
| Hub | name, logo, colours, icon | read from the applied plan |

Open WebUI keeps its own branding, which its licence protects.

**Starter content.** `immich-photos` puts an album with four example photos, the logo and the wallpapers into an empty photo library. `cloudreve-files` puts a folder with the logo, wallpapers and a letter template into an empty file store. Nextcloud gets the same folder as part of its start folder, because it makes the account of a person at their first sign-in. The photos are AI-generated and the album says so. What a person deletes does not come back.

**Pocket ID** is branded after the owner setup of the applications, by the same rule: the first run changes only a Pocket ID that nobody has branded, and a value a person changed stays. The write keeps Pocket ID's stored mail password.

## Consequences

- `internal/engine/**` and `modules/*/golden/**` are admitted under the `compiler` boundary in `.kombify/test-boundaries.json` (`CONSTITUTION.md` rule 13).
- `scripts/release/check-l3-paas-contract.mjs` is removed; the `#AppModuleV3` contract validator replaces it.
- Every retained workload bundle across all 16 slugs must pass golden Compose parity and `rack-kvm` verification before old Go workload renderers and factories are deleted.
