package standaloneoperations

import (
	"fmt"
	"slices"
	"strings"
)

// Exception records one public stackkit CLI command that is deliberately not
// an MCP tool, with the reason, scope and removal criterion that
// API-FIRST-STANDARD §1.2 requires. StackKits owns every entry. A command is
// excepted only when it is not a product capability of a rolled-out server,
// when MCP already reaches the same capability through a projected tool, or
// when it would force secret values through the MCP transcript.
type Exception struct {
	Command []string `json:"command"`
	Reason  string   `json:"reason"`
	Scope   string   `json:"scope"`
	Removal string   `json:"removal"`
}

const (
	scopeCLIUX      = "CLI user experience"
	scopeRepository = "StackKits source repository tooling"
	scopeSecret     = "secret-bearing input or output"
	scopeAlias      = "CLI alias of a projected operation"
	scopeAgent      = "agent bootstrap before an MCP connection exists"
	scopeTransport  = "signed execution-channel transport"
	scopeTrust      = "owner trust enrollment of a fleet member"
	scopeOwnerGrant = "owner-only agent access grant"
)

var exceptions = []Exception{
	// CLI user experience without a capability of its own.
	{Command: []string{"help"}, Reason: "Cobra help text; MCP clients discover tools, schemas and descriptions through tools/list.", Scope: scopeCLIUX, Removal: "Never; help is not a capability."},
	{Command: []string{"completion"}, Reason: "Shell completion script generator for interactive terminals.", Scope: scopeCLIUX, Removal: "Never; completion is not a capability."},
	{Command: []string{"version"}, Reason: "The MCP server/discover result carries the bound build version as serverInfo (legacy initialize carries it too), and the connector refuses a CLI of another build.", Scope: scopeCLIUX, Removal: "Never; build identity is part of the MCP handshake."},
	{Command: []string{"operations"}, Reason: "Prints this operation catalog; MCP tools/list and /openmcp.json are the connector-native listing of the same contracts.", Scope: scopeCLIUX, Removal: "When MCP discovery stops deriving from this catalog."},
	{Command: []string{"backup"}, Reason: "Command group whose RunE only prints help; every backup subcommand is classified individually.", Scope: scopeCLIUX, Removal: "When the group gains behavior of its own."},
	{Command: []string{"backup", "schedule"}, Reason: "Command group whose RunE only prints help; enable, disable and status are projected.", Scope: scopeCLIUX, Removal: "When the group gains behavior of its own."},
	{Command: []string{"backup", "photos"}, Reason: "Command group whose RunE only prints help; status, copy and restore are projected.", Scope: scopeCLIUX, Removal: "When the group gains behavior of its own."},
	{Command: []string{"drive"}, Reason: "Command group whose RunE only prints help; list, use, sync, status and stop are projected and restore is excepted individually.", Scope: scopeCLIUX, Removal: "When the group gains behavior of its own."},
	{Command: []string{"setup", "smart-home-integrations"}, Reason: "Command group whose RunE only prints help; inspect and configure are projected individually.", Scope: scopeCLIUX, Removal: "When the group gains behavior of its own."},
	{Command: []string{"backup", "init"}, Reason: "Prints static first-run instructions without reading or changing state.", Scope: scopeCLIUX, Removal: "When it performs a real setup step."},
	{Command: []string{"use-cases", "pick"}, Reason: "Interactive terminal multi-select; stackkit_init takes the same selection as explicit use_cases input.", Scope: scopeCLIUX, Removal: "When it gains a non-interactive capability beyond init --use-case."},

	// Agent bootstrap and the connector itself.
	{Command: []string{"agent", "mcp-config"}, Reason: "Generates the MCP client configuration that creates this connection.", Scope: scopeAgent, Removal: "Never; it configures MCP rather than running through it."},
	{Command: []string{"agent", "install-plan"}, Reason: "Bootstrap plan for agents without the connector; MCP serves stackkit_install_plan natively.", Scope: scopeAgent, Removal: "When the CLI plan and stackkit_install_plan share one generator and the CLI command is removed."},
	{Command: []string{"agent", "prompt"}, Reason: "Prints agent prompts for clients without the connector; MCP serves the same scenarios as native prompts.", Scope: scopeAgent, Removal: "When the CLI and MCP prompts share one source and the CLI command is removed."},
	{Command: []string{"agent", "self-check"}, Reason: "Checks binaries on the caller's PATH before a connection exists; MCP serves stackkit_self_check_plan.", Scope: scopeAgent, Removal: "When self-check reports target-host facts that the connector cannot already observe."},

	// Aliases whose capability is projected under another tool.
	{Command: []string{"logs", "get"}, Reason: "Alias of `stackkit logs <run-id>`, projected as stackkit_logs_read with run_id.", Scope: scopeAlias, Removal: "When the alias is removed or its behavior diverges from stackkit logs."},
	{Command: []string{"logs", "latest"}, Reason: "Alias of `stackkit logs`, projected as stackkit_logs_read without run_id.", Scope: scopeAlias, Removal: "When the alias is removed or its behavior diverges from stackkit logs."},
	{Command: []string{"kit", "upgrade"}, Reason: "Deprecated alias of `stackkit upgrade`, projected as stackkit_upgrade.", Scope: scopeAlias, Removal: "When the deprecated alias is deleted."},
	{Command: []string{"kit", "verify"}, Reason: "Deprecated alias of `stackkit verify --offline`, projected as stackkit_verify with offline=true.", Scope: scopeAlias, Removal: "When the deprecated alias is deleted."},

	// Commands whose input or output is a secret value.
	{Command: []string{"secrets", "reveal"}, Reason: "Prints one workload secret value; MCP must never return secret values.", Scope: scopeSecret, Removal: "Never while the command's purpose is disclosing secret material."},
	{Command: []string{"backup", "target", "import"}, Reason: "Reads S3 access keys and the repository passphrase from stdin; MCP must never accept secret values.", Scope: scopeSecret, Removal: "When target import accepts a local custody reference instead of secret values."},
	{Command: []string{"backup", "target", "open-key"}, Reason: "Prints one repository passphrase; MCP must never return secret values, and the Owner's recovery key stays at Home.", Scope: scopeSecret, Removal: "Never while the command's purpose is disclosing the repository passphrase."},
	{Command: []string{"user", "add"}, Reason: "Always prints the invited user's one-time passkey setup URL, a bearer enrollment link.", Scope: scopeSecret, Removal: "When invitation can deliver the setup URL out of band and return only the invitation status."},
	{Command: []string{"user", "owner", "activate"}, Reason: "Returns or reissues the owner's one-time passkey activation URL, a bearer enrollment link; stackkit_user_owner_status covers the non-secret state.", Scope: scopeSecret, Removal: "When activation can be reissued without returning the URL through the caller."},
	{Command: []string{"break-glass", "setup"}, Reason: "Prints the Owner's recovery key and recovery code once; MCP must never return secret values, and recovery belongs to the Owner at the Authority.", Scope: scopeSecret, Removal: "Never while the command's purpose is handing the Owner their recovery secrets."},
	{Command: []string{"break-glass", "acknowledge"}, Reason: "The Owner's own statement that the recovery key and code are stored offline; an agent cannot make it for the Owner.", Scope: scopeOwnerGrant, Removal: "Never while the command records what only the Owner can know."},
	{Command: []string{"break-glass", "code"}, Reason: "Prints a new recovery code once; MCP must never return secret values.", Scope: scopeSecret, Removal: "Never while the command's purpose is handing the Owner a recovery secret."},
	{Command: []string{"break-glass", "redeem"}, Reason: "Reads the recovery code and returns the Owner's one-time passkey registration link, a bearer enrollment link.", Scope: scopeSecret, Removal: "Never while redemption returns the link through the caller."},
	{Command: []string{"break-glass", "restore"}, Reason: "Reads the Owner's recovery key from stdin to install restored identity custody; MCP must never accept secret values.", Scope: scopeSecret, Removal: "Never while restore needs the recovery key."},
	{Command: []string{"drive", "restore"}, Reason: "Reads the Owner's recovery key to open the backup copy on a drive; MCP must never accept secret values, and the server the connector ran on may be gone.", Scope: scopeSecret, Removal: "Never while the restore needs the recovery key."},
	{Command: []string{"break-glass", "write"}, Reason: "Owner recovery action that pauses the identity runtime; identity and recovery actions need the Owner at the Authority, not an agent lease (homelab identity target §7).", Scope: scopeOwnerGrant, Removal: "When an agent call can carry the Owner's per-action step-up for recovery actions."},
	{Command: []string{"break-glass", "cancel"}, Reason: "Ends a pending Owner device recovery; recovery decisions belong to the Owner, and Owner devices cancel through their own proof-authenticated route.", Scope: scopeOwnerGrant, Removal: "When an agent call can carry the Owner's per-action step-up for recovery actions."},
	{Command: []string{"break-glass", "status"}, Reason: "Owner recovery state on the Authority's console; the State Console reads the same state over the node API.", Scope: scopeOwnerGrant, Removal: "When recovery state is projected as a read-only tool."},
	{Command: []string{"break-glass", "notices"}, Reason: "Owner recovery notices; the node API serves them to the State Console and Owner device delivery.", Scope: scopeOwnerGrant, Removal: "When recovery notices are projected as a read-only tool."},

	// Owner-only administration of agent access.
	{Command: []string{"agent", "credential"}, Reason: "Command group whose RunE only prints help; mint, rotate, revoke and list are excepted individually.", Scope: scopeOwnerGrant, Removal: "Never while the MCP surface must not widen its own access."},
	{Command: []string{"agent", "credential", "mint"}, Reason: "Creates an MCP agent credential and shows its token once; MCP must never return secret values, and an agent must not mint access for itself.", Scope: scopeOwnerGrant, Removal: "Never while the MCP surface must not widen its own access."},
	{Command: []string{"agent", "credential", "rotate"}, Reason: "Replaces an MCP agent credential and shows the new token once; MCP must never return secret values, and an agent must not rotate its own access.", Scope: scopeOwnerGrant, Removal: "Never while the MCP surface must not widen its own access."},
	{Command: []string{"agent", "credential", "revoke"}, Reason: "Ends an MCP agent credential; revoking access is the owner's decision, made in the owner's shell and never through an agent connection.", Scope: scopeOwnerGrant, Removal: "Never while the MCP surface must not widen its own access."},
	{Command: []string{"agent", "credential", "list"}, Reason: "Lists the installation's agent credentials; credential administration stays with the owner's shell.", Scope: scopeOwnerGrant, Removal: "Never while the MCP surface must not widen its own access."},
	{Command: []string{"agent", "approval"}, Reason: "Command group whose RunE only prints help; list, approve and deny are excepted individually.", Scope: scopeOwnerGrant, Removal: "Never while the MCP surface must not widen its own access."},
	{Command: []string{"agent", "approval", "list"}, Reason: "Lists open per-call write approvals; an agent learns its own request id from the denial.", Scope: scopeOwnerGrant, Removal: "Never while the MCP surface must not widen its own access."},
	{Command: []string{"agent", "approval", "approve"}, Reason: "Grants one agent one mutating call; an agent must never be able to approve its own call.", Scope: scopeOwnerGrant, Removal: "Never while the MCP surface must not widen its own access."},
	{Command: []string{"agent", "approval", "deny"}, Reason: "Refuses a requested mutating call; answering approvals is the owner's decision in the owner's shell.", Scope: scopeOwnerGrant, Removal: "Never while the MCP surface must not widen its own access."},

	// Owner-only control of the connector that agents reach this server through.
	{Command: []string{"connector", "pair"}, Reason: "Reads the one-time pairing a person pastes at a hidden prompt; MCP must never accept secret values, and an agent must not give itself a way in.", Scope: scopeSecret, Removal: "Never while the connector is what lets agents reach this server."},
	{Command: []string{"connector", "enable"}, Reason: "Opens the way for the owner's agents to this server; an agent must not switch on its own access.", Scope: scopeOwnerGrant, Removal: "Never while the connector is what lets agents reach this server."},
	{Command: []string{"connector", "disable"}, Reason: "Closes that way, usually the one the call came through; the decision is the owner's, in the owner's shell.", Scope: scopeOwnerGrant, Removal: "Never while the connector is what lets agents reach this server."},
	{Command: []string{"connector", "remove"}, Reason: "Deletes the pairing and its credential; ending the access is the owner's decision, in the owner's shell.", Scope: scopeOwnerGrant, Removal: "Never while the connector is what lets agents reach this server."},
	{Command: []string{"connector", "status"}, Reason: "Presence, version and health of the connector, for the owner's shell; the Homelab Guard does not report them yet.", Scope: scopeCLIUX, Removal: "When a standalone agent needs the state as a read-only tool."},

	// Execution channel for signed bundles.
	{Command: []string{"runtime", "execute"}, Reason: "Receiver for a signed execution-channel bundle on stdin from an external executor; exposing it would add a second dispatch path. The lifecycle operations it runs are projected individually.", Scope: scopeTransport, Removal: "When the execution channel is replaced by the projected operations."},
	{Command: []string{"fleet", "admit-member"}, Reason: "Signs a member admission with the Foundation Node owner key; an agent must not be able to extend the fleet's trust root.", Scope: scopeTrust, Removal: "When admission requires a separate owner approval that the MCP caller cannot grant itself."},
	{Command: []string{"fleet", "join"}, Reason: "Runs on the new member host before any connector exists there, and the owner compares the home key ID out of band.", Scope: scopeTrust, Removal: "Never while joining bootstraps the member's first trust."},
	{Command: []string{"fleet", "certify-member-key"}, Reason: "Signs a member's evidence key with the Home owner key; an agent must not be able to certify trust for a fleet member.", Scope: scopeTrust, Removal: "When certification requires a separate owner approval that the MCP caller cannot grant itself."},
	{Command: []string{"fleet", "import-member-key"}, Reason: "Installs the owner certificate on the member host as part of the same trust enrollment, before a connector is bound there.", Scope: scopeTrust, Removal: "Never while it completes the member's first trust."},
	{Command: []string{"fleet", "revoke-member-key"}, Reason: "Ends the Foundation Node's trust in a member's evidence key; changing a fleet member's trust is the owner's decision in the owner's shell, never through an agent connection.", Scope: scopeTrust, Removal: "Never while the MCP surface must not change the fleet's trust root."},
	{Command: []string{"fleet", "update-plan"}, Reason: "Installs a newer Owner-signed admission the owner relays to the member host; it changes the member's trust-bound plan and custody like join.", Scope: scopeTrust, Removal: "When plan updates reach the member through a projected operation that verifies the same Owner signature."},

	// Repository build and documentation tooling.
	{Command: []string{"compat", "emit-os-matrix"}, Reason: "Renders the public OS compatibility projection into the StackKits website and docs sources.", Scope: scopeRepository, Removal: "Never; it is release tooling, not a server capability."},
	{Command: []string{"docs", "emit-cli-reference"}, Reason: "Regenerates the committed CLI reference in the StackKits source tree.", Scope: scopeRepository, Removal: "Never; it is documentation tooling, not a server capability."},
	{Command: []string{"docs", "emit-advanced-operations"}, Reason: "Regenerates or checks the committed Advanced operations catalog in the StackKits source tree and release archive.", Scope: scopeRepository, Removal: "Never; it is documentation tooling, not a server capability."},
	{Command: []string{"docs", "emit-release-manifests"}, Reason: "Emits release-bound manifests during StackKits release engineering.", Scope: scopeRepository, Removal: "Never; it is release tooling, not a server capability."},
	{Command: []string{"docs", "emit-use-case-overview"}, Reason: "Renders the internal use-case development overview.", Scope: scopeRepository, Removal: "Never; it is documentation tooling, not a server capability."},
	{Command: []string{"registry", "artifacts"}, Reason: "Prints generated-artifact pathspecs from the repository ownership manifest.", Scope: scopeRepository, Removal: "Never; it is repository tooling, not a server capability."},
	{Command: []string{"registry", "bake-from-cue"}, Reason: "Rebuilds the embedded registry snapshot from a StackKits source checkout.", Scope: scopeRepository, Removal: "Never; it is build tooling, not a server capability."},
	{Command: []string{"registry", "emit-cue"}, Reason: "Renders generated foundation CUE from the registry snapshot into the source tree.", Scope: scopeRepository, Removal: "Never; it is build tooling, not a server capability."},
}

