# Homepage Start Page

> Last verified: 2026-12-02

> **Status: contract, not rendered.** No current kit deploys Homepage. The
> v0.6 template that built and merged these files is removed. The contract
> below is what the Homepage application module
> ([ADR-0055](ADR/ADR-0055-declarative-app-module-v3-and-three-zone-lifecycle.md))
> has to implement.

The Homepage dashboard (`home.<domain>`) is the generated start page of a
StackKit. Its `settings.yaml`, `services.yaml`, `widgets.yaml`,
`bookmarks.yaml` and `docker.yaml` come from the StackKits service catalog, so
an apply rewrites them.

Catalog services are curated into household **Use-Case groups** (`Smart Home`,
`Media`, `Photos`, `Files`, `Monitoring`, `Security`, `Platform`) across two
tabs (`Home` and `Platform`), styled with the kombify dark/zinc clean header
and curated service icons, and paired with `kombify` and `StackKits`
bookmarks. Empty generated groups are omitted automatically.

This page describes the two layers that sit on top of that generated
configuration:

- the **overlay merge layer**, which carries the customizations a person or an
  agent adds, and
- the **live widgets**, which show live application state next to a tile
  without leaking plaintext API keys into OpenTofu state.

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

`services.yaml` adds a tile to an existing Use-Case group or creates a new group:

```yaml
Photos:
  Immich:
    description: My photos
Platform:
  "kombify Sites":
    href: https://sites.example.com
    description: Personal kombify Sites apps
Personal:
  "My Wiki":
    href: https://wiki.example.com
```

`Immich` is a generated tile in the `Photos` group, so the overlay only
overrides `description`; the link, icon, and Docker container health badge stay
as the catalog produced them.

`bookmarks.yaml` uses the same shape:

```yaml
Personal:
  "kombify Sites":
    href: https://sites.example.com
    abbr: KS
```

### Theme and layout

`settings.yaml` overrides the generated dashboard settings (`theme: dark`,
`color: zinc`, `headerStyle: clean`, `statusStyle: dot`, `useEqualHeights: true`,
`hideVersion: true`, and `Home` / `Platform` tabs):

```yaml
theme: light
title: My Homelab
layout:
  Photos:
    columns: 6
```

The `layout` is merged per layout group, so changing the column count of one
group keeps the other groups and their tab assignments intact.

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

## Tailored personalization fragment

Under bootstrap level `tailored`, the Tier-2b adapter
`personalize/homepage-tailoring` (`internal/engine/personalize_adapters.go`)
renders two managed fragments from the stack's brand projection into its own
directory, `/etc/stackkit/homepage/personalize/`:

- `settings.yaml`: the stack's display name as `title` and its Brand color
  mapped to Homepage's closed `color` palette;
- `services.yaml`: one group named after the stack with a Docker health tile
  per tailored workload (workload slug as container, no links);
- `logo.svg`: the Stack Identity logo, when the projection has one (see
  "Stack Identity logo" below).

Every value is escaped for YAML and carries no URL or CSS. The adapter
writes each file atomically, verifies it by readback, and on cleanup removes
only these files. It refuses a managed directory that overlaps the overlay
directory, so `/etc/stackkit/homepage/custom/*.yaml` is never written,
replaced or deleted. The `clean` and `identity` levels skip it; lowering the
level later stops future runs and leaves app data alone.

Folding these fragments into the generated configuration ahead of the overlay
(generated, then personalization, then overlay; the overlay still wins) is
the OpenTofu merge layer's job. That merge is not wired yet; once it is, it
serves `logo.svg` as Homepage's favicon.

### Stack Identity logo

A `stack_identity.v2` projection carries the closed mark a person chose in
kombify Cloud (monogram, generated or symbol) and, for monogram letters, the
wordmark face and case. StackKits renders that mark on the node
(`resolvedplan.BrandProjection.LogoSVG`, `internal/resolvedplan/brand_logo.go`)
as a 512 by 512 SVG on a 100 unit view box: the light appearance, without
shadows, byte for byte the file Cloud serves at
`/api/v1/stack-identity/logo.svg` (renderer `1`). Pure Go, no network, no
font and no person-authored SVG, URL or CSS: the only text a person chose is
the one or two monogram letters, escaped. The same projection always yields
the same bytes, so readback re-renders and compares.

| Target | Delivery |
| --- | --- |
| Hub (`internal/identity/home_hub_look.go`) | Logo, icons and manifest of the page people open, read from the applied plan |
| Pocket ID (`personalize/pocketid-branding`, Authority only) | Light and dark login logo and favicon (`PUT /api/application-images/logo` with `light=true` and `light=false`, `PUT /api/application-images/favicon`), and a background from the same colours. A picture a person uploaded stays |
| Applications | The logo and backgrounds each module takes, listed in [ADR-0055](ADR/ADR-0055-declarative-app-module-v3-and-three-zone-lifecycle.md#5-setting-an-application-up-for-its-household-tailored) |
| Base Hub (`personalize/base-hub-branding`) | `logo.svg` next to `branding.html`, which names it in `<meta name="stackkit-brand-logo">`. Nothing reads these files yet |
| Homepage (`personalize/homepage-tailoring`) | `logo.svg` next to `settings.yaml` and `services.yaml` |
| Homarr (`personalize/homarr-tailoring`) | `logo.svg` next to `branding.json`, which names it as `logoFile` |

A projection without a renderable mark (a `stack_identity.v1` fallback, or a
monogram without its wordmark) has no logo. Pocket ID then keeps its current
images; the managed fragment adapters remove a `logo.svg` an earlier run left
and report it as drift on readback. TinyAuth has no logo setting at its pin,
and Uptime Kuma takes only a raster status-page icon, so neither receives the
file. `internal/brandpicture` draws the same logo as PNG, and backgrounds in
light and dark, for applications that take no SVG.

## Live widgets & secret custody

Homepage can render a live widget inside a service tile. To prevent plaintext
API keys from entering OpenTofu state, StackKits **never** accepts application
widget credentials via OpenTofu variables or container `HOMEPAGE_VAR_*`
environment variables.

| Tile | Widget | Credential |
| --- | --- | --- |
| Traefik | `traefik` (routers, services, middleware) | none (internal network API) |

Traefik needs no credential because the StackKits Traefik exposes its API on
the internal network port, so its live widget is active out of the box and
preserved across overlay merges.

All authenticated applications (such as Immich, Jellyfin, Home Assistant, or
Uptime Kuma) render their curated icon and Docker Socket Proxy health badge by
default. Future authenticated per-app widgets will use node-local secret files
referenced through Homepage's `{{HOMEPAGE_FILE_<NAME>}}` placeholder
provisioned outside OpenTofu state.
