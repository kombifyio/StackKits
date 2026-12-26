// Package servicecontrol owns the local, owner-approved desired state and
// bounded execution contract for StackKits-managed services.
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
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/kombifyio/stackkits/internal/confinedfs"
	"github.com/kombifyio/stackkits/internal/deploymentcontract"
	"github.com/kombifyio/stackkits/internal/extensions/coolify/platformdeploy"
	"github.com/kombifyio/stackkits/internal/generationartifact"
	"github.com/kombifyio/stackkits/internal/lifecyclemutation"
	"github.com/kombifyio/stackkits/internal/localevidence"
	"github.com/kombifyio/stackkits/internal/logging"
	"github.com/kombifyio/stackkits/internal/resolvedplan"
	"github.com/kombifyio/stackkits/internal/runtimeexecutor/nativehost"
)

const (
	StateAPIVersion  = "stackkit.service-desired-state/v1"
	ResultAPIVersion = "stackkit.service-action-result/v1"
	LogsAPIVersion   = "stackkit.service-logs/v1"

	ActionStart   = "start"
	ActionStop    = "stop"
	ActionRestart = "restart"
	ActionLogs    = "logs"

	DesiredRunning = "running"
	DesiredStopped = "stopped"

	ReasonCriticalControlPlane    = "critical_control_plane"
	ReasonServiceStopped          = "service_stopped_by_owner"
	ReasonRestartPlanChanged      = "restart_plan_changed"
	ReasonInvalidExpectedPlanHash = "invalid_expected_plan_hash"
	reasonDesiredStateInvalid     = "desired_state_invalid"
	ReasonPlanChanged             = "desired_state_plan_changed"
	ReasonContractChanged         = "desired_state_contract_changed"
	ReasonUnknownService          = "unknown_service"
	ReasonOwnerApproval           = "owner_approval_required"
	ReasonRuntimeUnavailable      = "service_runtime_unavailable"

	stateRelativePath = ".stackkit/service-control/desired-state.json"
	evidenceRoot      = ".stackkit/service-control/evidence"
	defaultPlanPath   = "deploy/.stackkit/resolved-plan.json"
)

var (
	cursorPattern     = regexp.MustCompile(`^sha256:[a-f0-9]{64}$`)
	contractIDPattern = regexp.MustCompile(`^[a-z][a-z0-9]*(?:-[a-z0-9]+)*$`)
)

type serviceDefinition struct {
	ModuleID       string   `json:"-"`
	Key            string   `json:"key"`
	ServiceRef     string   `json:"serviceRef"`
	Adapter        string   `json:"adapter"`
	RuntimeRef     string   `json:"runtimeRef"`
	ComponentRefs  []string `json:"componentRefs"`
	AllowedActions []string `json:"allowedActions"`
	Critical       bool     `json:"critical"`
}

// Control is the existing canonical service control, including its module provenance.
type Control = serviceDefinition

type DesiredService struct {
	State     string                 `json:"state"`
	ChangedAt time.Time              `json:"changedAt"`
	Binding   *DesiredServiceBinding `json:"binding,omitempty"`
}

// DesiredServiceBinding retains a stopped service's original signed authority
// when an unrelated service is controlled under a later plan.
type DesiredServiceBinding struct {
	PlanHash            string `json:"planHash"`
	ServiceContractHash string `json:"serviceContractHash"`
}

type DesiredState struct {
	APIVersion          string                                  `json:"apiVersion"`
	OwnerRef            string                                  `json:"ownerRef"`
	PlanHash            string                                  `json:"planHash"`
	ServiceContractHash string                                  `json:"serviceContractHash"`
	Revision            uint64                                  `json:"revision"`
	Services            map[string]DesiredService               `json:"services"`
	UpdatedAt           time.Time                               `json:"updatedAt"`
	Signature           localevidence.OwnerPolicyStateSignature `json:"signature"`
}

type Check struct {
	Name   string `json:"name"`
	Status string `json:"status"`
	Detail string `json:"detail,omitempty"`
}

type Result struct {
	APIVersion    string  `json:"apiVersion"`
	Action        string  `json:"action"`
	ServiceKey    string  `json:"serviceKey"`
	DesiredState  string  `json:"desiredState"`
	ObservedState string  `json:"observedState"`
	Revision      uint64  `json:"revision"`
	Checks        []Check `json:"checks"`
	ReasonCode    string  `json:"reasonCode,omitempty"`
	Retryable     bool    `json:"retryable"`
	OperationRef  string  `json:"operationRef,omitempty"`
	EvidenceRef   string  `json:"evidenceRef,omitempty"`
}

type LogEntry struct {
	Timestamp time.Time `json:"timestamp"`
	Message   string    `json:"message"`
}

type LogsResult struct {
	APIVersion  string     `json:"apiVersion"`
	ServiceKey  string     `json:"serviceKey"`
	Entries     []LogEntry `json:"entries"`
	NextCursor  string     `json:"nextCursor,omitempty"`
	Truncated   bool       `json:"truncated"`
	EvidenceRef string     `json:"evidenceRef,omitempty"`
}

type Error struct {
	ReasonCode string
	Retryable  bool
	Message    string
	// Stopped names the services a ReasonServiceStopped refusal is about.
	Stopped []string
}

func (e *Error) Error() string { return e.Message }

