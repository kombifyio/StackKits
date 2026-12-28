package architecturev2

import (
	"errors"
	"fmt"
	"regexp"
	"slices"
	"sort"
	"strings"

	"github.com/kombifyio/stackkits/internal/engine"
	"github.com/kombifyio/stackkits/internal/resolvedplan"
	"github.com/kombifyio/stackkits/internal/stackspecmigration"
)

// Feasibility report identity. Homelab validates a proposed layout against
// this contract and never interprets a ResolvedPlan itself.
const (
	FeasibilityAPIVersion = "stackkit.kombify.io/feasibility/v1"
	FeasibilityKind       = "FeasibilityReport"
)

// Workload and outcome verdicts.
const (
	VerdictFeasible   = "feasible"
	VerdictInfeasible = "infeasible"
	VerdictUnknown    = "unknown"
)

// Reason codes produced by the feasibility operation itself. Capacity reason
// codes are the capacityfit codes verbatim (CAPACITY_BELOW_MINIMUM, ...).
const (
	ReasonNodeRefUnknown          = "node_ref_unknown"
	ReasonNodeRefDisabled         = "node_ref_disabled"
	ReasonNodeRefNotEligible      = "node_ref_not_eligible"
	ReasonRuntimeUnsatisfied      = "runtime_admission_unsatisfied"
	ReasonRuntimeUnverified       = "runtime_admission_unverified"
	ReasonInventoryFactMissing    = "inventory_fact_missing"
	ReasonInventoryNodeMissing    = "inventory_node_missing"
	ReasonAMD64LevelBelowMinimum  = "amd64_microarchitecture_below_minimum"
	ReasonDemandUndeclared        = "module_demand_undeclared"
	ReasonCapacityUnassessed      = "capacity_unassessed"
	ReasonNotEvaluated            = "not_evaluated"
	ReasonAssessmentUnavailable   = "capacity_assessment_unavailable"
	reasonResidentLoadExceedsHost = "RESIDENT_LOAD_EXCEEDS_HOST"
)

// FeasibilityInput is the proposal to check: desired StackSpec intent, with the
// nodeRefs the proposal pins, and the exact observed Inventory of those nodes.
type FeasibilityInput struct {
	StackSpec []byte
	Inventory []byte
}

// SourcePolicy marks a reason that comes from a Kombify support policy threshold
// declared in CUE (the kit's resident-load policy) rather than from an observed
// or declared requirement of a module.
const SourcePolicy = "policy"

// FeasibilityReason explains one workload verdict. NodeRef and Axis are set
// when the reason belongs to one node or one capacity axis; Source is set to
// "policy" when a policy threshold, not a module requirement, produced it.
type FeasibilityReason struct {
	Code    string `json:"code"`
	Message string `json:"message"`
	NodeRef string `json:"nodeRef,omitempty"`
	Axis    string `json:"axis,omitempty"`
	Source  string `json:"source,omitempty"`
}

// FeasibilityAdvisory is evidence the outcome does not depend on: the node's
// resident-load policy check is unverified because a module declares no load
// (MODULE_LOAD_UNDECLARED) or the resident memory budget is incomplete
// (RESIDENT_BUDGET_UNDECLARED), or its application data is checked against no
// budget because the StackSpec declares none (DATA_CAPACITY_INTENT_MISSING).
// A caller that needs the node fully verified reads these instead of inferring
// them from the node verdict.
type FeasibilityAdvisory struct {
	Code    string `json:"code"`
	NodeRef string `json:"nodeRef"`
}

// FeasibilityWorkload is the verdict for one selected workload.
// RequestedNodeRefs is what the spec pinned (empty when it pinned nothing) and
// ResolvedNodeRefs is where the compiler placed the workload.
type FeasibilityWorkload struct {
	Workload          string              `json:"workload"`
	Modules           []string            `json:"modules"`
	RequestedNodeRefs []string            `json:"requestedNodeRefs"`
	ResolvedNodeRefs  []string            `json:"resolvedNodeRefs"`
	Verdict           string              `json:"verdict"`
	Reasons           []FeasibilityReason `json:"reasons"`
}

