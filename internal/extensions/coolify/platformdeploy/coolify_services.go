package platformdeploy

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/kombifyio/stackkits/internal/deploymentcontract"
)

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

func firstDeploymentID(payload map[string]any) string {
	items, _ := payload["deployments"].([]any)
	if len(items) == 0 {
		return ""
	}
	first, _ := items[0].(map[string]any)
	return firstString(first, "deployment_uuid", "uuid", "id")
}
