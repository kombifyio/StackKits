package advancedcatalog

func applicationUpdateInspectionEntry() Operation {
	return Operation{
		Operation: "application-release.inspect", Status: StatusAvailable, SinceRelease: SincePending,
		Summary:      "Measure a managed application's current image and owner intent before an update. A held observation supplies no installation facts. This read never grants permission to update.",
		Command:      "stackkit use-cases inspect-update",
		Argv:         []string{"use-cases", "inspect-update", "{useCase}", "--json"},
		OptionalArgs: []OptionalArgs{}, Mutates: false, Inputs: []Input{},
		Requires: Requirements{TrustImported: true},
		Results: []Outcome{
			{Status: "success", ContractRef: ref("stackkit.application-update-inspection/v1", "cmd/stackkit/commands/use_cases_inspect_update.go"), Description: "Read completed. Only measured identifies a healthy installation. Treat held or missing evidence as unavailable."},
		},
		Events: []EventPhase{},
		Modes:  Modes{Standard: AdmissionDenied, Advanced: AdmissionAllowed},
	}
}
