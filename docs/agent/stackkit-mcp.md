# StackKits MCP Connector

StackKits exposes one user-facing MCP connection named `stackkit`.

Implementation has two entrypoints for that same connector:

- local adapter: `stackkit-mcp` over stdio or loopback HTTP;
- durable endpoint: `POST /mcp` on the installation's base host, served by the `stackkit-server` that every v2 Core runs.

The user should not have to choose between two MCP products. They give their agent one `stackkit` MCP connection. The runtime chooses the local adapter or the protected server endpoint depending on where the agent runs.

## Website Discovery

`https://stackkit.cc/openmcp.json` is read-only. It advertises installer URLs, `llms.txt`, prompt Markdown, OpenAPI/schema mirrors, and local connector configuration. It never executes target-server actions. If an agent uses website discovery and then installs StackKits, the execution channel changes to shell, SSH, local MCP, or a protected target MCP endpoint.

Core public resources:

- `https://stackkit.cc/llms.txt`
- `https://stackkit.cc/llms-full.txt`
- `https://stackkit.cc/getting-started/installation-processes.md`
- `https://stackkit.cc/mcp/stackkit-mcp.md`
- `https://stackkit.cc/api/openapi.v1.yaml`
- `https://stackkit.cc/schemas/stackkit-agent-run-manifest.schema.json`
- `https://stackkit.cc/schemas/stackkit-agent-functional-result.schema.json`

## StackKits MCP Runtime

`stackkit-server` mounts a native Streamable HTTP endpoint:

- `POST /mcp`
- `GET /openmcp.json`

`stackkit-mcp` is the local adapter binary. It uses the same internal tool/resource/prompt registration as `stackkit-server`, so it is not a second connector.

Transport stance:

- `stdio` is the local adapter path for MCP clients that launch `stackkit-mcp` as a subprocess.
- Streamable HTTP is the standards-based remote-capable transport for `POST /mcp`. It is stateless and serves MCP protocol `2026-07-28`: no `initialize` handshake is required, `server/discover` reports the supported protocol versions, and each request carries its protocol version and client capabilities in `_meta` with matching `Mcp-Protocol-Version` and `Mcp-Method` (plus `Mcp-Name` for named calls) headers. The server never issues an `Mcp-Session-Id` and ignores one a client sends. There is no GET stream (`GET /mcp` returns 405). Clients on older protocol versions that still send `initialize` are served per request.
- WebSocket is not the default StackKits MCP surface; it would be a custom transport or gateway layer.
- Every v2 Core runs `stackkit-server` as a Core component, and the Core's own router publishes `POST /mcp` on the base host (`https://base.<domain>/mcp`). The route matches only that path, carries a router rate limit and no browser forward-auth, and inherits the base host's exposure: the site LAN on Basement, the public edge on Cloud. The REST API is not routed. On the host the server listens only on `127.0.0.1:8082`.
- The Core container runs the `stackkit-server` binary of the release that applied it and sees no host workspace, Docker or systemd. Documentation and embedded tools work there; CLI-backed operation tools that need the host workspace run through a local `stackkit-mcp` until host execution for the Core endpoint is decided.

Default stance:

- docs/read-only tools are available by default;
- mutating tools require `STACKKIT_MCP_ALLOW_WRITE=true` or `stackkit-server --mcp-allow-write`;
- every tool declares truthful read-only, idempotent, destructive, and open-world hints; only tools that reach beyond the local host (for example `stackkit_upgrade`, `stackkit_kit_list`, `stackkit_federation_control_send`) are open-world;
- `GET /openmcp.json` lists exactly the tools the running server registers when the request carries the MCP token; without it, only identity, transport and credential metadata are returned.

MCP HTTP authentication:

