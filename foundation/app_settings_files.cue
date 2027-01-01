// The owner settings of the file, document, mail, wiki and vault apps. Each effect is a settingVariant in the
// module of the app; a default is what the pinned release runs with.
package foundation

// A CR_SETTING_ variable wins over the value in Cloudreve's own admin page.
CloudreveAppSettings: #AppModuleV3SettingSet & {
	fields: [
		_ownerSetting.instanceName & {default: "Cloudreve"},
		_ownerSetting.disableRegistration & {default: false},
		_ownerSetting.sessionDays & {default: 14, min: 1, max: 365},
		{id: "login-captcha", type: "boolean", default: false
			label: "Ask for a code at sign-in"
			help:  "People type the characters from a picture, which slows down password guessing."
		},
		_ownerSetting.maxEditSize & {default: 50, min: 1, max: 500},
		{id: "parallel-transfers", type: "integer", default: 4, min: 1, max: 16
			label: "Transfers at the same time"
			help:  "More at once finish sooner on a fast connection."
		},
	]
}

// An NC_ variable wins over the same key in config.php.
NextcloudAppSettings: #AppModuleV3SettingSet & {
	fields: [
		_ownerSetting.language & {enumValues: ["en", "de", "fr", "es", "it"], default: "en"},
		{id: "phone-region", type: "string", default: "", maxLength: 2, pattern: "[A-Z]{2}"
			label: "Country for phone numbers"
			help:  "Two letters such as DE, so people can leave out the country code."
		},
		_ownerSetting.timeZone & {default: "UTC"},
		_ownerSetting.trashDays & {default: 30, min: 1, max: 3650},
		_ownerSetting.maxUploadSize & {default: 512, min: 16, max: 16384},
		_ownerSetting.sessionDays & {default: 15, min: 1, max: 365},
		_ownerSetting.scriptMemory & {default: 512, min: 256, max: 4096},
		_ownerSetting.logLevel & {enumValues: ["error", "warning", "info", "debug"], default: "warning"},
		_ownerSetting.stackIdentity,
	]
}

OpenCloudAppSettings: #AppModuleV3SettingSet & {
	fields: [
		_ownerSetting.language & {enumValues: ["en", "de", "fr", "es", "it"], default: "en"},
		{id: "archive-size", type: "integer", default: 1, min: 1, max: 100, unit: "GB"
			label: "Largest folder download"
			help:  "A larger folder cannot be downloaded in one piece."
		},
		{id: "share-link-min-length", type: "integer", default: 8, min: 8, max: 64, unit: "characters"
			label: "Shortest password for shared links"
			help:  "The password of a shared link needs at least this many characters."
		},
		{id: "space-quota", type: "integer", default: 0, min: 0, max: 100000, unit: "GB"
			label: "Storage per space"
			help:  "A space cannot grow beyond this size; 0 means no limit."
		},
		{id: "unfinished-upload-hours", type: "integer", default: 24, min: 1, max: 168, unit: "hours"
			label: "Keep interrupted uploads for"
			help:  "An interrupted upload can continue for this long."
		},
		_ownerSetting.logLevel & {enumValues: ["error", "warning", "info", "debug"], default: "error"},
	]
}

// The image ships the text recognition data of these five languages.
PaperlessAppSettings: #AppModuleV3SettingSet & {
	fields: [
		_ownerSetting.stackIdentity,
		_ownerSetting.instanceName & {default: "Paperless-ngx"},
		_ownerSetting.ocrLanguages & {enumValues: ["eng", "deu", "fra", "spa", "ita", "deu+eng", "fra+eng", "spa+eng", "ita+eng"], default: "eng"},
		{id: "ocr-mode", type: "enum", enumValues: ["auto", "redo", "force", "off"], default: "auto"
			enumLabels: {"auto": "When a page has no text", "redo": "Always, and replace earlier recognition", "force": "Always, and turn every page into a picture", "off": "Never"}
			label: "Read text in scans"
			help:  "When the app reads the text in a scan itself."
		},
		{id: "date-order", type: "enum", enumValues: ["day-first", "month-first", "year-first"], default: "day-first"
			enumLabels: {"day-first": "Day, month, year", "month-first": "Month, day, year", "year-first": "Year, month, day"}
			label: "Order of dates"
			help:  "How the app reads a date such as 04/05/2026 in a document."
		},
		_ownerSetting.timeZone & {default: "UTC"},
		_ownerSetting.trashDays & {default: 30, min: 1, max: 3650},
		_ownerSetting.sessionDays & {default: 14, min: 1, max: 365},
		{id: "delete-duplicates", type: "boolean", default: false
			label: "Remove duplicates"
			help:  "A file you have already added is deleted instead of waiting in the import folder."
		},
		{id: "split-by-barcode", type: "boolean", default: false
			label: "Split stacks at barcode pages"
			help:  "A page with the PATCHT barcode starts a new document."
		},
		_ownerSetting.parallelJobs & {default: 1, min: 1, max: 8},
	]
}

