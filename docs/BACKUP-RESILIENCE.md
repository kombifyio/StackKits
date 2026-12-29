# Backup resilience

> Verified implementation: 2026-09-02. An archive receipt and a successful
> application recovery are separate evidence.

## Current behavior

| Operation | Implemented behavior | Evidence still needed |
| --- | --- | --- |
| Native v2 Kopia backup | Owner-authorized configure, journaled writer stop/resume, crash-consistent snapshot with CUE retention, signed snapshot anchor and staged restore; Full and Lite Core include selected `backup: true` standalone-Compose volumes | Database-specific application consistency, functional data/client restore checks and final live target evidence |
| Local backup schedule | Every converged Apply configures the repository and starts a systemd trigger bound to the exact CLI, Plan, Apply and CUE UTC schedule; only the Owner stops it; ordinary backup journals own execution and retries | Final candidate timer, missed-run and restart evidence on a real systemd host |
| Copy on a connected drive | `stackkit drive use` mirrors the encrypted repository after every backup run and seals its passphrase to the Owner's recovery key; `stackkit drive restore` reads it back without the original server, as files or as the whole home with its settings and keys | The copy, an interrupted copy and the file restore ran against real Kopia 0.18.2 and simulated disks on Ubuntu 24.04 (2026-12-21); the home record on the drive ran against real Kopia 0.18.2 on Ubuntu 24.04 (2026-12-22): 32 checks with an unfinished backup run, an interrupted copy, a foreign key and a manipulated drive; the whole-home restore onto an empty server and a complete homelab with a real USB disk are still to run |
| Photo libraries | Copied separately after every backup run while the applications keep running, to the backup drive or, while there is room, to the server's own disk; `stackkit backup photos restore` and `stackkit drive restore` write them back into an empty folder, and `stackkit backup restore activate` puts missing files back into the live library | The copy, an interrupted copy, the change to a drive, missing space and both restores ran against real Kopia 0.18.2 on Debian/Ubuntu (2026-12-21); a complete homelab with a large real library is still to run |
| Emergency export | Generated v2 backup contract or explicit local sources streamed into an age-encrypted tar/gzip archive with manifest, SHA-256 checksums and restore runbook | Live application restore drill and complete per-application source selection |
| Emergency restore | Authenticates the full encrypted archive, validates every listed file, and publishes a new private staging directory | Database import, service activation, login and real client access |
| Off-host recovery | An owner-held archive can be decrypted on a replacement machine without the original host, Kopia or a Kombify account | Independent storage and separately retained age identity |

CUE owns backup policy. A schedule or restore interval is intent, not evidence
that a scheduler ran. The current local Kopia runtime is explicitly
`idle-until-owner-command`; the schedule issues that command under the Owner's signed authority. Its exact source policy proves only the Core and
selected `backup: true` standalone-Compose volume set bound to the selected Full
or Lite Core Plan and node. External application storage, database-consistent
dumps, actual scheduled execution and functional application recovery each require
their own current evidence. The restore verifier checks Core and all selected
local application runtimes, including their actual HTTP health result; this is
not proof of database integrity, restored user content or client login.

New snapshots from the Docker runtime retain the authenticated `restored`
quiescence payload in both the signed snapshot anchor and completed journal.
It binds the graph, exact container identities and mounts used by the stop/resume
operation. Missing or unfinished quiescence prevents completion. Historical
anchors without that optional payload remain readable but provide no writer
quiescence evidence. The consistency classification remains `crash-consistent`.

Fresh journals also retain `captureStartedAt` from before their first writer
stop. The original timestamp survives retries and is authenticated with the
completed snapshot anchor. Historical journals do not acquire a timestamp
during recovery. `createdAt` remains the repository's snapshot completion time;
it must not make a long backup appear to contain newer data.

The source policy resolves `backupPolicy.retention` from CUE and explicitly
sets and reads back the daily, weekly, monthly and yearly Kopia buckets.
Hourly and latest buckets are zero, so inherited Kopia defaults cannot widen
the selected policy. Ordinary snapshots may expire when a new snapshot is
created. Upgrade checkpoints and restore-activation safety snapshots are pinned
at creation and remain retained. Kopia changes a manifest's ID when its pins
change, so the runtime does not rewrite pins on an existing signed anchor.
Historical unprotected anchors are not retroactively described as protected.