// FeasibilityNode is the capacity verdict of one node that hosts modules.
type FeasibilityNode struct {
	NodeRef     string   `json:"nodeRef"`
	Verdict     string   `json:"verdict"`
	ReasonCodes []string `json:"reasonCodes"`
}

// FeasibilityIssue is a compile or assessment error that no workload owns.
type FeasibilityIssue struct {
	Code    string `json:"code"`
	Path    string `json:"path"`
	Message string `json:"message"`
}

// FeasibilityReport is the side-effect-free answer to "does this proposal fit
// this inventory". CLIVersion is set by the CLI adapter, which owns the build.
type FeasibilityReport struct {
	APIVersion      string                `json:"apiVersion"`
	Kind            string                `json:"kind"`
	CLIVersion      string                `json:"cliVersion"`
	SpecDigest      string                `json:"specDigest"`
	InventoryDigest string                `json:"inventoryDigest"`
	Outcome         string                `json:"outcome"`
	Workloads       []FeasibilityWorkload `json:"workloads"`
	Nodes           []FeasibilityNode     `json:"nodes"`
	Errors          []FeasibilityIssue    `json:"errors"`
	Advisories      []FeasibilityAdvisory `json:"advisories"`
	// Setup is the setup dependency graph: per workload the resolved depth, its
	// steps and personalization state, and for every conflict the edits that
	// clear it. Absent when compilation stopped before the depths were judged.
	Setup *resolvedplan.SetupGraph `json:"setup,omitempty"`
}

// AssessFeasibility resolves the proposal read-only and reports, per workload
// and per node, whether it fits the inventory. It builds on Resolve and the
// capacity assessment only: it never attests host facts, persists a plan,
// writes state or reaches the network.
//
// A report is returned whenever the inputs decode, whatever the outcome. The
// error return is reserved for inputs that cannot be decoded as a native
// StackSpec or an Inventory, which carry no workload to report on, and for an
// internal fault (an error that is not a compiler decision).
func (s *Service) AssessFeasibility(input FeasibilityInput) (FeasibilityReport, error) {
	if s == nil || s.authority == nil || s.compiler == nil || s.validator == nil {
		return FeasibilityReport{}, resolveError(ErrResolveFailed, "service is not initialized", nil)
	}
	if err := s.requireNativeStackSpec(input); err != nil {
		return FeasibilityReport{}, err
	}
	spec, err := decodeYAMLObject(input.StackSpec, "StackSpec")
	if err != nil {
		return FeasibilityReport{}, resolveError(ErrInvalidStackSpec, err.Error(), err)
	}
	inventoryData := input.Inventory
	if len(strings.TrimSpace(string(inventoryData))) == 0 {
		inventoryData = []byte(emptyInventoryDocument)
	}
	inventory, err := decodeYAMLObject(inventoryData, "Inventory")
	if err != nil {
		return FeasibilityReport{}, resolveError(ErrInvalidInventory, err.Error(), err)
	}
	report := FeasibilityReport{
		APIVersion: FeasibilityAPIVersion, Kind: FeasibilityKind,
		Workloads: []FeasibilityWorkload{}, Nodes: []FeasibilityNode{}, Errors: []FeasibilityIssue{}, Advisories: []FeasibilityAdvisory{},
	}
	if report.SpecDigest, err = resolvedplan.CanonicalSHA256(spec); err != nil {
		return FeasibilityReport{}, resolveError(ErrInvalidStackSpec, "digest StackSpec: "+err.Error(), err)
	}
	if report.InventoryDigest, err = resolvedplan.CanonicalSHA256(inventory); err != nil {
		return FeasibilityReport{}, resolveError(ErrInvalidInventory, "digest Inventory: "+err.Error(), err)
	}
	requested := requestedWorkloads(spec)
	if s.reportUndeclaredPins(&report, requested, specNodeFacts(spec)) {
		return report, nil
	}

	result, err := s.Resolve(ResolveInput{StackSpec: input.StackSpec, Inventory: input.Inventory})
	if err != nil {
		var resolveErr *ResolveError
		if errors.As(err, &resolveErr) {
			switch resolveErr.Code {
			case ErrInvalidStackSpec, ErrInvalidInventory, ErrMigrationRequired, ErrMigrationBlocked:
				return FeasibilityReport{}, err
			}
		}
		var compileErr *resolvedplan.CompileError
		if !errors.As(err, &compileErr) {
			// Only a compiler decision is a verdict. Anything else (a marshal,
			// renderer or authority fault) says nothing about the proposal.
			return FeasibilityReport{}, err
		}
		s.reportCompileFailure(&report, requested, inventory, err)
		return report, nil
	}
	setup, err := resolvedplan.SetupGraphFromPlan(result.Plan, engine.SetupDeclarationForModule)
	if err != nil {
		return FeasibilityReport{}, err
	}
	report.Setup = &setup
	s.reportResolvedPlan(&report, requested, spec, inventory, result)
	return report, nil
}

