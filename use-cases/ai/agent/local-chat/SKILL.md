---
name: local-chat
description: Guide a first private chat in Open WebUI or an AnythingLLM workspace using the applied StackKit's local Ollama service.
---

# Local chat

Read the applied plan and confirm the selected chat application and the model
available on this node. Keep the owner on the private route. Never collect a
login password, API key, chat export or personal document in chat.

## Choose a chat interface

We recommend **Open WebUI** for straightforward household chat with a local
model. Choose **AnythingLLM** for separate workspaces with their own reference
material. Both can use local Ollama. Changing applications requires a migration
plan for existing conversations and uploaded files.

- For `ai=private-ai`, open the installed Open WebUI and select a model that
  appears in the model list. If none appears, use the owner-approved Ollama
  model setup action after checking the model's licence and available storage.
- For `ai=anythingllm`, open AnythingLLM and create a private workspace in its
  first-run wizard. Select the local Ollama provider for chat and embeddings.
  The internal base URL is `http://ollama:11434`. Only choose models already
  present on this node. Open WebUI provider commands do not configure this app.

## Verify the result

Send a short synthetic prompt and verify that the selected model replies. Start
a new session and check that the owner can reopen the saved conversation.
For a workspace that needs retrieval, upload a disposable text file with a
unique sentence and ask for that sentence and its source. Delete the file and
confirm it is absent from the workspace. A healthy HTTP endpoint alone cannot
confirm a completed chat or retrieval.

Add a personal assistant, agent control plane, image generator, vector store,
model router or external provider only on explicit request. Inspect its own
prerequisites and data boundaries first.
