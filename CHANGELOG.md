# Changelog

All notable changes to kombify-StackKits are documented in this file.

The format is based on [Keep a Changelog](https://keepachangelog.com/en/1.1.0/).

## Released by 0.72.7 without a version of their own

- Fixed a restore check that could reject an unchanged Kopia snapshot after a repeat backup of symbolic links. Creation and lookup now use the same size from the snapshot manifest.

- Fixed an invitation failure when Files uses Nextcloud. A new member signs in through Pocket ID without a separate Cloudreve account.

- App backups now follow the owning persistent mounts. Catalog, renderer, installation, cloning and removal agree on each volume name. Shared mounts are backed up once. The existing volume names and the contents of backups stay the same.

- Fixed: on a fresh Advanced installation with Nextcloud and Euro-Office, the editor now waits for Nextcloud to create its private Docker network on the same server. Both the generated Terramate configuration and the execution graph enforce this order.

- Hardened: the Home firewall's remote connector bridge (`skremote0`) now also denies forwarding to Modern Homelab's inter-site link (`198.18.0.0/15`) and special-use IPv6 ranges (`::/127`, `::ffff:0:0/96`, `64:ff9b::/96`, `100::/64`) on new installs and firewall repairs, matching `skremote1`, while preserving existing recorded pre-upgrade policies without spurious drift until repaired.

- Fixed: establishing Basement runtime custody during `stackkit init` now reads the actual initialized StackSpec (including `stack-spec.v2.json` and any explicit `--spec` path) instead of only `stack-spec.yaml`, and fails closed on unreadable, corrupt, or invalid specs instead of silently sealing `id.<domain>` into `pocketid.env` while the plan routes to `h<hash>.kombifyid.com`.

- Added: importing a newer version of a homelab configuration keeps the household's own changes. `stackkit blueprint preview` compares the accepted version, this home and the new version, names who decided each value and asks when both sides changed the same one. Configurations from earlier catalogs are read through migrations that ship with the release. What a release cannot translate stops the import and leaves the home as it is. Importing the same version again changes nothing.

- Native StackSpec candidate resolution and Apply expose the same typed diagnostic paths and reasons. Candidate validation runs the full compiler even when host binding is pending. With supplied Inventory, it also returns the bound plan hash.

- Security: the release archives and packages carry OpenTofu 1.12.15 instead of 1.12.6, with every security fix of the 1.12 line. Renovate now follows each program bundled in an archive or image, so none of them stays behind unnoticed again.
- Fixed: releases of Homelab Guard and StackKits now require an exact source commit on `main` before building or signing. This also applies when a release uses a commit selected by an earlier delivery step.
- Improved: the Pocket ID device sign-in client (`stackkit-home-device`) now registers and converges its `launchURL` to the Home Hub (`https://<base>/`, updated on domain migration unless customized), giving the owner a direct return link from Pocket ID's My Apps view after passkey enrollment.
- Added: an own application can run an image built on the server itself (`local-build/<name>@sha256:<64 hex>`). StackKits never looks it up in a registry or pulls it: it checks that the local container engine holds exactly that image ID and refuses with `local_build_image_missing` or `local_build_image_digest_mismatch` otherwise. Such an image starts only on the managed own-application firewall bridge, without outbound Internet and with a non-empty allowlist of pinned private (RFC1918) addresses (WP-7B). The own-application contract admits these images once the local-build contract lands.
- Added: StackKits runs the kombify connector of a server as a managed service on Basement Kit and Cloud Kit. It is off until the owner pairs the server with `sudo stackkit connector pair` and pastes the pairing at a hidden prompt; the one-time token is stored nowhere. `stackkit connector enable`, `disable`, `status` and `remove` control it, and `stackkit remove` deletes the service. The connector starts only when it matches the digest in the signed Homelab Guard release that carries it, so a server without that release has none.
- Fixed: a command that needs the Owner's approval and runs through `sudo`, for example `sudo stackkit identity join approve` on a home an ordinary account set up, now shows its request in the Hub and goes on after the approval. Before, the Hub could not read the request and the command gave up after five minutes.
- Added: a `homelab.own-application/v2` document can run an image built on the server itself instead of one pulled from a registry. `localBuild` pins the exact image digest and the digest of the reviewed build context, and the image is named `local-build/<name>@sha256:...`. Such an application runs isolated: outbound Internet stays off unless the owner names an elevation (`localBuild.outboundApprovalRef`), it needs a non-empty egress allowlist of private (RFC1918) IPv4 targets on its managed firewall, and explicit memory and CPU caps. Registry images are unchanged. The node does not yet run a local build: the registry importer refuses the `local-build` reference, so execution fails closed until the local build importer lands.
- Added: a homelab on its own domain is usable from outside like one at a kombify.me address: open the applications, sign in for the first time, add a device, use a phone app's personal address. `sudo stackkit reach enable --owner-token-file <file>` connects the owner's own Cloudflare tunnel for the applications and, beside it, kombify Me's tunnel for the sign-in name alone. That connector is on a network of its own, where only a door for the sign-in name answers, so no other rule of that tunnel leads anywhere. The command registers the homelab with kombify Me when needed (one confirmation mail, no account), opens the applications by the same rules as at a kombify.me address, applies them and prints the two entries the owner's Cloudflare account needs. `stackkit reach status` says which part does not work, and `sudo stackkit reach enable` without a source starts what is missing. A homelab that runs a tunnel of its own already keeps it and its applications unchanged until the owner runs that command. The domain has to be in the owner's Cloudflare account, and a domain below its zone also needs a paid Cloudflare certificate.
- Fixed: `stackkit reach disable` always closes the way in. It deletes the tokens and stops the connectors also when the records in custody are damaged or Docker Compose fails, ends a `reach enable` that is running, and can be repeated until kombify Me confirmed its tunnel gone; before, a second run no longer asked. When another command holds on to the connectors for a minute, it stops them all the same, but fails and does not call the way in closed. `stackkit reach status` no longer says "off" while a connector or token is still there.
- Fixed: after `stackkit reach disable` the homelab no longer counts as reached from outside: `stackkit verify` on a Modern Homelab says that it is switched off, an own application installed then answers at home only, and `stackkit apply` no longer refuses the applications that are open away from home. A kombify Me registration counts only for the address it was made for.
- Changed: `stackkit reach enable --owner-token-file` takes only a plain file of at most 64 KiB that holds a real tunnel token, checks it before it changes anything, also finds it in `--token=<token>`, and warns when other accounts can read the file.
- Changed: the optional Workbench host in Dev (`workbench-host`) starts from the public archive and needs no credential. Its launcher downloads `kombify-workbench-host-cloud-0.8.16-linux-x64.tar.gz` from the public release `workbench-host-cloud-v0.8.16` of `kombifyio/Workbench-Desktop`, checks it against the pinned SHA256 `c0b389aec8289c9e4387060bba65d3d940f1e4913ca355ed79a3c8478dd07c92` and starts the host with `kombify serve`. Before, it read the 0.3.4 archive from a private release with a release read token and started `t3 serve`, so a server without that token could not start it. Not proven: this pin has not been started in a container, so the start, the health check and Connect enrolment are unproven and M13 acceptance stays pending. The release's own note says that installed acceptance is pending and that independent binary signatures are not configured; the SHA256 proves the bytes, not the publisher. Host 0.8.16 keeps its data under `$HOME/.kombify/workbench-host-cloud`, which is `/var/lib/workbench-host/home/.kombify/workbench-host-cloud` on the persistent volume. Whether it finds what a 0.3.4 host stored is unverified, so a server that ran 0.3.4 may need a new Connect enrolment.
- Removed: `stackkit setup workbench-host-release` and the `release-token` secret slot of the Workbench host. A StackSpec that still names the slot (`workloads.dev-workbench.secretRefs.release-token`) keeps working: `stackkit generate` and `stackkit apply` resolve it without the slot, leave the stored file as it is and create no custody for the slot. A token that was imported earlier stays in the server's local custody. No workload reads it any more and StackKits does not delete it: it is an orphan the person may delete, and the token can be revoked at GitHub.
- Fixed: on a two-server homelab, each server's access manifest (`stackkit.access-manifest/v3`) now lists only the modules and application services actually applied on that server, so the dashboard no longer displays every application under both servers.
- Improved: `stackkit reach enable --kombify-me` now returns immediately when the reach connector is already installed for the exact same `kombify.me` base and compose/image pin and its newest health probe reports connected, avoiding redundant tunnel-token rotation and container recreation on additive rollouts.
- Fixed: `stackkit apply` without root on a Linux home server now refuses before changing anything with actionable reason `root_required` and instructs the owner to run `sudo stackkit apply`, and the identity signer's root guard carries the same actionable reason instead of falling back to `unknown_failure` / `executor_failed`.
- Improved: the managed Home Assistant brings kombify 0.1.3. The first answer of the Companion in a new conversation comes sooner, because the Companion gets ready while the person is still speaking.
- Fixed: a homelab whose stored description a newer StackKits release refuses can still start, stop and restart its services and read their logs. Service commands now fall back to the last owner-signed Apply retained on the server — matching backup custody without authorizing an Apply.
- Fixed: opening the password vault from the Hub's Reach ("Ways to your services") section now goes straight to Vaultwarden's passkey SSO entry page instead of the email prompt, and the Hub's kombify-account launch flow preserves the target URL fragment (`#/...`) through sign-in completion.
- Added: `stackkit migrate --to-v2alpha2` converts any stored `stackkit/v2alpha1` StackSpec (single-server Basement Kit, Cloud Kit, multi-server Modern Homelab with HA and bridge publications, managed Wiki / DokuWiki, own platform/capability providers, custom domains, BYO servers, and standalone homes without added apps) to canonical `stackkit/v2alpha2` with `--dry-run`, `--output`, `--spec-output`, `--inventory`, and atomic `--in-place` replacement backed up under `.stackkit/migration-backups`. Before writing, it verifies CUE validation under `stackkit/v2alpha2` and normalized plan equivalence, failing closed on any lossy or invalid conversion while keeping existing `stackkit/v2alpha1` reading intact.
- Fixed: the final setup step of `stackkit apply` no longer pegs one CPU core in silence for minutes. Applied authority verification is now reused across the backup-baseline and per-workload owner-setup post-hooks (re-verifying StackSpec, Inventory, manifest, receipts, closed artifact tree, and signed Apply custody under lock without recompiling CUE `1 + 2N` times), redundant `preflightV2` re-resolution is skipped on failed served-spec paths, and post-hooks emit progress updates as each workload completes.
- Fixed: a homelab used only at home without explicit upstream DNS servers no longer cuts phones and other LAN devices off from the internet. Non-Full-Local homes now default their LAN Unbound resolver to forward external queries (`forward-first: yes` with `1.1.1.1` and `8.8.8.8`, or `network.dns.servers` when configured), and existing pre-upstream homes migrate cleanly on `stackkit init`, `apply`, or `upgrade` (preserving any custom `network.dns.servers` declared in `stack-spec.yaml`) while Full Local homes retain strict air-gapped refusal.
- Fixed: `stackkit host security verify` no longer reports a home's own router, LAN DNS, and enrollment listeners (`443`, `80`, `53`, `9443`) as undeclared listeners when run in an applied workspace without `--resolved-plan`; it now auto-discovers only the workspace's verified applied plan during `verify` while keeping `host security repair` strictly explicit unless `--resolved-plan` or `--declared-port` is passed.
- Changed: Gitea is updated from `1.27.3-rootless` to `28.5.0-rootless` to pick up upstream security fixes. **Note:** upgrading Gitea from `1.27.x` to `28.5.0` migrates its database schema one way; take a backup before upgrading.
- Fixed: a person opens Files and is in also when Coolify manages it, at home and away, the owner and every household member with a Files account. Until now Cloudreve asked for an email address and a password there. A homelab that already runs gets it with its next `stackkit apply`. The homelab hands a kept Files password only to an address on the network its own container is attached to, never to a name that leads elsewhere, and deletes the kept passwords when Files is removed from Coolify together with its data.
- Added: the official Home Assistant app for iPhone and Android works away from home. In the Hub a person, household members included, chooses "Phone app" at Smart Home, confirms with the passkey and copies one address into the app; the sign-in there is the homelab passkey, by a code the app shows. The address is a random host name of its own for this person and device. It is no key: the Access Gate checks device, account and household groups on every request, opens the sign-in pages for 15 minutes only, and Home Assistant accepts under that name only tokens, sign-ins and webhook addresses of the person it belongs to. A Home Assistant account with a password that is not linked to a passkey sign-in works at the normal address only. Removing the address, the device or the person ends it at once for every new request.
- Added: the phone and desktop apps of Immich, Jellyfin, Nextcloud, Audiobookshelf, Paperless, Navidrome and the vault also work with an application on a joined server of the home. In the Hub a person, household members included, now sees that application with its address, chooses "Phone app", confirms with the passkey and copies one address into the app, as for an application on the home server; it starts to work within 30 seconds and nobody has to approve anything. Both servers need this release. The address belongs to one person, one device and one application and is renewed by use. Removing the address, the device or the person, or taking an application away from a person with `stackkit user apps`, ends it there normally within 15 seconds, a group changed in Pocket ID itself within 80. Removing the server ends all its addresses, and none comes back when it joins again. A server that joins again without having been removed keeps them if it proves to be the same one. Without contact to the home server a joined server accepts such addresses for at most one hour, and none while it cannot note how old its last contact is. It holds no address itself, only check values of its own ones, and can neither make nor prolong one of another server.
- Fixed: a joined server can no longer be replaced unseen. When the approval of a join would replace a server that is still part of the homelab, the command and the Hub now name that server and say whether the new one proved to be the same and whether phone apps have to be set up again. A server on an earlier release can still join again.
- Fixed: a request to join can no longer use the name of a Cloud server that was removed or has not joined yet.
- Changed: an application taken away from or given to a person with `stackkit user apps` reaches the applications at once and not with the next look a minute later.
- Fixed: the codes of Home Assistant's device sign-in come from a secure source and are never given out twice at a time, ended sign-ins are dropped, and the number of open ones is limited. Before, a code could lead to somebody else's sign-in when very many were open.
- Fixed: opening the bare Hub address (`base.<home>/`) in a browser now routes directly to the Homelab Hub (`/device/`) so owners and household members see their installed applications instead of the bare fallback page, and connecting a device at home continues seamlessly from the single "Connect with my passkey" action into the home-network presence check without requiring a separate "Connect at home" step while keeping away-from-home confirmation fail-closed.
- Fixed: on the Home server of a Modern Homelab, automatic post-Apply application owner setup, `stackkit setup <workload> --owner-approve`, and `stackkit retry-appsetup` now run for workloads placed at Home (such as Files and Photos) instead of failing with `modern_lifecycle_unsupported`, so the owner is signed in with the single passkey after initial setup and after adding an application while keeping Cloud members, Home Assistant connector setup, and other Modern lifecycle commands closed by default.
- Added: the Owner sees the admin login of the password vault in the Homelab Hub, at home and away. The vault's admin page opened from anywhere but asked for a token that was only on the server. "Show admin login" at the vault asks for the passkey and shows the token once, with a button to copy it. It leaves the server encrypted to that one browser, and the Owner's other devices get a notice.
- Fixed: the Windows client and the Homelab service are built, signed and published only from a commit on `main`, whichever delivery profile starts them, and the Guard release reuses the files of an existing release only after their signatures check against the pinned release signer. Before, another profile could sign a commit that was not on `main` with the company certificate, the Homelab service ran a script of such a commit with the company secrets, and a release that already held files was signed over without looking at their signatures.
- Fixed: removing a homelab or its core workload now stops, disables, and deletes the workspace-owned host identity signer (`stackkit-identity-signer.service`) and local backup systemd timer/service units, and the Home Hub application list now includes applications placed on the joined Cloud server.
- Fixed: `stackkit upgrade` now prints named phase updates—including an explicit notice before applications stop for the pre-upgrade snapshot—and a periodic progress heartbeat in human mode (staying silent in `--json` and `--quiet` modes) instead of remaining silent for 20+ minutes while applications stop and restart.
- Fixed: `stackkit use-cases observe-release <slug>` resolves added applications of multi-app use cases (such as `media-music` or `documents`) through `SelectedApplicationWorkloads`, matching `upgrade` and `inspect-update` during automatic update recovery.
- Fixed: an update of StackKits works again after Homelab updated its Guard on the server. A homelab records the checksum of the Guard's operations program, and each update of the Guard replaces that program. The update of StackKits still ran with the old checksum: it stopped while installing with "executable digest does not match Inventory", could not go back, and left the homelab unfinished. `stackkit upgrade`, its `--recover`, with and without `--forward`, and the settlement in `stackkit backup run` now take that checksum, and nothing else, from the homelab's current Inventory, and only for the same connection, server and program path. A homelab that such an update left unfinished completes with the next approved update, which keeps its data. Where the program does not match, the commands refuse before they stop or change anything. Backups, `stackkit plan` and `stackkit apply` go on after an update of the Guard without a new `stackkit generate`.
- Fixed: on a Cloud Kit homelab with a managed `kombify.me` address, custom domains added beside it (`routes.<id>.addresses`) now obtain ACME HTTPS certificates for both application routers and Access Gate launch routers while the `kombify.me` hosts continue using the delivered Origin CA certificate.
- Fixed: a homelab whose upgrade was interrupted, for example by a power cut, has its nightly backup again. Until now every backup refused until somebody ran the next command. `stackkit backup run`, also the nightly one, now settles such an upgrade first when nothing works on it any more. When it stopped before it began to install the new release, the homelab goes back to where it was; only the previous release ever ran. When the installation had begun, the backup finishes it with the release the owner approved, because going back would discard what was written since. When that release does not pass its checks, the homelab stays as it is, and the backup refuses and names the commands to choose from. The limits are those of an interrupted repair: one try per upgrade, within seven days of its last step. A try is no longer used up while Docker does not answer yet, as right after a power cut. `changeReturn` in the JSON result and `stackkit backup schedule status` name a finished upgrade with `finishedAt` and `finishedRelease`. An upgrade whose return to the earlier data had begun is not touched.
- Fixed: an agent the owner allows to look at a server or repair it gets its sign-in there. On a server managed by Homelab both logins were withheld, because they started a `stackkit` command that is not installed there, and no usual server image has the two small packages the sandbox for looking needs. `stackkit host ssh apply` now uses the command Homelab keeps on the server, installs `bubblewrap` and `busybox-static` and allows the sandbox where AppArmor blocks it. Proven on Ubuntu 24.04 and Debian 13.
- Fixed: a server starts again after StackKits installed a package on it for Homelab. The installation ran where the drivers of the server are hidden; a package that rebuilds the start image, or an unfinished system update it completed, left one without drivers, and the server did not come back after a restart. Every installation that Homelab starts on a server now runs on its own beside the command.
- Fixed: on a managed homelab with a kombify.me address, applications with their own sign-in reach the homelab's sign-in again. The vault's "Use single sign-on" ended on a page with "Failed to discover OpenID provider", and photos, documents, files and media ask for the sign-in the same way. These applications talk to the router inside the server, which shows the certificate Cloudflare trusts there, and nobody had told them to trust it. A homelab that already runs gets this with its next `stackkit generate` and `stackkit apply`.
- Added: the phone and desktop apps of the applications open with one address, at home and away. In the Homelab Hub a person chooses "Phone app" next to an application, confirms with the passkey and copies the address into the app: Immich, Jellyfin, Nextcloud, Audiobookshelf, the Bitwarden apps, Paperless Mobile and the Subsonic apps for Navidrome. It is the same for the Owner and for invited household members, and nothing has to be switched on. Immich uploads photos from anywhere, also in the background; until now it needed a request header typed by hand and opened at home only. An address belongs to one person, one device and one application, opens no administration, and ends with the person, the device or a tap on "Revoke". It no longer runs out after 30 days while the app is in use; that repairs the Bitwarden apps too. Which other apps cannot use such an address, and why, is in the identity guide.
- Fixed: an application can be updated when its use case has several, for example Jellyfin and Navidrome in Media, or Files with a document archive. `stackkit use-cases upgrade` refused with "the use case selects no single application with a release choice", for each of them. The use case now names its main application, and an added one is named by itself: `stackkit use-cases upgrade media-music --to …`.
- Fixed: the public `stackkit` command can be published again. The page that sets up a phone or computer took its choice of language from a private part of StackKits, and the release refuses that.
- Fixed: a homelab that Homelab manages is backed up again while its server already has the `stackkit` command of another release, for example after an update that went back to the previous version. The backup then relies on the last signed Apply, but it opened the wrong file of it and refused with "the plan of the retained Apply differs from its signed result", so the nightly backup failed until the next update.
- Fixed: a homelab whose repair or change set was interrupted, for example by a power cut, has its nightly backup again. Until now every backup refused until somebody ran the next command. `stackkit backup run`, also the nightly one, now takes such a change back first when nothing works on it any more: services and settings return to where they were before it, and what the applications wrote since stays and is in the backup. A backup tries that once per change and only within seven days of its last step; after that it refuses and names the command that helps. The JSON result and `stackkit backup schedule status` name the change and the folder with the settings the return replaced. The nightly run has the time a return needs; the backup itself still ends after 14 minutes. An interrupted upgrade is not touched.
- Changed: the password vault opens away from home, like Files and Photos, on a homelab that is used at home and on the go. Until now Vaultwarden stayed on the home network. A person signs in with the passkey on an enrolled device; who may open the vault stays as it is. A homelab that is used at home only keeps the vault at home. A vault that somebody keeps at home no longer stops `stackkit use-cases add`.
- Added: in a Modern Homelab (not released) the names of the applications on the Cloud server lead to that server, also when the homelab has its own kombify.me address. The homelab's address leads to the home; `stackkit apply` on the home server gives each application of the Cloud server that server's public address, at kombify Me and in the home network, before the Cloud server applies and gets its certificates. Until now these names led to the home, inside the home network also with an own domain. Nobody sets up a DNS record at kombify.me; under an own domain the DNS records for the internet stay with the owner. The public address of the Cloud server is visible in DNS. Needs the matching release of kombify Me.
- The Hub names the two ways to a service by the network a request took, home network or internet. A device at home that used the public address was shown as away. The second-device setup is offered only where names work at home alone; everywhere else its page answered with an error.
- The vault opens from the Hub directly at the sign-in with the homelab passkey. It asked for an e-mail address first. The master password stays, because it encrypts the vault.
- Changed: the homelab no longer asks for permission to open its own applications. The page "Allow access" stood between the passkey and the Hub, Photos, the password vault and every other application the homelab set up itself. A homelab that already runs loses the page with its next `stackkit apply` or update. Clients the Owner adds in Pocket ID and the link to a kombify account still ask.
- Fixed: connecting a phone or browser with the passkey no longer ends with "This sign-in could not be used" when the person needs longer than a minute on the sign-in page. The homelab measured the age of the passkey from the moment the page was opened; it now takes the moment the passkey was used, which still may be at most 60 seconds old. A sign-in started on another device with a code connects no device and approves nothing.
- Changed: the page that sets up a phone or computer for a homelab used only at home (`http://<server address>/device/setup`) speaks the seven languages and is shorter: two steps for each device and how to undo them. The code to compare is also shown by Homelab, so nobody needs the terminal of the installation for it; the commands for Windows and macOS print the code of the file in the same form.
- Fixed: after an update the applications are set up right away. Until now Files asked for its own password after `stackkit upgrade`, and only one more `stackkit apply` let the Owner in with the passkey; the password vault, Photos and the network watch waited the same way. `stackkit upgrade` now runs these steps itself.
- Fixed: after a command run with `sudo`, for example `sudo stackkit backup run`, the account that owns the homelab folder keeps access to it. Until now its next command, for example `stackkit setup identity`, ended with "permission denied".
- Added: a homelab that was set up for home only gets a kombify.me address or an own domain later, and can go back, with the passkeys it has. `stackkit user owner migrate-domain --to kombify.me --owner-approve --quiesce-runtime` registers the homelab, waits for the click in the one confirmation mail, changes the address, generates, applies and starts the connector; `--to lab.home` makes the homelab home-only again. Until now the command stopped at every homelab set up with a current release. Its sign-in address never changes, so passkeys, members, the recovery set and all application data stay valid. **Each browser has to be connected once more:** browsers know the homelab by its address, so open the new address in each one while it is at home, connect it there and sign in with the passkey; at home that needs no other device. Bookmarks of the old address lead nowhere. A kombify.me address answers a few minutes after the command is done, once its certificate is there. The install command keeps updating the homelab at its new address. It also leaves the way in as the Owner set it: remote access that was switched off stays off, and an own tunnel stays connected. `--to <domain>` moves the homelab to an own domain, which works at home only for now: nothing answers there from outside. The command first checks that the homelab can run at the new address and changes nothing when it cannot; that includes names under kombify.me that are not this homelab's own, and a homelab set up as full-local. The same command finishes a change that was cut off, and `--abort --owner-approve` takes the change back, also without a running container. When the homelab opens again, every application the Kit opens is open again, those for administrators too, and what somebody kept at home stays at home. The permission for an application's own app to connect from outside (`appAccessAway`) is lost on the way home and has to be given again. The kombify.me address stays reserved.
- Fixed: the Owner opens the password vault with the passkey right after the setup, also on a homelab that is used only at home. Until now "Use single sign-on" worked only when kombify Me or a mail server had confirmed the Owner's address, and a home-only homelab has neither. `stackkit apply` now confirms that one address in the homelab's own Pocket ID, because the signed setup names it; nothing leaves the homelab. An address somebody enters in the own profile stays unconfirmed, so nobody reaches another person's vault with it. After a change of the homelab's sign-in address, or when an older backup of the vault comes back, the next `stackkit apply` lets the vault open with the same account again. An Owner who changed the address inside Vaultwarden keeps that account and is not invited a second time. A homelab that already runs gets this with its next `stackkit apply`.
- Fixed: the Owner opens Files and is in, at home and away. Until now Files asked for an email address and a password after the homelab's own sign-in, and the installer had made that password without telling anybody. StackKits now signs exactly the person who opens it in to their own Cloudreve account; a household member with a Files account gets theirs, everyone else sees Cloudreve's sign-in page. Also when the Cloudreve session ended or the browser still showed the page from its cache. In a browser several people use, Files never opens with the session of the person before. What share links and WebDAV allow stays the same. A running homelab gets it with its next `stackkit generate` and `stackkit apply`.
- Fixed: `stackkit init` and `stackkit use-cases add` say in one sentence which app, use case or profile is missing or unknown, in the person's language, and print the command that goes on from there. Before, the last line only said `invalid_stackspec` and "Correct the reported local authority or input condition".
- Fixed: `stackkit use-cases list` shows every use case again. In the public release it stopped with `workload "automation" lacks an executable default`, and with `--kit` it left Automation out. A use case without a default app now says so and lists its add-ons.
- Fixed: the installer finishes in one run when `sudo` forgets the password during a long download. It asks again on the terminal before the next step that needs administrator rights and waits there; nothing runs in the background. Without a terminal it stops before that step and says what to do.
- Fixed: the device page of the Node Hub speaks the person's language everywhere. The headings "Devices" and "Notices", the buttons "Revoke", "Undo" and "Confirm", the forms, most messages and the notifications were English in every language. The page now also reads from right to left in Arabic.
- Fixed: "Use single sign-on" of the password vault works on a homelab with a kombify.me address, when the Owner's address is the one kombify Me confirmed by mail. The homelab's Pocket ID always reported it as not confirmed. `stackkit apply` now asks kombify Me with the key of this homelab and records the confirmation; without it nothing changes.
- Changed: the Owner looks after the homelab and gets a lost sign-in back from anywhere, not only at home. On a homelab that is used at home and on the go, the people, groups and sign-in clients in Pocket ID, the applications for administrators such as Workbench and OpenCode, the vault's `/admin` page, the overview page, `/mcp`, the approvals and the recovery with the recovery code now answer away from home as they do at home. The overview page and the vault's `/admin` page open in a normal browser now, at home and away; without a session the Hub signs the person in first. The overview and the Hub lead straight to the people and groups. When the session ends while Pocket ID is open, its page leads through the Hub and back. The same is asked in both places: the person's sign-in, their registered device, the group and, where it was asked before, the Owner's fresh passkey. Nobody else gets anything. Registering a device as Owner stays in the home network, and a homelab that is used at home only stays at home altogether. A homelab on its own domain that somebody set to local-only keeps its overview and `/mcp` at home.
- Changed: the internal actions of the StackKits server (set up, back up, restore, wipe, start and stop a service) are open only to Homelab signing with its own key. The shared secret `SERVICE_AUTH_SECRET` no longer opens them; without `SERVICE_AUTH_ED25519_PUBLIC_KEYS` they answer 503. A token opens them for 5 minutes at most, and a list of keys with a mistake in it stops the start of the server.
- Changed: the applications of a homelab that already runs now open away from home too. A homelab with its own kombify.me address gets this with its next update, without a question and without a new passkey, and its data stays where it is. A person signs in as before; away from home the device has to be registered at home. The same holds for a Modern Homelab, for applications added later, for an application moved back home and for the page of the DNS filter. When the update opened something, the Homelab Hub says so once on every device that was registered before, in all seven languages, whichever way the homelab was updated. It happens once: whatever the Owner keeps at home in Homelab, or somebody sets back to the home network afterwards, stays there, also when Homelab later sends an older copy of the setup. Homelab accepts the setup the update opened, so application settings can still be changed and applications removed. A homelab that is used at home only stays at home, and so does an application that somebody opened for selected people only, whose access rule somebody narrowed, or that is announced on the home network (`lanDiscovery`). An own application with sign-in opens with its next own update. Still open: homelabs with an own domain.
- Changed: an own application without sign-in (`"signIn": false`) answers on the home network only. Until now everybody on the internet could open it on a homelab with a way in from outside. Existing ones close from outside with the update; at home nothing changes.
- Fixed: `stackkit user owner migrate-domain` to a public name now takes the choice for remote access along. The homelab kept its local-only setting, so its applications never opened away from home. A homelab moved with an earlier version keeps that setting.
- Security: recovery needs a device that is registered in the homelab: the Owner's passkey alone can no longer prepare another device for it. The link for the new passkey leaves the server only encrypted to the browser that finishes the recovery. Wrong recovery codes pause only the device that sent them, not the Owner's other devices. A device that came back with the passkey alone approves nothing in its first 24 hours, in every homelab. Such a device also opens neither the people and groups from outside nor the vault's `/admin` page in that time. One device can stop the recovery that another device started only once per recovery code, and removes that device during its recovery only with the Owner's passkey, so a stolen device cannot keep ending the recovery. A recovery set up with `sudo` works in the browser at once; until now only the next `stackkit apply` made it work. After the update the Hub has to be loaded once more before it can finish a recovery.
- Added: the Bitwarden apps and the browser extension open the homelab's Vaultwarden, at home and away. Until now the homelab turned them away, because they cannot send its sign-in along. In the Homelab Hub a person now creates a server address for the app on that device, confirms with the passkey and enters the address in the app as the self-hosted server. The address works for this vault and this device only, for 30 days, and new requests stop at once when it, the device or the account is revoked; then the app needs a new address and a new login. The web page and `/admin` never open with it. Attachments, single sign-on and a security key or Duo as second step of the vault account work in the Web Vault only. Passbolt's own apps have no such path.
- Changed: the installer no longer ends as a success when the homelab has no backup. It still shows the address and the owner link, then says in one sentence that the backup is missing, why, and which command sets it up, and ends with an error code. With a release before v0.69.10, which sets up no backup by itself, the installer now does it. Basement and Cloud installer, in all seven languages.
- Fixed: a first setup that stopped after the sign-in part can be finished by starting it again. Before, every new start ended with "private TinyAuth PocketID environment does not verify", and only a new server helped. The second start had changed the sign-in address in the setup file, so the sign-in data saved by the first start no longer fitted. The address now stays the same. If the saved sign-in data of a homelab is damaged or lost, `stackkit apply` no longer stops: it removes the old access from the homelab's own Pocket ID with every secret it had, makes a new one and says so in its output. This also covers the sign-in of additional domains. If only the file rights are wrong, they are set back and the access stays. People, passkeys and apps stay as they are. Files that are links, belong to another account, another owner or a joined server are still refused and left untouched. While a change of the sign-in domain is not finished, `stackkit apply`, upgrades and rollbacks now change nothing and name both ways out. Repeating `stackkit user owner migrate-domain` finishes the change, also when containers were recreated or the setup file was edited in between, and `stackkit user owner migrate-domain --abort --owner-approve` gives it up and returns the homelab to its domain from before.
- Fixed: an optional part of an application can be switched off again. After `lan-discovery=false` for Home Assistant, for example, the part kept running and every later `stackkit apply` failed with "product Apply requires reconciliation". `stackkit apply` now removes the container of a part that is switched off; its data stays. A homelab that is already stuck this way needs the part switched on and off once more.
- Fixed: a restore test that failed or was interrupted no longer stops the nightly backups of a home. It now ends its own restore and removes its copy; what a killed one left is removed before the next backup, also before the snapshot of an upgrade. The test refuses a copy that does not fit on the server before it writes anything, `stackkit backup status` says how much space a restore needs, and both servers of a Modern Homelab (not released) can run the test.
- Fixed: a homelab with Home Assistant has its backup. Since v0.69.18 `stackkit backup ensure`, `stackkit backup run` and the snapshot before an upgrade refused such a home with "backup graph of workload smart-home differs from its signed workload placement or component set". The list of parts to back up left out the helper that listens on the home network, although it runs in every home where nobody set `lan-discovery`. The same happened with Matter switched on. `stackkit backup restore activate` had a fault of its own: it asked such a home for the data of the Matter server even with Matter switched off. Backup and restore of Home Assistant now work in every state of these switches, and stopping or starting the smart home covers the helper too. **A home on v0.69.18 to v0.70.5 cannot upgrade with its own command**, because that command takes the snapshot. Install the command of the new version first with `curl -sSL https://install.stackkit.cc | STACKKIT_CLI_ONLY=1 STACKKIT_RELEASE_VERSION=<version> sh`, then run `sudo stackkit upgrade --to <version> --owner-approve` in the folder of the homelab. Name the version in both lines: without it the first one installs the recommended version, which can be an older one. The new command takes the snapshot as always, and nothing has to be set or repaired by hand.
- Added: voice devices on the home network, such as the Home Assistant Voice Preview Edition, play spoken answers from the Home Assistant that StackKits installs, and ESPHome speakers play what kombify sends them. Nobody has to set anything, also when the server gets another address. For this the router lets exactly two kinds of short-lived audio addresses with a random name through on port 80, for private addresses only; `lan-discovery=false`, Cloud placement and Full Local have no such route.
- Added: a homelab can enroll at kombify Me under a kombify account instead of by mail. `stackkit reach registration request` prints a signed proof that a signed-in kombify client confirms, `reach registration enroll --enrollment-id` finishes it and `reach registration remove --enrollment-id` gives the address up again. A control plane can deliver the registration sealed (`stackkit wallet-item import --me-registration-item`), so that `stackkit reach enable --kombify-me` works there without a mail.
- Fixed: a homelab returns by itself when a StackKits release fails its checks after it was installed. Until now the restore point was made and checked before the update, but not used: the home stayed on the failed release until somebody repeated the upgrade. `stackkit upgrade` now stops the home, copies the data from before the update back, compares every volume with the restore point and only then starts the previous release and checks it. The result names this as `runtime-restored,data-restored`. What was written after the restore point is discarded; photo files and applications installed through the Marketplace stay as they are. A return that cannot start changes nothing, and the same command finishes the update as before. Once it has begun, the home stays stopped until it is complete; the same command or `stackkit upgrade --recover <operation-id>` finishes it. A release that passed its checks is never returned: if only the end of the update could not be recorded, the same command completes it and new data stays. Returning an upgrade that stopped earlier with `stackkit upgrade --recover <operation-id>` needs `--owner-approve` and names the time of the restore point, because newer data is discarded. `stackkit drift reconcile` and change sets never return data. Containers outside StackKits that do not start again are named in the result.
- Fixed: the return to the previous release no longer refuses with `current recovery input inventory changed after checkpoint` when only the server's measured facts were written again. Any other added or changed value still refuses, before anything is touched. A setup that the update itself changed because it opened the applications away from home does not refuse either; the return puts the setup from before back. This blocked every return after an update that a newer `stackkit` command carried out.
- Fixed: `stackkit use-cases upgrade --apply` says that an application update did not start when its data could not be saved first. It reported a return to the previous version, although the new version had never run.
- Fixed: the Home Assistant that StackKits installs stays reachable. Five minutes after its first start Home Assistant 2026.9 dropped the trust in the home's router and then answered everybody with "400: Bad Request", while StackKits still called it healthy. StackKits now confirms that setting itself. A home that already lost it has it again after the next `stackkit apply`, with one short restart of Home Assistant. What somebody changed in Home Assistant's own network settings stays. `stackkit apply` and `stackkit verify` now ask Home Assistant the way the router does and notice such a refusal.
- Added: a server in the cloud can let the owner's own agents repair it. When the owner lets the server trust their SSH sign-in, `stackkit host ssh apply` can now install a second agent login, `stackkit-operate`, beside the read-only one. It runs one command per certificate as root, once, and only the command the owner's receipt shows: restart a unit, free disk space, finish an interrupted package installation. The homelab's keys and data, home folders and the container engine are hidden from it, and it has no network except the server itself. This stops accidents; it does not hold back a command that sets out to leave it (ADR-0058). `stackkit host security verify` proves it as `ssh.operate_fence`. A server gets it only with a new delivery. Taking SSH trust away now ends every certificate login first, also when a file cannot be removed; what is left is reported and removed by `stackkit host security repair`.
- Changed: Home Assistant with kombify no longer switches a plain switch, light, blind or scene that is called a door, an entrance, a gate, a garage, a lock, a bolt, an alarm, a siren or a safe, in Arabic, Chinese, English, French, German, Hindi or Spanish. The Companion still tells its state. Until now only five English words counted, so a relay named "Haustür" could be switched. A lamp named after the entrance and a blind named after a balcony or terrace door can still be switched.
- Fixed: a person signs in from outside to a homelab on their own server with a kombify.me address. The homelab signs in at its own `kombifyid.com` name, and until now nobody registered that name at kombify Me and the remote listener did not serve it, so the address opened and the sign-in did not. `stackkit reach enable --kombify-me` now claims the name with a proof by the Owner key, the remote listener and its access gate serve it and `access.json` names it as the sign-in address. A homelab that already runs gets it with its update and keeps its passkeys. Needs the matching version of kombify Me.
- Fixed: the applications of a new homelab with a kombify.me address answer away from home. Their access rule always allowed it, but the setup put them on the home network only, so an address such as `files.<name>.kombify.me` answered 404 from outside. A person needs a device registered at home for that. Still open and following next: Vaultwarden, the administration, homelabs with an own domain and homelabs that already run.
- Fixed: a phone or computer can be registered in the home network again without anything to set up. In a homelab with a kombify.me address the browser reached the homelab through the internet even at home, so the first device of the Owner waited for a confirmation nobody could give, and from another network the page stayed blank for minutes. The Hub now says so and offers "Connect at home", which needs no certificate, DNS entry or change at the router.
- Added: Home Assistant with kombify shows pictures and films and plays sound from the web on the players that are set up in it, when the person or the Companion asks for it. Only the named players play, and what else plays on them stays in the home. In the Home Assistant that StackKits installs, Google Cast and Sonos now find their players through the helper that listens on the home network. DLNA players have to be added by hand; the Home Assistant guide names the steps.
- Fixed: a homelab keeps the sign-in address its passkeys are bound to for life, whatever setup arrives later. The address is now read from what Pocket ID serves. Before, it was read from the setup file, so a setup handed over by Homelab without the sign-in key moved the address of a homelab that is used at home only, and the owner's passkey no longer worked. `stackkit init --candidate-spec` and an Advanced change set keep the sign-in key the home already has, and a new home gets a key of its own when the given setup names none.
- Fixed: a Cloud server can remove its own core. `stackkit remove --workload cloud-core` always refused with "workload removal requires an exact applied adapter binding", so a homelab with a Cloud server could not be deleted: a Cloud Kit home stopped at its last step, a Modern Homelab (not released) at its Cloud server. The removal now works like the one of the home server's core, keeps the data by default and may be repeated. For a Modern Homelab, Home also signs the removal for a Cloud server whose access it has already ended, and the Cloud server may remove its core with that signature.
- Fixed: a drift check on a Modern Homelab gives a result. `stackkit host security verify` did not know whether it ran on the Home server or on the Cloud server, left the SSH and firewall controls as unknown, and so the drift check reported the host as failed every time. It now reads the server from the binding of the workspace.
- Fixed: an application can be removed when the server lost power during its nightly backup. `stackkit remove` answered "unfinished lifecycle must be recovered" until the next backup had run.
- Fixed: a homelab restored from an older copy starts without an edit by hand. When the setup file in the copy still names the target `compose`, which `stackkit apply` no longer runs, `stackkit backup target restore` and the restore from a drive change it to `opentofu` and say so under `carried`, also with `--preview`. Containers, volumes and data stay the same.
- Fixed: on a home that Homelab set up, `stackkit` finds the setup file without `--spec`. Homelab writes it as `stack-spec.v2.json`, so the commands that a restore names as its next steps, `stackkit generate` and `stackkit apply`, answered "No StackKit specification is available".
- Fixed: the home server of a Modern Homelab (not released) starts again after `stackkit backup target restore` on a new server. `stackkit apply` refused with "verify standard process executable", because the setup names a program of the Homelab Guard, which an empty server does not have. The steps of Home do not use it; a step that needs it is still refused before anything runs. The copy also takes along the signed admissions of the link between both servers.
- Fixed: `stackkit backup run` no longer reports a copy to the off-site store as failed while it is still beginning. The copy first read the plan of the homelab, over a minute on a slower server, and the backup run gave it 30 seconds to show itself; the copy then finished, but nobody was told. The copy now records that it has begun before it reads the plan, and a plan it cannot read is named as the reason.
- Fixed: moving an application between the two servers of a Modern Homelab (not released) works on real servers. An application that `stackkit init` placed without a pin can be moved when its site has one enabled server. DokuWiki and other apps with links into their own image can be exported; the archive names these links and the app creates them again. An interrupted `stackkit apply` no longer blocks the return of an application, `stackkit backup transfer-serve --open-firewall` also opens the firewall of the Cloud server, and a move can be backed out on a server the application had left before.
- Changed: Home Assistant with kombify answers a further spoken order in the same conversation about half a second sooner. The integration wakes the Companion for the open conversation while the person is still speaking; nothing that is said leaves the home earlier than before.
- Security: new versions of four applications. Immich 3.4.3 and Home Assistant 2026.12.3 close critical holes (a prepared photo or a prepared message could run code), and Vaultwarden 1.38.0 and Cloudreve 4.20.0 come with them. A home gets them with its next `stackkit apply`; data stays as it is.
- Changed: Media no longer waits for a press on "Passkey" after the sign-in at the home, and opens for the person who signed in, also when the browser still holds a session of somebody else or from before a restore. `stackkit user remove` and `stackkit remove --workload files --delete-data` also delete the passwords the home kept for signing people in to Files.
- Added: the Homelab Hub shows "Your apps": every application of the home with its name and a link, in all seven languages. Until now the Hub named the devices and the server, and the way to Photos or Files was an address to remember. The installer also prints the addresses at its end.
- Fixed: the description of the homelab stays with the person who set it up. After an application was added, updated or removed with `sudo stackkit`, `stack-spec.yaml` belonged to root: `stackkit` without `sudo` and the service behind the Hub could no longer read it, and the Hub then sent new devices to an address where no passkey works. A home that is already in this state is repaired by its next `stackkit apply`.
- Fixed: `stackkit remove --workload <application>` works on a server with one homelab as it is written in the documentation. It refused with "requires one explicit local Site, node, and execution channel", which only a homelab of several servers has to name. The data of the application stays on the server.
- Fixed: Home Assistant can be removed. `stackkit remove --workload smart-home` always refused with "standalone Compose volume is not the declared project volume", because two of its containers share one volume.
- Fixed: `stackkit remove --workload <application> --delete-data` also deletes the copies of its data that an earlier update or restore had kept on the server. A copy of the password vault or of the files stayed behind without a word. `stackkit remove --delete-data` for the whole homelab deletes them as well.
- Changed: `stackkit user add` names the page of the Hub that the new person opens first, and says that Files opens with the same passkey. `stackkit apply` waits for a backup that is running instead of saying that the server is not backed up by itself.
- Fixed: an update of StackKits no longer stops at an application the owner had updated before. `stackkit generate` refused with "is a tested catalog release and must be recorded as tested" as soon as StackKits itself brought the version the person already used.
- Fixed: after `stackkit use-cases upgrade` of Files, Media or Home Assistant the set-up of the application was reported as failed, and Home Assistant lost its sign-in with the passkey, because both accepted one exact version only.
- Fixed: `stackkit backup restore activate` brings photos back that were deleted after the backup. The photo library is copied on its own, and the restore brought back only the names of the photos, so Immich showed empty tiles. Photos that are there are not replaced.
- Fixed: at the bootstrap level `clean`, which Homelab uses for people who set up their apps themselves, nobody could create an account in Vaultwarden. Its sign-ups are closed, and the invitation that lets the owner in was skipped with the other set-up steps. The invitation of the owner's address now runs at every level; everything else stays as it was.
- Fixed: an application on a Modern Homelab (not released) can be removed after the Guard of the server was updated. The Guard brings its own operations program, and StackKits checks that program against the inventory of the server. A removal and `stackkit verify` compared the new program with the plan of the last Apply as well and refused with a changed plan. They now read that one value from the generated plan when nothing else about the channel changed; the program that really runs is still checked against the current inventory.
- Fixed: the password vault, and seven other applications, answer about five seconds after a start instead of a minute. Docker asked them for the first time only after the whole interval of their own check, and until then the router sent nobody to them. The wait came after every set-up step, update and nightly backup, and an entry saved in Vaultwarden in that minute was refused. The others are ESPHome, Immich Power Tools, Woodpecker, Paperless-ngx, Open WebUI, DokuWiki and Pi-hole. Their own check stays as it is.
- Fixed: an application can be removed from a Modern Homelab (not released). `stackkit remove --candidate-output` compared the link of the two servers with the setup as it will be after the removal and always refused with `external_federation_link_binding_mismatch`.
- Fixed: a Modern Homelab (not released) is set up on servers with a plain Ubuntu. Its two servers are joined with WireGuard, and the command `wg` for it is not part of the server images, so the setup stopped with "executable file not found in $PATH". StackKits now installs the package `wireguard-tools` when it is missing.
- Fixed: `stackkit upgrade` stopped now and then before it changed anything, with `create bounded shadow workspace: lstat …/network-watch.lock: no such file or directory`, when the network watcher removed its lock during the copy of the folder. Running the same upgrade again on a home that had already reached the target failed too and left `stackkit verify` failing. The first now goes on, and the second answers that the home already runs that release. An upgrade refused because of a stopped service names that service and the command that starts it.
- Fixed: a homelab with much data can be repaired, and an interrupted repair always has a way out. `stackkit drift reconcile --mode advanced`, `stackkit advanced change-set apply` and `stackkit advanced rollback run` had 15 minutes for everything, and copying a few gigabytes of data back for the check used most of it. The change was then killed, its rollback too, and after that `backup`, `apply` and `upgrade --recover` all refused while the apps kept running. Each phase now has its own time limit. After an interruption the same command settles the old change first and starts afresh, and `stackkit upgrade --recover <operation-id>`, which the message names, only takes it back. The data of the apps stay as they are, and a setup file edited since the interruption is kept as a copy. A homelab that already stands in this state gets out in the same way with this release.
- Fixed: `stackkit apply` sets up an application after its first setup was interrupted, for example by a slow line, a restart of the server or a time limit. OpenTofu had created its state file and not written it yet. Every later apply refused the empty file, so the application could never be set up on that server. An empty state file without a backup now counts as no state.
- Fixed: a command that only looks, such as `stackkit backup status` or `stackkit user list`, no longer writes `.stackkit/inventory.json`. It read the file, measured the host for some seconds and wrote its copy back without a lock. When `stackkit generate` received a new file in that time, the old one replaced it and the change stopped, for example with `external_federation_link_binding_mismatch`. The look still measures the host and compares, but keeps the result to itself.
- Changed: `stackkit backup status`, `backup run` and the backup step at the end of `stackkit apply` resolve the plan of the homelab half as often as before. On a slow or busy server that was minutes of an apply.
- Fixed: the Owner opens OpenCode from the Hub on a connected device at home. No browser could: after the passkey the page always said "Connect this browser first", and behind it OpenCode asked for a password that changed at every start and stood only in its log. StackKits now makes that password on the server and signs in for the Owner, so nobody sees it and a restart signs nobody out. A home that already has OpenCode gets this with its next `stackkit upgrade` or `stackkit apply`. The other tools for administrators open the same way: Workbench host, Pi-hole, the Marketplace store, the ntfy relay and the Windows test machine; each keeps its own password if it has one. No other app of the homelab can show one of these tools inside its own page. A device that is not connected, other people, and access from away without the Owner's opt-in stay refused.
- Changed: `stackkit init modern-homelab` (not released) now writes the `opentofu` execution target by default, as Basement Kit and Cloud Kit do. The rendered services do not change. A homelab whose spec already names a target keeps it.
- Removed: `stackkit apply` no longer starts a homelab with Docker Compose directly; it runs through OpenTofu only. A homelab whose spec still names `generation.target: compose` is refused by `stackkit generate`, `stackkit apply` and `stackkit upgrade` with `generation_target_not_applied` before anything changes. This concerns Cloud Kit homelabs set up before 22 December 2026 and every spec that chose the target itself. Set `generation.target: opentofu` and run `stackkit generate` and `stackkit apply` with the installed release, then upgrade; containers, volumes and data stay. Status, verify, backup, restore and removal of such a homelab work as before.
- Added: the Cloud server of a Modern Homelab (not released) runs the `opentofu` and `terramate` targets; until now both stopped there with `member_opentofu_custody_missing`. It never holds the owner's key, so it encrypts the state of each OpenTofu root with a key derived from its own certified key, and signs which roots it owns with that same key under a signature type used for nothing else. The owner's signatures are refused there and its signatures are refused on Home; a server whose own key is missing or belongs to another homelab or server stops with an error.
- Fixed: `stackkit drift detect` works on both servers of a Modern Homelab (not released) with the `opentofu` and `terramate` targets. It read the plan of both servers at once and stopped with `has multiple planned owners`, and the Cloud server could not name its own stacks. Each server now compares only what it runs itself.
- Fixed: a staged restore on a server whose last `stackkit apply` came from an earlier release can check the restored services with the `opentofu` and `terramate` targets. It looked only for a Compose file and stopped with `the last Apply has no core Compose project for this server`.
- Fixed: the Cloud server of a Modern Homelab (not released) that runs no application yet no longer reports a failed backup. It has no data of its own, so the scheduled backup failed three times in a row and blocked every change of that server meanwhile. The schedule now ends at once with `nothing-to-protect` and takes its first snapshot after the first application is there.
- Fixed: `stackkit user owner activate` no longer stops with "the previous owner activation link could not be retired" when the server is busy at that moment. It asks the sign-in service up to four times.
- Added: on a Modern Homelab, which is not released yet, an application without secrets of its own moves from Home to the joined Cloud server and back with its data. The Cloud server signs its part of the transfer with its own key, and Home accepts it only while that key is confirmed and not revoked. `stackkit fleet admit-member` and `certify-member-key` take the planned move with `--candidate-spec`, so both servers end in the same plan. `stackkit backup relocate-finish` and `relocate-abort` work on the Cloud server with Home's admission (`--member-admission`) and one removal grant per application (`--home-authorization`). An application may return to a server it left: `stackkit backup transfer-prepare` replaces the older data of the completed move there once the returning archive is verified, and refuses data it cannot match to that move. Moves between two servers with an owner each are unchanged.
- Fixed: after an application moved between the two servers of a Modern Homelab (not released), `stackkit apply` and `stackkit verify` no longer stop with "policy differs from local link custody". Each server keeps its link through the move and records the new plan with its own Apply. A changed bridge, server, key or fabric still needs a new `stackkit federation link bind`.
- Fixed: a Cloud server joins the Modern Homelab (not released) that Home generated. `stackkit plan` records a new free-space sample, and `stackkit fleet admit-member` and `certify-member-key` computed another plan from it, so the server was refused whenever the free disk space of Home had moved. Both now read that sample from the generated plan, as every other command does.
- Removed: leftovers for installations that no longer exist. The upgrade that started from v0.8.0-beta.4 is gone; an upgrade from any published stable release works as before. `stackkit generate` no longer knows `--force` and `--fragments`, and `stackkit plan` no longer knows `--out` and `--destroy`; all four only refused. In the API, the bootstrap of a further server no longer asks for `komodo_core_address`, which nothing read.
- Fixed: a disk mounted at `/var/lib/docker` is recognised when the same mount is listed twice, as it is for a service that systemd starts with `ReadWritePaths=/var`. The filesystem was reported as unknown and an application that needs it, such as Photos, was refused. Two different filesystems at one path are still refused.
- Added: the PostgreSQL, MariaDB, Valkey or Redis of an application moves to a newer version on its own, with `stackkit use-cases upgrade <application> --component <database> --to <version> --digest <digest>`. For another PostgreSQL major version or MariaDB series the data is exported, imported into the new version and compared account by account and row by row before it replaces the old. If anything fails, the old version starts again with its unchanged data. The old data is kept until the owner accepts the move or takes it back. It never runs automatically. The daily list of newer versions now also names the exact image of each PostgreSQL, MariaDB, Redis and Valkey line.
- Fixed: updating an application works on a homelab that Homelab manages, and a failed update no longer leaves the application off. With the execution target `terramate`, which Homelab uses, no application and no application database could move to a newer version: StackKits stopped the application, could not generate the new version and did not start the old one again. It now generates the new version and downloads its images while the application still runs, and a refusal at that point changes nothing. When a later step fails, the old version starts as soon as its data is back, also after moving only the database of an application. `stackkit apply` also starts an application again that is stopped and otherwise unchanged. An update that an earlier release left half done is taken back with `stackkit use-cases upgrade <application> --rollback <operation-id> --apply --owner-approve`, and `--status <operation-id>` says whether the application runs, which version, and what to do next. On a server too slow or too busy to finish in time, the update is refused before the application stops (`time_too_short`). Files, Jellyfin and Emby no longer count as not set up after an update, and accounts for people can be created in an updated Files. The way back also starts an application when one of its finished set-up containers was removed, for example by `docker system prune`, and reports it as running only when it runs. Only one process at a time changes the release of an application; a second one is refused with `release_operation_open`. The live notifications of ntfy can be updated with every execution target.
- Fixed: a backup no longer fails because a service is restarting at that moment. When the disk was slow for some seconds, the sign-in service ended itself and needed almost two minutes to come back; a backup that started in that time gave up at once. It now waits up to three minutes for the service.
- Added: the owner of a server that a provider operates can keep the key of the off-site copies alone. `backup target import` with `"ownerKey": true` and no passphrase makes a new key on the server for a new store. The server's own key would not do, because an earlier copy the provider can open holds it. The new key is stored next to the copies, sealed to the owner's recovery key, after the server opened the store with it, and read back before every copy; without it the copy fails. A store the server's key does not open, for example after a new installation, is refused with `backup_offsite_store_other_key` and stays unchanged, so the recovery key of the time still opens it. A new recovery key is sealed into the store when it is confirmed, also for a server with its own key. This needs a confirmed recovery key. Going back takes another store with the provider's key. `stackkit backup target restore --key-file` opens these copies like those of own hardware.
- Added: the daily list of newer application versions also names the release lines of PostgreSQL, MySQL, MariaDB, MongoDB, Redis and Valkey: the newest version of each line, when the line appeared and until when it is maintained. The dates come from the public project endoflife.date.
- Security: bumped transitive `hono` to 4.13.26 in `mcp-use/stackkits-app` (GHSA-fchq-xxfc-3c5m).
- Added: the daily list of newer application versions carries what Homelab needs to judge a version: upstream's own mark for a pre-release, the day a version was first seen when a project names no date, and the newest stable major version. It always contains the newest stable version that is at least 14 days old, also for projects that publish every few days.
- Fixed: `stackkit use-cases upgrade` and `stackkit app own` accept a new year in versions such as Home Assistant 2027.1. It counted as a major version and was refused.
- Security: new versions of seven images. Stalwart 0.16.27, the Pterodactyl panel 1.15.3 (upstream calls it a security release), OpenCode 2.6.7, Open WebUI 0.14.3 and n8n 3.7.5; the mailcow draft names SOGo 5.12.14 and PHP 8.5.14. Accounts, files and chats are kept. Read this before you update. Open WebUI: what the assistant remembered in a shared folder was private and becomes visible to everybody in that folder; delete there first what others should not see. Everybody signs in again. Models, tools and terminals that people added in their own settings are gone; upstream moved them to its app Tether. Old .doc and .ppt files are no longer read, and your own functions need Python 3.12 and `async def`. A model reads an attached file with its file tools: for a model without tools the owner turns on "Preload files" in the settings of the model. OpenCode: values stored under the experiment "Secrets" are deleted, browsers connect again, old plugins for the page need an update, and the page needs Chrome or Edge 114, Firefox 112 or Safari 17.4, or newer. Open WebUI, OpenCode and n8n change their database at the first start of the new version, and the old version cannot use it afterwards. The way back depends on the command. `stackkit use-cases upgrade` moves one application and copies its data first. With `--apply` it goes back by itself when the update is known to have failed, but not after an interruption, a timeout or an unclear result. `--rollback <operation-id> --apply --owner-approve` brings the old version and that data back and starts it; without `--apply` the application stays stopped until `stackkit generate` and `stackkit apply`. What was saved since is lost. It refuses a use case with more than one application that has versions to choose from, for example OpenCode beside Gitea, n8n beside ntfy or Open WebUI beside Qdrant; then only `stackkit upgrade` is left. `stackkit upgrade` moves the whole homelab, and once it has begun to start the new versions there is no way back to the old ones: run the same command again and it finishes. After that, first run `stackkit backup ensure` with the new `stackkit`; then `stackkit backup restore` and `stackkit backup restore activate` can bring back the data from before, which the new versions then use. On a Modern Homelab (not released) neither `stackkit upgrade` nor `stackkit backup restore activate` works yet.
- Added: the Cloud server of a Modern Homelab (not released) backs up the applications placed on it and keeps a copy with their data and no workspace file. The copy says it does not hold the Owner key, the sign-in accounts, a key of Home, or any workspace file, and a volume is restored only when its name is the one this release gives that application. Home certifies the Cloud server's key; until that certificate is current, the server does not print a recipient statement or import a store, while a backup that already runs keeps running after the certificate expires. On Home, `stackkit backup target open-key` prints the passphrase of a copy sealed with the Cloud server's own key, and the new Cloud server restores with that passphrase. A copy of another homelab is refused, and a second restore of the same copy is refused once the first one finished. Making a staged restore live stays refused on both servers with `modern_restore_activation_unsupported`. When a snapshot fails, the error names the reason on every kit, for example that a source volume is missing. Basement Kit and Cloud Kit otherwise do not change.
- Added: a lost home comes back completely from the backup drive, not only its files. Every copy to a drive now also stores the settings and keys of the server, encrypted with the same key, and a copy without them counts as failed. `stackkit drive restore <drive> --preview` shows which home the drive brings back, `--owner-approve` builds it on an empty server with the rules of the off-site restore; `--to` still writes only the files. This needs no plan. A copy written by an earlier release brings back files only until `stackkit drive sync` or the next backup run; `stackkit drive status` says so.
- Fixed: a home restored from a backup drive or an off-site copy starts on a server with another address. The copy now also holds the Compose file of every application, so `stackkit apply` knows which release the restored photos and media belong to and no longer refuses them with `immich_existing_data_version_unknown`. The home's DNS record moves to the address of the new server during the restore; before, it kept the address of the lost one, no certificate was issued, and `internal-pki` failed and with it the whole Apply. `stackkit drive` commands that the Homelab runs in a protected service mount the drive where Docker finds it, and `copy.json` on the drive says when the settings and keys were stored. A copy made earlier needs one more backup run for the photos and media.
- Added: the off-site copy of an attached store now also holds what a new server needs to become the same home: the StackSpec, the settings, the Owner key, the sign-in keys and the passwords of the applications. Until now it held the data only, which opens on no other server. The keys are encrypted like the data: on hardware of the owner only this server and the holder of the recovery key can open them, on a server that a provider operates also that provider. A server that once used its own key refuses the key of a provider afterwards. `offsite.homeRecordAt` says when they were stored, and a copy without them counts as failed. A command that restores a home from this copy follows.
- Added: `stackkit backup target restore` builds a lost home again on an empty server from its off-site copy: the applications with their data and photos, the settings, the addresses and the sign-in with the passkeys people already have. `--preview` first shows the date of the copy and what it brings back. Copies encrypted with the server's own key open with the owner's recovery key. Devices connect again with a passkey, and people other than the Owner stay suspended until the Owner admits them, because a copy cannot know who was removed after it was written. An interrupted restore is repeated with the same command. Homelab and the apps do not offer it yet.
- Fixed: the backup copies of a further server of a homelab can be opened after that server is lost. They are now sealed to the owner's recovery key like those of the first server; before, no key of the owner opened them. This holds for a copy on a connected drive and in an attached off-site store. The next copy after the update repairs an existing one.
- Fixed: `stackkit drive` no longer offers to format a disk that holds data without a recognised signature, such as an encrypted volume or a disk whose first sector was wiped. A missing exFAT or NTFS driver is installed on Ubuntu or named before use, also on a server that is still installing its first updates. A media drive comes back by itself after it was unplugged, and nothing an application saves meanwhile lands on the server's own disk. A container that uses a folder above the drives, such as the monitoring agent, no longer holds a drive that is taken out of use. `drive list` names media drives that are not connected, an NTFS drive that Windows did not close properly is not written to, every attached disk is listed with its reason, a drive sold as 4 GB is accepted, and pulling an NTFS drive during the first copy no longer leaves its folder unreadable.
- Fixed: the program that publishes the daily list of newer application versions builds again. Since the clean-up of 22 December it did not compile, so the next daily run would have failed, and servers stop offering application updates and security fixes when the list is older than 48 hours.
- Fixed: a backup copy is never sealed to a recovery key that the owner may not have. When the owner starts to set up recovery in the Homelab app and closes the page before confirming, that key is void; `stackkit drive sync` and the copy to a store sealed the backup's key to it all the same, replaced the version an older recovery key could open, and reported the copy as recoverable. Such a setup now counts as no recovery key: the copy is made, the version for the older key stays, and the status says that the key is missing. A key made during a long first copy is used by the next pass of that copy, and `stackkit drive status` no longer calls a copy recoverable after the owner replaced the key it was sealed to.
- Fixed: a drive chosen before the first backup of the server no longer shows "The last copy failed". It waits for that backup, which starts the first copy.
- Fixed: a backup copy on a FAT32 drive that was pulled out during a copy no longer loses a file while the status says `current`. The pull can leave an unfinished file on space that the drive still calls free; the next run gave that space to a finished file and then emptied it, and no later run noticed. Unfinished files are now deleted before anything new is written, a FAT drive whose files and allocation table disagree is not written to until a computer repaired it, and every file is read back and compared before a copy counts as complete. The first run after the update reads the existing copy once and replaces what is damaged.
- Fixed: `stackkit drive restore --key-file` also takes the file `homelab-recovery.txt` that the Homelab app hands out. It refused everything except a file with nothing but the recovery key; `stackkit backup target restore` already read the key out of that file.
- Docs: an NTFS drive pulled out at any point of a copy, not only at its start, has to be checked by Windows before the server writes to it again.
- Fixed: `stackkit remove --workload` no longer refuses when the server now has more or less RAM, CPU cores or disk than at the last `stackkit generate`, for every kit. A removal only gives capacity back, so it reads these three facts from the generated plan; every other fact of the server is still compared, and without such a change the result is the same as before.
- Fixed: `stackkit verify` no longer refuses with `binding_mismatch` when the measured RAM, CPU or disk has moved by a whole step since the last `stackkit generate` and nothing else changed. It reads those three facts from the generated plan, as a removal does. `stackkit apply` still measures them fresh.
- Fixed: a computer on the home network can sign in to a homelab without remote access. The page that connects a second device sent only the names of the homelab, such as `lab.home`, to its DNS server, not the address where people sign in (`h….kombifyid.com`), so on Linux the owner's passkey link did not open; the steps for Windows and macOS had the same gap. All three now cover that one address too. A home that is reachable from outside is not affected, nor are iPhone and Android. A computer that is already set up needs the step once more after the upgrade: open `http://<server address>/device/setup` on it and follow the part for its system again. The Linux script is a new one, so compare its SHA-256 with `clientTrust.linuxProfileSha256` in `.stackkit/access.json` on the server, not with the value printed at the first installation.
- Fixed: the owner of a home that runs on one Cloud server can get a new recovery code. `stackkit break-glass code` and `break-glass setup --rotate` wait for the owner's passkey in the Homelab Hub, but the Hub showed that approval on the home network only, which such a home does not have. After a restore, or once the code was used, no valid code was left and no way to a new one. The Hub now shows the approval there on every connected device of the owner, in seven languages. A device that came back with the passkey alone waits 24 hours first. A home with its own network stays as it was.
- Changed: on a Modern Homelab, which is not released yet, an application that needs a secret no longer goes on the Cloud server, because that server holds no secrets. Forgejo now runs at home there; DokuWiki can still run on the Cloud server. A setup that names Forgejo on the Cloud site is refused when it is written or generated, with the reason and that it can run at home, instead of failing at the Cloud server's Apply. The standalone Cloud Kit and Basement Kit keep Forgejo as before.
- Fixed: the link between the two servers of a Modern Homelab (not released yet) now holds on real servers. A renewed lease no longer restarts the relay, so connections through the link stay open; a relay started by an earlier release is restarted once. On the Cloud server Apply opens the link's UDP port 51820 in ufw or firewalld and `stackkit federation link remove` closes it again, also when ufw was switched off meanwhile; a rule the owner made for that port is left alone. The relay's port is opened for the joined core's network in the same way. When another network of the home server already uses the link's addresses, the home server takes the next free /30 itself. A VPN that sets a split default route is accepted; one that takes the link's traffic by a routing rule (a Tailscale exit node, for example) stops Apply with `link_vpn_policy_routing`. A link step that finds another StackKits step still holding the link ends with `link_lock_busy` and can be repeated. Basement Kit and Cloud Kit are unchanged.
- Fixed: a Cloud Kit whose service answers on several names (`routes.<id>.addresses`) generates. The public-edge contract refused the list, first as an unknown field and then as a management address, so `stackkit generate` stopped. The Hub now answers on every listed name behind the same Access Gate, and `stackkit apply` proves the certificate of each name. Pocket ID and TinyAuth keep one name; a node or management address is still refused.
- Added: a Home Assistant that StackKits installs brings the kombify integration and offers to connect it. On a home node it also finds devices on the home network through a small helper that only listens, while Home Assistant stays on its private bridge; `lan-discovery=false` turns it off.
- Fixed: `stackkit drift detect` judges the host of a Cloud Kit server that keeps its setup under another file name than `stack-spec.yaml`, as Homelab does for managed servers. The host check did not know which kit runs there, reported the SSH port as unknown and with it the whole drift state, so `stackkit drift reconcile` always ended with "did not converge". It now falls back to the kit the last completed Apply recorded.
- Fixed: an application on the Cloud server of a Modern Homelab, which is not released yet, can be removed again. The Cloud server holds no Owner key and refused every removal. Home now signs the removal of exactly that application, server and plan (`stackkit fleet authorize-member-removal`), and the Cloud server removes it with that approval (`stackkit remove --workload <ref> --home-authorization <file>`), keeping or deleting its data as approved. On both servers of a Modern Homelab a removal now also runs when the server's inventory names its execution channels: it refused the application's own channel and the shared runtime files of the other server.
- Added: the apps of a home that runs on one Cloud server open in a browser. The home now has its own Homelab Hub at `https://base.<home>/device/`. The owner connects the first phone or computer there with one passkey sign-in, without a terminal; every further device is confirmed on a connected one. Until now such a home had no Hub and no way to connect a first device, so an app like Vaultwarden answered every browser with a refusal. A home that already runs gets this with `stackkit upgrade`, without a new set-up and with the passkeys it has.
- Added: an owner of such a home who lost every device connects a new one with the passkey after 24 hours. Every device of the owner is told and can decline it in that time.
- Fixed: the owner of a home can create the account of the password vault. Vaultwarden accepts only an invited address, and `stackkit apply` sent the owner's invitation only when a mail server was configured. It now sends it always: open the vault from the Hub, choose "Create account", enter the owner email and set a master password. A mail server is needed only for Vaultwarden's own single sign-on. A home that already runs gets this with its next Apply.
- Fixed: `stackkit backup run` starts the applications again that an earlier backup left stopped when it was cut off by a power cut or a killed process. The home's own timer does this within minutes after a restart. Until now the next backup saw them as not running, succeeded without them and left them stopped. The cut-off backup gets no snapshot anchor and never counts as a backup. When it is continued instead, it takes over a finished copy only if every application stood still for the whole of it; anything else the interruption left in the repository is removed and copied again, so a home whose scheduled backup was cut off between two volumes gets backups again. One application that does not start no longer keeps the others stopped.
- Fixed: a power cut during a backup no longer costs the backups of the server. Kopia does not flush its files to the disk, so after a hard power cut its last files could be empty or gone; the whole local backup repository was then unreadable, older backups included, and every later backup failed. StackKits now flushes the repository before a backup counts, and checks it once after every start of the server: what got lost is taken out, and the next backup reads every file again and stores it anew.
- Changed: a browser that may not open an address of the homelab sees a page with the next step and a way to the Hub, in seven languages, instead of a JSON text. Programs keep the JSON answer.
- Fixed: the Hub continues to the app a person came for once the device is connected, works on a phone or computer whose clock is wrong, and offers to start over when the homelab no longer accepts the device.
- Security: a new passkey needs a confirmation with a passkey the account already has, or a one-time link of this homelab. Before, a signed-in browser session was enough: for a member at any time, for the owner within 15 minutes of the last passkey use, so whoever stole the session could add a passkey of their own and keep the access. The sign-in page asks for the passkey by itself. The first passkey of a new home and of a new member, and the return of an owner who lost every device, work as before with their link. Applies to Basement Kit and Cloud Kit; a home that already runs gets it with its next Apply.
- Fixed: a homelab set up by an older release can always be backed up. Status, the daily backup, `stackkit backup run`, `configure`, `ensure` and the staged restore stopped with `invalid_stackspec` as soon as the installed release no longer accepted a field of the stored StackSpec. They now read the last Apply the owner signed, which the server keeps with every file it installed. When a later Apply did not finish, the backup covers the last finished one and says so (`backup_apply_unfinished`). `backup run` also sets up a missing repository and timer first. If neither the StackSpec nor that Apply can be read, the backup says so with `backup_retained_apply_unusable` and names the field to correct. Putting restored data back into the running apps (`backup restore activate`) still needs a StackSpec the release accepts.
- Changed: a refused StackSpec names the fields the release does not accept, for example `access.cloud-public-admin.exposure`, never their values.
- Fixed: `stackkit upgrade` no longer stops after 15 minutes on a home with much data or a slow line. One limit covered the verified copy of the data, the image downloads and the start of every application together. Each step now has its own limit, and all new images are downloaded while the applications still run.
- Fixed: an interrupted `stackkit upgrade` is finished by running the same command again. Until now it needed a recovery command with an operation ID, or left the applications stopped after an interruption during the data snapshot, and an interruption while the previous release was being restored had no way out at all.
- Fixed: `stackkit apply` and `stackkit upgrade` no longer fail when the first start of an app takes longer than its own health check allows, as Open WebUI does on a slow server. They wait up to 10 minutes for it.
- Changed: `stackkit upgrade` stops before it interrupts anything when the new images do not fit on the disk, and removes what it had downloaded.
- Fixed: `stackkit service start` and `stop` work with the command of a new release while the home still runs the previous one, for homes from v0.66.0 on. The upgrade refuses to run while the owner keeps a service stopped, and the new command could not start it.
- Fixed: the Home server of a Modern Homelab, which is not released yet, now backs itself up like a Basement Kit. Apply sets up the local backup and its schedule, and `stackkit backup run`, `status` and a staged `backup restore` work there, also when an application runs on the Cloud server; before, every backup command was refused, and the backup container also tried to mount the Cloud application's data. The Cloud server is not backed up yet: Apply warns, `stackkit backup` refuses and `stackkit verify` lists `local-backup: not-backed-up`, each with `modern_cloud_backup_not_available`. Home's backup covers Home only. Verify now lists `local-backup` on both servers. Activating a staged restore is refused on a Modern Homelab with `modern_restore_activation_unsupported`, and the other commands that change a running Home server, such as `stackkit service` or a use-case upgrade, with `modern_lifecycle_unsupported`. Basement Kit and Cloud Kit do not change.
- Added: an off-site store can be attached to a running server. `stackkit backup target import` with a `copyPolicy` keeps the store and how long copies stay there apart from the setup and from the local backup, on Basement Kit and Cloud Kit. Every `stackkit backup run` then copies the finished local backup there without stopping an application, and `stackkit backup target copy` does it on demand. A missing or failing store never stops a setup, a change or the local backup.
- Added: the Cloud server of a Modern Homelab, which is not released yet, signs people in with the passkeys of their home. `stackkit identity join request --member` and `install --member` run there; the owner approves the request at home with a passkey. The server reads who may sign in only through the link between the two servers. If home does not answer for 90 seconds, no new session opens there; if home removes the server, the same happens. `stackkit apply` now finishes on both servers, before and after that approval, and `stackkit verify` and `identity join status` name what is missing, for example `member_identity_stale`, `member_identity_refused` or `member_identity_clock`. An application placed on the Cloud server now installs there and proves its public certificate.
- Security: a server that joined another server's home admits nobody by a trust that was removed or has expired within 10 seconds, also to pages that are already open. The running server kept the last trust until those sessions ended, up to an hour. After its clock was set back it also no longer opens sessions on an outdated state.
- Fixed: `stackkit verify` and `stackkit apply` work directly after an upgrade. The new release measured a fact the old one had never recorded (KVM and TUN support of the host) and refused the plan the upgrade had just applied with `binding_mismatch` until `stackkit generate` ran once.
- Fixed: `stackkit verify` works directly after an upgrade that kept its own copy of the OpenTofu providers. It refused the homelab ("not bound to the packaged offline provider closure") until the next Apply, although the copy is the very same provider set.
- Fixed: `stackkit upgrade` fetches the new release before it stops the apps for the data snapshot. A slow or broken download used to end the upgrade after every app had already been stopped once.
- Fixed: a homelab can be upgraded with the `stackkit` command of the new release. It compared the installed apps with its own newer rendering and refused the data snapshot ("standalone Compose runtime differs from the authorized workload"). This is the way for servers on a slow line, whose old command gives the 210 MB download only 30 seconds.
- Fixed: `stackkit upgrade` carries the automatic local backup forward when it runs with the new release's command. It called a program file the installed release does not contain, while still holding the lock the backup needs, and ended with a warning, so the server took no snapshots until the next Apply.
- Changed: `stackkit upgrade` says at its end that the server's own `stackkit` command is still the previous release and names the commands that update it and carry the backup forward. The old command refuses the upgraded homelab.
- Fixed: a Cloud Kit server with an off-site backup target finishes `stackkit apply` again. The check of the target asked for one snapshot of all data at once, which the backup engine refuses because it keeps one snapshot per volume, so Apply ended with "Cloud offsite snapshot did not complete". The check now backs up and restores the volumes of the Core itself; `stackkit backup run` copies the data of all applications as before. Repeating the same Apply no longer stops at its own proof file.
- Fixed: the host inventory recognizes systemd's `google` virtualization label as KVM, so a kit generates on a Google Compute Engine server. Until now it stopped with `host_virtualization_unrecognized`.
- Fixed: a Cloud Kit with flat kombify.me names (`<name>-<service>.kombify.me`) generates again. Since v0.67.5 its sign-in routes carry the marker `lanSignIn`, which the strict reader of the public-edge contract did not know, so `stackkit generate` stopped with `unknown field "lanSignIn"`. A Cloud Kit on its own domain or in its own kombify.me zone was not affected.

- Added: the inter-site link of a Modern Homelab now carries its one service. Apply installs a small relay with the link on both nodes (`stackkit-federation-dataplane.service`, an account without login or capabilities): the Cloud server's core reaches it on Docker's bridge gateway, port 18087, no other container does, and Home hands the connection to a new listener that serves only the signed sign-in state and only listens on Home's loopback. `stackkit verify` proves this path end to end and names what is broken, for example `link_dataplane_down`, `link_joined_state_unavailable` or `link_relay_unanswered`. The Cloud server does not read the state yet; that is a later step. After a restart of either node the link, its guard and the relay come back by themselves while the lease lasts; an ended lease, a stopped or a removed link does not. That waits until the host's clock is synchronized; `stackkit federation link lease install` with a new lease, or Apply, also brings the link back. The core container of a Modern Homelab's Home node is recreated once. Basement Kit and Cloud Kit services do not change.
- Fixed: on a Modern Homelab (not released yet) `stackkit apply` now installs the Home core after a plain `init`, can be repeated on the Cloud server, and finishes there while no application is public; `stackkit federation link lease install` no longer refuses a renewal as long as the lease before it.
- Changed: the StackKits Home firewall and `stackkit host security verify` no longer treat a service that listens on 127.0.0.1 only as open to the home network. The next firewall repair on a home server stops admitting ports 1411, 4000, 8082 and 9000 (8000 with Coolify) from the home network, where nothing answered on them; a process that does listen on one of them there is now reported. Ports 53, 80, 443 and 9443 stay open to the home network as before.
- Fixed: Immich can be moved to another server. `stackkit backup transfer-export` stopped with "effective source policy verification failed", because the photo library is not part of the regular local backup and had no policy in the backup repository, and the receiving server refused Immich's cache volume. A move that stopped at its safety snapshot can also be repeated when the application has a container without storage.

- Security: a sign-in on the home network ends at the latest after one hour. Every use renewed it without a limit, so a removed person whose browser stayed open kept reaching the applications. A current person is signed in again through Pocket ID.

- Added: an application that signs people in itself, such as Immich, Vaultwarden or Jellyfin, runs on a server that joined another server's home and is opened there with the same passkey and account. `stackkit identity join app request`, `register` and `bind` register it at the server that runs the home's sign-in; the owner approves it once with a passkey. Removing the application or the server deletes its sign-in there.

- Changed: `stackkit identity join remove` also deletes the sign-in clients of the removed server and fails until that is confirmed. Before, they stayed registered.

- Fixed: `stackkit apply` of a Modern Homelab, which is not released yet, now runs the control agent, private remote access and publication step on the server they belong to instead of handing them to Homelab, which refused them. The Cloud server's control agent records its outbound-only policy under its Home-certified key, and `stackkit federation control withdraw` removes it again, also when the receiver record cannot be read. `stackkit verify` accepts the control agent only when its record matches the plan this server applied. A publication is refused because the first Beta publishes no Home service on the Cloud. Apply now stops only at the sign-in steps, with `waiting-for-home-confirmation` on a Cloud server not yet confirmed at Home. `stackkit verify` lists these steps per server.
- Security: the firewall of a Cloud Kit server returns after a restart. Apply loaded it into the running system only, so after a restart the server had no StackKits firewall until the next `stackkit apply`. Apply now also installs `stackkit-cloud-firewall.service`, which loads the same rules and the openings of the published sites before the network and Docker start, and fails if that unit is not in place. Existing servers get it with their next `stackkit apply` or upgrade.
- Fixed: `stackkit apply` of a Modern Homelab, which is not released yet, no longer stops on the Home server at the federation backup ("has no governed host"). Each server applies and verifies only its own part and names the other server for the rest. The federation policy, backup and observability checks run on both servers and are listed by `stackkit verify`; backup refuses copies to the other site and reports nothing as protected, and observability records the declared flows without claiming monitoring. Later steps of the Apply are still missing.
- Fixed: a second server that joined a home is verified, backed up and can receive a moved application. `stackkit verify` always failed there, the automatic local backup was never configured and `stackkit backup transfer-import` was refused, because all three looked for an owner record that only the first server has.

- Fixed: `stackkit backup transfer-abort` releases a move whose first Apply on the receiving server failed before the application started. Before, the abort was refused and the application stayed stopped on both servers.

- Changed: an application that signs people in itself, such as Vaultwarden, Immich or Jellyfin, is refused on a server that joined another server's home as soon as the move is prepared or Apply starts. Before, the source was stopped first and Apply failed after two minutes without naming the reason.

- Fixed: a second server joins a home on `lab.home`. Its Apply checked its certificates against its own root instead of the first server's and always failed with `pki_leaf_unavailable`.

- Fixed: `stackkit apply` can be repeated after an Apply that failed late. Once the evidence of the first attempt had expired, every retry was refused with "recovery authority expired before execution".

- Fixed: a new device can be enrolled after a second `stackkit generate` and `stackkit apply` that change nothing in the core. The running server lost sight of the enrollment policy when generate replaced the plan's directory and answered every enrollment with 503.

- Fixed: a homelab installed with v0.65.4 or older comes up again after an upgrade to Pocket ID 3. Pocket ID's own upgrade refused the schema version our 2.16.0 build had recorded, so the sign-in service never started. Apply now records the matching upstream version in the drained database first; people, passkeys and subjects stay the same.

- Fixed: an upgrade that ended in recovery and was then recovered no longer blocks every later `stackkit apply`.

- Fixed: a home on a kombifyid.com sign-in origin uses that origin everywhere: the server's own sign-in client, the join bundle of a further server and `stackkit break-glass restore`, which had refused a valid recovery set of such a home.

- Fixed: a home without remote reach publishes service names on the owner's own domains in the local DNS, and a changed address gets its certificate at once. The router had asked the certificate authority before the local DNS knew the new name.

- Fixed: a newly invited person reaches a service with their first enrolled device within seconds instead of up to a minute.

- Changed: `stackkit break-glass restore` revives no right that was withdrawn after the recovery set was written. It ends every restored device and suspends every person except the Owner; the Owner lets a person back in with `stackkit user activate`, with the same passkey. `--nothing-removed-since` keeps devices and people when nothing was withdrawn. The command also checks that Docker runs before it changes anything.

- Fixed: `stackkit apply` works after an Apply that failed and a corrected definition. The progress record of the failed Apply had refused every plan but its own.

- Added: every server backs itself up without any plan, account or manual step. Each converged Apply and each upgrade configures the local backup, starts its daily schedule and takes the first snapshot within minutes; before, this needed three commands, and every update paused the schedule until the owner approved it again. `stackkit backup ensure` repeats a failed setup. A schedule the owner stopped stays stopped, and `stackkit status` names every state in which a server is not backed up.
- Added: `stackkit drive` uses a connected drive. `drive list` shows the drives, `drive use` keeps a second, encrypted copy of the backup on one and updates it after every backup run, or mounts it for media, where applications wait for it at start and see it again when it is plugged in later; only an empty drive is formatted, and only with `--erase`. `drive restore` reads the backup back from the drive with the owner's recovery key, without the original server.
- Added: photos are part of every backup. After each backup run every photo library is copied while its application keeps running: to the backup drive when one is in use, otherwise to the server's own disk while it has room; without room, `stackkit status` says how much is missing and asks for a drive. Before, only the photo database was backed up unless the owner had chosen media coverage. `stackkit backup photos status|copy|restore` shows, updates and reads back the copy, and `stackkit drive restore` returns the photos too.
- Fixed: the operations for the photo copy (`stackkit backup photos status|copy|restore`) work for AI agents and other callers that ask for JSON. The commands had refused the `--json` flag these callers pass.
- Removed: the code of StackKits 0.6 that no current build could run. The commands `stackkit app add`, `addon add`, `addon remove`, `cluster join-token`, `backup list`, `backup verify`, `backup migrate-from-restic` and `backup enroll`, which only refused, are gone, and so are the 0.6-only flags of `init`, `prepare` and `verify`. `stackkit-server` no longer answers the endpoints that always returned 501: `/api/v1/verify`, `/api/v1/doctor`, `/api/v1/plan`, `/api/v1/setup/*`, `/api/v1/registry/*` and `/stackkit/files/session`. The hand-written OpenTofu templates of the kits, the Restic importer and the version 1 schemas (`#StackBase`, `#FoundationStackKit`) are removed. Commands that work on a current homelab do not change; a 0.6 definition is still recognised and answered with the way to migrate it.
- Removed: the core that also ran Coolify 4.1.2 (use-case alternatives `basement-core=standalone` and `cloud-core=standalone`, modules `stackkits-basement-core-runtime` and `stackkits-cloud-core-runtime`, image profile `basement-core-compose`). The default core of Basement Kit and Cloud Kit does not change, and Coolify stays available through the Marketplace use case. A StackSpec that names a removed module or alternative is refused by `stackkit generate`. On a homelab that still runs that core, commands that change it stop with `retired_platform_present` before anything changes; back it up with the StackKits version that installed it and restore into a new workspace (docs/runbooks/paas-to-opentofu-restore-cutover.md) (ADR-0054).
- Fixed: Activepieces, the alternative to n8n in `automation-workflows`, can be applied. `stackkit apply` refused its own bundle with `custody files and restore activation variables are admitted only for a governed component`.
- Fixed: a Cloud Kit homelab installs again. Since 2026-11-10 every Cloud Kit `stackkit apply`, on Compose and on OpenTofu, waited five minutes and then failed with `Cloud core readiness did not complete` although its router was running: the router check looked for the Home router's container, which a Cloud node does not have. It now reads the Cloud router at the node's own loopback address. The same check on the Cloud server of a Modern Homelab is repaired with it.
- Fixed: a first Cloud Kit `stackkit apply` that stops after Pocket ID started, for example because the server restarted, continues when it is run again. Before, every further Apply was refused with `PocketID existing provider requires its owner installation binding`.
- Fixed: `stackkit backup restore` completes on a Cloud Kit homelab installed with this release. The restored Pocket ID was refused as `restored runtime differs from the signed activation authority`, because the owner record did not name its container. Homelabs installed earlier keep their owner record unchanged.
- Changed: `stackkit init cloud-kit` now writes the `opentofu` execution target by default, as Basement Kit does. The rendered services do not change. A homelab whose spec already names a target keeps it. Modern Homelab still defaults to `compose`.

- Changed: a Modern Homelab node is now applied and verified in two separate steps. Apply configures the node's half of the inter-site link, reports it as `configured` and no longer waits for the other site, so Home and the Cloud server can apply in either order. `stackkit verify` now covers the Home node and the Cloud server: it checks the node's core and applications, its own end of the link (key, address, interface, listen port, firewall and lease, again after the wait), a recent WireGuard handshake (`link_handshake_timeout`) and then the relay path. A Cloud server that was not yet confirmed at Home shows its sign-in as `waiting-for-home-confirmation`; `joined` needs a trust signed by its own Home for this server.
- Known limit: the Cloud server of a Modern Homelab cannot be applied or verified with the generation targets `opentofu` and `terramate` yet. Both now stop with `member_opentofu_custody_missing` before anything on the server changes, because OpenTofu state and its receipts need the owner's key, which that server never holds. The `compose` target, which `stackkit init modern-homelab` selects, is not affected by this limit.
- Fixed: Apply of a Modern Homelab refused the inter-site link on every node because its health check was looked up under a wrong name, and a Home that also runs steps on its Cloud server could not write the result of its Apply or Verify.

- Removed: Komodo, Dokploy and Runtipi as places to run applications (ADR-0054). Applications run as standalone Compose, or on Coolify through the Marketplace. A StackSpec that names one of the three is refused, `stackkit service manager` and its Komodo handover are gone, and the release no longer ships the `sebastianfs82/komodo` and `vanillauys/dokploy` OpenTofu providers. If a homelab still uses one of them, back it up with the installed StackKits version before updating and restore into a new workspace: `docs/runbooks/paas-to-opentofu-restore-cutover.md`.

- Fixed: a server with the StackKits firewall starts again after a reboot. The firewall unit waited for a boot stage that itself waits for the network the unit has to precede; Ubuntu 26.04 with a cloud network source never finished booting and 24.04 left services out of the boot. The unit now loads right after the local file systems, and the next `stackkit apply` updates it on existing servers.

- Fixed: the Home Hub no longer answers 404 on every route after a Basement Kit install that a normal account ran with sudo. Apply now gives the core's custody to the account that owns the workspace before the identity signer and `stackkit-server` start, and again when it completes; until now both started as root and could read none of it once the installer gave the workspace back. The public Authority record keeps that account when a later root command rewrites it. An affected install recovers when the installer runs again with the new version; updating the CLI alone does not repair it. The port check now recognises the core's own server when it was started as root, which it refused as a foreign process before. The installer's last step, `verify`, now runs with the same account and environment as `generate` and `apply`, so it no longer reports `binding_mismatch` after a successful Apply.
- Fixed: remote access keeps working after a restart when a normal account installed with sudo. The installer gave every workspace file to that account, including the tunnel token only the connector may read, so the connector could not start again. It now gives back only the files root created. An affected install with a kombify.me address recovers when the installer runs again, or with `sudo stackkit reach enable --kombify-me`.

- Added: recovery setup without a terminal. `stackkit break-glass setup --seal-to <public-key> --attempt-id <id>` returns the recovery key and code only encrypted to the Owner's browser, and may be repeated with a new attempt ID until the Owner confirmed. `stackkit break-glass acknowledge` records that both are stored offline; a sealed setup needs the confirmation from its opened envelope, read from a file or standard input.
- Fixed: an interrupted or slow recovery set no longer leaves Pocket ID and step-ca paused. The pause ends after 45 seconds at most. `stackkit break-glass resume` unpauses what a killed command left behind, and so does the next recovery command. A failed setup keeps the previous recovery set and its state, and a recovery change no longer reports a failure when only its notices to the Owner devices could not be written: they follow on their own.
- Changed: a new recovery counts as ready only after its recovery set was read back and opened with the new key and the Owner confirmed the offline custody. A recovery set up earlier stays ready and can be confirmed later. `stackkit user owner status --json` reports `recovery` with the next action, the confirmation, the verification and whether the bound backup target holds a copy. An older StackKits version cannot read the recovery state this one writes, so do not go back after a new setup.

- Added: on an Owner's device the Homelab Hub lists for every service address whether it opens at home and away, with the last request the Access Gate let through that way, and whether the VPN add-on is on. A way that is allowed but unused says since when no request came in. The record holds no person or address, is kept in memory only and starts again when `stackkit-server` restarts. An app is offered for direct opening at home only when the Gate would let it through there.

- Fixed: the signed application update feed is published once a day again. Its workflow had been removed on 2026-12-21, and servers reject a feed older than 48 hours, so they would have stopped offering application updates and security notices on 2026-12-23. The run no longer opens update pull requests for overdue candidates.

- Added: `stackkit user owner status --json` reports `remoteReach` on a home server: `off` (home use only, complete without Internet), `connected`, `disconnected` or `unknown`. It is the connector's own tunnel state; what cannot be read is `unknown`, never a guess.

- Fixed: `stackkit drift detect` now reports a standalone Compose application whose container is missing, runs a different image, has stopped or turned unhealthy, or lost its route as drift (`hasDrift: true`, `standalone-compose-*` code), and a Standard `stackkit drift reconcile --owner-approve` proceeds to its checkpointed re-apply. Before, these failed the command as an error. A failed or unreadable Docker Compose status now fails with `runtime-status-unavailable` and is never treated as drift, so reconcile keeps the current deployment.

- Fixed local certificate issuance during Basement and Basement Lite startup. The LAN router now waits for the local DNS resolver and a trusted HTTPS response from the certificate authority before requesting certificates for the Hub and sign-in services.

- Fixed: the LiteLLM model router add-on moves from v1.112.2 to v1.114.1 (digest-pinned), which carries the fixes for the 20 BerriAI/litellm advisories published 2026-12-16 (fixed in 1.114.0, including GHSA-f67f-9557-458c, GHSA-jf5m-38r6-hv7v, GHSA-xxg4-3v2c-w2vc, GHSA-3j2q-w3f4-h3qp and GHSA-qrcj-4j5h-p4h3) plus the v1.114.1 startup and MCP/guardrail hardening fixes. Existing installations pick it up with the next application update.

- Added: a Modern Homelab seeds the joined Cloud core on its Cloud server (alternative `joined` of `cloud-core`, module `stackkits-cloud-core-joined-runtime`), rendered for Compose, OpenTofu and Terramate: Traefik on ports 80 and 443 with ACME HTTP-01, the socket proxy and `stackkit-server` with the remote Access Gate. It runs no Pocket ID, TinyAuth, hub, MCP router, PaaS or Kopia and serves no route of its own; a Cloud-placed Forgejo or DokuWiki route binds to it and is reached only through the remote gate, which refuses every request until the member identity join. Only human or human+device user routes can bind to it; an anonymous, workload, agent, sign-in or remote-opted-in administration route on the Cloud site is refused at render time. The Cloud Kit cannot select it and a Modern Homelab cannot select a standalone Cloud core. Applying it on the member host follows in the next slice; founding a Modern Homelab stays behind `modern_homelab_founding`.
- Changed: at its next update a Cloud Kit homelab gets a new catalog hash, authority fingerprint and plan hash, because the `cloud-core` workload and the `stackkits-cloud-core` provider list the new module. Its Compose, OpenTofu and Terramate artifacts stay byte-identical, so no container is recreated. Basement Kit plans and artifacts do not change.

- Changed: every writer on a node now holds one node action lease. `stackkit` commands that change the deployment (including `apply --no-recreate` and `adopt compose`), the `host-exec` job consumer and the `watchdog` repairs no longer run at the same time. A command waits up to 30 seconds for a running watchdog or host job and otherwise stops with `output_transaction_busy` naming the holder; queued host jobs stay queued and the watchdog only observes while another writer holds the lease.

- Fixed: `stackkit watchdog` no longer starts containers that were stopped on purpose. It leaves alone the source or target of an application move (also after `transfer-finish` retired it with its data), an application stopped with `stackkit app own --action stop`, a service stopped with `stackkit service stop`, and init containers that finished their work. Before, it started them within five minutes, so a moved application could run on both nodes, and each finished init container ended in a false circuit-breaker incident. Restarts now also wait for a running backup, stop, upgrade or restore; a refused cycle reports `lifecycle_not_settled` and the next one tries again.

- Fixed: a Cloud Kit homelab can connect a Home Assistant it does not run itself. `stackkit generate` and `apply` failed for the Smart Home alternatives `home-assistant-existing`, `home-assistant-haos` and `home-assistant-imported` with `cannot reference optional field: sourceRef`, although `stackkit init cloud-kit` accepted them. Basement Kit was not affected.

- Added: Forgejo and DokuWiki can run on the Cloud site of a Modern Homelab. `stackkit init modern-homelab` takes `--workload-site <workload>=<site>` and `--cloud-data <workload>`; a Cloud-placed application gets a public route behind the Access Gate with an enrolled device, and its data is kept on the Cloud only with that consent. Every other application stays at home, and the compiler refuses any spec that puts an application's data on the Cloud site without the consent binding. The use-case catalog marks the two modules `cloudEligible`.
- Changed: a Basement Kit or Cloud Kit homelab that runs Forgejo or DokuWiki recreates that one container once at its next update; its data volumes are kept and nothing else changes. A Basement Kit owner who enables public publishing can now also publish DokuWiki, behind the Access Gate, as for Forgejo.

- Changed: Modern Homelab can be created without publishing a Home application through the Cloud edge. Its initial spec and `default-spec.yaml` carry no publication, no publication flow and no public access policy, and `service-publication` is now an optional capability. The compiler enables it when `bridge.publications` is not empty, so a spec with publications resolves to the same plan as before. It refuses a spec that disables the capability while publishing, or enables it without a publication.

- Added: `stackkit monitoring reconcile --json` (Advanced operations catalog `monitoring.reconcile`) registers each stacked own application whose owner chose the monitoring integration with the node's running Uptime Kuma and removes the monitor of every other one, touching only monitors it created; it takes no target or URL input.

- Added: `stackkit federation link import` opens a signed `federation-fabric-import` host delivery into a Modern Homelab node's inter-site link custody and checks it fully before writing anything. On apply the link owner creates or reconciles the WireGuard interface from that custody, cleans up an interface it could not configure, refuses tunnel addresses an existing route covers, and the Cloud host firewall admits the link port.

- Added: `stackkit app own --from-container` (Stack it) and post-adoption `app own --action update` support explicit opt-in `--enable-security-observability` and `--enable-monitoring-integration` flags (default false), preserve upstream `sourceImage` references in adoption/custody state, declare `own-application.remove` in the Advanced operations catalog, and expose `--from-container` Stack it flags on the standalone MCP `stackkit_own_application` tool.

- Files now offers Nextcloud with Euro-Office for collaborative editing and a separate choice of Paperless-ngx or Papra for archiving. The kit-specific application list shows which private services need a different route before setup.

- Basement Kit can select Pi-hole for DNS filtering. Basement Kit and Modern Homelab can select DokuWiki for personal documentation. AdGuard Home and kombify Wiki remain the defaults.

- Added: Owner setup provides a pinned Companion link and checks current device readiness.

- Fixed: Household invitations report the confirmed replacement apps. Household management excludes owner and admin identities before changing grants, enrollment or withdrawing access.

- StackKits now lists platform services from the embedded catalog and accepts explicit choices during native initialization. Tunnel and VPN activation stays separate.

- Added: public `automation-workflows` workload with self-hosted **n8n** `3.6.4` + PostgreSQL 18 (owner-hardware default, Sustainable Use License / `managed_app_fit: false`) and **Activepieces** `0.95.0` Community Edition + PostgreSQL 18 + Valkey 9 (MIT-core alternative, `AP_EDITION=ce`, `SANDBOX_CODE_ONLY`, deterministic 32-hex custody `AP_ENCRYPTION_KEY`) across `basement-kit`, `modern-homelab` and `cloud-kit`, with private native-auth HTTPS routes, telemetry disabled, custody-backed secrets, Kopia backup/restore coverage, OpenTofu/Terramate stacks, `#AppModuleV3` parity and live container backup/restore verification.
- Fixed: completed `automation-notifications` (`ntfy-live`) with its `modules/ntfy-live` `#AppModuleV3` module and upstream Watch coordinates, Modern Homelab kit availability, corrected public `GuideURL` (`use-cases/automation-live/agent/ntfy-live/SKILL.md`), operator verification/rollback guidance and reconciled Automation product documentation.

- An approved isolated application drill now records owner-signed photo volume and sample readbacks after cleanup. Backup status checks the retained copy and keeps older results historical.

- Added: `stackkit binary-capabilities` now declares when restarts of adopted applications respect explicit stops and the current container state.

- Added a read-only home network lookup in the paired Home Assistant registry. Device suggestions omit network addresses and leave adoption state untouched.

- Fixed: adopted applications now stay stopped until an explicit start. Both restart commands honor a signed stop and check the container's actual power state. Cloudreve and Vaultwarden adoption can run their existing read-only data checks.
- Fixed: the application catalog now includes the Homarr release feed. The generator can check only missing release sources while keeping earlier observations and their dates intact. Offline checks still reject any missing observation.
- Fixed: the CLI reference and website explain how to check an interrupted application upgrade before choosing rollback. The troubleshooting guide reflects the current saved-plan diagnostics. Wiki and installation documentation checks now handle Windows paths consistently.

- Added the personal album read for enrolled, local Immich installations. The Photos pack 0.3.0 explains the bounded album summary, the existing owner sign-in and the separate approval for creating an album.

- Added: `stackkit binary-capabilities` now declares when managed service restarts respect a recorded owner stop. Homelab can check the authenticated executable before attempting automatic recovery.

- Fixed: a delayed managed-service restart or pilot log cleanup can no longer bring back a service the owner stopped. The node checks signed intent before it calls the runtime.

- Apply now defers before host preparation when its plan includes an owner-stopped service. Release upgrades check signed stops before checkpoint creation and recovery checks them before replaying Apply.

- Added: the node hands its active Home Assistant connector credential to kombify-connect, the kombify host connector on the same node, in `/var/lib/stackkit/handover/kombify-connect/home-assistant.json` (`stackkit.home-assistant-connector-handover/v1`, file 0600 in a 0700 directory, Linux only). It is written when the first credential is active, replaced after every rotation before the retired token is deleted, written again whenever the credential is ensured or opened (`setup connector --verify-only`, the home graph commands), and removed by `revoke` while it holds that connector's credential. Nothing leaves the node and no receipt, result, log or command carries the token; a node that cannot write the file keeps custody and receipts unchanged. The owner no longer writes kombify-connect's Home Assistant file by hand for a Home Assistant StackKits runs (docs/HOME_ASSISTANT_SSO.md "Handover to kombify-connect on the same node").

- Added: `presentation.embed` (`allowed` or `blocked`, absent means blocked) on `#ApplicationPresentation` says whether kombify dashboards may show an application in a window. The registry projects it into `applications[].embed`, and the standalone Compose route of an allowed application answers `Content-Security-Policy: frame-ancestors 'self' https://kombify.io https://*.kombify.io` without `X-Frame-Options`; every other route keeps its headers. No application is allowed yet: the Access Gate's browser session cookie is `SameSite=Lax` and the kit configures no cross-site cookie mode for TinyAuth, so a gated application cannot sign in inside a frame on kombify.io.
- Added: official client and vendor facts for the Photos, Media and Home apps: Immich and Jellyfin on F-Droid, Jellyfin desktop clients for macOS and Linux, the Audiobookshelf Android APK releases, the Home Assistant minimal app on F-Droid, Bitwarden desktop for macOS and Linux (Vaultwarden), the Paperless-ngx project website, and where to support Navidrome, Audiobookshelf and Home Assistant.

- Fixed: stored plans with a compatible schema remain readable and executable across compiler releases. Release provenance no longer forces regeneration; semantic authority, original plan hashes and Owner approvals remain verified.

- Managed application updates now pause before stopping an app when Guard cannot use its state directory to publish the verified Apply result. Repair the Guard installation and repeat the inspection.

- Managed updates now check the local Core server, and on a node hosting the Marketplace Coolify the same binary its cookie scrubber stages, before stopping the app and before restoring its data. A missing server, a different program or a build for the wrong platform keeps recovery on hold with `release_package_incomplete`.

- An interrupted automatic update can recover from a confirmed, stopped target failure without replaying completed work. If the signed owner intent or the recorded progress changed, recovery stays on hold.

- StackKits now checks the healthy running image before and after an automatic application update. It verifies the previous platform image before completing a rollback and keeps the checkpoint when it cannot verify the result. A failed target Apply can now release its own resume checkpoint during recovery while preserving a signed copy.

- Added `stackkit use-cases inspect-update` to check a managed application's running image, health and owner intent before proposing an update. This read makes no changes and grants no permission to update.

- Added a read-only check for the installed image and health after a managed application update loses its reply. The original signed capability digest identifies the operation.

- Added support for `application-release.update.automatic` on managed nodes. The CLI admits a tested, in-track update only when Homelab signs the deadline and the installed platform manifest digest. This adds node support only. Scheduling stays off until Homelab qualifies the release and the owner opts in.

- Added: the Photos use-case pack `0.2.0` declares the seven first-step and Google Photos import operations of kombify-connect: `photos.steps`, `photos.import.plan` and `photos.import.status` (read) and `photos.import.start`, `photos.import.pause`, `photos.import.resume` and `photos.import.cancel` (`external_write`), all for `immich`, with the parameter schemas whose digests the Gateway's catalogue rows expect. Until a release declares them the Gateway refuses each call (`pack_version_mismatch`).
- Added: the release archives and the Debian package carry immich-go v0.32.0 (AGPL-3.0, unmodified upstream executable, run as its own process and never linked), pinned by version and archive SHA-256 in `scripts/release/fetch-immich-go.sh`, with its license in `licenses/immich-go/LICENSE` and a THIRD-PARTY-NOTICES entry. `install.sh` and the package place it at `lib/stackkit/immich-go` beside the CLI (`/usr/local/lib/stackkit/immich-go` by default), the path kombify-connect takes as `apps.photos.importer`. The release archive check requires and runs it.

- Added: use cases can carry `templates` and `firstSteps` in the release use-case catalog (`stackkits-use-case-catalog/v1`, additive). A template is a ready-made start: the backend alternative, fixed values of the use case's own settings, the first steps it preselects and one `recommended` template; it only sets start values. A first step is one task after the rollout from the closed kinds `install_client`, `connect_backup`, `import_from`, `invite_household` and `show_on_screen`, with the alternatives it applies to, whether Kubi can do it (`agent`), whether it may be left out (`optional`) and the derived predicate that ticks it off (`completion`); at most four per use case. Copy is `{de, en}`. Photos is first: templates Familie, Nur für mich, Große Sammlung and Privat verschlüsselt (Ente), first steps phone backup, Google Photos import, household invite and first album on the TV. CUE and the catalog generator refuse unknown settings, values a setting does not accept, widening values, first steps that do not apply to a template's backend and more than one recommended template.

- Changed: the Access Gate reports a refusal reason only from a fixed, typed allowlist (`internal/auth/accessgate/reason.go`), so a routed Vault 401 or 403 names why it refused with a stable token and never with a request value. The denial JSON body and the `access gate denied` log line keep exactly their existing fields; a Decision whose reason is empty or outside the allowlist is answered as `unclassified`, and the agent-envelope refusal log no longer carries the request target. Status codes, admission, device proof, step-up and every verifier are unchanged.

- Added: rolled-out apps show the Stack Identity logo a person chose in kombify Cloud. StackKits renders the projection's closed mark (monogram, generated or symbol) on the node as a 512 by 512 SVG, byte for byte the logo Cloud serves (renderer `1`), in pure Go without network, font or person-authored SVG, URL or CSS. Pocket ID receives it as its light and dark login logo and favicon (Authority only, uploaded only on change and read back), and the tailored Base Hub, Homepage and Homarr fragments receive `logo.svg` beside their branding. `StackSpec.brandProjection` gains an optional closed `wordmark` (`face` `nunito` or `inter`, `case` `lower`, `as_typed` or `upper`) for `stack_identity.v2`, which monogram letters need; a projection without a renderable mark has no logo, and Pocket ID then keeps its images. TinyAuth and Uptime Kuma receive no logo (no logo setting at the TinyAuth pin; Kuma takes a raster icon only). No migration.

- Fixed: the LiteLLM model router add-on moves from v1.105.0 to v1.112.2 (digest-pinned), which carries the fix for GHSA-mr5r-2ffj-28wp (SSRF through the `/v1beta/agents` routes, affected 1.87.0 up to 1.108.24 and 1.109.0 up to 1.112.1). Existing installations pick it up with the next application update.

- Fixed: the one-time homelab activation notice writes its expiry as `YYYY-MM-DD HH:MM UTC` instead of a raw RFC 3339 timestamp, the form Cloud's notices use.

- Added: the Access Gate logs each 401 or 403 answer as stable codes only (listener, status, reason code and the route host the gate's own table names), and a browser that sent a refused `__Host-stackkit-session` cookie is told `browser_session_unverified` (or `browser_session_cross_site` for a cross-origin state change) instead of the missing-proof reason `device_proof_required`. Status, admission and device-proof rules are unchanged; no cookie, credential, proof, path or query is logged.

- Fixed: the architecture-v2 renderer no longer reaches legacy generation models through product-kit audience filtering; catalog and init callers use the taxonomy’s string-based audience API.

- Added: Hub-issued Pocket ID app OIDC sessions (`Stackkit-App-OIDC`, `POST /api/v1/identity/home/app-oidc-sessions`) for native Vault clients and `appAccessAway` user routes. Issuing requires an active enrolled Hub device and a fresh single-use Pocket ID passkey ID token whose nonce binds device, host and `jti`; the host-scoped bearer credential (`skao1_...`, 30 days, not possession-bound per request like DPoP) is shown once, stored only as a SHA-256 hash, stripped by the router before the backend while leaving `Authorization: Bearer` intact, and revoked immediately with its session, enrolled device, or account. Vault keeps its LAN/VPN default, `/admin` exclusion, DPoP precedence, Owner step-up requirements, and fail-closed household group admission (`owners`/`admins`) on both LAN (via a dedicated priority-1500 Access-Gate-only Vault LAN router, including when combined with DPoP) and opted-in remote listeners. Stock Bitwarden Desktop, Mobile, and Extension builds without custom request-header UI have no supported native path today; the Web Vault through the Hub launch remains the supported client route.

- Fixed: the Web Vault opens through the Hub on an enrolled device, using its host-only device-recorded session with existing expiry and revocation. Vault administration remains outside that browser session, and Vault stays LAN/VPN unless the Owner opts in. Native Bitwarden app access is tracked separately.

- Fixed: a stack whose saved intent keeps a privileged access policy (for example the Cloud Kit's `cloud-public-admin`) reachable from outside without `ownerRemoteOptIn` can be settled through `stackkit init --candidate`; intent that init materializes from the kit template never settles it. Before, the saved intent was refused as invalid, so every replacement failed, including the one that settles the route. The intent store now replaces such an intent only with the settlement of exactly the refused policies: each one either `local-only`, or kept at its exposure with `ownerRemoteOptIn: true`, `human+device` authentication, `enrolledDeviceRequired` and `ownerStepUpRequired`. The saved intent with only that settlement applied must normalize to the candidate's spec hash, so every other change stays refused until the route is settled. Such an intent has no normalized hash, so `--expected-spec-hash` is optional for the settlement; when given, it must be the SHA-256 of the saved bytes. The owner opt-in rule is unchanged.

- Added: an application update can be closed by the orchestrator that started it. The catalog lists `application-release.rollback` (`stackkit use-cases upgrade <use case> --rollback <operation-id> --apply --owner-approve --json`: restore the checkpoint data and prior release, generate, apply, live verify and finalize, reported as `update_outcome` `rolled_back` with `reason_code` `rollback_requested`) and `application-release.finalize` (`--finalize <operation-id>`, which removes the retained copy only once the target release, after a rollback the prior one, is applied; a repeated finalize of a finalized record changes nothing). Both take the use case slug as an expectation and refuse another use case's record. A new forward update of the same application now accepts the applied update it moves from (finalizes it under the same lock after the new change is admitted) instead of refusing with `release_operation_open`; any other open operation still refuses, and the result names it (`open_operation_id`, `open_operation_state`).

- Added: typed managed-service pilot log seed and clear commands (`stackkit service pilot-log-seed <service-key> --seed-id <token> --owner-approve --json` and `stackkit service pilot-log-clear <service-key> --owner-approve --json`) for read-only pilot fixture runs. Seed writes one source-defined fixed log line (carrying the `passphrase=` synthetic canary form that passes node redaction so the agent runtime's tool-result filter is tested, plus the validated `pilot-seed=<token>` suffix; no caller free text is accepted) to the service's first declared Compose component stdout; clear recreates that component (`docker compose up -d --no-deps --force-recreate <component>`) so the seeded line is removed completely.

- Added: a fixture journey can force a scoped application update to fail after it started. The `application-release.update` capability takes an optional `applicationRelease.testFault` (`{"stage": "verify"}` or `{"stage": "rollback"}`) that only Homelab sets, and only for a test identity in a test tenant. The node reads it from the verified grant (a local caller cannot choose one, and it is not part of the reconstructed scope), keeps it in the owner-signed release record and runs the real update: `verify` fails it after its live verify passed, so the automatic rollback to the prior release and data runs and the result is `rolled_back` with `reason_code` `test_fault_injected`; `rollback` also stops that rollback after the prior data is restored and before the prior release is applied, so the result is `rollback_failed`. A node whose CLI predates the member refuses such a capability (unknown member) before anything stops. Real updates and existing capability bytes are unchanged.

- Added: the signed public release notes record the runtime edition with the digest of its release index, without changing the index format older nodes use for upgrades. The private hosted-pack companion stays separate from the public export.

- Changed: the recommended release now needs all three declared lanes (public package, KVM release matrix and the closed-window Core Trio lifecycle) bound to one release `checksums.txt` digest; `recommended.json` stays `stackkits.recommended-release/v1` with additive fields. A dedicated `publish-recommendation-r2.yml` stages the tag and its upgrade predecessor on R2, verifies the served bytes and writes the recommendation last, so a recommendation from the earlier two-lane rule is withdrawn until a release qualifies on all three. The release mirror runs from `main` (`--assets-only`), keeps the recommended, predecessor and reserved tags and never prunes when its live documents are unreadable. The public docs sync is dispatched after each release again, and the public CI installs pnpm and verifies a dispatched tag without cancellation.

- Removed: the unused pre-1.0 HTTP v1 tfvars and preview generators. Architecture v2 generation uses an Inventory-bound ResolvedPlan through the governed CLI/executor path.

- Added: `stackkit service logs <workload>` reads a bounded tail of a Coolify-managed workload's component containers, and `stackkit service start|stop|restart` now controls the service's database components (for example Immich's postgres and redis) as well as its applications, as the quiesce path already did. Coolify has no log endpoint for service components, so the node's Docker engine reads the containers of the signed service UUID's Compose project. Source only; no Coolify support claim, no mode_matrix change.

- Fixed: the public OSS release no longer embeds the private kombify registry endpoint, so the published stackkit binaries pass the release boundary gate again. The Paperwork bundle download and image pull take the registry host from the admitted image reference, and the sealed grant's signed audience must name that same registry before the CLI uses its bearer; the private caller keeps pinning the image.

- Fixed: linked Paperwork credential delivery can retry after a Guard crash. The encrypted credential record is the revision and replay authority; the CLI confirms it with a local readback before reporting success.

- Added: default-off admitted Paperwork move execution opens an encrypted Wallet job, pulls through bound Guard proofs and resumes the internal import from private receipts. Docker retries remove only an exactly owned container; runtime provisioning and live acceptance remain separate.

- Added: a default-off linked-node installer starts the pinned Paperwork Compose bundle from the local pull grant. It is an operator acceptance command; it does not select Paperwork on server link or move hosted data.

- Added: a linked node accepts a sealed Paperwork registry grant into a separate encrypted slot. The delivery probe verifies the exact Compose archive and its image against admitted mirror pins; this does not install Paperwork or enable it in the catalog.


- Changed (rename): the orchestrator product formerly named Techstack is Homelab, and the public contracts that name it change with it: exported Go identifiers and constants in `contracts/` and `pkg/` (for example `IsHomelabIssuerID`), the `homelab.<x>/v1` schema ids, the `homelab-own-application-v<n>` schemas and the Homelab handoff environment. The `github.com/kombifyio/stackkits` module that a Homelab build pins must be this release or newer.
- Added: `stackkit use-cases upgrade <slug> --to <release> --digest sha256:... --apply` runs on a node Techstack manages. Such a node refused it with `intent_refused` ("managed intent changes through Techstack Advanced dispatch"); it now admits the change under a new Advanced operation `application-release.update`: Techstack dispatches the command with `--capability <file>`, a capability carrying only that operation and an `applicationRelease` scope (`useCaseRef`, `targetRelease`, `targetDigest`, `releaseKind` tested or untested), at most 15 minutes valid. The node reconstructs the scope from its own command and catalog and verifies it offline against the Owner-approved trust, for its stack and Owner, before it stops the application; a missing, foreign or mismatching capability refuses with an `advanced_capability_*` reason and nothing is stopped. The owner-signed release record keeps the capability ID and digest (`managed`), and the result adds `prior_spec_hash`, `target_spec_hash` and `capability_id`, so Techstack's desired state follows the override and a later StackKits release supersedes it as on a standalone node. The Advanced operations catalog lists `application-release.update` (placeholders `releaseTag`, `imageDigest`). A standalone node keeps its behaviour and refuses `--capability`; a multi-node intent still changes through Advanced change sets.
- Added: an own application, including one taken over with "Stack it", is operable like a catalog application. `stackkit app own --action start` starts a stopped application and `--action restart` stops and starts a running one, both from the exact signed bundle and admitted local image; a firewalled application (outbound Internet or published ports) starts only through its host firewall watcher after the freshly reviewed rules are applied and verified, never by a plain `docker start`, which also brings it back after a kit rollback stopped it. `--action update --image-tag <tag>` moves a one-container application to a newer version tag of its own image (same major and variant unless `--allow-major`; an untagged adopted image is compared with its `org.opencontainers.image.version` label): the dry run resolves the tag to its digest, the execution resolves it again and refuses a moved tag before anything stops, stops an application with a volume and takes an application-scoped data checkpoint (an operation-bound copy of its volumes read back by digest; fails closed without the installed backup helper), requires the application running and, with an image healthcheck, healthy through a 30-second stability window, and otherwise stops it, restores the checkpoint data, returns to the prior image and verifies again. `rolled_back` means image and data are both back; a failed step reports `rollback_failed` with its reason code, the kept checkpoint and the exact `stackkit app own --action rollback --checkpoint <operation>` restore command, which also works on its own. The signed record keeps the checkpoint state (taken, retained, restored, kept, discarded): a kept or unfinished checkpoint refuses a new tag update (`checkpoint_unrestored`), an earlier copy is removed only after the new one read back and only when it was retained, restored or discarded, the free space is measured before anything stops (`checkpoint_space_insufficient`), the readback digest covers contents, mode, owner, symlink targets and empty directories, and `--action discard-checkpoint` removes a retained copy whose size every result reports (never one whose update has not finished; state, review, removal and record under one lifecycle lock). Checkpoint states move only along an explicit graph and never out of discarded; `remove --delete-data` refuses while a checkpoint is kept or unfinished; a tag update's dry run reports the copy it replaces (`replacesCheckpoint`). Its result `stackkit.own-application-update/v1` carries `outcome` (`reviewed`, `updated`, `refused`, `rolled_back`, `rollback_failed`), `reasonCode`, `allowMajor`, the checkpoint and `targetCheck: not_checked_by_kombify`. Every own-application result now carries an `outcome` code, and every refused, pending or denied call writes one result with a stable `reasonCode`. On a Techstack-managed node an executed start, stop, restart, update or rollback needs the new Advanced capability operation `own-application.lifecycle` (`--capability`), bound by its new `ownApplicationLifecycle` scope to the application, action, operation ID and review digest and valid for at most 15 minutes; a standalone node runs them under `--owner-approve` and refuses one. The Advanced catalog lists `own-application.status`, `.logs`, `.review`, `.start`, `.stop`, `.restart`, `.update.review`, `.update`, `.rollback`, `.checkpoint-rollback.review`, `.checkpoint-rollback` and `.backup`.
- Added: every "Stack it" plan row carries a stable machine `code` (for example `image_pinned_by_digest`, `container_recreated`, `volume_copied_checksummed`, `port_kept`, `refused_host_network`) and structured `values` next to its English `reason`; the codes are listed in docs/APPLICATION_ADOPTION.md "Plan row codes" and in the adoption schema. The plan digest now covers them, so a plan reviewed with an earlier release is planned again.

- Fixed: the Home host security baseline holds on Debian 12. On an apt host with systemd the brute-force control now installs `python3-systemd` together with `fail2ban`: Debian 12 lists it only as a recommendation and packages are installed without recommendations, so the sshd jail (backend `systemd`) never loaded and `stackkit apply` failed with `the fail2ban sshd jail did not become ready within 30s`. That refusal now also carries fail2ban's own answer.

- Changed: `stackkit backup status` names a missing backup instead of a bare missing file. A server with no configured backup answers with the actionable reason `backup_not_configured`, a kit core that owns no local backup source (the Coolify Cloud core, the Cloud edge node of Modern Homelab) with `backup_source_unavailable`; each lists what is missing and how to set it up. The status itself is unchanged and, with Techstack's `check-backup`, is the one backup operation that runs for every kit.

- Changed: six host primitives join the executor-bound set (AP16.1): `start-host-container`, `stop-host-container`, `restart-host-container` (operation classes `host-container-start|stop|restart`, grant scopes `stackkit-host-container-start|stop|restart`, input `host-container-ref` = `object:container/<container name or id>`) and `start-host-unit`, `stop-host-unit`, `restart-host-unit` (`host-unit-start|stop|restart`, `stackkit-host-unit-start|stop|restart`, input `host-unit-ref` = `object:unit/<unit>.service`), each with a runtime-instance target and approval class `agent-equipment`, on the new executor `stackkits-guard-host-executor-v1`. The Guard runs them itself, not a StackKits command, so no CLI flag changes; the binary carries one more marker per primitive and the catalog and marker set are thirteen primitives.

- Changed: seven RIL primitives are executor-bound and their Decision is answered by the acting agent's equipment, not a per-use person prompt (approval class `agent-equipment`, required by CUE for every executor-bound primitive): `verify-stackkit-state`, `restart-service`, `check-backup`, the new `update-service` (operation class `runtime-service-update`, grant scope `stackkit-service-update`, inputs `runtime-instance-ref` and `target-release-ref`), the new `start-service` and `stop-service` (operation classes `runtime-service-start`/`runtime-service-stop`, grant scopes `stackkit-service-start`/`stackkit-service-stop`, runtime-instance target) and the new `run-backup` (operation class `backup-run`, grant scope `stackkit-backup-run`, module-instance target `backup.<stack id>`, input `backup-contract-ref`, mutation), which run on the new executor `stackkits-managed-service-executor-v1` (backup evidence and run, service start, stop, restart and update) or the existing state verifier. `start-service`, `stop-service` and `restart-service` take the optional input `application-ref` (`object:application/<container id>`): it names an adopted application, whose power action the node runs as application control of exactly that container. The binary declares one marker per primitive, `stackkit.ril-primitive-contract/v2:<id>:sha256:<hash>:end-stackkit.ril-primitive-contract`, under the capability `stackkit.ril-primitive-hash.v2` (replacing `stackkit.verify.ril-primitive-hash.v1`); each must equal the normalized catalog. `--expected-ril-primitive-hash` now also exists on `stackkit service start|stop|restart`, `stackkit application control` (checked against the primitive of its `--action`), `stackkit upgrade`, `stackkit backup status` and `stackkit backup run`; each command refuses a hash that differs from its own primitive's, and `stackkit ril-primitive-hash <id>` reads all seven. `grant.connectorBindingRequired` became a boolean: `false` for the executor-bound primitives, whose authority is the agent's equipment receipt plus the Gateway lease and claim (the managed service entry creates their cards without a connector binding), and `true` for every contract-only primitive; an agent entering through its ril-ops connector still binds the card to a binding that must carry the primitive's grant scope. The contract hashes of the existing executor-bound primitives changed with their approval class and binding requirement (and for `restart-service` its optional `application-ref` input). Fix: the catalog's RIL executor, recovery and module-extension closure checks now evaluate; their loop variables were shadowed by the struct labels they built, so an executor-bound primitive without a matching executor operation class passed `cue vet`.

- Added: `stackkit setup home-graph-adopt` adopts an existing Home Assistant into the household home graph and runs the same plan for a later leader change (kombify to Home Assistant and back) or a second Home Assistant. `mode: inventory` writes nothing to Home Assistant and returns the matches by name, alias and device identity, the one-sided objects and the conflicts with a `planDigest`; `mode: apply` takes the person's decision per conflict or one side for all and the leading system they chose, refuses a stale plan, writes a Home Assistant registry backup on the node before any write, and applies (kombify leading) or mirrors Home Assistant without writing there (Home Assistant leading). Until an adoption of an existing installation is confirmed, and whenever the requested leading system differs from the confirmed one, `setup home-graph` fails with `home_graph_adoption_pending`. Schemas `stackkit.home-graph-adoption-request/v1` and `stackkit.home-graph-adoption-result/v1`.
- Added: `stackkit setup home-graph` (catalog operation `application.home-graph.sync`) projects the household home graph onto the exact local Home Assistant through the node connector credential, under the same authority checks as `setup connector --verify-only`. With kombify leading it creates and updates floors, areas and device placement, keeps the id mapping on the node and reports drift instead of overwriting it, except for the fields named in `restore`; with Home Assistant leading it only reads. Nothing is deleted in Home Assistant. The home graph library moved from `techstack/pkg/agent/homegraph` to `internal/homegraph` and uses the connector's WebSocket client over the confined Home Assistant transport.
- Added: a native application move keeps the moved applications' configuration. The source projects their portable public settings and effective module profiles (`stackkit backup transfer-configuration`); the destination authors the receiving candidate from exactly that document (`stackkit backup transfer-candidate`) instead of starting from its own catalog defaults. The destination admission names the canonical configuration digest, the source refuses to hold its applications for another configuration, the signed export receipt must carry the same configuration, and the activated outcome names the digest the destination verified. Secret material still travels only inside the sealed transfer custody; no secret, placement or route enters the portable configuration.
- Added: optional Dev Workbench headless Cloud Linux x64 host pinned to Desktop Delivery 0.3.4 and its archive SHA256, with Compose/OpenTofu/Terramate lifecycle, persistent isolated state and `stackkit setup workbench-host-release` for the release read credential. Connect/provider setup remains explicit; M13 acceptance is pending.

- Added: publicly trusted certificates for a public identity origin. `sudo stackkit reach public-certificate issue` obtains one certificate for `*.<name>` and `<name>` by ACME DNS-01 with the `reach lan-certificate` client: kombify Me answers for a kombify.me name; an own domain uses the Owner's Cloudflare token (Zone:Read and DNS:Edit on the zone) from custody (`--dns-token-file` or `--dns-wallet-item <tenant>/<item>`). After `stackkit apply` the Basement core router serves `id.<name>` and every other host with it: the routes it covers name no step-ca resolver, whatever order the router loads its providers in, and any remaining step-ca leaves go to a separate ACME store, so an older leaf cannot shadow it; the identity signer renews it on its 12-hour cadence. A local-only homelab keeps step-ca. `status` and `remove` complete the command.
- Added: a public-names certificate that stops serving no longer leaves the routes it covered without a certificate until the next `stackkit apply`. When renewals kept failing until it expired, when it no longer covers `id.<name>`, or after `reach public-certificate remove`, the identity signer adds a router in `router-tls/` that names the step-ca resolver for exactly those hosts (read from the router API), so the router serves step-ca certificates for them again without an apply or a restart; the next apply with a serving certificate gives the router a fresh ACME store, so these step-ca leaves cannot shadow it. Within 14 days of its expiry a certificate that is still not renewed raises one Owner notice (`public-certificate-renewal-failing`, pushed to the Owner devices by the Hub). `reach public-certificate remove` no longer asks for an apply.
- Fix: after `stackkit user owner migrate-domain`, `stackkit user owner setup` re-evaluates the Owner steps against the new origin: the recovery step stays pending until a recovery set is written under the new origin (the recovery state now records the origin of the last set), the first-device step counts only an Owner device enrolled after the move, and an unreachable Pocket ID shows the passkey step as next instead of failing.
- Fix: prepared Techstack Database Delivery can recover one diagnosed failure before SQL effects after unrelated main commits, with exact native intent/ACK evidence. The service child signs Guard with authenticated prepared-source and output provenance. Unknown effects remain held.

- Security: device recovery from an Owner device no longer trusts the device registry the Basement core can write. The host-side identity signer keeps its own Owner-device pin in host custody and adds a key only from the Owner's passkey sign-in, which it verifies itself against the Owner-signed Home trust (`POST /api/v1/identity/recovery/owner-device` with a DPoP proof and `{"idToken"}`, bound to that key and that proof, fresh within 60 seconds). Recovery requests, completion, cancellation, the recovery notices and `GET /api/v1/identity/recovery/device-notices` check and address that pin, and the signer answers all of them; a forged registry entry is refused. An Owner device must pin its key once before it can start a recovery.
- Added: browser-native device-bound sessions (DBSC, W3C Editor's Draft). The launch answer offers registration; a browser that supports DBSC registers a key it never exports, then renews a ten-minute bound cookie at `/.well-known/stackkit/dbsc/refresh` with that key instead of a Hub launch, and the launch cookie stops working at registration. The session stays recorded against its device, keeps its one-hour away and four-hour home end, and ends at the device's revocation. Browsers without DBSC keep the Hub launch session.
- Fix: every gated host of a Basement core gets its own Gate routers for `/.well-known/stackkit/` (one on the LAN entrypoint, one on the remote entrypoint), so the Hub launch exchange and the DBSC endpoints work on hosts whose routes do not cover `/`; before, such a host answered 404 at the router and a browser could neither launch nor refresh. The Gate lets the two DBSC paths through on hosts that take browser sessions.
- Fix: a device that enrolled away and was then confirmed now becomes connected. The Hub only showed "Waiting for the confirmation of this device" and nothing asked the Authority for the device's first credential; it now renews (DPoP-signed) when it opens with a pending enrollment, and the confirmed device is connected.
- Added: a standalone Home core realizes the `private-remote-access` capability through the standard reach paths (kombify.me tunnel mode, your own Cloudflare Tunnel, the public edge). The service-owned runtime `stackkits-home-private-remote-access-runtime` now exists on a standalone node, so a route with exposure `remote-private` applies and is served on the remote listener behind the Access Gate (never anonymous: an unauthenticated request answers `401 remote_proof_required`). Without a reach path Apply fails closed with the way to enable one (`stackkit reach registration set` and `sudo stackkit reach enable`) instead of a missing-owner error. A Techstack-dispatched channel keeps its process-dispatched owner.
- Added: the Access Gate's `agent` class (homelab identity P3). A kombify agent reaches a node's `/mcp` with the Gateway-signed envelope of Gateway ADR 0042 in `X-Kombify-Agent-Envelope`; the gate verifies it against the key pinned at linking (`stackkit identity agent-link install|remove|status`, `stackkit.home-agent-link/v1` in the identity workspace), maps the kombify subject through the D10 reference to the Homelab account, applies that account's household groups as the ceiling and hands the envelope to `/mcp`, which checks the body hash and spends the gate's single admission. Techstack delivers the link over the Guard (`AGENT_LINK_INSTALL` with the exact request bytes and a required `--expect-sha256`, Guard capability `stackkit.agent-link.v1`) when it registers the server as a Connect node and whenever the key or the linked members change, with no Owner console step. The first pin, a new key and a change of the owner's subject need the Owner's passkey step-up (class `agent-link`) in the Hub: the node answers `pending: owner_step_up`, keeps the request open for five minutes and pins on the next dispatch after the approval; a change of the linked members under the pinned key does not. The link is bound to this node's own Guard enrollment, the owner's kombify subject maps only to the Owner of this node's custody and no member reference can reach the Owner's account; a higher binding generation or a new Gateway master key id replaces the pin, the same key id only the members, and a retired key never returns. The endpoint admits for an envelope only allowlisted documentation and StackSpec tools and catalog operations (every federation operation and application owner accounts now count as identity), and an admission is bound to the account and link the gate checked; an envelope issued before the stackkit-server process started is refused. The Home core's `/mcp` route is now an `agent` route for owners and admins; on the LAN listener the dedicated MCP token keeps working. The lease capability maps to operations: identity, secrets, vault and recovery operations are refused to every envelope, a read lease reaches read-only tools, `techstack.server.maintenance` maintenance operations and `techstack.inventory.operate` the other mutations, each mutating call with the Owner's approval of that exact call. Changed: the Home Assistant connector credential is a seven-day token rotated at half-life and bound to the node's Guard identity; the request loses `lifespanDays`, the receipt gains `guardIdentity` and the connector result `currentIssuer`, Owner-signed evidence of the current generation. A connector record of the old schema can only be revoked, which deletes its token.
- Added: remote reach for home servers (`stackkit reach`). A Basement home server behind NAT now uses its kombify.me name: `stackkit reach registration set` stores the homelab's own Me registration (no kombify account needed) and `sudo stackkit reach enable --kombify-me` turns on kombify.me tunnel mode and runs the Cloudflare Tunnel connector in its own network, which reaches only the remote listener; the token arrives sealed to this node and never appears in a log or receipt. `--wallet-item` runs a token the kombify Wallet delivered (kombify account, or a tunnel in your own Cloudflare account) and `--owner-token-file` a tunnel token of your own Cloudflare account. A local-only homelab (`lab.home`) has no reach path. The refusal of kombify.me behind NAT is gone.
- Added: `sudo stackkit reach lan-certificate issue` obtains a publicly trusted certificate for exactly `lan.<base>.kombify.me` (ZeroSSL or Google Trust Services) with the key generated and kept on the node; kombify Me only publishes the DNS-01 value and, before anything is ordered, the node's private site address as the DNS-only record of `lan.<base>.kombify.me` (read back, never a public address). The Hub then enrolls at home through `https://lan.<base>.kombify.me:9443` without an installed root, and the identity signer renews it.
- Security: the remote listener refuses every forwarding header it does not overwrite itself (`X-Original-URL`, `X-Client-IP`, any other `X-Forwarded-*` name and more, besides `Forwarded`) and removes every `CF-*` header before a backend.

- Added: one Authority across servers (homelab identity P2). A further server joins the homelab's Authority with `stackkit identity join`: `request` on the joining server pins the Authority's root fingerprint the Owner reads there (`--authority-root`), writes the server's owner, site and node references, its hostnames inside the homelab domain and two fresh public keys (its intermediate CA key stays in host custody) and prints a request code; `approve` at the Authority waits for the Owner's passkey step-up of class `join` for exactly that request in the Hub, which shows every hostname and the same code, then the step-ca root signs the server's intermediate CA (server authentication only, critical DNS subtrees of its hostnames only, every IP range and the Authority's identity names excluded, path length 0, 90 days) and the Owner key signs a trust bundle (Pocket ID issuer and keys, Owner subject, revoked accounts, the device credential issuer, the root with the Owner certificate it issued, the verification-state route); `install` on the joining server installs it only under the pinned root once every signature and constraint verified. A joined server verifies the Authority's device credentials and browser sessions against the state the Authority signs for it every 15 seconds (revoked devices and accounts, household groups) and keeps the last one through a partition, so issued credentials stay valid to their lifetime while new browser sessions fail closed after 90 seconds without a state. The Authority's Hub opens joined servers' hosts; `remove` ends a joined server's state reads (its names stay reserved until its intermediate expires) and `leave` drops the trust on the server. A joined server enrolls nobody, binds no Home trust of its own and issues or accepts no app pass. The joined server's core runs no Pocket ID: Pocket ID moved into the Compose profile `identity-authority`, which only a server without a joined-core anchor starts, so the Basement core artifact revisions moved (compose 33, OpenTofu 36, Terramate 18; Lite 15, 18, 18), and the router now asks step-ca for certificates at `ca.<domain>`. `install` moves the server's step-ca onto the joined intermediate (a server joins after `stackkit init` and before its first apply, with its own domain among its hostnames). Its TinyAuth signs in against the Authority's Pocket ID: `stackkit identity join client register` at the Authority registers the server's client under an Owner step-up of class `client-registration` and returns the secret sealed to the carrier's key, the secret reaches the server only as a Wallet item by host delivery, and `client bind` on the server reads it from the imported item. `stackkit identity join zone site` and `zone install` install the homelab DNS zone Techstack assembles into each server's LAN resolver, as far as that server's join trust vouches for each name. `leave` returns the core to its own Pocket ID and step-ca root.
- Added: the optional VPN add-on (`stackkit vpn`), never a default in any mode or kit. The Owner switches it on at the Authority with one of four tools: WireGuard on the host's own wireguard-tools, Headscale self-hosted on the Authority, the Owner's Tailscale tailnet, or the Owner's Pangolin server through Newt (upstream images pinned by digest in `addons/vpn/tools.cue`). An enrolled device asks the new peer service (port 9444, device credential and DPoP proof) for its peer right after its enrollment and confirms it with a probe through the VPN; a peer reaches only the node site address. Revoking a device, undoing its enrollment or removing its person removes its WireGuard peer, Headscale or Tailscale node and join key, or Pangolin client within seconds. A local-only homelab hands its peers the site resolver, so Android reaches `lab.home` through the add-on. On Ubuntu 26.04 the WireGuard tool keeps its node key in custody under the enforced AppArmor profile (a site-local read rule) instead of failing to start. Changed: `stackkit device overlay up` now fails closed unless the add-on is on with WireGuard, and a running overlay interface without that opt-in is taken down at its next resync.
- Fix: removing a Techstack-managed homelab no longer stops at its second workload with `generationartifact binding_mismatch at resolvedPlan: persisted plan does not equal the current canonical resolution`. Techstack's destroy removes each workload with `stackkit remove --workload`, and every removal after the first one failed: the first removal retired its use case from `stack-spec.yaml` as a Standard removal does, so the next one no longer resolved the plan the rollout had applied. A workspace that holds the imported Advanced trust bundle now counts as Advanced wherever `install.mode: advanced` did. A runtime removal there keeps its desired selection, because the intent changes only through the Advanced change set. `stackkit remove --use-case`, an in-place `stackkit use-cases configure` without `--output` and `stackkit use-cases upgrade` are refused there, and an application transfer takes its Advanced path. Two consequences: a lifecycle `remove --workload` outside a teardown leaves the workload selected until the Advanced change set retires it, and on the Foundation Node of a multi-node managed workspace the removal now proceeds instead of asking for `--candidate-output`. A trust record that exists but does not verify fails closed. Standard installs are unchanged. A managed node whose spec an earlier removal already rewrote keeps that spec; this fix does not repair it.
- Security: the Basement core no longer holds the Authority's Owner custody. Its identity workspace keeps verification custody only (device registry, device issuer, Owner-signed Home trust and a public Authority record with the Owner's public key, the step-ca root certificate and the bound Owner subject); the Owner key, the step-ca root key, the Pocket ID admin key and the recovery state stay on the host with the new identity signer (`stackkit device signer`, installed and started by `stackkit apply` as `stackkit-identity-signer.service`, running as the custody account from a root-owned copy of the release; Apply fails when it cannot start it). The signer keeps the Home trust, the Authority record, the household groups and the recovery notices current and answers the core over a Unix socket only the core server's account may use: a certificate for exactly the LAN enrollment listener's names, and the Owner device recovery routes. Without the signer the listener has no certificate and device recovery is unavailable (fail closed); the signer carries over only Owner-signed revocations and never revokes the Owner. Identity custody locks moved into the custody subdirectory that holds each file.
- Added: browser sessions, app passes and away confirmation by the Owner (homelab identity P1). A browser without a session on a remote route is sent to the Homelab Hub, which signs a 60 second launch proof with the device key; the Access Gate exchanges it for a per-host `__Host-stackkit-session` cookie (one hour away, four hours at home) that ends with the device. Where an access policy carries `appAccessAway: true`, the Hub issues a device's app (for example the Immich app's custom header) a 30-day app pass for that host, sent in `Stackkit-App-Pass` and revoked with the device. The Gate now knows each account's household groups (projected from Pocket ID every minute), so grouped routes open away. A person without an enrolled device has an away enrollment confirmed by an Owner device in the Hub. A public policy without login carries its `anonymousRateLimit` into the Gate's route table. With the VPN add-on on, the enrollment answer and bootstrap announce its peer service, and the revocation report names a coordinated tool's reconciler. The Hub installs where its person signs in, so a phone away can enroll.

- Added: the Homelab Hub at `https://base.<domain>/device/` is the device client of everyone without the kombify app: an installable PWA that keeps a non-extractable WebCrypto device key, connects the device with the person's own passkey (at once at home through the LAN enrollment listener, otherwise waiting for a confirmation), renews its credential, lists and revokes the person's devices, undoes and confirms enrollments, approves the Owner's custody changes and shows enrollment and recovery notices by Web Push. The Basement core's stackkit-server now works on the Authority's identity custody (device registry, Home trust, Owner custody, recovery state) instead of an empty directory, so `stackkit device revoke` and `stackkit user remove` act on the registry the Access Gate verifies against and revocations survive a restart; it reaches Pocket ID and step-ca on the core network and keeps the Home trust current. Apply records the host's site network so the core's LAN enrollment listener can tell home from away. `stackkit init` refuses a reserved domain such as `home.lan` as identity origin before any passkey binds to it, and the new `stackkit setup identity --owner-approve` finishes the bootstrap in order: Owner passkey, Home trust, recovery key and code shown once with the first recovery set, and the Owner's first device enrolled at home. Scheduled backups write a new recovery set after each snapshot. `stackkit break-glass setup --rotate` and `break-glass code` now wait for the Owner's passkey step-up on an enrolled Owner device in the Hub. `stackkit device overlay up` installs a watcher that applies a revocation made through the Hub to the running WireGuard interface within seconds.

- Changed: every person enrolls their own devices with their own passkey; the Owner pairing code is gone. A device client signs its person in through the new Pocket ID client `stackkit-home-device` and enrolls its own key; at the LAN enrollment listener (a direct connection from a device on the site network, never loopback, a bridge, the VPN overlay or the server itself) the device is enrolled at once and the person's other devices and the Owner get a notice with a 24 hour undo, anywhere else it waits for a passkey step-up from the person's own enrolled device, or from the Owner at the Authority when the person has none. The device cap and rate limit of the applied plan apply. People list and revoke their own devices (the Owner's devices all) and see, undo and confirm enrollments through new identity routes; `stackkit device` gains `bootstrap`, `trust`, `notices` and `undo` and loses `enroll`. Revoking a device also removes its VPN add-on peer, and `stackkit user remove` and a projected removal now revoke all of the member's devices and the account itself before they delete the Pocket ID user. The Home trust is now bound and refreshed in production (`stackkit device trust`, hourly by the enrollment listener).
- Changed: Owner recovery at the Authority uses a recovery set and a recovery code instead of the one-year break-glass setup token. `stackkit break-glass setup --owner-approve` shows a recovery key and a recovery code once and stores neither (only the key's public half and a slow verifier of the code). The recovery set holds the Authority's identity custody (Owner key, CA keys, Pocket ID keys and database, step-ca database, device registry and device credential issuer key), encrypted to the recovery key and authenticated with a MAC derived from it; `stackkit break-glass write` writes it locally, to a backup target directory (`--target`) and to the bound S3 backup target (`--backup-target`). `stackkit break-glass restore` puts it onto a replacement Authority under the same identity origin, so passkeys keep working. The recovery code registers a new Owner passkey at the console at once (`stackkit break-glass redeem`) or from an enrolled Owner device after 24 hours (`POST /api/v1/identity/recovery/request` and `/complete`), with a notice to every Owner device (`GET /api/v1/identity/recovery/device-notices` with the device's proof) and a cancel from the console or any Owner device; a restore ends any pending recovery and retires the restored code. `stackkit user activate --reset` resets a member's passkey. The break-glass Pocket ID account, its one-year setup token, the plaintext `.txt` bundle copy and the TinyAuth static and Kopia passphrase layers of the old bundle are gone; the hidden `break-glass rotate` is replaced by `setup --rotate` and `code`.

- Changed: household devices hold a key-bound device credential instead of a step-ca certificate. A device enrolls its own key at the LAN enrollment listener with a DPoP proof and receives a one-hour credential, renews it at `POST /api/v1/identity/home/device/renew` with a fresh proof (after 24 hours with a passkey sign-in), and sends the credential and a proof with every request. The verifier accepts any Homelab account's devices on per-route origins, refuses replayed proofs and revoked devices, and keeps issued credentials valid while its registry is unreachable. `stackkit device enroll` now only issues the pairing code (`--code`, `--csr` and `--out` are gone), and Apply removes the retired `stackkits-home-device` step-ca provisioner.

- Fix: the Dokploy UI at `dokploy.<domain>` now opens for the owner after the Pocket ID sign-in, and `stackkit verify` accepts its route. TinyAuth admits only hosts the plan declares, and the UI was not a declared route, so even the owner was sent back to the sign-in. The first workload on `--platform dokploy` now authors a `dokploy-initial-https` route (user privilege, like the Marketplace UI: household members pass TinyAuth but have no Dokploy account), the last one retires it, and the Dokploy router labels follow that route. Dokploy itself is now a managed service (`stackkit service logs|restart|start|stop dokploy`), which binds that route to the Dokploy runtime for `stackkit verify`.
- Fix: a backup of a Dokploy workload no longer fails with `create repository snapshot: docker-compose-exit; output="closed-contract-rejected"`. Quiescence stopped and restarted the writers with a bare `docker stop`/`docker start`, which the closed Compose process contract refuses; it now runs `docker compose stop`/`start <service>` on the workload's Dokploy project through that contract.
- StackKits verifies a governed RIL action’s primitive contract against its embedded catalog before a pinned Verify can run.

- Feature: Dokploy is a selectable Layer-2 platform on Basement. `stackkit init basement-kit --use-case files --platform dokploy` (also Photos and Vault, or `stackkit use-cases add <slug> --platform dokploy`) installs Dokploy 0.30.8 with PostgreSQL 16 on the node during Apply, without Docker Swarm and without Dokploy's own Traefik: the Kit router stays the only ingress and publishes the Dokploy UI at `dokploy.<domain>` behind TinyAuth and Pocket ID. The first Dokploy owner is created for the root owner's email and closes Dokploy's registration; its password and an unlimited node API key stay in node custody on the node (`stackkit secrets reveal --platform dokploy --slot owner-password` prints the login, because native Dokploy SSO is licensed). Workloads deploy through the Dokploy Compose API with their data in node-named volumes; `stackkit setup`, `verify`, `drift detect` (`dokploy-service-recipe-changed` after a Dokploy UI edit), `backup run`, `backup restore activate --workload` and `stackkit remove --workload` (keep or delete data) work on them. Dokploy stays a draft platform without a support claim until its current-pin test-window receipt.

- Fix: when the Marketplace (Coolify or Runtipi) fails during an Apply, the workloads that deploy through it now fail at once with "not attempted: the Marketplace or Dokploy platform this workload deploys through failed earlier in this Apply". Before, such a workload (for example Photos or Files on Coolify) still started, waited for a deployment the unconfigured platform could never run, and ended the Apply after about 14 minutes with only `product_deadline_exceeded`, which hid the Marketplace failure.

- Fix: a Basement Apply after a backup no longer leaves the node without Pocket ID. The Apply stopped and removed the Pocket ID container whenever its start time differed from the recorded one, which a backup's in-place restart causes. When nothing else in the core had changed, it then never started Pocket ID again and failed with "PocketID is not healthy", so household sign-in was down until someone intervened. A Pocket ID that already runs the qualified image on its data volume is now kept, and the Apply always starts the Basement core before it waits for the Pocket ID owner.

- Fix: household member adds work on a Basement node again after a backup. A backup's quiescence stops and starts the Pocket ID container in place, and the managed admission then refused every `stackkit user project` with "PocketID managed admission: installed incarnation changed" until the next rollout, because it pinned the container's start time. The same container, image content and data volume are now re-observed under the lifecycle lock: the authenticated membership-CAS capability is checked again and the new start is bound. A recreated container or another image is still refused.

- Fix: Basement Apply no longer stops at the Basement core runtime with "PocketID data volume has another container consumer". The managed PocketID writer drain counted the Kopia agent's read-only backup bind of the PocketID data volume as a second writer. Only a read-write consumer, running or stopped, is now refused. Every Basement deploy whose PocketID container already existed failed this way, including a first rollout on a fresh owner server and later use-case changes.

- Fix: restore activation of Coolify-managed workloads (for example Files) reaches its data copy again. The quiesce step stops the workload through the local Docker exec API, which asked for API version 1.40; Docker Engine 29 answers every request below 1.44 with HTTP 400, so activation failed before its first copy. The exec API now uses version 1.44, Ubuntu 26.04 Docker 29.1.3 is a qualified Engine, and a failure names `docker_exec_api_rejected` or `docker_exec_engine_unqualified` with the request kind or Engine build.

- Added: Files on Coolify restores in place. `stackkit backup restore activate --workload files` now works on the default OpenTofu target: Coolify stops and starts the application, StackKits copies the staged data into its volumes, and the Kit's Core runtime is bound through its OpenTofu root. Marketplace service activation still requires the compose target.

- Added: `stackkit remove --workload <name>` removes a Coolify-managed application. Coolify deletes the service and its stored configuration but never its data; StackKits keeps the volumes by default and deletes them only with `--delete-data`. Adding the application again reattaches retained data. An interrupted removal resumes from its signed journal. The Coolify adapter contract now declares `remove`; an installation applied before this release runs `stackkit generate` and `stackkit apply` once before removing.

- Added: `stackkit drift detect` and `stackkit verify` compare the recipe Coolify stores for each managed application with the authorized one. Any edit made in Coolify to a service (for example image, ports, networks, environment, privileges or volumes) is reported as drift `coolify-service-recipe-changed`; `stackkit apply` restores the authorized recipe.

- Added: Files runs on the Runtipi Marketplace. With `--use-case-alternative marketplace=runtipi`, init binds Files to that Runtipi instance, and Apply, verify and owner setup work through Runtipi (drift detection does not yet compare the Runtipi app recipe). Runtipi stays an explicit, non-default choice. Backup and restore of Files on Runtipi fail closed before any effect: they need a Runtipi app-control manager that the pinned upstream Runtipi does not provide. `stackkit remove --workload files` on Runtipi also fails closed, because the Runtipi adapter declares only apply and observe.

- Fix: a Marketplace (Coolify) Apply that was interrupted after its private custody was saved but before its recipe was written resumes instead of failing with "Marketplace custody has no existing installation recipe".

- Fix: lifecycle interruption recovery stops only leftover processes that prove they belong to the dead owner: each owner exports a random `STACKKIT_LEASE_OWNER` token to its children, and only processes carrying that exact token in the same boot are stopped (pidfd-pinned). An unrelated process that reuses the group or session is never signalled. A resumed operation claim is checked under the state lock, and the dead owner's lease stays held until its interruption is recorded. When nothing could be stopped, the record says the old effects may still be in progress.

- Fix: a lifecycle operation whose process was killed (for example `stackkit backup run` stopped with SIGKILL) no longer blocks every later Apply and backup. Each operation, including a resumed one, holds a kernel advisory lease while its process runs; the next Apply or backup that finds the lease free stops any child processes left in the dead owner's process group, records the operation as interrupted with its uncertain effects, and continues. A live or resumed operation still blocks.

- Fix: Marketplace (Coolify) bootstrap also deletes pending team-0 invitations, so a revoked account cannot regain root-team access by accepting one later.

- Fix: the first Apply of a Marketplace together with Coolify-managed workloads (for example Photos) completes. Coolify workload owners now run after the Marketplace installation they need, instead of in name order.

- Fix: local backups of Coolify-managed workloads (for example Vault and Photos) configure and run. Coolify service identities that start with a digit are accepted as physical project names, and quiescence stops and starts database containers through Coolify's database controls.

- Fix: every Marketplace (Coolify) Apply revokes root-team memberships, OIDC identities, API tokens and sessions of accounts other than the root admin. Installs from before registration was closed could hold household accounts with root-equivalent access. The accounts themselves are kept for the owner's review.

- Fix: `stackkit verify` verifies Coolify-managed workloads through their Coolify owner observation instead of failing on an OpenTofu root they never had; `stackkit drift detect` no longer expects that root but does not observe these workloads yet. The exemption needs the workload's owner-signed Coolify deployment record; every other workload keeps its OpenTofu root check.

- Fix: Coolify-managed workloads receive their secret variables again. Vault on Coolify crash-looped because `SSO_CLIENT_SECRET` and `ADMIN_TOKEN` never reached the container. StackKits now writes an owner-only `.env.platform` beside the node `.env`, and Coolify reads it by path, so secret values are still never sent to or stored by Coolify. Photos on Coolify starts: one-shot services such as Immich's postgres init now keep `restart: "no"`, so Coolify no longer restarts them in a loop and blocks the server.

- Fix: the owner can sign in to a Basement Marketplace (Coolify) with Pocket ID. The root admin is now linked to the owner's signed Pocket ID subject, so sign-in no longer fails on the unverified owner email, and Coolify never links an account by email alone. Pocket ID sign-in creates no other Coolify accounts and joins nobody to the root team.

- Add: Runtipi is an explicit, non-default Marketplace alternative (`stackkit init --use-case marketplace --use-case-alternative marketplace=runtipi`). The native owner installs the pinned Runtipi 4.10.2 behind the Kit router and Pocket ID forward-auth. Coolify stays the default; Runtipi has no compute tier or support claim yet. Fix: Runtipi settings carry `trustedProxyIps` as the string upstream requires.

- Fix: `stackkit verify` and `stackkit drift detect` again check the OpenTofu state root of every workload. Only the natively executed Marketplace installation is exempt, so a missing, tampered or foreign root is reported again.

- Fix: a Basement Marketplace installs completely. Coolify now reaches the node's Pocket ID issuer through the host gateway, as the other home applications do, so its sign-in setup no longer stops at issuer discovery. `stackkit verify` no longer expects an OpenTofu state root for the natively executed Marketplace.

- Add: Full Local bundle commands authenticate tools, container images and the small Ollama coding model for offline import through native initialization. Canonical intent keeps the profile and bundle reference; owned containers use homelab destination rules and local OpenTelemetry collection. After a host or Docker restart, recover through guarded Apply. Signed full-installation and complete J3 qualification remain pending.

- Fix: recovery and historical Apply custody authenticate the full retained artifact set against the original signed result, including artifact-only outputs omitted from the executor request. Changed content, owner metadata or missing artifacts fail verification instead of inheriting prior execution evidence.

- Add: the Private AI use case installs Qdrant as the vector database (`stackkit init --use-case ai --use-case-capability ai.vectors=qdrant`). It joins the private AI network, keeps its data in backed-up persistent storage, enforces an API key from custody (`api-key`), and wires itself into Open WebUI and AnythingLLM (bge-m3 embeddings via Ollama). The owner pulls bge-m3 once; existing vectors are not migrated. AnythingLLM no longer pins LanceDB in its base environment.

- Add: native CLI Apply and recovery record the observed executable SHA-256 in the existing Owner/member-signed result. Original-program inspection uses the same content-addressed evidence store, exact generation binding and signature checks, and refuses missing or non-CLI provenance instead of guessing from a version. Existing results remain readable without retroactive executable claims; a process hash alone does not establish a private candidate archive or index identity.

- Add: native selected-application transfer commands export encrypted data and credentials for one pinned receiving node, preserve metadata and quiesce selected stateless companions. Migration holds the source stopped until signed destination readback and canonical source retirement, retaining source data. Advanced source retirement requires an exact Techstack capability recorded in the same signed snapshot journal; Advanced receiving activation and transfers containing only stateless workloads remain refused. Installed two-node acceptance is still required before qualifying this CLI artifact.

- Add: retained-data removal candidates accept `--expected-spec-hash` and refuse a changed native baseline before authoring. This flag requires `--candidate-output` and never authorizes runtime deletion. The producing release catalog advertises `retainedRemovalCandidates` for managed clients; older release catalogs remain unsupported.

- Add: selected Coolify project or application relocation retains source data and journals exact transfer identity, source restart fences and destination effects. Managed abort requires verified no-effects destination evidence before source resume; uncertain destination effects retain the move fence. Real two-server runtime acceptance remains required before qualifying the new CLI artifact.

- Add: an explicit internal Preview candidate verifier binds offline GitHub timestamp attestations to the exact source, workflow run and reviewed trust roots. Public release verification keeps its existing policy. The shared root-check helper accepts a separate preview-candidate purpose; installation and retained-source admission require the existing signed Guard binding.

- Fix: optional application removal now retires its desired selection after verified runtime removal, so later Apply does not reinstall it. `remove --use-case` retires the complete selected catalog composition in one intent update, retaining data by default. Advanced change sets remove baseline-only local workloads through their existing runtime owners before candidate adoption under the mandatory rollback checkpoint; per-node change-set receipts list only local Terramate stacks.

- Add: incremental native use-case configuration (`use-cases configure`, alias `update`), explicit alternatives, runtime adapters and module profiles for additions, and Foundation capability configuration. Changes retain unrelated applications, routes, data and selections. Advanced and multi-node authoring writes a separate candidate for the existing Techstack change-set lifecycle; it never replaces the active managed baseline or starts an executor.

- Change: the public repository carries one community kit: a contribution path with Developer Certificate of Origin sign-off (`git commit -s`), a security policy with GitHub private vulnerability reporting (acknowledgement within 48 hours and a fix or mitigation plan for high and critical findings within 14 days, as targets; fixes go to the latest release of each release channel), support routes, the Code of Conduct, the bug form, and an issue chooser that sends ideas and questions to this repository's Discussions until the kombify hub exists. The feature request form is replaced by Discussions, and the pull request notice and README describe the same path.
- Fix: `stackkit remove --workload basement-core` removes the Basement core through the canonical Owner-signed, data-disposition-aware native path, for the native Compose, OpenTofu and Terramate units. It previously refused the kit-core workload (no application-adapter binding), and `stackkit remove --workload` refused every workload of a node applied locally with `--local-execution-channel`, because that Apply result records no execution channel; the explicit channel must still equal the workspace Owner binding. Containers and project networks are removed; named volumes are kept unless `--delete-data` is set; removal refuses while another StackKits workload still runs beside the Core.
- Fix: the public release archives build again. `coolify-mirror` returns to `github.com/charmbracelet/bubbles` v1.0.0, which its `internal/ui` and `huh` v1 import; the v2 require broke the v0.54.6 Publish OSS archive build, and Renovate no longer proposes Charm majors for this module.
- Fix: a managed `kombify.me` Cloud Kit without a PaaS (the standalone Cloud core) now serves its public routes from the delivered Cloudflare Origin CA certificate in Advanced mode, as the Cloud core with Coolify already did (ADR-0047). Its routers no longer request Let's Encrypt certificates, and public TLS verification on the node no longer fails with `x509: certificate signed by unknown authority` after Techstack installs the origin certificate. Standard Mode and custom domains keep ACME.
- Fix: the public release archives build again. `coolify-mirror` returns to `github.com/charmbracelet/bubbletea` v1.3.10, which its `bubbles` v1 and `huh` v1 dependencies import; the v2 require broke the v0.54.5 Publish OSS archive build, and Renovate no longer proposes that major for this module.
- Fix: recovering a prior release after a failed `stackkit upgrade` or Advanced rollback of an OpenTofu generation now runs the OpenTofu and provider mirror shipped in that release's own verified archive from workspace release custody, instead of this installation's OpenTofu. Recovery fails closed when that archive cannot be verified or differs from the checkpoint's release.
- Security: Files with Cloudreve no longer lets anyone other than the owner open share links. Setup, household provisioning and the Files sign-in handoff remove the share-link permission from every non-admin Cloudreve group, closing a share-link exposure for signed-in household members until a fixed Cloudreve release can be pinned. Owners still reach all of their own files.
- Fix: the registry snapshot no longer drops applications that share a URL slot. A new `applications` projection carries guide URL, clients and vendor once per application (tool name), so OpenCloud and Nextcloud keep their own presentation facts next to Cloudreve; the `files` service records them as `alternatives` and keeps Cloudreve as its default tool.
- Security: Files with Cloudreve now always stays behind the TinyAuth sign-in. Generation refuses a Cloudreve Files route without forward-auth, and the v1 compatibility template refuses Cloudreve Files when TinyAuth is disabled. This is an interim safeguard until a patched Files runtime is admitted.
- Fix: the kit-owned WireGuard overlay interface now actually comes up. `sudo stackkit device overlay up` installs the rendered configuration as `/etc/wireguard/wg-stackkit.conf`, starts and enables `wg-quick@wg-stackkit` so the interface returns after a reboot, resyncs the peers of a running interface in place, and verifies the interface holds the node key from local custody. It fails closed with the fixing step when the kernel cannot create a WireGuard link, wireguard-tools or systemd are missing, or it is not run as root. `device overlay bind` and `device revoke` apply the changed peer set to a running interface immediately, so a revoked device loses overlay access at once. Previously only `device overlay render` existed and no step created the interface.

- Fix: `stackkit upgrade` works across a change of the bundled OpenTofu provider set (for example v0.48 to v0.54.x). Each release it runs (source, target, and the prior release on rollback) now runs on a provider mirror that carries its own manifest. That is the installation mirror when the manifests match. Otherwise it is a verified copy of the release's own mirror, kept under `.stackkit/provider-mirrors/sha256-<manifest digest>`. Before each release runs, its workspace OpenTofu roots are rebound to that mirror. A kept mirror that no longer verifies is refused with an operator message, never repaired in place.

- Fix: the Basement Core LAN DNS resolver now uses the multi-arch `klutchell/unbound:1.26.1` index (linux/amd64, linux/arm64, linux/arm/v7, linux/arm/v6) instead of the amd64-only `mvance/unbound:1.22.0`, so default LAN DNS also starts on arm64 hosts such as a Raspberry Pi. The site zone is mounted into `/etc/unbound/custom.conf.d`; the former config volume `lan-dns-data` is no longer used and can be removed.
- Change: Advanced capability verification uses the released runtime-contracts codec while retaining the local issuer pin, Owner trust, scope, trusted time and denial codes. Generic Owner-approved identity-projection keys remain supported.
- Development: the canonical build checks public imports and scans its freshly built CLI once. Standalone release callers retain their independent public-boundary build.

- Fix: new compatible use cases reuse the platform selected through Marketplace. Explicit runtime adapters and existing workloads keep their recorded managers; installations without a compatible selected platform retain the catalog's Compose default. New Marketplace intent carries its required TLS minimum through generation.

- Fix: Dokploy deployment operations retain the returned compose identity, require the recorded identity for updates, and refuse automatic retry or fallback after a create may have committed. Status validates placement and the last recorded deployment state only; it does not certify the latest queued apply or application health. Full v2 lifecycle acceptance remains separate work.

- Fix: Coolify's node-owned Marketplace installation recipe now renders with Basement's default OpenTofu target as well as Compose. The existing native bootstrap keeps owner custody and routing; provider-target parity and current-pin PaaS lifecycle acceptance remain separate gates.

- Change: `stackkit feasibility` reports an application data binding without a declared budget (`DATA_CAPACITY_INTENT_MISSING`) as an advisory on its node instead of making the workload `unknown`. Without a budget there is no data demand to miss: the host floor still counts storage, and a declared budget that does not fit stays `infeasible` (`DATA_CAPACITY_UNSATISFIED`). Catalog-default StackSpecs declare no data budget, so before this change every data-bearing workload in them was `unknown`.

- Add: Home device enrollment as a State Console ceremony. The State Console links to the local owner step-up page in `device-enroll` mode; after a fresh PocketID passkey step-up it issues a single-use pairing code and shows it with a QR code carrying the enrollment URL, TLS server name and step-ca root fingerprint. `stackkit-server --home-enroll-listen` serves `POST /api/v1/identity/home/enroll` only on the dedicated LAN listener `stackkit-server-home-enroll` (TLS 1.3, port 9443, node site address, step-ca issued server certificate); admission uses the connection's peer address, never forwarded headers, and the same route on any other listener is refused. A fresh, unused code from the home network yields a step-ca device certificate for the device's own key.

- Add: `stackkit verify --notify` sends the delivery check to every declared owner notification channel after a successful verify, records the per-channel receipts and fails verify when a declared channel does not receive it; an undeclared channel reports `not-configured`.

- Add: per-agent StackKits MCP credentials and per-call write approval. `stackkit agent credential mint|list|rotate|revoke` and `stackkit agent approval list|approve|deny` (owner shell only, no MCP tool) manage digest-only credentials in `.stackkit/mcp/agents.json`; revoking one denies that agent on its next request. A mutating MCP call under an agent credential replaces `STACKKIT_MCP_ALLOW_WRITE` with a server-verified, single-use owner approval bound to the agent, operation and exact arguments.

- Change: MCP hardening from the 0.44/0.45 pre-release review. Breaking for `stackkit-server`: the API key is no longer accepted at `POST /mcp` (use the dedicated MCP token via `STACKKIT_MCP_TOKEN`/`STACKKIT_MCP_TOKEN_FILE`/`--mcp-token`); migrate MCP clients to send `Authorization: Bearer <mcp-token>`. `GET /openmcp.json` without that token now returns only identity, transport and credential metadata, and the full tool/resource/prompt inventory needs the token. MCP discovery and list results are cached `private`, `/mcp` answers `application/json`, and `*_file` arguments of read-only operations must stay inside the workspace (symlinks out of it are refused).

- Fix: a failed `stackkit backup restore activate` now names its outcome and step in `reasonCode` (for example `restore_activation_recovered_in_runtime_start_started` or `restore_activation_not_started_at_safety_snapshot`) instead of the generic `activate_failed`; the message is unchanged.

- Add: `stackkit wallet-item remove` opens a `wallet-item-remove` delivery, signed by the pinned delivering authority (the kombify Wallet), and deletes every version of the named item from the node's local custody. It releases nothing; an unsigned removal is refused like every Wallet operation.

- Preserve newer Builder profile choices when an older assessment finishes; carry the explicit local owner email and target Inventory through the native CLI handoff.

- Add kit-bound `use-cases pick --kit` previews with CUE standard footprints and running capacity guidance for the local host or an explicit Inventory node; preserve unknown facts and the legacy installer selection.

- Change: The Private AI bundle "My private ChatGPT" is now "My private Chat", so the setup no longer carries another company's brand.

- Add: a choice option can say how much server memory it needs (`minMemoryGb`) and whether it needs a GPU (`needsAccelerator`). Private AI `model-size` carries 8, 16 and 32 GB (large also a GPU) and names its model in the note, so a consumer that knows the server recommends the size that fits.

- Fix: a choice option can carry its own `realization`. Private AI's `inference-location` stays recorded, but its default `local` is marked `install`, so consumers no longer show the installed default as "saved for later".

- Change: Private AI bundles follow what people want to do with AI: My local AI, My private ChatGPT, Creative studio (no GPU condition) and My personal assistant, each with a goal sentence and `examples`. A module may sit in several bundles (web search); speech, agent harness and agent control plane sit in none and setup no longer offers them.

- Add: ComfyUI without a GPU. The `ai` setting `comfyui-api-nodes` (`ai-image-video` workload setting, off by default) removes only `--disable-api-nodes` so ComfyUI can generate through external providers with the owner's own Comfy.org account; custom nodes stay off, StackKits stores no credential, and use may cost money on the provider account. The `image-video` option note now says it works on CPU, GPU or external providers; the renderer admits exactly the governed command with or without that flag (plus `--cpu` without a GPU).

- Show current-selection resource fit in the State Console from the central native assessment: observed capacity, minimum, reservation, recommendation and advice per node; discard stale replies and localize six catalogs.

- Add: Private AI model manager. The `ai` workload declares the setup action `ollama-models`: `stackkit setup ai --owner-approve` lists, pulls and removes models in the node's Ollama through the fixed Compose exec contract. A pull is closed to the reviewed model-pack tags, needs the model's license typed (`Apache-2.0`), is refused when the models volume lacks the declared size plus a margin (or its size or free space is unknown), streams Ollama's progress, honours cancellation and must show in `ollama list` afterwards; remove only removes an installed model. The run is recorded in the setup lifecycle.

- Bind Remote low/standard/high compute envelopes to Guacamole and guacd without multiplying module allocation; preserve retained v2 limits and reuse measured demand in common CLI/Console fit.

- Add: Private AI model router. The `observability` module is now "Model router and API access" and installs LiteLLM (`ghcr.io/berriai/litellm:v1.105.0`, digest-pinned, no database) as the optional add-on workload `ai-gateway=litellm` (`--use-case-capability ai.observability=litellm`): one OpenAI-compatible endpoint for the node's Ollama models, guarded by the master key from owner custody (`stackkit secrets reveal --workload ai-gateway --slot master-key`). The route is https, local or remote-private only, uses LiteLLM's own key check instead of the kit login, and Cloud Kit gives it no route; the admin UI is off and there is no egress. It is not on by default. Initial authoring now gives a workload that holds no data its private route without a data binding; a data-holding workload still needs one. Langfuse stays recorded.

- Add: use-case bundles. A catalog entry can group its capability modules into `bundles` (`#UseCaseBundle`) for consumer surfaces; turning a bundle on selects its `defaults` through the existing `--use-case-capability` authoring, so StackSpec, resolver and workloads are unchanged. Private AI declares five bundles: Models and access (required), Chat and knowledge (default), Creative studio (recommended with a GPU), Voice, and Assistant and agents (advanced, needs `runsc`). The default composition stays Ollama plus Open WebUI.

- Bind Network low/standard/high native allocations to the selected compute profile; reuse measured demand in common CLI/Console capacity guidance and preserve retained v2 limits.

- Verify installed Network selected-client DNS policy through native setup; reactivate only AdGuard to restore declarative protection after UI edits.

- **Explicit live-only ntfy notifications**: add an optional pinned relay and native live-delivery/no-replay setup check through the existing local lifecycle; private admin access, no SQL or invented application login, and durable push prerequisites remain explicit.

- **Native plan capacity guidance**: show per-node demand, observed capacity, fit verdicts and advice from the existing engine after generation verification; unknowns stay unknown and JSON/admission stay unchanged.

- Add: Remote module resource demand now uses an observed Guacamole and guacd footprint during a real RDP input/reconnect flow. The same existing capacity calculation consumes the measured facts; experimental maturity and the unverified high-profile benefit remain unchanged.

- Fix: the legacy v1 spec path no longer assumes Coolify. An omitted `paas` now selects no platform (ADR-0049), the reverse proxy stays the StackKits router, and apps that need a platform adapter are refused until `paas` is named explicitly; no platform flag is enabled by default.

- Fix: MQTT compute-profile descriptions now match the shared broker configuration. Distinct CPU/RAM allocations preserve the same messaging behavior; a measured benefit of the high profile remains unverified.

- Add: Nextcloud, Home Assistant, Cloudreve and Uptime Kuma carry `dashboard.vendor` (name, website, docs, SPDX license, vendor-linked support), and Nextcloud and Home Assistant carry their vendor-published `dashboard.clients` (store entries and the Nextcloud desktop install page). Only vendor-verified URLs.

- Add: Private AI can offer an external OpenAI-compatible provider (OpenAI, Mistral, Groq, OpenRouter, a self-hosted gateway) in Open WebUI next to the node's Ollama, with the API key from the owner's kombify Wallet. The Wallet seals the `ai_credential` item to the node (`stackkit wallet-item import`); `stackkit setup ai-provider --base-url <https URL> --tenant-ref <tenant> --wallet-item <item>` binds the key slot to that item and sets the `external-provider` setting. The local custody keeps only the owner-signed binding, never the key: every apply resolves the newest delivered version, so an imported rotation takes effect on the next apply, and Apply fails closed when the item is not on the node. The bundle carries the base URL and an opaque key reference; Open WebUI gets egress only while a provider is set. `--disable` removes the setting and the binding. AnythingLLM does not take an external provider yet.
- Add: Private AI model packs install. The `ai` settings `model-pack-general`, `model-pack-coding`, `model-pack-vision` and `model-size` (small, medium, large) are now `install` for the Open WebUI chat module: Apply pulls each selected pack into Ollama with a one-shot client (`qwen3.5:4b|9b|27b`, `qwen2.5-coder:1.5b|7b`/`qwen3-coder:30b`, `qwen3-vl:4b|8b|32b`), skips a model Ollama already has and requires it in `/api/tags` afterwards; a failed pull fails the Apply. Without the settings nothing is pulled. With `ai.chat=anythingllm` the settings are refused. `inference-location` stays recorded.

- Fix: the next release is cut as 0.53.0. Delivery accepts PATCH 0 through 9 only, so the prepared 0.52.10 could not publish; the 0.52 line ends at 0.52.9 and carries its changes into 0.53.0.

- Fix: the public export no longer carries an internal product name. The shared contract library words the affected apisurface comment neutrally (go-common 0.7.11), and the allowlists project the new runtime executor and apply validation files, so the exact-source public release publishes again.

- Add: a service's `dashboard.clients` lists its official end-user clients, each a platform (`android`, `ios`, `windows`, `macos`, `linux`), a kind (`store` or `download`) and an https URL. The field flows from the module contract through the registry snapshot and the generated tool catalog; Immich, Jellyfin and Vaultwarden carry their vendor-published store entries and installers. Only vendor URLs belong here, never mirrors.

- Add: a service's `dashboard.vendor` describes the upstream project behind an application: name, website, the vendor's own documentation, an SPDX license and where users can support the developers (`donate`, `sponsor` or `purchase` links). It flows through the registry snapshot and the generated tool catalog like `clients`; Immich, Jellyfin and Vaultwarden carry vendor-verified values.

- Add: sealed host delivery carries Wallet items and SSH access, not only backup targets. `pkg/hostdelivery` adds the operations `wallet-item-import`, `wallet-item-rotate` (64 KiB each), `ssh-ca-trust`, `ssh-ca-revoke` and `ssh-host-certificate` (16 KiB, as the backup operations keep); these need an Ed25519 envelope signature by the delivering authority key the node pins with `stackkit host delivery recipient --authority-key`, because HPKE alone does not authenticate the sender. `--rotate` re-enrolls the node under the next recipient generation: the previous key opens only deliveries issued before the rotation, for at most their 15-minute lifetime, and is then destroyed. `stackkit wallet-item import` stores an item encrypted in local custody by reference and version (a rotation removes older versions) and `wallet-item status` lists references and versions only. `stackkit host delivery detach` stops every delivery until re-enrollment and lists the delivered secrets to rotate, never a value. `stackkit host ssh apply` installs the owner's user CA as `TrustedUserCAKeys` with one `AuthorizedPrincipalsFile` per local user, revokes it at once (never rolled back; a failed sshd reload is recorded as cleanup pending), and installs a host certificate beside the host key it certifies, only when it names the host and is valid; sshd reloads only after `sshd -t`. `host security verify` reports `ssh.user_ca_trust` and `ssh.host_certificate` once SSH access was delivered, and `host security repair` reinstalls it from custody. Existing backup-target deliveries, recipient statements and node custody files keep working unchanged.

- Add: opt-in kombify notify for Smart Home. With the `kombify-notify` workload setting on, Home Assistant gets a `notify.kombify` target that posts the automation author's text (at most 280 characters, audience me, household or one member) to the node's local Techstack agent for the Companion Feed. Apply creates the bearer token once in `.stackkit/kombify-notify/token` (owner-only, never rotated by a re-apply) and publishes the container-network address the agent must bind in `.stackkit/kombify-notify/listen`; Home Assistant receives the token only through an owner-only `secrets.yaml` beside the generated platform file. Off by default; with it off, nothing is rendered and the Home Assistant baseline is unchanged.

- Add: exact public releases can be retained in an explicit persistent cache with archive, signed index and installed CLI verification. Original-release restore recovery can use this cache offline when the workspace cache is absent; missing or altered retained evidence is refused without online fallback.

- Fix: an upgraded CLI can recover an interrupted restore through the exact original public release, verified against its admitted archive and signed release index. It preserves the original Owner journal and verifies the persisted recovery result before reporting success; a missing or mismatched artifact is refused.

- Fix: restore activation accepts an expected Plan hash and rechecks current Plan/Apply authority under the lifecycle lock before holding applications, taking a safety snapshot or changing live data. Recovery checks that hash against the original signed journal. Failed preparation releases application holds before unlocking; standalone owners may still omit the hash.

- Fix: restore activation restarts native OpenTofu-managed containers without replacing them, preserving their identities and ordinary next-Apply convergence. Runtime execution is bound to the recovery graph's configuration and encrypted state; historical signed snapshots reconstruct that binding from authenticated retained configuration and reject ambiguous or substituted evidence before mutation.

- Fix: native host inventory recognizes systemd's `amazon` virtualization label as KVM for EC2 Nitro, so generation and backup operations no longer reject those hosts as an unsupported virtualization class.

- Fix: `backup status` lists older owner-authenticated recovery points with their snapshot anchor IDs and capture times, so an owner can select an earlier backup for the existing restore flow. Recorded history remains distinct from current repository availability and successful restoration.

- Fix: an Advanced Apply whose managed kombify.me origin certificate is missing no longer fails. Public TLS used to wait three minutes for an ACME certificate the origin-certificate router can never request, then failed the whole Apply although the core was running. A managed route whose router has no ACME resolver and whose host no installed origin certificate covers now ends the wait at once. The Apply completes as `completed_degraded`, with the public TLS unit `degraded`, class `origin_certificate_missing` and retryable (ADR-0047 "Degraded completion"). The next `stackkit apply` after `stackkit advanced origin-certificate install` verifies public TLS again. Custom domains, Standard Mode, expired or wrongly presented origin certificates and every other failure still fail the Apply.

- Add: Game platforms. Calagopus is the recommended Game platform for new installations; Pelican (upstream beta) and Pterodactyl stay selectable with `--use-case-alternative game=pelican|pterodactyl` (ADR-0048). An installation keeps the platform its StackSpec records. Each platform installs its Panel and Wings node daemon, converges the owner, node, curated Eggs and custody-derived keys without the web installer, and serves the live console through the Panel origin. On Calagopus the owner's client key carries only server read, power, console and file permissions, and Wings runs without its host-network firewall helper. `stackkit setup game`, `stackkit game list|power|allow` and the backup hold work the same on every platform.

- Add: home network move. A Basement server set up in one network and carried to another (new DHCP address, gateway or subnet, cable or WiFi) re-binds itself. `stackkit network status` reports the current address, interface, gateway, WiFi SSID and the addresses recorded in the LAN resolver custody and the inventory, with a `moved`/`in-place` verdict. `stackkit network rebind` re-issues the signed LAN resolver record for the new address (Owner-MAC'd and re-signed through a replayable journal, previous record kept as a backup), then regenerates and applies. `stackkit network watch enable|disable|status` installs a systemd timer that runs the rebind every minute with a lock and a five-minute back-off; a successful `stackkit apply` enables it best-effort on systemd hosts (opt out with `STACKKIT_NETWORK_WATCH=off`). `stackkit network wifi add|list|remove` pre-stages the destination WiFi before the move through NetworkManager or a netplan `wifis` drop-in, leaves ethernet DHCP untouched and never prints or stores the passphrase elsewhere. Before this, a moved server kept the old address in the resolver record and the Compose listeners, `lan-dns` could not start and every LAN name went dark.

- Fix: the host preflight namespace probe ran `unshare --mount --pid` without privilege, which fails on every host that restricts user namespaces (Ubuntu 24.04 default), so a non-root `curl -sSL https://base.stackkit.cc | sh` install was refused with `kernel-namespaces`. The probe now runs through non-interactive sudo and reports `unknown` when it cannot prove either way.

- Add: managed kombify.me origins take a Cloudflare Origin CA certificate instead of Let's Encrypt in Advanced mode (ADR-0047). The Terramate-generated Cloud core carries no ACME resolver for `kombify.me` and mounts the delivered certificate read-only from owner custody; managed workload routes follow once a certificate covers their host. Two capability-gated operations, `public-tls.origin-certificate.request` (the node generates an ECDSA P-256 key in custody and returns only the CSR) and `public-tls.origin-certificate.install` (verifies the delivered certificate against the pending node key, the requested hostnames and the Origin CA roots, then publishes it), are in the Advanced operations catalog. Standard Mode and custom domains keep ACME. Node probes of a managed route trust the Origin CA roots.

- Fix: `kit prepare-source-generation` explicitly caches and authenticates the historical release that authored a retained generation, then verifies its signed offline Owner/Apply evidence before returning preparation proof. The existing verified installer is reused without a full Upgrade or replacing the running release; Plan stays read-only and unchanged custody remains required before recipient renewal.

- Fix: explicit `plan --source-generation --json` preparation inspects an applied historical generation through its already installed attested source CLI and signed offline Owner/Apply evidence. Backup recipient renewal can use the same proof before the existing same-credentials rebind generates under the current compiler. Ordinary Plan, Apply, Restore and full Upgrade health gates stay unchanged; missing or changed source custody fails closed.

- Fix: the Advanced host pre-step no longer reports a freshly applied host as `drifted`. Its drift signal and the verify after a coordinated rollback's host repair judged every host-security control, so patch lag (`updates.pending_security`), a pending reboot and exposure that could not be judged (`exposure.published_ports`) failed the stack even though no apply or repair can make them true, and a rollback ended `advanced_rollback_not_converged`. `host security verify` takes `--drift-scope enforced` (default `all`, unchanged) so `--fail-on-drift` is decided only by the controls the baseline itself enforces; the pre-step passes it. The continuous controls are still observed and recorded in the evidence and the JSON output, and kombify Guard supervises them.

- Fix: the first Cloud Apply that selects `offsite-object-backup` initializes the Kopia repository in an empty managed bucket. The offsite owner only connected, so a fresh per-stack bucket failed with `Cloud offsite repository connection failed`. It now creates the repository when Kopia reports that the bound target holds none, and never on any other connect failure (rejected credentials, wrong passphrase, foreign repository). The owner errors for connect, source policy, snapshot and restore now carry Kopia's own redacted reason instead of only the fixed operation message.

- Add: sealed host delivery of the offsite backup target. `stackkit backup target recipient` creates the node's separate encryption recipient key and an Owner-signed, challenge-bound statement; `stackkit backup target import --sealed` opens an HPKE-sealed delivery from `pkg/hostdelivery` into the same encrypted local custody as plain import. The delivery is bound to tenant, Site/node, binding generation, operation, recipient key and a 15-minute expiry, and is consumed before use, so a wrong recipient, another node and a replay are denied. Techstack and any transport carry only ciphertext; the node still issues its own backup-target binding.

- Fix: a Cloud Apply that selects `offsite-object-backup` no longer fails on the router step. The nested runtime dispatcher invoked a child that carries only a backup-target binding at the wall clock instead of its sealed authorization instant, so go-common rejected it with `authorization_time: must equal the exact invocation instant` before any owner ran. The Cloud offsite-backup owner also accepts the resolved-plan metadata artifacts that both dispatcher layers deliver next to its own artifact, like every other node-local owner.

- Add: `pkg/federationbinding`, the public producer contract for the external Federation link binding, mirroring `pkg/backupbinding`. An external fabric authority such as Techstack builds the opaque, unsigned binding for one compiler-derived `inter-site-link` requirement (`Build`, `Validate`, `OpaqueReference`); the local Owner signs and adopts it with `stackkit federation binding adopt`. It creates no fabric, key, interface or endpoint. A test proves the local authority decodes, signs and imports what it builds.

- Docs: the compatibility matrix defines the Modern two-site target cell `modern-homelab-two-site-pve`, and `scripts/compat/import-managed-modern-evidence.mjs` imports Techstack Modern lane receipts. A phase blocked by an unbuilt owner is recorded as blocked and never counts as a pass. The Modern environment row stays unverified until a lane run is imported.

- Fix: Verify waits up to 90 seconds for a running standalone Compose workload's pending health check after Start or Restart, using observation only. Stopped, unhealthy, foreign-image and transport failures still fail immediately; cancellation and deadlines never repeat a service action.

- Fix: application service cards publish the same owner-controlled Start, Stop, Restart and Logs policy as the canonical standalone Compose controller, with its exact application project and component identity. Critical core services still deny Stop.

- Docs: the owner decision that Modern Advanced runs Techstack-only is recorded in ADR-0045. The `execution-channel-unbound` Apply refusal now names Techstack as the route for a node the standalone CLI cannot execute; behaviour is unchanged.

- Fix: Modern Homelab's initial StackSpec takes its generation target from the kit's default target instead of a hard-coded `compose`, so a later default switch also applies to new installs. The default stays `compose`, so behaviour is unchanged today.

- Fix: `stackkit plan` no longer reports Apply `ready` when a runtime target's Site/node has no execution channel on this host (Inventory `executionChannels` or the local custody binding). Apply readiness carries `execution-channel-unbound [node:…, site:…]`, and `stackkit apply` refuses with the same `execution_readiness_blocked` before it prepares the host. A standalone Modern Home owner therefore sees the unreachable Cloud node at plan time.

- Fix: `federation binding adopt` and `import` update the Inventory `generate` uses when `--inventory` is omitted (`.stackkit/inventory.yaml`, kept as YAML with its measured node facts) and read the plan from the StackSpec's output root. Adoption no longer leaves a second `inventory.json` that made every later command without `--inventory` fail as ambiguous.

- Feature: under the `terramate` generation target every host runs host preparation and host security as an ordered `host` pre-step stack of its Advanced Mode project (owner decision O1, ADR-0045 addendum A4). Change-set convergence, per-stack drift detection, drift reconcile and coordinated rollback run it through the pinned StackKits CLI (`host security verify` as the drift signal, `repair` as the reconcile, which still refuses a change that would cut the SSH management channel), and its recorded evidence is a signed control blob of the executor-state checkpoint. Standard Mode is unchanged.

- Fix: `backup status` no longer takes the exclusive output transaction lock. It only reads the repository and authenticated receipts, yet a periodic status observation (kombify Guard runs one beside owner operations) made a concurrent `backup run`, restore or apply fail with `output_transaction_busy`, reported as not retryable. Status now uses the same lock-free pending-transaction check as `plan` and `verify`; every mutation still owns the lock.

- Fix: the StackKits CLI evaluates the embedded Architecture v2 authority once per process and no longer re-evaluates the governed catalog or its concrete catalog projections at start. A command that previously held 1.3-1.6 GB (and grew by about 0.7 GB for every additional internal service construction) now peaks near 0.2 GB, so `backup run`, `apply` and the Guard's status probes no longer exhaust a 3 GiB Core Lite host.

- Fix: `init --preinstalled-manifest` re-verifies the packaged release and neutral cache on retries, then resumes only the same canonical StackSpec intent. Dirty targets without that intent and requested replacements remain refused before Owner custody is written.

- Fix: backup runs with an explicit S3 target reject mismatched or unproven connected repository identities before snapshotting. Matching targets remain reusable; validation preserves literal prefixes and never automatically switches repositories.

- Fix: backup status reports failed saved runs, corrupt state and interrupted runs as failed instead of verified, while keeping successful status queries HTTP 200 and preserving backup failure details.

- Fix: published container images stamp both the CLI and server with the exact release version, public source commit and UTC build date, so CLI identity and health no longer report development defaults.

- Fix: Basement and Cloud installer summaries print shell-quoted removal commands for the actual workspace and explain whole-host StackKits application-volume deletion and explicit unattended consent. The installation guide documents the data-retaining targeted workload alternative.

- Fix: `stackkit user owner activate --owner-approve` now mints a fresh one-time passkey activation link on every approved call and retires the previously issued link first. An owner who opened the earlier link without registering a passkey is no longer handed the consumed code until the 24-hour enrollment expires, and at most one owner activation link stays redeemable.

- Fix: re-running the Cloud installer (`cloud.stackkit.cc`, and the Cloud path of `base.stackkit.cc`) on an interrupted workspace works from any directory: host preparation runs inside the workspace and its failure stops the install. The installer resolves the plan again for the prepared host instead of reusing one resolved before Docker was installed, which Apply rejected as `binding_mismatch`. SSH hints name the workspace owner account, and the retry hint re-runs the installer that was used.

- Fix: Cloud application sign-in resolves the unchanged PocketID issuer directly to the router on its plan-selected Docker network. This avoids host-gateway TCP timeouts while retaining certificate verification, public issuer identity and route access policies; Basement keeps its existing host-gateway path.

- Fix: Vault owner setup configures PocketID's verified-TLS SMTP delivery from private owner custody, allows an authorized SMTP sender different from the owner recipient, and records the exact owner's real email-confirmation state. Native Vault sign-in remains pending until the owner consumes PocketID's mailed token in their own session; StackKits never presets the verified claim.

- Fix: Media owner setup accepts Jellyfin's alternate UUID text form for existing SSO account links while keeping subjects and identities exact.

- Fix: Cloud public TLS verification runs after workload owners publish their HTTPS routes. Fresh Apply no longer waits for Vault's router before the Vault workload has executed; certificate validation and recovery-authority expiry remain enforced.

- Fix: Smart Home's Home Assistant OIDC configuration now uses the exact pinned 1.2.1 schema and retains its secure PKCE default, so the packaged authentication provider starts successfully.

- Fix: Media owner setup accepts Jellyfin SSO's omitted nullable redirect-port override as the same unset policy it submitted. A concrete override is still cleared and every other governed OIDC field remains exact.

- Fix: successful Files household account provisioning now remains successful when Cloudreve's structured setup result crosses the HTTP adapter's `error` boundary. Real Cloudreve failures and privileged-group refusals still propagate unchanged.

- Fixed: `stackkit service restart` accepts `--expected-plan-hash` and compares it with the applied plan under the same lifecycle lock immediately before restarting the service. When they differ, nothing is restarted and the command refuses with `restart_plan_changed` (`retryable: false`).

- Changed: on a server with a bound off-site target, `stackkit backup run` (without `--scheduled`) now also copies the data off site and reports it as `offsite` in the result. If the local snapshot succeeds and the copy fails, the command exits non-zero with `backup_offsite_copy_failed`; a retry with the same operation ID copies again without a second local snapshot. A busy node is waited for up to 10 minutes.

- Fixed: verified release archives download through a separate long-body client with a 30 s stalled-read guard while metadata requests keep their 30 s timeout. Pocket ID owner enrollment accepts only the custody-derived `id.<domain>` sign-in host (including the subdomain-prefix rule) or a lowercase key-bound `h<24 hex>.kombifyid.com` site, refusing uppercase, empty-domain and foreign hosts.

- Mail can now initialize Stalwart alone on a dedicated Cloud node. Roundcube remains the default. Both Coolify trust modes require the cookie scrubber. CLI and MCP now list the same four operations and report public scope names in `agentScopes` instead of `agentToken.scopes`.

- Added owner-reviewed enrollment, withdrawal and fresh enrollment for managed Home Assistant. The local key stays on the server. On a supported version the owner can also approve setup of a missing MCP Server with Assist. Each agent still needs its own permission.

- Changed: public Windows CLI archives are Authenticode-signed before publish. `publish-oss.yml` signs `stackkit.exe`, `stackkit-server.exe`, `stackkit-mcp.exe` and `stackkit-content-bridge.exe` inside the Windows amd64 zips and refreshes `checksums.txt`. `tofu.exe` and `terramate.exe` stay unsigned.

- Fixed: a StackSpec with a non-local privileged access policy and no owner opt-in is refused with `privileged_route_owner_decision_required` and the affected access policy identifiers. The access requirements are unchanged; a refusal never edits the specification.

- Existing Home Assistant adoption is dispatchable as `application.home-graph.adopt`; confirmed decisions converge before leader changes, populated registries stay observed, and HA-leading synchronization returns a graph mirror.

- Added: catalog operation `application.home-graph.loxone-import` (read-only, `stackkit setup loxone-import --credential-file .stackkit/loxone-credential.json --graph-file {homeGraphDocumentFile} --json`) and the result schema `stackkit.loxone-import-result/v1`, so Techstack can dispatch the Loxone import on a managed node. The Miniserver credential stays a node file and is never part of the dispatch.

- Added: the Marketplace Coolify updates as one application, independent of a StackKits release. `stackkit use-cases upgrade marketplace --to <release> [--digest sha256:... --accept-untested] --owner-approve --apply` moves Coolify to a later 4.x release: tested is the catalog pin (4.7.5), anything else needs its exact digest and the Owner's accept-untested. The checkpoint stops the installation, retains and reads back its eight volumes (Coolify's PostgreSQL database included) and retains its private runtime files (`coolify.env` with `APP_KEY`, `custody.json` with the API token and server identity, the SSH key, Compose recipe and trust files) as operation-bound 0600 copies whose digests the owner-signed release record keeps (`runtimeFiles`). Apply starts the selected Coolify image only under that open record and with those files unchanged, then re-runs the admin, Pocket ID and API token bootstrap with its readback; a failed generate, apply or verify restores the database and the runtime files together and starts the prior digest again. Outcomes are the existing `updated`, `rolled_back`, `rollback_failed` (with the `--rollback <operation-id>` restore command) and `refused` with `reason_code`. The plan compiler admits the `release` setting for this native installation, which has no runtime adapter, and its recipe carries the selected pin; PostgreSQL 15 and Redis 7 stay with the StackKits release. A StackKits upgrade now refuses any move of Coolify to an earlier release (before: only 4.7 to 4.4), so an applied override is never undone onto migrated data. On a Techstack-managed node the existing `application-release.update` capability (use case `marketplace`) admits it. The application-releases feed carries Coolify's GitHub security advisories for the Marketplace entry (`catalogModule` `stackkits-marketplace-coolify-runtime`).
- Changed: Marketplace runs Coolify 4.7.5 (digest-pinned, `AUTOUPDATE=false`) instead of 4.4.6. An existing installation moves to it through the checkpointed `stackkit upgrade`; a checkpoint never moves Coolify 4.7 back to 4.4. The Store control's qualified Coolify files are requalified at 4.7.5.
- Changed: the node's Coolify API token `stackkit-node-marketplace` holds `read`, `write`, `deploy` and `delete` (Coolify 4.6 made deletes a separate ability), on the root team without project scope, and never `root`. An Apply whose token holds another grant, such as every 4.4.6 installation, rolls it: the token keeps its ID and gets the grant and a new secret that StackKits saves before the roll, so an interrupted roll resumes. A token paused in Coolify, or one that no longer matches custody, fails the Apply closed. The Apply result reports the read-back grant (`apiTokenAbilities`, `apiTokenTeamWide`, `apiTokenRolled`).
- Security: Marketplace's Pocket ID client admits only `owners` and `admins`; other household users are refused at Pocket ID (it admitted every household member before, whom Coolify then refused). Each Apply reads the binding back, as it now does for every owner- or admin-only application client.
- Fixed: the Marketplace bootstrap no longer runs Coolify's development `DatabaseSeeder` when the root admin is missing, only its `RootUserSeeder`, whose output no longer corrupts the bootstrap answer.
- Fixed: the steps after the Marketplace admin bootstrap (API readback, private UI check, own-host SSH login and Coolify's server validation) retry within a bound instead of failing on the first answer of a freshly started Coolify, and every failure after the bootstrap names its step (`Marketplace step api-readback|image-pin|private-ui|own-host-ssh-login|own-host-ssh-ready|own-host-ssh failed`).

- Fixed: an own application with outbound Internet (techstack.own-application/v2, and every container taken over with Stack it that keeps outbound) comes back after a host reboot instead of staying down until a reviewed update. Each reviewed start also writes its applied snapshot to root-only `/var/lib/stackkit-own-egress/` and enables a persistent, hardened `stackkit-own-restore-<id>.service`, which runs only a root-owned kit executable in root-owned, protected directories. Until a start has completed in the running boot, the unit reads the signed operation record, requires the same reviewed ruleset and rule definition on the freshly observed host and a fresh egress echo, re-applies the two nftables tables, requires the resulting receipt to equal the signed one and the managed bridge to exist, and only then lets the watcher start the container. Docker still never starts it (`restart: "no"`). A failed attempt keeps it stopped and the next attempt starts 30 seconds after it ends, without limit. A table flushed after a completed start is still never reinstalled in that boot, and `stop` disables the restore so a stopped application stays stopped. The firewall definition digest changes, so a pending review must be repeated.

- Changed: an own application taken over with Stack it keeps its published host ports also without outbound Internet (`--no-outbound`, or a v4 document without `outboundInternet`); before, those ports were dropped and v4 refused `publishedPorts` without `outboundInternet`. Such an application runs on the same managed firewall bridge (fixed MAC, IPv6 off, `restart: "no"`, kit watcher, boot-time restore) with an ingress-only ruleset: everything the bridge sources is dropped except conntrack replies from the application, so it answers its published ports, routers and readiness probe and starts nothing itself. It needs no uplink, gateway or Me egress echo, also starts and restores on an offline host, and keeps the original bind addresses (`127.0.0.1` stays local). Firewalled now means outbound Internet or published ports for review, start, stop, removal, backup resume (`firewalled` in the backup application runtime) and kit rollback. The firewall definition digest changes again, so a pending review must be repeated.
- Changed: the boot-time restore unit of a firewalled own application needs systemd 244 or newer (`Restart=on-failure` on a oneshot unit); an older systemd refuses the start with `systemd_too_old`. A refusal no retry can change (missing, pending or stopped signed record, changed rule definition or applied receipt, or host network facts that still differ 5 minutes after boot) exits with status 78, which the unit's `RestartPreventExitStatus=78` keeps from retrying every 30 seconds; the application stays stopped until a reviewed update or start. A `multi-user.target.wants` link whose unit file is gone is removed instead of blocking `stop` and `remove`. The unit's executable is the stable installed kit path also after an in-place upgrade replaced the running file.

- Added: a daily application Watch feed at `https://assets.kombify.io/stackkits/applications/latest.json` (schema `stackkit.application-releases/v1`, dated copies `<YYYY-MM-DD>.json`, GitHub artifact attestation and SHA-256 receipt beside it). For every managed application it lists the newer upstream versions of the entry image within the same major and track, with the exact digest per platform, the upstream release notes link and release date where they exist, and whether the catalog already admits (tested) it, and the GitHub security advisories (and OSV records where coordinates exist) of its upstream project with severity, CVSS and each affected range paired with its fixed version, so a consumer checks the version an installation actually runs (`affectsCurrent` covers only the catalog pin). Each application carries dated evidence per source; an unreadable source leaves it `unverified` with no candidates. Techstack can notify about updates and known vulnerabilities without a StackKits release; nodes do not poll registries.

- `stackkit use-cases upgrade` updates one application to a newer release of its entry image independent of StackKits releases, for every catalog application, not only Vaultwarden: `--digest` with `--accept-untested` admits an untested stable release of the same image inside the module's release track (same major; `upstream.track: "patch"` in the module's `module.cue` keeps the minor; the catalog field `releaseTrack` is removed), re-resolved from its registry for the node platform; `--apply` runs checkpoint, generate, apply and live verify with automatic rollback and a JSON `update_outcome`; `--overrides` reports kept and superseded overrides. The workload `release` setting is now the exact override `{version, ref, digest, tested}` (the bare release name and its Configure descriptor are gone), and a StackKits default at or above an override supersedes it. Every workload admits the `release` setting without declaring it; Vaultwarden's own `release` input is removed (its renderer contract hash returns to `sha256:44226a82…`). Generation renders each module at its catalog default and records an applied override as `workload.releaseOverride` in the workload bundle; the Compose project, Verify and the Apply release guard run and check the override pin.

- Added: "Stack it" for any existing single container StackKits did not install (package 1). `stackkit app own --from-container <container>` runs `--phase inspect`, `plan`, `adopt` and `verify` and rebuilds the container as an own application (`techstack.own-application/v4`: the v2 form plus `adoptedFrom` and `publishedPorts`), so it gets digest-pinned update and rollback, volume backup, logs, stop and status. The plan rows each setting as kept, changed or refused, states that the container is recreated as a new container with its expected downtime, measures the one data source against free disk (at least twice its size) and returns a `planDigest`; adopt requires that digest and `--owner-approve`. Refused: Compose projects (later), user-defined networks shared with other containers, host or container networking, privileged mode, capabilities, devices, host namespaces, relaxed security profiles, the Docker socket, `/` or bind mounts outside `/srv`, `/opt`, `/data`, `/home`, `/mnt`, `/media`, more than one data mount, custom commands, user overrides and images without a registry digest. Every non-empty environment value moves into application-scoped encrypted secret custody and appears only by name (`--secret-env` classifies more names as credentials). Published host ports keep exactly their original host address; outbound Internet stays on through the managed host firewall when the original had it (`--no-outbound` drops it and the ports). Adopt stops the original (restart policy `no`), copies its data read-only with a checksum comparison using the installed backup helper, creates the application and requires signed status, answering published ports and a 2-minute restart-free window; any failure removes the new workload and starts the original (outcome `rolled_back`, or `rollback_failed`). The original is kept: `--restore-original` returns to it within 7 days and also recovers an interrupted adoption or a failed rollback, `--release-original` removes it on owner approval, nothing is deleted automatically. New lifecycle profile `own-application-adopted/v1` (`#OwnApplicationAdoptedLifecycle`), catalog operations `application.stack.plan`, `application.stack`, `application.stack.verify`, `application.stack.restore-original` and `application.stack.release-original`, and schemas `techstack-own-application-v4` and `stackkit-own-application-adoption-v1`. Only adoption creates a v4 application (a v4 document is refused on `--action create`), and an existing application volume of the same name is refused. Rollback of an adopted application keeps its outbound grant and ports; an update may clear the ports but never add or change them. The Home Assistant in-place adoption is unchanged.
- Add the versioned own-application Direct Compose lifecycle, signed review/operation receipts, default Homelab sign-in and backup membership through the shared catalog renderer/executor.

- Fix: keep the verified public release receipt when optional stale R2 object cleanup fails; report pending cleanup without hiding asset or index publication errors.

- Native authoring catalogs expose CUE-owned public configuration descriptors and exact module profile choices for installed-use-case configuration. Candidate receipts include the canonical previous spec alongside its native hash; no-change inspection retains that spec exactly. Declared scalar types and options are checked while other existing CLI inputs keep their original contract. Active intent and custody are unchanged with a separate output candidate.

- `plan --json` reports the local Owner's verified public identity and host binding for the exact inspected StackInstance and plan. Missing or member-only custody is explicitly unavailable; invalid custody fails inspection. No signing key is exposed and no executor is invoked.

### Security
- Fixed: a Cloud Kit set up around v0.39 takes the owner's decision on its public administration again. Its saved StackSpec also holds settings that later releases retired (`lanStepDown`, `applicationDefault`) and the old privilege `identity` for the sign-in pages, so StackKits refused every correction and `stackkit generate` never ran. The refusal now names the decision and all retired settings, `stackkit init --candidate-spec` accepts the correction, and `stackkit migrate --bootstrap-level` moves the sign-in pages to privilege `sign-in` once the owner has kept them reachable. A correction that changes anything else is still refused.
- Changed: `stackkit backup status` on a server without a completed Apply and without any backup custody answers with the actionable reason `stack_not_applied` and the next step instead of a generic failure. Apply evidence or backup custody that exists but cannot be verified keeps its original failure.

* **StackActions accept per-caller Ed25519 service tokens:** the internal StackAction routes verify EdDSA tokens against `SERVICE_AUTH_ED25519_PUBLIC_KEYS` (each key bound to one caller service) and reject HS256 tokens once `SERVICE_AUTH_REQUIRE_ED25519=true`, so the shared `SERVICE_AUTH_SECRET` no longer lets its holder speak as Techstack. Without keys the HS256 path is unchanged; a malformed key set stops `stackkit-server` at startup.

### Fixed

* **Photos moves to Immich v3:** Photos (standard and lite) now installs Immich v3.3.4 server and machine learning, digest-pinned for amd64 and arm64, with Immich Kiosk 0.45.0 (0.40 and later require Immich v3); the pinned Power Tools 0.24.0 already required v3. The PostgreSQL image keeps its VectorChord pin, so v3 dropping pgvecto.rs needs no extension change. Immich v3 migrates the database forward on its first start and cannot be downgraded, so a standalone Apply on an existing Immich v2 install now stops with `immich_major_migration_unqualified` before it changes identity, runtime files or containers, and the v2 runtime keeps running. Fresh installs and same-major reapplies are unaffected. The demo photo upload no longer sends the `deviceAssetId` and `deviceId` fields that v3 removed.

* **Add-on placement follows its primary:** an add-on workload that pins no node now resolves to the nodes of the selected primary it joins, so pinning only the primary on a multi-node StackSpec compiles with the add-on beside it; only an add-on pinned explicitly outside its primary's nodes fails with `unresolved_placement`.

* **Layout feasibility reports missing evidence as unknown:** a compile error under `inventory.nodes.<node>` that names a fact the inventory does not carry (for example `siteAddress`) now gives the outcome `unknown` and keeps the error; only a present, contradicting fact is `infeasible`. A document that is not a native v2 StackSpec and an internal fault (an error that is not a compiler decision) exit 1 with a failed command-result instead of an `infeasible` report. The report gains `advisories` (`MODULE_LOAD_UNDECLARED` and `RESIDENT_BUDGET_UNDECLARED` per node, the evidence a `feasible` outcome does not depend on) and marks `RESIDENT_LOAD_EXCEEDS_HOST` reasons with `source: "policy"`.

* **Add-on placement:** a StackSpec that places an add-on workload (one whose runtime joins its primary's internal network through `peerNetworks`, such as the Immich public proxy, Kiosk or Power Tools beside Photos) on a node its selected primary does not run on now fails compilation with `unresolved_placement` at `spec.workloads.<add-on>.placement`. It compiled before and left the add-on unwired, because the companion wiring silently skipped an add-on that shared no node with its primary.

* **Crash-safe change-set backup custody:** an Advanced change set journals the backup target authority it moves custody away from; explicit upgrade recovery moves custody back from that journal, and the committed baseline drops it.

### Added

* **Layout feasibility:** `stackkit feasibility --spec <file> --inventory <file> --json` (MCP `stackkit_assess_feasibility`) answers "does this placement fit this inventory" without side effects: it attests no host facts, persists nothing, writes no `.stackkit` file and uses no network. The `stackkit.command-result/v1` data (`stackkit.kombify.io/feasibility/v1`) carries a verdict per workload (`feasible`, `infeasible` or `unknown`) with its requested versus resolved nodeRefs and reasons (capacity axis, missing inventory fact, an explicit nodeRef the compiler would have dropped), a capacity verdict per node, and the compile errors no workload owns. It exits 0 whenever a report exists and 1 only when an input cannot be read or decoded.

* **Resident-load policy in the compiled-plan capacity assessment:** the kit Definition declares `maxAlwaysOnPerCPU` (default 4) next to `headroomFactor` in its host requirements, and `stackkit capacity`, `POST /api/v2/assess-capacity` and the feasibility operation now apply both, with each module's declared load projected per compute profile from the use-case tier fits. A node whose always-on or active-resident modules exceed its observed CPU or RAM reports `RESIDENT_LOAD_EXCEEDS_HOST`; a module without a declared load (the kit core runtimes) reports `MODULE_LOAD_UNDECLARED` and stays unknown, never zero.

* **Measured AdGuard Home reservation:** the AdGuard Home low, standard and high profiles bind their RAM and CPU reservation to the measured resource evidence of the profile that ran (`docs/data/resource-evidence/stackkits-adguard-home-runtime/<profile>.json`) instead of policy; the standard and high RAM reservation is now 0.0625 GiB (it was 0.125). The Guacamole low and high reservation provenance cites the profile's resource evidence, which includes the container-cold observations, instead of a plan record.

* **Per-agent credentials for directly attached MCP agents:** `stackkit-mcp` over stdio accepts an owner-minted agent credential (`STACKKIT_MCP_AGENT_CREDENTIAL[_FILE]`, `--agent-workspace`). With it the process-wide `STACKKIT_MCP_ALLOW_WRITE` switch no longer applies: every mutating call needs the owner's per-call approval (`stackkit agent approval approve <id>`), and a revoked credential is denied on its next call.
* **Private AI catalog settings:** the `ai` use case declares `inference-location` (on my own hardware, or only my own interface on top of an external provider) and the model packs `model-pack-general`, `model-pack-coding` and `model-pack-vision`. All are `recorded`: consumers show and keep them, the pinned release does not apply them yet.

* **Modern edge listener:** `stackkit-server --bridge-edge-listen` serves only the Owner-signed bridge publication route table on the Cloud node. It is default closed (an absent, unsigned or foreign-target table, an unlisted host, path or method, or a rule without a bound rate limit is refused), enforces each rule's TLS minimum, rate limit and authentication per request, and reaches Home only through the activated federation link. Without a human/device verifier every rule still refuses requests. Verify reports a route `servedReadback` only after a real request through the listener reached the pinned origin. The bridge publication and federation control agent modules declare an `experimental` `standard` profile with their resident components for resource sampling; it has no measured values yet.

* **application adoption:** `stackkit application inspect|adopt|verify|control|release` can bind an existing initialized Home Assistant 2026.7.2 Compose container to the resolved Smart Home lifecycle without recreating its container, accounts, configuration or data. Inspection requires the exact immutable image and container, an existing native Owner grant and an exclusive configuration mount. Signed Owner receipts use the existing lifecycle journal; start, stop and restart target only that binding, interrupted dispatch reconciles without repeating the action, and release retains the native application. Unsupported sources stay unstacked, and fresh generation, apply, setup and removal are refused while adoption custody is active.

### Fixed

* **CI:** a release commit is delivered right away. `release-delivery.yml` runs when `chore: release StackKits <version>` reaches `main`: outside a test-window reservation it executes Delivery once for that source (reusing an execution already started for it) and reads the public release back. Before, Delivery for 0.52.0 was dispatched only after later merges had changed the delivery contract and was refused. The pull-request gate "Affected compile and tests" is now a required check on `main` and covers the release path: it compiles the tag-gated publisher and runs the packaged contract proof (`stackkit contract-proof`) when `go.mod`, `go.sum`, Foundation CUE, the contract fixtures, the embedded Architecture v2 authority or code they build changes, and it includes the shared release preparation dry run when the release preparation inputs change. cuelang.org/go 0.17.1, which broke both the publisher build and the contract proof, would have failed this gate.

* **CI:** the deployment-standards full mode finds a local E2E gate. `mise run e2e:local` builds the static website, serves it with local Vite preview and drives it with Playwright Chromium, the same browser smoke the Delivery contract declares for the stable website validation. It needs no container engine and no remote host. The smoke's Basement Kit page assertion now matches the runnable init command the page has shown since the flags were added, so the smoke passes again.

* **dependencies:** every npm lockfile resolves `devalue` 5.9.4, so the SvelteKit smoke example, the WebMCP package and its reference host no longer carry the cross-request process memory disclosure fixed in 5.9.3 (CVE-2026-92708).

* **security:** the Modern edge served-traffic probe verifies the edge listener against the host certificate in node custody as its only trust anchor (`RootCAs`, host name and validity included) instead of skipping verification behind a leaf comparison, so any other certificate for the host is refused before the probe request leaves. The Stalwart mail setup no longer sends the new mailbox password over an unauthenticated TLS session: IMAPS and submission accept a certificate that chains to a public root for the mail host on any address, and Stalwart's pre-ACME self-signed certificate only on the node's own loopback address. Before, the certificate was only reported (IMAPS) or not checked at all (submission) after the password had been written, so an endpoint reached over the network with any certificate received it. The `gosec` G402 findings in both places are resolved (the security workflow's Go checks).

* **Modern authoring:** `stackkit init modern-homelab` (and the authoring API and Fleet member join that share it) writes an explicit `standard` compute profile for `stackkits-bridge-publication-runtime` and `stackkits-federation-control-agent-runtime` into the initial StackSpec. Both modules declare a profile, and native `stackkit/v2alpha2` resolves none implicitly, so the spec the Modern use case authored failed `generate` with `undeclared_compute_profile`. The two experimental profiles also reuse the Kombify host floor (policy) of their node, so Apply admission can verify the node instead of blocking every Modern Apply on `inventory-fact-unverified`; they declare no reservation or recommended value and stay `experimental` until a Modern lane run measures them, and the measured-provenance gate is unchanged.

* **migration:** `stackkit migrate --complete-with` takes `--inventory`, the observed Inventory the completion resolves against. Basement binds the node-site address of its LAN listener into the plan, so a completion without an Inventory failed closed for every Basement candidate with `a concrete non-loopback unicast target IP is required for the node-site listener`. The completion still never invents node facts; without `--inventory` it behaves as before and names what is missing.

* **tests:** the Architecture v2 package tests share one embedded authority instead of building one per build version, so the package no longer exhausts memory partway through (it ran out of memory natively and hit the 10 minute package timeout on the Full Go tests runner). The relabeled-contract-plan test also relabels the network posture the Kit Definition binds, so it is decided by the catalog contract identity it covers.

* **Apply recovery:** an Apply that recovers through refreshed evidence no longer leaves a result whose applied runtime request cannot be loaded. A node with an off-site backup target (or Home access) binding resumes a reconcile-required Apply through a continuation sealed to the fresh evidence, so the result binds the continuation's request digest while only the first attempt's recovery capsule was retained. Verify, upgrade checkpoints and Advanced drift reconcile then failed with `load applied runtime request: Product Apply recovery capsule does not exist` after the target had converged, and the reconcile rolled back. The continuation's exact request is now retained under its own digest before any mutation, bounded by the original recovery authority; a missing capsule still fails closed.

* **Advanced rollback:** a coordinated rollback to the checkpoint taken before a successful change set no longer fails its apply with `Cloud offsite target custody does not verify` on a node that holds an off-site backup target. The checkpoint restores the StackSpec and the Inventory with the binding the node issued for the checkpoint's spec, but the owner custody authority still named the change set's candidate binding, so the offsite owner refused the restored Inventory and drift detection and the restore drill failed afterwards. Before the joined generate, the rollback now moves the custody authority to the one the checkpoint's own plan and backup source policy carry, from the credentials already in custody, and refuses any other target (same Stack, Site, node, capability, contract, backup target and custody attestation, and the binding of the restored Inventory).

* **Advanced rollback:** the coordinated rollback of a host with the host pre-step no longer refuses its own plan with `advanced_rollback_invalid`. The journal required every step's runtime root to end in `opentofu`, but the host pre-step owns no OpenTofu root (`.stackkit/runtime/host`), so a failed change-set convergence aborted the rollback at planning and left the lifecycle mutation active at `rollback-started`, which denied every later mutation (drift detection included). The host step is now planned, journaled and restored last (`host security repair --apply`, then the verify loop). A rollback stranded at `rollback-started` without a journal is reopened by the next `advanced rollback run` for the same checkpoint.

* **Advanced change sets:** `stackkit advanced change-set create` no longer fails with `external_backup_target_binding_mismatch` on a node that holds an off-site backup target. The binding the node issued binds the applied spec hash, so every candidate spec invalidated it. Create now resolves the candidate with the node's own binding for the candidate's backup target requirement (same target, custody attestation, release and validity window; a requirement naming another target is refused) and persists nothing. Apply persists that binding into the node Inventory and moves the custody authority to it before the target generate, restores the custody authority if the target fails, and so keeps the next drift detection, `generate`, backup and change set working.

* **Cloud offsite backup:** the first Apply against an empty managed bucket initializes the Kopia repository (`repository create s3`, same stdin credential transport as connect) only when Kopia reports no repository at the bound target; every other connect failure stays a failure and creates nothing. The offsite owner errors now include Kopia's redacted reason.

* **Guard preparation:** the legacy Techstack handoff verifies the already bootstrapped `techstack-agent.service` and its protected enrollment before recording verified evidence. It no longer installs a second shell daemon or claims a local installation after writing only a handoff file. Missing or mismatched enrollment returns Techstack bootstrap guidance; existing Guard identity, configuration, credentials and durable journals remain under Techstack lifecycle authority.

* **security baseline:** the dead legacy-v1 UFW script (`securitybaseline.ModeLegacyV1`, its evidence schema constants and the unused `security_baseline.go` command helpers and tests) and the placeholder Terraform fragment are removed. The release evidence renderer and scenario-artifact validator now expect the current `stackkit.security-baseline/v2` evidence (unattended updates and kernel parameters applied, firewall, ssh and fail2ban delegated) and, when an artifact carries `hostSecurity`, a `stackkit.host-security-evidence/v1` document that proves every enforced control compliant or an approved exception. The registry snapshot entry of `security-baseline` is updated from the CUE contract.

* **docs:** the security baseline claims match what runs. `foundation/security.cue`, `docs/SECURITY.md`, `STATUS.md`, the `security-baseline` module and README and the Basement README no longer call UFW and fail2ban universal or name the non-existent `applyPublicBetaSecurityBaseline`: the universal Architecture v2 module applies unattended security updates and kernel parameters, the Home and Cloud host-security owners apply the firewall, ssh and brute-force controls, and the UFW-based legacy-v1 script has no live applier. The apply-time evidence is `stackkit.security-baseline/v2`; `stackkit host security verify` observes the whole baseline again.

* **remove:** machine-readable removal requires explicit `--auto-approve` and returns a structured refusal instead of reporting success when closed input cancels an unapproved removal.

* **host updates:** planning refuses while an existing StackKits update unit is running, so maintenance callers can wait without reissuing apply. A failed unit query also stops planning before package operations.

* **media:** Apply checks the owner-managed media directory before changing identity or runtime state and returns actionable guidance when the source is missing, unreadable, or not a directory.
* **backup:** a committed `stackkit backup restore activate` removes the staged restore tree it activated, so repeated restores no longer fill the staging volume. A rolled-back activation keeps its staging for another attempt; a failed removal never fails the committed restore.
* **install:** running the installer through `sudo` still gives the kit definitions to the invoking user and now also refreshes an existing `/root/.stackkits`, which root-run Cloud Kit workspaces read and which previously stayed on the older release.
* **ai:** Hermes and OpenHands can use their default model. Ollama was capped at 6 GB, so the plan's general-assistant model `qwen3.5:9b` (6.6 GB) was killed while loading; both chat variants now cap Ollama at 10 GB (a limit, not a reservation). On a 16 GB CPU host the model loads in 34 s and generates about 23 tokens/s; Hermes completed a file task in 216 s.
* **ai:** OpenHands starts with the node's Ollama as its model. The settings seed was a root-owned 0600 file the uid-10001 image could not read, so the copy failed silently and OpenHands had no model; the seed is now a governed environment value written on the first start, and a failed write stops the container. Live: an OpenHands task created a file through its terminal under gVisor in 161 s.
* **backup:** backups work again for every Private AI install without the kombify AI connector. The backup graph listed the optional connector although it renders only while its setting is on, so `stackkit backup status|run` and the post-Apply rebind refused with "backup graph differs"; the graph now carries exactly the rendered components, and the refusal names the workload. Verified on a live Cloud Kit with Open WebUI, ComfyUI, Hermes, OpenHands and Paperclip: backup run in 83 s.
* **logs:** `stackkit logs latest` shows Architecture v2 Apply and Verify runs. Their rollout events are mirrored, redacted, into the run's structured log, which stayed empty before, also for a failed Apply.
* **verify:** `stackkit verify` observes every applied add-on workload of the host, not only the core. Each standalone Compose project (Private AI, agent harness, control plane, assistant, image/video and every other workload) is read back through the owner Apply used; the runtime summary and its JSON count their services and route probes, list each workload, and a workload whose container is missing, stopped or unhealthy fails the verification naming the workload, project and component. Drift detection carries the same counts. First found on a live Cloud Kit host that verified `ready (7 services, 9 probes)` beside stopped workload containers.
* **ai:** gVisor components resolve their services. Docker's embedded DNS is an iptables redirect in the container's network namespace that gVisor's own netstack never sees, so Paperclip could not reach its PostgreSQL and OpenHands could not reach Ollama. The `gvisor-runsc` host fix now registers runsc with `--network=host`, which runs gVisor on the namespace Docker created for the container (its Docker networks and no egress stay), and `sandbox-runtime` counts runsc only when it is registered that way, so a node fixed with the earlier resolution is sent back to it. First found on a live host.
* **ai:** Hermes applies. Its restore-activation variable was rendered but not admitted by the delivery bundle parser, so every Apply with `ai.assistant=hermes` failed before the container was created.
* **apply:** a missing secret custody for a workload added to an existing StackSpec now names the fix, `stackkit secrets materialize`.
* **opentofu:** live `stackkit verify --json` opens every encrypted runtime state through its owner-custodied key and reports only the current ciphertext digest and resource addresses. Missing or wrong custody, malformed ciphertext, an empty state, or a state that changes during inspection now fails verification.
* **setup:** a successful automatic Files owner bootstrap remains a successful Apply outcome instead of becoming a typed-nil error and panicking while the result is reported.
* **opentofu:** every packaged provider and lock is checked against the CLI's compiled five-platform manifest before execution; initialization uses only the bundled filesystem mirror and a read-only lock. New checkpoints seal dependency locks and legacy roots receive a compiled recovery lock.
* **day-2:** Terramate drift, reconciliation and coordinated rollback use the same owner-held encryption key as the initial OpenTofu apply. Sensitive plan output and provider debug dumps are suppressed; drift receipts retain only numeric change summaries.
* **media:** refuse unqualified Jellyfin major upgrades and downgrades before identity, runtime-file or container mutation; fresh 12.1 installs and same-major reapply remain available, while uncustodied existing data fails closed.
* **identity:** Pocket ID is pinned to v2.16.0 by verified container and native-binary digests. OIDC clients use the plural secrets API with chosen client IDs and custody-held secrets, while reapply preserves existing client credentials and user subjects.
* **bootstrap:** application setup now resolves an executable transport from the verified runtime adapter capability and exact binding. Compose, OpenTofu and Terramate retain the existing local setup path; unimplemented provider adapters remain refused.
* **auth:** TinyAuth enforces catalog route privileges using exact-host rules with a default deny policy. Household members can reach user applications while administration and vault routes remain restricted to owners and admins; Docker label discovery is disabled and TinyAuth is pinned to v5.1.2.
* **backup:** backups of Apache-based workloads (Nextcloud, Roundcube) no longer fail before quiescence. Their images declare `SIGWINCH`, Apache's graceful stop, which snapshot quiescence refused as an unsupported stop signal. `SIGWINCH` is now accepted beside `SIGTERM` and `SIGINT`; Docker still escalates to `SIGKILL` after the grace period. Reload signals such as `SIGHUP` stay refused before the first container stops.
* **mcp:** project `stackkit host updates plan|apply` and `stackkit host reboot` as MCP operations; align the immich-lite renderer version (3.1.0) in the catalog
* **backup:** the Kopia runtime check accepts a container Compose recreated (its `com.docker.compose.replace` label); after a core re-apply every backup failed with "container Compose labels differ"
* **backup:** snapshot quiescence refuses a component with an unusable stop signal before stopping anything; before, it stopped part of the graph and could not restart it
* **restore:** restore activation and recovery start the Basement core from the same project directory as Apply, so the staged `stackkit-server` binary resolves; before, Docker created an empty directory in its place and the core, Game and Mail stayed stopped
* **mail:** Roundcube stops with SIGTERM so backup quiescence can stop it (its Apache image declares SIGWINCH)
* **release:** the public CLI no longer panics at startup binding `stackkit.addon.list` to the private-only `addon` command; the add-on operation lives in `internal/standaloneoperations/addon_operations.go`, which the public export removes with `addon.go` and the public surface policy forbids
* **release:** the public export no longer rejects `stackkit.secrets.materialize` (its description matched the public projection's sensitive-reference guard), and the committed authority bundle is regenerated from the operation registry; `internal/standaloneoperations` is now a bundle input, so a stale `operations.json` can no longer hide a projection failure until the public release
* **webmcp:** the public WebMCP catalog generator accepts the product-MCP operation fields `openWorld` and `arguments` (added in #1311) without projecting them, so the public export and every StackKits release since 0.44.0 no longer fail with `operations.0.openWorld is not supported by the public projection`
* **workloads:** a changed config file now recreates the standalone service that mounts it; before, Compose saw no change and the container kept the old file
* **game:** the Panel's live console reaches Wings again: the image's stock nginx site answered the router and hid the node proxy
* **game:** the Panel login no longer loads Google reCAPTCHA, which sent every owner login to Google and blocked offline home networks
* **host-conformance:** attest installed RAM to the nearest GiB instead of truncating MemTotal, so a host that exactly meets a RAM floor passes runtime admission; a 4 GB IONOS Basic Cube (MemTotal about 3.8 GiB) was refused `runtime-capacity-unsatisfied` for the Cloud core's 4 GB floor
* **game:** restore activation binds the Game runtime: every Compose volume of the workload is a declared storage allocation, and long-form volume mounts are read
* **restore:** an activation that fails before its recovery journal exists is recorded as failed, not as needing a recovery that cannot run
* **init:** give Media, Smart Home, AI, Dev and Documents the same initial HTTPS route and data binding as Photos, Files and Vault; they were installed but unreachable through the StackKit router
* **photos:** keep Apply and restore available when optional machine learning is degraded, while reporting its health and retaining blocking checks for core services
* **upgrade:** inspect the applied generation with its attested source release before a newer compiler takes authority
* **upgrade:** recover the attested source release from the signed public index when a system installer left no workspace release receipt

### Added

* **monitoring:** a deployment managed by Techstack (Advanced Mode) exports collector metrics to the loopback kombify Guard sink (`127.0.0.1:14317`, OTLP/gRPC, plaintext because loopback) when its StackSpec `observability` names no collector transport. The default is not an override: an explicit endpoint, protocol or TLS posture is kept, plaintext toward a non-loopback endpoint stays rejected, and the Guard sink serves metrics only, so the default also keeps `signals.logs` and `signals.traces` off. Standard Mode has no default and stays account-free; its spec names its own receiver. The Guard keeps only the metric names and labels of its telemetry contract. Closes the collector binding of GB09.
* **host security:** `stackkit host security verify` observes the host against a versioned baseline and writes `stackkit.host-security-evidence/v1` (also to `.stackkit/host-security-evidence.json`). Per control it reports `compliant`, `drifted`, `unknown` or an owner-approved `exception` with the expected and observed value, observation time and remediation capability: the firewall's default inbound policy, sshd's effective password, root-login and port settings, fail2ban with the sshd jail, unattended-upgrades and its last run, pending security updates, reboot-required, the managed kernel parameters, listeners beyond loopback against the declared services, and step-ca/Traefik certificate expiry. The evidence expires (`--freshness`, default 15 minutes); an expired or unobservable control is `unknown` and never counts as compliant (`stackkit host security status` reads the stored evidence as it stands now). Exceptions come from an owner-controlled file and need an owner, a reason and an expiry. It needs no account (Standard Mode) and is what Techstack runs through the pinned CLI (`--mode advanced --json`). `stackkit host security repair` plans by default and changes the host only with `--apply`; it restores drifted controls one by one with before/after records, refuses any change that would cut an ssh session in use or a `--management-source`, refuses to disable password logins when no account holds an authorized key, and restores the previous sshd or firewall configuration when a new one does not take effect.
* **host security:** `stackkit host security verify` reports container-published ports bound beyond loopback as their own control, `exposure.published_ports`. Docker forwards a published port after DNAT, so the host input firewall never filters it; an undeclared one is `drifted` with reason code `exposed_published_port`, and socket listeners that are a container's published port are no longer double-counted under `exposure.listeners`. `docs/SECURITY.md` documents the limitation.
* **host security (home sites):** Basement and the home sites of Modern Homelab now get an enforced, exposure-aware host baseline through the native v2 executor path instead of leaving the firewall, ssh and fail2ban `delegated`. The new `stackkits-home-host-security-runtime` module (capability `home-host-security`, required by `basement-kit` and `modern-homelab`, home sites only) loads the nftables table `stackkits_home_host_security` with inbound policy drop that admits loopback, established traffic, the LAN (RFC 1918, ULA, link-local), overlay interfaces (Tailscale, WireGuard, NetBird, ZeroTier, Nebula) and container bridges, sets key-only sshd (no password, keyboard-interactive or empty-password logins; root login limited to keys) and a fail2ban sshd jail that never bans the management path, and reloads the table at boot. It proves every enforced control compliant, or an owner-approved exception, before it reports healthy, and it never cuts the ssh session in use or a configured management network. On a host where no account holds an authorized SSH key the install does not fail and does not lock the owner out: password logins stay on, `ssh.password_authentication` is reported `drifted` with reason code `no_authorized_key` and the step that closes it, and the module is applied and healthy with that open finding while the firewall, fail2ban and root login stay enforced. Without declared-service authority the apply-time firewall trusts the LAN, overlay interfaces and container bridges on every port; `stackkit host security repair --resolved-plan` restricts them to the declared ports. The universal `security-baseline` module is unchanged (unattended security updates and kernel parameters). No live home host has run it yet.
* **monitoring:** the OTel collector no longer sends telemetry in the clear to another host or listens on a public interface. `collector.tls.insecure` now defaults to `false` and the CUE contract, the resolved plan and the collector-intent renderer admit `insecure: true` only toward a loopback endpoint (`127.0.0.1`, `localhost`, `[::1]`), so the endpoint stays configurable for a local telemetry sink. The shipped `otelcol-config.yaml` exports over verified TLS (`KOMBIFY_OTEL_TLS_INSECURE`, `KOMBIFY_OTEL_TLS_CA_FILE`), and its OTLP receivers and health endpoint bind to `127.0.0.1` (`KOMBIFY_OTEL_OTLP_BIND` names an internal network address instead; nothing binds to `0.0.0.0`). An existing plaintext collector toward `techstack:4317` now needs a TLS endpoint or a loopback sink.
* **ai:** the Private AI agent-control-plane module installs Paperclip. `--use-case-capability ai.agent-control-plane=paperclip` adds the add-on workload `ai-control-plane`: Paperclip 2026.916.1 (MIT, `ghcr.io/paperclipai/paperclip`, digest-pinned) with PostgreSQL 17 as a component of the same bundle, in `authenticated` + `private` mode behind the kit's login on a private route (the first sign-up is the instance admin; the route host is bound to Paperclip's allowed hostnames at apply time), the session secret and database password from custody, budgets at zero, no provider key and no egress. Paperclip starts agent CLIs as child processes, so its container runs under gVisor (`runtime: runsc`) like the harness and a node without `runsc` is refused; no Docker socket, no host path. The installed Hermes is reachable through Paperclip's `hermes_gateway` adapter once the owner enables the Hermes API server; Paperclip has no OpenHands adapter, so the capability now requires only inference. Home and database volumes are backed up together. Langflow stays recorded (custom components run in-process). No host has run it yet.
* **ai:** a selected add-on's custody secret can reach the chat module. A catalog component binds variables to an add-on workload's secret slot (`companionSecretEnvironment`); the compiler carries the add-on's opaque reference into `workloads.companions` only for those slots and only while the add-on is selected on the node, the renderer binds them as `secretEnvironment` entries under a companion slot (`ai-speech-server-token`), and the Compose executor resolves the reference from owner custody into the private `.env` on every Apply, native and OpenTofu alike. First consumer: the SpeechKit server token, rendered as Open WebUI's `AUDIO_STT_OPENAI_API_KEY`/`AUDIO_TTS_OPENAI_API_KEY` and AnythingLLM's `STT_OPEN_AI_COMPATIBLE_KEY`/`TTS_OPEN_AI_COMPATIBLE_KEY`/`WHISPER_GENERIC_OPEN_AI_API_KEY`; the previously documented token gap is closed. Deselecting `ai-speech` removes slot, reference and variables; anything but the governed binding is refused.
* **ai:** the Private AI agent-harness module installs OpenHands. `--use-case-capability ai.agent-harness=openhands` adds the add-on workload `ai-harness`: OpenHands Agent Canvas 1.24.0 in one container that the node runs under gVisor (`runtime: runsc`), with its own settings and workspace volumes, no Docker socket, no host path and the node's Ollama seeded as the agent's model, on a private route behind the kit's login. A node whose Docker daemon has not registered `runsc` is refused before anything is installed; the inventory records the daemon's runtimes, `stackkit host preflight` gains the `sandbox-runtime` check, and the new host resolution `gvisor-runsc` installs gVisor from its apt source with the signing key pinned in the binary, deep-merges `runtimes.runsc` into `/etc/docker/daemon.json` (other runtimes and settings stay) and restarts Docker; Debian and Ubuntu only. Settings and workspace are backed up. Goose stays recorded (no self-hostable web surface). No host has run it yet.
* **ai:** the Private AI speech module is wired: the add-on workload `ai-speech=speechkit` installs the kombify SpeechKit server with local providers only (a digest-pinned whisper.cpp `whisper-server` sidecar that fetches the MIT `ggml-small` model once and verifies it, a digest-pinned Kokoro-FastAPI v0.9.0 sidecar, the node's Ollama for Assist), the local-only bearer-auth server profile, the token from custody, the SQLite store as backup source, no route and no egress from the server; Open WebUI (`AUDIO_STT_*`, `AUDIO_TTS_*`) and AnythingLLM (`STT_PROVIDER`, `WHISPER_PROVIDER`, `TTS_PROVIDER=generic-openai`) are pointed at its OpenAI-compatible audio routes. The option stays recorded and `ai.speech=speechkit` is refused with "waiting for a SpeechKit release with OpenAI audio endpoints and a public image"; the server image pin is a marked placeholder. A recorded capability option can now state what it waits for (`pending`), repeated in the refusal. Kokoro has no German voice (Speaches is the later alternative).
* **ai:** AnythingLLM is an installable chat alternative. `stackkit init --use-case ai --use-case-capability ai.chat=anythingllm` selects the second alternative `ai=anythingllm` of the Private AI workload: the same pinned Ollama (same model volume, same `nvidia`/`amd` accelerator profiles) plus `mintplexlabs/anythingllm` 1.16.2 (MIT, digest-pinned) instead of Open WebUI, behind the kit's login, bound to the local Ollama for chat and embeddings, LanceDB, telemetry off, the owner password and session key from custody, and its settings file linked into the backed-up storage volume. The web-search add-on is wired into AnythingLLM's agent (`AGENT_SEARXNG_API_URL`), ComfyUI coexists on its own route, and `ai.document-parsing` with AnythingLLM is refused with guidance because AnythingLLM parses documents itself. A capability option may now list every workload alternative that installs it (`alternativeRefs`), so inference (Ollama) resolves with either chat module. Ollama, Open WebUI and ComfyUI stay the core: the default selection and its rendered bundle are unchanged. No node has run AnythingLLM yet; multi-user mode is the owner's first-sign-in step.
* **ai:** the Private AI assistant module installs Hermes Agent (experimental, one owner). `--use-case-capability ai.assistant=hermes` adds the add-on workload `ai-assistant` with the official `nousresearch/hermes-agent` v2026.9.24 image pinned by digest, inference only on the node's Ollama, and a StackKits policy installed as Hermes managed scope at every start: local terminal backend, dangerous commands always ask, no anonymous web search endpoints. The owner's settings are seeded once with every grant off; messaging, web search through SearXNG, browser, schedules, commands and external writes are toolsets the owner adds. The dashboard is reached only on a private route behind the kit's login and its own custody password; HERMES_HOME is the backup source and schedules come back paused after a restore. OpenBot stays recorded (self-hosting CopilotKit Intelligence needs a paid plan); OpenClaw is not offered. Live evidence on a node is pending.

* **opentofu:** bundle the exact `sebastianfs82/komodo` v0.12.0 provider for every release platform and Debian package. Its archive and unpacked mirror now pass the same compiled offline closure as `hashicorp/local`; Komodo roots receive their own exact dependency lock. This packages the provider, not a rendered Komodo runtime target or real-host parity claim.
* **ai:** ComfyUI is a core Private AI component and now runs without a GPU. Without `--module-accelerator-profile` the image-video module installs ComfyUI with `--cpu` (host floor 4 cores, 8 GB RAM); `stackkit setup ai-image-video` then admits the Real-ESRGAN upscaler on any node, FLUX.1 schnell only with about 32 GB of RAM, and refuses the Wan 2.2 video preset on the CPU. CPU generation is slow; the setup says so.

* **ai:** the Private AI image-video module installs ComfyUI on an NVIDIA GPU. `--use-case-capability ai.image-video=comfyui --module-accelerator-profile stackkits-comfyui-runtime=nvidia` adds the add-on workload `ai-image-video`; without a GPU profile it is refused, and Apply refuses a host without an NVIDIA GPU with 8 GiB of VRAM. ComfyUI never loads ComfyUI-Manager, custom nodes or paid API nodes and is reached only on a private route behind the kit's login. Four reviewed workflow templates ship (text-to-image, image-to-image, 4x upscale, Wan 2.2 video). No model is bundled: `stackkit setup ai-image-video` downloads one preset (FLUX.1 schnell, Real-ESRGAN or Wan 2.2 5B) after the owner accepts its license, and verifies each file's size and SHA-256. Workflows, uploads and outputs are backed up; models are not. When chat is selected, Open WebUI generates images through ComfyUI. No GPU host has run it yet.

* **ai:** the Private AI web-search and document-parsing modules install. `--use-case-capability ai.web-search=searxng` adds SearXNG, and `ai.document-parsing=tika` (or `=docling`) adds Apache Tika or Docling, each as its own add-on workload on the node's private AI network. Open WebUI is configured to use them only while they are selected; without them its configuration is unchanged. The add-ons have no route of their own, are never public and hold no data to back up. Speech stayed planned at that point: the SpeechKit server image was not publicly pullable and offered no OpenAI-compatible audio API for Open WebUI.

* **ai:** Private AI can run Ollama on a GPU. `stackkit init --use-case ai --module-accelerator-profile stackkits-private-ai-runtime=nvidia` (or `=amd`) selects an accelerator profile; without one, the StackSpec and rendered artifacts stay exactly as before (CPU). NVIDIA uses the Container Device Interface (Compose device reservation `nvidia.com/gpu=all`) and needs driver 550 or newer. The new host resolution `nvidia-container-toolkit` installs the NVIDIA Container Toolkit and generates the CDI spec; StackKits never installs GPU drivers. AMD uses the Ollama ROCm image with `/dev/kfd` and `/dev/dri`. The local inventory now records GPU facts (vendor, count, VRAM, driver version, container access). Apply refuses a selected profile before installing anything when the host has no qualifying GPU, driver or VRAM, and says what to do. The Private AI Accelerator setting now installs. Only governed components receive a GPU. No GPU host has run these profiles yet.

* **ai:** Private AI is built from capability modules: inference (required), chat, speech, web search, document parsing, image and video, personal assistant, agent harness, agent control plane and observability. Each module has one default tool and at most one alternative. `stackkit init --use-case ai --use-case-capability ai.<capability>=<option|off>` selects them. Only inference (Ollama) and chat (Open WebUI) install today; every other module is planned, and selecting it is refused with guidance. Unknown modules, unmet module dependencies and contradictory choices are refused too. `--use-case ai` without a module choice produces the identical StackSpec. The release use-case catalog publishes the modules under `capabilities`.

* **access:** generated TinyAuth policies now include selected application routes by binding the route list to the same Core owner as each application route. Photos admits owners/admins/household; Vault and Base retain owner/admin-only access, and unselected hosts remain denied. Cloud standalone ACL insertion preserves the marshaled YAML indentation so its Compose artifact remains parseable.

* **managed restore:** an optional signed, job-bound backup renewal permits a local staged Cloud drill against the unchanged applied plan and repository for at most 15 minutes after fresh managed entitlement, quota and remote target attestation. Expired target bindings require this renewal; fresh rollout bindings remain valid. The drill does not activate restored data or claim remote snapshot recovery.

* **workloads:** workload components gain governed `secretFiles` (a custody secret delivered as a read-only file) and `restoreActivationEnvironment` rights
* **photos:** Immich and Immich Lite use a restricted Pocket ID client with PKCE for web and mobile login. Owner custody supplies the client secret at runtime; the owner receives the admin claim and newly created household accounts receive the user claim.
* **mail-server:** the own mail server runs on a dedicated node (ADR-0046 amendment 2026-09-25). Workload contracts gain `exclusiveNode`; plan resolution refuses a mail server on more than one node or next to another application workload, and `stackkit init` refuses `mail-server` with another application use case. `stackkit setup mail-server` accepts an optional outbound relay (`relay: {host, port, security, username, password}`) that it configures in Stalwart with TLS required and the certificate verified, never storing the password, and it refuses a mail host without a public IPv4 address record. Home nodes stay refused
* **host:** `stackkit host updates plan|apply` and `stackkit host reboot` maintain the operating system of a Debian or Ubuntu node. Plan reports pending and security updates, a `plan_digest` and whether a reboot is likely. Apply installs exactly the reviewed set inside a transient systemd unit, so a timeout never interrupts dpkg. The container runtime is held (for this CLI; unattended-upgrades follows the StackKit base), and apply never removes packages or reboots. Reboot schedules a guarded systemd timer and returns the current boot ID; at fire time the guard re-checks and reboots while holding the dpkg locks. It refuses the Techstack control plane host (failing closed when it cannot tell), a busy package manager and volumes that need a boot passphrase. Results use `stackkit.host-maintenance/v1`
* **mail-server:** own mail server as a second, separately selectable part of Mail (ADR-0046): optional Stalwart Mail Server workload (v0.16.23, digest-pinned) on the Cloud Kit with SMTP, submission, IMAPS and ManageSieve published on the node, the web administration behind the router and a custody-held fallback administrator. `stackkit setup mail-server` creates the owner's domain and first mailbox, requests a Let's Encrypt certificate through a TLS-ALPN-01 router passthrough, prints MX, SPF, DKIM, DMARC and SRV records and verifies an IMAPS login and a submission handshake; DNS is never changed automatically. Home placement is refused until an outbound relay input exists
* **mail:** client-first Mail use case: optional Roundcube Webmail workload (1.6.19, digest-pinned, SQLite) for an existing external IMAP/SMTP mailbox on Basement, Cloud and Modern; no mail server, SMTP listener or DNS is created. `stackkit setup mail` stores the owner's IMAP and SMTP servers with an explicit `ssl`/`starttls` mode on a backed-up volume and verifies a real login through Roundcube's own form; before setup Roundcube refuses logins and never offers a free-form server. The mail route serves Mozilla autoconfig, Outlook autodiscover and an Apple configuration profile. The session key comes from owner custody; login rate limiting and IP-bound sessions are on
* **game:** `stackkit game list|power|allow` and the matching MCP tools operate game servers through the installed Panel with custody-derived keys, so neither the owner nor an agent handles a Panel key
* **game:** backups and restores stop the owner's running game servers with their own stop command (so worlds are saved) and start them again afterwards; an interrupted hold is resumed by the next backup or restore
* **game:** `stackkit setup game` runs the first steps of a real client join and prints the result: Minecraft Java must demand online-mode authentication, Bedrock must accept a RakNet connection, and Terraria must admit the owner's join password
* **game:** curated Minecraft Paper, Terraria and Valheim profiles next to Minecraft Java and Bedrock; Terraria and Valheim require an owner-chosen join password, Valheim stays off the public list and crossplay, and each server is confirmed by its own protocol
* **game:** `stackkit setup game` refuses a server the node's game memory cannot hold instead of overcommitting the host
* **compat:** grade the Cloud Kit public-VPS row from managed provider lanes: `scripts/compat/import-managed-evidence.mjs` imports Techstack managed Cloud Kit receipts (real Centron/IONOS VPS, pinned CLI, verified provider absence), and the row reports a pending receipt instead of "no automated lane"
* **game:** Pterodactyl game use case (ADR-0043): Panel, MariaDB, Valkey and a Wings node with a governed Docker lifecycle-owner approval; `stackkit setup game` creates curated Minecraft Java and Bedrock servers with secure defaults, allow list and a protocol-level readiness check
* **inventory:** the local inventory probe records the default Docker daemon so daemon-bound workloads resolve on a standalone host

## 0.72.113 (2027-01-02)

### Fixed

* **hostsecurity:** verify the initial firewall policy on local Home installations

## 0.72.112 (2027-01-02)

### Highlights


### Fixed

* **catalog:** raise installed images to their newest versions

## 0.72.111 (2027-01-02)

### Highlights

- The owner can start setting up the first Passbolt administrator account in the Homelab Hub, even without an email server.

### Added

* **hub:** the owner creates Passbolt's first account in the Hub

## 0.72.110 (2027-01-02)

### Highlights

- When a scheduled backup waits for a server change, StackKits counts the wait against the backup that was due when it started.

### Fixed

* **homelab:** finished tasks by ID, the lock of a dead watcher, and a waiting backup's own tries

## 0.72.109 (2027-01-02)

### Highlights

- New mail installations use Stalwart 1.4.0. If the existing mail store predates Stalwart 1.0, StackKits stops the upgrade to protect the mail already there.

### Fixed

* **mail:** pin Stalwart v1.4.0 and refuse a pre-1.0 store

## 0.72.108 (2027-01-02)

### Highlights

- When an installation fails to pull a container image, StackKits can now tell a missing image from a registry refusing access.

### Added

* **hub:** the owner reads the passwords and keys of the setup in the Hub
* **release-feed:** order Ente commit-SHA tags by date and observe Forgejo advisories on Codeberg

### Fixed

* **homelab:** the finished page and the Hub say what a person sees and does
* **catalog:** install the verified Wiki image with the current catalog
* **apply:** classify containerd image-not-found and surface redacted OpenTofu/security-baseline causes

## 0.72.107 (2027-01-02)

### Highlights

- Apply connects the existing Gitea or Forgejo owner account to the same home identity when Pocket ID is available. The owner can then use **Sign in with Homelab** or the app password. If the connection fails, the next Apply tries again.
- The first firewall setup helps prevent SSH lockouts.

### Added

* **dev:** the owner opens Gitea and Forgejo with the home sign-in

### Fixed

* **release:** verify the signed Windows installer before updating the Homelab feed
* **host-security:** keep the first firewall from locking out SSH

### Changed

* **ci:** halve Homelab live-version readback poll overshoot in deploy.yml

## 0.72.106 (2027-01-02)

### Highlights

- The Browserless module now uses Chromium image v2.69.0.
- API rollouts use the release’s own OpenTofu provider mirror and keep the lockfile unchanged.

### Fixed

* **catalog:** raise installed images to their newest versions
* **api:** pin rollout init to the release provider mirror

## 0.72.105 (2027-01-02)

### Highlights

- You can preview a server migration before the destination staging folder exists.
- The migration itself still requires separate physical disks.

### Added

* **compiler:** admit a one-person business workplace
* **homelab:** one approval sets up a cloud server too, and passwords can go off later

### Fixed

* **hostdrive:** allow server migration preview on missing staging parent and distinguish disk independence

## 0.72.104 (2027-01-01)

### Highlights

- You can store a second backup copy on a mounted SMB or NFS share that passes the storage checks.

### Added

* **hostdrive:** support qualified SMB/NFS shares as backup copy targets

### Fixed

* **hostdrive:** qualify NAS app-user writes and fence stopped writers

## 0.72.103 (2027-01-01)

### Highlights

- If a different StackKits release wrote a stored plan, the command line identifies that release and leaves the server unchanged.
- App access checks keep working after the operating system updates its trusted root certificates.

### Fixed

* **cli:** a restored plan names the release that wrote it
* **identity:** a system update of the public certificates no longer stops app access

## 0.72.102 (2027-01-01)

### Highlights

- During the first setup of a cloud server, StackKits keeps your existing SSH sign-in settings until it verifies that your SSH key works.

### Fixed

* **hostsecurity:** the first setup of a cloud server no longer locks its owner out

## 0.72.101 (2027-01-01)

### Highlights

- The release process skips builds for components whose inputs have stayed the same.

### Changed

* **delivery:** release only the parts whose inputs changed

## 0.72.100 (2027-01-01)

### Highlights

- You can use your homelab’s name, logo, colors and background on the Hub, the sign-in page and supported apps.

### Added

* **tailoring:** apps, the sign-in page and the Hub carry the name, logo, colours and background of the homelab

## 0.72.99 (2027-01-01)

### Highlights

- If Cloud cannot confirm that it emailed a guest, your home server sends a one-time sign-in link.
- A device that already has a VPN connection can still check its status and confirm it while an app awaits its first connection at home.

### Fixed

* **household:** mail a guest from home unless Cloud confirmed its own mail

## 0.72.98 (2027-01-01)

### Highlights

- You can share an app with someone who uses it away from home once their device has connected to your home network.
- After a change to your server hardware or address, you can apply your plan again.
- If a scheduled backup cannot start because a change to your server is still running, StackKits stops after three attempts and reports the missed backup.

### Added

* **household:** share an app that opens away from home once the device was in the home network

### Fixed

* **plan:** a server whose own hardware or address changed goes on with its next Apply
* **guard:** a home set up by Homelab gets the photo importer too
* **hostsecurity:** verify the initial Home policy alongside a default-deny firewall
* **backup:** a nightly backup that waited in vain three times is given up and reported

## 0.72.97 (2027-01-01)

### Maintenance

* Internal work without a change for users

## 0.72.96 (2027-01-01)

### Added

* **homelab:** a fresh home server prepares Docker without the SSH sign-in

### Fixed

* **catalog:** raise installed images to their newest versions
* **homelab:** small corrections to the assistant's question, the Docker question and the server choice

## 0.72.95 (2027-01-01)

### Fixed

* **host-security:** the home firewall knows the SSH ports really in use and says who reaches SSH
* **host-security:** the Cloud firewall also admits the other ports SSH really uses

## 0.72.94 (2027-01-01)

### Added

* **identity:** connecting a device asks the unanswered assistant question once more
* **apps:** open Media and Uptime Kuma inside the kombify web page

## 0.72.93 (2027-01-01)

### Fixed

* **release:** align public source inventory with go-common 0.14.2

## 0.72.92 (2027-01-01)

### Added

* **backup:** the included off-site copy is written against the account's allowance

### Fixed

* **backup:** let scheduled runs wait for a server change to finish

## 0.72.91 (2027-01-01)

### Fixed

* **catalog:** raise installed images to their newest versions

## 0.72.90 (2027-01-01)

### Maintenance

* Internal work without a change for users

## 0.72.89 (2027-01-01)

### Fixed

* **release:** refresh the advisory feed while a newer public release waits for its repin

## 0.72.88 (2027-01-01)

### Fixed

* **catalog:** raise installed images to their newest versions
* **full-local:** the nightly backup works, and an ordinary failed start stops nothing
* **full-local:** the server is prepared before Full Local is switched on

## 0.72.87 (2027-01-01)

### Added

* **vault:** bring the data of an existing Vaultwarden container into the installed vault

## 0.72.86 (2027-01-01)

### Added

* **photos:** the owner can confirm a key that cannot be settled, and looking never cleans up

### Fixed

* **apply:** restart the home's own name service without the Compose file on disk

## 0.72.85 (2027-01-01)

### Added

* **apps:** run own applications on a Cloud Kit server

### Fixed

* **photos:** the home itself removes a photo import key that appears late
* **connector:** it is back one second after an update of its program

## 0.72.84 (2026-12-31)

### Added

* **storage:** check a NAS share or S3 store before it is used, and count independent places
* **photos:** the home makes and removes the key for one photo import

### Fixed

* **own-app:** bring own applications back after a restored home
* **ci:** run the golden-image runner guard before checkout outside homelab/
* **connector:** a linked server asks kombify under its own verified name
* **own-app:** restore the original of a stacked project after a restart, and refuse a takeover that could not finish

## 0.72.83 (2026-12-31)

### Added

* **drives:** Immich starts its photo library on the chosen drive at the first install
* **smart-home:** recognize kombify-techo5 displays alongside echo-techo5

### Fixed

* **drive:** verify accepted uploads before restarting writers after drive loss
* **offline-bundle:** an attestation belongs to an image of its own index

### Changed

* **secrets:** open stored app keys without the slow passphrase derivation

## 0.72.82 (2026-12-31)

### Fixed

* **full-local:** Apply finishes on a home without internet
* **full-local:** a Full Local home can be set up again
* **full-local:** an offline bundle takes the build attestation Docker 29.1 saves with an image
* **apply:** show why the security settings of the server were refused
* **full-local:** generate finds each core service by its own line

### Changed

* **app-access:** an app call does not decrypt the certificate authority's key

## 0.72.81 (2026-12-31)

### Changed

* **app-access:** an app call reads its containers from Docker itself

## 0.72.80 (2026-12-31)

### Fixed

* **backup:** the notice about missing backups names an unfinished restore

## 0.72.79 (2026-12-31)

### Fixed

* **backup:** list only backups that are there, and never leave a restore open for one that is gone

## 0.72.78 (2026-12-31)

### Added

* **home:** open household apps over the LAN with the connected device session

## 0.72.77 (2026-12-31)

### Fixed

* **catalog:** raise installed images to their newest versions

## 0.72.76 (2026-12-31)

### Added

* **own-app:** put the data of one own application back from a backup

### Fixed

* **backup:** a home with an own application keeps its checkpoint, rollback and restore

## 0.72.75 (2026-12-31)

### Fixed

* **own-app:** a home with an own application can add catalogue apps, upgrade, and update that application again
* **apply:** a home whose Apply was broken off recognises its own core containers
* **own-app:** a homelab without a connection to kombify Me refuses Internet access before anything changes

## 0.72.74 (2026-12-31)

### Added

* **homelab:** carry kombify-connect 0.10.0

## 0.72.73 (2026-12-31)

### Added

* **opencloud:** raise OpenCloud to 9.3.0

## 0.72.72 (2026-12-31)

### Added

* **identity:** app access reads the signed last Apply

### Fixed

* **catalog:** the home check runs with the memory priority of a normal server
* **catalog:** the home check's containers keep file permissions on the hosted runner

## 0.72.71 (2026-12-31)

### Added

* **drive:** select and move application libraries from Guard
* move photo and document libraries between the server and connected drives

### Fixed

* **catalog:** the empty server of the home check loads its packages from the near mirror
* **stackkits:** a Cloud Kit home whose address was changed can be set up again
* **catalog:** the empty server of the home check installs without starting services
* **homelab:** photos, documents and media no longer offer a separate disk that stored nothing, and a too-small internal disk is named as the reason
* **catalog:** the home check of the core starts with an environment of its own
* **identity:** the assistant reaches an app that runs
* **catalog:** the home check of the core gets its own runtime directory behind sudo

## 0.72.70 (2026-12-31)

### Added

* discover USB peripherals and manage Zigbee reservations from stackkit
* **drive:** check disk health and replace a drive with rollback support
* **identity:** the owner confirms the assistant once and in peace
* detect household peripherals and require consent to bind a Zigbee coordinator
* **homelab:** a linked Paperwork sign-in survives a routine key renewal
* **hostdrive:** report disk health and safely migrate a failing drive
* **drive:** protect existing media, import SD cards and stop writers when drives go missing
* **identity:** name the installation an owner shares with the household

### Fixed

* **catalog:** the home check of the core gets a user number of its own
* **catalog:** raise installed images to their newest versions
* **homelab:** a Paperwork entry from before an emergency no longer counts
* **network:** an unstable link or a linked folder no longer keeps a home from its new address

## 0.72.69 (2026-12-31)

### Added

* **storage:** keep each application's data on its chosen drive, never on the server's disk when the drive is gone, and copy a memory card without touching it
* **backup:** guard included off-site copies and scope Kopia migration
* **backup:** show for each kind of data what a restore brings back, and check the saved recovery key
* **catalog:** the Wiki of a home follows our newest verified image
* **drive:** a disk is formatted only after all of it was read as empty, and every drive states its physical disk, age and uses
* **storage:** recommend household storage from measured free space and planned growth
* **catalog:** core versions wait for the owner, and a home is set up with them first

### Fixed

* **catalog:** raise installed images to their newest versions
* **network:** apply a new address only once it stays and only to a running home
* **backup:** a home with Kopia 0.23 gets its local backup again

## 0.72.68 (2026-12-31)

### Added

* **guard:** a new server asks kombify itself to be paired, switched off
* **logos:** draw every application's logo from kombify or the app itself and drop Logo Link
* **catalog:** homes install the newest application versions, raised every six hours

### Fixed

* **release:** reconcile pending StackKits upgrade retention on unchanged feeds
* **catalog:** the version raise survives an empty build cache

## 0.72.67 (2026-12-30)

### Added

* **homelab:** removing an own application names the data it leaves behind
* **use-cases:** the paired host gets its own access to Navidrome

### Fixed

* backup and network watcher survive a StackKits update
* **security:** updates work on a home nobody reached over SSH since its start

## 0.72.66 (2026-12-30)

### Added

* **homelab:** automatic updates install the newest version at once and the cards show it
* **ente:** publish temporary operator counts from a private node

## 0.72.65 (2026-12-30)

### Added

* **identity:** the device credential lives a day and renews by itself
* **own-app:** no support notice, closed host ports and drift for own applications; Debian 12 fix
* **identity:** a connected device opens the home for 30 days without another sign-in

### Fixed

* **homelab:** end the old system through systemd and keep address and sudo after a clean start

## 0.72.64 (2026-12-30)

### Added

* **identity:** the first passkey leads straight to connecting the device

## 0.72.63 (2026-12-30)

### Added

* **homelab:** start with a clean system from the connect command

### Fixed

* **golden-image:** let the image fit on common 16 GB disks
* **own-app:** refuse an image that does not fit on the disk, and say failed for an unfinished setup

## 0.72.62 (2026-12-30)

### Added

* **media:** set Jellyfin up for the home by itself, and keep a trial run from filling the disk

### Fixed

* **backup:** a slow start leaves no app stopped, and an update reads large sizes

## 0.72.61 (2026-12-30)

### Added

* **identity:** your assistant works in OpenCloud Files with its own separate account

### Fixed

* **identity:** accept the household in the server's Guard identity
* **own-app:** check documents, plain settings and registry answers more strictly
* **release:** publish StackKits OSS release automatically in ordinary Delivery
* **restore:** bind the recovery record to every copied volume
* **backup:** copy the volumes of a completed backup together
* **homelab:** bind release to the exact adoption from confirmation to the node

## 0.72.60 (2026-12-30)

### Fixed

* **own-app:** restart apps with a database, and keep the backup running beside a broken app
* **install:** print a usable first-run command for a local owner

## 0.72.59 (2026-12-30)

### Added

* **own-app:** apps of several containers, an isolated trial run, and a backup that keeps working

### Fixed

* **install:** give the complete command for a local-only Basement Kit

## 0.72.58 (2026-12-30)

### Added

* **identity:** your assistant reads your Papra documents with its own read-only key
* **identity:** let your assistant browse Emby libraries with a separate limited account
* **homelab:** let your assistant use a server's apps without a terminal

### Fixed

* **own-app:** own apps start with the current Docker Compose
* **own-app:** own apps start on a new Docker 29

### Reverted

* take the one-button connector pairing back out until the server proves its key

## 0.72.57 (2026-12-30)

### Fixed

* **own-app:** the first application of a home can be your own, and it is monitored

## 0.72.56 (2026-12-30)

### Added

* **identity:** your assistant reaches the apps on your server with its own limited access

### Fixed

* **homelab:** let the first setup finish on a server without Docker, and accept Mealie's storage path

## 0.72.55 (2026-12-30)

### Fixed

* **stackkits:** use the installed Home Assistant settings and keep uncertain brokers visible

## 0.72.54 (2026-12-29)

### Fixed

* **own-apps:** remove an own application and set Stack it limits from Homelab

## 0.72.53 (2026-12-29)

### Highlights

- When you select an empty Home Assistant area for removal, StackKits checks that your choice still matches the latest report. If the report has changed, select the area again before confirming.
- On Ubuntu, StackKits keeps your existing update settings and checks whether automatic security updates can run.

During `stackkit upgrade`, each application pauses for about 1 to 5 minutes.

### Fixed

* **security-baseline:** preserve existing Ubuntu update settings and verify the active apt policy

## 0.72.52 (2026-12-29)

### Fixed

* **homegraph:** require fresh consent for the exact unused Home Assistant area

## 0.72.51 (2026-12-29)

### Fixed

* **stackkits:** align the bundled Home Assistant integration with public 0.1.11

## 0.72.50 (2026-12-29)

### Fixed

* **homelab:** check a retained Home Assistant copy when its source is gone

## 0.72.49 (2026-12-29)

### Highlights

- If your server already runs Home Assistant, you can now confirm that you can still sign in without kombify before the first firewall setup. Open a separate SSH session with your own key and run `sudo stackkit host security confirm-access --approval <digest>` with the value shown for this setup. The command leaves your accounts, keys and firewall unchanged.
- When you read older service logs, entries from multiple containers now appear in time order across pages.

During `stackkit upgrade`, each application pauses for about 1 to 5 minutes.

### Fixed

* **homelab:** page older service logs without replay or missed lines (platform-vpcyqp)
* **homelab:** offer a first-setup approval only with a release that can complete it

## 0.72.48 (2026-12-29)

### Added

* **homelab:** the server prepares Docker only as approved

## 0.72.47 (2026-12-29)

### Added

* **homelab:** ask the owner before the first setup changes a server that already runs Home Assistant

### Fixed

* **home-graph:** say which difference a restore can write

## 0.72.46 (2026-12-29)

### Added

* **homelab:** carry kombify-connect 0.7.0 and kombify for Home Assistant 0.1.10

### Fixed

* **home-graph:** decide each Home Assistant name and each ambiguous room on its own
* **docs:** the options guide links only to published documents

## 0.72.45 (2026-12-29)

### Added

* **settings:** owners change the settings of every catalog app, and arrange Homelab's navigation
* **homelab:** take rights on an adopted Home Assistant back at once and release it across updates

### Fixed

* **host-security:** switch off SSH password logins only after your own key login is proven
* **homelab:** keep a Home Assistant plan valid across token renewal and ask about every gap
* **docs:** the public export passes again
* **release:** verify the exact Windows publisher on signed artifacts

## 0.72.44 (2026-12-29)

### Fixed

* **homelab:** diagnose failed service log reads without exposing process output

## 0.72.43 (2026-12-29)

### Fixed

* **ha:** verify backups and preserve room names in managed Home Assistant

## 0.72.42 (2026-12-29)

### Added

* **state-console:** add localization owning inputs, fix catalog findings and narrow-viewport layout

## 0.72.41 (2026-12-29)

### Fixed

* **homelab:** check the link sooner when its original Cloud address returns

## 0.72.40 (2026-12-29)

### Fixed

* **stackkits:** verify native Home Assistant backups before changing rooms

## 0.72.39 (2026-12-29)

### Fixed

* **stackkits:** protect managed Home Assistant recovery and retire notification access

## 0.72.38 (2026-12-29)

### Added

* **homelab:** bind the Home Assistant draft to its installed release and external services

### Fixed

* **rollback:** keep the release record of an undone app so it can be added again

## 0.72.37 (2026-12-28)

### Added

* **homelab:** list each add-on, community integration and storage of an existing Home Assistant
* **homelab:** read a Home Assistant OS or supervised installation without operating it
* **languages:** add French to the State Console and accept French Boxes

## 0.72.36 (2026-12-28)

### Fixed

* **runtime:** submit the current verified StackKits pin to the Homelab merge batch

## 0.72.35 (2026-12-28)

### Added

* **homelab:** name each Home Assistant installation the inventory found
* **homelab:** restore a server from its newest backup, and undo it

## 0.72.34 (2026-12-28)

### Added

* **connector:** offer the kombify connector on a Modern Homelab too
* **homelab:** show and pair the server connector, hide pairing codes in logs

## 0.72.33 (2026-12-28)

### Highlights

- New installations and upgrades now select the newest public StackKits release. If the installer cannot identify that release, it stops before installing anything.
- The compatibility page shows which checks have passed for that exact release. Earlier results do not carry over to a new version.

During `stackkit upgrade`, each application pauses for about 1 to 5 minutes.

### Fixed

* **release:** publish only the current StackKits version and qualify its own bytes

## 0.72.32 (2026-12-28)

### Fixed

* **website:** show only the newest release as install target and support basis
* **installer:** install and upgrade only to the newest regular release

## 0.72.31 (2026-12-28)

### Fixed

* **home-graph:** bind projections and queued actions to the adopted installation

## 0.72.30 (2026-12-28)

### Added

* **identity:** guided home sign-in for members and passkey reset on request

### Fixed

* **stackkits:** keep gVisor APT inputs readable under a restrictive umask

## 0.72.29 (2026-12-28)

### Added

* **wizard:** adult, child or guest when choosing apps for a person
* **identity:** a waiting person tells the Owner with one tap

## 0.72.28 (2026-12-28)

### Added

* **stackkits:** verify signed homelab configurations before accepting them

### Fixed

* **cli:** a refused plan names the release that wrote it and the way on

## 0.72.27 (2026-12-28)

### Added

* **home-graph:** list and remove areas no room uses any more

### Fixed

* **stackkits:** keep shared homelab files readable across application updates

## 0.72.26 (2026-12-28)

### Added

* **release:** bundle OpenTofu 1.13.13, docker provider 4.7.0 and coolify provider 0.1.42 (platform-mdvdmr)

### Fixed

* **advanced:** a change set can remove an app that leaves its Terramate root behind
* **checks:** read Homelab SSH controls from the host validator and restore Go formatting

## 0.72.25 (2026-12-28)

### Fixed

* **lifecycle:** an interrupted begin no longer blocks upgrades and verify keeps the stored inventory
* **stackkits:** keep interrupted CUE generations out of public exports

## 0.72.24 (2026-12-28)

### Fixed

* **homelab:** recover the original link after a missing address and diagnose expired leases

## 0.72.23 (2026-12-28)

### Fixed

* **stackkits:** keep internal tracking references out of generated release notes
* **homelab:** verify and stage StackKits updates before replacing the active pin

## 0.72.22 (2026-12-28)

### Fixed

* **stackkits:** restore Forgejo installs and derive image references from module declarations

## 0.72.21 (2026-12-28)

### Fixed

* **stackkits:** require a recoverable upgrade before migrating application data across majors

## 0.72.20 (2026-12-28)

### Fixed

* **stackkits:** verify Linux platform manifests before reporting registry availability
* **stackkits:** guard sandbox remediation and explain the actual host refusal

## 0.72.19 (2026-12-28)

### Fixed

* **stackkits:** stop dependent owners after a core runtime failure

## 0.72.18 (2026-12-28)

### Fixed

* **stackkits:** use the active module release source for OpenHands and registry aliases
* **stackkits:** bind release watches and shared advisories to their application owners

## 0.72.17 (2026-12-28)

### Fixed

* **release,rollback:** support offline rollback across provider bumps and bundle hashicorp/local 2.9.1
* **homelab:** verify the two enrolled browsers after a Basement restore
* **stackkits:** accept unchanged Family exports from the four-profile catalogs
* **stackkits:** require the installed runtime ID for app update qualification

## 0.72.16 (2026-12-28)

### Fixed

* **stackkits:** derive shared Core image pins from the installed catalog

## 0.72.15 (2026-12-27)

### Fixed

* **stackkits:** follow single-service image ownership through publication
* **stackkits:** bind Coolify and Basement service images to the installed catalog

## 0.72.14 (2026-12-27)

### Fixed

* **setup:** explain when to retry a rate-limited Vault sign-in
* **setup:** keep working Immich add-on keys when the plan changes
* **backup:** bound snapshot checks and report interrupted restore drills

## 0.72.13 (2026-12-27)

### Added

* **catalog:** plan a Property Management use case and a Paperwork Beta Tester profile

### Fixed

* **stackkits:** expose missing application update qualifications in the daily report
* **stackkits:** resolve local build versions from release tags on the checked-out history
* **stackkits:** derive app releases and module bumps from installed catalog images

## 0.72.12 (2026-12-27)

### Added

* **use-cases:** let a workload raise one application's memory limit

## 0.72.11 (2026-12-27)

### Fixed

* **setup:** stage Immich add-on credentials until the next authorized deployment
* **apply:** finish pending setup without repeating the runtime
* **stackkits:** explain occupied host ports without exposing listener identities

## 0.72.10 (2026-12-27)

### Fixed

* **apply:** start app network owners before their add-ons
* **blueprint:** show the local setup steps after importing a home
* **homelab:** propose the newest published StackKits version automatically

## 0.72.9 (2026-12-27)

### Fixed

* **blueprint:** safely resume a Family import after an interrupted save

## 0.72.8 (2026-12-27)

### Highlights

- Blueprint previews separate deployment readiness from technical support. Each selected server shows measured capacity, phase peaks and remaining headroom. Unknown or older measurements are identified. Approval covers the evidence shown.
- You can preview a released profile with `stackkit blueprint profile`. For Family, you can leave out the photo kiosk or choose the required setup levels for Photos and the kiosk and review the extra permissions. Files and Vault keep their own setup choices.

### Added

* **blueprint:** publish release-owned profiles and explicit per-application setup repairs
* **blueprint:** assess measured capacity and qualify exact configuration evidence

### Fixed

* **stackkits:** disable installed Nextcloud user during household removal
* **stackkits:** join a second local Basement on its own child zone before first apply

## 0.72.7 (2026-12-27)

### Added

* **blueprint:** preserve household changes across catalog and template updates

### Fixed

* **backup:** bind Kopia receipts to the manifest size
* **stackkits:** use native Pocket ID for Nextcloud invitations

## 0.72.6 (2026-12-27)

### Added

* **blueprint:** bind local choices and preview verified StackSpec changes
* **setup:** resolve module prerequisites and bootstrap levels before apply

### Fixed

* **stackkits:** order Euro-Office after the local Nextcloud network

## 0.72.5 (2026-12-27)

### Added

* **engine,renderer:** make AppModuleV3 single source for app rendering and lifecycle

## 0.72.4 (2026-12-27)

### Fixed

* **hostsecurity:** deny Modern inter-site link and special IPv6 ranges on skremote0 with backward-compatible transition
* **release:** bundle OpenTofu 1.12.15 and let Renovate follow every bundled program
* **release:** bundle Terramate 0.17.4 for fixed advisories

## 0.72.3 (2026-12-27)

### Fixed

* **stackkits:** derive Basement runtime custody sign-in site from initialized StackSpec

## 0.72.2 (2026-12-27)

### Added

* **stackkits:** export portable homelab blueprints

## 0.72.1 (2026-12-27)

### Fixed

* **stackkits:** complete manual recovery journal transitions, clean rollout status, and CLI website sync
* **stacks:** enforce candidate validation parity through execution

## 0.72.0 (2026-12-27)

### Added

* **access:** phone apps reach applications on a joined server, and no server takes another's place unseen
* **compat:** unlock 13-use-case Beta direct proofs and project v0.70.8
* **e2e:** record phase timing and bounded readiness retry on public-path second-device probe
* **homelab:** enforce Pro 200 GB / 500 GB remote-copy storage cap
* **homelab:** support local-build MCP bundles, align outbound approval ref, and wire bundle routes (WP-7B)
* **ownapplication:** local-build digest admission and Tier 4 MCP container bundle lifecycle (WP-7B)
* **ownapplication:** local-build node image importer with pinned local digest and firewall confinement (WP-7B)
* **reach:** a homelab on its own domain is usable from outside
* **smart-home:** extend Home Assistant LAN discovery helper to home TVs/displays and document device compatibility matrix
* **stackkits:** advance Beta use-case evidence for photos, media, files, and ai
* **stackkits:** the kombify connector is a managed service, off until the owner pairs the server
* **stackkits:** the Workbench host starts from the public archive, without a release token
* **stackkits:** wire guardproof packages and ReverseUnhealthyUpdate into CLI

### Fixed

* **guard:** use the pinned split executor identity for signed agent links
* **homelab,identity:** guide owner back after Pocket ID passkey setup and set Home Hub launchURL
* **homelab:** keep the body of a write whose digest the Gateway signed (, supersedes )
* **homelab:** paginate agent SSH receipts, harden command/JSON redaction, drop dead fallback
* **identity:** an approval asked for through sudo reaches the Hub
* **identity:** converge SkipConsent on joined-server TinyAuth clients during Authority Apply
* **localization:** add homelab-client owning metadata, measured layout budgets and beta catalog fixes
* **localization:** add measured layout budgets and DE QA polish for homelab-client keys
* **localization:** add measured layout budgets and DE QA polish for homelab-client overnight keys
* **release:** accept an omitted empty dispatch for the private 0.71.8 catalogue
* **release:** attest only the private companion for held StackKits v0.71.8
* **release:** refresh the advisory feed while Homelab runs a newer pre-release; v0.70.8 is recommended
* **release:** sign Guard and publish StackKits only from commits on main
* **stackkits:** classify all pre-execution servicecontrol errors as EffectNotApplied
* **stackkits:** complete checkpointed setup and bootstrap retry
* **stackkits:** distinguish GitHub Latest from the adopted Homelab release
* **stackkits:** report global bootstrap failures and reconcile interrupted setup safely
* **stackkits:** resolve household retry, post-apply hook, and gate readiness findings
* **stackkits:** wire Standard Mode local executor for offline-recovery and honor --chdir in guard-proof
* **stackkit:** wait for heartbeat output before command teardown
* **stacks:** align native import preview and apply validation
* **stacks:** restore runtime-tree builds, YAML-only candidate validation, parity handoff, and CLI limits

### Changed

* **stackkits:** reuse converged Apply authority in post-hooks without re-compiling CUE and fix Modern Homelab follow-up



## 0.71.19 (2026-12-27)

### Fixed

* **stackkits:** report global bootstrap failures and reconcile interrupted setup safely
* **stacks:** align native import preview and apply validation

## 0.71.18 (2026-12-27)

### Fixed

* **stackkit:** wait for heartbeat output before command teardown

## 0.71.17 (2026-12-27)

### Fixed

* **localization:** add measured layout budgets and DE QA polish for homelab-client overnight keys

## 0.71.16 (2026-12-26)

### Added

* **smart-home:** extend Home Assistant LAN discovery helper to home TVs/displays and document device compatibility matrix

## 0.71.15 (2026-12-26)

### Added

* **compat:** unlock 13-use-case Beta direct proofs and project v0.70.8

## 0.71.14 (2026-12-26)

### Fixed

* **stackkits:** distinguish GitHub Latest from the adopted Homelab release

## 0.71.13 (2026-12-26)

### Fixed

* **guard:** use the pinned split executor identity for signed agent links

## 0.71.12 (2026-12-26)

### Fixed

* **release:** accept an omitted empty dispatch for the private 0.71.8 catalogue

## 0.71.11 (2026-12-26)

### Fixed

* **release:** attest only the private companion for held StackKits v0.71.8

## 0.71.10 (2026-12-26)

### Fixed

* **release:** sign Guard and publish StackKits only from commits on main

## 0.71.9 (2026-12-26)

### Fixed

* **localization:** add measured layout budgets and DE QA polish for homelab-client keys

## 0.71.8 (2026-12-26)

### Changed

* **stackkits:** reuse converged Apply authority in post-hooks without re-compiling CUE and fix Modern Homelab follow-up

## 0.71.7 (2026-12-26)

### Fixed

* **release:** refresh the advisory feed while Homelab runs a newer pre-release; v0.70.8 is recommended

## 0.71.6 (2026-12-26)

### Fixed

* **identity:** converge SkipConsent on joined-server TinyAuth clients during Authority Apply
* **localization:** add homelab-client owning metadata, measured layout budgets and beta catalog fixes

## 0.71.5 (2026-12-26)

### Fixed

* **homelab:** keep the body of a write whose digest the Gateway signed (, supersedes )
* **stackkits:** classify all pre-execution servicecontrol errors as EffectNotApplied
* **stackkits:** wire Standard Mode local executor for offline-recovery and honor --chdir in guard-proof

## 0.71.4 (2026-12-25)

### Added

* **e2e:** record phase timing and bounded readiness retry on public-path second-device probe
* **homelab:** support local-build MCP bundles, align outbound approval ref, and wire bundle routes (WP-7B)
* **ownapplication:** local-build digest admission and Tier 4 MCP container bundle lifecycle (WP-7B)
* **ownapplication:** local-build node image importer with pinned local digest and firewall confinement (WP-7B)
* **stackkits:** advance Beta use-case evidence for photos, media, files, and ai
* **stackkits:** the kombify connector is a managed service, off until the owner pairs the server
* **stackkits:** wire guardproof packages and ReverseUnhealthyUpdate into CLI

### Fixed

* **homelab,identity:** guide owner back after Pocket ID passkey setup and set Home Hub launchURL
* **identity:** an approval asked for through sudo reaches the Hub

## 0.71.3 (2026-12-25)

### Added

* **homelab:** enforce Pro 200 GB / 500 GB remote-copy storage cap

## 0.71.2 (2026-12-25)

### Added

* **access:** phone apps reach applications on a joined server, and no server takes another's place unseen

## 0.71.1 (2026-12-25)

### Added

* **reach:** a homelab on its own domain is usable from outside
* **stackkits:** the Workbench host starts from the public archive, without a release token

### Fixed

* **homelab:** paginate agent SSH receipts, harden command/JSON redaction, drop dead fallback

## 0.71.0 (2026-12-25)

### Added

* a person uses and looks after their homelab from anywhere, and homes that already run get it
* **access:** the Home Assistant app works away from home under an address of its own
* **access:** the password vault opens away from home
* **access:** the phone app of a service opens with one address, at home and away
* **auth:** only Homelab's own key opens StackKits internal actions
* **home-assistant:** the managed Home Assistant brings kombify 0.1.3
* **home-assistant:** voice devices on the home network play spoken answers from the managed Home Assistant
* **homelab,stackkits:** allow additional custom domains beside a set-up homelab primary address
* **homelab:** a home finishes its way back after a power cut by itself
* **homelab:** a Modern Homelab gets its kombify.me address by itself
* **homelab:** an agent's SSH command runs exactly as its receipt shows it, or not at all
* **homelab:** the Windows program is Homelab Runtime everywhere, with its own setup and sign-in page
* **hub:** the Owner sees the vault's admin login after a passkey confirmation
* **owner:** a home-only homelab gets access on the go later, with the same passkey
* **photos:** the paired host gets this server's Immich address and a key for household counts
* **reach:** a homelab enrolls at kombify Me under a kombify account
* **setup:** the page that sets up a further device speaks seven languages
* **stackkits,homelab:** add fail-closed v2alpha1 to v2alpha2 StackSpec migration

### Fixed

* a restored home finds its setup file and a Modern Home starts without the Guard program
* **apply:** an optional part of an application can be switched off again
* **apps:** the five applications of a homelab work from installation to removal
* **backup:** a failed restore drill no longer blocks backups, and both servers of a Modern Homelab can drill
* **backup:** a homelab with Home Assistant has its backup and gets it back
* **backup:** a nightly backup first takes back a repair that was cut off
* **backup:** a nightly backup settles an interrupted upgrade once
* **ci:** the daily adoption step may read pull requests
* **cli:** refuse non-root Linux stackkit apply with actionable root_required guidance before host changes
* **cli:** report named upgrade steps, pre-stop snapshot notices, and periodic progress during stackkit upgrade
* **docs:** the public export passes again
* **drift:** the host check knows which server of a Modern Homelab it runs on
* **files:** Files opens in the reader's language instead of English
* **files:** Files under Coolify opens without a second sign-in, and kept passwords stay on the core network
* **guard:** the signed runtime tree carries the home connector again, built from a pinned commit
* **home-assistant:** the managed Home Assistant no longer switches a relay that is called a door, gate or lock
* **home-assistant:** the managed Home Assistant stays reachable after its first five minutes
* **homelab,identity:** keep Step 5 on profile choice, close Vaultwarden SSO gaps, and fix accountless Vault/checked copy (, , )
* **homelab,stackkits:** exclude 198.18.0.0/15 link IPs from server inventory and scope Modern access.json per node
* **homelab:** a home opens right after the set-up, and use cases can be added again after a failed change
* **homelab:** a Modern Homelab can be deleted, Home signs each removal on the Cloud server
* **homelab:** faults a fresh hosted home on the go showed
* **homelab:** run the full Postgres tenant-isolation suite and refresh the release lock
* **home:** nobody takes over an unlinked Photos account by changing their own mail address
* **hostsecurity:** an agent's SSH sign-in works on managed servers, and packages install outside Homelab's executor
* **identity:** a lost recovery answer no longer costs the recovery code
* **identity:** a person signs in to their own home from outside
* **identity:** a setup cut off after the sign-in part can be finished
* **identity:** a stolen device can no longer lock the Owner out by removing the others
* **identity:** give no hosted home the sign-in key of the Homelab image
* **identity:** keep the sign-in address a homelab serves, whatever setup arrives
* **identity:** the apps of a managed home trust its sign-in
* **identity:** the Hub speaks the reader's language in errors and approvals
* **identity:** two Hub errors say what helps again
* **installer:** no success without a backup
* **lifecycle:** a failed release returns with its data, a long repair finishes, and an interrupted one has a way out
* **lifecycle:** an update sets the applications up, and sudo leaves the homelab folder to its owner (, )
* **modern-homelab:** enable Home server application owner setup for single-passkey sign-in
* **reach:** clear way-back switchedOff, branch home-only wording, and name active local backup lock
* **release:** enforce main-only source and signature verification in release workflows
* **release:** the public documentation links only to pages that are public
* **release:** the public stackkit command reaches no private package again
* **remove:** a Cloud server removes its own core, also after Home ended its access
* **restore:** a restored home carries the retired compose target to opentofu
* **stackkits,homelab:** redirect bare Hub root, unify at-home passkey connect, humanize setup errors, and recommend Basement Kit for own servers (, )
* **stackkits,homelab:** retained Apply service fallback and not_applied privileged-route settlement
* **stackkits:** remove host systemd units on stackkit remove and list joined Cloud apps in Home Hub
* the first StackKits commands say what is missing, sudo is asked again, the device page speaks every language
* **upgrade,guard:** refresh Guard executable digest across upgrades and recovery
* **upgrade:** a return asks before it discards new data, and always finishes
* **use-cases,homelab:** enable automatic updates and observe-release for multi-app use cases
* **use-cases:** app updates render on managed homes, prepare before they stop the app, and bring it back
* **use-cases:** one application of a use case with several can be updated
* **vault:** the Owner opens the vault with the passkey in every homelab

### Changed

* **deploy:** move Guard wait off heavy slot and optimize Homelab Dockerfile
* **release:** a public release builds and publishes on own runners, Windows only signs
* **stackkits,homelab:** eliminate repeated CUE compiles in final setup and fix LAN DNS, host security, Gitea 28.5.0, and encryption key checks (, )
* **stackkits,homelab:** skip redundant reach connector recreate and Origin CA force-rotation on additive rollouts



## 0.70.19 (2026-12-25)

### Added

* **access:** the Home Assistant app works away from home under an address of its own

### Fixed

* **cli:** refuse non-root Linux stackkit apply with actionable root_required guidance before host changes
* **docs:** the public export passes again
* **homelab,stackkits:** exclude 198.18.0.0/15 link IPs from server inventory and scope Modern access.json per node
* **hostsecurity:** an agent's SSH sign-in works on managed servers, and packages install outside Homelab's executor

### Changed

* **deploy:** move Guard wait off heavy slot and optimize Homelab Dockerfile

## 0.70.18 (2026-12-25)

### Added

* **stackkits,homelab:** add fail-closed v2alpha1 to v2alpha2 StackSpec migration

### Fixed

* **files:** Files opens in the reader's language instead of English
* **files:** Files under Coolify opens without a second sign-in, and kept passwords stay on the core network
* **home:** nobody takes over an unlinked Photos account by changing their own mail address
* **identity:** a lost recovery answer no longer costs the recovery code
* **identity:** a stolen device can no longer lock the Owner out by removing the others
* **identity:** the Hub speaks the reader's language in errors and approvals
* **identity:** two Hub errors say what helps again
* **modern-homelab:** enable Home server application owner setup for single-passkey sign-in
* **stackkits,homelab:** redirect bare Hub root, unify at-home passkey connect, humanize setup errors, and recommend Basement Kit for own servers (, )

### Changed

* **stackkits,homelab:** eliminate repeated CUE compiles in final setup and fix LAN DNS, host security, Gitea 28.5.0, and encryption key checks (, )

## 0.70.17 (2026-12-25)

### Added

* **photos:** the paired host gets this server's Immich address and a key for household counts

### Fixed

* **cli:** report named upgrade steps, pre-stop snapshot notices, and periodic progress during stackkit upgrade
* **release:** enforce main-only source and signature verification in release workflows
* **stackkits:** remove host systemd units on stackkit remove and list joined Cloud apps in Home Hub
* **use-cases,homelab:** enable automatic updates and observe-release for multi-app use cases

## 0.70.16 (2026-12-25)

### Fixed

* **release:** the public documentation links only to pages that are public

## 0.70.15 (2026-12-25)

### Fixed

* **upgrade,guard:** refresh Guard executable digest across upgrades and recovery

## 0.70.14 (2026-12-25)

### Added

* **access:** the phone app of a service opens with one address, at home and away
* **homelab,stackkits:** allow additional custom domains beside a set-up homelab primary address
* **homelab:** a Modern Homelab gets its kombify.me address by itself

### Fixed

* **homelab:** run the full Postgres tenant-isolation suite and refresh the release lock
* **use-cases:** one application of a use case with several can be updated

## 0.70.13 (2026-12-25)

### Fixed

* **backup:** a nightly backup settles an interrupted upgrade once
* **homelab:** a home opens right after the set-up, and use cases can be added again after a failed change
* **release:** the public stackkit command reaches no private package again

## 0.70.12 (2026-12-25)

### Added

* **setup:** the page that sets up a further device speaks seven languages

### Fixed

* **backup:** a nightly backup first takes back a repair that was cut off
* **homelab:** faults a fresh hosted home on the go showed
* **identity:** the apps of a managed home trust its sign-in

## 0.70.11 (2026-12-25)

### Added

* **homelab:** a home finishes its way back after a power cut by itself
* **homelab:** the Windows program is Homelab Runtime everywhere, with its own setup and sign-in page

### Fixed

* **ci:** the daily adoption step may read pull requests
* **guard:** the signed runtime tree carries the home connector again, built from a pinned commit
* **lifecycle:** an update sets the applications up, and sudo leaves the homelab folder to its owner (, )

## 0.70.10 (2026-12-25)

### Fixed

* **vault:** the Owner opens the vault with the passkey in every homelab

## 0.70.9 (2026-12-25)

### Added

* **owner:** a home-only homelab gets access on the go later, with the same passkey

## 0.70.8 (2026-12-25)

### Added

* a person uses and looks after their homelab from anywhere, and homes that already run get it
* **access:** the password vault opens away from home
* **auth:** only Homelab's own key opens StackKits internal actions
* **homelab:** an agent's SSH command runs exactly as its receipt shows it, or not at all
* **reach:** a homelab enrolls at kombify Me under a kombify account

### Fixed

* **apps:** the five applications of a homelab work from installation to removal
* **backup:** a failed restore drill no longer blocks backups, and both servers of a Modern Homelab can drill
* **identity:** a person signs in to their own home from outside
* **identity:** a setup cut off after the sign-in part can be finished
* **lifecycle:** a failed release returns with its data, a long repair finishes, and an interrupted one has a way out
* the first StackKits commands say what is missing, sudo is asked again, the device page speaks every language
* **upgrade:** a return asks before it discards new data, and always finishes

### Changed

* **release:** a public release builds and publishes on own runners, Windows only signs

## 0.70.7 (2026-12-24)

### Fixed

* **apply:** an optional part of an application can be switched off again
* **installer:** no success without a backup
* **use-cases:** app updates render on managed homes, prepare before they stop the app, and bring it back

## 0.70.6 (2026-12-24)

### Fixed

* **backup:** a homelab with Home Assistant has its backup and gets it back

## 0.70.5 (2026-12-24)

### Added

* **home-assistant:** voice devices on the home network play spoken answers from the managed Home Assistant

### Fixed

* **home-assistant:** the managed Home Assistant stays reachable after its first five minutes

## 0.70.4 (2026-12-24)

### Fixed

* **drift:** the host check knows which server of a Modern Homelab it runs on
* **home-assistant:** the managed Home Assistant no longer switches a relay that is called a door, gate or lock
* **identity:** give no hosted home the sign-in key of the Homelab image
* **identity:** keep the sign-in address a homelab serves, whatever setup arrives

## 0.70.3 (2026-12-24)

### Fixed

* **homelab:** a Modern Homelab can be deleted, Home signs each removal on the Cloud server
* **restore:** a restored home carries the retired compose target to opentofu

## 0.70.2 (2026-12-24)

### Fixed

* **remove:** a Cloud server removes its own core, also after Home ended its access

## 0.70.1 (2026-12-24)

### Fixed

* a restored home finds its setup file and a Modern Home starts without the Guard program

## 0.70.0 (2026-12-24)

### Added

* **auth:** exclude kombify-launch on Vault hosts and add Hub passkey protection hint
* **backup:** a lost home comes back on an empty server from its remote copy
* **backup:** every server backs itself up, with a connected drive and photos
* **backup:** move an application between Home and the joined Cloud server and back
* **backup:** relocate an application between nodes of one StackSpec with its data
* **backup:** the remote copy carries the settings and keys of its server
* **cloud:** the apps of a Cloud home open in a browser, the owner's first device connects with the passkey
* **drives:** restore a whole home from a backup drive and keep FAT32 copies intact (, )
* **engine:** render 36 more applications from their module declaration
* **engine:** render Cloudreve from its embedded #AppModuleV3 module
* **engine:** render seven more applications from their module declarations
* **home-assistant:** the managed Home Assistant brings kombify and finds devices
* **home-assistant:** the managed Home Assistant says when kombify is not connected
* **home-assistant:** the managed Home Assistant shows pictures, films and sound on the players of the home
* **home-assistant:** the managed Home Assistant wakes the Companion while the person speaks
* **homelab:** an app names its database, its support end and the recommended version
* **homelab:** bring a lost homelab back, or hold the only key to its copy
* **homelab:** change the applications of a Modern Homelab after its setup
* **homelab:** delete a homelab as it is when the deletion starts, both servers included
* **homelab:** drive the Modern Homelab link through a closed Guard step table
* **homelab:** every newer app version is offered with kombify's recommendation
* **homelab:** keep a Modern Homelab connected by renewing its link
* **homelab:** one command publishes the live version to the public repository
* **homelab:** one passkey approval at home finishes a Modern Homelab cloud server
* **homelab:** register the sign-in of apps on a joined server
* **homelab:** roll out a Modern Homelab's two servers as one job
* **homelab:** set up sign-in recovery in the app
* **homelab:** support any and gcp providers in paid-journey-receipts
* **homelab:** the remote backup copy comes with the plan
* **homelab:** the Windows files of the public release are signed
* **hub:** show the Owner the ways to each service
* **identity:** add Owner passkey step-up enablement, link projection, and CLI for kombify sign-in
* **identity:** run applications with their own sign-in on a joined server
* **lease:** hold one node action_lease for CLI writers, host-exec and watchdog
* **mail:** add SnappyMail installable webmail alternative under consolidated mail use case
* **modern-homelab:** back up the Cloud server and bring a lost one back from its own copy
* **modern-homelab:** run OpenTofu on both servers and default to it
* **modern:** apply and verify each Modern Homelab node on its own (, S2a)
* **modern:** carry the inter-site link's service and run each server's own install steps
* **modern:** the Cloud server signs people in with the passkeys of its home
* **modern:** the home server approves the removal of an application on the Cloud server
* **modern:** the home server of a Modern Homelab backs itself up
* **modern:** the link between home and cloud holds on real servers
* **release:** recommend a version from recorded direct proofs
* **stackkit:** guided database and cache move on the node
* **stackkit:** settle retired settings and cloud sign-in policy on legacy StackSpecs

### Fixed

* **access:** send the home's sign-in address to the home's DNS on Linux, Windows and macOS
* **apply:** an app can be set up after its first setup was interrupted
* **architecture:** keep legacy v1 model out of renderer dependencies
* **auth:** a signed-in session alone adds no passkey
* **backup:** a Cloud server without an application has nothing to back up
* **backup:** a further server seals its copies to the homelab's recovery key
* **backup:** a home of any age is backed up from its last signed Apply
* **backup:** a power cut during a backup costs neither the apps nor the backups
* **backup:** finish the setup of a Cloud server with off-site backup
* **backup:** report stack_not_applied and preserve StackKits backup refusal reasons in Guard
* **backup:** wait for a service that is restarting
* **basement:** wait for LAN DNS and trusted step-ca before requesting local certificates
* **ci:** pass the private module reader key to the Go pre-merge check
* **cloud-kit:** a service with several addresses generates and every name is served
* **cloud-kit:** flat kombify.me names generate again, and Google Compute Engine is recognized as KVM
* **cloud-kit:** generate a homelab with an external Home Assistant
* **cloud-kit:** resume the first apply, activate restores and default to OpenTofu
* **delivery:** fail a public StackKits release before the tag, not after
* **delivery:** publish a public StackKits release to the end
* **delivery:** sync the delivery runtime with its dispatch-reconcile helper
* **delivery:** tag the private source commit on every public StackKits release
* **deps:** update internal products
* **dev:** the Owner opens OpenCode in the browser of a connected device
* **docs:** application facts match the catalog again
* **docs:** the public CLI reference links only to public pages, application facts match the catalog
* **drift:** classify standalone Compose status as drift or unavailable before a Standard reconcile
* **drives:** backup and media drives are safe to use, and the owner can open their copy
* **federation:** keep link custody across carried-over relocation binding
* **feed:** the daily application update feed builds again
* **guard-release:** extract the Advanced operations catalog without a SIGPIPE-prone probe
* **guard-release:** keep authenticated native Delivery children when the declared version advances on main
* **guard:** bind the signed release to the admitted source when main advances
* **home-assistant:** Google Cast and Sonos find their players in the managed Home Assistant
* **homelab:** a delivery takes the release commit it is given
* **homelab:** a remote copy the server finished no longer counts as failed
* **homelab:** a second press settles an interrupted StackKits update
* **homelab:** a Windows version that is already public is not built and signed again
* **homelab:** bind Windows update and rollback to the published installers
* **homelab:** deliver the service leg through deploy.yml homelab-service target
* **homelab:** give the homelab-service render job the fallback job's token permissions
* **homelab:** Homelab Connected for Windows gets the update feed its clients ask for
* **homelab:** installed Homelab Connected 0.63.4 and 0.57.3 can update themselves
* **homelab:** make a home at home controllable, repairable and extendable
* **homelab:** name the server on every Wallet item Homelab writes for it
* **homelab:** prove connected free guest absence after interrupted startup
* **homelab:** ship the household worker with the Homelab release
* **homelab:** start self-hosted installs, name registration failures, show remote access readiness (, , )
* **homelab:** the Windows release may create its tag, and the B2 and C journeys test the signed build and the Gateway
* **homelab:** verify explicit IONOS and Centron packages through the managed wizard
* **identity:** end a member's earlier invitation link when a new one is made
* **identity:** keep withdrawn rights withdrawn and one sign-in working across restore, own domains and a second server
* **identity:** the owner of a standalone Cloud home can approve a new recovery code in the Hub
* **install:** keep the Home Hub and the boot order after a sudo install
* **journeys:** materialize the B3 baseline helper and prove a refused launch
* **journeys:** validate only the local B3 or Connected Free scenario selected
* **modern:** an app can be removed after a Guard update and added again
* **modern:** harden 5 two-server relocation defects found in live proof
* **modern:** install wireguard-tools for the link and let an app be removed
* **modern:** keep applications that need a secret off the Cloud server of a Modern Homelab
* **modern:** let each server of a Modern Homelab apply and verify its own federation part
* **modules:** the password vault and seven other apps answer right after a start
* **os-compat:** run the Proxmox lab lane on rack-pve with its own custody
* **owner:** ask again when Pocket ID is briefly busy while the owner link is replaced
* **photos:** let the official Immich app connect and sign in at home
* **release:** hold a public release back from the default upgrade target
* **release:** the Guard step accepts a restarted service step
* **remove:** a removal no longer fails after a change of RAM, CPU or disk size
* **security:** load the Cloud host firewall again after a restart
* **service:** an older release starts a stopped service despite newer host facts
* **stackkit:** restore check:compile (shortDigest and passkeylink boundary)
* **stackkits,homelab:** refuse approved restart when applied plan changed
* **stackkits:** a command that only looks no longer writes the Inventory
* **stackkits:** admit a Cloud server to the plan Home generated, and read a mount that is listed twice
* **stackkits:** probe Cloud core router on loopback and classify core runtimes as CriticalityCore
* **stackkits:** the drift check knows the kit of a managed home
* **transfer:** move Immich with its photo library to another server
* **transfer:** verify, back up and move applications to a server that joined another server's home
* **upgrade:** an upgrade finishes on a slow or large home and is repeated with the same command
* **upgrade:** bring a Pocket ID 2 homelab up on Pocket ID 3 and let a recovered upgrade continue
* **upgrade:** download the new images before the applications stop
* **upgrade:** keep verify, backup and the new release's command working across an upgrade
* **upgrade:** repair what the review of the upgrade change found
* **upgrade:** survive a file that vanishes during the copy and answer a repeated upgrade
* **vault:** the owner can create the vault account at every set-up depth
* **vault:** the owner can create the vault account without a mail server
* **watchdog:** keep deliberately stopped containers stopped

### Changed

* **ci:** compile changed Go package trees without PR cache uploads
* **ci:** pull request checks run on the owned runner
* **ci:** share a hosted checkout for Go and Node pre-merge checks
* **delivery:** publish the verified site bundle once and remove disposable catalog runs
* **delivery:** releases keep their compiler cache across StackKits versions
* **delivery:** resolve and compile the release plan on one runner
* **delivery:** trim tool setup for StackKits and Homelab operations
* **identity:** the identity signer decrypts the certificate key once, not six times every half minute
* **stackkits:** a backup command resolves the plan once per look



## 0.69.19 (2026-12-23)

### Fixed

* **architecture:** keep legacy v1 model out of renderer dependencies
* **modern:** install wireguard-tools for the link and let an app be removed
* **upgrade:** survive a file that vanishes during the copy and answer a repeated upgrade

## 0.69.18 (2026-12-23)

### Added

* **backup:** move an application between Home and the joined Cloud server and back
* **drives:** restore a whole home from a backup drive and keep FAT32 copies intact (, )
* **home-assistant:** the managed Home Assistant brings kombify and finds devices
* **home-assistant:** the managed Home Assistant says when kombify is not connected
* **homelab:** an app names its database, its support end and the recommended version
* **homelab:** one command publishes the live version to the public repository
* **homelab:** the Windows files of the public release are signed
* **stackkit:** guided database and cache move on the node

### Fixed

* **backup:** a Cloud server without an application has nothing to back up
* **federation:** keep link custody across carried-over relocation binding
* **homelab:** a Windows version that is already public is not built and signed again
* **homelab:** Homelab Connected for Windows gets the update feed its clients ask for
* **homelab:** installed Homelab Connected 0.63.4 and 0.57.3 can update themselves
* **owner:** ask again when Pocket ID is briefly busy while the owner link is replaced
* **stackkits:** a command that only looks no longer writes the Inventory

### Changed

* **ci:** pull request checks run on the owned runner
* **delivery:** releases keep their compiler cache across StackKits versions
* **stackkits:** a backup command resolves the plan once per look

## 0.69.17 (2026-12-23)

### Added

* **homelab:** bring a lost homelab back, or hold the only key to its copy
* **homelab:** every newer app version is offered with kombify's recommendation

### Fixed

* **backup:** wait for a service that is restarting
* **drives:** backup and media drives are safe to use, and the owner can open their copy
* **homelab:** a delivery takes the release commit it is given
* **homelab:** name the server on every Wallet item Homelab writes for it
* **stackkits,homelab:** refuse approved restart when applied plan changed
* **stackkits:** admit a Cloud server to the plan Home generated, and read a mount that is listed twice
* **vault:** the owner can create the vault account at every set-up depth

## 0.69.16 (2026-12-23)

### Added

* **modern-homelab:** back up the Cloud server and bring a lost one back from its own copy

## 0.69.15 (2026-12-23)

### Added

* **backup:** a lost home comes back on an empty server from its remote copy
* **backup:** the remote copy carries the settings and keys of its server
* **homelab:** change the applications of a Modern Homelab after its setup
* **stackkit:** settle retired settings and cloud sign-in policy on legacy StackSpecs

### Fixed

* **backup:** a further server seals its copies to the homelab's recovery key

## 0.69.14 (2026-12-22)

### Added

* **homelab:** support any and gcp providers in paid-journey-receipts
* **modern:** the link between home and cloud holds on real servers

### Fixed

* **access:** send the home's sign-in address to the home's DNS on Linux, Windows and macOS
* **auth:** a signed-in session alone adds no passkey
* **docs:** application facts match the catalog again
* **feed:** the daily application update feed builds again
* **homelab:** the Windows release may create its tag, and the B2 and C journeys test the signed build and the Gateway
* **identity:** the owner of a standalone Cloud home can approve a new recovery code in the Hub
* **modern:** keep applications that need a secret off the Cloud server of a Modern Homelab
* **remove:** a removal no longer fails after a change of RAM, CPU or disk size
* **stackkit:** restore check:compile (shortDigest and passkeylink boundary)

## 0.69.13 (2026-12-22)

### Added

* **homelab:** one passkey approval at home finishes a Modern Homelab cloud server
* **identity:** add Owner passkey step-up enablement, link projection, and CLI for kombify sign-in
* **mail:** add SnappyMail installable webmail alternative under consolidated mail use case
* **modern:** the home server approves the removal of an application on the Cloud server

### Fixed

* **backup:** a power cut during a backup costs neither the apps nor the backups
* **cloud-kit:** a service with several addresses generates and every name is served
* **docs:** the public CLI reference links only to public pages, application facts match the catalog
* **service:** an older release starts a stopped service despite newer host facts
* **stackkits:** the drift check knows the kit of a managed home

## 0.69.12 (2026-12-22)

### Highlights

This version follows v0.69.11 and repairs it. v0.69.10 and v0.69.11 were never the recommended version; what is new since v0.67.18 is in their sections below.

- **Cloud servers:** the apps of a home that runs on one Cloud server open in a browser. The owner connects the first phone or computer with one passkey sign-in in the new Homelab Hub, without a terminal. The owner creates the account of the password vault directly in the browser; no mail server is needed (#6149, #6151).
- **Upgrades:** `stackkit upgrade` is no longer ended after 15 minutes. Each step has its own limit, the new images are downloaded while the applications still run, and an interrupted upgrade is finished by running the same command again (#6143, #6147, #6153).
- **Backup:** a homelab of any age is backed up again, also when the installed version no longer accepts a field of its stored description.

### Added

* **backup:** an off-site store can be attached to a running server

### Fixed

* **cloud-kit:** the apps of a standalone Cloud home open in a browser. An existing home gets this with `stackkit generate` and `stackkit apply` of this version
* **upgrade:** no single limit covers the whole upgrade any more; an interrupted upgrade continues with the same command; it stops before it interrupts anything when the new images do not fit on the disk (#6143, #6147, #6153)
* **upgrade:** `stackkit service start` and `stop` work with the new command while the home still runs the previous version, for homes from v0.66.0 on (#6143, #6147)
* **apply:** `stackkit apply` and `stackkit upgrade` wait up to 10 minutes for the first start of an application
* **backup:** the backup of a home reads the last Apply the owner signed, and a refused description names the fields that are not accepted
* **vault:** the owner creates the account of the password vault directly in the browser; no mail server is needed

### Changed

* **modern-homelab:** the Cloud server signs people in with the passkeys of its home. The Modern Homelab is not released yet
* **modern-homelab:** the home server backs itself up like a Basement Kit

## 0.69.11 (2026-12-22)

### Highlights

This version follows v0.69.10 and repairs it. v0.69.10 was never the recommended version; what is new since v0.67.18 is in its section below.

- **Cloud servers with off-site backup:** `stackkit apply` finishes again. In v0.69.10 it stopped with "Cloud offsite snapshot did not complete".
- **Upgrades:** `stackkit verify`, `stackkit apply` and the automatic local backup work directly after an upgrade, and the new version is downloaded before the applications stop. During the upgrade, each application stands still for about 1 to 5 minutes.

### Fixed

* **backup:** the check of an off-site backup target backs up and restores each volume of the core itself
* **upgrade:** a homelab can be upgraded with the `stackkit` command of the new version. Servers on a slow line need this way, because versions before v0.67.18 give the download only 30 seconds
* **cloud-kit:** a Cloud Kit with flat kombify.me names generates again, and a Google Compute Engine server is recognised as KVM

### Changed

* **upgrade:** `stackkit upgrade` says at its end how to update the server's own `stackkit` command
* **modern-homelab:** the inter-site link carries its service, and each server runs its own install steps. The Modern Homelab is not released yet

## 0.69.10 (2026-12-22)

### Highlights

This version follows v0.67.18. The versions 0.68.0 to 0.69.9 were not published; their sections in the changelog are part of it.

- **Removed platforms:** Komodo, Dokploy, Runtipi and the core that carried Coolify 4.1.2 are gone. Coolify stays available through the Marketplace. A homelab that still uses one of them is refused before anything changes.
- **Upgrade from v0.65.4 or older:** the homelab comes up again after the change to Pocket ID 3, and an upgrade that was recovered no longer blocks later applies.
- **Backups without setup:** every server backs itself up without a plan, an account or a manual step, photos included, and keeps a second copy on a connected drive with `stackkit drive`.
- **Cloud Kit servers:** a first installation on a new cloud server completes, and the firewall is loaded again after a restart (#6023, #6059).

### Security

* **identity:** a sign-in on the home network ends after one hour at the latest, so a removed person whose browser stayed open loses access. An existing server gets this with its next Apply
* **identity:** a new invitation link for a household member ends the earlier one at once

### Added

* **identity:** an application that signs people in itself, such as Immich, Vaultwarden or Jellyfin, runs on a server that joined another server's home and opens with the same passkey

### Changed

* **applications:** every curated application renders from its own module. A homelab whose stored bundle differs is refused until its plan is resolved again
* **cli:** the code of StackKits 0.6 is gone, with the commands that only refused and the version 1 schemas. A 0.6 definition is still recognised and answered with the way to migrate it (#6062, #6069)

### Fixed

* **transfer:** Immich can be moved to another server with its photo library
* **automation:** Activepieces can be applied
* **backup:** `stackkit backup photos` works for callers that ask for JSON

## 0.69.9 (2026-12-22)

### Security

* **cloud:** the firewall of a Cloud Kit server is loaded again after a restart. An existing server gets this with its next Apply or upgrade

## 0.69.8 (2026-12-22)

### Changed

* **transfer:** an application that signs people in itself is refused on a server that joined another home before its source stops
* **applications:** removed Komodo, Dokploy, Runtipi and the core that carried Coolify 4.1.2. Coolify stays available through the Marketplace. A homelab that still uses one of them is refused before anything changes

### Fixed

* **transfer:** a server that joined another home is verified, backed up and receives a moved application, and a move whose first apply failed can be aborted
* **services:** the sign-in, ID and hub services of a home installed with Basement Kit report their real state and can be restarted

## 0.69.7 (2026-12-22)

### Added

* **backup:** every server backs itself up without a plan, an account or a manual step, and keeps a second copy on a connected drive with `stackkit drive`
* **photos:** photos are part of every backup
* **identity:** set up owner recovery without a terminal, with the recovery key and code encrypted to the owner's browser

### Changed

* **identity:** restoring an owner's recovery set revives no right that was withdrawn after the set was written

### Fixed

* **upgrade:** a homelab installed with v0.65.4 or older comes up again after the upgrade to Pocket ID 3, and an upgrade that was recovered no longer blocks later applies
* **identity:** a second server joins a home on `lab.home`, and a new device can be enrolled after a repeated `generate` and `apply`
* **photos:** the official Immich app connects and signs in at home

## 0.69.6 (2026-12-22)

### Added

* **engine:** render 43 more applications from their module declarations (#6006, #6024)
* **hub:** show the owner the ways to each service
* **modern:** apply and verify each Modern Homelab node on its own

### Fixed

* **cloud-kit:** probe the Cloud core router on loopback and count the core runtimes as required, so a first installation on a new cloud server completes
* **cloud-kit:** resume the first apply, activate restores and default to OpenTofu
* **cloud-kit:** generate a homelab with an external Home Assistant
* **install:** keep the Home Hub and the boot order after a sudo install
* **release:** publish a public release to the end (#6027, #6030)

## 0.69.5 (2026-12-21)

### Added

* **backup:** relocate an application between nodes of one StackSpec with its data
* **engine:** render Cloudreve from its embedded #AppModuleV3 module
* **lease:** hold one node action_lease for CLI writers, host-exec and watchdog

### Fixed

* **basement:** wait for LAN DNS and trusted step-ca before requesting local certificates
* **ci:** pass the private module reader key to the Go pre-merge check
* **deps:** update internal products
* **drift:** classify standalone Compose status as drift or unavailable before a Standard reconcile
* **guard-release:** extract the Advanced operations catalog without a SIGPIPE-prone probe
* **homelab:** deliver the service leg through deploy.yml homelab-service target
* **homelab:** give the homelab-service render job the fallback job's token permissions
* **homelab:** start self-hosted installs, name registration failures, show remote access readiness (, , )
* **journeys:** validate only the local B3 or Connected Free scenario selected
* **os-compat:** run the Proxmox lab lane on rack-pve with its own custody
* **watchdog:** keep deliberately stopped containers stopped

## 0.69.4 (2026-12-21)

### Fixed

* **guard-release:** keep authenticated native Delivery children when the declared version advances on main

## 0.69.3 (2026-12-21)

### Fixed

* **homelab:** bind Windows update and rollback to the published installers
* **homelab:** prove connected free guest absence after interrupted startup
* **homelab:** verify explicit IONOS and Centron packages through the managed wizard

## 0.69.2 (2026-12-21)

### Added

* **auth:** exclude kombify-launch on Vault hosts and add Hub passkey protection hint

## 0.69.1 (2026-12-21)

### Fixed

* **journeys:** materialize the B3 baseline helper and prove a refused launch

## 0.69.0 (2026-12-21)

### Added

* **access:** default authenticated routes to remote-private in #AccessPolicyV2 and align local-only docs
* **guard:** the runtime tree carries and links kombify-connect
* **homelab:** verify installed Workbench device keys on the admitted Windows runner

### Fixed

* **architecture-v2:** keep renderer contract hashes in step with image bumps
* **build:** align StackKits and Homelab builders with Go 1.27.5
* **ci:** use the requalified Homelab app contract for Render admission
* **delivery:** compare queued website releases with live Pages production
* **delivery:** verify the admitted module snapshot across queued releases
* **guard-qualification:** retry keyless signing with fresh cosign runs
* **homelab:** bind local paid runs and Windows device custody to verified sources
* **homelab:** check the current Render recipe before scheduling image builds
* **homelab:** fetch the exact signed Guard release before managed qualification
* **homelab:** managed lanes read provider custody from homelab-stg-lane environment secrets
* **homelab:** prove B2 Windows update and rollback with bounded owned cleanup
* **homelab:** verify the authenticated plan before accepting the Render build
* **install:** preserve installer environment explicitly across sudo-rs for generate and apply
* **journeys:** exercise Connected free on a private KVM guest and verify scoped teardown
* **journeys:** follow the released Core Trio through its full rack lifecycle
* **journeys:** verify paid server runs against the served StackKits release and runtime
* **stackkits:** bind runtime consumers to the verified published release
* **stackkits:** verify embedded sources and generated inventory when the release contract changes
* **test-window:** accept a rack KVM guest's own cleanup receipt as cleanup proof of a failed build service-compat window run
* **tool-update:** align rendered application references with catalog updates
* **tool-update:** derive Jellyfin and Vaultwarden Compose pins from the catalog
* **tool-update:** regenerate application facts with every image bump
* **tool-update:** resolve shared Foundation images and preserve observed tags

### Changed

* **homelab:** reuse Go packages in the qualified image build



## 0.68.19 (2026-12-21)

### Fixed

* **build:** align StackKits and Homelab builders with Go 1.27.5

## 0.68.18 (2026-12-21)

### Fixed

* **homelab:** verify the authenticated plan before accepting the Render build

## 0.68.17 (2026-12-21)

### Fixed

* **homelab:** prove B2 Windows update and rollback with bounded owned cleanup

## 0.68.16 (2026-12-21)

### Fixed

* **stackkits:** verify embedded sources and generated inventory when the release contract changes

## 0.68.15 (2026-12-21)

### Fixed

* **homelab:** bind local paid runs and Windows device custody to verified sources

## 0.68.14 (2026-12-21)

### Fixed

* **journeys:** exercise Connected free on a private KVM guest and verify scoped teardown

### Changed

* **homelab:** reuse Go packages in the qualified image build

## 0.68.13 (2026-12-21)

### Fixed

* **stackkits:** bind runtime consumers to the verified published release

## 0.68.12 (2026-12-20)

### Fixed

* **delivery:** compare queued website releases with live Pages production
* **journeys:** verify paid server runs against the served StackKits release and runtime

## 0.68.11 (2026-12-20)

### Added

* **guard:** the runtime tree carries and links kombify-connect

### Fixed

* **delivery:** verify the admitted module snapshot across queued releases
* **journeys:** follow the released Core Trio through its full rack lifecycle

## 0.68.10 (2026-12-20)

### Fixed

* **tool-update:** align rendered application references with catalog updates
* **tool-update:** derive Jellyfin and Vaultwarden Compose pins from the catalog

## 0.68.9 (2026-12-20)

### Fixed

* **tool-update:** resolve shared Foundation images and preserve observed tags

## 0.68.8 (2026-12-20)

### Fixed

* **homelab:** check the current Render recipe before scheduling image builds

## 0.68.7 (2026-12-20)

### Added

* **homelab:** verify installed Workbench device keys on the admitted Windows runner

## 0.68.6 (2026-12-20)

### Fixed

* **homelab:** fetch the exact signed Guard release before managed qualification

## 0.68.5 (2026-12-20)

### Fixed

* **ci:** use the requalified Homelab app contract for Render admission

## 0.68.4 (2026-12-19)

### Fixed

* **architecture-v2:** keep renderer contract hashes in step with image bumps
* **homelab:** managed lanes read provider custody from homelab-stg-lane environment secrets

## 0.68.3 (2026-12-19)

### Fixed

* **tool-update:** regenerate application facts with every image bump

## 0.68.2 (2026-12-19)

### Fixed

* **guard-qualification:** retry keyless signing with fresh cosign runs

## 0.68.1 (2026-12-19)

### Fixed

* **test-window:** accept a rack KVM guest's own cleanup receipt as cleanup proof of a failed build service-compat window run

## 0.68.0 (2026-12-19)

### Added

* **federation:** link key, bind and remove with signed statements; revocation closes the link
* **fleet:** member identity join approval, renewal and renewal install (, S1a-2)
* **guard-window:** run scenario q as suite homelab-guard-terminal-executor
* **homelab:** owners can start an interrupted move's application on its source again ( part 7)
* **homelab:** Proxmox hosts, VMs, kits and use cases in the Wiki report
* **identity:** add key-bound kombifyid.com sign-in origin, multi-domain addresses and per-zone TinyAuth/Gate
* **identity:** wire per-zone TinyAuth containers, kombifyid.com init/DNS/CA cutover & real-VM Blueprint scenario
* **journey-d:** Homelab reader as a test-window lane; fix(repin): released-CLI gate and seed authoring name their address mode (, )
* **modern-homelab:** Access-Gate-only joined Cloud core (, M2b-1)
* **modern-homelab:** executor, bindings and CLI for the joined Cloud core (, M2b-2)
* **modern:** federation link lease and binding v2 (, S1b-2)
* **test-window:** admit the kombifyid-multidomain Blueprint scenario

### Fixed

* **ci:** move StackKits guard wait to fleet-delivery-wait and known-error to fleet-ci
* **ci:** repin Homelab Render download admission to the requalified contract
* **ci:** resolve tool-update-pr duplicate auth header, client-shell version bump, and J3 runner disk reclamation
* **delivery:** repin the Homelab Render download admission to workspace main
* **delivery:** widen StackKits OSS publisher observation to 7300 s
* **guard-window:** dispatch G10/G11 golden-image lanes natively on GitHub, leaving build service
* **homelab-render:** monotonic Render publication — a newer prepared release no longer refuses one already dispatched
* **identity:** Home Hub LAN-only routes require the router-injected per-install LAN credential
* **installer:** print the Owner passkey link from the Cloud Kit installer
* **journey-d:** the Homelab reader signs through step signer 057730ed
* **mise:** do not run the tool installer in ci:bootstrap under an offline suite
* **os-compat:** fix Blueprint cell summarize/artifact identity and record apply timeout diagnostics
* **stackkits:** bind keyed sign-in enrollment and bound release download and host budgets
* **stackkits:** check local package for Marketplace Coolify before managed updates and rollback
* **stackkits:** pre-pull PocketID Alpine helper and extend restore-activation timeout budget
* **wiki:** green main at the Wiki agent surface and refuse a taken-over starter seed



## 0.67.19 (2026-12-19)

### Fixed

* **ci:** resolve tool-update-pr duplicate auth header, client-shell version bump, and J3 runner disk reclamation
* **identity:** Home Hub LAN-only routes require the router-injected per-install LAN credential

## 0.67.18 (2026-12-19)

### Fixed

* **ci:** repin Homelab Render download admission to the requalified contract

## 0.67.17 (2026-12-19)

### Added

* **guard-window:** run scenario q as suite homelab-guard-terminal-executor

## 0.67.16 (2026-12-19)

### Added

* **modern:** federation link lease and binding v2 (, S1b-2)

## 0.67.15 (2026-12-19)

### Fixed

* **stackkits:** check local package for Marketplace Coolify before managed updates and rollback

## 0.67.14 (2026-12-18)

### Fixed

* **guard-window:** dispatch G10/G11 golden-image lanes natively on GitHub, leaving build service

## 0.67.13 (2026-12-18)

### Fixed

* **ci:** move StackKits guard wait to fleet-delivery-wait and known-error to fleet-ci

## 0.67.12 (2026-12-18)

### Fixed

* **stackkits:** bind keyed sign-in enrollment and bound release download and host budgets

## 0.67.11 (2026-12-18)

### Added

* **test-window:** admit the kombifyid-multidomain Blueprint scenario

### Fixed

* **delivery:** repin the Homelab Render download admission to workspace main

## 0.67.10 (2026-12-18)

### Added

* **federation:** link key, bind and remove with signed statements; revocation closes the link

## 0.67.9 (2026-12-18)

### Added

* **homelab:** Proxmox hosts, VMs, kits and use cases in the Wiki report

## 0.67.8 (2026-12-17)

### Fixed

* **journey-d:** the Homelab reader signs through step signer 057730ed

## 0.67.7 (2026-12-17)

### Added

* **identity:** wire per-zone TinyAuth containers, kombifyid.com init/DNS/CA cutover & real-VM Blueprint scenario
* **journey-d:** Homelab reader as a test-window lane; fix(repin): released-CLI gate and seed authoring name their address mode (, )

### Fixed

* **wiki:** green main at the Wiki agent surface and refuse a taken-over starter seed

## 0.67.6 (2026-12-17)

### Fixed

* **delivery:** widen StackKits OSS publisher observation to 7300 s

## 0.67.5 (2026-12-17)

### Added

* **identity:** add key-bound kombifyid.com sign-in origin, multi-domain addresses and per-zone TinyAuth/Gate

### Fixed

* **installer:** print the Owner passkey link from the Cloud Kit installer
* **mise:** do not run the tool installer in ci:bootstrap under an offline suite

## 0.67.4 (2026-12-17)

### Fixed

* **stackkits:** pre-pull PocketID Alpine helper and extend restore-activation timeout budget

## 0.67.3 (2026-12-17)

### Added

* **modern-homelab:** executor, bindings and CLI for the joined Cloud core (, M2b-2)

## 0.67.2 (2026-12-17)

### Added

* **fleet:** member identity join approval, renewal and renewal install (, S1a-2)

## 0.67.1 (2026-12-17)

### Added

* **homelab:** owners can start an interrupted move's application on its source again ( part 7)
* **modern-homelab:** Access-Gate-only joined Cloud core (, M2b-1)

### Fixed

* **os-compat:** fix Blueprint cell summarize/artifact identity and record apply timeout diagnostics

## 0.67.0 (2026-12-17)

### Added

* **access:** default remote-private access across all kits
* **accessgate:** enforce fail-closed AuthMethod ceiling and Vault exclusion ( slice 1)
* **ai:** harden Private AI, Paperclip control plane, skills and boundary coverage
* **compat:** enable Rack KVM scenario dispatch for all 11 L3 use cases
* **files:** configure Nextcloud, Euro-Office and private archives
* **fleet:** pin, revoke and replace the Cloud member key on Home; member plan update (, S1a-1)
* **hub,routing:** wire Hub kombify sign-in UI and LAN kombify-session Traefik routers ( slice 6)
* **identity:** add independent Owner-approved kombify sign-in custody policy ( slice 3)
* **identity:** add kombify-account Authority verifier and device-less sessions ( slice 4)
* **identity:** state that the homelab keeps its own passkey in Hub sign-in and security docs
* **installer:** make kombify.me remote access the default and local-only explicit
* **media,smart-home:** close SK-M3 product, contract and compat-projection gaps
* **media,vault,automation:** complete Emby, Passbolt CE and n8n/Activepieces rollout
* **modern-homelab:** create a Modern Homelab without publications
* **modern-homelab:** forgejo and dokuwiki can run on the Cloud site with the person's data consent
* **modern-homelab:** founding behind a default-off flag, fail-closed gates and fabric groundwork
* **photos:** complete Ente Photos module, lockdown and private HTTPS origin contract
* **smart-home:** complete Smart Home integrations, Matter Server and opt-in HomeKit Bridge
* **stack-it:** opt-in observability/monitoring toggles, update/CVE wiring fixes, remove action & local MCP
* **stack-it:** opt-in package CVE assessment and Uptime Kuma registration for stacked applications
* **stackkits:** scope game and marketplace agent interfaces to selected alternatives
* **wiki:** close secret custody, OpenTofu pull, starter setup and parity gaps

### Fixed

* **ci:** keep application facts stable across isolated proof commits
* **installer,compat:** restore base-install access summary check and add dev_marker
* **release,compat:** unblock Delivery v2, harden apt-get update retries, and fix rack-kvm gh usage
* **rollout:** remove empty staging directory when workspace identity changes
* **website:** name the newer unrecommended release and current use cases on the compatibility page



## 0.66.19 (2026-12-17)

### Added

* **wiki:** close secret custody, OpenTofu pull, starter setup and parity gaps

## 0.66.18 (2026-12-17)

### Fixed

* **website:** name the newer unrecommended release and current use cases on the compatibility page

## 0.66.17 (2026-12-17)

### Added

* **modern-homelab:** forgejo and dokuwiki can run on the Cloud site with the person's data consent

## 0.66.16 (2026-12-17)

### Added

* **modern-homelab:** create a Modern Homelab without publications

## 0.66.15 (2026-12-17)

### Added

* **stack-it:** opt-in package CVE assessment and Uptime Kuma registration for stacked applications

## 0.66.14 (2026-12-17)

### Added

* **access:** default remote-private access across all kits
* **modern-homelab:** founding behind a default-off flag, fail-closed gates and fabric groundwork

## 0.66.13 (2026-12-17)

### Added

* **stack-it:** opt-in observability/monitoring toggles, update/CVE wiring fixes, remove action & local MCP

## 0.66.12 (2026-12-16)

### Added

* **hub,routing:** wire Hub kombify sign-in UI and LAN kombify-session Traefik routers ( slice 6)

## 0.66.11 (2026-12-16)

### Added

* **identity:** add kombify-account Authority verifier and device-less sessions ( slice 4)

### Fixed

* **installer,compat:** restore base-install access summary check and add dev_marker

## 0.66.10 (2026-12-16)

### Added

* **compat:** enable Rack KVM scenario dispatch for all 11 L3 use cases
* **identity:** add independent Owner-approved kombify sign-in custody policy ( slice 3)

### Fixed

* **release,compat:** unblock Delivery v2, harden apt-get update retries, and fix rack-kvm gh usage

## 0.66.9 (2026-12-16)

### Added

* **accessgate:** enforce fail-closed AuthMethod ceiling and Vault exclusion ( slice 1)
* **installer:** make kombify.me remote access the default and local-only explicit

## 0.66.8 (2026-12-16)

### Added

* **identity:** state that the homelab keeps its own passkey in Hub sign-in and security docs

## 0.66.7 (2026-12-16)

### Added

* **ai:** harden Private AI, Paperclip control plane, skills and boundary coverage
* **stackkits:** scope game and marketplace agent interfaces to selected alternatives

## 0.66.6 (2026-12-16)

### Added

* **media,vault,automation:** complete Emby, Passbolt CE and n8n/Activepieces rollout

## 0.66.5 (2026-12-16)

### Added

* **smart-home:** complete Smart Home integrations, Matter Server and opt-in HomeKit Bridge

## 0.66.4 (2026-12-16)

### Added

* **photos:** complete Ente Photos module, lockdown and private HTTPS origin contract

## 0.66.3 (2026-12-16)

### Added

* **files:** configure Nextcloud, Euro-Office and private archives

## 0.66.2 (2026-12-16)

### Added

* **media,smart-home:** close SK-M3 product, contract and compat-projection gaps

### Fixed

* **rollout:** remove empty staging directory when workspace identity changes

## 0.66.1 (2026-12-16)

### Fixed

* **ci:** keep application facts stable across isolated proof commits

## 0.66.0 (2026-12-16)

### Added

* **automation:** add Activepieces MIT visual workflow alternative
* **automation:** add public n8n workflows and complete ntfy-live parity
* **coolify:** add Layer-3 deploy seam, kombify-agent-apps bootstrap, live executor, custom domains and MCP
* **dev:** implement agent-first Dev use case
* **homegraph:** suggest network devices from the paired Home Assistant registry
* **homelab,os-compat:** admit standalone media and smart-home on rack-kvm and fix harness drift
* **homelab:** add fail-closed workbench-device-key lane integration
* **homelab:** admit Ed25519 service-auth pair without requiring shared secret
* **homelab:** bound runtime inventory retention and offload OSS waits to fleet
* **homelab:** isolate Windows package and offline first-start journeys
* **homelab:** photo-library-scoped backup coverage and restore-drill evidence
* **homelab:** prepare an offline-locked Esprimo inventory lane
* **hub:** explain device approvals and open available services
* **hub:** prepare owner recovery and recheck authorized service routes
* **identity:** guide owner setup and scope household access through enrollment
* **journeys:** run one live Homelab prerequisite without provisioning
* **marketplace:** align use-case package, gate evaluation and internal docs
* **marketplace:** wire isolated-extension-vm trust boundary, scrubber custody and transition guards
* offer Pi-hole and DokuWiki as private platform services
* **ownappfirewall:** add per-app IPv4 egressAllowlist for isolated Homelab MCP containers
* **pocketid:** atomic cutover to Pocket ID v3.0.0 with qualified CAS image
* separate platform services from application choices in StackKits and Homelab
* **smart-home:** add private openHAB setup and scope agent clients by catalog choice
* **stackkits:** authorize tested automatic updates at the node
* **stackkits:** consolidate game and marketplace delivery and dedicated Mail authoring
* **stackkits:** declare adopted application stop protection
* **stackkits:** measure installed applications before an update proposal
* **stackkits:** observe running applications by verified release capability
* **use-cases:** consolidate L3 use cases, realign Dev, add L1/L2 platform catalog

### Fixed

* **backup:** classify a Docker start killed at its own bound and settle it by exact state, never a second start
* **catalog:** bound CUE exports and align Marketplace selection across StackKits and the Homelab Wiki
* **ci:** isolate origin access from private Go module reads during evidence projection
* **ci:** switch golden-image module reads to module-reader App and align workflow pin
* **delivery:** allow changed Homelab installers on the same UTC day
* **deps:** update golang.org/x/net to v0.64.0 with go.sum [security]
* **deps:** update internal products
* **deps:** update internal products
* **homelab,cue:** decouple backup tx, add reconciler backoff, SQL replay guard, fail-closed CUE snapshot
* **homelab:** adopt authenticated Local restart producer
* **homelab:** align service publication with the reviewed Render app inputs
* **homelab:** digest-pin caddy:2.11.2-alpine in accessgate caddy_live_test.go
* **homelab:** repin render-release-fallback to named delivery-build secret and remove inherit exception
* **marketplace:** point catalog docs field to /guides/stackkits/use-cases/marketplace
* **pocketid:** follow v3 /signup/setup redirect in CAS qualification
* **release:** confine website/public lookup fence in check-markdown-links
* **release:** reject markdown links escaping export root in check-markdown-links
* **stackkits:** check local Core package before managed updates and rollback
* **stackkits:** hold managed updates when Guard cannot publish applied state
* **stackkits:** recover interrupted automatic updates from signed progress
* **stackkits:** regenerate application facts for the Pocket ID cutover
* **stackkits:** restore release data and documentation checks
* **stackkits:** verify running images across automatic update and rollback



## 0.65.19 (2026-12-16)

### Added

* **hub:** prepare owner recovery and recheck authorized service routes

## 0.65.18 (2026-12-16)

### Added

* **hub:** explain device approvals and open available services
* offer Pi-hole and DokuWiki as private platform services
* **smart-home:** add private openHAB setup and scope agent clients by catalog choice

## 0.65.17 (2026-12-16)

### Added

* **identity:** guide owner setup and scope household access through enrollment

## 0.65.16 (2026-12-16)

### Added

* **stackkits:** consolidate game and marketplace delivery and dedicated Mail authoring

### Fixed

* **ci:** switch golden-image module reads to module-reader App and align workflow pin

## 0.65.15 (2026-12-16)

### Added

* separate platform services from application choices in StackKits and Homelab

## 0.65.14 (2026-12-16)

### Added

* **use-cases:** consolidate L3 use cases, realign Dev, add L1/L2 platform catalog

## 0.65.13 (2026-12-16)

### Fixed

* **ci:** isolate origin access from private Go module reads during evidence projection

## 0.65.12 (2026-12-16)

### Fixed

* **catalog:** bound CUE exports and align Marketplace selection across StackKits and the Homelab Wiki

## 0.65.11 (2026-12-16)

### Added

* **automation:** add Activepieces MIT visual workflow alternative
* **automation:** add public n8n workflows and complete ntfy-live parity

## 0.65.10 (2026-12-16)

### Added

* **homelab,os-compat:** admit standalone media and smart-home on rack-kvm and fix harness drift
* **marketplace:** wire isolated-extension-vm trust boundary, scrubber custody and transition guards

### Fixed

* **marketplace:** point catalog docs field to /guides/stackkits/use-cases/marketplace

## 0.65.9 (2026-12-16)

### Added

* **coolify:** add Layer-3 deploy seam, kombify-agent-apps bootstrap, live executor, custom domains and MCP

## 0.65.8 (2026-12-16)

### Added

* **marketplace:** align use-case package, gate evaluation and internal docs

## 0.65.7 (2026-12-15)

### Added

* **homelab:** admit Ed25519 service-auth pair without requiring shared secret
* **homelab:** bound runtime inventory retention and offload OSS waits to fleet
* **homelab:** prepare an offline-locked Esprimo inventory lane

### Fixed

* **delivery:** allow changed Homelab installers on the same UTC day
* **deps:** update golang.org/x/net to v0.64.0 with go.sum [security]
* **stackkits:** regenerate application facts for the Pocket ID cutover

## 0.65.6 (2026-12-15)

### Added

* **ownappfirewall:** add per-app IPv4 egressAllowlist for isolated Homelab MCP containers
* **pocketid:** atomic cutover to Pocket ID v3.0.0 with qualified CAS image

### Fixed

* **backup:** classify a Docker start killed at its own bound and settle it by exact state, never a second start

## 0.65.5 (2026-12-15)

### Fixed

* **homelab:** digest-pin caddy:2.11.2-alpine in accessgate caddy_live_test.go
* **homelab:** repin render-release-fallback to named delivery-build secret and remove inherit exception

## 0.65.4 (2026-12-15)

### Fixed

* **pocketid:** follow v3 /signup/setup redirect in CAS qualification

## 0.65.3 (2026-12-15)

### Added

* **homelab:** isolate Windows package and offline first-start journeys
* **homelab:** photo-library-scoped backup coverage and restore-drill evidence
* **journeys:** run one live Homelab prerequisite without provisioning
* **stackkits:** authorize tested automatic updates at the node
* **stackkits:** declare adopted application stop protection
* **stackkits:** measure installed applications before an update proposal
* **stackkits:** observe running applications by verified release capability

### Fixed

* **deps:** update internal products
* **homelab,cue:** decouple backup tx, add reconciler backoff, SQL replay guard, fail-closed CUE snapshot
* **homelab:** adopt authenticated Local restart producer
* **homelab:** align service publication with the reviewed Render app inputs
* **stackkits:** check local Core package before managed updates and rollback
* **stackkits:** hold managed updates when Guard cannot publish applied state
* **stackkits:** recover interrupted automatic updates from signed progress
* **stackkits:** verify running images across automatic update and rollback

## 0.65.2 (2026-12-14)

### Fixed

* **release:** confine website/public lookup fence in check-markdown-links
* **release:** reject markdown links escaping export root in check-markdown-links

## 0.65.1 (2026-12-14)

### Added

* **homegraph:** suggest network devices from the paired Home Assistant registry
* **homelab:** add fail-closed workbench-device-key lane integration

### Fixed

* **deps:** update internal products
* **stackkits:** restore release data and documentation checks

## 0.65.0 (2026-12-13)

### Added

* **delivery:** build website once on fleet before Pages switch
* **diagnose:** admit gc-dangling-images as open-default disk self-heal
* **home-assistant:** hand the node's connector credential to kombify-connect on the same node
* **homegraph:** admit smartthings as an external system
* **homelab:** let owners connect Home Assistant locally from service settings
* **homelab:** read and sign the Journey D step receipts of a fresh paid customer
* **homelab:** service card facts and container terminal
* **photos:** verify one personal album read on the enrolled owner node
* **pocketid:** add Pocket ID v3 SCIM service-provider provisioning and OIDC federated client credentials
* **pocketid:** rebase pocketid-cas compatibility derivative onto upstream v3.0.0
* **ssh:** bind observe sessions to host evidence and durable receipts
* **stackkits:** declare local service stop protection

### Fixed

* **ci:** adopt fleet Delivery waiters and Homelab image
* **ci:** avoid overlapping Go cache restores in pre-merge
* **ci:** pin fleet-secret delivery callers to .github 85150653
* **ci:** pin mise, Docker in dev images and the selfhost base instead of latest installs
* **ci:** sync readable GitHub error annotations
* **delivery:** consume the registered Homelab checks reader
* **delivery:** make existing product file tasks executable
* **delivery:** sync fresh dispatch connections and cause diagnostics
* **deps:** update internal products
* **deps:** update internal products
* **deps:** update internal products
* **diagnose:** distinguish unchecked Core and TLS from healthy services
* **diagnose:** preserve host jobs until the execution receipt is durable
* **drift:** stop reconciliation when Basement service status is unreadable
* **homelab:** admit the qualified 0.56.9 Render build inputs
* **homelab:** let public Windows asset uploads finish
* **homelab:** move homelab-schema-expand pin to merged .github commit e1d67aa
* **homelab:** preserve the established Guard security floor
* **homelab:** refresh native image admission recipe
* **homelab:** verify production schema before service image build
* **homelab:** Windows setups install again (Burn detach/reattach signing, install check) and install per user by default
* **migrations:** bound outcomes and qualify inline schema restarts
* **release:** export scripts/release/fetch-immich-go.sh to the OSS mirror so cli-release builds
* **release:** move the Render download admission pin to the requalified Homelab recipe
* **releases:** enforce Guard and StackKits version windows
* **security:** align every release Syft install with the patched version
* **security:** split catalog authoring commands and drop the gosec rule exclusions
* **stackkits:** defer project mutations that can restart owner-stopped services
* **stackkits:** honor a local owner stop before a delayed service restart
* **stackkits:** require an explicit start for stopped adopted applications
* **upgrade:** keep failed application updates recoverable within the command deadline
* **website:** validate every emitted WebMCP chunk



## 0.64.19 (2026-12-13)

### Added

* **photos:** verify one personal album read on the enrolled owner node

## 0.64.18 (2026-12-13)

### Fixed

* **delivery:** sync fresh dispatch connections and cause diagnostics

## 0.64.17 (2026-12-13)

### Added

* **pocketid:** add Pocket ID v3 SCIM service-provider provisioning and OIDC federated client credentials

## 0.64.16 (2026-12-13)

### Added

* **stackkits:** declare local service stop protection

### Fixed

* **stackkits:** defer project mutations that can restart owner-stopped services

## 0.64.15 (2026-12-12)

### Fixed

* **diagnose:** distinguish unchecked Core and TLS from healthy services
* **diagnose:** preserve host jobs until the execution receipt is durable
* **drift:** stop reconciliation when Basement service status is unreadable
* **stackkits:** honor a local owner stop before a delayed service restart
* **upgrade:** keep failed application updates recoverable within the command deadline

## 0.64.14 (2026-12-12)

### Fixed

* **deps:** update internal products

## 0.64.13 (2026-12-12)

### Fixed

* **homelab:** move homelab-schema-expand pin to merged .github commit e1d67aa
* **release:** move the Render download admission pin to the requalified Homelab recipe

## 0.64.12 (2026-12-12)

### Added

* **pocketid:** rebase pocketid-cas compatibility derivative onto upstream v3.0.0

## 0.64.11 (2026-12-11)

### Added

* **diagnose:** admit gc-dangling-images as open-default disk self-heal

### Fixed

* **ci:** adopt fleet Delivery waiters and Homelab image
* **ci:** sync readable GitHub error annotations

## 0.64.10 (2026-12-11)

### Fixed

* **website:** validate every emitted WebMCP chunk

## 0.64.9 (2026-12-11)

### Fixed

* **delivery:** make existing product file tasks executable

## 0.64.8 (2026-12-11)

### Fixed

* **ci:** pin fleet-secret delivery callers to .github 85150653
* **homelab:** refresh native image admission recipe

## 0.64.7 (2026-12-11)

### Added

* **delivery:** build website once on fleet before Pages switch

### Fixed

* **homelab:** verify production schema before service image build
* **migrations:** bound outcomes and qualify inline schema restarts

## 0.64.6 (2026-12-11)

### Fixed

* **deps:** update internal products
* **homelab:** preserve the established Guard security floor
* **security:** align every release Syft install with the patched version

## 0.64.5 (2026-12-10)

### Added

* **home-assistant:** hand the node's connector credential to kombify-connect on the same node
* **ssh:** bind observe sessions to host evidence and durable receipts

### Fixed

* **delivery:** consume the registered Homelab checks reader
* **homelab:** admit the qualified 0.56.9 Render build inputs

## 0.64.4 (2026-12-10)

### Added

* **homelab:** service card facts and container terminal

## 0.64.3 (2026-12-10)

### Added

* **homegraph:** admit smartthings as an external system
* **homelab:** read and sign the Journey D step receipts of a fresh paid customer

### Fixed

* **deps:** update internal products
* **releases:** enforce Guard and StackKits version windows
* **security:** split catalog authoring commands and drop the gosec rule exclusions

## 0.64.2 (2026-12-10)

### Fixed

* **ci:** avoid overlapping Go cache restores in pre-merge
* **homelab:** let public Windows asset uploads finish

## 0.64.1 (2026-12-10)

### Fixed

* **ci:** pin mise, Docker in dev images and the selfhost base instead of latest installs
* **homelab:** Windows setups install again (Burn detach/reattach signing, install check) and install per user by default
* **release:** export scripts/release/fetch-immich-go.sh to the OSS mirror so cli-release builds

## 0.64.0 (2026-12-10)

### Added

* **agentsurface:** add canonical capability-ui-modules.v1 uiModules contract
* **homelab,stackkit-server:** align Ed25519 readiness, wallet boot, and SERVICE_AUTH_* scrub
* **homelab:** add Android continuity readiness and watchdog packages
* **homelab:** deliver the signed Connected (Cloud) Windows edition with the Local one
* **media:** promote media use-case to beta for A4 auto-wiring
* **photos:** declare the import and first-step operations in the Photos pack, ship immich-go v0.32.0
* **resolvedplan:** render the Stack Identity logo on the node and hand it to Pocket ID and tailored apps
* **use-cases:** templates and first steps in the use-case catalog, Photos first

### Fixed

* **accessgate:** report refusal reasons only from a typed allowlist
* **ci:** cap artifact retention at &lt;=7d in public workflow copies
* **ci:** free hosted-runner disk before the image build and fail on a named floor
* **ci:** resolve GitHub App bot identity via app-slug in terramate-dependency-update
* **ci:** retry pinned osv-scanner go install on transient proxy resets
* **ci:** skip known-error runs without actionable findings
* **ci:** stop duplicate PR Go-cache writes
* **ci:** support fail-closed KOMBIFY_PNPM_STORE_DIR and KOMBIFY_PNPM_OFFLINE in ensure-website-deps.mjs
* **compat:** honor declared protocol-3 receipt identity and main-ancestor dispatcher head
* **delivery:** admit the hosted runner the StackKits lane selects while build service is off
* **delivery:** bind the publish runner allowlist to the runner_custody declaration
* **delivery:** stackkits-release declares its real CLI and public-source inputs so changed-groups Delivery publishes again; release record accepts a flat single-artifact download
* **delivery:** update homelab render admission pin
* **deps:** move cross-spawn to 7.1.2 (GHSA-w3gc-668g-rf8f)
* **deps:** raise ws to 8.23.1 in four pnpm projects (GHSA-37g9-w4hg-h9qr)
* **deps:** update internal products
* **deps:** update internal products
* **deps:** update internal products
* **deps:** update internal products
* **deps:** update internal products
* **deps:** update internal products
* **deps:** update internal products
* **homelab:** carry the pinned Ubuntu WSL rootfs in the signed Windows client for the Home Node
* **homelab:** make the gosec scan honest: pin v2.30.0 for Go 1.27 and triage its 110 findings
* **litellm:** move the add-on pin to v1.112.2 (GHSA-mr5r-2ffj-28wp) and write the activation expiry as a UTC instant (, )
* **os-compat:** reserve v0.63.11/v0.63.10 release pair for PB-4b window
* **public-package:** take the version floor from the newest published release on the checkout's ancestry
* **release-path:** print the failing path in the Mini PC installer; accept the checkout's installer as live (, )
* **release:** add bounded Rekor retry around cosign sign-blob in guard-release workflows
* **release:** bind the caller's runner selection in the custody parity guard
* **release:** exclude mini-PC installer ISOs from R2 release mirror
* **release:** harden StackKits publish and module-release reliability
* **releaseindex,sigstoreverify:** adopt GitHub 2026-12-07 Sigstore trusted-root rotation
* **security:** close CRITICAL CodeQL quoting and command-injection alerts
* **security:** confine coolify-mirror archive restores and stop reading request key paths
* **security:** diagnostics goroutine dump goes to the log, access gate refuses protocol-relative paths and unsafe launch targets, lab SMTP sink binds its fixture host (code scanning 135, 180, 210-212, 262, 278)
* **security:** every gosec scan analyses the code and fails on loader errors; root security.yml off blind v2.29.0 with no exclusions (, )
* **security:** bootstrap uses inline SSH keys only
* **security:** resolve StackKits CodeQL high alerts at the root
* **stackkit:** drop a matching tested release when a Foundation image bump adopts it
* **watch:** gate 72h fallback on high advisories, deduplicate and label tool-update PRs
* **website:** ssh-rollout agent prompt no longer names the nonexistent stackkit compat --host flag

### Changed

* **ci:** cut homelab-windows runner & Go pre-merge cache misses; harden golden-image pulls
* **ci:** fold hosted pre-merge checks into one job
* **ci:** gate fleet-ci types on hosted node_touched in pre-merge
* **cli:** cut cold validate 28%, Resolve 35% & speed CUE/canonical/MCP 2-12,000x
* **stackkits:** bound CUE foundation cache, optimize canonical JSON, topo sort, and renderer hot paths
* **stackkits:** cut CLI init -16.9% (-4.79 MB) and speed up redaction, firewall, hooks, renderer & kitio
* **website:** split secondary routes & FAQ surfaces to cut landing JS by 81%



## 0.63.19 (2026-12-09)

### Fixed

* **deps:** update internal products
* **homelab:** carry the pinned Ubuntu WSL rootfs in the signed Windows client for the Home Node
* **homelab:** make the gosec scan honest: pin v2.30.0 for Go 1.27 and triage its 110 findings
* **security:** every gosec scan analyses the code and fails on loader errors; root security.yml off blind v2.29.0 with no exclusions (, )
* **stackkit:** drop a matching tested release when a Foundation image bump adopts it

## 0.63.18 (2026-12-09)

### Fixed

* **accessgate:** report refusal reasons only from a typed allowlist
* **ci:** free hosted-runner disk before the image build and fail on a named floor
* **release:** bind the caller's runner selection in the custody parity guard

## 0.63.17 (2026-12-09)

### Fixed

* **delivery:** admit the hosted runner the StackKits lane selects while build service is off
* **delivery:** bind the publish runner allowlist to the runner_custody declaration
* **delivery:** update homelab render admission pin

## 0.63.16 (2026-12-09)

### Added

* **agentsurface:** add canonical capability-ui-modules.v1 uiModules contract
* **media:** promote media use-case to beta for A4 auto-wiring

### Fixed

* **ci:** cap artifact retention at &lt;=7d in public workflow copies
* **ci:** retry pinned osv-scanner go install on transient proxy resets
* **release:** harden StackKits publish and module-release reliability

## 0.63.15 (2026-12-08)

### Fixed

* **ci:** resolve GitHub App bot identity via app-slug in terramate-dependency-update

## 0.63.14 (2026-12-08)

### Fixed

* **deps:** update internal products

## 0.63.13 (2026-12-08)

### Fixed

* **os-compat:** reserve v0.63.11/v0.63.10 release pair for PB-4b window

## 0.63.12 (2026-12-08)

### Fixed

* **deps:** update internal products
* **release:** add bounded Rekor retry around cosign sign-blob in guard-release workflows

## 0.63.11 (2026-12-08)

### Added

* **homelab,stackkit-server:** align Ed25519 readiness, wallet boot, and SERVICE_AUTH_* scrub

### Changed

* **ci:** gate fleet-ci types on hosted node_touched in pre-merge

## 0.63.10 (2026-12-08)

### Added

* **resolvedplan:** render the Stack Identity logo on the node and hand it to Pocket ID and tailored apps

### Fixed

* **ci:** support fail-closed KOMBIFY_PNPM_STORE_DIR and KOMBIFY_PNPM_OFFLINE in ensure-website-deps.mjs

### Changed

* **ci:** cut homelab-windows runner & Go pre-merge cache misses; harden golden-image pulls

## 0.63.9 (2026-12-07)

### Fixed

* **releaseindex,sigstoreverify:** adopt GitHub 2026-12-07 Sigstore trusted-root rotation

## 0.63.8 (2026-12-07)

### Fixed

* **deps:** update internal products
* **litellm:** move the add-on pin to v1.112.2 (GHSA-mr5r-2ffj-28wp) and write the activation expiry as a UTC instant (, )
* **release:** exclude mini-PC installer ISOs from R2 release mirror
* **security:** diagnostics goroutine dump goes to the log, access gate refuses protocol-relative paths and unsafe launch targets, lab SMTP sink binds its fixture host (code scanning 135, 180, 210-212, 262, 278)
* **watch:** gate 72h fallback on high advisories, deduplicate and label tool-update PRs

## 0.63.7 (2026-12-07)

### Added

* **homelab:** add Android continuity readiness and watchdog packages

### Fixed

* **ci:** skip known-error runs without actionable findings
* **delivery:** stackkits-release declares its real CLI and public-source inputs so changed-groups Delivery publishes again; release record accepts a flat single-artifact download
* **public-package:** take the version floor from the newest published release on the checkout's ancestry
* **release-path:** print the failing path in the Mini PC installer; accept the checkout's installer as live (, )

### Changed

* **ci:** fold hosted pre-merge checks into one job

## 0.63.6 (2026-12-06)

### Fixed

* **website:** ssh-rollout agent prompt no longer names the nonexistent stackkit compat --host flag

## 0.63.5 (2026-12-05)

### Fixed

* **deps:** update internal products

## 0.63.4 (2026-12-05)

### Fixed

* **compat:** honor declared protocol-3 receipt identity and main-ancestor dispatcher head

### Changed

* **stackkits:** bound CUE foundation cache, optimize canonical JSON, topo sort, and renderer hot paths

## 0.63.3 (2026-12-05)

### Fixed

* **ci:** stop duplicate PR Go-cache writes
* **deps:** move cross-spawn to 7.1.2 (GHSA-w3gc-668g-rf8f)
* **deps:** update internal products
* **security:** confine coolify-mirror archive restores and stop reading request key paths
* **security:** bootstrap uses inline SSH keys only
* **security:** resolve StackKits CodeQL high alerts at the root

### Changed

* **stackkits:** cut CLI init -16.9% (-4.79 MB) and speed up redaction, firewall, hooks, renderer & kitio
* **website:** split secondary routes & FAQ surfaces to cut landing JS by 81%

## 0.63.2 (2026-12-04)

### Changed

* **cli:** cut cold validate 28%, Resolve 35% & speed CUE/canonical/MCP 2-12,000x

## 0.63.1 (2026-12-04)

### Fixed

* **deps:** raise ws to 8.23.1 in four pnpm projects (GHSA-37g9-w4hg-h9qr)
* **security:** close CRITICAL CodeQL quoting and command-injection alerts

## 0.63.0 (2026-12-04)

### Added

* **contracts:** datasubject reset kind scoped to one product
* **engine:** add #AppModuleV3Lifecycle.optionalPersonalizationRef, personalize/* namespace and Tier-2b runner
* **homelab,stackkit,sbom:** add AutomaticPolicyAuthorized authority, capability fence, migration 217, and SBOM advisories R2 publisher
* **homelab:** add typed managed-service pilot log seed and clear operations
* **homelab:** backup status names the verified Apply; server-scoped backup read and pinned log reads
* **homelab:** classify wiki services (app/runtime/os_unit) and enable kit-less core baseline
* **homelab:** expose creation drafts as native MCP tools (read_creation_draft & put_creation_draft)
* **homelab:** expose installed use-case configuration as a read
* **homelab:** issue the update capability's test fault only for a test identity in a test tenant
* **homepage:** custody-clean bootstrap, Use-Case tabs and kombify theme
* **identity:** wire shared Pocket ID AuthorityLock and prove multi-server branding isolation
* **pocketid:** add fail-closed serialized live branding safety gate
* **qualify:** add Homelab crypto tests and Standard vault-app-update rack-kvm lane + hosted signer
* record applied release edition and verify use-case changes
* **releases:** verifiable signed feed generations, Homelab Sigstore/CAS & enrichment containment (, )
* **stackkits:** add Homarr as an opt-in startpage
* **stackkits:** add StackIdentityV2 bidirectional sync and StackSpec.brandProjection
* **stackkits:** add the Business StackKit audience boundary and the business-studio-kit preview scaffold
* **stackkits:** cut over Native v2 to graded bootstrapLevel, extend stackkit migrate and enforce recovery-set gate
* **stackkits:** let a fixture capability force an application update failure
* **stackkits:** ship Tier-2b personalize/* adapters and Wizard per-workload bootstrapLevel override
* **vault:** add Hub-issued Pocket ID app OIDC sessions for native clients
* **wiki-baseline:** add curated Homelab Wiki baseline packs, schema, composer and validator (, )

### Fixed

* **accessgate:** log stable denial codes and classify refused Vault browser sessions
* **apply:** increase standaloneComposeApplyBudget to 20m for cold Photos/Trio image pulls
* **backup:** give docker stop quiesce sufficient margin beyond grace period
* **backup:** observe a verified retained generation
* **ci:** compile Go in pre-merge with only go enabled in mise
* **ci:** name the failed step and its error when the pre-merge Go compile is red
* **ci:** pin internal-dependency-update.yml to .github@79a19a2c
* **ci:** pin secret-holding StackKits delivery workflows to literal runners
* **ci:** remove standalone pull_request trigger from compatibility-evidence.yml
* **ci:** retain scoped Go archive checks for archive-only changes
* **ci:** show the failed step's own output in the red Go compile verdict
* **ci:** the shared internal dependency update is the only updater of the pins
* **compat:** refresh the unverified pin and route evidence through the merge batch
* **deps:** update internal products
* **evidence:** prove the Basement Hub and retain rack journey receipts
* **homelab:** align v0.62.3 retention, expand Linux setup details, retry lane watch, and raise Trio/Photos apply budgets
* **homelab:** check the live database producer policy
* **homelab:** clear staticcheck findings and load .trivyignore.yaml in security-homelab
* **homelab:** close an application update by accept, rollback or the next update (, )
* **homelab:** fail closed on managed private image selection
* **homelab:** read provisioned prd_techstack secret management config in database identity drift check
* **homelab:** reconcile schema authority and active identity custody
* **os-compat:** dismiss Bitwarden VaultWelcomeDialog and align retention to v0.62.7/v0.62.6
* **os-compat:** retry transient vault-web-probe Hub launch errors and reserve v0.62.16/v0.62.15
* **release:** admit dispatch revisions in prepared source lineage
* **release:** adopt admitted B2 preparation readers
* **release:** adopt durable B2 preparation custody
* **release:** bump render-download-admission pin to dd6ae54d46 (Homelab 0.53.12 recipe)
* **release:** bump render-download-admission pin to include homelab/app requalification
* **security:** pin cross-spawn 7.1.0 in homelab and stackkits-app workspaces (CVE-2026-137199)
* **security:** remediate 14 critical CodeQL command-injection, SSRF and HCL quoting alerts
* **security:** remediate all 9 High Dependabot alerts (vite-plus, ws)
* **stackkits:** close the Homepage overlay review findings from
* **stackkits:** decouple productkits audience filter from legacy pkg/models
* **stackkits:** drop the dead HS256 service-token signer and make the Guard qualification Ed25519-aware
* **stackkits:** explain legacy privileged route refusals
* **stackkits:** restore Pages delivery and verify the install zone before Init
* **stackkits:** the owner settles a legacy public admin route through one admitted transition
* **test-window:** opt test-window-homelab.yml into ancestor main heads and repin test-window.yml to .github
* **upgrade:** capture OpenTofu roots in historical stable upgrade checkpoints
* **upgrade:** ignore verify observation timestamps when comparing historical backup authority
* **upgrade:** skip host identity-signer socket in shadow workspace copy
* **vault:** open Web Vault through enrolled Hub devices



## 0.62.19 (2026-12-04)

### Fixed

* **deps:** update internal products

## 0.62.18 (2026-12-04)

### Fixed

* **security:** remediate all 9 High Dependabot alerts (vite-plus, ws)

## 0.62.17 (2026-12-04)

### Fixed

* **ci:** pin internal-dependency-update.yml to .github@79a19a2c
* **ci:** retain scoped Go archive checks for archive-only changes
* **security:** pin cross-spawn 7.1.0 in homelab and stackkits-app workspaces (CVE-2026-137199)
* **security:** remediate 14 critical CodeQL command-injection, SSRF and HCL quoting alerts

## 0.62.16 (2026-12-03)

### Fixed

* **accessgate:** log stable denial codes and classify refused Vault browser sessions
* **backup:** give docker stop quiesce sufficient margin beyond grace period
* **os-compat:** retry transient vault-web-probe Hub launch errors and reserve v0.62.16/v0.62.15

## 0.62.15 (2026-12-03)

### Added

* **homelab,stackkit,sbom:** add AutomaticPolicyAuthorized authority, capability fence, migration 217, and SBOM advisories R2 publisher
* **stackkits:** ship Tier-2b personalize/* adapters and Wizard per-workload bootstrapLevel override

### Fixed

* **ci:** show the failed step's own output in the red Go compile verdict
* **homelab:** read provisioned prd_techstack secret management config in database identity drift check

## 0.62.14 (2026-12-03)

### Fixed

* **upgrade:** skip host identity-signer socket in shadow workspace copy

## 0.62.13 (2026-12-02)

### Fixed

* **upgrade:** capture OpenTofu roots in historical stable upgrade checkpoints

## 0.62.12 (2026-12-02)

### Added

* **engine:** add #AppModuleV3Lifecycle.optionalPersonalizationRef, personalize/* namespace and Tier-2b runner
* **identity:** wire shared Pocket ID AuthorityLock and prove multi-server branding isolation

## 0.62.11 (2026-12-02)

### Added

* **homepage:** custody-clean bootstrap, Use-Case tabs and kombify theme
* **pocketid:** add fail-closed serialized live branding safety gate
* **stackkits:** add StackIdentityV2 bidirectional sync and StackSpec.brandProjection
* **stackkits:** cut over Native v2 to graded bootstrapLevel, extend stackkit migrate and enforce recovery-set gate

### Fixed

* **ci:** pin secret-holding StackKits delivery workflows to literal runners
* **homelab:** clear staticcheck findings and load .trivyignore.yaml in security-homelab
* **stackkits:** decouple productkits audience filter from legacy pkg/models

## 0.62.10 (2026-12-02)

### Added

* **qualify:** add Homelab crypto tests and Standard vault-app-update rack-kvm lane + hosted signer

### Fixed

* **ci:** name the failed step and its error when the pre-merge Go compile is red
* **ci:** remove standalone pull_request trigger from compatibility-evidence.yml
* **ci:** the shared internal dependency update is the only updater of the pins
* **release:** bump render-download-admission pin to dd6ae54d46 (Homelab 0.53.12 recipe)
* **upgrade:** ignore verify observation timestamps when comparing historical backup authority

## 0.62.9 (2026-12-02)

### Added

* **releases:** verifiable signed feed generations, Homelab Sigstore/CAS & enrichment containment (, )

### Fixed

* **ci:** compile Go in pre-merge with only go enabled in mise
* **release:** admit dispatch revisions in prepared source lineage
* **release:** bump render-download-admission pin to include homelab/app requalification

## 0.62.8 (2026-12-02)

### Fixed

* **os-compat:** dismiss Bitwarden VaultWelcomeDialog and align retention to v0.62.7/v0.62.6

## 0.62.7 (2026-12-01)

### Added

* **vault:** add Hub-issued Pocket ID app OIDC sessions for native clients

### Fixed

* **homelab:** fail closed on managed private image selection
* **stackkits:** restore Pages delivery and verify the install zone before Init
* **test-window:** opt test-window-homelab.yml into ancestor main heads and repin test-window.yml to .github

## 0.62.6 (2026-12-01)

### Added

* **homelab:** classify wiki services (app/runtime/os_unit) and enable kit-less core baseline

### Fixed

* **release:** adopt admitted B2 preparation readers
* **release:** adopt durable B2 preparation custody

## 0.62.5 (2026-12-01)

### Fixed

* **homelab:** check the live database producer policy
* **vault:** open Web Vault through enrolled Hub devices

## 0.62.4 (2026-11-30)

### Added

* **contracts:** datasubject reset kind scoped to one product

### Fixed

* **apply:** increase standaloneComposeApplyBudget to 20m for cold Photos/Trio image pulls
* **compat:** refresh the unverified pin and route evidence through the merge batch
* **evidence:** prove the Basement Hub and retain rack journey receipts
* **homelab:** align v0.62.3 retention, expand Linux setup details, retry lane watch, and raise Trio/Photos apply budgets

## 0.62.3 (2026-11-30)

### Added

* **wiki-baseline:** add curated Homelab Wiki baseline packs, schema, composer and validator (, )

## 0.62.2 (2026-11-29)

### Added

* **homelab:** add typed managed-service pilot log seed and clear operations
* **homelab:** backup status names the verified Apply; server-scoped backup read and pinned log reads
* **homelab:** expose creation drafts as native MCP tools (read_creation_draft & put_creation_draft)
* **homelab:** issue the update capability's test fault only for a test identity in a test tenant
* **stackkits:** add Homarr as an opt-in startpage
* **stackkits:** add the Business StackKit audience boundary and the business-studio-kit preview scaffold

### Fixed

* **homelab:** close an application update by accept, rollback or the next update (, )
* **stackkits:** close the Homepage overlay review findings from
* **stackkits:** drop the dead HS256 service-token signer and make the Guard qualification Ed25519-aware
* **stackkits:** the owner settles a legacy public admin route through one admitted transition

## 0.62.1 (2026-11-29)

### Added

* **homelab:** expose installed use-case configuration as a read
* record applied release edition and verify use-case changes
* **stackkits:** let a fixture capability force an application update failure

### Fixed

* **backup:** observe a verified retained generation
* **stackkits:** explain legacy privileged route refusals

## 0.62.0 (2026-11-29)

### Added

* **apply,retry-appsetup:** emit stackkit.lifecycle-tiers/v1 and command-result/v1 for ADR-0055 KVM verification
* **automation:** declare the private Automation pack with its hosted skill
* **blueprint:** wire Phase 1E/2D CLI contracts and real-VM harness alignments
* **catalog:** module-level application presentation for one shared app-details source
* **compat:** add two-phase write-once beta_freeze, Beta window routes, digest-verified feed and surface hygiene
* complete Managed Apps Phase 2 contracts
* **coolify,auth:** add Coolify 4.7.5+ isolation, zero-custody cookie-scrubber sidecar and scoped Agent facade
* **coolify:** service logs and database-component control for Coolify-managed workloads
* **coolify:** wire zero-custody coolify-cookie-scrubber sidecar into Marketplace runtime
* **diagnose:** implement ADR-0051 redacted snapshot, playbooks, open-default repair and watchdog
* **diagnose:** wire live ADR-0051 watchdog probes and command-result envelopes (Phase 3D)
* **dokploy:** service controls for Dokploy-managed workloads
* **engine:** add #AppModuleV3 contract, internal/engine, core boundary and 3 golden-parity pilots
* **guard:** add fenced multi-site recovery and failback admission state machine
* **guard:** add Guard C producer Sigstore image admission and unhealthy rollback
* **guard:** add Guard D short-lived workload identity qualification
* **guard:** add two-tenant live tenant-isolation suite and native receipt
* **guard:** backup survival proof under source-node compromise
* **guard:** explain attack paths and verify their repair
* **guard:** prove IPv6 and origin-bypass exposure of owned endpoints (Guard J source slice)
* **guard:** run bounded cached recovery offline
* **homegraph:** classify HA devices by entity domain, enforce mirror_classes, and match device identity
* **homelab:** add Beta Trio harness, auto-repin exact-tag pinning and native proof routes
* **homelab:** release the isolated IONOS shared worker agent
* **homelab:** renew private Wiki pulls through node custody
* **homelab:** run admitted resumable Paperwork node moves
* **homelab:** sign request-bound Paperwork pull proofs
* **homelab:** tunnel IONOS pool mTLS through userspace WireGuard
* **hostsecurity:** add inventory-bound observe SSH
* **installer:** add Go stackkit install, 69-line binary fetcher and SHA-256 digest-bound release gate
* **installer:** tag-addressed 2-stage install, .deb/.sh trust bundles, VPS guard and cleanup
* **lan:** rack-capture-relay lane for rack RUN browser captures
* **lifecycle:** add Clean/Bootstrapped two-tier rollout, retry-appsetup and 3-zone address contract
* **modules,engine:** migrate all 41 remaining curated apps to #AppModuleV3 with 44/44 golden Compose parity
* **opentofu:** add live drift pair, unified node lease, --no-recreate adoption and sequential multi-root
* **os-compat:** Blueprint v5.1 real-VM rack-kvm scenarios & VM220 smoke harness (Phases 1E/2D/3D)
* **photos:** add native Ente Photos Architecture v2 alternative
* **photos:** declare the first use-case pack for Immich with its hosted albums skill and knowledge
* **providercontrol:** add Cloud Run europe-west3 provider adapter and schema support
* **rack-kvm:** add Beta release-mode package path, candidate pinning, kit-support binding and export manifest
* **release:** add 3-lane recommendation, main-pinned R2 mirror, nested docs sync and public CI pnpm fix
* **release:** build and attest hosted use-case packs
* **restore-drill:** add isolated PostgreSQL app recovery drill
* **stackkits,homelab:** NAT-capable age-encrypted HTTPS ciphertext relay transport for native app transfers
* **stackkits:** cut over the use-case agent surface to V2
* **stackkits:** generalize First-Class in-place adoption profiles to Home Assistant, Vaultwarden, and Cloudreve
* **stackkits:** keep linked Paperwork sign-in in node custody
* **stackkits:** pragmatic Home Assistant in-place adoption (host net, USB devices, TZ env, HACS, official image drift)
* **stackkits:** start a verified Paperwork bundle on a linked node
* **stackkits:** support single-service and multi-service Docker Compose project adoption in stackkit app own
* verify Paperwork delivery on linked servers
* **website:** preview homelab apps without signing in
* **wiki:** admit published knowledge-node artifact into StackKits catalog
* **wiki:** prepare the optional server module

### Fixed

* **apply:** allow checkpoint resume to retry abandoned non-completed ScopeOwner steps
* **ci:** carry the pre-merge owning-workspace install fix
* **ci:** download paired StackKits runtime archives for Guard verification in golden-prepare
* **ci:** fetch full git tags in rack-kvm blueprint-candidate for GoReleaser snapshot version
* **ci:** mint shared library read token in rack-kvm blueprint-candidate job
* **ci:** pass --candidate-base-installer to build service-vm.py for Blueprint v5.1 rack-kvm runs
* **ci:** pass workspace source/receipt tokens to issue tracker-bridge@4f333b6457
* **ci:** pin homelab-schema-expand.yml to post-rename .github SHA
* **ci:** the Go job compiles with the toolchain the tree requires and shows the compiler output
* **ci:** the Go job keeps a pull request's own version lag red
* **contracts:** preserve runtimeinventory export digests and rename StackKits test ref
* **coolify:** start coolify-cookie-scrubber sidecar during Marketplace apply
* **cue,oss:** batch ReadAllModules for publish-oss and clean up public StackKits standard
* **day2:** guard nil runtime adapter, honor workload release overrides, cache preflight port hashes
* **deps:** update internal products
* **deps:** update module golang.org/x/crypto to v0.59.0 [security]
* **diagnose,kvm:** reconcile created coolify-proxy drift and align circuit-breaker target
* **docs:** OPEN-SPEC names no private product in the public export
* **docs:** refresh StackKits product-facts and CUE generator for standards fan-out
* **guards:** sign Guard G survival receipt headers and wire restore-drill joiner
* **guards:** wire Guard C image-trust CLI, tighten Komodo/Coolify servicecontrol and Guard F probe order
* **homelab:** admission at the workspace revision that qualified the Blueprint fix
* **homelab:** call the schema-expand producer .github at Go 1.27.4
* **homelab:** run the Render download admission at the workspace revision that qualified the 37c46f0d recipe
* **homelab:** run the Render download admission at the workspace revision that qualified the 4b36b522 recipe
* **homelab:** run the Render download admission at the workspace revision that qualified the 4ee1cabc recipe
* **homelab:** run the Render download admission at the workspace revision that qualifies current main
* **installer:** name stackkit setup identity for the Owner passkey; journey follows it
* **installer:** prepare fresh Linux targets before the public package journey
* **marketplace:** retry the remaining post-bootstrap Coolify readiness steps
* **offlinerecovery:** admit local ownerRef format and valid offline authority age
* **oss-export:** include ADR-0051, ADR-0054 and ADR-0055 in public export manifest
* **oss,kvm:** drop internal/auth import from coolify proxy_guard and align fault-injection useCases
* **owner:** return typed not-bound status before Apply in owner status ( / 42)
* **public-export:** keep hosted pack skills and pack knowledge out of every public projection
* **release:** bundle OPEN-SPEC public ADRs and extract app_module_v3.cue in archive check
* **release:** keep Homelab notices out of the StackKits export
* **release:** package the application recovery receipt schema
* **release:** publish installers with the public StackKits release
* **security:** bump compress, Go 1.27.4, homelab npm floors, static-check fixes
* **security:** clear the Trivy findings on main
* **setup,os-compat:** admit manual policy in Clean Rollout Tier-2 discovery and fix real-VM KVM tier1/tier2 checks
* **stackkits,homelab:** resolve P0 and P1 tech-debt audit findings across transfer relay, Compose adoption, and enrichment
* **stackkits,homelab:** resolve pre-existing init panic, company-secrets test sorting, and application-facts parity
* **stackkits:** isolate Guard J vantages, stop Guard H denial journal lock, enforce Dokploy plan-binding, sync STATUS
* **stackkits:** keep hosted edge URL out of public archives
* **stackkits:** keep the private registry endpoint out of the public binaries
* **stackkits:** retry Paperwork sign-in custody after interruption
* **stackkits:** split diagnose statDisk for windows cross-compile
* **wiki:** declare no recovery sequence while Wiki admission is closed



## 0.61.19 (2026-11-28)

### Fixed

* **diagnose,kvm:** reconcile created coolify-proxy drift and align circuit-breaker target
* **release:** bundle OPEN-SPEC public ADRs and extract app_module_v3.cue in archive check

## 0.61.18 (2026-11-28)

### Fixed

* **oss,kvm:** drop internal/auth import from coolify proxy_guard and align fault-injection useCases

## 0.61.17 (2026-11-28)

### Fixed

* **stackkits:** split diagnose statDisk for windows cross-compile

## 0.61.16 (2026-11-28)

### Added

* **automation:** declare the private Automation pack with its hosted skill
* **blueprint:** wire Phase 1E/2D CLI contracts and real-VM harness alignments
* **coolify:** wire zero-custody coolify-cookie-scrubber sidecar into Marketplace runtime
* **diagnose:** wire live ADR-0051 watchdog probes and command-result envelopes (Phase 3D)
* **hostsecurity:** add inventory-bound observe SSH
* **photos:** declare the first use-case pack for Immich with its hosted albums skill and knowledge
* **release:** build and attest hosted use-case packs

### Fixed

* **apply:** allow checkpoint resume to retry abandoned non-completed ScopeOwner steps
* **coolify:** start coolify-cookie-scrubber sidecar during Marketplace apply
* **cue,oss:** batch ReadAllModules for publish-oss and clean up public StackKits standard
* **homelab:** call the schema-expand producer .github at Go 1.27.4
* **homelab:** run the Render download admission at the workspace revision that qualifies current main
* **public-export:** keep hosted pack skills and pack knowledge out of every public projection

## 0.61.15 (2026-11-28)

### Added

* **engine:** add #AppModuleV3 contract, internal/engine, core boundary and 3 golden-parity pilots
* **modules,engine:** migrate all 41 remaining curated apps to #AppModuleV3 with 44/44 golden Compose parity
* **stackkits:** cut over the use-case agent surface to V2

### Fixed

* **ci:** fetch full git tags in rack-kvm blueprint-candidate for GoReleaser snapshot version
* **ci:** mint shared library read token in rack-kvm blueprint-candidate job
* **ci:** pass --candidate-base-installer to build service-vm.py for Blueprint v5.1 rack-kvm runs
* **oss-export:** include ADR-0051, ADR-0054 and ADR-0055 in public export manifest
* **setup,os-compat:** admit manual policy in Clean Rollout Tier-2 discovery and fix real-VM KVM tier1/tier2 checks

## 0.61.14 (2026-11-28)

### Added

* **apply,retry-appsetup:** emit stackkit.lifecycle-tiers/v1 and command-result/v1 for ADR-0055 KVM verification
* **coolify,auth:** add Coolify 4.7.5+ isolation, zero-custody cookie-scrubber sidecar and scoped Agent facade
* **diagnose:** implement ADR-0051 redacted snapshot, playbooks, open-default repair and watchdog
* **installer:** add Go stackkit install, 69-line binary fetcher and SHA-256 digest-bound release gate
* **lifecycle:** add Clean/Bootstrapped two-tier rollout, retry-appsetup and 3-zone address contract
* **opentofu:** add live drift pair, unified node lease, --no-recreate adoption and sequential multi-root
* **os-compat:** Blueprint v5.1 real-VM rack-kvm scenarios & VM220 smoke harness (Phases 1E/2D/3D)
* **stackkits:** generalize First-Class in-place adoption profiles to Home Assistant, Vaultwarden, and Cloudreve

### Fixed

* **ci:** pass workspace source/receipt tokens to issue tracker-bridge@4f333b6457
* **ci:** pin homelab-schema-expand.yml to post-rename .github SHA
* **guards:** sign Guard G survival receipt headers and wire restore-drill joiner
* **guards:** wire Guard C image-trust CLI, tighten Komodo/Coolify servicecontrol and Guard F probe order
* **homelab:** run the Render download admission at the workspace revision that qualified the 37c46f0d recipe
* **homelab:** run the Render download admission at the workspace revision that qualified the 4b36b522 recipe
* **release:** package the application recovery receipt schema
* **stackkits,homelab:** resolve P0 and P1 tech-debt audit findings across transfer relay, Compose adoption, and enrichment
* **stackkits,homelab:** resolve pre-existing init panic, company-secrets test sorting, and application-facts parity
* **stackkits:** isolate Guard J vantages, stop Guard H denial journal lock, enforce Dokploy plan-binding, sync STATUS

## 0.61.13 (2026-11-27)

### Added

* **guard:** add Guard C producer Sigstore image admission and unhealthy rollback
* **guard:** run bounded cached recovery offline
* **stackkits,homelab:** NAT-capable age-encrypted HTTPS ciphertext relay transport for native app transfers
* **stackkits:** pragmatic Home Assistant in-place adoption (host net, USB devices, TZ env, HACS, official image drift)
* **stackkits:** support single-service and multi-service Docker Compose project adoption in stackkit app own

### Fixed

* **offlinerecovery:** admit local ownerRef format and valid offline authority age
* **owner:** return typed not-bound status before Apply in owner status ( / 42)

## 0.61.12 (2026-11-27)

### Added

* **catalog:** module-level application presentation for one shared app-details source
* **coolify:** service logs and database-component control for Coolify-managed workloads
* **dokploy:** service controls for Dokploy-managed workloads
* **guard:** add fenced multi-site recovery and failback admission state machine
* **guard:** add Guard D short-lived workload identity qualification
* **guard:** add two-tenant live tenant-isolation suite and native receipt
* **guard:** backup survival proof under source-node compromise
* **guard:** explain attack paths and verify their repair
* **guard:** prove IPv6 and origin-bypass exposure of owned endpoints (Guard J source slice)
* **restore-drill:** add isolated PostgreSQL app recovery drill

### Fixed

* **contracts:** preserve runtimeinventory export digests and rename StackKits test ref
* **marketplace:** retry the remaining post-bootstrap Coolify readiness steps

## 0.61.11 (2026-11-27)

### Added

* **homegraph:** classify HA devices by entity domain, enforce mirror_classes, and match device identity
* **photos:** add native Ente Photos Architecture v2 alternative

### Fixed

* **ci:** download paired StackKits runtime archives for Guard verification in golden-prepare
* **day2:** guard nil runtime adapter, honor workload release overrides, cache preflight port hashes
* **docs:** refresh StackKits product-facts and CUE generator for standards fan-out
* **security:** clear the Trivy findings on main

## 0.61.10 (2026-11-26)

### Fixed

* **release:** keep Homelab notices out of the StackKits export

## 0.61.9 (2026-11-26)

### Added

* **homelab:** tunnel IONOS pool mTLS through userspace WireGuard
* **lan:** rack-capture-relay lane for rack RUN browser captures

### Fixed

* **homelab:** run the Render download admission at the workspace revision that qualified the 4ee1cabc recipe
* **release:** publish installers with the public StackKits release

## 0.61.8 (2026-11-26)

### Fixed

* **ci:** carry the pre-merge owning-workspace install fix
* **ci:** the Go job compiles with the toolchain the tree requires and shows the compiler output
* **ci:** the Go job keeps a pull request's own version lag red
* **stackkits:** keep hosted edge URL out of public archives
* **stackkits:** keep the private registry endpoint out of the public binaries

## 0.61.7 (2026-11-25)

### Fixed

* **security:** bump compress, Go 1.27.4, homelab npm floors, static-check fixes

## 0.61.6 (2026-11-25)

### Added

* **homelab:** release the isolated IONOS shared worker agent
* **homelab:** run admitted resumable Paperwork node moves
* **homelab:** sign request-bound Paperwork pull proofs
* **stackkits:** keep linked Paperwork sign-in in node custody
* **stackkits:** start a verified Paperwork bundle on a linked node
* verify Paperwork delivery on linked servers

### Fixed

* **deps:** update module golang.org/x/crypto to v0.59.0 [security]
* **installer:** prepare fresh Linux targets before the public package journey
* **stackkits:** retry Paperwork sign-in custody after interruption

## 0.61.5 (2026-11-24)

### Added

* **wiki:** admit published knowledge-node artifact into StackKits catalog

## 0.61.4 (2026-11-24)

### Added

* **providercontrol:** add Cloud Run europe-west3 provider adapter and schema support

### Fixed

* **wiki:** declare no recovery sequence while Wiki admission is closed

## 0.61.3 (2026-11-23)

### Added

* **homelab:** renew private Wiki pulls through node custody
* **wiki:** prepare the optional server module

### Fixed

* **deps:** update internal products

## 0.61.2 (2026-11-23)

### Fixed

* **docs:** OPEN-SPEC names no private product in the public export

## 0.61.1 (2026-11-22)

### Added

* complete Managed Apps Phase 2 contracts
* **website:** preview homelab apps without signing in

### Fixed

* **homelab:** admission at the workspace revision that qualified the Blueprint fix

## 0.61.0 (2026-11-22)

### ⚠ BREAKING CHANGES

* **homelab:** one Homelab host layout for Guard install, enrollment and re-enrollment

### Added

* **contracts:** add managed_app_fit CUE schema and serviceregistry placement tests
* **homelab:** managed Guard re-enrollment over the execution channel

### Fixed

* **homelab:** move stored values to the Homelab spelling before 0.50.x serves
* **homelab:** one Homelab host layout for Guard install, enrollment and re-enrollment
* **homelab:** run the Render download admission at the workspace revision that qualified the new installer



## 0.60.1 (2026-11-22)

### Added

* **contracts:** add managed_app_fit CUE schema and serviceregistry placement tests

## 0.60.0 (2026-11-21)

### ⚠ BREAKING CHANGES

* **homelab:** Techstack becomes Homelab in every identifier and surface

### Added

* **homelab:** Techstack becomes Homelab in every identifier and surface

### Fixed

* **delivery:** the publication action pin reads a registry that names Homelab
* **delivery:** the Render admission and the public publication read a workspace revision that names Homelab
* **release:** the public export manifest names the renamed own-application schemas
* **techstack:** a platform role changes nothing in the hosted product
* **techstack:** Kombify.Client.Shell 0.1.0-alpha.9 publishes the device sign-in types; a merged shell change under a published version fails its package run
* **techstack:** remove the staff-scoped Simulate client
* **techstack:** stop capturing owner roles for Guard reach, drop owner_roles



## 0.59.2 (2026-11-20)

### Fixed

* **techstack:** Kombify.Client.Shell 0.1.0-alpha.9 publishes the device sign-in types; a merged shell change under a published version fails its package run

## 0.59.1 (2026-11-19)

### Fixed

* **release:** the public export manifest names the renamed own-application schemas

## 0.59.0 (2026-11-19)

### ⚠ BREAKING CHANGES

* **contracts:** the StackKits root exports and contracts name Homelab instead of Techstack

### Added

* **contracts:** the StackKits root exports and contracts name Homelab instead of Techstack

### Fixed

* **ci:** GO111MODULE=off reaches only the checker compile, not mise's go: tool install
* **delivery:** bind the GitHub delivery auth to GITHUB_TOKEN, not the retired GH_PAT



## 0.58.0 (2026-11-19)

### Added

* add reviewed own application lifecycle on Direct Compose
* **android:** extend existing rack wake admission to Paperwork PR capture
* **appliance:** assemble a mini-PC installer with first-boot pairing
* **catalog:** export application pins and verified upstream release sources
* **ci:** window lanes lan-host and windows-device upload the window-bound native suite receipt
* **cli:** stackkit connect binds a server that runs the public package to a kombify account
* **compat:** run the fixed public package path in the integration slot
* **compat:** the integration slot wakes rack-pve through a rack-wake lane on the LAN runner
* **connect:** pair an own server through a hidden terminal prompt
* **decision-receipt:** verify and spend the platform's signed decision receipt against node custody
* **delivery:** grant the authority read its own OIDC identity
* **delivery:** package, mirror and store-build groups are side publications (R3c, )
* **dev:** add optional pinned headless Workbench host
* **docs:** one first screen for the public package with the connect offer
* **golden-image:** bake per kit release on rack-kvm and ship a Proxmox template
* **guard:** publish authenticated StackKits update metadata
* **guard:** restore the G10 IONOS image qualification lane
* **home-graph:** carry confirmed HA adoption onto current main
* **home-graph:** publish a private voice routing snapshot on the node
* **homegraph:** complete existing Home Assistant adoption and CLI reference
* **homegraph:** node command to import the Loxone structure file read-only
* **installer:** serve install.ps1 from private R2
* **installer:** take defaults and localize the questions that remain
* **install:** install the recommended release, computed from the slot's recorded lanes
* **marketplace:** Coolify 4.7.5, least-privilege rolled API token, owner-only Pocket ID sign-in
* **marketplace:** update Coolify as one application with database and custody rollback ( P4)
* **mcp:** local operation descriptions say when to use the tool (AP16.3)
* **mcp:** stackkit-mcp tool descriptions say when to use the tool; registry listing file (AP16.3)
* **os-compat:** the KVM matrix runs once per published release and records every cell
* **own-application:** a person's own Compose project under sign-in, routing and backup
* **own-app:** published ports without outbound through an ingress-only firewall; restore unit review nits
* **own-app:** Stack it adopts any existing single container as an own application
* **own-app:** start, restart, tag update with rollback and catalog operations for own applications; Stack it row codes
* **photos:** add standalone Ente deployment
* **privacy:** report qualified Techstack processor effects
* **rack-kvm:** add held two-device public first-app journey
* **security:** cut over StackKits authority producers and consumers
* **stackkits:** optional outbound Internet for own applications, only behind a managed host rule set
* **stackkit:** sync the kombify home graph to Home Assistant on the node
* **techstack:** Companion AppLink v1 client in Kombify.Client.Shell 0.1.0-alpha.5
* **techstack:** dispatch the Loxone import on the node and return the merged home graph to Cloud
* **techstack:** hand the node the platform's signed decision receipt for destructive operations
* **techstack:** host container and service-unit actions run as governed RIL primitives; run_stackkit_operation leaves the agent surface (AP16.1)
* **techstack:** make the managed-server path provider-neutral (ox5v)
* **techstack:** name the installer editions Standalone and Connected
* **techstack:** restart, update and backup run as governed RIL actions on one equipment-answered write path (AP16.1)
* **techstack:** schema publication passes the read-only ClickHouse key and pins the producer with the restore point
* **techstack:** server-side creation draft that continues across Cloud and Techstack
* **techstack:** Settings &gt; Companion in the Windows client, the installer carries the Companion, techstack:// opens it
* **techstack:** start Creation profiles on Standard capacity
* **techstack:** the backup check runs for every kit and refuses with an actionable reason where there is no backup (AP16.1)
* **transfer:** carry portable application configuration into the receiving candidate
* **use-cases:** admit the application release update on a Techstack-managed node under an exact application-release.update capability
* **use-cases:** release override of the entry image for every catalog application
* **use-cases:** update one application to an untested in-track release with --apply and automatic rollback
* **watch:** daily application releases and advisories feed
* **watch:** release notes, paired affected ranges, Docker Hub reuse and repair path

### Fixed

* **access:** repair the local application audience round after review
* bound hosted StackKits release publication
* **ci:** adopt the regenerated known-error workflow
* **ci:** bind each Local fixture dispatch to its authority
* **ci:** compile every Go module a pull request touches before it merges
* **ci:** one known-error issue per cause, Stable delivery included
* **ci:** refuse a changed source file that is not valid UTF-8 in pre-merge
* **ci:** repin shared workflows to the merged .github producer c1681812
* **ci:** restore installed shared identity for StackKits delivery
* **ci:** retire broad personal workflow token consumers
* **ci:** retry a pre-merge install or Go download that fails on the network
* **ci:** run pre-merge node project checks one at a time
* **ci:** the release train and package bumps no longer wait for checks that never run
* **ci:** treat a clean sync pull request as success and give the scheduled standards caller its default
* **ci:** wake and register the Android runner from the LAN lane
* **ci:** window projection pushes go to compat-evidence/&lt;id&gt;, not the App-only test-window ref
* **core:** confine Home router diagnostics to container loopback
* **delivery:** admit public-package slots before checkout
* **delivery:** delete the one-shot Render queue recovery lane bound to old run ids
* **delivery:** dispatch installer through native CLI operation
* **delivery:** move StackKits callers to the bounded-Sentry 52078b28 producer
* **delivery:** move StackKits callers to the Gateway-admitted ee3effd producer
* **delivery:** observe the OSS publisher for 90 minutes
* **delivery:** pin Techstack readiness to the qualified Render guard
* **delivery:** pin Techstack Render admission to the requalified recipe
* **delivery:** rebuild the stranded Techstack activation workflow
* **delivery:** reconcile database recovery and bind Guard signing provenance (rebuild of )
* **delivery:** StackKits product-delivery.yml adopts .github 3dfd0344 (Y pin move, )
* **delivery:** StackKits product-delivery.yml adopts .github 483a186b (R4 wave B narrow bind, )
* **delivery:** StackKits product-delivery.yml adopts .github aa27c3b7 (Y-prime pin move, )
* **delivery:** Techstack Render fallback uses the admission carrying the current contract
* **delivery:** the prepared Techstack release controller runs as an action step
* **delivery:** the Render download admission pin takes the requalified Techstack recipe (fbb76287)
* **deps:** update internal products
* **deps:** update internal products
* **deps:** update internal products
* derive public kit support from version-bound package proof
* **dev:** repair the Techstack and StackKits website local loops
* **dev:** show runnable local product checks
* **dev:** watch all StackKits CLI input trees
* **docs:** print an init command that runs on a fresh workspace
* **golden-image:** the bake takes Guard releases, which are published as prereleases
* **guard-release:** scheduled refresh without signed binaries exits 0 with a notice
* guide second-device access and default public connect origin
* **host-security:** the fail2ban sshd jail loads on Debian 12
* **installer-smoke:** assert the current guided non-TTY contract
* **install:** one public path source; init, Apply hint and proof agree; compat rows need current-release evidence
* **integration:** remove the integration-lane hold model
* **mcp:** pass the owner email through stackkit_init and the install plan
* **own-app:** outbound own applications come back after a host reboot, fail closed
* **public:** align denial projection with go-common v0.9.2
* **rack-kvm:** the public-app device gets its browser driver from a job and only Ubuntu main packages
* **rack-kvm:** typed apt cause, lock-aware preparation and a shallow release-tag checkout for the public-app journey
* **release:** admit the 11:30 UTC release slot in the slot checks
* **release:** bind observer to prepared Techstack source
* **release:** bound archive build for hosted runner fallback
* **release:** bound pinned OpenTofu downloads
* **release:** complete prepared Techstack through the database-first controller
* **release:** export the own-application adoption docs and schemas; ci:fast runs the public export
* **release:** free hosted disk before building archives
* **release:** pin release-please and its preparation check to .github (504 read retry, kombify-ci fallback)
* **release:** scan the shipping stackkit binary before the public publish
* **release:** separate StackKits publication from verification reports
* **release:** serialize release merges per repository and retry the base-branch race
* **release:** the public export carries the own-application v2 schema
* **runtime:** preserve rollout bootstrap and pair Debian 12 Engine with Compose
* **scaffold:** isolate additional module smoke routes
* **security:** build OSV with the supported repository Go compiler
* select Techstack release artifacts by changed inputs
* **slot:** the package-run importer downloads the dash-keyed artifact
* **slot:** the public package slot reads the newest published release without gh
* **stackkits:** green the three red repository gates on main
* **stackkits:** validate append-only slot package ledger imports
* **techstack:** adopt the job-scoped schema-expand producer bcf9b868
* **techstack:** end the schema publication waits with the run they follow
* **techstack:** enforce Gateway decisions and persist bounded job authority
* **techstack:** expose confirmed use cases during rollout
* **techstack:** gate company bundle extension on protected credentials
* **techstack:** keep database readiness independent of image publication
* **techstack:** Kombify.Client.Shell publishes itself when its version changes on main
* **techstack:** lab lanes run their Core on the self-hosted embedded storage, not Stage
* **techstack:** only a refused grant ends the Connect session; 429, 5xx and network faults keep the refresh token and retry
* **techstack:** pin the installers to main's bytes and fail a stale pin before merge
* **techstack:** read the company App session instead of the personal PAT custody
* **techstack:** record the reserved-guest absence of a failed Proxmox substrate provision
* **techstack:** require the dedicated bundle operator App ID
* **techstack:** Services and stack page show the same content on a phone as on the desktop
* **techstack:** terminalize a failed Proxmox substrate provision on definitive reserved-guest absence
* **techstack:** terminalize resource-free Proxmox substrate teardown without a capacity release
* **techstack:** the Render deploy admits with the requalified Techstack recipe (workspace 0d87b8f8)
* **techstack:** the schema blocker reports its cause and the schema-expand producer logs the child failure
* **techstack:** upgrade an older installed Companion at start and on an AppLink version refusal, ending a running one first
* **test:** copy the contract bundle into the bundlegen drift test's export
* **workbench:** align host renderer contract identity



## 0.57.19 (2026-11-19)

### Fixed

* **delivery:** delete the one-shot Render queue recovery lane bound to old run ids
* **delivery:** observe the OSS publisher for 90 minutes
* **techstack:** Kombify.Client.Shell publishes itself when its version changes on main
* **techstack:** the Render deploy admits with the requalified Techstack recipe (workspace 0d87b8f8)
* **techstack:** upgrade an older installed Companion at start and on an AppLink version refusal, ending a running one first

## 0.57.18 (2026-11-18)

### Added

* **techstack:** Settings &gt; Companion in the Windows client, the installer carries the Companion, techstack:// opens it

### Fixed

* **ci:** refuse a changed source file that is not valid UTF-8 in pre-merge
* **ci:** retry a pre-merge install or Go download that fails on the network
* **delivery:** move StackKits callers to the bounded-Sentry 52078b28 producer
* **deps:** update internal products
* **release:** pin release-please and its preparation check to .github (504 read retry, kombify-ci fallback)

## 0.57.17 (2026-11-18)

### Added

* **android:** extend existing rack wake admission to Paperwork PR capture
* **delivery:** grant the authority read its own OIDC identity
* **photos:** add standalone Ente deployment
* **techstack:** start Creation profiles on Standard capacity

### Fixed

* bound hosted StackKits release publication
* **ci:** adopt the regenerated known-error workflow
* **delivery:** move StackKits callers to the Gateway-admitted ee3effd producer
* **delivery:** pin Techstack readiness to the qualified Render guard
* **delivery:** rebuild the stranded Techstack activation workflow
* **dev:** show runnable local product checks
* **dev:** watch all StackKits CLI input trees
* **release:** bound archive build for hosted runner fallback
* **release:** free hosted disk before building archives
* **release:** separate StackKits publication from verification reports
* **scaffold:** isolate additional module smoke routes
* **techstack:** expose confirmed use cases during rollout

## 0.57.16 (2026-11-16)

### Fixed

* **public:** align denial projection with go-common v0.9.2

## 0.57.15 (2026-11-16)

### Added

* **delivery:** package, mirror and store-build groups are side publications (R3c, )
* **techstack:** Companion AppLink v1 client in Kombify.Client.Shell 0.1.0-alpha.5

### Fixed

* **ci:** compile every Go module a pull request touches before it merges
* **ci:** run pre-merge node project checks one at a time
* **delivery:** StackKits product-delivery.yml adopts .github 3dfd0344 (Y pin move, )
* **delivery:** StackKits product-delivery.yml adopts .github 483a186b (R4 wave B narrow bind, )
* **delivery:** StackKits product-delivery.yml adopts .github aa27c3b7 (Y-prime pin move, )
* **delivery:** the Render download admission pin takes the requalified Techstack recipe (fbb76287)
* **deps:** update internal products
* **techstack:** enforce Gateway decisions and persist bounded job authority
* **techstack:** only a refused grant ends the Connect session; 429, 5xx and network faults keep the refresh token and retry
* **techstack:** pin the installers to main's bytes and fail a stale pin before merge

## 0.57.14 (2026-11-14)

### Fixed

* **rack-kvm:** the public-app device gets its browser driver from a job and only Ubuntu main packages
* **rack-kvm:** typed apt cause, lock-aware preparation and a shallow release-tag checkout for the public-app journey

## 0.57.13 (2026-11-14)

### Added

* **catalog:** export application pins and verified upstream release sources
* **home-graph:** carry confirmed HA adoption onto current main
* **rack-kvm:** add held two-device public first-app journey

### Fixed

* **guard-release:** scheduled refresh without signed binaries exits 0 with a notice

## 0.57.12 (2026-11-13)

### Added

* **appliance:** assemble a mini-PC installer with first-boot pairing
* **ci:** window lanes lan-host and windows-device upload the window-bound native suite receipt
* **home-graph:** publish a private voice routing snapshot on the node
* **install:** install the recommended release, computed from the slot's recorded lanes
* **techstack:** dispatch the Loxone import on the node and return the merged home graph to Cloud

### Fixed

* **ci:** wake and register the Android runner from the LAN lane
* **golden-image:** the bake takes Guard releases, which are published as prereleases

## 0.57.11 (2026-11-13)

### Added

* **golden-image:** bake per kit release on rack-kvm and ship a Proxmox template
* **marketplace:** update Coolify as one application with database and custody rollback ( P4)

### Fixed

* **ci:** window projection pushes go to compat-evidence/&lt;id&gt;, not the App-only test-window ref
* **release:** export the own-application adoption docs and schemas; ci:fast runs the public export

## 0.57.10 (2026-11-12)

### Added

* **decision-receipt:** verify and spend the platform's signed decision receipt against node custody
* **marketplace:** Coolify 4.7.5, least-privilege rolled API token, owner-only Pocket ID sign-in
* **own-application:** a person's own Compose project under sign-in, routing and backup
* **own-app:** published ports without outbound through an ingress-only firewall; restore unit review nits
* **own-app:** Stack it adopts any existing single container as an own application
* **own-app:** start, restart, tag update with rollback and catalog operations for own applications; Stack it row codes
* **techstack:** hand the node the platform's signed decision receipt for destructive operations
* **use-cases:** admit the application release update on a Techstack-managed node under an exact application-release.update capability
* **use-cases:** release override of the entry image for every catalog application
* **use-cases:** update one application to an untested in-track release with --apply and automatic rollback
* **watch:** daily application releases and advisories feed
* **watch:** release notes, paired affected ranges, Docker Hub reuse and repair path

### Fixed

* **access:** repair the local application audience round after review
* **delivery:** pin Techstack Render admission to the requalified recipe
* **host-security:** the fail2ban sshd jail loads on Debian 12
* **own-app:** outbound own applications come back after a host reboot, fail closed
* **release:** the public export carries the own-application v2 schema
* **slot:** the package-run importer downloads the dash-keyed artifact
* **slot:** the public package slot reads the newest published release without gh

## 0.57.9 (2026-11-12)

### Added

* **homegraph:** complete existing Home Assistant adoption and CLI reference
* **homegraph:** node command to import the Loxone structure file read-only
* **os-compat:** the KVM matrix runs once per published release and records every cell
* **stackkits:** optional outbound Internet for own applications, only behind a managed host rule set
* **techstack:** make the managed-server path provider-neutral (ox5v)
* **techstack:** name the installer editions Standalone and Connected

### Fixed

* **installer-smoke:** assert the current guided non-TTY contract
* **release:** complete prepared Techstack through the database-first controller
* **release:** scan the shipping stackkit binary before the public publish
* **runtime:** preserve rollout bootstrap and pair Debian 12 Engine with Compose
* **techstack:** Services and stack page show the same content on a phone as on the desktop

## 0.57.8 (2026-11-11)

### Added

* add reviewed own application lifecycle on Direct Compose
* **cli:** stackkit connect binds a server that runs the public package to a kombify account
* **compat:** run the fixed public package path in the integration slot
* **compat:** the integration slot wakes rack-pve through a rack-wake lane on the LAN runner
* **connect:** pair an own server through a hidden terminal prompt
* **dev:** add optional pinned headless Workbench host
* **docs:** one first screen for the public package with the connect offer
* **installer:** take defaults and localize the questions that remain
* **mcp:** local operation descriptions say when to use the tool (AP16.3)
* **mcp:** stackkit-mcp tool descriptions say when to use the tool; registry listing file (AP16.3)
* **privacy:** report qualified Techstack processor effects
* **security:** cut over StackKits authority producers and consumers
* **techstack:** host container and service-unit actions run as governed RIL primitives; run_stackkit_operation leaves the agent surface (AP16.1)
* **techstack:** restart, update and backup run as governed RIL actions on one equipment-answered write path (AP16.1)
* **techstack:** schema publication passes the read-only ClickHouse key and pins the producer with the restore point
* **techstack:** the backup check runs for every kit and refuses with an actionable reason where there is no backup (AP16.1)

### Fixed

* **ci:** one known-error issue per cause, Stable delivery included
* **ci:** restore installed shared identity for StackKits delivery
* **core:** confine Home router diagnostics to container loopback
* **delivery:** admit public-package slots before checkout
* **delivery:** Techstack Render fallback uses the admission carrying the current contract
* **delivery:** the prepared Techstack release controller runs as an action step
* derive public kit support from version-bound package proof
* **dev:** repair the Techstack and StackKits website local loops
* guide second-device access and default public connect origin
* **install:** one public path source; init, Apply hint and proof agree; compat rows need current-release evidence
* **stackkits:** green the three red repository gates on main
* **stackkits:** validate append-only slot package ledger imports
* **techstack:** end the schema publication waits with the run they follow
* **techstack:** gate company bundle extension on protected credentials
* **techstack:** keep database readiness independent of image publication
* **techstack:** require the dedicated bundle operator App ID
* **techstack:** the schema blocker reports its cause and the schema-expand producer logs the child failure
* **workbench:** align host renderer contract identity

## 0.57.7 (2026-11-10)

### Added

* **guard:** restore the G10 IONOS image qualification lane
* **stackkit:** sync the kombify home graph to Home Assistant on the node

### Fixed

* **docs:** print an init command that runs on a fresh workspace
* **mcp:** pass the owner email through stackkit_init and the install plan
* **test:** copy the contract bundle into the bundlegen drift test's export

## 0.57.6 (2026-11-09)

### Added

* **guard:** publish authenticated StackKits update metadata
* **transfer:** carry portable application configuration into the receiving candidate

### Fixed

* **deps:** update internal products
* select Techstack release artifacts by changed inputs
* **techstack:** read the company App session instead of the personal PAT custody

## 0.57.5 (2026-11-09)

### Fixed

* **ci:** the release train and package bumps no longer wait for checks that never run
* **delivery:** dispatch installer through native CLI operation
* **techstack:** adopt the job-scoped schema-expand producer bcf9b868

## 0.57.4 (2026-11-09)

### Fixed

* **ci:** bind each Local fixture dispatch to its authority
* **release:** bind observer to prepared Techstack source
* **release:** bound pinned OpenTofu downloads

## 0.57.3 (2026-11-09)

### Fixed

* **delivery:** reconcile database recovery and bind Guard signing provenance (rebuild of )

## 0.57.2 (2026-11-08)

### Fixed

* **ci:** repin shared workflows to the merged .github producer c1681812
* **ci:** retire broad personal workflow token consumers
* **release:** serialize release merges per repository and retry the base-branch race
* **security:** build OSV with the supported repository Go compiler

## 0.57.1 (2026-11-08)

### Added

* **installer:** serve install.ps1 from private R2
* **techstack:** server-side creation draft that continues across Cloud and Techstack

### Fixed

* **integration:** remove the integration-lane hold model
* **techstack:** lab lanes run their Core on the self-hosted embedded storage, not Stage
* **techstack:** record the reserved-guest absence of a failed Proxmox substrate provision
* **techstack:** terminalize a failed Proxmox substrate provision on definitive reserved-guest absence
* **techstack:** terminalize resource-free Proxmox substrate teardown without a capacity release

## 0.57.0 (2026-11-07)

### ⚠ BREAKING CHANGES

* **release:** StackKits ships Stable only, without Early Access or Nightly

### Added

* **household:** member removal ends homelab access on every server
* **identity:** one Authority across servers: Owner-approved join, constrained intermediate CA and the joined verification state
* **identity:** public-name certificates for public identity origins and recovery re-evaluation after a domain move
* **identity:** signer-held Owner-device pin for recovery and DBSC browser-native device-bound sessions (, )
* **identity:** strip edge headers at the remote listener, idempotent household removal, kombify app callback, owner setup order (igti.7)
* **identity:** the bootstrap carries the LAN listener and root in an Owner-signed enrollment statement
* **identity:** the LAN enrollment certificate names the site address and the bootstrap carries the root PEM
* **lab:** two-guest native application transfer mode for proxmox-lab
* **reach:** kombify.me tunnel mode, own Cloudflare Tunnels and LAN-name certificates on home servers (, )
* **reach:** the private-remote-access runtime owner for standalone Home cores (igti.9, igti.10)
* **release:** StackKits ships Stable only, without Early Access or Nightly
* **techstack:** a connected bare server joins an existing deployment as a node
* **techstack:** choose another server per use case, re-solved and re-verified
* **techstack:** Guard window lane techstack-connected-free for Journey C
* **techstack:** review Builder plans in creation
* **test-window:** cleanup proof for a failed managed Cloud Advanced window run
* **upgrade:** Cloud Kit public upgrade preview with owner approval, snapshot and rollback anchors

### Fixed

* **issue tracker:** project bounded authenticated context reads
* **ci:** use scoped app for candidate sources
* **ci:** use scoped app for scanner modules
* **company:** preserve structural diagnostics in Techstack custody receipts
* **delivery:** admit exact native children and retain dispatch acknowledgements
* **delivery:** call the schema-expand producer that carries the reviewed fixture pins
* **delivery:** call the schema-expand producer that derives the fixture baseline
* **delivery:** call the schema-expand producer whose fixture pins name migration 187
* **deps:** bind private package updater reader
* **early-access:** let the company bundle carry Techstack's Ed25519 service key
* **early-access:** pin the Delivery authority that carries the current Render contract
* **hub:** a confirmed away device receives its first credential (igti.10)
* **identity:** address the igti.12 review
* **release:** retain publication when stale mirror cleanup fails
* **security:** build Go scanners with each scanned module toolchain
* **techstack:** consume the canonical delivery authority
* **test-window:** retain recheck causes and migrated authority
* **test-window:** route the managed Cloud Advanced Core's Stage database through the fixed egress



## 0.56.4 (2026-11-07)

### Added

* **household:** member removal ends homelab access on every server
* **identity:** one Authority across servers: Owner-approved join, constrained intermediate CA and the joined verification state
* **identity:** signer-held Owner-device pin for recovery and DBSC browser-native device-bound sessions (, )
* **identity:** strip edge headers at the remote listener, idempotent household removal, kombify app callback, owner setup order (igti.7)
* **identity:** the LAN enrollment certificate names the site address and the bootstrap carries the root PEM
* **reach:** kombify.me tunnel mode, own Cloudflare Tunnels and LAN-name certificates on home servers (, )

### Fixed

* **company:** preserve structural diagnostics in Techstack custody receipts
* **delivery:** call the schema-expand producer whose fixture pins name migration 187
* **early-access:** let the company bundle carry Techstack's Ed25519 service key
* **early-access:** pin the Delivery authority that carries the current Render contract

## 0.56.3 (2026-11-07)

### Added

* **techstack:** a connected bare server joins an existing deployment as a node
* **upgrade:** Cloud Kit public upgrade preview with owner approval, snapshot and rollback anchors

## 0.56.2 (2026-11-06)

### Added

* **lab:** two-guest native application transfer mode for proxmox-lab
* **techstack:** choose another server per use case, re-solved and re-verified
* **techstack:** Guard window lane techstack-connected-free for Journey C
* **techstack:** review Builder plans in creation

### Fixed

* **delivery:** call the schema-expand producer that derives the fixture baseline
* **test-window:** route the managed Cloud Advanced Core's Stage database through the fixed egress

## 0.56.1 (2026-11-06)

### Added

* **test-window:** cleanup proof for a failed managed Cloud Advanced window run

### Fixed

* **delivery:** call the schema-expand producer that carries the reviewed fixture pins

## 0.56.0 (2026-11-06)

### Added

* **identity:** access contracts for the homelab identity target; WireGuard overlay out of the default
* **identity:** enrollment by the person with LAN-listener home, step-up classes and the local removal chain
* **identity:** homelab identity and access P0 (..igti.7)
* **identity:** host-side identity signer, browser sessions, app passes and away confirmation (, )
* **identity:** key-bound device credential with DPoP renewal and verifier rework; retire the X.509 device certificate
* **lifecycle:** scoped application release change with retained-data rollback
* **mcp:** use-case add, configure and scoped release change tools
* **paas:** Coolify restore activation, removal and drift; Files on Runtipi
* **paas:** Dokploy Layer-2 platform on Basement with bootstrap, login, data operations and removal
* **rack-android:** ephemeral Android emulator runner VM 9001 on rack-pve
* **rack-kvm:** released Files, Photos and Vault restore cells with native receipts
* **rack-kvm:** Workbench Linux host guest cell for journey E1 (install, reboot, desktop-off Connect session)
* **runtipi:** shared backup, restore and removal for Runtipi workloads and the Runtipi Marketplace
* **speechkit:** Parakeet STT, LAN listener and mDNS announcer for the homelab speech module
* **speechkit:** the module describes the real homelab voice runtime and listens on 18080 (, )
* **techstack:** plan layouts across every server of the homelab
* **techstack:** reach, security repair, auto-repair and outcome release as agent tools for the person's acting agent
* **techstack:** StackKits update setting, proposal with highlights and security patches without approval (, )
* **transfer:** managed native application move with Techstack receive grants and verified destination readback
* **vpn:** optional VPN add-on with WireGuard, Headscale, Tailscale and Pangolin; peers at enrollment, removed on revocation
* **window-lanes:** lane runs the Workbench M06 performance proof on the EliteDesk G6
* **window:** Dokploy and Runtipi platform restore suites on rack-kvm, shared test-window 7b662ab8 (, )

### Fixed

* **b3:** the cleanup proof proves a retired Techstack run and accepts the owner's product readback after a refused removal
* **ci:** adopt fail-closed internal dependency updater
* **ci:** B3 LAN runner jobs install pnpm with a toolcache Node, not the runner's damaged bundled npm
* **ci:** Guard release R2 steps also require the workflow_dispatch event
* **ci:** integration lane dispatch script regex escapes
* **ci:** integration lane dispatches with the CI App token
* **ci:** reuse shared publisher App for Techstack
* **cli:** name generate+apply when the stored plan is older than the CLI
* **consolidation:** live StackKits code stops acting on archived repositories
* **coolify:** workloads fail fast when the Marketplace fails; released Vault lanes leave main
* **delivery:** Techstack Render fallback uses the admission carrying the contract
* **delivery:** Techstack Render fallback uses the admission carrying the contract
* **delivery:** Techstack Render fallback uses the admission carrying the contract
* **delivery:** Techstack Render fallback uses the admission carrying the contract
* **delivery:** Techstack Render fallback uses the admission carrying the contract
* **delivery:** Techstack Render fallback uses the admission carrying the contract
* **delivery:** the Render runner dispatches with the controller revision's dispatcher
* **delivery:** the Techstack Render fallback reads Techstack's own version declaration in the monorepo
* **delivery:** the Techstack Render fallback uses the admission that carries the re-qualified contract
* **deps:** update internal products
* **deps:** update internal products
* **docs:** regenerate stale CLI reference so mise run check exits 0
* **dokploy:** quiesce backup writers through the Compose process contract
* **dokploy:** UI route behind TinyAuth, bound for verify through the Dokploy service control
* **early-access:** pin the workspace authority that carries the re-qualified Techstack Render contract
* **generator:** preserve custom module journeys
* **guard-qualification:** read the durable outcome_unknown revision behind the operator escalation
* **guard:** adopt an update trial whose supervisor a reboot or failure ended
* **guard:** back off a persistent server fault on result redelivery to 5 min
* include the native window proof import in sparse checkout
* **lifecycle:** selected Vaultwarden release in the executor and a non-nested release checkpoint lock
* **localowner:** refuse either admin group and re-judge the CAS snapshot before a legacy delete
* **localowner:** the legacy replacement lists household custody through the transaction walk
* **rack-kvm:** runner checksum from the asset digest, public DNS in the runner VM, smart-plug wake
* **rack-kvm:** Vault setup gets a non-delivering SMTP sink and Coolify control readiness is bounded with named causes
* **release-guard:** admit the release volume probe in the closed Compose runner
* **release:** Guard release reads techstack/.kombify so the Techstack service Delivery is dispatched again
* **release:** unblock StackKits CLI Delivery: SpeechKit service type, VPN add-on in the export, public doc refs
* **remove:** keep a Techstack-managed workspace's intent so every destroy removal resolves the applied plan
* **speechkit:** keep the hosted origin out of the public CLI
* **techstack:** admit Proxmox substrate absence observations
* **techstack:** end the RIL key refresh cleanly on a host without a hosted profile
* **techstack:** governed decommission for leases of a deleted account
* **techstack:** let a key-bound Guard booted offline observe without a grant
* **techstack:** let agents acting for the person pass fresh-MFA step-ups per §5e
* **techstack:** measure guard-disconnect stale/offline from the last heartbeat
* **techstack:** name the lease's own provider in managed decommission refusals
* **techstack:** publish Kombify.Client.Shell 0.1.0-alpha.4 from current source
* **techstack:** qualify public mirror App access
* **techstack:** release-authored seeds and spec templates follow the identity origin rule
* **techstack:** sign Early Access notifications calls with a scoped Ed25519 key
* **techstack:** Techstack manages StackKits updates, the Guard never moves the CLI under a stored plan
* **upgrade:** an upgrade interrupted after target Apply recovers: claimant proof and owner-approved forward completion
* **upgrade:** an upgrade stopped at prepared is released by explicit recovery without replaying the prior Apply
* **upgrade:** forward recovery can finish with a newer verified release when the signed target cannot
* **window:** a cleanup proof reads back a run without a live gate report
* **window:** B3 binds the Techstack product source, not the monorepo head
* **window:** pin the shared test-window admission at 6b5cc2b2 so Techstack kit lanes pass in StackKits (, )
* **window:** StackKits consumers bind the one-repository window model; J3 builds from techstack/ and speechkit/
* **window:** the cleanup readback reads its files from the workspace root
* **window:** the journey workflows upload what their techstack/ steps write
* **window:** the paid journeys read the served checkout from the workspace root



## 0.55.19 (2026-11-05)

### Added

* **rack-android:** ephemeral Android emulator runner VM 9001 on rack-pve

### Fixed

* **ci:** Guard release R2 steps also require the workflow_dispatch event
* **techstack:** governed decommission for leases of a deleted account

## 0.55.18 (2026-11-05)

### Added

* **speechkit:** the module describes the real homelab voice runtime and listens on 18080 (, )

### Fixed

* **ci:** B3 LAN runner jobs install pnpm with a toolcache Node, not the runner's damaged bundled npm

## 0.55.17 (2026-11-04)

### Added

* **rack-kvm:** Workbench Linux host guest cell for journey E1 (install, reboot, desktop-off Connect session)
* **techstack:** reach, security repair, auto-repair and outcome release as agent tools for the person's acting agent

### Fixed

* **ci:** adopt fail-closed internal dependency updater
* **delivery:** Techstack Render fallback uses the admission carrying the contract
* **generator:** preserve custom module journeys
* **speechkit:** keep the hosted origin out of the public CLI
* **techstack:** publish Kombify.Client.Shell 0.1.0-alpha.4 from current source
* **techstack:** sign Early Access notifications calls with a scoped Ed25519 key

## 0.55.16 (2026-11-04)

### Added

* **window-lanes:** lane runs the Workbench M06 performance proof on the EliteDesk G6

### Fixed

* **guard:** back off a persistent server fault on result redelivery to 5 min
* **techstack:** release-authored seeds and spec templates follow the identity origin rule

## 0.55.15 (2026-11-04)

### Added

* **identity:** host-side identity signer, browser sessions, app passes and away confirmation (, )

### Fixed

* **release:** unblock StackKits CLI Delivery: SpeechKit service type, VPN add-on in the export, public doc refs

## 0.55.14 (2026-11-04)

### Added

* **transfer:** managed native application move with Techstack receive grants and verified destination readback
* **vpn:** optional VPN add-on with WireGuard, Headscale, Tailscale and Pangolin; peers at enrollment, removed on revocation

### Fixed

* **remove:** keep a Techstack-managed workspace's intent so every destroy removal resolves the applied plan

## 0.55.13 (2026-11-04)

### Added

* **identity:** homelab identity and access P0 (..igti.7)

## 0.55.12 (2026-11-03)

### Added

* **identity:** access contracts for the homelab identity target; WireGuard overlay out of the default
* **identity:** enrollment by the person with LAN-listener home, step-up classes and the local removal chain
* **identity:** key-bound device credential with DPoP renewal and verifier rework; retire the X.509 device certificate
* **speechkit:** Parakeet STT, LAN listener and mDNS announcer for the homelab speech module
* **techstack:** StackKits update setting, proposal with highlights and security patches without approval (, )

### Fixed

* **delivery:** Techstack Render fallback uses the admission carrying the contract
* **delivery:** Techstack Render fallback uses the admission carrying the contract
* **docs:** regenerate stale CLI reference so mise run check exits 0
* **rack-kvm:** runner checksum from the asset digest, public DNS in the runner VM, smart-plug wake
* **rack-kvm:** Vault setup gets a non-delivering SMTP sink and Coolify control readiness is bounded with named causes
* **techstack:** let agents acting for the person pass fresh-MFA step-ups per §5e

## 0.55.11 (2026-11-02)

### Fixed

* **localowner:** the legacy replacement lists household custody through the transaction walk
* **techstack:** Techstack manages StackKits updates, the Guard never moves the CLI under a stored plan

## 0.55.10 (2026-11-02)

### Added

* **window:** Dokploy and Runtipi platform restore suites on rack-kvm, shared test-window 7b662ab8 (, )

### Fixed

* **delivery:** Techstack Render fallback uses the admission carrying the contract
* **delivery:** the Render runner dispatches with the controller revision's dispatcher
* **dokploy:** quiesce backup writers through the Compose process contract
* **dokploy:** UI route behind TinyAuth, bound for verify through the Dokploy service control
* **localowner:** refuse either admin group and re-judge the CAS snapshot before a legacy delete

## 0.55.6 (2026-11-02)

### Added

* **paas:** Dokploy Layer-2 platform on Basement with bootstrap, login, data operations and removal
* **rack-kvm:** released Files, Photos and Vault restore cells with native receipts
* **runtipi:** shared backup, restore and removal for Runtipi workloads and the Runtipi Marketplace

### Fixed

* **ci:** integration lane dispatch script regex escapes
* **ci:** integration lane dispatches with the CI App token
* **ci:** reuse shared publisher App for Techstack
* **coolify:** workloads fail fast when the Marketplace fails; released Vault lanes leave main
* **delivery:** Techstack Render fallback uses the admission carrying the contract
* **deps:** update internal products

## 0.55.5 (2026-11-01)

### Fixed

* **techstack:** qualify public mirror App access
* **window:** a cleanup proof reads back a run without a live gate report
* **window:** the cleanup readback reads its files from the workspace root
* **window:** the journey workflows upload what their techstack/ steps write

## 0.55.4 (2026-11-01)

### Fixed

* **upgrade:** an upgrade stopped at prepared is released by explicit recovery without replaying the prior Apply

## 0.55.3 (2026-11-01)

### Added

* **paas:** Coolify restore activation, removal and drift; Files on Runtipi

### Fixed

* **upgrade:** forward recovery can finish with a newer verified release when the signed target cannot
* **window:** pin the shared test-window admission at 6b5cc2b2 so Techstack kit lanes pass in StackKits (, )
* **window:** the paid journeys read the served checkout from the workspace root

## 0.55.2 (2026-11-01)

### Fixed

* **delivery:** the Techstack Render fallback uses the admission that carries the re-qualified contract
* **early-access:** pin the workspace authority that carries the re-qualified Techstack Render contract
* **release:** Guard release reads techstack/.kombify so the Techstack service Delivery is dispatched again
* **upgrade:** an upgrade interrupted after target Apply recovers: claimant proof and owner-approved forward completion

## 0.55.1 (2026-11-01)

### Fixed

* **b3:** the cleanup proof proves a retired Techstack run and accepts the owner's product readback after a refused removal
* **consolidation:** live StackKits code stops acting on archived repositories
* **window:** StackKits consumers bind the one-repository window model; J3 builds from techstack/ and speechkit/

## 0.55.0 (2026-11-01)

### Added

* **ai:** add Qdrant as Private AI vector store
* **authoring:** expose typed installed configuration contracts
* **auth:** verify per-caller Ed25519 service tokens on StackActions
* **backup:** transfer selected native applications with retained source custody
* bind retained removal candidates to native baseline
* **community:** render the community kit into the public mirror surface
* **compat:** ingest source-bound retained Files evidence
* **compat:** run one matrix cell alone, mise run compat -- core
* configure retained use cases and foundation capabilities
* **contracts:** the runtime contracts are part of the StackKits module
* **coolify:** admit imported Files provider workloads
* **failures:** offline failure resolution snapshot and lookup (P5 slice 3)
* **full-local:** install authenticated offline bundles with LAN-only runtimes
* **full-local:** qualify the native offline J3 journey in governed windows
* **hostpreflight:** run Local AI on Windows through WSL2 GPU paravirtualization
* **identity:** Basement runs the published Pocket ID CAS derivative
* **identity:** publish qualified PocketID CAS image and enforce managed writer drain
* **j3:** support admitted build service test host
* **komodo:** bind imported Files to guarded provider lifecycle
* **komodo:** execute guarded provider lifecycle and exact-ID recovery
* **lifecycle:** record native Apply executable provenance
* **lifecycle:** remove selected applications and use cases safely
* **lifecycle:** retain and verify selected workload transfers
* **marketplace:** admit Runtipi as an explicit non-default alternative
* **photos:** move Immich to v3.3.4 with a fail-closed v2 major hold
* **plan:** expose verified native Owner binding
* **preview:** produce and retain exact private StackKits candidates
* **release:** Early Access channel with owner release and rollback
* **release:** serve installers, release archives and stackkit.cc from Cloudflare instead of Render
* **release:** verify internal Preview candidate provenance
* **runtime:** add guarded Coolify and Dokploy Vault provider execution
* **runtipi:** journal app-group backup and restore custody
* **runtipi:** order native API workload execution through OpenTofu
* **server:** Owner passkey page to approve or deny agent write requests
* **three-stages:** remove Stage and Preview from Techstack, rename the Early Access merge run
* **tofu:** bundle Coolify and Dokploy providers offline
* **tofu:** guard platform plans and preserve action process leases
* **toolchain:** pnpm and Vite+ for the StackKits JS projects
* **website:** count installer fetches as an aggregate, person-free metric
* **website:** serve stackkit.cc security.txt and add info@kombify.io contact

### Fixed

* **advanced:** consume central capabilities and reuse CLI build
* **ai:** require storage-data-policy and backup-core on the Qdrant provider
* **apply:** run Coolify workload owners after the Marketplace installation
* authenticate complete retained Apply artifact snapshots
* **backup:** accept a clean stop after an earlier in-container OOM kill and name the failed snapshot-run step
* **backup:** back up Coolify workloads with digit-led service identities and database components
* **basement:** multi-arch LAN DNS resolver for arm64 hosts
* **issue tracker:** keep cleanup close reasons within the tracker limit
* **ci:** adopt Node security workflow producers
* **ci:** forward J3 tracker bootstrap custody to shared admission
* **ci:** stop requiring website content in StackKits website gates
* **cli:** report apply completion after finalization
* **compat:** bind v0.54.4 Files and Photos lifecycle receipts
* **compat:** import Coolify restore window receipts and record codec-less suites
* **compat:** require preservation of unselected guest workloads
* **compat:** retain original J3 pending and failed coverage
* **consolidation:** a techstack-only pull request no-ops every gate step, detected from git
* **coolify-mirror:** return bubbles to v1 so public archives build
* **coolify:** deliver workload secret variables through an owner-only env file
* **delivery:** call the Delivery producer with the fixed public surface scan
* **delivery:** pin prepare-release-publication to the queued-parent fix (platform )
* **delivery:** preserve publication results and original retest coordinates
* **delivery:** produce the Candidate receipt the fast publish gate requires
* **delivery:** run the Candidate E2E after activation, dispatch Delivery directly
* **delivery:** Techstack's Render fallback uses the preparation authority that binds StackKits
* **deps:** update dependency dockerode to v5
* **deps:** update dependency express to v5
* **deps:** update internal products
* **deps:** update internal products
* **deps:** update module bubbles to v2
* **deps:** update module bubbletea to v2
* **deps:** update module go-jose to v4.1.6 [security]
* **deps:** update module golang.org/x/net to v0.62.0 [security]
* **early-access:** pin the Delivery authority whose Company comparison binds to this repository
* **early-access:** pin the paired Delivery authority that places Techstack in this repository
* **early-access:** publish the Early Access image to this repository's own package
* **early-access:** run the script and read the version from techstack/
* **files:** keep Cloudreve Files behind forward-auth until patched runtime
* **files:** restrict Cloudreve share access to owners until upstream fixes shares
* **guard:** pin the Guard release signer to StackKits only
* **host:** match privileged listener probes to the planned address
* **hostpreflight:** read systemd socket continuation and vsock lines
* **j3:** retain and qualify native host capacity
* **lifecycle:** claim under the state lock and reap only token-proven leftovers
* **lifecycle:** recover operations whose owning process died
* **marketplace:** link the Coolify root admin to the signed Pocket ID owner
* **marketplace:** reach the Basement issuer and verify native Marketplace
* **marketplace:** revoke foreign root-team access on every Coolify bootstrap
* **marketplace:** revoke pending team-0 invitations on every Coolify bootstrap
* **overlay:** bring the kit-owned WireGuard interface up and keep it up after reboot
* **photos:** admit fresh Immich and Jellyfin installs under the OpenTofu target
* **pocketid:** a backup's in-place restart of the bound Pocket ID container no longer blocks household adds
* **pocketid:** an Apply after a backup keeps the qualified Pocket ID and always starts the Basement core
* **pocketid:** qualify native frontend and bound builder cleanup
* **pocketid:** read su-exec through apk-tools 3 so the CAS image publishes
* **pocketid:** the writer drain admits Kopia's read-only backup bind of the PocketID volume
* **preview:** preserve native candidate verification authority in packaged CLI
* **preview:** reserve hosted runner disk for candidate archives
* **public-tls:** an install zone serves the delivered origin certificate
* **public-tls:** an origin-certificate router ignores certificates ordered before it
* **public-tls:** serve managed kombify.me standalone Cloud core from the origin certificate
* realize Komodo bootstrap for Standard OpenTofu generation
* **registry:** keep per-application facts for apps sharing a URL slot
* **release:** bound Terramate archive downloads
* **release:** every kit archive carries the failure resolution snapshot
* **release:** pin coolify-mirror bubbletea to v1 so public archives build
* **release:** preparation authority ignores the imported Techstack history
* **release:** preparation reads the registry that places Techstack in this repository
* **release:** release-triggered database gate reads techstack/ paths
* **release:** repin Techstack on an immutable published retry
* **release:** reserve the OSS version with the current authority and App token
* **release:** retry transient GitHub errors when drafting the public release
* **release:** Stable image in this repository's own package; mirror publishes with the release App
* **release:** Stable Render admission scans techstack/
* **releases:** verify the authenticated private candidate version
* **release:** Techstack adapters expect the techstack-v release tag
* **release:** train calls shared producer 2bf85c84
* **remove:** remove the Basement core workload through the native Owner-signed path
* **restore:** owner binding digest ignores the PocketID runtime incarnation
* **restore:** reuse the lock-fenced Apply authority in Coolify restore custody checks
* **restore:** speak Docker exec API 1.44 so Coolify restore activation can quiesce (2ujh.3.7)
* **runtime:** diagnose the deficient host capacity
* **runtipi:** activate custom revisions through installed recipes
* **runtipi:** bind bootstrap to the node Docker daemon
* **runtipi:** verify actual removal and retained data volumes
* **security:** Go 1.27.3, MCP app dependency bumps, reviewed OSV ignores, verified-only history scan
* **ssh:** report foreign CA trust after managed trust is removed
* **tenantdb:** adopt released verified-context Common in StackKits
* **terramatehost:** give the Day 2 encrypted-state fixture its owner root marker
* **tofu:** admit selected runtime roots before apply and recovery
* **upgrade:** recover prior release on its own archived OpenTofu
* **upgrade:** run each release on a provider mirror that carries its own manifest
* **upgrade:** run release children on their verified OpenTofu and the installation's provider mirror
* **verify:** keep OpenTofu state roots for every non-Marketplace workload
* **verify:** name the actual adapter in applied-workload errors
* **verify:** verify Coolify API workloads through their owner observation
* **website:** deploy stackkit.cc with the Pages Write purpose token
* **website:** link the canonical kombify.io legal pages



## 0.54.19 (2026-11-01)

### Fixed

* **consolidation:** a techstack-only pull request no-ops every gate step, detected from git
* **pocketid:** a backup's in-place restart of the bound Pocket ID container no longer blocks household adds
* **public-tls:** an origin-certificate router ignores certificates ordered before it
* **release:** preparation authority ignores the imported Techstack history

## [0.54.18](https://github.com/kombifyio/StackKits/compare/v0.54.17...v0.54.18) (2026-11-01)


### Fixed

* **pocketid:** the writer drain admits Kopia's read-only backup bind of the PocketID volume

## [0.54.17](https://github.com/kombifyio/StackKits/compare/v0.54.16...v0.54.17) (2026-10-31)


### Added

* **identity:** Basement runs the published Pocket ID CAS derivative

## [0.54.16](https://github.com/kombifyio/StackKits/compare/v0.54.15...v0.54.16) (2026-10-31)


### Added

* **full-local:** qualify the native offline J3 journey in governed windows
* **j3:** support admitted depot test host
* **toolchain:** pnpm and Vite+ for the StackKits JS projects


### Fixed

* **ci:** forward J3 tracker bootstrap custody to shared admission
* **compat:** import Coolify restore window receipts and record codec-less suites
* **compat:** retain original J3 pending and failed coverage
* **j3:** retain and qualify native host capacity
* **pocketid:** read su-exec through apk-tools 3 so the CAS image publishes
* **public-tls:** an install zone serves the delivered origin certificate

## [0.54.15](https://github.com/kombifyio/StackKits/compare/v0.54.14...v0.54.15) (2026-10-31)


### Fixed

* **restore:** reuse the lock-fenced Apply authority in Coolify restore custody checks

## [0.54.14](https://github.com/kombifyio/StackKits/compare/v0.54.13...v0.54.14) (2026-10-31)


### Fixed

* **backup:** accept a clean stop after an earlier in-container OOM kill and name the failed snapshot-run step
* **restore:** speak Docker exec API 1.44 so Coolify restore activation can quiesce (2ujh.3.7)

## [0.54.13](https://github.com/kombifyio/StackKits/compare/v0.54.12...v0.54.13) (2026-10-31)


### Added

* **advancedcapability:** bind held transfer retirement to exact evidence
* align public Go release preflight
* **beads:** cloud sessions get Beads access via OIDC workflow
* bootstrap runtime contract authority
* **ci:** adopt phase-aware development fleet
* **contracts:** fail check when StackAction CUE drifts
* **contracts:** relocate runtimeexecutor, runtimeapply and applyevidence and add generated advancedcapability
* **contracts:** the runtime contracts are part of the StackKits module
* **datasubject:** account export and erasure wire contract
* define canonical public runtime-contract mirror
* define runtime consumer compatibility evidence
* harden public runtime-contract export handoff
* **providerexecutor:** bind customer worker submit and observe envelopes
* publish managed service control contracts
* **release:** prepare bounded runtime-contracts 0.2.0 package
* **runtimeinventory:** bind generated Techstack lineage
* **runtimeinventory:** freshness-qualified resource metrics on server and health
* **runtimeinventory:** preserve service definition ownership


### Fixed

* authenticate portable Agent Home Git refresh
* **beads:** adopt central remote-backed hook authority
* **beads:** adopt the central remote-authority hook guard
* **beads:** bridge writes to the Cloudflare store
* **beads:** commit the tracker remote and Dolt backend
* **beads:** project the current root-owned Beads runtime chain into kombify-runtime-contracts-go
* **bootstrap:** GitHub Actions is no longer a bootstrap gap
* **ci:** adopt Node security workflow producers
* **ci:** repin the internal updater with the org token
* **context:** refresh canonical standalone session projections
* **contracts:** restore local architecture gate
* **contracts:** verify inventory generation in fast gates
* **delivery:** admit checkpoints from two-digit patch baselines
* **delivery:** adopt compiler-bound repository runner
* **delivery:** adopt patch-19 release preparation authority
* **delivery:** bind exact compiler lineage
* **delivery:** bind releases to exact plan
* **delivery:** boundary check ignores the Delivery compiler checkout
* **delivery:** consume the canonical compiler control pointer
* **delivery:** follow the acknowledged workflow run when main moves
* **delivery:** keep Go smoke within contract module
* **delivery:** migrate repository auth contract
* **delivery:** pin the release authority that allows PATCH through 19
* **delivery:** repin Delivery v2 and its runtime to the PAT rate-limit fix
* **delivery:** repin shared rollout caller
* **delivery:** require numeric pre-1.0 versions
* **delivery:** resolve release versions through the workspace authority
* **delivery:** retain public credential fallback
* **export:** make the private-dependency test module cache removable
* **export:** verify private generation lineage
* **photos:** admit fresh Immich and Jellyfin installs under the OpenTofu target
* **publicexport:** run existing checks without mise
* **release:** accept PATCH up to 19 like the release standard
* **release:** bind tags to source version
* **releases:** verify the authenticated private candidate version
* **release:** use the registered contract version authority
* **ssh:** report foreign CA trust after managed trust is removed
* **stackaction:** restore reviewed bundle parity pin
* **toolchain:** align mise Go pin with go.mod (go 1.27.1)

## [0.54.12](https://github.com/kombifyio/StackKits/compare/v0.54.11...v0.54.12) (2026-10-30)


### Fixed

* **release:** every kit archive carries the failure resolution snapshot

## [0.54.11](https://github.com/kombifyio/StackKits/compare/v0.54.10...v0.54.11) (2026-10-30)


### Added

* **failures:** offline failure resolution snapshot and lookup (P5 slice 3)


### Fixed

* **delivery:** run the Candidate E2E after activation, dispatch Delivery directly
* **deps:** update internal products
* **deps:** update module github.com/go-jose/go-jose/v4 to v4.1.6 [security]
* **deps:** update module golang.org/x/net to v0.62.0 [security]
* **pocketid:** qualify native frontend and bound builder cleanup
* **release:** repin Techstack on an immutable published retry

## [0.54.10](https://github.com/kombifyio/StackKits/compare/v0.54.9...v0.54.10) (2026-10-26)


### Fixed

* **delivery:** produce the Candidate receipt the fast publish gate requires
* **terramatehost:** give the Day 2 encrypted-state fixture its owner root marker
* **website:** deploy stackkit.cc with the Pages Write purpose token

## [0.54.9](https://github.com/kombifyio/StackKits/compare/v0.54.8...v0.54.9) (2026-10-26)


### Added

* **ai:** add Qdrant as Private AI vector store
* **authoring:** expose typed installed configuration contracts
* **backup:** transfer selected native applications with retained source custody
* bind retained removal candidates to native baseline
* **compat:** ingest source-bound retained Files evidence
* configure retained use cases and foundation capabilities
* **coolify:** admit imported Files provider workloads
* **full-local:** install authenticated offline bundles with LAN-only runtimes
* **identity:** publish qualified PocketID CAS image and enforce managed writer drain
* **komodo:** bind imported Files to guarded provider lifecycle
* **komodo:** execute guarded provider lifecycle and exact-ID recovery
* **lifecycle:** record native Apply executable provenance
* **lifecycle:** remove selected applications and use cases safely
* **lifecycle:** retain and verify selected workload transfers
* **marketplace:** admit Runtipi as an explicit non-default alternative
* **plan:** expose verified native Owner binding
* **preview:** produce and retain exact private StackKits candidates
* **release:** serve installers, release archives and stackkit.cc from Cloudflare instead of Render
* **release:** verify internal Preview candidate provenance
* **runtime:** add guarded Coolify and Dokploy Vault provider execution
* **runtipi:** journal app-group backup and restore custody
* **runtipi:** order native API workload execution through OpenTofu
* **tofu:** bundle Coolify and Dokploy providers offline
* **tofu:** guard platform plans and preserve action process leases


### Fixed

* **ai:** require storage-data-policy and backup-core on the Qdrant provider
* **apply:** run Coolify workload owners after the Marketplace installation
* authenticate complete retained Apply artifact snapshots
* **backup:** back up Coolify workloads with digit-led service identities and database components
* **ci:** adopt Node security workflow producers
* **cli:** report apply completion after finalization
* **compat:** require preservation of unselected guest workloads
* **coolify:** deliver workload secret variables through an owner-only env file
* **delivery:** call the Delivery producer with the fixed public surface scan
* **delivery:** preserve publication results and original retest coordinates
* **deps:** update internal products
* **host:** match privileged listener probes to the planned address
* **lifecycle:** claim under the state lock and reap only token-proven leftovers
* **lifecycle:** recover operations whose owning process died
* **marketplace:** link the Coolify root admin to the signed Pocket ID owner
* **marketplace:** reach the Basement issuer and verify native Marketplace
* **marketplace:** revoke foreign root-team access on every Coolify bootstrap
* **marketplace:** revoke pending team-0 invitations on every Coolify bootstrap
* **preview:** preserve native candidate verification authority in packaged CLI
* **preview:** reserve hosted runner disk for candidate archives
* realize Komodo bootstrap for Standard OpenTofu generation
* **runtime:** diagnose the deficient host capacity
* **runtipi:** activate custom revisions through installed recipes
* **runtipi:** bind bootstrap to the node Docker daemon
* **runtipi:** verify actual removal and retained data volumes
* **tenantdb:** adopt released verified-context Common in StackKits
* **tofu:** admit selected runtime roots before apply and recovery
* **verify:** keep OpenTofu state roots for every non-Marketplace workload
* **verify:** name the actual adapter in applied-workload errors
* **verify:** verify Coolify API workloads through their owner observation

## [0.54.8](https://github.com/kombifyio/StackKits/compare/v0.54.7...v0.54.8) (2026-10-22)


### Added

* **community:** render the community kit into the public mirror surface


### Fixed

* **delivery:** pin prepare-release-publication to the queued-parent fix (kombify-workspace #2606)

## [0.54.7](https://github.com/kombifyio/StackKits/compare/v0.54.6...v0.54.7) (2026-10-22)


### Fixed

* **coolify-mirror:** return bubbles to v1 so public archives build
* **remove:** remove the Basement core workload through the native Owner-signed path

## [0.54.6](https://github.com/kombifyio/StackKits/compare/v0.54.5...v0.54.6) (2026-10-22)


### Added

* **release:** Early Access channel with owner release and rollback
* **website:** count installer fetches as an aggregate, person-free metric
* **website:** serve stackkit.cc security.txt and add info@kombify.io contact


### Fixed

* **deps:** update dependency dockerode to v5
* **deps:** update module github.com/charmbracelet/bubbles to v2
* **public-tls:** serve managed kombify.me standalone Cloud core from the origin certificate
* **release:** pin coolify-mirror bubbletea to v1 so public archives build
* **website:** link the canonical kombify.io legal pages

## [0.54.5](https://github.com/kombifyio/StackKits/compare/v0.54.4...v0.54.5) (2026-10-22)


### Added

* **auth:** verify per-caller Ed25519 service tokens on StackActions
* **photos:** move Immich to v3.3.4 with a fail-closed v2 major hold
* **server:** Owner passkey page to approve or deny agent write requests


### Fixed

* **basement:** multi-arch LAN DNS resolver for arm64 hosts
* **beads:** keep cleanup close reasons within the tracker limit
* **ci:** stop requiring website content in StackKits website gates
* **compat:** bind v0.54.4 Files and Photos lifecycle receipts
* **deps:** update dependency express to v5
* **deps:** update module github.com/charmbracelet/bubbletea to v2
* **files:** keep Cloudreve Files behind forward-auth until patched runtime
* **files:** restrict Cloudreve share access to owners until upstream fixes shares
* **overlay:** bring the kit-owned WireGuard interface up and keep it up after reboot
* **registry:** keep per-application facts for apps sharing a URL slot
* **release:** reserve the OSS version with the current authority and App token
* **release:** retry transient GitHub errors when drafting the public release
* **upgrade:** recover prior release on its own archived OpenTofu
* **upgrade:** run each release on a provider mirror that carries its own manifest

## [0.54.4](https://github.com/kombifyio/StackKits/compare/v0.54.3...v0.54.4) (2026-10-21)


### Fixed

* **advanced:** consume central capabilities and reuse CLI build
* **security:** Go 1.27.3, MCP app dependency bumps, reviewed OSV ignores, verified-only history scan

## [0.54.3](https://github.com/kombifyio/StackKits/compare/v0.54.2...v0.54.3) (2026-10-20)


### Added

* **hostpreflight:** run Local AI on Windows through WSL2 GPU paravirtualization


### Fixed

* **upgrade:** run release children on their verified OpenTofu and the installation's provider mirror

## [0.54.2](https://github.com/kombifyio/StackKits/compare/v0.54.1...v0.54.2) (2026-10-20)


### Fixed

* **release:** bound Terramate archive downloads

## [0.54.1](https://github.com/kombifyio/StackKits/compare/v0.54.0...v0.54.1) (2026-10-20)


### Fixed

* **hostpreflight:** read systemd socket continuation and vsock lines

## [0.54.0] (2026-10-20)

### Highlights

This release line removes a Coolify generation blocker and makes Dokploy deployment retries safer.

- **Generate Coolify with Basement's default target:** the node-owned Coolify installation recipe now renders for OpenTofu as well as Compose, retaining the existing bootstrap custody and routing.
- **Retain the actual Dokploy deployment identity:** the adapter keeps the returned compose ID, validates workload placement before updating it, and requires reconciliation before retrying or falling back when creation may already have succeeded.

Full native Coolify and Dokploy lifecycle, identity, routing, data recovery and current-pin acceptance remain pending. Dokploy status reflects the last recorded deployment state; completion of the latest queued deployment requires separate confirmation.



### Added

* add layout feasibility operation, resident-load policy and add-on placement check
* **advanced:** carry Home and federation bindings into change-set create/apply
* **ai:** add the LiteLLM model router as the AI API access module
* **ai:** add the Private AI model manager setup action
* **ai:** install the NVIDIA driver on Ubuntu guests and prove the GPU under CUDA load
* **ai:** name the private chat bundle My private Chat
* **ai:** Private AI bundles by user goal; ComfyUI without a GPU condition
* **ai:** rename the own-AI bundle to My local AI
* **backup:** recover explicitly selected Marketplace service data
* bind Mosquitto resource variants to native compute profiles
* bind observed complete Guacamole module demand
* **catalog:** enforce use-case prohibitions, safe defaults and allocated backup volumes
* **catalog:** group use-case capability modules into bundles
* **catalog:** memory and GPU fit per choice option; Private AI model size
* **cli:** preview kit selection footprints and capacity
* **cloud:** retain PocketID across resumable session route repair
* **identity:** device enrollment ceremony on a LAN listener
* **identity:** enroll household devices through step-ca with stackkit device enroll|list|revoke
* **identity:** per-app household access groups on the node
* **identity:** register the kombify account-link PKCE client on connected nodes
* **init:** declare an ntfy owner channel during stackkit init
* install explicit ntfy live notifications with native delivery check
* **mcp:** harden MCP, per-agent credentials with per-call write approval, host-execution ADR
* **mcp:** per-agent credentials and per-call approval for stdio attachments
* **media:** add receipted Jellyfin file import
* **media:** complete native Audiobookshelf owner and library setup
* **media:** complete native Navidrome owner setup
* **network:** bind measured native compute envelopes
* **network:** claim AdGuard Home backup/restore and declare the Network, Remote and ntfy data contracts
* **notifications:** owner notification intent and backup digest recipe
* **notify:** owner lifecycle events (apply-failed, drift-detected, upgrade-available, certificate-expiring)
* **overlay:** kit-owned WireGuard overlay contract, key custody and peer rendering for enrolled devices
* **ownernotify:** PagerDuty delivery adapter
* **paas:** restore Photos, Files and Vault through Coolify and Komodo (2ujh.3.7)
* read back restored volume content during live restore activation
* **release:** add the preview (Nightly) release channel
* **relocate:** drain before the final send, JSON results and receive --wait
* **relocate:** plan and check Coolify workload moves with a pinned coolify-mirror fork
* **relocate:** send and receive Coolify workloads with a Wallet-delivered transfer secret
* **remote:** bind measured Guacamole compute envelopes
* **resolvedplan:** hand the home-access overlay to the private-remote-access executor
* **resolvedplan:** re-issue Home backup target and federation link bindings for a successor spec
* **resolvedplan:** Standard Mode private remote access is realized by the kit-owned WireGuard overlay
* restart retained Coolify workload services
* restore signed Coolify application data
* **service:** transfer registered workload managers under shared custody
* show bound capacity guidance in native plan inspection
* **smart-home:** configure plan-bound Home Assistant MQTT
* **smart-home:** pin Home Assistant 2026.9.4 for the reviewed MCP adapter
* **train:** adopt the on-demand train lane (D5b)
* **train:** CLI preview receipt and the daily train occasion for StackKits (D5c)
* verify installed Network policy and reactivate declared configuration
* **verify:** add --notify owner delivery check (y5d6)
* **wave11:** agent mcp-config remote HTTP entry; delete demos/ carry


### Fixed

* **affected-tests:** run the renderer registry parity proof for renderer and catalog changes
* align canonical MQTT profile facts with shared delivery
* align legacy PaaS guidance with Marketplace ownership
* **architecture-v2:** register the Cloud standalone OpenTofu and Terramate hashes after #2195
* avoid replaying uncertain manager attachment
* **backup:** journal change-set backup custody move so recovery restores it
* **backup:** restore Files through retained Komodo custody
* **beads:** bridge writes to the Cloudflare store
* **bootstrap:** project portable Agent Home context readiness
* **bootstrap:** reuse host Git authentication for Agent Home
* **catalog:** apply the use-case standard to maturity, kit roles, data contracts and restore
* **catalog:** option-level realization; Private AI local inference installs
* **ci:** adopt the registered external consumer updater
* **ci:** carry the release preparation check in the required gate (train gate integrity A4)
* **ci:** run the public export check in the required gate when the export surface changes (train gate integrity A4)
* **compat:** bind current release lifecycle receipts
* **compat:** bind terminal Photos Debian receipt
* complete Marketplace service observation and control
* **cue:** evaluate OTLP transport, pi backends and provider owner guard under CUE 0.17
* **deps:** update internal products
* **deps:** update internal products
* **deps:** update internal products
* diagnose PocketID TinyAuth policy mismatches precisely
* diagnose rejected stored plans with source recovery guidance
* **docs:** drop the private backup doc path from the public architecture doc
* **feasibility:** an undeclared data budget is an advisory
* **hostcustody:** require the pinned authority signature on every delivery
* **hostdelivery:** each server reports a unique, stable node reference to the Wallet
* **identity:** a re-sent household invite re-issues the setup link of a pending member
* **identity:** configure Audiobookshelf Pocket ID sign-in
* **identity:** reconcile legacy TinyAuth PKCE without replacing custody
* **init:** refuse unusable shared Cloud identity cookie scope
* inspect signed Cloud session history with its attested source
* **installers:** preserve invoking owner journal custody across sudo
* **installers:** preserve sealed smoke inputs and real verify refusal
* keep normal workload controls after signed manager transfer
* **komodo:** select native Core and refresh its CA consumers
* layout feasibility review findings and unpinned add-on placement
* **lifecycle:** back up plans with stateless Remote/ntfy and init ntfy behind an admin route
* **marketplace:** repair retained Coolify service configuration
* **matrix:** align kit mode matrices with the product boundary
* migrate retained Cloud TinyAuth with verified data rollback
* **network:** back up the AdGuard Home configuration
* non-root install path and actionable RAM refusal
* **platform:** restore Coolify and Dokploy as Layer-2 PaaS platforms
* prepare attested sources from explicit development readers
* preserve MQTT offline delivery across compute allocations
* **productruntime:** align external consumer runtime contracts
* **public:** allow the affected-test planner to name the website lockfile
* **public:** export install-host-bootstrap.sh with the installers
* **public:** project runtime contracts module into the OSS export
* **public:** retain private backup classification and repair export publication
* **public:** rewrite the private scenario catalog reference in use_case.cue on export
* recover interrupted Coolify application restores
* **release:** verify semantic release notes instead of character count
* **remote:** size CPU demand from measured cold startup
* report actual Komodo manager before backup data effects
* **restore,cue:** name pre-service restore activation steps; CUE v0.17-safe edge verifier binding; Home pairing core
* **restore:** activate exactly the volumes the restore staged under its backup coverage
* **restore:** name the step of a failed restore activation
* **runtime:** align the external consumer contracts dependency
* **security:** validate stackkit_log_get run IDs and bind unpinned retired generations to the current pin
* **service:** deny Compose control of platform-owned workloads
* sign native Komodo workload manager custody
* **stackkits:** retain Dokploy identity and render Coolify bootstrap
* **status:** distinguish Komodo platform and Files recovery
* **status:** report a plan from an older compiler as stale instead of failing
* stop the legacy v1 bridge from defaulting to Coolify (ADR-0049)
* **train:** CLI preview receipt for every push to main, no path filter (D5c)
* **train:** one authority-sha on every release-please producer call (D5c)
* transfer retained Files to native Komodo Core
* **usecasecatalog:** stateless alternatives no longer claim backup restore
* withhold sizing from incomplete workload samples

## [0.53.19](https://github.com/kombifyio/StackKits/compare/v0.53.18...v0.53.19) (2026-10-20)


### Added

* **smart-home:** pin Home Assistant 2026.9.4 for the reviewed MCP adapter


### Fixed

* **hostdelivery:** each server reports a unique, stable node reference to the Wallet

## [0.53.18](https://github.com/kombifyio/StackKits/compare/v0.53.17...v0.53.18) (2026-10-20)


### Fixed

* **feasibility:** an undeclared data budget is an advisory

## [0.53.17](https://github.com/kombifyio/StackKits/compare/v0.53.16...v0.53.17) (2026-10-20)


### Added

* add layout feasibility operation, resident-load policy and add-on placement check


### Fixed

* layout feasibility review findings and unpinned add-on placement

## [0.53.16](https://github.com/kombifyio/StackKits/compare/v0.53.15...v0.53.16) (2026-10-19)


### Added

* **ai:** install the NVIDIA driver on Ubuntu guests and prove the GPU under CUDA load


### Fixed

* **runtime:** align the external consumer contracts dependency
* **security:** validate stackkit_log_get run IDs and bind unpinned retired generations to the current pin

## [0.53.15](https://github.com/kombifyio/StackKits/compare/v0.53.14...v0.53.15) (2026-10-19)


### Fixed

* **lifecycle:** back up plans with stateless Remote/ntfy and init ntfy behind an admin route

## [0.53.14](https://github.com/kombifyio/StackKits/compare/v0.53.13...v0.53.14) (2026-10-19)


### Added

* **identity:** device enrollment ceremony on a LAN listener
* **resolvedplan:** hand the home-access overlay to the private-remote-access executor
* **resolvedplan:** Standard Mode private remote access is realized by the kit-owned WireGuard overlay


### Fixed

* **deps:** update internal products
* **identity:** a re-sent household invite re-issues the setup link of a pending member
* **productruntime:** align external consumer runtime contracts

## [0.53.13](https://github.com/kombifyio/StackKits/compare/v0.53.12...v0.53.13) (2026-10-18)


### Added

* **backup:** recover explicitly selected Marketplace service data
* **identity:** enroll household devices through step-ca with stackkit device enroll|list|revoke
* **mcp:** per-agent credentials and per-call approval for stdio attachments
* **overlay:** kit-owned WireGuard overlay contract, key custody and peer rendering for enrolled devices


### Fixed

* **ci:** carry the release preparation check in the required gate (train gate integrity A4)
* **ci:** run the public export check in the required gate when the export surface changes (train gate integrity A4)
* **identity:** configure Audiobookshelf Pocket ID sign-in
* **train:** CLI preview receipt for every push to main, no path filter (D5c)
* **usecasecatalog:** stateless alternatives no longer claim backup restore

## [0.53.12](https://github.com/kombifyio/StackKits/compare/v0.53.11...v0.53.12) (2026-10-17)


### Fixed

* **docs:** drop the private backup doc path from the public architecture doc

## [0.53.11](https://github.com/kombifyio/StackKits/compare/v0.53.10...v0.53.11) (2026-10-17)


### Added

* **init:** declare an ntfy owner channel during stackkit init
* **network:** claim AdGuard Home backup/restore and declare the Network, Remote and ntfy data contracts
* **paas:** restore Photos, Files and Vault through Coolify and Komodo (2ujh.3.7)
* **train:** adopt the on-demand train lane (D5b)
* **train:** CLI preview receipt and the daily train occasion for StackKits (D5c)
* **verify:** add --notify owner delivery check (y5d6)


### Fixed

* **affected-tests:** run the renderer registry parity proof for renderer and catalog changes
* **architecture-v2:** register the Cloud standalone OpenTofu and Terramate hashes after #2195
* **compat:** bind current release lifecycle receipts
* **compat:** bind terminal Photos Debian receipt
* **cue:** evaluate OTLP transport, pi backends and provider owner guard under CUE 0.17
* **restore:** activate exactly the volumes the restore staged under its backup coverage
* **train:** one authority-sha on every release-please producer call (D5c)

## [0.53.10](https://github.com/kombifyio/StackKits/compare/v0.53.9...v0.53.10) (2026-10-17)


### Added

* **advanced:** carry Home and federation bindings into change-set create/apply
* **mcp:** harden MCP, per-agent credentials with per-call write approval, host-execution ADR
* **media:** add receipted Jellyfin file import
* **notifications:** owner notification intent and backup digest recipe
* **notify:** owner lifecycle events (apply-failed, drift-detected, upgrade-available, certificate-expiring)
* **ownernotify:** PagerDuty delivery adapter
* **resolvedplan:** re-issue Home backup target and federation link bindings for a successor spec
* **wave11:** agent mcp-config remote HTTP entry; delete demos/ carry


### Fixed

* **backup:** journal change-set backup custody move so recovery restores it
* **backup:** restore Files through retained Komodo custody
* prepare attested sources from explicit development readers
* **release:** verify semantic release notes instead of character count
* **restore,cue:** name pre-service restore activation steps; CUE v0.17-safe edge verifier binding; Home pairing core
* **restore:** name the step of a failed restore activation
* **status:** distinguish Komodo platform and Files recovery
* **status:** report a plan from an older compiler as stale instead of failing

## [0.53.9](https://github.com/kombifyio/StackKits/compare/v0.53.8...v0.53.9) (2026-10-16)


### Added

* **cli:** preview kit selection footprints and capacity
* **cloud:** retain PocketID across resumable session route repair
* **identity:** per-app household access groups on the node
* **identity:** register the kombify account-link PKCE client on connected nodes
* **media:** complete native Audiobookshelf owner and library setup
* **media:** complete native Navidrome owner setup
* **release:** add the preview (Nightly) release channel
* **relocate:** drain before the final send, JSON results and receive --wait
* **relocate:** plan and check Coolify workload moves with a pinned coolify-mirror fork
* **relocate:** send and receive Coolify workloads with a Wallet-delivered transfer secret
* restart retained Coolify workload services
* **smart-home:** configure plan-bound Home Assistant MQTT


### Fixed

* align legacy PaaS guidance with Marketplace ownership
* avoid replaying uncertain manager attachment
* **bootstrap:** project portable Agent Home context readiness
* **bootstrap:** reuse host Git authentication for Agent Home
* complete Marketplace service observation and control
* **deps:** update internal products
* diagnose rejected stored plans with source recovery guidance
* **identity:** reconcile legacy TinyAuth PKCE without replacing custody
* **init:** refuse unusable shared Cloud identity cookie scope
* inspect signed Cloud session history with its attested source
* **komodo:** select native Core and refresh its CA consumers
* **matrix:** align kit mode matrices with the product boundary
* migrate retained Cloud TinyAuth with verified data rollback
* **platform:** restore Coolify and Dokploy as Layer-2 PaaS platforms
* **public:** allow the affected-test planner to name the website lockfile
* **public:** export install-host-bootstrap.sh with the installers
* recover interrupted Coolify application restores
* **remote:** size CPU demand from measured cold startup
* sign native Komodo workload manager custody
* transfer retained Files to native Komodo Core

## [0.53.8](https://github.com/kombifyio/StackKits/compare/v0.53.7...v0.53.8) (2026-10-14)


### Added

* **catalog:** enforce use-case prohibitions, safe defaults and allocated backup volumes


### Fixed

* **network:** back up the AdGuard Home configuration
* **public:** rewrite the private scenario catalog reference in use_case.cue on export

## [0.53.7](https://github.com/kombifyio/StackKits/compare/v0.53.6...v0.53.7) (2026-10-14)


### Added

* **ai:** add the LiteLLM model router as the AI API access module
* **ai:** add the Private AI model manager setup action
* **ai:** name the private chat bundle My private Chat
* **ai:** Private AI bundles by user goal; ComfyUI without a GPU condition
* **ai:** rename the own-AI bundle to My local AI
* **catalog:** group use-case capability modules into bundles
* **catalog:** memory and GPU fit per choice option; Private AI model size
* **network:** bind measured native compute envelopes
* **remote:** bind measured Guacamole compute envelopes
* restore signed Coolify application data


### Fixed

* **catalog:** apply the use-case standard to maturity, kit roles, data contracts and restore
* **catalog:** option-level realization; Private AI local inference installs
* diagnose PocketID TinyAuth policy mismatches precisely
* **hostcustody:** require the pinned authority signature on every delivery
* **marketplace:** repair retained Coolify service configuration

## [0.53.6](https://github.com/kombifyio/StackKits/compare/v0.53.5...v0.53.6) (2026-10-13)


### Added

* read back restored volume content during live restore activation
* verify installed Network policy and reactivate declared configuration


### Fixed


## [0.53.5](https://github.com/kombifyio/StackKits/compare/v0.53.4...v0.53.5) (2026-10-13)


### Added

* install explicit ntfy live notifications with native delivery check


### Fixed

* **beads:** bridge writes to the Cloudflare store
* non-root install path and actionable RAM refusal
* report actual Komodo manager before backup data effects

## [0.53.4](https://github.com/kombifyio/StackKits/compare/v0.53.3...v0.53.4) (2026-10-13)


### Fixed

* **public:** project runtime contracts module into the OSS export

## [0.53.3](https://github.com/kombifyio/StackKits/compare/v0.53.2...v0.53.3) (2026-10-13)


### Added

* bind Mosquitto resource variants to native compute profiles
* bind observed complete Guacamole module demand
* **service:** transfer registered workload managers under shared custody
* show bound capacity guidance in native plan inspection


### Fixed

* align canonical MQTT profile facts with shared delivery
* **deps:** update internal products
* **installers:** preserve invoking owner journal custody across sudo
* keep normal workload controls after signed manager transfer
* preserve MQTT offline delivery across compute allocations
* **service:** deny Compose control of platform-owned workloads
* stop the legacy v1 bridge from defaulting to Coolify (ADR-0049)
* withhold sizing from incomplete workload samples

## [0.53.2](https://github.com/kombifyio/StackKits/compare/v0.53.1...v0.53.2) (2026-10-12)


### Fixed

* **installers:** preserve sealed smoke inputs and real verify refusal

## [0.53.1](https://github.com/kombifyio/StackKits/compare/v0.53.0...v0.53.1) (2026-10-12)


### Fixed

* **public:** retain private backup classification and repair export publication

## [0.53.0] (2026-10-12)

### Highlights

This release line improves standalone installation and data retention, adds a Files alternative and brings more application secrets into the node's own custody.

- **Keep data when removing applications:** ordinary removal retains application volumes. Intentional deletion is explicit; a busy volume keeps the workspace recoverable and reports the next action. Interrupted projects also discover retained volumes after their containers are gone.
- **Clearer installation and upgrade guidance:** interrupted installs resume, second-client trust and DNS guidance are clearer, and unsupported Cloud or Modern upgrades return a structured cause and supported route before changing the installation.
- **Choose OpenCloud for Files and add MQTT:** OpenCloud brings guarded bootstrap and file operations to the Files package. The MQTT add-on supports authenticated messaging and retains messages across restarts.
- **Node custody for application secrets and Marketplace data:** Wallet delivery and secret bindings keep values on the receiving node. Marketplace service controls and filesystem backup/restore retain the installation identity and custody.
- **Honest kit maturity:** manifests and the website derive maturity from Standard-mode cells and their recorded evidence. A managed Advanced receipt cannot promote a standalone kit.

App-specific identity and database integration, Office/WOPI, Home Assistant discovery, new-node recovery and broad lifecycle/compatibility acceptance remain pending. Filesystem restore does not establish application-consistent database recovery.



### Added

* **ai:** external OpenAI-compatible provider with a key from the kombify Wallet
* **ai:** pull the selected model packs into Ollama during Apply
* **beads:** cloud sessions get Beads access via OIDC workflow
* **beta:** unify capacity assessment and verify custodied owner setup
* **catalog:** official clients and vendor metadata for more applications
* **catalog:** official clients and vendor metadata per application
* **catalog:** Private AI inference location and model pack settings
* **ci:** add complete StackKits source suite
* **core:** no PaaS in the default core; Marketplace engine is Coolify (ADR-0049)
* **files:** add pinned OpenCloud native workload and guarded bootstrap
* generate Marketplace agent lifecycle surface
* **host-delivery:** Wallet items and SSH CA access on the node
* **network:** activate private-client DNS intent with AdGuard Home
* **photos:** Immich mobile OAuth redirect for the kombify Companion
* **remote:** add Guacamole runtime and owner setup surfaces
* remove native Marketplace with scoped data custody
* **smart-home:** kombify notify integration for Home Assistant


### Fixed

* **api:** align OpenAPI license with existing project terms
* **apply:** report owner progress and let a retried apply supersede a killed one
* **backup:** bind legacy snapshots to exact targets and operations
* **backup:** expose authenticated historical recovery points
* **bootstrap:** GitHub Actions is no longer a bootstrap gap
* **ci:** adopt scoped updater and repair publisher CUE traversal
* **ci:** align and execute the external Go consumer graph
* **cli:** keep Windows host capacity stable across working drives
* **cli:** preserve standalone diagnoses across CLI and MCP
* **delivery:** admit checkpoints from two-digit patch baselines
* **delivery:** adopt patch-19 release preparation authority
* **delivery:** await the exact publisher child before success
* **deps:** hold cuelang.org/go at v0.15.4 and follow the org Delivery ref
* **deps:** update dependency express to ^4.22.3
* **deps:** update module cuelang.org/go to v0.17.1
* derive kit maturity from receipt-backed Standard mode cells
* enroll standalone client DNS and browser CA trust
* **install:** resume standalone installers without losing intent
* **komodo:** observe canonical runtime state
* **mcp:** terminate delegated CLI processes on Linux timeout
* migrate legacy issuers and load Marketplace PHP trust
* **public-tls:** complete degraded when the managed origin certificate is missing
* **public:** project runtimeexecutor validation files from go-common v0.7.10
* **public:** project the new runtimeapply validation files
* **public:** release note for the neutral go-common contract and projected validation files
* **public:** retain the referenced standalone decision in the export
* recover interrupted restores through the verified original release
* **release:** adopt canonical prepared-version reservation
* **release:** adopt the paired prepared product facts producer
* **release:** bundle the Open Spec with StackKits archives
* **release:** export the archive markdown checker
* **release:** pair prepared publisher with admitted Delivery standards
* **release:** pair the preparation authority with the producer pin
* **release:** project prepared product facts through the canonical renderer
* **release:** publish consumer manifests before Techstack repin
* **release:** roll the line over to 0.53.0 because Delivery rejects PATCH 10
* **restore:** fence activation before application mutation
* **restore:** preserve native container ownership during activation
* retain data during standalone removal and diagnose unsupported upgrades
* retain verified public artifacts for offline recovery
* **runtime:** execute native Komodo workloads with node custody
* **security:** pin StackAction SSH host keys and the Techstack issuer, add bundle-drift and Standard Mode ledger gates


### Documentation

* **release:** complete standalone lifecycle and node custody line

## [0.52.11](https://github.com/kombifyio/StackKits/compare/v0.52.10...v0.52.11) (2026-10-11)


### Fixed

* **cli:** keep Windows host capacity stable across working drives
* **komodo:** observe canonical runtime state
* **release:** roll the line over to 0.53.0 because Delivery rejects PATCH 10

## [0.52.10](https://github.com/kombifyio/StackKits/compare/v0.52.9...v0.52.10) (2026-10-11)


### Fixed

* **public:** release note for the neutral go-common contract and projected validation files

## [0.52.9](https://github.com/kombifyio/StackKits/compare/v0.52.8...v0.52.9) (2026-10-11)


### Fixed

* **public:** project runtimeexecutor validation files from go-common v0.7.10

## [0.52.8](https://github.com/kombifyio/StackKits/compare/v0.52.7...v0.52.8) (2026-10-11)


### Fixed

* **public:** project the new runtimeapply validation files

## [0.52.7](https://github.com/kombifyio/StackKits/compare/v0.52.6...v0.52.7) (2026-10-11)


### Added

* **beta:** unify capacity assessment and verify custodied owner setup
* **catalog:** official clients and vendor metadata per application
* **catalog:** Private AI inference location and model pack settings
* **core:** no PaaS in the default core; Marketplace engine is Coolify (ADR-0049)
* **host-delivery:** Wallet items and SSH CA access on the node
* **photos:** Immich mobile OAuth redirect for the kombify Companion
* **smart-home:** kombify notify integration for Home Assistant


### Fixed

* **apply:** report owner progress and let a retried apply supersede a killed one
* **backup:** bind legacy snapshots to exact targets and operations
* **bootstrap:** GitHub Actions is no longer a bootstrap gap

## [0.52.6](https://github.com/kombifyio/StackKits/compare/v0.52.5...v0.52.6) (2026-10-09)


### Fixed

* **api:** align OpenAPI license with existing project terms
* **mcp:** terminate delegated CLI processes on Linux timeout
* recover interrupted restores through the verified original release
* retain verified public artifacts for offline recovery

## [0.52.5](https://github.com/kombifyio/StackKits/compare/v0.52.4...v0.52.5) (2026-10-09)


### Fixed

* **backup:** expose authenticated historical recovery points
* **release:** publish consumer manifests before Techstack repin
* **restore:** fence activation before application mutation
* **restore:** preserve native container ownership during activation
* **security:** pin StackAction SSH host keys and the Techstack issuer, add bundle-drift and Standard Mode ledger gates

## [0.52.4](https://github.com/kombifyio/StackKits/compare/v0.52.3...v0.52.4) (2026-10-07)


### Fixed

* **ci:** align and execute the external Go consumer graph
* **release:** export the archive markdown checker

## [0.52.3](https://github.com/kombifyio/StackKits/compare/v0.52.2...v0.52.3) (2026-10-07)


### Added

* **ci:** add complete StackKits source suite


### Fixed

* **release:** bundle the Open Spec with StackKits archives

## [0.52.2](https://github.com/kombifyio/StackKits/compare/v0.52.1...v0.52.2) (2026-10-07)


### Fixed

* **deps:** hold cuelang.org/go at v0.15.4 and follow the org Delivery ref

## [0.52.1](https://github.com/kombifyio/StackKits/compare/v0.52.0...v0.52.1) (2026-10-07)


### Fixed

* **ci:** adopt scoped updater and repair publisher CUE traversal
* **delivery:** admit checkpoints from two-digit patch baselines
* **delivery:** adopt patch-19 release preparation authority
* **delivery:** await the exact publisher child before success
* **deps:** update dependency express to ^4.22.3
* **deps:** update module cuelang.org/go to v0.17.1
* **public-tls:** complete degraded when the managed origin certificate is missing
* **release:** pair the preparation authority with the producer pin

## [0.52.0] (2026-10-05)

### Highlights

This release line lets you choose the game platform for your friends-and-family servers and keeps the Home Assistant agent connector in your node's own custody.

- **Choose your game platform:** new Game installations use Calagopus, a stable panel whose owner key can only read, power, use the console and edit files of your game servers. Pelican and Pterodactyl stay available as alternatives, and an existing installation keeps the platform it already runs.
- **Same game commands on every platform:** `stackkit setup game` creates curated Minecraft Java, Paper and Bedrock, Terraria and Valheim servers with secure defaults, and `stackkit game list`, `power` and `allow` plus the backup hold that saves worlds work the same on Calagopus, Pelican and Pterodactyl.
- **Home Assistant connector stays on your node:** the agent connector credential for Home Assistant is issued, reused after restarts and revoked through `stackkit setup`, and is kept only in encrypted local custody.

Pelican is upstream beta software. Isolated restore of game worlds has not been exercised end to end yet.



### Added

* **backup:** sealed host delivery of the offsite backup target
* **content-bridge:** node bridge with Immich summary (S2)
* **game:** Calagopus default with Pelican and Pterodactyl alternatives (ADR-0048)
* **home-assistant:** expose node-custodied connector lifecycle
* **home-assistant:** retain node-owned connector credential lifecycle
* **modern:** Cloud edge listener serving the signed bridge publication route table (N5f)
* **network:** home network move re-binds a carried server
* **stackkit:** prepare attested historical source cache
* **tls:** Origin CA certificates for managed kombify.me origins in Advanced mode (ADR-0047)


### Fixed

* **advanced:** move backup target custody to the checkpoint's authority on coordinated rollback
* **advanced:** re-issue the node's backup target binding for a change-set candidate
* **apply:** retain the applied runtime request of an Apply recovered through fresh evidence
* **backup:** initialize the offsite Kopia repository on a fresh bucket
* **ci:** give the deployment-standards full mode a local E2E gate
* **delivery:** repin Delivery v2 and its runtime to the PAT rate-limit fix
* **deps:** raise devalue to 5.9.4 in every npm lockfile (CVE-2026-92708)
* **deps:** update internal products
* **installer-smoke:** run the full-installer smokes for real
* **installer:** default Basement installs to lab.home, not the bare home suffix
* **modern:** select the declared compute profile when authoring Modern specs
* **public:** export the network move guide linked from the CLI reference
* **rollback:** plan and restore the host pre-step root, reopen a rollback stranded at rollback-started
* **security:** verify TLS for the edge probe and the Stalwart loopback instead of skipping it
* **terramatehost:** judge only enforced host controls in the host pre-step
* **window:** green the Full Go tests of w-2026-10-04-oca-proof
* **window:** let the release train read the release PR's checks


### Reverted

* **window:** restore release-commit workflows so v0.51.9 can be reserved

## [0.51.9](https://github.com/kombifyio/StackKits/compare/v0.51.8...v0.51.9) (2026-10-04)


### Fixed

* **ci:** give the deployment-standards full mode a local E2E gate
* **deps:** raise devalue to 5.9.4 in every npm lockfile (CVE-2026-92708)
* **installer-smoke:** run the full-installer smokes for real
* **installer:** default Basement installs to lab.home, not the bare home suffix
* **modern:** select the declared compute profile when authoring Modern specs
* **security:** verify TLS for the edge probe and the Stalwart loopback instead of skipping it
* **window:** green the Full Go tests of w-2026-10-04-oca-proof

## [0.51.8](https://github.com/kombifyio/StackKits/compare/v0.51.7...v0.51.8) (2026-10-04)


### Fixed

* **public:** export the network move guide linked from the CLI reference

## [0.51.7](https://github.com/kombifyio/StackKits/compare/v0.51.6...v0.51.7) (2026-10-04)


### Added

* **network:** home network move re-binds a carried server
* **tls:** Origin CA certificates for managed kombify.me origins in Advanced mode (ADR-0047)


### Fixed

* **delivery:** repin Delivery v2 and its runtime to the PAT rate-limit fix

## [0.51.6](https://github.com/kombifyio/StackKits/compare/v0.51.5...v0.51.6) (2026-10-04)


### Added

* **content-bridge:** node bridge with Immich summary (S2)

## [0.51.5](https://github.com/kombifyio/StackKits/compare/v0.51.4...v0.51.5) (2026-10-04)


### Added

* **stackkit:** prepare attested historical source cache

## [0.51.4](https://github.com/kombifyio/StackKits/compare/v0.51.3...v0.51.4) (2026-10-04)


### Fixed

* **advanced:** move backup target custody to the checkpoint's authority on coordinated rollback
* **apply:** retain the applied runtime request of an Apply recovered through fresh evidence
* **deps:** update internal products

## [0.51.3](https://github.com/kombifyio/StackKits/compare/v0.51.2...v0.51.3) (2026-10-04)


### Added

* **modern:** Cloud edge listener serving the signed bridge publication route table (N5f)


### Fixed

* **advanced:** re-issue the node's backup target binding for a change-set candidate
* **rollback:** plan and restore the host pre-step root, reopen a rollback stranded at rollback-started
* **terramatehost:** judge only enforced host controls in the host pre-step

## [0.51.2](https://github.com/kombifyio/StackKits/compare/v0.51.1...v0.51.2) (2026-10-03)


### Fixed

* **backup:** initialize the offsite Kopia repository on a fresh bucket

## [0.51.1](https://github.com/kombifyio/StackKits/compare/v0.51.0...v0.51.1) (2026-10-03)


### Added

* **backup:** sealed host delivery of the offsite backup target

## [0.51.0] (2026-10-03)

### Highlights

This release line runs more applications natively on OpenTofu, keeps their secrets out of environment variables and data volumes, and lets you add a use case to an installation you already run.

- **More applications run natively on OpenTofu:** Paperless, Mosquitto, Stalwart, zigbee2mqtt, SearXNG, Roundcube, Euro-Office, Cloudreve, Navidrome, Audiobookshelf, ESPHome, Emby, Tika and Docling can now be applied without the Compose wrapper. Each one is opt-in and backed by a parity receipt; Compose stays the default execution.
- **Secrets stay out of environments and data volumes:** native roots receive secrets as files (value, pgpass, dotenv or config file), and images that only read the environment start through a governed entrypoint. The zigbee2mqtt MQTT password and the Pterodactyl app key no longer land in a data volume.
- **Add a use case to an existing installation:** `stackkit use-cases add <use case>`, for example `mail`, now adds the use case to the installation you already run. Existing workloads, module choices, routes, storage and custody stay as they are, and the same operation is available through the StackKits MCP server.

Native execution remains an opt-in per application. Modern Homelab gained groundwork for Techstack-managed two-site operation; Modern Advanced is not supported yet.



### Added

* **cli:** add use cases to existing standalone installations
* **compat:** Modern two-site target cell and lane receipt importer (N6, StackKits side)
* **federationbinding:** public producer for the external Federation link binding
* **modern:** bridge publication owner with signed default-closed route table (N5b)
* **modern:** converge and drift require roots of node-local Modern owners (N5d)
* **modern:** federation control agent owner (N5c)
* **opentofu:** admit Mosquitto to native execution; fix broker restart
* **opentofu:** admit seven wave 1 modules without secrets to native execution
* **opentofu:** admit Stalwart to native execution; record zigbee2mqtt as fail-closed
* **opentofu:** admit zigbee2mqtt, SearXNG, Roundcube and Euro-Office to native execution
* **opentofu:** fixed-path secret readers for native roots (pgpass, value, dotenv, config file)
* **opentofu:** governed entrypoint shim for images that read secrets only from the environment
* **opentofu:** native renderer translates LAN listener ports and device nodes
* **opentofu:** S2.1 native renderer on the typed workload model; Paperless opt-in
* **opentofu:** S2.2 governed NAME_FILE secret delivery and per-image secret inventory
* **opentofu:** S2.3 forget-safe destroy and Advanced rollback/reconcile of native roots
* **opentofu:** Stage 2 pilot — Vaultwarden as native Docker-provider resources (opt-in)
* **secrets:** governed entrypoints of Hermes, Paperclip and Pterodactyl read custody files
* **terramate:** O1 host pre-step stack for Advanced Mode
* **workloads:** governed commands read their credential from a custody file


### Fixed

* **advanced:** bound change-set target and rollback by the command deadline
* **backup:** observe backup status without owning the output transaction
* **cli:** evaluate the embedded Architecture v2 authority once per process, at a fraction of the memory
* **compose:** keep the zigbee2mqtt MQTT password out of the data volume
* **dev:** retain coverage for mixed production and test edits
* **dev:** retire nonexistent focused-test bindings
* **dev:** run add-on catalog behavior tests when their owner changes
* **evidence:** Stage 1 compliance, citations, tests and docs (Phase B-I)
* **images:** resume only identical canonical intent after image admission
* **inventory:** publish canonical application service controls
* **modern-homelab:** bind the initial target to the default target; record unprofiled Modern runtimes (N3)
* **modern:** block Apply readiness without an execution channel; adopt into the generate Inventory (N2)
* **nativehost:** report an edited standalone Compose file as typed drift
* **paperless:** Pocket ID sign-in works; close native parity criteria 8-10
* **renderer:** pin the Immich database health-check start interval
* **runtime:** apply Cloud offsite-object-backup through the nested dispatchers
* **runtime:** await pending service health during Verify
* **storage:** reject unsupported NFS intent during validation
* **terramate:** require edge and federation contract roots in Advanced convergence
* **test-planner:** cover explicit initialization names

## [0.50.9](https://github.com/kombifyio/StackKits/compare/v0.50.8...v0.50.9) (2026-10-03)


### Added

* **compat:** Modern two-site target cell and lane receipt importer (N6, StackKits side)

## [0.50.8](https://github.com/kombifyio/StackKits/compare/v0.50.7...v0.50.8) (2026-10-03)


### Added

* **secrets:** governed entrypoints of Hermes, Paperclip and Pterodactyl read custody files


### Fixed

* **runtime:** await pending service health during Verify
* **storage:** reject unsupported NFS intent during validation

## [0.50.7](https://github.com/kombifyio/StackKits/compare/v0.50.6...v0.50.7) (2026-10-03)


### Added

* **opentofu:** admit seven wave 1 modules without secrets to native execution


### Fixed

* **compose:** keep the zigbee2mqtt MQTT password out of the data volume
* **renderer:** pin the Immich database health-check start interval

## [0.50.6](https://github.com/kombifyio/StackKits/compare/v0.50.5...v0.50.6) (2026-10-03)


### Added

* **opentofu:** admit Mosquitto to native execution; fix broker restart
* **opentofu:** admit Stalwart to native execution; record zigbee2mqtt as fail-closed
* **opentofu:** admit zigbee2mqtt, SearXNG, Roundcube and Euro-Office to native execution
* **opentofu:** fixed-path secret readers for native roots (pgpass, value, dotenv, config file)
* **opentofu:** native renderer translates LAN listener ports and device nodes


### Fixed

* **inventory:** publish canonical application service controls
* **modern-homelab:** bind the initial target to the default target; record unprofiled Modern runtimes (N3)
* **modern:** block Apply readiness without an execution channel; adopt into the generate Inventory (N2)
* **paperless:** Pocket ID sign-in works; close native parity criteria 8-10

## [0.50.5](https://github.com/kombifyio/StackKits/compare/v0.50.4...v0.50.5) (2026-10-02)


### Added

* **opentofu:** governed entrypoint shim for images that read secrets only from the environment
* **opentofu:** S2.1 native renderer on the typed workload model; Paperless opt-in
* **workloads:** governed commands read their credential from a custody file


### Fixed

* **terramate:** require edge and federation contract roots in Advanced convergence

## [0.50.4](https://github.com/kombifyio/StackKits/compare/v0.50.3...v0.50.4) (2026-10-02)


### Added

* **opentofu:** S2.2 governed NAME_FILE secret delivery and per-image secret inventory
* **opentofu:** S2.3 forget-safe destroy and Advanced rollback/reconcile of native roots
* **terramate:** O1 host pre-step stack for Advanced Mode


### Fixed

* **nativehost:** report an edited standalone Compose file as typed drift

## [0.50.3](https://github.com/kombifyio/StackKits/compare/v0.50.2...v0.50.3) (2026-10-02)


### Added

* **opentofu:** Stage 2 pilot — Vaultwarden as native Docker-provider resources (opt-in)


### Fixed

* **backup:** observe backup status without owning the output transaction

## [0.50.2](https://github.com/kombifyio/StackKits/compare/v0.50.1...v0.50.2) (2026-10-01)


### Fixed

* **cli:** evaluate the embedded Architecture v2 authority once per process, at a fraction of the memory

## [0.50.1](https://github.com/kombifyio/StackKits/compare/v0.50.0...v0.50.1) (2026-10-01)


### Fixed

* **advanced:** bound change-set target and rollback by the command deadline
* **evidence:** Stage 1 compliance, citations, tests and docs (Phase B-I)
* **images:** resume only identical canonical intent after image admission

## [0.50.0] (2026-10-01)

### Highlights

This release prepares StackKits for neutral golden images and brings together the maintenance improvements from the 0.49 release line.

- **Prepare before registration:** `stackkit image plan`, `prepare` and `verify` cache the exact published toolchain and immutable core container images without creating an Owner or starting applications.
- **Individual identity on first boot:** `stackkit init --preinstalled-manifest` verifies the cache before establishing new Owner keys, runtime custody and workload secrets for each installation.
- **Ubuntu 26.04 by default:** the image profiles retain Ubuntu 24.04 compatibility and include the packaged OpenTofu provider mirror and Terramate for managed deployments.
- **Consistent public catalogs:** website and public-release projection verify the new image-profile document alongside the existing authority bundle.

The initial profiles cover Cloud and Basement core installations. Techstack remains responsible for VM construction, OS identity cleanup, per-clone Guard enrollment and provider image publication. Provider clone qualification is still pending; the cache does not promise an offline installation.



### Added

* **applications:** adopt existing Home Assistant without replacing native state
* **host:** host security verify and repair, enforced home baseline and hardened OTel collector
* **images:** prepare neutral caches for per-instance initialization
* **monitoring:** bind the managed collector to the loopback Guard sink
* **profiles:** bind Immich Lite and low measurements; enforce the provenance gate (C1)
* **stackkits:** default new Ubuntu targets to 26.04 LTS


### Fixed

* **backup:** reject mismatched configured S3 targets
* **backup:** report failed saved runs through status
* **ci:** resolve the Go toolchain from go.mod instead of a stale pin
* **container:** stamp release identity in both binaries
* **deps:** update internal products
* **guard:** verify canonical Guard during managed preparation
* **installer:** explain standalone removal scope and approval
* **release:** verify neutral image profiles in public projection

## [0.49.9](https://github.com/kombifyio/StackKits/compare/v0.49.8...v0.49.9) (2026-10-01)


### Added

* **images:** prepare neutral caches for per-instance initialization

## [0.49.8](https://github.com/kombifyio/StackKits/compare/v0.49.7...v0.49.8) (2026-10-01)


### Added

* **applications:** adopt existing Home Assistant without replacing native state

## [0.49.7](https://github.com/kombifyio/StackKits/compare/v0.49.6...v0.49.7) (2026-10-01)


### Added

* **stackkits:** default new Ubuntu targets to 26.04 LTS

## [0.49.6](https://github.com/kombifyio/StackKits/compare/v0.49.5...v0.49.6) (2026-10-01)


### Added

* **monitoring:** bind the managed collector to the loopback Guard sink


### Fixed

* **guard:** verify canonical Guard during managed preparation

## [0.49.5](https://github.com/kombifyio/StackKits/compare/v0.49.4...v0.49.5) (2026-09-30)


### Added

* **host:** host security verify and repair, enforced home baseline and hardened OTel collector
* **profiles:** bind Immich Lite and low measurements; enforce the provenance gate (C1)


### Fixed

* **ci:** resolve the Go toolchain from go.mod instead of a stale pin
* **deps:** update internal products

## [0.49.4](https://github.com/kombifyio/StackKits/compare/v0.49.3...v0.49.4) (2026-09-30)


### Fixed

* **backup:** reject mismatched configured S3 targets

## [0.49.3](https://github.com/kombifyio/StackKits/compare/v0.49.2...v0.49.3) (2026-09-30)


### Fixed

* **backup:** report failed saved runs through status

## [0.49.2](https://github.com/kombifyio/StackKits/compare/v0.49.1...v0.49.2) (2026-09-30)


### Fixed

* **container:** stamp release identity in both binaries

## [0.49.1](https://github.com/kombifyio/StackKits/compare/v0.49.0...v0.49.1) (2026-09-30)


### Fixed

* **installer:** explain standalone removal scope and approval

## [0.49.0] (2026-09-30)

### Highlights

This release brings together the maintenance, recovery and application reliability improvements made throughout the 0.48 release line.

- **Safer maintenance and automation:** host update plans report an already running update before package operations. Machine-readable removal now requires explicit approval and returns a structured refusal when approval is missing.
- **Clearer recovery:** Apply evidence remains verifiable on Windows and long-lived installations, and guarded initialization retries report the current StackSpec hash. Completed restore activation also cleans up its staging directory.
- **Earlier configuration feedback:** Cloud Kit rejects local-only domains, and Media checks the owner-managed library before changing runtime state.
- **More reliable Private AI:** fixes cover default-model startup, sandbox service discovery, OpenHands configuration and backups when the optional AI connector is disabled.

For removal automation, review the selected workload and data-retention options before supplying `--auto-approve` together with `--json` or `--terminal-evidence-json`.



### Added

* **ai:** agent-control-plane module installs Paperclip with PostgreSQL under gVisor
* **ai:** governed companion secret delivers the SpeechKit token to the chat module
* **api:** generate the agent-native API surface and stackkit api commands from the OpenAPI contract
* **catalog:** project declared module footprints for Techstack sizing (C0c)
* **compat:** resource evidence pipeline and C1 provenance gate (C1)
* **profiles:** bind measured resources for supported application profiles (C1)
* **profiles:** resource provenance on module compute profiles (C0a)
* **state-console:** six-locale State Console


### Fixed

* **ai:** gVisor components resolve their services and Hermes applies
* **ai:** Ollama fits the default agent model and OpenHands gets its seed
* **ai:** Private AI backups without the connector and logs for v2 Apply
* **backup,install:** clean activated restore staging and refresh root kits
* **ci:** check and update MCP authoring dependencies
* **ci:** derive public Go toolchains from release source
* **ci:** derive release Go toolchain from admitted source
* **cli:** preserve verifiable Apply evidence on Windows and long-lived installs
* **cli:** show current spec hash for guarded init retry
* **delivery:** activate authenticated installer phase ordering
* **delivery:** retire prepared-push publication workaround
* **deps:** update internal products
* **deps:** update internal products
* **dev:** derive architecture-v2 helper cache inputs from go list
* **host:** refuse update planning while an update runs
* **init:** reject explicit local Cloud Kit domains
* **media:** preflight owner library before workload mutation
* **release:** derive docs toolchain from immutable source
* **release:** reuse verified live website deployments
* **release:** verify installers after public publication
* **remove:** require explicit approval for machine output
* **runtime:** register Immich Lite selected-PaaS runtime owner
* **verify:** observe every applied standalone Compose workload

## [0.48.9](https://github.com/kombifyio/StackKits/compare/v0.48.8...v0.48.9) (2026-09-30)


### Fixed

* **delivery:** retire prepared-push publication workaround
* **host:** refuse update planning while an update runs

## [0.48.8](https://github.com/kombifyio/StackKits/compare/v0.48.7...v0.48.8) (2026-09-30)


### Fixed

* **ci:** check and update MCP authoring dependencies

## [0.48.7](https://github.com/kombifyio/StackKits/compare/v0.48.6...v0.48.7) (2026-09-30)


### Fixed

* **media:** preflight owner library before workload mutation

## [0.48.6](https://github.com/kombifyio/StackKits/compare/v0.48.5...v0.48.6) (2026-09-30)


### Fixed

* **ci:** derive public Go toolchains from release source

## [0.48.5](https://github.com/kombifyio/StackKits/compare/v0.48.4...v0.48.5) (2026-09-29)


### Fixed

* **delivery:** activate authenticated installer phase ordering
* **release:** derive docs toolchain from immutable source
* **release:** verify installers after public publication

## [0.48.4](https://github.com/kombifyio/StackKits/compare/v0.48.3...v0.48.4) (2026-09-29)


### Fixed

* **ci:** derive release Go toolchain from admitted source
* **cli:** preserve verifiable Apply evidence on Windows and long-lived installs
* **cli:** show current spec hash for guarded init retry
* **release:** reuse verified live website deployments

## [0.48.3](https://github.com/kombifyio/StackKits/compare/v0.48.2...v0.48.3) (2026-09-29)


### Added

* **api:** generate the agent-native API surface and stackkit api commands from the OpenAPI contract


### Fixed

* **deps:** update internal products
* **deps:** update internal products
* **init:** reject explicit local Cloud Kit domains

## [0.48.2](https://github.com/kombifyio/StackKits/compare/v0.48.1...v0.48.2) (2026-09-29)


### Added

* **profiles:** bind measured resources for supported application profiles (C1)


### Fixed

* **runtime:** register Immich Lite selected-PaaS runtime owner

## [0.48.1](https://github.com/kombifyio/StackKits/compare/v0.48.0...v0.48.1) (2026-09-29)


### Added

* **ai:** agent-control-plane module installs Paperclip with PostgreSQL under gVisor
* **ai:** governed companion secret delivers the SpeechKit token to the chat module
* **catalog:** project declared module footprints for Techstack sizing (C0c)
* **compat:** resource evidence pipeline and C1 provenance gate (C1)
* **profiles:** resource provenance on module compute profiles (C0a)
* **state-console:** six-locale State Console


### Fixed

* **ai:** gVisor components resolve their services and Hermes applies
* **ai:** Ollama fits the default agent model and OpenHands gets its seed
* **ai:** Private AI backups without the connector and logs for v2 Apply
* **backup,install:** clean activated restore staging and refresh root kits
* **dev:** derive architecture-v2 helper cache inputs from go list
* **verify:** observe every applied standalone Compose workload

## [0.48.0] (2026-09-28)



### Highlights

* **Private AI grows into a full local AI lab:** pick Open WebUI or AnythingLLM as the chat, add web search, document parsing, a Hermes assistant, an OpenHands agent harness under gVisor and ComfyUI for images and video, on the CPU or on NVIDIA and AMD GPUs.
* **Use your homelab model from kombify AI:** an optional connector next to Ollama links it to your kombify AI as your own model endpoint. It dials out, so no inbound port opens, Ollama stays unpublished and requests on it do not count against your Cloud AI allowance.
* **Sign-in and identity for more apps:** Paperless-ngx, Media and Smart Home sign in through Pocket ID, Files provisions household accounts, and existing Basement domains migrate with signed recovery.
* **Safer state and lifecycle:** OpenTofu state and plans are encrypted with owner custody, retried Apply recovers interrupted runs, and upgrades bind to the verified source inventory.

### Added

* **ai:** agent-harness module installs OpenHands under gVisor
* **ai:** AnythingLLM as chat alternative; Ollama, Open WebUI, ComfyUI are the core
* **ai:** AnythingLLM installs as the chat alternative of the ai workload
* **ai:** assistant module installs Hermes Agent with a pinned policy
* **ai:** capability-module contract for Private AI
* **ai:** ComfyUI runs on the CPU without an accelerator profile
* **ai:** GPU enablement for Private AI (NVIDIA CDI, AMD ROCm)
* **ai:** image-video module installs ComfyUI on an NVIDIA GPU
* **ai:** optional kombify AI connector next to the Private AI Ollama
* **ai:** speech module wires kombify SpeechKit with local providers, kept recorded
* **ai:** web-search and document-parsing modules install and wire into Open WebUI
* **backup:** verify signed managed restore-drill renewals
* **identity:** apps reach Pocket ID server-side; Paperless-ngx signs in with OIDC
* **identity:** automate Media and Smart Home OIDC bootstrap
* **identity:** migrate existing Basement domains with signed recovery
* **identity:** provision Files household accounts through admitted adapters
* **network:** Basement default domain lab.home; refuse a domain that is its own public suffix
* **opentofu:** encrypt state and plans with owner custody
* **photos:** Immich add-ons install with Immich-issued API keys; fix route ordering with 3+ routes
* **smart-home:** owner-chosen LAN listeners and device passthrough; Mosquitto and Zigbee2MQTT install
* **tofu:** package pinned Komodo provider offline


### Fixed

* **access:** bind generated app ACLs to their Core owner
* **ai:** ComfyUI stops on SIGINT and AnythingLLM runs under init so quiescence no longer waits for SIGKILL
* **backup:** accept Apache's graceful stop signal in snapshot quiescence
* **backup:** carry the configuration forward on apply and name the remedy when it binds an earlier Apply
* **backup:** make Private AI backup, export and service control work
* **bootstrap:** enforce application identity and preserve checkpoint custody
* **compat:** import activated restore qualification
* **files:** accept automatic owner custody for household provisioning
* **files:** preserve successful household setup
* **identity:** activation links use the PocketID one-time code route
* **identity:** hold one lock across domain migration
* **identity:** resolve Cloud custody for owner step-up
* **identity:** route Cloud issuer discovery over the core network
* **identity:** upgrade PocketID while preserving existing custody
* **init:** honor the declared Basement OpenTofu default
* **installer:** resume an interrupted Cloud install from any directory
* **lifecycle:** a retried Apply recovers a recovery-required Apply
* **media:** accept omitted nullable SSO port
* **media:** compare Jellyfin account links as UUIDs
* **migration:** quiesce authenticated source runtime before domain bridge
* **opentofu:** bind offline providers and Day 2 state custody
* **opentofu:** verify encrypted runtime state
* **owner:** reissue a fresh owner activation link and retire the previous one
* **release:** compare archive legal files with public source root
* **release:** ship MPL notices with bundled tools
* **restore:** complete bootstrap while preserving restored identity
* **runtime:** verify public TLS after workload routes exist
* **service:** a new plan supersedes running-only service desired state
* **setup:** admit and record setup for ComfyUI model presets and Immich add-ons
* **setup:** preserve successful Files bootstrap
* **smart-home:** retain PKCE with pinned OIDC schema
* **tofu:** select provider locks per root declaration
* **upgrade:** bind attested source to sealed Plan inventory
* **upgrade:** preserve legacy source inventory compatibility
* **upgrade:** target and rollback generate resolve the verified Inventory
* **vault:** restore mandatory SMTP email verification
* **verify:** probe a route's declared HTTP health-gate path
* **webmcp:** page complete catalog discovery within output budget
* **webmcp:** project GPU accelerator profiles; remove committed generator staging dir
* **website:** keep nav dropdowns open on touch and tablet

## [0.47.9](https://github.com/kombifyio/StackKits/compare/v0.47.8...v0.47.9) (2026-09-27)


### Fixed

* **setup:** admit and record setup for ComfyUI model presets and Immich add-ons
* **upgrade:** bind attested source to sealed Plan inventory

## [0.47.8](https://github.com/kombifyio/StackKits/compare/v0.47.7...v0.47.8) (2026-09-27)


### Added

* **ai:** ComfyUI runs on the CPU without an accelerator profile
* **tofu:** package pinned Komodo provider offline


### Fixed

* **upgrade:** preserve legacy source inventory compatibility

## [0.47.7](https://github.com/kombifyio/StackKits/compare/v0.47.6...v0.47.7) (2026-09-27)


### Added

* **ai:** AnythingLLM as chat alternative; Ollama, Open WebUI, ComfyUI are the core


### Fixed

* **release:** compare archive legal files with public source root

## [0.47.6](https://github.com/kombifyio/StackKits/compare/v0.47.5...v0.47.6) (2026-09-27)


### Fixed


## [0.47.5](https://github.com/kombifyio/StackKits/compare/v0.47.4...v0.47.5) (2026-09-27)


### Added

* **ai:** capability-module contract for Private AI
* **ai:** GPU enablement for Private AI (NVIDIA CDI, AMD ROCm)
* **ai:** image-video module installs ComfyUI on an NVIDIA GPU
* **ai:** web-search and document-parsing modules install and wire into Open WebUI
* **backup:** verify signed managed restore-drill renewals
* **identity:** automate Media and Smart Home OIDC bootstrap
* **identity:** migrate existing Basement domains with signed recovery
* **identity:** provision Files household accounts through admitted adapters
* **network:** Basement default domain lab.home; refuse a domain that is its own public suffix
* **opentofu:** encrypt state and plans with owner custody


### Fixed

* **access:** bind generated app ACLs to their Core owner
* **backup:** make Private AI backup, export and service control work
* **bootstrap:** enforce application identity and preserve checkpoint custody
* **compat:** import activated restore qualification
* **files:** accept automatic owner custody for household provisioning
* **files:** preserve successful household setup
* **identity:** hold one lock across domain migration
* **identity:** route Cloud issuer discovery over the core network
* **identity:** upgrade PocketID while preserving existing custody
* **init:** honor the declared Basement OpenTofu default
* **installer:** resume an interrupted Cloud install from any directory
* **lifecycle:** a retried Apply recovers a recovery-required Apply
* **media:** accept omitted nullable SSO port
* **media:** compare Jellyfin account links as UUIDs
* **migration:** quiesce authenticated source runtime before domain bridge
* **opentofu:** bind offline providers and Day 2 state custody
* **opentofu:** verify encrypted runtime state
* **owner:** reissue a fresh owner activation link and retire the previous one
* **release:** ship MPL notices with bundled tools
* **restore:** complete bootstrap while preserving restored identity
* **runtime:** verify public TLS after workload routes exist
* **service:** a new plan supersedes running-only service desired state
* **setup:** preserve successful Files bootstrap
* **smart-home:** retain PKCE with pinned OIDC schema
* **tofu:** select provider locks per root declaration
* **upgrade:** target and rollback generate resolve the verified Inventory
* **vault:** restore mandatory SMTP email verification
* **verify:** probe a route's declared HTTP health-gate path
* **webmcp:** project GPU accelerator profiles; remove committed generator staging dir

## [0.47.4](https://github.com/kombifyio/StackKits/compare/v0.47.3...v0.47.4) (2026-09-26)


### Fixed

* **webmcp:** page complete catalog discovery within output budget

## [0.47.3](https://github.com/kombifyio/StackKits/compare/v0.47.2...v0.47.3) (2026-09-26)


### Added

* **identity:** apps reach Pocket ID server-side; Paperless-ngx signs in with OIDC


### Fixed

* **identity:** activation links use the PocketID one-time code route
* **identity:** resolve Cloud custody for owner step-up

## [0.47.2](https://github.com/kombifyio/StackKits/compare/v0.47.1...v0.47.2) (2026-09-26)


### Fixed

* **backup:** accept Apache's graceful stop signal in snapshot quiescence

## [0.47.1](https://github.com/kombifyio/StackKits/compare/v0.47.0...v0.47.1) (2026-09-26)


### Added

* **photos:** Immich add-ons install with Immich-issued API keys; fix route ordering with 3+ routes
* **smart-home:** owner-chosen LAN listeners and device passthrough; Mosquitto and Zigbee2MQTT install


### Fixed

* **website:** keep nav dropdowns open on touch and tablet

## [0.47.0] (2026-09-26)

### Highlights

* **More apps to choose per use case:** Nextcloud for files, Forgejo for private Git, Emby for media and Passbolt for passwords now install as alternatives to the defaults. The use-case catalog shows which choices a release installs and which it only records.
* **Add-ons that install next to a use case:** a document archive (Paperless-ngx), browser office editing (Euro-Office), music streaming (Navidrome), audiobooks and podcasts (Audiobookshelf) and ESPHome for your own devices can be selected alongside the matching use case.
* **Advanced mode for managed homes:** change sets, per-stack drift detection and reconcile, coordinated rollback and restore drills now run through Terramate over OpenTofu, and Basement installs default to OpenTofu.
* **Mail, your way:** Roundcube webmail works with a mailbox you already have, and an optional own Stalwart mail server runs on a dedicated node with an outbound relay.


### Added

* **advanced:** change sets materialize governed secret custody for added workloads (bootstrap parity)
* **advanced:** change sets orchestrated through Terramate over OpenTofu roots with stackkit.change-set-result/v1 (P1.4)
* **advanced:** coordinated rollback across Terramate stacks with stackkit.rollback-result/v1 (P1.6)
* **advanced:** native v2 restore drill with stackkit.restore-drill-report/v1 (P1.7)
* **basement-kit:** Standard default target opentofu after real-host end-to-end and adoption runs (P1.10)
* **catalog:** add-on workloads and installing settings (Euro-Office, Navidrome, Audiobookshelf, ESPHome, Paperless)
* **catalog:** complete use-case alternatives, add-ons and wizard settings
* **catalog:** install Forgejo, Emby, Passbolt and Nextcloud alternatives
* **compat:** collect source-built candidate Depot runs bound to their StackKits source
* **drift:** Advanced per-stack drift detect/reconcile with stackkit.drift-report/v1 subjects (P1.5)
* **executor:** bootstrap and configuration parity across compose, OpenTofu, Terramate and change sets
* **executor:** OpenTofu roots for workload, edge and federation stacks (P1.1 follow-up W)
* **fleet:** Modern Cloud edge joins as a member node (M1)
* **fleet:** Modern member-local apply and verify with a Home-certified member evidence key (M2)
* **host:** plan and apply OS updates and schedule reboots on a node
* **lifecycle:** seal executor-state checkpoints for OpenTofu and Terramate installs (P1 follow-up C)
* **mail-server:** dedicated mail node, fixed IPv4 check and outbound relay
* **mail-server:** own Stalwart mail server as a separate Mail workload
* **mail:** client-first Roundcube webmail with owner mailbox setup and device profiles
* **matrix:** per-cell evidence citations and a citable Advanced gate cell
* **release:** publish the Advanced operations catalog (stackkit.advanced-operations/v1) and command-result contracts for Techstack (P1.8)
* **renderer:** Compose payload in OpenTofu for every Compose artifact with byte-identical payload test (P1.2)
* **terramate:** stacks for every kit core, workload and Modern site with stackkit.terramate-stack-graph/v1 (P1.3)


### Fixed

* **advanced:** admission resolves the baseline from the stable inventory projection (change sets, reconcile, rollback, drill)
* **advanced:** change-set apply, reconcile and rollback generate from the approved stable inventory
* **advanced:** change-set apply, reconcile and rollback open an admitted application lifecycle stage
* **advanced:** checkpoints include workload volumes; rollback leaves consistent Apply evidence
* **advanced:** reconcile re-converges drifted stacks; rollback joins with one-use authority; drill authority after rollback
* **advanced:** reconcile restores drifted governed runtime files before the checkpoint
* **advanced:** reconcile restores the custody-derived runtime bytes and never regenerates secrets
* **advanced:** same-release Advanced mutations use the running executable as release authority on managed hosts
* **backup:** accept Compose-recreated Kopia runtime; check stop signals before quiescing
* **catalog:** Cloud standalone OpenTofu renderer contract matches the registry
* **catalog:** delivery rows state the default alternative's claim
* **checkpoint:** the rollback checkpoint accepts long-form Compose bind mounts
* **checkpoint:** the rollback checkpoint seals from the stable inventory projection
* **cloud-kit:** drift carries the owner binding; change-set checkpoint uses the Cloud backup authority
* **commands:** project the restore drill to MCP and update the core health test
* **deps:** update dependency dockerode to ^4.0.12
* **deps:** update dependency webmcp-types to v0.1.9
* **deps:** update internal products
* **deps:** update module filippo.io/age to v1.3.2
* **deps:** update tailwindcss monorepo to ^4.3.3
* **federation:** accept compiler targetNodes in binding adoption; record first real Modern run
* **install:** install the packaged OpenTofu provider mirror; P1.10 basement-kit runs blocked on verify
* **release:** export the OpenTofu provider hook the public publisher runs
* **release:** keep a prepared release publishable after an unrelated merge
* **release:** keep the private ADR-0044 link out of the public export
* **renderer:** wrapper payload changes converge with up only; down only on destroy (P1.2 follow-up)
* **restore:** Cloud Kit restore drill and activation use the kit's own backup source
* **restore:** start the Basement core from Apply's runtime directory
* **tests:** restore the deterministic gate (Basement Lite generate, delivery compatibility, hermetic site addresses)
* **upgrade:** shadow inspection resolves the plan's Inventory; rollback tolerates re-attested free space
* **verify:** public verify accepts Basement and Cloud cores on OpenTofu and Terramate targets


### Changed

* **advanced:** change-set admission resolves and renders sequentially within a single-generate memory budget

## [0.46.9](https://github.com/kombifyio/StackKits/compare/v0.46.8...v0.46.9) (2026-09-26)


### Added

* **advanced:** change sets materialize governed secret custody for added workloads (bootstrap parity)
* **catalog:** install Forgejo, Emby, Passbolt and Nextcloud alternatives


### Fixed

* **upgrade:** shadow inspection resolves the plan's Inventory; rollback tolerates re-attested free space

## [0.46.8](https://github.com/kombifyio/StackKits/compare/v0.46.7...v0.46.8) (2026-09-26)


### Added

* **basement-kit:** Standard default target opentofu after real-host end-to-end and adoption runs (P1.10)
* **catalog:** complete use-case alternatives, add-ons and wizard settings
* **compat:** collect source-built candidate Depot runs bound to their StackKits source
* **executor:** bootstrap and configuration parity across compose, OpenTofu, Terramate and change sets
* **fleet:** Modern member-local apply and verify with a Home-certified member evidence key (M2)
* **mail-server:** dedicated mail node, fixed IPv4 check and outbound relay
* **matrix:** per-cell evidence citations and a citable Advanced gate cell


### Fixed

* **advanced:** admission resolves the baseline from the stable inventory projection (change sets, reconcile, rollback, drill)
* **advanced:** change-set apply, reconcile and rollback generate from the approved stable inventory
* **advanced:** change-set apply, reconcile and rollback open an admitted application lifecycle stage
* **advanced:** checkpoints include workload volumes; rollback leaves consistent Apply evidence
* **advanced:** reconcile re-converges drifted stacks; rollback joins with one-use authority; drill authority after rollback
* **advanced:** reconcile restores drifted governed runtime files before the checkpoint
* **advanced:** reconcile restores the custody-derived runtime bytes and never regenerates secrets
* **advanced:** same-release Advanced mutations use the running executable as release authority on managed hosts
* **catalog:** Cloud standalone OpenTofu renderer contract matches the registry
* **checkpoint:** the rollback checkpoint accepts long-form Compose bind mounts
* **checkpoint:** the rollback checkpoint seals from the stable inventory projection
* **cloud-kit:** drift carries the owner binding; change-set checkpoint uses the Cloud backup authority
* **deps:** update dependency dockerode to ^4.0.12
* **deps:** update dependency webmcp-types to v0.1.9
* **deps:** update internal products
* **deps:** update module filippo.io/age to v1.3.2
* **deps:** update tailwindcss monorepo to ^4.3.3
* **federation:** accept compiler targetNodes in binding adoption; record first real Modern run
* **restore:** Cloud Kit restore drill and activation use the kit's own backup source
* **tests:** restore the deterministic gate (Basement Lite generate, delivery compatibility, hermetic site addresses)


### Changed

* **advanced:** change-set admission resolves and renders sequentially within a single-generate memory budget

## [0.46.7](https://github.com/kombifyio/StackKits/compare/v0.46.6...v0.46.7) (2026-09-25)


### Added

* **fleet:** Modern Cloud edge joins as a member node (M1)
* **mail-server:** own Stalwart mail server as a separate Mail workload


### Fixed

* **verify:** public verify accepts Basement and Cloud cores on OpenTofu and Terramate targets

## [0.46.6](https://github.com/kombifyio/StackKits/compare/v0.46.5...v0.46.6) (2026-09-25)


### Added

* **host:** plan and apply OS updates and schedule reboots on a node

## [0.46.5](https://github.com/kombifyio/StackKits/compare/v0.46.4...v0.46.5) (2026-09-25)


### Fixed

* **install:** install the packaged OpenTofu provider mirror; P1.10 basement-kit runs blocked on verify

## [0.46.4](https://github.com/kombifyio/StackKits/compare/v0.46.3...v0.46.4) (2026-09-25)


### Fixed

* **release:** export the OpenTofu provider hook the public publisher runs

## [0.46.3](https://github.com/kombifyio/StackKits/compare/v0.46.2...v0.46.3) (2026-09-25)


### Added

* **advanced:** change sets orchestrated through Terramate over OpenTofu roots with stackkit.change-set-result/v1 (P1.4)
* **advanced:** coordinated rollback across Terramate stacks with stackkit.rollback-result/v1 (P1.6)
* **drift:** Advanced per-stack drift detect/reconcile with stackkit.drift-report/v1 subjects (P1.5)
* **executor:** OpenTofu roots for workload, edge and federation stacks (P1.1 follow-up W)
* **lifecycle:** seal executor-state checkpoints for OpenTofu and Terramate installs (P1 follow-up C)
* **release:** publish the Advanced operations catalog (stackkit.advanced-operations/v1) and command-result contracts for Techstack (P1.8)


### Fixed

* **release:** keep a prepared release publishable after an unrelated merge
* **renderer:** wrapper payload changes converge with up only; down only on destroy (P1.2 follow-up)

## [0.46.2](https://github.com/kombifyio/StackKits/compare/v0.46.1...v0.46.2) (2026-09-25)


### Added

* **advanced:** native v2 restore drill with stackkit.restore-drill-report/v1 (P1.7)
* **mail:** client-first Roundcube webmail with owner mailbox setup and device profiles
* **renderer:** Compose payload in OpenTofu for every Compose artifact with byte-identical payload test (P1.2)
* **terramate:** stacks for every kit core, workload and Modern site with stackkit.terramate-stack-graph/v1 (P1.3)


### Fixed

* **backup:** accept Compose-recreated Kopia runtime; check stop signals before quiescing
* **commands:** project the restore drill to MCP and update the core health test
* **restore:** start the Basement core from Apply's runtime directory

## [0.46.1](https://github.com/kombifyio/StackKits/compare/v0.46.0...v0.46.1) (2026-09-24)


### Fixed

* **release:** keep the private ADR-0044 link out of the public export

## [0.46.0] (2026-09-24)

### Highlights

* **Every installation runs its own StackKits MCP:** each Core now runs the StackKits server and publishes a token-protected `/mcp` endpoint on the base host through the existing router, so an AI agent can connect straight to the server. Apply creates the MCP token in the owner-only credential store, the endpoint rejects the API key and any unauthenticated call, and the server speaks the stateless MCP 2026-07-28 protocol.
* **Game servers from the Panel:** the installed game Panel now drives the StackKits game server operations, so starting, stopping and managing game servers happens through one place.
* **Safer game backups:** game servers are held stopped around backup and restore, so a backup or restore does not run against a live game world.


### Added

* **core:** run the StackKits server MCP on every installation and route /mcp
* **game:** game server operations through the installed Panel
* **game:** hold game servers stopped around backup and restore


### Fixed

* **release:** document the allowed path for corrected release-line notes


### Documentation

* **release:** publish corrected release-line notes through a patch release

## [0.45.0] (2026-09-24)

### Highlights

* **Game servers checked by a real client join:** `stackkit setup game` now runs the first steps of a real client join and prints the result. Minecraft Java and Paper must demand online-mode account authentication, Bedrock must accept a RakNet connection, and Terraria must admit the owner's join password.
* **Game Panel fixes:** the Panel's live console reaches the game servers again. The Panel login no longer loads Google reCAPTCHA, which sent every owner login to Google and failed on offline home networks.
* **Config changes reach running services:** when a generated config file changes, the standalone service that mounts it is now recreated. Before, the container kept the old file.
* **Public releases resume:** no 0.44 release reached the public GitHub releases because the public export failed. 0.45.0 is the first public release since 0.43.0 and also carries the 0.44 line: every public CLI operation as an MCP tool or a listed exception, a dedicated MCP token, and host memory rounded to the nearest GiB so a 4 GB server meets a 4 GB minimum.


### Added

* **game:** validate game servers by a real client join


### Fixed

* **host-conformance:** attest installed RAM to the nearest GiB
* **release:** keep the private add-on operation out of the public CLI
* **release:** unblock the public export and keep operations.json current
* **webmcp:** accept product-MCP operation metadata in the public catalog

## [0.44.4](https://github.com/kombifyio/StackKits/compare/v0.44.3...v0.44.4) (2026-09-24)


### Fixed

* **release:** keep the private add-on operation out of the public CLI

## [0.44.3](https://github.com/kombifyio/StackKits/compare/v0.44.2...v0.44.3) (2026-09-24)


### Fixed

* **release:** unblock the public export and keep operations.json current

## [0.44.2](https://github.com/kombifyio/StackKits/compare/v0.44.1...v0.44.2) (2026-09-24)


### Fixed

* **webmcp:** accept product-MCP operation metadata in the public catalog

## [0.44.1](https://github.com/kombifyio/StackKits/compare/v0.44.0...v0.44.1) (2026-09-24)


### Fixed

* **host-conformance:** attest installed RAM to the nearest GiB

## [0.44.0] (2026-09-24)

### Highlights

* **The CLI through MCP:** 58 more `stackkit` commands are MCP tools, covering host, service, user, identity, backup recovery, drift, logs, migration and support export. Every public command is now either a tool or a listed exception with a reason. Commands that would pass a secret value through an agent transcript, such as `secrets reveal`, stay CLI-only, and write tools keep the existing write switch and owner approval.
* **A dedicated MCP token:** the HTTP MCP endpoint accepts only its own MCP token, no longer the API key. Without a configured token it refuses every request, also under `--allow-unauthenticated`, with an error that says how to set one; `STACKKIT_MCP_TOKEN_FILE` reads the token from a file. The endpoint serves the stateless MCP 2026-07-28 protocol.
* **4 GB servers meet a 4 GB minimum:** installed memory is rounded to the nearest GiB instead of truncated, so a server sold as 4 GB (about 3.8 GiB visible to the system) is no longer refused by the Cloud Kit's 4 GB floor. Genuinely smaller hosts are still refused.
* **First public release in 0.45.0:** the 0.44 releases did not reach the public GitHub releases; 0.44.2 to 0.44.4 repaired the public export, and these changes ship publicly in 0.45.0.


### Added

* **mcp:** project every public stackkit CLI operation as an MCP tool


### Fixed

* **mcp:** serve the stateless 2026-07-28 transport and require a dedicated MCP token

## [0.43.0] (2026-09-24)

### Highlights

* **More game servers:** `stackkit setup game` adds curated Minecraft Paper, Terraria and Valheim profiles next to Minecraft Java and Bedrock. Terraria and Valheim have no account allow list, so they require an owner-chosen join password; Valheim stays off the public server list and crossplay relays. Each server's readiness is checked with its own game protocol.
* **No overcommitted game hosts:** setup refuses a server that the node's game memory cannot hold and keeps memory free for the platform, instead of letting several servers push the host into swapping.


### Added

* **game:** curated Paper, Terraria and Valheim profiles


### Fixed

* **game:** bind the Game runtime for restore activation

## [0.42.1](https://github.com/kombifyio/StackKits/compare/v0.42.0...v0.42.1) (2026-09-24)


### Fixed

* **game:** bind the Game runtime for restore activation

## [0.42.0] (2026-09-24)

### Highlights

* **Use cases grouped by what you want to do:** the use case catalog groups every use case under one of eleven main use cases, such as Photos, Documents & Files, Vault, Media, Smart Home and Game, and every entry links a guide on docs.kombify.io.
* **Game backups restore:** `stackkit backup restore activate` now works for the Game use case, and an activation that fails before it starts is recorded as failed instead of leaving the workload waiting for a recovery that cannot run. Game worlds are backed up while the servers run, so a restored world is crash-consistent.


### Added

* **catalog:** group use cases under the accepted main use cases and link every guide

## [0.41.0] (2026-09-24)

### Highlights

* **Game servers:** a new optional Game use case for the Basement, Cloud and Modern Homelab kits runs the Pterodactyl Panel with a Wings node. `stackkit setup game` creates curated Minecraft Java and Bedrock servers with secure defaults (online mode, allow list, no RCON or operators), requires the owner to accept the Minecraft EULA, and checks readiness with a real server ping. Game worlds live in a normal backed-up volume.
* **Cloud Kit on a public VPS graded supported:** the compatibility page grades the Cloud Kit on a public VPS as supported, from a managed run on a real Centron VPS with 0.39.7 that passed install, init, generate, apply, verify, backup and restore and then deleted the server. The Cloud Kit itself stays in preview.
* **Smaller fixes:** the stackkit.cc mobile menu now dims the page and closes on tap, and the OpenTelemetry libraries move to 1.46.0 for a published security fix.


### Added

* **game:** Pterodactyl game use case with curated Minecraft profiles (ADR-0043)


### Fixed

* launch-day polish and fewer wasted CI runs

## [0.40.0] (2026-09-24)

### Highlights

* **Cloud Kit public-VPS row from real provider runs:** the compatibility page can now grade the Cloud Kit on a public VPS from managed runs on real Centron and IONOS servers. Only runs that confirmed the server was deleted afterwards count. Until the first result is imported, the row says a result is pending instead of "not covered".
* **Runnable commands on the kit pages:** the Basement Kit and Cloud Kit pages show a `stackkit init` command that works as printed (catalog defaults and a local owner email, plus a domain for the Cloud Kit) instead of a bare command that failed.
* **The 0.39 patch fixes in one line:** upgrades from earlier releases, an HTTPS route for every selectable application, Photos that keep working while optional machine learning is degraded, and Cloud Kit restores that verify against the applied runtime.


### Added

* **compat:** grade the Cloud Kit public-VPS row from managed provider lanes


### Fixed

* **backup:** verify Cloud restores against the applied runtime request
* **ci:** skip website checks where website/ is not shipped
* **init:** route every selectable application, not only Photos, Files and Vault
* **launch:** stackkit.cc and v0.39.7 release-asset fixes for the live public beta
* **photos:** tolerate optional ML degradation
* **release:** list public releases beyond one release-index bound
* **upgrade:** inspect attested source generation across releases
* **upgrade:** recognize env-file runtime port ownership
* **upgrade:** validate shadow Owner custody before target execution
* **upgrade:** verify historical source and admit owned runtime ports
* **website:** load the nav lockup from the WebP web tier
* **website:** restore Logo Link, runnable init hints and Markdown-only agent prompt headers
* **website:** runnable init commands on the kit pages

## [0.39.9](https://github.com/kombifyio/StackKits/compare/v0.39.8...v0.39.9) (2026-09-24)


### Fixed

* **ci:** skip website checks where website/ is not shipped
* **launch:** stackkit.cc and v0.39.7 release-asset fixes for the live public beta

## [0.39.8](https://github.com/kombifyio/StackKits/compare/v0.39.7...v0.39.8) (2026-09-24)


### Fixed

* **website:** restore Logo Link, runnable init hints and Markdown-only agent prompt headers

## [0.39.7](https://github.com/kombifyio/StackKits/compare/v0.39.6...v0.39.7) (2026-09-24)


### Fixed

* **init:** route every selectable application, not only Photos, Files and Vault

## [0.39.6](https://github.com/kombifyio/StackKits/compare/v0.39.5...v0.39.6) (2026-09-24)


### Fixed

* **upgrade:** recognize env-file runtime port ownership

## [0.39.5](https://github.com/kombifyio/StackKits/compare/v0.39.4...v0.39.5) (2026-09-24)


### Fixed

* **upgrade:** verify historical source and admit owned runtime ports

## [0.39.4](https://github.com/kombifyio/StackKits/compare/v0.39.3...v0.39.4) (2026-09-23)


### Fixed

* **upgrade:** inspect attested source generation across releases

## [0.39.3](https://github.com/kombifyio/StackKits/compare/v0.39.2...v0.39.3) (2026-09-23)


### Fixed

* **upgrade:** validate shadow Owner custody before target execution

## [0.39.2](https://github.com/kombifyio/StackKits/compare/v0.39.1...v0.39.2) (2026-09-23)


### Fixed

* **photos:** tolerate optional ML degradation
* **website:** load the nav lockup from the WebP web tier

## [0.39.1](https://github.com/kombifyio/StackKits/compare/v0.39.0...v0.39.1) (2026-09-23)


### Fixed

* **backup:** verify Cloud restores against the applied runtime request
* **release:** list public releases beyond one release-index bound

## [0.39.0] (2026-09-23)

### Highlights

* **Every application reachable:** Media, Smart Home, AI, Dev and Documents get the same HTTPS route and data binding as Photos, Files and Vault; before, they were installed but unreachable through the StackKit router. The compatibility page grades Media and Smart Home as supported from automated install-to-restore runs on 0.39.7.
* **Upgrades from earlier releases:** `stackkit upgrade` and `stackkit kit list` no longer fail with `unexpected EOF` while listing releases. An upgrade validates the installed generation with the exact release that produced it and recognizes its own running services instead of reporting their ports as taken. CLIs up to 0.39.0 still carry the listing defect, so install a current CLI before you upgrade.
* **Photos and Cloud Kit restores:** Photos keeps Apply and restore available while its optional machine learning is degraded, for example during first model downloads, and still reports its health. Cloud Kit restores are verified against the applied runtime and no longer fail on every run.
* **Launch fixes:** installers and stackkit.cc print `stackkit init` commands that run as shown, the Cloud Kit page shows the Cloud addresses after install, every release publishes its container image, and GitHub detects the project license.


### Added

* **address:** bind a managed install into its own install zone (D-72)
* **website:** add Status to the stackkit.cc footer (LG-4b)


### Fixed

* **api:** publish backup coverage and grant in the OpenAPI contract
* **ci:** repin the internal updater with the org token
* **cloud:** bind the PocketID owner so backup lineage admits Cloud
* **cloud:** keep the dispatcher account for a dispatched Cloud Apply
* **cloud:** name ACME rate limits behind a missing public certificate
* **cloud:** serve Cloud identity on the bound subdomain prefix
* **delivery:** report acknowledged-run progress from the runtime copy
* **release:** keep the public export's OpenAPI consistent with its generator
* **runtime:** resolve the staticcheck correctness findings
* **security:** reject option-shaped SSH destinations from StackActions
* **security:** restore the weekly security workflow and schedule CodeQL
* **website:** sync CLI reference copy in the docs:cli gate, not just at deploy
* **windows:** return an owned copy of the process token owner SID

## [0.38.3](https://github.com/kombifyio/StackKits/compare/v0.38.2...v0.38.3) (2026-09-23)


### Fixed

* **delivery:** report acknowledged-run progress from the runtime copy
* **release:** keep the public export's OpenAPI consistent with its generator
* **windows:** return an owned copy of the process token owner SID

## [0.38.2](https://github.com/kombifyio/StackKits/compare/v0.38.1...v0.38.2) (2026-09-23)


### Fixed

* **api:** publish backup coverage and grant in the OpenAPI contract
* **ci:** repin the internal updater with the org token
* **cloud:** keep the dispatcher account for a dispatched Cloud Apply
* **cloud:** serve Cloud identity on the bound subdomain prefix
* **runtime:** resolve the staticcheck correctness findings
* **security:** reject option-shaped SSH destinations from StackActions

## [0.38.1](https://github.com/kombifyio/StackKits/compare/v0.38.0...v0.38.1) (2026-09-22)


### Fixed

* **cloud:** bind the PocketID owner so backup lineage admits Cloud
* **cloud:** name ACME rate limits behind a missing public certificate
* **security:** restore the weekly security workflow and schedule CodeQL
* **website:** sync CLI reference copy in the docs:cli gate, not just at deploy

## [0.38.0] (2026-09-20)

### Highlights

* **Owner passkey activation:** `stackkit user owner status` shows whether the owner passkey is still pending or registered, and `stackkit user owner activate` returns or reissues the one-time activation link after owner approval. Adding a household user can be repeated safely.
* **Cloud Kit backups and sign-in:** backup configure, status and run work on the Cloud Kit because its PocketID owner is now bound. Owner login works when an install uses a subdomain prefix, and a Let's Encrypt rate limit is reported by name with its retry time instead of a generic HTTPS failure.
* **Security fixes:** release builds move to Go 1.26.8 for published standard-library advisories, and SSH users, hosts and jump hosts that look like command-line options are rejected before any SSH call.
* **Windows and API:** elevated Windows sessions can initialize a StackKit again, and the published OpenAPI contract includes the backup coverage and grant fields that every StackSpec carries.


### Added

* **identity:** expose owner passkey activation and household status


### Fixed

* **brand:** invalidate stale logo assets
* **ci:** respect curated test capabilities

## [0.37.1](https://github.com/kombifyio/StackKits/compare/v0.37.0...v0.37.1) (2026-09-20)


### Fixed

* **ci:** respect curated test capabilities

## [0.37.0] (2026-09-20)

### Highlights

* **Backup coverage groups:** a backup policy selects its data classes by group: `config`, `content` (adds databases, user content and documents) or `media` (adds photos and large media). An unset coverage resolves to `content`, so media is always an explicit choice. An optional grant caps coverage, cadence and retention; a standalone stack without one is bounded as before.
* **Files catalog matches what runs:** Files no longer offers Nextcloud in the native catalogs, because only Cloudreve runs there; the v0.6 compatibility line keeps Nextcloud.
* **Verify and removal fixes:** `stackkit verify` on the Cloud Kit no longer fails a healthy deployment because of backup contracts on the same runtime, and removing a workload on Windows records its evidence with portable paths.


### Added

* **backup:** add Kopia maintenance to the native v2 engine
* **backup:** select data classes by coverage group and bound them with a grant
* **website:** adopt canonical StackKits lockup


### Fixed

* **cli:** keep removal evidence portable on Windows
* **cli:** remove the dead registry emit-mintlify command
* **files:** remove unadmitted Nextcloud catalog selection
* **release:** let a sent upload wait for GitHub
* **release:** resume stalled public draft uploads
* **verify:** preserve foreign Cloud health custody

## [0.36.2](https://github.com/kombifyio/StackKits/compare/v0.36.1...v0.36.2) (2026-09-17)


### Fixed

* **release:** resume stalled public draft uploads

## [0.36.1](https://github.com/kombifyio/StackKits/compare/v0.36.0...v0.36.1) (2026-09-17)


### Fixed

* **cli:** remove the dead registry emit-mintlify command

## [0.36.0] (2026-09-17)

### Highlights

* **Ubuntu 26.04 LTS as a compatibility target:** the compatibility page lists Ubuntu 26.04 LTS. Only automated lifecycle runs grade it, so it shows as unverified until one passes.
* **Links to current docs:** the Node Hub and the use case catalog link each service and use case to its current page on docs.kombify.io instead of old or missing paths.
* **Smaller fixes:** the stackkit.cc FAQ shows its list markers again, and `stackkit registry emit-mintlify`, which rendered nothing, is removed.


### Added

* **compat:** list Ubuntu 26.04 LTS as an OS compatibility target


### Fixed

* **docs:** link services and use cases to canonical docs pages
* **website:** FAQ recipe refresh and plain-text entity decoding

## [0.35.0] (2026-09-17)

### Highlights

* **Backups on Debian 13:** `stackkit backup configure` works on Debian 13 with the distribution's Docker 26.1. A home-network lab run on a Debian 13 VM then passed install, init, generate, apply, verify, LAN access, backup and restore.
* **More accurate compatibility grades:** a run that failed for infrastructure reasons, such as an image download or boot timeout, no longer demotes a passing row, and the reason names the first phase that did not pass. The documentation now shows compatibility evidence for the newest public release even when lifecycle runs finish after the release is published.
* **FAQ on stackkit.cc:** the home page answers common questions, and [stackkit.cc/faq](https://stackkit.cc/faq) lists every answer by topic with search and deep links.


### Added

* **compat:** one evidence source for every docs surface; no raw receipts or private links in public
* **website:** FAQ section on stackkit.cc and a /faq page


### Fixed

* **backup:** accept Docker 26.1 default proc masking on Debian 13
* **compat:** honest grades for infrastructure failures, lan-access, prune and hypervisor cells
* **website:** bring back the cube design elements

## [0.34.0] (2026-09-16)

### Highlights

* **Compatibility per kit and environment:** the compatibility page grades each kit per environment: Basement Kit on a CI VM and on a home-network VM, Cloud Kit on a public VPS, and Modern Homelab on a home VM plus VPS. Home-network runs add a LAN access check.
* **Dual-stack home networks recognized:** `stackkit init basement-kit` no longer mistakes a home network with a global IPv6 address for a public server; detection now uses IPv4 NAT. The installers already handled this, and direct CLI use now does too.
* **Init and CLI fixes:** `stackkit init` checks the owner email before it writes a StackSpec, so a retry with `--owner-email` works. `drift detect --json` and the native backup commands report failures as one JSON command result, `stackkit logs latest` shows the latest run instead of its own empty log, and agent install plans hand out a runnable init command.


### Added

* **compat:** grade kits per environment with home-network lab evidence


### Fixed

* **backup:** accept named volumes Compose requests through the mount API
* **cli:** logs latest, init owner check, drift JSON failures and agent init steps
* **cli:** native backup commands report --json failures as command results
* **netenv:** detect a home network by its IPv4 NAT, not a global IPv6 address
* **release:** finalize can read the public draft; smoke greps without SIGPIPE
* **release:** WebMCP live smoke waits for the edge to serve the deployed source
* **test-planner:** keep over-budget packages inside the affected slice budget

## [0.33.3](https://github.com/kombifyio/StackKits/compare/v0.33.2...v0.33.3) (2026-09-16)


### Fixed

* **netenv:** detect a home network by its IPv4 NAT, not a global IPv6 address

## [0.33.2](https://github.com/kombifyio/StackKits/compare/v0.33.1...v0.33.2) (2026-09-16)


### Fixed

* **cli:** native backup commands report --json failures as command results

## [0.33.1](https://github.com/kombifyio/StackKits/compare/v0.33.0...v0.33.1) (2026-09-16)


### Fixed

* **cli:** logs latest, init owner check, drift JSON failures and agent init steps
* **release:** finalize can read the public draft; smoke greps without SIGPIPE
* **test-planner:** keep over-budget packages inside the affected slice budget

## [0.33.0] (2026-09-16)

### Highlights

* **Every command documented:** `stackkit <command> --help` now shows examples, and [stackkit.cc/cli](https://stackkit.cc/cli) and the docs list every command with its flags, defaults and examples, generated from the command tree. Flags that only the v0.6 compatibility line accepts are marked as such.
* **Compatibility from real lifecycle runs:** the compatibility page is projected from automated install-to-restore runs bound to the release, for operating systems, applications and hypervisors. Hypervisors are rollout targets where the StackKit runs in a guest VM; Proxmox VE is the first, and its automated lane is not in place yet.
* **Safer installers:** the installer checks the downloaded archive against the release checksums, keeps dual-stack home servers on the Basement Kit, sets an existing StackSpec aside instead of failing when you install again, and stops on a Proxmox VE host with directions to install inside a guest VM.


### Added

* **cli:** generated CLI reference with examples, drift check and stackkit.cc/cli page
* **compat:** hypervisor rows are rollout targets, Proxmox VE first; installers stop on a hypervisor host
* **compat:** project Depot lifecycle receipts into OS, hypervisor and application compatibility
* **public:** installer checksum verification, mirror contribution truth, support and Open Spec


### Fixed

* **cli:** mark v0.6-only init flags and keep secret-store names out of help
* **install:** keep dual-stack home servers on Basement Kit
* **install:** make Cloud resume install-only with automatic host prepare
* **install:** recognize native v2 workspaces and keep the previous StackSpec on re-init
* **public:** supported vocabulary on the website and no internal residue in the public tree
* **release:** strip private issue and commit links from public release text
* **website:** public-beta hygiene for stackkit.cc
* **website:** publish installers with inlined host bootstrap
* **website:** vendor logos, release-line highlights, brand logo and layout overlaps

## [0.32.1](https://github.com/kombifyio/StackKits/compare/v0.32.0...v0.32.1) (2026-09-15)


### Fixed

* **install:** make Cloud resume install-only with automatic host prepare
* **website:** publish installers with inlined host bootstrap

## [0.32.0] (2026-09-15)

### Highlights

* **One installer for every host:** `curl -sSL https://install.stackkit.cc | sh` detects whether the server sits on a home network or is a public VPS and continues with the Basement Kit or the Cloud Kit. Opening the other kit's installer URL switches to the matching kit instead of stopping.
* **Cloud Kit without your own domain:** Quick Install on a VPS uses kombify.me when no custom domain already points at the host and needs no API key. On password-only VPS images it mints a workspace-held SSH key for its execution channel before it disables root login, and an interrupted install resumes when you run the same one-liner again.
* **Your owner account from the first run:** every interactive install asks for the owner email, suggests a login username, and lets you pick the use cases before `stackkit init`, so the PocketID login belongs to you instead of a placeholder account.
* **One-command uninstall:** `stackkit remove --auto-approve` stops and deletes every StackKits Compose project with its networks and volumes, even without a local `stack-spec.yaml`.


### Added

* **install:** ask to install a StackKit after the CLI succeeds


### Fixed

* **apply:** keep a single greeting instead of reprinting the logo
* **apply:** run internal PKI leaf verification after workload runtime owners
* **apply:** show progress while generate and apply wait
* **apply:** wait for certificate issuance before verifying public TLS and PKI leaves
* **backup:** defer application observation to restore activation
* **backup:** raise kopia-agent memory limit to 1g and bound verify parallelism
* **cli:** find installer workspace for remove and pick use cases
* **cli:** uninstall native Compose stacks with stackkit remove
* **cloud:** mint an execution-channel SSH key before disabling root login
* **deps:** raise sigstore-go, grpc and rekor floors for the public binary
* **install:** ask for owner and use cases before every install
* **install:** ask to install StackKit Blueprint after the CLI
* **install:** default Cloud Kit to kombify.me without a custom domain
* **install:** detect public hosts before init and advertise install.stackkit.cc
* **install:** make install.stackkit.cc detect the host and pick the kit
* **install:** prepare Cloud execution channel on incomplete resume
* **install:** recover from the wrong Basement or Cloud installer URL
* **install:** require owner email and suggest the login username
* **website:** derive Modern alpha status, correct dual-license text, retire BaseKit wording

## [0.31.5](https://github.com/kombifyio/StackKits/compare/v0.31.4...v0.31.5) (2026-09-14)


### Fixed

* **apply:** wait for certificate issuance before verifying public TLS and PKI leaves

## [0.31.4](https://github.com/kombifyio/StackKits/compare/v0.31.3...v0.31.4) (2026-09-14)


### Fixed

* **apply:** run internal PKI leaf verification after workload runtime owners

## [0.31.3](https://github.com/kombifyio/StackKits/compare/v0.31.2...v0.31.3) (2026-09-14)


### Fixed

* **backup:** raise kopia-agent memory limit to 1g and bound verify parallelism

## [0.31.2](https://github.com/kombifyio/StackKits/compare/v0.31.1...v0.31.2) (2026-09-14)


### Fixed

* **deps:** raise sigstore-go, grpc and rekor floors for the public binary
* **website:** derive Modern alpha status, correct dual-license text, retire BaseKit wording

## [0.31.1](https://github.com/kombifyio/StackKits/compare/v0.31.0...v0.31.1) (2026-09-14)


### Fixed

* **backup:** defer application observation to restore activation

## [0.31.0] (2026-09-14)


### Added

* project v2alpha2 alternatives and kit cores into the release catalog


### Fixed

* accept catalog forward-auth on selected-PaaS application bundles
* align basement-kit yaml roles and Smart Home default with CUE
* attach selected application volumes onto kopia-agent
* derive website kit status, README badge, and released binaries
* fall back to public GitHub metadata when the smoke token is 401
* generate kopia-agent mounts from the governed backup source
* interpolate Basement compose env when attaching kopia volumes
* issue step-ca TLS for base.home instead of Traefik default cert
* raise affected go test timeout so resolvedplan Fast Gate can finish
* share Compose interpolation env between Apply and restore-activate
* synchronize Basement renderer hashes after hub Host TLS
* TinyAuth-gate AI, Dev, and Documents routes
* TinyAuth-gate Cloud hub and Coolify routes
* TinyAuth-gate media and smart-home routes
* TinyAuth-gate photos, files, and vault routes
* treat a completed docker stop as quiesced
* treat docker-stop SIGKILL as a completed quiesce stop
* **verify:** accept TinyAuth login-gate redirects in HTTP probes

## [0.30.8](https://github.com/kombifyio/StackKits/compare/v0.30.7...v0.30.8) (2026-09-13)


### Fixed

* share Compose interpolation env between Apply and restore-activate

## [0.30.7](https://github.com/kombifyio/StackKits/compare/v0.30.6...v0.30.7) (2026-09-13)


### Fixed

* treat a completed docker stop as quiesced

## [0.30.6](https://github.com/kombifyio/StackKits/compare/v0.30.5...v0.30.6) (2026-09-13)


### Fixed

* treat docker-stop SIGKILL as a completed quiesce stop

## [0.30.5](https://github.com/kombifyio/StackKits/compare/v0.30.4...v0.30.5) (2026-09-13)


### Fixed

* generate kopia-agent mounts from the governed backup source

## [0.30.4](https://github.com/kombifyio/StackKits/compare/v0.30.3...v0.30.4) (2026-09-13)


### Fixed

* interpolate Basement compose env when attaching kopia volumes

## [0.30.3](https://github.com/kombifyio/StackKits/compare/v0.30.2...v0.30.3) (2026-09-13)


### Fixed

* attach selected application volumes onto kopia-agent

## [0.30.2](https://github.com/kombifyio/StackKits/compare/v0.30.1...v0.30.2) (2026-09-13)


### Fixed

* synchronize Basement renderer hashes after hub Host TLS

## [0.30.1](https://github.com/kombifyio/StackKits/compare/v0.30.0...v0.30.1) (2026-09-13)


### Fixed

* fall back to public GitHub metadata when the smoke token is 401
* issue step-ca TLS for base.home instead of Traefik default cert

## [0.30.0] (2026-09-13)


### Added

* add stackkit user add/list/remove CLI
* **identity:** enforce Home human and device proofs on the server
* wire v2 emergency export from generated backup contract


### Fixed

* admit stackkit.setup on Files, Vault, and Media lifecycles
* bind live installer smoke to the admitted release
* retire --context from native v2 authoring
* verify HTTP probes for platform Access routes via kit LAN DNS

## [0.29.0] (2026-09-13)


### Added

* provision household users through PocketID groups


### Fixed

* author Modern local HTTPS beside Edge TLS
* bind internal PKI routes to Traefik
* bind overlapping module image pins to the v2 catalog
* **runtime:** complete local Basement apply
* synchronize Basement renderer authority

## [0.28.3](https://github.com/kombifyio/StackKits/compare/v0.28.2...v0.28.3) (2026-09-13)


### Fixed

* synchronize Basement renderer authority

## [0.28.2](https://github.com/kombifyio/StackKits/compare/v0.28.1...v0.28.2) (2026-09-12)


### Fixed

* bind internal PKI routes to Traefik

## [0.28.1](https://github.com/kombifyio/StackKits/compare/v0.28.0...v0.28.1) (2026-09-12)


### Fixed

* **runtime:** complete local Basement apply

## [0.28.0] (2026-09-12)


### Added

* make .home device enrollment the local default


### Fixed

* **cli:** preserve safe executor failure diagnostics in progress
* **mcp:** preserve explicit workload data removal policy
* **runtime:** align internal PKI issuer lifetime
* **runtime:** bind Basement PKI to existing owner and ingress

## [0.27.3](https://github.com/kombifyio/StackKits/compare/v0.27.2...v0.27.3) (2026-09-12)


### Fixed

* **runtime:** align internal PKI issuer lifetime

## [0.27.2](https://github.com/kombifyio/StackKits/compare/v0.27.1...v0.27.2) (2026-09-12)


### Fixed

* **runtime:** bind Basement PKI to existing owner and ingress

## [0.27.1](https://github.com/kombifyio/StackKits/compare/v0.27.0...v0.27.1) (2026-09-12)


### Fixed

* **cli:** preserve safe executor failure diagnostics in progress
* **mcp:** preserve explicit workload data removal policy

## [0.27.0] (2026-09-12)


### Added

* **remove:** retain or explicitly delete standalone workload data


### Fixed

* **catalog:** align platform posture and publish agent handoff
* **cli:** validate initialized specs without target inventory
* **cloud:** declare protected HTTPS access for selected applications
* **coolify:** require upstream status identity
* **host:** protect Docker-assigned host publications
* **identity:** verify projected subject and group readback
* **init:** bind selected Basement apps to HTTPS and data authority
* **init:** preserve established owner identity during resume
* **komodo:** read upstream stack state
* **release:** clarify unclaimed HA recovery evidence
* **runtime:** preserve host DNS with target-bound LAN listeners
* **state-console:** retain application evidence on status failure
* **webmcp:** remove obsolete v1 contract and publication


### Changed

* **delivery:** adopt consolidated source runner

## [0.26.7](https://github.com/kombifyio/StackKits/compare/v0.26.6...v0.26.7) (2026-09-12)


### Fixed

* **runtime:** preserve host DNS with target-bound LAN listeners


### Changed

* **delivery:** adopt consolidated source runner

## [0.26.6](https://github.com/kombifyio/StackKits/compare/v0.26.5...v0.26.6) (2026-09-12)


### Fixed

* **init:** preserve established owner identity during resume

## [0.26.5](https://github.com/kombifyio/StackKits/compare/v0.26.4...v0.26.5) (2026-09-12)


### Fixed

* **webmcp:** remove obsolete v1 contract and publication

## [0.26.4](https://github.com/kombifyio/StackKits/compare/v0.26.3...v0.26.4) (2026-09-12)


### Fixed

* **coolify:** require upstream status identity
* **identity:** verify projected subject and group readback
* **komodo:** read upstream stack state

## [0.26.3](https://github.com/kombifyio/StackKits/compare/v0.26.2...v0.26.3) (2026-09-12)


### Fixed

* **cloud:** declare protected HTTPS access for selected applications
* **release:** clarify unclaimed HA recovery evidence
* **state-console:** retain application evidence on status failure

## [0.26.2](https://github.com/kombifyio/StackKits/compare/v0.26.1...v0.26.2) (2026-09-12)


### Fixed

* **catalog:** align platform posture and publish agent handoff
* **init:** bind selected Basement apps to HTTPS and data authority

## [0.26.1](https://github.com/kombifyio/StackKits/compare/v0.26.0...v0.26.1) (2026-09-12)


### Fixed

* **host:** protect Docker-assigned host publications

## [0.26.0] (2026-09-12)


### Added

* admit Home-signed Modern remote plan and verify
* **ai:** add owner-bound local inference with CUE-owned image versions
* **backup:** execute isolated Cloud offsite snapshots and restoration
* **cli:** guide first use and expose application next actions
* **dev:** add owner-custodied private Git with Gitea
* **documents:** integrate optional Paperless standalone workload
* **host:** preserve existing bindings with scoped pre-Apply evidence
* **identity:** bind local owner approval to exact remote actions
* **modern:** execute owner-bound WireGuard federation links
* **modern:** execute owner-issued peers and origin lifecycle
* **modern:** forward bounded application WebSockets
* **runtime:** execute Media and Home Assistant through standalone owners
* **support:** export redacted rollout diagnostics despite partial logs


### Fixed

* **backup:** preserve data ownership during snapshot restore
* **catalog:** derive legacy core application pins from CUE authority
* **catalog:** keep use cases on upstream application integrations
* **cli:** make module scaffolding available to public contributors
* **cli:** preserve typed product failure reasons safely
* **delivery:** authenticate website publication plan authority
* **delivery:** sync authenticated plan handoff runtime
* **dev:** focus implicit kit parity test selection
* **docs:** link public authoring to exported CUE contracts
* **execution:** clean rollback staging through the held workspace root
* **files:** bind Cloudreve download origin to declared HTTPS route
* **files:** unblock explicitly authorized first Cloudreve owner
* **fixtures:** align canonical plans with embedded authority
* **init:** bind custom candidate owner to selected node
* **lan:** print exact resolver address
* **release:** adopt central prepared package workflow
* **release:** clarify sole prepared version authority
* **release:** finalize OSS packages from authenticated plans
* restore Basement LAN DNS policy ownership
* **runtime:** preserve Compose literals and full container identities
* **status:** distinguish activated restores from pending data readback
* **testing:** compile-check generator metadata without broad suites
* **trust:** authenticate client CA handoff against custody
* **vault:** support current Bitwarden clients with one version source
* **website:** align launch claims with current evidence

## [0.25.1](https://github.com/kombifyio/StackKits/compare/v0.24.92...v0.25.1) (2026-09-12)

This is the first public release of the 0.25 line. It includes the complete
0.25 feature package and the publication fixes below; 0.25.0 was reserved but
did not reach public publication.

### Fixed

- Public authoring documentation links to the CUE contracts included in the
  standalone distribution. Release delivery carries the authenticated plan
  identity through the existing publisher.
- Application status distinguishes authenticated restore activation from recovery to the prior runtime state. Completed activation no longer asks the owner to activate the same restore again; application-data readback remains explicitly unverified.
- Preserve registered product error codes in CLI JSON failures while keeping
  typed diagnostics private, so external lifecycle runners can identify the
  rejected authority or artifact boundary.

### Highlights

- **Photos and household applications:** Photos Lite disables the machine-learning features whose service it omits, while retaining upload and original download. Home Assistant initializes persistent automation, script and scene files without overwriting existing content. Vaultwarden 1.37.2 supports the current official Bitwarden clients; existing encrypted entries and attachments remain usable after upgrade. Vault owner invitations work with closed registration even without SMTP.
- **Media and Smart Home execution:** Jellyfin and Home Assistant use the regular standalone runtime owner. Jellyfin completes native owner setup and reads an explicitly selected media directory without changing its permissions or allowing library writes. Missing directories are reported instead of being silently created. A fresh Home Assistant onboarding redirect is recognized as reachable while setup remains unfinished.
- **Private AI:** Explicitly selected Ollama and Open WebUI workloads run through the standalone lifecycle with local owner access. Models download only when requested, Ollama remains on a private network, and model files and chats persist across container replacement. The CPU profile declares its memory and storage requirements before installation.
- **Private Git:** Explicitly selected Gitea runs through the standalone owner with private repositories, native HTTPS Git access and persistent repository data and configuration. The first administrator is established before HTTP starts; existing accounts are preserved. Owners can explicitly read a declared application password with `stackkit secrets reveal` from their local custody.
- **Smart Home operating forms:** Home Assistant OS, observed existing instances and preserved imports have explicit workload contracts alongside the container path. Imported installations keep their existing configuration; only fresh installations receive baseline setup intent.
- **Standalone backup and recovery:** Cloud deployments gain the local Kopia runtime. S3 target import creates an opaque, owner-bound Inventory reference; explicit rebind renews configuration authority while preserving the target and credentials. Restores preserve the original file owners and permissions so application databases can reopen their data. Volume activation retains recovery data when cleanup fails.
- **Cloud offsite backups:** The native Kopia runtime connects the owner's S3 target, completes a snapshot and isolated restore, and signs the resulting evidence. Offsite configuration and cache stay separate from the local repository. Disposable verification staging is removed while owner recovery staging is preserved.
- **Modern origin access:** Cloud-held keys can be enrolled by the Home owner through the existing certificate authority. Signed workload admission, per-request revocation and live container bindings protect the Home origin listener. Explicit key replacement preserves revoked-key denial, and Apply resumes older interrupted provisioner upgrades. The complete Home-plus-Cloud path remains in development.
- **Modern site connection:** The native FederationLink runtime adopts an explicitly owner-approved WireGuard interface, limits traffic to declared services and verifies the Home origin with mTLS. Revocation, kernel-enforced expiry and shutdown withdraw access. Creating the underlying WireGuard interface and completing connected Edge publication remain separate work.
- **Modern remote inspection:** Home-signed actions can request remote plan and verify through the existing server over mTLS. The receiver checks the exact plan, target, execution channel and pinned CLI; signed withdrawal and persisted replay handling survive restarts. Remote apply and destroy are not enabled by this release.
- **Owner approval:** The local API can bind a PocketID-authenticated owner approval to one exact remote action, target and short validity window. Browser confirmation and callback custody prevent another browser from taking over the flow. Executing remote mutations remains separate work.
- **Useful support exports:** `stackkit support export` collects bounded, redacted logs and operation receipts into a local file. Interrupted or oversized records produce a clear notice while other diagnostics remain available; existing output files are preserved.
- **More reliable application startup:** Compose preserves literal dollar signs in application settings and commands, and runtime verification uses complete container identities. Basement DNS remains under its existing core owner, allowing Apply to reach authorization without an incorrect missing-module block.
- **Files first owner:** Fresh Cloudreve installations can complete explicitly authorized owner registration. A read-only account check distinguishes a missing account from an existing owner's wrong password before registration is attempted.
- **Reliable generated artifacts:** Interrupted installation transactions clean their own staging through the originally opened directory even if its named path changes; activation still rejects a replaced workspace. Generated authority hashes now match the source bytes distributed by Git on both Windows and Linux.
- **Readable release packages:** One prepared version identifies the release across distributions. Patch numbers range from 0 to 9; development builds use a local source marker. The publisher refuses to replace a released version with another source, and minor-line highlights come from this changelog.

### Upgrade and scope

- Standard Mode remains account-free. These changes use the existing standalone lifecycle and owner custody.
- Existing media libraries remain outside StackKits backups. Application configuration and cache remain writable; the selected media directory must already exist.
- The local Smart Home runtime runs Home Assistant as a container. The separate HAOS and imported-instance contracts do not establish a verified guest installation or hardware setup. Supervisor, MQTT and Zigbee device integration retain their own scope.
- Private AI requires an explicit model download and sufficient capacity for that model. Large model files are excluded from backups; complete AI backup/restore and GPU execution remain unverified. Local inference and chat persistence have been exercised with real Ollama and Open WebUI containers.
- Gitea HTTPS push, clone and repository persistence have been exercised with a real Git client. Both repository data and application configuration belong to its declared backup scope; a complete Gitea recovery cycle, SSH and CI runner integration remain pending. Native Git clients need working DNS and a trusted certificate for the declared route.
- Cloud offsite transport and staged data restoration have been exercised against a real S3-compatible service. Application-consistent Cloud recovery and the complete two-site Modern installation remain in development. Smartphone and desktop client verification remains separate from the exercised application APIs.
- Cloud S3 endpoints require trusted HTTPS. Kopia keeps its native S3 connection credentials in private runtime configuration excluded from backups; support evidence contains opaque custody references.

## [0.24.92](https://github.com/kombifyio/StackKits/releases/tag/v0.24.92) (2026-09-09)

The following notes preserve the previously published release and its exact source association.

### Added

- `stackkit service start|stop|restart|logs` persists owner-signed desired state,
  redacts bounded logs, protects critical control-plane services, and exposes
  the same closed operations through StackAction for enrolled agents.

### Changed

- Application rollout now completes independent components as
  `completed_degraded`, uses declared adapter fallbacks only before an external
  identity is committed, and verifies standalone Compose runtime state.
- Access manifests project desired state, allowed actions, and protected
  evidence references so orchestration UIs consume StackKits authority without
  a Coolify-specific mapping.
- Planner use-case tiles now materialize CUE-declared defaults and explicit
  alternatives; capacity controls use integer CPU/storage steps and 0.5-GiB RAM
  steps without coercing undeclared or off-grid input.

### Fixed

- Keep the shared renderer transaction fixture aligned with the required host, maintenance, and redaction contracts so foundation changes exercise generation authorization instead of failing during compiler construction.
- Published GitHub Release notes now retain the exact private source SHA across
  draft creation, retry, and final changelog-note application, so first-party
  consumers can verify release provenance after publication.
- Public release publication now requires the exact numeric version to exist in
  this changelog. Fast pre-1.0 deliveries can no longer replace user-facing
  notes with a source-SHA placeholder.
- The missing public history for every existing v0.14.x and v0.15.x tag is
  restored, including patch releases that previously existed only as tags or
  GitHub Release objects.
- Coolify, Komodo, and Dokploy now retain an external deployment identity when
  a post-upsert deploy/readiness step fails, preventing a duplicate Compose
  fallback deployment.

**Full Changelog**: https://github.com/kombifyio/StackKits/compare/v0.16.8...v0.24.92

Built from `9c8f24eb2b1f5a22348439b98c529b9a94526c85`.

## [0.24.2](https://github.com/kombifyio/StackKits/compare/v0.23.0...v0.24.2) (2026-09-02)

### Fixed

* Keep release archive validation focused on packaged contents, executables and
  contract integrity; remove obsolete backup lifecycle assertions from publication.
* Keep the guided Basement and Cloud standard recipes explicit through the CUE
  compatibility adapter; native CLI examples supply module selections.
* Include the public backup and application-readiness documentation in release
  archives and remove a link to private release operations from public authoring docs.

### Added

* integrate recoverable Homelab lifecycle and application experience

## [0.23.0](https://github.com/kombifyio/StackKits/compare/v0.22.0...v0.23.0) (2026-09-02)


### Added

* **install:** basement low generate, photos closure, catalog honesty
* **media:** architecture v2 jellyfin workload on standard and high
* **planner:** module-local compute profiles and WebMCP
* **smart-home:** architecture v2 home assistant container workload
* **smart-home:** native MCP client, reverse-proxy baseline, Homelab owner
* **use-case:** agent surface contract and generate handoff
* **webmcp:** add compute-tier planner and CLI handoff


### Fixed

* **delivery:** align catalog dispatch with module verification
* **delivery:** drop hosted snapshot secrets
* **release:** authenticate public projection source

## [0.22.0](https://github.com/kombifyio/StackKits/compare/v0.21.24...v0.22.0) (2026-08-26)


### Added

* **apply:** attest local CPU/RAM/disk inventory before resolve
* **install:** compute-tier graphs and use-case fits
* **plan:** declare core runtime capacity floors
* **plan:** fail-closed runtime capacity admission before Apply


### Fixed

* **apply:** print run-id envelope and resume installer apply
* **ci:** restore deployment standards gate
* **contracts:** restore StackAction check task
* **delivery:** repin shared rollout caller

## [0.21.24](https://github.com/kombifyio/StackKits/compare/v0.21.23...v0.21.24) (2026-08-25)

### Fixed

- Verify a valid managed-service TLS certificate without following or rejecting
  an application's expected HTTPS login redirect.

## [0.21.23](https://github.com/kombifyio/StackKits/compare/v0.21.22...v0.21.23) (2026-08-25)

### Fixed

- Issue managed Cloud Kit certificates with ACME HTTP-01 so the Cloudflare
  gateway can validate origin TLS while normal service traffic remains HTTPS.

## [0.21.22](https://github.com/kombifyio/StackKits/compare/v0.21.21...v0.21.22) (2026-08-25)

### Fixed

- Route managed Cloud Kit registrations through their generated TLS entrypoint
  so public kombify.me service addresses reach the runtime instead of the
  unused cleartext listener.

## [0.21.21](https://github.com/kombifyio/StackKits/compare/v0.21.20...v0.21.21) (2026-08-25)

### Fixed

- Synchronize the prefix-aware Cloud Core renderer identity through the CUE
  source and embedded authority bundles so the address-bound plan resolves and
  generates under the exact published contract.

## [0.21.20](https://github.com/kombifyio/StackKits/compare/v0.21.19...v0.21.20) (2026-08-25)

### Added

- Add a secret-free address-plan and bind contract for managed public service
  names, and render Cloud Core routes from the validated subdomain prefix.

## [0.21.19](https://github.com/kombifyio/StackKits/compare/v0.21.18...v0.21.19) (2026-08-25)

### Fixed

- Canonicalize validated public TLS runtime routes by route identity before
  lifecycle execution, so CUE's serialized set order cannot make a valid
  multi-route Cloud policy fail Apply.

## [0.21.18](https://github.com/kombifyio/StackKits/compare/v0.21.17...v0.21.18) (2026-08-25)

### Fixed

- Let an idempotent Apply reuse ports 80 and 443 only when Docker proves they
  belong to the exact current workspace's Cloud Core Compose definition;
  foreign, stale, and unverified listeners remain blocking.

## [0.21.17](https://github.com/kombifyio/StackKits/compare/v0.21.16...v0.21.17) (2026-08-24)

### Fixed

- Make the Cloud host-security sshd policy the first drop-in evaluated and
  remove its superseded late-order file during Apply, so provider or cloud-init
  defaults cannot keep root key login enabled after hardening.

## [0.21.16](https://github.com/kombifyio/StackKits/compare/v0.21.15...v0.21.16) (2026-08-24)

### Added

- Extend the native access manifest to `stackkit.access-manifest/v3` with CUE-owned application grouping, display names, lifecycle and operational impact, exact runtime identity, and secret-free internal addresses for measured runtime services.

### Changed

- Synchronize the governed public-contract projection with the active `kombify-go-common` v0.4.30 pin so exact-source OSS export remains reproducible.

- Restore the documented latest-commit and cumulative-branch affected-test commands as direct deterministic planner tasks.

- Bind Use Case default and alternative tool selections to the package-local tool registry, including exact registry-key/module-slug identity.

- Focus shared CUE authority changes on the embedded-bundle behavior, renderer compilation, and concrete CUE consumers instead of executing the historical architecture package suite.

## [0.21.13](https://github.com/kombifyio/StackKits/compare/v0.21.12...v0.21.13) (2026-08-22)

### Fixed

* **runtime:** preserve the original shared Apply-request digest when narrowing Owner-approved removal to one exact multi-server placement, so every node-local absence receipt remains correlated to the same verified Apply result.

## [0.21.12](https://github.com/kombifyio/StackKits/compare/v0.21.11...v0.21.12) (2026-08-22)

### Added

* **runtime:** let Owner-approved workload removal select one exact Site/node/execution-channel placement from a verified multi-node Apply result, preserving node-local absence evidence without widening the sealed runtime authority.

## [0.21.11](https://github.com/kombifyio/StackKits/compare/v0.21.10...v0.21.11) (2026-08-22)

### Added

* **runtime:** expose deterministic, hash-bound applied workload identities in the verified Apply summary so optional orchestrators can correlate Owner-approved node-local removal without parsing StackKits-owned Plan state.
* **runtime:** expose the existing owner-approved workload-removal request and terminal absence-result validator as the public `pkg/workloadremoval` contract, with only a deprecated internal compatibility adapter, so pinned cross-repo consumers can verify StackKits evidence without a second implementation.
* **runtime:** persist and optionally emit bounded `stackkit.workload-removal-evidence/v1` for exact terminal absence validation across pinned channels without exporting applied artifact content or changing the existing removal `--json` result.
* **secrets:** add an explicit, idempotent `stackkit secrets materialize` path so an existing standalone homelab can establish owner-bound custody after selecting a new workload without re-running or replacing its initial StackSpec.

### Changed

* **development:** make the affected gate independent of ambient `go.work`, build source-bound current-v2 development binaries, and add a documented CLI rebuild loop.
* **development:** keep shared CUE slices bounded to their changed contract tests plus bundle-drift proof, and compile generated `*_gen.go` projections without replaying unrelated package suites.
* **apply:** run telemetry-collection before Cloud host-security so kombify-operated kits connect Sentry and PostHog as first tools. Tenant spec envelopes apply Sentry DSN and PostHog keys to process environment without writing them into stack-spec.yaml.

### Fixed

* **use cases:** apply the governed empty placement defaults when a StackSpec author selects a workload without a `placement` block, so programmatic consumers no longer need CLI-specific boilerplate.

## [0.21.10](https://github.com/kombifyio/StackKits/compare/v0.21.9...v0.21.10) (2026-08-21)

### Fixed

* **apply:** preserve a non-root key-authenticated execution-channel account before Cloud host-security disables `PermitRootLogin`, so Product Apply can still reach the node after hardening.

## [0.21.9](https://github.com/kombifyio/StackKits/compare/v0.21.8...v0.21.9) (2026-08-21)

### Fixed

* **apply:** install the packages backing the units Cloud host-security enables and the ruleset it loads, so the owner can reach the posture it declares on a stock Ubuntu host instead of failing on absent `nft` and `fail2ban`.
* **apply:** reload only a running sshd and ensure the sshd privilege separation directory, so Cloud host-security hardening holds on a socket-activated Ubuntu host.

## [0.21.8](https://github.com/kombifyio/StackKits/compare/v0.21.7...v0.21.8) (2026-08-21)

### Fixed

* **runtime:** retain the bounded command and process output when Cloud host-security reconciliation fails so a live target names the exact failing unit.

## [0.21.7](https://github.com/kombifyio/StackKits/compare/v0.21.6...v0.21.7) (2026-08-21)

### Fixed

* **cloud:** retain exact runtime-owned public-route health outcomes after validating them against their Cloud core module probes.

## [0.21.6](https://github.com/kombifyio/StackKits/compare/v0.21.5...v0.21.6) (2026-08-21)

### Fixed

* **cloud:** accept the shared `not-configured` observation for the intentionally healthcheck-less socket proxy during exact Cloud core verification.

## [0.21.5](https://github.com/kombifyio/StackKits/compare/v0.21.4...v0.21.5) (2026-08-21)

### Fixed

* **apply:** execute all-local Cloud Kit owners through their exact local router after managed-channel admission, and preserve a digest-verified process adapter's basename for its closed operations mode.

## [0.21.4](https://github.com/kombifyio/StackKits/compare/v0.21.1...v0.21.4) (2026-08-21)

### Fixed

* **apply:** accept dispatcher plan-class metadata on Cloud Kit owners and host-admission so Product Apply no longer fails closed with `health:stackkits-host-admission=executor-failed`.

## [0.21.1](https://github.com/kombifyio/StackKits/compare/v0.18.22...v0.21.1) (2026-08-20)

### Changed

* **kit metadata:** use one CUE and Go metadata schema across Basement, Cloud, and Modern manifests while retaining their intentionally distinct root document kinds; preserve maturity/status through import, API, OpenAPI, and roundtrip hashing.

### Added

* **use cases:** complete all ten first-class CUE package authorities with Vault, Media, draft AI/Dev/Remote, and post-1.0 draft Mail/Game; bind their existing Basement and Cloud Kit roles without inventing a Game default.
* **cloud:** implement the provider-neutral Cloud core runtime, guarded local Product Apply, live Verify observation, and the exact access-manifest v2 projection for base/auth/id/coolify while leaving provider and credential custody in Techstack.

### Fixed

* **cloud:** bind public route-health execution to its Runtime Owner and probe Cloud Hub on its dedicated loopback health listener.
* **access:** reject stale, foreign, or mutated Cloud service projections during Verify and Status readback.
* **release:** treat a missing Release Please PR as expected for derived-version publishes instead of failing after the public GitHub Release already exists.
* **cli:** reject the retired `base-kit` installer argument instead of rewriting it to `basement-kit`.
* **docs:** restore the documented `docs:use-cases:generate` and `docs:use-cases:check` task routes to the existing CUE-derived projection emitter.
* **public export:** include the first-class `use-cases/` CUE authorities in the OSS source distribution.
* **public export:** keep the exported Cloud Kit README independent of the private roadmap tree.
* **release:** keep the Windows exporter and no-tag public sync aligned with the pre-1.0 structural gate after retired test harnesses were removed.
* **docs:** keep the exported historical update-lifecycle notes in English.

### Removed

* **add-ons:** remove every importer-less non-cross-cutting legacy stub: the ten use-case duplicates plus unresolved Authelia and Calendar product definitions. Unimplemented OpenCloud, MQTT/Zigbee, identity, calendar, Mail, Game, AI, Dev, and Remote runtime details remain unclaimed.

## [0.18.22](https://github.com/kombifyio/StackKits/compare/v0.18.14...v0.18.22) (2026-08-18)

### Changed

* **cue:** rename the shared schema package from `base` to `foundation` (`github.com/kombifyio/stackkits/foundation`). Product kits are unchanged.
* **cue:** remove the `#BaseStackKit` alias. Kits extend `#FoundationStackKit`.
* **cli:** reject the retired `base-kit` slug instead of rewriting it to `basement-kit`.
* **release:** ship `foundation/` in the Docker image, public export, and installer. Archives must contain `foundation/`.

### Fixed

* **release:** keep historical CHANGELOG path mentions as text so the public export no longer links to retired `base/*.cue` files.
* **release:** require `foundation/stackkit.cue` in published archives instead of the retired `base/stackkit.cue` path.

## [0.18.14](https://github.com/kombifyio/StackKits/compare/v0.18.13...v0.18.14) (2026-08-15)

### Fixed

* **release:** include every static schema and compatibility document required by the public GoReleaser archives

## [0.18.13](https://github.com/kombifyio/StackKits/compare/v0.18.12...v0.18.13) (2026-08-15)

### Fixed

* **release:** remove deliberately deleted pre-1.0 tests from the public surface policy

## [0.18.12](https://github.com/kombifyio/StackKits/compare/v0.18.11...v0.18.12) (2026-08-15)

### Fixed

* **release:** remove the retired distribution-fingerprint option from both public export implementations

## [0.18.11](https://github.com/kombifyio/StackKits/compare/v0.18.9...v0.18.11) (2026-08-15)

### Fixed

* **verify:** preserve the local Architecture v2 runtime report when an orchestrator-provided release bundle has no downloaded workspace receipt cache
* **apply:** allow resolved public-route health executors to run instead of blocking a valid kit rollout
* **installer:** retain the selected Cloud domain and target the public release repository explicitly
* **release:** remove deleted pre-1.0 test files from the curated public export manifest

## [0.18.9](https://github.com/kombifyio/StackKits/compare/v0.18.8...v0.18.9) (2026-08-15)

### Fixed

* **apply:** expose the bounded leaf cause from failed Product Apply reconciliation so live installer errors reach orchestrator logs

## [0.18.8](https://github.com/kombifyio/StackKits/compare/v0.18.7...v0.18.8) (2026-08-15)

### Fixed

* **apply:** retain bounded Standard execution-channel stderr so orchestrators expose the actual installer failure instead of only `executor-failed`

## [0.18.7](https://github.com/kombifyio/StackKits/compare/v0.18.2...v0.18.7) (2026-08-15)

### Changed

* **development:** remove tests from public sync and release execution, delete the release/public/evidence Node test fleet and affected-planner meta-tests, reduce `mise run check` to shipped builds, and prohibit release-blocking test/guard reintroduction during v0.x
* **renderer:** stop duplicating CUE-owned identifier formats, instance cardinality, generated naming, and daemon metadata equality checks in the Go renderer
* **init:** remove the current-executable release self-bootstrap from local Architecture v2 initialization while retaining explicit install, upgrade, and receipt verification boundaries

### Fixed

* **cloud-kit:** execute resolved HTTP route-health probes instead of permanently blocking Apply with an unbound-executor marker
* **release:** include the shared Use Case identity in public Architecture v2 authority bundles, use one fixture source-list authority in generator and runtime, and refresh canonical fixture plans with the changed readiness semantics
* **docs:** remove public links to the intentionally private Use Case development projection

## [0.18.2](https://github.com/kombifyio/StackKits/compare/v0.18.1...v0.18.2) (2026-08-14)

### Fixed

* **renderer:** accept canonical CUE route ordering while still rejecting duplicate public-edge and public-TLS route identities
* **cloud-kit:** allow unrouted workload health bindings and declare the Immich model-server health command

## [0.18.1](https://github.com/kombifyio/StackKits/compare/v0.18.0...v0.18.1) (2026-08-14)

### Fixed

* **cloud-kit:** keep the Traefik admin API localhost-only in product and public release contracts

## [0.18.0](https://github.com/kombifyio/StackKits/compare/v0.17.0...v0.18.0) (2026-08-14)


### Added

* **dev:** host-native website inner loop task (dev:website)


### Fixed

* **cloud-kit:** own and materialize public TLS routes
* **lifecycle:** drop two operations the standalone registry never had (95p5)
* **tests:** bind the host-admission test to the spec its fixture came from
* **tests:** stop assuming one home node in the Modern fixture (tnoa)

## [0.17.0](https://github.com/kombifyio/StackKits/compare/v0.16.8...v0.17.0) (2026-08-14)


### Added

* **installer,cli:** SUDO_USER-safe kit install; v2 init --use-case/--platform/--enable (nzws.6, nzws.7)
* **installer:** full guided installation to a running homelab (3 modes) (nzws.8, nzws.9, nzws.10)


### Fixed

* **api:** restore Architecture v2 OpenAPI projection parity (isv1)
* **apply:** bind mutation to expected plan hash
* **architecture:** align Cloud targets with realized renderer
* **installer:** bootstrap Docker and storage roots directly; truthful native-v2 credentials (nzws.11, nzws.12)
* **kits:** give cloud-kit a real Cloud identity; enforce YAML/CUE metadata parity (nzws.1, nzws.2)
* **public-surface:** English-only export surface with an enforcing gate (nzws.3, nzws.4)
* **tests:** unrot the plan-shape assertions and run them on CUE changes (dbvm)

## [Unreleased]

- Bind every Use Case Package's default runtime profile to an actually declared profile in the central CUE contract, so invalid new use cases fail at authoring time instead of later in composition.

### Added

- `stackkit service start|stop|restart|logs` persists owner-signed desired state,
  redacts bounded logs, protects critical control-plane services, and exposes
  the same closed operations through StackAction for enrolled agents.

### Changed

- Application rollout now completes independent components as
  `completed_degraded`, uses declared adapter fallbacks only before an external
  identity is committed, and verifies standalone Compose runtime state.
- Access manifests project desired state, allowed actions, and protected
  evidence references so orchestration UIs consume StackKits authority without
  a Coolify-specific mapping.
- Planner use-case tiles now materialize CUE-declared defaults and explicit
  alternatives; capacity controls use integer CPU/storage steps and 0.5-GiB RAM
  steps without coercing undeclared or off-grid input.

### Fixed

- Keep the shared renderer transaction fixture aligned with the required host, maintenance, and redaction contracts so foundation changes exercise generation authorization instead of failing during compiler construction.
- Published GitHub Release notes now retain the exact private source SHA across
  draft creation, retry, and final changelog-note application, so first-party
  consumers can verify release provenance after publication.
- Public release publication now requires the exact numeric version to exist in
  this changelog. Fast pre-1.0 deliveries can no longer replace user-facing
  notes with a source-SHA placeholder.
- The missing public history for every existing v0.14.x and v0.15.x tag is
  restored, including patch releases that previously existed only as tags or
  GitHub Release objects.
- Coolify, Komodo, and Dokploy now retain an external deployment identity when
  a post-upsert deploy/readiness step fails, preventing a duplicate Compose
  fallback deployment.

## [0.16.8](https://github.com/kombifyio/StackKits/compare/v0.16.7...v0.16.8) (2026-08-13)


### Fixed

* authenticate public runtime image pulls

## [0.16.7](https://github.com/kombifyio/StackKits/compare/v0.16.1...v0.16.7) (2026-08-13)


### Fixed

* **ci:** advance StackKits delivery workflow
* **ci:** reconcile StackKits development fleet
* **delivery:** detach pre-1.0 publish completion

## [0.16.1](https://github.com/kombifyio/StackKits/compare/v0.16.0...v0.16.1) (2026-08-12)


### Fixed

* **cloud-kit:** make offsite backup opt-in

## [0.16.0](https://github.com/kombifyio/StackKits/compare/v0.15.9...v0.16.0) (2026-08-10)


### Added

* make StackKit rollout service-controllable


### Fixed

* **release:** close StackKits release preparation
* **release:** preserve exact source provenance in notes
* **release:** tolerate forward-only main advances

## [0.15.9](https://github.com/kombifyio/StackKits/compare/v0.15.8...v0.15.9) (2026-08-10)


### Fixed

* **release:** enforce one normal StackKits release path
* **release:** synchronize StackKits release surfaces

## [0.15.8] - 2026-08-10

### Added

- StackKits now emits an identity-bound, versioned runtime observation for
  services, endpoints, health, probes, freshness, and supporting evidence.
- Structured log listing and retrieval provide redacted, bounded pages with
  digest-bound cursors and explicit truncation metadata.

### Changed

- `apply`, `status`, and `verify` keep machine-readable JSON parseable on
  success, denial, and failure, while MCP results expose structured evidence
  alongside human-readable presentation.

### Fixed

- Process runtimes no longer disappear when apply evidence is unavailable,
  observation freshness uses the authoritative apply timestamp, and run IDs
  remain collision-safe under concurrent execution.

## [0.15.3] - 2026-08-10

### Added

- Architecture v2 catalog projections now expose runtime listeners for
  product-owned application delivery without moving lifecycle authority out of
  StackKits.

### Fixed

- Suffix-free numeric v0.x releases publish as normal GitHub releases and
  advance `releases/latest`.

## [0.15.1] - 2026-08-09

### Fixed

- An idempotent pre-1.0 publisher retry now treats an already-published public
  release as immutable. It validates the exact source/tag but skips SBOM,
  evidence, attestation, and public-trust mutations, preventing regenerated
  Syft documents from invalidating the sealed release-index digests.

## [0.15.0] - 2026-08-09

### Added

- Cloud Kit now resolves a required provider-neutral Cloud core workload for
  `base`, `auth`, `id`, and `coolify`, renders one digest-pinned Compose
  project, and executes it through a closed local runtime owner on an
  externally supplied host.
- Owner-signed Cloud runtime custody stores only service-scoped PocketID,
  TinyAuth, and Coolify material. Provider credentials, server credentials,
  leases, inventory, and provider lifecycle remain outside StackKits.
- Cloud Apply and Verify bind the exact generated artifact, authenticated
  execution channel, nine-service image graph, and five post-apply health
  conditions. The generated access manifest exposes the four Cloud core
  services over the plan-owned public TLS domain.

### Changed

- Cloud Kit's native default generation target is Compose and `cloud-core` is
  a required workload. IONOS, centron, BYO-VPS, and local-host selection remain
  Techstack concerns; StackKits receives only an enrolled host channel.

## [0.14.28] - 2026-08-09

### Added

- Cloud Kit gained a provider-neutral core runtime that renders and operates
  its service set on an already enrolled external host.

### Fixed

- Apply reconciliation preserves the original failure, refreshes external
  recovery evidence, and keeps bounded runner custody attached to the exact
  delivery continuation.
- Release orchestration preserves authoritative publish failures, handles
  ambiguous dispatch results, and uses a bounded hosted-runner recovery path.

## [0.14.19] - 2026-08-06

### Fixed

- Apply reconciliation now preserves the primary lifecycle failure instead of
  replacing it with a secondary cleanup or reconciliation error.

## [0.14.18] - 2026-08-06

### Fixed

- Apply refreshes the resolved plan before reconciliation so recovery uses the
  current authoritative state.

## [0.14.17] - 2026-08-06

### Added

- The public contract export now includes the producer side of backup bindings
  used by application delivery.

### Fixed

- Package changes are included in StackKits delivery publication instead of
  being omitted from the affected release slice.

## [0.14.15] - 2026-08-06

### Fixed

- Compose-backed and externally connected product-owner channels can be
  combined without splitting runtime custody.

## [0.14.14] - 2026-08-06

### Fixed

- Cloud Apply fails closed until its required backup binding is present.

## [0.14.13] - 2026-08-06

### Fixed

- Native Basement services are included in the architecture v2 projection
  consumed by Techstack.

## [0.14.12] - 2026-08-04

### Changed

- Repository standards checks are scoped to StackKits and fail on open P1
  release blockers.
- Core-standard references now resolve to the current canonical workspace
  source.

## [0.14.9] - 2026-08-03

### Added

- Standalone Compose installations can restore backups through the native
  StackKits lifecycle.

## [0.14.8] - 2026-08-03

### Fixed

- Delivery operations use one exact-source synchronization path.

## [0.14.7] - 2026-08-02

### Fixed

- Delivery waits for exact StackKits activation before reporting success.
- Affected feedback stays isolated to the selected source slice.

### Changed

- Fast feedback documentation now describes scope-derived checks instead of a
  repository-wide gate.

## [0.14.4] - 2026-08-02

### Added

- CUE-owned StackAction contracts are generated into the public contract
  bundle.

### Changed

- Runtime actions completed the cutover to the public architecture v2 contract.

### Fixed

- Pre-1.0 delivery uses the maturity-aware source-integrity gate for the exact
  numeric version.

## [0.13.0] - 2026-07-30

> **Fleet and reusable infrastructure lifecycle** with bounded node mutations
> and a third Application Kit on the shared lifecycle platform.

### Added

- Compiler-owned Fleet membership and `add`, `replace`, `drain`, `recover`,
  and `remove` mutation contracts bind exact current/target ResolvedPlans,
  local Owner approval, durable checkpoints, recovery authority, and immutable
  signed evidence.
- Shared plan-only storage allocation, workload data binding, backup source,
  snapshot, restore, and recovery modules are selected by Application Kits
  without gaining provider, credential, target, or multi-server authority.
- Vault with Vaultwarden 1.35.4 is the third native Application Kit. Its exact
  digest-pinned selected-PaaS bundle, parser, executor, Product factory, and
  remote CLI registration reuse the same seven-stage lifecycle and shared
  infrastructure contracts as Photos/Immich and Files/Cloudreve.

### Changed

- Basement Kit and Cloud Kit Definition contracts advance to 5.1.0 and Modern
  Homelab advances to 1.1.0-alpha as all three explicitly admit the optional
  Vault workload.
- CLI, MCP, and State Console consume the same Fleet lifecycle state and
  evidence projection; lifecycle behavior remains in the local StackKits
  owner and Standard Mode remains account-free.

### Fixed

- Stable v0.12-to-v0.13 upgrades inspect and checkpoint the applied generation
  through the exact installed, attested v0.12 binary. The bridge admits only
  the published v0.12 release index, Basement archive, Definition, compiler,
  renderer, and product-authority tuple; v0.13 target generation remains
  governed by the strict current CUE authority.

## [0.12.0] - 2026-07-30

> **Reusable Application Kit lifecycle platform** with one CUE-owned,
> ResolvedPlan-bound contract shared by independent application verticals.

### Added

- A generic seven-stage Application lifecycle now owns install, manage,
  backup, upgrade with explicit migration, restore, drift, and remove
  contracts. Every stage declares its exact phases, registered operation,
  approval policy, and required evidence.
- Durable Owner-private lifecycle state records collision-resistant operation
  identities, structured content-addressed evidence, authority snapshots,
  digest chains, retry and resume state, recovery-required failures, and
  verified recovery completion.
- Files with Cloudreve is the second selected-PaaS application vertical. It
  compiles through the same catalog, renderer, runtime executor, lifecycle,
  health, and evidence contracts as Photos with Immich.
- Native status, the `stackkit_status` MCP operation, and the State Console
  now project the same verified ResolvedPlan and durable Application lifecycle
  evidence.

### Changed

- Selected-PaaS rendering and local execution use a provider-neutral shared
  core with thin Immich and Cloudreve adapters; Immich-specific core lifecycle
  types are removed.
- Runtime topology and application selection are read exclusively from the
  verified ResolvedPlan. Raw StackSpec topology is no longer consulted after
  resolution, while Inventory remains limited to external execution-channel
  custody.
- The bounded Advanced change-set operation now joins the same lifecycle
  evidence model with exact candidate/current plans, checkpoint, pinned
  execution, Owner observation, rollback, and recovery state. Standard Mode
  remains account-free and independent of Techstack.

### Fixed

- Stable v0.11-to-v0.12 upgrades now inspect and checkpoint the applied
  generation through the exact installed, attested v0.11 binary. The bridge
  admits only the published v0.11 compiler, renderer, Definition, semantic
  authority, Basement archive, and release-index tuple; normal v0.12 target
  generation and mutation remain governed by the strict v0.12 CUE authority.

## [0.11.0] - 2026-07-30

> **Family Photo Vault reference vertical** across one CUE-owned lifecycle and
> the common standalone operation surface.

### Added

- The Photos use-case package now declares the complete install, manage,
  backup, upgrade, restore, drift, and remove lifecycle with exact registered
  operation identities, supported standalone surfaces, approval policy, and
  bounded evidence classes.
- `stackkit.remove` is the fourteenth standalone operation. CLI, MCP, coding
  agent, Installer discovery, and State Console all project the same
  destructive, Owner-approved workload-removal contract.
- Native Architecture v2 workload removal recovers the exact sealed request
  from successful Apply custody, selects one applied ResolvedPlan workload,
  binds a five-minute local Owner signature to its plan, runtime owner,
  artifact, Site, node, and execution channel, and persists content-addressed
  request and absence evidence.
- Selected-PaaS removal uses a distinct, bounded protocol over the existing
  authenticated executable-digest-pinned Standard execution channel. It
  accepts neither provider lifecycle nor a fresh placement decision and
  validates exact runtime-owner readback before reporting success.

### Changed

- The Family Photo Vault documentation and agent guidance now describe the
  account-free Standard Mode reference flow. Techstack Advanced dispatch and
  compatibility evidence remain independent optional programs.
- Exact-v0.6 whole-deployment removal remains available only on its historical
  compatibility path. Canonical Architecture v2 rejects legacy `--force` and
  `--purge` authority and requires an exact `--workload`.

## [0.10.0] - 2026-07-30

> **Unified standalone operations** behind one exact CLI/MCP contract, with
> the StackKits State Console remaining a review and approval adapter.

### Added

- A canonical standalone Operations registry now owns Init, Validate, Resolve,
  Generate, Plan, Apply, Verify, Status, Logs, Backup, Restore, Upgrade, and
  Drift identities, command paths, mutation metadata, and approval policy.
  The public CLI and native MCP connector bind the same registry; Backup,
  Restore, Upgrade, Drift, native Status/Logs, Validate, and Verify now have
  full MCP parity through the exact same-build sibling CLI.
- The native MCP connector is read-only by default. Every mutating operation
  now requires explicit write opt-in, the exact registered operation identity,
  and explicit local Owner approval before the CLI can be invoked. The State
  Console renders these registered contracts, requests governed approval, and
  never invokes Apply directly.

- Architecture v2 Foundation host hardening now supports Alpine/OpenRC with a
  canonical daily stable-repository upgrade job, active `crond`, and the same
  governed sysctl evidence used by apt hosts.

- `stackkit host attach-conformance` atomically attaches an exact
  `ExternalHostBinding` and matching `HostConformanceReceipt` to one Inventory
  node before canonical plan generation. Workspace escapes, malformed JSON,
  unknown nodes, and post-generation attachment fail closed.

### Fixed

- Alpine VM installation now includes `curl`, which is the exact binary used
  by the governed Host-routed HTTP service verification phase.

- Regenerated the Architecture v2 product and contract-fixture authorities,
  distribution pin, and canonical plans for the Alpine-capable Foundation
  security-baseline contract hash.

- Alpine VM evidence now derives the closed `kvm` virtualization class from
  QEMU/KVM DMI vendor data when `systemd-detect-virt` is unavailable.

- Proxmox OS-matrix clones now disable implicit cloud-init package upgrades so
  the graded install phase runs against the booted kernel and its matching
  modules, including Alpine nftables support.

- Alpine host installation now waits for the OpenRC-managed Docker daemon with
  a bounded 30-second readiness loop before grading Docker and Compose v2.

- Alpine 3.24 Proxmox provisioning now matches cloud-init's exact JSON-encoded
  `scripts_user`/`runcmd` error instead of looking for a non-existent standalone
  JSON field.

- Native Architecture v2 Apply now resumes one exact journaled
  `ProductApplyReconcileRequiredError` through the service-owned recovery
  authority. Only the typed non-empty request digest from the original Apply is
  accepted; unrelated failures remain fail-closed and no provider authority is
  introduced. Persistent reconciliation failures now expose only deterministic
  verified executor/runtime/health contract references and closed
  `FailureCode` pairs; opaque step hashes, adapter output, socket paths, and
  provider data remain private.

- The protected OS matrix now creates native v2 intent with
  `init --owner-source=local` and proceeds directly to generation. It no
  longer invokes current binaries with rejected v0.6 flags or restores the
  removed StackKits host-preparation authority; the exact local StackKit Server
  image is built inside the bounded Generate phase. The protected lab harness
  installs and verifies Docker prerequisites explicitly through apt on
  Ubuntu/Debian or apk/OpenRC on Alpine before installing Candidate bytes.
  Generation also uses the native transactional `stackkit generate` contract
  without the retired `--context` and `--force` switches.
  Exact matrix Candidate binaries now embed the explicit v0.10 `-devel`
  SemVer, source SHA, and commit timestamp through the same version fields as
  release builds; evidence no longer claims a stale nearest Git tag, and
  unreleased candidates remain on the narrowly recognized development path.
  Ubuntu/Debian host prerequisites now install and verify the separately
  packaged Compose v2 plugin before any Candidate lifecycle phase; Alpine
  verifies its existing `docker-cli-compose` plugin through the same command.
  Candidate attestation now validates the same nine-phase native v2 chain as
  the OS-matrix bundle and no longer requires the removed StackKits-owned
  `prepare` phase.
  Debian 12/13 host compatibility now installs Engine and Compose v2 from
  Docker's official signed apt repository because Bookworm does not publish
  Ubuntu's `docker-compose-v2` package name.
  Alpine Proxmox targets now accept only the exact known OpenRC cloud-init
  warning caused by Proxmox's generated `systemctl enable --now
  qemu-guest-agent` command, and still require the boot-finished marker,
  running Guest Agent/SSHD services, and an ED25519 host key.

## [0.9.1] - 2026-07-28

### Fixed

- Every product kit now materializes absolute host storage roots. `#StackSpecV2`
  defaulted `storage` to an empty object, and that empty default won over
  unifying with `#StorageIntentV2`, so a kit authoring `storage: {}` shipped a
  spec with no roots at all. `cloud-kit` and `modern-homelab` both did, and
  `stackkit validate` therefore rejected the CLI's own `stackkit init` output
  with `resolvedPlan.storage.hostRoots.dataRoot: requires an absolute host
  storage root`. Only `basement-kit`, which spells the roots out by hand, was
  unaffected.

## [0.9.0] - 2026-07-28

> **Modern Homelab and optional orchestration** over the stable, standalone
> v0.8 StackKits lifecycle.

### Added

- Modern Homelab resolves an explicit Home-and-Cloud topology with local Owner
  authority, Owner-specific federation projections, and governed warm-standby
  placement without restoring HA as a separate Kit.
- Signed execution-channel bundles and the digest-pinned process executor
  provide an offline-verifiable boundary for Techstack Advanced Day-2 and RIL
  operations. Inventory carries neither credentials nor transport endpoints.
- Advanced Terramate change sets can be applied through the published CLI with
  mandatory capability, Owner, checkpoint, rollback, and verification
  authority.
- The public release workflow records an exact Modern terminal receipt from
  the bounded live phase before stable publication.

### Changed

- v0.8.0 remains the stable standalone Basement baseline. Standard local
  install, Apply, verify, upgrade, backup, restore, and drift operations remain
  account-free and do not require Techstack or Kombify Cloud.
- Techstack remains an optional orchestrator UI, configuration unifier, and
  RIL dispatcher over pinned public StackKits artifacts and structured
  results; it does not become local lifecycle or Owner authority.

### Fixed

- Advanced drift-reconcile denials now expose their stable machine-readable
  reason code before rendering or lifecycle side effects.
- Execution-channel verification canonicalizes and re-seals runtime requests
  before comparing their governed digests.

### Release evidence

- Stable publication requires the exact source, public export, immutable
  archives, release notes, and Modern terminal receipt to agree before the
  public release is finalized.

## [0.8.0] - 2026-07-27

> **Stable standalone OSS lifecycle** for an account-free, single-node
> Basement homelab managed end to end through the public `stackkit` CLI.

### Added

- Local CUE, the canonical ResolvedPlan, Owner custody, and lifecycle evidence
  are the authoritative Stack state. `stackkit init --owner-source=local`
  establishes the local Owner identity and its PocketID, TinyAuth, and step-ca
  binding without requiring Kombify Cloud or Techstack.
- Attested GitHub release indexes provide the public distribution authority for
  install, offline verification, and explicit stable, beta, edge, or exact
  SemVer resolution.
- The default Basement workflow renders and operates the host and Docker
  baseline, local ingress, PocketID, TinyAuth, step-ca, Coolify, Hub, and their
  verification endpoints through `init`, `validate`, `generate`, `apply`, and
  `verify`.
- Standard upgrade, backup, staged restore activation, explicit crash recovery,
  and read-only drift detection use the local Owner authority and signed
  lifecycle evidence. `stackkit drift reconcile --mode standard
  --owner-approve` creates mandatory Kopia and executor-state rollback
  checkpoints before generate, Apply, and Verify.
- Offline Advanced capabilities, Owner-pinned trust bundles, deterministic
  Terramate generation, and signed change-set creation establish the optional
  integration boundary for a Techstack orchestration UI without adding Cloud
  authority to the standalone lifecycle.

### Changed

- Techstack is an optional consumer of pinned public StackKits artifacts,
  structured command results, and lifecycle events. Kombify Cloud may provide
  convenience identity sync, but neither service is required for local
  ownership or standard Day-1 and Day-2 operations.
- The public CLI and release surface are structurally separated from private
  publisher, Admin API, database, internal-host, and service-secret paths.

### Fixed

- Kopia repository passwords now enter the fixed local backup executor only
  through sensitive stdin and a child-process environment, avoiding the
  terminal-only prompt that blocked the exact published-archive restore proof.

### Release evidence

- Stable publication requires the exact published `v0.8.0-beta.5` archive to
  install, Apply, Verify, upgrade to the exact candidate, detect drift, and
  preserve the independently proven activation rollback anchor. Archive,
  release index, SPDX SBOM, and GitHub-OIDC attestations remain fail-closed.
- Missing Advanced capability is exercised as a structured denial before
  rendering or lifecycle side effects.

### Known limitations

- v0.8.0 supports the governed single-node Basement path. Multi-node rolling
  upgrades, Photos, Vault, Files, and the broader Modern Homelab profile remain
  v0.9 scope.
- Terramate change-set Apply, Advanced reconcile, coordinated Advanced
  rollback, and restore drills remain unavailable. Standard Apply, upgrade,
  backup, restore, drift detection, and Owner-approved standard reconcile are
  account-free.
- Provider credentials, server provisioning, and host lifecycle remain outside
  StackKits and may be orchestrated by Techstack.

## [0.8.0-beta.6] - 2026-07-28

### Fixed

- Public release-index asset URLs now retain GitHub's repository casing, and
  standalone resolution treats GitHub owner and repository casing
  equivalently.
- Stable Day-2 proof mirrors the attested trusted-root URL in its offline
  release fixture and exercises the candidate CLI's fail-closed Advanced
  change-set denial using the canonical StackSpec.

## [0.8.0-beta.5] - 2026-07-27

> **Offline Advanced-Mode and restore-evidence beta** for deterministic
> Terramate change sets, Owner-controlled local trust, and the exact-archive
> activation/crash-recovery proof required before stable v0.8.

### Added

- `stackkit.advanced-capability/v1` is verified fully offline against injected
  Ed25519 trust, with strict canonical JSON, stack/Owner/operation scope,
  validity, maximum 30-day lifetime, and stable fail-closed denial codes.
- `stackkit advanced trust import` pins and validates a public-key-only trust
  bundle before storing an Owner-signed private record; `trust inspect`
  re-verifies custody and exposes only non-secret issuer/key metadata.
- `terramate` is a native CUE generation target. Basement renders deterministic
  Terramate stacks over the existing OpenTofu modules without adding provider,
  credential, account, or Cloud authority.
- `stackkit advanced change-set create` verifies local Owner custody, trust,
  capability, baseline, candidate, and output scope before temporary files or
  rendering. It persists an Owner-signed, content-addressed change set without
  invoking Terramate, OpenTofu, Docker, Techstack, or a network service.
- The public release workflow has a separate exact-live-release restore proof.
  It verifies the published archive, release index, SBOM, and attestations,
  forcibly interrupts an Owner-approved activation, rejects concurrent
  mutation, proves conservative explicit rollback, then completes a second
  activation plus Owner/service verification.

### Fixed

- Restore validation and volume-copy helpers now override the pinned Kopia
  image entrypoint explicitly, so the required restricted shell command is
  executed consistently by the live activation runtime.

### Known limitations

- The restore proof is implemented in the release workflow but remains
  unverified until it passes against the published `v0.8.0-beta.5` archive.
- Terramate change-set apply, Advanced reconcile, coordinated rollback, and
  restore drills remain unavailable; the implemented Advanced surface stops at
  offline verification, local trust, deterministic rendering, and signed
  change-set creation.

## [0.8.0-beta.4] - 2026-07-27

> **Live restore beta** for owner-approved activation of staged Kopia data,
> durable crash recovery, and a release path whose only long gate is the exact
> published-archive runtime test.

### Added

- Local lifecycle mutations now share one owner-signed, hash-chained journal
  and exclusive workspace authority across config persistence, generation,
  Apply, and upgrade. Upgrade child processes join only their exact
  executable-bound phase through a one-use nonce; ordinary commands never
  implicitly resume an interrupted operation.
- `stackkit upgrade --recover <operation-id>` performs explicit recovery of
  an interrupted standard upgrade. Ambiguous already-claimed child phases fail
  closed, and rollback removes any operation-scoped success proof before
  restoring the prior runtime.
- `stackkit backup restore activate <restore-result-id>` promotes one verified,
  owner-signed staged restore into the exact Basement volumes derived from the
  current CUE ResolvedPlan and generation manifest. It creates a mandatory
  safety snapshot before stopping the verified Compose project.
- `stackkit backup restore recover <operation-id> --rollback` explicitly
  restores every possibly changed live volume from deterministic rollback
  volumes, starts the exact verified Compose artifact, and verifies services
  plus the PocketID Owner binding before closing the signed journal.

### Changed

- Release attestation verification now checks up to six subjects concurrently
  (`--jobs 1..8`) while retaining six retries per subject and failing the whole
  command on any rejection.
- The public trust/runtime workflow is dispatched only after the publisher has
  finalized and verified the immutable draft evidence, removing the tag-push
  race and its fixed polling window without weakening draft, digest,
  attestation, or runtime gates.
- POSIX private lifecycle custody now accepts only `0700` directories or
  `0600` regular files and continues to reject links and irregular paths.
- Pull requests now run only the affected compile/contract gate and
  changed-content secret scan. Container image publication is asynchronous;
  release trust remains bound to archive, SBOM, index, attestation, and the
  published-archive runtime proof.
- Native backup configure, snapshot, and staging restore operations now share
  the same exclusive local lifecycle mutation authority as generate, Apply,
  drift reconcile, upgrade, and restore activation.

### Known limitations

- Stable `v0.8.0` still requires the exact `v0.8.0-beta.4` public archive to
  prove interrupted activation rollback and successful activation on a fresh
  Ubuntu Basement installation.
- Terramate change sets and offline verification of Techstack-issued Advanced
  capabilities remain the final Advanced-Mode implementation slice.

## [0.8.0-beta.3] - 2026-07-27

> **Transactional upgrade beta** for exact target Apply/Verify and honest
> executable runtime rollback. Live data activation and crash recovery remain
> explicit stable blockers.

### Added

- Non-dry-run `stackkit upgrade` now performs the verified target inspection,
  requires an already configured and crash-consistent local Kopia repository,
  creates a Kopia snapshot with an owner-signed anchor and a content-addressed
  executor-state recovery checkpoint, and only then installs the verified
  target release. Every invocation persists a fresh attempt identity and never
  silently resumes a target-only prior snapshot; recovery uses the release
  receipt bound to the verified Apply result, not the inspecting CLI version.
  The snapshot source exposes only the exact Compose-derived StackKits-managed
  volume allowlist and never the whole Docker volume root.
  Missing or malformed checkpoint identifiers fail before installation.
- The standard upgrade transaction now executes the canonical binary extracted
  from the reverified installed target, requires its real generated Plan and
  manifest to equal the prior shadow inspection, applies, and strictly binds
  live verification to the target release receipt, Owner, Apply evidence, and
  runtime before writing an exclusive success marker. Before target mutation it
  verifies an isolated Kopia restore staging result. Target failure restores
  the captured StackSpec and optional Inventory, executes the exact captured
  prior binary through generate/apply/verify, and reports
  `runtime-restored,dataStaged` without claiming that staged data became live.
  `stackkit.upgrade-transaction/v1` results and
  `stackkit.upgrade-event/v1` JSONL events contain only secret-free authority
  references.

### Known limitations

- Automatic rollback restores and verifies configuration and runtime, but the
  verified Kopia restore remains isolated in staging. Managed-volume cutover,
  application boot from restored data, crash-resume, and exact released-archive
  upgrade/rollback evidence remain required before stable v0.8
  upgrade/rollback support can be claimed.
- A second exact current-authority check immediately before target generation
  narrows the concurrent-writer window but does not close it. Upgrade and
  independent Apply/config mutation still need one shared lifecycle lock and
  crash-resume protocol before stable v0.8 can claim concurrent-writer safety.

## [0.8.0-beta.2] - 2026-07-27

> **Standalone boundary correction beta** for the native v2 CLI, local Owner
> custody, public bootstraps, and fast release feedback.

### Changed

- `stackkit generate` is now exclusively the native ResolvedPlan renderer in
  current source. StackSpec v1 fails with explicit migration guidance before
  lifecycle state or output writes, including exact-v0.6 compatibility builds.
- Basement and Cloud public installers now perform only release installation,
  local-Owner `init`, and read-only `validate`. Host preparation, generation,
  plan review, and Apply remain explicit operator steps.
- Cloud Kit now publishes its own CUE-owned local Owner binding. CLI, MCP, and
  agent install plans request local PocketID/step-ca Owner custody without
  creating Basement-specific runtime secrets for Cloud.
- Native MCP exposes individual exact-sibling-bound v2 lifecycle actions; the
  compatibility prepare/update/combined-rollout process actions are retired.
- Fast-Affected compiles production-tagged live-test sources without executing
  target-dependent suites. Exact release-archive installation and runtime E2E
  remains the blocking product test.
- Pre-trust archive validation is limited to structure, executability, and
  public CLI contracts. Native lifecycle execution runs once after the release
  index and attestations exist, against the exact published Basement archive,
  avoiding an impossible dependency on an unpublished release.
- Runtime evidence now derives the GoReleaser archive filename from the
  receipt SemVer without the tag-only `v` prefix.
- Intentional republish deletes a guarded stale draft before moving the public
  tag, and the public trust workflow accepts draft evidence only for its exact
  tag commit recorded by the canonical `release.commit` field.

### Removed

- The unreachable monolithic v1 Go renderer, legacy generator coverage
  inventory, dead static-secret writers, obsolete generator goldens/matrices,
  the MCP rollout macro, and five v0.4 public-installer evidence tests.

### Security

- Native and public Cloud bootstraps cannot silently omit local Owner custody.
- Public bootstrap scripts no longer mutate host prerequisites or silently
  Apply workloads.
- The public CLI dependency/binary boundary and structural OSS export remain
  fail-closed against private clients, internal hosts, and forbidden
  environment names.

### Known limitations

- Stable `v0.8.0` remains blocked on transactional upgrade/rollback, live
  restore cutover, standard drift reconciliation, and capability-gated
  Terramate Advanced evidence.
- Modern Homelab/HA and opt-in Photos, Vault, and Files remain v0.9 scope.

## [0.8.0-beta.1] - 2026-07-26

> **First standalone OSS lifecycle beta** for a provider-free, single-node
> Basement homelab managed by the public `stackkit` CLI.

### Added

- The canonical free workflow:
  `stackkit init --owner-source=local -> validate -> generate -> apply -> verify`.
- Local Ed25519 Owner custody, local step-ca trust material, and a signed Owner
  binding that links the stable `ownerRef` to the PocketID subject and
  certificate without exporting private keys.
- Deterministic native-v2 Basement generation and local Compose Apply/Verify
  for the host and Docker baseline, ingress, PocketID, TinyAuth, step-ca,
  Coolify, Hub, health, and verification endpoints.
- Account-free GitHub Release resolution for explicit SemVer and the `stable`,
  `beta`, and `edge` channels, with atomic installation under
  `.stackkit/releases/`.
- A deterministic `stackkits-release-index/v1`, exact SPDX SBOMs, GitHub-OIDC
  archive attestations, and a separately attested release index. The CLI
  verifies the index before parsing it and caches the index, bundle, trusted
  root, archive, SBOM, and receipt for offline re-verification.

### Changed

- Local CUE intent, the canonical ResolvedPlan, local Owner custody, and local
  lifecycle evidence are authoritative. GitHub Releases are the public
  distribution authority.
- Techstack is an optional Orchestrator UI, RIL/Advanced Day-2 dispatcher, and
  configuration unifier. It consumes pinned public StackKits binaries and
  versioned JSON/JSONL contracts; it is not required for standard lifecycle
  operations.
- Kombify Cloud is an optional convenience lane for account-backed user/group
  projection into PocketID/TinyAuth. Cloud sync cannot replace or mutate the
  locally asserted Owner authority, and StackKits stores no Cloud credential.
- Publisher/Admin operations are excluded from the public `stackkit` binary
  and public export.

### Security

- Release archives, SBOMs, the release index, trusted-root material, Owner
  evidence, and PocketID/step-ca bindings fail closed on digest, identity,
  subject, predicate, or signature substitution before installation or Apply.
- The public release workflow keeps every release as a draft until it has
  attested the exact archive set and retained a bounded standalone Basement
  runtime receipt. Recorded runtime traffic permits only GitHub (or the
  hermetic GitHub fixture) and local services; Kombify-controlled hosts are
  forbidden.

### Known limitations

- `v0.8.0-beta.1` is the mandatory single-node Basement path. Photos, Vault,
  Files, Modern Homelab/HA, and multi-node rolling upgrades remain targeted at
  v0.9 or later.
- The stable `v0.8.0` release remains blocked until the standard Day-2
  upgrade/snapshot/rollback/drift lifecycle and capability-gated Terramate
  Advanced Mode are complete.
- Provider creation, credentials, and server lifecycle remain outside
  StackKits and belong to Techstack or another external host owner.

## [0.7.16] - 2026-07-24

> **Stable v0.x Modern outbound-control Runtime patch**, shipped with Basement
> Kit, Cloud Kit, and Modern Homelab as the three public release families.

### Added

- A provider-free, node-local Modern outbound-control-agent Runtime that binds
  the exact CUE action contract, performs bind/reconcile/verify, and records
  fresh, digest-bound evidence for every selected Home and Cloud node.

### Changed

- `stackkits-federation-control-agent-runtime` is now v1.1.0, executable and
  `apply-ready` for its exact generated Runtime and Health target.
- Modern Homelab remains included as its own Preview family in every public
  archive set; this change does not introduce a fourth HA Kit.

### Security

- Sealed requests, immutable artifacts, Site/node/channel bindings, action
  TTLs, signatures, nonces, resolved-plan hashes, idempotency and approval
  requirements are revalidated before Operations run.
- Readback rejects inbound Cloud-to-Home authority, general LAN reachability,
  stale or substituted observations, and loss of local autonomy or
  fail-closed cross-Site session behavior. Transport, endpoints, credentials,
  providers, leases and discovery remain external custody.

### Known limitations

- Modern Homelab remains Preview: backup, observability, policy and partition
  Runtime owners are separate outstanding slices.
- Candidate, device, provider, browser and compatibility evidence remains
  `pending/unverified` for this v0.x release.

## [0.7.15] - 2026-07-24

> **Stable v0.x Cloud offsite-backup Runtime patch**, shipped with Basement
> Kit, Cloud Kit, and Modern Homelab as the three public release families.

### Added

- A provider-free, node-local Cloud offsite-backup Runtime that binds an exact
  opaque backup target and custody attestation, removes obsolete bindings,
  verifies a fresh backup plus restore/readback, and durably commits evidence.
- Shared request contracts that recompute requirement, binding, and projection
  hashes and recheck the maximum-24-hour binding at the actual invocation
  instant.

### Changed

- `stackkits-cloud-offsite-backup-runtime` is now v1.1.0, executable, and
  `apply-ready` for its exact generated Runtime and Health target.
- Current v2 node-local Cloud renderer contracts use exact registered versions,
  placements, and compiler input projections.
- Basement Kit, Cloud Kit, and Modern Homelab remain included as dedicated
  Linux amd64/arm64, macOS amd64/arm64, and Windows amd64 archives plus the
  full StackKits bundle. Modern Homelab remains explicitly Preview.

### Security

- Missing, expired, widened, substituted, partial, stale, future,
  non-monotonic, state-digest-mismatched, or custody-digest-mismatched
  authority and evidence fails closed.
- Provider selection, accounts, regions, buckets, endpoints, credentials,
  leases, resource IDs, target lifecycle, and transport remain outside
  StackKits authority.

### Known limitations

- Modern Homelab remains Preview until its remaining control, policy,
  partition, backup, observability, and live-evidence owners graduate.
- Candidate, device, provider, browser, and compatibility evidence remains
  `pending/unverified` for this v0.x release.

## [0.7.14] - 2026-07-24

> **Stable v0.x Cloud Public-Edge Runtime patch** for both Cloud Kit and the
> Cloud Site of Modern Homelab.

### Added

- A provider-free node-local Public-Edge Runtime that applies the exact
  compiler-owned route set, removes obsolete routes, verifies the complete
  backend and Health-gate closure, and durably commits digest-bound evidence.
- Fresh monotonic Apply, reconcile, verify, and evidence-custody observations
  bound to the sealed request, immutable artifact, Site, node, execution
  channel, and provider/module/Health authority.

### Changed

- `stackkits-cloud-public-edge-runtime` is now v1.1.0, executable, and
  `apply-ready` for the exact generated Runtime and Health targets.
- Cloud Kit and Modern Homelab no longer retain the Public-Edge module or
  Runtime-owner blockers; their independent remaining blockers are unchanged.
- Public Edge remains confined to the child chain delegated by Cloud host
  security's default-deny parent firewall.
- Basement Kit, Cloud Kit, and Modern Homelab remain included as dedicated
  Linux amd64/arm64, macOS amd64/arm64, and Windows amd64 archives plus the
  full StackKits bundle.

### Security

- Partial, stale, future, non-monotonic, unauthorized, target-substituted,
  state-digest-mismatched, and custody-digest-mismatched evidence fails closed.
- DNS mutation, certificate issuance, credentials, endpoints, provider
  resources, leases, and server lifecycle remain outside StackKits authority.

### Known limitations

- Cloud Kit remains Apply-blocked by its independent offsite-backup Runtime.
- Modern Homelab remains Preview until its remaining control, policy,
  partition, backup, observability, and live-evidence owners graduate.
- Candidate, device, provider, browser, and compatibility evidence remains
  `pending/unverified` for this v0.x release.

## [0.7.13] - 2026-07-24

> **Stable v0.x Cloud host-security Runtime patch** for both Cloud Kit and the
> Cloud Site of Modern Homelab.

### Added

- A provider-free node-local Runtime that applies and reconciles the Cloud host
  firewall, applies the internet-host hardening baseline, verifies exact fresh
  readback, and durably commits digest-bound evidence.
- A closed CUE-owned firewall and hardening policy shared by Cloud Kit and the
  Cloud node of Modern Homelab.

### Changed

- `stackkits-cloud-host-security-runtime` is now v1.1.0, executable, and
  `apply-ready` for the exact generated Site/node Runtime and Health targets.
- Host firewall ownership is separated from Public Edge: the default-deny
  parent ruleset delegates only the declared public-service child chain.
- Modern Homelab remains included as dedicated Linux amd64/arm64, macOS
  amd64/arm64, and Windows amd64 archives plus the full StackKits bundle.

### Security

- Missing, stale, future, substituted, or digest-mismatched operation and
  evidence observations fail closed.
- Provider resources, leases, credentials, endpoints, transport, and server
  lifecycle remain outside StackKits authority.

### Known limitations

- Modern Homelab remains Preview until its remaining control, policy,
  partition, backup, observability, and live-evidence owners graduate.
- Candidate, device, provider, browser, and compatibility evidence remains
  `pending/unverified` for this v0.x release.

## [0.7.12] - 2026-07-24

> **Stable v0.x Modern Homelab installer patch** that makes the third public
> StackKit installable through the same public release path as Basement and
> Cloud.

### Fixed

- `install.sh modern-homelab` now selects the dedicated
  `stackkits-modern-homelab` archive instead of rejecting the Kit.
- The default public-catalog and explicit `all` install paths now stage
  `modern-homelab` alongside `basement-kit` and `cloud-kit` under
  `~/.stackkits`.
- The generated `install.stackkit.cc` script and installer regression contract
  carry the same three-Kit selection.

### Known limitations

- Modern Homelab remains Preview until its remaining control, policy,
  partition, backup, observability, and live-evidence owners graduate.
- Candidate, device, provider, browser, and compatibility evidence remains
  `pending/unverified` for this v0.x release.

## [0.7.11] - 2026-07-24

> **Stable v0.x Modern Homelab backend-Health patch** that verifies the exact
> Cloud-edge-to-Home workload path while retaining all three StackKit release
> families.

### Added

- Compiler-derived, address- and credential-free HTTP/TCP Health probes for
  executable Modern bridge publications.
- Exact fresh backend readback for every declared `{nodeRef, instanceRef}`
  Home origin.

### Changed

- `stackkits-bridge-publication-runtime` is now v1.2.0 and owns the
  publication's edge-to-origin Health verification.
- The canonical Immich publication no longer carries
  `health-gate-not-executable`.
- Modern Homelab continues to ship as dedicated Linux amd64/arm64, macOS
  amd64/arm64, and Windows amd64 archives plus the full StackKits bundle.

### Security

- Missing, additional, foreign, stale, unhealthy, or target-substituted
  backend evidence fails closed.
- Apply and obsolete-removal observations cannot satisfy the Health gate.
- Endpoints, DNS, certificates, credentials, transport implementation,
  provider lifecycle, leases, discovery, and general LAN access remain outside
  StackKits.

### Known limitations

- HTTPS backend Health remains contract-only until an executor-private binding
  supplies SNI, peer identity, and trust roots.
- Modern Homelab remains Preview until its remaining control, policy,
  partition, backup, observability, and live-evidence owners graduate.
- Candidate, device, provider, browser, and compatibility evidence remains
  `pending/unverified` for this v0.x release.

## [0.7.10] - 2026-07-24

> **Stable v0.x Modern Homelab federation-link runtime patch** that makes the
> provider-free Home/Cloud link boundary executable while retaining all three
> StackKit release families.

### Added

- One authenticated Product Runtime owner for each exact compiler-selected
  Modern Home and Cloud node.
- Closed establish, obsolete-removal, and verify operations with fresh
  node-local Runtime and Health evidence.
- Strict validation of the compiler-owned link requirement and the external
  fabric receipt, including opaque custody references and a maximum 24-hour
  validity window.

### Changed

- `stackkits-federation-link-runtime` is now v1.1.0, `apply-ready`, and emits
  one immutable artifact per selected Home or Cloud node.
- Runtime-only bridge gaps no longer block deterministic generation. Modern
  generation is ready; Apply remains fail-closed on the missing external
  binding and the independent control-agent, policy, partition, backend-Health,
  backup, observability, and other unbound owners.
- The obsolete overlay and device-verifier readiness blockers are retired
  only where their exact Product owners are already executable and bound.
- Modern Homelab continues to ship as dedicated Linux amd64/arm64, macOS
  amd64/arm64, and Windows amd64 archives plus the full StackKits bundle.

### Security

- The executor revalidates the sealed request, immutable artifact, Site, node,
  execution channel, requirement/binding hashes, and
  `issuedAt <= now < validUntil` immediately before mutation.
- Readback must prove authenticated peers, declared flows only, default deny,
  local autonomy, no default route, no broad or private-subnet advertisement,
  no general LAN reachability, and no inbound Cloud-to-Home authority.
- Fabric implementation, endpoints, credentials, provider resources, leases,
  server-provider lifecycle, and discovery remain outside StackKits.

### Known limitations

- Modern Homelab remains Preview until its remaining control-agent,
  backend-Health, policy/partition, backup, observability, and live-evidence
  owners graduate.
- Candidate, device, provider, browser, and compatibility evidence remains
  `pending/unverified` for this v0.x release.

## [0.7.9] - 2026-07-24

> **Stable v0.x Modern Homelab publication-runtime patch** that turns the
> exact Cloud-side publication handoff into an authenticated node-local owner
> while retaining all three StackKit release families.

### Added

- One provider-free Product Runtime registration for each exact
  compiler-selected Modern Cloud edge node.
- Closed apply, obsolete-removal, and verify operations for the generated
  publication set, with fresh postcondition evidence.
- Exact readback for the public host/path/methods, access and rate-limit
  policy, TLS posture, origin identity, backend module/unit/node/instance,
  data binding, and independent Health-gate reference.

### Changed

- `stackkits-bridge-publication-runtime` is now v1.1.0, `apply-ready`, and
  materialized as one immutable artifact per Cloud edge node.
- The former Cloud-side publication `runtime-owner-unbound` blocker is
  retired. Executable backend service Health remains an independent gate.
- Modern Homelab continues to ship as dedicated Linux amd64/arm64, macOS
  amd64/arm64, and Windows amd64 archives plus the full StackKits bundle.

### Security

- The executor validates the sealed request and immutable artifact, then binds
  request/artifact digests, Site, node, execution channel, and one trusted UTC
  evaluation time before any operation runs.
- DNS mutation, certificate issuance, credentials, endpoints, provider
  lifecycle, leases, transport implementation, server-provider authority, and
  general LAN access remain outside StackKits.
- Node, Site, publication, origin-target pair, access, TLS, identity, and
  readback substitution fail closed.

### Known limitations

- Modern Homelab remains Preview until its remaining Cloud-verifier,
  backend-Health, partition-enforcement, and live-evidence owners graduate.
- Candidate, device, provider, browser, and compatibility evidence remains
  `pending/unverified` for this v0.x release.

## [0.7.8] - 2026-07-24

> **Stable v0.x Modern Homelab federation-boundary patch** that partitions
> every generated federation handoff by runtime owner while keeping Modern in
> the public three-Kit release.

### Changed

- Modern federation Policy, Link, Control, Backup, and Observability now
  receive five distinct compiler-owned projections instead of shared
  `bridge`, `identity`, `data`, and `failurePolicy` graphs.
- Link authority is outbound-only, Control is allowlisted and
  replay-protected, Backup is limited to governed data placement and
  partition behavior, and Observability is explicitly evidence-only.
- The public release continues to ship dedicated
  `stackkits-modern-homelab` archives for Linux amd64/arm64, macOS
  amd64/arm64, and Windows amd64, plus Modern in the full StackKits bundle.

### Security

- Provider identities, credentials, endpoints, transport implementation,
  leases, server lifecycle, reverse tunnels, default routes, and general LAN
  authority cannot enter any of the five owner projections.
- Strict renderer decoding rejects extra fields and cross-owner authority;
  persisted-plan rebound rejects rehashed projection substitution.

### Known limitations

- Modern Homelab remains Preview until its remaining publication, Cloud
  verification, backend Health, partition-enforcement, and live-evidence
  owners graduate.
- Candidate, device, provider, browser, and compatibility evidence remains
  `pending/unverified` for this v0.x release.

## [0.7.7] - 2026-07-24

> **Stable v0.x Home internal-PKI runtime patch** that graduates the optional
> private TLS contract from generation-only to one authenticated authority-node
> owner without widening StackKits into certificate or infrastructure custody.

### Added

- One provider-free Product Runtime registration for the exact Home PKI
  authority node, bound to the generated artifact, Site, node, execution
  channel, request digest, and post-apply Health contract.
- Compiler-derived CA=false leaf identities carrying exact service, module,
  route, Site, node, subject, and DNS SAN authority.
- Separate root, leaf, public trust-distribution, and verification operations
  with fingerprint, public-key fingerprint, serial, validity, freshness, and
  trust-rotation continuity evidence.

### Changed

- Optional Home internal PKI is now `apply-ready`; its former unbound runtime
  owner is retired.
- Public trust-root distribution remains an exact compiler-owned Home
  Site/node target list while signing execution is restricted to the single
  explicit control-authority node.

### Security

- Root and leaf material, credentials, authenticated transport, endpoints,
  server providers, leases, and provider lifecycle remain construction-owned
  outside StackKits and cannot enter the generated policy or execution request.
- Ambiguous multi-controller CA authority continues to fail closed until a
  separate replicated/HA CA realization is defined.

### Known limitations

- Internal PKI remains optional and Home-only; it is not an implicit LAN
  discovery, public exposure, remote-access, or Cloud federation feature.
- Candidate, device, provider, browser, and compatibility evidence remains
  `pending/unverified` for this v0.x release.

## [0.7.6] - 2026-07-24

> **Stable v0.x Modern Homelab execution-boundary patch** that keeps all three
> StackKit families in the public release while graduating one exact Home-side
> bridge runtime.

### Added

- A provider-free, authenticated Modern origin-mTLS Runtime owner with one
  hash-bound artifact and one local execution target per Home origin node.
- Explicit compiler-owned `{nodeRef, instanceRef}` pairs, preventing
  independently sorted node and backend-instance sets from changing custody.
- Fresh local proxy, certificate, configuration, and revocation readback
  evidence bound to the exact service, backend, transport, and identity policy.

### Changed

- Modern origin-mTLS is `apply-ready`; its former
  `runtime-owner-unbound` blocker is retired.
- Policy evaluation and operation observation use separate trusted timestamps,
  allowing credentials issued during binding while rejecting stale, future, or
  overlong claims.
- The public release continues to ship the dedicated
  `stackkits-modern-homelab` archives and the Modern definition in the full
  StackKits archive.

### Security

- StackKits owns no certificate/private-key bytes, signing authority, proxy
  implementation, Cloud-verifier readiness, endpoints, provider lifecycle,
  leases, reverse tunnel, or general LAN access.
- Bridge publication and backend Health remain independent fail-closed
  authorities and are not implicitly graduated by this release.

### Known limitations

- Modern Homelab remains Preview until the separate publication, Cloud
  verification, backend Health, and live evidence owners graduate.
- Candidate, device, provider, browser, and compatibility evidence remains
  `pending/unverified` for this v0.x release.

## [0.7.5] - 2026-07-23

> **Stable v0.x Home-PKI architecture patch** that makes the v2 trust boundary
> explicit without claiming certificate execution that is not yet bound.

### Changed

- Home internal PKI now binds exactly one Stack-scoped root-CA authority to the
  explicit single Home control member.
- Trust distribution carries only the public root to exact compiler-derived
  Home Site/node pairs, including multi-Home-Site topologies.
- Leaf issuance is a separate, explicitly unbound contract with
  compiler-derived service subjects and SANs, `CA=false`, bounded usages, and
  required fingerprint, serial, validity, and observation evidence.
- Internal-PKI artifacts no longer carry host roles, failure domains, hardware
  inventory, or a generic private-key slot for every target node.

### Security

- Multi-controller internal PKI fails closed until a distinct CA-authority and
  HA/replication realization is defined.
- Worker and trust-distribution targets cannot acquire CA signing custody.
- Runtime materialization, rotation, and verification remain blocked until
  exact root/leaf custody and fresh postcondition owners are implemented.

### Known limitations

- Modern Homelab remains Preview. This patch changes its optional Home PKI
  contract but does not claim live provider/device compatibility or production
  federation.
- Candidate, device, provider, browser, and compatibility evidence remains
  `pending/unverified` for this v0.x release.

## [0.7.4] - 2026-07-23

> **Stable v0.x Modern Homelab runtime-boundary patch** that ships Modern
> Homelab alongside Basement Kit and Cloud Kit and advances the provider-free
> Architecture-v2 execution handoff.

### Added

- Modern Homelab bridge-publication artifacts with an exact two-Site
  Home-to-Cloud projection and a dedicated outbound-only origin-mTLS executor
  contract.
- An authenticated public-TLS runtime owner with typed materialize, renew, and
  verify operations; external ACME credentials and certificate custody remain
  outside StackKits.
- Optional Home internal-PKI, local-autonomy, and access-executor handoffs with
  closed Site, node, route, capability, and evidence scope.

### Changed

- Basement Compose generation now receives only its narrow, hash-bound
  workload handoff instead of a wider resolved-plan projection.
- Modern Homelab remains a first-class release family with dedicated Linux,
  macOS, and Windows archives in addition to the full release bundle.
- Obsolete unbound TLS and origin-identity readiness states were removed once
  their exact runtime contracts became construction-owned.

### Security

- Modern origin transport is TLS 1.3, exact-SNI, outbound-only, and cannot
  grant general LAN, reverse-tunnel, signing-key, credential, provider, lease,
  or lifecycle authority.
- Public-TLS execution rejects stale or widened claims, credential material,
  provider fields, shell authority, route substitution, and certificate-slot
  substitution.

### Known limitations

- Modern Homelab remains Preview. This release proves its public packaging and
  provider-free contract boundaries, not live provider/device compatibility
  or production federation.
- Candidate, device, provider, browser, and compatibility evidence remains
  `pending/unverified` for this v0.x release.

## [0.7.3] - 2026-07-23

> **Stable v0.x architecture patch** that closes the Cloud network and
> offsite-backup renderer boundaries without adding provider authority.

### Changed

- Cloud and Modern public-edge artifacts now contain only their exact
  compiler-owned routes, origin/backend nodes, access/TLS/Health authority,
  and minimal network posture.
- Optional Cloud private-admin-mesh artifacts now contain only the selected
  private, device-bound, default-closed routes, exact Cloud Site/node scope,
  and minimal network posture.
- Home and Cloud offsite-backup artifacts now contain only their hash-bound
  target requirements and optional external custody bindings.

### Security

- Generic storage, data, failure, DNS, domain, gateway, MTU, local
  reachability, endpoint, credential, lease, provider lifecycle, and
  server-provider fields cannot cross these migrated renderer boundaries.
- Added fields, provider substitution, route/Health/Site/node widening,
  LAN step-down, malformed network posture, and backup requirement/binding
  substitution fail closed.

### Known limitations

- These contracts remain provider-neutral. Provider selection, provisioning,
  transport, credentials, leases, and target lifecycle stay in TechStack or
  another external authority.
- Candidate, device, provider, browser, and compatibility evidence remains
  `pending/unverified` for this v0.x release.

## [0.7.2] - 2026-07-23

> **Stable v0.x patch** that publishes Modern Homelab as the third public
> StackKit family while preserving its honest Preview status.

### Added

- Dedicated Modern Homelab archives for Linux amd64/arm64, macOS amd64/arm64,
  and Windows amd64, alongside the full, Basement Kit, and Cloud Kit bundles.
- The public native-v2 Modern authority, two-Site initial-intent path, required
  federation contract, and archive-level semantic contract proof.

### Fixed

- Persisted canonical plans now decode integer health ports, timeouts, and
  expected HTTP status lists without weakening fractional-value rejection.
- Public affected CUE planning selects only roots present in the exported
  checkout while private source continues to cover every available kit root.

### Known limitations

- Modern Homelab remains Preview. Archive availability proves self-contained
  authoring and semantic contract validation, not completed live federation,
  runtime-owner graduation, provider compatibility, or production support.
- Candidate, device, provider, browser, and compatibility evidence remains
  `pending/unverified` for this v0.x release.

## [0.7.1] - 2026-07-22

> **Stable v0.x patch** for the provider-free RIL action handoff. This release
> adds an exact approval, execution, replay, and evidence boundary over the
> native Architecture-v2 plan without exposing provider lifecycle, raw host
> access, credentials, endpoints, or caller-selected commands.

### Added

- A CUE-governed catalog of seven closed RIL primitives with deterministic
  contract hashes, explicit approval and grant requirements, typed inputs,
  verification/recovery policy, and raw-authority prohibitions.
- The authenticated, tenant-isolated two-step StackKits delivery surface:
  `POST /api/v2/internal/ril-actions/resolve` binds the exact StackSpec and
  Inventory, while `POST /api/v2/internal/ril-actions/execute` accepts only the
  shared approved-action request and returns the shared redacted evidence.
- A persistence-neutral atomic execution-ledger contract with acquire, replay,
  in-progress, conflict, and token-fenced completion semantics. TechStack owns
  the durable Postgres/RLS implementation and outer dispatch custody.
- One deliberately read-only owner, `verify-stackkit-state`, which verifies
  the exact current governed plan and truthfully reports that no host/runtime
  state was observed.

### Security

- Requests with missing or expired approval/grants, stale or substituted
  plan/primitive/tenant/stack/target identity, conflicting replay, provider
  fields, raw SSH/Docker/OpenTofu authority, arbitrary paths, or caller
  commands fail before the governed owner.
- Internal resolution state is scoped by authenticated tenant plus Stack ID;
  the tenant scope cannot enter generated plans, action requests, evidence, or
  exported artifacts.

### Known limitations

- The remaining six primitives are `contract-only`. Mutating node owners,
  recovery execution, protected diagnostic retention, and product startup/API
  registration continue after this patch and do not silently fall back to v1.
- Candidate, device, provider, browser, and compatibility evidence is
  `pending/unverified` for this v0.x release. No pass is claimed; the publisher
  validates exact main, public export, archives, checksums, and release assets.

## [0.7.0] - 2026-07-22

> **Stable v0.x release** of the native Architecture-v2 line. Basement and
> Cloud use the same CUE-governed v2 identity from authoring through Apply;
> kit-specific topology, trust, ingress, backup, and runtime requirements stay
> explicit. Modern Homelab and adapters without concrete runtime evidence
> remain Preview or fail closed instead of falling back to v1 behavior.

### Highlights

- **Native v2 product path:** CLI, API, MCP, catalog, compiler, generators,
  artifacts, evidence, and governed executor handoffs bind exact v2 identities.
- **Three structural kit products:** Basement is Home-local, Cloud is
  Cloud-hosted, and Modern is Home-plus-Cloud federation. Multi-node does not
  select a kit, and High Availability remains an add-on.
- **Provider-free StackKits boundary:** external hosts, Cloud backup targets,
  Home encrypted backup targets, and federation access enter through opaque,
  hash-bound contracts. Provider lifecycle, credentials, leases, endpoints,
  and cleanup remain TechStack authority.
- **Fast beta operations:** v0.x publication validates source, public export,
  and release artifacts. Candidate, device, provider, browser, and
  compatibility evidence remains optional and is reported honestly when not
  supplied.

### Added

- Exact external Cloud and Home backup target bindings with customer/Home-held
  encryption authority, plaintext-egress denial, bounded freshness, and
  restore-verification requirements.
- Exact Modern federation and Home-access projections with typed blockers for
  missing or expired custody evidence and no general LAN or implicit transport
  fallback.
- Runtime adapter, workload, TLS, observability, backup, and executor-bundle
  contracts that remain fail closed until the responsible implementation and
  evidence are available.

### Changed

- New operational writes and rollout paths are v2-only. Legacy StackSpec v1 is
  limited to explicit read/migration compatibility and is no longer an
  operational fallback.
- Generated architecture authority, OpenAPI contracts, fixtures, and public
  export checks now track the same provider-neutral v2 source.

### Known limitations

- Modern Homelab, High Availability realizations, and runtime adapters still
  require their own implementation and fault evidence before graduation.
- Candidate E2E and compatibility evidence for this v0.x release is
  `pending/unverified`; no pass is claimed. Exact source/export/archive
  integrity is validated by the release workflow.

## [0.7.0-beta.1] - 2026-07-21

> **Prerelease** of the native Architecture-v2 line. Basement and Cloud now
> author, resolve, generate, inspect, and enter Apply through the same
> CUE-governed v2 identity without operational StackSpec-v1 or global-context
> fallback. Modern Homelab, HA realizations, external Home-access fabrics, and
> adapters without concrete evidence remain explicit Preview or fail-closed
> surfaces and do not become runtime-graduation claims.

### Highlights

- **One native v2 authority:** CLI, HTTP API, MCP, managed fetch, CAS storage,
  compiler, generators, evidence, and governed executors bind the same
  StackSpec, catalog, ResolvedPlan, artifact, and result identities.
- **Kit semantics are structural:** Basement and Cloud remain distinct
  single-Site/multi-node products over a shared foundation. Modern is the
  independent Home-plus-Cloud federation product; multi-node alone never
  selects it, and High Availability remains only an add-on.
- **Provider-free execution boundary:** StackKits consumes the merged shared
  `runtimeexecutor/v1beta1` contract while provider lifecycle, leases,
  credentials, endpoints, and cleanup remain TechStack authority.
- **Fast v0.x feedback:** normal development and publication use deterministic
  affected slices. Device, provider, browser, compatibility, and broad suites
  remain optional evidence rather than beta release gates.

### Added

- Exact StackInstance, Control Authority, multi-node, Fleet-isolation,
  device-bound identity, Home-access custody, host-conformance, route,
  federation, publication, data, failure, and executor-bundle contracts.
- Distinct Core, Basement-local, Cloud, workload, TLS, backup, observability,
  and Modern federation generation handoffs with typed readiness blockers.
- Canonical Apply requirements and evidence bounded by actual binding expiry,
  immutable artifact digests, one captured authorization instant, exact
  child-dispatch subsets, and adapter-declared access capabilities.

### Changed

- Operational StackSpec-v1 writers, mutators, runtime actions, setup/recovery
  paths, and remote transports are retired on v0.7. v1 remains only a
  read-only classification/validation and explicit migration input.
- The public OSS projection remains reproducible Basement/Cloud source. Private
  Modern authority, provider operations, credentials, and product-only
  surfaces are excluded structurally.

### Known limitations

- Modern Homelab and every HA realization remain Preview until their separate
  runtime and fault evidence exists.
- Optional external Home-access fabrics and runtime adapters without an exact
  registered implementation return typed blockers. No general LAN tunnel,
  provider lifecycle, or implicit fallback is introduced.
- Compatibility and Candidate evidence may remain `pending/unverified` for
  this v0.x prerelease; source and exported artifact integrity are still
  validated exactly.

## [0.6.0] - 2026-07-19

> **Stable** Architecture v2 contract release. This promotes the v0.6 line to
> the public `latest` while retaining the supported v1 Basement and Cloud
> rollout paths for the compatibility window. Architecture v2 remains
> deliberately fail-closed wherever a concrete renderer, executor, or runtime
> evidence contract is not implemented; this release does not claim Modern
> Homelab runtime graduation. The stable rollback baseline is `v0.5.2`.

### Highlights

- **Provider-free host admission is executable**: StackKits accepts an already
  supplied host only through an opaque, hash-bound `ExternalHostBinding` and
  produces a separate `HostConformanceReceipt`. Provider allocation, accounts,
  credentials, addresses, cleanup, and lifecycle remain outside StackKits.
- **Generation follows one governed v2 transaction**: current StackSpec and
  inventory are re-resolved, the exact plan is authorized, typed renderers run
  inside a held output root, and generated bytes, manifests, and receipts are
  verified before installation. Unsupported product slices stop before partial
  output or legacy fallback.
- **Home and Cloud trust are explicit kit contracts**: identity authorities,
  issuers, audiences, verifier placements, enrollment, and one-way verifier
  distribution are StackInstance-bound and kit-owned. Policy artifacts contain
  no credentials, signing keys, JWKS bytes, endpoints, or provider lifecycle
  data, and runtime enforcement remains evidence-blocked.
- **Kit identity is the architecture selector**: Basement, Cloud, and Modern
  Homelab now resolve their own CUE-owned capability plans. The legacy global
  `context` value no longer distinguishes products, and High Availability is
  an add-on with kit-specific realizations rather than a fourth kit.
- **Modern Homelab is the Home-plus-Cloud federation product**: Home authority,
  Cloud verifier placement, isolated publication, data authority, and
  partition behavior are modeled separately from multi-node topology. Modern
  remains Preview until its concrete bridge and runtime evidence graduate.

### Added

- Closed, compiler-owned projections and deterministic generation-only policy
  manifests for Home offline autonomy, local ingress/LAN access, optional LAN
  discovery, and Basement/Cloud/Modern identity trust.
- Provider-neutral host conformance observation and apply admission bound to
  the exact external-host binding and running StackKits binary.
- Governed Architecture v2 Runtime Action admission with an exact v2 envelope;
  provider, transport, and lifecycle verbs cannot enter the StackKits runtime
  boundary, and unimplemented execution ends at a typed fail-closed boundary.
- Explicit render instances, runtime-network instances, artifact ownership,
  current-resolution authorization, and concrete foundation/socket-proxy
  renderer contracts without inferring cardinality or node placement.

### Security

- Plans cannot self-authorize through copied labels or recomputed hashes: the
  service rebinds them to its frozen CUE definition and catalog and compares
  canonical bytes against a fresh resolution before generation or apply.
- Identity URNs, audiences, key-set references, host bindings, conformance
  receipts, artifacts, and execution receipts are bound to the exact Stack,
  plan, authority, and implementation inputs they protect.
- Home-to-Cloud verifier distribution is one-way and reference-only. Signing
  keys, credentials, Cloud-side device enrollment, reverse trust distribution,
  general LAN reachability, and provider lifecycle authority stay structurally
  unreachable.

### Compatibility

- Public compatibility claims are OS-only. Architecture, kernel, runtime,
  virtualization, device, lane, and provider facts remain private admission
  diagnostics and cannot become public support dimensions.
- Existing v0.5 StackSpec inputs remain readable for one minor compatibility
  window. New Architecture v2 plans use the governed contract and must be
  re-resolved when mandatory authority, instance, network, artifact, identity,
  or host-admission fields change.
- Basement and Cloud remain the supported rollout products. Modern Homelab is
  still Preview, and generation/apply readiness is reported per concrete
  implementation instead of being inferred from a kit name or release status.

## [0.6.0-beta.1] - 2026-07-16

> **Prerelease** of the StackKits Architecture v2 contract. This beta keeps the
> supported v1 Basement and Cloud rollout paths available while publishing the
> governed v2 resolve, migration, planning, and rendering authority for early
> integration. Architecture v2 generation and apply continue to fail closed
> where a concrete typed renderer or runtime-evidence implementation is still
> missing; this release does not claim Modern Homelab runtime graduation.

### Highlights

- **Kit identity is now architectural authority**: the admitted product
  definition selects its CUE-owned capability plan. The legacy global `context`
  value no longer decides which kit is being built.
- **Basement and Cloud share a contract spine without sharing deployment
  semantics**: Basement owns home-site, LAN, private-remote-access, and optional
  public-egress policies; Cloud owns cloud-site, private-admin-mesh, and public-
  edge policies. Both support explicit multi-node plans without redefining the
  product as a separate kit.
- **Architecture v2 is fail-closed and integration-ready**: immutable resolved
  plans bind product authority, inventory, modules, runtime networks, and owned
  artifacts; generation and apply reject missing concrete implementations
  instead of silently falling back to legacy behavior.
- **Modern Homelab is the local-plus-cloud federation product**: its contract
  requires explicit site federation, isolated bridge and publication policies,
  placement/data authority, and fail-closed partition behavior. It remains
  Preview until the concrete bridge renderer and real multi-site evidence pass.
- **High Availability remains an add-on**: `addons/ha` resolves kit- and mode-
  specific realizations; `legacy fourth-kit identifier` is rejected as a product identity and retained
  only as legacy migration material.

### Added

- A canonical Architecture v2 pipeline from StackSpec and inventory through a
  service-owned CUE definition/catalog to an immutable `ResolvedPlan`, explicit
  render instances, runtime-network instances, governed artifact ownership, and
  exact current-resolution authorization.
- CLI and API seams for fail-closed v1 migration and v2 resolution, including
  authority, catalog, plan, source, inventory, and artifact hashes consumed by
  generation and apply authorization.
- Definition-owned reachability, typed access policies, node and runtime-daemon
  placement, hardware eligibility, service endpoints, Modern publication/data
  boundaries, and device-enrollment contracts.
- A public-safe Architecture v2 projection for Basement and Cloud plus an
  isolated, non-product two-node contract fixture. Modern federation source and
  private product authority remain structurally outside the OSS export.

### Security

- Rendering is plan-pure and installation writes stay beneath a held output
  root; copied plans, forged authority, cross-kit substitution, widened routes,
  orphaned network bindings, and unapproved direct runtime sockets fail closed.
- Module versions are immutable: changed module contracts require a version
  advance, and the offline merge-base gate rejects in-place registry drift.
- The pre-beta fast path binds every public mutation to freshly fetched current
  `main` and reruns build/export/archive/public-policy validation. Optional
  signed Candidate evidence additionally binds its tool binaries, runtime, host
  identity, canonical PATH, operation ownership, cleanup proof, and phased
  receipts without becoming a prerelease prerequisite.

### Compatibility

- Provider smokes, the Proxmox OS matrix, released-content SK-S1, and browser
  evidence are advisory documentation lanes for this prerelease. Missing rows
  are published as `pending/unverified`; they do not delay the prerelease or
  become synthetic PASS results.
- Existing v0.5 StackSpec inputs remain readable for one minor compatibility
  window and can be projected through the migration seam; all newly persisted
  Architecture v2 plans use the governed contract and must be re-resolved when
  mandatory authority, instance, network, or artifact fields change.
- This prerelease publishes version-tagged artifacts without advancing the
  stable `latest` release or OCI tag. The stable rollback baseline remains
  `v0.5.2`.

## [0.5.2] - 2026-07-08

### Fixed

- **Managed Coolify rollout readiness** now waits for the Coolify API health
  endpoint before StackKit-owned platform apps are created or started. Fresh
  managed VPS rollouts no longer fail only because Coolify has started its
  containers but is still finishing API startup or migrations.
- **Runtime-action evidence tests** cover the Coolify readiness handoff so the
  TechStack integration path does not regress to a two-minute fixture timeout.

## [0.5.1] - 2026-07-07

> **Stable** Cloud Kit graduation release. Promotes the v0.5.1 line after the
> release-candidate gates passed from current source contents: SK-S1 Basement
> Fresh Ubuntu + browser evidence, SK-S2 managed `kombify.me`, and SK-S3
> provider custom-domain/BYO-domain. Becomes the public `latest`; rollback
> baseline stays `v0.5.0`.

### Highlights

- **Cloud Kit graduates to supported**: the managed `kombify.me` and custom
  domain Cloud Kit gates pass with real provider-backed installer evidence, not
  scaffolding-only contract artifacts.
- **Basement Kit browser evidence is owner-session aware**: local SK-S1 browser
  evidence now proves the Immich Owner session through `/api/users/me` before
  restoring the visible Photos route when demo-data seeding is disabled, avoiding
  false failures on local HTTP/OIDC discovery.
- **Release evidence is complete for the v0.5.1 promotion**: CI, security,
  SK-S1 browser/Fresh Ubuntu, SK-S2, and SK-S3 gates passed on the same release
  source commit.

### Fixed

- **SK-S1 browser capture** no longer accepts the Immich login route as Photos
  evidence, and it no longer blocks on visible seeded-photo text when the
  scenario intentionally runs with demo data disabled.
- **Local evidence wrapper** passes the retained Fresh VM Immich owner bootstrap
  password only through the process environment for browser verification; it is
  not written into evidence manifests or native command diagnostics.

## [0.5.1-beta.2] - 2026-06-30

> **Prerelease** — supersedes `v0.5.1-beta.1`. Same v0.5.1 content (universal
> security baseline, tiered HA add-on, three-kit lineup) plus a cloud-rollout fix.
> Does not change `latest` (stays `v0.5.0` stable).

### Fixed

- **Cloud rollout apt-lock wait**: `waitForRemotePackageManager` raised its SSH
  context (5m → 15m) above its in-script wait loop (6m → 12m) so the wait is no
  longer killed prematurely, and now outlasts cloud-VM cloud-init/unattended-
  upgrades holding the dpkg lock on first boot. Fixes SK-S2/SK-S3 Wait failing
  with "failed to install Docker: apt_wait timeout" on v0.5.1-beta.1.
- **Public mirror**: export `schemas/stackkit-rollout-event.schema.json` (linked
  from `docs/CLI.md`) so the public markdown-link check passes.

## [0.5.1-beta.1] - 2026-06-30

> **Prerelease** validating the Cloud Kit graduation gates and shipping the
> universal security baseline plus the tiered HA add-on. Does not change the
> public `latest` (stays `v0.5.0` stable). Rollback baseline stays `v0.4.4`.

### Highlights

- **Universal host security baseline**: the measured host baseline (UFW
  default-deny with SSH/HTTP/HTTPS allowed, fail2ban sshd jail, security-only
  unattended upgrades, sshd hardening, sysctl controls) is now a Foundation
  contract applied to **every kit** (Basement, Cloud, Modern Homelab) on a
  Linux/apt host — no longer `basement-kit` only. Documented in `base/security.cue`.
- **High Availability is now a node-gated add-on, not a kit.** `addons/ha` ships
  two tiers: `warm-standby` (>=2 nodes, restore-based, builds on `addons/backup`)
  and `quorum` (>=3 odd managers, etcd live-failover — the former HA-Kit body).
  HA Kit is retired from the marketed lineup and retained dormant.
- **Three-kit market lineup**: Basement (stable), Cloud (graduating), Modern
  Homelab (preview / early-access). Surfaced on the website and in ADR-0026.
- **Cloud Kit graduation**: SK-S2 (managed `kombify.me`) and SK-S3 (provider
  custom domain) cloud gates run against this prerelease with the universal
  baseline present; Cloud Kit graduates `scaffolding -> supported` when both
  pass from released contents.

### Changed

- `securityBaselineApplies` no longer restricts the baseline to `basement-kit`.
- The kombify.me/Komodo cloud verify path threads the detected homelab dir
  (cloud installs under `~/my-cloud-homelab`, not `~/my-homelab`).
- ADR-0026 amended: 3 marketed kits + HA overlay add-on + universal baseline.

## [0.5.0] - 2026-06-30

> **Stable** promotion of the v0.5 line — becomes the public `latest`. Promotes
> `v0.5.0-beta.2` after the Basement Kit gates passed from released contents.
> **Basement Kit is stable**; **Cloud Kit ships as scaffolding** and graduates in
> **v0.5.1** once its live cloud gates (SK-S2 managed `kombify.me`, SK-S3 provider
> custom domain) pass — those are blocked on a platform provider-entitlement gate
> in the Sim service, not on StackKits code. Rollback baseline stays `v0.4.4`
> (pin `STACKKIT_RELEASE_VERSION=v0.4.4`).

### Highlights

- **base-kit → base/ + basement-kit + cloud-kit derivation is GA for Basement**:
  the single `base-kit` is retired into the shared `base/` library (`#StackBase`);
  Basement Kit (`basement-kit`, local, `base.stackkit.cc`) is the verified stable
  single-environment product, Cloud Kit (`cloud-kit`, `cloud.stackkit.cc`) is the
  cloud profile (scaffolding). Forward-compat alias `base-kit → basement-kit`.
- The whole reader surface, planning (ROADMAP), Beads, workflows, OpenAPI, and
  release pipeline are consistent on the Basement/Cloud model.

### Verified

- Local SK-S1 (Basement, fresh Ubuntu/Docker) `prepare → init basement-kit →
  generate → apply → verify` green; **released-content SK-S1** green against the
  published v0.5.0-beta.2 installer (L3 apps as managed Coolify apps with external
  IDs/status); live-installer smoke green; `go test ./...`, `cue vet`,
  `goreleaser check`, `export-public.sh`, `gosec` all pass.

### Deferred to v0.5.1

- Cloud Kit graduation (SK-S2 / SK-S3 live gates) — blocked on the managed
  provider-entitlement gate in the deployed kombify-Simulate service.
- Embedded `registry_snapshot.json` kit-catalog admin-DB resync (non-functional;
  init/generate resolve kits via the filesystem).

## [0.5.0-beta.2] - 2026-06-29

> First **published** v0.5 prerelease. Supersedes the unpublished `v0.5.0-beta.1`
> candidate by completing the reader-facing, planning, and hygiene migration so
> the Basement/Cloud split is consistent everywhere. Rollback baseline stays
> `v0.4.4` (pin `STACKKIT_RELEASE_VERSION=v0.4.4`).

### Fixed

- **Website two-product surface is now reachable**: `/kits/basement` and
  `/kits/cloud` route to their detail pages (old `/kits/base` redirects to
  Basement), the nav lists both kits, and the home page reflects two kits over
  one base instead of "BaseKit is the only public OSS kit surface".
- **OSS contributor gate**: the public `CONTRIBUTING.md` Local Gate command no
  longer references the retired `base-kit/` directory.
- **backup-controller**: the `host_kind` CHECK constraint accepts `basement-kit`
  (the Go const inserts it), fixing a constraint that would reject valid rows.
- Cloud admin profiles (SK-S2 / SK-S3) now declare `cloud-kit`; the
  canonical-scenario parity test cross-checks the kit instead of hardcoding it.

### Changed

- **Documentation, planning, and contracts fully migrated** to Basement/Cloud:
  README, STATUS, CONCEPTS, the ROADMAP (v0.5.0 = Basement + Cloud Derivation),
  kit-taxonomy propagation, OpenAPI examples + website mirror, the agent-run
  manifest schema, `cue vet` command examples, and assorted runbooks/comments.
  The `base-kit` → `basement-kit` deprecation alias is preserved.
- Per-kit templates are generated from the canonical `foundation/templates/` source
  (`cmd/gen-kit-templates`, freshness-test guarded); `public/base` and
  `public/cloud` installers are generated from the canonical installers.
- Removed the orphaned, retired `release-please` config (publish-oss owns
  releases) and dead/vacuous test scaffolding.

### Verified

- Local SK-S1 (Basement, fresh Ubuntu via Docker) `prepare → init basement-kit →
  generate → apply → verify` is green ("Deployment is healthy"); `go test ./...`,
  `cue vet` (base/basement/cloud/modern/ha), `goreleaser check`,
  `export-public.sh`, and `gosec` all pass.

## [0.5.0-beta.1] - 2026-06-29

> This is a new, opt-in version — it does **not** overwrite the previous stable.
> **Rollback baseline:** `v0.4.4` (stable) remains the immutable previous version; pin
> `STACKKIT_RELEASE_VERSION=v0.4.4` to roll back. See the Rollback subsection below.

### Highlights

- **Basement Kit + Cloud Kit derivation**: the single `base-kit` is retired as a kit. Its shared ~90% core (the v5 stack schema `#StackBase`, the service catalog, defaults, and schema checks) now lives in the `base/` library, and two thin derived products are layered on top: **Basement Kit** (`basement-kit`, local, installer `base.stackkit.cc`) and **Cloud Kit** (`cloud-kit`, cloud, installer `cloud.stackkit.cc`), distinguished only by `context`. The taxonomy is recorded in ADR-0026.
- **Single maintained core**: shared work is developed once in `base/`; only per-scenario deltas split into the two kits. Cloud Kit is the cloud adaptation of Basement (`context cloud` + cloud-only extensions). Cloud Kit ≠ Modern Homelab (the hybrid kit), which stays separate.
- **Add-on compatibility metadata** (`#AddOnCompatibility.contexts/stackkits`) is now slated for engine enforcement so variant-only add-ons resolve only where valid.

### Changed

- **BREAKING — kit slugs**: `base-kit` is no longer an installable kit. Use `basement-kit` (local) or `cloud-kit` (cloud). The public installer `base.stackkit.cc` now installs Basement Kit; the new `cloud.stackkit.cc` installs Cloud Kit; `install.stackkit.cc` remains the generic CLI entry.
- **Forward-compatibility alias**: `stackkit init base-kit` and any `stackkit: base-kit` in an existing `stack-spec.yaml` are normalized to `basement-kit` with a deprecation warning, so pre-0.5 specs keep working.

### Migration & rollback

- **Upgrade**: re-run the installer (`curl -sSL https://base.stackkit.cc | sh`) to get Basement Kit, or `cloud.stackkit.cc` for Cloud Kit. Existing `base-kit` specs auto-normalize.
- **Rollback to the pre-change version**: the previous stable **`v0.4.4`** (and its archives) are unchanged and remain the supported rollback target. Pin it explicitly to stay on / return to the old single `base-kit`:

  ```bash
  STACKKIT_RELEASE_VERSION=v0.4.4 curl -sSL https://base.stackkit.cc | sh
  ```

  Because `v0.5.0-beta.1` is a distinct tag, no `v0.4.x` release or archive is overwritten; rollback is always available by pinning the previous version.

### Release gate

- **Met — Basement is release-ready:** `go test ./...` is green (44/0), the multi-kit release
  pipeline + both installers (`base.stackkit.cc`, `cloud.stackkit.cc`) landed, the goreleaser
  two-kit archive install-smoke passes (`stackkit init basement-kit`/`cloud-kit` → generate →
  context-correct tfvars), and the local **SK-S1 (Basement) Fresh-Ubuntu E2E** passes end-to-end
  (`init → generate → apply → verify`; deployed `StackKit: basement-kit`, all services healthy).
  A 12-agent adversarial pre-merge review confirmed the substance clean and its release-plumbing
  findings are fixed.
- **Deferred by design — Cloud is scaffolding:** Cloud Kit's live **SK-S3/SK-S2 (Cloud) gates**
  need a provider-leased custom domain and a managed `kombify.me` subdomain and are **not yet
  proven from released contents**. `cloud-kit` `init → generate` is verified, but its live cloud
  apply is not; the `cloud-kit` mode matrix marks every cell `scaffolding`, and `cloud.stackkit.cc`
  is experimental until those gates pass. Basement Kit carries the release; Cloud Kit graduates
  from scaffolding when its cloud E2E is green.

## [0.4.5-beta.1] - 2026-06-23

### Highlights

- **Custom-domain provider lease proof**: keeps SK-S3 on the canonical fresh provider-leased server path and validates the full Start, Wait, Verify, and Cleanup chain against the Sim/Lease API and Cloudflare DNS.
- **Coolify custom-domain routing**: hardens the generated Coolify proxy labels so BaseKit service routers win over fallback routers and request wildcard TLS coverage for custom-domain service hosts.
- **Deferred app readiness**: treats accepted on-demand platform apps as deferred public-readiness evidence while keeping running and required services in the public URL gate.

### Fixed

- **Coolify proxy reconciliation**: reconciles the Coolify Docker endpoint and generated router labels so the custom-domain path does not depend on host-side proxy shims.
- **Released evidence diagnostics**: emits failed scenario artifacts when public URL verification fails, preserving release-gate evidence instead of failing later without a scenario row.
- **Browser evidence setup**: completes PocketID consent during browser evidence capture so BaseKit owner/passkey setup proof remains end-to-end.

### Release Notes

- This is a pinned prerelease for official-installer verification of the current SK-S3 provider-lease and Coolify routing fixes. Install with `STACKKIT_RELEASE_VERSION=v0.4.5-beta.1`; unpinned official installers should remain on the latest stable release until released-content SK-S1, SK-S2, and SK-S3 pass for the new tag.

## [0.4.4] - 2026-06-22

### Fixed

- **SK-S3 release evidence import**: accepts run-scoped custom-domain Base Hub URLs such as `https://base.e2e-cd-<run>.kombify.pro` when they remain inside the expected `kombify.pro` zone.
- **SK-S3 scenario validator fixture**: updates the release artifact validator test fixture from the old bare/manual custom-domain model to the current bootstrapped provider-lease Coolify contract.

### Release Notes

- Supersedes `v0.4.3` for stable public testing because `v0.4.3` published successfully and the released-content matrix passed, but the evidence republish step still rejected valid SK-S3 dynamic Base Hub URLs.

## [0.4.3] - 2026-06-22

### Fixed

- **Released-content preflight snapshots**: regenerates SK-S2/SK-S3 TFVars golden snapshots so the public preflight gate matches the bootstrapped provider-lease scenario contract.
- **Installer credential verification**: accepts the current installer `Login credentials:` output header while still requiring the expected admin email and password lines.

### Release Notes

- Supersedes `v0.4.2` for stable public testing because `v0.4.2` published successfully but its released-content matrix still exposed stale golden snapshots and legacy credential-header verification.

## [0.4.2] - 2026-06-22

### Fixed

- **Stable E2E scenario contract**: aligns SK-S2 and SK-S3 with the supported bootstrapped BaseKit release path. SK-S2 remains the kombify.me Komodo provider-lease proof, and SK-S3 remains the custom-domain Coolify provider-lease proof with Cloudflare DNS and managed cleanup, but neither stable scenario claims the unsupported `advanced` or `bare` scaffolding path.
- **Released-content verify expectations**: updates the production verifier to require bootstrapped tfvars, Base Hub access summaries, public service URLs, DNS records, and Komodo/Coolify platform evidence from the official installer release.

### Release Notes

- Supersedes `v0.4.1` for stable public testing because `v0.4.1` published successfully but its released-content SK-S2/SK-S3 verify run exposed stale `advanced`/`bare` assertions.

## [0.4.1] - 2026-06-22

### Highlights

- **Stable BaseKit promotion**: promotes the `v0.4.0-beta.2` evidence set to the stable public installer path after SK-S1, SK-S2, SK-S3, SK-S5, browser evidence, public export, archive validation, SBOMs, and attestations passed.
- **Real ephemeral server E2E**: keeps SK-S2 and SK-S3 on fresh provider-leased servers through the Sim/Lease API, with SSH used only as transport and managed cleanup required for DNS records plus server leases.
- **Release evidence completeness**: the stable release carries canonical scenario rows and browser evidence instead of the earlier `v0.4.0` release's pending scenario rows.

### Fixed

- **Stable latest drift**: supersedes the older `v0.4.0` stable release evidence that still marked SK-S1/SK-S2/SK-S3/SK-S5 and browser gates as pending.
- **Roadmap and Beads state**: closes the v0.4 release-blocking tracker drift after public beta2 evidence and current main Scenario/Admin/PaaS/Runtime gates proved the BaseKit beta-hardening scope.
- **Installer semantics**: keeps prerelease pins explicit while the unpinned official installer resolves to the newest stable tag.

### Release Notes

- This is the release-ready stable BaseKit path for public testing through the official installers without a prerelease pin.
- `v0.5.0` remains the product-contract-complete follow-up for non-v0.4 scope such as native Vaultwarden Owner UX and broader Enterprise application-layer polish.

## [0.4.0-beta.2] - 2026-06-21

### Highlights

- **Ephemeral provider-server E2E contract**: SK-S3 now provisions a fresh provider-leased Ubuntu server through the Sim/Lease API, runs the custom-domain installer over provisioned SSH, captures state/evidence, and deletes the simulation/server during cleanup.
- **Uniform beta provider lane**: provider selection now uses `STACKKIT_E2E_SERVER_PROVIDER`, then `STACKKIT_E2E_CLOUD_NODE_ENGINE`, then `STACKKIT_TECHSTACK_LEASE_PROVIDER`, and finally `centron-managed`; beta providers remain `centron-managed` and `ionos-managed`.
- **Release cleanup discipline**: SK-S3 production workflow phases now preflight service auth, provider readiness, and Cloudflare DNS credentials, then run an `always()` cleanup phase that emits explicit diagnostics even when provisioning or verification fails.

### Fixed

- **BYO SSH blocker removed from canonical SK-S3**: fixed-host SSH is now an explicit local debug override via `STACKKIT_SK_S3_DEBUG_FIXED_SSH=1`, not release evidence or CI prerequisite material.
- **Scenario state and artifacts**: SK-S2/SK-S3 artifacts now record provider metadata, and SK-S3 staged state persists simulation ID, node ID, SSH material, public IP, service hosts, DNS zone, and provider for follow-up phases and cleanup.
- **Production workflow diagnostics**: isolated SK-S3 Wait/Verify/Cleanup phases skip cleanly when no Start state exists, while workflow jobs upload blocked/skipped diagnostics instead of failing later on missing artifacts.

### Release Notes

- This is the release-candidate lane for public BaseKit beta testing through a pinned prerelease: `STACKKIT_RELEASE_VERSION=v0.4.0-beta.2`.
- At prerelease publication time, unpinned installs stayed on the stable release path until released-content SK-S1, SK-S2, and SK-S3 evidence was clean.

## [0.4.0-beta.1] - 2026-06-21

### Highlights

- **Public BaseKit beta candidate**: ships the v0.4 BaseKit release candidate as a pinned prerelease for official-installer testing with `STACKKIT_RELEASE_VERSION=v0.4.0-beta.1`.
- **Released-content gates**: production workflows now include explicit released-installer SK-S1 coverage, scenario evidence import, and diagnostic artifacts for skipped SK-S2/SK-S3 paths.
- **Local E2E evidence**: the Docker Desktop Fresh Ubuntu SK-S1 gate is split into bounded Start, Wait, Verify, and browser-evidence phases under the 15-minute policy.

### Fixed

- **Public export manifest**: includes the homelab setup-action evidence scripts required by the public surface checker and release CI.
- **Prerelease installer semantics**: installer tests prove prereleases are used only when `STACKKIT_RELEASE_VERSION` pins the beta tag; unpinned installs remain on stable latest.
- **Release diagnostics**: skipped or blocked production scenarios now emit explicit diagnostics instead of failing later during artifact upload.

### Release Notes

- This is a BaseKit public beta prerelease, not stable GA. Do not promote unpinned `latest` until released-content SK-S1, SK-S2, and SK-S3 pass or the public beta scope is narrowed explicitly.
- Current broader scenario blockers are tracked separately: SK-S2 service-auth preflight and SK-S3 provider-lease/DNS prerequisites must pass before claiming multi-use-case beta readiness.

## [0.3.4] - 2026-06-08

### Highlights

- **Native MCP surface**: StackKits now publishes one user-facing `stackkit` MCP connection, with `stackkit-mcp` as the local adapter and `stackkit-server /mcp` as the protected durable endpoint after install.
- **TechStack rollout readiness**: release archives include the MCP/server pieces needed for kombify-TechStack managed installs, plus bounded MCP rollout and Fresh Ubuntu phase gates.
- **Agent discovery**: stackkit.cc now ships OpenMCP metadata, `llms.txt` updates, and installation-process guidance for local, SSH, and protected durable MCP paths.

### Fixed

- **OSS release hygiene**: the StackKits runtime-action wire contract is now local to this repo, so public release builds no longer depend on private private-source Go modules.
- **Release export**: the Docker image build no longer emits private module-auth configuration into the curated public release surface.
- **Local gates**: Beads sync, local build timing, website checks, MCP smoke tests, and timeout-budget checks are all bounded by the 15-minute command policy.

## [0.3.2] - 2026-05-26

### Fixed

- **Public release hygiene**: the public StackKits release now stays on the curated OSS export surface and release checks reject development-only paths, private workflows, internal runbooks, and test fixtures before publish.
- **Release evidence**: package artifacts are included in build attestations and attestation verification retries handle GitHub propagation delay without hiding real failures.
- **Security gates**: Go vulnerability dependencies are updated for `golang.org/x/crypto`, `golang.org/x/net`, and related `golang.org/x` modules, with lint/static/security checks restored to a clean state.

## [0.3.1] - 2026-05-25

### Highlights

- **Canonical live scenarios**: release work now focuses on SK-S1 local Coolify, SK-S2 kombify.me Komodo, and SK-S3 custom-domain Coolify, with installer gates split into bounded Start/Wait/Verify phases.
- **Auth baseline**: BaseKit rollouts restore TinyAuth/PocketID provider registration and runtime checks so protected services expose PocketID login instead of falling back to password-only TinyAuth.
- **Coolify routing**: generated Coolify rollouts now bootstrap, reconcile, and route StackKit-owned services through the managed proxy with service hostnames such as `base`, `id`, `photos`, and `kuma`.

### Fixed

- **Coolify proxy recovery**: fallback and reconciliation logic now restores file-provider routing, dynamic config mounts, proxy TLS settings, service routes, host-gateway access, and same-file dynamic-config sync handling.
- **Cloudflare DNS-01**: custom-domain Coolify rollouts pass Cloudflare Global API Key credentials to Traefik as `CF_API_KEY` when `CLOUDFLARE_EMAIL` is present, while scoped API tokens still use `CF_DNS_API_TOKEN`.
- **Installer readiness**: live installer jobs hand off VM state before verification and wait for routed services/certificates in bounded phases instead of relying on a single long-running job.
- **Runtime metrics**: restore-drill host metrics preserve legitimate zero CPU values instead of dropping them as missing data.
- **Release preflight**: `scripts/release/basekit-live-preflight.ps1` now fails closed when `go`, `node`, `npm`, `cue`, actionlint, or release helper commands return a non-zero exit code.
- **Coolify endpoint contract**: generated BaseKit rollouts keep the persisted `.stackkit/platform.json` Coolify endpoint node-local at `http://127.0.0.1:8000`, while bootstrap and readiness probes can use a separate endpoint reachable from remote Docker targets.
- **Archive validation**: release archive smoke validation now checks the current `coolify_platform_bootstrap` and `.stackkit/platform.json` contract from packaged contents instead of obsolete Coolify token API markers.
- **Release state**: STATUS and ROADMAP now treat `v0.3.1` as the next public patch candidate and keep old `v0.2.8` follow-ups as historical evidence rather than current release blockers.

### Release Notes

- `v0.3.1` is the next intended Public OSS patch release. `v0.3.0` was a private failed release attempt and is not treated as a public release.
- Production run `26420216004` on `f3419a54` was intentionally cancelled by operator request after API/Gateway, BaseKit preflight, Sim UI auth, and SK-S2 Start had passed. Complete SK-S1/SK-S2/SK-S3 end-to-end evidence should be rerun before making an Enterprise production-readiness claim.

## [0.3.0] - 2026-05-22 (private tag; not public OSS release)

> `v0.3.0` was tagged privately but did not complete the public publish path. Do not use it as public release evidence and do not retag it.

### Highlights

- **PaaS portfolio alignment**: Coolify remains the default PaaS, while Komodo is the production alternative for BaseKit rollouts. Dokploy remains draft until promoted.
- **Komodo no-UI path**: generated rollouts install Komodo Core, Periphery, and DB, create the initial admin/API key without UI, close registration, persist `.stackkit/platform.json`, and deploy StackKit-owned Compose bundles as Komodo Stack resources through the API.
- **Dokploy no-UI path**: generated rollouts set `BETTER_AUTH_SECRET`, create or confirm the first owner, establish a session, mint a non-rate-limited API key, persist both `token` and `apiKey`, deploy raw Compose resources through Dokploy, and route through `dokploy-traefik`.
- **Forge Map/Admin sync**: Admin seed and generated CUE now carry Coolify as the PaaS standard with Komodo as the production alternative; Dokploy is tracked as draft.

### Changed

- StackKit-owned L3 app deployment now has explicit selected-PaaS adapter contracts for Coolify and Komodo, with Dokploy kept behind draft adapter coverage.
- Production E2E coverage is capped at SK-S1 local Coolify, SK-S2 kombify.me Komodo, and SK-S3 custom-domain Coolify.
- Documentation, ADRs, StackSpec reference, website content, and Works-With metadata now describe the Coolify default, Komodo production alternative, and Dokploy draft status honestly.

### Fixed

- Dokploy Compose creation now persists `sourceType: raw` through a follow-up update before deploy, avoiding accidental GitHub-source deployments.
- Komodo adapter upserts now resolve canonical stack IDs on create conflicts before update/deploy evidence is recorded.
- Generated Admin/CUE artifacts are back in sync for `paas.type` and the production/draft PaaS split.

## [0.2.8] - 2026-05-17

### Highlights

- **BaseKit bootstrap-open Base Hub**: local `base.<domain>` stays reachable during first-run owner setup, shows an unprotected warning, and can be protected after PocketID/TinyAuth setup.
- **Registry-backed module release**: module release and verify now use service auth, bootstrap missing module rows through the Admin registry, and keep all 24 module contract hashes in strict parity.
- **Release gate stabilization**: AdGuard Home module tests wait for routed UI readiness after provisioning, and the module release command stays below lint complexity thresholds.

### Fixed

- Prevent stale service-catalog snapshots from re-protecting the local Base Hub by pinning `base` to identity `none` for local fallback defaults.
- Keep default L3/application services protected unless they are explicitly configured public; the Base Hub is the local onboarding exception only.
- Avoid browser-session Admin tokens in module release CI; signed service-auth requests now take precedence.

## [0.2.7] - 2026-05-17

### Highlights

- **BaseKit product-contract guardrails**: fresh Ubuntu evidence now checks protected/default anonymous rejection, node-local manifest visibility, and the Photos setup action instead of relying on container liveness only.
- **Release mirror hygiene**: the curated release export now ships a narrower documentation surface, a sanitized release roadmap, and root-relative website link validation for the Svelte/Vite site.
- **Agent and website surface**: stackkit.cc moved to the Svelte 5/Vite/Tailwind site while preserving installer routes, `llms.txt`, OpenAPI/schema mirrors, and prompt Markdown.

### Fixed

- Local website release gates now run `npm install`, `npm run check`, and `npm run build` without failing on Windows locked native modules from an existing `node_modules`.
- BaseKit docs now clarify that L3 public or unauthenticated exposure is allowed only through explicit access policy, never as the default.

## [0.2.6] - 2026-05-13

### Changed

- **StackKit standards**: codified release archives as the installable product boundary, requiring packaged `cue.mod`, shared `base/`, module contracts, packaged OpenTofu, and fresh-target archive validation for defaults.
- **Installer quality bar**: documented that public one-liner endpoints must return executable shell instead of website fallback HTML.
- **Public release helper**: hardened the public publish script around release deletion and release-existence checks.

## [0.2.5] - 2026-05-13

### Fixed

- **BaseKit release archives**: `stackkits` and `stackkits-base-kit` archives now include root `cue.mod/**` and `modules/**`, allowing installed BaseKit definitions to run composition and generate TinyAuth credentials for the one-line installer path.
- **Release validation**: the public release workflow now extracts the BaseKit archive and verifies `init` plus `generate` from released files so archive packaging regressions fail before publish.

## [0.2.4] - 2026-05-13

### Fixed

- **Runtime image build**: Dockerfile now uses Go 1.26.3 so the public StackKit server image build matches `go.mod` and can publish `ghcr.io/kombifyio/stackkits`.

## [0.2.3] - 2026-05-13

### Highlights

- **PaaS app handoff path**: BaseKit can persist optional user app handoff metadata into the stack spec, register kombify.me app service names, and expose platform app handoff state in `stackkit status --json`.
- **Runtime action bridge**: `stackkit-server` now exposes service-auth-protected internal runtime actions for TechStack-managed rollout, verification, and restore-drill handoffs with dry-run-by-default execution.
- **Scenario evidence**: SK-S2A and SK-S3A scenario definitions, golden fixtures, docs, and the public SvelteKit smoke app example are included for dev-only PaaS handoff validation.

### Added

- `stackkit app add` command coverage for SvelteKit app definitions, route defaults, env values, and secret references.
- Dev-gated base installer app handoff environment variables for local handoff validation.
- Internal service-auth JWT verification with current/next secret rotation support for runtime action callbacks.

### Changed

- App-enabled StackSpecs now generate PaaS handoff manifests without making StackKit responsible for user app deployment.
- Public export manifest includes the SvelteKit smoke example used by dev handoff validation.

## Historical — kit-update-phase-1: Base Kit Update-Lifecycle (Foundation + CLI)

> **Not an unreleased section.** This block documents the kit-update-lifecycle
> foundation that landed during the 0.3.x development cycle and is **LIVE**
> (production milestone 2026-05-08; migrations 000107–000109 on Render). It is
> retained below the `[0.2.3]` entry for historical continuity and is out of
> strict Keep-a-Changelog order by intent — the version headers above are the
> canonical release record. Do not treat it as pending work.

### Production milestone (2026-05-08) — Phase 1 LIVE

- DB Migrations 000107–000109 (renumbered from initial 000090–000092 drafts because slots 000086–000106 were claimed by other repos before apply) **LIVE on Render** `kombify-stackkits` Postgres: `release_channel` columns, `sk_node_deployment` mirror, `sk_kit_module_compat` resolver view.
- ADR-0018 implementation-status table updated: DB migrations + Admin (channel-promotion endpoints, resolver, node-deployments, UI) marked ✅ Shipped. Lessons-learned section added (sqlc-000106-fix, 000067-replay-fix, GO_VERSION 1.26.3 bump, renumbering rationale, best-effort PATCH note).
- North-Star reference doc the private kit update lifecycle doc — canonical landing page for the update lifecycle (TL;DR, diagram, three pillars, surfaces, phase roadmap, operator quick-start, cross-repo surfaces, architectural invariants). Linked from the public repository.

### Added

- **Tests/Release**: BaseKit live preflight (`scripts/release/basekit-live-preflight.ps1`), release-note parser tests, public export validation, website changelog smoke, and `production-tests.yml` inputs for the first SK-S1 fresh Ubuntu live run.
- Node Hub service-guide metadata in CUE, registry, and generated catalog paths; the generated `base.<domain>` dashboard now starts with Getting Started, important links, and a compact enabled-service matrix with public Mintlify how-to links.
- ADR-0018 — Kit-Update-Lifecycle (Channels, Atomic-Snapshot, Compatibility-Resolver). See the private ADR-0018 record.
- Kit-update design consolidated into ADR-0018, the private kit update lifecycle doc, and the operator runbooks.
- CUE — `#ToolType` (`oss`/`managed`/`hybrid`) + `#ToolCategory` (curated 18-Set) in `base/tool_categorization.cue`.
- CUE — `#IaCDefaults` schema (`provider_versions`, `default_tags`, `backend`) in `base/iac-defaults.cue`.
- IaC — Shared `iac/defaults/` module (`main.tf`, `variables.tf`, `outputs.tf`, `README.md`) — kits import as `module "defaults"` and consume `module.defaults.tags`.
- Go — `internal/snapshot/` package: `Kopia` CLI wrapper (`kopia.go`) + `AtomicSnapshotter` orchestrating Kopia + tfstate copy + manifest.yaml (`atomic.go`). `ErrKopiaNotConfigured` is the canonical pre-flight failure.
- Go — `internal/registry/channel_resolver.go` — client for `/api/v1/sk/compat/resolve` with `ResolveResult.SummarizeReasons()` helper.
- CLI — `stackkit kit upgrade` (`cmd/stackkit/commands/kit_upgrade.go`) with flags `--to`, `--kit-channel`, `--module-channel`, `--allow-channel-mismatch`, `--dry-run`, `--auto-approve`, `--volumes`, `--snapshot-id`, `--endpoint`, `--token`. Pre-flight Kopia + resolver call + tofu plan + atomic-snapshot + tofu apply + admin PATCH (best-effort).
- CLI — `stackkit kit upgrade rollback` (`cmd/stackkit/commands/kit_upgrade_rollback.go`) with flags `--to-snapshot`, `--auto-approve`, `--skip-volume-restore`, `--kopia-restore-only`. Restores tfstate + Kopia volumes from a previous atomic-snapshot.
- CLI — `stackkit doctor --check-updates` — queries the Admin API for newer kit-versions in the current channel; appends `updates` and `updates-cta` rows to the doctor report. Network/admin failures degrade to `warn`, never `fail`.
- Schema — `pkg/models/DeploymentState` gains additive `KitVersionID`, `KitSemver`, `KitChannel`, `LastSnapshotDir` fields (all `omitempty`); state files written by older CLI versions still load.
- Operator runbooks — the private kit-upgrade runbook + the private kit-rollback runbook: pre-flight checklists, common flows, failure modes, timing expectations, manual recovery for kit-rollback.
- DB migrations (LIVE; in `kombify-DB/migrations/`):
  - `000107_sk_release_channels` — dual-level `release_channel` + `released_at` on `sk_stackkit` + `sk_module_version`, AFTER triggers for `action='channel_promote'`, a `target_kind` column on `sk_stackkit_audit_log`, and an inline backfill of existing versions to `stable`.
  - `000108_sk_node_deployment` — server-side mirror `(tenant_id, node_name) → (kit_slug, kit_version, kit_channel, module_versions, kopia_snapshot_id, tofu_state_path, status)`.
  - `000109_sk_compatibility_resolver_view` — VIEW `sk_kit_module_compat` as the resolver source.
- Tests — 48 new test cases (`internal/snapshot/`, `internal/registry/`, `cmd/stackkit/commands/kit_upgrade*`, `cmd/stackkit/commands/doctor_update*`); whole repo suite (30 packages) green.

### Pending (later in this phase)

- Admin: channel-promotion endpoints + resolver endpoint + node-deployments + UI pages shipped in kombify-Administration.
- Raise test coverage for update paths to 50% (T7).
- VM smoke test v1.0→v1.1 plus rollback (T9).
- Out-of-scope: Multi-Node-Rolling-Update (kit-update-phase-2), Auto-Promotion (kit-update-phase-3).

### Notes

- A Kopia repository becomes a mandatory update prerequisite: the operator must run `stackkit backup configure` before `stackkit kit upgrade` is admitted (ADR-0018 §3).
- Multi-node rolling updates explicitly belong to kit-update-phase-2, not Phase 1.
- Auto-promotion (edge → beta → stable via demand signal) explicitly belongs to kit-update-phase-3.

---

## Historical — Phase 1: Owner & Break-Glass Provisioning

> **Not an unreleased section.** This block documents the Owner & Break-Glass
> provisioning work that landed during the 0.3.x development cycle and is
> **LIVE**. It is retained here for historical continuity and is out of strict
> Keep-a-Changelog order by intent — the version headers above are the canonical
> release record. Do not treat it as pending work.

### Added

- `stackkit init` flags for owner provisioning:
  - `--cluster-mode={first|join}` (Phase 1: only `first` supported)
  - `--owner-source={local|cloud}` (Phase 1: only `local` supported; `cloud` errors with Phase-2 message)
  - `--owner-email`, `--owner-username`, `--owner-display-name`
  - `--recovery-passphrase-hash` (argon2id PHC; if missing, prompts interactively)
  - `--cloud-oidc-{issuer,client-id,client-secret-ref,foreign-subject}` (Phase 2 stubs)
- Per-node break-glass PocketID admin (`bg-{nodename}@local`) auto-generated during `stackkit apply`.
- Per-node TinyAuth static-cred (`bg-{nodename}-static`) as Layer-2 fallback for PocketID-down recovery.
- Encrypted recovery bundle in `/var/lib/stackkit/recovery/break-glass-{nodename}.age` (age-scrypt encryption with the user's recovery passphrase; default scrypt N=2^17, r=8, p=1).
- Plaintext convenience bundle next to the encrypted one (`.txt`, mode 0600, root-only).
- `stackkit break-glass list` / `show-bundle` / `rotate` (Phase-5 stub) sub-commands.
- PocketID `STATIC_API_KEY` lifecycle: generated by `stackkit init`, persisted in `<homelab>/.stackkit/pocketid-static-api-key` (mode 0600), wired into the pocketid container as `STATIC_API_KEY` env var via Terraform var.

### Changed

- CUE schemas:
  - `base/identity.cue` — added `#PocketIDOwner` (passkey-only; `source: local|cloud` with conditional required fields), `#TinyAuthStaticCred`.
  - `base/break-glass.cue` (new) — `#PocketIDBreakGlass`, `#BreakGlassBundle`, `#BundleContents`, `#BundlePayload`.
  - `base/cluster.cue` (new) — `#ClusterMode` stub for Phase 4.
- PocketID image pinned to `ghcr.io/pocket-id/pocket-id:v2` (currently v2.6.2). PocketID v2 is passkey-only — there is no password-based authentication.

### Out of Scope (later phases)

- `--owner-source=cloud` and Cloud-OIDC upstream (Phase 2)
- TechStack-bootstrap-token API + wallet integration (Phase 3)
- Multi-node cluster join / `stackkit cluster join-token` (Phase 4)
- `stackkit break-glass rotate` real implementation, audit logs, auto-rotation (Phase 5)

See ADR-0018, the private kit update lifecycle doc, and [ROADMAP.md](ROADMAP.md) for the current roadmap.
