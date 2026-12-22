// Package terramate provides Terramate execution capabilities for Day 2 operations.
// Terramate enables drift detection, change sets, and orchestrated deployments.
package terramate

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"time"

	"github.com/kombifyio/stackkits/internal/tofu"
)

// Executor handles Terramate command execution
type Executor struct {
	workDir          string
	binary           string
	timeout          time.Duration
	changeDetect     bool
	parallelism      int
	tofuBinary       string
	env              []string
	unsetEnv         map[string]struct{}
	unsetEnvPrefixes []string
}

// ExecutorOption configures the Executor
type ExecutorOption func(*Executor)

// WithWorkDir sets the working directory
func WithWorkDir(dir string) ExecutorOption {
	return func(e *Executor) {
		e.workDir = dir
	}
}

// WithBinary sets the terramate binary path
func WithBinary(binary string) ExecutorOption {
	return func(e *Executor) {
		e.binary = binary
	}
}

// WithTimeout sets the execution timeout
func WithTimeout(timeout time.Duration) ExecutorOption {
	return func(e *Executor) {
		e.timeout = timeout
	}
}

// WithChangeDetection enables Git-based change detection
func WithChangeDetection(enabled bool) ExecutorOption {
	return func(e *Executor) {
		e.changeDetect = enabled
	}
}

// WithTofuBinary sets the OpenTofu binary for terramate run
func WithTofuBinary(binary string) ExecutorOption {
	return func(e *Executor) {
		e.tofuBinary = binary
	}
}

// WithEnv appends environment values for Terramate and the commands it runs.
// Later values win over inherited ones.
func WithEnv(values ...string) ExecutorOption {
	return func(e *Executor) {
		e.env = append(e.env, values...)
	}
}

// WithoutInheritedEnv drops the named variables from the inherited process
// environment before WithEnv values are appended, so no host OpenTofu CLI
// override reaches a stack run.
func WithoutInheritedEnv(names ...string) ExecutorOption {
	return func(e *Executor) {
		if e.unsetEnv == nil {
			e.unsetEnv = make(map[string]struct{}, len(names))
		}
		for _, name := range names {
			e.unsetEnv[name] = struct{}{}
		}
	}
}

// WithoutEnvPrefix removes matching inherited and explicit overrides.
func WithoutEnvPrefix(prefixes ...string) ExecutorOption {
	return func(e *Executor) { e.unsetEnvPrefixes = append(e.unsetEnvPrefixes, prefixes...) }
}

// NewExecutor creates a new Terramate executor
func NewExecutor(opts ...ExecutorOption) *Executor {
	e := &Executor{
		workDir:      ".",
		binary:       DefaultBinary(),
		timeout:      14 * time.Minute,
		changeDetect: true,
		parallelism:  1,
		tofuBinary:   tofu.DefaultBinary(),
	}

	for _, opt := range opts {
		opt(e)
	}

	return e
}

// BinaryName returns the Terramate executable name for the current platform.
func BinaryName() string {
	if runtime.GOOS == "windows" {
		return "terramate.exe"
	}
	return "terramate"
}

// PackagedBinaryPath returns the StackKit-packaged Terramate binary path.
// It intentionally does not fall back to PATH: advanced mode must prove the
// StackKit release package contains its own lifecycle toolchain.
func PackagedBinaryPath() (string, bool) {
	if override := os.Getenv("STACKKIT_TERRAMATE_BINARY"); override != "" {
		return override, fileExists(override)
	}

	exePath, err := os.Executable()
	if err != nil || exePath == "" {
		return "", false
	}

	exeDir := filepath.Dir(exePath)
	for _, candidate := range []string{
		filepath.Join(exeDir, BinaryName()),
		filepath.Join(exeDir, "bin", BinaryName()),
	} {
		if fileExists(candidate) {
			return candidate, true
		}
	}

	return "", false
}

// DefaultBinary resolves the Terramate binary used by regular execution.
// Missing release packaging resolves to an impossible path so host PATH cannot
// mask an incomplete StackKit package.
func DefaultBinary() string {
	if path, ok := PackagedBinaryPath(); ok {
		return path
	}
	return filepath.Join(".stackkit-missing-packaged-terramate", BinaryName())
}

func fileExists(path string) bool {
	_, err := exec.LookPath(path)
	return err == nil
}

// Result represents the result of a terramate command
type Result struct {
	Success  bool          `json:"success"`
	ExitCode int           `json:"exitCode"`
	Stdout   string        `json:"stdout"`
	Stderr   string        `json:"stderr"`
	Duration time.Duration `json:"duration"`
}

// DriftResult represents the result of drift detection
type DriftResult struct {
	HasDrift  bool          `json:"hasDrift"`
	Stacks    []StackDrift  `json:"stacks"`
	CheckedAt time.Time     `json:"checkedAt"`
	Duration  time.Duration `json:"duration"`
}

// StackDrift represents drift in a single stack
type StackDrift struct {
	Path     string   `json:"path"`
	Name     string   `json:"name"`
	HasDrift bool     `json:"hasDrift"`
	Changes  []Change `json:"changes,omitempty"`
	Error    string   `json:"error,omitempty"`
}

// Change represents a detected change
type Change struct {
	ResourceType string `json:"resourceType"`
	ResourceName string `json:"resourceName"`
	Action       string `json:"action"` // "create", "update", "delete", "no-op"
	Details      string `json:"details,omitempty"`
}