// runtimeCommandRequest is the fully bounded adapter invocation derived from
// one canonical ResolvedPlan service-control declaration.
type runtimeCommandRequest struct {
	Workspace     string
	CustodyDigest string
	Adapter       string
	RuntimeRef    string
	ComposePath   string
	ExternalID    string
	HTTPConfig    platformdeploy.HTTPConfig
	Args          []string
	ComponentRefs []string
}

type runtimeCommandOutput struct {
	Bytes         []byte
	ObservedState string
	OperationRef  string
}

type runner interface {
	Run(context.Context, runtimeCommandRequest) (runtimeCommandOutput, error)
}

type signer interface {
	OwnerRef(string) (string, error)
	Sign(string, []byte) (localevidence.OwnerPolicyStateSignature, error)
	Verify(string, []byte, localevidence.OwnerPolicyStateSignature) error
}

type Controller struct {
	workspace    string
	planPath     string
	retainedPlan []byte
	runner       runner
	signer       signer
	now          func() time.Time
	verifyPlan   func([]byte) error
}

func validateWorkspaceDir(workspace string) (string, error) {
	absolute, err := filepath.Abs(workspace)
	if err != nil || strings.TrimSpace(workspace) == "" {
		return "", errors.New("service control requires an absolute workspace")
	}
	info, err := os.Lstat(absolute)
	if err != nil || !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
		return "", errors.New("service control requires an existing plain workspace directory")
	}
	return filepath.Clean(absolute), nil
}

func NewOSController(workspace, planPath string, plan generationartifact.VerifiedPlan) (*Controller, error) {
	absolute, err := validateWorkspaceDir(workspace)
	if err != nil {
		return nil, err
	}
	if !cursorPattern.MatchString(plan.Binding().PlanHash) {
		return nil, errors.New("service control requires a CUE-verified ResolvedPlan")
	}
	if !filepath.IsAbs(planPath) {
		planPath = filepath.Join(absolute, filepath.FromSlash(planPath))
	}
	planPath = filepath.Clean(planPath)
	relativePlan, err := filepath.Rel(absolute, planPath)
	if err != nil || relativePlan == ".." || strings.HasPrefix(relativePlan, ".."+string(filepath.Separator)) {
		return nil, errors.New("service control requires a workspace-confined ResolvedPlan")
	}
	return &Controller{
		workspace: absolute, planPath: planPath, runner: osRunner{}, signer: ownerSigner{}, now: time.Now,
		verifyPlan: plan.VerifyCurrentResolution,
	}, nil
}

// NewRetainedOSController builds a service controller from the canonical
// ResolvedPlan embedded in an already owner-signed retained Apply. It binds
// directly to those signed bytes instead of re-reading deploy/.stackkit/resolved-plan.json
// from disk, so an older home whose stored StackSpec the current release
// refuses can still control services and read logs for what actually runs.
func NewRetainedOSController(workspace string, retainedPlan []byte, expectedPlanHash string) (*Controller, error) {
	absolute, err := validateWorkspaceDir(workspace)
	if err != nil {
		return nil, err
	}
	if !cursorPattern.MatchString(expectedPlanHash) {
		return nil, errors.New("service control requires a canonical sha256 retained plan hash")
	}
	canonical := bytes.Clone(retainedPlan)
	if _, err := resolvedplan.DecodeCanonicalPlan(canonical); err != nil {
		return nil, fmt.Errorf("verify retained ResolvedPlan: %w", err)
	}
	authority, err := projectServiceAuthority(canonical)
	if err != nil {
		return nil, err
	}
	if authority.PlanHash != expectedPlanHash {
		return nil, errors.New("retained ResolvedPlan hash differs from the signed Apply result")
	}
	return &Controller{
		workspace: absolute, retainedPlan: canonical, runner: osRunner{}, signer: ownerSigner{}, now: time.Now,
		verifyPlan: func(raw []byte) error {
			if !bytes.Equal(raw, canonical) {
				return errors.New("retained ResolvedPlan differs from the signed Apply authority")
			}
			return nil
		},
	}, nil
}

// ValidPlanHash reports whether value is a canonical lowercase sha256 plan digest.
func ValidPlanHash(value string) bool {
	return cursorPattern.MatchString(value)
}

func (c *Controller) Mutate(ctx context.Context, action, serviceKey string, ownerApproved bool) (Result, error) {
	return c.MutateExpectedPlan(ctx, action, serviceKey, ownerApproved, "")
}

// MutateExpectedPlan runs a service mutation under the workspace lifecycle lock
// and, when expectedPlanHash is set for a restart, refuses before restarting if
// the applied plan hash differs.
func (c *Controller) MutateExpectedPlan(ctx context.Context, action, serviceKey string, ownerApproved bool, expectedPlanHash string) (Result, error) {
	result, err := c.validateMutateRequest(ctx, action, serviceKey, ownerApproved, expectedPlanHash)
	if err != nil {
		return result, err
	}
	err = lifecyclemutation.WithIdleMutation(c.workspace, lifecyclemutation.JoinRequest{}, func() error {
		var err error
		result, err = c.mutateLocked(ctx, result, expectedPlanHash)
		return err
	})
	return result, err
}

// MutateLocked runs a service mutation while the caller already holds the
// workspace lifecycle mutation lock (lifecyclemutation.WithIdleMutation).
func (c *Controller) MutateLocked(ctx context.Context, action, serviceKey string, ownerApproved bool, expectedPlanHash string) (Result, error) {
	result, err := c.validateMutateRequest(ctx, action, serviceKey, ownerApproved, expectedPlanHash)
	if err != nil {
		return result, err
	}
	return c.mutateLocked(ctx, result, expectedPlanHash)
}

