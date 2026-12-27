package docker

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"
)

// NetworkExists checks if a network exists
func (c *Client) NetworkExists(ctx context.Context, name string) bool {
	// Validate network name
	if err := validateName(name); err != nil {
		return false
	}

	ctx, cancel := context.WithTimeout(ctx, c.timeout)
	defer cancel()

	cmd := c.command(ctx, "network", "inspect", name)
	return cmd.Run() == nil
}

// InspectNetwork returns the typed isolation and peer projection for one
// Docker network.
func (c *Client) InspectNetwork(ctx context.Context, name string) (*NetworkInfo, error) {
	if err := validateName(name); err != nil {
		return nil, fmt.Errorf("invalid network name: %w", err)
	}
	ctx, cancel := context.WithTimeout(ctx, c.timeout)
	defer cancel()

	cmd := c.command(ctx, "network", "inspect", name)
	output, err := cmd.Output()
	if err != nil {
		return nil, fmt.Errorf("failed to inspect network: %w", err)
	}
	var networks []NetworkInfo
	if err := json.Unmarshal(output, &networks); err != nil {
		return nil, fmt.Errorf("failed to parse network info: %w", err)
	}
	if len(networks) != 1 {
		return nil, fmt.Errorf("network inspect returned %d records for %s", len(networks), name)
	}
	return &networks[0], nil
}

// VolumeExists checks if a volume exists
func (c *Client) VolumeExists(ctx context.Context, name string) bool {
	// Validate volume name
	if err := validateName(name); err != nil {
		return false
	}

	ctx, cancel := context.WithTimeout(ctx, c.timeout)
	defer cancel()

	cmd := c.command(ctx, "volume", "inspect", name)
	return cmd.Run() == nil
}

// Pull pulls a Docker image with a 10-minute timeout.
func (c *Client) Pull(ctx context.Context, image string) error {
	// Validate image name
	if err := validateImageName(image); err != nil {
		return fmt.Errorf("invalid image name: %w", err)
	}

	ctx, cancel := context.WithTimeout(ctx, 10*time.Minute)
	defer cancel()

	cmd := c.command(ctx, "pull", image)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		errMsg := strings.TrimSpace(stderr.String())
		if errMsg != "" {
			return fmt.Errorf("failed to pull image %s: %w (%s)", image, err, errMsg)
		}
		return fmt.Errorf("failed to pull image %s: %w", image, err)
	}

	return nil
}

// removeResource executes a docker remove command and treats "not found" as success.
func (c *Client) removeResource(ctx context.Context, args []string, resourceType, name string) error {
	ctx, cancel := context.WithTimeout(ctx, c.timeout)
	defer cancel()

	cmd := c.command(ctx, args...)
	output, err := cmd.CombinedOutput()
	if err != nil {
		out := strings.TrimSpace(string(output))
		if strings.Contains(out, "not found") || strings.Contains(out, "No such") {
			return nil // already gone
		}
		return fmt.Errorf("failed to remove %s %s: %w", resourceType, name, err)
	}
	return nil
}

// RemoveContainer force-removes a container (stopped or running).
func (c *Client) RemoveContainer(ctx context.Context, nameOrID string) error {
	if err := validateNameOrID(nameOrID); err != nil {
		return fmt.Errorf("invalid container name/ID: %w", err)
	}
	return c.removeResource(ctx, []string{"rm", "-f", nameOrID}, "container", nameOrID)
}

// RemoveStoppedContainer removes one exact stopped container without Docker's
// force flag. Runtime handoffs use it only after authenticated inspection and
// a graceful stop, so a container that restarted concurrently is refused
// rather than killed.
func (c *Client) RemoveStoppedContainer(ctx context.Context, nameOrID string) error {
	if err := validateNameOrID(nameOrID); err != nil {
		return fmt.Errorf("invalid container name/ID: %w", err)
	}
	return c.removeResource(ctx, []string{"rm", nameOrID}, "stopped container", nameOrID)
}

// RemoveNetwork removes a Docker network by name.
func (c *Client) RemoveNetwork(ctx context.Context, name string) error {
	if err := validateName(name); err != nil {
		return fmt.Errorf("invalid network name: %w", err)
	}
	return c.removeResource(ctx, []string{"network", "rm", name}, "network", name)
}

