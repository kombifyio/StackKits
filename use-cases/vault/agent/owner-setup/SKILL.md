---
name: vault-owner-setup
description: Complete the owner-managed account of the installed vault after a native StackKits apply - Vaultwarden invitation and personal account, or Passbolt CE first-administrator registration - without exposing a master password, passphrase or client keys to StackKits.
---

# Vault owner setup

## Which vault is installed

Vault has two executable alternatives of the same `vault` workload.

| Installed alternative | How the owner gets in | What StackKits does |
| --- | --- | --- |
| **Vaultwarden** (default) | The owner finishes the encrypted personal account in the Web Vault and uses official Bitwarden clients. | Prepares the invitation with `stackkit setup vault` and reads back only bounded user fields. |
| **Passbolt CE** | The owner chooses **Create your account** at the vault in the Homelab Hub and completes registration in the Passbolt browser extension, which creates the OpenPGP key locally. | Has Passbolt make the owner's administrator account and shows its one-time link in the Hub after a passkey. StackKits keeps no Passbolt credential. |

Read the applied Plan or `stackkit status` first. Follow **only** the section for
the installed alternative. Do not run `stackkit setup vault`, the Vaultwarden
admin flow or a Bitwarden client against a Passbolt installation, and do not
describe Passbolt as having a Vaultwarden-style invitation, master password or
`/admin` panel. Passbolt CE has no SSO (SSO is a Passbolt Pro feature). Pocket
ID (TinyAuth forward-auth) guards the route only, and Passbolt accounts keep
their own OpenPGP keys and passphrases.

## Passbolt CE first administrator

Send the owner to the Hub first: on a computer, in a browser with the official
**Passbolt browser extension**, open Passbolt once and sign in to the homelab if it
asks, then choose **Create your
account**, confirm with the passkey and open the link. The link works once; the
Hub makes a new one until the owner has opened it, and only the newest one works.
Afterwards, or when Passbolt ever had another user, there is no button; a
container from before this way gets it with the next Apply. Continue with step 4 below.

The steps on the host are for a home whose Hub cannot be opened. StackKits stores no
Passbolt account credential and verifies no Passbolt login. Never invent a StackKits command that creates, resets, or reads back a
Passbolt account, never put a Passbolt passphrase, private key, Recovery Kit, or
activation or recovery link in a StackKits file, CLI or MCP argument, log, or chat
message, and never claim a Passbolt login succeeded when only the container is
healthy.

### Image contract and why `docker exec` must source `/etc/environment`

The pinned StackKits Passbolt CE runtime uses `docker.io/passbolt/passbolt:5.16.0-1-ce-non-root`
with `docker.io/library/mariadb:11.8.9`.

- **Already non-root (`www-data`, UID 33)** — the container runs directly as
  `www-data` on internal HTTP port `8080` with `PASSBOLT_SSL_FORCE=false`
  because Traefik terminates TLS, `PASSBOLT_PLUGINS_SELF_REGISTRATION_ENABLED=false`
  so public self-registration stays disabled, and `APP_FULL_BASE_URL` bound from
  the validated HTTPS delivery route without a trailing slash. **Do not use
  `su -m ... www-data`** from Passbolt's root-image docs because `su` fails
  inside the `-non-root` image.
- **Source `/etc/environment` in Bash** — at container startup,
  `/docker-entrypoint.sh` resolves `DATASOURCES_DEFAULT_PASSWORD_FILE` (when
  running under native Docker `_FILE` secrets) into `DATASOURCES_DEFAULT_PASSWORD`,
  imports `/etc/passbolt/gpg/serverkey*.asc` into `$GNUPGHOME`
  (`/var/lib/passbolt/.gnupg`), derives `PASSBOLT_GPG_SERVER_KEY_FINGERPRINT`,
  and writes the resolved Bash `declare -p` environment to `/etc/environment`
  (mode `0600`, owned by `www-data`). Because CakePHP reads
  `DATASOURCES_DEFAULT_PASSWORD` (not `*_FILE`) and
  `PASSBOLT_GPG_SERVER_KEY_FINGERPRINT`, a bare `docker exec` without sourcing
  `/etc/environment` loses the server GPG fingerprint and (under `_FILE` secret
  delivery) the database password. Use `bash -c 'source /etc/environment && ...'`
  instead of POSIX `/bin/sh`, which cannot parse `declare -x`.

### Fresh installation activation (works without SMTP)

1. Finish `stackkit apply`, confirm the Vault route from the applied Plan or
   `stackkit status`, and verify the Passbolt container is healthy (for example,
   locate the running container on the host with
   `docker ps --filter label=com.docker.compose.service=passbolt`).