func (c *Controller) validateMutateRequest(ctx context.Context, action, serviceKey string, ownerApproved bool, expectedPlanHash string) (Result, error) {
	result := Result{APIVersion: ResultAPIVersion, Action: strings.ToLower(strings.TrimSpace(action)), ServiceKey: normalizeServiceKey(serviceKey), Retryable: false}
	if ctx == nil || c == nil || c.runner == nil || c.signer == nil || c.now == nil || c.verifyPlan == nil {
		return result, &Error{ReasonCode: ReasonRuntimeUnavailable, Retryable: true, Message: "service runtime is not initialized"}
	}
	if !ownerApproved {
		return result, &Error{ReasonCode: ReasonOwnerApproval, Message: "service mutation requires explicit owner approval"}
	}
	if result.Action != ActionStart && result.Action != ActionStop && result.Action != ActionRestart {
		return result, &Error{ReasonCode: "unknown_action", Message: "unsupported service action " + result.Action}
	}
	if expectedPlanHash != "" {
		if result.Action != ActionRestart {
			return result, &Error{ReasonCode: ReasonInvalidExpectedPlanHash, Message: "expected-plan-hash is only supported for service restart"}
		}
		if !cursorPattern.MatchString(expectedPlanHash) {
			return result, &Error{ReasonCode: ReasonInvalidExpectedPlanHash, Message: "expected-plan-hash must be a lowercase sha256 digest"}
		}
	}
	return result, nil
}

// mutateLocked keeps admission and actual runtime completion in the same
// lifecycle critical section as a manager handover, for both CLI and API.
func (c *Controller) mutateLocked(ctx context.Context, result Result, expectedPlanHash string) (Result, error) {
	authority, err := c.authority()
	if err != nil {
		return result, err
	}
	if expectedPlanHash != "" && authority.PlanHash != expectedPlanHash {
		return result, &Error{
			ReasonCode: ReasonRestartPlanChanged,
			Message:    "the applied plan changed after this restart was approved",
		}
	}
	definition, ok := authority.Services[result.ServiceKey]
	if !ok {
		return result, &Error{ReasonCode: ReasonUnknownService, Message: "unknown managed service " + result.ServiceKey}
	}
	if !slices.Contains(definition.AllowedActions, result.Action) {
		if result.Action == ActionStop && definition.Critical {
			return result, &Error{ReasonCode: ReasonCriticalControlPlane, Message: "service stop denied: critical control-plane service"}
		}
		return result, &Error{ReasonCode: "unknown_action", Message: "service action is not declared by the ResolvedPlan"}
	}
	state, err := c.loadMutationState(authority, result.ServiceKey, result.Action)
	if err != nil {
		return result, err
	}
	target, err := c.runtimeTarget(definition, authority)
	if err != nil {
		return result, err
	}
	desired := DesiredRunning
	if existing, exists := state.Services[result.ServiceKey]; exists {
		desired = existing.State
	}
	if result.Action == ActionStop {
		desired = DesiredStopped
	} else if result.Action == ActionStart {
		desired = DesiredRunning
	}
	result.DesiredState = desired
	args := mutationArgs(result.Action, definition.ComponentRefs)
	actionOutput, err := c.runner.Run(ctx, runtimeCommand(target, args, definition.ComponentRefs))
	if err != nil {
		return result, &Error{ReasonCode: ReasonRuntimeUnavailable, Retryable: true, Message: "service action failed: " + logging.RedactText(err.Error())}
	}
	observed := strings.TrimSpace(actionOutput.ObservedState)
	if target.Adapter == "compose" || target.Adapter == applicationComposeAdapter {
		observed, err = c.observe(ctx, target, definition.ComponentRefs)
		if err != nil {
			return result, err
		}
	} else if observed != DesiredRunning && observed != DesiredStopped {
		return result, &Error{ReasonCode: ReasonRuntimeUnavailable, Retryable: true, Message: "service adapter returned no bounded observed state"}
	}
	result.ObservedState = observed
	result.OperationRef = strings.TrimSpace(actionOutput.OperationRef)
	if result.Action == ActionStart || result.Action == ActionStop {
		state.Revision++
		state.Services[result.ServiceKey] = DesiredService{State: desired, ChangedAt: c.now().UTC(), Binding: &DesiredServiceBinding{PlanHash: authority.PlanHash, ServiceContractHash: authority.ServiceContractHash}}
		state.UpdatedAt = c.now().UTC()
		if err := c.persistState(&state); err != nil {
			return result, err
		}
	}
	result.Revision = state.Revision
	result.Checks = []Check{{Name: "owner_approval", Status: "ok"}, {Name: "runtime_action", Status: "ok"}, {Name: "runtime_observation", Status: "ok", Detail: observed}}
	result.EvidenceRef, err = c.persistEvidence(result)
	if err != nil {
		return result, err
	}
	if err := c.updateAccessManifest(result.ServiceKey, definition.AllowedActions, result.DesiredState, result.EvidenceRef); err != nil {
		return result, err
	}
	return result, nil
}

