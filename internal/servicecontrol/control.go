// Package servicecontrol owns the local, owner-approved desired state and
// bounded execution contract for StackKits-managed services.
package servicecontrol

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/kombifyio/stackkits/internal/extensions/coolify/platformdeploy"
	"github.com/kombifyio/stackkits/internal/generationartifact"
	"github.com/kombifyio/stackkits/internal/resolvedplan"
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
