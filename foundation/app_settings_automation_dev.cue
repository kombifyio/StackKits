// The owner settings of the automation and development apps. Each effect is a settingVariant in the
// module of the app; a default is what the pinned release runs with.
package foundation

NtfyLiveAppSettings: #AppModuleV3SettingSet & {
	fields: [
		{id: "message-size-kb", type: "integer", default: 4, min: 1, max: 64, unit: "KB"
			label: "Longest message"
			help:  "Longer messages are refused."
		},
		{id: "request-burst", type: "integer", default: 60, min: 10, max: 1000
			label: "Messages in a row"
			help:  "A device may send this many messages at once before it has to slow down."
		},
		{id: "keepalive-seconds", type: "integer", default: 45, min: 10, max: 300, unit: "seconds"
			label: "Check the connection every"
			help:  "A shorter time notices a lost connection sooner and uses more battery."
		},
		_ownerSetting.logLevel & {enumValues: ["error", "warning", "info", "debug"], default: "warning"},
	]
}

// Runs stay at least 30 days: Activepieces refuses a shorter time than AP_PAUSED_FLOW_TIMEOUT_DAYS.
ActivepiecesAppSettings: #AppModuleV3SettingSet & {
	fields: [
		_ownerSetting.maxRunMinutes & {default: 10, min: 1, max: 120},
		_ownerSetting.historyDays & {default: 30, min: 30, max: 365},
		{id: "poll-interval-minutes", type: "integer", default: 5, min: 1, max: 1440, unit: "minutes"
			label: "Look for new events every"
			help:  "Services that do not report changes on their own are asked this often."
		},
		_ownerSetting.maxUploadSize & {default: 25, min: 1, max: 500},
		_ownerSetting.parallelJobs & {default: 1, min: 1, max: 10},
		_ownerSetting.logLevel & {enumValues: ["error", "warning", "info", "debug"], default: "info"},
	]
}

N8nAppSettings: #AppModuleV3SettingSet & {
	fields: [
		_ownerSetting.timeZone & {default: "America/New_York"},
		_ownerSetting.historyDays & {default: 14, min: 1, max: 365},
		{id: "keep-successful-runs", type: "boolean", default: true
			label: "Keep successful runs"
			help:  "Turn this off to keep only failed runs and save space."
		},
		_ownerSetting.maxUploadSize & {default: 200, min: 1, max: 2000},
		{id: "workflow-templates", type: "boolean", default: true
			label: "Offer workflow templates"
			help:  "Shows the public template library inside the app."
		},
		_ownerSetting.sessionDays & {default: 7, min: 1, max: 90},
		_ownerSetting.logLevel & {enumValues: ["error", "warning", "info", "debug"], default: "info"},
	]
}

GiteaAppSettings: #AppModuleV3SettingSet & {
	fields: [
		_ownerSetting.stackIdentity,
		_ownerSetting.instanceName & {default: "Gitea: Git with a cup of tea"},
		_ownerSetting.defaultTheme & {enumValues: ["auto", "light", "dark"], default: "auto"},
		_ownerSetting.timeZone & {default: "UTC"},
		_ownerSetting.maxUploadSize & {default: 50, min: 1, max: 2048},
		_ownerSetting.attachmentSize & {default: 100, min: 1, max: 8192},
		_ownerSetting.sessionDays & {default: 31, min: 1, max: 365},
		_ownerSetting.defaultBranch & {default: "main"},
		_ownerSetting.mirrorIntervalHours & {default: 8, min: 1, max: 168},
		_ownerSetting.openSignups & {default: false},
		_ownerSetting.logLevel & {enumValues: ["error", "warning", "info", "debug"], default: "info"},
	]
}

ForgejoAppSettings: #AppModuleV3SettingSet & {
	fields: [
		_ownerSetting.stackIdentity,
		_ownerSetting.instanceName & {default: "Forgejo: Beyond coding. We forge."},
		_ownerSetting.defaultTheme & {enumValues: ["auto", "light", "dark"], default: "auto"},
		_ownerSetting.timeZone & {default: "UTC"},
		_ownerSetting.maxUploadSize & {default: 50, min: 1, max: 2048},
		_ownerSetting.attachmentSize & {default: 2048, min: 1, max: 8192},
		_ownerSetting.sessionDays & {default: 31, min: 1, max: 365},
		_ownerSetting.defaultBranch & {default: "main"},
		_ownerSetting.mirrorIntervalHours & {default: 8, min: 1, max: 168},
		_ownerSetting.openSignups & {default: false},
		_ownerSetting.logLevel & {enumValues: ["error", "warning", "info", "debug"], default: "info"},
	]
}