func (c *Controller) updateAccessManifest(serviceKey string, allowedActions []string, desiredState, evidenceRef string) error {
	path := filepath.Join(c.workspace, ".stackkit", "access.json")
	raw, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return &Error{ReasonCode: ReasonRuntimeUnavailable, Retryable: true, Message: "read access manifest: " + err.Error()}
	}
	var manifest map[string]any
	if err := json.Unmarshal(raw, &manifest); err != nil {
		return &Error{ReasonCode: ReasonRuntimeUnavailable, Message: "decode access manifest: " + err.Error()}
	}
	services, _ := manifest["services"].([]any)
	for _, item := range services {
		service, _ := item.(map[string]any)
		if normalizeServiceKey(fmt.Sprint(service["key"])) != serviceKey {
			continue
		}
		service["desiredState"] = desiredState
		service["allowedActions"] = append([]string(nil), allowedActions...)
		service["evidenceRef"] = evidenceRef
	}
	updated, err := json.MarshalIndent(manifest, "", "  ")
	if err != nil {
		return err
	}
	updated = append(updated, '\n')
	return writePrivateAtomic(c.workspace, filepath.ToSlash(filepath.Join(".stackkit", "access.json")), updated)
}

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

// RequireApplyStartAllowed runs under the lifecycle lock, before any executor.
// Compose may start dependencies even if the requested service is different.
// A narrower verified plan leaves unselected services and their intent alone.
func RequireApplyStartAllowed(workspace string, plan generationartifact.VerifiedPlan) error {
	return requireProjectStartAllowed(workspace, &plan)
}

// RequireUpgradeStartAllowed protects both target and prior-release Apply.
// Neither child executable can be assumed to implement stop admission. Check
// again under the mutation lock even when a caller also checks before discovery.
func RequireUpgradeStartAllowed(workspace string) error {
	return requireProjectStartAllowed(workspace, nil)
}

func requireProjectStartAllowed(workspace string, plan *generationartifact.VerifiedPlan) error {
	state, exists, err := readSignedStateIfExists(workspace, ownerSigner{})
	if err != nil || !exists {
		return err
	}
	var stopped []string
	for key, desired := range state.Services {
		switch desired.State {
		case DesiredRunning:
			continue
		case DesiredStopped:
			stopped = append(stopped, key)
		default:
			return &Error{ReasonCode: reasonDesiredStateInvalid, Message: "desired service state is malformed"}
		}
	}
	if len(stopped) == 0 {
		return nil
	}
	sort.Strings(stopped)
	if plan != nil {
		authority, err := projectServiceAuthority(plan.Canonical())
		if err != nil {
			return err
		}
		// Check every selected binding first. A stale binding takes priority
		// over a normal stop, with stable ordering across repeated requests.
		var affected []string
		for _, key := range stopped {
			if _, selected := authority.Services[key]; !selected {
				continue
			}
			if err := requireDesiredServiceAuthority(state, state.Services[key], authority); err != nil {
				return err
			}
			affected = append(affected, key)
		}
		if len(affected) == 0 {
			return nil
		}
		stopped = affected
	}
	return &Error{
		ReasonCode: ReasonServiceStopped, Stopped: stopped,
		Message: "this operation could start a service the owner stopped: " + strings.Join(stopped, ", "),
	}
}

// StoppedComponents returns the Compose components of every service the owner
// stopped, by physical Compose project. It only names containers and authorizes
// nothing, so it reads the generated plan by its own hash without the CUE
// verification a mutation needs. A stop whose plan binding went stale counts.
func StoppedComponents(workspace string) (map[string][]string, error) {
	state, exists, err := readSignedStateIfExists(workspace, ownerSigner{})
	if err != nil || !exists {
		return nil, err
	}
	stopped := map[string][]string{}
	var authority runtimeAuthority
	for key, desired := range state.Services {
		if desired.State != DesiredStopped {
			continue
		}
		if authority.Services == nil {
			raw, err := os.ReadFile(filepath.Join(workspace, filepath.FromSlash(defaultPlanPath)))
			if err != nil {
				return nil, err
			}
			if _, err := resolvedplan.DecodeCanonicalPlan(raw); err != nil {
				return nil, err
			}
			if authority, err = projectServiceAuthority(raw); err != nil {
				return nil, err
			}
		}
		if definition, selected := authority.Services[key]; selected {
			project := "stackkit-" + definition.RuntimeRef
			stopped[project] = append(stopped[project], definition.ComponentRefs...)
		}
	}
	return stopped, nil
}

// ReconcileAfterApply reapplies durable stopped intent through the declared adapter.
// Changes to selected services invalidate their stopped intent fail-closed.
// A narrower Apply leaves signed intent for unselected services untouched.
// Apply already holds the lifecycle mutation lock; reconciliation must not
// call public Mutate or recursively acquire that same cross-process lock.
func (c *Controller) ReconcileAfterApply(ctx context.Context) error {
	if _, err := os.Lstat(filepath.Join(c.workspace, filepath.FromSlash(stateRelativePath))); errors.Is(err, os.ErrNotExist) {
		return nil
	} else if err != nil {
		return err
	}
	authority, err := c.authority()
	if err != nil {
		return err
	}
	state, exists, err := c.loadSignedStateIfExists()
	if err != nil || !exists {
		return err
	}
	for serviceKey, desired := range state.Services {
		if desired.State != DesiredStopped {
			continue
		}
		definition, ok := authority.Services[serviceKey]
		if !ok {
			continue
		}
		if err := requireDesiredServiceAuthority(state, desired, authority); err != nil {
			return err
		}
		if definition.Critical || !slices.Contains(definition.AllowedActions, ActionStop) {
			return &Error{ReasonCode: ReasonContractChanged, Message: "persisted desired state references a service that is no longer stoppable"}
		}
		target, err := c.runtimeTarget(definition, authority)
		if err != nil {
			return err
		}
		args := mutationArgs(ActionStop, definition.ComponentRefs)
		if _, err := c.runner.Run(ctx, runtimeCommand(target, args, definition.ComponentRefs)); err != nil {
			return &Error{ReasonCode: ReasonRuntimeUnavailable, Retryable: true, Message: "reconcile desired service state: " + logging.RedactText(err.Error())}
		}
	}
	return nil
}

