package commands

import (
	"context"
	"github.com/kombifyio/stackkits/contracts/runtimeexecutor"
	"github.com/kombifyio/stackkits/internal/applyledger"
	"github.com/kombifyio/stackkits/internal/architecturev2"
	"github.com/kombifyio/stackkits/internal/architecturev2renderer"
	"github.com/kombifyio/stackkits/internal/generationartifact"
	"github.com/kombifyio/stackkits/internal/stackspecmigration"
	"github.com/kombifyio/stackkits/internal/workloadremoval"
	"io"
	"strings"
	"time"
)

type architectureV2ExecutionMode string

const (
	architectureV2Generate architectureV2ExecutionMode = "generate"
	architectureV2Plan     architectureV2ExecutionMode = "plan"
	architectureV2Apply    architectureV2ExecutionMode = "apply"
	architectureV2Verify   architectureV2ExecutionMode = "verify"
	architectureV2Prepare  architectureV2ExecutionMode = "prepare"
	architectureV2Remove   architectureV2ExecutionMode = "remove"
	architectureV2Upgrade  architectureV2ExecutionMode = "upgrade"
	architectureV2Cluster  architectureV2ExecutionMode = "cluster join-token"
	architectureV2Status   architectureV2ExecutionMode = "status"
	architectureV2Validate architectureV2ExecutionMode = "validate"
	architectureV2AppAdd   architectureV2ExecutionMode = "app add"
	architectureV2AddonAdd architectureV2ExecutionMode = "addon add"
	architectureV2AddonRm  architectureV2ExecutionMode = "addon remove"
	architectureV2AddonLs  architectureV2ExecutionMode = "addon list"
)

type architectureV2ExecutionCLIOptions struct {
	inventoryPath       string
	planPath            string
	manifestPath        string
	stackSpecData       []byte
	inventoryData       []byte
	receiptPath         string
	expectedPlanHash    string
	localSiteRef        string
	localNodeRef        string
	localChannelRef     string
	outputRoot          string
	context             context.Context
	inventoryReadOnly   bool
	beforeApplyMutation func()

	// keepStoredSpec generates exactly the stored setup. An application
	// transfer binds its admitted candidate to the generated plan; the next
	// ordinary generate opens the applications away from home.
	keepStoredSpec bool

	// runtimeInventoryData is the Inventory as it stands on this host. The
	// execution channels are bound from it, so the digest of the operations
	// executable is always checked against the current one, also when
	// inventoryData reads as the generated or an earlier plan recorded it.
	runtimeInventoryData []byte

	// retainMeasuredCapacity reads a removal's or a verify's RAM, CPU and disk
	// facts from the generated plan (see measuredCapacityFacts). Apply measures
	// them fresh.
	retainMeasuredCapacity bool
	inspectionSink         func(generationartifact.PlanInspection) error
	verifiedPlanSink       func(generationartifact.VerifiedPlan) error
	applySink              func(architectureV2ApplyCommandResult) error
	appliedAuthoritySink   func(nativeV2AppliedAuthority)
	requestedSpecPath      string
	afterApply             func(func() error)
	applyLedgerSink        func(applyledger.Ledger)
	verifySink             func(architectureV2VerifyReport) error
	verifyOffline          bool
	httpProbe              bool
	driftObservation       bool
	legacyPlanFile         string
	workloadRef            string
	workloadRefs           []string
	dataDisposition        string
	homeGrantPath          string // a Cloud member's Home-signed removal grant
	memberGranted          bool   // the member verified that grant first
	removalJSON            bool
	removalOutput          io.Writer
	removalSink            func(workloadremoval.Result) error
	removalEvidenceJSON    bool
	removalEvidenceSink    func(workloadremoval.Evidence) error
	preflightPolicy        string
	// executionScope is the host scope of a multi-host Apply, derived from the
	// same local custody the product authority is composed from.
	executionScope *generationartifact.ApplyExecutionScope
	// requireAppliedTarget refuses a plan whose generation target Apply
	// refuses. Apply always checks it.
	requireAppliedTarget bool
}