// Exceptions returns fresh exception records in stable order.
func Exceptions() []Exception {
	out := make([]Exception, len(exceptions))
	for index, exception := range exceptions {
		exception.Command = slices.Clone(exception.Command)
		out[index] = exception
	}
	return out
}

// LookupException resolves the exception for one exact CLI command path.
func LookupException(path []string) (Exception, bool) {
	for _, exception := range exceptions {
		if slices.Equal(exception.Command, path) {
			exception.Command = slices.Clone(exception.Command)
			return exception, true
		}
	}
	return Exception{}, false
}

func validateExceptions(projected map[string]ID) error {
	seen := map[string]bool{}
	for index, exception := range exceptions {
		key := strings.Join(exception.Command, " ")
		if len(exception.Command) == 0 ||
			strings.TrimSpace(exception.Reason) == "" ||
			strings.TrimSpace(exception.Scope) == "" ||
			strings.TrimSpace(exception.Removal) == "" {
			return fmt.Errorf("MCP exception at index %d needs a command, reason, scope and removal criterion", index)
		}
		if seen[key] {
			return fmt.Errorf("MCP exception %q is listed twice", key)
		}
		if id, ok := projected[key]; ok {
			return fmt.Errorf("CLI command %q is both projected as %q and excepted", key, id)
		}
		seen[key] = true
	}
	return nil
}
