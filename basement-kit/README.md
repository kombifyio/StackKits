# Basement Kit

> Local single-environment homelab (1..N nodes, exactly one `main`) for Docker-based home/LAN deployments. Installer: `https://base.stackkit.cc` (`base` = home base). CUE is the source of truth; OpenTofu output is generated.

> **Taxonomy (ADR-0026):** Basement Kit is the
> **local** product profile over the shared contracts in `foundation/`. **Cloud Kit** (`cloud-kit`, installer `cloud.stackkit.cc`) is the sibling cloud
> profile over the same core. The retired `base-kit` slug is no longer installable;
> `stackkit init base-kit` is refused (`unsupported stackkit product`), so use `basement-kit`. A hybrid
> local+cloud deployment is **Modern Homelab**; redundant control planes are selected through
> the Basement-specific `addons/ha` realization. Legacy `context: local|pi` is v1 migration
> input only and does not select Basement Kit identity or canonical Architecture v2 behavior.

## Current Release Default

As of 2026-06-10 the release default is the slice exercised by the fresh Ubuntu VM gate inside Docker Desktop:

| Area | Service | Status |
|------|---------|--------|
| Docker API isolation | Docker socket via target daemon | generated |
| Reverse proxy | StackKits router | the native default core owns the traffic path; a PaaS router owns it only for an explicitly selected `paas: coolify` on the legacy path |
| Access & addresses | Remote access by default (`<base>.kombify.me` or own domain); explicit `--local-only` (`*.lab.home`) | Default installs register `<base>.kombify.me` via kombify Me (no kombify account needed, one verification click), enable tunnel reach, and set user-tier services to `remote-private` (`human+device`) while keeping privileged routes LAN-bound. Explicit `--local-only` (`STACKKIT_LOCAL_ONLY=1`) uses scoped LAN DNS + Owner-CA HTTPS on `*.lab.home` with zero outbound registration. |
| Optional platforms | none by default | Marketplace optionally installs Coolify `4.7.5+` as its Layer-3 extension; Komodo, Dokploy and legacy core Coolify `4.1.2` are Layer-2 PaaS engines retired from 1.0 core execution by ADR-0054. Current support requires a receipt at the installed pin (ADR-0049). |
| Passkey identity | `pocketid` | mandatory default |
| Login gateway | `tinyauth` | generated with PocketID OIDC provider config |
| Node Hub | `dashboard` | StackKits node-local onboarding, protected technical bootstrap access reveal, service matrix, and public how-to links at `base.<domain>` |
| Homelab start dashboard | `homepage` | Secondary IaC-generated Homepage/gethomepage config at `home.<domain>` |
| Status monitoring | `uptime-kuma` | enabled default |
| Routing smoke | `whoami` | TinyAuth-protected routing test |
| Password vault | `vaultwarden` | enabled default |
| Photos | `immich` | server, ML, Postgres, and Redis-compatible cache enabled |
| Files | `cloudreve` | enabled native file-storage and sharing workload; no native alternative is admitted |
| Host security baseline | unattended security updates and kernel parameters on every node; default-drop inbound nftables (LAN, overlay and container bridges admitted), key-only sshd and fail2ban on the home site | applied by `stackkit apply`, recorded in `.stackkit/security-baseline.json`, observed continuously by `stackkit host security verify` |

PocketID is no longer optional in the Basement Kit default: until another passkey-capable identity provider exists, TinyAuth is generated with a PocketID OIDC provider and PocketID is provisioned as the local IdP. `admin-bootstrap`, Smart Home, and AI remain planned or opt-in until their modules can create a working first user and pass the same smoke path.

The production-readiness path builds a fresh Ubuntu target inside Docker Desktop, installs prerequisites with `stackkit prepare`, generates OpenTofu, and applies it inside that Ubuntu target. OpenTofu is not required on the Windows host for this release gate. The native Basement default uses standalone Compose and the StackKits router,
without a PaaS. Release evidence identifies each selected workload's execution
owner, deployment identity, route and observed status. Explicit platform
integrations need their own receipt at the current pin; generated bootstrap
output and historical platform evidence do not establish current support.