2. **Without the Hub, the operator runs `register_user` on the host** (an agent must not run
   this with real user data or capture its output).

   ```sh
   docker exec <passbolt-container> bash -c \
     'source /etc/environment && /usr/share/php/passbolt/bin/cake passbolt register_user -u "<owner-email>" -f "<first-name>" -l "<last-name>" -r admin'
   ```

   **No SMTP is required for this step.** Passbolt's `EmailSender` enqueues
   outbound messages into MariaDB (`email_queue`) asynchronously rather than
   blocking on SMTP, and `register_user` prints the one-time HTTPS setup URL
   (`https://<vault-host>/setup/start/<user-id>/<token>`) directly to the
   operator's terminal using `APP_FULL_BASE_URL`. Unsent notifications stay in
   `email_queue` until an administrator optionally configures SMTP inside
   Passbolt's own Administration → Email Server settings.
3. **Establish the route session first** — in a browser on an enrolled device
   with the official **Passbolt browser extension** installed, open the Homelab
   Hub over trusted HTTPS and sign in to the Vault route so the browser
   holds an active Pocket ID and TinyAuth forward-auth session on the Vault host.
4. **Complete registration in the extension** — open the one-time setup URL in
   that same browser profile. The Passbolt extension generates the
   administrator's OpenPGP keypair locally, asks for a passphrase, and offers
   the **Passbolt Recovery Kit** (armored private key). Save the Recovery Kit
   offline in operator custody. Neither the passphrase, the private key, nor the
   one-time link ever reaches StackKits.
5. **Client acceptance** — create a disposable test secret in Passbolt, save it,
   sign out or lock the Passbolt extension, unlock it with the passphrase, read
   the secret back, and delete the disposable item. `/healthcheck/status.json`
   only proves the web container and MariaDB respond and never proves account
   activation or client decryption.

### Team members, second devices, and recovery without SMTP

- **Adding team members without SMTP** — the operator can create each additional
  member with `register_user` using `-r user` (instead of `-r admin`) and hand
  the printed one-time link directly to that person out-of-band. Each user
  signs in to the Vault route first and creates their own OpenPGP key and
  Recovery Kit in their own Passbolt browser extension. Once SMTP is configured
  inside Passbolt's own Admin UI, admins can also invite users from the Web UI.
- **Reinstalling the extension, adding a browser, or recovering an account without SMTP** —
  Passbolt recovery requires **both** the user's own **Recovery Kit** (private
  OpenPGP key) plus **passphrase** and a one-time recovery link. Without SMTP,
  self-service email delivery cannot send that link, so the operator generates it
  directly on the host with the command below.

  ```sh
  docker exec <passbolt-container> bash -c \
    'source /etc/environment && /usr/share/php/passbolt/bin/cake passbolt recover_user -c -u "<user-email>"'
  ```

  `-c` (`--create`) creates a fresh active recovery token and prints
  `https://<vault-host>/setup/recover/start/<user-id>/<token>` (omitting `-c`
  only reads an existing unexpired token). The user signs in to the Vault route
  through the Hub first, opens the link in the Passbolt browser extension, and
  imports their Recovery Kit with their passphrase.
- **Zero-knowledge boundary** — Passbolt CE encrypts vault items client-side with
  each user's OpenPGP key. If a user loses both their browser key and their
  Recovery Kit (or forgets the passphrase), neither a Passbolt administrator nor
  StackKits can decrypt that user's private items.
- **Client access boundary** — because the Passbolt CE route is guarded by
  TinyAuth forward-auth (`ingressAuth: "forward-auth"`) and has no native SSO or
  `Stackkit-App-OIDC` route bypass, the supported client path is the browser
  with the official Passbolt browser extension through the enrolled Hub session.
  Stock Passbolt mobile and desktop apps cannot complete TinyAuth forward-auth on
  this route.

### Passbolt CE backup and consistent 3-volume restore

Passbolt's server state spans **three** backed-up volumes quiesced together
under `hook/quiesce-stop`.

- `passbolt-mariadb/database` (`/var/lib/mysql`, backup class `database`)
- `passbolt/gpg` (`/etc/passbolt/gpg` — `serverkey.asc`, `serverkey_private.asc`, backup class `secret-material`)
- `passbolt/jwt` (`/etc/passbolt/jwt` — `jwt.key`, `jwt.pem`, backup class `secret-material`)

Check backup history and run snapshots or isolated staging restores with the
same StackKits commands (`stackkit backup status --json`, `stackkit backup run --json`,
`stackkit backup restore sha256:<snapshot-anchor-id> --owner-approve --json`).
Always restore all three volumes from the **same** quiesced snapshot before
starting Passbolt.

- If `/etc/passbolt/gpg` is missing or regenerated independently of the
  restored database, `/docker-entrypoint.sh` generates a new server OpenPGP key,
  causing every existing Passbolt browser extension to fail with a server-key
  fingerprint mismatch.
