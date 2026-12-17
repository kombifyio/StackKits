---
name: media-music-library
description: Set up the selected Navidrome music library workload without exposing administrator or playback credentials.
---

# Music library

This skill applies when the optional `media-music` workload (`navidrome`,
pinned `docker.io/deluan/navidrome:0.64.2`, port `4533`, health `/ping`) is
selected, either on its own or alongside Jellyfin or Emby.

Run lifecycle commands in order — `stackkit validate`, `stackkit generate`,
`stackkit plan`, `stackkit apply`, `stackkit verify`.

## Storage permissions

Set `storage.mediaRoot` in the StackSpec to an existing readable host directory
before generating and applying. The native bundle mounts it read-only at
`/music` (`ND_MUSICFOLDER=/music`), while `ND_DATAFOLDER=/data` holds
Navidrome's persistent database and configuration. StackKits never creates the
host directory, repairs host permissions or infers container UID/GID access. A
missing or unreadable host path fails delivery closed. Leaving
`storage.mediaRoot` unset retains a local Docker named volume mounted read-only
at `/music`. Note that `storage.mediaRoot` is shared across selected media
workloads on the same node, and Navidrome has no CLI `--media-file` import.

## Owner setup

At bootstrap level `identity` or `tailored`, `stackkit apply` runs automatic
Tier-2 setup (`navidrome-owner-bootstrap`) using the local owner projection and
writes an owner-only credential document to
`.stackkit/setup/media-music-owner.json` (`0600`) when absent. At bootstrap
level `clean`, Tier-2 setup is skipped until you run setup manually.

For manual setup or an existing installation, retain the exact administrator
credentials in `.stackkit/setup/media-music-owner.json` (`0600`).

```json
{
  "username": "<existing administrator>",
  "password": "<private password>"
}
```

```sh
stackkit setup media-music --credentials-file .stackkit/setup/media-music-owner.json --owner-approve --json
```

Omitting `--credentials-file` uses `.stackkit/setup/media-music-owner.json`.
Never pass `--complete-onboarding` or `--media-file` — both are refused for
Navidrome.

Setup verifies the exact applied container, signs in via `POST /auth/login` or
uses Navidrome's guarded `POST /auth/createAdmin` when no account exists, reads
back `GET /api/user/{id}`, confirms `/music` in `GET /api/library`, verifies
pinned version `0.64.2` through Subsonic `POST /rest/ping.view` and triggers
`POST /rest/startScan.view`. It never replaces an existing password or adds
libraries outside `/music`. An authentication failure on an existing
installation requires that owner's retained credentials. The temporary setup
JWT stays inside the call and is discarded because upstream provides no
server-side JWT logout, so never claim remote token revocation.

## Access, backups and first owner check

- **Household and client access** — Create separate non-administrator accounts
  inside Navidrome for Subsonic and browser playback clients. Administrator
  setup credentials are not household client credentials. TinyAuth and Pocket ID
  forward-auth protect the browser route. Navidrome has no native Pocket ID OIDC
  integration in StackKits, and `media-music` is not a per-app
  `stackkit user apps` grant target. Never claim an OIDC client or forward a
  trusted-user header from an untrusted client.
- **Backups and recovery** — StackKits backs up `/data` (`navidrome/data`,
  `config` class). The `/music` library is excluded and requires an independent
  backup source. Check coverage with `stackkit backup status --json` and stage
  restore drills with
  `stackkit backup restore sha256:<snapshot-anchor-id> --owner-approve --json`.
- **First owner check** — Play an indexed track through an intended Subsonic or
  browser client, confirm decoded audio and application playback state, and
  verify that state survives container recreation. Health, setup and scan
  acknowledgement alone never prove playback, persistence, transcoding, client
  compatibility or recovery.
