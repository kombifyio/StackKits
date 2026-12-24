---
name: dev-opencode
description: Operate the sandboxed OpenCode Server (`opencode serve`) coding agent orchestrator alternative in Dev.
---

# Dev OpenCode Server

OpenCode Server (`dev.agent-orchestrator=opencode`) is the open-source,
model-agnostic coding agent orchestrator alternative to T3 Code / Workbench
host inside the `dev-workbench` workload.

## Security and custody boundaries

- Runs `ghcr.io/anomalyco/opencode` under the host's gVisor OCI runtime
  (`runsc`) with minimal PID 1 init (`init: true`) and **zero** host Docker
  socket access.
- Requires `runsc` registered in `/etc/docker/daemon.json` with
  `runtimeArgs: ["--network=host"]`; host preflight and compiler admission
  fail closed if absent.
- Served only over a private HTTPS route behind Kit-Traefik + `forward-auth`
  (`local` or `remote-private`, never `public`). The Owner opens it from the
  Homelab Hub on a connected device and signs in with the Homelab passkey.
- OpenCode's own password is minted on the server and presented by the Access
  Gate. Nobody enters it; do not look for one in the container log and do not
  set `OPENCODE_PASSWORD` by hand.
- Backup covers persistent state (`/var/lib/opencode`) and coding workspace
  (`/workspace`); `/var/cache/opencode` is explicitly excluded (`backup: false`).

## Verification

- Health probe: `GET /global/health` on port `4096` (returns HTTP 200).
- Provider API keys or local model endpoints are configured by the owner
  inside OpenCode's custodied state volume, never baked into CUE or skills.
