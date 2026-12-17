---
name: smart-home-ecosystem-integrations
description: Inspect and configure SmartThings, KNX, Google Home, HomeKit and Matter on the selected Home Assistant Container, or import a Loxone Miniserver structure read-only.
---

# Smart home integrations

Confirm the applied plan, instance owner, version, prerequisites and intended data direction before changing an integration.
For an external Home Assistant use its authorized management channel. For
openHAB follow [openHAB bindings](../openhab-bindings/SKILL.md). Home
Assistant's product MCP grants only its exposed operations.

## Inspect and approve

Inspect before offering a change. Prefer the active Home Assistant connector.
Use its original ensure request and operation ID as a pair.

```sh
stackkit setup smart-home-integrations inspect \
  --request-file "$CONNECTOR_REQUEST" --operation-id "$CONNECTOR_OPERATION" \
  --ecosystem all --json
```

For standalone owner access, substitute
`--credentials-file .stackkit/setup/home-assistant-owner.json` for both
connector flags. For direct Loxone inspection without Home Assistant, run
`stackkit setup smart-home-integrations inspect --ecosystem loxone --json`
(add `--probe-loxone` for an explicit read-only `/data/LoxAPP3.json` check)
or `stackkit setup loxone-import`.
The Miniserver structure import is read-only. Keep custom integrations,
existing graphs and user assignments intact.

Choose one request below and save it under the applied workspace as
`.stackkit/setup/integration-request.json` with mode `0600`. Keep passwords,
application secrets, keys and pairing codes in this private file. Never put
them in command arguments, a StackSpec, chat, logs or evidence. Check owner
approval for the exact operation, then run one step.

```sh
stackkit setup smart-home-integrations configure \
  --request-file "$CONNECTOR_REQUEST" --operation-id "$CONNECTOR_OPERATION" \
  --integration-file .stackkit/setup/integration-request.json \
  --owner-approve --json
```

The equivalent lifecycle tools are `stackkit_smart_home_integrations_inspect`
and `stackkit_smart_home_integrations_configure`. Use confined file paths.
A mutation requires the exact operation confirmation and owner approval.

## Local integrations

For a known KNX gateway on the managed bridged container, use an explicit
unicast tunnel (`tunneling_tcp`, `tunneling_tcp_secure` or UDP `tunneling`
with `routeBack` enabled). Unicast tunnels traverse outbound container NAT
without host networking. Leave `localIp` omitted on a bridged container so
Home Assistant binds inside its container namespace rather than failing on a
host LAN IP. The IP below is an example. Use the IP and tunnel mode assigned
by the KNX administrator.

```json
{
  "schemaVersion": "stackkit.smart-home-integration-request/v1",
  "ecosystem": "knx",
  "knx": {"connectionType": "tunneling", "host": "192.168.10.50", "port": 3671, "routeBack": true}
}
```

Plain TCP uses `tunneling_tcp`. Secure TCP requires `tunneling_tcp_secure`,
`userId` from 1 through 127, `userPassword` and `deviceAuthentication`.
Multicast `automatic`, `routing` and `routing_secure` require L2 multicast
reachability (`224.0.23.12:3671`) and are refused when Home Assistant runs on
an isolated Docker bridge. On a multicast-capable network, routing needs an
unused individual address and the correct multicast group, and
`routing_secure` adds the 32-hex-digit `backboneKey` with optional
`syncLatencyTolerance` from 400 through 4000 ms. Use the Home Assistant UI
for an ETS `.knxkeys` upload. Verify group addresses before enabling
automations.

For the local Matter.js companion first enable `lan-discovery` and
`matter-server` on the home node and apply the reviewed plan. It uses
a private Unix socket, with the following URL inside Home Assistant.

```json
{
  "schemaVersion": "stackkit.smart-home-integration-request/v1",
  "ecosystem": "matter",
  "matter": {"serverUrl": "ws://127.0.0.1:5580/ws"}
}
```

For an existing Matter server use the owner's verified WebSocket URL.
Check IPv6, mDNS and a Thread Border Router when needed. The owner
commissions devices using the Home Assistant Companion app or multi-admin.

HomeKit Bridge (`homekit-bridge`) and HomeKit Device (`homekit-device`) need
LAN mDNS and direct HAP reachability. By default on the managed bridged Home
Assistant Container, mDNS is isolated and HAP TCP ports (`21064+`) are not
published, so inspection reports `prerequisite_missing` and `homekit-bridge`
fails closed instead of creating an unreachable bridge. On a private home node
(`local` or `remote-private` exposure, never `public` or Cloud Kit), the owner
can explicitly enable `lan-discovery=true` and `homekit-bridge-ip=<RFC1918 IPv4>`
to run the unprivileged, read-only `homekit-bridge-lan` companion on TCP `21064`
while Home Assistant stays bridge-isolated. That companion forwards the single
bridge port `21064` only, so accessory-mode domains on extra HAP ports
(`21065+`: `camera`, `lock`, `media_player`, `remote`) and `homekit-device`
remain refused on the managed bridged container; prefer Matter multi-admin with
`lan-discovery` and `matter-server`, or use an external or HAOS Home Assistant
instance (`home-assistant-haos` or `home-assistant-existing`) for those.