// RemoveVolume removes a Docker volume by name.
func (c *Client) RemoveVolume(ctx context.Context, name string) error {
	if err := validateName(name); err != nil {
		return fmt.Errorf("invalid volume name: %w", err)
	}
	return c.removeResource(ctx, []string{"volume", "rm", name}, "volume", name)
}

// RemoveImage removes a Docker image by name/tag.
func (c *Client) RemoveImage(ctx context.Context, image string) error {
	if err := validateImageName(image); err != nil {
		return fmt.Errorf("invalid image name: %w", err)
	}

	ctx, cancel := context.WithTimeout(ctx, c.timeout)
	defer cancel()

	cmd := c.command(ctx, "rmi", image)
	output, err := cmd.CombinedOutput()
	if err != nil {
		out := strings.TrimSpace(string(output))
		if strings.Contains(out, "No such image") || strings.Contains(out, "not found") {
			return nil // already gone
		}
		return fmt.Errorf("failed to remove image %s: %w", image, err)
	}
	return nil
}

// listByLabel lists Docker resources of the given type matching a label filter.
func (c *Client) listByLabel(ctx context.Context, resourceType, label string) ([]string, error) {
	ctx, cancel := context.WithTimeout(ctx, c.timeout)
	defer cancel()

	cmd := c.command(ctx, resourceType, "ls",
		"--filter", "label="+label,
		"--format", "{{.Name}}")
	output, err := cmd.Output()
	if err != nil {
		return nil, fmt.Errorf("failed to list %ss: %w", resourceType, err)
	}

	var names []string
	for _, line := range strings.Split(strings.TrimSpace(string(output)), "\n") {
		line = strings.TrimSpace(line)
		if line != "" {
			names = append(names, line)
		}
	}
	return names, nil
}

// ListNetworksByLabel lists Docker networks matching a label filter.
func (c *Client) ListNetworksByLabel(ctx context.Context, label string) ([]string, error) {
	return c.listByLabel(ctx, "network", label)
}

// ListVolumesByLabel lists Docker volumes matching a label filter.
func (c *Client) ListVolumesByLabel(ctx context.Context, label string) ([]string, error) {
	return c.listByLabel(ctx, "volume", label)
}

// Prune removes dangling images and build cache to reclaim disk space.
// Returns the number of bytes reclaimed.
func (c *Client) Prune(ctx context.Context) (int64, error) {
	ctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()

	var reclaimed int64

	// Prune dangling images
	cmd := c.command(ctx, "image", "prune", "-f")
	if output, err := cmd.Output(); err == nil {
		reclaimed += parseReclaimedSpace(string(output))
	}

	// Prune build cache
	cmd = c.command(ctx, "builder", "prune", "-f")
	if output, err := cmd.Output(); err == nil {
		reclaimed += parseReclaimedSpace(string(output))
	}

	return reclaimed, nil
}

// parseReclaimedSpace extracts "Total reclaimed space: X.YMB" from docker prune output.
func parseReclaimedSpace(output string) int64 {
	for _, line := range strings.Split(output, "\n") {
		if !strings.Contains(line, "reclaimed space") {
			continue
		}
		// Format: "Total reclaimed space: 123.4MB" or "... 1.2GB" or "... 456kB"
		parts := strings.Split(line, ":")
		if len(parts) < 2 {
			continue
		}
		sizeStr := strings.TrimSpace(parts[len(parts)-1])
		var value float64
		var unit string
		if _, err := fmt.Sscanf(sizeStr, "%f%s", &value, &unit); err != nil {
			continue
		}
		unit = strings.ToUpper(unit)
		switch {
		case strings.HasPrefix(unit, "G"):
			return int64(value * 1024 * 1024 * 1024)
		case strings.HasPrefix(unit, "M"):
			return int64(value * 1024 * 1024)
		case strings.HasPrefix(unit, "K"):
			return int64(value * 1024)
		case strings.HasPrefix(unit, "B"):
			return int64(value)
		}
	}
	return 0
}
