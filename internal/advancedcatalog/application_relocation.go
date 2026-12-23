package advancedcatalog

import "github.com/kombifyio/stackkits/internal/advancedcapability"

// applicationRelocationCandidateEntry authors one placement change inside the
// caller's StackSpec. It writes a new candidate file and does not apply it.
func applicationRelocationCandidateEntry() Operation {
	return Operation{
		Operation: "application-relocation.candidate", Status: StatusAvailable, SinceRelease: SincePending,
		Summary: "Author a candidate that moves one selected application, or one use case, onto another node of the same StackSpec and takes its data placement with it. The application stays in the shared intent. This does not apply the candidate or touch another node.",
		Command: "stackkit backup relocate-candidate",
		Argv:    []string{"backup", "relocate-candidate", "--node", "{nodeRef}", "--output", "{candidateSpecFile}"},
		OptionalArgs: []OptionalArgs{
			{Argv: []string{"--use-case", "{useCase}"}, Description: "Every currently selected member of this catalog use case, moved as one unit."},
			{Argv: []string{"--workload", "{workloadRef}"}, Description: "One selected application; repeat for a partial selection that does not split a shared node network."},
		},
		Mutates:  false,
		Requires: Requirements{},
		Inputs:   []Input{},
		Results: []Outcome{
			{Status: "success", ContractRef: ref("stackkit.application-relocation-candidate/v1", "cmd/stackkit/commands/backup_relocate.go"), Description: "Command-result data naming the candidate path, its spec hash, the destination node and the workloads whose placement changed. The active StackSpec is untouched."},
		},
		Events: []EventPhase{},
		Modes:  Modes{Standard: AdmissionAllowed, Advanced: AdmissionAllowed},
	}
}

// applicationRelocationAdmitEntry admits that candidate on the destination
// node and issues the same receiving admission native transfer uses. Export,
// transport, prepare and import then run unchanged on the node they belong to.
func applicationRelocationAdmitEntry() Operation {
	return Operation{
		Operation: "application-relocation.admit", Status: StatusAvailable, SinceRelease: SincePending,
		Summary: "On the destination node, persist and generate a relocation candidate that rewrites placement inside this StackSpec, then issue the destination admission. The encrypted archive, Owner-signed receipts and destination readback are the existing transfer-export, transport, transfer-prepare and transfer-import steps. This command does not add or delete an application. When Home receives from its joined Cloud server, --source-owner is that server's member reference and the capability names Home's own Owner as the source.",
		Command: "stackkit backup relocate-target",
		Argv: []string{"backup", "relocate-target", "--candidate-spec", "{candidateSpecFile}", "--expected-spec-hash", "{specHash}",
			"--source-owner", "{sourceOwnerRef}", "--portable-configuration-digest", "{portableConfigurationDigest}", "--capability", "{capabilityFile}"},
		OptionalArgs: []OptionalArgs{
			{Argv: []string{"--expected-plan-hash", "{planHash}"}, Description: "Exact plan hash the destination must generate; omit to accept the plan this admission generates."},
			{Argv: []string{"--inventory", "{inventoryFile}"}, Description: "Only when Home receives a published application from its joined Cloud server: the Inventory whose inter-site link binding was issued for the candidate."},
		},
		Mutates: true,
		Requires: Requirements{
			Capability: true, CapabilityOperation: advancedcapability.OperationApplicationTransferReceive,
			TrustImported: true, CandidateSpec: true,
		},
		Inputs: []Input{capabilityInput, candidateInput},
		Results: []Outcome{
			{Status: "success", ContractRef: ref("stackkit.application-transfer-destination/v1", "internal/backuplifecycle/application_transfer.go"), Description: "Signed destination admission. There is no command-result envelope."},
			denialOutcome,
		},
		Events: []EventPhase{},
		Modes:  Modes{Standard: AdmissionAllowed, Advanced: AdmissionCapability},
	}
}

