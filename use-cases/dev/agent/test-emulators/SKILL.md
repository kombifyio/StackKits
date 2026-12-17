---
name: dev-test-emulators
description: Operate Linux KVM-gated ephemeral test emulators (Redroid Android, dockur/windows) and headless Chromium/Playwright (Browserless) in Dev.
---

# Dev Test Emulators and Browser Grid

Under `D-2026-12-16-02`, automated UI and device verification uses dedicated
ephemeral targets instead of a standalone Guacamole stack:

- **`dev.test-devices=redroid` (default):** Ephemeral Android 16 container
  (`dev-test-devices`) reachable over private ADB (`5555/tcp`). Requires Linux
  `/dev/kvm` **and** Android binderfs/binder + ashmem (or Linux >= 5.18 memfd).
- **`dev.test-devices=dockur-windows` (alternative):** Ephemeral KVM Windows
  test VM (`dev-test-devices`) with built-in Web-VNC (`8006/tcp`) behind private
  Kit-Traefik `forward-auth`. Requires Linux `/dev/kvm`.
- **`dev.browser-testing=browserless` (default):** Stateless headless
  Chromium/Playwright grid (`dev-browser-testing`, port `3000`, `/active`).
  Runs as a **standard container** with **no `/dev/kvm` requirement**.

## Linux KVM and binder preflight

Host preflight (`stackkit host preflight`) and compiler admission fail closed
before Apply when a required kernel interface is missing:

- **`/dev/kvm` absent or inaccessible:** Enable Intel VT-x / AMD-V (or nested
  virtualization on the hypervisor), load `kvm_intel` or `kvm_amd`, and grant
  read/write access to `/dev/kvm` — or disable with
  `--use-case-capability dev.test-devices=off`.
- **Android binder/ashmem missing (Redroid):** Install
  `linux-modules-extra-$(uname -r)` and load
  `modprobe binder_linux devices="binder,hwbinder,vndbinder"` (or mount
  `binderfs` at `/dev/binderfs`), or switch to `dev.test-devices=dockur-windows`.

## Ephemeral storage and private routing

- All emulator disks (`redroid` `/data`, `dockur/windows` `/storage`) and
  `browserless` are explicitly ephemeral and excluded from backup
  (`backup: false`, `backupRestore: false`). Never store durable owner data
  inside a test emulator.
- All three targets are private-by-default (`local` or `remote-private`, never
  `public`). Browserless authenticates Playwright/WebSocket clients with its
  custody `TOKEN` (`ingressAuth: "native"`).
