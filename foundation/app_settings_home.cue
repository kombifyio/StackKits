// The owner settings of the photo, media, smart home, network and game apps. Each effect is a settingVariant in the
// module of the app; a default is what the pinned release runs with.
package foundation

EntePhotosAppSettings: #AppModuleV3SettingSet & {
	fields: [
		_ownerSetting.disableRegistration & {planInput: true, default: false},
		_ownerSetting.logLevel & {enumValues: ["error", "warning", "info", "debug"], default: "info"},
	]
}

ImmichAppSettings: #AppModuleV3SettingSet & {
	fields: [
		_ownerSetting.stackIdentity,
		{id: "machine-learning", type: "boolean", default: true
			label: "Faces and smart search"
			help:  "Recognises faces and finds photos by what is in them; this needs more memory on your server."
		},
		_ownerSetting.modelKeepMinutes & {default: 5, min: 1, max: 1440},
		_ownerSetting.processDamagedImages & {default: false},
		_ownerSetting.timeZone & {default: "UTC"},
		_ownerSetting.logLevel & {enumValues: ["error", "warning", "info", "debug"], default: "info"},
	]
}

ImmichLiteAppSettings: #AppModuleV3SettingSet & {
	fields: [
		_ownerSetting.stackIdentity,
		_ownerSetting.processDamagedImages & {default: false},
		_ownerSetting.timeZone & {default: "UTC"},
		_ownerSetting.logLevel & {enumValues: ["error", "warning", "info", "debug"], default: "info"},
	]
}

// CONFIG replaces the shipped config.json; a key it leaves out keeps the same default in the app.
ImmichPublicProxyAppSettings: #AppModuleV3SettingSet & {
	fields: [
		{id: "visitor-downloads", type: "enum", enumValues: ["off", "by-link", "always"], default: "off"
			enumLabels: {"off": "Never", "by-link": "When the share link allows it", "always": "Always"}
			label: "Downloads for visitors"
			help:  "Whether people with a share link can save your photos."
		},
		{id: "show-titles", type: "boolean", default: true
			label: "Show album names"
			help:  "Visitors see the name of a shared album."
		},
		{id: "show-descriptions", type: "boolean", default: false
			label: "Show descriptions"
			help:  "Visitors see the description of a shared album."
		},
		{id: "show-expiry", type: "boolean", default: false
			label: "Show when a link ends"
			help:  "Visitors see how long the share link still works."
		},
		{id: "group-by-date", type: "boolean", default: false
			label: "Group by date"
			help:  "Photos stand under the day they were taken."
		},
		{id: "autoplay-videos", type: "boolean", default: false
			label: "Start videos by themselves"
			help:  "A video starts as soon as a visitor opens it."
		},
	]
}

ImmichKioskAppSettings: #AppModuleV3SettingSet & {
	fields: [
		{id: "slide-seconds", type: "integer", default: 60, min: 5, max: 3600, unit: "seconds"
			label: "Show each photo for"
			help:  "The next photo appears after this time."
		},
		{id: "photo-layout", type: "enum", enumValues: ["single", "portrait", "landscape", "splitview", "splitview-landscape"], default: "single"
			enumLabels: {"single": "One photo", "portrait": "Only upright photos", "landscape": "Only wide photos", "splitview": "Two upright photos side by side", "splitview-landscape": "Two wide photos, one above the other"}
			label: "Layout"
			help:  "How photos fill the screen."
		},
		{id: "photo-transition", type: "enum", enumValues: ["none", "fade", "cross-fade"], default: "none"
			enumLabels: {"none": "Immediately", "fade": "Fade out and in", "cross-fade": "Blend into each other"}
			label: "Change of photos"
			help:  "How one photo turns into the next."
		},
		{id: "show-videos", type: "boolean", default: false
			label: "Show videos"
			help:  "The slideshow also plays videos."
		},
		{id: "show-memories", type: "boolean", default: false
			label: "Show memories"
			help:  "The slideshow also shows photos from this day in earlier years."
		},
		{id: "show-photo-date", type: "boolean", default: false
			label: "Show when a photo was taken"
			help:  "The date stands on the photo when the app knows it."
		},
		{id: "show-photo-place", type: "boolean", default: false
			label: "Show where a photo was taken"
			help:  "The place stands on the photo when the app knows it."
		},
		{id: "show-clock", type: "boolean", default: false
			label: "Show the time"
			help:  "The current time stands on top of the photo."
		},
		{id: "show-date", type: "boolean", default: false
			label: "Show the date"
			help:  "Today's date stands on top of the photo."
		},
		_ownerSetting.timeZone & {default: "Europe/London"},
	]
}

NavidromeAppSettings: #AppModuleV3SettingSet & {
	fields: [
		_ownerSetting.stackIdentity,
		_ownerSetting.language & {enumValues: ["auto", "en", "de", "fr", "es", "it"], default: "auto"},
		_ownerSetting.defaultTheme & {enumValues: ["auto", "light", "dark"], default: "dark"},
		{id: "scan-schedule", type: "enum", enumValues: ["off", "hourly", "daily"], default: "off"
			enumLabels: {"off": "Off", "hourly": "Every hour", "daily": "Every day"}
			label: "Extra library scan"
			help:  "New music usually appears by itself; a regular scan also finds changes on network drives."
		},
		_ownerSetting.sessionHours & {default: 48, min: 1, max: 720},
		{id: "allow-downloads", type: "boolean", default: true
			label: "Allow downloads"
			help:  "People can save songs and albums on their own device."
		},
		{id: "public-links", type: "boolean", default: true
			label: "Allow share links"
			help:  "People can share music through a link that works without an account."
		},
		{id: "online-info", type: "boolean", default: true
			label: "Load artist information"
			help:  "Pictures and biographies come from outside services, which see the artist names."
		},
	]
}