PapraAppSettings: #AppModuleV3SettingSet & {
	fields: [
		_ownerSetting.disableRegistration & {default: false},
		_ownerSetting.maxUploadSize & {default: 25, min: 1, max: 2000},
		_ownerSetting.trashDays & {default: 30, min: 1, max: 3650},
		{id: "read-text", type: "boolean", default: true
			label: "Read text in documents"
			help:  "You find a document by its content only while this is on."
		},
		_ownerSetting.ocrLanguages & {enumValues: ["eng", "deu", "fra", "spa", "ita", "deu+eng", "fra+eng", "spa+eng", "ita+eng"], default: "eng"},
		_ownerSetting.invitationDays & {default: 7, min: 1, max: 90},
	]
}

EuroOfficeAppSettings: #AppModuleV3SettingSet & {
	fields: [
		_ownerSetting.maxUploadSize & {default: 100, min: 10, max: 2000},
		{id: "editor-plugins", type: "boolean", default: true
			label: "Extensions"
			help:  "Adds the extra tools that come with the editors."
		},
	]
}

// The governed config.php reads the STACKKIT_MAIL_ values.
RoundcubeAppSettings: #AppModuleV3SettingSet & {
	fields: [
		_ownerSetting.language & {enumValues: ["auto", "en", "de", "fr", "es", "it"], default: "auto"},
		_ownerSetting.sessionMinutes & {default: 30, min: 5, max: 1440, step: 5},
		_ownerSetting.maxUploadSize & {default: 5, min: 1, max: 100},
	]
}

SnappyMailAppSettings: #AppModuleV3SettingSet & {
	fields: [
		_ownerSetting.maxUploadSize & {default: 25, min: 1, max: 200},
		_ownerSetting.scriptMemory & {default: 128, min: 64, max: 1024},
	]
}

DokuWikiAppSettings: #AppModuleV3SettingSet & {
	fields: [
		_ownerSetting.timeZone & {default: "UTC"},
		_ownerSetting.maxUploadSize & {default: 128, min: 2, max: 2048},
		_ownerSetting.scriptMemory & {default: 256, min: 64, max: 2048},
	]
}

// A value saved in Vaultwarden's own /admin page wins over these variables.
VaultwardenAppSettings: #AppModuleV3SettingSet & {
	fields: [
		_ownerSetting.openSignups & {default: false},
		{id: "member-invitations", type: "boolean", default: true
			label: "Allow invitations"
			help:  "People who manage an organization can invite others by e-mail address."
		},
		{id: "vault-trash-days", type: "integer", default: 0, min: 0, max: 3650, unit: "days"
			label: "Empty the trash after"
			help:  "Deleted entries are gone for good after this time; 0 keeps them until someone empties the trash."
		},
		{id: "send-links", type: "boolean", default: true
			label: "Allow Send"
			help:  "People can share a text or a file through a link that ends by itself."
		},
		{id: "emergency-access", type: "boolean", default: true
			label: "Emergency access"
			help:  "A person you trust can ask for access to your vault."
		},
		_ownerSetting.logLevel & {enumValues: ["error", "warning", "info", "debug"], default: "info"},
	]
}

PassboltAppSettings: #AppModuleV3SettingSet & {
	fields: [
		_ownerSetting.timeZone & {default: "UTC"},
		_ownerSetting.invitationDays & {default: 10, min: 1, max: 90},
		{id: "recovery-days", type: "integer", default: 10, min: 1, max: 90, unit: "days"
			label: "Recovery links stay valid for"
			help:  "An account recovery nobody finishes stops working after this time."
		},
		{id: "second-factor-tries", type: "integer", default: 4, min: 2, max: 20
			label: "Tries for the second factor"
			help:  "After this many wrong codes people have to sign in again."
		},
	]
}
