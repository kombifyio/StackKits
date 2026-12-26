package appsetup

func buildEcosystemReport(ecosystem string, snap *haSnapshot, loxone *LoxoneDirectObservation) SmartHomeIntegrationReport {
	switch ecosystem {
	case EcosystemSmartThings:
		entries := entriesSlice(snap.entries["smartthings"])
		flows := flowsSlice(snap.flows["smartthings"])
		hasCreds := len(snap.appCreds["smartthings"]) > 0
		loaded := hasLoadedEntry(entries)
		status := "not_configured"
		switch {
		case loaded:
			status = "configured"
		case !snap.summary.CloudComponentLoaded:
			status = "prerequisite_missing"
		case len(entries) > 0:
			status = "error"
		case len(flows) > 0:
			status = "consent_required"
		}
		pathStatus := SmartHomeIntegrationPathStatus{
			ID:                            PathSmartThings,
			DisplayName:                   "Home Assistant SmartThings (OAuth2 Cloud Push)",
			HADomain:                      "smartthings",
			Mediation:                     "ha-mediated",
			Direction:                     "ingestion",
			Status:                        status,
			Entries:                       entries,
			InProgressFlows:               flows,
			ApplicationCredentialsPresent: hasCreds,
			GuidedConsentRequired:         true,
			LocalNetworkDependency:        false,
			CloudDependency:               true,
			Notes: []string{
				"Home Assistant Core 2026.9.4 SmartThings uses OAuth2 (`application_credentials` + `cloud` component) rather than legacy PATs.",
				"kombify Gateway also maintains a separate direct cloud status-only SmartThings adapter outside StackKits.",
			},
		}
		nextSteps := []string{}
		if !loaded {
			if !snap.summary.CloudComponentLoaded {
				nextSteps = append(nextSteps, "Ensure Home Assistant loads `cloud` (included in `default_config:`) before starting the SmartThings OAuth config flow.")
			}
			nextSteps = append(nextSteps, "Use the same owner file or verified connector for `stackkit setup smart-home-integrations configure --integration-file <file> --owner-approve --json` with ecosystem `smartthings` to register OAuth application credentials (if custom) and open the guided Samsung OAuth consent URL.")
		}
		return SmartHomeIntegrationReport{
			Ecosystem:   EcosystemSmartThings,
			DisplayName: "Samsung SmartThings",
			Mediation:   "ha-mediated",
			Direction:   "ingestion",
			ReadOnly:    false,
			Status:      status,
			Prerequisites: []SmartHomeIntegrationPrerequisite{
				{ID: "ha-cloud-component", Kind: "cloud", Satisfied: yesNo(snap.summary.CloudComponentLoaded), Summary: "Home Assistant `cloud` component loaded (checked by smartthings config_flow.py)."},
				{ID: "ha-external-https", Kind: "cloud", Satisfied: yesNo(snap.summary.ExternalURLHTTPS), Summary: "Publicly trusted HTTPS external URL (or Nabu Casa Cloud); self-signed certificates are rejected by Samsung SmartThings Cloud API."},
				{ID: "samsung-oauth-consent", Kind: "guided_consent", Satisfied: yesNo(loaded), Summary: "Owner interactive Samsung account OAuth consent in browser (never automated)."},
				{ID: "smartthings-api-plan", Kind: "external_service", Satisfied: "unknown", Summary: "Active Samsung SmartThings Developer/Business API plan (legacy free PATs deprecated by Samsung)."},
			},
			Paths: []SmartHomeIntegrationPathStatus{pathStatus},
			ExternalLimitations: []string{
				"Requires Samsung SmartThings Cloud API connectivity and an active Samsung API plan; no local-only SmartThings Hub API exists.",
				"Interactive Samsung account OAuth consent must be completed by the owner in a browser.",
				"Self-signed TLS certificates are not accepted for SmartThings OAuth callbacks.",
			},
			NextSteps: nextSteps,
		}

	case EcosystemLoxone:
		directStatus := "direct_unconfigured"
		if loxone != nil && loxone.CredentialFilePresent && loxone.CredentialFileValid {
			directStatus = "direct_ready"
			if loxone.Probed && !loxone.ProbeSucceeded {
				directStatus = "error"
			}
		}
		haEntries := []SmartHomeIntegrationEntry{}
		haFlows := []SmartHomeIntegrationFlowSummary{}
		haNote := "Home Assistant Core 2026.9.4 ships no built-in `loxone` integration; StackKits preserves the direct read-only Miniserver `LoxAPP3.json` import and never installs unverified HACS/custom integrations."
		haPathStatus := "unavailable_in_ha_core"
		if snap != nil {
			haEntries = entriesSlice(snap.entries["loxone"])
			haFlows = flowsSlice(snap.flows["loxone"])
			if hasLoadedEntry(haEntries) {
				haPathStatus = "custom_entry_observed"
				haNote = "A user-installed custom `loxone` integration entry was observed in Home Assistant and is left untouched."
			}
		} else {
			haNote = "Home Assistant was not queried (direct Loxone inspection only); Home Assistant Core ships no built-in `loxone` integration."
		}
		prereqs := []SmartHomeIntegrationPrerequisite{
			{ID: "loxone-lan-https", Kind: "local_network", Satisfied: func() string {
				if loxone != nil && loxone.Probed {
					return yesNo(loxone.ProbeSucceeded)
				}
				if loxone != nil && loxone.HTTPSBaseURL {
					return "unknown"
				}
				return "no"
			}(), Summary: "Local HTTPS reachability from the StackKits node to the Loxone Miniserver (`/data/LoxAPP3.json`), with optional pinned `caPem`."},
			{ID: "loxone-node-credential", Kind: "credentials", Satisfied: yesNo(loxone != nil && loxone.CredentialFilePresent && loxone.CredentialFileValid), Summary: "Node-local private `.stackkit/loxone-credential.json` (`stackkit.loxone-credential/v1`) with a least-privilege read-only Loxone user."},
		}
		nextSteps := []string{}
		if directStatus != "direct_ready" {
			nextSteps = append(nextSteps, "Place the private Miniserver access document at `.stackkit/loxone-credential.json` (mode 0600) with HTTPS `baseUrl`, read-only `user`, `password`, and optional `caPem`.")
		}
		nextSteps = append(nextSteps, "Import rooms and controls read-only into the household Home Graph with `stackkit setup loxone-import --credential-file .stackkit/loxone-credential.json --graph-file <home-graph.json> --json`.")
		return SmartHomeIntegrationReport{
			Ecosystem:     EcosystemLoxone,
			DisplayName:   "Loxone Miniserver",
			Mediation:     "direct-read-only",
			Direction:     "read-only-import",
			ReadOnly:      true,
			Status:        directStatus,
			Prerequisites: prereqs,
			Paths: []SmartHomeIntegrationPathStatus{
				{
					ID:                     PathLoxoneDirectImport,
					DisplayName:            "Direct Loxone Miniserver Structure Import (LoxAPP3.json, read-only)",
					Mediation:              "direct-read-only",
					Direction:              "read-only-import",
					Status:                 directStatus,
					Entries:                []SmartHomeIntegrationEntry{},
					InProgressFlows:        []SmartHomeIntegrationFlowSummary{},
					GuidedConsentRequired:  false,
					LocalNetworkDependency: true,
					CloudDependency:        false,
					Notes: []string{
						"Preserves existing `stackkit setup loxone-import` direct read-only HTTPS import of `/data/LoxAPP3.json`.",
						"Miniserver configuration stays owned by Loxone Config; StackKits never writes to a Miniserver.",
					},
				},
				{
					ID:                     PathLoxoneHomeAssistantCore,
					DisplayName:            "Home Assistant Core Built-in Loxone Integration",
					HADomain:               "loxone",
					Mediation:              "unavailable-in-ha-core",
					Direction:              "bidirectional",
					Status:                 haPathStatus,
					Entries:                haEntries,
					InProgressFlows:        haFlows,
					GuidedConsentRequired:  false,
					LocalNetworkDependency: true,
					CloudDependency:        false,
					Notes:                  []string{haNote},
				},
			},
			LoxoneDirect: loxone,
			ExternalLimitations: []string{
				"Home Assistant Core includes no official built-in Loxone integration; community integrations (such as PyLoxone/HACS) are not bundled or auto-installed by StackKits.",
				"Loxone Miniserver structure import (`LoxAPP3.json`) is strictly read-only; configuration changes belong to Loxone Config.",
				"Loxone has no floor model; floors remain managed in kombify.",
			},
			NextSteps: nextSteps,
		}

	case EcosystemKNX:
		entries := entriesSlice(snap.entries["knx"])
		flows := flowsSlice(snap.flows["knx"])
		loaded := hasLoadedEntry(entries)
		bridged := snap.dockerBridgeIsolated()
		// KNX entry titles are editable. A loaded entry or an open multicast
		// socket does not establish that the gateway can be reached.
		disconnected := loaded && snap.facts.knxConnected != nil && !*snap.facts.knxConnected
		status := "not_configured"
		switch {
		case disconnected:
			status = "prerequisite_missing"
		case loaded:
			status = "configured"
		case len(entries) > 0:
			status = "error"
		case len(flows) > 0:
			status = "consent_required"
		}
		gatewaySatisfied := "unknown"
		if disconnected {
			gatewaySatisfied = "no"
		} else if loaded && snap.facts.knxTunnelCreated && snap.facts.knxConnected != nil && *snap.facts.knxConnected {
			gatewaySatisfied = "yes"
		}
		multicastSatisfied := "unknown"
		if bridged {
			multicastSatisfied = "no"
		}
		notes := []string{
			"Backed by Home Assistant Core `knx` config flow (`tunneling`, `tunneling_tcp`, `tunneling_tcp_secure`, `routing`, `routing_secure` and `automatic`).",
			"Group addresses and KNX device definitions remain authored in ETS and mapped inside Home Assistant.",
		}
		if bridged {
			notes = append(notes, "Home Assistant is running on an isolated Docker bridge network without L2 multicast (`224.0.23.12:3671`). Use unicast tunneling (`tunneling_tcp`, `tunneling_tcp_secure` or UDP `tunneling` with `routeBack` enabled) and omit `localIp`.")
		}
		nextSteps := []string{}
		if loaded && gatewaySatisfied == "unknown" {
			notes = append(notes, "A loaded KNX entry does not prove a live unicast tunnel. Confirm the connection type in Home Assistant and check a known group address before relying on device control.")
		}
		if disconnected {
			nextSteps = append(nextSteps, "Home Assistant reports a disconnected KNX interface. Check its gateway settings and network reachability before retrying setup.")
		} else if !loaded {
			if bridged {
				nextSteps = append(nextSteps, "Run `stackkit setup smart-home-integrations configure --integration-file <file> --owner-approve --json` with ecosystem `knx` and unicast `tunneling_tcp`, `tunneling_tcp_secure` or UDP `tunneling` (with `routeBack` enabled) pointing to the KNX/IP gateway host, leaving `localIp` omitted.")
			} else {
				nextSteps = append(nextSteps, "Use the same owner file or verified connector for `stackkit setup smart-home-integrations configure --integration-file <file> --owner-approve --json` with ecosystem `knx` and an explicit `connectionType` (`tunneling_tcp`, `tunneling_tcp_secure` or `tunneling` for unicast, or `routing`, `routing_secure` or `automatic` only where L2 multicast is verified).")
			}
		}
		return SmartHomeIntegrationReport{
			Ecosystem:   EcosystemKNX,
			DisplayName: "KNX Building Automation",
			Mediation:   "ha-mediated",
			Direction:   "bidirectional",
			ReadOnly:    false,
			Status:      status,
			Prerequisites: []SmartHomeIntegrationPrerequisite{
				{ID: "knx-ip-gateway", Kind: "local_network", Satisfied: gatewaySatisfied, Summary: "Reachable KNX/IP unicast tunneling interface (TCP/UDP port 3671) or KNX/IP multicast router (224.0.23.12:3671) on the LAN."},
				{ID: "knx-multicast-host-network", Kind: "local_network", Satisfied: multicastSatisfied, Summary: "Unicast tunneling (`tunneling_tcp`, `tunneling_tcp_secure` or UDP `tunneling` with `routeBack` enabled) works across Docker bridge networks. `automatic`, `routing` and `routing_secure` require L2 multicast reachability."},
				{ID: "knx-secure-credentials", Kind: "credentials", Satisfied: "unknown", Summary: "KNX IP Secure requires ETS manual secure credentials (`userId`, `userPassword`, `deviceAuthentication` or `backboneKey`) in a private node file, or uploading `.knxkeys` in Home Assistant UI."},
			},
			Paths: []SmartHomeIntegrationPathStatus{{
				ID:                     PathKNX,
				DisplayName:            "Home Assistant KNX Integration (Tunneling / Routing / IP Secure)",
				HADomain:               "knx",
				Mediation:              "ha-mediated",
				Direction:              "bidirectional",
				Status:                 status,
				Entries:                entries,
				InProgressFlows:        flows,
				GuidedConsentRequired:  false,
				LocalNetworkDependency: true,
				CloudDependency:        false,
				Notes:                  notes,
			}},
			ExternalLimitations: []string{
				"KNX IP multicast routing and automatic gateway discovery require L2 multicast reachability (standard Docker bridge networking blocks multicast and separate host-networking work is outside this slice).",
				"ETS `.knxkeys` file upload uses Home Assistant's UI file uploader. Manual KNX Secure credentials can be configured via private workspace JSON.",
			},
			NextSteps: nextSteps,
		}

	case EcosystemGoogleHome:
		manualExposureLoaded := snap.components["google_assistant"]
		cloudGoogleConfigured := snap.facts.cloudGoogle.Observed && snap.facts.cloudGoogle.LoggedIn && snap.facts.cloudGoogle.GoogleEnabled && snap.facts.cloudGoogle.GoogleRegistered
		cloudGooglePendingLink := snap.facts.cloudGoogle.Observed && snap.facts.cloudGoogle.LoggedIn && snap.facts.cloudGoogle.GoogleEnabled && !snap.facts.cloudGoogle.GoogleRegistered
		exposureLoaded := manualExposureLoaded || cloudGoogleConfigured

		sdkEntries := entriesSlice(snap.entries["google_assistant_sdk"])
		sdkFlows := flowsSlice(snap.flows["google_assistant_sdk"])
		sdkCreds := len(snap.appCreds["google_assistant_sdk"]) > 0
		sdkLoaded := hasLoadedEntry(sdkEntries)

		nestEntries := entriesSlice(snap.entries["nest"])
		nestFlows := flowsSlice(snap.flows["nest"])
		nestCreds := len(snap.appCreds["nest"]) > 0
		nestLoaded := hasLoadedEntry(nestEntries)

		exposureStatus := "not_configured"
		switch {
		case exposureLoaded:
			exposureStatus = "configured"
		case cloudGooglePendingLink:
			exposureStatus = "consent_required"
		}
		sdkStatus := "not_configured"
		switch {
		case sdkLoaded:
			sdkStatus = "configured"
		case len(sdkEntries) > 0:
			sdkStatus = "error"
		case len(sdkFlows) > 0:
			sdkStatus = "consent_required"
		}
		nestStatus := "not_configured"
		switch {
		case nestLoaded:
			nestStatus = "configured"
		case len(nestEntries) > 0:
			nestStatus = "error"
		case len(nestFlows) > 0:
			nestStatus = "consent_required"
		}

		overall := "not_configured"
		configuredCount := 0
		if exposureLoaded {
			configuredCount++
		}
		if sdkLoaded {
			configuredCount++
		}
		if nestLoaded {
			configuredCount++
		}
		switch {
		case configuredCount == 3:
			overall = "configured"
		case configuredCount > 0:
			overall = "partially_configured"
		case cloudGooglePendingLink || len(sdkFlows) > 0 || len(nestFlows) > 0:
			overall = "consent_required"
		}

		exposureReachSatisfied := "unknown"
		switch {
		case cloudGoogleConfigured || cloudGooglePendingLink:
			exposureReachSatisfied = "yes"
		case !snap.summary.ExternalURLHTTPS && (!snap.summary.CloudComponentLoaded || snap.facts.cloudGoogle.Observed):
			exposureReachSatisfied = "no"
		}

		exposureNotes := []string{
			"Home Assistant Core 2026.9.4 `google_assistant` has no UI config flow. On the managed StackKits Home Assistant Container, `/config/configuration.yaml` is read-only and Traefik forward-auth guards `/api/google_assistant`, so Home Assistant Cloud (Nabu Casa) or Matter multi-admin are the operable Google Home exposure paths, while manual `google_assistant` YAML belongs on an external or HAOS Home Assistant instance.",
			"Exposure only pushes selected HA entities to Google Home and does not ingest third-party Google Home devices into HA.",
		}
		switch {
		case cloudGoogleConfigured:
			exposureNotes = append(exposureNotes, "Home Assistant Cloud (Nabu Casa) Google Assistant exposure is enabled and linked via `cloud/status`.")
		case cloudGooglePendingLink:
			exposureNotes = append(exposureNotes, "Home Assistant Cloud (Nabu Casa) Google Assistant exposure is enabled via `cloud/status` and awaits linking in the Google Home app.")
		case snap.summary.CloudComponentLoaded && !snap.facts.cloudGoogle.Observed:
			exposureNotes = append(exposureNotes, "Home Assistant `cloud` is loaded, but `cloud/status` evidence was unavailable, so Nabu Casa Google Assistant exposure remains unknown.")
		}

		nextSteps := []string{}
		if cloudGooglePendingLink {
			nextSteps = append(nextSteps, "Complete Google Home exposure by linking Home Assistant Cloud in the Google Home app.")
		} else if !exposureLoaded {
			nextSteps = append(nextSteps, "To expose HA entities to Google Home on the managed container, sign in to Home Assistant Cloud (Nabu Casa) and enable Google Assistant or use Matter multi-admin. Manual `google_assistant` YAML requires an external or HAOS Home Assistant instance.")
		}
		if !sdkLoaded {
			nextSteps = append(nextSteps, "SDK commands/broadcasts (HA -> Google Assistant): run `configure` with path `google-assistant-sdk` to register OAuth application credentials and obtain the browser consent URL.")
		}
		if !nestLoaded {
			nextSteps = append(nextSteps, "Nest hardware ingestion (Google Nest -> HA): run `configure` with path `google-nest` after enabling the Google Device Access (SDM) project to obtain the browser consent URL.")
		}

		return SmartHomeIntegrationReport{
			Ecosystem:   EcosystemGoogleHome,
			DisplayName: "Google Home / Google Assistant / Google Nest",
			Mediation:   "ha-mediated",
			Direction:   "dual-direction",
			ReadOnly:    false,
			Status:      overall,
			Prerequisites: []SmartHomeIntegrationPrerequisite{
				{ID: "google-owner-consent", Kind: "guided_consent", Satisfied: yesNo(exposureLoaded || sdkLoaded || nestLoaded), Summary: "Owner interactive Google linking or OAuth consent in browser. Automated personal Google sign-in is strictly prohibited."},
				{ID: "google-exposure-https", Kind: "cloud", Satisfied: exposureReachSatisfied, Summary: "Exposing HA entities to Google Home requires Home Assistant Cloud (Nabu Casa) on the managed container, or a publicly trusted unauthenticated HTTPS fulfillment endpoint and manual `google_assistant` YAML on an external or HAOS instance. A LAN private-CA HTTPS URL alone does not satisfy this check."},
				{ID: "google-nest-sdm", Kind: "external_service", Satisfied: yesNo(nestLoaded), Summary: "Google Nest ingestion (`nest`) requires a Google Cloud Project, Google Device Access (SDM) registration ($5 one-time Google fee) and Cloud Pub/Sub."},
			},
			Paths: []SmartHomeIntegrationPathStatus{
				{
					ID:                     PathGoogleAssistantExposure,
					DisplayName:            "Google Home Exposure (`google_assistant`, HA to Google Home)",
					HADomain:               "google_assistant",
					Mediation:              "ha-mediated",
					Direction:              "exposure",
					Status:                 exposureStatus,
					Entries:                entriesSlice(snap.entries["google_assistant"]),
					InProgressFlows:        []SmartHomeIntegrationFlowSummary{},
					GuidedConsentRequired:  true,
					LocalNetworkDependency: false,
					CloudDependency:        true,
					Notes:                  exposureNotes,
				},
				{
					ID:                            PathGoogleAssistantSDK,
					DisplayName:                   "Google Assistant SDK (`google_assistant_sdk`: HA -> Google Assistant commands/broadcasts)",
					HADomain:                      "google_assistant_sdk",
					Mediation:                     "ha-mediated",
					Direction:                     "exposure",
					Status:                        sdkStatus,
					Entries:                       sdkEntries,
					InProgressFlows:               sdkFlows,
					ApplicationCredentialsPresent: sdkCreds,
					GuidedConsentRequired:         true,
					LocalNetworkDependency:        false,
					CloudDependency:               true,
					Notes: []string{
						"Sends text commands and speaker broadcasts from Home Assistant to Google Assistant via OAuth2 (`application_credentials`).",
						"Does not import Google Home device state back into Home Assistant.",
					},
				},
				{
					ID:                            PathGoogleNest,
					DisplayName:                   "Google Nest SDM (`nest`: Google Nest hardware -> HA ingestion)",
					HADomain:                      "nest",
					Mediation:                     "ha-mediated",
					Direction:                     "ingestion",
					Status:                        nestStatus,
					Entries:                       nestEntries,
					InProgressFlows:               nestFlows,
					ApplicationCredentialsPresent: nestCreds,
					GuidedConsentRequired:         true,
					LocalNetworkDependency:        false,
					CloudDependency:               true,
					Notes: []string{
						"Ingests supported Google Nest thermostats, cameras and doorbells into Home Assistant via Google Smart Device Management (SDM) OAuth2 + Pub/Sub.",
						"For Matter-compatible devices managed in Google Home, pair via Matter multi-admin instead of Google Cloud.",
					},
				},
			},
			ExternalLimitations: []string{
				"Personal Google account sign-in is never automated. OAuth consent and Google Home linking must be completed interactively by the owner.",
				"On the managed StackKits Home Assistant Container, `/config/configuration.yaml` is read-only and Traefik forward-auth guards `/api/google_assistant`, so manual `google_assistant` YAML is inoperable there. Use Home Assistant Cloud (Nabu Casa) or Matter multi-admin instead, or use an external or HAOS Home Assistant instance.",
				"Home Assistant cannot ingest arbitrary third-party Google Home cloud devices directly. Use `nest` for Nest SDM hardware, `google_assistant_sdk` for outbound commands and broadcasts, or Matter multi-admin for Matter devices.",
				"On-device Android Google Home APIs belong to the mobile Companion app, outside StackKits.",
			},
			NextSteps: nextSteps,
		}

	case EcosystemAppleHomeKit:
		bridgeEntries := entriesSlice(snap.entries["homekit"])
		bridgeFlows := flowsSlice(snap.flows["homekit"])
		bridgeLoaded := hasLoadedEntry(bridgeEntries)

		deviceEntries := entriesSlice(snap.entries["homekit_controller"])
		deviceFlows := flowsSlice(snap.flows["homekit_controller"])
		deviceLoaded := hasLoadedEntry(deviceEntries)

		bridged := snap.dockerBridgeIsolated()
		homeKitCompanion := snap.homeKitBridgeCompanionActive()
		bridgeBlocked := bridged && !homeKitCompanion
		bridgeReachable := bridgeLoaded && !bridgeBlocked

		bridgeStatus := "not_configured"
		switch {
		case bridgeBlocked:
			bridgeStatus = "prerequisite_missing"
		case bridgeLoaded:
			bridgeStatus = "configured"
		case len(bridgeEntries) > 0:
			bridgeStatus = "error"
		case len(bridgeFlows) > 0:
			bridgeStatus = "consent_required"
		}
		deviceStatus := "not_configured"
		switch {
		case deviceLoaded:
			deviceStatus = "configured"
		case len(deviceFlows) > 0:
			deviceStatus = "discovered_unpaired"
		case len(deviceEntries) > 0:
			deviceStatus = "error"
		case bridged:
			deviceStatus = "prerequisite_missing"
		}

		overall := "not_configured"
		switch {
		case bridgeReachable && deviceLoaded:
			overall = "configured"
		case bridgeReachable || deviceLoaded:
			overall = "partially_configured"
		case len(deviceFlows) > 0:
			overall = "discovered_unpaired"
		case len(bridgeFlows) > 0 && !bridgeBlocked:
			overall = "consent_required"
		case bridgeStatus == "prerequisite_missing" && deviceStatus == "prerequisite_missing":
			overall = "prerequisite_missing"
		case bridgeStatus == "error" || deviceStatus == "error":
			overall = "error"
		case bridgeStatus == "prerequisite_missing" || deviceStatus == "prerequisite_missing":
			overall = "prerequisite_missing"
		}

		lanMdnsSatisfied := "unknown"
		if homeKitCompanion {
			lanMdnsSatisfied = "yes"
		} else if bridged {
			lanMdnsSatisfied = "no"
		}
		pairingConsentSatisfied := "no"
		if deviceLoaded {
			pairingConsentSatisfied = "yes"
		} else if bridgeReachable {
			pairingConsentSatisfied = "unknown"
		}

		bridgeNotes := []string{
			"Exposes explicitly chosen Home Assistant domains from Home Assistant 2026.9.4's 28 supported HomeKit domains to the Apple Home app and Siri.",
			"StackKits refuses exposing `lock` or `alarm_control_panel` unless `allowHighRiskDomains` is set to true, and refuses `camera` alone because Home Assistant strips `camera` from `include_domains` and an empty filter would expose every entity.",
		}
		if homeKitCompanion {
			bridgeNotes = append(bridgeNotes, "Opt-in private HomeKit Bridge LAN companion (`homekit-bridge-lan`) is active on this node, announcing the single HomeKit Bridge on TCP 21064 over the owner-selected private IPv4 address while Home Assistant stays bridge-isolated. Accessory-mode domains requiring extra HAP ports (`21065+`, such as `camera`, `lock`, `media_player`, `remote`) remain unavailable through the single-bridge companion.")
		} else if bridged {
			bridgeNotes = append(bridgeNotes, "Home Assistant is running on an isolated Docker bridge network without host networking, blocking LAN mDNS and leaving HAP TCP ports (`21064+`) unpublished. Enable the opt-in private HomeKit Bridge companion (`lan-discovery=true` and `homekit-bridge-ip=<private IPv4>`) on a private home node, use Matter multi-admin (`lan-discovery` and `matter-server`), or use an external or HAOS Home Assistant instance (`home-assistant-haos` or `home-assistant-existing`).")
		}
		deviceNotes := []string{
			"Pairs Works with Apple HomeKit accessories directly into Home Assistant over local HAP without requiring an Apple TV or HomePod.",
			"Accessories already paired to Apple Home must be removed or reset before pairing with Home Assistant.",
		}
		if bridged && len(deviceFlows) == 0 && !deviceLoaded {
			deviceNotes = append(deviceNotes, "HomeKit Device discovery requires LAN mDNS (`_hap._tcp` and `_hap._udp`) or Bluetooth and has no manual IP flow, so it is unavailable on the managed bridged container.")
		}

		nextSteps := []string{}
		if bridgeBlocked {
			nextSteps = append(nextSteps, "For Apple Home exposure on a private managed home node, enable `lan-discovery=true` and `homekit-bridge-ip=<private IPv4>` (or Matter multi-admin with `lan-discovery` and `matter-server`), or use an external or HAOS Home Assistant instance (`home-assistant-haos` or `home-assistant-existing`).")
		} else if !bridgeLoaded {
			nextSteps = append(nextSteps, "For HomeKit Bridge from HA to Apple Home, run `configure` with path `homekit-bridge` and explicit allowlisted `includeDomains`, then scan the Home Assistant notification QR or PIN in the Apple Home app.")
		}
		if len(deviceFlows) > 0 {
			nextSteps = append(nextSteps, "For HomeKit Device from accessory to HA, pair a discovered accessory by running `configure` with path `homekit-device`, its observed `flowId` and the 8-digit setup `pairingCode` in a private file.")
		} else if !deviceLoaded {
			if bridged {
				nextSteps = append(nextSteps, "HomeKit Device discovery is unavailable on the managed bridged container because LAN mDNS and Bluetooth are isolated. Use Matter multi-admin or an external or HAOS Home Assistant instance.")
			} else {
				nextSteps = append(nextSteps, "For HomeKit Device from accessory to HA, place an unpaired HomeKit accessory on the same LAN mDNS segment so Home Assistant discovers it under `homekit_controller`.")
			}
		}

		return SmartHomeIntegrationReport{
			Ecosystem:   EcosystemAppleHomeKit,
			DisplayName: "Apple HomeKit",
			Mediation:   "ha-mediated",
			Direction:   "dual-direction",
			ReadOnly:    false,
			Status:      overall,
			Prerequisites: []SmartHomeIntegrationPrerequisite{
				{ID: "homekit-lan-mdns", Kind: "local_network", Satisfied: lanMdnsSatisfied, Summary: "Local LAN mDNS/Bonjour multicast and published HAP TCP ports (`21064+`). Isolated Docker bridge networking blocks mDNS and leaves HAP ports unreachable."},
				{ID: "homekit-pairing-consent", Kind: "guided_consent", Satisfied: pairingConsentSatisfied, Summary: "Bridge pairing requires scanning the HA QR or PIN in Apple Home. Device pairing requires the physical 8-digit accessory PIN."},
			},
			Paths: []SmartHomeIntegrationPathStatus{
				{
					ID:                     PathHomeKitBridge,
					DisplayName:            "HomeKit Bridge (`homekit`, HA to Apple Home and Siri)",
					HADomain:               "homekit",
					Mediation:              "ha-mediated",
					Direction:              "exposure",
					Status:                 bridgeStatus,
					Entries:                bridgeEntries,
					InProgressFlows:        bridgeFlows,
					GuidedConsentRequired:  true,
					LocalNetworkDependency: true,
					CloudDependency:        false,
					Notes:                  bridgeNotes,
				},
				{
					ID:                     PathHomeKitDevice,
					DisplayName:            "HomeKit Device (`homekit_controller`, HomeKit accessories to HA)",
					HADomain:               "homekit_controller",
					Mediation:              "ha-mediated",
					Direction:              "ingestion",
					Status:                 deviceStatus,
					Entries:                deviceEntries,
					InProgressFlows:        deviceFlows,
					GuidedConsentRequired:  true,
					LocalNetworkDependency: true,
					CloudDependency:        false,
					Notes:                  deviceNotes,
				},
			},
			ExternalLimitations: []string{
				"HomeKit Bridge and HomeKit Device rely on LAN mDNS/Bonjour and direct HAP reachability. Standard Docker bridge networking isolates mDNS and leaves HAP TCP ports (`21064+`) unpublished.",
				"Away-from-home Apple Home access to a HomeKit Bridge requires an Apple Home Hub (Apple TV or HomePod).",
				"On-device iOS HomeKit integration belongs to the mobile Companion app, outside StackKits.",
			},
			NextSteps: nextSteps,
		}

	case EcosystemMatter:
		entries := entriesSlice(snap.entries["matter"])
		flows := flowsSlice(snap.flows["matter"])
		loaded := hasLoadedEntry(entries)
		status := "not_configured"
		switch {
		case loaded:
			status = "configured"
		case len(entries) > 0:
			status = "error"
		case len(flows) > 0:
			status = "consent_required"
		}
		nextSteps := []string{}
		if !loaded {
			nextSteps = append(nextSteps, "With lan-discovery and matter-server enabled on a home node, use ws://127.0.0.1:5580/ws inside Home Assistant. For an existing Matter Server, use its owner-supplied WebSocket URL.")
		} else {
			nextSteps = append(nextSteps, "Commission new Matter devices using the Home Assistant Companion App (BLE) or multi-admin setup codes.")
		}
		return SmartHomeIntegrationReport{
			Ecosystem:   EcosystemMatter,
			DisplayName: "Matter",
			Mediation:   "ha-mediated",
			Direction:   "bidirectional",
			ReadOnly:    false,
			Status:      status,
			Prerequisites: []SmartHomeIntegrationPrerequisite{
				{ID: "matter-server-ws", Kind: "external_service", Satisfied: yesNo(loaded), Summary: "A compatible Matter Server WebSocket endpoint. The local companion uses ws://127.0.0.1:5580/ws inside Home Assistant."},
				{ID: "matter-lan-ipv6-mdns", Kind: "local_network", Satisfied: "unknown", Summary: "Host IPv6 link-local addressing and mDNS on the Matter Server host (plus a Thread Border Router for Matter-over-Thread devices)."},
				{ID: "matter-commissioning", Kind: "guided_consent", Satisfied: "unknown", Summary: "Physical Matter QR/pairing code commissioning via Home Assistant Companion App or multi-admin code."},
			},
			Paths: []SmartHomeIntegrationPathStatus{{
				ID:                     PathMatter,
				DisplayName:            "Home Assistant Matter integration",
				HADomain:               "matter",
				Mediation:              "ha-mediated",
				Direction:              "bidirectional",
				Status:                 status,
				Entries:                entries,
				InProgressFlows:        flows,
				GuidedConsentRequired:  true,
				LocalNetworkDependency: true,
				CloudDependency:        false,
				Notes: []string{
					"The optional local Matter.js Server listens on a private Unix socket. Home Assistant uses a container-local WebSocket adapter.",
					"Home Assistant validates WebSocket connectivity and server schema compatibility before creating the config entry.",
				},
			}},
			ExternalLimitations: []string{
				"Home Assistant Container has no Supervisor. Select the local Matter Server explicitly or provide a compatible server.",
				"Matter requires IPv6 link-local and mDNS on the Matter Server network; Matter-over-Thread devices additionally require a Thread Border Router.",
			},
			NextSteps: nextSteps,
		}
	}
	return SmartHomeIntegrationReport{Ecosystem: ecosystem, Status: "error"}
}
