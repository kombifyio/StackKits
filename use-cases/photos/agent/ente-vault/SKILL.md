---
name: ente-vault
description: Operate a StackKits Photos installation that selected the Ente Photos alternative (photos=ente-photos) - first owner signup in the Ente web app, the verification code when no SMTP is configured, the official clients and the boundaries this alternative has. Do not invent Immich operations or a StackKits setup action for Ente.
---

# Ente Photos vault

StackKits can run Ente Photos as the Photos backend instead of Immich with the
Ente museum API server, the Ente web apps, PostgreSQL and a local
S3-compatible object store on standalone Compose only. Ente encrypts the photo
library end to end in its clients while the server keeps ciphertext and the
account keys stay in the client. Ente routes admit private-only exposure
(`local` or `remote-private`) over HTTPS port 443 at root path `/` with native
authentication across four lowercase sibling DNS origins (`photos`,
`photos-accounts`, `photos-api` and `photos-s3`), and public exposure is
refused.

## Selection

- Ente is an explicit alternative, for example
  `--use-case-alternative photos=ente-photos` on a native selection.
- The low compute tier selects Immich Lite, and standard and high select
  Immich. No tier selects Ente; choosing it is always deliberate.
- An existing installation keeps the alternative its StackSpec records. Never
  move a photo library between backends.

## First setup

1. After apply, direct the owner to open the Ente web app on the private Photos
   route from an enrolled device and create the first account there. It becomes
   the administrator of this instance when no `internal.admins` list is set.
2. Verification and login one-time codes stay strictly with the owner. This
   workload configures no SMTP, so museum does not send mail and writes
   one-time codes only to the `ente-museum` container log on the node. Direct
   the owner to read the log directly on the node and enter the code themselves
   in the Ente client. Never request, read, copy, relay or report one-time
   verification or login codes.
3. Remind the owner to save the recovery key or recovery phrase the client
   shows in their own secret storage. Without SMTP there is no email password
   reset, and the library is unrecoverable if both the account password and the
   recovery key are lost. Never request, copy, read or store recovery keys or
   passphrases. Prefer a passkey for routine family sign-in.
4. Install the official Ente clients from Ente's own distribution (Android and
   iOS stores, desktop apps for Windows, macOS and Linux as the module
   presentation lists them). In the client's self-hosted server setting enter
   the lowercase HTTPS API origin on the `-api` sibling host, then sign in. The
   primary host is the web app. The `-accounts` sibling host is the accounts
   app for passkeys, two-factor and family flows. The `-s3` sibling host is the
   object-store endpoint that clients receive as presigned URLs, so never ask a
   person to open it. All four hosts come from one valid multi-label ASCII DNS
   primary host with HTTPS port 443, root path `/`, native authentication and
   private (`local` or `remote-private`) exposure.
5. Registration starts open on a private route because
   `ENTE_INTERNAL_DISABLE_REGISTRATION` defaults to `"false"`. Create the
   owner account and intended household accounts first. The first account
   becomes admin, and later signups are ordinary accounts. After enrollment,
   recommend locking registration with `stackkit use-cases configure photos
   --setting disable-registration=true`, then `stackkit generate`,
   `stackkit plan` and `stackkit apply` (using `--output <candidate.json>`
   and the existing Advanced change-set flow on managed or multi-node stacks).
   Existing accounts keep signing in while registration is disabled. To enroll
   another household member later, temporarily set
   `disable-registration=false` through the same configure, generate, plan
   and apply cycle, then return it to `true`. Never edit container or rendered
   Compose files by hand, and never request, read, copy or report one-time
   codes, authenticator tokens or recovery keys.
6. Public album links are not part of this workload: the albums web app is
   not routed, and museum's default public-albums URL points outside this
   server. Share within the server (family or collection sharing) instead of
   promising a public link.

## Operate

- Use the normal lifecycle commands for this workload: `stackkit status` and
  `stackkit verify` with the same spec and resolved-plan arguments read the
  applied instance, `stackkit logs latest --json` reads the last run, and
  `stackkit backup status --json` shows the next snapshot.
- Ente has no StackKits setup action and no owner-bootstrap operation. Do not
  invent one, and do not run Immich setup drops against it.
- Use the canonical removal flow the CLI reports for the workload. Default
  removal retains data and custody; deleting the bound volumes needs the
  explicit deletion contract.

## Backup and recovery

- The workload backs up `ente-museum/data`, `ente-postgres/database` and
  `ente-s3/objects`. Use the lifecycle backup, which quiesces the workload,
  instead of copying live volumes.
- Keep the six custody secrets with the backup: database password, encryption
  key, hash key, JWT secret and S3 access and secret keys. The encryption key
  decrypts stored emails and metadata and the hash key matches email lookups;
  a restored database without them cannot be used. The JWT secret only
  invalidates sessions, and the S3 keys must match the object store.
- Restore with the workload stopped, from one point in time: the PostgreSQL
  database, then the S3 objects, then the museum data. Keep the original
  custody secrets, start the workload, sign in with a known account, open a
  known photo and run `stackkit verify`.
- The Photos package's committed cell and recovery sequence are Immich.
  Ente's restore is not a committed cell: do not present a restore as passed
  without its own receipt, and do not claim byte-identical media recovery
  before it is proven.

## Boundaries

- Ente has no Immich REST API here, so no Immich operation, album tool or
  hosted Photos pack applies. The Immich add-ons (Public Proxy, Kiosk, Power
  Tools) are Immich-only and are not installed beside Ente.
- Do not claim machine-learning search, face recognition or the Immich setup
  drops for Ente. Report what the selected alternative actually provides.
- StackKits never holds the Ente account passphrase or the client-side
  encryption keys. An agent never requests, reads, copies, relays or reports
  one-time verification or login codes, recovery keys, passphrases or custody
  secrets.
