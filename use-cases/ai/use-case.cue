// Package ai defines the Private AI use case package.
//
// CPU inference with explicit owner model selection. Live producer evidence remains pending.
package ai

import "github.com/kombifyio/stackkits/foundation"

Package: foundation.#UseCasePackage & {
	metadata: {
		name:        "ai"
		useCaseRef:  "ai"
		displayName: "Private AI"
		version:     "0.1.0"
		layer:       "application"
		category:    "ai"
		lifecycle:   "experimental"
		description: "Private chat with Ollama and Open WebUI (or AnythingLLM as the chat alternative) using persistent owner data and explicitly downloaded models. CPU runtime is implemented; live producer evidence remains pending."
	}

	selection: {
		role: "optional"
		defaultTool: {
			moduleSlug: "ollama"
			role:       "primary"
			required:   true
			rationale:  "Ollama serves owner-selected models on the internal application network."
			capabilities: ["model-serving", "local-inference"]
		}
		alternatives: [{
			moduleSlug: "anythingllm"
			role:       "primary"
			required:   false
			rationale:  "AnythingLLM replaces Open WebUI as the chat module (ai=anythingllm, capability ai.chat=anythingllm); Ollama and its model volume stay identical."
			capabilities: ["chat-interface", "model-selection"]
		}]
	}

	defaultRuntimeProfile: "self-hosted-ai"
	runtimeProfiles: "self-hosted-ai": {
		displayName: "Self-hosted Private AI"
		description: "StackKits realizes Ollama and Open WebUI on one selected node through the existing application adapter. The CPU profile requires 4 cores, 12 GiB RAM and 40 GiB storage; model weights and context may require more."
		realization: "oss"
		placementModes: ["local-only", "standard"]
		managedServerlessEligible: false
		requiresControlPlane:      false
		requiresLocalBridge:       false
		notes: ["No model is downloaded during installation. With the default chat module (ai=private-ai) sign in with the owner credentials, then explicitly select and download a model in Open WebUI Admin Settings, or use the ollama-models action. Model files persist across restarts; chats and owner data are backup sources. GPU inference is opt-in through the nvidia or amd accelerator profile of the runtime module; GPU runtime evidence and live producer proof remain pending.", "With AnythingLLM as the chat module (ai.chat=anythingllm) the owner pulls a chat and an embedding model into Ollama on the node and selects them in AnythingLLM's settings; AnythingLLM has no model download surface of its own and declares no StackKits setup action.", "The kombify AI connector and the external provider setting belong to the Open WebUI alternative only; both commands refuse an AnythingLLM installation."]
	}

	computeTiers: {
		low: {included: false, reason: "CPU inference needs the explicit standard hardware floor."}
		standard: {included: true, moduleSlug: "ollama", functions: ["model-serving", "local-inference", "chat-interface"], load: {residency: "always-on", baseline: "idle-resident", burst: "interactive"}, notes: ["No model is installed automatically. Model weights and context determine additional RAM and disk."]}
		high: {included: true, moduleSlug: "ollama", functions: ["model-serving", "local-inference", "chat-interface"], load: {residency: "always-on", baseline: "idle-resident", burst: "interactive"}, notes: ["Same CPU runtime as standard. A GPU is a separate accelerator profile, not a compute tier."]}
	}

	tools: {
		ollama: {
			moduleSlug: "ollama"
			role:       "primary"
			required:   true
			rationale:  "Pinned Ollama runtime with a persistent model volume."
			capabilities: ["model-serving", "local-inference"]
		}
		"open-webui": {
			moduleSlug: "open-webui"
			role:       "supporting"
			required:   true
			rationale:  "Pinned Open WebUI with owner provisioning, disabled public signup and persistent chat data."
			capabilities: ["chat-interface", "model-selection"]
		}
		anythingllm: {
			moduleSlug: "anythingllm"
			role:       "supporting"
			required:   false
			rationale:  "Pinned AnythingLLM (MIT) as the chat alternative: workspaces with built-in RAG (LanceDB) and agents, owner password from custody, persistent storage volume, telemetry off. It parses documents with its own collector, so the Tika and Docling add-ons are refused with it."
			capabilities: ["chat-interface", "model-selection"]
		}
		searxng: {
			moduleSlug: "searxng"
			role:       "supporting"
			rationale:  "Web-search capability module: private meta search wired into the selected chat module (Open WebUI's web search, or AnythingLLM's agent web browsing); stateless and reached only over the private AI network."
			capabilities: ["web-search"]
		}
		tika: {
			moduleSlug: "tika"
			role:       "supporting"
			rationale:  "Document-parsing capability module: text extraction for Open WebUI documents; stateless and without OCR. Refused with AnythingLLM, which parses documents with its own collector."
			capabilities: ["document-parsing"]
		}
		docling: {
			moduleSlug: "docling"
			role:       "supporting"
			rationale:  "Document-parsing alternative for scanned and complex layouts, with built-in OCR models; stateless. Refused with AnythingLLM, which parses documents with its own collector."
			capabilities: ["document-parsing"]
		}
		comfyui: {
			moduleSlug: "comfyui"
			role:       "supporting"
			rationale:  "Image-video capability module on CPU by default (--cpu), on an NVIDIA GPU via the nvidia accelerator profile, or with optional comfyui-api-nodes external providers: reviewed workflow templates, no ComfyUI-Manager or custom nodes, a private route behind the kit's login, and owner-approved model downloads; wired into Open WebUI image generation when the Open WebUI chat module is selected. AnythingLLM has no image generation and is wired to nothing here."
			capabilities: ["image-generation", "video-generation"]
		}
		speechkit: {
			moduleSlug: "speechkit"
			role:       "supporting"
			required:   false
			rationale:  "Speech capability module: kombify SpeechKit server with local providers only (Parakeet TDT 0.6B v3 via speechkit-stt-sherpa for STT, Kokoro TTS, the node's Ollama for Assist) on the private AI network behind its bearer token; wired into the chat module's OpenAI-compatible audio settings. Selection stays refused until a SpeechKit release ships the audio routes and --discovery-only in a public image."
			capabilities: ["speech-to-text", "text-to-speech"]
		}
		hermes: {
			moduleSlug: "hermes"
			role:       "supporting"
			rationale:  "Assistant capability module (experimental, one owner): Hermes Agent on the node's local model with persistent memory and skills. StackKits pins the policy floor as Hermes managed scope; it inspects and drafts by default, and messaging, web search, schedules and external writes are toolsets the owner grants. Private dashboard behind the kit's login and its own password."
			capabilities: ["personal-assistant"]
		}
		paperclip: {
			moduleSlug: "paperclip"
			role:       "supporting"
			rationale:  "Agent-control-plane capability module (experimental, retained in Private AI per D-2026-12-16-02): Paperclip organizes agents, budgets, approvals and tasks with its own PostgreSQL in one gVisor-isolated bundle, no host Docker socket, no egress and no provider key; budgets default to zero. The installed Hermes is reachable on the private AI network. A private route behind the kit's login and Paperclip's own login. The host needs the runsc runtime."
			capabilities: ["agent-control-plane"]
		}
		litellm: {
			moduleSlug: "litellm"
			role:       "supporting"
			rationale:  "Model-router capability module: LiteLLM without a database gives the owner's apps and devices one OpenAI-compatible endpoint for the node's Ollama models; every model route needs the master key from owner custody, the admin UI is off, and the route is local or remote-private, never public."
			capabilities: ["model-routing"]
		}
		qdrant: {
			moduleSlug: "qdrant"
			role:       "supporting"
			rationale:  "Vector-store capability module: Qdrant (Apache-2.0) on the private AI network as the chat module's knowledge-base store instead of its built-in one, guarded by an API key from owner custody; collections live in a backed-up volume, no egress, never public."
			capabilities: ["vector-store"]
		}
	}
	setup: {
		defaultPolicy: "on_demand"
		drops: [{
			name:        "ollama-models"
			policy:      "on_demand"
			description: "Manage the node's Ollama models with `stackkit setup ai`: list the installed models, pull one reviewed model after the owner accepts its license (refused when the models volume lacks the declared size plus a margin) or remove an installed one. Only the private-ai alternative declares this action; AnythingLLM declares none."
		}, {
			name:        "comfyui-model-download"
			policy:      "on_demand"
			description: "Download one reviewed ComfyUI model preset after the owner accepts its license; weights are verified by size and SHA-256, never bundled and excluded from backup."
		}, {
			name:        "kombify-ai-connect"
			policy:      "on_demand"
			description: "Connect Ollama to the owner's kombify AI as an own model endpoint with `stackkit setup ai-connect`: the connector token from Companion Studio stays in local custody and an outbound-only connector starts on the next apply; nothing inbound is opened. The command needs the private-ai alternative and is refused on an AnythingLLM installation."
		}, {
			name:        "external-ai-provider"
			policy:      "on_demand"
			description: "Offer an external OpenAI-compatible provider in Open WebUI with `stackkit setup ai-provider`: the API key is a kombify Vault item sealed to this node with `stackkit wallet-item import`; local custody keeps only its binding and each apply reads the newest delivered version. The command needs the private-ai alternative and is refused on an AnythingLLM installation."
		}, {
			name:        "anythingllm-first-workspace"
			policy:      "manual"
			description: "With AnythingLLM as the chat module (ai.chat=anythingllm), the owner signs in to AnythingLLM with the custodied owner password and selects the Ollama chat and embedding models in AnythingLLM's own settings. StackKits runs no part of it and verifies no AnythingLLM login."
		}]
	}
	lifecycle: foundation.#StandardUseCaseLifecycle
	evidence: {healthChecks: ["private-ai-http", "anythingllm-http"], required: ["route", "backup", "runtime-owner", "removal"]}
	agentSurface: {
		equipPolicy:  "on-generate"
		lifecycleMcp: {}
		productMcps: []
		apis: [{
			id:       "ollama"
			protocol: "rest"
			purpose:  "Local model serving and OpenAI-compatible inference on the private AI network."
			auth:     "node-private-network"
		}, {
			id:       "open-webui"
			protocol: "rest"
			purpose:  "Chat interface of the private-ai alternative only. Open WebUI has no native product MCP; its owner credentials stay in custody and are not handed to an agent."
			auth:     "open-webui-owner-custody"
		}, {
			id:       "anythingllm"
			protocol: "rest"
			purpose:  "Chat interface of the anythingllm alternative only. AnythingLLM has no native product MCP; its developer API key is created inside AnythingLLM by the owner and is not held by StackKits."
			auth:     "anythingllm-owner-managed-key"
		}, {
			id:       "hermes"
			protocol: "rest"
			purpose:  "Assistant dashboard of the ai-assistant add-on, behind the kit's login and Hermes' own password. Hermes has no native product MCP."
			auth:     "hermes-dashboard-password"
		}, {
			id:       "paperclip"
			protocol: "rest"
			purpose:  "Agent control plane of the ai-control-plane add-on, behind the kit's login and Paperclip's own login. Paperclip has no native product MCP."
			auth:     "paperclip-owner-login"
		}, {
			id:       "comfyui"
			protocol: "rest"
			purpose:  "Image and video workflows of the ai-image-video add-on on its own private route. ComfyUI has no sign-in and no native product MCP."
			auth:     "kit-login-route"
		}, {
			id:       "litellm"
			protocol: "rest"
			purpose:  "Model router of the ai-gateway add-on: one OpenAI-compatible endpoint for the owner's apps and devices. LiteLLM has no native product MCP."
			auth:     "litellm-master-key"
		}, {
			id:       "qdrant"
			protocol: "rest"
			purpose:  "Vector store of the ai-vectors add-on on the private AI network. Qdrant ships an MCP server upstream, but StackKits wires no product MCP for it and declares none."
			auth:     "qdrant-api-key"
		}]
		skills: [{
			id:           "local-chat"
			audience:     "product-user"
			source:       "stackkits"
			alternatives: ["private-ai", "anythingllm"]
			path:         "use-cases/ai/agent/local-chat/SKILL.md"
		}, {
			id:           "assistant"
			audience:     "product-user"
			source:       "stackkits"
			alternatives: ["hermes"]
			path:         "use-cases/ai/agent/assistant/SKILL.md"
		}, {
			id:           "agent-control-plane"
			audience:     "stack-operator"
			source:       "stackkits"
			alternatives: ["paperclip"]
			path:         "use-cases/ai/agent/agent-control-plane/SKILL.md"
		}, {
			id:           "image-video"
			audience:     "stack-operator"
			source:       "stackkits"
			alternatives: ["comfyui"]
			path:         "use-cases/ai/agent/image-video/SKILL.md"
		}]
		cliHelpers: [{
			command: "stackkit setup ai --owner-approve --credentials-file .stackkit/setup/ai-models.json --json"
			purpose: "Run the Ollama model manager (list, pull a reviewed model after the owner accepts its license, or remove one). Only the private-ai alternative declares this action; AnythingLLM declares none."
		}, {
			command: "stackkit setup ai-image-video --owner-approve --credentials-file .stackkit/setup/ai-image-video.json --json"
			purpose: "Download one reviewed ComfyUI model preset after the owner accepts its license."
		}, {
			command: "stackkit setup ai-connect --token-file <path>"
			purpose: "Turn on the optional outbound kombify AI connector of the private-ai alternative; the token is read from a file or standard input and stays in local custody. Refused on an AnythingLLM installation."
		}, {
			command: "stackkit setup ai-provider --base-url <https-url> --tenant-ref <tenant> --wallet-item <item>"
			purpose: "Offer an external OpenAI-compatible provider in Open WebUI (private-ai alternative only); the provider key is a kombify Vault item delivered to this node. Refused on an AnythingLLM installation."
		}, {
			command: "stackkit host remediate --apply gvisor-runsc --yes"
			purpose: "Install the gVisor runtime the Paperclip agent-control-plane add-on requires on the host, once, as root."
		}, {
			command: "stackkit secrets reveal --workload ai-assistant --slot dashboard-password"
			purpose: "Print the Hermes dashboard password from local owner custody for an intentional sign-in; never share it in chat or in a command argument."
		}, {
			command: "stackkit secrets reveal --workload ai-gateway --slot master-key"
			purpose: "Print the LiteLLM model-router master key from local owner custody to configure an app or device; never share it in chat."
		}, {
			command: "stackkit agent mcp-config"
			purpose: "Print the stackkit lifecycle MCP client connection."
		}]
		configBaseline: {
			status: "omitted"
			reason: "The selected chat module owns its configuration; StackKits pins only the closed runtime environment of the workload bundle and authors no separate Private AI configuration file."
		}
	}
}
