// Package architecturev2 is the single integration boundary from StackSpec
// documents to the governed Architecture v2 ResolvedPlan compiler.
package architecturev2

import (
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"

	cueerrors "cuelang.org/go/cue/errors"
	"github.com/kombifyio/stackkits/internal/resolvedplan"

	"github.com/kombifyio/stackkits/internal/stackspecmigration"
)

// ErrorCode is a stable adapter-facing classification. CLI and API callers
// can map it without parsing compiler or CUE diagnostics.
type ErrorCode string

const (
	ErrInvalidStackSpec        ErrorCode = "invalid_stackspec"
	ErrInvalidInventory        ErrorCode = "invalid_inventory"
	ErrMigrationRequired       ErrorCode = "migration_required"
	ErrMigrationBlocked        ErrorCode = "migration_blocked"
	ErrAuthorityLoad           ErrorCode = "authority_load"
	ErrResolveFailed           ErrorCode = "resolve_failed"
	ErrGenerationAuthorization ErrorCode = "generation_authorization_failed"
	ErrApplyAuthorization      ErrorCode = "apply_authorization_failed"
	ErrRequestTooLarge         ErrorCode = "request_too_large"
	ErrUnsupportedMedia        ErrorCode = "unsupported_media_type"
	ErrResolveBusy             ErrorCode = "resolve_busy"
	ErrOperationalUnavailable  ErrorCode = "operational_surface_unavailable"
)

// ResolveError preserves the underlying diagnostic and, for v1 input, the
// mandatory structured migration report. Report is never populated for a v2
// compiler failure.
type ResolveError struct {
	Code    ErrorCode                  `json:"code"`
	Message string                     `json:"message"`
	Report  *stackspecmigration.Report `json:"migrationReport,omitempty"`
	Cause   error                      `json:"-"`
}

func (e *ResolveError) Error() string {
	if e == nil {
		return "Architecture v2 resolution failed"
	}
	if e.Message != "" {
		return fmt.Sprintf("architecturev2 %s: %s", e.Code, e.Message)
	}
	return fmt.Sprintf("architecturev2 %s", e.Code)
}

// Unwrap keeps errors.As support for stackspecmigration and resolvedplan
// callers while the stable Code remains the public adapter contract.
func (e *ResolveError) Unwrap() error {
	if e == nil {
		return nil
	}
	return e.Cause
}

func resolveError(code ErrorCode, message string, cause error) error {
	return &ResolveError{Code: code, Message: message, Cause: cause}
}

// CandidateIssue is a diagnostic from the shared StackSpec and plan compiler.
type CandidateIssue struct {
	Code    string `json:"code"`
	Path    string `json:"path"`
	Message string `json:"message"`
}

// CandidateIssues projects resolver and CUE errors without parsing their
// rendered text or exposing CUE's source positions.
func CandidateIssues(err error) []CandidateIssue {
	var resolution *ResolveError
	if !errors.As(err, &resolution) {
		return nil
	}
	var compile *resolvedplan.CompileError
	fallback := CandidateIssue{Code: string(resolution.Code), Message: resolution.Message}
	switch resolution.Code {
	case ErrInvalidStackSpec, ErrInvalidInventory, ErrMigrationRequired, ErrMigrationBlocked:
	case ErrResolveFailed:
		if !errors.As(err, &compile) || compile.Path == "resolvedPlan" {
			return nil
		}
		fallback = CandidateIssue{Code: string(compile.Code), Path: compile.Path, Message: compile.Message}
	default:
		return nil
	}
	prefix := ""
	if compile != nil && compile.Path == "input.inventory" {
		prefix = "inventory"
	}
	var cueErr cueerrors.Error
	if errors.As(err, &cueErr) {
		diagnostics := cueerrors.Errors(cueErr)
		issues := make([]CandidateIssue, 0, len(diagnostics))
		for _, diagnostic := range diagnostics {
			path := candidateCUEPath(prefix, diagnostic.Path())
			format, args := diagnostic.Msg()
			issues = append(issues, CandidateIssue{
				Code: string(resolvedplan.ErrContractValidation), Path: path, Message: fmt.Sprintf(format, args...),
			})
		}
		slices.SortFunc(issues, func(a, b CandidateIssue) int {
			if cmp := strings.Compare(a.Path, b.Path); cmp != 0 {
				return cmp
			}
			return strings.Compare(a.Message, b.Message)
		})
		if len(issues) != 0 {
			return slices.Compact(issues)
		}
	}
	return []CandidateIssue{fallback}
}

func candidateCUEPath(prefix string, labels []string) string {
	if len(labels) != 0 && labels[0] == "value" {
		labels = labels[1:]
	}
	for _, label := range labels {
		if _, err := strconv.Atoi(label); err == nil {
			prefix += "[" + label + "]"
		} else if prefix == "" {
			prefix = label
		} else {
			prefix += "." + label
		}
	}
	return prefix
}

// CandidateValidation is the machine-facing result of read-only candidate
// validation. When observed Inventory is supplied, PlanHash binds the full
// ResolvedPlan; when Inventory is omitted, PlanBindingPending is true and
// PlanHash remains empty until host facts are bound.
type CandidateValidation struct {
	Valid                bool             `json:"valid"`
	Errors               []CandidateIssue `json:"errors,omitempty"`
	NormalizedIntentHash string           `json:"normalized_intent_hash,omitempty"`
	CompilerVersion      string           `json:"compiler_version,omitempty"`
	PlanHash             string           `json:"plan_hash,omitempty"`
	PlanBindingPending   bool             `json:"plan_binding_pending,omitempty"`
}

func (r Result) CandidateValidation() CandidateValidation {
	source, _ := r.Plan["source"].(map[string]any)
	normalized, _ := source["normalizedSpec"].(map[string]any)
	intentHash, _ := normalized["hash"].(string)
	compilerVersion, _ := r.Plan["compilerVersion"].(string)
	return CandidateValidation{Valid: true, NormalizedIntentHash: intentHash, CompilerVersion: compilerVersion, PlanHash: r.PlanHash}
}
