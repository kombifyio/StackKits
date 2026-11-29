package platformdeploy

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"gopkg.in/yaml.v3"

	"github.com/kombifyio/stackkits/internal/deploymentcontract"
)

// CoolifyAdapter deploys generated compose bundles through Coolify's API.
// Coolify authenticates with bearer tokens.
type CoolifyAdapter struct {
	client apiClient
	cfg    HTTPConfig
}

type coolifyObserveLoopState struct {
	lastStatuses             map[int]coolifyObservedStatus
	lastErrors               map[int]error
	lastStartRequests        map[int]time.Time
	lastRuntimeStartRequests map[int]time.Time
	runtimeRunningSince      map[int]time.Time
}

var (
	coolifyStatusPollInterval     = 2 * time.Second
	coolifyStatusTimeout          = 10 * time.Minute
	coolifyServiceReadyPoll       = 500 * time.Millisecond
	coolifyServiceReadyTimeout    = 30 * time.Second
	coolifyAPIReadyPoll           = 2 * time.Second
	coolifyAPIReadyTimeout        = 2 * time.Minute
	coolifyStartReconcileInterval = 15 * time.Second
	coolifyDockerRuntimeTimeout   = 5 * time.Second
	coolifyDockerRuntimeStableFor = 30 * time.Second
	coolifyDockerRuntimeStatus    = inspectCoolifyDockerRuntimeStatus
	coolifyServiceRuntimeStart    = startCoolifyServiceRuntime
)

func NewCoolifyAdapter(cfg HTTPConfig) *CoolifyAdapter {
	return &CoolifyAdapter{
		client: apiClient{cfg: cfg, authMode: authBearer},
		cfg:    cfg,
	}
}

type CoolifyProject struct {
	UUID string `json:"uuid"`
	Name string `json:"name"`
}

func (a *CoolifyAdapter) Projects(ctx context.Context) ([]CoolifyProject, error) {
	var projects []CoolifyProject
	_, _, err := a.client.getJSON(ctx, "/api/v1/projects", &projects)
	return projects, err
}

func (a *CoolifyAdapter) CreateProject(ctx context.Context, name string) (string, error) {
	var created map[string]any
	if _, _, err := a.client.postJSON(ctx, "/api/v1/projects", map[string]string{"name": name}, &created); err != nil {
		return "", err
	}
	id := firstString(created, "uuid")
	if id == "" {
		return "", errors.New("Coolify project creation returned no identity; inspect before retrying")
	}
	return id, nil
}

// ProjectHasServices resolves only a retained project identity. It detects
// uncertain service creation before another mutation can duplicate a workload.
func (a *CoolifyAdapter) ProjectHasServices(ctx context.Context, id string) (bool, error) {
	var project struct {
		UUID         string `json:"uuid"`
		Environments []struct {
			UUID string `json:"uuid"`
		} `json:"environments"`
	}
	if _, _, err := a.client.getJSON(ctx, "/api/v1/projects/"+url.PathEscape(id), &project); err != nil {
		return false, err
	}
	if project.UUID != id {
		return false, errors.New("Coolify project readback differs from node custody")
	}
	if project.Environments == nil {
		return false, errors.New("Coolify project readback has no environment graph")
	}
	for _, environment := range project.Environments {
		if environment.UUID == "" {
			return false, errors.New("Coolify environment readback has no identity")
		}
		var resources struct {
			UUID     string            `json:"uuid"`
			Services []json.RawMessage `json:"services"`
		}
		if _, _, err := a.client.getJSON(ctx, "/api/v1/projects/"+url.PathEscape(id)+"/"+url.PathEscape(environment.UUID), &resources); err != nil {
			return false, err
		}
		if resources.UUID != environment.UUID || resources.Services == nil {
			return false, errors.New("Coolify project readback has no service graph")
		}
		if len(resources.Services) != 0 {
			return true, nil
		}
	}
	return false, nil
}

func (a *CoolifyAdapter) BootstrapProviderName() string {
	return "coolify"
}

func (a *CoolifyAdapter) BootstrapCapabilities() []BootstrapCapability {
	return []BootstrapCapability{
		BootstrapCapabilityProxyRouting,
		BootstrapCapabilityAPIAccess,
		BootstrapCapabilityTeamManagement,
		BootstrapCapabilityBackups,
		BootstrapCapabilitySecrets,
		BootstrapCapabilityHealthchecks,
		BootstrapCapabilityServiceHandoff,
	}
}

