// Owner settings that several apps share. One ID always has the same words and
// meaning, so a translation of it fits every app; an app adds its own default
// and bounds.
package foundation

_ownerSetting: {
	timeZone: {
		id:    "time-zone", type: "time-zone"
		label: "Time zone"
		help:  "Dates, times and schedules in the app follow this time zone, for example Europe/Berlin."
		...
	}
	logLevel: {
		id: "log-level", type: "enum"
		enumValues: [...string]
		let words = {"error": "Errors only", "warning": "Warnings", "info": "Normal", "debug": "Everything"}
		enumLabels: {for value in enumValues {(value): words[value]}}
		label: "Log detail"
		help:  "How much the app writes to its log; choose more detail only while you look for a problem."
		...
	}
	language: {
		id: "language", type: "enum"
		enumValues: [...string]
		let words = {"auto": "Follow the browser", "en": "English", "de": "Deutsch", "fr": "Français", "es": "Español", "it": "Italiano", "nl": "Nederlands", "pt": "Português"}
		enumLabels: {for value in enumValues {(value): words[value]}}
		label: "Default language"
		help:  "The language people see until they choose their own."
		...
	}
	defaultTheme: {
		id: "default-theme", type: "enum"
		enumValues: [...string]
		let words = {"auto": "Follow the device", "light": "Light", "dark": "Dark", "high-contrast": "High contrast"}
		enumLabels: {for value in enumValues {(value): words[value]}}
		label: "Default look"
		help:  "The look people see until they choose their own."
		...
	}
	instanceName: {
		id:        "instance-name", type: "string"
		maxLength: 60
		household: "home-name"
		label:     "Name of the app"
		help:      "The name people see at the top of the page and in the browser tab."
		...
	}
	// The look of the household; never an input of the owner.
	stackIdentity: {id: "stack-identity", type: "identity"}
	maxUploadSize: {
		id:    "max-upload-size", type: "integer"
		unit:  "MB"
		label: "Largest upload"
		help:  "Larger files are refused."
		...
	}
	maxRequestSize: {
		id:    "max-request-size", type: "integer"
		unit:  "MB"
		label: "Largest request"
		help:  "Larger requests are refused."
		...
	}
	maxEditSize: {
		id:    "max-edit-size", type: "integer"
		unit:  "MB"
		label: "Largest file to edit in the browser"
		help:  "You can still download larger files and change them on your own device."
		...
	}
	scriptMemory: {
		id:    "script-memory", type: "integer"
		unit:  "MB"
		label: "Memory per page"
		help:  "Raise this when large files or pages fail to load."
		...
	}
	sessionDays: {
		id:    "session-days", type: "integer"
		unit:  "days"
		label: "Stay signed in for"
		help:  "After this time people sign in again."
		...
	}
	sessionHours: {
		id:    "session-hours", type: "integer"
		unit:  "hours"
		label: "Stay signed in for"
		help:  "After this time people sign in again."
		...
	}
	sessionMinutes: {
		id:    "session-minutes", type: "integer"
		unit:  "minutes"
		label: "Stay signed in for"
		help:  "After this time people sign in again."
		...
	}
	trashDays: {
		id:    "trash-days", type: "integer"
		unit:  "days"
		label: "Empty the trash after"
		help:  "Deleted items can be restored for this long, then they are gone for good."
		...
	}
	invitationDays: {
		id:    "invitation-days", type: "integer"
		unit:  "days"
		label: "Invitations stay valid for"
		help:  "An invitation nobody uses stops working after this time."
		...
	}
	disableRegistration: {
		id:    "disable-registration", type: "boolean"
		label: "Disable new account registration"
		help:  "Nobody can create another account; turn this on once everyone in your home has one."
		...
	}
	openSignups: {
		id:     "open-signups", type: "boolean"
		widens: "self-signup"
		label:  "Let people create their own account"
		help:   "Anyone who can open the app can create an account, so turn this on only while you are adding people."
		...
	}
	lanListener: {
		id:    "lan-listener", type: "boolean"
		label: "Open to devices in your home network"
		help:  "Your router and other devices at home can use the app directly; it stays unreachable from the internet."
		...
	}
	parallelJobs: {
		id:    "parallel-jobs", type: "integer"
		label: "Jobs at the same time"
		help:  "More jobs at once finish sooner but need more memory and processor time."
		...
	}
	historyDays: {
		id:    "history-days", type: "integer"
		unit:  "days"
		label: "Keep past runs"
		help:  "Older runs disappear from the history."
		...
	}
	maxRunMinutes: {
		id:    "max-run-minutes", type: "integer"
		unit:  "minutes"
		label: "Longest run"
		help:  "A run that takes longer is stopped."
		...
	}
	answerWaitMinutes: {
		id:    "answer-wait-minutes", type: "integer"
		unit:  "minutes"
		label: "Wait for an answer"
		help:  "The app gives up on a slow answer after this time."
		...
	}
	schedules: {
		id:    "schedules", type: "boolean"
		label: "Work on a schedule"
		help:  "Agents start planned work on their own; turn this off to start everything yourself."
		...
	}
	modelKeepMinutes: {
		id:    "model-keep-minutes", type: "integer"
		unit:  "minutes"
		label: "Keep the model ready"
		help:  "The model stays in memory this long after the last question, so the next answer starts faster."
		...
	}
	agentSteps: {
		id:    "agent-steps", type: "integer"
		label: "Steps per task"
		help:  "How many steps the assistant may take before it has to finish."
		...
	}
	attachmentSize: {
		id:    "attachment-size", type: "integer"
		unit:  "MB"
		label: "Largest attachment"
		help:  "Files that people attach to issues and releases may be this large."
		...
	}
	defaultBranch: {
		id:        "default-branch", type: "string"
		maxLength: 100
		pattern:   "[A-Za-z0-9][A-Za-z0-9._/-]*"
		label:     "Name of the first branch"
		help:      "New repositories start with this branch."
		...
	}
	mirrorIntervalHours: {
		id:    "mirror-interval-hours", type: "integer"
		unit:  "hours"
		label: "Update mirrors every"
		help:  "Copies of outside repositories are refreshed this often."
		...
	}
	ocrLanguages: {
		id: "ocr-languages", type: "enum"
		enumValues: [...string]
		let words = {"eng": "English", "deu": "Deutsch", "fra": "Français", "spa": "Español", "ita": "Italiano", "deu+eng": "Deutsch + English", "fra+eng": "Français + English", "spa+eng": "Español + English", "ita+eng": "Italiano + English"}
		enumLabels: {for value in enumValues {(value): words[value]}}
		label: "Languages in your documents"
		help:  "Text recognition reads these languages; the choice applies to new documents."
		...
	}
	processDamagedImages: {
		id:    "process-damaged-images", type: "boolean"
		label: "Read damaged photos"
		help:  "The app also creates previews for files with errors, which may look broken."
		...
	}
}
