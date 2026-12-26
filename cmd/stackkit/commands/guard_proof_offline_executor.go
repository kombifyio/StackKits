package commands

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"regexp"
	"strings"
	"sync"

	"github.com/kombifyio/stackkits/contracts/canonicaljson"
	"github.com/kombifyio/stackkits/internal/guardproof/offlinerecovery"
	"github.com/kombifyio/stackkits/internal/lifecyclemutation"
	"github.com/kombifyio/stackkits/internal/localevidence"
	"github.com/kombifyio/stackkits/internal/servicecontrol"
)

const offlineRecoveryExecutorID = "stackkit-local-servicecontrol"

var (
	offlineRecoveryVersionRefPattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._:-]{0,127}$`)

	localExecutableDigestOnce sync.Once
	localExecutableDigestVal  string

	// offlineRecoveryWorkloadOpsFactory resolves the local Compose service-control
	// operations used by localOfflineRecoveryExecutor. Overridden only in unit tests.
	offlineRecoveryWorkloadOpsFactory = func() offlineRecoveryWorkloadOps {
		return serviceControlOfflineWorkloadOps{}
	}
)

type offlineRecoveryWorkloadOps interface {
	Observe(ctx context.Context, workspace, workloadRef string) (servicecontrol.ObserveResult, error)
	Restart(ctx context.Context, workspace, workloadRef string) (servicecontrol.Result, offlinerecovery.Effect, error)
}

type serviceControlOfflineWorkloadOps struct{}

func (serviceControlOfflineWorkloadOps) Observe(ctx context.Context, workspace, workloadRef string) (servicecontrol.ObserveResult, error) {
	authority, err := serviceAuthorityForWorkspace(ctx, workspace)
	if err != nil {
		return servicecontrol.ObserveResult{}, err
	}
	return authority.controller.Observe(ctx, workloadRef)
}

func (serviceControlOfflineWorkloadOps) Restart(ctx context.Context, workspace, workloadRef string) (servicecontrol.Result, offlinerecovery.Effect, error) {
	var result servicecontrol.Result
	effect := offlinerecovery.EffectNotApplied
	err := lifecyclemutation.WithIdleMutation(workspace, lifecyclemutation.JoinRequest{}, func() error {
		authority, authErr := serviceAuthorityForWorkspace(ctx, workspace)
		if authErr != nil {
			return authErr
		}
		if authority.unfinishedApply {
			return &retainedServiceUnfinishedApplyError{appliedAt: authority.appliedAt}
		}
		// Pre-check read-only observation first so we prove the workload is in
		// the verified plan AND strictly local Compose-backed (no network/Coolify
		// HTTP) and pin its exact PlanHash before mutating anything.
		obs, obsErr := authority.controller.Observe(ctx, workloadRef)
		if obsErr != nil {
			return obsErr
		}
		mutRes, mutErr := authority.controller.MutateLocked(ctx, servicecontrol.ActionRestart, workloadRef, true, obs.PlanHash)
		if mutErr != nil {
			effect = serviceControlMutationEffect(mutErr)
			return mutErr
		}
		result = mutRes
		if result.ObservedState != servicecontrol.DesiredRunning {
			effect = offlinerecovery.EffectUnknown
			return fmt.Errorf("local workload %q observed state %q after restart, want %q", workloadRef, result.ObservedState, servicecontrol.DesiredRunning)
		}
		effect = offlinerecovery.EffectApplied
		return nil
	})
	return result, effect, err
}

func serviceControlMutationEffect(err error) offlinerecovery.Effect {
	if isPreExecutionServiceControlError(err) {
		return offlinerecovery.EffectNotApplied
	}
	return offlinerecovery.EffectUnknown
}

func isPreExecutionServiceControlError(err error) bool {
	var serviceErr *servicecontrol.Error
	if !errors.As(err, &serviceErr) {
		return false
	}
	switch serviceErr.ReasonCode {
	case servicecontrol.ReasonUnknownService,
		servicecontrol.ReasonOwnerApproval,
		servicecontrol.ReasonCriticalControlPlane,
		servicecontrol.ReasonServiceStopped,
		servicecontrol.ReasonRestartPlanChanged,
		servicecontrol.ReasonPlanChanged,
		servicecontrol.ReasonContractChanged,
		servicecontrol.ReasonInvalidExpectedPlanHash,
		"desired_state_invalid",
		"desired_state_signature_invalid",
		"owner_custody_unavailable",
		"resolved_plan_unavailable",
		"resolved_plan_invalid",
		"workload_manager_conflict",
		"unknown_action":
		return true
	default:
		return false
	}
}

// localOfflineRecoveryExecutor is the Standard Mode local-only workload adapter
// wired into `stackkit guard-proof offline-recovery run`. It binds its NodeRef
// from established local Owner custody, pins its Digest to the running stackkit
// executable, and executes only allowlisted Compose-backed restart/verify steps
// via internal/servicecontrol with network and shell access disabled.
type localOfflineRecoveryExecutor struct {
	workspace string
	ops       offlineRecoveryWorkloadOps
}

func newLocalOfflineRecoveryExecutor(workspace string) *localOfflineRecoveryExecutor {
	return &localOfflineRecoveryExecutor{
		workspace: workspace,
		ops:       offlineRecoveryWorkloadOpsFactory(),
	}
}

func (e *localOfflineRecoveryExecutor) Identity() offlinerecovery.ExecutorIdentity {
	nodeRef := ""
	if custody, err := localevidence.LoadOwnerCustody(e.workspace); err == nil {
		nodeRef = strings.TrimSpace(custody.Binding.NodeRef)
	}
	return offlinerecovery.ExecutorIdentity{
		ID:            offlineRecoveryExecutorID,
		Version:       offlineRecoveryExecutorVersion(),
		Digest:        localExecutableSHA256(),
		NodeRef:       nodeRef,
		Mode:          offlinerecovery.ModeStandard,
		NetworkAccess: false,
		ShellAccess:   false,
	}
}

func (e *localOfflineRecoveryExecutor) Execute(ctx context.Context, step offlinerecovery.Step) (offlinerecovery.StepResult, error) {
	if strings.TrimSpace(e.workspace) == "" || strings.TrimSpace(step.WorkloadRef) == "" {
		return offlinerecovery.StepResult{Effect: offlinerecovery.EffectNotApplied}, errors.New("offline recovery executor requires workspace and workloadRef")
	}
	switch step.Kind {
	case offlinerecovery.StepVerify:
		obs, err := e.ops.Observe(ctx, e.workspace, step.WorkloadRef)
		if err != nil {
			return offlinerecovery.StepResult{Effect: offlinerecovery.EffectNotApplied}, err
		}
		if obs.ObservedState != servicecontrol.DesiredRunning {
			return offlinerecovery.StepResult{Effect: offlinerecovery.EffectNotApplied},
				fmt.Errorf("local workload %q observed state is %q, want %q", step.WorkloadRef, obs.ObservedState, servicecontrol.DesiredRunning)
		}
		digest, err := canonicalObservationDigest(map[string]any{
			"action":        "verify",
			"serviceKey":    obs.ServiceKey,
			"planHash":      obs.PlanHash,
			"observedState": obs.ObservedState,
		})
		if err != nil {
			return offlinerecovery.StepResult{Effect: offlinerecovery.EffectNotApplied}, err
		}
		return offlinerecovery.StepResult{
			Effect:            offlinerecovery.EffectNotApplied,
			ObservationDigest: digest,
		}, nil

	case offlinerecovery.StepRestart:
		res, effect, err := e.ops.Restart(ctx, e.workspace, step.WorkloadRef)
		if err != nil {
			return offlinerecovery.StepResult{Effect: effect}, err
		}
		digest, err := canonicalObservationDigest(map[string]any{
			"action":        "restart",
			"serviceKey":    res.ServiceKey,
			"revision":      res.Revision,
			"desiredState":  res.DesiredState,
			"observedState": res.ObservedState,
			"evidenceRef":   res.EvidenceRef,
		})
		if err != nil {
			return offlinerecovery.StepResult{Effect: offlinerecovery.EffectUnknown}, err
		}
		return offlinerecovery.StepResult{
			Effect:            offlinerecovery.EffectApplied,
			ObservationDigest: digest,
		}, nil

	default:
		return offlinerecovery.StepResult{Effect: offlinerecovery.EffectNotApplied},
			fmt.Errorf("unsupported offline recovery step kind %q", step.Kind)
	}
}

func offlineRecoveryExecutorVersion() string {
	v := strings.TrimSpace(version)
	if offlineRecoveryVersionRefPattern.MatchString(v) {
		return v
	}
	return "dev"
}

func localExecutableSHA256() string {
	localExecutableDigestOnce.Do(func() {
		exe, err := os.Executable()
		if err != nil || strings.TrimSpace(exe) == "" {
			return
		}
		f, err := os.Open(exe)
		if err != nil {
			return
		}
		defer func() { _ = f.Close() }()
		h := sha256.New()
		if _, err := io.Copy(h, f); err != nil {
			return
		}
		localExecutableDigestVal = "sha256:" + hex.EncodeToString(h.Sum(nil))
	})
	return localExecutableDigestVal
}

func canonicalObservationDigest(payload map[string]any) (string, error) {
	raw, err := canonicaljson.CanonicalJSON(payload)
	if err != nil {
		return "", fmt.Errorf("encode offline recovery observation: %w", err)
	}
	return canonicaljson.SHA256Hex(raw), nil
}
