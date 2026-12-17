---
name: marketplace-operations
description: Operate the optional Layer-3 Marketplace application (Coolify 4.7.5+ sole native engine under D-2026-12-16-02) through StackKits lifecycle contracts while preserving trust boundaries, node-private custody, one runtime owner and one routing owner.
---

# Marketplace operations

Marketplace is the optional Layer-3 app store and custom-apps extensibility
module on the installed node (Basement Kit or Cloud Kit; not included in Modern
Homelab). **Coolify 4.7.5+** is the primary native engine (`AUTOUPDATE=false`).
Curated StackKits core apps remain exclusively on OpenTofu Stage 1 over Compose
and are never dual-managed by Coolify (ADR-0054, `D-2026-11-27-20`). Third-party
applications installed from Coolify's 359-template store or custom Git/Compose
remain upstream- and owner-managed.

**Coolify 4.7.5+** is the sole native Marketplace engine (`D-2026-12-16-02`).

## Admission, access and trust boundary

Use the current spec, resolved Plan and matching StackKits compiler. Marketplace
is `experimental` (source-installable on `compose` and `opentofu` targets);
current-pin runtime acceptance remains separate evidence
(`RUNTIME_EVIDENCE_SOURCE_MISMATCH` until a test-window receipt binds the
current source SHA).

- **Identity and routing (Coolify):** Kit-Traefik owns host ports `80`/`443`,
  TLS 1.3 and Access Gate / TinyAuth forward-auth; Coolify's internal proxy
  stays `NONE`. Both modes require `stackkit-server`. User traffic passes through
  the read-only, zero-custody `coolify-cookie-scrubber` sidecar (port `8089`) so
  Access Gate and TinyAuth cookies never reach Coolify or downstream apps.
  Pocket ID OIDC admits **`owners` and `admins` only** (`allow_registration=false`,
  `auto_join_root_team=false`); the root admin is pre-linked to the owner's
  signed Pocket ID subject. Household users are not admitted automatically. Do
  not substitute an administrator password, alter verification flags or disable
  certificate validation.
- **Two-tier host trust boundary (ADR-0054 §3):**
  - *Single-node native install (`single-node-trusted-owner`):* **NOT
    host-isolated.** The current native executor unconditionally establishes a
    Docker-bridge-scoped root SSH key and local Docker access on the node, so a
    Coolify admin is host-root-equivalent and node custody is not isolated from
    a Coolify admin.
  - *Multi-host / Homelab-managed isolated Extension VM (`isolated-extension-vm`):*
    The native executor (`MarketplaceCoolifyDocument.trustBoundary`) enforces
    **zero Core-host SSH** (`ensureMarketplaceSSH` is skipped and removal never
    touches `/etc/ssh`), keeps `coolify` strictly loopback-only
    (`127.0.0.1::8080`), requires the read-only `coolify-cookie-scrubber`
    sidecar bound solely to the validated private RFC1918/CGNAT/ULA mesh
    listener on a non-80/443 port (default `8088`), enforces executor
    postconditions and blocks silent trust-mode downgrades, legacy in-place
    conversion or mesh-IP drift. Multi-host plan-compiler `RenderUnit`
    emission, cross-node Core OIDC/CA custody handoff and multi-host KVM
    runtime acceptance remain pending (do not claim end-to-end multi-host
    Extension-VM rollout until those land).
