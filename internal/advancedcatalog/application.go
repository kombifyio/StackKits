package advancedcatalog

func applicationOperations() []Operation {
	operations := []Operation{}
	for _, verb := range []string{"inspect", "adopt", "verify", "release", "control"} {
		mutates := verb == "adopt" || verb == "release" || verb == "control"
		argv := []string{"application", verb, "--workload", "{workloadRef}", "--container-id", "{containerId}", "--json"}
		if mutates {
			argv = append(argv, "--operation-id", "{operationId}", "--owner-approve")
		}
		if verb == "adopt" {
			argv = append(argv, "--plan-digest", "{planDigest}")
		}
		if verb == "release" {
			argv = append(argv, "--adoption-id", "{adoptionId}")
		}
		if verb == "control" {
			argv = append(argv, "--action", "{applicationAction}")
		}
		optional := []OptionalArgs{}
		if verb == "inspect" || verb == "adopt" || verb == "verify" {
			optional = append(optional, OptionalArgs{Argv: []string{"--owner-file", "{ownerFile}"}, Description: "Private existing native Owner grant file; secret values never cross the dispatch contract."})
		}
		operations = append(operations, Operation{Operation: "application." + verb, Status: StatusAvailable, SinceRelease: SincePending, Summary: "Source-bound supported application " + verb + " through local Owner custody; no recreation or account bootstrap.", Command: "stackkit application " + verb, Argv: argv, OptionalArgs: optional, Mutates: mutates, Requires: Requirements{OwnerApproval: mutates}, Inputs: []Input{}, Results: []Outcome{{Status: "success", ContractRef: ref("stackkit.application-adoption/v1", "schemas/stackkit-application-adoption-v1.schema.json"), Description: "Source and authority-bound adoption evidence."}}, Events: []EventPhase{}, Modes: Modes{Standard: AdmissionAllowed, Advanced: AdmissionAllowed}})
	}
	for _, verify := range []bool{false, true} {
		name := "application.connector"
		optional := []OptionalArgs{}
		argv := []string{"setup", "connector", "--workload", "smart-home", "--request-file", "{connectorRequestFile}", "--operation-id", "{operationId}", "--json"}
		if verify {
			name += ".verify"
			argv = append(argv, "--verify-only")
			optional = append(optional, OptionalArgs{Argv: []string{"--observe-only"}, Description: "Verify the original receipt without renewing a key or rewriting the handover."})
		} else {
			argv = append(argv, "--owner-approve")
			optional = append(optional, OptionalArgs{Argv: []string{"--enable-assist-if-missing"}, Description: "Owner-approved enrollment may add a missing MCP Server with Assist. Existing entries are preserved."})
		}
		operations = append(operations, Operation{Operation: name, Status: StatusAvailable, SinceRelease: SincePending, Summary: "Home Assistant owner setup and local key maintenance. Receipt observation never changes the key.", Command: "stackkit setup connector", Argv: argv, OptionalArgs: optional, Mutates: !verify, Requires: Requirements{OwnerApproval: !verify}, Inputs: []Input{{Placeholder: "connectorRequestFile", ContractRef: ref("stackkit.home-assistant-connector-request/v1", "schemas/stackkit-home-assistant-connector-request-v1.schema.json"), Description: "Closed ensure/revoke request; external resource and revision are correlation only."}}, Results: []Outcome{{Status: "success", ContractRef: ref("stackkit.home-assistant-connector-result/v1", "schemas/stackkit-home-assistant-connector-result-v1.schema.json"), Description: "Exact signed setup receipt bytes verified against current node custody and local deployment."}}, Events: []EventPhase{}, Modes: Modes{Standard: AdmissionAllowed, Advanced: AdmissionAllowed}})
	}
	operations = append(operations, Operation{Operation: "application.home-graph.sync", Status: StatusAvailable, SinceRelease: SincePending, Summary: "Project the household home graph onto the exact local Home Assistant (kombify leading) or read its floors and areas (Home Assistant leading); the credential stays on the node; the only deletion in Home Assistant is an empty area kombify created that no room uses, when the person asked for it. Dispatched without a fresh owner approval: the owner's edit of the home graph in kombify is the approval.", Command: "stackkit setup home-graph", Argv: []string{"setup", "home-graph", "--workload", "smart-home", "--request-file", "{connectorRequestFile}", "--operation-id", "{operationId}", "--graph-file", "{homeGraphFile}", "--json"}, OptionalArgs: []OptionalArgs{}, Mutates: true, Requires: Requirements{OwnerApproval: false}, Inputs: []Input{{Placeholder: "connectorRequestFile", ContractRef: ref("stackkit.home-assistant-connector-request/v1", "schemas/stackkit-home-assistant-connector-request-v1.schema.json"), Description: "The ensure request of the active connector; external resource and revision are correlation only."}, {Placeholder: "homeGraphFile", ContractRef: ref("stackkit.home-graph-sync-request/v2", "schemas/stackkit-home-graph-sync-request-v2.schema.json"), Features: []string{"area-removal-refs"}, Description: "The kombify.home_graph.v1 document plus the drift items the owner chose to restore; at most 512 KiB."}}, Results: []Outcome{{Status: "success", ContractRef: ref("stackkit.home-graph-sync-result/v1", "schemas/stackkit-home-graph-sync-result-v1.schema.json"), Description: "Links, drift and a bounded Home Assistant floor and area inventory; devices are only counted."}}, Events: []EventPhase{}, Modes: Modes{Standard: AdmissionAllowed, Advanced: AdmissionAllowed}})
	operations = append(operations, Operation{Operation: "application.home-graph.adopt", Status: StatusAvailable, SinceRelease: SincePending, Summary: "Inventory an existing Home Assistant without writes, then apply the confirmed conflict decisions and leading system after a node-held registry backup. Leader changes use the same plan.", Command: "stackkit setup home-graph-adopt", Argv: []string{"setup", "home-graph-adopt", "--workload", "smart-home", "--request-file", "{connectorRequestFile}", "--operation-id", "{operationId}", "--adoption-file", "{homeGraphAdoptionFile}", "--json"}, OptionalArgs: []OptionalArgs{}, Mutates: true, Requires: Requirements{OwnerApproval: false}, Inputs: []Input{{Placeholder: "connectorRequestFile", ContractRef: ref("stackkit.home-assistant-connector-request/v1", "schemas/stackkit-home-assistant-connector-request-v1.schema.json"), Description: "The ensure request of the active connector; external resource and revision are correlation only."}, {Placeholder: "homeGraphAdoptionFile", ContractRef: ref("stackkit.home-graph-adoption-request/v2", "schemas/stackkit-home-graph-adoption-request-v2.schema.json"), Description: "Current graph and read-only inventory mode, or the inventory digest with explicit conflict decisions for apply; at most 512 KiB."}}, Results: []Outcome{{Status: "success", ContractRef: ref("stackkit.home-graph-adoption-result/v1", "schemas/stackkit-home-graph-adoption-result-v1.schema.json"), Description: "Bounded matches and conflicts with a plan digest; confirmed apply includes the merged graph and retained node backup reference."}}, Events: []EventPhase{}, Modes: Modes{Standard: AdmissionAllowed, Advanced: AdmissionAllowed}})
	operations = append(operations, Operation{
		Operation: "application.smart-home.integrations.inspect", Status: StatusAvailable, SinceRelease: SincePending,
		Summary: "Inspect verified per-ecosystem Smart Home integration state (SmartThings, Loxone direct read-only, KNX, Google Home exposure/SDK/Nest, Apple HomeKit Bridge/Device, Matter), prerequisites, active flows and external limitations via existing connector custody; read-only.",
		Command: "stackkit setup smart-home-integrations inspect",
		Argv:    []string{"setup", "smart-home-integrations", "inspect", "--workload", "smart-home", "--request-file", "{connectorRequestFile}", "--operation-id", "{operationId}", "--json"},
		OptionalArgs: []OptionalArgs{
			{Argv: []string{"--ecosystem", "{smartHomeEcosystem}"}, Description: "Narrow inspection to one ecosystem (all, smartthings, loxone, knx, google-home, apple-homekit, matter)."},
			{Argv: []string{"--probe-loxone"}, Description: "Run an explicit read-only HTTPS GET /data/LoxAPP3.json structure count check against the node-local Loxone credential."},
		},
		Mutates:  false,
		Requires: Requirements{OwnerApproval: false},
		Inputs: []Input{
			{Placeholder: "connectorRequestFile", ContractRef: ref("stackkit.home-assistant-connector-request/v1", "schemas/stackkit-home-assistant-connector-request-v1.schema.json"), Description: "The ensure request of the active Home Assistant connector; external resource and revision are correlation only."},
		},
		Results: []Outcome{{Status: "success", ContractRef: ref("stackkit.smart-home-integrations-result/v1", "schemas/stackkit-smart-home-integrations-result-v1.schema.json"), Description: "Verified per-ecosystem and per-path readback without secret values."}},
		Events:  []EventPhase{}, Modes: Modes{Standard: AdmissionAllowed, Advanced: AdmissionAllowed},
	})
	operations = append(operations, Operation{
		Operation: "application.smart-home.integrations.configure", Status: StatusAvailable, SinceRelease: SincePending,
		Summary:      "Execute one owner-approved native Home Assistant integration setup step (KNX, Matter, HomeKit Bridge/Device, SmartThings/Google OAuth preparation) via existing connector custody with immediate per-ecosystem readback; never automates personal logins or writes to Loxone.",
		Command:      "stackkit setup smart-home-integrations configure",
		Argv:         []string{"setup", "smart-home-integrations", "configure", "--workload", "smart-home", "--request-file", "{connectorRequestFile}", "--operation-id", "{operationId}", "--integration-file", "{smartHomeIntegrationFile}", "--owner-approve", "--json"},
		OptionalArgs: []OptionalArgs{},
		Mutates:      true,
		Requires:     Requirements{OwnerApproval: true},
		Inputs: []Input{
			{Placeholder: "connectorRequestFile", ContractRef: ref("stackkit.home-assistant-connector-request/v1", "schemas/stackkit-home-assistant-connector-request-v1.schema.json"), Description: "The ensure request of the active Home Assistant connector; external resource and revision are correlation only."},
			{Placeholder: "smartHomeIntegrationFile", ContractRef: ref("stackkit.smart-home-integration-request/v1", "schemas/stackkit-smart-home-integration-request-v1.schema.json"), Description: "Closed mode-0600 per-ecosystem configuration document kept on the node."},
		},
		Results: []Outcome{{Status: "success", ContractRef: ref("stackkit.smart-home-integrations-result/v1", "schemas/stackkit-smart-home-integrations-result-v1.schema.json"), Description: "Configuration outcome (configured, preserved, or consent_required with OAuth URL) plus live per-ecosystem readback."}},
		Events:  []EventPhase{}, Modes: Modes{Standard: AdmissionAllowed, Advanced: AdmissionAllowed},
	})
	return append(append(operations, applicationStackOperations()...), applicationImportOperations()...)
}

