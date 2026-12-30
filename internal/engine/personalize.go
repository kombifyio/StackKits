package engine

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"sync"
)

// PersonalizationStatus classifies the outcome of one Tier-2b target.
type PersonalizationStatus string

const (
	PersonalizationApplied          PersonalizationStatus = "applied"
	PersonalizationSkipped          PersonalizationStatus = "skipped"
	PersonalizationFailed           PersonalizationStatus = "failed"
	PersonalizationReadbackMismatch PersonalizationStatus = "readback_mismatch"
	PersonalizationReadbackFailed   PersonalizationStatus = "readback_failed"
	PersonalizationCleanedUp        PersonalizationStatus = "cleaned_up"
)

// PersonalizationBootstrapLevel names the graded bootstrap level evaluated by
// the Tier-2b personalization runner.
type PersonalizationBootstrapLevel string

const (
	PersonalizationBootstrapClean    PersonalizationBootstrapLevel = "clean"
	PersonalizationBootstrapIdentity PersonalizationBootstrapLevel = "identity"
	PersonalizationBootstrapTailored PersonalizationBootstrapLevel = "tailored"
)

// ErrReadbackMismatch identifies verified state drift after an Apply succeeded.
// Non-mismatch errors from VerifyReadback (such as transport or I/O failures)
// map to PersonalizationReadbackFailed rather than PersonalizationReadbackMismatch.
var ErrReadbackMismatch = errors.New("engine: personalization readback mismatch")

// PersonalizationExecutor implements idempotent apply and cleanup, and verifies
// effective state via VerifyReadback (wrapping ErrReadbackMismatch on drift).
type PersonalizationExecutor interface {
	Apply(context.Context, any) error
	VerifyReadback(context.Context, any) error
	Cleanup(context.Context, any) error
}

// PersonalizationTarget binds a registered adapter to its executor and input.
type PersonalizationTarget struct {
	AdapterID string
	Executor  PersonalizationExecutor
	Input     any
}

// PersonalizationOutcome records the result of one independent target.
type PersonalizationOutcome struct {
	AdapterID string                `json:"adapterId"`
	Status    PersonalizationStatus `json:"status"`
	Error     string                `json:"error,omitempty"`
	// Settings is the receipt of an executor that reports one.
	Settings []PersonalizedSetting `json:"settings,omitempty"`
}

// PersonalizedSetting is one line of a receipt: which setting, and what became
// of it. Value is for a preview on the owner's own terminal and never leaves
// the process as JSON.
type PersonalizedSetting struct {
	ID    string `json:"id"`
	Title string `json:"title"`
	State string `json:"state"`
	// Fact names what the value was derived from.
	Fact  string `json:"fact,omitempty"`
	Value string `json:"-"`
}

// States of a PersonalizedSetting.
const (
	PersonalizedSet      = "set"       // written in this run and read back
	PersonalizedPlanned  = "planned"   // would be written, or was not confirmed
	PersonalizedCurrent  = "current"   // already has this value
	PersonalizedKept     = "kept"      // a person decided it; it stays
	PersonalizedNoSource = "no-source" // nothing known to set it from
)

// PersonalizationReporter is an executor that names what it set.
type PersonalizationReporter interface {
	Settings() []PersonalizedSetting
}

// PersonalizationRunner serializes calls made through the same runner. Callers
// sharing a target must share the runner and avoid mutating inputs concurrently.
type PersonalizationRunner struct{ mu sync.Mutex }

func isNilExecutor(executor PersonalizationExecutor) bool {
	if executor == nil {
		return true
	}
	v := reflect.ValueOf(executor)
	switch v.Kind() {
	case reflect.Chan, reflect.Func, reflect.Interface, reflect.Map, reflect.Pointer, reflect.Slice:
		return v.IsNil()
	default:
		return false
	}
}

func validatePersonalizationTargets(targets []PersonalizationTarget) error {
	seen := make(map[string]bool, len(targets))
	for _, target := range targets {
		if _, ok := LookupAdapter(AdapterPersonalize, target.AdapterID); !ok {
			return fail(ErrUnknownAdapter, "personalization.adapterId", "%q is not a registered personalization adapter", target.AdapterID)
		}
		if seen[target.AdapterID] {
			return fail(ErrInvalidPersonalization, "personalization.adapterId", "duplicate adapter %q", target.AdapterID)
		}
		seen[target.AdapterID] = true
		if isNilExecutor(target.Executor) {
			return fail(ErrInvalidPersonalization, "personalization.executor", "missing executor for %q", target.AdapterID)
		}
	}
	return nil
}

