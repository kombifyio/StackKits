# Homarr startpage alternative

Homepage remains the default at `https://home.<domain>`. Use Homepage for a
calm startpage generated from StackKits configuration. Choose Homarr instead
when you want to drag, resize, and edit widgets in the browser. Both offer a
dashboard, a homelab startpage, and a service overview. Homarr keeps board edits
in SQLite rather than in generated Homepage YAML. The StackKits Node Hub at
`https://base.<domain>` is separate and remains unchanged.

The [Homarr module contract](../modules/homarr/module.cue) is opt-in. It does
not change kit defaults or add a selectable native workload. A deployment of
this contract must assign the `home` route to exactly one startpage, not run
Homepage and Homarr behind the same hostname. Gateway catalog sync and runtime
admission are separate from this contract.

- Route Homarr through Traefik with TinyAuth backed by Pocket ID. Homarr keeps
  its own login and permissions for board editing. Neither service publishes a
  host port.
- Put the Docker Socket Proxy on the internal `homarr-discovery` network with
  Homarr as its only client. Homarr never mounts the socket. The proxy mounts it
  read-only, and its HTTP policy blocks Docker writes. Keep the proxy private:
  container inspection can disclose sensitive metadata. Homarr exposes the
  Docker inventory to Homarr administrators, not as a Docker control surface.
- The pinned Homarr image starts its entrypoint as root to prepare writable
  paths, then drops to UID/GID `1000` before starting the app. It cannot gain
  new privileges, and the entrypoint receives only the capabilities it needs
  for bootstrap. Setting a non-root container user would prevent that preparation.
- Persist `homarr-appdata` at `/appdata`. Supply the 64-hex-character
  `SECRET_ENCRYPTION_KEY` from secret custody and keep it with the matching
  SQLite/config backup. Do not commit or regenerate the key during restore.
