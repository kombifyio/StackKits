package platformdeploy

import (
	"context"
	"fmt"
	"net/url"
	"strings"
	"time"

	"github.com/kombifyio/stackkits/internal/deploymentcontract"
)

type coolifyObserveLoopState struct {
	lastStatuses             map[int]coolifyObservedStatus
	lastErrors               map[int]error
	lastStartRequests        map[int]time.Time
	lastRuntimeStartRequests map[int]time.Time
	runtimeRunningSince      map[int]time.Time
}

func (a *CoolifyAdapter) ObserveDeployment(ctx context.Context, ref deploymentcontract.DeploymentRef) (deploymentcontract.DeploymentRef, error) {
	refs, err := a.ObserveDeployments(ctx, []deploymentcontract.DeploymentRef{ref})
	if err != nil {
		return ref, err
	}
	if len(refs) == 0 {
		return ref, fmt.Errorf("coolify observe %q returned no deployment refs", ref.AppName)
	}
	return refs[0], nil
}

func (a *CoolifyAdapter) ObserveDeployments(ctx context.Context, refs []deploymentcontract.DeploymentRef) ([]deploymentcontract.DeploymentRef, error) {
	if len(refs) == 0 {
		return refs, nil
	}
	observed := append([]deploymentcontract.DeploymentRef(nil), refs...)
	state := coolifyObserveLoopState{
		lastStatuses:             make(map[int]coolifyObservedStatus, len(refs)),
		lastErrors:               make(map[int]error, len(refs)),
		lastStartRequests:        make(map[int]time.Time, len(refs)),
		lastRuntimeStartRequests: make(map[int]time.Time, len(refs)),
		runtimeRunningSince:      make(map[int]time.Time, len(refs)),
	}
	for _, ref := range refs {
		if ref.ExternalID == "" {
			return observed, fmt.Errorf("coolify observe %q requires external id", ref.AppName)
		}
	}

	timeout := coolifyStatusTimeout
	if timeout <= 0 {
		timeout = 10 * time.Minute
	}
	pollInterval := coolifyStatusPollInterval
	if pollInterval <= 0 {
		pollInterval = 2 * time.Second
	}
	startReconcileInterval := coolifyStartReconcileInterval
	if startReconcileInterval <= 0 {
		startReconcileInterval = 15 * time.Second
	}
	deadline := time.Now().Add(timeout)

	for {
		allRunning := true
		for i, ref := range observed {
			if !a.observeCoolifyDeploymentTick(ctx, observed, i, &state, startReconcileInterval, ref) {
				allRunning = false
				continue
			}
		}
		if allRunning {
			return observed, nil
		}
		if time.Now().After(deadline) {
			break
		}
		select {
		case <-ctx.Done():
			return observed, ctx.Err()
		case <-time.After(pollInterval):
		}
	}

	return observed, a.decorateStartTimeout(ctx, coolifyStartEvidenceError(observed, state.lastStatuses, state.lastErrors, timeout), observed, &state)
}

// decorateStartTimeout enriches a terse Coolify start-timeout error with an
// on-host diagnostic bundle (host disk, docker disk, the failing project's
// containers + logs) so the failure names its cause — e.g. "No space left on
// device" during an image pull — instead of only "docker:missing containers".
func (a *CoolifyAdapter) decorateStartTimeout(ctx context.Context, baseErr error, observed []deploymentcontract.DeploymentRef, state *coolifyObserveLoopState) error {
	if baseErr == nil || state == nil {
		return baseErr
	}
	culprit, found := deploymentcontract.DeploymentRef{}, false
	for i, ref := range observed {
		if st, ok := state.lastStatuses[i]; ok && st.running() {
			continue
		}
		culprit, found = ref, true
		break
	}
	if !found {
		return baseErr
	}
	diagCtx, cancel := context.WithTimeout(ctx, 25*time.Second)
	defer cancel()
	bundle := gatherDeployFailureDiagnostics(diagCtx, culprit, dockerDiagRunner(a.cfg.DockerEnv))
	if strings.TrimSpace(bundle) == "" {
		return baseErr
	}
	return fmt.Errorf("%w\n\n=== deploy diagnostics (%s) ===\n%s", baseErr, culprit.AppName, bundle)
}

