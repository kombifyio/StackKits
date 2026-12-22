---
name: snappymail-webmail
description: Help the owner use SnappyMail webmail installed by StackKits for a mailbox they already have at an external provider - store the mail servers, verify the login and understand what is backed up - without handling their mail password.
---

# SnappyMail webmail

Choose `--use-case mail --use-case-alternative mail=snappymail`. SnappyMail
replaces Roundcube inside the Mail workload; it does not import Roundcube's
data. StackKits runs SnappyMail `v3.3.3.1` (digest-pinned) on a private route
(`local` or `remote-private` behind the homelab sign-in), as a client for a
mailbox the owner already has at an external provider. StackKits runs no mail
server: it creates no SMTP listener, no DNS or MX records and stores no mail.

## Verify the mailbox

Until the owner runs this owner-approved setup action, every login fails:
SnappyMail's unconfigured wildcard domain points at the container itself.

```sh
stackkit setup mail --credentials-file .stackkit/setup/snappymail-mailbox.json --owner-approve --json
```

The owner writes the private credentials file, readable only by the owner:

```json
{"imapHost":"imap.example.com","imapPort":993,"imapSecurity":"ssl","smtpHost":"smtp.example.com","smtpPort":587,"smtpSecurity":"starttls","email":"me@example.com","password":"<owner-provided>"}
```

- `email` is the full mailbox address. SnappyMail chooses the servers by its
  domain, so the action stores them as that domain (for example
  `example.com`) and removes the domain from SnappyMail's built-in disabled
  list.
- `imapSecurity` / `smtpSecurity` are `ssl` (implicit TLS) or `starttls`.
  They default only on the registered ports (IMAP 993 `ssl`, 143 `starttls`;
  SMTP 465 `ssl`, 587 `starttls`) and are required on any other port. Server
  certificates are always verified.
- The action stores the servers (never the password), signs in through
  SnappyMail's own login API with its connection token, signs out and
  confirms the session ended. If the login fails, the previous domain file
  and disabled list are restored.
- Use the provider's app password when the account has two-factor sign-in.
- Running it again for the same domain replaces the servers the same way.

Never ask the owner to paste a mailbox password into chat, and never repeat
one back. SnappyMail delays repeated failed logins.

## Administration

SnappyMail's own admin panel (`/?admin`) is reachable only behind the homelab
sign-in. Its first password is in `admin_password.txt` on the data volume;
StackKits does not read or reset it. Use the setup action above to change mail
servers instead of the admin panel, so the change is verified and reversible.

## Backups

StackKits backs up the `data` volume mounted at `/var/lib/snappymail`
(settings, contacts, PGP keys stored in SnappyMail and the stored mail
servers). It does not back up mail; that is the provider's responsibility.
Device setup documents (autoconfig, Apple profile) belong to the Roundcube
choice only.
