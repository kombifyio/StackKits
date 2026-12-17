---
name: media-emby-setup
description: Guide the owner through Emby's private first-run wizard and run owner-approved StackKits verification of the administrator and read-only media library without storing Emby credentials.
---

# Emby administrator

This skill applies when the `media` workload selects the `emby` alternative
(pinned `docker.io/emby/embyserver:4.10.0.40`, port `8096`, health
`/emby/System/Ping`). Read `stackkit status` or the applied Plan first. If
`jellyfin` is selected instead, use [owner-setup](../owner-setup/SKILL.md).

Run lifecycle commands in order — `stackkit validate`, `stackkit generate`,
`stackkit plan`, `stackkit apply`, `stackkit verify`.

## First-run wizard (owner step)

Automatic Tier-2 setup never creates an Emby account, never generates an Emby
password and never completes the wizard. After `stackkit apply` reports Emby
healthy, `emby-owner-bootstrap` stays pending (`owner-input-required`) until
the owner completes Emby's own wizard.

1. Open the private Media HTTPS route through the kit forward-auth login
   (Pocket ID and TinyAuth).
2. Complete Emby's first-run wizard and create the first administrator account.
   Emby has no default credentials.
3. Add `/media` or a subfolder under `/media` to at least one library.
4. Keep Emby's own remote access off so traffic stays behind the kit route
   policy.

Some native TV and mobile client features require an Emby Premiere licence.
Only the owner can review upstream terms or purchase a licence. Emby has no
native Pocket ID OIDC integration in StackKits — Pocket ID and TinyAuth guard
the route while Emby users remain app-local.

## Owner-approved verification

After finishing the wizard, place the administrator credentials chosen in the
wizard into the owner-only workspace file `.stackkit/setup/media-owner.json`
(`0600`).

```json
{
  "username": "<your Emby administrator name>",
  "password": "<your Emby administrator password>"
}
```

Keep credential values out of command arguments, receipts and chat messages.
Run the read-only verification action.

```sh
stackkit setup media --credentials-file .stackkit/setup/media-owner.json --owner-approve --json
```

Omitting `--credentials-file` uses `.stackkit/setup/media-owner.json`. Never
pass `--complete-onboarding` or `--media-file` — both are refused for Emby.
Never invent a command that creates an Emby user or completes the wizard.

Against the pinned `4.10.0.40` API, `emby-owner-bootstrap` performs read-only
verification and session cleanup.

- Checks `GET /emby/System/Info/Public` for exact version `4.10.0.40`.
- Signs in via `POST /emby/Users/AuthenticateByName` and reads back
  `GET /emby/Users/{Id}` to confirm administrator policy.
- Reads `GET /emby/System/Configuration` to confirm `IsStartupWizardCompleted`
  is true (Emby `4.10.0.40` omits this field from `PublicSystemInfo`).
- Reads `GET /emby/Library/VirtualFolders/Query`, requires a complete item list
  (`TotalRecordCount`) and confirms at least one library binds `/media` or a
  subfolder under `/media`.
- Revokes its temporary session via `POST /emby/Sessions/Logout` before
  recording the signed setup result.

The signed result records only version, administrator identity check, wizard
completion, library count and read-only binding. No password, token, library
name or library path enters lifecycle evidence. StackKits stores no persistent
Emby credential or API key for agents.

## Storage permissions, backups and first owner check

- **Storage permissions** — Set `storage.mediaRoot` in the StackSpec to an
  existing readable host directory before `validate`, `generate`, `plan` and
  `apply` to bind it read-only at `/media`. StackKits never creates the
  directory, changes ownership or permissions, or infers container UID/GID
  access. A missing or unreadable path fails delivery closed. Omitting
  `storage.mediaRoot` retains the local named volume. Emby has no CLI
  `--media-file` import, so add files to your host media source with normal
  host storage tools.
- **Backups and recovery** — StackKits backs up `/config` (`emby/config`,
  `config` class). The `/media` mount is excluded and owner-custodied, so keep
  an independent backup of media bytes. Verify coverage with
  `stackkit backup status --json` and stage drills with
  `stackkit backup restore sha256:<snapshot-anchor-id> --owner-approve --json`.
  Emby is not in the package's committed recovery cell, so record its restore
  receipt separately.
- **First owner check** — Play an owner-provided file from `/media` on an
  intended client, repeat after a container restart, and confirm an
  unauthenticated caller is denied at the route gate. Container health alone
  never proves administrator setup, client compatibility, transcoding or
  recovery.
