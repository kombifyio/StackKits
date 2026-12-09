# Cloud Kit

> Cloud single-environment homelab (1..N nodes, exactly one `main`) for VPS/cloud deployments with a public domain. Installer: `https://cloud.stackkit.cc`. CUE is the source of truth; OpenTofu output is generated.

> **Taxonomy (ADR-0026):** Cloud Kit is the
> **cloud** product profile derived from the shared `base.#StackBase` library —
> the cloud adaptation of [Basement Kit](../basement-kit/README.md) (installer
> `base.stackkit.cc`). It is a single-*environment* kit (one trust domain, one `main`), **not**
> Modern Homelab: a hybrid local+cloud deployment is **Modern Homelab**, and redundant
> control planes are selected through the kit-specific `addons/ha` realization. Legacy
> `context: cloud` is accepted only by the v1 migration layer; it does not create Cloud Kit
> identity or select canonical Architecture v2 behavior.

## What differs from Basement Kit

Cloud Kit shares ~90% of its definition with Basement Kit (the `foundation/` library). Its explicit
kit definition binds the cloud-specific networking, ingress, DNS, and TLS deltas. The old
`base/context.cue` path is compatibility input for v1 migration, not the product discriminator:

| Concern | Basement Kit | Cloud Kit |
|---|---|---|
| TLS | Kit CA with device enrollment for LAN routes; declared public routes use their certificate provider | Let's Encrypt (ACME) on a public domain |
| Origin | LAN host with admitted public access | Public origin with the same router and identity ownership rules |
| Domain | public identity origin `id.<name>` from setup on an own/custom public domain or `*.kombify.me` through the admitted access path; `lab.home` LAN zone only for a homelab declared local-only | Required own/custom domain or `kombify.me` |
| Installer | `base.stackkit.cc` | `cloud.stackkit.cc` |

The native platform baseline (standalone Compose, PocketID + TinyAuth identity,
Uptime Kuma, explicitly selected applications) and the Golden-Rules contract are identical — see [basement-kit/README.md](../basement-kit/README.md)
for the shared platform and security details. Komodo, Dokploy and legacy core
Coolify `4.1.2` are Layer-2 PaaS engines retired from 1.0 core execution by ADR-0054;
Marketplace optionally installs Coolify `4.7.5+` as its Layer-3 extension. Current-pin runtime receipts govern support claims.

Remote reachability is a platform promise for both kits. Each installation
uses its own domain or a `*.kombify.me` address through the declared access
path; device enrollment establishes client trust for Kit-CA LAN routes.

Marketplace keeps the customer-facing name **Marketplace** and technical slug
`marketplace`. Its optional Coolify application coexists with the Cloud Core's
router and PocketID/TinyAuth identity path. The current released catalog can
describe an executable application while its compute tiers remain excluded
until the corresponding runtime receipts exist. Cloud-specific Marketplace
Apply acceptance remains pending; Basement checkpoints do not establish it.

## Requirements

| | Kit floor | Recommended | Managed VPS size (Homelab) |
|--|-----------|-------------|------------------------------|
| CPU | 2 cores | 4 cores | 4 cores |
| RAM | 4 GB | 4 GB | 8 GB |
| Disk | 20 GB | 20 GB | 80 GB |
| OS | Ubuntu 22.04+ | Ubuntu 26.04 LTS | Ubuntu 26.04 LTS |
| Network | Public IP + domain | Public IP + own/custom domain | Public IP + own/custom domain |

Ubuntu 26.04 LTS is the default for new targets; Ubuntu 24.04 LTS remains
supported. Compatibility evidence is published in [OS Compatibility](../docs/OS_COMPATIBILITY.md).

The kit floor and recommendation come from `stackfile.cue`
(`hostRequirements`); Cloud Kit has no smaller `low` profile. The managed VPS
size is a Homelab sizing policy, not the kit floor: Kombify-operated and
Homelab-managed Cloud Kit VPS use at least 4 cores, 8 GB RAM and 80 GB disk.
See Homelab `docs/ARCHITECTURE.md` (Managed Cloud Kit VPS size).

### Hardware

The kit floor above comes from the CUE contract; each selected application adds
its own module-local profile (`standard` or `high`, some modules also `low`)
with a host floor and a memory reservation. Host floors combine by maximum and
reservations add up; the total is computed at admission against the attested
host inventory (see the
[profile table](../docs/ARCHITECTURE.md#catalog-owned-module-placement-and-hardware-eligibility)).
These values are declared policy and upstream minima, not measurements.

## Quick Start

```bash
stackkit init cloud-kit --catalog-defaults --owner-source=local --owner-email you@example.com \
  --domain example.com
stackkit prepare
stackkit generate
stackkit plan
stackkit apply
```

A public domain (your own, or an allocated `<zone>.kombify.me`) and DNS access
(e.g. a `CLOUDFLARE_API_TOKEN`) are required so the generated public HTTPS routes
resolve and ACME certificates can be issued.
The Cloud Kit refuses to initialize without `--domain`: pass your own domain (as
above) or an allocated install zone such as `--domain <zone>.kombify.me`; the
shared `kombify.me` parent cannot carry a tenant-isolated login cookie.

## Status

Cloud Kit is a Preview product derived from the shared Foundation. Its native
core, guarded Product Apply, live Verify projection, and Homelab access
manifest are implemented on current source. Graduation remains pending until
an exact published release completes Product Apply and Verify on a prepared,
authenticated Cloud host and Homelab reads back the four real services. The
provider lifecycle and its SK-S2/S2A and SK-S3/S3A evidence are owned by
Homelab; historical provider runs do not promote current source.
For a local homelab, use [basement-kit](../basement-kit/README.md).

## Development Gates

```bash
mise run check
```

The affected planner selects the changed Cloud CUE and Go boundaries. Full
repository suites remain optional breadth diagnostics during v0.x.

## Route health readiness

Public HTTPS listeners terminate at the governed edge while their HTTP
upstreams use executable route-health probes. A route remains Apply-blocked
only when its upstream health contract cannot be executed (for example an
HTTPS upstream without a bound TLS peer identity).