type runtimeAuthority struct {
	PlanHash            string
	ServiceContractHash string
	Services            map[string]serviceDefinition
}

// runtimeTarget is the resolved runtime of one declared service.
type runtimeTarget struct {
	Workspace     string
	CustodyDigest string
	Adapter       string
	RuntimeRef    string
	ComposePath   string
	ExternalID    string
	HTTPConfig    platformdeploy.HTTPConfig
}

func (c *Controller) authority() (runtimeAuthority, error) {
	var raw []byte
	if len(c.retainedPlan) > 0 {
		raw = c.retainedPlan
	} else {
		info, err := os.Lstat(c.planPath)
		if err != nil || !info.Mode().IsRegular() || info.Mode()&os.ModeSymlink != 0 {
			return runtimeAuthority{}, &Error{ReasonCode: "resolved_plan_unavailable", Message: "canonical ResolvedPlan is not a regular owner-custodied file"}
		}
		raw, err = os.ReadFile(c.planPath)
		if err != nil {
			return runtimeAuthority{}, &Error{ReasonCode: "resolved_plan_unavailable", Message: "read canonical ResolvedPlan: " + err.Error()}
		}
	}
	if _, err := resolvedplan.DecodeCanonicalPlan(raw); err != nil {
		return runtimeAuthority{}, &Error{ReasonCode: "resolved_plan_invalid", Message: "verify canonical ResolvedPlan: " + err.Error()}
	}
	if err := c.verifyPlan(raw); err != nil {
		return runtimeAuthority{}, &Error{ReasonCode: ReasonPlanChanged, Message: "canonical ResolvedPlan differs from the CUE-verified execution authority"}
	}
	return projectServiceAuthority(raw)
}

// ProjectPlanControls shares the controller projection with manifests built from
// an independently verified canonical ResolvedPlan. It does not authorize execution.
func ProjectPlanControls(raw []byte) (map[string][]Control, error) {
	authority, err := projectServiceAuthority(raw)
	if err != nil {
		return nil, err
	}
	controls := map[string][]Control{}
	for _, definition := range authority.Services {
		controls[definition.ModuleID] = append(controls[definition.ModuleID], definition)
	}
	for moduleID := range controls {
		sort.Slice(controls[moduleID], func(i, j int) bool { return controls[moduleID][i].Key < controls[moduleID][j].Key })
	}
	return controls, nil
}

func projectServiceAuthority(raw []byte) (runtimeAuthority, error) {
	var plan servicePlanProjection
	if json.Unmarshal(raw, &plan) != nil || !cursorPattern.MatchString(plan.PlanHash) {
		return runtimeAuthority{}, &Error{ReasonCode: "resolved_plan_invalid", Message: "canonical ResolvedPlan has no valid planHash"}
	}
	declared := make([]serviceDefinition, 0)
	for _, module := range plan.Modules {
		for _, definition := range module.ServiceControls {
			definition.ModuleID = module.ID
			declared = append(declared, definition)
		}
	}
	definitions := make([]serviceDefinition, 0)
	services := map[string]serviceDefinition{}
	serviceRefs := map[string]struct{}{}
	componentRefs := map[string]struct{}{}
	for _, candidates := range [][]serviceDefinition{declared, plan.applicationServiceControls(declared)} {
		for _, candidate := range candidates {
			definition, err := normalizeServiceDefinition(candidate)
			if err != nil {
				return runtimeAuthority{}, &Error{ReasonCode: "resolved_plan_invalid", Message: err.Error()}
			}
			if _, duplicate := services[definition.Key]; duplicate {
				return runtimeAuthority{}, &Error{ReasonCode: "resolved_plan_invalid", Message: "canonical ResolvedPlan controls a service more than once"}
			}
			if _, duplicate := serviceRefs[definition.ServiceRef]; duplicate {
				return runtimeAuthority{}, &Error{ReasonCode: "resolved_plan_invalid", Message: "canonical ResolvedPlan controls a service endpoint more than once"}
			}
			for _, componentRef := range definition.ComponentRefs {
				componentIdentity := definition.RuntimeRef + "\x00" + componentRef
				if _, duplicate := componentRefs[componentIdentity]; duplicate {
					return runtimeAuthority{}, &Error{ReasonCode: "resolved_plan_invalid", Message: "canonical ResolvedPlan assigns a runtime component more than once"}
				}
				componentRefs[componentIdentity] = struct{}{}
			}
			services[definition.Key] = definition
			serviceRefs[definition.ServiceRef] = struct{}{}
			definitions = append(definitions, definition)
		}
	}
	sort.Slice(definitions, func(i, j int) bool { return definitions[i].Key < definitions[j].Key })
	hash, err := serviceContractHash(definitions)
	if err != nil {
		return runtimeAuthority{}, &Error{ReasonCode: "resolved_plan_invalid", Message: "hash service controls: " + err.Error()}
	}
	return runtimeAuthority{PlanHash: plan.PlanHash, ServiceContractHash: hash, Services: services}, nil
}

