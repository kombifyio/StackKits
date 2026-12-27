package ownapplication

// "Stack it": rebuild one observed container StackKits did not install as an
// own application (homelab.own-application/v4), so it gets the own-application
// lifecycle: digest-pinned update and rollback, volume backup, logs, stop and
// status. The original is never edited; it is stopped and retained until the
// owner releases it.

import (
	"context"
	"errors"
	"regexp"

	contract "github.com/kombifyio/stackkits/contracts/ownapplication"
	"github.com/kombifyio/stackkits/internal/runtimeexecutor/nativehost"
)

const (
	AdoptionResultVersion     = "stackkit.own-application-adoption/v1"
	adoptionCheckpointVersion = "stackkit.own-application-adoption-checkpoint/v1"
	adoptionDirectory         = ".stackkit/own-applications/adoptions"

	RowKept    = "kept"
	RowChanged = "changed"
	RowRefused = "refused"

	// Defaults for an original without limits: an own application is always
	// bounded, and 512 MiB is too small for most applications people run.
	adoptedDefaultMemoryMiB = 2048
	adoptedDefaultCPUs      = 2
)

var secretKey = regexp.MustCompile(`(?:^|_)(?:KEY|TOKEN|PASSWORD|SECRET)$`)
var envName = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)
var nameCleaner = regexp.MustCompile(`[^a-z0-9]+`)

// AdoptionRequest selects one phase of one adoption.
type AdoptionRequest struct {
	Phase     string // inspect, plan, adopt, verify, restore-original or release-original
	Container string
	// SecretEnv marks further variable names as credentials. Every value is
	// already hidden; a marked name is also classified as a secret.
	SecretEnv             []string
	Name                  string
	HTTPPort              int
	HTTPService           string
	AdoptComposeProject   bool
	NoOutbound            bool
	MemoryMiB             int
	CPUs                  float64
	SecurityObservability bool
	MonitoringIntegration bool
	PlanDigest            string
	OperationID           string
	OwnerApproved         bool
	// HelperImage is the installed, digest-pinned backup helper that measures,
	// copies and checksums data. Empty only for an offline plan.
	HelperImage  string
	Installation contract.Installation
	// Offline plans against an explicit installation file: no node custody,
	// no secret commitment and no data measurement.
	Offline bool
}

// AdoptionRow is one observed setting and what the adopted application does
// with it.
type AdoptionRow struct {
	// Code is the stable machine code of the row (docs/APPLICATION_ADOPTION.md
	// "Plan row codes"); Values carries its structured facts. Reason is the
	// English explanation of the same row.
	Code     string            `json:"code"`
	Values   map[string]string `json:"values,omitempty"`
	Field    string            `json:"field"`
	Status   string            `json:"status"`
	Observed string            `json:"observed,omitempty"`
	Adopted  string            `json:"adopted,omitempty"`
	Reason   string            `json:"reason,omitempty"`
	// volatile rows (data size, readiness) never enter the plan digest.
	volatile bool
}

// AdoptionHooks lets the command layer apply the checks and follow-ups every
// own-application mutation already runs.
type AdoptionHooks struct {
	BeforeCreate  func(contract.Application) error
	AfterMutation func()
}

// adoptionPlan is the deterministic part of a plan plus the private secret
// values that never leave the process.
type adoptionPlan struct {
	result         AdoptionResult
	source         *nativehost.OwnAdoptionMount
	serviceSources map[string]nativehost.OwnAdoptionMount
	composeProject string
	originals      []AdoptionOriginalContainer
	secrets        map[string]string
	running        bool
	restart        string
	address        string
}

// rowValues pairs keys and values into a row's structured values.
func rowValues(pairs []string) map[string]string {
	if len(pairs) == 0 {
		return nil
	}
	values := make(map[string]string, len(pairs)/2)
	for i := 0; i+1 < len(pairs); i += 2 {
		values[pairs[i]] = pairs[i+1]
	}
	return values
}
func (p *adoptionPlan) row(code, field, status, observed, adopted, reason string, values ...string) {
	p.result.Rows = append(p.result.Rows, AdoptionRow{Code: code, Values: rowValues(values), Field: field, Status: status, Observed: observed, Adopted: adopted, Reason: reason})
}
func (p *adoptionPlan) refuse(code, field, observed, reason string, values ...string) {
	p.row(code, field, RowRefused, observed, "", reason, values...)
}

var newAdoptionDocker = nativehost.NewOwnAdoptionDocker

var bareImageIDPattern = regexp.MustCompile(`^(?:sha256:)?[a-f0-9]{12,64}$`)

// Adopt runs one phase of a container adoption.
func Adopt(ctx context.Context, workspace string, req AdoptionRequest, hooks AdoptionHooks) (AdoptionResult, error) {
	docker := newAdoptionDocker()
	switch req.Phase {
	case "inspect":
		p, err := observe(ctx, docker, req)
		if err != nil {
			return AdoptionResult{}, err
		}
		p.result.Outcome, p.result.Admissible = "inspected", !hasRefusal(p.result.Rows)
		p.result.Notice = "Inspection only; nothing has changed. Run --phase plan for the admitted application, its data copy, the downtime and the plan digest."
		return p.result, nil
	case "plan":
		p, err := plan(ctx, workspace, docker, req)
		if err != nil {
			return AdoptionResult{}, err
		}
		return p.result, nil
	case "adopt":
		return adopt(ctx, workspace, docker, req, hooks)
	case "verify":
		return verifyAdoption(ctx, workspace, docker, req)
	case "restore-original":
		return restoreOriginal(ctx, workspace, docker, req, hooks)
	case "release-original":
		return releaseOriginal(ctx, workspace, docker, req)
	}
	return AdoptionResult{}, errors.New("phase must be inspect, plan, adopt or verify (or --restore-original / --release-original)")
}

func applyAdoptionIntegrationOptions(p *adoptionPlan, app *contract.Application, req AdoptionRequest) {
	if !req.SecurityObservability && !req.MonitoringIntegration {
		return
	}
	opts := &contract.IntegrationOptions{
		SecurityObservability: req.SecurityObservability,
		MonitoringIntegration: req.MonitoringIntegration,
	}
	app.IntegrationOptions = opts
	p.result.IntegrationOptions = opts
	if req.SecurityObservability {
		p.row("integration_security_observability", "security-observability", RowChanged, "off", "enabled", "opted into Guard update and CVE vulnerability observability for this stacked application")
	}
	if req.MonitoringIntegration {
		p.row("integration_monitoring", "monitoring-integration", RowChanged, "off", "enabled", "opted into native integration with the active monitoring stack")
	}
}

func secretMaterial(secrets map[string]string) map[string]string {
	if len(secrets) == 0 {
		return nil
	}
	return secrets
}

func hasRefusal(rows []AdoptionRow) bool {
	for _, row := range rows {
		if row.Status == RowRefused {
			return true
		}
	}
	return false
}