- **Custody, `kombify-agent-apps` and live Layer-3 deploy facade:** The Coolify
  API listens on loopback (`127.0.0.1:<port>`) only. Its node-operator token
  (`read`, `write`, `deploy`, `delete` on the root team), dedicated
  `kombify-agent-apps` agent token (`stackkit-agent-marketplace`, strictly
  `{read, write, deploy}` — never `delete` or `read:sensitive`), `APP_KEY`,
  database credentials and (in single-node mode) own-host SSH key stay in
  node-private custody (`.stackkit/runtime/marketplace/custody.json`, mode
  `0600`). Do not print, copy into client configs or export these values.
  - *Read-only inspection:* `stackkit coolify facade describe --json` (CLI) or
    `stackkit_coolify_describe` (StackKits MCP, registered automatically when
    Marketplace custody is present) reports contract version
    (`layer3-extension/v1`), allowed tools, token scopes, trust posture and
    `kombify-agent-apps` readiness without exposing secrets.
  - *Live governed execution:* `stackkit coolify facade call --tool
    status|deploy|restart|domain-bind --project kombify-agent-apps --execute
    --json` (CLI) or `stackkit_coolify_deploy` (write-enabled StackKits MCP)
    executes against the node loopback API strictly inside
    `kombify-agent-apps`. Forbidden tools (`get_logs`, `get_env_values`,
    `delete*`, SSH/server/key tools) fail closed before any HTTP call; logs
    always come from StackKits' redacted host observation snapshot (ADR-0051).
  - *Dev & Sites Factory synergies (no Dokploy in 1.0):* Pass `--origin dev-git
    --git-repo <url> --name <app> [--domain <host> --exposure
    local|remote-private|public]` for Dev (Gitea/Forgejo) repositories, or
    `--origin sites-factory --compose-file <path> --name <site> --domain <host>
    --exposure public --owner-approve` for Sites Factory Compose bundles.
    Kit-Traefik exclusively owns HTTPS/443, TLS 1.3, ACME and Access Gate,
    forwarding through `coolify-cookie-scrubber:8089` to Coolify's HTTP-only
    internal FQDN / Option-A HTTP-only Compose labels. Unapproved new public
    exposure fails closed (CLI requires explicit `--owner-approve`; MCP has no
    self-approval verifier and always fails closed on unapproved public
    exposure). Vault secrets stay in node-local `0600 .env.platform` files
    bound via `BindVaultEnv` — raw secret values are never sent to Coolify's
    API. Deploy and restart report truthful async states (`queued` / `created` /
    `requested`) until observed via `status`.

## Lifecycle

- **Status and verification:** `stackkit status --spec <spec> --resolved-plan
  <plan> --json` and `stackkit verify` with the same arguments.
- **Service controls (Coolify):** `stackkit service start|stop|restart
  marketplace --owner-approve --json` and bounded logs with `stackkit service
  logs marketplace --tail 3 --json`.
- **Backup and restore (Coolify):**
  - *Marketplace controller:* `stackkit backup run` snapshots all 8 Coolify
    volumes (`postgres`, `redis`, `ssh`, `applications`, `databases`,
    `services`, `backups`, `images`) via Kopia as a **quiesced,
    crash-consistent filesystem snapshot** (not an application-consistent
    `pg_dump` and not automatically off-host unless an off-site target is
    configured). Stage a restore with `stackkit backup restore` and activate it
    with `stackkit backup restore activate <restore-result-id> --owner-approve`;
    activation preserves kit custody, owner identity and unselected workloads.
  - *User-deployed store apps:* **NOT backed up automatically.** To include a
    single-application Coolify store service (no separate service database, no
    pending config change), inspect it with `stackkit backup status
    --marketplace-service <service-uuid> --marketplace-component <component-uuid>
    --marketplace-volume <volume-name> --marketplace-data-class <config|user-content>
    --json`, record the returned generation metadata in
    `backupPolicy.marketplaceServices`, regenerate/apply, and activate a staged
    restore with `stackkit backup restore activate <restore-result-id>
    --marketplace-service <service-uuid> --owner-approve`.
- **Upgrade (Coolify):** `stackkit use-cases upgrade marketplace` runs a
  checkpointed Coolify 4.x release change (catalog pin or owner-accepted
  digest-pinned later 4.x release), snapshotting volumes and private runtime
  custody files (`custody.json`, `coolify.env`, etc.) before apply. Coolify
  migrates its database forward on start; an image downgrade is refused and is
  never a data rollback.
- **Canonical removal (Coolify):**

```sh
stackkit remove --spec <spec> --resolved-plan <plan> --workload marketplace \
  --local-site <site> --local-node <node> --local-execution-channel <channel> \
  --auto-approve --json
```

Default removal stops and removes only the admitted Marketplace containers and
the Docker-bridge own-host SSH exception (restoring the kit's prior SSH policy)
while **retaining** volumes and custody so a later apply resumes the same
installation. Explicit `--delete-data` deletes the originally bound Marketplace
volume identities. A volume still held by another container leaves a
signed recoverable operation; resolve the holder and resume through the same
canonical contract. Never force-delete a foreign holder or adopt a replacement
volume.

## Agent connection and evidence

`stackkit gen` projects this surface into `.stackkit/agent-surface.json`
(`containsSecretValues: false`). Connect the StackKits lifecycle MCP with
`stackkit agent mcp-config`. Bind every observed operation to its source SHA,
compiler, artifact, resolved Plan and environment, and keep implementation,
merge, release and runtime acceptance separate.
