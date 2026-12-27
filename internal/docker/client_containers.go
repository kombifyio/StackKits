package docker

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/kombifyio/stackkits/pkg/models"
)

const dockerPSFormat = "{{.ID}}\t{{.Names}}\t{{.Image}}\t{{.State}}\t{{.Status}}\t{{.Ports}}"

// ListContainers lists all containers
func (c *Client) ListContainers(ctx context.Context, all bool) ([]ContainerInfo, error) {
	ctx, cancel := context.WithTimeout(ctx, c.timeout)
	defer cancel()

	args := []string{"ps", "--format", dockerPSFormat}
	if all {
		args = []string{"ps", "-a", "--format", dockerPSFormat}
	}

	cmd := c.command(ctx, args...)
	output, err := cmd.Output()
	if err != nil {
		return nil, fmt.Errorf("failed to list containers: %w", err)
	}

	return parseDockerPSOutput(output), nil
}

// InspectContainer inspects a container
func (c *Client) InspectContainer(ctx context.Context, nameOrID string) (*ContainerInfo, error) {
	// Validate input to prevent command injection
	if err := validateNameOrID(nameOrID); err != nil {
		return nil, fmt.Errorf("invalid container name/ID: %w", err)
	}

	cmd, ownBoundKill, cancel := c.boundedCommand(ctx, "inspect", nameOrID)
	defer cancel()
	output, err := cmd.Output()
	if err != nil {
		if ownBoundKill() {
			return nil, fmt.Errorf("failed to inspect container: %w (bound %s)", ErrCommandBoundEnded, c.timeout)
		}
		return nil, fmt.Errorf("failed to inspect container: %w", err)
	}

	var containers []ContainerInfo
	if err := json.Unmarshal(output, &containers); err != nil {
		return nil, fmt.Errorf("failed to parse container info: %w", err)
	}

	if len(containers) == 0 {
		return nil, fmt.Errorf("container not found: %s", nameOrID)
	}

	return &containers[0], nil
}

// ContainerIPAddress returns the first Docker network IP assigned to a
// container. Host-network containers legitimately return an empty string.
func (c *Client) ContainerIPAddress(ctx context.Context, nameOrID string) (string, error) {
	if err := validateNameOrID(nameOrID); err != nil {
		return "", fmt.Errorf("invalid container name/ID: %w", err)
	}

	ctx, cancel := context.WithTimeout(ctx, c.timeout)
	defer cancel()

	cmd := c.command(ctx, "inspect", "--format", "{{range .NetworkSettings.Networks}}{{.IPAddress}}{{end}}", nameOrID)
	output, err := cmd.Output()
	if err != nil {
		return "", fmt.Errorf("failed to inspect container network: %w", err)
	}
	return strings.TrimSpace(string(output)), nil
}

// GetContainerHealth gets the health status of a container
func (c *Client) GetContainerHealth(ctx context.Context, nameOrID string) (models.HealthStatus, error) {
	// Validation happens in InspectContainer
	info, err := c.InspectContainer(ctx, nameOrID)
	if err != nil {
		return models.HealthStatusUnknown, err
	}

	if !info.State.Running {
		return models.HealthStatusUnhealthy, nil
	}

	if info.State.Health == nil {
		return models.HealthStatusNone, nil
	}

	switch info.State.Health.Status {
	case "healthy":
		return models.HealthStatusHealthy, nil
	case "unhealthy":
		return models.HealthStatusUnhealthy, nil
	case "starting":
		return models.HealthStatusStarting, nil
	default:
		return models.HealthStatusNone, nil
	}
}