func (a *CoolifyAdapter) observeCoolifyDeploymentTick(ctx context.Context, observed []deploymentcontract.DeploymentRef, index int, state *coolifyObserveLoopState, startReconcileInterval time.Duration, ref deploymentcontract.DeploymentRef) bool {
	status, err := a.serviceStatus(ctx, ref)
	if err != nil {
		state.lastErrors[index] = err
		delete(state.runtimeRunningSince, index)
		return false
	}
	state.lastStatuses[index] = status
	observed[index].ObservedStatus = status.Status
	observed[index].ObservedAt = status.ObservedAt
	a.trackCoolifyRuntimeStability(index, status, state)
	if status.running() {
		return a.coolifyObservedStatusReady(ctx, &observed[index], status, state, index, startReconcileInterval)
	}
	a.reconcileCoolifyDeploymentStart(ctx, &observed[index], status, state, index, startReconcileInterval)
	return false
}

func (a *CoolifyAdapter) coolifyObservedStatusReady(ctx context.Context, ref *deploymentcontract.DeploymentRef, status coolifyObservedStatus, state *coolifyObserveLoopState, index int, startReconcileInterval time.Duration) bool {
	if !status.RuntimeKnown {
		return true
	}
	if !status.RuntimeRunning {
		a.reconcileCoolifyDeploymentStart(ctx, ref, status, state, index, startReconcileInterval)
		return false
	}
	return dockerRuntimeStatusStable(state.runtimeRunningSince[index])
}

func (a *CoolifyAdapter) trackCoolifyRuntimeStability(index int, status coolifyObservedStatus, state *coolifyObserveLoopState) {
	if status.RuntimeRunning {
		if _, ok := state.runtimeRunningSince[index]; !ok {
			state.runtimeRunningSince[index] = time.Now()
		}
		return
	}
	delete(state.runtimeRunningSince, index)
}

func (a *CoolifyAdapter) reconcileCoolifyDeploymentStart(ctx context.Context, ref *deploymentcontract.DeploymentRef, status coolifyObservedStatus, state *coolifyObserveLoopState, index int, startReconcileInterval time.Duration) {
	if status.shouldStartDockerRuntime() && shouldReconcileCoolifyStart(state.lastRuntimeStartRequests[index], startReconcileInterval) {
		a.reconcileCoolifyDockerRuntimeStart(ctx, ref, status, state, index, startReconcileInterval)
		return
	}
	if status.shouldReconcileStart() && shouldReconcileCoolifyStart(state.lastStartRequests[index], startReconcileInterval) {
		deploymentID, startErr := a.Deploy(ctx, *ref)
		state.lastStartRequests[index] = time.Now()
		if startErr != nil {
			state.lastErrors[index] = fmt.Errorf("reconcile coolify start %q: %w", ref.AppName, startErr)
		} else if deploymentID != "" {
			ref.DeploymentID = deploymentID
		}
	}
}

func (a *CoolifyAdapter) reconcileCoolifyDockerRuntimeStart(ctx context.Context, ref *deploymentcontract.DeploymentRef, status coolifyObservedStatus, state *coolifyObserveLoopState, index int, startReconcileInterval time.Duration) {
	if !status.RuntimeKnown || status.RuntimeRunning {
		return
	}
	if !shouldReconcileCoolifyStart(state.lastRuntimeStartRequests[index], startReconcileInterval) {
		return
	}
	state.lastRuntimeStartRequests[index] = time.Now()
	if startErr := coolifyServiceRuntimeStart(ctx, *ref, a.cfg.DockerEnv); startErr != nil {
		state.lastErrors[index] = fmt.Errorf("start coolify docker runtime %q: %w", ref.AppName, startErr)
	}
}

func dockerRuntimeStatusStable(since time.Time) bool {
	stableFor := coolifyDockerRuntimeStableFor
	if stableFor <= 0 {
		return true
	}
	return !since.IsZero() && time.Since(since) >= stableFor
}

func shouldReconcileCoolifyStart(last time.Time, interval time.Duration) bool {
	return last.IsZero() || time.Since(last) >= interval
}

