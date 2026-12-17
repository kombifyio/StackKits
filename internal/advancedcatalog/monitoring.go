package advancedcatalog

// OperationMonitoringReconcile converges the node's Uptime Kuma to the signed
// own-application custody.
const OperationMonitoringReconcile = "monitoring.reconcile"

// monitoringReconcileEntry registers every stacked own application whose owner
// chose the monitoring integration with the Uptime Kuma running on the node,
// and removes the monitor of every other one. It takes no input: applications,
// their choice, their URLs and the Kuma endpoint are derived on the node, and
// only monitors StackKits created are changed.
func monitoringReconcileEntry() Operation {
	return Operation{
		Operation: OperationMonitoringReconcile, Status: StatusAvailable, SinceRelease: SincePending,
		Summary: "Converge the node's Uptime Kuma to the stacked own applications that chose the monitoring integration: add or update one HTTP monitor each (TLS verification stays on unless the route's issuer is the node's own certificate authority) and remove every other monitor StackKits created, including the last one. Without a running Kuma, or with a Kuma that has its own login enabled, nothing changes and each application reports not registered with the reason.",
		Command: "stackkit monitoring reconcile", Argv: []string{"monitoring", "reconcile", "--json"}, OptionalArgs: []OptionalArgs{},
		Mutates: true, Requires: Requirements{}, Inputs: []Input{},
		Results: []Outcome{{Status: "success", ContractRef: ref(CommandResultSchemaVersion, CommandResultSchema), Description: "data is stackkit.monitoring-reconcile/v1: monitoring (uptime-kuma or none), status (reconciled, monitoring_not_active, monitoring_auth_required, monitoring_unreachable, monitoring_ambiguous, monitoring_failed), applications [{name, registered, reasonCode}], added, updated, removed."}},
		Events:  []EventPhase{}, Modes: Modes{Standard: AdmissionAllowed, Advanced: AdmissionAllowed},
	}
}