// applicationRelocationRetireEntry removes only the source node's runtime
// after the destination has activated, then adopts the candidate. The
// application remains in the shared StackSpec.
func applicationRelocationRetireEntry() Operation {
	return Operation{
		Operation: "application-relocation.retire-runtime", Status: StatusAvailable, SinceRelease: SincePending,
		Summary: "On the source node, after the destination's activated outcome is verified, remove only this node's runtime for the relocated applications and adopt the authored placement. Data stays. The application is not deleted from the shared StackSpec. The source stays stopped until this verified adoption.",
		Command: "stackkit backup relocate-finish",
		Argv: []string{"backup", "relocate-finish", "--source-receipt", "{sourceReceiptFile}", "--target-outcome", "{targetOutcomeFile}",
			"--target-fingerprint", "{targetFingerprint}", "--candidate-spec", "{candidateSpecFile}", "--capability", "{capabilityFile}", "--owner-approve"},
		OptionalArgs: []OptionalArgs{},
		Mutates:      true,
		Requires: Requirements{
			Capability: true, CapabilityOperation: advancedcapability.OperationApplicationTransferRetire,
			TrustImported: true, OwnerApproval: true, CandidateSpec: true,
		},
		Inputs: []Input{capabilityInput, candidateInput, {
			Placeholder: "sourceReceiptFile",
			ContractRef: ref("stackkit.application-transfer-export-receipt/v1", "internal/backuplifecycle/application_transfer_receipt.go"),
			Description: "Source Owner-signed export receipt.",
		}, {
			Placeholder: "targetOutcomeFile",
			ContractRef: ref("stackkit.application-transfer-outcome/v1", "internal/backuplifecycle/application_transfer_receipt.go"),
			Description: "Destination Owner-signed activated outcome.",
		}},
		Results: []Outcome{
			{Status: "success", ContractRef: ref("stackkit.application-relocation-source-finish/v1", "cmd/stackkit/commands/backup_relocate.go"), Description: "Raw result with sourceState relocated-runtime-retired and intentRetained true. There is no command-result envelope."},
			denialOutcome,
		},
		Events: []EventPhase{},
		Modes:  Modes{Standard: AdmissionAllowed, Advanced: AdmissionCapability},
	}
}

// applicationRelocationAbortEntry restores the placement recorded at admission.
// It does not delete the application. The destination runtime stays stopped
// so the source can resume.
func applicationRelocationAbortEntry() Operation {
	return Operation{
		Operation: "application-relocation.abort", Status: StatusAvailable, SinceRelease: SincePending,
		Summary: "On the destination node, restore the placement recorded when the relocation was admitted and sign the stopped outcome. The destination runtime stays stopped and held, with its data, so the source can resume with transfer-resume. The application stays in the shared StackSpec. transfer-abort is refused for this admission because that command deletes receiving intent.",
		Command: "stackkit backup relocate-abort",
		Argv: []string{"backup", "relocate-abort", "--source-receipt", "{sourceReceiptFile}", "--source-owner", "{sourceOwnerRef}",
			"--source-fingerprint", "{sourceFingerprint}", "--transfer-id", "{transferId}", "--archive-sha256", "{archiveSha256}",
			"--expected-plan-hash", "{planHash}", "--capability", "{capabilityFile}", "--owner-approve"},
		OptionalArgs: []OptionalArgs{},
		Mutates:      true,
		Requires: Requirements{
			Capability: true, CapabilityOperation: advancedcapability.OperationApplicationTransferRetire,
			TrustImported: true, OwnerApproval: true,
		},
		Inputs: []Input{capabilityInput, {
			Placeholder: "sourceReceiptFile",
			ContractRef: ref("stackkit.application-transfer-export-receipt/v1", "internal/backuplifecycle/application_transfer_receipt.go"),
			Description: "Source Owner-signed export receipt.",
		}},
		Results: []Outcome{
			{Status: "success", ContractRef: ref("stackkit.application-transfer-outcome/v1", "internal/backuplifecycle/application_transfer_receipt.go"), Description: "Signed stopped outcome. The prior placement is restored."},
			denialOutcome,
		},
		Events: []EventPhase{},
		Modes:  Modes{Standard: AdmissionAllowed, Advanced: AdmissionCapability},
	}
}
