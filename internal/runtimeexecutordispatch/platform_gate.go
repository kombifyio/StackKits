package runtimeexecutordispatch

import (
	"context"
	"errors"
	"fmt"

	"github.com/kombifyio/stackkits/contracts/runtimeexecutor"
	"github.com/kombifyio/stackkits/internal/applyoutcome"
)

// errMarketplaceNotInstalled is the result of a workload that deploys through a
// Marketplace platform adapter when that platform failed earlier in the same
// Apply. Such a workload is not attempted: its platform was never configured, so
// it could only wait on a deployment the platform cannot run (Coolify without its
// own-host connection polled until the Apply deadline and hid the real failure).
var errMarketplaceNotInstalled = errors.New("not attempted: the Marketplace this workload deploys through failed earlier in this Apply; repair the Marketplace and apply again")

// platformGate tracks failed prerequisites within one Apply attempt. Replayed
// successes satisfy their dependencies without invoking the owner again.
type platformGate struct {
	platformFailed bool
	failedOwners   map[string]bool
}

func (g *platformGate) invoke(ctx context.Context, child preparedExecution, position, total int) (runtimeexecutor.ExecutionResult, error) {
	if g.platformFailed && child.platformBound {
		child.executor = refusedExecutor{identity: child.request.Executor, err: errMarketplaceNotInstalled}
	} else {
		for _, id := range child.dependsOn {
			if g.failedOwners[id] {
				child.executor = refusedExecutor{identity: child.request.Executor, err: fmt.Errorf("not attempted: prerequisite %q failed earlier in this Apply", id)}
				break
			}
		}
	}
	result, err := invokeObserved(ctx, child, position, total)
	if err != nil && !applyoutcome.DegradedOnly(err) {
		if child.platform {
			g.platformFailed = true
		}
		if g.failedOwners == nil {
			g.failedOwners = make(map[string]bool)
		}
		g.failedOwners[child.label] = true
	}
	return result, err
}

// refusedExecutor stands in for a child that is not attempted, so the refusal
// passes through the same progress, journal and failure reporting as any other.
type refusedExecutor struct {
	identity runtimeexecutor.ExecutorIdentity
	err      error
}

func (e refusedExecutor) Identity() runtimeexecutor.ExecutorIdentity { return e.identity }

func (e refusedExecutor) Execute(context.Context, runtimeexecutor.ExecutionRequest) (runtimeexecutor.ExecutionOutcome, error) {
	return runtimeexecutor.ExecutionOutcome{}, e.err
}
