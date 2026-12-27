package docker

import (
	"bytes"
	"context"
	"fmt"
	"strconv"
	"strings"
	"time"
)

// StopContainer stops one exact container identity. Callers that need
// idempotent quiescence inspect first and only invoke this method while the
// container is still running.
func (c *Client) StopContainer(ctx context.Context, nameOrID string) error {
	if err := validateNameOrID(nameOrID); err != nil {
		return fmt.Errorf("invalid container name/ID: %w", err)
	}
	ctx, cancel := context.WithTimeout(ctx, c.timeout)
	defer cancel()
	cmd := c.command(ctx, "stop", nameOrID)
	output, err := cmd.CombinedOutput()
	if err != nil {
		return fmt.Errorf("failed to stop container %s: %w (%s)", nameOrID, err, strings.TrimSpace(string(output)))
	}
	return nil
}

// StopContainerWithTimeout stops one exact container identity with an
// explicit Docker grace period. StopContainer intentionally retains its
// historical daemon-default behavior for consumers that do not own a cold
// snapshot boundary.
func (c *Client) StopContainerWithTimeout(ctx context.Context, nameOrID string, grace time.Duration) error {
	if err := validateNameOrID(nameOrID); err != nil {
		return fmt.Errorf("invalid container name/ID: %w", err)
	}
	if grace <= 0 {
		return fmt.Errorf("container stop grace must be positive")
	}
	seconds := (grace + time.Second - 1) / time.Second
	timeout := c.timeout
	if minTimeout := grace + 30*time.Second; timeout < minTimeout {
		timeout = minTimeout
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	cmd := c.command(ctx, "stop", "--time", strconv.FormatInt(int64(seconds), 10), nameOrID)
	output, err := cmd.CombinedOutput()
	if err != nil {
		return fmt.Errorf("failed to stop container %s: %w (%s)", nameOrID, err, strings.TrimSpace(string(output)))
	}
	return nil
}

// StartContainer starts one exact container identity. Callers that need
// idempotent restoration inspect first and only invoke this method while the
// container is stopped and was recorded as running before quiescence.
func (c *Client) StartContainer(ctx context.Context, nameOrID string) error {
	if err := validateNameOrID(nameOrID); err != nil {
		return fmt.Errorf("invalid container name/ID: %w", err)
	}
	cmd, ownBoundKill, cancel := c.boundedCommand(ctx, "start", nameOrID)
	defer cancel()
	output, err := cmd.CombinedOutput()
	if err != nil {
		if ownBoundKill() {
			return fmt.Errorf("failed to start container %s: %w (bound %s)", nameOrID, ErrCommandBoundEnded, c.timeout)
		}
		return fmt.Errorf("failed to start container %s: %w (%s)", nameOrID, err, strings.TrimSpace(string(output)))
	}
	return nil
}

// Exec runs a command in a container
func (c *Client) Exec(ctx context.Context, container string, command []string) (string, error) {
	// Validate container name/ID
	if err := validateNameOrID(container); err != nil {
		return "", fmt.Errorf("invalid container name/ID: %w", err)
	}

	ctx, cancel := context.WithTimeout(ctx, c.timeout)
	defer cancel()

	args := append([]string{"exec", container}, command...)
	cmd := c.command(ctx, args...)

	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr

	if err := cmd.Run(); err != nil {
		return "", fmt.Errorf("exec failed: %w: %s", err, stderr.String())
	}

	return stdout.String(), nil
}

// ExecWithStdin runs a command in a container with docker exec's interactive
// stdin enabled. The input is treated as sensitive material: it is never
// copied into argv, inherited environment entries containing it are removed,
// and any command output echoing it is redacted before returning.
func (c *Client) ExecWithStdin(ctx context.Context, container string, command []string, sensitiveInput []byte) (string, error) {
	if err := validateNameOrID(container); err != nil {
		return "", fmt.Errorf("invalid container name/ID: %w", err)
	}

	secrets := sensitiveValues(sensitiveInput)
	for _, secret := range secrets {
		for _, arg := range command {
			if bytes.Contains([]byte(arg), secret) {
				return "", fmt.Errorf("sensitive stdin must not be present in docker exec argv")
			}
		}
	}

	ctx, cancel := context.WithTimeout(ctx, c.timeout)
	defer cancel()

	args := append([]string{"exec", "-i", container}, command...)
	cmd := c.command(ctx, args...)
	cmd.Env = environmentWithoutSecrets(cmd.Environ(), secrets)

	inputCopy := append([]byte(nil), sensitiveInput...)
	defer clear(inputCopy)
	cmd.Stdin = bytes.NewReader(inputCopy)

	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr

	if err := cmd.Run(); err != nil {
		message := redactSensitive(stderr.String(), secrets)
		return redactSensitive(stdout.String(), secrets), fmt.Errorf("exec failed: %w: %s", err, message)
	}

	return redactSensitive(stdout.String(), secrets), nil
}

func sensitiveValues(sensitiveInput []byte) [][]byte {
	whole := bytes.TrimRight(sensitiveInput, "\r\n")
	if len(whole) == 0 {
		return nil
	}
	values := [][]byte{whole}
	for _, line := range bytes.FieldsFunc(whole, func(char rune) bool {
		return char == '\r' || char == '\n'
	}) {
		if len(line) > 0 {
			values = append(values, line)
		}
	}
	return values
}

func environmentWithoutSecrets(environment []string, secrets [][]byte) []string {
	if len(secrets) == 0 {
		return environment
	}
	filtered := make([]string, 0, len(environment))
	for _, entry := range environment {
		containsSecret := false
		for _, secret := range secrets {
			if bytes.Contains([]byte(entry), secret) {
				containsSecret = true
				break
			}
		}
		if !containsSecret {
			filtered = append(filtered, entry)
		}
	}
	return filtered
}

func redactSensitive(value string, secrets [][]byte) string {
	redacted := []byte(value)
	for _, secret := range secrets {
		redacted = bytes.ReplaceAll(redacted, secret, []byte("[REDACTED]"))
	}
	return string(redacted)
}

// Logs returns container logs
func (c *Client) Logs(ctx context.Context, container string, tail int) (string, error) {
	// Validate container name/ID
	if err := validateNameOrID(container); err != nil {
		return "", fmt.Errorf("invalid container name/ID: %w", err)
	}

	ctx, cancel := context.WithTimeout(ctx, c.timeout)
	defer cancel()

	args := []string{"logs", container}
	if tail > 0 {
		args = append(args, "--tail", fmt.Sprintf("%d", tail))
	}

	cmd := c.command(ctx, args...)
	output, err := cmd.CombinedOutput()
	if err != nil {
		return "", fmt.Errorf("failed to get logs: %w", err)
	}

	return string(output), nil
}
