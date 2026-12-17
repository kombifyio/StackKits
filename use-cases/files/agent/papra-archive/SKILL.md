---
name: papra-archive
description: Configure and verify the private Papra document archive alternative with local disk storage, SQLite full-text search and first-owner setup.
---

# Papra document archive

Choose `--use-case files --use-case-capability files.archive=papra`. Check that the `documents=papra` workload is applied on a private route (`local` or `remote-private` with forward authentication). Papra runs rootless as `nonroot` with local SQLite (`app-data/db/db.sqlite`) and filesystem document storage (`app-data/documents`) on one persistent volume mounted at `/app/app-data`.

## First owner setup and readback

Prepare an owner-only credentials document at `.stackkit/setup/documents-owner.json` (mode `0600`) containing `email`, `password`, `displayName`, and `"allowFirstOwnerRegistration": true` for a brand-new uninitialized instance (omit `allowFirstOwnerRegistration` on re-runs and whenever Papra was already initialized in the browser or restored from a backup):

```sh
stackkit setup documents --credentials-file .stackkit/setup/documents-owner.json --owner-approve --json
```

The action checks `/api/health` (SQLite health) and `/api/config` (pinned release `26.7.1`, email auth enabled), signs in via `/api/auth/sign-in/email` or performs a single-shot first-owner registration via `/api/auth/sign-up/email` recorded in the local setup lifecycle journal before dispatch, verifies administrator permissions via `/api/users/me` (`bo:access`, `users:view`) and authenticated archive readability via `/api/organizations`, signs out the temporary session, and records the plan-bound setup result. Once first-owner registration has been attempted or completed for an instance, retries never call `/api/auth/sign-up/email` again even if `allowFirstOwnerRegistration` remains set. Because pinned Papra `26.7.1` does not expose an unauthenticated first-run state or restrict sign-up after the first account, never set `allowFirstOwnerRegistration: true` against an externally initialized instance. The action never resets passwords, bypasses an existing non-matching user, or persists session tokens.

## Backup and boundaries

Back up the `data` volume mounted at `/app/app-data` using quiesce-stop so SQLite and stored documents stay consistent. Restore to an isolated instance and verify login and search before replacing live data.

Papra and Paperless-ngx have separate data formats. Switching applications does not migrate archive contents. To edit files in a browser, choose `files.storage=nextcloud` and `files.office=euro-office` on the same node. Papra keeps its own storage and search index.
