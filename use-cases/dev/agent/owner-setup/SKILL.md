---
name: dev-owner-setup
description: Verify the custodied administrator of the applied Gitea or Forgejo workload.
---

# Dev owner login

After the existing standalone lifecycle applies Dev, use:

```sh
stackkit setup dev --owner-approve --json
```

The selected Gitea or Forgejo runtime already bootstraps `owner` with the
workload's `owner-password` and the local owner's email. Setup reuses that
custody, authenticates the current user through the admitted application API,
and requires the exact active administrator and email before recording the
existing Plan-bound setup result. It never creates or resets an account, mints
a token, or creates a credential file. Omit `--credentials-file` and
`--complete-onboarding`; no separate onboarding action exists.

An authentication or MFA refusal remains blocked. Correct the reported cause
without replacing the existing custody and retry with `--operation-id ID` when
resuming. This proof covers the local administrator login; Git push/clone,
Pocket ID SSO, CI workflows (`dev.ci-workflows`) and backup/restore remain
separate outcomes.

## Which host is installed

Dev has two executable alternatives of the same `dev` workload: **Gitea**
(default) and **Forgejo**. Read the applied Plan or `stackkit status` to see
which one this installation runs; the command above verifies whichever host the
Plan selected and nothing else. Do not call Gitea's endpoints on a Forgejo
installation or the reverse: both answer `/api/v1/user`, but the pinned
releases differ and the setup proof belongs to the applied workload. Neither
host has a product MCP; the observation is the admitted REST call only.

## Optional Layer-3 deployment synergy (Coolify)

Dev installs no CI runner and does not require Marketplace. When the optional
Marketplace use case (**Coolify 4.7.5+**) is also installed on the homelab,
Gitea or Forgejo repositories can deploy directly into Coolify's dedicated
`kombify-agent-apps` project through the engine-agnostic `layer3-extension/v1`
deploy seam:

```sh
stackkit coolify facade call --tool deploy --project kombify-agent-apps \
  --origin dev-git --name <app> --git-repo <repo-url> --git-branch main \
  --domain <host> --exposure local --execute --json
```

The same scoped contract is available via the `stackkit_coolify_deploy` MCP
tool when Marketplace custody is ready. Kit-Traefik owns HTTPS/443, TLS 1.3 and
Access Gate (`coolify-cookie-scrubber` strips auth cookies); unapproved new
public exposure fails closed (`D-2026-11-20-06`).

## Administrator API contracts

The API references for this check are
[Gitea 28.5.0 current user](https://github.com/go-gitea/gitea/blob/v28.5.0/routers/api/v1/user/user.go)
and [Forgejo 17.0.5 current user](https://codeberg.org/forgejo/forgejo/src/tag/v17.0.5/routers/api/v1/user/user.go).
Both return the authenticated user's ID, login, email, active/admin status and
login prohibition. Authentication policy remains owned by the application.