// applicationStackOperations are "Stack it": one existing single container
// StackKits did not install, rebuilt as an own application
// (homelab.own-application/v4) with the own-application lifecycle.
func applicationStackOperations() []Operation {
	result := []Outcome{{Status: "success", ContractRef: ref("stackkit.own-application-adoption/v1", "schemas/stackkit-own-application-adoption-v1.schema.json"), Description: "Rows kept, changed or refused, the plan digest, the outcome code and, after adoption, the own-application result and retention deadline; environment values never appear."}}
	base := []string{"app", "own", "--from-container", "{containerId}", "--name", "{ownApplicationName}"}
	planOptions := []OptionalArgs{
		{Argv: []string{"--no-outbound"}, Description: "Adopt without outbound Internet; published host ports stay and only answer connections made to them."},
		{Argv: []string{"--http-port", "{httpPort}"}, Description: "The web port when the container exposes several."},
		{Argv: []string{"--secret-env", "{environmentName}"}, Description: "Also classify this variable as a credential (repeatable); every value is hidden anyway."},
		{Argv: []string{"--memory-mib", "{memoryMiB}"}, Description: "Memory limit in MiB for the adopted own application."},
		{Argv: []string{"--cpus", "{cpus}"}, Description: "CPU limit for the adopted own application."},
		{Argv: []string{"--adopt-compose-project"}, Description: "Adopt all services of a multi-service Docker Compose project together as homelab.own-application/v3, or v5 when a service keeps several data mounts."},
		{Argv: []string{"--http-service", "{httpService}"}, Description: "Compose service name to route HTTP traffic to when adopting a multi-service Compose project."},
		{Argv: []string{"--enable-security-observability"}, Description: "Opt into Guard update and CVE vulnerability observability for this stacked application."},
		{Argv: []string{"--enable-monitoring-integration"}, Description: "Opt into native integration with the active monitoring stack."},
	}
	entry := func(operation, summary string, argv []string, optional []OptionalArgs, mutates bool) Operation {
		return existingContainerOperation(operation, summary, append(append([]string{}, base...), argv...), optional, mutates, result)
	}
	return []Operation{
		entry("application.stack.plan", "Inspect an existing container and plan its rebuild as an own application: kept, changed and refused settings, recreation and downtime, data copy size against free disk; returns the plan digest. Changes nothing.", []string{"--phase", "plan", "--json"}, planOptions, false),
		entry("application.stack", "Stack it: stop the reviewed original (kept, restart policy no), copy and checksum its one data source, create the own application and hold a 2-minute stability window; any failure removes the new workload and starts the original (outcome rolled_back or rollback_failed).", []string{"--phase", "adopt", "--plan-digest", "{planDigest}", "--operation-id", "{operationId}", "--owner-approve", "--json"}, planOptions, true),
		entry("application.stack.verify", "Read the adoption: checkpoint, signed own-application status, published port answers, restart stability and the retention deadline.", []string{"--phase", "verify", "--json"}, []OptionalArgs{}, false),
		entry("application.stack.restore-original", "Within the 7-day retention window: remove the rebuilt application (its volume retained) and start the original with its original restart policy.", []string{"--restore-original", "--operation-id", "{operationId}", "--owner-approve", "--json"}, []OptionalArgs{}, true),
		entry("application.stack.release-original", "Remove the stopped original after the owner confirms; its volumes and bind sources stay. Never automatic.", []string{"--release-original", "--operation-id", "{operationId}", "--owner-approve", "--json"}, []OptionalArgs{}, true),
	}
}

