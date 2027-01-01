# Run your own container

An own application is one HTTP container on an existing Direct Compose Home
installation or on a Cloud Kit server. It uses that installation's router, TLS, Homelab sign-in, encrypted
secret custody and backup. **V1 has no outbound Internet access: this application cannot make outbound connections.** Many images require outbound APIs and will not work in this version. It does not provision a server or install a platform.

New documents use `homelab.own-application/v5`. It covers everything v1, v2 and
v3 cover and adds what most self-hosted applications need: start commands,
several volumes per container, configuration files, several web addresses,
paths the application signs people in to itself, and outbound Internet for a
project. See [Applications with several volumes, files and addresses
(v5)](#applications-with-several-volumes-files-and-addresses-v5). The earlier
versions below keep working exactly as they are.

The same lifecycle runs a Compose **project** of several containers through
`homelab.own-application/v3`; see [Compose projects (v3)](#compose-projects-v3).
An existing single container that StackKits did not install can be rebuilt into
this lifecycle as `homelab.own-application/v4` ("Stack it"); see
[Stack an existing container (v4)](#stack-an-existing-container-v4).

**No support and no guarantee.** An own application, created or taken over with
Stack it, is not part of what kombify offers. kombify sets it up as described
here, but gives no support for the application itself and does not promise that
it runs, stays compatible with a later version or is free of defects. Help comes
from the project that makes it. Applications from the use case catalog are not
affected. Homelab says so before the creation, before Stack it and on the page
of the application.

## On a Cloud Kit server

A Cloud Kit server runs own applications with the same documents, limits and
backup as a home. It has a public address and no home network around it, so
three things a document may ask for at home are refused there, each with its
reason:

- `signIn: false`. Every web address stays behind the Homelab sign-in, because
  otherwise everybody on the Internet could open it. The path exceptions of v5
  (`signInExceptions`) open nothing there either; they answer on a home network
  only.
- `publishedPorts`. The application is reached at its web address only.
- `outboundInternet: true` and `egressAllowlist`. The reviewed way out needs the
  connection of a home to kombify, which a Cloud Kit server does not have.

Stack it follows the same rules. It keeps the published host ports of a
container, so a container with one is refused on a Cloud Kit server (ports 80
and 443 and random ports are never kept). A container without one is taken over
with `--no-outbound`.

A Cloud Kit server installed by an earlier release needs one normal Apply first:
it moves the diagnostics port of the router out of the reach of other
containers. Until then a creation is refused.

Two installations run no own applications: the joined Cloud server of a Modern
Homelab, and one whose addresses are single names below a shared domain
(`network.domain.subdomainPrefix`), because `own-<name>` would be a name of that
shared domain.

## The document

The desired document belongs to Homelab. The versioned contract is
[`homelab.own-application/v1`](../schemas/homelab-own-application-v1.schema.json).
StackKits admits it into the same application descriptor, Compose renderer and
readiness checks as catalog applications. An own application is not part of the
generated plan, so StackKits starts its Compose project directly and keeps no
OpenTofu root for it. Do not edit generated Compose files. In every version a
document is closed: a field its version does not know is refused, and so is a
known one in another spelling, such as `SignIn`.

```json
{
  "apiVersion": "homelab.own-application/v1",
  "name": "hello",
  "image": "docker.io/library/nginx:1.29-alpine",
  "httpPort": 80,
  "hostname": "own-hello.lab.home",
  "environment": {"WELCOME": "hello"},
  "secretRefs": {"API_KEY": "secret://own-hello/API_KEY"},
  "volume": {"mountPath": "/usr/share/nginx/html"}
}
```

Use the installation's actual domain instead of `lab.home`. Names are lowercase
DNS labels starting with a letter, at most 40 characters; `kombify*` and
`stackkit*` are reserved. The workload and hostname always use `own-<name>` to
keep them separate from catalog and core services. A live call rejects a
collision with an installation route or catalog workload.

Except for an [image built on the node](#images-built-on-the-node-v2), images require a registry addressed by a public DNS name over HTTPS, a repository, and a tag or SHA-256 digest. Only the default HTTPS port or explicit `:443` is accepted; IP literals, localhost, single-label names, private/reserved DNS suffixes and non-public DNS answers are refused. Redirects and token endpoints follow the same HTTPS/public-address policy; there is no HTTP fallback.
`docker.io/library/nginx:1.29-alpine` and
`ghcr.io/example/app@sha256:<64 lowercase hex digits>` are supported.
Implicit tags, image URLs and build instructions are refused: StackKits never
builds an image. Images carrying inherited
`traefik.*` labels are refused because they could create an unprotected router.
Any image-declared volume must match the one admitted mount path. During create/update dry review, a registry manifest request resolves a tag without pulling
image layers. The preview shows `record.bundle.resolvedImage`, and
`reviewDigest` binds that exact digest. Pass it as `--resolved-image` on the
executing call. Execution fetches the approved manifest, config and layers through the same public-address HTTPS transport, verifies their hashes, and imports a private 0600 archive into the node-local daemon. Compose runs the immutable image ID the local engine reports for that archive, once its layers match the approved ones, with `pull_policy: never`; the daemon never pulls a user-selected registry reference. A moved tag cannot change the approved content. A rollback uses the
previous successful reference **and its recorded digest**, even if a tag moved.

Sign-in is on by default. The Access Gate uses the existing Hub's device-bound
Homelab browser session on LAN and remote routes. Owners, admins and household
members can open the application. An own application follows the reach of the
home, like every other application: it answers away from home when the applied
homelab has a way in from outside, and at home only when it has none. One that
already runs when the homelab opens takes over the new reach with its next
`--action update`; the same document is enough.

**`"signIn": false` means that the application answers on the home network
only, also on a homelab that opens away from home.** Without a sign-in nobody
who opens it is identified, and only identified people get anything from
outside. The command says so in `networkNotice`. To open the application away
from home, create it with the sign-in. Another own application on this server
counts as the home network here: unless its own firewall rules forbid it, it
reaches the router and opens such an address like a device at home.

TLS remains required. The container's HTTP port is never published on the host,
including loopback.

Plain `environment` values are single-line strings. Each secret environment key
`K` must reference exactly `secret://own-<name>/K`; other namespaces, another
application's secrets and arbitrary node custody are refused. Create the secrets
through this operation with `--secrets-file`, a private regular JSON file (0600
or stricter) mapping the declared keys to single-line values. The same file must
be supplied during dry review and execution; the review binds its content
without returning values. Create requires every declared secret; update can
rotate declared secrets without changing the image. No secret values belong in
the desired document or MCP arguments. The operation stores values in existing
encrypted issued-secret custody, and MCP confines the file to its workspace.
A document that spells out a supplied secret value of 8 or more characters in a plain
environment value, a start command or a configuration file is refused.

Runtime delivery uses a YAML-serialized Compose environment mapping in the
owner-only 0600 recipe, with Compose dollar escaping. It uses no dotenv quoting:
quotes, dollar signs, whitespace, Unicode and trailing backslashes keep their
exact values. NUL, CR and LF remain refused. Removal deletes the application's
secrets and scrubs its runtime recipe. Only `remove --keep-secrets` with a retained
named volume keeps them; `--delete-data --keep-secrets` is refused. Rollback rolls
back the image only, not rotated secrets. Logs are bounded to 100 lines and redact
known custody values; transformed values can escape redaction, so readers must
be trusted.

### Passwords the node makes itself (v5)

Many applications need a password only their own services know, such as the one
of their database. A v5 document names such a value instead of asking for it:

```json
"generatedSecrets": [
  {"name": "database", "format": "alphanumeric", "length": 32}
],
"services": [
  {
    "name": "app",
    "secretRefs": {"DATABASE_URL": "secret://own-hello/app/DATABASE_URL"},
    "secretValues": {"DATABASE_URL": "postgresql://hello:{{generated:database}}@db/hello"}
  },
  {
    "name": "db",
    "secretRefs": {"POSTGRES_PASSWORD": "secret://own-hello/db/POSTGRES_PASSWORD"},
    "secretValues": {"POSTGRES_PASSWORD": "{{generated:database}}"}
  }
]
```

The node makes each value on the first execution, keeps it in the application's
encrypted secret custody and writes it into every variable that names it. The
formats are `alphanumeric` (16 to 128 characters), `hex` (16 to 256, even),
`base64` (16 to 96 bytes) and `uuid`. A made value never changes afterwards: an
update keeps it, because the application's stored data depends on it. Custody
that cannot be read stops the operation and is never replaced.

A variable with a made value is not part of `--secrets-file`; naming it there is
refused. The review shows the document, never a value. `signIn: true` marks a
value a person signs in with. The owner reads it on the node with
`stackkit secrets reveal --workload own-<name> --slot <service>.<KEY>`.

## Optional outbound Internet (v2)

[`homelab.own-application/v2`](../schemas/homelab-own-application-v2.schema.json)
adds the field `"outboundInternet": true`. Omitted or `false` keeps the
v1 internal bridge, whose only host rules close the host to it, unless the document names
an `egressAllowlist` or a [`localBuild`](#images-built-on-the-node-v2). V1 refuses this field,
including `false` and `null`; an older StackKits reader refuses the v2 version.
There is no screen or separate CLI flag. Use the v2 desired document with the
same `app own --document` and review/execute sequence. Homelab authoring remains
subject to its verified released CLI pin; this package adds no UI control.

Enabling it permits **ordinary public IPv4 destinations only**. The application
still joins its own single bridge, has no published port, and uses the unchanged
TLS, route, sign-in and approval admission. It cannot initiate connections to
its ingress routers either. Only conntrack replies to inbound requests may
return to those routers or host readiness probes.

The node requires Linux nftables with inet/bridge hooks, bridge conntrack,
`ip -j -4 route get`, a routed IPv4 uplink with a gateway and an assigned IPv4
source, host `CAP_NET_ADMIN`, and systemd 244 or newer (the boot-time restore
below uses `Restart=on-failure` on a oneshot unit; an older systemd refuses the
start with `systemd_too_old`). Public and NAT uplinks follow the same
admission: the default gateway, every host-route next hop (even outside a
connected prefix), and the household public egress addresses are dropped.
Carrier-grade NAT intermediate addresses are covered by the special-range deny;
1:1 NAT is admitted by this same rule. Azure's public-looking WireServer address
is explicitly denied too. Missing gateways, unclassifiable routes, IPv6-only,
rootless/remote Docker and unknown public egress addresses refuse the grant.

The installation must already have a Me registration. The kit asks that existing
origin for `GET /_kombify/api/v1/subdomains/reach/:base/egress-addresses`, using
the existing reach authentication. The server must return
`{"addresses":["<observed caller IPv4>"]}` from its trusted edge connection
address. **This route is a server-side prerequisite, not implemented by this
StackKits client change.** A missing registration, route or valid answer refuses
the grant with an unknown-egress reason. No third-party host, proxy or redirect
is used; discovery binds the observed uplink source over IPv4. Disconnected
installations retain v1/v2-off operation and cannot enable the optional grant.

The named nft set `household_egress_v4` holds runtime addresses. The kit watcher
refreshes it every 30 seconds (bounded discovery traffic with a short DHCP-change
window), retaining earlier observed addresses for the container's lifetime.
Failed refresh retains the last set; an answer 90 seconds old stops the container
(three refresh periods tolerate a brief outage without an indefinite unknown
grant). More than 64 observed addresses requires a reviewed restart.

StackKits installs two per-application tables named
`stackkit_own_<16 hex identity>` in the `inet` and `bridge` families, with the
exact network identity in their ownership comments. It never flushes another
table, the general Home/Cloud host firewall, or Docker's rules. Unsupported
backends, unknown ownership, failed application or incomplete/changed kernel
readback refuse startup with the reason. The container and network are first created stopped; the bridge must exist
in the firewall host namespace (rootless/remote Docker is refused). Every rule,
chain and set definition is compared with the kernel's apply acknowledgement
before startup and again after startup and HTTP readiness. The kit-owned
`stackkit-own-watch-<16 hex identity>.service` is the only starter and holds the
container's lifetime. It verifies on `nft monitor` events and every three seconds;
network membership must be exactly the application's network with its fixed MAC.
A mismatch, missing table/set, extra network, monitor failure or stale echo exits
the watcher with the reason in its journal. Systemd's `ExecStopPost` kills the
exact container on watcher stop or crash, including SIGKILL. The start path checks
that the watcher is active. Discovery runs asynchronously so an unresponsive echo
does not delay firewall-change checks. No table is silently reinstalled after a
flush in the same boot; the next reviewed start must apply and verify it (a new
boot is restored as described under restart below). A failed start removes the admitted application container;
its operation stays pending and data remains intact.

The [named range data](../internal/ownappfirewall/special-use.json) records the
IANA IPv4/IPv6 special-purpose registries retrieved on 2026-11-12, supplemented
by multicast and deprecated compatible/site-local space. All registry entries
are denied, including globally reachable special-purpose exceptions. The
policy blocks RFC 1918, loopback, link-local/metadata, CGNAT, multicast,
broadcast, documentation, benchmarking, reserved and translation ranges. Host
addresses are rejected using the kernel's local-address lookup **before DNAT**,
so host public addresses, bridge gateways and published stack ports cannot
bypass the boundary. Forwarding repeats destination filtering **after DNAT**.
Host-connected IPv4 prefixes and every non-default IPv4 route, including
globally addressed LANs and routed home networks, are excluded.
Forwarding additionally requires the observed default uplink and next-hop
gateway; directly connected destinations and alternate routes do not qualify.
Bridge hooks prevent new connections to same-bridge peers independently of
`br_netfilter`. Do not add interfaces, routes, peers or rules to the managed
network outside this lifecycle; a changed host uplink needs a reviewed update.

DNS is explicitly `1.1.1.1` and `9.9.9.9`; Docker's embedded resolver forwards
to these public resolvers. The packet policy applies to the resolved address,
including subsequent answers, so DNS rebinding and a public name pointing at
an internal address cannot authorize it. Applications can use other public
resolvers; their answers never widen destination permission.

**There is no application IPv6 path in this version**, even on an IPv6 host.
The bridge explicitly disables IPv6, container sysctls disable it (including
link-local), bridge prerouting drops all IPv6 frames on this bridge, and inet hooks also drop IPv6. The fixed capability policy excludes
`NET_ADMIN` and `NET_RAW`, so the image cannot re-enable interfaces, forge a
source MAC, or inject raw IPv6/ARP frames. IPv4-mapped, compatible, translated,
6to4 and other IPv6 forms cannot become an IPv4 permission. Native IPv6 Internet
permission would require another enforcement package.

The review binds the desired flag, firewall definition digest (rule compiler,
registry and dynamic host-exclusion contract), and concrete static ruleset digest
observed on the host. Apply refuses changed static host facts until reviewed again.
The signed operation records the same applied ruleset digest, exact table names,
and named dynamic sets; set contents are runtime state, not static review input. A flag change needs
a new reviewed update. Network-mode changes tear down the exact old container
and bridge, retain its named volume and secrets, and create the new bridge only
after rule verification. Signed write-ahead transition custody retains the old
recipe if replacement is interrupted. A new reviewed reconciliation can rebuild
that signed scrubbed recipe before exact teardown if the prior prepare crashed.
Secret rotation occurs after old-recipe teardown. Removal deletes only this application's
two tables after container/network absence is verified, and removes its exact
watcher and runtime snapshot. Stop stops the watcher and keeps rules.

Outbound containers use `restart: "no"`: the per-application tables live only
in the kernel, so Docker restarting the container at boot would run it before
its rules exist, behind Docker's ordinary NAT. Docker is therefore never the
starter. Instead every reviewed start also writes the applied snapshot
(reviewed static ruleset, kernel acknowledgement, container ID and workspace) to
root-only `/var/lib/stackkit-own-egress/` (owned by root, mode 0700) and enables the
persistent `stackkit-own-restore-<16 hex identity>.service`
(`WantedBy=multi-user.target`, after `network-online.target` and Docker, with
`NoNewPrivileges`, read-only home directories and a private `/tmp`). The unit runs
the kit executable that started the application; that file and every parent
directory must be root-owned, no symlink and writable by neither group nor
others, so no other user can replace what root runs at boot. The path is the
one the running kit was started from (Linux reports it from `/proc/self/exe`
and the kit drops the ` (deleted)` suffix the kernel adds once that file was
replaced), so after an in-place upgrade that renames a new kit over the same
path the unit runs the new kit at that path; a path whose file is gone is
refused. The unit needs systemd 244 or newer. A start whose restore unit cannot
be admitted, installed and enabled does not happen.

**After a host reboot the application comes back by itself, fail closed.** Only
a start that completed with an active, verified watcher marks the snapshot with
the kernel boot ID. The restore unit does nothing in a boot it is marked for, so
it never reinstalls a table that was flushed or changed after a completed start.
Otherwise (a new boot, or a boot whose restore attempt has not completed) it:

1. reads the signed operation record and requires a running application whose
   last reviewed operation succeeded and applied its rules;
2. observes the host again and requires that record's ruleset digest, the
   current rule definition digest and the snapshot to agree (changed prefixes,
   gateway, next hops or uplink source keep the application stopped until a
   reviewed update);
3. observes a fresh egress echo, applies the same two tables, compares them with
   the kernel's acknowledgement and requires the resulting receipt to equal the
   signed one exactly;
4. requires the managed bridge, and only then hands the start to the watcher
   above.

A failed attempt leaves the container stopped (a watcher it started is stopped
again) and systemd starts the next attempt 30 seconds after it ends, without
limit, so a boot that is briefly offline or whose Me origin is briefly
unreachable recovers once it is back. A refusal no retry can change ends the
retries instead: the attempt exits with status 78 (`RestartPreventExitStatus=78`)
when the signed record is missing, ambiguous, pending, stopped or in transition
(`record_missing`, `record_ambiguous`, `record_not_running`), when the rule
definition, snapshot or applied receipt differ from the reviewed ones
(`rule_definition_changed`), or when the host's network facts still differ
(`host_facts_changed`) once the kernel has been up for 5 minutes; before that a
host-facts mismatch is retried, so late interfaces and routes settle first. The
application then stays stopped until a reviewed update or start, which enables
the unit again; the next boot tries once more. The reason is in
`journalctl -u stackkit-own-restore-<16 hex identity>`. `stop` disables the
restore unit, stops a running attempt, resets its failed state and verifies its
boot link is gone, so a stopped application stays stopped across reboots; a
`multi-user.target.wants` link whose unit file is already gone is deleted
rather than blocking stop or remove;
`remove`, network-mode changes and kit rollback also delete the unit and the
snapshot together with the tables. A kit upgrade that keeps the executable path
keeps the restore; a moved or removed executable keeps the application stopped.
An outbound application started by an earlier kit has no restore unit yet; it
gets one with its next reviewed start or update.

Within one boot the rules stay as before: a watcher exit (changed rules, stale
echo, extra network) stops the application until a reviewed update or backup
resume. Docker daemon restart leaves these non-Docker tables intact; a stopped
container likewise requires a reviewed update. Docker live-restore may keep an
already running container and its existing rules. Kit upgrades preserve the
network and rules. Backup's exact
container restart verifies the retained applied snapshot against the signed
ruleset digest, refreshes the egress answer, and delegates start to the watcher.
It never reapplies or adopts fresh host facts. A lost live snapshot or
changed/missing rules within one boot requires a reviewed application start;
after a reboot the restore unit recreates both before any start.

Every kit executor recovery (Standard or Advanced) first removes outbound
application containers, their exact bridges and rules while retaining volumes,
secrets and signed v2 intent, and records them stopped. Any unverified cleanup
blocks invocation of the recovered executor. Thus a rollback to a kit without
this feature inherits no running outbound application; its old reader refuses
the retained v2 documents. Returning to a capable release requires a reviewed
update to start them. Application **image rollback** also revokes outbound
permission and returns the document to v1; re-enabling requires a v2 update.
These rules do not roll back application data or rotated secrets.

The deterministic boundary tests cover destination tables, missing/changed
rules, unsupported backend refusal, exact removal, review binding and rollback
ordering. Kernel packet traversal, DNS rebinding, Docker/host restart, backup
resumption and old-release rollback acceptance belong to the named M16 test
window. Rendering and synthetic kernel-readback tests do not constitute that
acceptance evidence.

## Images built on the node (v2)

A v2 document can run an image that no registry serves, when the image was built
for this node and is already in its local container engine:

```json
{
  "apiVersion": "homelab.own-application/v2",
  "name": "lan-mcp",
  "image": "local-build/lan-mcp@sha256:<image ID>",
  "localBuild": {
    "imageDigest": "sha256:<image ID>",
    "sourceDigest": "sha256:<digest of the build context>"
  },
  "httpPort": 8080,
  "hostname": "own-lan-mcp.lab.home",
  "outboundInternet": false,
  "egressAllowlist": [{"host": "192.168.1.50", "port": 8123, "protocol": "tcp"}],
  "resources": {"memoryMiB": 256, "cpus": 0.5}
}
```

`local-build/<name>@sha256:<64 lowercase hex>` is the only accepted form.
`<name>` is the application's own name and the digest is the engine's image ID,
the same value as `localBuild.imageDigest`. `local-build` is an image trust class
and not a registry host: the reference is never looked up, pulled or checked
against a registry, and a tag is refused. `sourceDigest` records which build
context the image came from. StackKits states it in the review and cannot verify
it.

The review resolves the reference to itself. Before the container is created
StackKits inspects exactly that image ID in the local engine and admits its
configuration like that of any other image. It refuses with
`local_build_image_missing` when the engine does not hold it and
`local_build_image_digest_mismatch` when the engine reports another ID.

Because no registry vouches for the content, confinement is mandatory:

- The document names a non-empty `egressAllowlist` of RFC1918 IPv4 addresses with
  port and protocol, and explicit `resources.memoryMiB` and `resources.cpus`.
- The application runs only on the managed own-application firewall bridge, which
  drops everything outside that allowlist. The node therefore needs what
  [outbound Internet](#optional-outbound-internet-v2) needs of nftables; a
  rootless or remote Docker daemon is refused.
- `"outboundInternet": true` needs the owner's named elevation in
  `localBuild.outboundApprovalRef`; that field without it is refused.

`localBuild` belongs to v2 only: v1, v3 and v4 refuse it, and
[Stack it](#stack-an-existing-container-v4) still refuses a container whose image
no registry serves.

**Homelab does not create such an application yet.** Its route
`POST /api/v1/servers/{serverId}/own-applications/reviews` refuses the document
with `own_application_local_build_unsupported`. Homelab's
`POST /api/v1/own-applications/mcp-bundles/verify-activation` does admit a bundle
with a local build and returns its document, but it creates nothing. Until
Homelab supports it, such an application is created on the node itself with
`app own --document`.

## Published ports without outbound Internet

An adopted application (v4, below) that keeps published host ports but has no
outbound Internet (`"outboundInternet"` omitted or `false`, or adopted with
`--no-outbound`) runs on the same managed firewall bridge as an outbound one:
Docker publishes no port of a container attached only to an internal network.
"Firewalled" therefore means outbound Internet, published ports, or both, and
every firewalled application gets the same fixed MAC, IPv6 off, public DNS
resolvers, `restart: "no"`, kit watcher, boot-time restore unit, stop, removal,
backup resume and kit-rollback handling described above.

Its ruleset is **ingress-only**. The two per-application tables have the same
names and owner comments, but the bridge-sourced `prerouting`, `forward` and
`input` chains accept only conntrack replies from the application's MAC
(`ether saddr <MAC> ct direction reply`) and drop every other packet the
bridge sources, and the bridge `peers` chain is the same as above. There is no
egress set, no Me echo and no uplink, gateway or route observation, so its
static ruleset digest depends only on the network name, and it also starts and
restores on an offline host. Replies to clients of the published ports (through
Docker's DNAT or proxy), to the ingress routers and to the readiness probe pass;
anything the application starts itself, including DNS, is dropped. The
published ports keep their original bind addresses: `127.0.0.1` stays local, an
address-less binding stays IPv4 on every address.

## Compose projects (v3)

[`homelab.own-application/v3`](../schemas/homelab-own-application-v3.schema.json)
is the multi-container form: a Compose project of one to eight containers that
share one internal bridge. Exactly one service declares `httpPort` and is routed
on the project hostname. Every other service stays on the project's private
network, where it is reachable only from that project.

```json
{
  "apiVersion": "homelab.own-application/v3",
  "name": "hello",
  "hostname": "own-hello.lab.home",
  "services": [
    {
      "name": "web",
      "image": "docker.io/library/nginx:1.29-alpine",
      "httpPort": 80,
      "volume": {"mountPath": "/usr/share/nginx/html"}
    },
    {
      "name": "db",
      "image": "docker.io/library/postgres:16-alpine",
      "volume": {"mountPath": "/var/lib/postgresql/data"},
      "secretRefs": {"POSTGRES_PASSWORD": "secret://own-hello/db/POSTGRES_PASSWORD"}
    }
  ]
}
```

Service names are lowercase DNS labels starting with a letter, at most 40
characters, and unique within the project. Exactly one service must declare
`httpPort`; zero or two are refused. `dependsOn` may name other services of the
same project; unknown names, self references and dependency cycles are refused.
Each service may declare at most one named volume, one environment map and one
secret map. The project hostname is still exactly `own-<name>.<domain>`.

Limits are per service and are the same as for one container: 64..8192 MiB of
memory and 0.1..4 CPUs, defaulting to 512 MiB and 1 CPU. A service declares its
own `resources`; a document that puts `resources` at the top level is refused,
because the project has no shared default. **There is no project-wide ceiling:
a project of eight services may declare eight times the one-container limit,
and the installation does not reserve that memory up front.** The limits are
admitted per service, and the host still refuses a container that exceeds
them.

The same refusals as for one container apply to every service: no host ports, no
privileged mode, no host mounts, no devices, no capabilities, no extra networks,
and no image that inherits `traefik.*` labels or declares a volume the contract
did not admit. A container port is never published on the host, including
loopback, and the private services are never published either.

**A v3 project has no outbound Internet access.** `outboundInternet` is refused
in a v3 document; a project that needs it uses v5.

Each service resolves and imports its own image. A dry review resolves every tag
and shows `record.bundle.resolvedImages`; the `reviewDigest` binds those exact
digests. Pass them back on the executing call as `--resolved-images-file`, a JSON
object of service name and digest reference. Offline `render` requires every
service image to be digest-pinned.

Secrets are namespaced by service. Each key `K` of a service must reference
exactly `secret://own-<name>/<service>/K`. The private secrets file stays a flat
JSON object, but a project uses the slot `<service>.<KEY>`; the review binds its
content without returning values.

Every declared named volume of every service is included in the installation's
backup as `user-content`, and the exact runtime graph records all of the
project's services. `backupVolumes` lists them. Removal retains them in backup by
default; `remove --delete-data` deletes exactly the admitted local named volumes
of the project.

`update` changes only the image of the declared services. The service set, the
service order and every other field stay immutable, and an update never changes
between the one-container and the project form. A document that only reorders
the same services is refused: the service order is part of the admitted
document. `rollback` returns every service to its
previous successful pinned image. `stop`, `remove`, `status` and `logs` act on
the whole project; `logs` returns the bounded tail of every service. Readiness is
observed on the routed service before the router is attached.

A v3 project routes exactly one hostname. A project with several web addresses
uses v5.

## Applications with several volumes, files and addresses (v5)

[`homelab.own-application/v5`](../schemas/homelab-own-application-v5.schema.json)
has one form for one or several containers. Every field v5 adds is refused in v1
to v4.

```json
{
  "apiVersion": "homelab.own-application/v5",
  "name": "notes",
  "hostname": "own-notes.lab.home",
  "outboundInternet": true,
  "services": [
    {
      "name": "app",
      "image": "docker.io/example/notes:2.4",
      "command": ["serve", "--config", "/etc/notes/notes.toml"],
      "dependsOn": ["db"],
      "secretRefs": {"DB_PASSWORD": "secret://own-notes/app/DB_PASSWORD"},
      "volumes": [
        {"name": "data", "mountPath": "/var/lib/notes"},
        {"name": "uploads", "mountPath": "/uploads"}
      ],
      "configFiles": [
        {"path": "/etc/notes/notes.toml", "content": "[db]\nhost = \"db\"\npassword = \"{{secret:DB_PASSWORD}}\"\n"}
      ]
    },
    {
      "name": "db",
      "image": "docker.io/library/postgres:17-alpine",
      "secretRefs": {"POSTGRES_PASSWORD": "secret://own-notes/db/POSTGRES_PASSWORD"},
      "volumes": [{"name": "data", "mountPath": "/var/lib/postgresql/data"}]
    }
  ],
  "routes": [
    {"service": "app", "port": 8080, "hostname": "own-notes.lab.home", "signInExceptions": ["/api"]},
    {"service": "app", "port": 9000, "hostname": "own-notes-admin.lab.home"}
  ]
}
```

A document has 1 to 8 `services` and 1 to 8 `routes` and stays below 48 KiB.
Service names, images, environment, secret references, limits and `dependsOn`
follow the rules of v3, with the same refusals for every service. Local builds
stay with v2, and `publishedPorts` and `adoptedFrom` stay with v4.

**Start command.** `command` and `entrypoint` are arrays of arguments (at most
64, 16 KiB together). StackKits passes them to the container unchanged: it
splits, joins and expands nothing, and a dollar sign stays a dollar sign.
`command` replaces the command of the image. `entrypoint` replaces the
entrypoint of the image **and** its command, as in Docker. An argument is
visible to every process on the node, so it never carries a secret:
`{{secret:...}}` is refused there, and so is a call whose secret input occurs
literally in an argument.

**Volumes.** Each service declares up to 8 named volumes, up to 32 in the whole
application, each with its own name and container path. They are Docker volumes
StackKits owns: the review lists all of them in `backupVolumes`, the
installation's backup holds all of them, removal keeps all of them by default,
and `remove --delete-data` deletes all of them. Host paths, system paths and the
Docker socket are refused, and so are two volumes on the same path. A volume
the image declares must match one of the admitted paths.

**Configuration files.** Each service declares up to 8 small text files (16 KiB
each, 32 KiB in the whole application), mounted read-only at an exact path. The
review digest binds their content. A file never contains a secret: write
`{{secret:VARIABLE}}` for a variable of the same service's `secretRefs`, and the
node inserts the value from its custody when it writes the file. A file cannot sit on a
volume's own path, below `/run`, `/proc`, `/sys` or `/dev`, or on the account,
name-resolution and loader files of `/etc`. Every user of the container can
read the file, because images run under their own user; on the node only the
owner of the installation reaches it.

**Web addresses.** Each route names a service, a port and a hostname. Exactly
one route uses `own-<name>.<domain>`; every other uses
`own-<name>-<suffix>.<domain>`. The Homelab sign-in protects each address by
default. `"signIn": false` applies to one address and has the same meaning as
above: that address answers on the home network only. An address that another
own application, a catalog application or the installation uses is refused.
Every result lists them in `routes` with host, reach, sign-in and exceptions, and
`networkNotice` says which address or path opens without the Homelab sign-in.
Creation requires an
HTTP 2xx or 3xx answer on `/` of the main address; every further address must
answer with anything below 500, because an API address rarely has a start page.

**Paths the application signs people in to itself.** A phone app or a webhook
cannot pass the Homelab sign-in. `signInExceptions` names path prefixes of one
address that reach the application without it, because the application asks for
its own sign-in there. A prefix covers itself and everything below it
(`/api` covers `/api/items`, never `/apikeys`). The rules are strict:

- at most 32 prefixes for an address, 120 characters each, from a small set of
  plain characters. `/` alone, a trailing slash, `..`, `%`, `;` and doubled slashes are
  refused, and so are overlapping prefixes and the paths of the Homelab
  sign-in itself;
- a request only counts as below a prefix when its path is already in its plain
  form. A path with an encoded character, a dot segment, a doubled slash or a
  backslash meets the normal sign-in instead, so it cannot reach another part of the
  application through a prefix;
- **an exception applies on the home network only.** Away from home the Homelab
  sign-in stays required for every path, because only identified people get
  anything from outside. A phone app then needs the home network or a VPN into it;
- exceptions together with `"signIn": false` are refused.

An exception means that everyone on the home network reaches these paths and
only the application's own sign-in protects them. The review shows them for
that reason. That includes the other own applications on this server: one without
outbound Internet or an `egressAllowlist` shares its bridge with the router, so
it can call an excepted path like a device at home. Except only paths where the
application really asks for its own sign-in.

**Outbound Internet.** `"outboundInternet": true` gives every service of the
application ordinary public IPv4 destinations, with the prerequisites, the
destination rules, the watcher, the boot-time restore and the refusals of
[v2](#optional-outbound-internet-v2). `egressAllowlist` names up to 16 exact
IPv4 targets with port and protocol, on the home network or beyond, with or
without general outbound Internet; `networkNotice` names each of them. Omit both
and the application stays on an internal bridge without any outbound connection, like v3.

A project with either grant runs on one managed bridge. Every service has its
own fixed MAC address, and the rules name each of them:

- the services reach each other, on this bridge only;
- none of them can open a connection to the router, the node, the home network,
  another application or a private address, except to a target of the
  allowlist;
- one watcher holds the whole project. A changed or missing rule, a service on
  another network or a stale egress answer stops **every** service.

Docker never restarts such a service, as in v2. The watcher does: a service that
ends with an error starts again after 3 seconds, then after longer pauses up to
a minute. A service that ends by itself without an error, or that was stopped
on purpose, stays stopped. Backup and restore hold the services they stop, so
the watcher does not start them in between.

**Change an application.** An update changes images, `outboundInternet`,
`egressAllowlist` and the integration options, and rotates secrets. Everything
else, including commands, files, volumes and addresses, is part of what was
created. To change it, remove the application with its data and secrets kept
(`remove --keep-secrets`) and create it again with the new document. Every
volume the application kept must be in the new document under the same service,
name and path; new volumes can be added. The same route moves a v1, v2 or v3
application to v5: a v5 volume named `data` takes over the volume of the v3
service with the same name, and a service called `app` with a volume `data`
takes over the volume of a v1 or v2 application. An update never changes a
document to or from v5. `rollback` returns every service to its previous image
and revokes outbound Internet and the allowlist, as in v2. A
[tag update](#tag-update) moves one service of a v5 application to a newer
version.

An installation that goes back to a StackKits release without v5 cannot read a v5
application: its own applications then stay stopped until it returns to a
release that can.

## Stack an existing container (v4)

"Stack it" takes one container that already runs on the node but that StackKits
did not install and rebuilds it as an own application, so it gets everything an
own application has: digest-pinned `update` (also to a newer tag of its image,
see [Tag update](#tag-update)) and `rollback`, backup of its volume, `logs`,
`start`, `stop`, `restart` and `status`. It works for any application that fits the
rules below, not only for profiles StackKits knows. The Home Assistant in-place
adoption ([Existing application adoption](APPLICATION_ADOPTION.md)) stays
separate: it keeps the original container and only takes power control.

The rebuilt application is a
[`homelab.own-application/v4`](../schemas/homelab-own-application-v4.schema.json)
document: the v2 single-container form plus `adoptedFrom` (container ID, image
digest, the one data source, `compose:` or `docker:` configuration reference)
and `publishedPorts`. Only `stackkit app own --from-container` creates it; a
hand-written v4 document is refused on create, and update keeps both fields.

```sh
stackkit app own --from-container mailpit --phase inspect --json
stackkit app own --from-container mailpit --name mail --phase plan --json
stackkit app own --from-container mailpit --name mail --phase adopt \
  --plan-digest sha256:<plan-digest> --operation-id mail-stack-1 --owner-approve --json
stackkit app own --from-container mailpit --name mail --phase verify --json
```

**Plan.** `inspect` and `plan` change nothing. Every observed setting becomes one
row, `kept`, `changed` or `refused`, with a stable machine `code`, structured
`values` and its reason ([Plan row codes](APPLICATION_ADOPTION.md#plan-row-codes)). The plan states plainly
that the container is **recreated as a new container (new container ID)** and
estimates the downtime (stop up to 30 s, copy and checksum, start and HTTP
readiness up to 60 s). It measures the data with the installed backup helper and
refuses unless at least twice its size is free on the Docker volume filesystem.
It probes the original the way the rebuilt one is probed (HTTP 2xx/3xx on `/` at
the web port, redirects not followed). The `planDigest` binds the container, the
document, every non-volatile row and the installation; adopt refuses a plan whose
digest no longer matches, before anything is stopped.

**Refused.** A container that belongs to a Compose project with further
services (see "Take over a Compose project" below), one on a user-defined network shared with other containers (a
database link would break), host or container networking, privileged mode, added
capabilities, devices, shared host namespaces, relaxed security profiles,
`--volumes-from`, custom runtimes, the Docker socket, a mount of `/`, a bind
mount outside `/srv`, `/opt`, `/data`, `/home`, `/mnt` or `/media`, more than one
data mount, an image volume that is not the one data mount, a custom command or
entrypoint, a user override, and an image without a registry digest (a
local-only or locally built image). Legacy links and the host user namespace
are refused too, and so is an existing application volume of the same name
(it may hold retained data; only the copy a rolled-back adoption of the same
container left is replaced). The image must still be served by its public HTTPS
registry at that digest.

**Kept and changed.**

- Image: pinned by the digest the original runs.
- Environment: every variable the container sets beyond its image. **Every
  non-empty value is hidden**: it moves into application-scoped encrypted secret
  custody (`secretRefs`, 0600), and plans, logs and receipts carry names only
  (`hiddenKeys`). Names that look like credentials (`*_KEY`, `*_TOKEN`,
  `*_PASSWORD`, `*_SECRET`) or that `--secret-env <NAME>` marks are also listed as
  `secretKeys`. Command arguments are never shown, only counted.
- Data: the one named volume or admitted bind mount is copied into the
  application's named volume with the source mounted read-only; then both are
  checksummed (content, and type, mode, owner and group of every entry) and
  must match. The original volume or directory is never changed,
  moved or renamed.
- Ports: the routed web port is chosen automatically when the container has one
  TCP port; otherwise pass `--http-port`. Every published host port is kept with
  **exactly its original host address**: `127.0.0.1` stays `127.0.0.1`, `0.0.0.0`
  stays IPv4, an unspecified address stays every address. Nothing is widened.
  Random host ports, IPv6-only bindings and TCP 80/443 (the router owns them) are
  dropped and shown. Kept ports stay exactly as reachable and as unauthenticated
  as they were; the new `own-<name>` hostname route requires Homelab sign-in
  (`signIn: true` is written explicitly) and follows the reach of the home.
- Outbound Internet: kept when the original had it, through the managed host
  firewall of v2 with all of its prerequisites. `--no-outbound` adopts without
  Internet and **keeps the published ports**: they run on the same firewall
  bridge with the ingress-only ruleset (see "Published ports without outbound
  Internet"), which answers connections made to the application and needs no
  uplink or Me echo. When the outbound firewall prerequisites are missing, the
  review row is refused and names `--no-outbound`.
- Restart: `unless-stopped`, or `no` with outbound Internet or published ports
  (as for every firewalled application, Docker never starts it; after a host
  reboot the restore unit re-applies its reviewed rules and the watcher starts
  it, see "Optional outbound Internet (v2)").
- Resources: the original's limits, or 2048 MiB and 2 CPUs for an unlimited
  original, within 64..8192 MiB and 0.1..4 CPUs; `--memory-mib` and `--cpus`
  choose others.
- Host-level overrides (extra hosts, DNS, sysctls, tmpfs, a read-only root, a
  container-level healthcheck) are dropped and shown.

**Adopt.** Only with `--owner-approve` and the matching `--plan-digest`, and
with the same options as the reviewed plan. Adopt sets the original's restart
policy to `no` and stops it, copies and checks the data, creates the application
through the reviewed own-application create, then requires its signed status, an
answer on every published TCP port and a container that keeps running without a
restart for a 2-minute stability window. On any failure it removes the new
workload (its volume is retained), restores the original's restart policy and
starts it again: outcome `rolled_back`. If that recovery itself fails, the
outcome is `rollback_failed`, the command exits nonzero after printing its
result, and `--restore-original` retries the recovery. The same command
recovers an adoption whose process was killed or whose host rebooted midway. A checkpoint
(`.stackkit/own-applications/adoptions/<name>.json`, 0600) records each step;
the signed own-application custody stays the only authority.

**After adoption** the original stays stopped with restart policy `no`. For 7
days (`retainUntil`, shown by adopt and verify) `--restore-original` removes the
rebuilt application (volume retained, with any data written since) and gives
the original its restart policy back, starting it when it ran before adoption. `--release-original` removes the
stopped original once the owner confirms with `--owner-approve`; its volume or
bind directory stays. Nothing is deleted automatically. The application itself is
operated like every own application by `--name`. An update keeps `adoptedFrom`
and the published ports (it may only clear the ports); rollback of an adopted
application keeps its outbound grant and ports, because the adoption review
granted them to the application, not to one image.

**Take over a Compose project.** `--adopt-compose-project` takes all 2 to 8
services of the container's Compose project over together, with one
`--http-service` that gets the web address. The result is a
`homelab.own-application/v3` application, or v5 when a service keeps several
data mounts. In v5 every data mount becomes its own named volume: the first is
called `data`, a further one after the last folder of its path. Each is
measured, copied, checksummed and recorded on its own, and the originals start
again when anything fails. Storage that two mounts share is refused
(`refused_shared_data_mount`): each would receive its own copy, and the services
would no longer see each other's files. The rules of the single container apply
to every service, so a custom command, a mounted configuration file and the
Docker socket stay refused. The project starts without outbound Internet; a v5
project can get it afterwards through a reviewed update.

### Bring an existing Vaultwarden into the installed vault

`--into vault` does not rebuild the container. It copies the data of a
Vaultwarden that runs in a container of its own on this server into the vault
StackKits installed, with every account, entry, organisation and attachment. It
works once: while the installed vault holds nothing but the owner's unused
invitation.

Install the vault first (`stackkit use-cases add vault` and `stackkit apply`) and
do not create an account there. Then:

```sh
stackkit app own --from-container vaultwarden --into vault --phase plan --json
stackkit app own --from-container vaultwarden --into vault --phase adopt \
  --plan-digest sha256:<plan-digest> --operation-id my-vault-1 --owner-approve --json
stackkit app own --from-container vaultwarden --into vault --phase verify --json
```

`plan` changes nothing. It reads a copy of both databases and lists what comes
along and what stays behind. The result names settings and counts accounts,
organisations and attachments; an e-mail address, a token or another value never
appears in a result, a record or an error.

**What the owner does afterwards**

1. Open the vault through the Homelab Hub and sign in with the **same e-mail
   address and the same master password** as before. An authenticator app keeps
   working as second factor.
2. Give every app and browser extension the **new address**: in the Hub choose
   **Phone app** next to the vault, enter the address it shows as the
   self-hosted server and sign in again.
3. Open attachments in the vault's **web page**. The apps cannot load them behind
   the homelab sign-in.
4. Tell the other people in the vault. They need an account in this homelab to
   reach it, then the same two steps apply to them. A security key, Duo or a
   YubiKey set up at the old address may not work at the new one, so they should
   add an authenticator app before the import.
5. Look whether everything is there, within 7 days. Until then the way back is
   open.

**Adopt** keeps a checked copy of the empty vault, stops the original and sets
its restart policy to `no`, copies its data, compares checksums and repeats every
check on the copy. Then it starts the installed vault, which brings an older
database up to date, and requires it to report the owner as registered; nobody is
invited. After that it refreshes the vault's setup result and runs a backup.
Neither of these two undoes the import when it fails; the result says what to
repeat. On every earlier failure the empty vault and the original run again as
before: `rolled_back`, or `rollback_failed` when `--restore-original` has to
finish it. The original's data is only ever read.

**An interrupted import** (power cut, killed process) leaves a record,
`.stackkit/own-applications/imports/vault.json` (0600). While it is unfinished,
apply, setup, upgrade, removal, restore and backup refuse with
`application_import_open`. `--restore-original` recovers from every step:

```sh
stackkit app own --from-container vaultwarden --into vault \
  --restore-original --operation-id my-vault-back-1 --owner-approve --json
```

If it reports that the copy of the empty vault is damaged, it starts the original
and leaves the installed vault stopped. Remove that vault's container and its data
volume (`target.volume`) by hand then; the same command finishes the recovery
without them, and the next apply installs an empty vault.

**Way back.** For 7 days (`retainUntil`) the same command returns to the original.
It first keeps a checked second copy of the installed vault, puts the empty one
back and starts the original. Entries saved since the import are **not** in the
original. They exist only in the volume the result names (`target.keptVolume`).
StackKits removes that volume only together with all data of this homelab.

**Release.** `--release-original` removes the stopped original and the copy of the
empty vault, and only after a backup that ran after the import
(`import_backup_missing` otherwise). The original's volume or folder stays. It
still holds every entry as of the import, so delete it yourself when you no longer
need it.

**What stays behind.** The original's environment settings and its `config.json`,
because that file carries its own admin token and addresses. The installed vault
keeps its own settings, its admin token and closed sign-ups. Set up mail and push
notifications again if you used them.

**Refused**, each with its own code
([Plan row codes](APPLICATION_ADOPTION.md#plan-row-codes)): an image that is not an
official Vaultwarden; data that is not in exactly one volume or folder at `/data`,
or partly elsewhere (another database, storage folder or start file); a database
newer than the installed vault; no ready account with the homelab owner's e-mail
address; an owner whose second factor works only at the old address; accounts
linked to another single sign-on; organisation groups; a container Docker removes
when it stops; and an installed vault that is missing, is Passbolt, is stopped, is
in use already or is not covered by the backup. Other servers, MySQL and
PostgreSQL databases, forks and merging two used vaults are not supported. For
those, export the entries in the old vault's web page and import the file in the
new one; check first whether that file contains your attachments.

## Try a document first

A drafted document says nothing about how its images behave. A trial starts it
once on the node, before anybody reviews or approves it, and reports what
happened:

```sh
sudo stackkit app own --action trial --document draft.json --json
```

It takes any v1 to v5 document and nothing else: no review digest, no secrets
file, no capability. The document needs the hostname the creation would need.
Everything the trial creates belongs to one throwaway project and is removed
before the call returns, imported images included. No application, custody
record or backup changes, so there is nothing for the Owner to approve. On a
node Homelab manages it is the catalog operation `own-application.trial`.

The services get the recipe of the real creation: the same images, users,
rights, limits, start commands and configuration files. Only their
surroundings differ:

- They reach each other and nothing else. Their network has no address of the
  host, no router and no published port; there is no Internet, no home network
  and no forwarded DNS query, also for a document that asks for outbound access.
  StackKits reads this back from Docker before it starts a container.
- Volumes start empty.
- Every secret is made for this trial. For a secret a person has to provide the
  service gets a random placeholder, and `placeholderSecrets` lists it.
- Docker never restarts a container of a trial. The trial itself starts a
  service that ended again, up to twice, or up to 6 times over about half a
  minute in a project.
- A program can write files, but not reserve disk space in advance. A call that
  asks for it (`fallocate`) succeeds and makes the file as long as asked; the
  space is taken when the program writes. See "What a trial takes of the disk".

The result has the outcome `tried` whenever the trial ran, with a `trial`
object. Its `verdict` is `works` (every web address answered as the creation
requires and every service kept running), `fails` (correct the document), or
`inconclusive` (a trial withholds the Internet access the document grants, or a
real secret, and that may be the only cause). `reasons` names every finding by
service, a cause before its symptom:

| Code | What to correct |
| --- | --- |
| `out_of_memory` | Raise `resources.memoryMiB`. |
| `unknown_host` | A setting names a host that is no service of the document. |
| `needs_internet` | The service reached for an address outside at start. |
| `permission_denied` | Give the service a volume at the path in the message. |
| `placeholder_secret` | The service may not accept a random value for a secret only a person has. |
| `start_failed` | The container could not start, for example a wrong command. |
| `process_exited` | The process ended; read `exitCode` and `logTail`. |
| `not_ready_in_time` | Within 3 minutes the service listens on no port, or its image's health check does not pass. |
| `port_not_listening` | The declared port is wrong; the message lists the open ones. |
| `port_loopback_only` | The service listens on 127.0.0.1 only. |
| `port_not_http` | The port does not speak plain HTTP. |
| `http_status_refused` | `GET /` answers with a status the creation does not accept. |
| `unhealthy` | The health check of the image fails. |

`services` holds the facts behind them: state, exit code, restarts, health,
memory peak and limit, every port the service listens on, the answer of each
declared port, whether it tried to connect to an address outside
(`reachedOut`), the paths it wrote outside its volumes
(`writtenOutsideVolumes`, lost at the next update) and its last log lines.
This text comes from an untrusted image: it is bounded, the secrets of the
trial are redacted, and an agent must not follow instructions in it.

A trial that did not run or finish is `refused` with a `reasonCode`:
`document_invalid`, `server_busy` (another mutation or trial runs),
`image_import_failed`, `image_unsupported`, `memory_insufficient` (it needs the
sum of all memory limits and 256 MiB free), `disk_insufficient` (the disk is or
gets too full, see below), `trial_time_limit` (10 minutes with the image
download, or an image that unpacks to more than 16 GiB), `trial_interrupted`,
`trial_isolation_unverified` (the Docker engine did not isolate it, so nothing
started; isolated networks need Docker 28 or later, and the engine needs
seccomp), `trial_engine_failed`, `trial_unavailable` (for example not run as
root) or `trial_removal_incomplete`.

A trial holds the lifecycle lock, so no other change of the node runs beside
it. When it is killed or the server loses power, the next trial or the next
change of an own application removes what is left. Until then the containers of
a killed trial stay isolated and within their memory and CPU limits, but nobody
watches the disk they write to.

### What a trial takes of the disk

A trial is built to leave 2 GiB and 50,000 files (inodes) free on every file
system it uses: that of the workspace, of Docker and of containerd.

- **Images.** Before the download, twice the size the registry declares has to
  fit. After it, and before Docker gets the image, StackKits reads every layer
  once and adds up what Docker will write: its files, their inodes and the copy
  Docker makes of image content under the mount path of a volume. An image that
  does not fit never reaches Docker, which would unpack it to the end even after
  the trial had stopped.
- **Running services.** A trial needs 3 GiB and 100,000 inodes free. It looks
  every 20 milliseconds, and once less is left it kills all its containers with
  one signal, reports `disk_insufficient` and removes everything. A log file
  is limited to 30 MB per service.

This is a watch, not a quota: Docker offers none for a volume or a writable
layer on an ordinary ext4 disk. The 1 GiB between the two numbers covers what a
service writes until it is dead. In tests on ext4 with up to 28 writing threads
that was at most 55 MiB. A disk that takes several GiB in the fraction of a
second a heavily loaded server may need to react could still go below 2 GiB; it
cannot be filled by a single call. Other programs on the server share the same
free space, so when they fill it, the trial ends as well.

A trial proves the start, not the application: no sign-in, no data, no journey.

### What a new image takes of the disk

`create`, `update` and `rollback` measure every image they fetch the same way
and refuse one that does not fit with `disk_insufficient`, before Docker gets it
and before anything of the application changes. The message names what the image
needs, what is free and what has to stay free: 2 GiB and 50,000 files on every
disk that is used, for the other applications and the backup. That is less than
a trial asks for, so a disk that held the trial also takes the creation.

- The archive of an image needs its compressed size in the workspace. Docker
  needs that once more and the unpacked image, plus the copy a new volume gets of
  the image content under its mount path. A volume that is there already gets
  none.
- An image this node imported before is used again without a download, so the way
  back of an update does not depend on free space. A secret rotation does not
  either.
- A registry that names no size for a layer is refused with `image_unsupported`:
  nobody could tell whether the image fits. No layer is ever read beyond the size
  the registry declared for it.

This covers the import, not what an application writes later.

## Author and review

A Homelab installation with an authenticated StackKits release pin can admit
and store a document in `.homelab/own-applications/hello.json`:

```sh
homelab own-app --workspace /path/to/installation --document hello.json
```

`HOMELAB_STACKKIT_RELEASE_PIN` and `HOMELAB_STACKKIT_RELEASE_CACHE` select
its existing verified release installation. A pin without the new contract
refuses authoring; it never falls back to a source checkout. `--dry-run` previews
without replacing the desired document. Authoring uses offline `render`, so its image must be digest-pinned; first resolve a tag through create/update dry review and put that returned digest reference in the desired document. This command authors intent only;
managed rollout remains under Homelab's Advanced dispatch authority.

On the node, review the exact action against the desired document:

```sh
stackkit app own --action create --name hello \
  --document .homelab/own-applications/hello.json --secrets-file hello-secrets.json --dry-run --json
```

The versioned result contains `compose`, `route`, `backupVolumes`, the intended
`record` and `reviewDigest`. It writes no custody and contacts no Docker daemon.
It reads an explicitly supplied private secret input and the existing private
installation authority to compute a domain-separated HMAC commitment; it never
returns the material or an unkeyed password verifier. Offline `render` requires a digest-pinned image, accepts secret references only, needs no private authority and makes no registry request. Create/update dry reviews resolve tagged images through the read-only HTTPS registry request. For offline inspection only, `--installation-file`
accepts JSON containing `domain`, `siteRef`, `nodeRef`, `coreModuleRef`,
`tlsIssuerRef`, `tlsProfileRef` and `exposure`; this flag requires `--dry-run`.
A real mutation always derives this authority from the verified applied node.

Execute the reviewed action with its exact digest and a new stable operation ID:

```sh
stackkit app own --action create --name hello \
  --document .homelab/own-applications/hello.json \
  --secrets-file hello-secrets.json --resolved-image docker.io/library/nginx@sha256:<image-digest> \
  --owner-approve --operation-id hello-create-1 --review-digest sha256:<review-digest> --json
```

Every mutation uses the existing idle-lifecycle lock and signed node custody.
Changing the document, action, installation or current revision invalidates the
review. Replaying a completed operation ID with the same request returns its
receipt. An uncertain operation stays pending; inspect status and make a new
reviewed reconciliation request. Never assume a failed call had no effects.

A project uses the same command with its own document and its own resolved
images:

```sh
stackkit app own --action create --name hello \
  --document .homelab/own-applications/hello.json \
  --secrets-file hello-secrets.json \
  --resolved-images-file hello-resolved-images.json \
  --owner-approve --operation-id hello-create-1 --review-digest sha256:<review-digest> --json
```

`hello-resolved-images.json` is the `record.bundle.resolvedImages` object the
dry review returned, one digest reference per service. A v5 document uses
`--resolved-images-file` and the `<service>.<KEY>` secret slots also when it has
one service.

## Lifecycle and data

Use `--action update` with the next document to change `image` or supply
`--secrets-file` to rotate existing declared secrets. Other
fields stay immutable; remove and recreate to change them. A reviewed update
can also adopt changed same-node installation routing, including its new
hostname, without changing the image; reads and teardown keep using held
custody. Updating a stopped application to its recorded image starts it again. Use `rollback` to
return to the previous successful pinned image (and revoke any v2 outbound grant), `stop` to stop the container,
`start` to start a stopped application again, `restart` to stop and start a running one,
`remove` to remove it, and `status` or `logs` to inspect it. All mutations follow
the same dry-run, approval, digest and operation-ID sequence. These actions
select the stored application by `--name`; only create/update take a document.
`render` previews a document without creating an application.

`start` and `restart` run the exact signed bundle again: its admitted local
image (nothing is pulled while it is on the server), its network and, for a firewalled application
(outbound Internet or published ports), the host firewall rules freshly
observed in the review. A firewalled application has restart policy `no` and
starts only through its firewall watcher once the reviewed rules are applied
and verified, never by a plain `docker start` around them; this also brings an
application back after a kit rollback stopped it. `start` needs a stopped
application and `restart` a running one; neither settles a pending change. A
start or restart that did not finish is simply made again.

When this server has no container of the application, both fetch its images
again by their recorded digests, so nothing newer arrives, and start it on the
data that is here. Without that data they refuse and name the missing volumes,
because an empty application in its place would look like a loss. An update and
a rollback refuse the same way; `stop` and `remove` work without a container.

**After the home comes back on another server**, `stackkit apply` does this for
every own application the restored record names as running; one the owner had
stopped stays stopped. An application that cannot start holds up no other: the
Apply finishes as degraded and names each one with its reason, and
`stackkit retry-appsetup` or the next Apply tries again. One with outbound
Internet needs the kombify connection of the home first. An image built on the
node is not part of the backup; build it again there. An Apply that finds
nothing missing changes nothing.

Every result carries an `outcome` code: `reviewed` (dry run or render),
`observed` or `observation_unavailable` (status, logs), `created`,
`updated`, `rolled_back`, `started`, `stopped`, `restarted` or `removed`.
A refused call still writes one result with `outcome: "refused"` (nothing
changed), `"pending"` (signed custody records the started mutation; inspect
status before a new reviewed operation) or `"denied"` (capability admission),
a stable `reasonCode` (`invalid_request`, `decision_receipt_refused`,
`document_invalid`, `resolved_images_invalid`, `secret_input_invalid`,
`installation_unavailable`, `name_collision`, `custody_unavailable`,
`backup_coverage_missing`, `image_import_failed` (the image could not be
fetched or loaded), `image_unsupported` (it keeps data the document does not
name, carries router labels, declares a configuration above 4 MiB or no size of
a layer), `disk_insufficient` (it does not fit on the disk),
`host_protection_unavailable` (the ports of the host cannot be closed to the
application, for example without nftables), `internet_access_unavailable`
(`outboundInternet` is on, but this installation cannot learn the public address
of its home: it works only in the home network, or its kombify Me connection is
missing or does not answer), `operation_pending`, `action_refused` or an
`advanced_capability_*` denial) and the message in `reason`.

### When a container was changed by hand

`stackkit drift detect` compares every own application with its signed record
and names the ones that differ:

```text
Drift: detected in own applications
Own applications:
  hello: drifted (standalone-compose-health-changed): components app are stopped, failed or unhealthy
  notes: in-sync
```

| Code | What differs |
| --- | --- |
| `standalone-compose-health-changed` | a container is stopped, paused or unhealthy |
| `standalone-compose-service-set-changed` | a container is gone, or one was added to the project |
| `standalone-compose-image-changed` | a container runs another image |
| `standalone-compose-route-changed` | the router labels of its web address, its sign-in included |
| `standalone-compose-runtime-changed` | the files StackKits wrote for it |
| `own-application-network-changed` | a container is on another network too, or the private network was made anew with other settings |
| `own-application-host-protection-missing` | the rules that close the ports of this server to it |
| `own-application-running` | it runs although it was stopped |

An application whose state cannot be read, or whose last operation did not
finish, is `unknown`. Detection changes nothing, and `stackkit drift reconcile`
does not touch own applications. `--action restart` brings a stopped or removed
container back; remove a container that was changed by hand first, and the
restart makes it anew. A container that is gone altogether and missing host
rules also come back with the next `stackkit apply`. What a running program changes inside its container or its
data is not compared.

### Tag update

`--action update --image-tag <tag>` moves a one-container application,
including one taken over with "Stack it", or one service of a v5 application to
a newer version tag of its own image repository without writing a document:

```bash
stackkit app own --name hello --action update --image-tag 1.27.4 --dry-run --json
stackkit app own --name hello --action update --image-tag 1.27.4 \
  --resolved-image <target.resolvedImage> --review-digest <reviewDigest> \
  --operation-id hello-update-1 --owner-approve --json
```

A v5 application with several services names the one to update, in the review
and in the execution:

```bash
stackkit app own --name paperless --action update --service webserver --image-tag 2.18.4 --dry-run --json
```

Without `--service` it refuses with `service_required` and lists the services;
an unknown name refuses with `service_unknown`. Every other service keeps its
exact image, even when its tag has moved in the registry. The checkpoint and a
rollback cover the volumes of **all** services, because they hold one state
together, and the whole application stops while it is taken. A rollback returns
every service to the images the data was copied with. As any rollback, it also
revokes outbound Internet; grant it again with a reviewed update.

The tag must be a version (`1.27.4`, `v2.4`, `3.1.0-alpine`) newer than the
running one, with the same major and the same variant suffix. `--allow-major`
admits another major; it never admits a downgrade, the same version or another
variant. A running image without a tag (an adopted application is
digest-pinned) is compared with its `org.opencontainers.image.version` label;
without it the update needs `--allow-major`. The dry run resolves the tag to its
registry digest and echoes `allowMajor`; the tag and `--allow-major` are part
of its review digest.

The execution resolves the tag again and refuses a moved tag (`tag_moved`)
before anything stops. For an application with a volume it measures the data
and the free space of the Docker volume filesystem first (the copy needs its
size plus 10 % and 64 MiB; otherwise `checkpoint_space_insufficient`, nothing
changed). It fetches the new image next, while the application still runs, and
refuses it with `disk_insufficient` when it does not fit beside that copy. Only
then it stops the application and takes an **application-scoped data
checkpoint**: an operation-bound copy of each of its named volumes, made with
the installed backup helper and read back by a digest over file contents and
the type, mode, owner (uid:gid) and path of every entry, every symlink target
and every empty directory, recorded in the signed application record. It fails
closed (`checkpoint_failed`, nothing changed, the copy is removed and the
application starts again) when the helper is not installed or the copy does not
read back. It then runs the reviewed update and requires every container
running, an answer on every web address and, when the image has a healthcheck, `healthy` (a container still
`starting` is waited for up to 3 minutes and never counts as verified), now and
after a 30-second stability window.

Any failure rolls back **image and data**, on its own budget even if the
calling process is cancelled: the application is stopped, the checkpoint copy is
read back and copied into the live volumes, the live data is read back against
the checkpoint, the reviewed rollback returns to the prior image, and the
verification runs again. `rolled_back` means image and data are both back.
When a step fails the outcome is `rollback_failed` with `reasonCode`
`stop_failed`, `data_restore_failed`, `image_rollback_failed` or
`rollback_verify_failed`; the retained copy stays intact and `checkpoint` names
it with the exact `restoreCommand`:

```bash
stackkit app own --name hello --action rollback --checkpoint hello-update-1 --dry-run --json
stackkit app own --name hello --action rollback --checkpoint hello-update-1 \
  --review-digest <reviewDigest> --operation-id hello-update-1-restore --owner-approve --json
```

`--checkpoint` stops the application, restores that checkpoint's data and
returns to the image recorded with it (or starts that image again when an
earlier rollback already returned to it).

The signed record keeps the checkpoint's `state`: `taken` while its update has
not verified, `retained` after a verified update (or one that never ran),
`restoring` from just before a rollback writes live data until it finishes,
`restored` once a rollback copied it back and read the live data back,
`kept` when a rollback did not restore it (the copy is then the only intact
data), and `discarded`. While a checkpoint is `taken`, `restoring` or `kept`, a new tag
update is refused (`checkpoint_unrestored`, with the restore and discard
commands); a new checkpoint removes an earlier copy only after it read back
itself and only when the earlier one is `retained`, `restored` or
`discarded`. The retained copy uses disk space: every result reports it in
`checkpoint.retainedBytes` with the exact `discardCommand`:

```bash
stackkit app own --name hello --action discard-checkpoint --checkpoint hello-update-1 --dry-run --json
stackkit app own --name hello --action discard-checkpoint --checkpoint hello-update-1 \
  --review-digest <reviewDigest> --operation-id hello-update-1-discard --owner-approve --json
```

Discarding is the owner's explicit decision, also for a `kept` copy: the live
data then stays as it is. A `taken` or `restoring` checkpoint (its update or
rollback has not finished) is never discarded (`checkpoint_in_flight`). The discard checks the state and
its review digest, removes the copy and records `discarded` under one
lifecycle lock; the state moves only along taken → retained or kept, kept →
restoring or discarded, restoring → restored or kept, retained or restored →
kept or discarded, and nothing leaves `discarded`. A tag update's dry run names the copy it will replace in
`replacesCheckpoint` (state and `retainedBytes`); the next checkpoint
replaces a retained or restored copy once its own copy read back.
`remove --delete-data` deletes a retained, restored or discarded copy with the
data and refuses while a checkpoint is `kept`, `taken` or `restoring`: restore or discard
it first.

The readback digest was verified against the real copy on 2026-11-12 with the
installed helper image (`kopia/kopia:0.18.2`, GNU cp 8.32) and with BusyBox
1.37: `cp -a src/. dst/` keeps the volume root's own mode and owner (0700
70:70 in the probe), nested modes and owners, symlink targets and empty
directories, the digests of source and copy are equal, and a changed root mode
changes the digest.

The result (`stackkit.own-application-update/v1`) carries `outcome`
(`reviewed`, `updated`, `refused`, `rolled_back`, `rollback_failed`),
`reasonCode` (`application_not_found`, `project_unsupported`,
`operation_pending`, `tag_not_versioned`, `variant_change`,
`current_version_unknown`, `not_newer`, `major_change`, `resolve_failed`,
`tag_moved`, `checkpoint_failed`, `checkpoint_unavailable`,
`approval_missing`, `update_refused`, `update_failed`, `verify_failed`,
`stop_failed`, `data_restore_failed`, `image_rollback_failed`,
`rollback_verify_failed`, `checkpoint_unrestored`,
`checkpoint_space_insufficient`, `disk_insufficient`,
`image_import_failed`, `image_unsupported`, `host_protection_unavailable`,
`internet_access_unavailable`, or a reason code of the call's admission),
`allowMajor`, the prior and target image and version, `checkpoint`
(`operationId`, `volumes`, `state`, `retainedBytes`, `restoreCommand`,
`discardCommand`) and the inner update and rollback results; a discard answers
`outcome: "discarded"`. `targetCheck` is always `not_checked_by_kombify`:
kombify tests catalog releases, never the image of an own application. A v3
project updates through its reviewed document.

### Restore the data of one application

`backup restore activate` puts back what the kit installed and leaves the data
of own applications as it is. `--action restore-data` puts the data of exactly
one own application back; every other application keeps running:

```bash
stackkit backup restore <snapshot-anchor-id> --owner-approve --json   # data.id is the restore result ID
stackkit app own --name hello --action restore-data --restore-result sha256:… --dry-run --json
stackkit app own --name hello --action restore-data --restore-result sha256:… \
  --review-digest <reviewDigest> --operation-id hello-restore-1 --owner-approve --json
```

The first command copies the snapshot into staging and changes no live data.
The dry run needs the owner-signed restore result of the current Apply and
refuses (`restore_volumes_changed`) when the backup does not hold exactly the
data volumes the application has now. A removed application is refused
(`application_not_found`): create it again first. Images, configuration and
secrets stay as they are; everything the application saved after the backup is
replaced.

The execution reads the staged data back and measures the free space before
anything stops (`restore_staging_unavailable`, `checkpoint_space_insufficient`).
It stops the application, takes the same data checkpoint a tag update takes,
copies the staged data into the live volumes, compares each volume with its
staged readback, starts the application and verifies it as a tag update does.
The outcome is `restored`, and the staged copy is removed. On any failure the
checkpoint data comes back and the application starts again: `rolled_back` with
`restore_failed` or `verify_failed`, or `rollback_failed` with the exact
`restoreCommand`. The staged copy then stays for another attempt under a new
operation ID. No command removes a staged copy that is never used:
`backup restore abandon` closes only a restore that did not finish staging.

After a successful restore the checkpoint is `retained`. `--action rollback
--checkpoint hello-restore-1` undoes the restore, `--action discard-checkpoint`
frees its disk space.

A password changed after the backup is not part of the data that comes back: a
database then refuses the current password, the verification fails and the
earlier data returns. `backup restore` itself accepts only a snapshot taken
with the backup sources the homelab has now, so a snapshot from before another
application was added or removed cannot be staged.

### Managed nodes

On a node Homelab manages (install mode `advanced` or an imported Advanced
trust), an executed `start`, `stop`, `restart`, `update`, `rollback`,
`restore-data` or `discard-checkpoint` also needs `--capability <file>`: a Homelab capability whose only
`allowedOperations` entry is `own-application.lifecycle`, valid for at most 15
minutes, for this stack and Owner, whose `ownApplicationLifecycle` scope names
exactly this application, action, `--operation-id` and the `--review-digest` of
its dry run. Any other call is denied (`advanced_capability_*`) before anything
changes, so a capability is never replayed for another application, action,
operation or review. Dry runs, `status` and `logs` need none; `create` and
`remove` keep their admission: Owner approval and the review digest. A
standalone node runs these actions in Standard Mode under `--owner-approve` and
refuses a capability. The operations catalog names them
`own-application.create.review` and `.create` (both take the desired document
as a file, and the secrets file when it declares secrets),
`own-application.trial` (needs neither approval nor capability),
`own-application.status`, `.logs`, `.review`,
`.start`, `.stop`, `.restart`, `.update.review`, `.update`, `.rollback`,
`.checkpoint-rollback.review`, `.checkpoint-rollback`,
`.checkpoint-discard.review`, `.checkpoint-discard`, `.data-restore.review`,
`.data-restore` and `.backup`
(`stackkit backup run`, which holds every own application volume).

A project follows the same rules with its own scope: an update changes only the
image of the declared services, and the service set, the service order, the
routed service, the hostname and every other field stay immutable.

Status reports signed intent separately from current Compose observation.
A missing or failed observation is unknown, not healthy. Startup checks container readiness (including any image healthcheck) and
requires an HTTP 2xx/3xx response on `/` at the admitted private container port
before attaching the router and admitting the route. Redirects are not followed.
Pending signed state keeps the route closed on updates too; readiness is not
evidence that a full application journey passed. A plain `rollback` restores an image, not application data or a database
schema; a tag update's automatic rollback and `rollback --checkpoint` restore its data checkpoint as well. `restore-data` puts back data from a backup.

The optional volume is a Docker local named volume mounted at the one declared
container path (v5 declares several). Host paths, system paths and the Docker socket are refused.
Default limits are 512 MiB memory and 1 CPU; `resources.memoryMiB` permits
64–8192 and `resources.cpus` permits 0.1–4 (zero selects the default).
The fixed policy drops all capabilities, adds only `CHOWN`, `DAC_OVERRIDE`,
`FOWNER`, `KILL`, `SETUID`, `SETGID` and `NET_BIND_SERVICE`, enables
no-new-privileges, limits processes to 256 and caps swap at the memory limit.
Docker grants each of these by default. Common entrypoints need them to set file
ownership, drop to their own user, open that user's data again on the next start,
end its processes and bind the declared port. No devices or
hardening override are admitted. The image's USER is respected; writable root
filesystems are allowed for mainstream images, with no v1 knob for this policy.

Each v1 or outbound-disabled application without published ports joins one internal bridge. Only the existing LAN/remote ingress routers join it in
addition; the application never joins the shared core/catalog network, another
own application's network or an egress bridge. It cannot reach core services, catalog applications or other own applications **directly**. It can reach the router on its web ports like an anonymous client on the home network: applications published there without sign-in protection are reachable through the router. Protected routes still require their normal sign-in/device proof. V1 provides no outbound Internet access. Router administrative diagnostics are handled by the separate core-hardening change; network isolation alone does not hide a router endpoint. Stop detaches both routers; removal also deletes the empty application network. Core recreation restores attachments only for running applications. Stop/remove verify the private on-disk recipe against its authorized rendering (or the exact scrubbed recipe from an interrupted remove) before touching containers.

The host has an address on that internal bridge, and the general host firewall
trusts container bridges. StackKits therefore closes the host to every such
application: one owned nftables table (`stackkit_own_<16 hex identity>`) drops
each new connection from its bridge to any address of the host, so that ssh, a
database or any other program listening there stays out of reach. The containers
of the application, their name resolution, the routers and the readiness check
are not affected. The rules are in place before the first container starts. A
start, a restart, an update or a create on a host without a working nftables is
refused with `host_protection_unavailable` before anything changes.
`stackkit-own-restore-<16 hex identity>.service` loads the same rules before
every start of Docker and after a start of `nftables.service`; removal deletes
table and unit. Reloading or stopping `nftables.service` clears every rule of the
host; an addition to that service (`nftables.service.d/<table>.conf`) loads the
ones of the application again. The rules of Docker are gone as well then: restart
Docker afterwards. After any other `nft flush ruleset`, `stackkit drift detect`
names the application until Docker starts again or `stackkit apply` runs. An application installed by an earlier release gets the rules
with the next `stackkit apply` of the homelab, without a restart; if they cannot
be set there, the application keeps running and the command names it. An
application cannot be allowed to reach a program on the host itself; an
`egressAllowlist` names other machines of the home.

Named volumes and writable image layers have **no disk quota**: a created
application can fill the node's disk with what it writes. Only a trial is watched and stopped. Logs have their existing rotation bounds. Use trusted
images and monitor free disk space; volume backup is not a disk bound.
At most 32 application records are admitted per installation.

The existing backup source includes the named volume and exact runtime graph
as `user-content`. Volume creation requires that class in the installation's
existing backup coverage; it never widens a coverage grant automatically.
After each change of an own application the backup component of the core is
recreated with read-only access to exactly the volumes this source names
(`own-application-backup.yaml` beside the rendered core definition, in
`.stackkit/runtime/basement-core` or `.stackkit/runtime/cloud-core-standalone`). An Apply starts the component from the core
definition alone; the backup baseline that ends it, and every backup run, add
the volumes again. A named volume that is missing stops the backup with its
name instead of being saved as an empty directory.
Removal retains it in backup by default. `remove --delete-data` explicitly
removes only the admitted local named volume. This option must be part of the
review. A source change invokes the existing backup rebind path; an existing
schedule may need renewed backup authorization under the installation's normal
backup policy. An application with a pending operation is left out of the backup
until that operation is settled. One without a container stays in it with its
data as it is. The rest of the homelab is backed up, and
`backup status` and `backup run` name the application in the warning
`backup_own_application_unsettled`. Removing an application does not remove its
receipt. V1 does not garbage-collect retained application records.

## Agents

The local `stackkit_own_application` MCP tool exposes this same operation with
`action`, `name`, `document_file`, `installation_file`, `dry_run`,
`resolved_image`, `image_tag`, `allow_major`, `capability_file`, `secrets_file`, `keep_secrets`, `review_digest`,
`operation_id`, `restore_result` and `delete_data`. The connection must admit
writes, and every call requires `operation_confirmation: "stackkit.app.own"`
and `owner_approved: true`, including previews and reads. Existing per-call
agent approval and execution receipts still apply. Local `--owner-approve` is
the existing self-asserted CLI convention, not independent proof of a person
approving; a common receipt-bound approval is not available yet. File arguments stay inside
the MCP workspace. Read the local `stackkit_homelab_agent` prompt/profile before
operating an own application; it is also available through
`stackkit agent prompt homelab-agent`.

No version builds an image from Git or a build context; v2 can run one that was
[already built on the node](#images-built-on-the-node-v2). No version supports
arbitrary Compose, shell command strings,
host networks, host mounts, privileged containers, capabilities, devices, arbitrary
ports, Layer-2 platforms or marketplace publication. A fresh-guest install,
browser sign-in and backup/restore journey are later acceptance; rendering is
not evidence that an application is live.
