package advancedcatalog

import "github.com/kombifyio/stackkits/internal/advancedcapability"

// The automatic catalog ID selects a distinct CLI admission path. Both paths
// verify the same signed operation and return the same update result.
const OperationApplicationReleaseAutomatic = "application-release.update.automatic"

func applicationReleaseUpdateEntry(operation string) Operation {
	approval := []string{"--owner-approve"}
	modes := Modes{Standard: AdmissionAllowed, Advanced: AdmissionCapability}
	policy := "--accept-untested is required when the capability names an untested release."
	automatic := operation == OperationApplicationReleaseAutomatic
	if automatic {
		approval = []string{"--automatic", "--accept-untested"}
		modes = capabilityModes
		policy = "Automatic dispatch carries the choice the Owner made in Homelab: a stable release in the installed track, named by its exact digest under the untested release kind, with a signed deadline and expected installed platform manifest digest. It cannot authorize a checkpoint resume, test fault or manual action."
	}
	return Operation{
		Operation: operation, Status: StatusAvailable, SinceRelease: SincePending,
		Summary: "Move the one application a catalog use case selects to a newer release of its entry image: stop it, retain and read back its data, record the release override in the desired intent, then generate, apply and live verify, rolling back to the prior release and data on failure. " +
			"The result (stackkit.application-update-result/v1) names update_outcome, reason_code and the prior and target release and StackSpec hash. " + policy,
		Command: "stackkit use-cases upgrade",
		Argv: append(append([]string{"use-cases", "upgrade", "{useCase}", "--to", "{releaseTag}", "--digest", "{imageDigest}",
			"--capability", "{capabilityFile}", "--apply"}, approval...), "--json"),
		OptionalArgs: []OptionalArgs{},
		Mutates:      true,
		Requires: Requirements{
			Capability: true, CapabilityOperation: advancedcapability.OperationApplicationReleaseUpdate,
			TrustImported: true, OwnerApproval: !automatic,
		},
		Inputs: []Input{capabilityInput},
		Results: []Outcome{
			{Status: "success", ContractRef: ref("stackkit.application-update-result/v1", "cmd/stackkit/commands/use_cases_upgrade_apply.go"), Description: "Command-result data: update_outcome updated, the operation ID, prior and target release and the target StackSpec hash now in effect."},
			{Status: "failed", ContractRef: ref("stackkit.application-update-result/v1", "cmd/stackkit/commands/use_cases_upgrade_apply.go"), Description: "update_outcome refused (nothing stopped; reason_code names the refusal, an advanced_capability_* code when the capability does not admit the change), rolled_back or rollback_failed."},
		},
		Events: []EventPhase{},
		Modes:  modes,
	}
}

// OperationApplicationReleaseDatabaseMove moves one companion database or cache
// of an application. It takes the signed application-release.update operation
// whose scope names the component; no automatic path admits it.
const OperationApplicationReleaseDatabaseMove = "application-release.database-move"

func applicationReleaseDatabaseMoveEntry() Operation {
	result := ref("stackkit.application-update-result/v1", "cmd/stackkit/commands/use_cases_upgrade_apply.go")
	return Operation{
		Operation: OperationApplicationReleaseDatabaseMove, Status: StatusAvailable, SinceRelease: SincePending,
		Summary: "Move one companion database or cache of the application a catalog use case selects to a newer version of the same official image (PostgreSQL, MariaDB, Valkey, Redis): stop the application, retain and read back its data, export a new PostgreSQL major or MariaDB series read-only from the old version, import it into a new volume, compare every database and table, then generate, apply and live verify. " +
			"A failure returns the application to the old version and its untouched data. The retained data stays until application-release.finalize or application-release.rollback. " +
			"The result (stackkit.application-update-result/v1) names update_outcome, reason_code, component_ref, database_product and, after an import, database_verification. " +
			"The capability's applicationRelease scope names componentRef and the release kind untested. Never automatic: --automatic is refused with --component.",
		Command: "stackkit use-cases upgrade",
		Argv: []string{"use-cases", "upgrade", "{useCase}", "--component", "{componentRef}", "--to", "{releaseTag}", "--digest", "{imageDigest}",
			"--capability", "{capabilityFile}", "--apply", "--owner-approve", "--json"},
		OptionalArgs: []OptionalArgs{},
		Mutates:      true,
		Requires: Requirements{
			Capability: true, CapabilityOperation: advancedcapability.OperationApplicationReleaseUpdate,
			TrustImported: true, OwnerApproval: true,
		},
		Inputs: []Input{capabilityInput},
		Results: []Outcome{
			{Status: "success", ContractRef: result, Description: "Command-result data: update_outcome updated, the operation ID, component_ref, database_product, the prior and target version of the component and the target StackSpec hash now in effect."},
			{Status: "failed", ContractRef: result, Description: "update_outcome refused (nothing stopped; reason_code names the refusal, an advanced_capability_* code when the capability does not admit the move), rolled_back (reason_code database_export_failed, database_import_failed or database_verify_mismatch when the guided move itself failed) or rollback_failed."},
		},
		Events: []EventPhase{},
		Modes:  Modes{Standard: AdmissionAllowed, Advanced: AdmissionCapability},
	}
}

