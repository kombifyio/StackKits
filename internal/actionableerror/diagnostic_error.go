package actionableerror

import "errors"

type diagnosticError struct {
	detail Contract
	cause  error
}

func (e *diagnosticError) Error() string             { return e.detail.Message }
func (e *diagnosticError) Unwrap() error             { return e.cause }
func (e *diagnosticError) ActionableError() Contract { return e.detail }
func (e *diagnosticError) ActionableStatus() string  { return "failed" }

// WithDiagnostic attaches a known condition at its construction boundary. The
// original error remains available for evidence and errors.Is/As; public text
// contains only the authority-owned cause.
func WithDiagnostic(reason string, cause error) error {
	if cause == nil {
		return nil
	}
	detail, ok := Diagnostic(reason)
	if !ok {
		return cause
	}
	return &diagnosticError{detail: detail, cause: cause}
}

// WithObservedDiagnostic adds what the caller observed to a known condition:
// one more sentence in its message and the recovery action to try first.
func WithObservedDiagnostic(reason, observed, action string, cause error) error {
	detail, ok := Diagnostic(reason)
	if cause == nil || !ok {
		return cause
	}
	detail = New(detail.Code, detail.ReasonCode, detail.Message+" "+observed, append([]string{action}, detail.UserGuidance...), detail.Retryable)
	return &diagnosticError{detail: detail, cause: cause}
}

// WithPlanHash names the saved plan a known condition is about.
func WithPlanHash(err error, planHash string) error {
	detail, ok := FromError(err)
	if !ok {
		return err
	}
	detail.PlanHash = planHash
	return &diagnosticError{detail: detail, cause: err}
}

// FromError preserves typed recovery and denial contracts, including external
// RetryAfter. Callers still own redaction and the transport's outcome status.
func FromError(err error) (Contract, bool) {
	var known interface{ ActionableError() Contract }
	if errors.As(err, &known) {
		detail := known.ActionableError()
		if detail.Validate() == nil {
			return detail, true
		}
	}
	return Contract{}, false
}
