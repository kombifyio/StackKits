package platformdeploy

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/kombifyio/stackkits/internal/deploymentcontract"
)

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
