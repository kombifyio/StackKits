---
name: media-owner-setup
description: Prepare or verify the Jellyfin administrator, Pocket ID SSO and optional named-volume media import on the default Media workload without exporting credentials.
---

# Jellyfin administrator

This skill applies when the `media` workload uses its default `jellyfin`
alternative (pinned `docker.io/jellyfin/jellyfin:12.4`, server API `12.4.0`,
port `8096`, health `/health`). Read `stackkit status` or the applied Plan
first. If `emby` is selected instead, use [emby-setup](../emby-setup/SKILL.md).

Run lifecycle commands in order — `stackkit validate`, `stackkit generate`,
`stackkit plan`, `stackkit apply`, `stackkit verify`.

## Owner setup

At bootstrap level `identity` or `tailored`, `stackkit apply` runs automatic
Tier-2 setup (`jellyfin-owner-bootstrap`), automatically creates
`.stackkit/setup/media-owner.json` (owner-only permissions, derived username
and random local recovery password) when absent, completes the Jellyfin startup
wizard, and binds Pocket ID SSO through the bundled `jellyfin-plugin-sso`
`5.1.1` plugin (`stackkit-media` confidential PKCE client, browser sign-in at
`https://<media-origin>/sso/OID/start/pocketid`). Retries reuse that file and
never overwrite an established owner's credentials. At bootstrap level `clean`,
Tier-2 setup is skipped and the service stays private behind the Access Gate
until you run setup.

At `tailored`, `apply` also sets Jellyfin up for the household: server name,
language, metadata language and country, the logo, colours and background of its
Stack Identity, and a library for each folder under `/media` named for films,
series or music. It takes them from the applied Plan (`system.locale`, the
homelab's name, the brand projection), so ask the owner for none of them. Values
and libraries a person changed or removed stay that way. Everybody with access
to Media sees every library, so a folder of the household's own recordings is
never added; the owner decides that inside Jellyfin.

```sh
stackkit setup tailor media --dry-run
stackkit setup tailor media --owner-approve
```

Show the owner the preview first. The second command is needed only when
Jellyfin was already set up by hand, which `apply` leaves alone. If the language
is wrong, correct `system.locale` in the StackSpec, then generate and apply.
With `--json` the receipt names each setting and its state (`set`, `current`,
`kept`, `no-source`), never its value.

To run or re-verify owner setup manually on an existing installation whose
credentials are not yet in custody, place your administrator credentials in the
owner-only workspace file `.stackkit/setup/media-owner.json` (`0600`).

```json
{
  "username": "<your administrator name>",
  "password": "<your unique password>"
}
```

Keep credential values out of command arguments, receipts and chat messages.
On a fresh installation with an unfinished startup wizard, include
`--complete-onboarding` so Jellyfin finishes startup before StackKits binds
the bundled Pocket ID SSO plugin (`stackkit-media`, `jellyfin-plugin-sso`
`5.1.1`).

```sh
stackkit setup media --credentials-file .stackkit/setup/media-owner.json --owner-approve --complete-onboarding --json
```

Omitting `--credentials-file` uses `.stackkit/setup/media-owner.json`. Without
`--complete-onboarding`, an unfinished Jellyfin startup wizard remains
unfinished and Pocket ID SSO is not configured yet (status stays `waiting` /
`configured` until onboarding completes). Once the startup wizard is complete
(either via `--complete-onboarding` or through the private Media browser
route), you may run setup without `--complete-onboarding` to verify the
administrator and apply or re-verify Pocket ID SSO.

The action checks the exact applied Plan, container identity and pinned
Jellyfin version (`12.4.0`), initializes the startup user without using any
default password, signs in, reads back administrator policy, configures the
bundled Pocket ID SSO plugin (`owners`/`admins` -> Jellyfin administrator,
`household` -> ordinary user, existing account links and app-local recovery
passwords preserved), and logs out its temporary session
(`POST /Sessions/Logout`). Retry an interrupted run with its reported
`--operation-id`.

Major-version transitions and uncustodied pre-12.1 Jellyfin data are blocked by
the Jellyfin upgrade guard before runtime or identity mutation; rollback across
major versions requires a full stopped `/config` restore with the matching prior
release pin (see `docs/JELLYFIN_SSO_AND_UPGRADE.md`).

## Storage permissions and media imports

Media bytes stay owner-custodied and mounted read-only at `/media` so Jellyfin
can scan and stream without modifying or deleting source files. Configuration
(`/config`) and transcoding cache (`/cache`) stay in separate writable volumes.

- **Existing host directory** — Set `storage.mediaRoot` in the StackSpec to an
  existing absolute directory on the execution host (for example
  `/srv/household-media`) before running `validate`, `generate`, `plan` and
  `apply`. StackKits binds that directory read-only at `/media` and never
  creates it, repairs permissions or infers container UID/GID access. A missing
  or unreadable directory fails delivery closed. Keep adding media through your
  normal host storage tools.
- **Named library volume** — Leave `storage.mediaRoot` unset to retain the
  local Docker named volume (`jellyfin-library`), still mounted read-only at
  `/media`.
- **Single-file import (named volume only)** — Place one regular audio or video
  file directly in workspace `media-import/` on the runtime host (`.mp4`,
  `.mkv`, `.webm`, `.mov`, `.m4v`, `.mp3`, `.flac`, `.wav`, `.ogg`, `.opus` or
  `.m4a`) and run setup with `--media-file`.

```sh
stackkit setup media --credentials-file .stackkit/setup/media-owner.json --owner-approve --complete-onboarding --media-file media-import/clip.mp4 --json
```

This import rejects host-bound `storage.mediaRoot` directories, stores bytes
under their content hash in `/media/Imports`, registers that library in
Jellyfin and requests a scan. Repeating identical bytes is idempotent, while
conflicting files or symlinks are refused. If library creation times out, retry
setup without deleting the setup journal so StackKits observes the existing
library before resuming the scan.

## Access, backups and first owner check

- **Household access** — Pocket ID SSO binds `owners` and `admins` to admin
  roles and `household` to regular users, with per-app household grants managed
  through `stackkit user apps <username> --app media --owner-approve`. For the
  Jellyfin app the person chooses **Phone app** next to Media in the Homelab
  Hub, enters that address in the app, chooses Quick Connect there and
  confirms its code in Jellyfin.
- **Backups and recovery** — StackKits backs up `/config` (`jellyfin/config`,
  `config` class). Both `/cache` and `/media` are excluded from StackKits
  backups and need an independent recovery source for media bytes. Check
  coverage with `stackkit backup status --json` and stage recovery drills with
  `stackkit backup restore sha256:<snapshot-anchor-id> --owner-approve --json`.
- **First owner check** — Play an owner-provided media file on an intended
  client, confirm playback persists after a container restart, and confirm an
  unauthenticated caller is denied at the route gate. Container health and
  setup receipts do not prove client playback, hardware transcoding, bandwidth
  or recovery. Jellyfin exposes a REST API, not a product MCP server.