func runPersonalizationTarget(ctx context.Context, target PersonalizationTarget) (outcome PersonalizationOutcome) {
	outcome = PersonalizationOutcome{AdapterID: target.AdapterID, Status: PersonalizationApplied}
	if err := ctx.Err(); err != nil {
		outcome.Status, outcome.Error = PersonalizationFailed, err.Error()
		return outcome
	}
	if reporter, ok := target.Executor.(PersonalizationReporter); ok {
		defer func() { outcome.Settings = reporter.Settings() }()
	}
	defer func() {
		if recovered := recover(); recovered != nil {
			outcome.Status = PersonalizationFailed
			outcome.Error = fmt.Sprintf("panic: %v", recovered)
		}
	}()
	if err := target.Executor.Apply(ctx, target.Input); err != nil {
		outcome.Status, outcome.Error = PersonalizationFailed, err.Error()
		return outcome
	}
	if err := target.Executor.VerifyReadback(ctx, target.Input); err != nil {
		if errors.Is(err, ErrReadbackMismatch) {
			outcome.Status, outcome.Error = PersonalizationReadbackMismatch, err.Error()
		} else {
			outcome.Status, outcome.Error = PersonalizationReadbackFailed, err.Error()
		}
		return outcome
	}
	return outcome
}

func cleanupPersonalizationTarget(ctx context.Context, target PersonalizationTarget) (outcome PersonalizationOutcome) {
	outcome = PersonalizationOutcome{AdapterID: target.AdapterID, Status: PersonalizationCleanedUp}
	if err := ctx.Err(); err != nil {
		outcome.Status, outcome.Error = PersonalizationFailed, err.Error()
		return outcome
	}
	defer func() {
		if recovered := recover(); recovered != nil {
			outcome.Status = PersonalizationFailed
			outcome.Error = fmt.Sprintf("panic: %v", recovered)
		}
	}()
	if err := target.Executor.Cleanup(ctx, target.Input); err != nil {
		outcome.Status, outcome.Error = PersonalizationFailed, err.Error()
	}
	return outcome
}

// Run validates the entire batch before executing targets in declared order.
// Target failures (including panics) appear in outcomes, not as batch errors.
func (runner *PersonalizationRunner) Run(ctx context.Context, bootstrapLevel PersonalizationBootstrapLevel, targets []PersonalizationTarget) ([]PersonalizationOutcome, error) {
	runner.mu.Lock()
	defer runner.mu.Unlock()
	if err := validatePersonalizationTargets(targets); err != nil {
		return nil, err
	}
	switch bootstrapLevel {
	case PersonalizationBootstrapClean, PersonalizationBootstrapIdentity, PersonalizationBootstrapTailored:
	default:
		return nil, fail(ErrInvalidPersonalization, "personalization.bootstrapLevel", "unknown bootstrap level %q", bootstrapLevel)
	}
	outcomes := make([]PersonalizationOutcome, 0, len(targets))
	for _, target := range targets {
		if bootstrapLevel != PersonalizationBootstrapTailored {
			outcomes = append(outcomes, PersonalizationOutcome{AdapterID: target.AdapterID, Status: PersonalizationSkipped})
			continue
		}
		outcomes = append(outcomes, runPersonalizationTarget(ctx, target))
	}
	return outcomes, nil
}

// Cleanup cleans the supplied attempted targets in reverse application order.
// Callers retain attempted targets, including failed or mismatched applies, so
// partially written state can also be cleaned up.
func (runner *PersonalizationRunner) Cleanup(ctx context.Context, targets []PersonalizationTarget) ([]PersonalizationOutcome, error) {
	runner.mu.Lock()
	defer runner.mu.Unlock()
	if err := validatePersonalizationTargets(targets); err != nil {
		return nil, err
	}
	outcomes := make([]PersonalizationOutcome, 0, len(targets))
	for index := len(targets) - 1; index >= 0; index-- {
		outcomes = append(outcomes, cleanupPersonalizationTarget(ctx, targets[index]))
	}
	return outcomes, nil
}
