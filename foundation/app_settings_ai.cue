// The owner settings of the AI apps. Each effect is a settingVariant in the
// module of the app; a default is what the pinned release runs with.
package foundation

OllamaAppSettings: #AppModuleV3SettingSet & {
	fields: [
		{id: "kombify-connector", type: "boolean", planInput: true, default: false
			label: "kombify connector"
			help:  "Connects the models on your server with your kombify account."
		},
		{id: "model-pack-general", type: "boolean", planInput: true, default: false
			label: "General model pack"
			help:  "Downloads an everyday chat model when you apply the change."
		},
		{id: "model-pack-coding", type: "boolean", planInput: true, default: false
			label: "Coding model pack"
			help:  "Downloads a model for your editor and for coding agents."
		},
		{id: "model-pack-vision", type: "boolean", planInput: true, default: false
			label: "Vision model pack"
			help:  "Downloads a model that understands the pictures you add to a chat."
		},
		{id: "model-size", type: "enum", planInput: true, enumValues: ["small", "medium", "large"], default: "small"
			enumLabels: {"small": "Small", "medium": "Medium", "large": "Large"}
			label: "Model size"
			help:  "Larger models answer better and need more memory."
		},
		{id: "external-provider", type: "url", planInput: true},
		_ownerSetting.language & {enumValues: ["auto", "en", "de", "fr", "es", "it"], default: "auto"},
		{id: "team-channels", type: "boolean", default: false
			label: "Channels"
			help:  "Adds chat rooms that people and the assistant share."
		},
		{id: "follow-up-questions", type: "boolean", default: true
			label: "Suggest next questions"
			help:  "The assistant proposes questions after each answer, which takes some extra computing time."
		},
		{id: "context-length", type: "integer", default: 8192, min: 2048, max: 131072, step: 1024, unit: "tokens"
			label: "Text the model remembers"
			help:  "More text helps in long chats and needs more memory on your server."
		},
		_ownerSetting.modelKeepMinutes & {default: 5, min: 1, max: 1440},
		{id: "parallel-answers", type: "integer", default: 1, min: 1, max: 8
			label: "Answers at the same time"
			help:  "Each answer that runs at the same time needs more memory."
		},
	]
}

// AnythingLLM reads WORKSPACE_DELETION_PROTECTION as on whenever it is set.
AnythingLLMAppSettings: #AppModuleV3SettingSet & {
	fields: [
		_ownerSetting.sessionDays & {default: 30, min: 1, max: 365},
		_ownerSetting.agentSteps & {default: 10, min: 1, max: 100},
		_ownerSetting.modelKeepMinutes & {default: 5, min: 1, max: 1440},
		_ownerSetting.answerWaitMinutes & {default: 5, min: 5, max: 240},
		{id: "protect-workspaces", type: "boolean", default: false
			label: "Protect workspaces"
			help:  "Nobody can delete a workspace while this is on."
		},
	]
}

HermesAppSettings: #AppModuleV3SettingSet & {
	fields: [
		_ownerSetting.timeZone & {default: "UTC"},
		_ownerSetting.sessionHours & {default: 12, min: 1, max: 720},
		_ownerSetting.agentSteps & {default: 500, min: 10, max: 2000, step: 10},
		{id: "agent-idle-minutes", type: "integer", default: 30, min: 5, max: 1440, unit: "minutes"
			label: "Stop a stuck task after"
			help:  "A task that does nothing for this long is stopped."
		},
		{id: "schedule-idle-minutes", type: "integer", default: 10, min: 1, max: 1440, unit: "minutes"
			label: "Stop a stuck scheduled task after"
			help:  "A scheduled task that does nothing for this long is stopped."
		},
		{id: "background-notices", type: "enum", enumValues: ["concise", "all", "result", "error", "off"], default: "concise"
			enumLabels: {"concise": "Short updates", "all": "Everything", "result": "Only the result", "error": "Only errors", "off": "Nothing"}
			label: "Messages about background work"
			help:  "What the assistant tells you about work that runs in the background."
		},
	]
}