type architectureV2ExecutionAuthority interface {
	ResolveCurrent(architecturev2.ResolveInput) (architecturev2.CurrentResolution, error)
	AuthorizeGeneration(architecturev2.GenerationAuthorizationInput) (architecturev2.GenerationAuthorization, error)
	VerifyCanonicalPlan([]byte) (generationartifact.VerifiedPlan, error)
	ReadCanonicalPlan(string) (generationartifact.VerifiedPlan, error)
	PersistCanonicalPlan(string, []byte) (generationartifact.VerifiedPlan, error)
}

type architectureV2ProductApplyAuthority interface {
	architectureV2ExecutionAuthority
	ExecuteProductApply(context.Context, architecturev2.ProductApplyInput) (architecturev2.VerifiedApplyResult, error)
	ReconcileProductApply(context.Context, architecturev2.ProductApplyReconcileInput) (architecturev2.VerifiedApplyResult, error)
}

type architectureV2ProductVerifyAuthority interface {
	VerifyProductApplyResult(architecturev2.ProductApplyResultVerificationInput) (architecturev2.VerifiedApplyResult, error)
}

type architectureV2AppliedRuntimeCustody interface {
	LoadAppliedRuntimeRequest(context.Context, string) (runtimeexecutor.ExecutionRequest, error)
}

type architectureV2ExecutionGate struct {
	newAuthority       func() (architectureV2ExecutionAuthority, error)
	newApplyAuthority  func(string, architectureV2ExecutionCLIOptions) (architectureV2ExecutionAuthority, error)
	newVerifyAuthority func(string, architectureV2ExecutionCLIOptions) (architectureV2ExecutionAuthority, error)
	newRegistry        func() (*architecturev2renderer.Registry, error)
	versions           generationartifact.ComponentVersions
	now                func() time.Time
	removeCompose      func(context.Context, string, workloadremoval.Request) (workloadremoval.Result, error)
	removeMarketplace  func(context.Context, string, workloadremoval.Request) (workloadremoval.Result, error)
	removeCore         func(context.Context, string, workloadremoval.Request) (workloadremoval.Result, error)
}

func newArchitectureV2ExecutionGate() architectureV2ExecutionGate {
	componentVersion := architectureV2ComponentVersion(version)
	return architectureV2ExecutionGate{
		newAuthority: func() (architectureV2ExecutionAuthority, error) {
			return architecturev2.NewEmbeddedService(architecturev2.StackKitsV2Contract(version))
		},
		newApplyAuthority:  newArchitectureV2ProductRuntimeAuthority,
		newVerifyAuthority: newArchitectureV2ProductVerifyAuthority,
		newRegistry:        architecturev2renderer.NewProductRegistry,
		versions: generationartifact.ComponentVersions{
			CLI:       componentVersion,
			Generator: componentVersion,
			Runtime:   componentVersion,
		},
		now: time.Now,
	}
}

// architectureV2ComponentVersion models a development build explicitly as a
// SemVer pre-release. It intentionally remains below the 0.6.0 release
// minimum; tests and release builds provide their actual component version.
func architectureV2ComponentVersion(buildVersion string) string {
	normalized := strings.TrimSpace(buildVersion)
	normalized = strings.TrimPrefix(normalized, "v")
	if normalized == "dev" || normalized == "" {
		return "0.6.0-dev"
	}
	return normalized
}

// preflight handles every classified StackSpec: v2 continues through the
// governed path, v1 stops at the migration boundary. It reports false only when
// no readable StackSpec exists.
func (g architectureV2ExecutionGate) preflight(wd, requestedSpecPath string, mode architectureV2ExecutionMode, options architectureV2ExecutionCLIOptions) (bool, error) {
	rawSpec, sourceVersion, handled, err := classifyArchitectureV2ExecutionSpec(wd, requestedSpecPath)
	if err != nil || !handled {
		return handled, err
	}
	if sourceVersion == stackspecmigration.SourceVersionV1 {
		v1Err := g.rejectV1Execution(rawSpec, mode)
		if mode == architectureV2Apply && len(architecturev2.CandidateIssues(v1Err)) != 0 {
			return true, &applyCandidateRejection{v1Err}
		}
		return true, v1Err
	}
	return true, g.preflightV2(wd, rawSpec, mode, options)
}