AudiobookshelfAppSettings: #AppModuleV3SettingSet & {
	fields: [
		_ownerSetting.timeZone & {default: "UTC"},
		_ownerSetting.sessionDays & {default: 30, min: 1, max: 365},
		{id: "podcast-wait-seconds", type: "integer", default: 30, min: 5, max: 600, unit: "seconds"
			label: "Wait for a podcast server"
			help:  "The app gives up a download when the server does not answer in this time."
		},
		{id: "podcast-retries", type: "integer", default: 24, min: 1, max: 1000
			label: "Give up on a podcast after"
			help:  "After this many failed checks in a row the app stops looking for new episodes."
		},
	]
}

HomeAssistantAppSettings: #AppModuleV3SettingSet & {
	fields: [
		{id: "lan-discovery", type: "boolean", planInput: true, default: true
			label: "Home LAN discovery"
			help:  "Home Assistant finds devices in your home network by itself."
		},
		{id: "matter-server", type: "boolean", planInput: true, default: false
			label: "Matter Server"
			help:  "Adds the service that connects Matter devices; it needs home LAN discovery."
		},
		{id: "homekit-bridge-ip", type: "ipv4", planInput: true, default: ""
			label: "Private IPv4 address for Apple Home"
			help:  "Enter the address of this server in your home network to use your devices in Apple Home, or leave it empty."
		},
		{id: "kombify-notify", type: "boolean", planInput: true},
		{id: "home-name", type: "string", default: "Homelab", maxLength: 60, household: "home-name"
			label: "Name of your home"
			help:  "Home Assistant shows it as the name of your home."
		},
		_ownerSetting.stackIdentity,
	]
}

OpenHABAppSettings: #AppModuleV3SettingSet & {
	fields: [
		_ownerSetting.timeZone & {default: "Etc/UTC"},
	]
}

ESPHomeAppSettings: #AppModuleV3SettingSet & {
	fields: [
		_ownerSetting.timeZone & {default: "UTC"},
		_ownerSetting.logLevel & {enumValues: ["error", "warning", "info", "debug"], default: "info"},
	]
}

MosquittoAppSettings: #AppModuleV3SettingSet & {
	fields: [
		_ownerSetting.lanListener & {planInput: true, default: false},
		{id: "home-assistant-link", type: "boolean", planInput: true, default: false
			label: "Home Assistant link"
			help:  "Lets Home Assistant on this server reach the broker directly."
		},
	]
}

Zigbee2MQTTAppSettings: #AppModuleV3SettingSet & {
	fields: [
		{id: "usb-device", type: "path", required: true, planInput: true},
		{id: "mqtt-server", type: "url", required: true, planInput: true},
		{id: "zigbee-adapter", type: "enum", enumValues: ["zstack", "ember", "deconz", "zigate", "zboss", "zoh"], planInput: true},
		{id: "device-availability", type: "boolean", default: false
			label: "Check whether devices answer"
			help:  "You see which devices are offline."
		},
		{id: "last-seen", type: "boolean", default: false
			label: "Show when a device last reported"
			help:  "Adds the time of the last message to every device."
		},
		{id: "firmware-checks", type: "boolean", default: true
			label: "Look for device updates"
			help:  "The app asks regularly whether a device has newer firmware and tells you."
		},
		{id: "firmware-check-hours", type: "integer", default: 24, min: 1, max: 168, unit: "hours"
			label: "Look for device updates every"
			help:  "How often the app asks for newer firmware."
		},
		_ownerSetting.logLevel & {enumValues: ["error", "warning", "info", "debug"], default: "info"},
	]
}

AdGuardHomeAppSettings: #AppModuleV3SettingSet & {
	fields: [
		_ownerSetting.lanListener & {planInput: true, default: false},
		{id: "dns-policy", type: "object", required: true, planInput: true},
	]
}

PiHoleAppSettings: #AppModuleV3SettingSet & {
	fields: [
		_ownerSetting.lanListener & {planInput: true, default: false},
		{id: "query-log", type: "boolean", default: false
			label: "Write down requests"
			help:  "You see which device asked for which address, and so does everyone else who can open the app."
		},
		{id: "query-history-days", type: "integer", default: 0, min: 0, max: 365, unit: "days"
			label: "Keep the history for"
			help:  "0 keeps no history on the disk."
		},
		_ownerSetting.defaultTheme & {enumValues: ["auto", "light", "dark", "high-contrast"], default: "auto"},
		_ownerSetting.sessionMinutes & {default: 30, min: 5, max: 1440, step: 5},
	]
}

// Wings applies a CALAGOPUS_ variable over the same key of its config.yml.
CalagopusAppSettings: #AppModuleV3SettingSet & {
	fields: [
		_ownerSetting.timeZone & {default: "UTC"},
		_ownerSetting.maxUploadSize & {default: 100, min: 1, max: 10240},
		{id: "restart-crashed", type: "boolean", default: true
			label: "Restart crashed servers"
			help:  "A game server that stops unexpectedly starts again by itself."
		},
		{id: "console-lines", type: "integer", default: 150, min: 50, max: 2000, step: 10
			label: "Lines in the console"
			help:  "How many earlier lines you see when you open the console."
		},
	]
}

PterodactylAppSettings: #AppModuleV3SettingSet & {
	fields: [
		_ownerSetting.timeZone & {default: "UTC"},
		_ownerSetting.sessionHours & {default: 12, min: 1, max: 720},
		{id: "activity-days", type: "integer", default: 90, min: 1, max: 3650, unit: "days"
			label: "Keep the activity log for"
			help:  "Older entries are removed."
		},
		_ownerSetting.maxEditSize & {default: 4, min: 1, max: 50},
	]
}
