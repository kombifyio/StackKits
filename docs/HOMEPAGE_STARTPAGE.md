# Homepage Start Page

> Last verified: 2026-11-29

The Homepage dashboard (`home.<domain>`) is the IaC-managed start page of a
StackKit. Its `settings.yaml`, `services.yaml`, `widgets.yaml`,
`bookmarks.yaml` and `docker.yaml` are generated from the StackKits service
catalog, so a `stackkit apply` rewrites them.

This page describes the two layers that sit on top of that generated
configuration:

- the **overlay merge layer**, which carries the customizations a person or an
  agent adds, and
- the **live widgets**, which show live application state next to a tile.

Both are declared as the module contract in
[`modules/homepage/module.cue`](../modules/homepage/module.cue) under
`services.homepage.config`. Downstream Homelab and agent tooling reads that
block; it is the single source of truth for the paths and the schema.

## Overlay merge layer

The overlay lives in one directory on the server that runs the dashboard:

```
/etc/stackkit/homepage/custom/
```

The StackKit creates the directory on the first apply and **never writes into
it**. Everything a person or an agent puts there survives every
`stackkit apply`, every rollout and every template regeneration. The overlay is
read at apply time and merged into the generated configuration, so the result
is the generated configuration plus the customizations — never a replacement.

The overlay is read from the host that runs the apply:

- In **Standard Mode** the StackKits CLI and the dashboard run on the same
  server, so the overlay directory is the directory on that server.
- In **Advanced Mode** the apply runs on the StackKits control host while the
  dashboard runs on a managed node. The control host therefore needs the
  overlay files; Homelab Runtime owns that delivery, and the overlay path in
  `modules/homepage/module.cue` tells it where to put them.

| File | Shape | Merge |
| --- | --- | --- |
| `services.yaml` | `map[group]map[service]attributes` | Per group and per service. |
| `bookmarks.yaml` | `map[group]map[bookmark]attributes` | Per group and per bookmark. |
| `settings.yaml` | `map[setting]value` | Per setting; `layout` merges per layout group. |
| `widgets.yaml` | `list[widget]` | Per widget type. |

The overlay wins over the generated configuration for every key it names, and
every key it does not name is left alone.

### Custom tiles and bookmarks

`services.yaml` adds a tile to an existing group or creates a new group:

```yaml
Applications:
  "kombify Sites":
    href: https://sites.example.com
    description: Personal kombify Sites apps
  Immich:
    description: My photos
Personal:
  "My Wiki":
    href: https://wiki.example.com
```

`Immich` is a generated tile, so the overlay only overrides `description`; the
link, the container and the live widget stay as the catalog produced them.

`bookmarks.yaml` uses the same shape:

```yaml
Personal:
  "kombify Sites":
    href: https://sites.example.com
    abbr: KS
```

### Theme and layout

`settings.yaml` overrides the generated dashboard settings:

```yaml
theme: light
title: My Homelab
layout:
  Applications:
    columns: 6
```

The `layout` is merged per layout group, so changing the column count of one
group keeps the other groups intact.

### Widgets

`widgets.yaml` takes the same list-of-single-key-mappings shape as the
generated file. The overlay replaces the options of a generated widget of the
same type and adds every type the generated configuration does not have. The
generated widgets keep the order the service catalog produced them in, and a
widget type only the overlay knows is appended after them:

```yaml
- resources:
    cpu: false
- greeting:
    text_size: lg
```

### Failure behaviour

- An overlay file that does not exist is not an error. The generated
  configuration is used unchanged.
- An overlay file that is not valid YAML fails the apply closed, so a broken
  customization never silently disappears from the start page.

## Live widgets

Homepage renders a live widget inside a service tile. The StackKits wires one
for every enabled application that Homepage supports natively:

| Tile | Widget | Credential |
| --- | --- | --- |
| Immich | `immich` (photos, videos, storage) | `IMMICH_API_KEY` |
| Jellyfin | `jellyfin` (sessions, now playing) | `JELLYFIN_API_KEY` |
| Traefik | `traefik` (routers, services, middleware) | none |

A credential is never part of the generated YAML. The generated widget carries
Homepage's native placeholder and the container receives the value through the
container environment:

```yaml
widget:
  type: immich
  url: http://immich:2283
  key: "{{HOMEPAGE_VAR_IMMICH_API_KEY}}"
```

Set the credential as an OpenTofu variable. The variables are sensitive and
default to empty:

```hcl
homepage_immich_api_key   = "…"
homepage_jellyfin_api_key = "…"
```

**A widget whose credential is empty is not rendered at all.** The service
keeps its plain Docker health tile instead of showing a broken widget, and the
container does not receive an empty credential.

Traefik needs no credential: the StackKits Traefik exposes its API insecurely
on the internal port, which is where the widget reads it from.

If a deployment delivers the credential as a secret file instead of an inline
value, Homepage's `HOMEPAGE_FILE_<NAME>` placeholder reads the file contents.
The StackKits template uses the `HOMEPAGE_VAR_<NAME>` pattern; a deployment
that wants the file variant sets the same variable to the file path and
switches the placeholder in the overlay.

## Verifying the merge

The merge is a deterministic check that needs no cluster:

```bash
mise run check:homepage-overlay
```

It evaluates the merge block of the canonical OpenTofu template against
fixtures and asserts that a simulated re-apply keeps the custom tiles, the
bookmarks and the live widgets intact, that the generated configuration stays
correct, and that no credential ever reaches the generated YAML.