func normalizeServiceDefinition(candidate serviceDefinition) (serviceDefinition, error) {
	rawKey, rawServiceRef, rawAdapter, rawRuntimeRef := candidate.Key, candidate.ServiceRef, candidate.Adapter, candidate.RuntimeRef
	candidate.Key = strings.TrimSpace(candidate.Key)
	candidate.ServiceRef = strings.TrimSpace(candidate.ServiceRef)
	candidate.Adapter = strings.TrimSpace(candidate.Adapter)
	candidate.RuntimeRef = strings.TrimSpace(candidate.RuntimeRef)
	if candidate.Key != rawKey || candidate.Key != normalizeServiceKey(candidate.Key) || candidate.ServiceRef != rawServiceRef ||
		candidate.Adapter != rawAdapter || candidate.RuntimeRef != rawRuntimeRef {
		return serviceDefinition{}, errors.New("canonical ResolvedPlan has a non-canonical service-control identity")
	}
	if !contractIDPattern.MatchString(candidate.Key) || !contractIDPattern.MatchString(candidate.ServiceRef) || !contractIDPattern.MatchString(candidate.RuntimeRef) {
		return serviceDefinition{}, errors.New("canonical ResolvedPlan has an invalid service-control identity")
	}
	if candidate.Adapter != "compose" && candidate.Adapter != "coolify" && candidate.Adapter != applicationComposeAdapter {
		return serviceDefinition{}, errors.New("canonical ResolvedPlan has an unsupported service-control adapter")
	}
	componentRefs, err := normalizedContractIDs(candidate.ComponentRefs)
	if err != nil {
		return serviceDefinition{}, fmt.Errorf("canonical ResolvedPlan service %s components: %w", candidate.Key, err)
	}
	actions, err := normalizedActions(candidate.AllowedActions)
	if err != nil {
		return serviceDefinition{}, fmt.Errorf("canonical ResolvedPlan service %s actions: %w", candidate.Key, err)
	}
	if candidate.Critical && slices.Contains(actions, ActionStop) {
		return serviceDefinition{}, fmt.Errorf("canonical ResolvedPlan critical service %s allows stop", candidate.Key)
	}
	candidate.ComponentRefs, candidate.AllowedActions = componentRefs, actions
	return candidate, nil
}

func normalizedContractIDs(values []string) ([]string, error) {
	if len(values) == 0 {
		return nil, errors.New("must not be empty")
	}
	result := append([]string(nil), values...)
	for index := range result {
		trimmed := strings.TrimSpace(result[index])
		if trimmed != result[index] {
			return nil, errors.New("contains a non-canonical component reference")
		}
		result[index] = trimmed
		if !contractIDPattern.MatchString(result[index]) {
			return nil, errors.New("contains an invalid component reference")
		}
	}
	sort.Strings(result)
	for index := 1; index < len(result); index++ {
		if result[index] == result[index-1] {
			return nil, errors.New("contains a duplicate component reference")
		}
	}
	return result, nil
}

func normalizedActions(values []string) ([]string, error) {
	if len(values) == 0 {
		return nil, errors.New("must not be empty")
	}
	allowed := map[string]struct{}{ActionStart: {}, ActionStop: {}, ActionRestart: {}, ActionLogs: {}}
	result := append([]string(nil), values...)
	for index := range result {
		trimmed := strings.TrimSpace(result[index])
		if trimmed != result[index] {
			return nil, errors.New("contains a non-canonical action")
		}
		result[index] = trimmed
		if _, ok := allowed[result[index]]; !ok {
			return nil, errors.New("contains an unsupported action")
		}
	}
	sort.Strings(result)
	for index := 1; index < len(result); index++ {
		if result[index] == result[index-1] {
			return nil, errors.New("contains a duplicate action")
		}
	}
	return result, nil
}

func serviceContractHash(definitions []serviceDefinition) (string, error) {
	payload, err := json.Marshal(struct {
		APIVersion string              `json:"apiVersion"`
		Services   []serviceDefinition `json:"services"`
	}{APIVersion: "stackkit.service-control/v2", Services: definitions})
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(payload)
	return "sha256:" + hex.EncodeToString(sum[:]), nil
}