PaperclipAppSettings: #AppModuleV3SettingSet & {
	fields: [
		_ownerSetting.disableRegistration & {default: false},
		_ownerSetting.schedules & {default: true},
		_ownerSetting.maxUploadSize & {default: 10, min: 1, max: 500},
		{id: "database-copies", type: "boolean", default: true
			label: "Extra copies of the database"
			help:  "The app also writes its own copies next to its data; your server backup runs either way."
		},
		{id: "database-copy-days", type: "integer", default: 7, min: 1, max: 90, unit: "days"
			label: "Keep extra copies for"
			help:  "Older copies are removed."
		},
	]
}

ComfyUIAppSettings: #AppModuleV3SettingSet & {
	fields: [
		{id: "comfyui-api-nodes", type: "boolean", planInput: true, default: false, widens: "external-data"
			label: "ComfyUI API nodes"
			help:  "ComfyUI may send prompts and pictures to outside providers, which can cost money on your account there."
		},
	]
}

// The start command writes the STACKKIT_SEARXNG_ values into settings.yml.
SearXNGAppSettings: #AppModuleV3SettingSet & {
	fields: [
		{id: "safe-search", type: "enum", enumValues: ["off", "moderate", "strict"], default: "off"
			enumLabels: {"off": "Off", "moderate": "Moderate", "strict": "Strict"}
			label: "Safe search"
			help:  "Filters adult content out of the results until someone chooses another filter."
		},
		{id: "search-suggestions", type: "enum", enumValues: ["off", "duckduckgo", "startpage", "brave", "wikipedia"], default: "duckduckgo"
			enumLabels: {"off": "Off", "duckduckgo": "DuckDuckGo", "startpage": "Startpage", "brave": "Brave", "wikipedia": "Wikipedia"}
			label: "Suggestions while typing"
			help:  "The service you choose sees what people type into the search box."
		},
		{id: "image-proxy", type: "boolean", default: false
			label: "Load pictures through your server"
			help:  "Websites in the results do not see who looks at their pictures."
		},
		{id: "private-search-links", type: "boolean", default: false
			label: "Keep searches out of the address"
			help:  "Your browser history no longer shows what you searched for, and you cannot share a search as a link."
		},
	]
}

DoclingAppSettings: #AppModuleV3SettingSet & {
	fields: [
		_ownerSetting.parallelJobs & {default: 2, min: 1, max: 16},
		{id: "cpu-threads", type: "integer", default: 4, min: 1, max: 64
			label: "Processor threads per job"
			help:  "More threads finish one job sooner and leave less for other apps."
		},
		_ownerSetting.answerWaitMinutes & {default: 10, min: 1, max: 240},
		{id: "result-keep-minutes", type: "integer", default: 5, min: 1, max: 1440, unit: "minutes"
			label: "Keep results ready for"
			help:  "Other apps can fetch a finished result for this long."
		},
		_ownerSetting.logLevel & {enumValues: ["warning", "info", "debug"], default: "warning"},
	]
}

LiteLLMAppSettings: #AppModuleV3SettingSet & {
	fields: [
		_ownerSetting.answerWaitMinutes & {default: 100, min: 1, max: 600},
		{id: "worker-processes", type: "integer", default: 1, min: 1, max: 8
			label: "Server processes"
			help:  "More processes answer more requests at once and need more memory."
		},
		_ownerSetting.logLevel & {enumValues: ["error", "warning", "info", "debug"], default: "info"},
	]
}

QdrantAppSettings: #AppModuleV3SettingSet & {
	fields: [
		_ownerSetting.maxRequestSize & {default: 32, min: 1, max: 1024},
		{id: "search-threads", type: "integer", default: 0, min: 0, max: 64
			label: "Processor threads per search"
			help:  "More threads answer sooner; 0 lets the app decide."
		},
		_ownerSetting.logLevel & {enumValues: ["error", "warning", "info", "debug"], default: "info"},
	]
}