Marketplace installs Coolify as an optional application under ADR-0049.
Apps installed through its store belong to Coolify and the user; curated
kombify applications retain StackKits ownership. Each workload has exactly one
execution and routing owner. Disabled services do not appear as enabled
dashboard actions, how-to rows or active outputs.

- TinyAuth is inspected for the v5 `TINYAUTH_OAUTH_PROVIDERS_POCKETID_*` contract and `TINYAUTH_OAUTH_AUTOREDIRECT=pocketid`
- Explicit local-only installs (`--local-only` / `STACKKIT_LOCAL_ONLY=1`) serve `*.lab.home` over Owner-CA HTTPS through the StackKits LAN resolver and Step-CA; device enrollment installs only that zone and public root with explicit OS approval. Default remote-access (`<base>.kombify.me`) and custom-domain installs serve user-tier apps via `remote-private` through the Access Gate remote listener while keeping local names usable on the home network.

If Docker Hub rate-limits anonymous image pulls, the VM smoke is externally inconclusive. Seed the Ubuntu target with Docker auth via `STACKKIT_FRESH_VM_DOCKER_CONFIG` or `STACKKIT_FRESH_VM_DOCKER_CONFIG_JSON` and rerun.

## Requirements

| | Low profile floor | Standard floor | Recommended |
|--|-------------------|----------------|-------------|
| CPU | 2 cores | 2 cores | 4 cores |
| RAM | 2 GB | 4 GB | 4 GB |
| Disk | 10 GB | 20 GB | 20 GB |
| OS | Ubuntu 22.04+ | Ubuntu 22.04+ | Ubuntu 26.04 LTS |
| Runtime | Docker 24+ | Docker 24+ | Docker 29 tested locally |

Ubuntu 26.04 LTS is the default for new targets; Ubuntu 24.04 LTS remains
supported. Compatibility evidence is published in [OS Compatibility](../docs/OS_COMPATIBILITY.md).

The standard floor is the kit floor in `stackfile.cue` (`hostRequirements`).
The low profile is the smaller `low` compute graph: the standalone core
without PaaS management, with Photos as Immich Lite (no machine learning). The
`requirements.minimum` block in `stackkit.yaml` describes that low profile. The
figures cover the platform only; photo, file and vault data need their own
disk.

### Hardware

