---
name: nextcloud-office
description: Set up Nextcloud, verify Pocket ID sign-in and connect the optional Euro-Office editor on the same node.
---

# Nextcloud and Euro-Office

Choose Nextcloud with Euro-Office for collaborative editing. Keep Cloudreve for lightweight file sharing or choose OpenCloud for file-native storage. The archive is independent. A new selection does not move an existing installation or its data.

## Choose a composition

For a new archive with collaborative storage and editing, start in an empty workspace.

```sh
stackkit init basement-kit --catalog-defaults --owner-source=local --owner-email you@example.com --use-case files \
  --use-case-capability files.archive=paperless-ngx \
  --use-case-capability files.storage=nextcloud \
  --use-case-capability files.office=euro-office
```

This selects Paperless-ngx for OCR and search. Replace the archive flag with `--use-case-capability files.archive=papra` to choose Papra instead.

For collaboration without an archive, use a separate new workspace.

```sh
stackkit init basement-kit --catalog-defaults --owner-source=local --owner-email you@example.com --use-case files \
  --use-case-capability files.storage=nextcloud \
  --use-case-capability files.office=euro-office
```

For file sync alone, select `--use-case files --use-case-alternative files=nextcloud`. Preserve the owner's existing StackSpec when making changes. Never initialize over it. Euro-Office requires Nextcloud on the same node. Resolve placement conflicts before applying.

## Apply and verify setup

Run `stackkit validate`, `stackkit generate` and `stackkit plan` in that order. Confirm the selected applications, HTTPS origins, storage and node before an approved apply. In Standard Mode the application adapter is standalone Compose. Identity and tailored bootstrap run the eligible setup actions after apply. Clean bootstrap leaves them for the operator.

```sh
stackkit setup files --owner-approve --json
stackkit setup files-office --owner-approve --json
```

Run the second command only when the editor is selected. Configure the archive separately with its own setup procedure.

- The Files action checks the existing local administrator through OCS, sets up `oidc_login` 3.4.0 for Nextcloud 35.0.3 and verifies the redirect to Pocket ID with PKCE S256. It checks local administrator access again. Keep the home CA mounted and retain the local login for recovery. A redirect still requires the person to complete sign-in.
- The editor action checks the Document Server health and signed version, installs or enables `eurooffice` 11.0.7, reads back both internal URLs and runs `occ eurooffice:documentserver --check`. Requests between the applications use `http://euro-office/` and `http://nextcloud/` over the private peer network. Browser traffic uses the declared HTTPS origins. The editor validates JWTs using the same node-custodied value as the connector.
- Fresh setup downloads the pinned archives from GitHub on the node and validates their digests and contents. Existing compatible versions are preserved. Upgrade an older installed connector through the application before retrying. Resolve a conflicting identity provider explicitly. Never paste connector secrets into a command, report, URL or ticket.

## Confirm the result with a test document

Complete Pocket ID sign-in, upload a disposable document and open it in the editor. Have a second permitted account make a change, save, close both sessions and reopen the stored document. Confirm both changes and check that an unrelated account cannot view it. Record the applied revision, image digests, connector versions and observed results. In an authorized recovery window restore the test copy and reopen it. Track failed or untested steps separately from successful connector checks.
