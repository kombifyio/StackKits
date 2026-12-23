package advancedcatalog

import (
	"slices"

	"github.com/kombifyio/stackkits/internal/advancedcapability"
)

// A Modern Homelab moves an application between Home and its joined Cloud
// server. The Cloud server holds no Advanced trust and takes no capability:
// Home's signed member admission, member certificate and removal grants are its
// only authority. These entries are the steps that differ because of it; the
// member runs every other step exactly like the shared entry.
func applicationRelocationMemberOperations() []Operation {
	prepare := applicationTransferReceiveEntry()
	prepare.Command = "stackkit backup transfer-prepare"
	prepare.Argv = slices.Clone(prepare.Argv)
	prepare.Argv[1] = "transfer-prepare"
	prepare.Results = []Outcome{
		{Status: "success", ContractRef: ref("stackkit.application-transfer-preparation/v1", "cmd/stackkit/commands/backup_transfer_prepare.go"), Description: "Raw preparation receipt signed with the member key (no command-result envelope)."},
	}

	retire := onCloudMember(applicationRelocationRetireEntry(), "application-relocation.member-retire-runtime",
		"On the Cloud server an application leaves for Home: after Home's activated outcome is verified against the pinned Home key, remove only this server's runtime under one Home grant per application, adopt the authored placement and install Home's admission of it. Data stays. Afterwards Home certifies the member key for the new plan (fleet certify-member-key, fleet import-member-key) and this server applies.")
	retire.Argv = append(retire.Argv, "--member-admission", "{memberAdmissionFile}", "--home-authorization", "{memberRemovalGrantFile}")
	retire.OptionalArgs = []OptionalArgs{{Argv: []string{"--home-authorization", "{memberRemovalGrantFile}"}, Description: "Grant of one further leaving application; repeat, one per application."}}
	retire.Inputs = append(retire.Inputs, memberAdmissionInput, Input{
		Placeholder: "memberRemovalGrantFile",
		ContractRef: ref("stackkit.member-workload-removal/v1", "internal/fleetmember/workload_removal.go"),
		Description: "Home's grant from fleet authorize-member-removal for one leaving application; valid for 15 minutes.",
	})

	abort := onCloudMember(applicationRelocationAbortEntry(), "application-relocation.member-abort",
		"On the Cloud server that was to receive an application: hold the received runtime stopped, sign the stopped outcome with the member key and return to the StackSpec and plan of Home's admission of the prior placement. It also unwinds an admission that never received anything. Home resumes with transfer-resume, then certifies the member key again.")
	abort.Argv = append(abort.Argv, "--member-admission", "{memberAdmissionFile}")
	abort.Inputs = append(abort.Inputs, memberAdmissionInput)

	return []Operation{
		applicationRelocationAdmitMemberEntry(),
		applicationRelocationCertifyMemberEntry(),
		onCloudMember(applicationRelocationAdmitEntry(), "application-relocation.member-admit",
			"On the Cloud server that receives an application from Home, after fleet update-plan and fleet import-member-key installed Home's admission of the candidate: prove the candidate is exactly that relocation of the StackSpec Home admitted before, generate the admitted plan and issue the destination admission signed with the member key."),
		onCloudMember(prepare, "application-relocation.member-prepare",
			"On the receiving Cloud server, authenticate and stage the archive Home signed before the first Apply. Only an application without credentials of its own moves to the Cloud server, so nothing is adopted."),
		onCloudMember(applicationTransferReceiveEntry(), "application-relocation.member-import",
			"On the receiving Cloud server, import the archive Home signed into the applied application and sign the activated outcome with the member key only after the data readback."),
		retire, abort,
	}
}

var memberAdmissionInput = Input{
	Placeholder: "memberAdmissionFile",
	ContractRef: ref("stackkit.member-admission/v1", "internal/fleetmember/admission.go"),
	Description: "Home's signed admission from fleet admit-member for exactly the StackSpec this step ends in, signed after the admission the member holds.",
}

