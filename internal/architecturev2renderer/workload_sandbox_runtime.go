package architecturev2renderer

import "github.com/kombifyio/stackkits/internal/engine"

// SandboxRuntimeRunsc is the gVisor OCI runtime Docker registers as `runsc`.
// A component that carries it runs with a user-space kernel between the
// agent's shell and the host kernel; the daemon default (runc) shares the
// host kernel with every container.
const SandboxRuntimeRunsc = "runsc"

// validateSandboxRuntime accepts a component's sandbox runtime only when it is
// admitted by the single-source engine trait table, and refuses a governed
// component without it.
func validateSandboxRuntime(moduleRef string, component selectedPaaSRuntimeComponent, path string) error {
	required := engine.RequiredSandboxRuntime(moduleRef, component.ID)
	switch {
	case component.SandboxRuntime == "" && required == "":
		return nil
	case required == "":
		return fail(ErrInvalidPlan, path+".sandboxRuntime", "the sandbox runtime is admitted only for the governed agent-executing component")
	case component.SandboxRuntime != required:
		return fail(ErrInvalidPlan, path+".sandboxRuntime", "%s runs only under the %s runtime; it never shares the host kernel with the agent's shell", component.ID, required)
	}
	return nil
}
