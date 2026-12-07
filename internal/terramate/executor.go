// Package terramate provides Terramate execution capabilities for Day 2 operations.
// Terramate enables drift detection, change sets, and orchestrated deployments.
package terramate

import (
	"bytes"
	"context"
	"encoding/json"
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

// WithParallelism sets the parallelism level
func WithParallelism(p int) ExecutorOption {
	return func(e *Executor) {
		e.parallelism = p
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

// IsInstalled checks if Terramate is installed
func (e *Executor) IsInstalled() bool {
	_, err := exec.LookPath(e.binary)
	return err == nil
}

// Version returns the Terramate version
func (e *Executor) Version(ctx context.Context) (string, error) {
	result, err := e.run(ctx, "version")
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(result.Stdout), nil
}

// Init initializes Terramate in the workspace
func (e *Executor) Init(ctx context.Context) (*Result, error) {
	return e.run(ctx, "create", "--all-terraform")
}

// List lists all stacks
func (e *Executor) List(ctx context.Context) ([]Stack, error) {
	result, err := e.run(ctx, "list", "--json")
	if err != nil {
		return nil, err
	}

	// Parse JSON output
	var stacks []Stack
	lines := strings.Split(strings.TrimSpace(result.Stdout), "\n")
	for _, line := range lines {
		if line == "" {
			continue
		}
		var stack Stack
		if err := json.Unmarshal([]byte(line), &stack); err != nil {
			// Try simple path format
			stack = Stack{Path: line, Name: filepath.Base(line)}
		}
		stacks = append(stacks, stack)
	}

	return stacks, nil
}

// ListChanged lists stacks with changes (for change detection)
func (e *Executor) ListChanged(ctx context.Context) ([]Stack, error) {
	result, err := e.run(ctx, "list", "--changed")
	if err != nil {
		return nil, err
	}

	var stacks []Stack
	lines := strings.Split(strings.TrimSpace(result.Stdout), "\n")
	for _, line := range lines {
		if line == "" {
			continue
		}
		stacks = append(stacks, Stack{Path: line, Name: filepath.Base(line)})
	}

	return stacks, nil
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

// RunInit runs tofu init on all stacks
func (e *Executor) RunInit(ctx context.Context) (*Result, error) {
	args := []string{"run"}
	if e.changeDetect {
		args = append(args, "--changed")
	}
	args = append(args, "--", e.tofuBinary, "init", "-input=false")
	return e.run(ctx, args...)
}

// RunPlan runs tofu plan on all stacks
func (e *Executor) RunPlan(ctx context.Context) (*Result, error) {
	args := []string{"run"}
	if e.changeDetect {
		args = append(args, "--changed")
	}
	args = append(args, "--", e.tofuBinary, "plan", "-input=false", "-detailed-exitcode")
	return e.runAllowingExitCodes(ctx, []int{2}, args...)
}

// RunApply runs tofu apply on all stacks
func (e *Executor) RunApply(ctx context.Context, autoApprove bool) (*Result, error) {
	args := []string{"run"}
	if e.changeDetect {
		args = append(args, "--changed")
	}
	applyArgs := []string{e.tofuBinary, "apply", "-input=false"}
	if autoApprove {
		applyArgs = append(applyArgs, "-auto-approve")
	}
	args = append(args, "--")
	args = append(args, applyArgs...)
	return e.run(ctx, args...)
}

// RunDestroy runs tofu destroy on all stacks. Native data volumes
// (`lifecycle { destroy = false }`) are forgotten, not deleted, and their
// forget error is suppressed like in every other destroy caller.
func (e *Executor) RunDestroy(ctx context.Context, autoApprove bool) (*Result, error) {
	args := []string{"run", "--reverse"}
	destroyArgs := []string{e.tofuBinary, "destroy", "-input=false", "-suppress-forget-errors"}
	if autoApprove {
		destroyArgs = append(destroyArgs, "-auto-approve")
	}
	args = append(args, "--")
	args = append(args, destroyArgs...)
	return e.run(ctx, args...)
}

// DetectDrift runs drift detection across all stacks
func (e *Executor) DetectDrift(ctx context.Context) (*DriftResult, error) {
	startTime := time.Now()

	// Get all stacks
	stacks, err := e.List(ctx)
	if err != nil {
		return nil, fmt.Errorf("failed to list stacks: %w", err)
	}

	result := &DriftResult{
		CheckedAt: startTime,
		Stacks:    make([]StackDrift, 0, len(stacks)),
	}

	// Check drift for each stack
	for _, stack := range stacks {
		stackDrift, err := e.checkStackDrift(ctx, stack)
		if err != nil {
			stackDrift = StackDrift{
				Path:     stack.Path,
				Name:     stack.Name,
				HasDrift: false,
				Error:    err.Error(),
			}
		}
		result.Stacks = append(result.Stacks, stackDrift)
		if stackDrift.HasDrift {
			result.HasDrift = true
		}
	}

	result.Duration = time.Since(startTime)
	return result, nil
}

// checkStackDrift checks drift for a single stack
func (e *Executor) checkStackDrift(ctx context.Context, stack Stack) (StackDrift, error) {
	stackDir := filepath.Join(e.workDir, stack.Path)

	// Run tofu plan in the stack directory
	ctx, cancel := context.WithTimeout(ctx, 5*time.Minute)
	defer cancel()

	cmd := exec.CommandContext(ctx, e.tofuBinary, "plan", "-input=false", "-detailed-exitcode", "-no-color") // #nosec G204 -- binary path is set at construction, not from user input
	cmd.Dir = stackDir

	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr

	err := cmd.Run()

	drift := StackDrift{
		Path: stack.Path,
		Name: stack.Name,
	}

	// Exit code 2 means changes detected (drift)
	if exitErr, ok := err.(*exec.ExitError); ok {
		if exitErr.ExitCode() == 2 {
			drift.HasDrift = true
			drift.Changes = parsePlanChanges(stdout.String())
		}
	} else if err != nil {
		return drift, fmt.Errorf("plan failed: %w", err)
	}

	return drift, nil
}

var planChangePattern = regexp.MustCompile(`#\s+(\S+)\.(\S+)\s+will be\s+(\S+)`)

// parsePlanChanges parses the plan output for changes
func parsePlanChanges(output string) []Change {
	var changes []Change

	// Match lines like: # docker_container.traefik will be updated in-place
	matches := planChangePattern.FindAllStringSubmatch(output, -1)

	for _, match := range matches {
		if len(match) >= 4 {
			action := match[3]
			switch action {
			case "created":
				action = "create"
			case "updated":
				action = "update"
			case "destroyed":
				action = "delete"
			}
			changes = append(changes, Change{
				ResourceType: match[1],
				ResourceName: match[2],
				Action:       action,
			})
		}
	}

	return changes
}

// Refresh runs tofu refresh on all stacks
func (e *Executor) Refresh(ctx context.Context) (*Result, error) {
	args := []string{"run", "--", e.tofuBinary, "refresh", "-input=false"}
	return e.run(ctx, args...)
}

// Output gets outputs from all stacks
func (e *Executor) Output(ctx context.Context) (*Result, error) {
	args := []string{"run", "--", e.tofuBinary, "output", "-json"}
	return e.run(ctx, args...)
}

// Generate generates code from Terramate configurations
func (e *Executor) Generate(ctx context.Context) (*Result, error) {
	return e.run(ctx, "generate")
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

// CreateStackConfig creates a terramate.tm.hcl configuration file
func CreateStackConfig(path, name, description string) string {
	return fmt.Sprintf(`# Terramate Stack Configuration
# Generated by StackKit CLI

stack {
  name        = %q
  description = %q
  id          = %q
}

# Orchestration settings
globals {
  terraform_version = ">= 1.6.0"
  backend           = "local"
}
`, name, description, path)
}

// CreateRootConfig creates a root terramate.tm.hcl configuration
func CreateRootConfig(projectName string) string {
	return fmt.Sprintf(`# Terramate Root Configuration
# Generated by StackKit CLI

terramate {
  config {
    # Enable experimental features
    experiments = ["scripts"]
    
    # Git settings for change detection
    git {
      check_untracked   = true
      check_uncommitted = true
      check_remote      = true
    }
    
    # Run settings
    run {
      env {
        TF_IN_AUTOMATION = "1"
        TF_INPUT         = "0"
      }
    }
  }
}

globals {
  project_name = %q
}
`, projectName)
}