// onCloudMember is entry as the Cloud member runs it: without a capability.
func onCloudMember(entry Operation, operation, summary string) Operation {
	entry.Operation, entry.Summary = operation, summary
	entry.Argv = slices.Clone(entry.Argv)
	if index := slices.Index(entry.Argv, "--capability"); index >= 0 {
		entry.Argv = slices.Delete(entry.Argv, index, index+2)
	}
	entry.Requires.Capability, entry.Requires.CapabilityOperation, entry.Requires.TrustImported = false, "", false
	entry.Inputs = slices.DeleteFunc(slices.Clone(entry.Inputs), func(input Input) bool { return input.Placeholder == capabilityInput.Placeholder })
	entry.Results = slices.DeleteFunc(slices.Clone(entry.Results), func(outcome Outcome) bool { return outcome.Status == denialOutcome.Status })
	// The member's Inventory is the one Home admitted.
	entry.OptionalArgs = slices.DeleteFunc(slices.Clone(entry.OptionalArgs), func(optional OptionalArgs) bool { return slices.Contains(optional.Argv, "--inventory") })
	entry.Modes = Modes{Standard: AdmissionAllowed, Advanced: AdmissionAllowed}
	return entry
}

func applicationRelocationAdmitMemberEntry() Operation {
	return Operation{
		Operation: "application-relocation.admit-member", Status: StatusAvailable, SinceRelease: SincePending,
		Summary: "On Home, sign the admission of the joined Cloud server under a relocation candidate that moves applications onto it, while Home still runs the current StackSpec. The Cloud server takes it with fleet update-plan. The capability is an application-transfer.receive grant with step admit that names the candidate and Home's own Owner as the source.",
		Command: "stackkit fleet admit-member",
		Argv:    []string{"fleet", "admit-member", "--node", "{nodeRef}", "--candidate-spec", "{candidateSpecFile}", "--capability", "{capabilityFile}"},
		OptionalArgs: []OptionalArgs{
			{Argv: []string{"--inventory", "{inventoryFile}"}, Description: "Only when the application is published: the Inventory whose inter-site link binding was issued for the candidate."},
		},
		Mutates: true,
		Requires: Requirements{
			Capability: true, CapabilityOperation: advancedcapability.OperationApplicationTransferReceive,
			TrustImported: true, CandidateSpec: true,
		},
		Inputs: []Input{capabilityInput, candidateInput},
		Results: []Outcome{
			{Status: "success", ContractRef: ref("stackkit.fleet-member-admission-result/v1", "cmd/stackkit/commands/fleet_member.go"), Description: "Command-result data with the admission path to relay and the plan hash both servers end in."},
			denialOutcome,
		},
		Events: []EventPhase{},
		Modes:  Modes{Standard: AdmissionAllowed, Advanced: AdmissionCapability},
	}
}

func applicationRelocationCertifyMemberEntry() Operation {
	return Operation{
		Operation: "application-relocation.certify-member", Status: StatusAvailable, SinceRelease: SincePending,
		Summary:      "On Home, certify the Cloud server's pinned key for the plan of the relocation candidate Home admitted it under, while Home still runs the current StackSpec. The Cloud server takes the certificate with fleet import-member-key.",
		Command:      "stackkit fleet certify-member-key",
		Argv:         []string{"fleet", "certify-member-key", "{memberKeyRequestFile}", "--candidate-spec", "{candidateSpecFile}"},
		OptionalArgs: []OptionalArgs{},
		Mutates:      true,
		Requires:     Requirements{CandidateSpec: true},
		Inputs: []Input{candidateInput, {
			Placeholder: "memberKeyRequestFile",
			ContractRef: ref("stackkit.member-evidence-key-request/v1", "internal/fleetmember/evidence_key.go"),
			Description: "Request the Cloud server wrote when it took the admission.",
		}},
		Results: []Outcome{
			{Status: "success", ContractRef: ref("stackkit.fleet-member-key-certify-result/v1", "cmd/stackkit/commands/fleet_member.go"), Description: "Command-result data with the certificate path to relay."},
		},
		Events: []EventPhase{},
		Modes:  Modes{Standard: AdmissionAllowed, Advanced: AdmissionAllowed},
	}
}