// GetStackKitContainers returns containers managed by StackKit
func (c *Client) GetStackKitContainers(ctx context.Context) ([]ContainerInfo, error) {
	ctx, cancel := context.WithTimeout(ctx, c.timeout)
	defer cancel()

	// Filter by StackKit label — all resources created by main.tf carry stackkit.layer
	// #nosec G204 -- binary path is set at construction, not from user input
	cmd := c.command(ctx, "ps", "-a",
		"--filter", "label=stackkit.layer",
		"--format", dockerPSFormat)

	output, err := cmd.Output()
	if err != nil {
		// Return empty list — do NOT fall back to listing all containers,
		// which would show non-StackKit containers and confuse users.
		return []ContainerInfo{}, nil
	}

	return parseDockerPSOutput(output), nil
}

// GetContainersByLabel returns all containers carrying an exact Docker label
// filter. Managed platform deployments use compose-project labels, while base
// StackKit services use the stackkit.layer filter above.
func (c *Client) GetContainersByLabel(ctx context.Context, label string) ([]ContainerInfo, error) {
	label = strings.TrimSpace(label)
	if label == "" {
		return nil, fmt.Errorf("container label filter cannot be empty")
	}

	ctx, cancel := context.WithTimeout(ctx, c.timeout)
	defer cancel()

	cmd := c.command(ctx, "ps", "-a", "--filter", "label="+label, "--format", dockerPSFormat)
	output, err := cmd.Output()
	if err != nil {
		return nil, fmt.Errorf("failed to list containers by label: %w", err)
	}
	return parseDockerPSOutput(output), nil
}

// ResolveComposeServiceContainer resolves one running, healthy container by
// the two exact labels Compose owns. Native-v2 lifecycle code uses this instead
// of assuming that a service name is also the runtime container name.
func (c *Client) ResolveComposeServiceContainer(ctx context.Context, project, service string) (*ContainerInfo, error) {
	if err := validateName(project); err != nil {
		return nil, fmt.Errorf("invalid compose project: %w", err)
	}
	if err := validateName(service); err != nil {
		return nil, fmt.Errorf("invalid compose service: %w", err)
	}

	ctx, cancel := context.WithTimeout(ctx, c.timeout)
	defer cancel()

	cmd := c.command(ctx,
		"ps",
		"--filter", "label=com.docker.compose.project="+project,
		"--filter", "label=com.docker.compose.service="+service,
		"--filter", "status=running",
		"--format", "{{.ID}}\t{{.Names}}",
	)
	output, err := cmd.Output()
	if err != nil {
		return nil, fmt.Errorf("resolve compose service container: %w", err)
	}

	var candidates []string
	for _, line := range strings.Split(strings.TrimSpace(string(output)), "\n") {
		fields := strings.SplitN(strings.TrimSpace(line), "\t", 2)
		if len(fields) == 2 && fields[0] != "" && fields[1] != "" {
			candidates = append(candidates, fields[0])
		}
	}
	if len(candidates) != 1 {
		return nil, fmt.Errorf(
			"compose service %s/%s resolved %d running containers; exactly one is required",
			project,
			service,
			len(candidates),
		)
	}

	container, err := c.InspectContainer(ctx, candidates[0])
	if err != nil {
		return nil, fmt.Errorf("inspect compose service %s/%s: %w", project, service, err)
	}
	if !container.State.Running ||
		container.State.Health == nil ||
		container.State.Health.Status != "healthy" {
		return nil, fmt.Errorf("compose service %s/%s is not healthy", project, service)
	}
	return container, nil
}

func parseDockerPSOutput(output []byte) []ContainerInfo {
	var containers []ContainerInfo
	lines := strings.Split(strings.TrimSpace(string(output)), "\n")
	for _, line := range lines {
		if line == "" {
			continue
		}
		fields := strings.SplitN(line, "\t", 6)
		if len(fields) < 5 {
			continue
		}
		containers = append(containers, ContainerInfo{
			ID:    fields[0],
			Name:  fields[1],
			Image: fields[2],
			State: ContainerState{
				Status:  fields[4],
				Running: strings.EqualFold(fields[3], "running"),
			},
		})
	}
	return containers
}
