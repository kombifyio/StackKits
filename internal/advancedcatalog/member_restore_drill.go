package advancedcatalog

import "github.com/kombifyio/stackkits/internal/advancedcapability"

// The restore drill of the Cloud server of a Modern Homelab takes two steps,
// because that server holds no Advanced trust: Home verifies the capability and
// signs one approval, the Cloud server runs exactly the approved drill.
func memberRestoreDrillOperations() []Operation {
	return []Operation{
		{
			Operation: "restore-drill.authorize-member", Status: StatusAvailable, SinceRelease: SincePending,
			Summary: "On Home, verify the restore.drill capability and sign the approval of one drill of one backup on the joined Cloud server. {anchorId} comes from the backup status of the Cloud server; {operationId} is the drill ID it uses. Home needs the person's confirmation of that server. The approval is public and valid for 15 minutes at most.",
			Command: "stackkit fleet authorize-member-restore-drill",
			Argv: []string{"fleet", "authorize-member-restore-drill", "--node", "{nodeRef}", "--capability", "{capabilityFile}",
				"--anchor", "{anchorId}", "--operation-id", "{operationId}", "--owner-approve"},
			OptionalArgs: []OptionalArgs{},
			Mutates:      true,
			Requires: Requirements{
				Capability: true, CapabilityOperation: advancedcapability.OperationRestoreDrill, TrustImported: true, OwnerApproval: true,
			},
			Inputs: []Input{capabilityInput},
			Results: []Outcome{
				{Status: "success", ContractRef: ref("stackkit.fleet-member-restore-drill-grant-result/v1", "cmd/stackkit/commands/fleet_member_restore_drill.go"), Description: "Command-result data with the approval path to relay."},
				denialOutcome,
			},
			Events: []EventPhase{},
			Modes:  capabilityModes,
		},
		{
			Operation: "restore-drill.member", Status: StatusAvailable, SinceRelease: SincePending,
			Summary: "On the joined Cloud server, drill one of its own backups with the approval Home signed for exactly this server, plan, backup and drill ID. Otherwise the drill is the one of restore.drill and reports the same document.",
			Command: "stackkit advanced restore-drill run",
			Argv: []string{"advanced", "restore-drill", "run", "--home-authorization", "{memberRestoreDrillFile}",
				"--anchor", "{anchorId}", "--operation-id", "{operationId}", "--owner-approve", "--json"},
			OptionalArgs: []OptionalArgs{},
			Mutates:      true,
			Requires:     Requirements{OwnerApproval: true},
			Inputs: []Input{{
				Placeholder: "memberRestoreDrillFile",
				ContractRef: ref("stackkit.member-restore-drill/v1", "internal/fleetmember/restore_drill.go"),
				Description: "Home's approval from fleet authorize-member-restore-drill; valid for 15 minutes at most.",
			}},
			Results: []Outcome{
				{Status: "success", ContractRef: ref(RestoreDrillReportSchemaVersion, RestoreDrillReportSchema)},
				{Status: "failed", ContractRef: ref(RestoreDrillReportSchemaVersion, RestoreDrillReportSchema)},
				denialOutcome,
			},
			Events: []EventPhase{{
				Phase: "advanced.restore-drill.", Match: "prefix",
				Statuses: []string{"started", "succeeded", "failed", "skipped"},
			}},
			Modes: Modes{Standard: AdmissionAllowed, Advanced: AdmissionAllowed},
		},
	}
}