func (a *CoolifyAdapter) WaitReady(ctx context.Context) error {
	if !a.cfg.WaitForReadiness {
		return nil
	}
	timeout := coolifyAPIReadyTimeout
	if timeout <= 0 {
		timeout = 2 * time.Minute
	}
	poll := coolifyAPIReadyPoll
	if poll <= 0 {
		poll = 2 * time.Second
	}

	deadline := time.Now().Add(timeout)
	var lastErr error
	for {
		if _, _, err := a.client.getJSON(ctx, "/api/v1/health", nil); err == nil {
			return nil
		} else {
			lastErr = err
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("coolify API did not become ready after %s: %w", timeout, lastErr)
		}
		sleep := poll
		if remaining := time.Until(deadline); remaining < sleep {
			sleep = remaining
		}
		if sleep <= 0 {
			continue
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(sleep):
		}
	}
}

func (a *CoolifyAdapter) ApplyCompose(ctx context.Context, manifest deploymentcontract.AppManifest) (deploymentcontract.DeploymentRef, error) {
	ref, err := a.UpsertCompose(ctx, manifest)
	if err != nil {
		return deploymentcontract.DeploymentRef{}, err
	}
	ref.ServiceNames = composeLongRunningServiceNames(manifest.ComposeYAML)
	ref.ComposeYAML = normalizeComposeYAML(manifest.ComposeYAML)
	if !a.cfg.LegacyDockerComposeAPI {
		if err := a.waitForServiceResources(ctx, ref, manifest); err != nil {
			return ref, err
		}
	}
	deploymentID, err := a.Deploy(ctx, ref)
	if err != nil {
		return ref, err
	}
	ref.DeploymentID = deploymentID
	ref.LastDeployed = time.Now().UTC()
	return ref, nil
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

func (a *CoolifyAdapter) UpsertCompose(ctx context.Context, manifest deploymentcontract.AppManifest) (deploymentcontract.DeploymentRef, error) {
	if a.cfg.LegacyDockerComposeAPI {
		return a.upsertLegacyDockerCompose(ctx, manifest)
	}

	payload := coolifyServicePayload(manifest, a.cfg)

	var created map[string]any
	status, body, err := a.client.postJSON(ctx, "/api/v1/services", payload, &created)
	if err != nil {
		if status != http.StatusConflict {
			return deploymentcontract.DeploymentRef{}, fmt.Errorf("coolify service create %q: %w", manifest.Name, err)
		}
		return a.updateConflictingService(ctx, manifest, payload, body, "service")
	}
	uuid := firstString(created, "uuid", "id")
	if uuid == "" {
		uuid = manifest.Name
	}
	return deploymentcontract.DeploymentRef{Platform: manifest.ManagedBy, AppName: manifest.Name, ExternalID: uuid}, nil
}

func (a *CoolifyAdapter) upsertLegacyDockerCompose(ctx context.Context, manifest deploymentcontract.AppManifest) (deploymentcontract.DeploymentRef, error) {
	payload := map[string]any{
		"name":               manifest.Name,
		"description":        "Managed by StackKit",
		"docker_compose_raw": normalizeComposeYAML(manifest.ComposeYAML),
		"instant_deploy":     false,
	}
	if a.cfg.ProjectUUID != "" {
		payload["project_uuid"] = a.cfg.ProjectUUID
	}
	if a.cfg.ServerID != "" {
		payload["server_uuid"] = a.cfg.ServerID
	}
	if a.cfg.EnvironmentUUID != "" {
		payload["environment_uuid"] = a.cfg.EnvironmentUUID
	}
	if a.cfg.EnvironmentID != "" {
		payload["environment_name"] = a.cfg.EnvironmentID
	}
	if a.cfg.DestinationUUID != "" {
		payload["destination_uuid"] = a.cfg.DestinationUUID
	}

	var created map[string]any
	status, body, err := a.client.postJSON(ctx, "/api/v1/applications/dockercompose", payload, &created)
	if err != nil {
		if status != http.StatusConflict {
			return deploymentcontract.DeploymentRef{}, fmt.Errorf("coolify compose app create %q: %w", manifest.Name, err)
		}
		return a.updateConflictingService(ctx, manifest, payload, body, "compose app")
	}
	uuid := firstString(created, "uuid", "id")
	if uuid == "" {
		uuid = manifest.Name
	}
	return deploymentcontract.DeploymentRef{Platform: manifest.ManagedBy, AppName: manifest.Name, ExternalID: uuid}, nil
}

func (a *CoolifyAdapter) updateConflictingService(ctx context.Context, manifest deploymentcontract.AppManifest, payload map[string]any, body []byte, label string) (deploymentcontract.DeploymentRef, error) {
	uuid := idFromBody(body)
	if uuid == "" {
		return deploymentcontract.DeploymentRef{}, fmt.Errorf("coolify %s create conflict %q did not include uuid", label, manifest.Name)
	}
	if !a.cfg.LegacyDockerComposeAPI {
		return a.UpdateCompose(ctx, deploymentcontract.DeploymentRef{Platform: manifest.ManagedBy, AppName: manifest.Name, ExternalID: uuid}, manifest)
	}
	var updated map[string]any
	if _, _, updateErr := a.client.doJSON(ctx, http.MethodPatch, "/api/v1/services/"+url.PathEscape(uuid), payload, &updated); updateErr != nil {
		return deploymentcontract.DeploymentRef{}, fmt.Errorf("coolify %s update %q: %w", label, manifest.Name, updateErr)
	}
	if id := firstString(updated, "uuid", "id"); id != "" {
		uuid = id
	}
	return deploymentcontract.DeploymentRef{Platform: manifest.ManagedBy, AppName: manifest.Name, ExternalID: uuid}, nil
}

// UpdateCompose repairs an existing service through its retained deployment
// reference. Placement belongs to creation; the service PATCH contract rejects
// project, environment and server fields and must not create another identity.
func (a *CoolifyAdapter) UpdateCompose(ctx context.Context, ref deploymentcontract.DeploymentRef, manifest deploymentcontract.AppManifest) (deploymentcontract.DeploymentRef, error) {
	if a.cfg.LegacyDockerComposeAPI {
		return ref, errors.New("Coolify service updates require the service API, not the legacy application API")
	}
	if strings.TrimSpace(ref.ExternalID) == "" || ref.Platform != "coolify" ||
		manifest.ManagedBy != "coolify" || ref.AppName != manifest.Name || strings.TrimSpace(manifest.ComposeYAML) == "" {
		return ref, errors.New("Coolify service update requires its exact deployment reference and application bundle")
	}
	var updated map[string]any
	payload := coolifyServicePayload(manifest, HTTPConfig{})
	if _, _, err := a.client.doJSON(ctx, http.MethodPatch, "/api/v1/services/"+url.PathEscape(ref.ExternalID), payload, &updated); err != nil {
		return ref, fmt.Errorf("coolify service update %q: %w", ref.AppName, err)
	}
	if id := firstString(updated, "uuid", "id"); id != "" && id != ref.ExternalID {
		return ref, errors.New("Coolify service update returned a different deployment identity; inspect before retrying")
	}
	ref.ServiceNames = composeLongRunningServiceNames(manifest.ComposeYAML)
	ref.ComposeYAML = normalizeComposeYAML(manifest.ComposeYAML)
	return ref, nil
}

// Redeploy updates an established service without issuing Start to a running service.
func (a *CoolifyAdapter) Redeploy(ctx context.Context, ref deploymentcontract.DeploymentRef) (string, error) {
	if a.cfg.LegacyDockerComposeAPI {
		return a.Deploy(ctx, ref)
	}
	status, err := a.serviceStatus(ctx, ref)
	if err != nil {
		return "", err
	}
	if !status.running() {
		return a.Deploy(ctx, ref)
	}
	var deployed map[string]any
	if _, _, err := a.client.doJSON(ctx, http.MethodPost, "/api/v1/services/"+url.PathEscape(ref.ExternalID)+"/restart", nil, &deployed); err != nil {
		return "", err
	}
	return firstDeploymentID(deployed), nil
}

func (a *CoolifyAdapter) Deploy(ctx context.Context, ref deploymentcontract.DeploymentRef) (string, error) {
	if ref.ExternalID == "" {
		return "", fmt.Errorf("coolify deploy requires external id")
	}
	var deployed map[string]any
	if a.cfg.LegacyDockerComposeAPI {
		path := "/api/v1/deploy?uuid=" + url.QueryEscape(ref.ExternalID)
		if _, _, err := a.client.getJSON(ctx, path, &deployed); err != nil {
			return "", fmt.Errorf("coolify deploy %q: %w", ref.AppName, err)
		}
		return firstDeploymentID(deployed), nil
	}
	path := "/api/v1/services/" + url.PathEscape(ref.ExternalID) + "/start"
	if _, _, err := a.client.doJSON(ctx, http.MethodPost, path, nil, &deployed); err != nil {
		return "", fmt.Errorf("coolify deploy %q: %w", ref.AppName, err)
	}
	return firstDeploymentID(deployed), nil
}

func (a *CoolifyAdapter) waitForServiceResources(ctx context.Context, ref deploymentcontract.DeploymentRef, manifest deploymentcontract.AppManifest) error {
	expected := composeServiceNames(manifest.ComposeYAML)
	if len(expected) == 0 {
		expected = []string{coolifyServiceResourceName(manifest.Name, normalizeComposeYAML(manifest.ComposeYAML))}
	}
	timeout := coolifyServiceReadyTimeout
	if timeout <= 0 {
		timeout = 30 * time.Second
	}
	poll := coolifyServiceReadyPoll
	if poll <= 0 {
		poll = 500 * time.Millisecond
	}
	deadline := time.Now().Add(timeout)
	var lastMissing []string
	for {
		status, err := a.serviceResourceStatus(ctx, ref)
		if err == nil {
			lastMissing = missingServiceResources(expected, status.Resources)
			if len(lastMissing) == 0 {
				return nil
			}
		}
		if time.Now().After(deadline) {
			if err != nil {
				return fmt.Errorf("coolify service %q resources not ready before start after %s: %w", ref.AppName, timeout, err)
			}
			return fmt.Errorf("coolify service %q resources not ready before start after %s; missing: %s", ref.AppName, timeout, strings.Join(lastMissing, ", "))
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(poll):
		}
	}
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

type coolifyDockerRuntimeObservation struct {
	Known   bool
	Running bool
	Active  bool
	Status  string
}

type dockerInspectContainer struct {
	Name   string `json:"Name"`
	Config struct {
		Labels map[string]string `json:"Labels"`
	} `json:"Config"`
	State struct {
		Status  string `json:"Status"`
		Running bool   `json:"Running"`
		Health  *struct {
			Status string `json:"Status"`
		} `json:"Health"`
	} `json:"State"`
}

func inspectCoolifyDockerRuntimeStatus(ctx context.Context, ref deploymentcontract.DeploymentRef, dockerEnv []string) (coolifyDockerRuntimeObservation, error) {
	serviceNames := ref.ServiceNames
	if len(serviceNames) == 0 && strings.TrimSpace(ref.AppName) != "" {
		serviceNames = []string{strings.TrimSpace(ref.AppName)}
	}
	if strings.TrimSpace(ref.ExternalID) == "" || len(serviceNames) == 0 {
		return coolifyDockerRuntimeObservation{}, nil
	}

	timeout := coolifyDockerRuntimeTimeout
	if timeout <= 0 {
		timeout = 5 * time.Second
	}
	dockerCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	idsCmd := exec.CommandContext(dockerCtx, "docker", "ps", "-aq", "--filter", "label=com.docker.compose.project="+ref.ExternalID) // #nosec G204
	idsCmd.Env = dockerCommandEnv(dockerEnv)
	idsOutput, err := idsCmd.Output()
	if err != nil {
		return coolifyDockerRuntimeObservation{}, err
	}
	ids := strings.Fields(string(idsOutput))
	if len(ids) == 0 {
		return coolifyDockerRuntimeObservation{Known: true, Status: "docker:missing containers"}, nil
	}

	args := append([]string{"inspect"}, ids...)
	inspectCmd := exec.CommandContext(dockerCtx, "docker", args...) // #nosec G204
	inspectCmd.Env = dockerCommandEnv(dockerEnv)
	inspectOutput, err := inspectCmd.Output()
	if err != nil {
		return coolifyDockerRuntimeObservation{}, err
	}
	var containers []dockerInspectContainer
	if err := json.NewDecoder(bytes.NewReader(inspectOutput)).Decode(&containers); err != nil {
		return coolifyDockerRuntimeObservation{}, fmt.Errorf("decode docker inspect status: %w", err)
	}
	return coolifyDockerRuntimeForServices(serviceNames, containers), nil
}

func startCoolifyServiceRuntime(ctx context.Context, ref deploymentcontract.DeploymentRef, dockerEnv []string) error {
	composePath, err := coolifyServiceComposePath(ref.ExternalID)
	if err != nil {
		return err
	}
	startComposePath, cleanup, err := coolifyServiceRuntimeComposeFile(ref, composePath)
	if err != nil {
		return err
	}
	defer cleanup()
	timeout := coolifyStatusPollInterval
	if timeout <= 0 {
		timeout = 2 * time.Second
	}
	if timeout < 2*time.Minute {
		timeout = 2 * time.Minute
	}
	startCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	cmd := exec.CommandContext(startCtx, "docker", coolifyServiceRuntimeStartArgs(startComposePath, ref)...) // #nosec G204
	cmd.Env = dockerCommandEnv(dockerEnv)
	output, err := cmd.CombinedOutput()
	if err != nil {
		return fmt.Errorf("docker compose up %s: %w: %s", ref.ExternalID, err, strings.TrimSpace(string(output)))
	}
	return nil
}

func coolifyServiceRuntimeComposeFile(ref deploymentcontract.DeploymentRef, composePath string) (string, func(), error) {
	if _, err := os.Stat(composePath); err == nil {
		return composePath, func() {}, nil
	} else if !errors.Is(err, os.ErrNotExist) {
		return "", func() {}, fmt.Errorf("stat coolify service compose %s: %w", composePath, err)
	}

	compose := normalizeComposeYAML(ref.ComposeYAML)
	if strings.TrimSpace(compose) == "" {
		return "", func() {}, fmt.Errorf("coolify service compose %s is missing and no compose yaml fallback is available", composePath)
	}
	temp, err := os.CreateTemp("", "stackkit-coolify-"+coolifyRuntimeSafeName(ref.ExternalID)+"-*.compose.yaml")
	if err != nil {
		return "", func() {}, fmt.Errorf("create coolify compose fallback: %w", err)
	}
	cleanup := func() {
		_ = os.Remove(temp.Name())
	}
	if _, err := temp.WriteString(compose); err != nil {
		_ = temp.Close()
		cleanup()
		return "", func() {}, fmt.Errorf("write coolify compose fallback: %w", err)
	}
	if err := temp.Close(); err != nil {
		cleanup()
		return "", func() {}, fmt.Errorf("close coolify compose fallback: %w", err)
	}
	return temp.Name(), cleanup, nil
}

func coolifyRuntimeSafeName(value string) string {
	value = strings.TrimSpace(value)
	if value == "" {
		return "service"
	}
	var b strings.Builder
	for _, r := range value {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '-' || r == '_' {
			b.WriteRune(r)
			continue
		}
		b.WriteByte('-')
	}
	if b.Len() == 0 {
		return "service"
	}
	return b.String()
}

func coolifyServiceRuntimeStartArgs(composePath string, ref deploymentcontract.DeploymentRef) []string {
	args := []string{"compose", "-p", ref.ExternalID, "-f", composePath, "up", "-d", "--no-recreate"}
	for _, serviceName := range ref.ServiceNames {
		serviceName = strings.TrimSpace(serviceName)
		if serviceName != "" {
			args = append(args, serviceName)
		}
	}
	return args
}

func dockerCommandEnv(extra []string) []string {
	if len(extra) == 0 {
		return nil
	}
	return append(os.Environ(), extra...)
}

func coolifyServiceComposePath(externalID string) (string, error) {
	externalID = strings.TrimSpace(externalID)
	if externalID == "" || strings.ContainsAny(externalID, `/\`) || externalID == "." || externalID == ".." {
		return "", fmt.Errorf("invalid coolify service external id %q", externalID)
	}
	return filepath.Join("/data/coolify/services", externalID, "docker-compose.yml"), nil
}

func coolifyDockerRuntimeForServices(serviceNames []string, containers []dockerInspectContainer) coolifyDockerRuntimeObservation {
	waiting := make([]string, 0)
	active := false
	for _, serviceName := range serviceNames {
		serviceName = strings.TrimSpace(serviceName)
		if serviceName == "" {
			continue
		}
		matched := false
		serviceRunning := false
		serviceActive := false
		lastState := "missing"
		for _, container := range containers {
			if container.Config.Labels["com.docker.compose.service"] != serviceName {
				continue
			}
			matched = true
			state := dockerContainerStateText(container)
			lastState = state
			if dockerContainerActive(container) {
				serviceActive = true
			}
			if dockerContainerReady(container) {
				serviceRunning = true
				break
			}
		}
		if serviceRunning {
			active = true
			continue
		}
		if serviceActive {
			active = true
		}
		if !matched {
			waiting = append(waiting, serviceName+"=missing")
			continue
		}
		waiting = append(waiting, serviceName+"="+lastState)
	}
	if len(waiting) == 0 {
		return coolifyDockerRuntimeObservation{Known: true, Running: true, Active: true, Status: "docker:running"}
	}
	return coolifyDockerRuntimeObservation{Known: true, Active: active, Status: "docker:waiting " + strings.Join(waiting, ", ")}
}

func dockerContainerReady(container dockerInspectContainer) bool {
	if !strings.EqualFold(container.State.Status, "running") || !container.State.Running {
		return false
	}
	if container.State.Health == nil {
		return true
	}
	return strings.EqualFold(strings.TrimSpace(container.State.Health.Status), "healthy")
}

func dockerContainerActive(container dockerInspectContainer) bool {
	return strings.EqualFold(container.State.Status, "running") && container.State.Running
}

func dockerContainerStateText(container dockerInspectContainer) string {
	state := strings.TrimSpace(container.State.Status)
	if state == "" {
		state = "unknown"
	}
	if container.State.Health != nil && strings.TrimSpace(container.State.Health.Status) != "" {
		state += "(" + strings.TrimSpace(container.State.Health.Status) + ")"
	}
	return state
}

type coolifyServiceResourceStatus struct {
	coolifyObservedStatus
	Resources map[string]struct{}
}

func (a *CoolifyAdapter) serviceResourceStatus(ctx context.Context, ref deploymentcontract.DeploymentRef) (coolifyServiceResourceStatus, error) {
	path := "/api/v1/services/" + url.PathEscape(ref.ExternalID)
	var payload map[string]any
	if _, _, err := a.client.getJSON(ctx, path, &payload); err != nil {
		return coolifyServiceResourceStatus{}, fmt.Errorf("coolify status %q: %w", ref.AppName, err)
	}
	status := firstString(payload, "status", "application_status", "human_status")
	serverStatus, serverStatusKnown := payload["server_status"].(bool)
	if status == "" && serverStatusKnown {
		status = fmt.Sprintf("server:%t", serverStatus)
	}
	return coolifyServiceResourceStatus{
		coolifyObservedStatus: coolifyObservedStatus{
			Status:            status,
			ServerStatus:      serverStatus,
			ServerStatusKnown: serverStatusKnown,
			ObservedAt:        time.Now().UTC(),
		},
		Resources: coolifyServiceResourceNames(payload),
	}, nil
}

func (a *CoolifyAdapter) Delete(ctx context.Context, ref deploymentcontract.DeploymentRef) error {
	if ref.ExternalID == "" {
		return fmt.Errorf("coolify delete requires external id")
	}
	path := "/api/v1/services/" + url.PathEscape(ref.ExternalID)
	if a.cfg.LegacyDockerComposeAPI {
		path = "/api/v1/applications/" + url.PathEscape(ref.ExternalID)
	}
	if _, _, err := a.client.doJSON(ctx, "DELETE", path, nil, nil); err != nil {
		return fmt.Errorf("coolify delete %q: %w", ref.AppName, err)
	}
	return nil
}

// DeleteServiceKeepingData deletes one service and its stored configuration.
// Coolify keeps its volumes, networks and unrelated Docker resources; the
// caller owns the data disposition of the volumes it created.
func (a *CoolifyAdapter) DeleteServiceKeepingData(ctx context.Context, ref deploymentcontract.DeploymentRef) error {
	if ref.ExternalID == "" || a.cfg.LegacyDockerComposeAPI {
		return fmt.Errorf("coolify service delete requires an exact service id")
	}
	path := "/api/v1/services/" + url.PathEscape(ref.ExternalID) +
		"?delete_configurations=true&delete_volumes=false&docker_cleanup=false&delete_connected_networks=false"
	if _, _, err := a.client.doJSON(ctx, "DELETE", path, nil, nil); err != nil {
		return fmt.Errorf("coolify delete %q: %w", ref.AppName, err)
	}
	return nil
}

// ServiceAbsent is true only when the exact service id positively returns
// 404; transport or authorization failures never read as absence.
func (a *CoolifyAdapter) ServiceAbsent(ctx context.Context, ref deploymentcontract.DeploymentRef) (bool, error) {
	if ref.ExternalID == "" {
		return false, fmt.Errorf("coolify service lookup requires an exact service id")
	}
	status, _, err := a.client.getJSON(ctx, "/api/v1/services/"+url.PathEscape(ref.ExternalID), nil)
	if status == http.StatusNotFound {
		return true, nil
	}
	return false, err
}

func coolifyServicePayload(manifest deploymentcontract.AppManifest, cfg HTTPConfig) map[string]any {
	compose := normalizeComposeYAML(manifest.ComposeYAML)
	resourceName := coolifyServiceResourceName(manifest.Name, compose)
	payload := map[string]any{
		"name":                              resourceName,
		"description":                       "Managed by StackKit",
		"docker_compose_raw":                base64.StdEncoding.EncodeToString([]byte(compose)),
		"instant_deploy":                    false,
		"is_container_label_escape_enabled": true,
	}
	if cfg.ProjectUUID != "" {
		payload["project_uuid"] = cfg.ProjectUUID
	}
	if cfg.ServerID != "" {
		payload["server_uuid"] = cfg.ServerID
	}
	if cfg.EnvironmentUUID != "" {
		payload["environment_uuid"] = cfg.EnvironmentUUID
	}
	if cfg.EnvironmentID != "" {
		payload["environment_name"] = cfg.EnvironmentID
	}
	if cfg.DestinationUUID != "" {
		payload["destination_uuid"] = cfg.DestinationUUID
	}
	if route := coolifyServiceRoute(manifest); route != "" {
		payload["urls"] = []map[string]string{{
			"name": resourceName,
			"url":  route,
		}}
	}
	return payload
}

func coolifyServiceResourceName(appName, compose string) string {
	firstService, appNameExists := firstComposeServiceName(compose, appName)
	if appNameExists || firstService == "" {
		return appName
	}
	return firstService
}

func firstComposeServiceName(compose, appName string) (string, bool) {
	var root yaml.Node
	if err := yaml.Unmarshal([]byte(compose), &root); err != nil || len(root.Content) == 0 {
		return "", false
	}
	doc := root.Content[0]
	if doc.Kind != yaml.MappingNode {
		return "", false
	}
	for i := 0; i+1 < len(doc.Content); i += 2 {
		if doc.Content[i].Value != "services" {
			continue
		}
		services := doc.Content[i+1]
		if services.Kind != yaml.MappingNode || len(services.Content) == 0 {
			return "", false
		}
		first := ""
		for j := 0; j+1 < len(services.Content); j += 2 {
			name := services.Content[j].Value
			if first == "" {
				first = name
			}
			if name == appName {
				return first, true
			}
		}
		return first, false
	}
	return "", false
}

func composeServiceNames(compose string) []string {
	return composeServiceNamesMatching(compose, func(string, *yaml.Node) bool {
		return true
	})
}

func composeLongRunningServiceNames(compose string) []string {
	return composeServiceNamesMatching(compose, func(_ string, service *yaml.Node) bool {
		return !composeServiceIsOneShot(service)
	})
}

func composeServiceNamesMatching(compose string, include func(string, *yaml.Node) bool) []string {
	var root yaml.Node
	if err := yaml.Unmarshal([]byte(normalizeComposeYAML(compose)), &root); err != nil || len(root.Content) == 0 {
		return nil
	}
	doc := root.Content[0]
	if doc.Kind != yaml.MappingNode {
		return nil
	}
	for i := 0; i+1 < len(doc.Content); i += 2 {
		if doc.Content[i].Value != "services" {
			continue
		}
		services := doc.Content[i+1]
		if services.Kind != yaml.MappingNode {
			return nil
		}
		names := make([]string, 0, len(services.Content)/2)
		for j := 0; j+1 < len(services.Content); j += 2 {
			name := strings.TrimSpace(services.Content[j].Value)
			if name != "" && include(name, services.Content[j+1]) {
				names = append(names, name)
			}
		}
		return names
	}
	return nil
}

func composeServiceIsOneShot(service *yaml.Node) bool {
	if service == nil || service.Kind != yaml.MappingNode {
		return false
	}
	for i := 0; i+1 < len(service.Content); i += 2 {
		if service.Content[i].Value != "restart" {
			continue
		}
		value := strings.Trim(strings.ToLower(strings.TrimSpace(service.Content[i+1].Value)), `"'`)
		return value == "no" || value == "false"
	}
	return false
}

func coolifyServiceResourceNames(payload map[string]any) map[string]struct{} {
	resources := make(map[string]struct{})
	for _, key := range []string{"applications", "databases"} {
		items, _ := payload[key].([]any)
		for _, item := range items {
			resource, _ := item.(map[string]any)
			if name := firstString(resource, "name"); name != "" {
				resources[name] = struct{}{}
			}
		}
	}
	return resources
}

func missingServiceResources(expected []string, actual map[string]struct{}) []string {
	missing := make([]string, 0)
	for _, name := range expected {
		if _, ok := actual[name]; !ok {
			missing = append(missing, name)
		}
	}
	return missing
}

func coolifyServiceRoute(manifest deploymentcontract.AppManifest) string {
	route := strings.TrimSpace(manifest.RouteURL)
	if route == "" {
		route = strings.TrimSpace(manifest.URL)
	}
	if route == "" {
		route = strings.TrimSpace(manifest.Host)
	}
	if route == "" {
		return ""
	}
	if !(strings.HasPrefix(route, "http://") || strings.HasPrefix(route, "https://")) {
		route = "https://" + route
	}
	if coolifyRouteHasExplicitPath(route) {
		return ""
	}
	return coolifyRouteWithInternalPort(route, manifest.Port)
}

func coolifyRouteHasExplicitPath(route string) bool {
	parsed, err := url.Parse(route)
	if err != nil {
		return false
	}
	path := strings.TrimSpace(parsed.EscapedPath())
	return path != "" && path != "/"
}

func coolifyRouteWithInternalPort(route string, port int) string {
	if port <= 0 {
		return route
	}
	parsed, err := url.Parse(route)
	if err != nil || parsed.Host == "" || parsed.Port() != "" {
		return route
	}
	if coolifyRoutePortIsDefault(parsed.Scheme, port) {
		return route
	}
	host := parsed.Hostname()
	if host == "" {
		return route
	}
	parsed.Host = net.JoinHostPort(host, strconv.Itoa(port))
	return parsed.String()
}

func coolifyRoutePortIsDefault(scheme string, port int) bool {
	switch strings.ToLower(strings.TrimSpace(scheme)) {
	case "http":
		return port == 80
	case "https":
		return port == 443
	default:
		return false
	}
}

func normalizeComposeYAML(compose string) string {
	compose = strings.ReplaceAll(compose, "\r\n", "\n")
	compose = strings.Trim(compose, "\n")
	lines := strings.Split(compose, "\n")
	minIndent := -1
	for _, line := range lines {
		if strings.TrimSpace(line) == "" {
			continue
		}
		indent := 0
		for indent < len(line) && line[indent] == ' ' {
			indent++
		}
		if minIndent == -1 || indent < minIndent {
			minIndent = indent
		}
	}
	if minIndent > 0 {
		for i, line := range lines {
			if strings.TrimSpace(line) == "" {
				continue
			}
			if len(line) >= minIndent {
				lines[i] = line[minIndent:]
			}
		}
	}
	return strings.TrimSpace(strings.Join(lines, "\n")) + "\n"
}

func firstDeploymentID(payload map[string]any) string {
	items, _ := payload["deployments"].([]any)
	if len(items) == 0 {
		return ""
	}
	first, _ := items[0].(map[string]any)
	return firstString(first, "deployment_uuid", "uuid", "id")
}