WoodpeckerAppSettings: #AppModuleV3SettingSet & {
	fields: [
		{id: "forge-type", type: "enum", enumValues: ["gitea", "forgejo"], planInput: true},
		{id: "forge-url", type: "url", planInput: true},
		_ownerSetting.parallelJobs & {default: 2, min: 1, max: 16},
		_ownerSetting.maxRunMinutes & {default: 60, min: 5, max: 120},
		{id: "approval-mode", type: "enum", enumValues: ["forks", "pull-requests", "all-events"], default: "forks"
			enumLabels: {"forks": "Outside contributors", "pull-requests": "Every pull request", "all-events": "Every change"}
			label: "Ask before running"
			help:  "Changes from this group wait for your approval before they run."
		},
		_ownerSetting.sessionHours & {default: 72, min: 1, max: 720},
		_ownerSetting.logLevel & {enumValues: ["error", "warning", "info", "debug"], default: "info"},
	]
}

// The start command writes the STACKKIT_RUNNER_ values into config.yaml.
ForgejoRunnerAppSettings: #AppModuleV3SettingSet & {
	fields: [
		_ownerSetting.parallelJobs & {default: 2, min: 1, max: 16},
		{id: "max-run-hours", type: "integer", default: 1, min: 1, max: 24, unit: "hours"
			label: "Longest run"
			help:  "A run that takes longer is stopped."
		},
		_ownerSetting.logLevel & {enumValues: ["error", "warning", "info", "debug"], default: "info"},
	]
}

BrowserlessAppSettings: #AppModuleV3SettingSet & {
	fields: [
		_ownerSetting.parallelJobs & {default: 4, min: 1, max: 20},
		{id: "queue-length", type: "integer", default: 10, min: 0, max: 100
			label: "Waiting jobs"
			help:  "Further jobs wait in line; beyond this number they are refused."
		},
		{id: "max-run-seconds", type: "integer", default: 60, min: 10, max: 3600, unit: "seconds"
			label: "Longest run"
			help:  "A run that takes longer is stopped."
		},
		_ownerSetting.maxRequestSize & {default: 10, min: 1, max: 500},
	]
}

RedroidAppSettings: #AppModuleV3SettingSet & {
	fields: [
		{id: "screen-size", type: "enum", enumValues: ["phone", "phone-large", "tablet"], default: "phone"
			enumLabels: {"phone": "Phone (720 x 1280)", "phone-large": "Large phone (1080 x 1920)", "tablet": "Tablet (1200 x 1920)"}
			label: "Screen"
			help:  "The size of the virtual screen."
		},
		{id: "screen-density", type: "integer", default: 320, min: 120, max: 640, step: 10, unit: "dpi"
			label: "Size of text and icons"
			help:  "A higher value shows larger text and icons."
		},
		{id: "screen-fps", type: "integer", default: 15, min: 5, max: 60
			label: "Pictures per second"
			help:  "More pictures look smoother and need more processor time."
		},
	]
}

// The container may use 6 GB, so the machine takes at most 5. Version, language and region only matter to the first installation and are no settings.
DockurWindowsAppSettings: #AppModuleV3SettingSet & {
	fields: [
		{id: "disk-size", type: "integer", default: 32, min: 32, max: 2048, unit: "GB"
			label: "Size of the disk"
			help:  "The disk can grow later but never shrink."
		},
		{id: "vm-memory", type: "integer", default: 4, min: 2, max: 5, unit: "GB"
			label: "Memory for Windows"
			help:  "Your server needs this much free memory while Windows runs."
		},
	]
}

OpenCodeAppSettings: #AppModuleV3SettingSet & {
	fields: [
		{id: "disable-sharing", type: "boolean", default: false
			label: "Turn off shared links"
			help:  "Nobody can publish a session as a link on opencode.ai."
		},
		_ownerSetting.schedules & {default: true},
		_ownerSetting.timeZone & {default: "UTC"},
		{id: "undo-history", type: "boolean", default: true
			label: "Undo file changes"
			help:  "The app remembers earlier states of your files, which takes space in large projects."
		},
		_ownerSetting.logLevel & {enumValues: ["error", "warning", "info", "debug"], default: "info"},
	]
}