func (c *Controller) runtimeTarget(definition serviceDefinition, authority runtimeAuthority) (runtimeTarget, error) {
	custodyDigest := ""
	if definition.Adapter == applicationComposeAdapter || definition.Adapter == "coolify" {
		project := "stackkit-" + definition.RuntimeRef
		present, err := deploymentcontract.HasOwnerHostDeployment(c.workspace, project)
		if err != nil {
			return runtimeTarget{}, err
		}
		if present {
			state, err := deploymentcontract.LoadOwnerHostDeployment(c.workspace, project)
			if err != nil {
				return runtimeTarget{}, err
			}
			custodyDigest = hostDeploymentDigest(state)
			wanted := definition.Adapter
			if b := state.PlanBinding; b != nil {
				if b.PlanHash != authority.PlanHash || b.ServiceContractHash != authority.ServiceContractHash ||
					b.ServiceKey != definition.Key || b.RuntimeRef != definition.RuntimeRef || b.SourceAdapter != definition.Adapter || b.ArtifactDigest != state.ArtifactDigest {
					return runtimeTarget{}, &Error{ReasonCode: ReasonPlanChanged, Message: "service control differs from the signed manager/applied-plan binding"}
				}
			}
			if wanted == applicationComposeAdapter {
				wanted = standaloneComposeRuntimeAdapter
			}
			if err := deploymentcontract.RequireHostDeploymentManager(state, wanted); err != nil {
				return runtimeTarget{}, &Error{ReasonCode: "workload_manager_conflict", Message: err.Error()}
			}
		}
	}
	if definition.Adapter == "compose" || definition.Adapter == applicationComposeAdapter {
		path := filepath.Join(c.workspace, ".stackkit", "runtime", definition.RuntimeRef, "compose.yaml")
		if definition.Adapter == applicationComposeAdapter {
			path = applicationComposePath(c.workspace, definition.RuntimeRef)
		}
		info, err := os.Lstat(path)
		if err != nil || !info.Mode().IsRegular() || info.Mode()&os.ModeSymlink != 0 {
			return runtimeTarget{}, &Error{ReasonCode: ReasonRuntimeUnavailable, Retryable: true, Message: "declared Compose runtime is unavailable"}
		}
		return runtimeTarget{Adapter: definition.Adapter, RuntimeRef: definition.RuntimeRef, ComposePath: filepath.Clean(path)}, nil
	}
	if definition.Adapter == "coolify" {
		cfg, ref, err := nativehost.LoadOwnedCoolifyServiceConfig(context.Background(), c.workspace, "stackkit-"+definition.RuntimeRef)
		if err != nil {
			return runtimeTarget{}, err
		}
		return runtimeTarget{Workspace: c.workspace, CustodyDigest: custodyDigest, Adapter: definition.Adapter, RuntimeRef: definition.RuntimeRef, ExternalID: ref.ExternalID, HTTPConfig: cfg}, nil
	}
	return runtimeTarget{}, &Error{ReasonCode: ReasonRuntimeUnavailable, Message: "service control has no runtime owner for adapter " + strconv.Quote(definition.Adapter)}
}

// ManagerPlanBinding narrows an independently verified current Apply to the
// controller's exact canonical service contract. It does not admit Apply.
func (c *Controller) ManagerPlanBinding(state deploymentcontract.HostDeployment, applyResultHash string) (deploymentcontract.HostManagerPlanBinding, error) {
	authority, err := c.authority()
	if err != nil {
		return deploymentcontract.HostManagerPlanBinding{}, err
	}
	definition, ok := authority.Services[state.WorkloadRef]
	if !ok || definition.RuntimeRef != state.WorkloadRef+"-"+state.NodeRef ||
		(definition.Adapter != applicationComposeAdapter && definition.Adapter != "coolify") ||
		!cursorPattern.MatchString(applyResultHash) {
		return deploymentcontract.HostManagerPlanBinding{}, errors.New("current applied plan has no exact node workload service control")
	}
	return deploymentcontract.HostManagerPlanBinding{PlanHash: authority.PlanHash, ApplyResultHash: applyResultHash,
		ServiceContractHash: authority.ServiceContractHash, ServiceKey: definition.Key, RuntimeRef: definition.RuntimeRef,
		SourceAdapter: definition.Adapter, ArtifactDigest: state.ArtifactDigest}, nil
}

func runtimeCommand(target runtimeTarget, args, componentRefs []string) runtimeCommandRequest {
	return runtimeCommandRequest{Workspace: target.Workspace, CustodyDigest: target.CustodyDigest, Adapter: target.Adapter, RuntimeRef: target.RuntimeRef, ComposePath: target.ComposePath, ExternalID: target.ExternalID, HTTPConfig: target.HTTPConfig, Args: args, ComponentRefs: append([]string(nil), componentRefs...)}
}

// Read the signed intent under the same lifecycle lock as the adapter call.
// A restart admitted remotely can arrive after a local stop. Only an explicit
// start may change that intent back to running.
func (c *Controller) loadMutationState(authority runtimeAuthority, serviceKey, action string) (DesiredState, error) {
	state, exists, err := c.loadSignedStateIfExists()
	if err != nil {
		return DesiredState{}, err
	}
	if exists {
		// Authenticate the whole ledger, but bind only the requested service.
		// Every retained legacy entry keeps the authority that signed it.
		for key, desired := range state.Services {
			if desired.Binding == nil {
				desired.Binding = &DesiredServiceBinding{PlanHash: state.PlanHash, ServiceContractHash: state.ServiceContractHash}
				state.Services[key] = desired
			}
		}
		if desired, found := state.Services[serviceKey]; found {
			if desired.State != DesiredRunning && desired.State != DesiredStopped {
				return DesiredState{}, &Error{ReasonCode: reasonDesiredStateInvalid, Message: "desired service state is malformed"}
			}
			if err := requireDesiredServiceAuthority(state, desired, authority); err != nil {
				if desired.State == DesiredStopped {
					return DesiredState{}, err
				}
				delete(state.Services, serviceKey)
			}
			if action == ActionRestart && desired.State == DesiredStopped {
				return DesiredState{}, &Error{ReasonCode: ReasonServiceStopped, Message: "the owner stopped this service. Only an explicit start can resume it"}
			}
		}
		state.PlanHash, state.ServiceContractHash = authority.PlanHash, authority.ServiceContractHash
		return state, nil
	}
	ownerRef, err := c.signer.OwnerRef(c.workspace)
	if err != nil {
		return DesiredState{}, &Error{ReasonCode: "owner_custody_unavailable", Message: err.Error()}
	}
	return DesiredState{APIVersion: StateAPIVersion, OwnerRef: ownerRef, PlanHash: authority.PlanHash, ServiceContractHash: authority.ServiceContractHash, Services: map[string]DesiredService{}}, nil
}

