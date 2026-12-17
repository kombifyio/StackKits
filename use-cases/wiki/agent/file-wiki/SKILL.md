---
name: file-wiki
description: Configure and verify the private DokuWiki alternative with closed ACLs, file-based backup, revision history and first-owner setup.
---

# DokuWiki

Check that `wiki=dokuwiki` is applied on a private route (`local` or `remote-private` with forward-auth; public exposure is refused). DokuWiki stores configuration, pages, revisions and attachments on one persistent `storage` volume mounted at `/storage`.

## First owner setup and readback

Prepare an owner-only credentials document at `.stackkit/setup/wiki-owner.json` (mode `0600`) containing `username`, `password`, `email`, `displayName`, optional `title`, and `"allowFirstOwnerRegistration": true` for a fresh instance (omit `allowFirstOwnerRegistration` on re-runs to verify an existing administrator without running the installer):

```sh
stackkit setup wiki --credentials-file .stackkit/setup/wiki-owner.json --owner-approve --json
```

The action checks `/health.php` (`ok`) and inspects `/install.php` without modifying an initialized volume. On a fresh volume with `"allowFirstOwnerRegistration": true`, it runs `/install.php` with ACLs enabled (`d[acl]=1`), closed wiki policy (`d[policy]=2`, `@ALL 0`), public registration disabled (`d[allowreg]=0`, `disableactions=register`) and popularity telemetry off. It verifies anonymous read denial (`/doku.php?id=start`) and disabled registration (`/doku.php?do=register`), signs in via `/doku.php?do=login`, verifies the pinned release (`2026-07-14d`), logged-in administrator identity and real admin-only access (`/doku.php?do=admin` and `/doku.php?do=admin&page=acl`), signs out (`/doku.php?do=logout&sectok=...`) and confirms the session ended, and records the credential-free setup result. It never resets existing data, ACLs or credentials, and never persists session cookies or security tokens.

## Backup and boundaries

Back up the entire `storage` volume mounted at `/storage`. Restore to an isolated instance, then reopen a private page and check revision history, attachments and ACLs before replacing live data.

Use the upstream browser editor. The SQLite replica, knowledge graph and `wiki_read` MCP belong to kombify Wiki (`wiki=wiki`). No conversion between the two data formats happens on selection.