// applicationImportOperations bring only the data of an existing Vaultwarden
// container into the vault StackKits installed.
func applicationImportOperations() []Operation {
	result := []Outcome{{Status: "success", ContractRef: ref("stackkit.own-application-adoption/v1", "schemas/stackkit-own-application-adoption-v1.schema.json"), Description: "The same result with target: releases, counts of accounts, organisations and attachments, and the first backup of the imported data; never an e-mail address or a value."}}
	entry := func(operation, summary string, argv []string, mutates bool) Operation {
		argv = append(append([]string{"app", "own", "--from-container", "{containerId}", "--into", "vault"}, argv...), "--json")
		return existingContainerOperation(operation, summary, argv, []OptionalArgs{}, mutates, result)
	}
	return []Operation{
		entry("application.import.plan", "Check whether an existing Vaultwarden container can hand its data to the installed, still empty vault; returns the plan digest. Changes nothing.", []string{"--phase", "plan"}, false),
		entry("application.import", "Stop the reviewed original (kept, restart policy no), copy and verify its data into the installed vault, start that, check the owner's account and run a backup; any failure brings back the empty vault and starts the original (outcome rolled_back or rollback_failed).", []string{"--phase", "adopt", "--plan-digest", "{planDigest}", "--operation-id", "{operationId}", "--owner-approve"}, true),
		entry("application.import.verify", "Read the import: its record, the vault's release and owner account, the backup of the imported data and the retention deadline.", []string{"--phase", "verify"}, false),
		entry("application.import.restore-original", "Recover an unfinished import at any time, or return to the original within 7 days: keeps a verified second copy of the imported vault, puts the empty one back and starts the original.", []string{"--restore-original", "--operation-id", "{operationId}", "--owner-approve"}, true),
		entry("application.import.release-original", "Remove the stopped original after the owner confirms and a backup of the imported data succeeded; its data source stays. Never automatic.", []string{"--release-original", "--operation-id", "{operationId}", "--owner-approve"}, true),
	}
}

func existingContainerOperation(operation, summary string, argv []string, optional []OptionalArgs, mutates bool, result []Outcome) Operation {
	return Operation{Operation: operation, Status: StatusAvailable, SinceRelease: SincePending, Summary: summary, Command: "stackkit app own", Argv: argv, OptionalArgs: optional, Mutates: mutates, Requires: Requirements{OwnerApproval: mutates}, Inputs: []Input{}, Results: result, Events: []EventPhase{}, Modes: Modes{Standard: AdmissionAllowed, Advanced: AdmissionAllowed}}
}
