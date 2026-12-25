package commands

import (
	"context"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/kombifyio/stackkits/internal/lifecyclemutation"
)

const (
	// advancedMutationCommandDeadlineEnv lets the dispatcher name the time it
	// stops waiting for an Advanced mutation (RFC 3339).
	advancedMutationCommandDeadlineEnv = "STACKKIT_COMMAND_DEADLINE"
	// advancedTargetMinimumBudget is the least target time worth starting; a
	// shorter budget fails before any target side effect.
	advancedTargetMinimumBudget = 5 * time.Minute
	// advancedRollbackReserve is what a target leaves of a named command
	// deadline for its rollback, which applies every stack again.
	advancedRollbackReserve = 30 * time.Minute
)

// withAdvancedMutationCommandDeadline applies the deadline the dispatcher
// named. Without one an Advanced mutation has no overall limit: how long it
// takes follows from the home's data, so only its phases are limited, as those
// of an upgrade are (upgrade_limits.go). A dispatcher that stops it earlier
// leaves an operation the same command continues.
func withAdvancedMutationCommandDeadline(ctx context.Context, now time.Time) (context.Context, context.CancelFunc, error) {
	raw := strings.TrimSpace(os.Getenv(advancedMutationCommandDeadlineEnv))
	if raw == "" {
		ctx, cancel := context.WithCancel(ctx)
		return ctx, cancel, nil
	}
	deadline, err := time.Parse(time.RFC3339, raw)
	if err != nil {
		return nil, nil, fmt.Errorf("%s must be an RFC 3339 time: %w", advancedMutationCommandDeadlineEnv, err)
	}
	if !deadline.After(now) {
		return nil, nil, fmt.Errorf("%s %s has already passed", advancedMutationCommandDeadlineEnv, raw)
	}
	ctx, cancel := context.WithDeadline(lifecyclemutation.WithCommandDeadline(ctx, deadline), deadline)
	return ctx, cancel, nil
}

// advancedTargetContext ends the target early enough that a failed one still
// has the rollback reserve before a named command deadline. A target that
// cannot get advancedTargetMinimumBudget fails closed before it starts.
func advancedTargetContext(ctx context.Context, now time.Time) (context.Context, context.CancelFunc, error) {
	command, named := lifecyclemutation.CommandDeadline(ctx)
	if !named {
		ctx, cancel := context.WithCancel(ctx)
		return ctx, cancel, nil
	}
	deadline := command.Add(-advancedRollbackReserve)
	if remaining := deadline.Sub(now); remaining < advancedTargetMinimumBudget {
		return nil, nil, fmt.Errorf(
			"Advanced target needs at least %s before its rollback reserve, %s remain before the command deadline",
			advancedTargetMinimumBudget, remaining.Truncate(time.Second),
		)
	}
	ctx, cancel := context.WithDeadline(ctx, deadline)
	return ctx, cancel, nil
}
