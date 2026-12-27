package platformdeploy

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"time"

	"github.com/kombifyio/stackkits/internal/deploymentcontract"
)

// CoolifyAdapter deploys generated compose bundles through Coolify's API.
// Coolify authenticates with bearer tokens.
type CoolifyAdapter struct {
	client apiClient
	cfg    HTTPConfig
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
