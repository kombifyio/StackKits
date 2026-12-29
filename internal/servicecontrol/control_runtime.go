package servicecontrol

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/kombifyio/stackkits/internal/localevidence"
	"github.com/kombifyio/stackkits/internal/logging"
	"github.com/kombifyio/stackkits/internal/rollout"
)

// ObserveResult is a read-only observation of one managed service's current
// runtime state without mutating desired state or containers.
type ObserveResult struct {
	APIVersion    string `json:"apiVersion"`
	ServiceKey    string `json:"serviceKey"`
	PlanHash      string `json:"planHash"`
	ObservedState string `json:"observedState"`
}

// Observe reads the current runtime state of one Compose-managed service
// without modifying desired state, containers, or network state.
func (c *Controller) Observe(ctx context.Context, serviceKey string) (ObserveResult, error) {
	result := ObserveResult{
		APIVersion: ResultAPIVersion,
		ServiceKey: normalizeServiceKey(serviceKey),
	}
	if ctx == nil || c == nil || c.runner == nil || c.verifyPlan == nil {
		return result, &Error{ReasonCode: ReasonRuntimeUnavailable, Retryable: true, Message: "service runtime is not initialized"}
	}
	authority, err := c.authority()
	if err != nil {
		return result, err
	}
	result.PlanHash = authority.PlanHash
	definition, ok := authority.Services[result.ServiceKey]
	if !ok {
		return result, &Error{ReasonCode: ReasonUnknownService, Message: "unknown managed service " + result.ServiceKey}
	}
	target, err := c.runtimeTarget(definition, authority)
	if err != nil {
		return result, err
	}
	if target.Adapter != "compose" && target.Adapter != applicationComposeAdapter {
		return result, &Error{ReasonCode: ReasonRuntimeUnavailable, Message: "local offline observation is supported only for compose-managed workloads"}
	}
	observed, err := c.observe(ctx, target, definition.ComponentRefs)
	if err != nil {
		return result, err
	}
	result.ObservedState = observed
	return result, nil
}

func (c *Controller) Logs(ctx context.Context, serviceKey string, tail int, cursor string) (LogsResult, error) {
	result := LogsResult{APIVersion: LogsAPIVersion, ServiceKey: normalizeServiceKey(serviceKey), Entries: []LogEntry{}}
	if tail < 1 || tail > 200 {
		return result, &Error{ReasonCode: "invalid_log_limit", Message: "service log tail must be between 1 and 200"}
	}
	if cursor != "" && !cursorPattern.MatchString(cursor) {
		return result, &Error{ReasonCode: "invalid_log_cursor", Message: "service log cursor is invalid"}
	}
	authority, err := c.authority()
	if err != nil {
		return result, err
	}
	definition, ok := authority.Services[result.ServiceKey]
	if !ok {
		return result, &Error{ReasonCode: ReasonUnknownService, Message: "unknown managed service " + result.ServiceKey}
	}
	if !slices.Contains(definition.AllowedActions, ActionLogs) {
		return result, &Error{ReasonCode: "unknown_action", Message: "service logs are not declared by the ResolvedPlan"}
	}
	target, err := c.runtimeTarget(definition, authority)
	if err != nil {
		return result, err
	}
	args := logsArgs(tail, definition.ComponentRefs)
	output, err := c.runner.Run(ctx, runtimeCommand(target, args, definition.ComponentRefs))
	if err != nil {
		return result, &Error{ReasonCode: ReasonRuntimeUnavailable, Retryable: true, Message: "service logs unavailable: " + logging.RedactText(err.Error())}
	}
	result.Entries, result.Truncated = parseLogs(output.Bytes, tail, c.now().UTC())
	if len(result.Entries) > 0 {
		payload, _ := json.Marshal(result.Entries[len(result.Entries)-1])
		sum := sha256.Sum256(payload)
		result.NextCursor = "sha256:" + hex.EncodeToString(sum[:])
	}
	result.EvidenceRef, err = c.persistEvidence(result)
	return result, err
}

func runtimeCommand(target runtimeTarget, args, componentRefs []string) runtimeCommandRequest {
	return runtimeCommandRequest{Workspace: target.Workspace, CustodyDigest: target.CustodyDigest, Adapter: target.Adapter, RuntimeRef: target.RuntimeRef, ComposePath: target.ComposePath, ExternalID: target.ExternalID, HTTPConfig: target.HTTPConfig, Args: args, ComponentRefs: append([]string(nil), componentRefs...)}
}

func (c *Controller) observe(ctx context.Context, target runtimeTarget, components []string) (string, error) {
	args := append([]string{"ps", "--all", "--format", "json"}, components...)
	output, err := c.runner.Run(ctx, runtimeCommand(target, args, components))
	if err != nil {
		return "unknown", &Error{ReasonCode: ReasonRuntimeUnavailable, Retryable: true, Message: "service observation failed: " + logging.RedactText(err.Error())}
	}
	return observedComposeState(output.Bytes), nil
}