// requestedWorkload is what the spec asked for one workload, before the
// compiler narrowed or dropped anything.
// requireNativeStackSpec rejects a document that is not a native v2 StackSpec of
// a governed kit before anything is judged: a feasibility report about a
// document that is no StackSpec would be a verdict about nothing. A v1 spec
// returns the migration diagnostic Resolve owns.
func (s *Service) requireNativeStackSpec(input FeasibilityInput) error {
	document, err := stackspecmigration.Read(input.StackSpec)
	if err != nil {
		return resolveError(ErrInvalidStackSpec, err.Error(), err)
	}
	if document.Version == stackspecmigration.SourceVersionV1 {
		_, resolveErr := s.Resolve(ResolveInput{StackSpec: input.StackSpec})
		var migration *ResolveError
		if errors.As(resolveErr, &migration) && (migration.Code == ErrMigrationRequired || migration.Code == ErrMigrationBlocked) {
			return resolveErr
		}
		return resolveError(ErrMigrationRequired, "StackSpec v1 must be explicitly migrated before feasibility", nil)
	}
	if !document.Version.IsV2() || document.V2 == nil {
		return resolveError(ErrInvalidStackSpec, "the document is not a StackSpec v2", nil)
	}
	if _, exists := s.authority.definitions[document.V2.KitProfile]; !exists {
		return resolveError(ErrInvalidStackSpec, fmt.Sprintf("no governed Definition exists for %q", document.V2.KitProfile), nil)
	}
	return nil
}

type requestedWorkload struct {
	id          string
	alternative string
	nodeRefs    []string
}

func requestedWorkloads(spec map[string]any) []requestedWorkload {
	selections, _ := spec["workloads"].(map[string]any)
	result := make([]requestedWorkload, 0, len(selections))
	for id, raw := range selections {
		selection, _ := raw.(map[string]any)
		entry := requestedWorkload{id: id}
		entry.alternative, _ = selection["alternative"].(string)
		placement, _ := selection["placement"].(map[string]any)
		refs, _ := placement["nodeRefs"].([]any)
		for _, ref := range refs {
			if text, ok := ref.(string); ok && text != "" {
				entry.nodeRefs = append(entry.nodeRefs, text)
			}
		}
		entry.nodeRefs = sortedUnique(entry.nodeRefs)
		result = append(result, entry)
	}
	sort.Slice(result, func(i, j int) bool { return result[i].id < result[j].id })
	return result
}

func sortedUnique(values []string) []string {
	if len(values) == 0 {
		return []string{}
	}
	result := slices.Clone(values)
	sort.Strings(result)
	return slices.Compact(result)
}

// effect is how one reason moves a workload verdict.
type effect int

const (
	effectNone effect = iota
	effectUnknown
	effectInfeasible
)

type verdictBuilder struct {
	workload FeasibilityWorkload
	effect   effect
	seen     map[FeasibilityReason]bool
}

func (b *verdictBuilder) add(reason FeasibilityReason, moves effect) {
	if !b.seen[reason] {
		b.seen[reason] = true
		b.workload.Reasons = append(b.workload.Reasons, reason)
	}
	b.effect = max(b.effect, moves)
}

func (b *verdictBuilder) finish() FeasibilityWorkload {
	switch b.effect {
	case effectInfeasible:
		b.workload.Verdict = VerdictInfeasible
	case effectUnknown:
		b.workload.Verdict = VerdictUnknown
	default:
		b.workload.Verdict = VerdictFeasible
	}
	return b.workload
}

