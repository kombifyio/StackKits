package advancedcatalog

// Contract of the household setup of one application.
const (
	SetupTailoringSchemaVersion = "stackkit.setup-tailoring/v1"
	SetupTailoringSchema        = "schemas/stackkit-setup-tailoring-v1.schema.json"

	OperationApplicationTailor        = "application.tailor"
	OperationApplicationTailorPreview = "application.tailor.preview"
)

// applicationTailoringEntries set one applied application up for its household
// from the facts the applied plan holds. They take the workload alone: there is
// nothing to hand over, and the owner account of the application stays in the
// custody of the node.
func applicationTailoringEntries() []Operation {
	entry := func(operation, summary, flag, success string, mutates bool) Operation {
		return Operation{
			Operation: operation, Status: StatusAvailable, SinceRelease: SincePending, Summary: summary,
			Command: "stackkit setup tailor", Argv: []string{"setup", "tailor", "{workloadRef}", flag, "--json"}, OptionalArgs: []OptionalArgs{},
			Mutates: mutates, Requires: Requirements{OwnerApproval: mutates}, Inputs: []Input{},
			Results: []Outcome{
				{Status: "success", ContractRef: ref(SetupTailoringSchemaVersion, SetupTailoringSchema), Description: success},
				{Status: "failed", ContractRef: ref(ActionableErrorSchemaVersion, ActionableErrorSchema), Description: "reasonCode is tailoring_unavailable (nothing to set in this application), tailoring_level_required (it is not applied at the level tailored), tailoring_busy (a backup or another change runs on the server), tailoring_incomplete (the application did not answer or did not take every setting; repeating is safe), or names a condition of the local authority."},
			},
			Events: []EventPhase{}, Modes: Modes{Standard: AdmissionAllowed, Advanced: AdmissionAllowed},
		}
	}
	run := entry(OperationApplicationTailor,
		"Set one application up for its household from facts the applied plan already holds: the homelab's name, its language and country, and the folders that exist. Only a setting that still has the application's own default, or the value set here before, changes; what a person changed stays. Owner approval also covers an application a person had arranged before StackKits first looked, which an Apply leaves alone.",
		"--owner-approve", "Every setting by id and readable name with what became of it, never a value.", true)
	run.Modes = Modes{Standard: AdmissionOwnerApproval, Advanced: AdmissionOwnerApproval}
	return []Operation{run, entry(OperationApplicationTailorPreview,
		"Read one application and name the settings application.tailor would change, the ones that already fit and the ones a person decided. Nothing is written, neither in the application nor on the node. It works at every setup level.",
		"--dry-run", "dryRun is true; a setting that would change has the state planned. Names and states only, never a value.", false)}
}
