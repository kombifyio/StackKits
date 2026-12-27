package servicecontrol

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"

	"github.com/kombifyio/stackkits/internal/deploymentcontract"
	"github.com/kombifyio/stackkits/internal/generationartifact"
	"github.com/kombifyio/stackkits/internal/logging"
	"github.com/kombifyio/stackkits/internal/resolvedplan"
)

// RequireApplyStartAllowed runs under the lifecycle lock, before any executor.
// Compose may start dependencies even if the requested service is different.
// A narrower verified plan leaves unselected services and their intent alone.
func RequireApplyStartAllowed(workspace string, plan generationartifact.VerifiedPlan) error {
	return requireProjectStartAllowed(workspace, &plan)
}

// RequireUpgradeStartAllowed protects both target and prior-release Apply.
// Neither child executable can be assumed to implement stop admission. Check
// again under the mutation lock even when a caller also checks before discovery.
func RequireUpgradeStartAllowed(workspace string) error {
	return requireProjectStartAllowed(workspace, nil)
}

func requireProjectStartAllowed(workspace string, plan *generationartifact.VerifiedPlan) error {
	state, exists, err := readSignedStateIfExists(workspace, ownerSigner{})
	if err != nil || !exists {
		return err
	}
	var stopped []string
	for key, desired := range state.Services {
		switch desired.State {
		case DesiredRunning:
			continue
		case DesiredStopped:
			stopped = append(stopped, key)
		default:
			return &Error{ReasonCode: reasonDesiredStateInvalid, Message: "desired service state is malformed"}
		}
	}
	if len(stopped) == 0 {
		return nil
	}
	sort.Strings(stopped)
	if plan != nil {
		authority, err := projectServiceAuthority(plan.Canonical())
		if err != nil {
			return err
		}
		// Check every selected binding first. A stale binding takes priority
		// over a normal stop, with stable ordering across repeated requests.
		var affected []string
		for _, key := range stopped {
			if _, selected := authority.Services[key]; !selected {
				continue
			}
			if err := requireDesiredServiceAuthority(state, state.Services[key], authority); err != nil {
				return err
			}
			affected = append(affected, key)
		}
		if len(affected) == 0 {
			return nil
		}
		stopped = affected
	}
	return &Error{
		ReasonCode: ReasonServiceStopped, Stopped: stopped,
		Message: "this operation could start a service the owner stopped: " + strings.Join(stopped, ", "),
	}
}

// StoppedComponents returns the Compose components of every service the owner
// stopped, by physical Compose project. It only names containers and authorizes
// nothing, so it reads the generated plan by its own hash without the CUE
// verification a mutation needs. A stop whose plan binding went stale counts.
func StoppedComponents(workspace string) (map[string][]string, error) {
	state, exists, err := readSignedStateIfExists(workspace, ownerSigner{})
	if err != nil || !exists {
		return nil, err
	}
	stopped := map[string][]string{}
	var authority runtimeAuthority
	for key, desired := range state.Services {
		if desired.State != DesiredStopped {
			continue
		}
		if authority.Services == nil {
			raw, err := os.ReadFile(filepath.Join(workspace, filepath.FromSlash(defaultPlanPath)))
			if err != nil {
				return nil, err
			}
			if _, err := resolvedplan.DecodeCanonicalPlan(raw); err != nil {
				return nil, err
			}
			if authority, err = projectServiceAuthority(raw); err != nil {
				return nil, err
			}
		}
		if definition, selected := authority.Services[key]; selected {
			project := "stackkit-" + definition.RuntimeRef
			stopped[project] = append(stopped[project], definition.ComponentRefs...)
		}
	}
	return stopped, nil
}

// ReconcileAfterApply reapplies durable stopped intent through the declared adapter.
// Changes to selected services invalidate their stopped intent fail-closed.
// A narrower Apply leaves signed intent for unselected services untouched.
// Apply already holds the lifecycle mutation lock; reconciliation must not
// call public Mutate or recursively acquire that same cross-process lock.
func (c *Controller) ReconcileAfterApply(ctx context.Context) error {
	if _, err := os.Lstat(filepath.Join(c.workspace, filepath.FromSlash(stateRelativePath))); errors.Is(err, os.ErrNotExist) {
		return nil
	} else if err != nil {
		return err
	}
	authority, err := c.authority()
	if err != nil {
		return err
	}
	state, exists, err := c.loadSignedStateIfExists()
	if err != nil || !exists {
		return err
	}
	for serviceKey, desired := range state.Services {
		if desired.State != DesiredStopped {
			continue
		}
		definition, ok := authority.Services[serviceKey]
		if !ok {
			continue
		}
		if err := requireDesiredServiceAuthority(state, desired, authority); err != nil {
			return err
		}
		if definition.Critical || !slices.Contains(definition.AllowedActions, ActionStop) {
			return &Error{ReasonCode: ReasonContractChanged, Message: "persisted desired state references a service that is no longer stoppable"}
		}
		target, err := c.runtimeTarget(definition, authority)
		if err != nil {
			return err
		}
		args := mutationArgs(ActionStop, definition.ComponentRefs)
		if _, err := c.runner.Run(ctx, runtimeCommand(target, args, definition.ComponentRefs)); err != nil {
			return &Error{ReasonCode: ReasonRuntimeUnavailable, Retryable: true, Message: "reconcile desired service state: " + logging.RedactText(err.Error())}
		}
	}
	return nil
}

// ManagerPlanBinding narrows an independently verified current Apply to the
// controller's exact canonical service contract. It does not admit Apply.
func (c *Controller) ManagerPlanBinding(state deploymentcontract.HostDeployment, applyResultHash string) (deploymentcontract.HostManagerPlanBinding, error) {
	authority, err := c.authority()
	if err != nil {
		return deploymentcontract.HostManagerPlanBinding{}, err
	}
	definition, ok := authority.Services[state.WorkloadRef]
	if !ok || definition.RuntimeRef != state.WorkloadRef+"-"+state.NodeRef ||
		(definition.Adapter != applicationComposeAdapter && definition.Adapter != "coolify") ||
		!cursorPattern.MatchString(applyResultHash) {
		return deploymentcontract.HostManagerPlanBinding{}, errors.New("current applied plan has no exact node workload service control")
	}
	return deploymentcontract.HostManagerPlanBinding{PlanHash: authority.PlanHash, ApplyResultHash: applyResultHash,
		ServiceContractHash: authority.ServiceContractHash, ServiceKey: definition.Key, RuntimeRef: definition.RuntimeRef,
		SourceAdapter: definition.Adapter, ArtifactDigest: state.ArtifactDigest}, nil
}

func requireDesiredServiceAuthority(state DesiredState, desired DesiredService, authority runtimeAuthority) error {
	planHash, contractHash := state.PlanHash, state.ServiceContractHash
	if desired.Binding != nil {
		planHash, contractHash = desired.Binding.PlanHash, desired.Binding.ServiceContractHash
	}
	if planHash != authority.PlanHash {
		return &Error{ReasonCode: ReasonPlanChanged, Message: "desired service state was invalidated by a plan change"}
	}
	if contractHash != authority.ServiceContractHash {
		return &Error{ReasonCode: ReasonContractChanged, Message: "desired service state was invalidated by a service-contract change"}
	}
	return nil
}
