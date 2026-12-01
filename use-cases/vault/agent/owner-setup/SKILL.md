---
name: vault-owner-setup
description: Complete the owner-managed Vaultwarden account after a native StackKits apply without exposing the master password or client keys to StackKits.
---

# Vault owner setup

Native Architecture v2 can prepare the server-side owner invitation through
the bounded `vault-owner-invite` action. StackKits owns the digest-pinned
runtime, its route, backup intent and lifecycle evidence. The shipped Web Vault owns the personal account's master password,
derived encryption keys and encrypted vault contents.

## Before the first account

1. Finish the local `stackkit apply` and verify the selected Vaultwarden
   runtime. Use the exact Vault route from the current Plan and Apply output;
   do not substitute a guessed hostname, the StackKit `/mcp` endpoint, or a
   container-only address.
2. Open the Homelab Hub over trusted HTTPS, connect this device with your
   passkey, then open the Vault route. Its Hub launch signs a proof from the
   enrolled device and opens a host-only Vault session. Vault stays LAN/VPN
   unless the Owner opts in to remote access. The personal Web Vault session
   cannot open the Vaultwarden `/admin` panel.
3. Keep app-local public signups disabled. The native Vaultwarden bundle
   declares `SIGNUPS_ALLOWED=false`; if the administrator panel exposes the
   setting, confirm it remains disabled after the invitation is prepared.

## Invitation and personal account

The closed-signup default means that an administrator must invite the owner's
email before the first personal account can be created. Native Vault sign-in
also requires PocketID to have verified that address. Prepare PocketID's SMTP
delivery and the Vault invitation from the applied Plan with one private file.
Place it before `stackkit apply` for automatic setup, or run the setup command
afterwards:

```sh
stackkit setup vault --owner-approve --credentials-file .stackkit/setup/vault-owner.json --json
```

```json
{
  "email": "owner@example.com",
  "smtpHost": "smtp.example.com",
  "smtpPort": 587,
  "smtpFrom": "noreply@example.com",
  "smtpUser": "owner@example.com",
  "smtpPassword": "owner-custodied-smtp-password",
  "smtpTls": "starttls"
}
```

Use `smtpTls: "starttls"` for authenticated submission on port 587 or `"tls"`
for implicit TLS, commonly on port 465. StackKits refuses plaintext SMTP and
certificate-verification bypasses. `smtpUser` and `smtpPassword` must either
both be present or both be empty. `email` must be the exact signed local owner
email. `smtpFrom` is the sender your SMTP account is authorized to use; it may
differ from the owner email. Keep this file mode `0600`; the password is sent only to
PocketID's private configuration API and never enters the Plan, lifecycle
receipt, command output or repository.

The action authenticates the admin session from the exact signed Apply-bound
`secret://` custody, checks the pinned Vaultwarden release and closed signup
policy from the authenticated masked diagnostics, and reads back only the
bounded user id/status/enabled fields. It preserves PocketID's unrelated
identity settings while enabling email verification with verified SMTP TLS.
Open signups or domain signup exceptions block setup. It invites a missing
user, recognizes an existing invited or registered user, and fails for a
disabled user. It never reinvites an existing user. An invitation only creates
or confirms a server-side user record. It does not establish the owner's
master password, client key, or ability to decrypt a vault.

The native path has no supported command that prints or exports the Vaultwarden
admin token. `stackkit secrets materialize` only creates or reuses owner-bound
custody for declared local `secret://` references; it never emits the token.
If no signed Apply-bound custody is available, leave setup pending and report
the missing administrator handoff rather than copying or revealing the token.

When the setup result says `emailVerification: "pending"`, sign in to PocketID
as the exact owner, request the verification message from the account settings,
and follow the link delivered to that mailbox. PocketID binds the one-time
token to that authenticated subject and email. StackKits administrator custody
cannot confirm it for the owner. Re-run `stackkit setup vault`; continue only
when its signed result says `emailVerification: "verified"`.

Then complete registration with that email in the Web Vault through the Hub
on the enrolled device. Create the master password and client-side encryption
keys there.

## Native Vault clients (Hub-issued app OIDC session)

Native Vault clients that can attach a per-host request header can reach the
personal Vault route (never `/admin`) while keeping Hub enrollment and
revocation enforced at the Access Gate:

1. In the Homelab Hub on an enrolled device, open **App OIDC sessions**, pick
   the exact Vault host, and confirm with a fresh Pocket ID passkey assertion.
   The Hub issues a host-scoped bearer credential tied to that enrolled device
   and host (30 days, shown once as `skao1_...`, stored only as a SHA-256 hash;
   unlike DPoP it is not possession-bound per request, so treat it as a secret
   and revoke it if compromised).
2. Send that token in the `Stackkit-App-OIDC` header toward the Vault host;
   the router strips `Stackkit-App-OIDC` before Vaultwarden while preserving
   Vaultwarden's own `Authorization: Bearer` JWT. Sign in through Vaultwarden's
   Pocket ID SSO client (`stackkit-vault`) and unlock the vault locally with
   the master password.
3. Vault stays LAN/VPN-only unless the Owner opts in to remote access, `/admin`
   is always refused for `Stackkit-App-OIDC`, household group admission
   (`owners`/`admins`) is enforced fail-closed, and revoking the session, the
   enrolled device, or the account ends access immediately.
4. Stock Bitwarden Desktop, Mobile, and Browser Extension builds without custom
   request-header support have no supported native client path today (StackKits
   ships no local header-injecting forwarder). Use the Web Vault through the
   Hub launch on the enrolled device.

Never put a master password, recovery code, encrypted private key,
session token, or client key in a StackKits credential file, CLI/MCP argument,
generated artifact, issue, or repository. The break-glass admin token and the
personal Vault account are separate credentials and must never be treated as
interchangeable.

## Client acceptance

The owner should create a disposable test login item in the Web Vault,
save and sync it, lock the client, unlock it with the local master password,
and read the item back. Delete the disposable item afterwards. This is the
first evidence that the personal client can use its keys; `/alive`, an admin
session, or an admin user listing cannot replace this check. A successful
server-side registration still does not prove client decryption.

## Backup and isolated recovery

Confirm in the current Plan that the Vaultwarden `/data` volume is included in
the governed backup source. Check the authenticated backup history with:

```sh
stackkit backup status --json
```

If the plan has no current snapshot, create one through the owner-approved
native path:

```sh
stackkit backup run --json
```

Use a signed snapshot anchor to perform an isolated staging restore:

```sh
stackkit backup restore sha256:<snapshot-anchor-id> --owner-approve --json
```

An isolated restore receipt proves that the governed Vault data can be read
back into staging. It does not activate data, prove personal client login, or
replace the save/lock/unlock/read check above. Keep activation and any live
client recovery as separate owner-approved operations.

## Honest handoff state

Until an independent client-side acceptance result exists, report the stages
separately: runtime healthy, invitation pending or prepared, PocketID owner
email confirmation pending or verified, personal account setup pending or
registered by server metadata, client decrypt/read check pending or verified,
and backup/isolated-restore evidence pending or verified. The native receipt
records only invitation preparation and PocketID's confirmation readback; it
cannot claim personal vault registration, client decryption, or usability is
complete.