- `POST /mcp` accepts only a dedicated MCP token, sent as `Authorization: Bearer <token>` or in the `X-StackKit-MCP-Token` header. Tokens are compared in constant time.
- Token sources, first match wins: `--mcp-token`, `STACKKIT_MCP_TOKEN`, then `STACKKIT_MCP_TOKEN_FILE`. The file variant lets an installer mint the token into a file (for example mode `0600`) instead of passing it on a command line; surrounding whitespace is trimmed, and an unreadable or empty file stops the process at startup.
- The `stackkit-server` API key is never an MCP credential. There is no API-key fallback, `/mcp` does not require the API key, and `stackkit-server` refuses to start when the MCP token equals the API key.
- `stackkit-server` fails closed: without an MCP token, `POST /mcp` stays mounted and answers every request with `401` and a structured `mcp_token_not_configured` error that explains how to configure the token. `--allow-unauthenticated` relaxes only the REST API key, never `/mcp`.
- `stackkit-mcp --transport http` may run without a token only on a loopback listen address such as `127.0.0.1:8091`. Any other listen address requires a token and the process refuses to start without one.

Core MCP token lifecycle:

- `stackkit apply` mints the dedicated MCP token once (32 random bytes) into `.stackkit/custody/stackkit-server/mcp/token` (directory `0700`, file `0600`) and prints the endpoint and the file's location, never the value. The server reads it through `STACKKIT_MCP_TOKEN_FILE` on a read-only mount, and its API key the same way.
- The Core endpoint serves only its configured workspace; a tool call that names another `base_dir` is refused.
- Run `stackkit apply` as the workspace owner in the `docker` group, not under `sudo`; the server container runs as the account that owns the credentials.
- Re-apply keeps the token. To rotate it, delete the file and apply again; Apply mints a new token and recreates the server.
- `stackkit remove` deletes the token and the server's API key once the runtime is gone.
- `stackkit verify` fails when the server is unhealthy or the router has not loaded the `/mcp` route.

A separately started `stackkit-server` or `stackkit-mcp` on a non-loopback address must be behind a protected path such as VPN, SSH tunnel, private network, mTLS/reverse proxy, or an OAuth-aware gateway. Remote write access also needs explicit write mode and should log run IDs, actor, target, tool inputs, and evidence locations.

### Per-agent credentials and per-call write approval

Every agent that attaches to `stackkit-server` `POST /mcp` can hold its own credential instead of the shared
`STACKKIT_MCP_TOKEN`. The owner manages them in the server's shell, from the server workspace
(`stackkit -C <workspace> agent credential ...`); there is no MCP tool for it:

```text
stackkit agent credential mint --name claude-laptop --token-file ./claude-laptop.token
stackkit agent credential list | rotate <id> | revoke <id>
stackkit agent approval list | approve <id> | deny <id>
```

The server stores only a digest of each token (`.stackkit/mcp/agents.json`, mode 0600) and checks it on every request,
so a revoked or rotated-out credential is denied on its next call and other agents are unaffected. A mutating tool called
with an agent credential does not need `STACKKIT_MCP_ALLOW_WRITE`; instead it is denied with an `approval_request_id`
until the owner runs `stackkit agent approval approve <id>`. The approval covers that agent, that operation and those exact
arguments, once, within 15 minutes: the agent repeats the identical call. A self-asserted `owner_approved` is ignored for
agent credentials. The shared token and an anonymous stdio attachment keep the write switch plus `owner_approved`.

A directly attached (stdio) agent uses the same credentials: start `stackkit-mcp` with
`STACKKIT_MCP_AGENT_CREDENTIAL_FILE=<token file>` (or `STACKKIT_MCP_AGENT_CREDENTIAL`) and
`--agent-workspace <workspace>` (default: the current directory). The process refuses to start with an unknown or revoked
credential, ignores `STACKKIT_MCP_ALLOW_WRITE`, and sends every mutating call through the same per-call owner approval.
The credential is re-checked on each mutating call, so a revoke denies the next write.

### Signed decision receipts for the first-slice operations

