// Package hostconnector - the optional kombify connector of a server.
//
// kombify-connect keeps one outbound connection from the server to the kombify
// account it was paired with, so the person's agents reach what the owner
// allows on this server. StackKits installs and keeps it as a managed service;
// Homelab Guard carries the program and does not start, pair or remove it.
//
// This file is the single source of that service: the stackkit CLI embeds it
// (embed.go) and writes exactly the unit below. It imports nothing, so the CLI
// evaluates it on its own. The program is no part of a StackKits release: it
// arrives in the signed runtime tree of a server that Homelab manages, with a
// record that names its version and digests. Without that tree there is no
// connector, and nothing downloads one.
package hostconnector

#Contract: {
	id:          =~"^[a-z][a-z0-9-]+$"
	displayName: string & !=""
	// The owner switches it on by pairing the server; nothing else does.
	enabled: *false | bool
	optIn:   "owner"
	kits:    [...("basement-kit" | "cloud-kit" | "modern-homelab")] & [_, ...]

	program: {
		// The signed runtime tree carries the program and its record.
		path:   =~"^/[a-z0-9./-]+$"
		record: =~"^/[a-z0-9./-]+$"
		// The record must name the running program's SHA-256.
		verify: "sha256"
	}

	state: {
		directory: =~"^/var/lib/stackkit/[a-z0-9-]+$"
		// Written once at pairing: identifiers and public keys, never a secret.
		settingsFile: string & =~"^\(directory)/"
		// The connector's own files: its device key, its renewable credential
		// and the application access the owner gave it.
		connector: string & =~"^\(directory)/"
	}

	pairing: {
		// The person pastes the pairing at a hidden prompt.
		by:      "person"
		command: string & !=""
		// The one-time token reaches the connector once, in its environment.
		secret: #Setting & {flag: string & !="", required: true}
		settings: [string]: #Setting & {flag?: _|_}
	}

	service: {
		name: =~"^stackkit-[a-z0-9-]+\\.service$"
		// The connector ends with this status once its pairing is over.
		unpairedStatus: int & >0 & <256
		unit:           string & !=""
	}

	// Units that an earlier pairing command made the connector write itself.
	selfInstalled: {
		glob:   string & !=""
		marker: string & !=""
	}
}

#Setting: {
	flag?:    string
	env:      =~"^KOMBIFY_CONNECT_[A-Z0-9_]+$"
	pattern:  string & !=""
	required: *false | bool
}

Contract: #Contract & {
	id:          "kombify-connect"
	displayName: "kombify connector"
	optIn:       "owner"
	kits:        ["basement-kit", "cloud-kit", "modern-homelab"]

	program: {
		path:   "/app/.stackkit/bin/kombify-connect"
		record: "/app/.stackkit/kombify-connect-release.json"
		verify: "sha256"
	}

	state: {
		directory:    "/var/lib/stackkit/kombify-connect"
		settingsFile: "\(directory)/settings.env"
		connector:    "\(directory)/state"
	}

	pairing: {
		by:      "person"
		command: "kombify-connect bootstrap"
		secret:  {flag: "bootstrap-token", env: "KOMBIFY_CONNECT_BOOTSTRAP_TOKEN", pattern: "^[A-Za-z0-9._~+/=-]{16,}$"}
		settings: {
			"gateway-base-url":      {env: "KOMBIFY_CONNECT_GATEWAY_BASE_URL", pattern: "^https://[a-z0-9.-]+(:[0-9]{1,5})?$", required: true}
			"org-id":                {env: "KOMBIFY_CONNECT_ORG_ID", pattern: _identifier, required: true}
			"owner-id":              {env: "KOMBIFY_CONNECT_OWNER_ID", pattern: _identifier, required: true}
			"connector-instance-id": {env: "KOMBIFY_CONNECT_INSTANCE_ID", pattern: "^[A-Za-z0-9][A-Za-z0-9._-]{0,127}$", required: true}
			"resource-id":           {env: "KOMBIFY_CONNECT_RESOURCE_ID", pattern: _identifier, required: true}
			// The pairing names the server it was made for.
			"server-id":               {env: "KOMBIFY_CONNECT_SERVER_ID", pattern: "^[A-Za-z0-9][A-Za-z0-9._:-]{0,127}$", required: true}
			"wallet-authority-key":    {env: "KOMBIFY_CONNECT_WALLET_AUTHORITY_KEY", pattern: "^[A-Za-z0-9+/]{43}$"}
			"wallet-authority-key-id": {env: "KOMBIFY_CONNECT_WALLET_AUTHORITY_KEY_ID", pattern: "^[a-z0-9][a-z0-9._-]{0,63}$"}
		}
	}

	service: {
		name:           "stackkit-host-connector.service"
		unpairedStatus: 3
		// The connector runs as root, because the Guard identity, the Home
		// Assistant handover and the applied home it reads belong to root or to
		// another account. It keeps four file capabilities and loses the rest:
		// no network, module, device, trace or administration right, a
		// read-only system and no home directories. It writes its own state and
		// the applied home, whose StackKits it asks for the owner's photo
		// albums. KOMBIFY_CONNECT_SERVICE says that a service runs it, so it
		// writes no unit of its own; it ends within a minute after an update
		// replaced its program, and Restart starts the new one a second later. A
		// connector that keeps failing waits longer each time, up to five minutes,
		// and is never given up.
		unit: """
			# Written by StackKits (addons/host-connector). It holds no credential.
			[Unit]
			Description=kombify connector (managed by StackKits)
			Wants=network-online.target
			After=network-online.target docker.service
			StartLimitIntervalSec=0

			[Service]
			Type=exec
			User=root
			ExecStart=\(program.path) bootstrap
			EnvironmentFile=\(state.settingsFile)
			Environment=KOMBIFY_CONNECT_SERVICE=1
			Environment=KOMBIFY_CONNECT_STATE_DIR=\(state.connector)
			Restart=always
			RestartSec=1
			RestartSteps=5
			RestartMaxDelaySec=300
			RestartPreventExitStatus=\(unpairedStatus)
			UMask=0077
			NoNewPrivileges=yes
			CapabilityBoundingSet=CAP_DAC_OVERRIDE CAP_DAC_READ_SEARCH CAP_CHOWN CAP_FOWNER
			AmbientCapabilities=
			ProtectSystem=strict
			ReadWritePaths=\(state.connector)
			ReadWritePaths=-/opt/stackkit
			ProtectHome=yes
			PrivateTmp=yes
			PrivateDevices=yes
			ProtectKernelTunables=yes
			ProtectKernelModules=yes
			ProtectKernelLogs=yes
			ProtectControlGroups=yes
			ProtectClock=yes
			ProtectHostname=yes
			RestrictNamespaces=yes
			RestrictRealtime=yes
			RestrictSUIDSGID=yes
			LockPersonality=yes
			SystemCallArchitectures=native
			RestrictAddressFamilies=AF_UNIX AF_INET AF_INET6 AF_NETLINK
			MemoryMax=1G
			TasksMax=512

			[Install]
			WantedBy=multi-user.target

			"""
	}

	selfInstalled: {
		glob:   "/etc/systemd/system/kombify-connect-*.service"
		marker: "# Written by kombify-connect when this host was paired."
	}
}

// An account identifier may hold the provider's separator, as in auth0|abc.
_identifier: "^[A-Za-z0-9][A-Za-z0-9._:|@-]{0,199}$"
