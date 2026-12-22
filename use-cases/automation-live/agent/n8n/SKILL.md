---
name: n8n-workflows
description: Operate the owner-hosted n8n visual workflow editor (workload automation-workflows) installed by StackKits - verify readiness, run a safe manual test workflow without external side effects, undo changes and observe backup, restore and license boundaries.
---

# n8n visual workflow editor (owner hardware)

StackKits installs n8n (`3.6.4`, digest-pinned) with its own PostgreSQL 18
database on one owner-operated node (home hardware on `basement-kit` /
`modern-homelab`, or the owner's own VPS on `cloud-kit` over a private route;
workload `automation-workflows`, alternative `n8n`). It runs without a kombify
plan.

- **License boundary:** n8n uses the Sustainable Use License (personal,
  non-commercial and internal business use on owner-operated hardware or an
  owner's self-managed VPS). StackKits generates your self-hosted configuration;
  this workload is never offered as a kombify-managed hosted service
  (`managed_app_fit: false`, `managed_serverless: false`).
- **Route and access:** private HTTPS route only
  (`https://automation-workflows.<domain>`, `local` or `remote-private` only;
  never exposed publicly by default, and no automatic public route on
  `cloud-kit`). n8n authenticates its owner account natively in the web editor.
- **Secrets and telemetry:** `DB_POSTGRESDB_PASSWORD` and `N8N_ENCRYPTION_KEY`
  are minted in StackKits local owner custody (opaque `secret://` references in
  plans and bundles, never plaintext in CUE or receipts; resolved via the
  owner-only runtime `.env` in Standalone Compose / Stage 1 and registered for
  `_FILE` delivery). Diagnostics, version checks, personalization and hiring
  banners are disabled by default.
- **No host authority:** n8n has no Docker socket, no host filesystem mounts
  and no StackKits Owner credential.

## Select and apply

- New Basement Kit workspace:
  `stackkit init basement-kit --catalog-defaults --owner-source=local --owner-email you@example.com --use-case automation-workflows`
- Existing workspace:
  `stackkit use-cases add automation-workflows` followed by `stackkit generate`
  and `stackkit apply --owner-approve`.
- Readiness check: `stackkit verify` checks `/healthz/readiness` (verifies
  PostgreSQL connectivity and completed migrations).

## First safe check and rollback

1. Open `https://automation-workflows.<domain>` from an enrolled device on the
   home network and create the first owner account in n8n's own setup screen.
2. Create one **inactive** workflow with a **Manual Trigger** and a **Set** (or
   **No Operation**) node that makes no outbound HTTP call and writes no
   external data.
3. Click **Execute workflow** once and confirm the run succeeds in the
   execution view.
4. Undo cleanly: keep the workflow **Inactive** (or delete it from the workflow
   list). Removing the whole workload uses `stackkit remove` (application
   removal retains backed-up data unless deletion is explicitly approved).

## Backup and restore boundaries

- **Covered data:** Kopia backups cover both persistent volumes:
  `n8n-postgres/database` (`/var/lib/postgresql`, workflows, encrypted
  credentials and execution history) and `n8n/data` (`/home/node/.n8n`,
  instance settings and local binary data).
- **Encryption key custody:** `N8N_ENCRYPTION_KEY` stays in StackKits owner
  custody, never inside the database backup. A restored database without the
  matching custody `encryption-key` slot cannot decrypt stored workflow
  credentials.
- **Restore trigger warning:** unlike headless node engines with a startup
  pause flag, single-instance n8n **does not automatically pause active
  schedules or polling triggers after a restore**. Restore into an isolated
  host, verify workflows, and never run a restored copy with active outbound
  triggers alongside the original node.
- **Portability:** export workflow JSON definitions from the n8n UI for
  secret-free sharing; exports do not include decrypted credentials.