// observedComposeState reads the State of each `docker compose ps --format
// json` record (one object per line, or one array). Any running component
// means running; otherwise any stopped component means stopped. Matching
// State values avoids reading unrelated names, labels or mounts as a state.
func observedComposeState(raw []byte) string {
	type record struct {
		State string `json:"State"`
	}
	var records []record
	trimmed := bytes.TrimSpace(raw)
	if bytes.HasPrefix(trimmed, []byte("[")) {
		if err := json.Unmarshal(trimmed, &records); err != nil {
			return "unknown"
		}
	} else {
		scanner := bufio.NewScanner(bytes.NewReader(trimmed))
		scanner.Buffer(make([]byte, 1024), 1<<20)
		for scanner.Scan() {
			line := bytes.TrimSpace(scanner.Bytes())
			if len(line) == 0 {
				continue
			}
			var item record
			if err := json.Unmarshal(line, &item); err != nil {
				return "unknown"
			}
			records = append(records, item)
		}
	}
	stopped := false
	for _, item := range records {
		switch strings.ToLower(strings.TrimSpace(item.State)) {
		case "running", "restarting":
			return DesiredRunning
		case "exited", "stopped", "created", "dead", "paused":
			stopped = true
		}
	}
	if stopped {
		return DesiredStopped
	}
	return "unknown"
}

func logsArgs(tail int, components []string) []string {
	return append([]string{"logs", "--no-color", "--timestamps", "--tail", strconv.Itoa(tail)}, components...)
}

func parseLogs(raw []byte, limit int, fallback time.Time) ([]LogEntry, bool) {
	entries := make([]LogEntry, 0, limit)
	// A QR code spans lines, so it goes before they are read one by one.
	scanner := bufio.NewScanner(strings.NewReader(rollout.RedactPairing(string(raw))))
	scanner.Buffer(make([]byte, 1024), 256*1024)
	truncated := false
	for scanner.Scan() {
		line := logging.RedactText(scanner.Text())
		if len(line) > 4096 {
			line = line[:4096]
			truncated = true
		}
		timestamp := fallback
		fields := strings.Fields(line)
		for _, field := range fields {
			if parsed, err := time.Parse(time.RFC3339Nano, strings.TrimSpace(field)); err == nil {
				timestamp = parsed.UTC()
				break
			}
		}
		entries = append(entries, LogEntry{Timestamp: timestamp, Message: line})
		if len(entries) == limit {
			if scanner.Scan() {
				truncated = true
			}
			break
		}
	}
	return entries, truncated
}

type osRunner struct{}

func (osRunner) Run(ctx context.Context, request runtimeCommandRequest) (runtimeCommandOutput, error) {
	if ctx == nil || !contractIDPattern.MatchString(request.RuntimeRef) || len(request.Args) == 0 || !allowedArgs(request.Args, request.ComponentRefs) {
		return runtimeCommandOutput{}, errors.New("service control rejected an unbounded command")
	}
	if request.Adapter == applicationComposeAdapter {
		return runApplicationCompose(ctx, request)
	}
	if request.Adapter == "coolify" {
		return runCoolifyService(ctx, request)
	}
	if request.Adapter != "compose" || filepath.Base(request.ComposePath) != "compose.yaml" || filepath.Base(filepath.Dir(request.ComposePath)) != request.RuntimeRef {
		return runtimeCommandOutput{}, errors.New("service control rejected an unbounded runtime adapter")
	}
	prefix := []string{"compose", "--project-name", "stackkit-" + request.RuntimeRef, "-f", request.ComposePath}
	command := exec.CommandContext(ctx, "docker", append(prefix, request.Args...)...) //nolint:gosec // finite arguments validated above
	command.Dir = filepath.Dir(request.ComposePath)
	workspace := filepath.Dir(filepath.Dir(filepath.Dir(filepath.Dir(request.ComposePath))))
	command.Env = append([]string{"LANG=C", "LC_ALL=C", "STACKKIT_CUSTODY_DIR=" + filepath.Join(workspace, ".stackkit", "custody")},
		localevidence.StackKitServerComposeEnvironment(workspace)...)
	output, err := command.CombinedOutput()
	if err != nil {
		return runtimeCommandOutput{}, fmt.Errorf("docker compose: %s", logging.RedactText(string(output)))
	}
	return runtimeCommandOutput{Bytes: output}, nil
}

func allowedArgs(args, components []string) bool {
	if slices.Equal(args[:1], []string{ActionStart}) {
		return allowedComponents(args[1:], components)
	}
	if (args[0] == ActionStop || args[0] == ActionRestart) && len(args) >= 4 && slices.Equal(args[1:3], []string{"--timeout", "60"}) {
		return allowedComponents(args[3:], components)
	}
	if args[0] == "ps" && len(args) >= 5 && slices.Equal(args[1:4], []string{"--all", "--format", "json"}) {
		return allowedComponents(args[4:], components)
	}
	if args[0] == ActionLogs && len(args) >= 6 && slices.Equal(args[1:4], []string{"--no-color", "--timestamps", "--tail"}) {
		tail, err := strconv.Atoi(args[4])
		return err == nil && tail >= 1 && tail <= 200 && allowedComponents(args[5:], components)
	}
	return isAllowedPilotLogArgs(args, components)
}

func allowedComponents(requested, declared []string) bool {
	if len(requested) == 0 || len(declared) == 0 {
		return false
	}
	return slices.Equal(requested, declared)
}
