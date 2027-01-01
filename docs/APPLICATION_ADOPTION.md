# Existing application adoption

StackKits takes over an existing application in one of three ways:

| Path | Container | Contract | Takes over |
| --- | --- | --- | --- |
| `stackkit application` (this page) | kept in place, same container ID | First-Class in-place lifecycle profiles (`home-assistant-container-in-place/v1`, `vaultwarden-container-in-place/v1`, `cloudreve-container-in-place/v1`) | power control and source verification only |
| `stackkit app own --from-container` ("Stack it") | **recreated** as a new container (new ID, bounded downtime); the original is stopped and retained | `homelab.own-application/v4`, profile `own-application-adopted/v1` | the full own-application lifecycle: update (also to a newer tag), rollback, start, stop, restart, backup, logs, status |
| `stackkit app own --from-container … --into vault` | stopped and retained; only its **data** is copied | the installed vault use case | the accounts, entries, organisations and attachments of a Vaultwarden; the vault itself stays the one StackKits installed |

The last one needs the vault installed and still empty
([Bring an existing Vaultwarden into the installed vault](OWN_APPLICATIONS.md#bring-an-existing-vaultwarden-into-the-installed-vault)).

"Stack it" works for any single container that fits its rules, and with
`--adopt-compose-project` for a Compose project of 2 to 8 services (then
`homelab.own-application/v3`, or v5 when a service keeps several data mounts). A
v3 project has no update to a newer tag; it changes through a new document. It
is described
in [Run your own container](OWN_APPLICATIONS.md#stack-an-existing-container-v4).
It keeps the container's published host ports with their original bind
addresses, also when outbound Internet is off (`--no-outbound`): the ports then
run on the managed firewall bridge with an ingress-only ruleset that only
answers connections made to the application
([Published ports without outbound Internet](OWN_APPLICATIONS.md#published-ports-without-outbound-internet)).
After a host reboot such an application comes back through its boot-time
restore unit (systemd 244 or newer).
The in-place path below stays as it is for its supported profile.

### Plan row codes

Every row of a "Stack it" `inspect`, `plan` or `adopt` result
([`stackkit.own-application-adoption/v1`](../schemas/stackkit-own-application-adoption-v1.schema.json))
carries a stable machine `code` and its structured `values` (all strings) next
to the English `reason`. Clients translate and match by code and values; the
reason text may change between releases, the codes do not.

| Code | Status | Values |
| --- | --- | --- |
| `compose_single_service_adopted` | kept | `project`, `service` |
| `compose_project_adopted` | kept | `project`, `services`, `count` |
| `image_pinned_by_digest` | kept | `image`, `pinned` (plus `service` for projects) |
| `volume_copied_checksummed` | kept | `source`, `mountPath`, `madeWritable` (plus `service` for projects) |
| `data_size_measured` / `data_size_not_measured` | kept | `bytes`, `files`, `freeBytes` / `source` |
| `environment_empty_kept` | kept | `names` |
| `environment_values_to_custody` | changed | `names` |
| `secrets_classified` | kept | `names` |
| `http_port_routed` | kept | `port`, `candidates` (plus `service` for projects) |
| `port_kept` | kept | `hostIP`, `hostPort`, `containerPort`, `protocol` |
| `port_random_dropped`, `port_ipv6_only_dropped`, `port_dropped_v3_project` | changed | `binding` |
| `port_router_owned_dropped` | changed | `binding`, `hostPort` |
| `outbound_none_kept`, `outbound_kept_firewalled`, `outbound_turned_off` | kept / changed | none |
| `restart_unless_stopped`, `restart_by_firewall_watcher` | changed | `from`, `to` |
| `own_private_network` | changed | `networks` |
| `hostname_route_with_sign_in` | changed | none |
| `container_recreated` | changed | `containerId` (12 characters) |
| `downtime_estimated` | changed | `seconds`, `maxSeconds` |
| `readiness_answered`, `readiness_wrong_status`, `readiness_no_answer`, `readiness_not_probed` | kept / changed | `port`, `httpStatus` |
| `healthcheck_from_image`, `cgroupns_daemon_default`, `read_only_root_dropped` | changed | none |
| `capabilities_fixed_policy` | changed | `dropped` |
| `host_override_dropped` | changed | `override` (extra-hosts, dns, sysctls, tmpfs, group-add, ulimits), `count` |
| `tmpfs_mount_dropped` | changed | `mountPath` |
| `timezone_mount_dropped` | changed | `mountPath`, `source` |
| `resources_bounded` | changed | `memoryMiB`, `cpus` |
| `data_volume_replaced` | changed | `volume` |
| `import_config_file_left`, `import_clients_new_address`, `import_attachments_web_only` | changed | none |
| `import_settings_left` | changed | `names` |
| `import_other_accounts` | changed | `count` |

Refusals (status `refused`): `refused_already_managed` (`container`),
`refused_compose_project` (`project`, `service`, `siblings`),
`refused_compose_too_many_services` (`project`, `count`, `limit`),
`refused_http_service_ambiguous` (`candidates`),
`refused_shared_user_network` (`network`, `containers`),
`refused_local_only_image` and `refused_image_reference` (`image`),
`refused_registry_image` (`image`), `refused_custom_command` (`arguments`),
`refused_user_override` (`user`), `refused_host_network`,
`refused_container_network` (`mode`), `refused_privileged`,
`refused_added_capabilities` (`capabilities`), `refused_devices` (`count`),
`refused_shared_namespace` (`namespace`, `mode`), `refused_relaxed_security`
(`option`), `refused_volumes_from` (`containers`), `refused_custom_runtime`
(`runtime`), `refused_legacy_links` (`count`), `refused_host_user_namespace`,
`refused_docker_socket` (`mountPath`), `refused_bind_outside_data_roots`
(`mountPath`, `source`, `dataRoots`), `refused_mount_type` (`mountPath`,
`type`), `refused_multiple_data_mounts` (`count`),
`refused_shared_data_mount` (`source`, `mountPath`, `service`), `refused_image_volume`
(`mountPath`), `refused_environment_entry`, `refused_multiline_environment`
(`name`), `refused_environment_value_size` (`name`, `limitBytes`),
`refused_environment_count` (`variables`, `secrets`, `limit`),
`refused_unknown_secret_env` (`name`), `refused_http_port_ambiguous`
(`candidates`), `refused_name` (`name`), `refused_existing_application_volume`
(`volume`), `refused_data_unmeasurable` (`source`), `refused_data_disk_space`
(`bytes`, `freeBytes`), `refused_contract`, `refused_review` and
`refused_review_outbound` (both carry the create review error as
`reason`; the outbound one suggests `--no-outbound`).

The `import_*` codes and these refusals belong to `--into vault`
([Bring an existing Vaultwarden into the installed vault](OWN_APPLICATIONS.md#bring-an-existing-vaultwarden-into-the-installed-vault)):
`refused_source_image` (`image`), `refused_source_data_mount` (`mountPath`),
`refused_source_external_data` (`name`), `refused_source_not_kept`,
`refused_source_state` (`state`), `refused_source_database`,
`refused_source_newer`, `refused_source_owner_missing`,
`refused_source_owner_not_ready`, `refused_source_second_factor`,
`refused_source_sso_links` and `refused_source_org_groups` (`count`),
`refused_target_not_installed`, `refused_target_busy`,
`refused_target_not_empty` (`accounts`), `refused_backup_coverage`, and
`import_plan_stale` and `import_backup_missing`, which refuse adopting and
releasing.

`stackkit application` adopts a supported existing native application without
recreating its container or bootstrapping native accounts. All admitted
First-Class in-place profiles require an official image repository with an
immutable `RepoDigest` on `linux/amd64` or `linux/arm64`, run either via
Compose or standalone `docker run`, with one initialized, exclusive persistent
data mount, non-privileged execution, and a locally bound HTTP listener (or
host networking). Privileged containers, raw disk/memory devices, shared data
mounts, modified image entrypoints/commands, and unqualified or local-only
images remain refused.

### Supported First-Class in-place profiles

| Workload / Package | Profile | Official images | Data mount | Default port | Verification | Safe env allowlist |
| --- | --- | --- | --- | --- | --- | --- |
| `smart-home` (Home Assistant) | `home-assistant-container-in-place/v1` | `ghcr.io/home-assistant/home-assistant`, `homeassistant/home-assistant`, `lscr.io/linuxserver/homeassistant` | `/config` (RW bind or volume) | `8123` | Read-only `/config` hash + existing native Owner grant (`--owner-file`) | `TZ`, `LANG`, `LC_ALL`, `PUID`, `PGID`, `UMASK`, `DISABLE_JEMALLOC` |
| `vault` (Vaultwarden) | `vaultwarden-container-in-place/v1` | `vaultwarden/server`, `ghcr.io/dani-garcia/vaultwarden` | `/data` (RW bind or volume) | `80` (or `ROCKET_PORT`) | Read-only `/data` hash (`db.sqlite3` / `config.json`) + local `GET /alive` | `TZ`, `DOMAIN`, `SIGNUPS_ALLOWED`, `ROCKET_PORT`, `WEBSOCKET_ENABLED`, `ADMIN_TOKEN` (hashed-only in digest) |
| `files` (Cloudreve) | `cloudreve-container-in-place/v1` | `cloudreve/cloudreve`, `ghcr.io/cloudreve/cloudreve` | `/cloudreve/data` (RW bind or volume) | `5212` (or `CR_CONF_SYSTEM_LISTEN`) | Read-only `/cloudreve/data` hash + local `GET /api/v4/site/ping` or `/api/v3/site/ping` | `TZ`, `CR_CONF_SYSTEM_LISTEN`, `PUID`, `PGID` |

For Home Assistant, optional USB/serial radio devices (`/dev/ttyUSB*`,
`/dev/ttyACM*`, `/dev/ttyAMA*`, `/dev/serial/by-id/*`, `/dev/serial/by-path/*`,
`/dev/hidraw*`), custom integrations (`custom_components/`), external recorders
(`db_url:`), and official image digest drift are recorded as structured
preservation notices while keeping `/config` read-only and hashed.

### Home Assistant OS and supervised installations

`stackkit application inspect smart-home` also reads the Home Assistant
container that a Supervisor manages, on Home Assistant OS and on a supervised
installation. It needs the same Owner grant and runs the same read-only probe.
The result carries the profile `home-assistant-supervisor-read/v1` with mode
`observe` and admits no operation: `adopt` refuses it, and nothing on the host
or in the installation is changed.

`source.unproven` names what the read cannot state completely. Radio devices are
taken from the integrations' configuration. Devices that only an add-on uses are
not visible, so `devices` is always listed there with `addons_not_read`, or with
`not_readable` when the integrations' configuration could not be read. The
Supervisor's access token never enters the result or its digests.

### What a Home Assistant installation consists of

The plan of a Home Assistant inspection also carries `contents`: every add-on,
custom integration, community package, database, network storage and external
service as one item.
The probe reads them from Home Assistant's own device registry, the HACS store,
the integrations' manifests and the recorder setting. It asks no Supervisor and
needs no further access.

| Kind | Read from | Never stated |
| --- | --- | --- |
| `addon` | device registry, written by Home Assistant for each installed add-on | options, devices; for a local add-on also slug and name |
| `custom_integration` | `custom_components/`, HACS store, device registry | the manifest name when it was installed by hand |
| `community_package` | HACS store (cards, themes and other categories) | repository owner |
| `database` | recorder setting or the local database file | address, user, password, database name |
| `network_storage` | device registry, written for each storage the Supervisor mounts | its name, server and path |
| `external_service` | the integrations' configuration and the top level of `configuration.yaml`, for `mqtt` and every integration whose manifest in the installed release says `integration_type: service` | address, account, credentials |

`contents.unproven` names each kind that is not listed completely. An absent
item of such a kind is unknown, not absent from the installation.
`manual_not_listed` means that `www` or `themes` hold more than HACS installed. An item leaves out every field that the read could not prove.
Listing an item neither adopts nor manages it. Several brokers appear as several
items, and a service whose place is not proven has the location `unknown`.

`contentsDigest` covers all of `contents` except the number of registered
devices, and `planDigest` covers `contentsDigest`. When a listed part, the
configuration, the accounts or the container change after the inspection, `adopt`
refuses the earlier plan with `stale_revision` before it writes anything. The
receipt keeps the digest, so a later update of a part does not break the
adoption.

Home Assistant renews the access token of an OAuth connection on its own. For
such a connection the configuration digest leaves out the access token, its
expiry and the time the entry was last changed, so a renewal alone keeps the plan
valid. Everything else counts: account, provider, scope, target, options,
passwords, API keys and the refresh token, which proves that the connection is
the same. A provider that also replaces the refresh token therefore still voids
the plan.

### Which settings the installed release accepts

`contents.settings` lists the basic settings (the `homeassistant:` section) with
type and allowed values. The probe parses the source files of the release inside
the container and never runs them. It states them only when that release is the
one the installation last started; otherwise `contents.unproven.setting` says why
(`version_differs`, `not_readable` or `not_conclusive`). No other release and no
default stands in for it.
Next to a list, `contents.unproven.setting` means that this installation makes a
basic setting the release does not list, including one it only drops, or that the
probe could not tell. It reads plain block lines of `configuration.yaml` and
follows no include, package, merge key or inline mapping. The key itself is not
reported.

A setting with `unproven: type` or `unproven: allowed` is checked by code of the
release that does not state its rule as data. Configured values never enter the
result. Settings of single integrations are not covered and stay unknown.

The workspace needs its existing canonical StackSpec, resolved plan and local
Owner custody. The target workload (`smart-home`, `vault`, or `files`) need not
already be selected: inspection prepares its proposed selection through the
existing CUE authoring and resolver in memory, at the Owner's exact local site
and node. It preserves the running StackSpec and plan files, and binds the
proposal to their retained baseline. No generation or Apply runs. Later
operations deterministically derive the same authority and refuse a changed
baseline.

For `smart-home`, sign in through native Home Assistant and place an existing
current Owner grant in a private workspace-relative file, default
`.stackkit/setup/home-assistant-owner.json`:

```json
{"accessToken":"<existing native Owner access token>"}
```

Restrict the file to its OS owner. Adoption does not initiate native sign-in,
issue tokens, reset passwords or replace accounts. An absent, expired or
unverified Owner grant returns actionable denial guidance.

```sh
# Replace <workload> with smart-home, vault, or files
stackkit application inspect <workload> --container-id <full-container-id> --json
stackkit application adopt <workload> --container-id <full-container-id> \
  --plan-digest <reviewed-plan-digest> --operation-id <adoption-id> --owner-approve --json
stackkit application verify <workload> --json
stackkit application control <workload> --action restart \
  --operation-id <restart-id> --owner-approve --json
stackkit application release <workload> --adoption-id <adoption-id> --operation-id <release-id> --owner-approve --json
```

The existing lifecycle journal holds signed Owner evidence. The adopted scope
is container power control and source verification; native configuration,
accounts and persistent data stay native-owned. Verification checks the exact
container/image and current configuration/account digests. A dispatched power
operation is durably marked before execution; retries reconcile read-only and
never blindly repeat a restart. Fresh generation, Apply, setup and removal are
blocked while the binding remains active. Release relinquishes power-control
custody and retains the application, its power state and its data.

A home with such a binding does not join Homelab: `stackkit advanced trust
import` is refused with `application_binding_preserved` before it changes
anything, and the home stays standalone. Release the application first, then
add the home again.

Release stays available after another StackKits version or plan resolves for
this workspace. The signed receipt names what ends, and the release receipt
records the authority that ended it. Verification, start, stop and restart are
then refused with `stale_revision` until the application is released, inspected
and adopted again.

When the owner updates the application and Docker no longer knows the adopted
container, a newly inspected and approved plan for its successor replaces the
binding. While the adopted container still exists, running or stopped, a second
adoption is refused and the first one has to be released.

### Restart and recovery

Use a distinct operation ID for each new action. Reuse an ID only to
reconcile that exact action. Both `application control --action restart`
and `service restart` on an adopted workload respect the latest signed
stop. New requests return `application_stopped_by_owner` without calling Docker,
even if someone has since started the container outside StackKits.

If the signed receipt allows a restart but Docker reports a stopped
container, the node returns `application_not_running`. This check cannot
distinguish a crash from an intentional native stop. Replaying that operation
ID still returns the refusal after a native start. Neither denial calls for
an automatic retry. Once the owner decides to resume, use a separate start.

```sh
stackkit application control <workload> --action start \
  --operation-id <start-id> --owner-approve --json
```

StackKits serializes its own actions. A separate Docker client can still
stop the container between inspection and dispatch. Docker can start it
again in that interval. Avoid concurrent power changes from other clients.

Run these checks on disposable Cloudreve and Vaultwarden installations.

1. Stop the adopted application and try both restart commands. Check that
   the signed receipt is unchanged and the container stays stopped.
2. Start it explicitly, restart it once, then replay that restart ID. The
   replay must return the same receipt without changing the container's
   start time. Stop it through StackKits and retry the old restart ID.
   Expect `operation_conflict` and an unchanged stop receipt.
3. Start it explicitly, then stop it from its native runtime. A new restart
   must return `application_not_running`. Start it natively and retry the
   refused ID. Expect the same refusal and no further power change.
