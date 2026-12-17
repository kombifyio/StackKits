---
name: ntfy-live-notifications
description: Operate the explicitly selected node-local ntfy live relay (workload automation-notifications) and verify real connected-client delivery without treating it as durable push.
---

# Live notifications (ntfy-live)

Confirm the verified Plan selects `automation-notifications=ntfy-live` and its
pinned image (`docker.io/binwiederhier/ntfy:v2.30.0`). Preserve any existing
Automation workload selection.

## What this relay does and does not do

- Forwards messages **only to currently connected subscribers**; offline
  notifications are lost.
- Disables cache (`--cache-duration 0`), SQL stores, native accounts/login,
  topic reservations, Web Push and attachments.
- Never a fallback for durable ntfy, offline mobile Web Push, household
  accounts or unattended scheduled digests.
- Administrator-only private HTTPS route (`local` or `remote-private`, behind
  forward-auth); never exposed publicly. On Cloud Kit, no public route is
  emitted.

## Select, verify and roll back safely

1. **Select:** `stackkit init <kit> --use-case automation-notifications` (or
   `stackkit use-cases add automation-notifications` in an existing workspace),
   then `stackkit generate` and `stackkit apply --owner-approve`.
2. **Verify without side effects:** run the declared on-demand setup check:
   `stackkit setup automation-notifications --owner-approve`
   It opens a temporary check topic (`stackkit-check-<nonce>`), subscribes live
   over the admitted node transport, publishes a random nonce, verifies live
   receipt, and polls `/json?poll=1` to confirm zero cached replay remains. No
   credentials file, onboarding flag or user content is used.
3. **Owner lifecycle & backup digests (separate CLI feature):** configure
   `spec.notifications` (`stackkit init --notify-ntfy-topic <topic>`) and
   preview without sending via `stackkit notify backup-digest --dry-run` or
   verify configured channels with `stackkit notify test --json`.
4. **Undo / remove:** the temporary check topic leaves no persisted state. To
   remove the relay, use the normal `stackkit remove` flow; there is no message
   dataset to retain or delete, while native owner custody and signed lifecycle
   evidence remain intact.

## Operational and backup boundaries

- **Stateless data contract (`backupRestore: false`):** the relay holds no
  persistent volumes, message store or user accounts. A node restore skips it
  because there is nothing to restore; re-run the live delivery check after
  restore.
- **Client access:** Pocket ID / private HTTPS client reachability from a
  second device remains separate from the inner HTTP health check (`/v1/health`).
  Never enable a local or in-memory SQL cache/auth store to complete a probe.
- **Compute profile:** only `standard` is declared (configured policy, not
  measured capacity). Application features stay upstream-owned; no support
  grade follows without current-pin lifecycle receipts.
