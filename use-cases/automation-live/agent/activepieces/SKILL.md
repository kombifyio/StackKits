---
name: activepieces
description: Operate the MIT-core Activepieces visual workflow alternative (automation-workflows=activepieces) on Basement, Modern Homelab or Cloud Kit.
---

# Activepieces visual workflows (MIT core)

Operate the self-hosted **Activepieces Community Edition** (`AP_EDITION=ce`, MIT
core) alternative of the `automation-workflows` workload. Activepieces runs on
home kits (`basement-kit`, `modern-homelab`) and `cloud-kit` (`standard` and
`high` tiers; `low` excluded).

## Scope and boundaries

- **License:** Activepieces Community Edition (`AP_EDITION=ce`, MIT core) is
  permissive open source and suitable for both owner-operated hardware and
  cloud/managed deployments (unlike n8n's Sustainable Use License).
- **Sandbox:** Runs with `AP_EXECUTION_MODE=SANDBOX_CODE_ONLY` (Deno sandbox
  for code steps, no privileged container).
- **Private editor only:** StackKits binds only private HTTPS routes (`local`
  or `remote-private`, `ingressAuth: native`). On `cloud-kit`, no automatic
  public route is emitted; bind a `remote-private` route over
  `private-admin-mesh`.
- **Telemetry & cloud auth off:** `AP_TELEMETRY_ENABLED=false` and
  `AP_CLOUD_AUTH_ENABLED=false` are enforced by the workload bundle contract.
- **Secret custody:** `database-password`, `encryption-key` and `jwt-secret`
  stay in StackKits owner custody. At container start, the wrapper derives a
  deterministic 32-hex-character `AP_ENCRYPTION_KEY` from the custodied
  `encryption-key` file (`sha256sum | cut -c1-32`) to satisfy Activepieces'
  AES-256-CBC binary key requirement without embedding secret values in
  Compose or `.env`.

## Selection and first-run setup

1. Initialize with the Activepieces alternative:
   ```bash
   stackkit init basement-kit --non-interactive --catalog-defaults --owner-source=local --owner-email you@example.com \
     --name <stack-name> --domain <domain> \
     --use-case automation-workflows \
     --use-case-alternative automation-workflows=activepieces
   ```
   (On `cloud-kit`, use `stackkit init cloud-kit --owner-source=local --owner-email you@example.com ... --use-case automation-workflows --use-case-alternative automation-workflows=activepieces` and attach a `remote-private` route.)
2. Validate and generate:
   ```bash
   stackkit validate
   stackkit generate
   ```
3. After apply, open the private HTTPS URL (`https://automation-workflows.<domain>`)
   from an enrolled device and complete Activepieces' built-in owner sign-up
   screen.

## Safe verification and rollback

- **No-side-effect check:** Confirm `GET /api/v1/health` returns HTTP `200`,
  then build and test a flow using only a **Manual / Catch Webhook** test step
  with a pure local **Code / Data Mapper** action (no outbound email, HTTP
  mutation or scheduled trigger).
- **Undo a test flow:** Disable and delete the test flow inside the editor.
- **Remove the workload:** Remove `automation-workflows` from the stack spec
  and re-run `stackkit validate`, `stackkit generate` and apply. Deleting
  persistent volumes (`activepieces-postgres/database`, `activepieces/data`) or
  the custodied `encryption-key` permanently destroys saved flows and encrypted
  connections.

## Backup and restore boundaries

- Kopia backs up `activepieces-postgres/database` (`/var/lib/postgresql`,
  database class; includes files and run logs via `AP_FILE_STORAGE_LOCATION=DB`)
  and `activepieces/data` (`/root/.activepieces`, config class).
  `activepieces-valkey/cache` (`/data`) is ephemeral queue cache (`backup: false`).
- Keep the StackKits local secret custody backup (`encryption-key` and
  `jwt-secret`): losing `encryption-key` makes restored connections unreadable.
- **Restore warning:** Single-instance Activepieces does **not** automatically
  pause enabled scheduled or polling triggers after a restore. Inspect and
  pause active flows immediately after restore before external endpoints are
  called again.