Where LAN mDNS and HAP TCP ports are reachable (via the opt-in private
`homekit-bridge-lan` companion for bridge-mode domains, or directly on an
external/HAOS hub), share selected Home Assistant
domains with Apple Home using the bridge. Choose only domains from Home
Assistant 2026.9.4's 28 supported HomeKit domains and include at least one
bridged domain alongside `camera` because Home Assistant strips `camera` from
the bridge filter and an empty remaining filter would expose every entity.
Review every included entity. Including `camera`, `lock`, `media_player` or
`remote` creates separate accessory-mode entries on extra HAP ports
(`21065+`) and is refused on the single-bridge `homekit-bridge-lan` companion.
Locks and alarm panels require a separate decision and
`allowHighRiskDomains` set to true.

```json
{
  "schemaVersion": "stackkit.smart-home-integration-request/v1",
  "ecosystem": "apple-homekit",
  "path": "homekit-bridge",
  "homekitBridge": {"includeDomains": ["light", "switch"]}
}
```

The owner completes pairing from the QR code or PIN in Home Assistant
Notifications. The Matter controller's network settings do not forward
generic HomeKit mDNS.

To bring a discovered HomeKit accessory into Home Assistant, choose the exact
`homekit_controller` flow ID from inspection. Discovery requires LAN mDNS or
Bluetooth and has no manual IP flow. When no accessory is discovered on a
bridged container, inspection reports `prerequisite_missing`. To display a
dynamic PIN on a discovered accessory, run the following step first.

```json
{
  "schemaVersion": "stackkit.smart-home-integration-request/v1",
  "ecosystem": "apple-homekit",
  "path": "homekit-device",
  "homekitDevice": {"flowId": "discovered-flow-id", "startPairing": true}
}
```

Keep the same flow ID. Replace `startPairing` with `pairingCode` in
`XXX-XX-XXX` format in the private file. When the accessory already has
a printed PIN, submit that request directly.

## Samsung and Google consent

Use an existing application registration when available. For a new one
supply `clientId` and `clientSecret` together inside `oauth`. To register
without starting consent, omit `startOAuthFlow`. When Home Assistant
offers multiple implementations, set `implementation` to the owner's
selected one. Check the callback registered with the provider.

```json
{
  "schemaVersion": "stackkit.smart-home-integration-request/v1",
  "ecosystem": "smartthings",
  "oauth": {"startOAuthFlow": true}
}
```

Keep `configured.authorizeUrl` private. The owner opens it and approves in
the provider's browser. Never use a personal login on the owner's behalf.
Replace `SIGNED_FLOW_ID` in the examples with the complete signed
`configured.flowId` from that request. Keep it private and resume within
30 minutes in the original workspace. Use the same applied hub, access
method, connector enrollment if used, integration path and callback origin.
Do not use a raw Home Assistant ID or resend client credentials. If this
window closes, inspect the hub and resolve any pending consent before
starting again.

```json
{
  "schemaVersion": "stackkit.smart-home-integration-request/v1",
  "ecosystem": "smartthings",
  "oauth": {"resumeFlowId": "SIGNED_FLOW_ID"}
}
```

For outbound Google Assistant commands use `ecosystem` set to
`google-home` and `path` set to `google-assistant-sdk` for both requests.
Inspection checks Google Home exposure separately via Home Assistant Cloud
(`cloud/status`, reading only safe boolean state) and `google_assistant`. On
the managed container, expose entities through Home Assistant Cloud (Nabu
Casa) or Matter multi-admin because `/config/configuration.yaml` is read-only
and Traefik forward-auth guards `/api/google_assistant`. Reserve manual
`google_assistant` YAML for an external or HAOS Home Assistant instance. For
supported Nest hardware use Device Access with an existing Cloud project and
SDM access.

```json
{
  "schemaVersion": "stackkit.smart-home-integration-request/v1",
  "ecosystem": "google-home",
  "path": "google-nest",
  "oauth": {
    "startOAuthFlow": true,
    "cloudProjectId": "example-home",
    "deviceAccessProjectId": "device-access-project-id"
  }
}
```

After the owner approves, select the existing topic assigned to that
Device Access project and an existing subscription for the same topic.
Use only choices offered in the Home Assistant form. Only set `topicConfirmed` after verifying the assignment. Setup creates
no Google Cloud resources.

```json
{
  "schemaVersion": "stackkit.smart-home-integration-request/v1",
  "ecosystem": "google-home",
  "path": "google-nest",
  "oauth": {
    "resumeFlowId": "SIGNED_FLOW_ID",
    "topicName": "projects/example-home/topics/home-events",
    "topicConfirmed": true,
    "subscriptionName": "projects/example-home/subscriptions/home-events-ha"
  }
}
```

## Verify the result

Check `configured.status`, `configured.entryId`, `configured.entryState`,
`configured.consentRequired` and `nextSteps`. Repeat inspection. Treat
`consent_required` as pending. Preserve existing entries and investigate any
loading or permission failure in the correct installation. Verify the
desired entities with the owner before attempting a device action.
