---
name: dev-ci-workflows
description: Operate host-Docker-socket-free self-hosted CI/CD (Woodpecker CI or Forgejo Actions Runner) in Dev.
---

# Dev CI/CD Workflows

The `dev.ci-workflows` capability deploys the `dev-ci` workload with two
host-Docker-socket-free alternatives:

- **Woodpecker CI (`woodpecker`, default):** Woodpecker CI v3 control plane
  (`woodpecker-server`) paired with a gVisor (`runsc`) local-backend agent
  (`woodpecker-agent`, `WOODPECKER_BACKEND=local`).
- **Forgejo Actions Runner (`forgejo-runner`, alternative):** GitHub
  Actions-compatible runner executing inside a gVisor (`runsc`) sandbox with
  Docker disabled (`container.docker_host: "-"` and `linux-host:host` label).

## Security and custody boundaries

- Neither alternative mounts `/var/run/docker.sock` or runs a privileged
  Docker-in-Docker daemon. Untrusted pipeline commands execute only inside the
  gVisor (`runsc`) user-space kernel boundary.
- Both require `runsc` registered with Docker; host preflight and compiler
  admission refuse hosts without `runsc`.
- **Woodpecker secrets & forge binding:** `agent-secret` (shared gRPC secret
  between server and agent), `forge-client`, and `forge-secret` (OAuth app
  credentials created in your Gitea or Forgejo instance) stay in StackKits owner
  custody. The agent never receives forge OAuth credentials. Set optional
  `forge-type` (`gitea` default, or `forgejo`) and `forge-url` (HTTPS origin;
  defaults to the sibling `https://dev.<domain>` route). `WOODPECKER_HOST` is
  bound automatically from the validated HTTPS delivery route.
- **Forgejo Runner secrets & bootstrap:** `registration-token` stays in
  StackKits owner custody. `dev.ci-workflows=forgejo-runner` requires
  `dev.git=forgejo`: selecting it joins `forgejo-internal`, enables
  `FORGEJO__actions__ENABLED=true` on Forgejo automatically, and registers the
  runner idempotently against `http://forgejo:3000` into `/data/.runner` on
  first start.
- **Backup scope:** Woodpecker server SQLite (`/var/lib/woodpecker`) and
  Forgejo Runner registration/config (`/data`) are backed up (`backup: true`).
  Agent workspaces (`/tmp/woodpecker`) and build caches (`/data/cache`) are
  ephemeral (`backup: false`).
- **Routing & machine auth:** Private HTTPS behind `forward-auth` (`local` or
  `remote-private`, never `public`; supported on Home / Modern Homelab kits).
  Interactive browser UIs stay behind TinyAuth forward-auth, while the LAN
  router exposes governed machine-authenticated sub-routers for Woodpecker
  webhooks (`POST /api/hook`, Ed25519-signed) and Gitea/Forgejo OAuth token
  exchange + token-authenticated API calls (`POST /login/oauth/access_token`,
  `/api/v1/*` with `Authorization`).
