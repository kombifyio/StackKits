# kombify connector

The optional connector keeps one outbound connection from a server to the
kombify account it is paired with, so the owner's agents reach what the owner
allows on that server. StackKits installs and keeps it as a managed service on
every kit; on a Modern Homelab each server is paired on its own. It is off until
the owner pairs the server, and a homelab without a kombify account neither has
nor needs it.

Contract: `connector.cue`. The CLI embeds it and writes exactly the service it
declares.

## Owner console (root, on the server)

```sh
sudo stackkit connector pair      # asks for the pairing command kombify shows
sudo stackkit connector disable   # stops it and keeps the pairing
sudo stackkit connector enable
stackkit connector status         # presence, version and health only
sudo stackkit connector remove    # deletes the service and the pairing
```

- **Program:** the connector comes with the signed Homelab Guard release of a
  managed server. Its record there names version and SHA-256. StackKits checks
  them before it pairs or switches on; systemd then starts what the signed tree
  carries.
  Nothing downloads a connector.
- **Pairing:** a person pastes the pairing at a hidden prompt. The one-time
  token goes to the connector's environment once and is stored nowhere. A
  pairing made for another server is refused.
- **Rights:** the service runs as root with four file capabilities, a read-only
  system, no home directories and no devices. It writes only its own state and
  `/opt/stackkit`. Root with access to Docker stays powerful; the sandbox stops
  accidents and direct access, not a program that asks Docker to act for it.
- **Update:** a new Guard release brings a new connector, which restarts itself
  within a minute. A changed service follows with the next `stackkit apply`.
- **Removal:** `stackkit remove` deletes the service and keeps the pairing, as
  it keeps the homelab's data. `stackkit connector remove` deletes both.