func coolifyStartEvidenceError(refs []deploymentcontract.DeploymentRef, statuses map[int]coolifyObservedStatus, errs map[int]error, timeout time.Duration) error {
	for i, ref := range refs {
		if status, ok := statuses[i]; ok && status.running() {
			continue
		}
		statusText := statuses[i].Status
		if statusText == "" {
			statusText = "unknown"
		}
		if err := errs[i]; err != nil {
			return fmt.Errorf("coolify service %q (externalId=%s) did not reach running status after %s; last status=%q; last error: %w", ref.AppName, ref.ExternalID, timeout, statusText, err)
		}
		return fmt.Errorf("coolify service %q (externalId=%s) did not reach running status after %s; last status=%q", ref.AppName, ref.ExternalID, timeout, statusText)
	}
	return fmt.Errorf("coolify services did not reach running status after %s", timeout)
}

func (a *CoolifyAdapter) Status(ctx context.Context, ref deploymentcontract.DeploymentRef) error {
	if ref.ExternalID == "" {
		return fmt.Errorf("coolify status requires external id")
	}
	_, err := a.serviceStatus(ctx, ref)
	return err
}

type coolifyObservedStatus struct {
	Status            string
	ServerStatus      bool
	ServerStatusKnown bool
	RuntimeKnown      bool
	RuntimeRunning    bool
	RuntimeActive     bool
	RuntimeStatus     string
	ObservedAt        time.Time
}

func (status coolifyObservedStatus) running() bool {
	normalized := strings.ToLower(strings.TrimSpace(status.Status))
	parts := strings.Split(normalized, ":")
	if parts[0] != "running" {
		return false
	}
	for _, part := range parts[1:] {
		if part == "unhealthy" {
			return false
		}
	}
	return !status.ServerStatusKnown || status.ServerStatus
}

func (status coolifyObservedStatus) shouldReconcileStart() bool {
	lifecycle, _, _ := strings.Cut(strings.ToLower(strings.TrimSpace(status.Status)), ":")
	if lifecycle == "running" || lifecycle == "starting" {
		return false
	}
	if !status.RuntimeKnown {
		return true
	}
	return strings.EqualFold(strings.TrimSpace(status.RuntimeStatus), "docker:missing containers")
}

func (status coolifyObservedStatus) shouldStartDockerRuntime() bool {
	return status.RuntimeKnown && !status.RuntimeRunning && !status.RuntimeActive
}

func (a *CoolifyAdapter) serviceStatus(ctx context.Context, ref deploymentcontract.DeploymentRef) (coolifyObservedStatus, error) {
	path := "/api/v1/services/" + url.PathEscape(ref.ExternalID)
	if a.cfg.LegacyDockerComposeAPI {
		path = "/api/v1/applications/" + url.PathEscape(ref.ExternalID)
	}
	var payload map[string]any
	if _, _, err := a.client.getJSON(ctx, path, &payload); err != nil {
		return coolifyObservedStatus{}, fmt.Errorf("coolify status %q: %w", ref.AppName, err)
	}
	if upstreamID := firstString(payload, "uuid", "id"); upstreamID == "" || upstreamID != ref.ExternalID {
		return coolifyObservedStatus{}, fmt.Errorf("coolify status %q returned identity %q for external id %q", ref.AppName, upstreamID, ref.ExternalID)
	}
	status := firstString(payload, "status", "application_status", "human_status")
	serverStatus, serverStatusKnown := payload["server_status"].(bool)
	if status == "" && serverStatusKnown {
		status = fmt.Sprintf("server:%t", serverStatus)
	}
	observed := coolifyObservedStatus{
		Status:            status,
		ServerStatus:      serverStatus,
		ServerStatusKnown: serverStatusKnown,
		ObservedAt:        time.Now().UTC(),
	}
	if !a.cfg.LegacyDockerComposeAPI && !a.cfg.DisableDockerRuntimeObserve {
		if runtimeStatus, runtimeErr := coolifyDockerRuntimeStatus(ctx, ref, a.cfg.DockerEnv); runtimeErr == nil && runtimeStatus.Known {
			observed.RuntimeKnown = true
			observed.RuntimeRunning = runtimeStatus.Running
			observed.RuntimeActive = runtimeStatus.Active
			observed.RuntimeStatus = runtimeStatus.Status
			if runtimeStatus.Status != "" && (!observed.running() || !runtimeStatus.Running) {
				observed.Status = runtimeStatus.Status
			}
			if runtimeStatus.Running {
				observed.ServerStatus = false
				observed.ServerStatusKnown = false
			}
		}
	}
	return observed, nil
}