func newVerdictBuilder(id string, modules, requested, resolved []string) *verdictBuilder {
	return &verdictBuilder{
		workload: FeasibilityWorkload{
			Workload: id, Modules: sortedUnique(modules), RequestedNodeRefs: sortedUnique(requested),
			ResolvedNodeRefs: sortedUnique(resolved), Reasons: []FeasibilityReason{},
		},
		seen: map[FeasibilityReason]bool{},
	}
}

var (
	workloadPathPattern = regexp.MustCompile(`^spec\.workloads\.([^.\[\]]+)`)
	modulePathPattern   = regexp.MustCompile(`^spec\.modules\.([^.\[\]]+)`)
	inventoryNodePath   = regexp.MustCompile(`^inventory\.nodes\.([^.\[\]]+)`)
)

// reportCompileFailure maps a fail-fast compile error. The compiler stops at
// its first error, so only the workload that error names can be judged: an
// error under spec.workloads.<id> (or spec.modules.<module> of that workload's
// module) makes that workload infeasible; every other workload was not
// evaluated and stays unknown. An error no workload owns is reported in
// errors and makes the outcome infeasible, unless it names an inventory fact
// the inventory does not carry: a missing fact is unknown, only a fact that is
// present and contradicts the proposal is infeasible.
func (s *Service) reportCompileFailure(report *FeasibilityReport, requested []requestedWorkload, inventory map[string]any, cause error) {
	issue := FeasibilityIssue{Code: string(ErrResolveFailed), Message: diagnosticSummary(cause.Error())}
	var compileErr *resolvedplan.CompileError
	if errors.As(cause, &compileErr) {
		issue = FeasibilityIssue{Code: string(compileErr.Code), Path: compileErr.Path, Message: diagnosticSummary(compileErr.Message)}
	}
	var setup *resolvedplan.SetupConflictError
	conflicts := map[string][]resolvedplan.SetupConflict{}
	if errors.As(cause, &setup) {
		report.Setup = &setup.Graph
		for _, conflict := range setup.Graph.Conflicts {
			conflicts[conflict.WorkloadRef] = append(conflicts[conflict.WorkloadRef], conflict)
		}
	}
	owner := ""
	if match := workloadPathPattern.FindStringSubmatch(issue.Path); match != nil {
		owner = match[1]
	} else if match := modulePathPattern.FindStringSubmatch(issue.Path); match != nil {
		for _, workload := range requested {
			if slices.Contains(s.catalogModules(workload), match[1]) {
				owner = workload.id
			}
		}
	}
	nodeRef := ""
	if match := inventoryNodePath.FindStringSubmatch(issue.Path); match != nil {
		nodeRef = match[1]
	}
	attributed := false
	for _, workload := range requested {
		builder := newVerdictBuilder(workload.id, s.catalogModules(workload), workload.nodeRefs, nil)
		if found := conflicts[workload.id]; len(found) > 0 {
			attributed = true
			for _, conflict := range found {
				builder.add(FeasibilityReason{Code: conflict.Code, Message: conflict.Message}, effectInfeasible)
			}
		} else if workload.id == owner {
			attributed = true
			builder.add(FeasibilityReason{Code: issue.Code, Message: issue.Message, NodeRef: nodeRef}, effectInfeasible)
		} else {
			builder.add(FeasibilityReason{
				Code:    ReasonNotEvaluated,
				Message: fmt.Sprintf("compilation stopped at %s (%s) before this workload was evaluated", firstNonEmpty(issue.Path, "the StackSpec"), issue.Code),
			}, effectUnknown)
		}
		report.Workloads = append(report.Workloads, builder.finish())
	}
	unowned := ownedError
	if !attributed {
		report.Errors = append(report.Errors, issue)
		unowned = blockingError
		if nodeRef != "" && inventoryFactAbsent(inventory, issue.Path) {
			unowned = missingEvidenceError
		}
	}
	report.Outcome = feasibilityOutcome(report.Workloads, unowned)
}

// inventoryFactAbsent reports whether the inventory path a compile error names
// is missing from the Inventory document (the node, the fact or a value of it).
func inventoryFactAbsent(inventory map[string]any, path string) bool {
	var current any = inventory
	for _, segment := range strings.Split(strings.TrimPrefix(path, "inventory."), ".") {
		if index := strings.IndexByte(segment, '['); index >= 0 {
			segment = segment[:index]
		}
		object, ok := current.(map[string]any)
		if !ok {
			return false
		}
		value, exists := object[segment]
		if !exists || value == nil {
			return true
		}
		current = value
	}
	return false
}

