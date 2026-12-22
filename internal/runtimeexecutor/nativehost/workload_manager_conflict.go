package nativehost

import (
	"fmt"

	"github.com/kombifyio/stackkits/internal/actionableerror"
)

// WorkloadManagerConflictError refuses a manager that does not hold the
// project's custody: it would act on containers and volumes it does not own.
type WorkloadManagerConflictError struct {
	Project          string
	CurrentManager   string
	RequestedManager string
}

func (e *WorkloadManagerConflictError) Error() string {
	return fmt.Sprintf("workload project %q has manager %q; %q cannot take it over in Apply", e.Project, e.CurrentManager, e.RequestedManager)
}

// ActionableError names the refusal; the new manager has not acted.
func (e *WorkloadManagerConflictError) ActionableError() actionableerror.Contract {
	contract, _ := actionableerror.Diagnostic(actionableerror.ReasonWorkloadManagerTransitionRequired)
	return contract
}
