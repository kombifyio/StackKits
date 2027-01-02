package actionableerror

import (
	"sort"

	"github.com/kombifyio/stackkits/internal/applyoutcome"
)

// ReasonSelectedAdapterBackupRestoreUnavailable is shared by the backup gate and
// workload-scoped restore activation, which read the same delivery row.
const ReasonSelectedAdapterBackupRestoreUnavailable = "selected_adapter_backup_restore_unavailable"

// ReasonWorkloadManagerTransitionRequired refuses a manager that does not hold
// the workload before it acts.
const ReasonWorkloadManagerTransitionRequired = "workload_manager_transition_required"

// ReasonRetiredPlatformPresent marks a homelab a removed platform still manages.
const ReasonRetiredPlatformPresent = "retired_platform_present"

// ReasonGenerationTargetNotApplied refuses a plan this release cannot apply
// because its generation target does not run through OpenTofu.
const ReasonGenerationTargetNotApplied = "generation_target_not_applied"

// The runtime taxonomy owns runtime causes and actions. This authority adds
// construction-owned lifecycle conditions; CLI, MCP and generated docs consume
// the same contracts rather than keeping their own recovery text.
var lifecycleDiagnostics = []Contract{
	New("stackkit_command_failed", "identity_cookie_scope_requires_install_zone",
		"The shared kombify.me parent cannot carry a tenant-isolated login cookie across this installation's service hosts.",
		[]string{"Initialize with your own domain or an allocated install zone, for example `--domain <zone>.kombify.me`. Keep existing Cloud custody and RP-bound passkeys: its origin is immutable, so use a clean owned installation for the chosen domain instead of editing or resealing it. Never broaden cookie scope to `.kombify.me`."}, false),
	New("stackkit_command_failed", "pocketid_tinyauth_reconcile_owner_approval_required",
		"PKCE-only identity convergence requires explicit Owner approval.",
		[]string{"Keep the existing workspace and custody. Use `stackkit user owner reconcile --owner-approve --json` only in the authorized Owner context; managed servers use authenticated Homelab server access. This action cannot replace identities, credentials, grants or enrollment links."}, false),
	New("stackkit_command_failed", "pocketid_tinyauth_binding_mismatch",
		"The PocketID TinyAuth client policy differs from verified local Owner custody.",
		[]string{"Retain the original workspace and custody. For PKCE-only drift use `stackkit user owner reconcile --owner-approve --json` through authorized Homelab server access on a managed server, or the local Owner context on a standalone server. It preserves credentials, enrollment and grants and refuses other drift. Callback, client or group drift requires the owning lifecycle's binding reconciliation; do not reset the owner, issue activation links or overwrite grants to bypass verification."}, false),
	New("stackkit_command_failed", "pocketid_tinyauth_client_unreadable",
		"The authenticated PocketID TinyAuth client readback failed; policy drift is not established.",
		[]string{"Inspect local PocketID health and authenticated API availability, then retry owner status with the original workspace and custody. Do not recreate the client, rotate credentials or infer missing passkeys from a failed read."}, true),
	New("stackkit_command_failed", "host_facts_changed",
		"The hardware or the network address of this server changed since its plan was made. Its setup and its applications are the same.",
		[]string{"Run `stackkit generate` and then `stackkit apply`; Homelab does both by itself. The applications and their data stay."}, false),
	New("stackkit_command_failed", "host_identity_unconfirmed",
		"This server's hardware or address changed, and its Docker engine did not answer, so it is not certain that this is the same server.",
		[]string{"Check that Docker runs, then repeat the command in a moment. Nothing was changed."}, true),
	New("stackkit_command_failed", "host_too_small_for_plan",
		"This server no longer has enough processors, memory or storage for its applications. Nothing was changed.",
		[]string{"The applications keep running as they are until the server fits them again."}, false),
	New("stackkit_command_failed", "host_device_missing",
		"A device or a processor feature that an application needs is no longer on this server. Nothing was changed.",
		[]string{"Connect the device again or turn the feature on again, or remove the application that needs it, then repeat the command.", "The applications keep running as they are until then."}, false),
	New("stackkit_command_failed", "agent_link_authority_unavailable",
		"This server does not hold the Owner custody and sign-in the agent link needs.",
		[]string{"Finish the homelab's setup on the server that runs its sign-in; a joined server takes no agent link of its own."}, false),
	New("stackkit_command_failed", "agent_link_server_mismatch",
		"The agent link does not match the server identity this homelab holds.",
		[]string{"Update StackKits on this server. If the message returns, pair the server with Homelab again; that keeps the homelab and its data."}, false),
	New("stackkit_command_failed", "agent_link_account_unavailable",
		"The homelab's sign-in does not confirm an account the agent link names.",
		[]string{"Finish the Owner's sign-in and check that every linked member has an enabled account; Homelab then delivers the link again."}, true),
	New("stackkit_command_failed", "agent_link_request_refused",
		"The agent link request is not one this homelab can accept.",
		[]string{"Let Homelab deliver a new request. Never edit a request or replace the pinned key by hand."}, false),
	New("stackkit_command_failed", "agent_link_asked_too_often",
		"The Owner was asked ten times within a day to confirm the agent link.",
		[]string{"Ask again tomorrow and confirm in the Hub within five minutes."}, false),
	New("stackkit_command_failed", "agent_link_confirmation_unavailable",
		"The homelab could not open the Owner's confirmation for the agent link.",
		[]string{"Check that `stackkit status` reports the sign-in as running and that an Owner device is connected in the Hub, then ask again."}, true),
	New("stackkit_command_failed", "agent_link_confirmation_limit",
		"Too many confirmations wait for the Owner in the Hub, so no further one was opened.",
		[]string{"Answer the open ones in the Hub or wait five minutes until they end, then ask again."}, true),
	New("stackkit_command_failed", "agent_link_confirmation_rejected",
		"The Owner's confirmation for the agent link was not accepted.",
		[]string{"Ask again and confirm in the Hub with the Owner's passkey on an enrolled device."}, true),
	New("stackkit_command_failed", "agent_link_confirmation_expired",
		"The Owner did not confirm the agent link while the question was open.",
		[]string{"Ask again and confirm in the Hub within five minutes."}, true),
	New("stackkit_command_failed", "agent_link_attempt_superseded",
		"A newer request or a removal ended this agent link request.",
		[]string{"Confirm the newest question in the Hub, or ask again."}, true),
	New("stackkit_command_failed", "client_trust_approval_required",
		"Installing or removing this client trust profile requires explicit local OS approval.",
		[]string{"Review the Owner-CA fingerprint, then run `sudo sh enroll-linux.sh --approve` from the client's user session; use `--remove` to undo only this profile."}, false),
	New("stackkit_command_failed", "client_trust_browser_user_missing",
		"The approving Linux user's browser trust store is unavailable.",
		[]string{"Run sudo from the intended non-root Linux user's session; do not enroll the root user's browser or substitute another user's trust store."}, false),
	New("stackkit_command_failed", "client_trust_adapter_unavailable",
		"This client does not provide the supported Linux NetworkManager trust adapter dependencies.",
		[]string{"Use a Debian/Ubuntu client managed by NetworkManager with dnsmasq, ca-certificates, openssl and libnss3-tools installed, then retry the public profile; other OS adapters remain unverified."}, false),
	New("stackkit_command_failed", "client_trust_dns_upstream_unsupported",
		"The NetworkManager dnsmasq adapter cannot preserve a connection's loopback DNS upstream.",
		[]string{"Retain the existing resolver settings. This adapter requires the connection's reachable network DNS upstream; use it only after normal name resolution is configured and verified. No DNS or CA profile was installed."}, false),
	New("stackkit_command_failed", "client_trust_ca_mismatch",
		"The profile's public CA differs from its approved Owner-CA fingerprint.",
		[]string{"Obtain the public profile again through trusted server access and compare the installed host's fingerprint; never import a substituted root or bypass TLS."}, false),
	New("stackkit_command_failed", "client_trust_local_conflict",
		"Local DNS or CA trust changed outside this profile's ownership.",
		[]string{"Preserve the reported local path or user trust, resolve the ownership conflict, then retry; do not overwrite unrelated network configuration or CA roots."}, false),
	New("stackkit_command_failed", "client_trust_profile_missing",
		"This public trust profile has no local client installation record.",
		[]string{"Use the profile originally approved on this client; do not remove another profile's DNS or CA trust."}, false),
	New("stackkit_command_failed", "client_trust_profile_invalid",
		"The public client trust handoff does not match authenticated private-zone Owner custody.",
		[]string{"Keep the original workspace and signed CA/resolver custody; restore them or finish the supported private-domain migration, then retry `stackkit verify client-trust --export`. Never substitute a CA or relax Plan verification."}, false),
	New("stackkit_command_failed", "client_trust_browser_ca_unsupported",
		"The installed legacy Ed25519 CA chain is rejected by the browser certificate verifier.",
		[]string{"Keep existing Owner custody and application data. Fresh installations use the current CLI's P-256 CA; an existing CA needs an explicit governed migration. Export redacted evidence with `stackkit support export --output support-evidence.json` and do not delete custody, rotate a CA implicitly or bypass TLS."}, false),
	New("stackkit_command_failed", "origin_tls_rejected",
		"The public edge rejected origin TLS with HTTP 526.",
		[]string{"Inspect the origin certificate and exact route hostname; managed kombify.me uses its delivered Origin CA certificate, while Standard/custom domains use their declared issuer. Keep strict TLS verification."}, true),
	New("stackkit_command_failed", "pki_leaf_unavailable",
		"The declared internal TLS leaf is not available through its route yet.",
		[]string{"Keep the existing CA custody, inspect the router and step-ca health, then retry Apply; do not bypass TLS verification."}, true),
	New("stackkit_command_denied", "application_sign_in_needs_authority",
		"This application signs people in itself. The server that runs the homelab's sign-in has not registered it for its current address on this joined server.",
		[]string{"Run `stackkit identity join app request --out <file>` here after `stackkit generate`, `stackkit identity join app register --request <file> --out <file>` on the server that runs the homelab's sign-in, where the owner approves it with a passkey, and `stackkit identity join app bind --clients <file>` here. Then repeat the refused command. If a transfer is not to continue, run `stackkit backup transfer-abort` here and `stackkit backup transfer-resume` on the source server."}, false),
	New("stackkit_command_failed", "sandbox_runtime_unverified",
		"Host preflight refused to mutate this host. Docker did not report its registered sandbox runtimes.",
		[]string{"Check access to the target Docker daemon and run `stackkit host preflight` before changing any runtime."}, true),
	New("stackkit_command_failed", "namespace_probe_unverified",
		"The namespace probe could not verify the target kernel's container support.",
		[]string{"On the target Linux host, run `stackkit host preflight` with non-interactive sudo or as root; an unprivileged unshare refusal does not prove an incompatible kernel."}, true),
	New("stackkit_command_failed", "runtime-capacity-unsatisfied",
		"The observed host capacity does not satisfy the selected module profiles.",
		[]string{"Inspect the reported deficient resource and its observed and required values. Increase that resource or reduce selected profile demand, then regenerate; do not replace attested inventory with guessed capacity."}, true),
	New("stackkit_command_failed", "host_virtualization_unrecognized",
		"The observed virtualization label is not recognized by this CLI.",
		[]string{"Use the current released CLI and regenerate the measured inventory; systemd's `amazon` (EC2 Nitro) and `google` (Compute Engine) labels are recognized as KVM. Do not substitute an invented inventory fact."}, true),
	New("stackkit_command_failed", "authorization_time_mismatch",
		"A runtime child differs from its sealed invocation authorization instant.",
		[]string{"Use the current released CLI, regenerate and retry the same Apply; retain the node's offsite backup-target binding and do not override authorization time."}, true),
	New("stackkit_command_failed", "workspace_missing",
		"No StackKit specification is available in the selected workspace.",
		[]string{"Select the original workspace with `stackkit -C <workspace>` or rerun the original installer with its saved workspace; initialize only a new installation."}, false),
	New("stackkit_command_failed", "binding_mismatch",
		"The saved generation binding differs from the current host or specification.",
		[]string{"In the original workspace, rerun the original installer or `stackkit generate` before Apply; retain the Owner custody, saved choices and installation journal."}, true),
	New("stackkit_command_failed", "restore_original_release_required",
		"Interrupted restore recovery requires the original admitted release and Owner journal.",
		[]string{"Use `stackkit backup restore recover --help` for original-release recovery with the exact release, archive/index digests and original Plan hash; retain the signed journal and never force activation with substituted evidence."}, false),
	New("stackkit_command_failed", "restore_activation_never_journaled",
		"This restore activation never opened its journal, so it changed nothing and there is nothing to recover. Its operation ID can no longer be used.",
		[]string{"Activate the staged restore again with a new operation ID when it is still wanted."}, false),
	New("stackkit_command_failed", "application_import_open",
		"An import of existing data into the vault is not finished. The vault and the original container may be stopped, and nothing else may change this homelab until it is recovered.",
		[]string{"Recover it with `stackkit app own --from-container <container> --into vault --restore-original`: it puts the vault's former data back, starts it and starts the original container again. Then repeat the refused command."}, false),
	New("stackkit_command_failed", "stored_plan_regenerate_required",
		"The stored ResolvedPlan uses a contract this CLI cannot parse or execute.",
		[]string{"Keep the StackSpec, Inventory and Owner custody unchanged; `stackkit status --json` names both compiler releases. Compatible plan schemas remain readable across releases. For an incompatible schema, retain the original Plan and run `stackkit generate` followed by `stackkit apply` with a supported CLI; do not edit the Plan."}, false),
	New("stackkit_command_failed", "stored_plan_upgrade_required",
		"The stored ResolvedPlan uses an unsupported compiler or plan contract.",
		[]string{"Keep the StackSpec, Inventory and Owner custody unchanged; `stackkit status --json` names both compiler releases. Compatible schemas do not require matching CLI releases. For an unsupported contract, use a CLI that understands the Plan, or `stackkit upgrade --to <release> --owner-approve` to regenerate, apply and verify it. Do not edit the Plan."}, false),
	New("stackkit_command_failed", "stored_plan_invalid",
		"The stored ResolvedPlan is not accepted by this CLI's canonical Plan contract.",
		[]string{"Keep the original Plan, manifest, release and Owner custody unchanged. Inspect the retained generation with `stackkit plan --source-generation --json` through its already installed attested source release; if unavailable, use `stackkit kit prepare-source-generation --help`. Follow the kit's supported upgrade policy; do not edit the Plan, replay the installer or use a newly resolved candidate as execution authority."}, false),
	New("stackkit_command_failed", "stored_plan_other_release",
		"The stored ResolvedPlan was written by another StackKits release. The home is unchanged.",
		[]string{"Use that release's CLI, or upgrade again with `stackkit upgrade --to <release> --owner-approve`. Do not edit the Plan."}, false),
	New("stackkit_command_failed", "upgrade_kit_unsupported",
		"The selected StackKit's CUE policy does not support a fresh standalone upgrade.",
		[]string{"Keep the installed release and its original workspace; export redacted evidence with `stackkit support export --output support-evidence.json`. Fresh upgrade is available only through the Basement and Cloud preview transaction described in docs/runbooks/kit-upgrade.md. An existing interrupted transaction uses `stackkit upgrade --recover <operation-id>` with its original admitted release and journal; reinstall or remove is not an upgrade route."}, false),
	New("stackkit_command_failed", "upgrade_owner_approval_required",
		"The selected StackKit's CUE upgrade policy requires explicit Owner approval for a fresh upgrade.",
		[]string{"Nothing was changed. Review the target with `stackkit upgrade --to <release> --dry-run`, then run the same upgrade with `--owner-approve` in the authorized Owner context; managed servers approve it through Homelab. The approved transaction takes the Kopia snapshot anchor and the executor-state rollback anchor before target Apply."}, false),
	New("stackkit_command_denied", "modern_cloud_backup_not_available",
		"This Cloud server of a Modern Homelab is not backed up yet; the data of its applications is not protected, and the backup of the Home server does not cover it.",
		[]string{"Nothing was changed. Keep a copy of the data of this server's applications elsewhere until Cloud backup is available. The Home server backs up only itself; `stackkit backup status` there shows its backup."}, false),
	New("stackkit_command_denied", "modern_lifecycle_unsupported",
		"On the Home server of a Modern Homelab this command does not run yet; application setup (`stackkit setup`, `stackkit retry-appsetup`), `stackkit backup` and `stackkit verify` do.",
		[]string{"Nothing was changed. Change the Home server through its spec and `stackkit apply`; use `stackkit setup` for Home application setup, `stackkit backup` for its local backup and `stackkit verify` for its state."}, false),
	New("stackkit_command_denied", "modern_restore_activation_unsupported",
		"On a Modern Homelab a staged restore cannot be activated into the live volumes yet; nothing was changed.",
		[]string{"The staged restore stays available for inspection; remove it with `stackkit backup restore abandon <restore-operation-id> --owner-approve`. The local backup and staged restores of the Home server keep running."}, false),
	New("stackkit_command_failed", "remove_incomplete",
		"Some local StackKits resources could not be removed; the workspace recovery state has been retained.",
		[]string{"Inspect the reported local resource and Docker availability; preserve the original workspace, release and backups. Release a blocking resource only within its owner-approved scope, then rerun remove with the same data policy. --force does not bypass incomplete removal or erase recovery custody."}, true),
	New("stackkit_command_denied", ReasonWorkloadManagerTransitionRequired,
		"The workload's containers and volumes belong to another manager; the requested manager was refused before it acted.",
		[]string{"Keep the current manager, data and Owner custody. Removed workload managers are replaced only by restoring the application's own backup into a new StackKits workspace; see docs/runbooks/paas-to-opentofu-restore-cutover.md. Never delete or recreate the workload's containers or volumes to pass this check."}, false),
	New("stackkit_command_denied", ReasonRetiredPlatformPresent,
		"Komodo, Dokploy, Runtipi or the Coolify 4.1 built into the core still manages applications of this homelab, and this StackKits version no longer runs them. Nothing was changed.",
		[]string{"Back up those applications, or remove them, with the StackKits version that installed them. Then restore the backup into a new StackKits workspace: docs/runbooks/paas-to-opentofu-restore-cutover.md. Do not delete their containers, volumes or `.stackkit` directory by hand."}, false),
	New("stackkit_command_denied", ReasonGenerationTargetNotApplied,
		"This homelab's StackSpec selects the `compose` generation target, which this StackKits version no longer applies. Nothing was changed.",
		[]string{"Set `generation.target` to `opentofu` in the StackSpec, then run `stackkit generate` and `stackkit apply`. The containers, volumes and data stay the same. If this refusal comes from an upgrade, make this change with the installed version first, then repeat the upgrade."}, false),
	New("stackkit_command_denied", ReasonSelectedAdapterBackupRestoreUnavailable,
		"The workload's selected runtime adapter has no admitted backup/restore lifecycle, so its data is outside this node's signed backup source.",
		[]string{
			"Keep the existing application data and runtime-manager custody.",
			"Use an explicitly approved transition to an adapter with admitted backup/restore, or wait for that selected adapter's complete data lifecycle.",
			"A Core-only snapshot does not prove backup coverage for this application.",
		}, false),
	New("stackkit_command_failed", "application_restore_scope_unsupported",
		"The workload restores together with its node; only a Coolify-managed workload activates on its own.",
		[]string{"Nothing was activated; keep the staged restore unchanged. Activate the node restore with `stackkit backup restore activate` without `--workload`, which restores the standalone Compose application volumes together."}, false),
	New("stackkit_command_failed", "application_restore_workload_not_staged",
		"The restore staged none of this workload's volumes under its backup coverage, so there is nothing to activate.",
		[]string{"Nothing was activated; the workload's live data stays in place. Check its classes with `stackkit backup status --json`; media classes are an explicit coverage opt-in. Activate only a restore whose snapshot covers the workload."}, false),
	New("stackkit_command_failed", "application_restore_workload_unselected",
		"The current Plan selects no application workload with this reference.",
		[]string{"Nothing was activated; keep the staged restore unchanged. Check the selected workload references with `stackkit status --json`, then retry with one of them."}, false),
	New("stackkit_command_failed", "unknown_failure",
		"The operation failed without a recognized terminal diagnosis.",
		[]string{"Inspect `stackkit logs latest --json` and `stackkit support export --help`; retain the original workspace and report the bounded redacted evidence."}, false),
}