A few destructive calls also need the person's confirmation as a signed decision receipt from the platform's decision
ledger, passed as the `decision_receipt` input (the compact JWS): `stackkit_remove` with `delete_data`,
`stackkit_backup_restore_activate`, `stackkit_advanced_change_set_apply`, and `stackkit_own_application` with
`action: remove` and `delete_data` outside a dry run. Without a receipt these calls are refused with the
`owner_approval_required` reason. The receipt is never approval at this server: every call keeps its own approval
(the write switch, the confirmation, the local Owner approval or an agent's per-call step-up) exactly as before. On every
other tool, action or dry run a presented receipt is refused with `stackkit_receipt_invalid`, not ignored.

The server passes the receipt to the command with the acting principal it authenticated: the agent instance of an
envelope agent, the credential of a directly attached agent, otherwise the local Owner. The command verifies the receipt
offline against the node's purpose-key snapshot, binds the target to the node's enrolled identity, recomputes the
intent digest from its own resolved call, and spends the receipt in the node's spent record before the first effect.
That custody is root-owned, so only a server or command running as root can use a receipt; a node without the hosted
enrollment has no receipt path. See [Decision receipts](../DECISION-RECEIPTS.md).

### Agent reach on a local installation

Every agent that attaches here is an external agent on a local Standard Mode installation: it needs no kombify
account, and nothing on the server can attest which rights its owner gave it. Such agents keep these ceilings by
design: read tools by default, the shared token and an anonymous stdio attachment behind `STACKKIT_MCP_ALLOW_WRITE`
plus `owner_approved`, and a per-agent credential behind the owner's per-call approval in the server's shell. A kombify
agent such as the Companion does not attach to this connector; on a Homelab-managed installation it acts through
Homelab, which checks the rights the kombify Gateway attests for it.

## StackKits State Console

The connector embeds `ui://stackkits/state-console.html`. The Go MCP runtime
owns it: `internal/stackkitmcp/assets/state-console.html` is the source, embedded
into the binary and served so hosts can render local StackKits state inside the
MCP client. The mcp-use-compatible app layer is the derived artifact —
`mcp-use/stackkits-app/scripts/build.mjs` reads that asset and writes the app
bundle, never the reverse. The State Console is a
single stateful UI adapter over registered MCP operations. It is not a Wizard,
Finder, recommendation engine, or lifecycle implementation.

The production runtime stays in Go. The State Console obtains configuration
metadata from the embedded CUE Definition and renders a provider-free request;
it does not hand-author StackSpec YAML.

The native v0.7 app flow is:

1. Workspace: collect deployment name, workspace, spec path, and the email address of the person who becomes the first owner of the homelab.
2. Explicit Kit configuration: the user chooses Basement Kit, Cloud Kit, or Modern Homelab; the State Console does not score or recommend a Kit.
3. Resolution inputs: reference externally observed Inventory and the canonical ResolvedPlan output path. Provider lifecycle, credentials, management addresses, host facts, and transports remain outside StackSpec.
4. Review and plan: create initial v2 intent through the CUE authoring contract, validate it, resolve it against Inventory, then generate and plan from the exact persisted plan.
5. Operation approval and evidence: stage an Apply request for the connected
   agent. The State Console does not call `stackkit_apply`; the agent must
   present the registered operation for operation-specific confirmation and
   Owner approval before the connector executes it.

Initial authoring is no-replace. Updating existing v2 intent requires its exact CUE-normalized `expected_spec_hash`; stale writers fail without mutation and an already-applied retry is idempotent.

Use [../INSTALLATION_PROCESSES.md](../INSTALLATION_PROCESSES.md) to decide whether native MCP is the right execution or day-2 path. The comparison is based on configuration/individualization degree, access options, and automation degree.

## Native standalone tools

Every server rolled out with StackKits runs this connector, and the `stackkit`
CLI is controllable through it: each public CLI command is meant to be either
projected as an MCP tool from the shared operation catalog or recorded as an
explicit exception with reason, scope and removal criterion. No check walks the
command tree for unclassified commands today. The CLI binds every
catalog contract to its Cobra command at startup and refuses to start when a
contract names a command that does not exist.

Built-in read-only and diagnostic tools:

- `stackkit_docs_search`, `stackkit_api_overview`, `stackkit_api_endpoint`,
  `stackkit_get_openapi_spec`
- `stackkit_install_plan`, `stackkit_self_check_plan`, `stackkit_state_console`
- `stackkit_module_profiles`, `stackkit_application_delivery_compatibility`
- `stackkit_validate_spec`, `stackkit_generate_preview`, `stackkit_config_get`,
  `stackkit_compat_check`
- `stackkit_blueprint_profile` lists the released profiles. Supply `profile`,
  `setup_level` and optional `with` workload IDs to obtain the same portable
  JSON as `stackkit blueprint profile`. Local changes require a separate preview.
- `stackkit_blueprint_export` returns the portable StackBlueprint JSON from the
  desired StackSpec in the workspace. Pass `spec_path` to select a different file.
- `stackkit_blueprint_gallery` reads this operator's verified local index.
  Show its age, expiry and any warning about the last import. A stale,
  withdrawn or revoked listing is unavailable for new public imports.
  Only the operator can refresh the index through the CLI. Use the same
  account for refresh and preview. On Unix the operator must own the
  configuration directory, key and cached index. None may be writable by
  group or others. The key and index must each have just one hard link.
- `stackkit_blueprint_preview` binds a StackBlueprint (`blueprint_path`) to a
  local DeploymentBinding (`binding_path`) and returns the status, node and
  repairs of every choice, the access effects that need consent, the exact
  StackSpec changes, the plan hash and the approval digest. It writes nothing.
  Report deployment status and technical support separately. The `fit` fields
  describe the selected hosts, measured load and remaining evidence gaps.
  On a home that accepted a blueprint before, `update` compares the accepted
  version, the home's own changes and the new version per value.
  For a gallery version pass its exact `publication_digest`. The process
  uses the operator's own signed index and trusted key. Include the
  publication, fork ancestry, curator, trust age and expiry in the explanation.
  A private `retainedPublication` preserves prior attribution for notices
  and conveys no current trust. A listing does not establish technical
  support. Never retry a blocked gallery
  request as an unsigned private import. If the intent was already saved,
  explain that a pending receipt preserves the warning. Only the owner can
  choose an independent private review of the same original document to
  confirm an unchanged intent, as described in the [CLI guide](../CLI.md).
  Saving the result stays with `stackkit blueprint accept`.
- `stackkit_status`, `stackkit_logs_list`, `stackkit_log_get` as HTTP calls to
  `stackkit-server` in `server` mode, only when the process-backed CLI is not
  bound

For native StackSpecs, `stackkit_validate_spec` uses the same CUE and compiler
authority as Apply. It returns typed issue paths and reasons on refusal. When
`inventory_path` is omitted, it automatically loads `.stackkit/inventory.yaml`
(or `.stackkit/inventory.json`) on an installed home to return both
`normalized_intent_hash` and `plan_hash`; when no Inventory is present, it
runs intent-only candidate validation and returns `normalized_intent_hash` with
`plan_binding_pending: true`.

Create-only CUE authoring:

- `stackkit_config_set` validates through the embedded CUE authority, creates a missing canonical v2 spec without invoking the CLI, and replaces existing v2 intent only through `expected_spec_hash` compare-and-swap.

### Process-backed operation tools

`internal/standaloneoperations` is the one catalog shared by the CLI, this
connector and the State Console. Each contract names a stable `stackkit.*`
operation ID, a `stackkit_*` tool name, the exact CLI command, truthful
mutation/destructive/idempotent/open-world facts, and the typed arguments an
agent may pass. `stackkit operations --json` prints the full catalog, and MCP
`tools/list` shows the tools this process registered.

The connector registers these tools only when the `actions` mode is enabled and
the MCP process cryptographically binds the packaged sibling CLI with the
identical version, commit, and startup digest:

- read-only operations (for example `stackkit_status`, `stackkit_verify`,
  `stackkit_logs_read`, `stackkit_host_preflight`, `stackkit_service_logs`,
  `stackkit_user_list`) register in `actions` mode;
- mutating operations (for example `stackkit_apply`, `stackkit_service_restart`,
  `stackkit_identity_projection_apply`, `stackkit_backup_restore_activate`)
  additionally require `STACKKIT_MCP_ALLOW_WRITE=true`, the exact operation ID
  as `operation_confirmation`, and `owner_approved=true`. Only then does the
  adapter add the CLI's own approval flag such as `--owner-approve`.

Most operation tools are generated from their catalog contract: the input
schema is closed (`additionalProperties: false`), carries `base_dir`,
`spec_path`, `correlation_id` and `timeout_seconds`, and adds each typed
argument. Flag values are passed as `--flag=value` and positional values may not
start with `-`, so an input can never become another CLI flag. The original
lifecycle tools (`stackkit_init`, `stackkit_resolve`, `stackkit_generate`,
`stackkit_plan`, `stackkit_apply`, `stackkit_verify`, `stackkit_status`,
`stackkit_setup`, `stackkit_logs`, `stackkit_backup*`, `stackkit_restore*`,
`stackkit_upgrade`, `stackkit_drift`, `stackkit_remove`) keep their hand-written
typed adapters. `stackkit_remove` requires one exact `workload_ref`; it invokes
native v2 workload-removal authority and never the legacy whole-deployment
cleanup.

A CLI command has one contract, with one exception: a read-only mode of a
mutating command, selected by a required flag the mutation does not declare,
may be its own read-only tool, so reading never needs Owner approval.

### Use-case authoring and application release changes

The modular lifecycle of selected use cases runs through the same CLI code as
`stackkit use-cases`, with the same approval gate as `stackkit_remove`:

| Tool | CLI | Effect |
| --- | --- | --- |
| `stackkit_use_cases_add` | `use-cases add <slug> --json` | Adds one catalog use case to the intent; `alternative`, `platform`, `node` and the profiles choose a non-default selection. |
| `stackkit_use_cases_configure` | `use-cases configure <slug> --json` | Merges `settings`, `custody_refs` and module profiles into one selected application. |
| `stackkit_capabilities_configure` | `capabilities configure <id> --json` | Enables or configures one kit-declared Foundation capability. |
| `stackkit_use_cases_upgrade` | `use-cases upgrade --json --owner-approve` | Exactly one of `slug` with `to`, `rollback` or `finalize`: moves one application to a newer release of its entry image (a tested catalog release, or with `digest` and `accept_untested` an untested in-track release) with a retained-data checkpoint, returns it to the prior release and data, or removes the retained data. `apply` runs generate, apply and live verify in the same call and rolls back automatically on failure (`update_outcome`). |
| `stackkit_use_cases_upgrade_status` | `use-cases upgrade --json --status <id>` | Reads one release operation record; read-only. |
| `stackkit_use_cases_upgrade_overrides` | `use-cases upgrade --json --overrides` | Reports each application release override as kept or superseded by the installed release; read-only. |

Authoring tools change intent only, by spec-hash compare-and-swap
(`expected_spec_hash`), and report `stackkit.intent-change/v1` with
`runtimeApplied: false`; services change only through the normal
`stackkit_generate`, `stackkit_plan` and `stackkit_apply`. Standard Mode
writes the active StackSpec and needs existing local Owner custody; Advanced or
multi-node intent requires `output`, a new candidate file for the
capability-gated Advanced change set. `custody_refs` are `key=secret://`
references to existing local custody, never secret material. A selected
application never changes release through `settings`: add and configure refuse
a `release` setting for it, so a release moves only through the checkpointed
release tool. The release tool
reports `stackkit.application-release-result/v1` and starts from the exact
applied plan; it stops only the selected application while its data is copied,
and the next apply starts the selected release.

### Secret values never cross MCP

Tool inputs carry values, file paths and references by name, never passwords,
API keys, tokens, private keys or passphrases. Commands that would put a secret
value into the MCP transcript stay CLI-only exceptions: `secrets reveal`,
`backup target import` (S3 keys and passphrase on stdin), `user add` (one-time passkey setup URL) and `user owner activate` (activation
URL). `stackkit_user_owner_status`, `stackkit_backup_target_status` and
`stackkit_secrets_materialize` cover the non-secret parts.

### Explicit exceptions

`internal/standaloneoperations/exceptions.go` records every command that is not
a tool, grouped by scope: CLI user experience (`help`, `completion`,
`version`, `operations`, help-only groups, the interactive `use-cases pick`),
agent bootstrap (`agent *`), aliases of projected operations (`logs get`,
`logs latest`, `kit upgrade`, `kit verify`),
the secret-bearing commands above, the signed `runtime execute` channel, and
StackKits source-repository tooling (`docs emit-*`, `registry` generators,
`compat emit-os-matrix`).

### Results and evidence

CLI-backed tools publish parsed JSON through MCP `structuredContent`; they do
not require clients to scrape text. Apply, Status, Verify, and Logs preserve
their versioned runtime/log contracts and local evidence links. Adapter or CLI
failures include `stackkit.actionable-error/v1` under `error_details` with a
stable reason code and concrete local recovery commands. These read models
remain usable in Standard Mode without Homelab, Kombify Cloud, an account,
or another hosted endpoint.

CLI-backed inputs accept an optional validated `correlation_id`, forwarded as
the local CLI `--correlation-id`; it is evidence correlation only and grants no
authority. Machine commands reserve stdout for a single JSON document, so MCP
can retain Apply/Status/Verify evidence in `structuredContent` even on a
non-zero actionable result. MCP also recursively redacts returned structured
values and text as a defense for legacy log files and subprocess diagnostics.

Creating the homelab needs the email address of the person who becomes its
first owner. `stackkit_init` takes it as `owner_email` (optional
`owner_username` and `owner_display_name`) and passes it to `stackkit init`.
A workspace that already has an established owner needs no email; on a fresh
workspace the tool refuses before it starts the command and names
`owner_email` as the missing input (`missing_input` in the result). A
placeholder address is refused. `stackkit_install_plan` lists the same input
as `required_inputs` and writes `<owner-email>` into its init step.

Native init and `stackkit_config_set` share one persistence authority: create
is no-replace, replacement requires the exact current CUE-normalized hash
(`--expected-spec-hash` in the CLI, `expected_spec_hash` in MCP), and
already-applied retries are idempotent. Current native builds do not register
the legacy combined rollout, update, node-local HTTP verify/doctor, or
arbitrary provider/SSH inputs.

Not implemented yet:

- customer app rollout
- managed-serverless provisioning
- SaaS placement orchestration
- internal kombify operator MCPs

## Product-Native MCPs

The `stackkit` MCP is the lifecycle and evidence connector. It does not replace
native product MCPs declared by Use Case Packages.

For example, the Smart Home package declares Home Assistant's own MCP server at
`/api/mcp` as `productMcp`. StackKits records, protects, and verifies that
endpoint and can hand it to RIL, while Home Assistant remains the MCP authority
for exposed entities, Assist context, and product-level service calls.

## Client Examples

Recommended single local connection:

```toml
[mcp_servers.stackkit]
command = "stackkit-mcp"
args = ["--mode", "docs,local,server,actions"]
```

Core endpoint after `stackkit apply` (send `Authorization: Bearer <mcp-token>`, with the token from `.stackkit/custody/stackkit-server/mcp/token`):

```text
POST https://base.<domain>/mcp        # through the Core router
POST http://127.0.0.1:8082/mcp        # owner-local, on the host
GET  http://127.0.0.1:8082/openmcp.json
```

Mint a dedicated MCP token and enable write-capable local agent mode:

```sh
umask 077 && openssl rand -hex 32 > /etc/stackkit/mcp-token
STACKKIT_MCP_ALLOW_WRITE=true STACKKIT_MCP_TOKEN_FILE=/etc/stackkit/mcp-token stackkit-server --api-key <api-key>
```

Stateless probe with curl:

```sh
curl -s -X POST http://localhost:8082/mcp \
  -H "Authorization: Bearer $(cat /etc/stackkit/mcp-token)" \
  -H 'Content-Type: application/json' \
  -H 'Accept: application/json, text/event-stream' \
  -H 'Mcp-Protocol-Version: 2026-07-28' \
  -H 'Mcp-Method: server/discover' \
  --data '{"jsonrpc":"2.0","id":1,"method":"server/discover","params":{"_meta":{"io.modelcontextprotocol/protocolVersion":"2026-07-28","io.modelcontextprotocol/clientCapabilities":{}}}}'
```
