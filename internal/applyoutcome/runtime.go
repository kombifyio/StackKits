package applyoutcome

// IsCoreRuntime is the shared boundary for execution and reporting. Core
// modules can have a workload reference of their own. Its presence does not
// make them independent apps. An unscoped target is critical by default.
func IsCoreRuntime(moduleRef, workloadRef string) bool {
	switch moduleRef {
	case "stackkits-cloud-core-standalone-runtime",
		"stackkits-cloud-core-joined-runtime",
		"stackkits-basement-core-lite-runtime":
		return true
	}
	return workloadRef == "" || workloadRef == "cloud-core" || workloadRef == "basement-core"
}
