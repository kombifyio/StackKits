---
name: openhab-bindings
description: Guide first administrator setup, bindings, private MQTT, KNX and recovery for the openHAB alternative.
---

# Set up openHAB

Use this guide when the applied plan selects `smart-home=openhab`. Keep the private route restricted to the owner until setup is complete. A new container can return HTTP 404 from `/rest/` while its services start.

## First owner setup and verification

Prepare `.stackkit/setup/openhab-owner.json` with mode `0600` and a unique password. Never put credentials in the command line, generated files or reports.

```json
{
  "username": "homelab",
  "password": "<your unique password>",
  "allowFirstOwnerRegistration": true
}
```

Use `allowFirstOwnerRegistration` only for an empty installation when the owner wants to create the first administrator. For an existing account, omit that field. Run the following command after applying the plan.

```sh
stackkit setup smart-home --credentials-file .stackkit/setup/openhab-owner.json --owner-approve --json
```

StackKits checks the installed version, signs in with OAuth and PKCE, verifies administrator access and checks that anonymous requests cannot read the administrator endpoints. It signs out of the temporary session. An unsuccessful login leaves existing users and passwords unchanged.

If `onboardingComplete` is false, finish the Main UI wizard. Choose the locale, time zone, location, persistence and add-ons. The wizard creates the overview page. Remove `allowFirstOwnerRegistration` and rerun setup to verify that page. Personal choices stay in Main UI.

## Connect a device

1. Install the required binding under **Settings → Bindings**.
2. Add the bridge or device under **Settings → Things**. Use an explicit LAN address. The bridged container has no USB passthrough and cannot rely on multicast discovery.
3. Check that the Thing is `ONLINE`. Link a read-only channel to an Item and compare its state with the device.

For MQTT, install the MQTT binding and add a broker Thing with the broker's reachable host, port, TLS settings and private credentials. When using the optional Mosquitto service, leave `home-assistant-link` off. Use an isolated test topic and remove the temporary Things and Items after the check.

For KNX, install the KNX binding and add the KNX/IP gateway in unicast tunnel mode, usually on port 3671. Keep the topology and group addresses in ETS. Supply any secure tunnel credentials through openHAB. Start with a read-only sensor group address.

## Check rules and recover data

Test a rule with two unbound Switch Items. Mirror the first switch to the second, check both states, and remove the temporary rule and Items. Keep physical devices out of this check.

Back up `conf`, `userdata` and `addons` together while the service is stopped. Restore them to an isolated instance and verify the administrator, Things and Items before enabling rules. The Home Assistant MCP endpoint, Assist and Home Assistant owner credentials belong to the Home Assistant installation.