The size in the snapshot receipt comes from the manifest's `rootEntry.summ.size`,
including zero. Kopia 0.18.2 can include the length of cached symbolic link
targets in `stats.totalSize` when listing a snapshot. Creation omits those
statistics. Using the manifest on both paths keeps the same snapshot bound
to the same receipt. If the manifest has no size, statistics alone do not
establish how much space a restore needs. The owner signature and exact
receipt comparison are still required. Never edit a stored anchor to make
a restore pass.

An interrupted restore of an unprotected source blocks new snapshots that
could expire that source. Retry the restore with its reported operation ID. If
the approval expired, explicitly authorize a new restore of the same source;
only its successful signed result releases the older pending attempt. A
changed, incompatible source topology can be released with `stackkit backup
restore abandon <operation-id> --owner-approve`. The terminal decision is signed;
it preserves the original recovery evidence, touches no repository or live data,
and prevents reuse of that restore operation ID. Deleting the journal is not a
supported recovery step.

Restore staging and verification must finish inside the original signed Owner
approval window. The final verifier must report an observation from the current
invocation; replayed, future-dated or canceled verification cannot complete the
operation. A fresh retry reuses already staged bytes. If approval has expired,
authorize a new operation instead of extending the old grant.

The [local schedule](../addons/backup/README.md#local-schedule) lowers the CUE
cadence into an explicitly enabled systemd timer. It invokes the same CLI backup
path under the existing lifecycle lock. `backup schedule status --json` shows
authorization, timer state and the last scheduled attempt separately. An active
timer without a completed signed snapshot is not evidence of protected data.

`stackkit backup status` exposes owner-authenticated snapshot and staged-restore
receipt timestamps, their age in seconds, and the original Plan hash. Only
receipts for the current owner, authority, repository and exact source-policy
digest and source set contribute. The original Plan hash and `currentPlan` flag
keep historical receipts distinct after another Apply. Missing history stays
`unverified`; an unreadable or invalid entry reports `history-incomplete` while
retaining the latest verifiable receipts. If the history directory cannot be
verified, `history-could-not-be-authenticated` leaves both dates unverified.
Neither condition turns repository readiness into protection. Future timestamps
report `clock-skew` with no usable age. A staged
restore is not an application activation or a client-access drill.

The separate `history.availability` observation checks the latest snapshot
against the currently authorized repository. `present` requires an exact
fresh manifest lookup matching the signed receipt, source, policy and full
Apply lineage. A removed snapshot reports `missing`; unavailable, substituted
or historical authority reports `unverified`. The historical receipt remains
visible in every case. A present manifest does not prove that every content
blob can be restored or that the application is usable after recovery.

`history.restoreSize` says how much data a restore of that latest snapshot
writes: `bytes` is the size of its files, `evidenceId` its snapshot anchor and
`measuredAt` the time it was read from the repository. It is not the size of the
repository, which is compressed and shared between snapshots, and it never
includes free-space reserve. It comes from the same lookup as
`history.availability` and is absent unless that says `present`.

## Restore drill

`stackkit advanced restore-drill run` restores one snapshot into the isolated
staging volume, checks it, removes it and proves the live runtime unchanged. It
activates nothing.

**Room.** Before it writes anything, the phase `check-space` compares the
restored size with the free space of the staging volume. A twentieth of the copy
stays free, at least 1 GiB and at most 10 GiB, plus 4 KiB for each restored file
and directory. The report carries the numbers in `space`. A copy that does not
fit ends the drill with `reasonCode` `restore_drill_no_space`. An unknown size
or free space gives `restore_drill_space_unknown`. The policy, snapshot reads
and space measurement together have at most two minutes. An interruption
before staging gives `restore_drill_check_interrupted`. Homelab records the
test as unfinished and warns after repeated interruptions. A snapshot that
differs from its signed record still fails the test as unreadable.

**Nothing stays.** An unfinished restore operation keeps its snapshot from
expiring and so refuses every new snapshot. A drill therefore ends its own: when
staging fails, runs out of time or is cancelled, it stops the Kopia process that
still writes inside the backup container, removes the copy and abandons the
operation. A drill records itself before it stages, so when it is killed, the
next `backup run` (also the scheduled one) or the next drill does the same
first. A staged restore an operator started is no drill and is never touched.
What cannot be removed is reported as `restore_drill_leftovers`, backups go on,
and the next run tries again.

**Modern Homelab.** Each server drills only its own backup. Home drills like a
Basement Kit, on the part of the plan that runs on Home. The Cloud server holds
no Owner key and no Advanced trust, so Home approves each drill:

1. The Cloud server's `backup status` names its newest snapshot anchor.
2. On Home, `stackkit fleet authorize-member-restore-drill` verifies the
   `restore.drill` capability and signs `stackkit.member-restore-drill/v1` for
   that server, its admitted plan, one drill ID and that anchor. It requires the
   person's confirmation of the server, like the approval of its backup target,
   and holds for at most 15 minutes and never longer than the capability.
3. The Cloud server runs the drill with `--home-authorization`, the same
   `--anchor` and `--operation-id`. It checks the approval with the Home key it
   pinned at `fleet join` and signs its own restore records with its member key.

Homelab only relays the two public documents. Home gets no access to the Cloud
server's backup and the Cloud server no right on Home. `--workload` is refused
on both servers.

## Live restore data read-back

`stackkit backup restore activate` copies the staged snapshot content into the
live volumes while the services are stopped. Before they start again, it reads
every activated volume back, read-only and without network, as a digest of its
sorted per-file SHA-256 list (`volume-file-tree-sha256/v1`) and compares it
with the same digest of the staged snapshot content. A difference fails the
activation, so the existing rollback restores the previous live state. The
count of files, bytes and the digest per volume are part of the Owner-signed
activation result (`verification.dataReadback`) and the command prints a
`Data read-back` line. This proves the restored bytes are in place; whether
the application behaves correctly on them is still checked separately by the
service and Owner verification, and a functional application drill remains
`unverified` until its own evidence exists.

## Native recovery baseline

The native standard is `physical-whole-set`: stop the governed application and
database writers, capture their selected complete volumes together, then resume
the same identities in dependency order. Restore uses isolated staging and the
existing transactional activation path with compatible, authority-bound runtime
and image pins. It does not import a logical dump over a running database.
The reported consistency remains `crash-consistent` until application-specific
recovery evidence establishes more.

This cold-backup choice follows the physical full-cluster requirements in the
[PostgreSQL backup guide](https://www.postgresql.org/docs/14/backup-file.html)
and the recommendation to stop the server while capturing database and assets
in the [pinned Immich guide](https://github.com/immich-app/immich/blob/v3.3.4/docs/docs/administration/backup-and-restore.md).
Logical database export is a separate portability or migration workflow; it is
not an additional implicit step in ordinary native snapshot or activation.

The whole set is the set the coverage selects. Activation replaces exactly the
volumes the restore result staged and leaves every volume outside the coverage
live: under the default content coverage a Photos restore returns the Immich
database while the live library stays in place, and only media coverage
captures and restores the library with it. After such an activation the photos
that the returned database lists and the server no longer has come back from the
separate copy of the library; files that are there stay as they are. With `--json`, which Homelab
uses, this ends twelve minutes after the command started; the command then says
that photos may be missing and names the command that writes the whole copy into
a folder. The same holds for any narrower
coverage choice, such as config only.

`backup status --json` exposes `coverage` from the authenticated configuration:
the exact policy digest, target, selected managed volumes, application-volume
bindings and exclusion patterns. Its `declared-source-policy` scope describes
what a snapshot will select. It does not inventory external libraries or promise
coverage for data outside those volumes. The text command lists the same selected
volumes and exclusions.

The local repository shares a host failure domain with its sources. A second
directory or container on that host is not independent recovery. An owner-held
emergency archive and its separately retained private age identity provide the
portable path described below; actual off-host retention and a functional
data/client restore must be demonstrated separately. Accordingly, status keeps
`offHostRecovery` and `applicationRecovery` at `unverified`; repository readiness,
HTTP health and a staged restore receipt do not attest either one.

## Coverage groups and the subscription grant

`#BackupPolicyV1` resolves two fields that decide how much of a stack a snapshot
selects. Both are plan data: neither grants execution, names a provider, or
carries a credential.

`coverage` is one of three nested groups, and it selects `dataClasses` rather
than every spec restating them. `#BackupCoverageClassesV1` is the only place the
mapping exists:

| Group | `#BackupDataClassV1` members |
| --- | --- |
| `config` | `config`, `secret-material`, `platform-state`, `serverless-config` |
| `content` | above plus `database`, `user-content`, `documents`, `telemetry-timeseries` |
| `media` | above plus `photos`, `large-media` |

`documents` is content and not media: a stack whose search index is captured
without the files it indexes has an index of nothing. `telemetry-timeseries` is
content because it restores through the same database hook as `database` and
grows unattended, so it cannot ride along with a configuration set.

An unset `coverage` resolves to `content`. The group decides what a node
snapshot holds, not whether photos are backed up: outside media coverage they
are copied on their own. Film and music
libraries are backed up only when the owner asks for them. A policy may name
fewer classes than its group admits; it may not name one outside it.

`grant` is `#BackupGrantV1`, the envelope a subscription hands to one stack for
its copy in another location: a coverage ceiling, an allowed cadence set, and a
retention ceiling. No plan lowers the local backup with it (D-2026-12-21-17). It
is a ceiling and never a value, and it carries no quota, price, plan or tier. Every
field defaults to the contract's own maximum, so a standalone stack with no
subscription behind it is bounded by `#BackupRetentionV1` and by nothing else —
exactly as before the field existed.

Three rules are enforced at resolution rather than at run time:

- A policy may not exceed its grant on any axis.
- A grant may not exceed the contract. The ceiling unifies against
  `#BackupRetentionV1`, so moving a bound stops the build instead of quietly
  granting more than the contract allows.
- A `weekly` cadence pins `keepDaily` to `1`. One snapshot a week can only ever
  fill one daily slot; leaving it higher lets the daily and weekly buckets
  retain the same weekly snapshots twice and holds the repository open well past
  the window `keepWeekly` states.

Render units receive `#ModuleBackupPolicyProjectionV1` — the policy without the
grant. A module renders what the plan resolved; one that could read the
subscription envelope could branch on the customer's tier.

> `coverage` in `#BackupPolicyV1` is the data-class group. It is not the
> `coverage` object in `backup status --json`, which reports the exact selected
> volumes and exclusions of an authenticated configuration. The group decides
> what a policy asks for; the status object reports what one configuration
> actually selected.

## Portable emergency archive

`stackkit backup emergency-export` now creates actual encrypted bytes. The
former metadata-only command and planned `tar.zst.age` / `zip.age` formats are
replaced by one supported format, `tar.gz.age`, using the existing age dependency
and standard tar/gzip tooling.

Use an age X25519 public recipient from an owner-controlled recovery identity.
Keep its private identity away from the host and backup storage. Export accepts
only the public recipient; restore reads private identities from a local file.

```sh
stackkit backup emergency-export \
  --recipient age1YOUR_PUBLIC_RECIPIENT \
  --source config=/opt/stacks \
  --source documents=/srv/documents \
  --source database=/srv/database-dumps \
  --source large-media=/srv/media \
  --large-media-mode manifest-only \
  --target /backup/emergency-2026-09-01 \
  --json
```

The target must be a new directory whose parent exists, outside all sources.
The command rejects overlapping sources, missing included sources, symbolic
links, device nodes, sockets, and files that change while being copied. It never
overwrites an existing export. Omit `--source` to export the generated v2
contract (CUE include classes and the generate/apply source-policy volumes).
Explicit `CLASS=PATH` selections remain the standalone path. There is no
implicit scan of every Docker volume.

Supported classes: `config`, `secrets`, `platform-state`, `database`, `documents`,
`photos`, `large-media`, `serverless-config`, `user-content`,
`telemetry-timeseries`, `cache-generated`. A class labels a source; it does not prove
completeness or trigger a dump. The database example assumes a directory of
native dumps already created with the matching consistency workflow. Raw live
database files do not produce an application-consistent backup. This command
does not claim or perform automatic database quiescing.

Collect application configuration, required secrets, database dumps and user
files as a consistent unit. Keep application versions and deployment intent
with them. Media policy applies specifically to sources labeled `large-media`:

| Policy | Archive content |
| --- | --- |
| `manifest-only` (default) | Source mapping retained; media bytes absent |
| `include` | Media bytes encrypted and checksummed with other sources |
| `exclude` | Source mapping explicitly records exclusion; bytes absent |

Personal photo originals belong to `photos` and are included. Leave rebuildable
caches, transcodes and downloaded models out of the source set. Each omitted
dataset needs a separately verified recovery source before claiming full protection.

A successful export publishes three files together:

- `stackkit-emergency.tar.gz.age`: encrypted data and embedded manifest/runbook.
- `stackkit-emergency-export-manifest.json`: receipt with archive digest and exact
  source/entry coverage; it contains paths, not keys.
- `RESTORE.md`: recovery steps, also embedded in the encrypted archive.

## Recovery without the original host

Copy the archive to a replacement machine. Supply the independently retained
age identity and choose a new isolated directory:

```sh
stackkit backup emergency-restore \
  --archive /recovery/stackkit-emergency.tar.gz.age \
  --identity-file /recovery/private/recovery-key.txt \
  --target /recovery/staged-2026-09-01 \
  --json
```

No original owner custody, hosted login, Docker daemon or Kopia repository is
needed. The command authenticates the entire encrypted stream, including its
final tag, and compares extracted bytes and metadata with the embedded manifest.
Unsafe paths, links, duplicate entries, unlisted data, checksum mismatches and
truncated streams fail without publishing the target. The decompressed-byte
limit defaults to 512 GiB and includes archive metadata; set `--max-bytes`
explicitly for larger archives.

`contentVerified: true` means these checks passed. `applicationsVerified` stays
false. Files remain under `sources/0000`, `sources/0001`, and so on; the manifest
maps them to original sources. Staging uses private permissions and does not
activate services or restore privileged ownership, executable bits, devices or links.

Follow the embedded runbook to recreate matching versions, restore configuration
and secrets, import database dumps, assign replacement service identities, and
restore user data. Then check native login, content integrity, health and access
from intended client devices. Record that restore drill separately with its
timestamp and exact archive digest.

Commodity recovery uses `age --decrypt -i recovery-key.txt ARCHIVE`, followed by
standard tar/gzip inspection and extraction into a new isolated directory.
Use the embedded manifest to compare file checksums manually.

## Recovery objectives and failure domains

A single host has no host-failure availability guarantee. A local repository
helps recover deleted files. An independent off-host copy protects against host
or disk loss, and the age identity must survive that loss too. NAS storage in
the same household can separate disks and hosts while still sharing power,
network and physical-site risks.

Evaluate RPO, RTO, retention, data growth and restore age per application. A
successful snapshot does not prove those objectives. HA topology and quorum
are separate concerns; three nodes or a configured backup policy alone are not
live failover evidence.

An existing application data binding can declare a recovery objective:

```yaml
data:
  defaultAuthority: home
  bindings:
    photos:
      classes: [personal]
      primarySiteRef: home
      recoveryObjective:
        maxDataLossSeconds: 90000
        recoveryTimeSeconds: 14400
```

This is a fragment to add to the binding already selected by the workload.
Both values are seconds. Omission declares no objective. The binding must
belong to selected, backup-enabled standalone Compose application volumes;
the compiler rejects unmatched bindings and unsupported storage paths. Every
node receives only objectives for its own selected application volumes. The
objective cannot be shorter than the CUE backup schedule interval plus jitter;
passing this check does not prove that a backup completed on time.

`backup status --json` reports each objective under
`history.recoveryObjectives`. Its data-loss check uses the conservative age
from the signed `captureStartedAt`, and requires a fresh lookup of the exact
retained snapshot manifest. `within-objective` describes only that age check,
not complete data protection. Missing capture evidence, including historical
snapshots, remains `unverified`. The capture start is not a database-consistent
cutoff, and manifest presence does not verify content blobs or restored user
data. Recovery-time compliance remains `unverified` until a functional
application recovery supplies separate duration and client evidence.

Managed/provider-native backups remain Homelab-owned. Configuration and
receipts may be projected into StackKits, but must not become an account
requirement for owner-held local recovery.

## Retained recovery points under source-node compromise

> Measured 2026-10-26 with Kopia 0.18.2 (the pinned `kopia-agent` image) against a
> local S3-compatible server (MinIO, built from source, no TLS). This is a
> design measurement for Guard G. It is not
> implemented in the CLI, not supported, and not evidence for any real target:
> no `stackkit` command, custody record or Plan changes with it.

The question is whether the exact credentials a source node holds can destroy
the retained recovery point that its own backups produce. The node holds one
S3 credential today (`S3TargetMaterial`); every result below used a
disposable canary repository under its own prefix, never real recovery points.

| Configuration of the node's credential | Backup | Deleting the recovery point | Restore |
| --- | --- | --- | --- |
| Put/Get/List, every delete denied | Fails: Kopia deletes its own `s…` session-marker blob when a snapshot commits | Not reached | Not reached |
| Put/Get/List, delete allowed only on the `s*` session markers | Succeeds | `kopia snapshot delete` still succeeds (the tombstone is a write), after which the node can no longer restore that snapshot; raw `blob delete` of the data blobs is denied | Fails from the node's own view |
| Versioned bucket with Object Lock, Kopia `--retention-mode GOVERNANCE --retention-period 24h`; node denied `DeleteObjectVersion`, `BypassGovernanceRetention`, versioning and lock changes | Succeeds | Snapshot delete, full maintenance and a raw delete of every object succeed only as delete markers; the node then lists an empty repository | Succeeds for a separate read-only identity (below) |

Findings:

- A delete-deny policy alone does not give "deletion fails, restore succeeds".
  It breaks backups unless session markers stay deletable, and it leaves
  logical deletion open because Kopia records a snapshot deletion as a write.
- Versioning plus Object Lock keeps every physical version. Without a bypass
  permission, even an administrator's version delete fails with `WORM
  protected`; the bypass is the maintenance authority and must not be held by
  the node.
- Recovery needs a second identity and a time. A read-only identity with
  `GetObject`, `GetObjectVersion`, `ListBucket` and `ListBucketVersions`
  connected with `kopia repository connect s3 --point-in-time <instant before
  the attack>` and restored the snapshot byte-identically (`diff -r` clean). A
  `--point-in-time` taken at the same second as the snapshot finished listed
  nothing; the signed snapshot anchor's completion time plus a margin is the
  usable bound.
- Locks expire. A retention period only protects until it ends, so a retained
  point needs its lock renewed before then; who may renew it was not measured
  (the node's policy in the third row included `PutObjectRetention`). The
  backup-admin identity remains the limit of this protection: whoever holds the
  bypass permission can delete.

Not measured and not claimed: quota or capacity alerts, pruning by a separate
maintenance identity, lock extension, a TLS endpoint, a managed provider, or
bucket creation with Object Lock. Provisioning that bucket and its scoped
credentials is Homelab's provider lifecycle, so the producer side of this
slice spans both repositories.

### Guard G survival proof (source slice)

`internal/guardproof/backupsurvival` is the deterministic, fail-closed judge of the table
above. It holds no credential and no backend client; a caller supplies a
`Backend` port that enforces the real policy, and the package decides what the
backend observably did.

- **Binding.** Three identities with three distinct credential fingerprints:
  the source-node writer (put, get, list and the marker-only delete Kopia needs,
  never delete-version, bypass, retention, versioning, lock or prune), an
  independent read-only recovery identity with point-in-time reads, and the
  maintenance authority that prunes and renews locks. Retention must be a
  versioned, object-locked bucket in GOVERNANCE or COMPLIANCE mode with a
  minimum number of days. The canary prefix must be a disposable
  `survival-canary/` path, so no real recovery point is ever named.
- **Proof.** Capacity gate, a canary snapshot committed by the writer, the
  retention check, then eight writer attacks. Delete-object and overwrite may be
  absorbed as a marker or a new version; delete-version, bypass, shortening,
  versioning, lock and prune must be denied. A non-denial error is inconclusive
  and fails. The recovery identity then verifies the version, its bytes and its
  retention, restores into an isolated empty directory and compares SHA-256; the
  maintenance authority prunes a second disposable canary while the first stays.
- **Receipt.** `stackkit.guard-backup-survival-receipt/v1` binds `apiVersion`,
  `bindingDigest`, `backendRef`, optional `nodeId`/`workloadId`, `canary`,
  `verdict`, `genesis`, `entries`, `headHash`, `notClaimed`, and `completedAt`
  into domain-separated genesis (`backupsurvival/genesis/v1`), entry
  (`backupsurvival/entry/v1`), and canonical receipt
  (`backupsurvival/receipt/v1`) SHA-256 digests with an optional Ed25519
  signature (`stackkit.guard-backup-survival-receipt/v1`), carries identity IDs
  and credential fingerprints only, and `Verify` / `VerifyWithPublicKey` reject
  an altered, truncated, unsigned (when a key is required), or over-claiming
  receipt. A receipt that omits any of the required `notClaimed` bounds is
  invalid: backup-admin and provider-account compromise, real recovery points,
  lock renewal, application recovery and any target other than the bound
  backend.

Not yet: the object-lock backend adapter, its provisioning (Homelab provider
lifecycle) and the live hosted-target run. The bead stays open until a Guard G
backup-survival test-window receipt exists.

## Restore a Home Assistant copy without kombify

This is for the copy of a Home Assistant Container. It needs the emergency key
and the copy, but no original and no journal. From your own S3 store you fetch it
without kombify. For a copy in the store kombify keeps for a homelab, first use
the download that kombify offers its owner, save it as `copy.tar` and go on with
step 2. After the homelab has ended, that download is no longer available.

First make sure that the original is off and stays off. Two running copies of
one home use the same accounts and may switch the same devices twice. If you do
not know whether it still runs, stop here. Never use the original's
configuration directory for the new installation, and delete neither the
original nor the copy.

1. List the objects under `home-assistant/migrations/` in your bucket with any
   S3 client. Names do not tell which home or day a copy belongs to, so choose
   by time and size. If you still have a backup result, `archive_ref` is the
   name and `archive_sha256` the checksum. With curl, and the access keys in a
   private file `s3.cfg` that holds the line
   `user = "ACCESS_KEY_ID:SECRET_ACCESS_KEY"`:

   ```sh
   curl -K s3.cfg --aws-sigv4 "aws:amz:auto:s3" \
     "https://s3.example.test/home-copies?list-type=2&prefix=home-assistant/migrations/"
   curl -K s3.cfg --aws-sigv4 "aws:amz:auto:s3" -o copy.tar \
     "https://s3.example.test/home-copies/home-assistant/migrations/NAME.tar"
   ```

   Replace `auto` when your store needs a region.
2. Compare `sha256sum copy.tar` with the checksum if you have it. Then read what
   is not encrypted: `tar -xOf copy.tar ./backup.json`. `date` is the time of the
   copy, `homeassistant.version` its version, and `extra.instance_id` is the same
   in all copies of one installation. If you cannot tell which home the copy
   belongs to, stop here.
3. Start a new Home Assistant Container of exactly that version with a new,
   empty configuration directory. Keep it away from your devices until you have
   checked it, for example in a network of its own.
4. Open it in the browser. Do not create an account. Choose to restore from a
   backup, upload `copy.tar` and enter the emergency key. A wrong key is refused
   and changes nothing. If the upload fails right after the first start, wait a
   minute and try again. With the right key Home Assistant restarts.
5. Sign in with an account of the original. Check rooms, devices, helpers and
   automations yourself. Values can be older than the last ones the original
   showed. Relative symbolic links inside the configuration directory can be
   missing.
6. External databases, brokers, radios and other volumes are not in the copy.
   Restore or connect them separately before you rely on the new installation.

To go back, stop the new installation first and then start the original again
with its own configuration directory. The restore changed nothing there. What
happened in the new installation stays in it and is not merged. Keep the copy
until you have decided.

Proven on 2026-12-29 with Home Assistant Core 2026.12.4, an S3 test server and
synthetic data in an isolated network, including the way back. The upload and the
key went through the interface behind the browser page, not through a browser. A
real household has not used it yet.
