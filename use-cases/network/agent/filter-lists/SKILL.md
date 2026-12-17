---
name: filter-lists
description: Set up a selected Pi-hole DNS filter on a trusted home network, verify a consenting client and preserve the existing resolver.
---

# Pi-hole filter lists

Confirm the applied plan selects `network=pihole` on a home node. Use the private HTTPS route and the administrator credential held by the node. Never paste the credential, domain history or client addresses into a receipt.

1. Check that the dashboard is serving, blocking is enabled and query logging, long-term history, DHCP and NTP serving remain off. Check the upstream resolver and any private zones with the owner. Never forward a resolver back to itself.
2. Keep the LAN listener off until the owner selects a trusted network. On an approved network, use the existing `lan-listener` setting and an explicit client or DNS forwarder that supports **TCP and UDP port 53535**. Keep the kit resolver on port 53. Leave the router and other clients unchanged.
3. On that client, check a local name and a known public name, then a domain from the selected block list. Compare UDP and TCP results. If the bridged container rejects a non-local origin, report the limitation and keep that client on its previous resolver. Never change listening mode to accept arbitrary origins.
4. Save the list settings and back up the `config` volume before edits. Restore it on an isolated node and repeat the same checks. To reverse the trial, return the test client to its earlier DNS setting before disabling the listener.

The StackKits AdGuard policy action belongs to AdGuard Home. Record DNS reachability separately from the web login and container health.

## Verify the installed policy

Run `stackkit setup network --owner-approve` with Pi-hole selected. The
read-only check uses the node’s custodied administrator password. It opens
a temporary Pi-hole v6 session, verifies the image version, DNS and web
ports, local listening scope, active blocking, enabled lists and a populated
gravity database. It checks that query history, DHCP and NTP are off, then
closes the session. A missing version or empty gravity database prevents a
successful receipt. Let the initial list update finish before checking again.

The receipt covers the installed settings. Verify actual DNS responses from
the selected client separately. Keep the environment-managed settings in
the plan and change filter lists in the private dashboard.
