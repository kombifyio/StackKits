---
name: audiobook-library
description: Set up the selected Audiobookshelf audiobook library, Pocket ID OIDC and read-only mount without changing existing accounts or media custody.
---

# Audiobook library

This skill applies when the optional `media-audiobooks` workload
(`audiobookshelf`, pinned `ghcr.io/advplyr/audiobookshelf:2.36.1`, port `80`,
health `/healthcheck`) is selected, either on its own or alongside Jellyfin,
Emby or Navidrome.

Run lifecycle commands in order — `stackkit validate`, `stackkit generate`,
`stackkit plan`, `stackkit apply`, `stackkit verify`.

## Storage permissions

Set `storage.mediaRoot` in the StackSpec to an existing readable host directory
before generating and applying. StackKits binds it read-only at `/audiobooks`
without creating the directory, modifying permissions or inferring container
UID/GID access. A missing or unreadable host path fails delivery closed.
Leaving `storage.mediaRoot` unset retains a local Docker named volume mounted
read-only at `/audiobooks`. Note that `storage.mediaRoot` is shared across
selected media workloads on the node, and Audiobookshelf has no CLI
`--media-file` import. Setup never uploads media, changes host paths, imports a
database or resets existing credentials.

## Owner setup

At bootstrap level `identity` or `tailored`, `stackkit apply` runs automatic
Tier-2 setup (`audiobookshelf-owner-bootstrap`) using the local owner
projection and writes owner-only credentials to
`.stackkit/setup/media-audiobooks-owner.json` (`0600`) when absent. At
bootstrap level `clean`, Tier-2 setup is skipped until you run setup manually.

For manual setup or an existing installation, keep the exact administrator
credentials in `.stackkit/setup/media-audiobooks-owner.json` (`0600`).

```json
{
  "username": "<existing administrator>",
  "password": "<private password>"
}
```

```sh
stackkit setup media-audiobooks --credentials-file .stackkit/setup/media-audiobooks-owner.json --owner-approve --json
```

Omitting `--credentials-file` uses `.stackkit/setup/media-audiobooks-owner.json`.
Never pass `--complete-onboarding` or `--media-file` — both are refused for
Audiobookshelf. Never print or commit the credentials file. A wrong password
fails closed.

Setup checks `GET /status` for pinned version `2.36.1`, uses Audiobookshelf's
first-root guard (`POST /init`) only when uninitialized, signs in via
`POST /login`, reads back `GET /api/me`, configures Pocket ID OIDC when
declared, reuses a single `book` library bound strictly to `/audiobooks` or
creates one (`audiobooksOnly` enabled, scripted EPUB content disabled),
requests `POST /api/libraries/{id}/scan`, and logs out via `POST /logout`.
Ambiguous or broader library bindings fail closed.

## Pocket ID OIDC and household grants

Native standalone Compose Apply registers the dedicated
`stackkit-media-audiobooks` Pocket ID client. Setup uses its custodied secret,
asks Audiobookshelf to discover the home issuer through its trusted CA mount
(`NODE_EXTRA_CA_CERTS=/etc/stackkit/ca-bundle.pem`), temporarily keeps the
application log level at `INFO` or quieter while writing the OIDC secret, and
writes subject-bound OIDC settings. A different established provider or client
or a wildcard mobile redirect URI (`*`) fails closed. New subjects become
ordinary users without mutable username or email matching or automatic admin
mapping, while the local root account stays enabled for recovery. A previously
applied bundle without the OIDC declaration keeps native login until
regenerated and applied.

Restrict a household member to Audiobookshelf with `stackkit user apps`.

```sh
stackkit user apps <username> --app media-audiobooks --owner-approve
```

This command replaces the member's full app list, so pass every intended app
explicitly. The `media` grant alone does not grant `media-audiobooks`. Never
expose native tokens in URL parameters, logs, receipts or an agent surface.

## Backups and first owner check

- **Backups and recovery** — StackKits backs up both `/config`
  (`audiobookshelf/config`) and `/metadata` (`audiobookshelf/metadata`) under
  the `config` class. The `/audiobooks` mount is excluded and owner-custodied,
  so maintain an independent backup of audiobook files. Check coverage with
  `stackkit backup status --json` and stage restore drills with
  `stackkit backup restore sha256:<snapshot-anchor-id> --owner-approve --json`.
- **First owner check** — Sign in with a regular household account through a
  browser or mobile client, stream an actual audiobook, verify progress and
  bookmarks in the application, and confirm state survives container
  recreation. Setup readback and healthy containers alone never prove browser,
  mobile, SSO or listening acceptance.
