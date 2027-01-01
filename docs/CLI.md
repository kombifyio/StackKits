# StackKit CLI Reference

> Last verified: 2026-12-04

This page summarizes the implemented `stackkit` command surface. Cobra command
definitions under `cmd/stackkit/commands/` and `cmd/stackkit/user/` are the
source of truth. Every command, flag, and example is generated from them into
[`data/cli-reference/latest.json`](data/cli-reference/latest.json), which
[stackkit.cc/cli](https://stackkit.cc/cli) renders; that reference wins where
this summary differs.

## Installation

```bash
curl -sSL https://install.stackkit.cc | sh
stackkit version
```

The shared installer installs `stackkit`, `stackkit-server`, `stackkit-mcp`,
packaged OpenTofu, packaged Terramate, and the public kit catalog under
`~/.stackkits`, so `stackkit init basement-kit --catalog-defaults --owner-source=local --owner-email you@example.com` works from a clean directory
without a repo checkout. Basement Kit targets home hosts; Cloud Kit exposes
the same kombify-account-free intent bootstrap with an explicit domain. Modern
Homelab is a definition archive. The release README gives the generated,
version-bound public-package support table. The installer also adds a
short `sk -> stackkit` symlink when the `sk` name is free — it never overwrites
an existing `sk` (e.g. `skim`). Opt out with `STACKKIT_SKIP_SK_SYMLINK=1`.
Unpinned installer runs install the newest regular release, which
`latest.json` on the `assets.kombify.io` release mirror names. If it cannot be
read, the installer stops and installs nothing. It says whether every declared
test lane passed on that release (`recommended.json`); missing evidence never
selects an older one, and a newer `stackkit` already installed stays. An
interrupted run starts again with the newest release. To install a specific
release or test a candidate, export its exact tag before invoking the installer:

```bash
export STACKKIT_RELEASE_VERSION=v0.62.16
curl -sSL https://base.stackkit.cc | sh
```

StackKits ships Stable only, through the release train; there is no Early
Access or Nightly channel (D-2026-11-07-07).

For a single copy/paste command, pass the pin to the shell that executes the
installer:

```bash
env STACKKIT_RELEASE_VERSION=v0.62.16 sh -c 'curl -sSL https://base.stackkit.cc | sh'
```

For home-server installs, run the command in the shell of the target server
itself, for example through SSH, the server console, or an on-server agent. By
default, Basement Kit registers `<base>.kombify.me` with kombify Me (no kombify
account required, one email verification click), enables remote reach, waits for
verified HTTPS, and prints a one-time Owner passkey link. Passing `--local-only`
or `STACKKIT_LOCAL_ONLY=1` explicitly chooses Owner-CA HTTPS at `*.lab.home`
with zero outbound calls; in that mode the access manifest gives a compatible
device client the exact scoped resolver and public Owner-CA root for OS-approved
enrollment. The user is never asked to edit router/DHCP DNS, a hosts file, or a
parallel `.local`/`.localhost` alias. Remote reach needs no VPN; the optional
VPN add-on (`stackkit vpn`) adds network-level reach to the site address beside
the standard reach paths, is never a default and never realizes
`private-remote-access`. Manifest presence alone does not prove that another
device completed enrollment.

For the full process taxonomy, including website prompting, one-line install,
direct CLI, on-server agents, SSH agents, local MCP fallback, protected remote
MCP day-2 target operation, automation levels, and individualization levels,
see [INSTALLATION_PROCESSES.md](INSTALLATION_PROCESSES.md).

Build from source:

```bash
go build -o build/stackkit ./cmd/stackkit
go build -o build/stackkit-mcp ./cmd/stackkit-mcp
./build/stackkit version
```

## Global Flags

| Flag | Short | Default | Purpose |
| --- | --- | --- | --- |
| `--verbose` | `-v` | `false` | Enable verbose output. |
| `--quiet` | `-q` | `false` | Suppress non-essential output. |
| `--chdir` | `-C` | `.` | Change working directory before running. |
| `--spec` | `-s` | `stack-spec.yaml` | Spec file path; `kombination.yaml` is accepted as a read alias when the default is missing. In a workspace with neither, a home that Homelab set up, every command except `init` uses `stack-spec.v2.json`. |
| `--no-log` | | `false` | Disable structured deploy logging. |
| `--progress-jsonl` | | unset | Write redacted machine-readable rollout progress JSONL to a path, or `-` for stdout. |
| `--correlation-id` | | unset | Bind one validated caller correlation ID to the collision-resistant local rollout run and its events. |
| `--original-release-cache` | | unset | Absolute retained source cache locator for offline original-program inspection. |

## Primary Workflow

```bash
stackkit init --catalog-defaults --owner-source=local --owner-email you@example.com
stackkit validate
stackkit generate
stackkit apply
stackkit logs latest --json
cat .stackkit/access.json
```

`init` defaults to `basement-kit`. `prepare` remains an optional host-conformance
step. Every kit defaults to the `opentofu` target (ADR-0045), and `apply` runs
the `opentofu` and `terramate` targets only. A StackSpec that still names
`compose` is refused by `generate` and `apply` with
`generation_target_not_applied` before anything changes; set
`generation.target: opentofu`, then run both again. Reading, backing up,
restoring and removing such a homelab keep working. The
local Owner/admin is bootstrapped by the Basement one-liner without a kombify
Cloud account. On the current public native-v2 line, the access summary and
bounded logs are the first post-install evidence; `status` and HTTP `verify` remain follow-up runtime gaps.

## Top-Level Commands

| Command | Purpose |
| --- | --- |
| `init [stackkit]` | Create a CUE-owned StackSpec with local Owner custody. |
| `blueprint` | Share portable choices, inspect a local plan and review signed community configurations. |
| `prepare` / `prep` | Prepare local or SSH target: prerequisites, Docker checks, packaged OpenTofu check, spec validation, hardware checks. |
| `generate` / `gen` | Generate rollout artifacts from the spec and CUE contracts. |
| `plan` | Run an OpenTofu plan for the generated deployment. |
| `apply [plan-file]` | Apply generated infrastructure and optionally run verification. |
| `verify` | Run read-only post-deployment checks locally or over SSH. |
| `drift` | Detect native-v2 local drift read-only; reconciliation remains fail-closed until its required authority exists. |
| `remove` | Destroy a StackKit deployment. |
| `status` | Show deployment state and service health. |
| `app own` | Render, try in isolation (`--action trial`) or operate an own application (one container or a Compose project) on this node, and adopt an existing container StackKits did not install as one (`--from-container`, "Stack it"), or bring the data of an existing Vaultwarden into the installed vault (`--into vault`). |
| `setup <workload>` | Run a Plan-bound Photos, Files, Media, Vault or Smart Home owner setup action on local standalone Compose. |
| `validate [file]` | Validate stack specs, CUE files, and generated OpenTofu output where present. |
| `resolve [file]` | Resolve canonical StackSpec v2 through the embedded CUE authority or return a typed v1 migration report. |
| `migrate [v1-spec-file]` | Classify v1, reconcile one explicit v2 draft, and optionally persist canonical migrated-v1 intent. |
| `break-glass` | Inspect and rotate break-glass recovery bundles. |
| `backup` | Configure, inspect, run, verify, restore, and migrate Kopia backups, and on managed nodes move selected native applications to another node: the receiving candidate is authored from the source's portable public settings and module profiles, while secrets travel only inside the sealed transfer custody. |
| `cluster` | Manage multi-node cluster membership. |
| `compat` | Show published OS support evidence and run non-destructive host prerequisite diagnostics. |
| `support export` | Write one bounded, redacted local support artifact from an existing rollout log and its run receipts. |
| `agent` | Emit agent-native install plans, prompts, self-checks, and MCP config. |
| `kit` | Public release list, verify, and deprecated upgrade alias; Git/CUE import/export exists only in `stackkit-publisher`. |
| `logs` | List and read structured deploy logs. |
| `registry` | Inspect or reproduce the embedded Git/CUE registry snapshot. |
| `secrets` | Establish owner-bound local custody for secret references in canonical StackSpec intent. |
| `wallet-item` | Import sealed kombify Vault (Wallet Store) item deliveries into encrypted local custody, remove them on a signed removal, and list them by reference and version. |
| `user` | Invite, list, and remove PocketID household users. Mutations require `--owner-approve`. |
| `reach` | Remote reach of a home server: kombify.me tunnel mode with the homelab's own Me registration, a Cloudflare Tunnel token from kombify Vault (Wallet Store) or the Owner, and the LAN-name certificate (never in local-only). |
| `vpn` | Switch the optional VPN add-on on with WireGuard, Headscale, Tailscale or Pangolin, list its peers, reconcile and switch it off (never a default). |
| `network` | Move this server to another network: status, signed LAN re-bind, WiFi pre-staging and the self-re-binding watcher. |
| `relocate` | Plan, check, drain, send and receive Coolify workloads moving to another server, with the pinned coolify-mirror engine and a Wallet-delivered transfer secret. |
| `connect` | Bind this server, which already runs the public package, to the kombify account that created the pairing in the Homelab setup; a free account is enough. |
| `completion` | Generate shell completions. |
| `version` | Print version, commit, build date, Go version, and OS/arch. |

Publisher-only Git/CUE `module`, Kit artifact, and strict parity operations are
not part of this public command tree. They compile only into the private
`stackkit-publisher` executable. Separately scoped managed-tenant lifecycle
operations remain private and are not registry publication authority.

## Command Details

### `stackkit init [stackkit]`

Development and v0.7+ builds create a canonical Architecture v2
`stack-spec.yaml` directly from the selected product's embedded CUE
`Definition.authoring.initialSpec`. They do not discover local kit paths or
create an empty deployment directory, and they make no generation/apply
readiness claim. Topology belongs to the KitDefinition and observed host facts
to Inventory. The local PocketID Owner projection and `ownerRef`/step-ca
lifecycle authority are initialized as local custody outside StackSpec; an
optional Homelab or kombify Cloud projection may propose user-approved
identity data but cannot replace that authority.

For a published build, `init` first resolves its exact embedded SemVer through
the public Release Index, verifies the index, trusted root, archive, SBOM and
attestations, and proves that the archive's canonical `stackkit` executable is
byte-identical to the running binary. Only then may it persist StackSpec or
Owner custody. The verified trust set and receipt are installed atomically
under `.stackkit/releases/`; a damaged exact cache or substituted binary fails
without a network fallback. The literal `dev` build and GoReleaser
`-devel` snapshots run only as development artifacts and do not claim
published-release authority.

The published-init executable proof currently has a kernel-bound source on
Linux (`/proc/self/exe`) and Windows (the loader-locked running image). A
released Darwin build fails closed during `init` until an equivalently safe
current-process-image source is implemented. This is the support boundary of
the released-init bootstrap proof, not a general claim about every v0.8 command
or artifact on those operating systems.

Native Architecture v2 flags:

- `--name`
- `--domain` (required by Cloud Kit and Modern Home Lab)
- `--expected-spec-hash` (required for an intentional replacement)
- `--non-interactive`
- `--owner-source=local`
- `--owner-email`
- `--owner-username`
- `--owner-display-name`

### Share a home with `stackkit blueprint`

For private exchange, run `stackkit blueprint export > home.json`. Send only
the portable JSON. Leave inventory, accounts, credentials, the local binding
and data backups with their owner. A recipient can preview a private file
offline without a gallery key or account.

```bash
stackkit blueprint preview home.json --binding binding.json --inventory inventory.yaml
```

For community exchange a publisher prepares a
[publication record](../schemas/stackkit-blueprint-publication-v1.schema.json)
with an immutable publisher, ID, version, license and canonical blueprint
digest. It can name a parent publication. Choices must be available in the
current release's catalog. An earlier catalog can be published unchanged
only if this release explicitly accepts it without translation and all the
choice facts still match. The configuration gallery is separate from the
Coolify application Marketplace. These commands read and write local files.
They never contact a gallery server or install software.

```bash
stackkit blueprint profile family --with photos-kiosk > family.json
stackkit blueprint publish family.json --publisher homes --id family \
  --release 1.0.0 --license CC-BY-4.0 > publication.json
```

**Trust setup.** Obtain the curator's dedicated Ed25519 public key and verify
its fingerprint through an independent channel. The fingerprint is SHA-256
of the DER SubjectPublicKeyInfo. Store the PEM public key as
`stackkit/blueprint-curator.pem` under the operating system's per-user
configuration directory, typically `~/.config` on Linux. Use a private
directory, a regular file and no symlinks. No curator is trusted by default.
Gallery files cannot nominate a key. Run refresh, preview and acceptance
under the same account. Each account keeps its own rollback history.
On Unix the operator must own the directory, key and cached index.
Remove group and other write permissions. The key and index must each have
only one hard link. On Windows protect these paths
with the user profile's access controls. Keep the key and cache outside
the downloaded configuration.

**Curators.** Pin your own public key in the account that runs
`stackkit blueprint curate`, even for the first index. For every successor,
use that account to refresh the latest signed index first. The command
builds on that account's cached history.

Check the publisher's identity, license, attribution, parent
history and right to redistribute. The curator attests to that attribution
and the exact publication contents. The CLI compares each record with the
paired blueprint and release catalog. Keep the signing key outside the
home, and review the complete [index](../schemas/stackkit-blueprint-index-v1.schema.json)
before signing its canonical bytes. A new configuration needs no binary
release. Introducing a new executable module still requires release review.

```bash
# Create the first index. For later versions refresh the previous signed
# index first and omit --initial. Keep the output byte-for-byte intact.
stackkit blueprint curate --initial publication.json family.json > index.json
openssl pkeyutl -sign -rawin -inkey "$CURATOR_KEY" -in index.json -out index.sig
```

Distribute the signed index, detached binary signature and the matching
portable JSON files. Use the same files for offline transfer. A signature
covers the entire RFC 8785 canonical index, including every immutable version
and moderation decision. Use one authoritative signing history per key.
Never sign concurrent proposals for the same sequence. The CLI prepares
a proposal locally and cannot coordinate multiple signers. Version 1 accepts up to
512 entries including tombstones. A full index still permits renewal,
withdrawal and revocation.

**Recipients.** Refresh verifies the signature and saves one local index per
operator. It refuses sequence rollback, conflicting contents at a sequence,
changes to published versions, loss of prior entries, and any attempt to
reinstate withdrawn or revoked entries. Keep the index when moving homes.
Deleting it loses rollback history. Version 1 has no key rotation. Replacing
the pinned key prevents verification and refresh of the existing index.
Starting a new trust store loses that history and makes earlier receipts
from a different curator untrusted. Keep the original key and cache.

```bash
stackkit blueprint refresh index.json index.sig
stackkit blueprint gallery
# Select the publication digest from the gallery, then inspect this home.
stackkit blueprint preview family.json --publication "$PUBLICATION" \
  --binding binding.json --inventory inventory.yaml
# Only after reviewing the local changes and the exact approval digest
stackkit blueprint accept family.json --publication "$PUBLICATION" \
  --binding binding.json --inventory inventory.yaml --approval "$APPROVAL"
```

Use the same publication digest at preview and acceptance. The approval
binds the publication and the curator as well as local decisions, plan,
inventory and catalog. A signature says who approved the listing. Only
the local fit report describes compatibility, supported combinations and
missing evidence. Saving the desired configuration leaves installation
and setup to the ordinary lifecycle.

Check the preview status before offering approval. A missing local key
or index (`publication_unavailable`), an unknown version
(`publication_not_found`) and a different file (`publication_mismatch`)
each return `cannot-deploy` without an approval. Invalid signatures and
unsafe storage stop the command. Never fall back to private approval
automatically.

The `gallery` and `refresh` commands write one JSON report to stdout.
The `affectedHome` list names choices in the last accepted import. Check
the current StackSpec for any later removals. Each home has a separate
receipt. A receipt with public attribution uses blueprint-lock v3.
Private files still work without a trust store. Privately re-accepting
the same source retains its unverified previous attribution for safety
notices. Switching between private and verified public acceptance updates
the receipt even when the StackSpec stays unchanged. The file alone
conveys no curator trust.

If a public approval expires or is withdrawn after saving the StackSpec,
the staged receipt already describes the effective home. Check the
current file and the gallery notice. Never repeat a blocked public import
as a private one automatically. An owner who independently trusts the
original file can review it privately and explicitly approve an unchanged
StackSpec to finish recording that existing import. This keeps the original
attribution and any warning. It does not restore public trust.

**Forks and withdrawals.** To propose a fork use `publish` with a distinct ID
or publisher and `--fork-of "$PUBLICATION"`. Preserve the parent's license
obligations and attribution. A share-alike parent requires the same license.
An attribution-bearing parent cannot be relicensed as CC0. The preview
shows each ancestor and its license. Curators must check any additional
permission and notice requirements. Compare matching blueprint digests
before signing. A revocation affects all copies of the same file.
The `publish` command prepares a proposal. Run `curate` against the latest
signed history to check its lineage alongside the other submissions.
For new submissions, `curate` permits identical files from the same
parent file, unchanged forks and repeated independent listings. It
rejects mixing independent and derived copies or linking the same file
to different parent files, even in reverse submission order. A fork that
returns to an earlier ancestor's file would link that ancestor to a
descendant's revocation. Submit a new set of choices instead. Existing
signed history still observes the full revocation rule below. If a file
already has multiple distinct parent files in that history, a new listing
using any one of them still conflicts with the others.

- Use `curate --withdraw "$PUBLICATION"` to stop new imports and new forks
  of that version. Independently listed existing forks can still be used.
- Use `curate --revoke "$PUBLICATION"` for unsafe material. This also blocks
  dependent forks, other listings of the same content and their descendants.
- Sign and distribute each new index, including renewals. The v1 trust
  policy requires UTC issue and expiry times and caps validity at seven days.
  An issue time up to one minute ahead is tolerated for clock skew. Expiry
  has no grace period. A local clock reset can make an existing index
  appear to be from the future. It then loses freshness, but a corrected
  signed successor must still preserve its sequence history, entries and
  moderation decisions. Running `curate` without changes renews the index.
  The same validity rule applies online and offline. A disconnected operator learns about a
  revocation at the next refresh or loses public import access at expiry.
- `refresh` and `gallery` report trust age in seconds and any affected
  choices from the last import. For multiple homes check each workspace.
  Revocation and expiry block new public use. They never stop a service,
  rewrite the StackSpec or erase the accepted receipt.

### `stackkit use-cases add <slug>`

Add a catalog use case to an existing native `stackkit/v2alpha2` standalone
installation with one node and one site:

```bash
stackkit use-cases add mail
stackkit generate
stackkit apply
```

The command uses the installed kit's CUE-owned alternative and module profile
defaults, preserves existing workload, module, routing, storage and placement
intent, and creates only the selected use case's missing secret slots under the
existing local Owner. Existing custody is reused. It persists by the canonical
hash read before authoring; pass `--expected-spec-hash sha256:<current-hash>` to
require a reviewed hash. A hash mismatch detected on read or an invalid addition
leaves intent and custody unchanged. Concurrent identical additions may finish
as already selected; conflicting changes are refused. An already selected use
case retains its current choices.
If secret creation fails after intent persistence, retry the same add command
to complete that use case's custody. No services are deployed by `add`.
Legacy specs require explicit migration; Advanced and multi-site changes belong
to Homelab dispatch.

### `stackkit use-cases inspect-update <slug> --json`

Run this read in the managed workspace to check the application **before**
proposing an update. It needs imported Advanced trust and no update grant.
The operation `application-release.inspect` returns
`stackkit.application-update-inspection/v1`. A successful command means the
check completed. Read `observation` to decide what was measured.

- `measured` identifies one healthy Compose application. The owner-approved
  trust, applied plan, recovery prerequisites, service intent, open release
  checkpoint and persisted image must agree across the runtime check.
  `module` is the complete runtime ID from the applied plan. It must match
  the feed's `catalogModule` and the qualification receipt's `module`.
  `image_digest` is the plan's image pin. Use `platform_manifest_digest` from
  the running container for the installed side of a qualification receipt.
  The image configuration digest cannot substitute for either one.
- `held` returns a time and a reason code without installation facts. A stop
  on any service can prevent an update from starting a dependency. Respect
  `service_stopped_by_owner` until the owner explicitly starts that service
  and a new observation confirms it. Missing trust, invalid intent, an
  unhealthy application or a changing installation also prevent a measurement.

`owner_intent=plan_default` means there is no signed override for this
service. Only `running` identifies an explicit signed running state bound
to the current plan. Neither value grants permission to update. The caller
must independently check current ownership, policy, maintenance window,
group locks, Guard version, installed signed runtime and the exact tested
release. Never reuse an earlier sample after an error or a hold.

### `stackkit use-cases observe-release <slug> --capability-sha256 <digest> --json`

If a managed update to a tested release lost its reply, use the SHA-256 digest
of the exact signed capability bytes sent to the node. Include the `sha256:`
prefix. The observation needs neither the operation ID nor the original file. Run
it in the original workspace. It never issues an update or starts a service.

The Advanced operation `application-release.observe` returns
`stackkit.application-release-observation/v1`. A successful read can report
`unresolved`. Treat that result, missing data or a command error as a hold.
A zero exit status means the observation completed. Check the result itself.

- The signed record must be the unique latest attempt for this workload.
  A reused grant, a tied timestamp, an untested release or more than 4,096
  entries in the release directory leaves recovery on hold. Repeating this
  read is safe. Never resend the update to obtain an operation ID.
- `target_running` or `prior_running` identifies the entry image observed at
  `observed_at`. The current signed Apply receipt, release checkpoint, desired
  spec and persisted Compose image must agree. The node checks one running,
  healthy container of that project and service, its image configuration,
  repository digest and platform, then checks the container and authority again.
  Even a stopped or one-off second container with the same project and service
  labels makes the selection ambiguous.
- `runtime.platform_manifest_digest` comes from the Docker container's
  [platform-specific image descriptor](https://docs.docker.com/reference/api/engine/version-history/).
  A Docker engine without this evidence, an absent health check or a change
  during inspection leaves the observation unresolved. The command does not
  pull images, resolve tags or contact a registry. OS and architecture come
  from the local image. If the descriptor also names them, both must agree.
- Compare the original grant digest, operation, node, workload, receipt,
  release and platform manifest with the expected change under a fresh,
  authenticated observation. The CLI reports a point-in-time observation.
  It cannot clear a Homelab hold or prove that application data was restored.

### `stackkit use-cases upgrade <slug> --to <release>`

`<slug>` is a use case and means its main application. An application added to a use case
has a name of its own, for example `media-music` (Navidrome) next to `media` (Jellyfin).

Move one selected application to a newer release of its entry image, with a
rollback that restores the prior release and its data, independent of StackKits
releases. Unrelated applications and their data are not touched. It applies to
every catalog application on a single-node installation, a standalone Standard
one or a node Homelab manages when Homelab dispatches the change with its
capability. Each module's entry image is a release choice. The installed
catalog admits its default and any additional versions in `releases:`.
For Vaultwarden, see `stackkits-vaultwarden-runtime` in the
[runtime catalog](../foundation/architecture_v2_catalog.cue) for your
installed StackKits release. The release track comes
from `upstream.track` in `modules/<slug>/module.cue` (`minor` unless it
says `patch`, as Immich does).

A new StackKits release can change an application's default major. If your
standalone Compose installation already has data, keep the installed workspace
and local images. Review the upstream migration instructions. Inspect the
target with `stackkit upgrade --dry-run` from the applied release. For a
supported Kit, replace `<reviewed-release>` with the exact version you
reviewed in `stackkit upgrade --to <reviewed-release> --owner-approve`.
The transaction verifies its
Kopia checkpoint, previous Compose file, managed volumes and local recovery
image. Keep that image available until the upgrade has finished. Manual
Docker cleanup can remove it. A missing Compose file on a previously
applied node requires restoring the matching workspace first. A writable
host path or data outside the managed backup prevents a major upgrade.
For Coolify services with persistent data, the standalone rollback cannot
cover the manager. Keep the current release until a migration covers it.
After an explicit data deletion, StackKits checks the signed removal record
and verifies the project is still empty at both generation and application.
Retained data continues to require the upgrade.
Finish any open application update first. Regular `generate` and
`apply` stop before a catalog default can migrate the existing data. The
additional restrictions for Immich, Jellyfin and companion databases still
apply. A successful upgrade keeps the new data. Returning to an earlier
major afterwards requires the matching backup and release.

- `--to <release>` names a release the catalog admits.
- `--to <release> --digest sha256:<manifest digest> --accept-untested` names an
  untested stable upstream release of the same image inside the module's
  release track: the same major, and for a `patch` track the same minor. A
  major release moves only with a StackKits release. The CLI re-resolves the tag
  from its registry and refuses unless it still names that digest and carries
  an image for this node's platform. Without `--accept-untested` it is refused.
- The choice is stored as the workload's `release` override
  `{version, ref, digest, tested}`, a setting every workload admits, for the
  entry component only; `--component` below moves a companion database or
  cache. The renderers never see the override: generation renders
  the module at its catalog default and records the override as
  `workload.releaseOverride` in the workload bundle, and the Compose project
  runs the override pin for the entry service. The Marketplace's native
  installation recipe, which has no runtime adapter, carries the selected
  Coolify pin directly.
- Everything that can fail without touching the application comes first, while
  it runs: the target is resolved, generated and checked, and its images are
  downloaded. `generate_failed`, `image_unavailable` or `time_too_short` with
  `update_outcome` `refused` leave the application and its selection as they
  were.
- `--apply` gives generation, checkpoint, `apply` and live `verify` up to 20
  minutes, reserving 10 of the command's 30 minutes for recovery. An earlier
  caller deadline shortens the first phase. With less than 8 minutes of it left,
  or less than 8 times the time the generation took on a slower server, the
  application is not stopped. The local backup and the application owners
  follow the change after it is recorded. On a confirmed failure the CLI uses the
  remaining command time to release an incomplete checkpoint, or to restore the
  prior data, start the prior release on it and then generate, apply, verify and
  finalize the rollback.
  The original update still exits with an error. With `--json` the result
  (`stackkit.application-update-result/v1`) names `update_outcome`
  (`updated`, `rolled_back`, `rollback_failed` or `refused`), `reason_code`
  and the prior and target version, ref and digest, the prior and target
  StackSpec hash (`prior_spec_hash`, `target_spec_hash`) and, on a managed
  node, `capability_id`. A successful update keeps the checkpoint open for a
  later `--rollback`; `--finalize` accepts it.
- On a node Homelab manages (an imported Advanced trust or `install.mode:
  advanced`), a forward change also needs `--capability <file>`: the
  Homelab-signed `application-release.update` capability (Advanced operation
  of the same name) for exactly this use case, `--to` release, `--digest` and
  tested or untested kind, at most 15 minutes valid, verified offline against
  the Owner-approved trust before the application is stopped. Without it, or
  when it does not match, the change is refused with an `advanced_capability_*`
  `reason_code` and nothing is stopped. The owner-signed record keeps the
  capability's ID and digest; resuming an interrupted checkpoint, the automatic
  rollback, `--rollback` and `--finalize` stay bound to that record. A
  standalone node refuses `--capability`. A multi-node intent changes through
  Advanced change sets.
- Homelab can select `application-release.update.automatic` for a new,
  stable release within the installed track, once the Owner switched
  automatic updates on there. This entry supplies
  `--automatic --accept-untested --apply`, the exact target digest and a
  capability file. The signed release kind is always `untested`: no kombify
  check of the release is claimed or required.
  The signed scope must include both the UTC deadline and the expected
  installed platform manifest digest. The selected service must have explicit
  signed running intent. A plan default or a stopped dependency prevents
  the change. The node checks Docker's healthy running container against
  the persisted Compose image and the expected platform manifest. Docker
  must expose `ImageManifestDescriptor.digest` on the container. A missing
  descriptor blocks automatic updates. A tag or image ID cannot replace it.
  The node repeats the check under the lifecycle lock. A changed container,
  owner intent, plan or grant blocks the change. Any unfinished Apply
  blocks admission before a release checkpoint is created or accepted.
  The node resolves the exact target digest for this platform before
  taking the lock. The owner-signed checkpoint retains the prior and target
  platform digests. An admitted update retains its recovery path after the
  window closes.

  On nodes that run Core locally or host the Marketplace Coolify locally,
  keep `stackkit-server` beside the `stackkit` executable in the installed
  release package: Core stages it on each Apply and the Marketplace
  Coolify stages the same binary as its cookie scrubber. The read-only
  inspection and managed update check the local server before the update
  stops the application. New signed release records preserve this
  requirement across restarts. A Core or Marketplace on another node does
  not create this requirement.

  Older managed records omit the placement decision. Without the server,
  recovery can proceed only if the current verified Apply still matches
  the original plan, specification and node and shows no local Core or
  local Marketplace Coolify. If that proof is unavailable, recovery needs
  the complete package.

  If `release_package_incomplete` appears, restore the complete verified
  package on the node. The server must be readable, executable and built
  for that operating system and CPU. The check does not authenticate
  the package or download replacements. If an update was interrupted,
  inspect the original operation with `use-cases upgrade --status <id>`.
  Request its rollback after correcting the package. Managed rollback
  checks the package again before restoring any volumes or advancing
  rollback state. Keep the existing checkpoint and any automatic update
  hold in place. Standalone owner operations and cancellation of an
  incomplete checkpoint that only resumes the existing app are unchanged.

  If inspection or a managed update reports `guard_profile_unavailable`,
  repair the Guard executor installation on the node before retrying.
  The canonical Guard workspace needs its root-owned state directory to
  publish the verified Apply result. Inspection and forward updates check
  this directory without creating it. A missing directory or unsafe
  ownership or permissions holds the update before it stops the app.
  An existing rollback remains available and still requires verification.

  After live verification the command reads the running image again.
  For an automatic checkpoint, successful update and rollback results
  carry `verified_runtime` with the operation, capability, workload, image
  digest, running platform manifest, health and UTC observation time.
  An uncertain target readback reports `outcome_unknown` and keeps the
  checkpoint. A confirmed convergence failure still starts recovery.
  The node verifies the restored image before deleting the retained data.
  If that check fails, the operation stays open for recovery.

  During an automatic target Apply the node signs the operation, capability,
  plan, request and completed roots together. If a signal kills Apply
  before it records the failure, a supervisor with time left can recover.
  If the supervisor also exits, an owner-approved rollback of the same
  operation can reconstruct the missing evidence. Both paths require
  unchanged signed running intent, the generated target plan, the saved
  request and settled journal entries. Only the selected workload may have
  failed. Docker must confirm that its entry container exited with the
  expected image and platform. Recovery never reruns the target Apply.

  If evidence is missing, changed or inconclusive, the node keeps the
  checkpoint. Inspect the operation with `use-cases upgrade --status <id>`
  before intervening. A completed Apply without its final receipt is
  ambiguous and requires reconciliation. A new grant cannot resume it.
  If a failure archive is damaged, preserve it and the active checkpoint
  for inspection. Recovery will never overwrite a conflicting archive.

  Once rollback has started durably, the node can retire the exact active
  checkpoint covered by the signed failure archive. After verifying the
  healthy release, finalization keeps the newest verified archive per node
  and workload. Cleanup leaves ties, unverifiable files, release records
  and execution journals intact.

  After rollback, repeat `stackkit use-cases inspect-update <slug> --json`.
  The signed running intent is bound to the applied plan and service
  contract. A new grant alone cannot renew it. If the check reports
  `owner_intent_unverified`, verify the current service identity and signed
  intent. Only the owner can authorize a new start for the current plan.
  Never start a stopped service to clear an automatic update hold.

  This mode rejects `--owner-approve`, test faults, checkpoint resumes and manual rollback or finalization. A manual update
  requires its own approval and a capability without automatic policy fields.
  The catalog entry alone does not schedule an update or opt anyone in.
- A StackKits release whose default release is at or above an override
  supersedes it: its default pin runs and the override is inert. A newer
  in-track override is kept. `--overrides [--json]` reports each override as
  `kept`, `superseded` or `invalid` for the installed release. Apply admits a
  StackKits release that moves an application past the target of an open
  checkpoint.

- `--component <id>` moves one companion database or cache of a standalone
  Compose application instead of its entry image: PostgreSQL, MariaDB, Valkey
  or Redis, when the catalog pins its official image. The target keeps the
  image variant (`17-alpine` moves to `18.7-alpine`), names an exact stable
  version later than the running one and the StackKits default, and always
  needs `--digest`, the multi-platform index digest of that tag. It never runs
  with `--automatic`. The choice is stored in the workload's
  `componentReleases` setting as `{<component>: {version, ref, digest}}`; a
  StackKits release whose default is at or above it supersedes it.
  - Before the application stops, the node also reads the version both images
    report.
  - A cache, a PostgreSQL minor and a MariaDB patch open the prior data as it
    is. Another PostgreSQL major or MariaDB release series does not: with the
    application stopped and every volume retained, the prior image exports a
    private copy of the data while the live volume is mounted read-only. The
    new image imports it into a staging volume without network access. Accounts,
    rows and objects of both must be equal, and the new database must open once
    more on its own, before it replaces the live volume with an equal
    file-tree digest. The move needs about three times the size of the
    database as free disk space.
  - `database_export_failed`, `database_import_failed` and
    `database_verify_mismatch` name the step that failed. With `--apply` the
    prior version and data are back when the command ends, as after every
    other failure. The command takes at most three hours, 30 minutes of them
    reserved for that way back.
  - The result adds `component_ref`, `database_product` and, after an import,
    `database_verification` (`databases`, `tables`, `rows`, `summary`).
  - The retained data stays until `--finalize` or `--rollback`. An update of
    the application itself is refused with `release_operation_open` until
    then, and so is a move of another component; a further move of the same
    component accepts it.
  - On a node Homelab manages the capability also names the component
    (`componentRef`, Advanced operation `application-release.database-move`).
  - PostgreSQL tablespaces and prepared transactions, and MariaDB sequences,
    system-versioned tables, own plugins, functions and linked servers are
    not carried over: such a database is refused and stays as it is. MySQL
    and MongoDB move only with a StackKits release.

- The Marketplace Coolify (use case `marketplace`, one per node, also the
  Layer-2 platform) updates the same way, independent of a StackKits release
  (D-2026-11-12-06). Its admitted release is the catalog pin.
  A newer in-track Coolify release needs `--digest` and
  `--accept-untested` (in Homelab: the untested-release setting, at the
  Owner's own responsibility). The checkpoint stops the whole installation
  (Coolify, PostgreSQL, Redis), retains and reads back its eight volumes,
  including Coolify's PostgreSQL database, and retains its private runtime
  files (`compose.yaml`, `coolify.env` with `APP_KEY`, `custody.json` with the
  API token and server identity, `ca-bundle.crt`, `php-trust.ini`,
  `ssh-private-key`) as operation-bound 0600 copies whose digests the
  owner-signed record keeps. Apply then starts the selected Coolify image only
  under that open record and with those files unchanged, and re-runs the
  admin, Pocket ID and API token bootstrap with its readback, the image-pin,
  private UI and own-host SSH checks. Coolify migrates its database forward on
  start and cannot go back, so a failure restores the database and the runtime
  files together before the prior image starts again; a StackKits upgrade
  never moves Coolify to an earlier release (also not from an applied override
  to an earlier default). PostgreSQL 15 and Redis 7 stay with the StackKits
  release.

```bash
stackkit use-cases upgrade vault --to <newer-in-track-release> --digest sha256:<digest> --accept-untested --owner-approve --apply --json
stackkit use-cases upgrade marketplace --to <newer-in-track-release> --digest sha256:<digest> --accept-untested --owner-approve --apply --json
stackkit use-cases upgrade paperclip --component paperclip-postgres --to <newer-in-track-tag> --digest sha256:<digest> --owner-approve --apply --json
stackkit use-cases upgrade --overrides --json
```

The step-by-step form:

```bash
stackkit use-cases upgrade vault --to <newer-catalog-release> --owner-approve
stackkit generate
stackkit apply
# keep the result
stackkit use-cases upgrade --finalize <operation-id> --owner-approve
# or return to the prior release and its data
stackkit use-cases upgrade --rollback <operation-id> --owner-approve
stackkit generate
stackkit apply
# or return, apply, verify and finalize in one step
stackkit use-cases upgrade vault --rollback <operation-id> --apply --owner-approve --json
```

Once the target is generated and downloaded, the checkpoint stops only that
application, copies each governed volume into
a retained volume bound to the operation, reads the copy back as a file-tree
digest equal to the live one, records an owner-signed checkpoint and selects the
target release (the workload `release` setting). The application stays stopped
until `apply` starts the target. `--rollback` verifies the retained copy, copies
it back, refuses unless the live data equals the checkpoint digest, and selects
the prior release, so the next `apply` starts it on exactly that data; data
written since the checkpoint is discarded. While an operation is open, `apply`
starts only the release it expects or a later StackKits default (none while a
checkpoint or rollback is incomplete); without one, `apply` refuses every move to an earlier release. `--finalize` removes the retained
copy once the target release is applied (after a rollback: the prior
release), and a repeated finalize of a finalized record changes nothing. A
new forward change of the same application accepts the release it moves from:
an open, completed checkpoint whose target release is applied is finalized
under the same lock once the new change is admitted and its authority derived
on an unchanged intent, before its own checkpoint starts; any other open operation refuses the change and the result names it
(`open_operation_id`, `open_operation_state`). `--rollback` and `--finalize`
take the use case slug as an optional expectation and refuse a record of
another use case. `--rollback <operation-id> --apply` runs the rollback to its
end (restore, generate, apply, live verify, finalize; a rollback whose data is
already restored only converges and finalizes) and reports
`stackkit.application-update-result/v1` with `update_outcome` `rolled_back` and
`reason_code` `rollback_requested`, or `rollback_failed`. Homelab dispatches
both as the catalog operations `application-release.rollback` and
`application-release.finalize`.
`--status <operation-id>` reads the record and the node: `applicationRunning`,
`runningRelease`, `message` and `nextSteps` say whether the application runs,
which release, and what goes on from here. `--operation-id` resumes an
interrupted checkpoint, and `--rollback` on one releases it and restarts the
unchanged application. The retained copy lives on the same disk; it is a
rollback checkpoint, not a backup.

#### If an application update stops

If the command is cancelled, or `apply` runs out of time or is killed by a
signal, the CLI leaves the checkpoint in place. It cannot tell whether work that
Apply started is still running. A returned `rollback_failed` can mean either
that recovery could not safely start or that recovery stopped partway through.
A killed CLI may leave no result at all.

1. Read `stackkit use-cases upgrade --status <operation-id>`. Keep the
   operation ID. If the record cannot be verified, stop. The CLI omits
   `operation_state` when it cannot read the record after a failure.
2. Confirm that the previous work has stopped. For `checkpointed` or
   `rollback-started`, restoring the checkpoint **discards writes made since
   that checkpoint**. Decide whether to restore before approving it.
3. To complete recovery of an open operation, run
   `stackkit use-cases upgrade <slug> --rollback <operation-id> --apply --owner-approve`.
   For `checkpoint-started` this releases the incomplete copy and restarts the
   unchanged application. For `rolled-back` the prior data is already back.
   The command skips the data copy, starts the prior application and runs
   generate, apply, live verify and finalize. A plain `--rollback` cannot finish
   that step. A separate recovery request has its own 30-minute limit. It also
   completes an update that an earlier StackKits release left unfinished.

A stopped application whose plan did not change also starts again with
`stackkit apply`. In `rolled-back` that is the prior release on its data; the
command above then closes the operation.

### `stackkit secrets materialize`

After manually adding a governed workload to an existing standalone StackSpec, run
`stackkit secrets materialize` before `generate` and `apply`. The command
validates the current intent through the embedded CUE authority, then creates
or reuses owner-signed, owner-only custody for its `secret://` references. It
is idempotent, never prints locators or material, and refuses tampered or
foreign custody instead of replacing it. `generate` remains deterministic and
`apply` remains read-only toward secret custody; neither silently mints keys.

### `stackkit prepare`

Provider creation, credentials, SSH transport, and host package lifecycle remain
outside the standalone StackKits boundary. Native-v2 `prepare` performs the
shared read-only local host preflight: it checks Docker binary and daemon access,
Compose, kernel/runtime facts, resources, storage, and required ports, then
returns actionable diagnostics and optional `stackkit.command-result/v1` JSON.
For native v2alpha2, selected module-local capacity is outside this report and
remains explicitly unverified here; canonical module admission must use an
attested Inventory before Apply.
It never installs or configures packages, persists inventory, prepares a remote
host, or requires a hosted account.

### `stackkit generate`

Current-source `generate` accepts canonical StackSpec v2 only. It resolves the
current Spec and optional Inventory, atomically writes the
exact canonical plan to `<outputRoot>/.stackkit/resolved-plan.json`, authorizes
only that generation-ready plan, and atomically installs its complete
heterogeneous artifact set plus manifest and receipt beneath the plan-owned
`outputRoot`. A separate `stackkit resolve --output ...` step is not required
for the normal workflow. `resolve` remains a read-only inspection command
unless an explicit output is requested. Generation never falls through to the
retired v1 generator.

`resolve --output` holds the shared lifecycle lock and confines the destination
to the working directory. A new file is created without replacing a competing
file; an existing destination must itself be a valid canonical ResolvedPlan.
It cannot overwrite a StackSpec or an unrelated file.

`--output`/`-o` remains a valid native override only when it resolves to the
exact plan-owned `outputRoot`. `--local-site` and `--local-node` name the
local inventory node the same way Apply does; multi-node generate without a
binding still fails closed. Managed replacement is already transactional and
generation strategy belongs to the ResolvedPlan. `stackkit verify` validates the exact generated bytes,
manifest, and receipt before it reaches the still-explicit v2 verifier boundary.

Generated files are disposable outputs and must not be hand-edited.

### `stackkit capacity [spec-file]`

`stackkit capacity --inventory inventory.yaml` resolves the selected modules
through the current CUE authority and prints a plan-bound JSON assessment.
It reports per-node minimum demand, recommendations, observed capacity and
`pass`, `warning`, `unverified` or `fail`. Known deficits remain failures even
when other facts are missing. Missing facts never become zero capacity or a
successful fit. This read-only command does not persist a plan, provision a
host or replace Apply admission. The local MCP tool is `stackkit_assess_capacity`.
Browser planners execute the same numeric engine from bundled Go WebAssembly;
the standalone CLI needs no server or account.

The assessment applies the kit Definition's resident-load policy
(`hostRequirements.headroomFactor` and `maxAlwaysOnPerCPU`, both declared in
CUE) with each selected module's declared load per compute profile. A node
whose always-on or active-resident modules exceed its observed CPU or RAM
reports `RESIDENT_LOAD_EXCEEDS_HOST`; a module that declares no load reports
`MODULE_LOAD_UNDECLARED` and stays unknown.

### `stackkit failures lookup [description]`

`stackkit failures lookup --signature <hex>` or `stackkit failures lookup "nextcloud does not start"`
searches the failure resolution snapshot shipped with the release
(`failure-resolutions.sqlite`, installed to `../lib/stackkit` beside the binary;
`STACKKIT_FAILURE_SNAPSHOT` overrides the path). The snapshot holds promoted
resolutions only: symptoms as normalized failure signatures, where a resolution
applies, its root cause and fix steps as references to product procedures. The
lookup runs offline: an exact signature first, then the words of the
description through SQLite FTS5. With a local Ollama serving `bge-m3`
(`--ollama-url` or `STACKKIT_FAILURE_OLLAMA_URL`) the description is also
matched by meaning against the vectors the snapshot carries. A result is
advice; apply a fix only through the referenced procedure.
`stackkit failures snapshot info` prints the snapshot version and size, and
`stackkit failures snapshot build --catalog <json> --output <file>` builds a
snapshot from a resolution catalog, as the release build does.

### `stackkit feasibility --spec <file> --inventory <file> --json`

`stackkit feasibility` checks a proposed placement against an exact observed
Inventory. The StackSpec carries the `nodeRefs` the proposal pins; the command
resolves it read-only (no host attestation, no persisted plan, no `.stackkit`
write, no network) and reports, as `stackkit.command-result/v1` data of
`stackkit.kombify.io/feasibility/v1`:

- `workloads[]`: per selected workload its `modules`, the `requestedNodeRefs`
  the spec pinned, the `resolvedNodeRefs` the compiler chose, a `verdict`
  (`feasible`, `infeasible` or `unknown`) and `reasons[]` with a `code`, a
  `message` and, where they apply, the `nodeRef` and capacity `axis`. A node the
  compiler would have dropped from an explicit pin is `infeasible`
  (`node_ref_unknown`, `node_ref_disabled`, `node_ref_not_eligible`); a node
  that fails a capacity axis (`CAPACITY_BELOW_MINIMUM`,
  `DATA_CAPACITY_UNSATISFIED`, `RESIDENT_LOAD_EXCEEDS_HOST`, the last with
  `source: "policy"` because a Kombify policy threshold, not a module
  requirement, produced it) or a module the
  inventory provably does not admit makes the workloads that count toward it
  `infeasible`; missing evidence (`inventory_fact_missing`, a node absent from
  the inventory) is `unknown`. Advisory reasons such as
  `CAPACITY_BELOW_RECOMMENDATION` and `DATA_CAPACITY_INTENT_MISSING` (the
  StackSpec declares no data budget, so there is no data demand to miss; the
  host floor still counts storage) leave the verdict unchanged. A `feasible`
  workload beside that advisory does not assert that its data fits the free
  space; no budget means none was compared.
- `nodes[]`: the capacity verdict (`pass`, `warning`, `unverified`, `fail`) and
  reason codes of every node that hosts modules.
- `advisories[]`: evidence the outcome does not depend on, as `code` and
  `nodeRef`: `MODULE_LOAD_UNDECLARED` (a module on the node declares no load,
  as the kit core runtimes do), `RESIDENT_BUDGET_UNDECLARED` (the resident
  memory budget is incomplete) and `DATA_CAPACITY_INTENT_MISSING` (application
  data on the node has no declared budget). Each one makes the node verdict
  `unverified` without making any workload `unknown`, so a `feasible` outcome
  can sit beside an `unverified` node; a caller that needs the node fully
  verified reads the advisories.
- `errors[]`: compile errors that no workload owns. The compiler stops at its
  first error, so a compile error under `spec.workloads.<id>` makes that
  workload `infeasible` and every other workload `unknown` (`not_evaluated`).
  A compile error under `inventory.nodes.<node>` that names a fact the
  inventory does not carry (for example `contract_conflict` at
  `inventory.nodes.main.siteAddress` when `siteAddress` is absent) keeps its
  entry but makes the outcome `unknown`; a fact that is present and contradicts
  the proposal stays `infeasible`.
- `outcome`: `infeasible` when any workload is infeasible or an error no
  workload owns exists, `unknown` when any workload is unknown or the only
  such error is a missing inventory fact, else `feasible`.

`specDigest` and `inventoryDigest` are the SHA-256 of the canonical JSON of the
two documents. The command exits 0 whenever a report is produced, whatever the
outcome, and 1 with a `failed` command-result only when an input cannot be read
or decoded (an unreadable file, a document that is not a native v2 StackSpec,
an undecodable Inventory) or an internal fault occurs; an error that is not a
compiler decision is never reported as `infeasible`. The MCP tool is
`stackkit_assess_feasibility`.

### `stackkit plan`

`stackkit plan` is a deterministic read-only inspection of the
current canonical ResolvedPlan and its verified generation manifest, receipt,
and artifact hashes. It reports the exact Spec, Inventory, KitDefinition, plan,
and renderer identity; generation and Apply readiness; and every governed Apply
blocker. It explicitly reports `infrastructureDiff: not-available` and
`executorInvoked: false`: the command does not initialize OpenTofu, contact a
host or provider, or mutate files. Use `--json` for the machine-readable
inspection consumed by the native MCP tool. No governed infrastructure-diff
executor exists yet. The native
MCP inspection remains available with its exact same-build CLI binding when the
MCP write gate is disabled; a missing workspace is rejected rather than created.

### `stackkit apply [plan-file]`

Applies only the exact locally generated, verified ResolvedPlan artifact closure.
It does not infer a host, fetch tenant state, or fall back to legacy generation.

Common flags:

- `--preflight strict|warn|skip`
- `--json`
- `--expected-plan-hash <sha256>`

Apply admits the host before it mutates anything: it measures the device and
compares it against the floor the kit declares (`foundation.#KitHostRequirementsV1`).
Under the default `warn` policy only a blocking condition stops Apply, and a
degraded host installs with its findings reported. `strict` additionally refuses
on warnings and on facts that could not be verified; `skip` performs no
admission and says so. `STACKKIT_PREFLIGHT` supplies the default.

Exit codes: `0` applied, `3` the host was refused and nothing was mutated, and
any other non-zero value a rollout failure.

`--auto-approve`, `--verify`, `--verify-http`, and `--verify-strict` remain
accepted for released installers but have no effect on the native lifecycle:
Apply never prompts, and it has no separate platform-app stage. Run
`stackkit verify` after Apply instead.

The public command applies only local StackSpec, ResolvedPlan, owner-custody,
and generated artifacts. It has no tenant-deployment, Admin endpoint, Admin
token, or kombify.me registration path. Publisher and migration operations
that still consume private control-plane contracts compile only into the
non-public `stackkit-publisher` executable.

Unless `--no-log` is set, rollout evidence is written under
`.stackkit/runs/<runId>/` next to the structured log. On the native v0.8 line,
apply intent is classified before deploy logging or rollout recording starts.
A missing local intent or an admitted local v1 document leaves no `.stackkit`
run artifacts.

Rollout telemetry is local-first by default. Remote traces are disabled unless
`OTEL_EXPORTER_OTLP_ENDPOINT` is supplied, and Sentry is disabled unless
`SENTRY_DSN` is supplied. When enabled, the CLI emits redacted rollout phase
spans and, on failed rollouts, a sanitized Sentry error event plus a local
`.stackkit/runs/<runId>/sentry-event.json` marker with event id/delivery status.
`SENTRY_AUTH_TOKEN` and `SENTRY_API_AUTH_TOKEN` are not accepted on target nodes.
`stack-spec.yaml` never persists DSNs, OTLP endpoints, OTLP header values, or
Sentry API credentials.

`--json` returns `stackkit.apply-result/v2` inside
`stackkit.command-result/v1`. The result includes secret-free
`stackkit.runtime-observation/v2` records bound to the exact Stack, Plan,
signed Apply result, CLI run, Site, node, and execution channel. A configured
Standard process runtime is reported as `source: standard-process`; hybrid
plans retain `local-runtime` on local scopes and `standard-process` only on
the exact configured process channels. This does not transfer provider,
enrollment, or server lifecycle ownership into StackKits.

The Apply summary also exposes `planHash`, `appliedRequestDigest`, and a
secret-free `appliedWorkloads` identity list. Each entry is derived inside the
verified Apply-result boundary and binds workload, runtime owner, plural
placement, execution channel, and referenced artifact digests. It can route a
later Owner-approved request, but it is neither removal authorization nor
terminal absence evidence.

#### Apply progress events

`--json` keeps stdout for the one result document, so the human heartbeat is
silent there. The machine counterpart is the `--progress-jsonl <file>` spool
(`stackkit.rollout-event/v1`, `schemas/stackkit-rollout-event.schema.json`):
a controller that already passes it, as Homelab does for every command, now
also receives one event stream per runtime owner. Nothing is written to stdout
or stderr, so the result document and the stderr log stream are unchanged, and
a consumer that does not know the new phases reads them as ordinary rollout
events: both phases use only the statuses `started`, `running`, `succeeded`
and `failed`.

| Phase | Level |
| --- | --- |
| `apply.channel` | one execution channel of the plan; a local Standard Apply has exactly one |
| `apply.owner` | one runtime owner in the serial execution order |

Per child the stream is `started`, then one `running` liveness event every
15 seconds while the owner executes, then exactly one `succeeded` or `failed`.
An owner whose durable result a resumed Apply reuses reports `succeeded` with
`replayed: "true"` and is not executed. Events carry identities and timing in
`attributes` (all values are strings):

| Attribute | Meaning |
| --- | --- |
| `scope` | `channel` or `owner` |
| `owner` | requirement ID of the owner, or the channel reference |
| `module`, `workload` | module and workload of the owner, when it has them |
| `position`, `total` | 1-based place in the serial order, and the child count |
| `targets` | runtime targets the child covers |
| `elapsed_ms` | time since the child started; absent on `started` and on a replay |
| `replayed` | `"true"` for a reused result |
| `failure_code`, `degraded` | on `failed`: the journal failure code, and whether the child only reported degraded units |

A `failed` event also sets `failureClass`. It never carries the error text,
which can hold command lines, paths or secrets; that stays in the result
document and `stackkit logs latest --json`. Example:

```json
{"time":"2026-10-09T07:32:13.098824Z","phase":"apply.owner","status":"running","message":"runtime owner 3/10 stackkits-basement-core-lite-runtime/opentofu/opentofu-node-main: still running (45s)","attributes":{"elapsed_ms":"45012","module":"stackkits-basement-core-lite-runtime","owner":"stackkits-basement-core-lite-runtime/opentofu/opentofu-node-main","position":"3","scope":"owner","targets":"1","total":"10","workload":"basement-core"}}
```

A running Apply that has stopped emitting `running` events for several
intervals is stuck, not slow: a controller can use that idle time instead of a
wall clock. The same events are recorded in the run evidence
(`.stackkit/runs/<runId>/events.jsonl`) unless `--no-log` is set; with neither
sink the Apply starts no liveness work.

#### Recovering an interrupted Apply

Run `stackkit status --json` first. If `outcomes.overall` is
`pending_post_apply` and `outcomes.next.command` is `stackkit retry-appsetup`,
the runtime has already converged. Run that command without a workload
argument to finish the pending setup and global hooks. It checks the signed
Apply result, preserves the selected bootstrap levels and reconciles an
interrupted invitation with the application before recording success.
An application that stays degraded makes it exit 1, with `status: failed` and
every outcome in the JSON result.
Retry runs owner setup before the outstanding global hooks. A successful
full retry retires the matching ordinary runtime checkpoint. If status
shows `setupRetryUnavailable`, verify the current plan and signed result
before choosing how to continue.
Older records can still say `stackkit apply`. Follow the recorded instruction
in that case. Status cannot safely distinguish those runs from managed operations.
If it asks for manual recovery, follow that instruction before retrying.
Running a full Apply after its runtime evidence expires can recreate containers.

If Apply reports `completed_degraded` with HTTP 429 on the Vaultwarden
admin sign-in, wait for the reported delay or the configured sign-in window.
Vaultwarden defaults to one new admin sign-in every five minutes after a
burst of three. Check `stackkit status --json` again. If the recorded
next command is `stackkit retry-appsetup vault`, run it once. It retries
only Vault setup on the applied plan and checks the existing account before
inviting anyone. A separate manual setup follows its own approval steps.

An Apply killed during runtime convergence (a controller timeout, the OOM
killer, power loss) records no
outcome, so its application lifecycle operation stays `running`. A retried
Apply takes it over only while it holds, at that moment, the workspace's
exclusive lifecycle-mutation lock and the exact output-root lock. Both are
kernel advisory locks that the operating system releases when their holder
dies, so no other Apply can be alive while they are held; no PID, process-start
time or host name is compared. The abandoned operation is recorded as `failed`
with an `abandoned: ... superseded by <operation>` diagnostic in the
digest-chained lifecycle history. A matching, unexpired checkpoint can
reuse verified completed roots. A changed plan or expired ordinary checkpoint
requires fresh convergence. A running restore, backup, setup, upgrade or drift
operation is never taken over; it keeps blocking until its own recovery path
completes it. Managed releases keep their own recovery rules.

### `stackkit verify`

Runs read-only checks against an applied workspace.

Common flags:

- `--json`
- `--http`
- `--strict`
- `--host`
- `--user`
- `--key`
- `--port`
- `--remote-dir`

HTTP verification treats `2xx`, `3xx`, `401`, and `403` as reachable because authenticated services are expected.

Native-v2 JSON includes the exact runtime mode plus
`stackkit.runtime-observation/v2`. When Verify can prove only the signed Apply
observation, it reports `source: verified-apply-evidence` and `live: false`
instead of inventing current service health. Local Basement probes remain a
separate truthful `runtime.live: true` result when they actually ran.

### `stackkit diagnose`

`stackkit diagnose --json` reports host observations such as free disk space,
clock skew and the presence of the custody directory. Use `--write-snapshot`
to save the same observations for the local server. The watchdog also
refreshes this snapshot.

The host check leaves `coreHealth.status` at `unknown`. Readers of
`stackkit.observation-snapshot/v1` must accept a nullable boolean for
`tlsStatus.healthy`. A `null` value means the certificate was never checked
in this snapshot. Only an observed failure warrants `false`.

A fresh snapshot with no hard stops can still have unmeasured services.
On an applied deployment, run
`stackkit drift detect --json` to check the local runtime against the
verified plan. Certificate health needs a separate certificate check.

### `stackkit drift`

`stackkit drift detect [--json]` checks the canonical Plan, generated
artifacts, owner-signed Apply evidence and local Owner binding. On a local
Basement deployment it compares the Compose definition, services and probes
with the applied plan. It leaves the running deployment unchanged. It records
the report locally under the lifecycle lock and can notify the Owner of drift.
JSON returns `stackkit.drift-report/v1` inside `stackkit.command-result/v1`.

An observed change to the Compose definition, service set or health returns
`hasDrift: true`. If Docker Compose fails or returns unreadable status, the
command fails with `runtime-status-unavailable`. Check Docker and Compose,
then retry `stackkit drift detect --json`. A blank response leaves the state
unknown. An explicit empty list (`[]`) shows that the expected services are
missing. Standard reconcile checks again and stops before preparing a repair
if it cannot read the status, even with Owner approval.

Standalone Compose application workloads follow the same rule. A complete
status that shows a missing or extra container, a different image pin, a
stopped, failed or unhealthy blocking component or a changed route returns
`hasDrift: true` with a `standalone-compose-*` code. A failed, blank or
unreadable status, a row without image or state, or a routed entry without
labels or networks fails with `runtime-status-unavailable` and keeps the
current deployment. If any workload status is unavailable, the command fails
instead of reporting drift for the other workloads. Components the
application admits as degraded are not drift. Invalid Plan, artifact,
Apply, Owner or signature evidence also stops detection.

`ownApplications` names every own application of this node with its `status`:
`in-sync`, `drifted` with a `code` and a `detail`, or `unknown` when its state
could not be read or its last operation did not finish. Own applications are no
part of the applied plan and no reconcile repairs them, so `hasDrift` and
`status` speak of the plan alone; read `ownApplications` too. The text output
says `Drift: detected in own applications` and lists them, and the Owner is
notified as for other drift. See
[When a container was changed by hand](OWN_APPLICATIONS.md#when-a-container-was-changed-by-hand).

Under the `terramate` generation
target the report also carries one `stacks` entry per stack of the local host
project from a read-only detailed-exitcode `tofu plan` run through Terramate,
an overall `status` and one `advanced.drift.stack` progress event per stack
(see ARCHITECTURE.md "Advanced drift per stack (Stage 1)"); OpenTofu state is
only read and nothing is applied.

`stackkit drift reconcile --mode standard|advanced` enters the shared lifecycle
transaction after mode-specific admission. Standard requires local Owner
approval, current authority and a mandatory Kopia/executor-state checkpoint
before Generate, Apply and Verify. Advanced requires an offline-verifiable
capability, the exact candidate, an Owner-signed change-set and its matching
digest; it re-renders and executes the approved candidate through the same
checkpointed transaction. Missing approval, authority or evidence stops the
operation. Each phase has its own time limit, so a home with much data gets the
time it needs. When a reconcile, a change set or its rollback was interrupted,
the same command again settles it first and then starts afresh: the services and
settings go back to the checkpoint sealed before the change, and the live data
stays as it is, because both sides run the same StackKits release. A StackSpec or
Inventory edited since then is kept as a copy, whose path is printed. When taking
the change back outlasts the capability, the repetition needs a new one. `stackkit
upgrade --recover <operation-id>` does only the first half. After an Advanced reconcile the result carries the
post-reconcile drift report as `driftReport`; a report that is not `clean`
fails the command. `drift detect` never mutates the runtime.

### `stackkit advanced trust`

Advanced operations remain optional and kombify-account-free. They trust no network
service at execution time. The local Owner explicitly imports an exact public
issuer bundle:

```bash
stackkit advanced trust import \
  --bundle homelab-advanced-trust.json \
  --expect-sha256 sha256:<64-lowercase-hex> \
  --owner-approve \
  --json
```

The CLI verifies the digest and canonical
`stackkit.advanced-trust-bundle/v1` before entering the lifecycle mutation,
then stores an owner-signed private record under
`.stackkit/advanced/trust/bundle.json`. The bundle contains only issuer IDs
and Ed25519 public verification keys; credentials, account tokens, endpoints,
and private keys are invalid inputs.

`stackkit advanced trust inspect [--json]` is read-only and verifies the local
Owner signature and file permissions before returning only the bundle digest,
Owner reference, issuer IDs, and key IDs. Homelab may issue short-lived
capabilities against one of these keys, but cannot install trust or replace
local Owner custody.

`stackkit advanced change-set create --capability <file> --candidate-spec
<file> [--json]` accepts only a candidate whose generation target is
`terramate` and whose stack ID and output root match the verified current
baseline. It resolves both plans in memory and verifies local Owner custody,
the owner-signed trust record, and the short-lived capability before entering
the lifecycle lock or creating a temporary directory. After revalidation it
uses the existing pure OpenTofu/Terramate renderer, writes no generated
deployment output, and atomically stores an owner-signed, content-addressed
change set under `.stackkit/advanced/change-sets/`.

The `stackkit.advanced-change-set/v2` record also lists `affectedStacks`, the
Terramate stacks whose modules own a changed artifact in stack graph run order,
and `terramateHostManifestSha256`, the digest of the local Terramate host
project the candidate materializes.

When the node holds an off-site backup target, the binding it issued for the
applied spec does not satisfy the candidate's backup target requirement, which
binds the candidate's spec hash. Create then resolves the candidate with the
node's own binding for it: the same target, custody attestation, release and
validity window, so nothing is renewed and the credentials never move. Create
persists nothing of it; a candidate that names another target than the
custodied one is refused.

Capability denial is emitted as `stackkit.operation-denial/v1` with a stable
public reason code. Creating a change set does not invoke Terramate, OpenTofu,
Docker, Homelab, or a network service, unless an earlier Advanced change was
interrupted: create compares against the home as it stands, so it takes that
change back first. A repeated create then needs a capability that is still
valid at its end.

`stackkit advanced change-set apply` runs the approved candidate through the
checkpointed generate, plan, apply and verify transaction. Before the target
generate it persists that candidate binding into the node Inventory and moves
the custody authority to it; a failed target restores the custody authority
and the checkpoint restores the Inventory. Between apply and
verify it materializes the local Terramate host project under
`.stackkit/runtime`, requires the packaged Terramate run order to equal the
stack graph, and runs a detailed-exitcode OpenTofu plan through Terramate in
every affected local stack root. A stack that still plans changes fails the
change set with `advanced_change_set_not_converged` and takes the rollback
path. The per-stack `stackkit.change-set-result/v1` report is
`data.changeSetResult` of the JSON result.

### Advanced operations catalog

Orchestrators do not guess Advanced argv. Every release archive ships
`docs/data/advanced-operations/latest.json` (`stackkit.advanced-operations/v1`)
with the exact argv, requirements, input and result schemas, rollout event
phases and denial reason codes of every Advanced operation; the schemas it
names ship next to it under `schemas/`. `stackkit docs emit-advanced-operations
[--check]` renders it from the CLI source (see ARCHITECTURE.md "Advanced
operations catalog").

### `stackkit remove`

Canonical Architecture v2 removes one exact applied workload:

```bash
stackkit remove --workload photos
stackkit remove --workload photos --auto-approve --json
stackkit remove --workload photos --auto-approve --terminal-evidence-json
```

The command verifies current Plan, generation, Apply, and Owner authority,
recovers the sealed applied runtime request, and dispatches a fresh
Owner-signed five-minute removal request through the digest-pinned Standard
execution channel. Success requires selected-runtime-owner `absent` readback
for the exact requirement, instance, and applied artifact digest. Request and
result and bounded terminal evidence is persisted below
`.stackkit/evidence/removal/`.

`--json` retains the canonical result contract. The opt-in
`--terminal-evidence-json` form emits
`stackkit.workload-removal-evidence/v1`: a bounded, canonical projection of the
exact workload, placement, execution channel, Owner authorization, and terminal
result. It omits applied artifact content and can be validated with
`pkg/workloadremoval.ParseEvidence` without reconstructing the local removal
request. Its digest is an integrity binding, not a new trust root or independent
authentication; remote consumers still authenticate the pinned StackKits
producer channel, compare expected custody identity, and use any previously
established Owner key when authenticating the retained authorization payload.

Native v2 rejects `--purge` and `--force` and never falls back to label-based Docker deletion.

The Basement core workload (`basement-core`) is removed through the same
Owner-signed path. Its containers and project networks are removed, the named
data volumes (identity, certificate authority, backup repository) are kept
unless `--delete-data` is set, and the Core's MCP credentials are deleted with
the runtime that served them. Removal refuses while another `stackkit-*`
project still runs beside the Core, so remove its dependent workloads first.

### `stackkit status`

Reads the verified local Plan, lifecycle state, signed Apply result, service
access manifest, and provider-neutral runtime projection. Native-v2 JSON is
`stackkit.status/v2` and includes `applyState`, the exact local or Standard
process runtime mode, and `stackkit.runtime-observation/v2` records. Status is
read-only: historical signed Apply evidence is marked `live: false`. If Apply
evidence is absent or invalid, the command still returns the Plan and a
`stackkit.actionable-error/v1` recovery contract instead of leaving the
operator at a dead end. The additive `backup` projection
(`stackkit.backup-binding-status/v1`) reports whether this server backs itself
up: the local backup configuration, its schedule, in `driveCopy` the second
copy on a connected drive and in `photos` the copy of every photo library. `attention` names the remedy for every state
in which it does not, including a schedule the Owner stopped and a server at
home without a second copy.

The additive `applications` projection contains one
`stackkit.application-experience/v1` view per selected workload, even when
Apply/runtime evidence is unavailable. Installation, client access, initial
setup, usability, and recovery have separate states, reasons, timestamps, and
evidence references. An internal healthy probe cannot verify LAN/client access;
a staged restore cannot verify live application recovery. `lifecycleVersion`
identifies the lifecycle contract, not the deployed application version.
The State Console displays this same view with direct application links and
next steps. Changing the selected workspace clears its previous status view.

### `stackkit app own --from-container <container>` ("Stack it")

Rebuilds one existing single container that StackKits did not install as an own
application (`homelab.own-application/v4`), so it gets the own-application
lifecycle: digest-pinned update and rollback, volume backup, logs, stop and
status. Details and every refusal: [Run your own container](OWN_APPLICATIONS.md#stack-an-existing-container-v4).

```sh
stackkit app own --from-container <id-or-name> --phase inspect --json
stackkit app own --from-container <id-or-name> --name <name> --phase plan --json
stackkit app own --from-container <id-or-name> --name <name> --phase adopt \
  --plan-digest sha256:<plan-digest> --operation-id <stable-id> --owner-approve --json
stackkit app own --from-container <id-or-name> --name <name> --phase verify --json
stackkit app own --from-container <id> --name <name> --restore-original --operation-id <id> --owner-approve --json
stackkit app own --from-container <id> --name <name> --release-original --operation-id <id> --owner-approve --json
```

`inspect` and `plan` change nothing. The plan lists every setting as `kept`,
`changed` or `refused`, states that the container is recreated (new container
ID) with its expected downtime, shows the data copy size against free disk and
returns `planDigest`. `adopt` stops the original only with `--owner-approve`
and the matching `--plan-digest`. Plan options: `--http-port`, `--no-outbound`,
`--memory-mib`, `--cpus` and the repeatable `--secret-env <NAME>`; adopt takes
the same options as the plan it executes. `--installation-file` allows an offline
`--phase plan` only. Every result is `stackkit.own-application-adoption/v1`
([schema](../schemas/stackkit-own-application-adoption-v1.schema.json)) with an
`outcome` code (`planned`, `refused`, `adopted`, `rolled_back`,
`rollback_failed`, `verified`, `unhealthy`, `restored`, `released`); a failed
adoption still prints its result before the nonzero exit. Catalog operations:
`application.stack.plan`, `application.stack`, `application.stack.verify`,
`application.stack.restore-original` and `application.stack.release-original`.

**`--into vault`** copies the data of an existing Vaultwarden container into the
installed, still empty vault instead of rebuilding the container:

```sh
stackkit app own --from-container <id-or-name> --into vault --phase plan --json
stackkit app own --from-container <id-or-name> --into vault --phase adopt \
  --plan-digest sha256:<plan-digest> --operation-id <stable-id> --owner-approve --json
stackkit app own --from-container <id-or-name> --into vault --phase verify --json
stackkit app own --from-container <id> --into vault --restore-original --operation-id <id> --owner-approve --json
stackkit app own --from-container <id> --into vault --release-original --operation-id <id> --owner-approve --json
```

It accepts only `vault` and refuses `--name` and every rebuild option. The result
carries `target` with releases, counts and the first backup of the imported data.
`--restore-original` also recovers an interrupted import; until then other changes
refuse with `application_import_open`. `--release-original` needs a backup that
ran after the import. What the owner does afterwards and every refusal:
[Bring an existing Vaultwarden into the installed vault](OWN_APPLICATIONS.md#bring-an-existing-vaultwarden-into-the-installed-vault).
Catalog operations: `application.import.plan`, `application.import`,
`application.import.verify`, `application.import.restore-original` and
`application.import.release-original`.

### `stackkit setup <workload>`

For an applied Documents (Paperless-ngx) or Dev (Gitea/Forgejo) workload,
`stackkit setup documents --owner-approve --json` and
`stackkit setup dev --owner-approve --json` verify the existing custodied
administrator through its admitted application API. These actions use the
workload's sealed `owner-password`, with no new account, password, token or
credential document. Omit `--credentials-file` and `--complete-onboarding`.
The normal Plan/Apply-bound setup lifecycle records the verified account;
MFA or identity/role mismatch stays a refusal. Paperless's local break-glass
administrator is distinct from Pocket ID SSO, and neither action proves
document/Git data operations or backup/restore.

The native Photos setup action creates or verifies the Immich owner on the
already applied local `standalone-compose` workload and records a secret-free,
Plan-bound `setup-result`. Prepare the workspace-relative credential file first;
its closed JSON shape is:

```json
{
  "email": "<owner email>",
  "password": "<local password>",
  "displayName": "<owner display name>"
}
```

Keep `.stackkit/setup/owner.json` private. On Unix, use `chmod 600 .stackkit/setup/owner.json`; on Windows, remove inherited access and grant the
file only to the current account, for example:

```powershell
$setupOwner = [Security.Principal.WindowsIdentity]::GetCurrent().Name
icacls .stackkit\setup\owner.json /inheritance:r /grant:r "${setupOwner}:F"
```

Then run:

```bash
stackkit setup photos \
  --credentials-file .stackkit/setup/owner.json \
  --owner-approve \
  --complete-onboarding \
  --json
```

Use `--operation-id ID` to resume a pending setup operation. The JSON result
contains the selected Plan, workload, runtime instance, Immich version, and
verification facts, never the email, password, or credential file contents.
First user client login remains a separate user step. The equivalent MCP tool
is `stackkit_setup` with `workload_ref: "photos"`, an optional
`credentials_file`, explicit `complete_onboarding`,
`operation_confirmation: "stackkit.setup"`, and `owner_approved: true`; MCP
receives the path only, never the credential values. The same command and MCP
tool support Files, Media, Vault and Smart Home through their Plan-declared native actions:

| Workload | Private credential file | Guide |
|---|---|---|
| `photos` | `.stackkit/setup/owner.json` | [Photos owner setup](../use-cases/photos/agent/family-vault/SKILL.md#owner-setup) |
| `files` | `.stackkit/setup/files-owner.json` | [Files administrator](../use-cases/files/agent/owner-setup/SKILL.md#owner-setup) |
| `media` | `.stackkit/setup/media-owner.json` | [Media administrator](../use-cases/media/agent/owner-setup/SKILL.md#owner-setup) |
| `vault` | `.stackkit/setup/vault-owner.json` (owner email plus private SMTP host, port, sender, optional user/password and TLS mode) | [Vault invitation, email confirmation and personal account](../use-cases/vault/agent/owner-setup/SKILL.md#invitation-and-personal-account) |
| `smart-home` | `.stackkit/setup/home-assistant-owner.json` | [Smart Home owner setup](../use-cases/smart-home/agent/homelab-mcp/SKILL.md#owner-setup) |

Files uses an existing administrator login unless the private credential JSON
explicitly permits first-owner registration. Smart Home verifies its native
owner login and leaves personal onboarding choices in Home Assistant. Neither
accepts `--complete-onboarding`. Media prepares or verifies the explicit Jellyfin
administrator and completes its startup wizard only with that flag. Libraries,
household viewer accounts and playback remain explicit application setup and
client checks. Vault resolves its administrator token from existing signed
Apply-bound local custody and invites the email in its private input file.
It records `owner-invited` or `owner-registered` as preparation and leaves
personal login, encryption keys and client decryption pending. It does not
accept `--complete-onboarding`. Other applications and deployment adapters keep
their declared manual instructions. Each action verifies the pinned version
and owner/admin identity, then cleans up its temporary session before saving a
receipt. Vaultwarden's logout clears the temporary cookie; its stateless admin
JWT is not claimed to be revoked. Setup shares the local lifecycle-mutation lock with backup,
restore and upgrade.

Omitting `--complete-onboarding` leaves existing onboarding flags intact;
it never reopens onboarding that the owner has already completed. Only an
authenticated result for the current Plan and Apply verifies the setup axis.

### `stackkit user`

Invite, list, and remove Homelab users in the local PocketID `household`
group. TinyAuth continues to admit the existing `owners`, `admins`, and
`household` groups on its OIDC client; this command does not broaden TinyAuth
and does not use an owner-email whitelist. Owner and admin identities are
refused. `add` and `remove` require `--owner-approve`.

```bash
stackkit user add alex --email alex@home.test --display-name Alex --owner-approve
stackkit user list
stackkit user remove alex --owner-approve
```

`add` prints a one-time PocketID setup URL. Share it only with that person so
they can enroll a passkey. Runtime evidence that a second household user can
reach Photos or Files with their own passkey remains a separate check.

### `stackkit drive`

Uses a drive connected to this server, as root on the server itself.

- `stackkit drive list [--json]` shows every drive that is not the disk of this server and whether it can be used. With `--json`, `libraryInstall` names the applications that can start their library on a chosen drive and the ones that are installed already and stay where they are.
- `stackkit drive use <drive> --owner-approve` keeps a second, encrypted copy of the backup and the photos on it, updated after every backup run. `--erase` first formats a drive on which nothing was found; a drive with anything on it is never formatted. `--for media` mounts it for media applications instead, now and after every restart; Docker waits for it. A media drive that is plugged in again, also after a start without it, is mounted without a command and the applications that read it restart; `drive list` says when it is attached but not open.
- `stackkit drive sync` updates the copy now and `stackkit drive status [--json]` shows its state. It also counts the independent places: the live data, the local backup, the drive and the off-site store, each place counted only if it is not lost together with another. An array of disks is one place. A drive or store whose disk cannot be told adds none and is named with the reason. `drive use` refuses a backup drive on the same disk as the data.
- `stackkit drive bindings prepare <app> <class> <drive|mount point> --owner-approve` gives one application a folder for one kind of data on a mounted drive or on a share of a NAS, and moves nothing. See [Application data on a NAS](#application-data-on-a-nas).
- `stackkit drive stop [drive] --owner-approve` ends the use; everything on the drive stays. A media drive is released only after no application reads it any more.
- `stackkit drive restore <drive> --preview` shows with the recovery key (`--key-file` or standard input) which home the drive brings back: date, applications, sizes, what is missing and what the Wallet has to deliver again. It changes nothing.
- `stackkit drive restore <drive> --owner-approve` builds that home again in an empty workspace on a new server, with the rules of `backup target restore`; `--copy` picks an older copy, `--nothing-removed-since` keeps devices and people.
- `stackkit drive restore <drive> --to <empty folder>` writes only the newest files back, on any Linux computer with Docker.

#### Uploads during drive loss

On the server, `stackkit drive bindings guard --upload-reports <absolute-adapter>` runs
a trusted local program as root after stopping writers. It receives one writable
binding key as its only argument. Read the application's durable journal through
the final stop, including writes during shutdown. Report only the uploads at risk
since the last verified checkpoint. Print a JSON array of reports with unique opaque `id` and `claimed` (`pending`, `failed` or
`acknowledged`). An acknowledgement also needs `file` relative to the binding,
`bytes` and the hexadecimal `sha256`. Use an empty array for a binding with no
uploads. Without an adapter the guard cannot attest to uploads.

The adapter must work without the running app. If it cannot return a complete
report within 30 seconds and 4 MiB, the binding stays fenced. Retry guard with
the adapter once the journal is available. Each retry needs a complete report,
even after the drive returns. The fence keeps
accepted writes across retries. After the drive returns, `drive bindings resume
<key> --check <absolute-checker> --owner-approve` verifies the bytes before
restarting writers. A mismatch keeps the fence in place until the original
bytes are restored. Read the resulting `uploads` in `drive bindings list --json`.

#### Application data on a NAS

These pairs are supported. Every other one is refused, and system data and
databases always stay on an SSD in the server.

| Application | Data | SMB | NFS |
|---|---|---|---|
| Immich | `photo-originals` | yes | yes |
| Nextcloud | `files` | yes | yes |
| Paperless-ngx | `documents` | yes | yes |
| Jellyfin, Emby | `movies`, on a share mounted with `ro` | yes | yes |

Before a share is used, this server checks the entry in `/etc/fstab`, the login,
reading and writing, the speed, a remount and an outage. The outage is real for
this server only: it stops listening to the NAS for up to three minutes, so stop
every application that uses a share of that NAS first. A share that fails
one check is refused with the reason, and nothing is prepared.

- Keep the mount in `/etc/fstab` with `nofail` and `x-systemd.mount-timeout=20s`, so that a restart does not wait for the NAS.
- For NFS add `soft,timeo=100,retrans=2` and give the export to the address of this server only; an export for a whole network is refused. The NAS has to answer `showmount -e`.
- For SMB add `soft,echo_interval=10` and a `credentials=` file that only root can read.
- A NAS that is switched off is noticed after about half a minute over SMB and two minutes over NFS 4. Until then an application waits.
- The empty folder below the share is locked, so nothing lands on the disk of the server while the NAS is away.

Immich starts its library in the prepared folder when it is installed for the
first time. A library that exists stays where it is, and the folders of the
other applications are prepared only. The checks write as root. Whether the user
of the application may write is seen when it starts.

### `stackkit backup`

The native path operates the pinned `kopia-agent` rendered and applied by
Full or Lite Basement Core. Before every repository, snapshot, staged-restore, live
activation, or rollback side effect, the command revalidates the current
StackSpec and ResolvedPlan, generated manifest and receipt, exact CUE
backup-policy artifact, local Owner custody, current Apply result, and its
owner-signed receipt. Mutating backup operations share the exclusive local
lifecycle-mutation lock; `status` remains read-only. Authority is checked again
while the lock is held.

Repository, source, exclusions, service identity, and passphrase custody are
not CLI inputs. The passphrase remains in owner-only local custody and is sent
to Kopia only over a redacted stdin boundary. Successful JSON uses
`stackkit.command-result/v1`.

Every converged Apply and upgrade configures the backup and starts its
[local schedule](../addons/backup/README.md#local-schedule), or carries both
forward to the current Plan, Apply, CLI and CUE cadence. `backup ensure` repeats
that step after a failure and changes nothing that already works.
`backup schedule status --json` separates authorization, timer state and the
last signed snapshot. `backup schedule disable --owner-approve` revokes dispatch
before stopping the timer; no Apply starts a schedule the Owner stopped, only
`backup schedule enable --owner-approve` does.

`restore` accepts only the content-addressed ID of an owner-signed native-v2
snapshot anchor. It requires explicit local Owner approval, writes an
owner-signed recovery anchor before invoking Kopia, verifies every snapshot
file before and after extraction, and restores into a deterministic directory
inside the CUE-owned `kopia-restore-staging` volume. The caller cannot choose a
raw Kopia snapshot ID or target path. The final owner-signed result also proves
that the unchanged live Stack authority, PocketID Owner binding, services, and
probes still verify. Staging is excluded from future snapshots, and successful
extraction is journaled before post-verification so a retry does not restore
the same bytes again.

If a restore is left pending or staged after its source topology or approval
window has changed, an Owner may explicitly close that exact journal:

```bash
stackkit backup restore abandon <restore-operation-id> \
  --owner-approve \
  --json
```

Abandonment writes signed terminal evidence while preserving the original
recovery anchor and repository receipt. It does not invoke Docker or Kopia,
delete snapshots or files, or touch live volumes. A new restore must use a new
operation ID.

A successful staging restore still leaves live data unchanged. Live replacement
is a separate, explicit Owner-approved step:

```bash
stackkit backup restore activate sha256:<restore-result-id> \
  --owner-approve \
  --operation-id restore-activation-20260727 \
  --json
```

Activation accepts only the signed restore-result ID, derives the exact managed
volume set from the verified Plan and artifact manifest, and creates a
mandatory Kopia safety snapshot before stopping services or copying data. It
keeps per-volume rollback copies, starts the Basement runtime, and commits only
after the local Owner binding and all selected services and probes verify.

For a selected Coolify application with backup/restore capability, add
`--workload <workload-ref>` to activate only that application's backed-up
volumes. For example, `--workload smart-home-esphome` restores its config data
while Coolify stops and restarts its existing components. The signed current
Apply binds the physical volume identities; Core and Marketplace data stay
outside this activation's copy scope. The mandatory node safety snapshot still
runs. Recovery derives this scope from the original journal's exact volume set.

An interrupted activation blocks ordinary lifecycle mutations. Recovery is
explicit and fail-closed:

```bash
stackkit backup restore recover restore-activation-20260727 \
  --owner-approve \
  --rollback \
  --json
```

Recovery reopens the exact owner-signed mutation journal. If a crash occurred
after an activation copy started but before completion was recorded, the
in-flight volume is conservatively treated as modified and rolled back. The
runtime is restarted and Owner/service verification must pass before the
operation is marked recovered.

The Kopia-independent `emergency-export`
command streams explicitly selected files into one `tar.gz.age` archive.
`emergency-restore` authenticates and checks its contents in a new isolated
directory, without Docker, the original host, or a Kombify account. It reports
verified file content separately from application recovery; database consistency,
imports, service activation, and real client access are not implied.

The owner-signed `stackkit.executor-state-snapshot/v1` store is used by the
native upgrade command. It provides an
immutable verified installed-release proof, exact archive-to-executable byte
matching, current PocketID Owner-binding verification, persisted Kopia-anchor
verification, private atomic CAS objects, and a final operation commit marker.
Its sealed capture entry point verifies the current StackSpec, Plan, generated
artifacts, runtime Compose, Apply evidence, release and Owner custody before
target mutation. It also retains selected standalone application Compose,
environment and generated configuration files in owner-private storage;
machine-readable results expose their identities and digests, never secret
content. The current native checkpoint requires the complete canonical runtime
request capsule bound to the verified prior Apply. Custody reads are read-only;
retaining an expired execution window does not renew execution permission.
Retained files are not automatically activated by executor-only
recovery. The target runs `generate -> plan -> apply -> verify`.
A failed target returns the home to the prior release by itself. After Apply
admission the data from before the upgrade is copied back and read back first
(`runtime-restored,data-restored`). A return that cannot start changes nothing
(`data-activation-required,dataStaged`); once it has begun, the home stays
stopped until `stackkit upgrade --recover <operation-id>` or the same command
finishes it (`rollback-failed,dataStaged`). A target that passed its checks is
never returned: when only the end of the upgrade could not be recorded
(`commit-finalization-required`), either command completes it. An upgrade interrupted after Apply
admission is finished with its exact target Apply and Verify by running the same
`stackkit upgrade` again
(`stackkit upgrade --recover <operation-id> --forward` does the same for one
named operation). An upgrade that stopped earlier is taken back by the same
repetition and then starts afresh. Each phase has its own time limit, and the
new images are downloaded before the first application stops. A completed target
commit retains its success proof for journal finalization. Because Compose is the real Basement
executor, no fictional `terraform.tfstate` is created. Under the `opentofu` and
`terramate` targets the checkpoint captures every OpenTofu root's state and
configuration and restores them on recovery.

Common commands:

- `stackkit backup init` prints the first-run checklist.
- `stackkit backup ensure [--json]` repeats the automatic setup of the local backup and its schedule.
- `stackkit backup photos status [--json]` shows for every photo library where its copy is and how old it is. Photos are copied after every backup run while the applications keep running; `backup photos copy` does it now and `backup photos restore --to <empty folder> --owner-approve` writes the newest copy back.
- `stackkit backup configure [--json]` creates or reconnects the exact CUE-governed local filesystem repository.
- `stackkit backup status [--json]` checks the exact local repository and reports the age of owner-signed snapshot and staged-restore receipts for its current source policy. It also lists the recorded recovery points, newest first, with their snapshot-anchor IDs, dates and current/historical plan observation. A backup run asks the repository for each older backup it no longer lists and remembers those that are certainly gone; they are left out and their signed records stay. Only an answer without any entry counts as gone, and a backup that a later listing shows again is no longer remembered as gone. Every other point the repository does not show stays in the list as `not checked`, a protected one always. JSON and `stackkit_backup_status` expose the points as `data.history.recoveryPoints`, with `unchecked: true` where it applies. Choose an earlier ID with `stackkit backup restore <snapshot-anchor-id> --owner-approve`; the existing restore verifies its content before staging. Missing or unauthenticated history remains unverified; a future receipt timestamp reports clock skew. A listed point or receipt age does not prove retained content, application recovery, or an RPO/RTO objective.
  Every backup and drive command except `restore activate`, `restore recover` and the application transfers falls back to the last signed Apply when the current StackSpec or generation does not verify. While a privileged route still waits for the owner's decision, a later Apply did not finish (`backup_apply_unfinished`), or the backup leaves out an own application whose last change did not finish (`backup_own_application_unsettled`), the JSON of `backup status` adds `data.appliedPlanHash` and `data.warning`, that of `backup run` adds `data.warning`; reading or backing up approves no route.
- `stackkit backup run [--operation-id ID] [--json]` quiesces the governed Core and selected application writers, then creates a crash-consistent snapshot. CUE retention is applied to ordinary snapshots; protected upgrade and restore-safety anchors are retained. Reusing an operation ID returns its recorded snapshot receipt, without claiming expired bytes remain available. A change that was interrupted and that nobody runs any more is settled first, also by the nightly run, and the live data stay and are in the snapshot. An Advanced change set, repair or rollback, and an upgrade that stopped before its Apply, are taken back: services and settings return to the checkpoint. An upgrade whose Apply had begun is finished with its exact signed target, as with `stackkit upgrade --recover <operation> --forward`; when that release does not pass its checks, the homelab stays as it is until the Owner decides, and no data go back. Either way can stop applications, so a backup tries it once per change and only within seven days of its last step; every later run refuses and names `stackkit upgrade --recover <operation>`. A refusal before the try, for example while Docker does not answer or a service is kept stopped, does not use it up. An upgrade whose return to the earlier data had begun is not touched and still refuses the snapshot. `data.changeReturn` of the run and of `backup schedule status --json` names the operation, `startedAt`, then `takenBackAt` or, for a finished upgrade, `finishedAt` and `finishedRelease` (none of them when it did not work; the status shows that only until the change is settled) and `keptInputs`, the folder with the StackSpec and Inventory the return replaced. The timer's service may run for eleven hours in all, so that this is not cut off; the backup itself still ends after 14 minutes. A run of the timer that meets a change that still runs, for example an update, waits up to two hours for its end and then backs up what stands. If the change has not ended by then, the run fails with that reason and starts again a minute later, three times in all. After that it gives up for this night: `data.gaveUpWaiting` of `backup schedule status --json` holds the time, and Homelab says that the backup is missing. The next change that finishes, or the next night, begins anew. A run that has no backup due does not wait and ends at once.
- `stackkit backup target import --owner-approve --candidate-digest sha256:<digest>` reads the S3 target JSON on stdin (endpoint, bucket, prefix, region, accessKeyId, secretAccessKey, passphrase) into encrypted local custody and issues the node's own backup-target binding. The store is tried first: it needs TLS and a `prefix` of its own, and one small object is written, read back and deleted there. A store that fails is not imported, and `data.store` lists the checks. A store this server copies to already keeps the whole bucket. A sealed delivery and `--rebind` are not tried here. The order is `init`, `trust`, `generate`, `import`, `generate`, `plan`, `apply`.
- `stackkit backup target recipient --challenge <value> --owner-approve` creates this node's separate encryption recipient key once and prints a statement, signed by the local Owner key, that binds the public key to this Site and node and echoes the challenge. The private key never leaves local custody. A delivering authority such as Homelab seals the target JSON to that key (`pkg/hostdelivery`, HPKE with the exact tenant, server, binding generation, operation, recipient and expiry bound in), so only ciphertext and an opaque reference cross the control plane.
- `stackkit backup target import --sealed --tenant-ref <tenant> --owner-approve --candidate-digest sha256:<digest>` reads that sealed envelope on stdin instead. The node opens it, records the delivery as consumed before using it, and imports it exactly like plain JSON. With `--rebind` it renews an expired node-issued binding over identical custody from a delivery sealed for the `backup-target-rebind` operation. A delivery for another node, tenant, generation or operation, an expired one, and a replay are all denied.
- With a `copyPolicy` in the target JSON (`{"retention":{"keepDaily":7,"keepWeekly":4,"keepMonthly":0,"keepYearly":0},"photos":false}`) `backup target import` attaches the store to the running server instead of binding it to the Plan. It needs no StackSpec capability, no `generate` and no `apply`, and works on Basement Kit and Cloud Kit. A later import replaces the store or its policy. An empty `passphrase` encrypts the copies with the server's own key; from then on the server refuses a passphrase of a provider. With `"ownerKey": true` and an empty `passphrase` the server makes a new key for this one store and keeps it, sealed to the owner's recovery key, next to the copies; this needs a confirmed recovery key and a store without copies, and afterwards a provider's passphrase is accepted for another store only. A store this server's key does not open is refused with `backup_offsite_store_other_key` and left unchanged; attach a new, empty one then. Every copy also holds the settings and keys of the server, encrypted with the same key, so whoever holds that key can open them.
- `stackkit backup target copy` copies the newest finished local backup to the attached store now. Every `backup run` without `--scheduled` starts it by itself and waits up to two minutes; a longer copy goes on in the background and is reported as `running`. `stackkit backup status` reports the newest copy under `offsite`.
- `stackkit backup target restore --preview | --owner-approve [--copy ID] [--key-file FILE] [--nothing-removed-since]` builds a lost home again on an empty server from its off-site copy. Standard input takes the target JSON of `backup target import`; a read-only key is enough. Leave `passphrase` empty and pass the recovery key with `--key-file` when the copies are encrypted with the lost server's own key. `--preview` shows the date and content of the copy and changes nothing. Afterwards every device connects again with a passkey, and people other than the Owner stay suspended until `stackkit user activate`; `--nothing-removed-since` keeps both as they were. After the restore run `stackkit generate` and `stackkit apply`.
- `stackkit backup restore sha256:<snapshot-anchor-id> --owner-approve [--operation-id ID] [--json]` verifies and extracts one signed snapshot into isolated CUE-owned staging. Reusing the operation ID returns the existing exact result. A backup that is gone or differs from its receipt is refused before anything is recorded. When the staged copy cannot be made, for example because a part of the backup is damaged, the attempt closes itself; when the command was broken off, the next `backup run` closes it. Neither holds back later backups. The operation ID of such an attempt is used up; repeat the command without it or with a new one. A copy is only written into a fresh folder. The signed end stands in `.stackkit/backups/restore-operations-closed/`.
- `stackkit backup restore abandon <restore-operation-id> --owner-approve --json` signs terminal abandonment of an exact pending or staged restore journal without invoking Docker/Kopia or changing repository data or live volumes. It is idempotent and requires a new operation ID for any later restore.
- `stackkit backup restore activate sha256:<restore-result-id> --owner-approve [--workload REF] [--operation-id ID] [--json]` creates the mandatory safety snapshot, activates the exact Plan-owned volume set, restarts the runtime, and verifies Owner binding and services. Photos that are missing on the server afterwards come back from the separate copy of the library.
- `stackkit backup restore recover <activation-operation-id> --owner-approve --rollback [--json]` resumes the signed activation journal. Before commit it rolls back and verifies the prior runtime; after commit it preserves activated data and finishes cleanup and application evidence. A completed retry returns the original signed result.
- `stackkit backup emergency-export --recipient age1PUBLIC_RECIPIENT --source config=/opt/stacks --source documents=/srv/documents --target /backup/emergency-export --json` writes an encrypted portable archive, checksummed manifest, and restore runbook. The target must not exist. Use `--large-media-mode manifest-only|include|exclude` for explicitly selected `large-media` sources.
- `stackkit backup emergency-restore --archive /backup/emergency-export/stackkit-emergency.tar.gz.age --identity-file /recovery/private/age-key.txt --target /recovery/staged --json` verifies the entire encrypted archive and publishes a new private staging directory. The identity file must have owner-only permissions. `--max-bytes` bounds decompressed input, including metadata (default 512 GiB).

Fleet enrollment and controller operations are outside the public CLI contract.
The governed Kopia lifecycle has no native `--repo`, `--container`, source,
exclusion, password, raw-snapshot, or restore-target overrides. The separate
portable archive commands require explicit local sources and a new target;
they cannot mutate a Kopia repository or activate restored services. See
[Backup resilience](BACKUP-RESILIENCE.md) for their coverage and consistency
limits. Homelab may dispatch this exact
published CLI and consume its versioned result; it does not replace local
authority. kombify Cloud identity sync is an optional, user-approved
convenience for the local PocketID/TinyAuth identity plane and is never required
to authorize or execute a restore.

### `stackkit validate [file]`

Validates `stack-spec.yaml` by default. It also validates CUE and generated OpenTofu output when those files are present.

### `stackkit address plan` and `stackkit address bind`

`address plan` reports the public routes from the CUE-validated StackSpec.
`address bind --prefix my-home --output bound-spec.json` writes a validated
candidate beneath the working directory through the shared StackSpec intent
writer. Replacing an existing different StackSpec requires
`--expected-spec-hash sha256:<current-cue-normalized-spec-hash>`; retrying the
same intent is idempotent. An active lifecycle mutation blocks the write.
`--prefix` gives hosts `<prefix>-<service>.<domain>`. `--zone <label>` instead
serves the stack from the install zone `<label>.<domain>`: the zone becomes the
stack's domain and hosts are `<service>.<label>.<domain>`, so Cloud identity
and TinyAuth derive their URLs and cookie scope from the zone exactly as for an
own domain. Pass exactly one of the two.

### `stackkit network`

Carry a standalone server from one network to another (new DHCP address,
possibly WiFi only). The server recovers by itself; the owner only stages the
destination WiFi beforehand. See [network-move.md](network-move.md).

- `network status [--json]` compares the current site address with the address
  recorded in the LAN resolver custody and in `.stackkit/inventory.yaml` and
  reports `in-place`, `moved` or `unknown`. It always exits 0.
- `network rebind [--yes] [--no-apply] [--json]` re-issues the owner-signed
  LAN resolver record for the new address (the previous bundle is kept under
  `.stackkit/custody/backups`), then runs `generate` and `apply`. It is a no-op
  when the server did not move. `--auto` is the unattended mode used by the
  watcher: it waits until the new address has stayed for three minutes and does
  nothing while the stack is stopped.
- `network wifi add|list|remove` stages destination WiFi through
  NetworkManager (keyfile) or netplan (`/etc/netplan/90-kombify-wifi.yaml`).
  Pass the passphrase with `--password-stdin`; it is never printed.
- `network watch enable|disable|status` manages the systemd timer
  `kombify-stackkit-network-watch.timer`. `stackkit apply` enables it on
  systemd hosts when run as root; opt out with `STACKKIT_NETWORK_WATCH=off`.

### `stackkit relocate plan` and `stackkit relocate check`

Prepare moving Coolify projects, applications and databases with their data to
another server's Coolify. Each command acts only on the server it runs on and
changes nothing: no file is written there, no container is paused, no port is
opened. Homelab carries the plan between the servers.

- `relocate plan --project shop [-o plan.json]` runs on the source and writes
  the relocation plan: resources, volumes, host paths, images, database dumps
  and sizes. Select with `--project`, `--domain`, `--uuid`, `--all` or
  `--full`; databases the selection depends on are added unless `--no-deps`.
  The plan carries no credentials (database container environments and
  builder definitions are dropped).
- `relocate check --plan plan.json` runs on the destination and lists
  blockers (different Coolify version, missing disk space, host dependencies, a
  non-empty Coolify for `--full`) and warnings (existing resources, domains
  already served, a different CPU architecture). It exits non-zero while any
  blocker remains; `--plan -` reads stdin.

Both run the pinned kombify fork of coolify-mirror (`third_party/coolify-mirror`,
see its `KOMBIFY-FORK.md`), which every Linux release archive ships and
`install.sh` places in `../lib/stackkit/` beside `stackkit`. They also find it
at `/usr/local/lib/stackkit/coolify-mirror`, `$STACKKIT_COOLIFY_MIRROR`,
`--engine` or `PATH`, and refuse any other build.
`--platform` accepts `coolify` only.

### `stackkit relocate send` and `stackkit relocate receive`

Move the planned workloads with their data. Both servers must hold the same
Wallet item for this move (at least 16 bytes, named by `--tenant-ref` and
`--secret-ref`),
delivered by Homelab through Wallet host delivery (`stackkit host delivery
recipient`, then `stackkit wallet-item import`). StackKits derives the archive
key and the share secret from it; neither appears in a command line, log,
plan or file. Both commands change the server and need `--owner-approve`.

- `relocate send --project shop --owner-approve` runs on the source: it backs
  up the selection into `/data/coolify-mirror/backups/kombify-relocate`
  (`-o`), encrypted with the derived key, and shares that archive once on
  port 8123 (`--port`, `--host`, `--open-firewall`, `--ttl 2h`). It returns
  after the destination downloaded it completely. `--file` shares an existing
  archive made the same way. While a drain is active, the backup restores
  the drained resources as running on the destination.
- `relocate receive --from SOURCE[:PORT] --owner-approve` runs on the
  destination while the source shares: it downloads, verifies and restores.
  `--on-conflict copy|skip` (default `copy`), `--no-start` and
  `--set-domain OLD=NEW` (repeatable) pass through to the restore.
  `--wait 10m` waits for the source's share to come up first, so Homelab
  can start send and receive together. A restore needs the share to be up: it
  downloads the archive the source shares now, never an earlier move's.

A missing item, a missing `--owner-approve` or a source that is not sharing fails closed.

### `stackkit relocate drain`

Stop the writers on the source before the final send, so no write is lost.
`relocate drain --plan plan.json --owner-approve` runs on the source with the
plan made there: it stops the plan's applications and services through Coolify
(containers and images stay, nothing is deleted) and keeps the databases
running, so `relocate send` dumps them consistently. The drain record (resources
and the services that ran) stays in `.stackkit/relocation/coolify-drain.json`
until the move ends; a second drain is refused while it exists.
`relocate drain --undo --owner-approve` starts exactly the drained resources
again, waits until they run and their domains answer, and removes the record:
the rollback when the destination does not take over.

Every relocate command takes `--json`: stdout then carries one
`stackkit.command-result/v1` document (the plan, the check with
`status: failed` while blocked, the drain or undrain record, or the send and
receive outcome) and engine progress goes to stderr. Homelab dispatches the
commands this way.

A move with cutover: `plan` (source), `check` (destination), `drain`
(source), `send` (source) with `receive` (destination), then Homelab points
the domains at the destination. The source stays drained; `drain --undo`
rolls back.

### `stackkit migrate [v1-spec-file]`

Reads v1 only through the one-minor migration adapter. A projection-only run is
diagnostic and cannot authorize generation. To produce executable intent, pass a
complete explicit v2 draft with an explicit target kit:

```bash
stackkit migrate legacy.yaml \
  --target-kit basement-kit \
  --complete-with explicit-v2.yaml \
  --spec-output stack-spec.v2.json \
  --output .stackkit/migration-result.json
```

`--inventory inventory.yaml` supplies the observed Inventory the completion
resolves against. A Kit whose plan binds node facts, such as the node-site
address of the Basement LAN listener, cannot resolve without it, and the
completion fails closed instead of inventing them. It requires `--complete-with`.

`--spec-output` always writes deterministic canonical JSON, regardless of the
report `--format`. The adapter owns `source.kind: migrated-v1` and its report
hash; callers must not pre-author migration lineage. The canonical spec output
must be a new file, including when `--force` is supplied. `--force` can replace
an existing migration report only when its API version and kind identify it as
a migration result. It cannot replace an existing StackSpec or arbitrary file.
File-producing runs hold the shared lifecycle lock. The self-contained audit
report is committed first; the canonical spec is installed only after report
publication succeeds.
Report and spec paths must differ, remain beneath the working directory, and
cannot both be stdout aliases. The legacy input remains unchanged.

Native builds reject raw v1 operational commands and have no v1 generator; after migration, retry the native workflow with `--spec <stack-spec.v2.json>`. For pre-change v2 StackSpecs with Marketplace (Coolify or Runtipi) or Dokploy initial access policies carrying privilege `user`, run `stackkit migrate stack-spec.yaml --admin-console-policies --in-place` to move those policies to `admin`.

### `stackkit reach`

Remote reach of a home server's Basement core (root; `IDENTITY-STACKKITS.md` "Remote reach and LAN names"). Remote reach is the default; only a homelab in the explicitly chosen local-only mode (`lab.home`) has none until the Owner switches it with `stackkit user owner migrate-domain --to kombify.me --owner-approve --quiesce-runtime`. `--to <domain>` gives it an own domain, which works at home until the Owner connects a Cloudflare tunnel of their own (`reach enable` below). The command checks that the homelab can run at the new address before it changes anything, registers the homelab at kombify Me when needed (one confirmation mail), changes the address, generates, applies and starts the connector. `--to lab.home` stops the connector, has Me remove the tunnel and makes the homelab home-only again; the kombify.me address stays reserved until `reach registration remove`. The homelab's sign-in address does not change, so passkeys, members and the recovery set stay valid in both directions. When moving to a new public address, a browser holds its device key for one address: open the new address once in each browser while it is at home, connect it there and sign in. When returning to `lab.home`, browsers that already used the home address keep working with the same passkey, and only browsers that have not used it yet need to open it once at home. Repeating the command finishes a change that was cut off; `migrate-domain --abort --owner-approve` takes it back, without needing a running container, and starts the homelab at its address from before.

- `reach registration enroll [--email <email>] [--name <name>] [--wait] [--non-interactive] [--json]` starts or resumes self-hosted kombify Me enrollment with Ed25519 proof of possession (`POST /auth/challenge` -> signed `POST /auth/register`, no kombify account required), stores the Ed25519 enrollment key `0600` in Owner custody, polls `GET /auth/me` until `enrollment.status` is `active` (refreshing the verification mail on interactive resume, or automatically starting a fresh enrollment on 401/410/expired/revoked), allocates `<base>.kombify.me`, and prints the verified install domain. `reach registration remove` revokes the key-bound enrollment at kombify Me (`DELETE /auth/enrollments/{id}`) before deleting both the registration and its Ed25519 enrollment key from Owner custody (`--local-only` skips remote revocation).
- `reach registration request --email <email>` prints the signed proof of this workspace's enrollment key without sending it to kombify Me's registration. A signed-in kombify client confirms it under the person's account; `reach registration enroll --enrollment-id <id> --email <email> --name <name>` then fetches the address and key with the same enrollment key, and `reach registration remove --enrollment-id <id>` releases it again. The enrollment key is a file of its own beside the one of the way by mail, so neither way touches the other's. Homelab uses this for a server that is set up from kombify Cloud.
- `reach registration defaults [--field address-parent|sign-in-parent|me-api] [--json]` prints the compiled managed address parent, managed sign-in parent, and kombify Me API base from the foundation authority.
- `reach registration set --base <base> --key-file <file>` stages an existing kombify Me registration key in Owner custody; `reach registration domain` verifies a saved registration; `reach registration remove` revokes and deletes it.
- `reach enable --kombify-me | --wallet-item <tenant>/<item> | --owner-token-file <file>` runs the Cloudflare Tunnel connector on `stackkit-remote-connector`, which reaches only `http://stackkit-remote-listener.internal:8000`. It refuses to start unless that network holds only the remote router, this connector and, on an own domain, the door of the sign-in connector, and the Home firewall isolates its bridge. With `--kombify-me` Me's tunnel must lead exactly to the remote listener, and the token arrives sealed to this node. It also claims the homelab's `kombifyid.com` sign-in name at Me with a proof by the Owner key, so that signing in works from outside.
- On a homelab at its own domain `reach enable --owner-token-file <file>` (or `--wallet-item`) makes it usable from outside like one at a kombify.me address. Your tunnel carries the applications, and a second connector leads only the sign-in name `h<...>.kombifyid.com` here through kombify Me's tunnel. The file holds the tunnel token or Cloudflare's whole install command (a plain file of at most 64 KiB, no link); delete it afterwards. The command registers the homelab with kombify Me when needed (one confirmation mail, no account), opens the applications away from home by the same rules, generates and applies, and prints the two entries your Cloudflare account needs once: a published application `*.<domain>` to `http://stackkit-remote-listener.internal:8000` and a proxied `CNAME` `*` to `<tunnel ID>.cfargotunnel.com`. A domain below your zone (`home.example.com`) also needs a paid Cloudflare certificate for `*.home.example.com`.
- `reach enable` without a source starts whatever part of the way in is missing, with the tunnel that is connected already, and leaves what works alone. On a homelab whose own tunnel was connected by an earlier release it adds the sign-in and opens the applications; until then nothing changes there.
- `reach status [--json]` shows the connector and Me's Cloudflare read-back, and on an own domain whether the applications' part and the sign-in part work (`parts`); `reach disable` deletes the tokens, stops every connector and has Me remove its tunnel and DNS records. It works with damaged records too, ends a `reach enable` that is running, and fails naming what is left when a container did not stop or Me did not answer; repeat it then. `reach status` says "NOT closed" (`closed`, `left`) while anything is still there; a node that holds the LAN certificate then publishes its LAN address again. It stays off when the install command runs again; `reach status --json` reports that decision as `switchedOff`.
- In a Modern Homelab at a `<base>.kombify.me` address, `stackkit apply` on the home server publishes one DNS-only A record per application of the Cloud server at Me, with that server's public IPv4 address, so these names do not go through the home's tunnel. The LAN resolver of the home gives the same answer. The Cloud server gets its own certificates; its address is public in DNS. An Apply on the home server fails when a new set of names cannot be published, because the Cloud server could not get certificates for them.
- `reach lan-certificate issue --issuer zerossl|gts --eab-kid <kid> --eab-hmac-file <file>` first publishes the node's private site address for `lan.<base>.kombify.me` at Me (DNS-only, read back before anything is ordered; never a public address), then obtains the certificate through Me's DNS-01 responder, with the key generated and kept on the node. `status` shows it; `remove` deletes it and has Me remove the LAN address. The identity signer renews it and republishes the address, which Me removes with every tunnel teardown and with the base; a refused or unpublished address stops issuance and renewal before anything is ordered.

### `stackkit connect`

Binds a server that already runs StackKits to your kombify account. In Cloud,
choose **Homelab → Connect server**, then copy and run the complete command:

```sh
sudo stackkit connect --server https://homelab.kombify.io
```

Copy the one-time pairing from setup and paste it at **Pairing (hidden):**, then
press Enter. It is not echoed, written to a file or entered in shell history.
Setup shows expiry and **Get a new pairing**. Automation can use a root-owned
mode-0600 `--token-file`; `KOMBI_TOKEN` is also supported. Never put the pairing
in an argument. Origin precedence is `--server`, `KOMBI_SERVER`, then
`https://homelab.kombify.io`; copy the actual command from self-hosted setup.
Private LAN uses that setup’s pinned installer instead.

The command fetches `/install.sh` over HTTPS (loopback HTTP is allowed, redirects
are refused), installs and enrolls kombify Guard, and reports the binding.
Only the origin, pairing and service switch reach the installer; other caller
`KOMBI_*` and `HOMELAB_*` variables are removed. An already bound server reports
its binding and changes nothing. A free account can connect, show state and
bring a home that is already installed under management; some of the changes
kombify operates for you need a paid plan.


### `stackkit vpn`

The Owner's console of the optional VPN add-on at the Authority (root; `addons/vpn/README.md`). It is never a default: nothing VPN-related runs until `vpn enable`.

- `vpn enable --tool wireguard --endpoint <host:port>`, `--tool headscale --endpoint <host:port>`, `--tool tailscale --tailnet <name> --oauth-client-file <file>` or `--tool pangolin --pangolin-endpoint <origin> --pangolin-api <url> --pangolin-org <id> --pangolin-site <n> --newt-id <id> --newt-secret-file <file> --api-key-file <file> [--ca-file <pem>]` starts the tool, registers the Authority as its node for the site address only and starts `stackkit-vpn.service` (the peer service on port 9444 and the reconciler). Secrets come from files and are never printed. A first enable that cannot reach its coordination path leaves the add-on off.
- Enrolled devices receive their peer from the peer service with their device credential right after enrollment and confirm it with a probe through the VPN; revoking a device, undoing its enrollment or removing its person removes the peer within seconds.
- `vpn status` shows the tool, the peer ledger and the tool's live device nodes; `vpn reconcile` applies the device registry once; `vpn disable` removes every peer, the tool's runtime and the service.
- `device overlay bind|render|up` remains the WireGuard tool's low-level console and fails closed unless the add-on is on with WireGuard.

### `stackkit break-glass`

Owner recovery at the Authority (guide: `OWNER-RECOVERY.md`, contract: `IDENTITY-STACKKITS.md` "Recovery Boundary"):

- `break-glass setup --owner-approve [--rotate] [--target <dir>] [--backup-target|--backup-target-if-bound] [--json]` creates the recovery key and recovery code, prints both once, writes the first recovery set and opens it with the key. At a terminal it asks you to type back one group of the code.
- `break-glass setup --seal-to <public-key> --attempt-id <id> --owner-approve [--json]` returns key and code only encrypted to the P-256 public key of the Owner's browser. Each attempt ID works once. It replaces a recovery that was never confirmed, not a confirmed one.
- `break-glass acknowledge --owner-approve [--setup-id <id>] [--confirmation-file <file>] [--json]` records that the Owner stored both offline. A sealed setup needs its setup ID and the confirmation from the opened envelope, read from the file or with `-` from standard input. Recovery is ready only after that. On a server with an attached off-site store that the owner's recovery key opens, it also seals the key of the copies to the new recovery key; when the store cannot be reached, it warns that the former recovery key still opens them, and the next copy tries again.
- `break-glass resume [--json]` unpauses the identity runtime when a recovery command was killed while it was paused. Without such a leftover it does nothing.
- `break-glass write [--target <dir>] [--backup-target|--backup-target-if-bound] [--json]` writes a new recovery set and reads it back.
- `break-glass restore --from <set> --owner-approve [--key-file <file>] [--nothing-removed-since]` restores a set onto a replacement Authority before `generate` and `apply`. Without `--nothing-removed-since` every device enrolls again and every person but the Owner stays suspended until `user activate <username> --owner-approve`.
- `break-glass redeem --owner-approve [--code-file <file>]` redeems the recovery code at the console for a 20-minute Owner passkey link.
- `break-glass code --owner-approve` replaces the recovery code; `break-glass cancel --owner-approve` cancels a pending Owner device recovery. `code` and `setup --rotate` are custody changes: they wait up to five minutes for the Owner's passkey step-up on an enrolled Owner device in the Hub (Owner approvals) and verify it before they act. The Hub shows the approval on the home network; a standalone Cloud home has none and shows it everywhere.
- `break-glass status`, `break-glass notices`, `break-glass list` and `break-glass show-bundle <node>` read state, notices and local sets.

Keys and codes are read from a file or standard input, never from an argument. Scheduled backups write a new recovery set after each snapshot.

### `stackkit setup identity`

`setup identity --owner-approve [--target <dir>] [--backup-target] [--wait 15m] [--json]` finishes the identity bootstrap of an applied Authority in order: the Owner passkey on the sign-in origin `stackkit init` recorded (it prints the activation link and waits; passkeys bind to the sign-in host), the Home trust, the recovery key and code shown once with the first recovery set, and the Owner's first device enrolled at home in the Hub (`https://base.<domain>/device/`). Steps that are done are skipped, so it can be rerun after an interruption. `stackkit init` refuses a reserved domain (for example `home.lan`) as sign-in origin; without `--domain`, Basement Kit defaults to remote access via kombify Me unless `--local-only` (`STACKKIT_LOCAL_ONLY=1`) is explicitly chosen for `lab.home`.

### `stackkit setup tailor`

`setup tailor <workload> --dry-run|--owner-approve [--json]` sets an applied application up for its household from facts the plan holds: the homelab's name, language, country, its Stack Identity (colours, logo, background) and the folders that exist. Jellyfin, Emby, Immich and Cloudreve have such settings; Immich and Cloudreve also receive example content while they are empty. Apply does the same by itself at the bootstrap level `tailored`, but leaves an application somebody already set up by hand alone; there only `--owner-approve` fills in what still has its default. `--dry-run` changes nothing, works at every level and shows the values at the terminal. The JSON receipt `stackkit.setup-tailoring/v1` names each setting and its state (`set`, `current`, `kept`, `no-source` or `planned`), never a value. What a person changed in the application stays. With `--json` a refusal carries one of the reasons `tailoring_unavailable`, `tailoring_level_required`, `tailoring_busy` or `tailoring_incomplete`; what the application answered is shown at the terminal only. Homelab dispatches both forms as `application.tailor.preview` and `application.tailor` of the [operations catalogue](data/advanced-operations/latest.json).

Every command whose Apply is followed by the application setup returns the same account under `data.lifecycle` (`stackkit.lifecycle-tiers/v1`): `apply`, `advanced change-set apply`, `drift reconcile`, `use-cases upgrade --apply`, `upgrade`, and `backup ensure` when it finishes the setup after an upgrade. Outside `apply` it leaves out the reasons in free text; `stackkit status` shows them on the server. The rules are in [ADR-0055](ADR/ADR-0055-declarative-app-module-v3-and-three-zone-lifecycle.md#5-setting-an-application-up-for-its-household-tailored).

### `stackkit host preflight`

Measures this host and compares it against the floor the selected kit declares,
using only read-only probes: architecture, kernel, virtualization, CPU count and
x86-64-v2 baseline, total/available/swap memory, cgroup version and memory
controller, container namespace availability, clock synchronization, one
`docker info` (server version, Compose plugin, storage driver, memory-limit
support, rootless mode, root directory), free space where Apply writes, and the
compiler-declared host listener bindings. The versioned baseline also reports
loaded services (including inactive units), socket activation intents, containers
(including stopped containers), and Docker volume names. Each scope identifies
its source and coverage; this is not a complete software or dependency catalog.

Apply uses the exact verified plan and local Node under its lifecycle lock,
retains `host-preflight.json` beside the rollout evidence, and rechecks bindings
before any executor runs. A diagnostic without a plan cannot claim port admission.

- `--policy strict|warn|skip` selects the admission policy (default `warn`,
  overridable through `STACKKIT_PREFLIGHT`).
- `--resolved-plan <path> --local-node <node-ref>` checks the exact compiler
  listeners in a CUE-verified plan. It never guesses host ports from URLs or
  container target ports.
- `--json` returns `stackkit.host-preflight/v1` inside
  `stackkit.command-result/v1`, with an additive
  `facts.baseline.schemaVersion: stackkit.host-baseline/v1`, revision, Node/plan
  identity, boot/network namespace, observation/expiry and per-scope coverage.

`skip` skips optional resource diagnostics; it cannot bypass collision checks
when a plan is supplied or Apply executes. Missing container/socket evidence,
permission errors and unsupported bindings refuse the dependent mutation.
TCP and UDP are separate. Wildcards include their overlapping bindings; IPv6
wildcard admission conservatively includes dual-stack occupancy. Existing
container publications are checked even without a userspace listener, and
stopped-container bindings and loaded systemd socket intents remain protected.
Ports alone do not identify applications or prove external reachability.

Keep existing DNS/web/SSH services running. Choose another Node or a binding
supported by the selected module, regenerate, and review the endpoints. No
random replacement port or automatic resolver reconfiguration is performed.
Bindings can change after the probe; a later executor failure remains a failure
and never authorizes killing the foreign listener. Unloaded unit files, other
network namespaces and external dependencies need their owning adapters and
remain outside the measured scope.

A fact that could not be observed is reported `unknown`, never `pass`. Exit `3`
means the host was refused.

### `stackkit host remediate`

Lists the fixes that answer this host's preflight findings, or carries one out.
Each fix names the check that justifies it, whether it can be undone, and
whether it needs root.

Without `--apply` nothing changes: the command measures the host and prints what
each fix would do.

- `--apply <id> --yes` carries out one named fix. Both flags are required: the
  id alone is a question, `--yes` is the answer.
- `--auto-reversible --yes` carries out every fix that may run unattended.
- `--json` returns `stackkit.host-remediation/v1` inside
  `stackkit.command-result/v1`.

After a fix runs, the check that justified it is measured again, so the result
states what actually changed rather than that something was attempted. A file a
fix replaces is kept beside it as `<name>.stackkit-backup`.

A fix qualifies for `--auto-reversible` only when it is undoable, needs no
reboot, and needs no credential. Everything else — a disabled kernel memory
cgroup controller, a registry mirror, `docker login`, a hypervisor CPU setting —
stays advice, because carrying it out is a decision that is not ours to make.

The installers run `--auto-reversible --yes` in unattended (`auto`) mode only.
Set `STACKKIT_REMEDIATE=0` to opt out. A fix that fails there never stops the
install: the finding it targets was a warning, and refusing to install because
an optional improvement did not take is the failure this admission exists to
remove.

### `stackkit host security`

Continuous, versioned evidence of the host security baseline, and a repair that
never cuts the management path. It works on its own (Standard Mode, no account)
and is what Homelab runs through the pinned CLI (`--mode advanced`). The
baseline itself is described in [SECURITY.md](SECURITY.md#host-security-baseline).

- `host security verify [--json] [--mode standard|advanced] [--site-kind home|cloud] [--freshness 15m] [--exceptions <file>] [--resolved-plan <plan> --local-node <node>] [--declared-port tcp/443] [--management-source <cidr>] [--fail-on-drift [--drift-scope all|enforced]] [--no-record]`
  observes every control and changes nothing except that it creates the empty
  runtime folder of sshd (`/run/sshd`) if it is missing. Each control reports
  `state` (`compliant`, `drifted`, `unknown`, `exception`), `expected`,
  `observed`, `observed_at` and `remediation.capability`. The controls are
  `firewall.default_inbound`, `ssh.password_authentication`, `ssh.root_login`,
  `ssh.port` (from `sshd -T`), `bruteforce.fail2ban`,
  `updates.unattended_upgrades` (enabled and last run), `updates.pending_security`,
  `updates.reboot_required`, `kernel.sysctl`, `exposure.listeners` (socket
  listeners beyond loopback against the declared services),
  `exposure.published_ports` (container-published ports beyond loopback; an
  undeclared one is `drifted` with `reason_code` `exposed_published_port`,
  because the input firewall does not filter Docker-published ports) and, where
  discoverable,
  `tls.certificate_expiry` (step-ca custody, Traefik ACME). Once SSH access was
  delivered (`host ssh apply`), `ssh.user_ca_trust` and `ssh.host_certificate`
  judge the installed CA trust and host certificate against the recorded
  delivery (`--host-name` names what the host certificate must carry), and
  `ssh.observe_isolation` and `ssh.operate_fence` prove the agent logins it
  granted. The envelope carries
  `kit`, `mode`, `site_kind`, `baseline_version`, `observed_at`, `expires_at`
  (the `--freshness` budget) and `overall`. `unknown` never counts as compliant,
  and a control that cannot be observed (no root, a missing tool) is `unknown`
  with its reason rather than a failure. Declared services come from
  `--resolved-plan` and `--declared-port`; a plan listener bound to loopback
  declares nothing beyond loopback. Without either, undeclared listeners
  are `unknown`, not compliant. The evidence is also written to
  `.stackkit/host-security-evidence.json`. `--fail-on-drift` exits `5` for
  `drifted` and `6` for `unknown`; without it a verification that produced
  evidence exits `0`. `--drift-scope enforced` narrows what decides that exit
  code to the controls the baseline itself enforces (`firewall.default_inbound`,
  `ssh.password_authentication`, `ssh.root_login`, `ssh.port`,
  `bruteforce.fail2ban`, `updates.unattended_upgrades`, `kernel.sysctl`);
  the other controls (patch lag, pending reboot, exposure, certificate expiry)
  are continuous evidence that no apply or repair can make true, so they are
  still observed and reported in the evidence but do not fail the exit code.
  The default is `all`. The Advanced host pre-step runs `--fail-on-drift
  --drift-scope enforced`.
- `host security status [--json] [--fail-on-drift [--drift-scope all|enforced]]` reads the stored evidence and judges it now:
  evidence past `expires_at` is `unknown`.
- `host security confirm-access --approval sha256:<digest> [--json]`
  confirms, before the first home setup of a server that already runs the
  owner's applications, that the owner can sign in without kombify. Run it with
  sudo in an ssh session opened with the owner's own key. It records the proven
  login on this server and changes nothing else; see
  [Security](SECURITY.md#host-security-baseline).
- `host security repair [--apply] [--control <id>]... [--management-source <cidr>]...`
  plans by default and changes the host only with `--apply`, except that it
  creates the empty runtime folder of sshd (`/run/sshd`) if it is missing. It restores the
  named or drifted controls that can be restored automatically, records each
  control before and after, and is idempotent. It refuses, before making the
  change, a firewall that would cut an ssh session in use or a
  `--management-source` on any sshd port, and disabling password logins (root's
  included) until the account in use has proven a key login of its own on this
  server (the step is `blocked` with `reason_code` `no_authorized_key`, password
  logins stay on and the remaining controls are still repaired; see
  [Security](SECURITY.md#host-security-baseline)); a new sshd or firewall configuration that does
  not validate or take effect is rolled back to the previous one. fail2ban
  ignores the management path. A control that cannot be observed, or that has an
  approved exception, is not touched. A Cloud site's firewall and root login are
  restored by `stackkit apply`. Refusals exit `3`.

Exceptions come from an owner-controlled file
(`/etc/stackkit/host-security/exceptions.json`, `stackkit.host-security-exceptions/v1`,
ignored when group- or world-writable): each needs `control`, `owner`, `reason`
and an `expires_at`, and an expired one stops applying. `--json` returns
`stackkit.host-security-evidence/v1` or `stackkit.host-security-repair/v1` inside
`stackkit.command-result/v1` (`schemas/stackkit-host-security-evidence-v1.schema.json`,
`schemas/stackkit-host-security-repair-v1.schema.json`).

### `stackkit host migrate-browser-ca`

An established Basement installation with a legacy Ed25519 root or issuer needs
an explicit transition to the current browser-capable P256 policy. Run on
that installed node under its retained Owner authority:

```bash
stackkit host migrate-browser-ca --owner-approve --spec stackkit.json
stackkit gen --spec stackkit.json --output deploy
stackkit apply --spec stackkit.json --resolved-plan deploy/.stackkit/resolved-plan.json
stackkit host migrate-browser-ca --owner-approve --complete --spec stackkit.json
stackkit verify client-trust --export --spec stackkit.json --json
```

The transition preserves the Owner signing key and identity, PocketID
binding, runtime secrets, ingress leaf keys, addresses and volumes. An already
current root and its existing client approvals are retained. A legacy issuer
key changes to P256; its existing password remains in custody. Native Apply
reloads step-ca, renews the existing single-DNS ingress certificates through
the Owner-authorized provisioner with their retained keys, and reloads the
router. A root-only change replaces the stored intermediate chain. The ACME
account remains in custody. A private Owner-signed journal admits only
the exact old and new generations and allows an interrupted staging command
to resume. `--complete` requires the current signed native Apply and ordinary
TLS readback from step-ca before retiring that journal.

When the root changes, every client must approve it through the existing client-trust
handoff. Exporting the profile does not install trust, grant a service session
or verify browser SSO. New P256 installations need no migration. A successful
command emits the public fingerprints and activation state as structured JSON.

### `stackkit host delivery`, `stackkit host ssh` and `stackkit wallet-item`

Sealed host delivery brings backup targets, Wallet items and SSH access to this
node (`pkg/hostdelivery`; see [SECURITY.md](SECURITY.md#sealed-host-delivery)).
Every envelope is read on stdin, opened and recorded as consumed under the
lifecycle lock; results carry references, versions and paths, never a value.
A delivery for another tenant, Site, node, generation or operation, an expired
or oversized one, a replay, a Wallet or SSH delivery not signed by the
pinned authority, and, once an authority is pinned, any unsigned delivery
(backup targets included) are all refused.

- `host delivery recipient --challenge <value> [--authority-key <base64> --authority-key-id <id>] [--rotate] --owner-approve`
  prints the recipient statement (Site, this server's node reference,
  generation, fingerprint, pinned authority),
  signed by the local Owner key. `--authority-key` pins the delivering
  authority for the current generation and is refused when another key is
  pinned. `--rotate` re-enrolls under the next generation; the previous key
  opens only deliveries issued before the rotation, for at most 15 minutes,
  signed by its own pinned authority or, when it had none, by the current
  one; rotation ends a detach.
- `host delivery status` lists the generation, retired generations still
  openable, the pinned authority, the detach state and every delivered secret
  by reference, version and rotation mark.
- `host delivery detach --owner-approve` stops every delivery until the next
  `--rotate`, destroys retired keys and returns the delivered references to
  rotate upstream.
- `wallet-item import --tenant-ref <tenant> --owner-approve < envelope.json`
  stores a `wallet-item-import` or `wallet-item-rotate` delivery encrypted under
  the local custody key. Versions are immutable; a rotation removes every older
  version. `wallet-item status` lists tenant, item reference, versions and
  rotation mark only. `--me-registration-item <ref>` stores the delivery as this
  home's kombify Me registration instead.
- `wallet-item remove --tenant-ref <tenant> --owner-approve < envelope.json`
  opens a signed `wallet-item-remove` delivery (plaintext `{}`) and deletes
  every version of the item it names from local custody; an item not held is
  removed as nothing. The delivered registry keeps the reference, so a later
  detach still names it for rotation. Remove before `host delivery detach`: a
  detached node opens no delivery.
- `host ssh apply --tenant-ref <tenant> [--host-name <name>]... --owner-approve < envelope.json`
  applies `ssh-ca-trust`, `ssh-ca-revoke` or `ssh-host-certificate` to sshd
  (`TrustedUserCAKeys`, one `AuthorizedPrincipalsFile` per local user, or
  `HostCertificate` beside the matching host key), and the two agent logins
  `stackkit-observe` and `stackkit-operate` when the delivery names them (one
  that cannot be proven is withheld and named in `observeFailure` or
  `operateFailure`, one that is installed and proven is listed in
  `agentLogins`), reloads sshd only after
  `sshd -t` and rolls a failed change back. Revocations take effect first and
  are never undone: they empty the CA keys first, and whatever cannot be removed
  after that is reported in `cleanupPending` for `host security repair`. Run as
  root.

`backup target recipient` and `backup target import --sealed` use the same
recipient and ledger.

### `stackkit host updates` and `stackkit host reboot`

Operating-system maintenance for one Debian or Ubuntu node with apt and
systemd. Homelab dispatches these commands to its agent; an owner can run
them directly. Other package managers are refused with
`unsupported_package_manager`.

- `host updates plan [--json]` refreshes the package index (`apt-get update`
  with a lock timeout and bounded retries), simulates a plain `apt-get upgrade`
  and reports the pending packages (`name`, `from`, `to`, `security`), the held
  packages, the packages apt keeps back, `reboot_likely` (kernel, C library or
  systemd), `dpkg --audit` problems and `plan_digest`. The whole command is
  bounded to 3 minutes.
- `host updates apply --plan-digest <sha256:…> --yes [--json]` simulates again
  and refuses with `plan_stale` when the digest differs. It installs exactly
  the planned `name=version` pairs non-interactively, keeping existing
  configuration files, inside the transient unit `kombify-host-update-*`. A CLI
  or agent timeout stops only the 20-minute wait, never dpkg. The result
  records each package's version before and after and whether
  `/var/run/reboot-required` exists.
- `host reboot --yes [--delay 30s] [--json]` (delay at most 5 minutes)
  schedules the reboot through a systemd timer and returns immediately with
  `scheduled`, `boot_id_before` and `scheduled_at`. A different boot ID
  afterwards proves the node rebooted. The timer does not run a bare
  `systemctl reboot`: it runs this binary's reboot guard, which checks the
  node again, waits up to 15 minutes for package operations and host updates
  to finish, and requests the reboot while holding the host maintenance and
  dpkg locks, so no apt or dpkg run can start before the shutdown. A node
  that stays busy, or now runs the control plane, is not rebooted.
- Apply refuses while a reboot is scheduled. Apply, reboot scheduling and the
  reboot guard serialize on `/run/kombify-host-maintenance.lock`.

The container runtime (`docker.io`, `docker-ce*`, `containerd*`, `runc`) is
held: the plan lists it under `held` and apply never installs it, because
upgrading it restarts every workload; apply pins every installed held package
to its installed version. The hold binds this CLI only; unattended-upgrades is
governed by the StackKit base policy. Apply never removes packages, never runs
autoremove and never reboots.

Refusals exit `3` and change nothing: `unsupported_os`,
`unsupported_package_manager`, `plan_stale`, `package_manager_busy` (apt or dpkg
holds its lock past the wait, or a host update is running),
`control_plane_host` (`homelab.service` is running or restarting, a
`homelab serve` process runs, or a container of the Homelab image or
Compose service runs; a `homelab agent` worker does not count), `dpkg_broken`, and `unattended_reboot_unsupported`
(`/etc/crypttab` volumes whose key field is empty, `none` or `-`, or no apt).
Reboot fails closed with `host_probe_failed` when it cannot rule out the
control plane, for example when the Docker daemon does not answer.
Apply exits `4` when it stopped waiting while its unit keeps running. `--json`
returns `stackkit.host-maintenance/v1` inside `stackkit.command-result/v1`
(`schemas/stackkit-host-maintenance-v1.schema.json`); `--progress-jsonl` emits
the `host.updates.*` and `host.reboot.schedule` phases.

### `stackkit compat`

Resolves the current operating system and architecture against the published OS
compatibility evidence, then runs non-destructive diagnostics for local
container-host prerequisites such as namespaces, storage, bridge networking,
iptables, and cgroups. Host diagnostics do not certify or recommend a server
provider. StackKits does not publish provider pricing or provider-specific
server configuration.

### `stackkit agent`

Read-only helpers for Coding Agents and Assistants. These commands do not create rollout logs or mutate deployment state.

Subcommands:

- `agent install-plan` prints a non-interactive Basement Kit rollout plan. Use `--json` for machine-readable output.
- `agent self-check` prints local binary, server, and MCP gate checks. Use `--json` for machine-readable output.
- `agent prompt <scenario>` prints copy-ready prompts. Use `--list` to see scenarios.
- `agent mcp-config` prints one `stackkit` MCP client connection for `generic`, `codex`, or `claude`.

Examples:

```bash
stackkit agent install-plan --json
stackkit agent prompt basekit-autonomous-rollout
stackkit agent mcp-config --client codex
```

`stackkit-server` also mounts the native local MCP connector at `POST /mcp` and publishes local discovery at `GET /openmcp.json`. `stackkit-mcp` is the local stdio or loopback adapter for the same user-facing `stackkit` MCP connection and uses the same registration. Both runtime forms support `docs`, `local`, `server`, and optional `actions` modes. Write tools stay disabled unless `STACKKIT_MCP_ALLOW_WRITE=true` or `stackkit-server --mcp-allow-write` is set. MCP HTTP auth uses `STACKKIT_MCP_TOKEN` or `stackkit-server --mcp-token`. Non-loopback MCP access is a protected day-2 target posture, not the default first-install path.

The write-capable MCP tools execute the native, identity-bound CLI operations
individually. There is no combined MCP rollout macro or MCP update action.
Homelab may sequence the same published commands through versioned JSON and
JSONL contracts, but it does not gain a second lifecycle implementation.

### `stackkit kit`

Subcommands:

- `kit list`
- `kit upgrade` (deprecated alias for top-level `stackkit upgrade`)
- `kit verify` (deprecated alias for top-level `stackkit verify`)

The public commands resolve and verify signed GitHub release indexes without an
account. Import, export, and roundtrip are Publisher-only Git/CUE artifact
operations. The former Administration-backed history and unlock operations are
retired.

`stackkit upgrade` is the canonical public command for a verified whole-Kit
release. It does not independently upgrade one tool or module.
Fresh attempts use the embedded CUE `upgradePolicy.support` before public
release resolution. Basement and Cloud are preview; Modern is unsupported,
including dry-run. A preview policy requires Owner approval: a fresh upgrade
without `--dry-run` runs only with `--owner-approve` and otherwise stops with
`upgrade_owner_approval_required` before anything changes. The result's
`upgradePolicy` names the required Kopia snapshot and executor-state rollback
anchors. Explicit recovery of an already-authorized operation uses
its signed lifecycle journal and checkpoint instead of fresh-upgrade admission.

### `stackkit-publisher module` (Publisher-only)

Subcommands:

- `module release`
- `module verify-version-bumps`

These commands exist only in `stackkit-publisher`. Use them for module contract
artifact materialization and the offline merge-base guard that requires a
strictly higher SemVer whenever a canonical module contract changes.
`verify-version-bumps` accepts exactly one of
`--baseline-ref` or `--baseline-tree`; new modules are allowed, but every
declared module version must be valid SemVer.
Neither command needs an Administration endpoint or credential.

### `stackkit registry`

Subcommands:

- `registry info`
- `registry bake-from-cue`

The public commands read or deterministically reproduce the embedded
CUE-derived snapshot. Publisher-only `registry verify-parity` compares its
Kit-definition hashes with the Git-owned product definitions. The former
hosted `snapshot` and metadata-callback operations are retired, and so is
`registry emit-mintlify`: the snapshot carries no tool content, and application
pages are maintained in the docs site.

### `stackkit logs`

Subcommands:

- `logs list [--json]`
- `logs get <run-id> [--json] [--cursor CURSOR] [--max-events N] [--max-bytes N]`
- `logs latest [--json] [--cursor CURSOR] [--max-events N] [--max-bytes N]`
- `logs [run-id] [--jsonl]` (compatibility display/raw JSONL form)

Structured deploy logs live under `.stackkit/logs` unless configured otherwise.
`--json` returns `stackkit.log-list/v1` or `stackkit.log-run/v1` inside the
command-result envelope, including content-addressed local evidence links.
Run IDs are exact basenames returned by `logs list`; traversal and unknown IDs
fail with `stackkit.actionable-error/v1` guidance. Current runs use a UTC
nanosecond timestamp plus a cryptographic nonce and exclusive file creation;
legacy timestamp-only IDs remain readable. JSON reads stream bounded pages
(default 200 events/256 KiB, hard maximum 2000 events/1 MiB). Every page
returns `cursor`, optional `next_cursor`, and `truncated`; a cursor is bound to
the exact run ID and complete file digest, so appended or replaced evidence
must be restarted without the stale cursor. Secret-shaped keys and inline
credentials are redacted before write and again during structured reads.

### `stackkit support export`

`stackkit support export [run-id] --output <new-file.json>` creates one local
`stackkit.support-bundle/v1` artifact from the matching structured log and the
available `.stackkit/runs/<run-id>/` metadata, events, and summary receipts.
When the run ID is omitted, the newest local log or receipt run is selected.
JSONL sources retain the newest complete records within a 1 MiB budget and are
defensively redacted through the same boundary used by structured log reads.
Incomplete records and earlier truncated records are represented only by safe
reason-coded notices. An oversized or malformed individual JSON receipt is
likewise omitted with a notice while the remaining evidence is still exported.
Diagnostic messages, phases, statuses, and failure classes remain available
for troubleshooting.

The command only reads local evidence and writes the requested file; it does
not enable telemetry or send the bundle. The output parent must be an existing
plain directory. Symlink and junction parents are rejected, the new file is
created with owner-only custody, and an existing destination is never replaced.

`--json` on Apply, Status, and Verify reserves stdout for exactly one versioned
JSON value. Early failures and authorization denials retain a non-zero exit and
emit `stackkit.command-result/v1` with `stackkit.actionable-error/v1`; human
banner/status text is suppressed. `--progress-jsonl -` cannot share stdout with
these single-document modes.

Some commands still print their result when they end with an error: Apply once
the runtime has converged, `retry-appsetup` when an application stays degraded,
and `break-glass setup` and `setup identity` when a later step failed. Then
`status` is `failed`, the exit code is not zero, and `data` carries the result,
such as the outcome of every application.

For typed Architecture v2 and generated-artifact failures, `reasonCode` retains
the registered product code, preferring the nested artifact cause. Recognized
host/runtime conditions keep their existing reason and retryability. Unknown
typed codes use the generic command reason. Typed error messages are fixed
public text; paths, diagnostic fields and underlying causes are not serialized.

### Restarting a managed service

For services managed by the resolved plan, the node checks signed intent
under the lifecycle lock before a restart. This includes delayed automated
restarts and pilot log cleanup, which recreates a component. Adopted
applications use a separate power control path.

If the current plan and service contract match a signed stop,
`stackkit service restart <service-key> --owner-approve` returns the
non-retryable denial `service_stopped_by_owner` in machine output.
The restart API returns HTTP 409 with the same error code. Leave the
service stopped until the owner explicitly authorizes `service start`.
Log reads remain available.

A stale stop retains its plan or contract error. Invalid signed state also
prevents the action. In either case, keep automation paused for that
service and reconcile the plan and signed state before requesting a start.

### Applying changes while a managed service is stopped

Compose can start other services in the same project, including dependencies.
Before preparing the host, `stackkit apply` checks the verified plan against
signed service intent under the lifecycle lock. A matching stop defers the
entire Apply. A narrower plan that omits the stopped service leaves its
intent intact. A stale binding for a selected stopped service blocks Apply
and takes precedence over a matching stop for another service.

For a release change, both the target and the rollback release may run
their own Apply. A signed stop anywhere in the workspace therefore defers
the upgrade before checkpoint creation. This includes application release
checkpoints and transactions that share the kit upgrade mechanism.
Read-only inspection and upgrade dry runs remain available.

`stackkit apply --json` and `stackkit upgrade --json` report a matching
stop as `denied` with `reasonCode: service_stopped_by_owner` and
`retryable: false`. Approval of the change does not authorize a start.
Keep the update pending until the owner explicitly starts the service.
Never start a service automatically to clear this condition.

If an older, interrupted upgrade would need to replay Apply, recovery
also checks for stops before replay. Preserve the journal and checkpoint
for operator review if replay is blocked. Use `stackkit status --json` to
record the current state and include the operation ID in the support case.
Do not delete the journal or clear signed intent to force a rollback.
Recovery can still report completed operations and release a checkpoint
that never reached the target.
Do not delete the state file to force a restart.

### `stackkit completion [bash|zsh|fish|powershell]`

Generates shell completion scripts from Cobra.

### `stackkit version`

Prints version, commit, build date, Go version, and target OS/arch.

## Files Created by the CLI

| Path | Created by | Purpose |
| --- | --- | --- |
| `stack-spec.yaml` | `init` | Deployment spec. |
| `kombination.yaml` | Homelab/user import | Read alias when `stack-spec.yaml` is missing. |
| `deploy/` | `generate` | Generated rollout artifacts. |
| `deploy/*.tf` | `generate` | Generated OpenTofu resources. |
| `deploy/terraform.tfvars.json` | `generate` | Sensitive generated values. |
| `deploy/.terraform/` | `plan`/`apply` | Provider cache and state internals. |
| `.stackkit/state.yaml` | `apply`/`remove` | Deployment state. |
| `.stackkit/logs/` | most commands | Structured deploy logs. |
| `.stackkit/runs/<runId>/` | most commands | Rollout evidence bundle with metadata, events, and summary. |

## Related Docs

- [CONFIGURATION.md](CONFIGURATION.md)
- [INSTALLATION_PROCESSES.md](INSTALLATION_PROCESSES.md)
- [API.md](API.md)
- [stack-spec-reference.md](stack-spec-reference.md)
- [agent/agents.md](agent/agents.md)
- [agent/stackkit-mcp.md](agent/stackkit-mcp.md)