type RecordedFailure struct {
	Failure string   `json:"failure"`
	Reasons []string `json:"reasonCodes"`
}

// RecordedFailures indexes the historical terminal conditions to the same
// contracts; consumers never maintain a separate copy of this mapping.
func RecordedFailures() []RecordedFailure {
	return []RecordedFailure{
		{"ACME duplicate-certificate limit", []string{"acme_rate_limited"}},
		{"Managed origin HTTP 526 / kombify.me certificate wait", []string{"origin_tls_rejected", "origin_certificate_missing"}},
		{"Kopia OOM", []string{"oom_killed"}},
		{"PKI leaf before route", []string{"pki_leaf_unavailable"}},
		{"Unverified Docker sandbox runtime list", []string{"sandbox_runtime_unverified"}},
		{"Unprivileged unshare probe", []string{"namespace_probe_unverified"}},
		{"Nominal RAM / MemTotal admission", []string{"runtime-capacity-unsatisfied"}},
		{"EC2 Nitro virtualization label", []string{"host_virtualization_unrecognized"}},
		{"Offsite backup child/router authorization", []string{"authorization_time_mismatch"}},
		{"Interrupted Cloud workspace rerun", []string{"workspace_missing", "binding_mismatch"}},
		{"Interrupted restore after CLI upgrade", []string{"restore_original_release_required"}},
		{"Restore activation that ended before its journal", []string{"restore_activation_never_journaled"}},
		{"Stored generation rejected by a newer CLI", []string{"stored_plan_invalid", "stored_plan_other_release"}},
		{"Day-2 refused after a managed StackKits runtime convergence", []string{"stored_plan_regenerate_required", "stored_plan_upgrade_required"}},
		{"Fresh standalone upgrade of a kit without upgrade support", []string{"upgrade_kit_unsupported"}},
		{"Interrupted whole-deployment removal", []string{"remove_incomplete"}},
	}
}