// diagnosticSummary keeps the first line of a multi-line compiler diagnostic:
// CUE reports carry one line per source position, with host-local overlay
// paths a caller cannot act on.
func diagnosticSummary(message string) string {
	first, rest, multiline := strings.Cut(strings.TrimSpace(message), "\n")
	first = strings.TrimSpace(first)
	truncated := multiline && strings.TrimSpace(rest) != ""
	if len(first) > 480 {
		first, truncated = first[:480], true
	}
	if truncated {
		return first + " (diagnostic truncated)"
	}
	return first
}

// reportUndeclaredPins reports workloads that pin a node the StackSpec does
// not declare or has disabled. The governed CUE binding rejects such a spec
// before the compiler places anything, with a diagnostic no caller can map to
// the pin, so the pin is judged here. It returns true when it produced the
// report: the other workloads were then not evaluated.
func (s *Service) reportUndeclaredPins(report *FeasibilityReport, requested []requestedWorkload, specNodes map[string]specNodeFact) bool {
	type finding struct{ reasons []FeasibilityReason }
	findings := map[string]*finding{}
	var first string
	for _, workload := range requested {
		for _, nodeRef := range workload.nodeRefs {
			fact, declared := specNodes[nodeRef]
			if declared && fact.enabled {
				continue
			}
			if findings[workload.id] == nil {
				findings[workload.id] = &finding{}
				if first == "" {
					first = fmt.Sprintf("workload %q pins node %q", workload.id, nodeRef)
				}
			}
			findings[workload.id].reasons = append(findings[workload.id].reasons, droppedNodeReason(workload.id, nodeRef, nil, specNodes))
		}
	}
	if len(findings) == 0 {
		return false
	}
	for _, workload := range requested {
		builder := newVerdictBuilder(workload.id, s.catalogModules(workload), workload.nodeRefs, nil)
		if found := findings[workload.id]; found != nil {
			for _, reason := range found.reasons {
				builder.add(reason, effectInfeasible)
			}
		} else {
			builder.add(FeasibilityReason{
				Code:    ReasonNotEvaluated,
				Message: first + ", which the StackSpec does not declare or has disabled; resolution was not attempted",
			}, effectUnknown)
		}
		report.Workloads = append(report.Workloads, builder.finish())
	}
	report.Outcome = feasibilityOutcome(report.Workloads, ownedError)
	return true
}

func firstNonEmpty(values ...string) string {
	for _, value := range values {
		if value != "" {
			return value
		}
	}
	return ""
}

// catalogModules names the module a requested workload alternative resolves
// to in the governed catalog. It is only used when no plan exists.
func (s *Service) catalogModules(workload requestedWorkload) []string {
	for _, contract := range s.authority.catalog.Workloads {
		metadata, _ := contract["metadata"].(map[string]any)
		if id, _ := metadata["id"].(string); id != workload.id {
			continue
		}
		alternatives, _ := contract["alternatives"].([]any)
		for _, raw := range alternatives {
			alternative, _ := raw.(map[string]any)
			if id, _ := alternative["id"].(string); id == workload.alternative {
				if moduleRef, _ := alternative["moduleRef"].(string); moduleRef != "" {
					return []string{moduleRef}
				}
			}
		}
	}
	return []string{}
}

// unownedError classifies the compile error no workload owns.
type unownedError int

const (
	ownedError unownedError = iota
	blockingError
	missingEvidenceError
)

func feasibilityOutcome(workloads []FeasibilityWorkload, unowned unownedError) string {
	outcome := VerdictFeasible
	if unowned == blockingError {
		return VerdictInfeasible
	}
	if unowned == missingEvidenceError {
		outcome = VerdictUnknown
	}
	for _, workload := range workloads {
		switch workload.Verdict {
		case VerdictInfeasible:
			return VerdictInfeasible
		case VerdictUnknown:
			outcome = VerdictUnknown
		}
	}
	return outcome
}
