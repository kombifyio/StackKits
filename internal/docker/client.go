// Package docker provides Docker operations for StackKits.
package docker

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"sync/atomic"
	"time"
)

// containerNameRegex validates Docker container/network/volume names
var (
	containerNameRegex  = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_.-]*$`)
	containerHexIDRegex = regexp.MustCompile(`^[a-f0-9]{12,64}$`)
)

// validateName validates a Docker resource name (container, network, volume)
func validateName(name string) error {
	if name == "" {
		return fmt.Errorf("name cannot be empty")
	}
	if len(name) > 255 {
		return fmt.Errorf("name too long (max 255 characters)")
	}
	if !containerNameRegex.MatchString(name) {
		return fmt.Errorf("invalid name: must match [a-zA-Z0-9][a-zA-Z0-9_.-]*")
	}
	return nil
}

// validateNameOrID validates a container name or ID (allows hex IDs)
func validateNameOrID(nameOrID string) error {
	if nameOrID == "" {
		return fmt.Errorf("name or ID cannot be empty")
	}
	// Allow hex container IDs (64 char) or short IDs (12 char)
	if containerHexIDRegex.MatchString(nameOrID) {
		return nil
	}
	return validateName(nameOrID)
}

// Client handles Docker operations
type Client struct {
	binary    string
	timeout   time.Duration
	env       []string
	localOnly bool
}

// ClientOption configures the Docker client
type ClientOption func(*Client)

// WithTimeout sets the operation timeout
func WithTimeout(timeout time.Duration) ClientOption {
	return func(c *Client) {
		c.timeout = timeout
	}
}

// WithEnv adds Docker transport environment entries (for example DOCKER_HOST
// and DOCKER_SSH_COMMAND) without mutating the process environment. This is
// used by managed-runtime verification to inspect the same remote host that a
// rollout targeted.
func WithEnv(values ...string) ClientOption {
	return func(c *Client) {
		c.env = append([]string(nil), values...)
	}
}

// NewClient creates a new Docker client
func NewClient(opts ...ClientOption) *Client {
	c := &Client{
		binary:  "docker",
		timeout: 30 * time.Second,
	}
	for _, opt := range opts {
		opt(c)
	}
	return c
}

// NewLocalClient creates a Docker CLI client that cannot follow process or
// option-provided remote daemon configuration. Every command binds the
// platform's canonical local socket/named pipe explicitly.
func NewLocalClient(opts ...ClientOption) *Client {
	c := NewClient(opts...)
	c.localOnly = true
	return c
}

func (c *Client) command(ctx context.Context, args ...string) *exec.Cmd {
	if c.localOnly {
		args = append([]string{"--host", localDockerEndpoint()}, args...)
	}
	cmd := exec.CommandContext(ctx, c.binary, args...) // #nosec G204 -- binary path is set at construction, not from user input
	environment := append(os.Environ(), c.env...)
	if c.localOnly {
		environment = environmentWithoutDockerTransport(environment)
	}
	if len(c.env) > 0 || c.localOnly {
		cmd.Env = environment
	}
	return cmd
}

func localDockerEndpoint() string {
	if runtime.GOOS == "windows" {
		return "npipe:////./pipe/docker_engine"
	}
	return "unix:///var/run/docker.sock"
}

var dockerTransportEnvironment = []string{
	"DOCKER_HOST",
	"DOCKER_CONTEXT",
	"DOCKER_TLS",
	"DOCKER_TLS_VERIFY",
	"DOCKER_CERT_PATH",
	"DOCKER_SSH_COMMAND",
	"DOCKER_SSH_CONFIG",
}

func environmentWithoutDockerTransport(environment []string) []string {
	filtered := make([]string, 0, len(environment))
	for _, entry := range environment {
		key, _, _ := strings.Cut(entry, "=")
		if slices.Contains(dockerTransportEnvironment, strings.ToUpper(key)) {
			continue
		}
		filtered = append(filtered, entry)
	}
	return filtered
}

// IsInstalled checks if Docker is installed
func (c *Client) IsInstalled() bool {
	_, err := exec.LookPath(c.binary)
	return err == nil
}

// Version returns the Docker version
func (c *Client) Version(ctx context.Context) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, c.timeout)
	defer cancel()

	cmd := c.command(ctx, "version", "--format", "{{.Server.Version}}")
	output, err := cmd.Output()
	if err != nil {
		return "", fmt.Errorf("failed to get Docker version: %w", err)
	}

	return strings.TrimSpace(string(output)), nil
}

// IsRunning checks if Docker daemon is running
func (c *Client) IsRunning(ctx context.Context) bool {
	ctx, cancel := context.WithTimeout(ctx, c.timeout)
	defer cancel()

	cmd := c.command(ctx, "info")
	return cmd.Run() == nil
}

// ErrCommandBoundEnded reports that a Docker CLI call was killed because its
// own bounded context ended. The CLI's "signal: killed" is then
// indistinguishable from a kill from outside the process, and the daemon may
// still apply the request after the CLI is gone, so the outcome is unknown:
// callers observe the resulting state and never repeat the request blindly.
var ErrCommandBoundEnded = errors.New("Docker CLI stopped at its time bound; daemon outcome unknown")

// errOwnCommandBound is the cause of a CLI call's own bound, so that bound
// stays distinguishable from a parent deadline or cancellation.
var errOwnCommandBound = errors.New("Docker CLI call reached its own bound")

// boundedCommand prepares one CLI call under the client's own bound. The
// returned report is true only when this call's own bound, not a parent
// context, ended it and this process then killed the still-running CLI, which
// died by that kill. A normal exit (also one whose output stays open), a call
// cancelled before launch, a parent cancellation and a kill from elsewhere all
// report false and keep their own error.
func (c *Client) boundedCommand(parent context.Context, args ...string) (*exec.Cmd, func() bool, context.CancelFunc) {
	ctx, cancel := context.WithTimeoutCause(parent, c.timeout, errOwnCommandBound)
	cmd := c.command(ctx, args...)
	var killed atomic.Bool
	cmd.Cancel = func() error {
		own := context.Cause(ctx) == errOwnCommandBound
		err := cmd.Process.Kill()
		if own && err == nil {
			killed.Store(true)
		}
		return err
	}
	report := func() bool {
		if !killed.Load() || cmd.ProcessState == nil {
			return false
		}
		// Unix reports a signal death as exit code -1; Windows terminates
		// with a code, so the successful own kill is the evidence there.
		return cmd.ProcessState.ExitCode() == -1 || runtime.GOOS == "windows"
	}
	return cmd, report, cancel
}

// validateImageName validates a Docker image name
// Supports formats: name, name:tag, registry/name, registry/name:tag, name@sha256:digest
var imageNameRegex = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_./@:-]*$`)

func validateImageName(image string) error {
	if image == "" {
		return fmt.Errorf("image name cannot be empty")
	}
	if len(image) > 512 {
		return fmt.Errorf("image name too long (max 512 characters)")
	}
	if !imageNameRegex.MatchString(image) {
		return fmt.Errorf("invalid image name format")
	}
	return nil
}

// CanRunContainers tests whether the Docker daemon can actually create containers.
// On some VPS (OpenVZ/LXC), Docker installs and the daemon starts, but the kernel
// blocks container creation (unshare/namespace errors).
func (c *Client) CanRunContainers(ctx context.Context) bool {
	ctx, cancel := context.WithTimeout(ctx, 60*time.Second)
	defer cancel()

	cmd := c.command(ctx, "run", "--rm", "busybox", "true")
	return cmd.Run() == nil
}
