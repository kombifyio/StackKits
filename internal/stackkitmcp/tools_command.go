package stackkitmcp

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

	"github.com/kombifyio/stackkits/internal/actionableerror"
	"github.com/kombifyio/stackkits/internal/logging"
)

const maxMCPActionDuration = 14*time.Minute + 30*time.Second

type stackkitCommandInput struct {
	BaseDir        string            `json:"base_dir,omitempty" jsonschema:"workspace directory"`
	SpecPath       string            `json:"spec_path,omitempty" jsonschema:"stack spec path"`
	CorrelationID  string            `json:"correlation_id,omitempty" jsonschema:"validated caller correlation ID recorded in local evidence"`
	TimeoutSeconds int               `json:"timeout_seconds,omitempty" jsonschema:"command timeout capped at 870 seconds"`
	ExtraEnv       map[string]string `json:"extra_env,omitempty" jsonschema:"additional environment variables"`
}

func (a *App) runStackkitCommand(ctx context.Context, tool string, in stackkitCommandInput, args []string, env map[string]string, createWorkspace bool) map[string]any {
	if err := a.verifyCLIBinding(); err != nil {
		return errorOutput(tool, err)
	}
	baseDir, err := a.workspaceDir(in.BaseDir)
	if err != nil {
		return errorOutput(tool, err)
	}
	if createWorkspace {
		if err := os.MkdirAll(baseDir, 0750); err != nil {
			return errorOutput(tool, err)
		}
	} else {
		info, err := os.Stat(baseDir)
		if err != nil {
			return errorOutput(tool, fmt.Errorf("read-only workspace must already exist: %w", err))
		}
		if !info.IsDir() {
			return errorOutput(tool, fmt.Errorf("read-only workspace is not a directory: %s", baseDir))
		}
	}
	args, err = appendCorrelationFlag(args, in.CorrelationID)
	if err != nil {
		return errorOutput(tool, err)
	}
	args = appendSpecFlag(args, in.SpecPath)
	start := time.Now()
	cmd := exec.CommandContext(ctx, a.cliBinding.Path(), args...) // #nosec G204 -- executable is the identity-bound packaged CLI and args are assembled from typed MCP inputs.
	configureMCPCLIProcess(cmd)
	cmd.Dir = baseDir
	cmd.Env = commandEnv(in.ExtraEnv, env)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	err = cmd.Run()
	duration := time.Since(start)
	exitCode := 0
	if err != nil {
		exitCode = 1
		var exitErr *exec.ExitError
		if ok := errorAs(err, &exitErr); ok {
			exitCode = exitErr.ExitCode()
		}
	}
	out := map[string]any{
		"tool":        tool,
		"success":     err == nil,
		"exit_code":   exitCode,
		"command":     append([]string{a.cliBinding.Path()}, args...),
		"cwd":         baseDir,
		"duration_ms": duration.Milliseconds(),
		"stdout":      truncateOutput(stdout.String()),
		"stderr":      truncateOutput(stderr.String()),
		"timed_out":   ctx.Err() == context.DeadlineExceeded,
	}
	structured, structuredOK := decodeStructuredCLIOutput(stdout.String())
	if structuredOK {
		out["structured_output"] = logging.RedactValue(structured)
	}
	observed, diagnosed := cliActionableError(structured)
	if diagnosed {
		out["success"] = false
		out["error_details"] = actionableErrorMap(observed)
	}
	if err != nil {
		out["error"] = logging.RedactText(err.Error())
		detail := actionableerror.New(
			"stackkit_cli_command_failed", "cli_exit_nonzero", logging.RedactText(err.Error()),
			[]string{"Inspect structured_output and stderr for the stable reason code.", "Run `stackkit logs latest --json` for the newest local evidence."},
			ctx.Err() == context.DeadlineExceeded,
		)
		if diagnosed {
			detail = observed
		}
		out["error_details"] = actionableErrorMap(detail)
	}
	return out
}