- When all three volumes are restored together and the container starts,
  `/docker-entrypoint.sh` automatically imports `serverkey.asc` and
  `serverkey_private.asc` into `$GNUPGHOME`, recomputes
  `PASSBOLT_GPG_SERVER_KEY_FINGERPRINT`, preserves `jwt.key` and `jwt.pem`, runs
  `cake passbolt migrate --no-clear-cache` plus cache clear, and writes
  `/etc/environment`.
- After an owner-approved live restore activation, the operator can verify
  server health inside the container with the command below (restart the
  container if GPG files were placed out-of-band so `/docker-entrypoint.sh`
  recomputes `PASSBOLT_GPG_SERVER_KEY_FINGERPRINT`, or run `cake passbolt
  keyring_init` when `/etc/environment` already carries the matching
  fingerprint, and optionally run `cake passbolt datacheck`).

  ```sh
  docker exec <passbolt-container> bash -c \
    'source /etc/environment && /usr/share/php/passbolt/bin/cake passbolt healthcheck --gpg --database --jwt'
  ```

  Finish with the Passbolt browser extension unlock and disposable-item decrypt
  check above to verify the server fingerprint matches and client decryption
  still works.

## Vaultwarden: owner setup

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
   enrolled device and opens a host-only Vault session. A homelab with a
   way in from outside opens the vault away from home the same way; a
   local-only homelab keeps it on the home network. The Vaultwarden `/admin`
   panel opens in the same way for owners and admins only, and still asks for
   its own admin token. The Owner reads that token in the Hub: **Show admin
   login** at the vault, then the passkey. A device that came back by passkey
   alone opens the panel after 24 hours, and a device that no other one confirmed
   shows the token after 24 hours.
3. Keep app-local public signups disabled. The native Vaultwarden bundle
   declares `SIGNUPS_ALLOWED=false`; if the administrator panel exposes the
   setting, confirm it remains disabled after the invitation is prepared.

## An existing Vaultwarden on this server

A person who already runs Vaultwarden in a container of its own on this server
can bring its data along instead of starting with an empty vault. Do this
**before** anybody creates an account in the installed vault; an import never
mixes two vaults.

1. `stackkit app own --from-container <container> --into vault --phase plan --json`
   changes nothing and says whether it is possible. Show the person every refused
   and changed row in plain words. Two refusals the person can clear in the old
   vault: the owner's account there must have the homelab owner's e-mail address,
   and a second factor must be an authenticator app, because a security key, Duo
   or YubiKey belongs to the old address.
2. Only after the person agrees, run `--phase adopt` with the `planDigest` of that
   plan, a new `--operation-id` and `--owner-approve`. The old vault stops for
   good and there is no vault for about the time the plan names. On any failure
   the old one runs again and the installed one is empty as before.
3. The person then signs in through the Hub with the **same e-mail address and
   master password** as before. No account is created and nobody is invited.