// Stack represents a Terramate stack
type Stack struct {
	ID          string            `json:"id"`
	Name        string            `json:"name"`
	Description string            `json:"description,omitempty"`
	Path        string            `json:"path"`
	Tags        []string          `json:"tags,omitempty"`
	Metadata    map[string]string `json:"metadata,omitempty"`
}

// ListRunOrder returns the stack directories, relative to the project root,
// that match tags in the order `terramate run` would execute them. It never
// consults Git change detection.
func (e *Executor) ListRunOrder(ctx context.Context, tags string) ([]string, error) {
	args := []string{"list", "--run-order"}
	if tags != "" {
		args = append(args, "--tags", tags)
	}
	result, err := e.run(ctx, args...)
	if err != nil {
		return nil, fmt.Errorf("terramate list --run-order: %w: %s", err, strings.TrimSpace(result.Stderr))
	}
	paths := make([]string, 0)
	for _, line := range strings.Split(result.Stdout, "\n") {
		if line = strings.TrimSpace(line); line != "" {
			paths = append(paths, line)
		}
	}
	return paths, nil
}

// childExitStatus matches the failure line Terramate 0.17 prints for a stack
// command: "... (in /<stack>): exit status <n>".
var childExitStatus = regexp.MustCompile(`\(in [^)]*\): exit status ([0-9]+)\s*$`)

// RunStackTofu runs `terramate run --no-recursive` in the working directory,
// which must be one stack directory, so exactly that stack runs the packaged
// OpenTofu binary with args. Terramate reports every failing command with
// exit code 1; the returned Result carries the exit code of the OpenTofu
// process itself (for example 2 from `plan -detailed-exitcode`). An error is
// returned only when Terramate failed without a command exit status.
func (e *Executor) RunStackTofu(ctx context.Context, tags string, args ...string) (*Result, error) {
	return e.RunStackCommand(ctx, tags, e.tofuBinary, args...)
}

// RunStackCommand runs `terramate run --no-recursive -- <binary> <args>` in
// the working directory, which must be one stack directory. It is the same
// run as RunStackTofu for a stack whose command is not OpenTofu, such as the
// host pre-step that runs the StackKits CLI. The returned Result carries the
// exit code of the command itself.
func (e *Executor) RunStackCommand(ctx context.Context, tags, binary string, args ...string) (*Result, error) {
	command := []string{"run", "--no-recursive"}
	if tags != "" {
		command = append(command, "--tags", tags)
	}
	command = append(command, "--", binary)
	command = append(command, args...)
	result, err := e.run(ctx, command...)
	if err == nil {
		return result, nil
	}
	if result != nil {
		for _, line := range strings.Split(strings.TrimSpace(result.Stderr), "\n") {
			if match := childExitStatus.FindStringSubmatch(strings.TrimSpace(line)); match != nil {
				if code, convErr := strconv.Atoi(match[1]); convErr == nil && code != 0 {
					result.ExitCode = code
					return result, nil
				}
			}
		}
	}
	return result, err
}

// run executes a terramate command
func (e *Executor) run(ctx context.Context, args ...string) (*Result, error) {
	return e.runAllowingExitCodes(ctx, nil, args...)
}

func (e *Executor) runAllowingExitCodes(ctx context.Context, allowedNonZero []int, args ...string) (*Result, error) {
	ctx, cancel := context.WithTimeout(ctx, e.timeout)
	defer cancel()

	cmd := exec.CommandContext(ctx, e.binary, args...) // #nosec G204 -- binary path is set at construction, not from user input
	cmd.Dir = e.workDir

	// Set environment
	cmd.Env = append(e.inheritedEnv(),
		"TF_IN_AUTOMATION=1",
		"TF_INPUT=0",
		fmt.Sprintf("TERRAMATE_EXPERIMENTAL_PARALLEL=%d", e.parallelism),
	)
	cmd.Env = append(cmd.Env, e.env...)
	if len(e.unsetEnvPrefixes) != 0 {
		kept := cmd.Env[:0]
		for _, value := range cmd.Env {
			name, _, _ := strings.Cut(value, "=")
			drop := false
			for _, prefix := range e.unsetEnvPrefixes {
				drop = drop || strings.HasPrefix(name, prefix)
			}
			if !drop {
				kept = append(kept, value)
			}
		}
		cmd.Env = kept
	}

	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr

	startTime := time.Now()
	err := cmd.Run()
	duration := time.Since(startTime)

	result := &Result{
		Stdout:   stdout.String(),
		Stderr:   stderr.String(),
		Duration: duration,
	}

	if err != nil {
		if exitErr, ok := err.(*exec.ExitError); ok {
			result.ExitCode = exitErr.ExitCode()
			for _, allowed := range allowedNonZero {
				if result.ExitCode == allowed {
					result.Success = true
					return result, nil
				}
			}
		} else {
			result.ExitCode = 1
		}
		result.Success = false
		return result, err
	}

	result.Success = true
	result.ExitCode = 0
	return result, nil
}

func (e *Executor) inheritedEnv() []string {
	inherited := os.Environ()
	if len(e.unsetEnv) == 0 {
		return inherited
	}
	kept := make([]string, 0, len(inherited))
	for _, entry := range inherited {
		name, _, _ := strings.Cut(entry, "=")
		if _, drop := e.unsetEnv[name]; !drop {
			kept = append(kept, entry)
		}
	}
	return kept
}