// Diagnostic is a closed lookup, never a classification of arbitrary reason
// text. RetryAfter remains supplied by the observed external authority.
func Diagnostic(reason string) (Contract, bool) {
	for _, entry := range allLifecycleDiagnostics() {
		if entry.ReasonCode == reason {
			entry.UserGuidance = append([]string(nil), entry.UserGuidance...)
			return entry, true
		}
	}
	class := applyoutcome.Class(reason)
	guidance := applyoutcome.Remediation(class)
	if len(guidance) < 2 {
		return Contract{}, false
	}
	return New("stackkit_command_failed", reason, guidance[0], guidance[1:], applyoutcome.Retryable(class)), true
}

// Diagnostics is the deterministic projection used by the self-check plan and
// troubleshooting generator. A catalog entry is guidance, not measured health.
func Diagnostics() []Contract {
	result := make([]Contract, 0, len(lifecycleDiagnostics)+len(applyoutcome.Classes()))
	for _, entry := range allLifecycleDiagnostics() {
		entry.UserGuidance = append([]string(nil), entry.UserGuidance...)
		result = append(result, entry)
	}
	for _, class := range applyoutcome.Classes() {
		if entry, ok := Diagnostic(string(class)); ok {
			result = append(result, entry)
		}
	}
	sort.Slice(result, func(i, j int) bool { return result[i].ReasonCode < result[j].ReasonCode })
	return result
}
