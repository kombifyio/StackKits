package advancedcatalog

// Observe is a read of an existing owner-signed record, not another grant.
// The correlation value is the digest of the bytes the node verified.
func applicationReleaseObservationEntry() Operation {
	return Operation{
		Operation: "application-release.observe", Status: StatusAvailable, SinceRelease: SincePending,
		Summary:      "Check the running image and health after losing a managed update reply. Only target_running and prior_running name a verified image. An unresolved observation leaves recovery on hold.",
		Command:      "stackkit use-cases observe-release",
		Argv:         []string{"use-cases", "observe-release", "{useCase}", "--capability-sha256", "{capabilitySha256}", "--json"},
		OptionalArgs: []OptionalArgs{}, Mutates: false, Inputs: []Input{},
		Results: []Outcome{
			{Status: "success", ContractRef: ref("stackkit.application-release-observation/v1", "cmd/stackkit/commands/use_cases_observe_release.go"), Description: "Read completed. Check observation for target_running, prior_running or unresolved before interpreting the result. A read never settles a claim."},
		},
		Events: []EventPhase{},
		Modes:  Modes{Standard: AdmissionDenied, Advanced: AdmissionAllowed},
	}
}