// Consume only a complete CLI envelope and a validated recovery contract. A
// failed Apply may have a successful command envelope; its inner outcome owns
// runtime success. Degraded completion remains successful.
func cliActionableError(structured any) (actionableerror.Contract, bool) {
	envelope, ok := structured.(map[string]any)
	if !ok || envelope["schemaVersion"] != "stackkit.command-result/v1" {
		return actionableerror.Contract{}, false
	}
	data, ok := envelope["data"].(map[string]any)
	if !ok {
		return actionableerror.Contract{}, false
	}
	if envelope["status"] == "failed" || envelope["status"] == "denied" {
		raw, err := json.Marshal(data)
		var detail actionableerror.Contract
		if err == nil && json.Unmarshal(raw, &detail) == nil && detail.Validate() == nil {
			return detail, true
		}
	}
	if data["schemaVersion"] != "stackkit.apply-result/v2" || data["status"] != "failed" {
		return actionableerror.Contract{}, false
	}
	outcomes, _ := data["outcomes"].(map[string]any)
	units, _ := outcomes["units"].([]any)
	for _, rawUnit := range units {
		unit, _ := rawUnit.(map[string]any)
		failure, _ := unit["failure"].(map[string]any)
		reason, _ := failure["class"].(string)
		detail, known := actionableerror.Diagnostic(reason)
		if !known {
			continue
		}
		if retryAfter, ok := failure["retryAfter"].(string); ok {
			detail.RetryAfter = retryAfter
		}
		if detail.Validate() == nil {
			return detail, true
		}
	}
	return actionableerror.Diagnostic("unknown_failure")
}

func (a *App) workspaceDir(raw string) (string, error) {
	base := firstNonEmpty(raw, a.opts.BaseDir, ".")
	abs, err := filepath.Abs(base)
	if err != nil {
		return "", fmt.Errorf("resolve workspace: %w", err)
	}
	abs = filepath.Clean(abs)
	if a.opts.PinBaseDir {
		pinned, err := filepath.Abs(firstNonEmpty(a.opts.BaseDir, "."))
		if err != nil || abs != filepath.Clean(pinned) {
			return "", errors.New("this StackKits MCP endpoint serves only its configured workspace; omit base_dir")
		}
	}
	return abs, nil
}

func commandTimeout(in stackkitCommandInput) time.Duration {
	if in.TimeoutSeconds <= 0 {
		return maxMCPActionDuration
	}
	timeout := time.Duration(in.TimeoutSeconds) * time.Second
	if timeout > maxMCPActionDuration {
		return maxMCPActionDuration
	}
	if timeout < time.Second {
		return time.Second
	}
	return timeout
}

func commandEnv(extra, forced map[string]string) []string {
	env := os.Environ()
	merged := map[string]string{
		"STACKKIT_MCP_ALLOW_WRITE": "true",
	}
	for key, value := range extra {
		key = strings.TrimSpace(key)
		if key != "" {
			merged[key] = value
		}
	}
	for key, value := range forced {
		key = strings.TrimSpace(key)
		if key != "" {
			merged[key] = value
		}
	}
	for key, value := range merged {
		env = append(env, key+"="+value)
	}
	return env
}

// appendOptionalValueFlag joins the value to its flag, so free text such as a
// display name can never be read as another flag.
func appendOptionalValueFlag(args []string, flagName, value string) []string {
	if strings.TrimSpace(value) == "" {
		return args
	}
	return append(args, flagName+"="+strings.TrimSpace(value))
}

func appendOptionalFlag(args []string, flagName, value string) []string {
	if strings.TrimSpace(value) == "" {
		return args
	}
	return append(args, flagName, strings.TrimSpace(value))
}

func appendSpecFlag(args []string, specPath string) []string {
	specPath = strings.TrimSpace(specPath)
	if specPath == "" || containsArg(args, "--spec") || containsArg(args, "-s") {
		return args
	}
	return append(args, "--spec", specPath)
}

func appendCorrelationFlag(args []string, correlationID string) ([]string, error) {
	correlationID = strings.TrimSpace(correlationID)
	if correlationID == "" || containsArg(args, "--correlation-id") {
		return args, nil
	}
	if err := logging.ValidateCorrelationID(correlationID); err != nil {
		return nil, fmt.Errorf("invalid correlation_id: %w", err)
	}
	return append(args, "--correlation-id", correlationID), nil
}

func containsArg(args []string, needle string) bool {
	for _, arg := range args {
		if arg == needle {
			return true
		}
	}
	return false
}

func truncateOutput(value string) string {
	const limit = 12000
	value = strings.TrimSpace(logging.RedactText(value))
	if len(value) <= limit {
		return value
	}
	return value[:limit] + "\n...(truncated)"
}

func decodeStructuredCLIOutput(value string) (any, bool) {
	value = strings.TrimSpace(value)
	if value == "" {
		return nil, false
	}
	var structured any
	if err := json.Unmarshal([]byte(value), &structured); err != nil {
		return nil, false
	}
	return structured, true
}

func errorAs(err error, target any) bool {
	switch t := target.(type) {
	case **exec.ExitError:
		if exitErr, ok := err.(*exec.ExitError); ok {
			*t = exitErr
			return true
		}
	}
	return false
}