// Catalog operations that close one application release operation. Both act
// only inside the owner-signed record the update left: a rollback returns the
// application to the release and data of its checkpoint, a finalize removes
// the retained copy once the person accepts the result. Like
// application.stack.restore-original and release-original they take the
// Owner's approval and no capability: they admit no new release, and
// {useCase} refuses a record of another use case before anything changes.
const (
	OperationApplicationReleaseRollback = "application-release.rollback"
	OperationApplicationReleaseFinalize = "application-release.finalize"
)

func applicationReleaseCloseEntries() []Operation {
	update := ref("stackkit.application-update-result/v1", "cmd/stackkit/commands/use_cases_upgrade_apply.go")
	release := ref("stackkit.application-release-result/v1", "cmd/stackkit/commands/use_cases_upgrade_rollback.go")
	return []Operation{
		{
			Operation: OperationApplicationReleaseFinalize, Status: StatusAvailable, SinceRelease: SincePending,
			Summary: "Accept one application update: remove the data its checkpoint retained, only once the target release (after a rollback: the prior release) is applied. " +
				"The record turns finalized and the application takes its next update; a repeated finalize of a finalized record changes nothing. A new update of the same application accepts an applied update by itself.",
			Command:      "stackkit use-cases upgrade --finalize",
			Argv:         []string{"use-cases", "upgrade", "{useCase}", "--finalize", "{releaseOperationId}", "--owner-approve", "--json"},
			OptionalArgs: []OptionalArgs{},
			Mutates:      true,
			Requires:     Requirements{OwnerApproval: true},
			Inputs:       []Input{},
			Results: []Outcome{
				{Status: "success", ContractRef: release, Description: "Command-result data: the release operation with state finalized and the removed retained volumes."},
				{Status: "failed", ContractRef: ref(CommandResultSchemaVersion, CommandResultSchema), Description: "The record stays open: it belongs to another use case, its release is not applied, it is not a completed checkpoint or rollback, or a retained volume could not be removed (some may already be gone; repeat the finalize, a rollback then refuses before it changes live data)."},
			},
			Events: []EventPhase{},
			Modes:  Modes{Standard: AdmissionAllowed, Advanced: AdmissionAllowed},
		},
		{
			Operation: OperationApplicationReleaseRollback, Status: StatusAvailable, SinceRelease: SincePending,
			Summary: "Return one updated application to the release and data of its checkpoint and run that to its end: stop it, verify and restore the retained copy, select the prior release, generate, apply and live verify it, then finalize the rollback. " +
				"Data written since the checkpoint is discarded. A rollback whose data is already restored only converges and finalizes; an incomplete checkpoint is released.",
			Command:      "stackkit use-cases upgrade --rollback",
			Argv:         []string{"use-cases", "upgrade", "{useCase}", "--rollback", "{releaseOperationId}", "--apply", "--owner-approve", "--json"},
			OptionalArgs: []OptionalArgs{},
			Mutates:      true,
			Requires:     Requirements{OwnerApproval: true},
			Inputs:       []Input{},
			Results: []Outcome{
				{Status: "success", ContractRef: update, Description: "Command-result data: update_outcome rolled_back, reason_code rollback_requested, the prior release now running and the finalized operation."},
				{Status: "failed", ContractRef: update, Description: "update_outcome refused (nothing changed: another use case, or nothing to roll back) or rollback_failed (repeat the rollback)."},
			},
			Events: []EventPhase{},
			Modes:  Modes{Standard: AdmissionAllowed, Advanced: AdmissionAllowed},
		},
	}
}