The kit floor above comes from the CUE contract; each selected application adds
its own module-local profile (`low`, `standard` or `high`) with a host floor and
a memory reservation, for example 6 GB of RAM for full Photos (Immich). Host
floors combine by maximum and reservations add up; the total is computed at
admission against the attested host inventory (see the
[profile table](../docs/ARCHITECTURE.md#catalog-owned-module-placement-and-hardware-eligibility)).
These values are declared policy and upstream minima, not measurements.

### Core Trio (Files, Photos, Vault)

The Core Trio is Files (Cloudreve), Photos (Immich) and Vault (Vaultwarden) on
the standalone Basement core, the combination the release lifecycle qualifies.
Its figures below combine the module profiles in
`foundation/architecture_v2_module_profiles.cue` by the admission rule above:
host floors take the maximum, measured reservations add up.

| | Standard profiles (full Photos with ML) | Low profiles (Photos as Immich Lite, no ML) |
|--|--|--|
| Host floor CPU | 2 cores | 2 cores |
| Host floor RAM | 6 GB (Immich upstream minimum) | 4 GB |
| Host floor disk | 20 GB, platform only | 10 GB, platform only |
| Measured RAM reservation, sum | 2.5625 GB (Immich 2.375, Cloudreve 0.125, Vaultwarden 0.0625) | 1.375 GB (Immich Lite 1.125, Cloudreve 0.1875, Vaultwarden 0.0625) |
| Measured RAM recommendation, sum | 4 GB (Immich 3.625, Cloudreve 0.25, Vaultwarden 0.125) | 1.75 GB (Immich Lite 1.375, Cloudreve 0.25, Vaultwarden 0.125) |
| Further admission facts | x86-64-v2 CPU on amd64; local POSIX filesystem for the Immich data path | local POSIX filesystem for the Immich data path |

What is and is not measured:

- The host floors are support policy, and the 2-core / 6 GB Photos floor is
  Immich's published requirement. No install has been recorded at exactly these
  floors.
- Reservations and recommendations are measured footprints from
  `docs/data/resource-evidence/` for the three workload apps (for Immich: idle
  p95 after Apply and after a photo seed, with the recommendation adding 25% to
  the observed seed peak). Standalone Basement core services (PocketID,
  TinyAuth, Traefik, Node Hub) have no measured reservation yet and are not
  included in the 2.5625 GB / 1.375 GB sums. These figures describe resident
  memory, not a user count or ingest rate.
- The lifecycle receipts behind the current `v0.62.16` (Ubuntu 24.04, amd64)
  grades ran on 8 vCPU, 24 GiB RAM and 100 GiB disk for Photos and Vault, and
  on 2 vCPU, 4 GiB RAM and 100 GiB disk for Files, as recorded in
  `docs/data/os-compat/latest.json`.
- Photo, file and vault data need their own disk on top of the platform floor.

Architecture:

- **amd64 is the Beta-qualified architecture.** Every Core Trio lifecycle
  receipt and every release-matrix cell recorded so far ran on amd64.
- **arm64 (including Raspberry Pi) is not Beta-qualified.** Release archives
  exist for arm64 and the catalog does not exclude it, but no arm64 Core Trio
  runtime receipt exists. arm64 is outside the current Beta qualification scope;
  until an arm64 runtime receipt is recorded, treat arm64 installs as
  unverified.

OpenTofu is invoked by the `stackkit` CLI. Users should not edit generated `.tf` files.

## Quick Start

```bash
stackkit init basement-kit --catalog-defaults --owner-source=local --owner-email you@example.com
stackkit validate
stackkit generate
stackkit plan
stackkit apply
stackkit verify --json
```

For local development smoke tests, use a clean workspace and the native owner
contract:

```bash
mkdir build/basement-local
stackkit --chdir build/basement-local init basement-kit --catalog-defaults --owner-source=local --owner-email you@example.com
stackkit --chdir build/basement-local validate
stackkit --chdir build/basement-local generate
```

## Access

For the default local-only spec, enroll the device once and then use the links exactly as generated. A homelab with a kombify.me name or its own domain uses the public names instead (`id.<name>` with publicly trusted certificates from setup, [identity target](https://github.com/kombify/kombify-workspace/blob/main/HOMELAB-IDENTITY-ACCESS-TARGET.md) §5). Enrollment installs scoped DNS and the public Owner-CA root with explicit OS approval; it does not require router, DHCP, hosts-file, or per-link changes:

```text
https://base.lab.home
https://home.lab.home
https://id.lab.home
https://auth.lab.home
https://kuma.lab.home
https://whoami.lab.home
https://vault.lab.home
https://photos.lab.home
https://files.lab.home
```

Open Node Hub first. `https://base.lab.home` is the canonical local first-setup entrypoint. A person enrolls their own devices at the Authority: at home (the client reached the Authority's LAN listener directly) they sign in with their Homelab account passkey, approve the scoped DNS and Owner-CA profile, and the device is approved automatically, with a 24 hour undo for their other devices and the Owner; away, the enrollment is confirmed by the person's own enrolled device, otherwise by the Owner. Root trust does not authorize a service session. The Hub is bootstrap-open only until the PocketID Owner exists, then `Protect Base Hub` moves Base and the node-local API behind TinyAuth. Remote reach needs no VPN and is not chosen at enrollment: it runs over the standard paths (kombify.me tunnel mode or relay, the owner's Cloudflare Tunnel) under the public names, and a `local-only` homelab has none. A VPN (WireGuard, Headscale, Pangolin, Tailscale) is an optional add-on, never a default of this kit; it does not publish services or install a second namespace.

The explicit local-only domain is `lab.home`. It has two labels on purpose: TinyAuth scopes its login session cookie to the parent of `auth.<domain>`, and a single label such as `home` is a public suffix (the Public Suffix List's default rule), so no browser shares that cookie with `base.home` or the application hosts and every protected link loops back to login. `stackkit init` and `stackkit validate` therefore refuse a domain that is its own public suffix (a single label, or a listed suffix such as `home.arpa`) with guidance to use a domain such as `lab.home`.

### Upgrading an install on the `home` domain

The v0.47.4 → next-release bridge below is awaiting real-host qualification. It preserves the prior release's binaries and catalog during the domain rollout, then uses `stackkit upgrade` for the release change. Do not use the target release's `generate` or `apply` before that upgrade: doing so would deploy its catalog before the sealed release-upgrade checkpoint exists.

Run these commands from the existing installation workspace as its usual operator, with PocketID running and the original `home` StackSpec and signed custody intact. First preserve the installed v0.47.4 CLI, packaged tools, and adjacent provider mirror. Keep this directory until the transition and recovery checks finish; copying these executables is not a backup of the installation or its data.

```sh
set -eu
# Set this to the exact published release that contains migrate-domain.
: "${STACKKIT_MIGRATION_RELEASE:?Set STACKKIT_MIGRATION_RELEASE to the exact target release}"
bridge_root=$(mktemp -d "$HOME/.stackkit-domain-bridge.XXXXXX")
prior_bin=$(dirname "$(readlink -f "$(command -v stackkit)")")
mkdir -p "$bridge_root/prior/bin" "$bridge_root/prior/lib/stackkit" "$bridge_root/target/bin"
for tool in stackkit tofu terramate stackkit-server stackkit-mcp; do
  if [ -f "$prior_bin/$tool" ]; then
    cp -pL "$prior_bin/$tool" "$bridge_root/prior/bin/$tool"
  fi
done
test -x "$bridge_root/prior/bin/stackkit"
test -x "$bridge_root/prior/bin/tofu"
cp -a "$prior_bin/../lib/stackkit/providers" "$bridge_root/prior/lib/stackkit/"
echo "Preserved bridge tools: $bridge_root"
prior="$bridge_root/prior/bin/stackkit"
target="$bridge_root/target/bin/stackkit"
"$prior" version
PATH="$bridge_root/prior/bin:$PATH" "$prior" verify
```

Check that the preserved CLI reports v0.47.4 before continuing. A missing provider mirror or failed verification stops this recipe; restore the existing installation's verified tool bundle instead of substituting newer tools. For another prior release, qualify its domain compatibility separately.

The old CLI does not contain `migrate-domain`. Install the exact target into its separate prefix, leaving the existing executables and mirror intact:

```sh
curl -fsSL https://install.stackkit.cc -o "$bridge_root/install.sh"
PATH="$bridge_root/target/bin:$PATH" \
  STACKKIT_INSTALL_DIR="$bridge_root/target/bin" \
  STACKKIT_RELEASE_VERSION="$STACKKIT_MIGRATION_RELEASE" \
  STACKKIT_SKIP_SK_SYMLINK=1 STACKKIT_CLI_ONLY=1 sh "$bridge_root/install.sh"
"$target" version
```

CLI-only installation does not roll out the runtime. It also refreshes shared kit definitions in `~/.stackkits`; this native StackSpec bridge uses each CLI's embedded catalog. The shell installer verifies archive checksums. That bootstrap check is separate from the signed release-index and attestation verification performed by `upgrade`.

Use explicit executable paths throughout the transition:

```sh
"$target" user owner migrate-domain --owner-approve
PATH="$bridge_root/prior/bin:$PATH" "$prior" generate
PATH="$bridge_root/prior/bin:$PATH" "$prior" apply
PATH="$bridge_root/prior/bin:$PATH" "$prior" verify
# Only after the prior release verifies on lab.home:
PATH="$bridge_root/target/bin:$PATH" "$target" upgrade --to "$STACKKIT_MIGRATION_RELEASE"
"$target" user owner activate --owner-approve
"$target" user activate alex --owner-approve
```

Stop on any error. While a change is not finished, `apply`, `upgrade` and rollback are refused and name both ways out. To finish it, repeat the same target `migrate-domain` command; containers that were recreated and a StackSpec that was edited since are taken as they are now. To give it up, run `migrate-domain --abort --owner-approve`: runtime inputs, sign-in record and StackSpec name the domain from before again, without any running container, and the next `generate` and `apply` start the home on it. A change that is already made cannot be given up. A recovery state that cannot be read is kept under another name, never deleted. Keep the same workspace, target binary and StackSpec path. Use `--spec <workspace-relative-path>` consistently for a non-default StackSpec. Do not delete recovery state or replace the domain manually to bypass an error. Preparation can already update TinyAuth's live OIDC callback, so an interruption may leave login unavailable until the change is finished and rolled out, or given up.

Preparation validates and updates the StackSpec, retains the original owner signing key, CA, service secrets and user subjects, and updates TinyAuth's callback without rotating its client secret. The preserved prior CLI then reloads the domain configuration using its original catalog. Enroll client DNS for `lab.home` using the existing Owner CA before opening the new URLs. A previously installed `home` resolver scope also covers `lab.home`; re-enrollment narrows it.

The domain transition itself does not create a sealed rollback checkpoint. The subsequent `upgrade` checkpoints the **migrated prior release on `lab.home`** and governs the release rollout and recovery from there. It does not provide rollback to the original `home` configuration. If original-domain rollback is required, this bridge does not satisfy that requirement; checkpointed domain migration is still pending. Runtime preservation, interruption recovery, and the full prior-release bridge remain pending real-host evidence.

Passkeys for `https://id.home` cannot sign in at `https://id.lab.home`; the same holds for any change of the identity host, which is the passkey relying party. Activation waits until the running PocketID advertises the new issuer, then returns a one-time URL for the same owner or household subject. Existing household members use `user activate`, without deleting or recreating their accounts. Activation status becomes active only after a new credential appears following new-domain enrollment; old credentials remain preserved. Share each household activation URL only with that person.

Custom domains remain explicit configuration. They do not create a second local alias: the selected domain becomes the one canonical service URL set and is routed by the selected workload's single admitted routing owner.

TinyAuth receives a generated local break-glass password from the composition engine and is also preconfigured for PocketID OIDC. There is no static `admin/admin123` credential. During local generation the generated values are written to `terraform.tfvars.json`; treat that file as sensitive build output and do not commit it.

### Legacy platform compatibility

The bootstrap details below describe the existing explicit v1 platform
compatibility adapters. They are not the native default, the Marketplace
package or proof of support at the current pin. The legacy omitted-`paas`
Coolify default has separate retirement work under ADR-0049. Marketplace identity instead requires the owner e-mail as the
Coolify root identity and PocketID login for the owner and household members.

Coolify receives a generated policy-compliant root password through its official `ROOT_USERNAME`, `ROOT_USER_EMAIL`, and `ROOT_USER_PASSWORD` installer variables. The root email is the same technical admin email rendered into the StackSpec; local-only rollouts synthesize the reserved `admin@example.com` address when no admin email is supplied. After Coolify is installed, the generated bootstrap disables public registration, clears Coolify onboarding, enables Coolify's API, creates a root-scoped StackKit platform token inside Coolify, resolves the StackKit project/environment/server/destination placement IDs, starts/reconciles the Coolify proxy, and writes `.stackkit/platform.json` for the app-deployment phase. That file includes `bootstrapEvidence` for API access, team management, proxy routing, secrets, backup volume labels plus restore-drill handoff, health checks, and service handoff. The user must never be expected to discover or create a Coolify root account or API token manually after opening the generated links.

Komodo, Dokploy and Runtipi are removed as application platforms (ADR-0054).

## Current Gaps

These are deliberate scope boundaries, not hidden defaults:

- PocketID/OIDC is mandatory for passkey-capable login. The TinyAuth OIDC client is provisioned automatically; owner/passkey enrollment is the first dashboard onboarding step. Service admin passwords are not PocketID passwords; the Node Hub can reveal the generated technical bootstrap credentials once after Base is protected.
- Existing compatibility adapters generate platform bootstrap evidence. Marketplace lifecycle work must cover Coolify database and volume backup, restore, status, verification, removal and upgrade. Unsupported data operations fail closed.
- Uptime Kuma, Whoami, Files, Vaultwarden, and Immich carry automatic v0.4 beta setup drops. Node Hub setup actions remain visible as idempotent retry/fallback controls for Owner-dependent drops such as `immich-owner-bootstrap`.
- Vaultwarden 1.37.2 receives a native PocketID SSO client restricted to `owners` and `admins`, matching the catalog's `vault` privilege. The client uses PKCE, the exact `/identity/connect/oidc-signin` callback, and the existing Home CA. Public signups stay closed; the Owner invitation, app-local email/master-password login and verified break-glass admin token remain available. PocketID authenticates the person; each user chooses and unlocks a personal master password. StackKit never generates a user vault password or shared decryption key. Browser SSO and existing-account association still require runtime qualification. The outer TinyAuth gate remains, so mobile/extension clients that cannot carry its session are not yet a supported path. Existing admin-saved `config.json` settings can override environment SSO settings; an older saved override requires explicit reconciliation before SSO can be claimed active. These settings follow the pinned upstream [SSO configuration](https://github.com/dani-garcia/vaultwarden/blob/1.37.2/src/config.rs) and [identity flow](https://github.com/dani-garcia/vaultwarden/blob/1.37.2/src/api/identity.rs).
- Jellyfin/media and Dockge are opt-in/manual until their first-run UX matches the default path.
- Platform-managed workloads require the selected owner's external deployment identity. Standalone Compose workloads remain Compose-owned. A fallback result is not evidence of successful platform management; store applications outside StackKits manifests remain Coolify/user-owned.
- The host `security-baseline` is mandatory for Basement Kit beta release evidence. `admin-bootstrap` and the Access Gate's later slices (browser sessions, app credentials, the agent class) remain tracked in the roadmap.

## Architecture

```text
enrolled LAN device
      |
      v
scoped DNS (*.lab.home -> Home node) + Owner-CA HTTPS
      |
      v
StackKits router :443           (native standalone default)
      |
      +--> PocketID       id.lab.home
      +--> TinyAuth       auth.lab.home
      +--> Node Hub       base.lab.home
      +--> Homepage       home.lab.home
      +--> Whoami         whoami.lab.home
      +--> Uptime Kuma    kuma.lab.home
      +--> Vaultwarden    vault.lab.home
      +--> Immich         photos.lab.home
      +--> Files          files.lab.home     (Cloudreve default)
      |
      +--> socket-proxy   internal Docker API, never public

Marketplace proxy coexistence is
separate planned work; it must preserve one routing owner per workload.
```

Security defaults currently covered by generated resources:

- `stackkit apply` configures the host baseline: unattended security updates and kernel hardening (universal), and on the home site an nftables table that drops inbound traffic except loopback, established traffic, the LAN, overlay interfaces and container bridges, key-only sshd (root login limited to keys) and a fail2ban sshd jail. It never closes the ssh session in use or a configured management network, and refuses to disable password logins until you have proven a key login of your own. `stackkit host security verify` re-observes all of it as expiring evidence.
- Docker socket access goes through `tecnativa/docker-socket-proxy`.
- Traefik uses Docker discovery through the socket proxy.
- Service routes are label-driven from CUE module contracts.
- Secrets and user credentials are generated, not hard-coded.

## Development Gates

For code or CUE changes, run:

```bash
go test ./...
cue vet -c=false ./foundation/...
cue vet ./basement-kit/...
cue vet -c=false ./modules/...
mise run test:cue-binding
```
