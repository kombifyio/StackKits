---
name: assistant
description: Help the owner use the Hermes Agent personal assistant installed by StackKits in Private AI - reach the private dashboard, pick the local model, understand the default inspect-and-draft tools, grant messaging, web search, schedules or external writes deliberately, and know what is backed up - without weakening the pinned policy.
---

# Personal assistant

StackKits installs Hermes Agent as the Private AI assistant module (workload
`ai-assistant`, experimental, one owner). It talks only to the node's Ollama.
Its dashboard is reached on the private route `https://ai-assistant.<domain>`
behind the kit's login; Hermes then asks for its own login: user `owner`, the
password from `stackkit secrets reveal --workload ai-assistant --slot dashboard-password`.

## First chat

1. Pull a model first. With the default chat module (Open WebUI) pull it in
   Open WebUI or with `ollama pull`; with AnythingLLM as the chat module pull
   it from the node's Ollama. Hermes talks to Ollama itself, so it needs the
   model in Ollama either way. The seeded default is `qwen3.5:9b`; another
   pulled model is set with `model.default` in the dashboard or `hermes config`.
2. Open the dashboard and chat. Memory, skills and sessions persist under
   HERMES_HOME and are backed up.

## Which chat module is installed

Private AI has two executable chat alternatives of the same `ai` workload:
**Open WebUI** (default, `ai=private-ai`) and **AnythingLLM**
(`ai.chat=anythingllm`). Both run the same Ollama, so the steps above apply
to either. Where the two differ:

- The model manager `stackkit setup ai` belongs to the Open WebUI alternative.
  With AnythingLLM selected there is no StackKits model action; the owner pulls
  models into Ollama and selects them in AnythingLLM's own settings.
- `stackkit setup ai-connect` and `stackkit setup ai-provider` are refused
  unless the Open WebUI alternative is selected. Do not suggest them on an
  AnythingLLM installation.
- AnythingLLM parses documents with its own collector, so the Tika and Docling
  document-parsing add-ons are refused with it.

## Connecting to Paperclip

When the Private AI agent control plane (`ai.agent-control-plane=paperclip`) is
also installed, Paperclip reaches Hermes on the shared private AI network at
`http://hermes:8642` (the Hermes API server port, distinct from the dashboard
on port 9119) through its `hermes_gateway` adapter once the owner enables the
Hermes API server and configures its API key in Hermes. Keeping the API server
off until granted is the StackKits default.

## What the assistant may do

By default it inspects and drafts: it reads and writes files in its own
workspace, uses its skills, memory, notes and past sessions. It has no
terminal, web, browser, schedule or messaging tool until the owner grants one.

Grants are toolsets the owner adds per platform in `platform_toolsets`
(dashboard, `hermes tools` or the seeded `config.yaml`):

| Grant | Toolset | Note |
| --- | --- | --- |
| Web search and pages | `web` | Search runs through the node's SearXNG; select the Private AI web-search module first, otherwise search fails. |
| Browser | `browser` | Headless Chromium inside the container. |
| Schedules | `cronjob` | Jobs run unattended; dangerous commands are denied there. |
| Commands | `terminal` | Runs inside the assistant's container as an unprivileged user; dangerous commands ask the owner. |
| Messaging | `hermes gateway setup` | Configure a platform token; its tools follow `platform_toolsets`. |
| External writes and third-party services | `send_message`, `tts`, `image_gen`, `skills_hub`, `vision` | Check the data flow before granting. |

Never suggest editing `/etc/hermes/config.yaml`: it is the StackKits policy
(local inference only, local terminal backend, dangerous commands always ask,
no anonymous web endpoints) and is re-installed at every start. Do not
suggest a Docker socket, host mounts or a public route.

## After a restore

Every schedule comes back paused. The owner resumes the ones still wanted
with `hermes cron resume <id>`.