4. Every phone, computer and browser extension needs the **new address** (see
   [Native Vault clients](#native-vault-clients-hub-issued-app-oidc-session)) and
   a new sign-in there.
5. **Attachments** open only in the vault's web page, not in the apps.
6. Other people in the old vault keep their accounts. Each needs an account in
   this homelab to reach the vault, and then steps 3 to 5.

The old container stays, stopped. Within 7 days `--restore-original` returns to
it; entries saved since the import are then only in the second copy whose volume
the result names. `--release-original` removes the old container once the person
confirms and a backup ran after the import. Never delete its volume or folder for
the person: it is the last copy of the old vault. After a power cut in the middle,
StackKits refuses other changes with `application_import_open` until
`--restore-original` has run.

An agent never asks for the master password to check the result. Ask the person
to open one old entry and one old attachment in the web page.
Details and every refusal: `docs/OWN_APPLICATIONS.md`, "Bring an existing
Vaultwarden into the installed vault".

## Invitation and personal account

The closed-signup default means that an administrator must invite the owner's
email before the first personal account can be created. `stackkit apply` sends
that invitation by itself, without a mail server: the owner opens the vault
through the Homelab Hub, chooses **Create account**, enters the owner email and
sets a master password. Every other address is refused.

**Use single sign-on** works right after the setup too: the owner enters the
owner email, signs in with the passkey and sets a master password at the first
sign-in. Vaultwarden accepts only an address that PocketID calls confirmed.
`stackkit apply` confirms the owner's address there, because the signed owner
custody of this homelab names it. No mail is sent and nobody outside the
homelab is asked. Only the owner's own account gets this, and only while its
profile is unchanged. PocketID withdraws a confirmation when a person changes
the address in the own profile, and never gives one address to two people.
Nobody therefore reaches another person's vault by entering that person's
address.

Vaultwarden then remembers the owner by the PocketID account, not by the
address. When the homelab's sign-in address changes, the next `stackkit apply`
releases that link once, and the next sign-in sets it again. Every apply and
`stackkit retry-appsetup vault` check this again, also when the setup is already
done, for example after an older backup of the vault was restored.

A link to any other PocketID account stays, also one to an earlier account of
the same person. Vaultwarden then refuses single sign-on for this vault account,
and the person opens it with the email and the master password.

An owner who changed the address inside Vaultwarden keeps that account: setup
invites nobody else and warns. Single sign-on goes on opening it. Only after a
change of the homelab's sign-in address it would open another, empty account.
The owner then opens the vault with its email and master password, sets the
email to the owner's address again and runs `stackkit apply`. If the empty
account already exists, it has to be deleted first, because it holds that
address.

A mail server is optional. With one, PocketID can send mail, and every household
member without a confirmed address has to confirm it before the next sign-in. To
set it, replace the private file with one that also names the mail server and
run the setup command:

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

An agent never reads or prints the Vaultwarden admin token. The Owner reads it
in the Hub with the passkey (**Show admin login** at the vault), and it leaves the
server only encrypted to that browser. `stackkit secrets materialize` only creates or reuses owner-bound
custody for declared local `secret://` references; it never emits the token.
If no signed Apply-bound custody is available, leave setup pending and report
the missing administrator handoff rather than copying or revealing the token.

Complete the registration with that email in the Web Vault through the Hub on
the enrolled device. Create the master password and client-side encryption keys
there. This does not wait for a confirmed email.

A setup result with `emailVerification: "pending"` means that PocketID has not
recorded the owner's confirmation yet. Run `stackkit apply` again: it confirms
the address, repeats this setup and signs a new result. Single sign-on works
once the signed result says `emailVerification: "verified"`.

## Native Vault clients (Hub-issued app OIDC session)

Native Vault clients that can attach a per-host request header can reach the
personal Vault route (never `/admin`) while keeping Hub enrollment and
revocation enforced at the Access Gate:

1. In the Homelab Hub on an enrolled device, choose **Phone app** next to the
   vault and confirm with the passkey. The Hub issues a host-scoped bearer
   credential tied to that enrolled device and host, shown once as the last part
   of the address (`skao1_...`), stored only as a SHA-256 hash. It ends 30 days
   after its last use. Unlike DPoP it is not possession-bound per request, so
   treat it as a secret and revoke it if compromised.
2. Send that token in the `Stackkit-App-OIDC` header toward the Vault host;
   the router strips `Stackkit-App-OIDC` before Vaultwarden while preserving
   Vaultwarden's own `Authorization: Bearer` JWT. Sign in through Vaultwarden's
   Pocket ID SSO client (`stackkit-vault`) and unlock the vault locally with
   the master password.
3. The credential works at home and, unless the homelab is local-only, away
   from home. `/admin` is always refused for `Stackkit-App-OIDC`, household group admission
   (`owners`/`admins`) is enforced fail-closed, and revoking the session, the
   enrolled device, or the account ends access immediately.
4. Stock Bitwarden Desktop, Mobile, and Browser Extension builds take a server
   address instead of a header: the whole address the Hub shows,
   `https://<vault host>/stackkit-app/skao1_...`. The person enters it on the
   same device as the self-hosted server URL and signs in with the Vault e-mail
   and master password. The address is a secret of that device. Once revoked, or
   after 30 days without use, the app needs a new one. Attachments and single sign-on open
   in the Web Vault only. Passbolt's own apps have no supported path.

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

Until an independent client-side acceptance result exists, report each stage
separately and name the installed alternative:

- **Vaultwarden:** runtime healthy, invitation pending or prepared, PocketID
  owner email confirmation pending or verified, personal account setup pending
  or registered by server metadata, client decrypt/read check pending or
  verified, and backup/isolated-restore evidence pending or verified. The native
  receipt records only invitation preparation and PocketID's confirmation
  readback; it cannot claim personal vault registration, client decryption, or
  usability is complete.
- **Passbolt CE** — runtime healthy (`/healthcheck/status.json` plus MariaDB
  healthcheck), operator first-admin registration pending or completed outside
  StackKits (`register_user`, browser extension activation, and Recovery Kit
  stored offline), client decrypt and read check pending or verified in the
  Passbolt browser extension, and 3-volume (`passbolt-mariadb/database`,
  `passbolt/gpg`, `passbolt/jwt`) backup and isolated-restore evidence pending
  or verified. Because Passbolt CE setup is manual and holds no StackKits
  account credential, StackKits receipts can never claim first-admin creation,
  account recovery, or client decryption succeeded.
