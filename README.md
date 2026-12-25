# StackKits

**StackKits turns a spare computer, a mini PC or a Proxmox VE guest into a
running homelab with Photos, Files and Vault — on your own hardware, with no
kombify account required.**

One command installs the CLI and the kit. You get running services, an owner
passkey you create yourself, and your access details in one file. The whole
homelab stays one readable blueprint you can keep, version and take anywhere.

![Phone photo backup, the photo library and the password vault in a homelab](docs/assets/homelab-tour.gif)

## Install

On a spare Linux machine, mini PC or appliance (as a user who can use `sudo`):

<!-- public-path:begin install -->
```sh
curl -sSL https://install.stackkit.cc | sh
```
<!-- public-path:end install -->

On Proxmox VE, create an Ubuntu 24.04 or 26.04 guest VM first and run the same
command inside it. StackKits never installs on the Proxmox host itself.
[Compatibility](https://stackkit.cc/compatibility) grades the Proxmox guest
rollout on its own row, separately from the operating systems, so read that row
before you plan the host.

To start from a ready VM template instead, run this one line on the Proxmox host
as root. It checks the published import script against the release checksums,
adds the template and touches no existing VM:

```sh
T=v0.67.8 B=https://github.com/kombifyio/stackKits/releases/download; curl -fLO "$B/$T/kombify-golden-image-$T-SHA256SUMS" -O "$B/$T/kombify-golden-image-$T-proxmox-import.sh" && sha256sum -c --ignore-missing "kombify-golden-image-$T-SHA256SUMS" && bash "kombify-golden-image-$T-proxmox-import.sh" --release "$T"
```

Not every release carries the ready image; v0.67.8 does. Options and what a
clone needs on first boot:
[Import into Proxmox VE](docs/GOLDEN_IMAGE_PREPARATION.md#import-into-proxmox-ve).

The installer asks for your email address, shows the
use-case selection and starts the services.

**The result:** services running on your hardware, automatic remote access on
`<base>.kombify.me` (verified HTTPS), and a clickable one-time passkey link so
you can sign in from home or on the go without typing another command. If you
explicitly choose local-only mode (`--local-only` / `STACKKIT_LOCAL_ONLY=1`),
the installer prints a **Second device** address for a phone or laptop on the
same home network instead.

## Address zones and Public Beta scope

The standard home-server default is Basement Kit with automatic remote access on
`<base>.kombify.me` (no kombify account required — just one click on the
verification link sent to your owner email). Services, the password
vault, administration and recovery are reachable privately away from home
(`remote-private`) under the same rules as at home: the person, their registered
device, the group and, where asked, the Owner's passkey. On a detected public VPS the full installer stops
unless you provide an explicit domain or `STACKKIT_PLACEMENT=cloud`.

| Zone | Addresses | What you get |
| --- | --- | --- |
| Remote access (default) | `<service>.<zone>.kombify.me` | Home-server default. The installer enrolls with kombify Me using your owner email, waits for one verification click, enables tunnel reach, and verifies HTTPS before finishing. |
| Custom domain (Preview) | `*.example.com` | Pass `DOMAIN=example.com` with your own domain and DNS. Kit-Traefik requests public ACME certificates. |
| Local only (explicit) | `*.lab.home` | Pass `--local-only` or `STACKKIT_LOCAL_ONLY=1`. Uses a local owner CA and resolver with no outbound registration, no tunnel, and no remote access. |

Three use cases are selected by default:

| Use case | What you get |
| --- | --- |
| Photos (Immich) | Your family photos, backed up and reachable from your phone |
| Files (Cloudreve) | Your documents, shared across the household |
| Vault (Vaultwarden) | Your passwords; complete the Vault onboarding below |

The base lifecycle (without application workloads) is qualified separately on
Linux amd64 KVM guests: Ubuntu 26.04 LTS, Ubuntu 24.04 LTS, Debian 13 and Debian 12.
The full Files, Photos and Vault journey is in scope on Ubuntu 24.04 LTS amd64
KVM only. Check [Compatibility](https://stackkit.cc/compatibility) for evidence
on the exact release.

On the default remote-access install (`<zone>.kombify.me`) or a custom-domain
install, open the one-time Owner passkey link printed by the installer. Public
DNS and HTTPS need no custom DNS or CA profile; enroll each device at the Hub
(`/device/`) for private remote access to your apps. Passkeys bind to the
sign-in host, so changing it later requires re-registering passkeys.

If you explicitly chose local-only mode (`--local-only` or
`STACKKIT_LOCAL_ONLY=1`), join the same home network on your phone or laptop and
open the **Second device** address printed by the installer
(`http://<server-LAN-IP>/device/setup`). This page opens without DNS or
certificate setup. Choose your device type and follow its two steps: configure
homelab DNS and approve the public homelab CA after comparing its SHA-256
fingerprint with the install terminal. On Linux, also compare the whole
downloaded adapter file’s SHA-256 with the installer’s Linux adapter digest
before running it with sudo. Then open the one-time passkey link printed by the
installer on that device and sign in at the HTTPS Hub. The address is also
`secondDevice.setupUrl` in `.stackkit/access.json`, and the Hub links back to
setup. No router change or kombify account is required.

For Vault, configure SMTP with trusted TLS in Pocket ID. In the stack workspace
run `stackkit setup vault --owner-approve --credentials-file .stackkit/setup/vault-owner.json --json`.
Verify your Pocket ID email and repeat the command until it reports
`emailVerification: "verified"`. Then use an official Bitwarden client to
register with your master password and client keys, create an item, sync, lock,
unlock and check the item. `setup-pending` does not complete Vault onboarding.

## Release selection and offline verification

On a fresh host the installer selects `recommended_tag` from `recommended.json`,
the newest stable release that passed every declared test lane. If the feed has
no recommended release or cannot be read, it says so and uses Latest instead.
An installed version newer than the recommendation stays unless you set
`STACKKIT_RELEASE_VERSION` to an exact tag.

The bootstrap trusts `https://install.stackkit.cc` over HTTPS. It checks the
CLI/kit archive and the kit installer from the selected tag against that tag's
`checksums.txt`. For independent verification, download the artifact and both
trust files from the same public release, then verify offline with GitHub CLI:

```sh
gh attestation verify stackkit-base-install.sh -R kombifyio/stackKits \
  --bundle stackkits-release-assets.intoto.jsonl \
  --custom-trusted-root sigstore-trusted-root.jsonl
```

The same bundle covers the published `.tar.gz` and `.zip` archives, `.deb`
packages, all three `stackkit-*.sh` installers and `checksums.txt`.

### Installation auf Deutsch

Standardmäßig startet Basement Kit auf einem Heimserver mit automatischem
Fernzugriff über `<zone>.kombify.me` — ohne eigene Domain und ohne
kombify-Konto. Der Installer registriert dein Homelab mit deiner E-Mail-Adresse
bei kombify Me, wartet auf deinen einen Klick auf den Bestätigungslink, aktiviert
den Tunnel-Fernzugriff, prüft das öffentliche HTTPS-Zertifikat und gibt deinen
einmaligen Passkey-Link aus. Für einen ausdrücklichen Nur-lokal-Betrieb ohne
Fernzugriff starte mit `--local-only` oder `STACKKIT_LOCAL_ONLY=1`
(`*.lab.home`). Auf einem erkannten öffentlichen VPS (Preview) stoppt die
Installation ohne ausdrückliche Auswahl: setze `DOMAIN=example.com` für deine
eigene Domain (ACME Preview) oder `STACKKIT_PLACEMENT=cloud` für Cloud Kit
Preview.

Die Basis ohne Apps wird auf Linux-amd64-KVM-Gästen geprüft: Ubuntu 26.04 LTS,
Ubuntu 24.04 LTS, Debian 13 und Debian 12. Der vollständige Ablauf für Dateien
(Cloudreve), Fotos (Immich) und Tresor (Vaultwarden) gilt nur für Ubuntu 24.04 LTS
amd64 auf KVM. Richte für den Tresor SMTP mit vertrauenswürdigem TLS in Pocket ID
ein und führe `stackkit setup vault --owner-approve --credentials-file .stackkit/setup/vault-owner.json --json`
aus. Bestätige deine E-Mail in Pocket ID und wiederhole den Befehl, bis
`emailVerification: "verified"` erscheint. Registriere dich im offiziellen
Bitwarden-Client mit Master-Passwort und Client-Schlüsseln, erstelle einen
Eintrag, synchronisiere, sperre und entsperre den Tresor und prüfe den Eintrag.

Bei einer Neuinstallation gilt `recommended_tag` aus `recommended.json`.
Fehlt die Empfehlung oder ist sie nicht abrufbar, meldet der Installer den
Wechsel auf Latest. Eine installierte Version, die neuer als die Empfehlung
ist, bleibt erhalten, außer du setzt `STACKKIT_RELEASE_VERSION`. Für die
Offline-Prüfung lade das Artefakt und beide `.jsonl`-Dateien vom selben Release
und nutze den oben gezeigten Befehl `gh attestation verify`.

## The six commands

If you want to drive the lifecycle yourself instead of taking the guided path,
these six commands cover standalone setup, day-2 operation and the optional
connection to kombify:

| Command | Purpose |
| --- | --- |
| `stackkit init` | Initialize a new deployment from a StackKit |
| `stackkit apply` | Apply infrastructure changes |
| `stackkit status` | Show deployment status |
| `stackkit verify` | Run post-deployment verification checks |
| `stackkit backup` | Manage backups (Kopia engine) |
| `stackkit connect` | Bind the server to your kombify account for public `*.kombify.me` names |

For a fresh Linux target, prepare Docker and the CLI as root or with passwordless
sudo and Docker socket access before following the steps by hand:

<!-- public-path:begin linux-target -->
```sh
curl -sSL https://install.stackkit.cc | STACKKIT_CLI_ONLY=1 STACKKIT_PREPARE_HOST=1 sh
```
<!-- public-path:end linux-target -->

## Let kombify AI operate it

The homelab runs on its own. To have kombify AI look after it, connect the server
to your kombify account: start the Homelab setup for your own server at
<https://app.kombify.io/dashboard/tools/stack/connect>. On the server where you
installed StackKits, copy and run the setup’s complete command, then copy its
one-time pairing and paste it when the terminal asks **Pairing (hidden):**.
Press Enter. The pairing is not displayed, saved to a file or entered in shell
history. Never put it in a command argument. The setup shows when it expires
and **Get a new pairing** replaces it when needed.

The public command downloads the Homelab installer and runs it as root to
install the kombify Guard service:

<!-- public-path:begin connect -->
```sh
sudo stackkit connect --server https://homelab.kombify.io
```
<!-- public-path:end connect -->

For self-hosted Homelab, copy the complete command from that installation's
own-server setup; it includes its actual configured `--server` origin.
`KOMBI_SERVER` also overrides the public default (plain sudo can drop environment
variables, so prefer `--server`). If an origin is wrong or unreachable, the command
names it and points back to this setup. A private LAN origin needs the setup's
pinned install command, which also asks for the pairing without echo.
For automation, keep a root-owned pairing file with mode `0600` and pass
`--token-file /root/kombify-pairing` instead of using the terminal prompt.

A free account is enough: the server then shows its state in kombify Cloud and
kombify AI supports it. Changes that kombify AI makes for you come with the paid
plans.

## The step-by-step path

Prefer to see each step? Install only the CLI, then run the same steps by hand.
The CLI-only install does not prepare Docker: on a fresh target use the
preparation command above first, or `stackkit apply` stops at the missing
container runtime.

<!-- public-path:begin step-by-step -->
```sh
curl -sSL https://install.stackkit.cc | STACKKIT_CLI_ONLY=1 sh
mkdir my-homelab && cd my-homelab
stackkit init --catalog-defaults --owner-source=local --owner-email you@example.com
stackkit validate
stackkit generate
stackkit apply
stackkit logs latest --json
cat .stackkit/access.json
```
<!-- public-path:end step-by-step -->

## Kits

Select the kit with `stackkit init`:

<!-- kit-support:begin -->
| Kit | Target | Status |
| --- | --- | --- |
| Basement Kit | an existing Linux host at home | [supported at v0.70.2](https://github.com/kombifyio/stackKits/blob/main/docs/data/os-compat/direct-qualification-runs.json) |
| Cloud Kit | an existing VPS with your own domain | Preview (not in Beta scope) |
| Modern Homelab | Home + Cloud, joined by an explicit federation bridge | Preview (not in Beta scope) |
<!-- kit-support:end -->

A published release is source and distribution evidence, not runtime
acceptance. Kit and use-case runtime evidence is summarized on <https://stackkit.cc> and a status only
widens when a cited run exists. Modern Homelab ships in every release as a
definition archive for authoring and validation; it is not an install target.

## How it works

CUE files are the technical source of truth for schemas, defaults and kit
composition. Every curated workload is a typed application module
([`#AppModuleV3`](foundation/app_module_v3.cue)) that the CLI renders into
Docker Compose and executes as OpenTofu Stage 1 per-stack roots
([ADR-0054](docs/ADR/ADR-0054-single-core-engine-and-coolify-extensibility-boundary.md),
[ADR-0055](docs/ADR/ADR-0055-declarative-app-module-v3-and-three-zone-lifecycle.md)).
Standard mode runs those roots one after another; Homelab-managed advanced mode
orchestrates the same roots with Terramate. Status and diagnosis always pair the
OpenTofu plan with live container, image-digest, health and route observation.

A rollout has two tiers:

- **Tier 1, always:** core rollout plus the required safety setup
  (digest-pinned images, private networks, generated secrets, no default
  passwords, closed open registration, Pocket ID with the access gate,
  private-by-default routing). A failure here fails the rollout.
- **Tier 2, at bootstrap level `identity` or `tailored` (the default):** per-app
  setup such as the owner account and single sign-on wiring. A Tier-2 failure
  never fails the rollout: the app stays private behind the access gate and
  `stackkit retry-appsetup` runs the step again. Choose
  `stackkit init --bootstrap-level clean` for a rollout that runs Tier 1 only;
  the level lives in the StackSpec, not on `stackkit apply`.

On the host, `stackkit diagnose` writes a redacted, secret-free health snapshot
and `stackkit repair <action>` runs bounded, effect-classified repairs behind a
repair policy and circuit breaker; a watchdog timer refreshes the snapshot
([ADR-0051](docs/ADR/ADR-0051-server-mcp-host-execution-authority.md)).

Coolify `4.7.5+` is an optional Layer-3 extension for its template marketplace
and your own custom or Git-built apps. It never manages the curated apps and
holds no custody: Kit-Traefik and the access gate keep sole ownership of host
ports 80/443, certificates and sign-in policy in every address zone, and
Coolify's own proxy runs HTTP-only behind them. See
[the standalone decision](docs/ADR/ADR-0042-standalone-default-and-optional-platforms.md)
for the application-default contract and the [ADR index](docs/ADR/README.md)
for all public decisions.

## Website, docs and community

- Product site and installers: <https://stackkit.cc>
- Documentation: <https://docs.kombify.io/stackkits>
- The StackKit Open Spec (architecture snapshot, lifecycle verbs, placement
  taxonomy, verification evidence): [docs/OPEN-SPEC.md](docs/OPEN-SPEC.md)
- Support: see [SUPPORT.md](SUPPORT.md). Questions and ideas go to GitHub
  Discussions on this repository, bugs to the bug form, vulnerabilities to
  GitHub private vulnerability reporting or e-mail (see `SECURITY.md`). This
  repository is a release mirror; pull requests are reviewed here and imported
  upstream by maintainers (see `CONTRIBUTING.md`)
- How the project is built, including the AI-assisted development
  provenance: [docs/BUILT-WITH.md](docs/BUILT-WITH.md)

## Works with agents

StackKits is agent-native without depending on any AI service. The CLI embeds
the `stackkit-mcp` connector and the prompt Markdown; `llms.txt`, OpenAPI and
the JSON schemas are published on <https://stackkit.cc> for every release:

```sh
stackkit agent mcp-config --client codex   # or claude / generic
stackkit agent prompt --list
```

## Documentation

- [CLI reference](docs/CLI.md)
- [Architecture](docs/ARCHITECTURE.md)
- [Concepts](docs/CONCEPTS.md)
- [Stack spec reference](docs/stack-spec-reference.md)
- [Architecture decisions](docs/ADR/README.md)
- [Moving a legacy PaaS install to OpenTofu](docs/runbooks/paas-to-opentofu-restore-cutover.md)

## Source Of Truth

CUE files are the technical source of truth for schemas, defaults,
constraints, module contracts (`#ModuleContract`, `#AppModuleV3`), and kit
composition. Generated OpenTofu, Compose, tfvars, state, and rollout snapshots
are build output.

The [Architecture v2 contract proof](architecture/v2/fixtures/contract-fixtures.manifest.json)
reproducibly binds a two-node Basement topology, named runtime daemons,
provider/consumer interfaces, runtime networks, and an approved direct-socket
exception through the compiler and renderer contract. It uses a separate
contract-only catalog and is explicitly ineligible for product graduation.
Validate the committed hashes and catalog boundary with
`node scripts/release/validate-architecture-contract-fixture.mjs --repo-root .`.

## License

Apache-2.0 OR GPL-3.0-or-later, at your option. See [LICENSING.md](LICENSING.md)
and the complete [Apache-2.0](LICENSE-APACHE) and
[GPL-3.0](LICENSE-GPL-3.0-or-later) texts.
The [WebMCP package](webmcp/LICENSE) is Apache-2.0-only.