func (c *Controller) loadSignedStateIfExists() (DesiredState, bool, error) {
	return readSignedStateIfExists(c.workspace, c.signer)
}

func readSignedStateIfExists(workspace string, verifier signer) (DesiredState, bool, error) {
	path := filepath.Join(workspace, filepath.FromSlash(stateRelativePath))
	raw, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return DesiredState{}, false, nil
	}
	if err != nil {
		return DesiredState{}, false, err
	}
	var state DesiredState
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&state); err != nil || decoder.Decode(&struct{}{}) != io.EOF ||
		state.APIVersion != StateAPIVersion || state.Services == nil {
		return DesiredState{}, false, &Error{ReasonCode: reasonDesiredStateInvalid, Message: "desired service state is malformed"}
	}
	canonical, err := stateSigningBytes(state)
	if err != nil || verifier.Verify(workspace, canonical, state.Signature) != nil {
		return DesiredState{}, false, &Error{ReasonCode: "desired_state_signature_invalid", Message: "desired service state signature does not verify"}
	}
	return state, true, nil
}

func requireDesiredServiceAuthority(state DesiredState, desired DesiredService, authority runtimeAuthority) error {
	planHash, contractHash := state.PlanHash, state.ServiceContractHash
	if desired.Binding != nil {
		planHash, contractHash = desired.Binding.PlanHash, desired.Binding.ServiceContractHash
	}
	if planHash != authority.PlanHash {
		return &Error{ReasonCode: ReasonPlanChanged, Message: "desired service state was invalidated by a plan change"}
	}
	if contractHash != authority.ServiceContractHash {
		return &Error{ReasonCode: ReasonContractChanged, Message: "desired service state was invalidated by a service-contract change"}
	}
	return nil
}

func (c *Controller) persistState(state *DesiredState) error {
	canonical, err := stateSigningBytes(*state)
	if err != nil {
		return err
	}
	state.Signature, err = c.signer.Sign(c.workspace, canonical)
	if err != nil {
		return err
	}
	payload, err := json.MarshalIndent(state, "", "  ")
	if err != nil {
		return err
	}
	return writePrivateAtomic(c.workspace, stateRelativePath, append(payload, '\n'))
}

func (c *Controller) persistEvidence(value any) (string, error) {
	payload, err := json.Marshal(value)
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(payload)
	digest := hex.EncodeToString(sum[:])
	relative := filepath.ToSlash(filepath.Join(evidenceRoot, digest+".json"))
	if err := writePrivateAtomic(c.workspace, relative, append(payload, '\n')); err != nil {
		return "", err
	}
	return "stackkit-evidence://service-control/sha256:" + digest, nil
}

func stateSigningBytes(state DesiredState) ([]byte, error) {
	state.Signature = localevidence.OwnerPolicyStateSignature{}
	return json.Marshal(state)
}

func writePrivateAtomic(workspace, relative string, payload []byte) error {
	directory := filepath.Dir(filepath.Join(workspace, filepath.FromSlash(relative)))
	if err := os.MkdirAll(directory, 0o700); err != nil {
		return err
	}
	if err := os.Chmod(directory, 0o700); err != nil {
		return err
	}
	root, err := confinedfs.Open(workspace)
	if err != nil {
		return err
	}
	defer func() { _ = root.Close() }()
	view, err := root.View(".")
	if err != nil {
		return err
	}
	result, err := view.WriteAtomic0600(filepath.ToSlash(relative), payload)
	if err != nil {
		return err
	}
	if !result.Installed || !result.FileSynced {
		return errors.New("service control evidence was not durably installed")
	}
	return root.VerifyPathIdentity()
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

func mutationArgs(action string, components []string) []string {
	switch action {
	case ActionStart:
		return append([]string{"start"}, components...)
	case ActionStop:
		return append([]string{"stop", "--timeout", "60"}, components...)
	default:
		return append([]string{"restart", "--timeout", "60"}, components...)
	}
}

func logsArgs(tail int, components []string) []string {
	return append([]string{"logs", "--no-color", "--timestamps", "--tail", strconv.Itoa(tail)}, components...)
}

func normalizeServiceKey(value string) string { return strings.ToLower(strings.TrimSpace(value)) }

func parseLogs(raw []byte, limit int, fallback time.Time) ([]LogEntry, bool) {
	entries := make([]LogEntry, 0, limit)
	scanner := bufio.NewScanner(bytes.NewReader(raw))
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

type ownerSigner struct{}

func (ownerSigner) OwnerRef(workspace string) (string, error) {
	owner, err := localevidence.LoadOwnerCustody(workspace)
	return owner.OwnerRef, err
}
func (ownerSigner) Sign(workspace string, payload []byte) (localevidence.OwnerPolicyStateSignature, error) {
	return localevidence.SignOwnerPolicyState(workspace, payload)
}
func (ownerSigner) Verify(workspace string, payload []byte, signature localevidence.OwnerPolicyStateSignature) error {
	return localevidence.VerifyOwnerPolicyState(workspace, payload, signature)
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
