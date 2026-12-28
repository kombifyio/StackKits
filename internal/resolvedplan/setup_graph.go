package resolvedplan

import (
	"fmt"
	"slices"
	"sort"
	"strings"
)

// Setup dependency graph (ADR-0055 §3). The compiler resolves every selected
// workload's setup depth, checks it against the functional minimum and the
// prerequisites its released module declares, and refuses a plan that could
// not work. The graph carries what a preview needs: the setup steps each
// workload runs and, for every conflict, the edits that would clear it.

// VaultOwnerInviteActionRef is the documented exception to the level gate:
// Vaultwarden keeps sign-ups closed, so only the owner's invitation opens its
// own first-run page. It runs at every level.
const VaultOwnerInviteActionRef = "vault-owner-invite"

// ErrSetupConflict marks a selection whose setup depths cannot work together.
const ErrSetupConflict ErrorCode = "setup_conflict"

const (
	bootstrapLevelIdentity       = "identity"
	bootstrapLevelTailored       = "tailored"
	bootstrapSourceGroupOverride = "group_override"
)

// Setup conflict codes.
const (
	SetupConflictBelowMinimum            = "setup_level_below_minimum"
	SetupConflictPrerequisiteLevel       = "setup_prerequisite_level"
	SetupConflictPrerequisiteMissing     = "setup_prerequisite_missing"
	SetupConflictPrerequisiteAlternative = "setup_prerequisite_alternative"
	SetupConflictActionMissing           = "setup_action_missing"
	SetupConflictCycle                   = "setup_dependency_cycle"
)

// Setup resolution kinds. The owner chooses one; the compiler applies none.
const (
	SetupResolutionRaiseLevel    = "raise_setup_level"
	SetupResolutionDropWorkloads = "drop_optional_workloads"
)

// Personalization states of one workload in the graph. "unavailable" means the
// level asks for personalization and the released module has none: no step runs
// and no surface may report one.
const (
	SetupPersonalizationNotRequested = "not-requested"
	SetupPersonalizationPlanned      = "planned"
	SetupPersonalizationUnavailable  = "unavailable"
)

// SetupDeclaration is what one released module declares about its setup. The
// owning declaration is #AppModuleV3; the service projects it.
type SetupDeclaration struct {
	AlternativeRef      string
	ActionRefs          []string
	MinFunctionalLevel  string
	PersonalizationRefs []string
	Requires            []SetupRequirement
}

// SetupRequirement is one workload the module needs, at a minimum depth.
type SetupRequirement struct {
	WorkloadRef        string `json:"workloadRef"`
	AlternativeRef     string `json:"alternativeRef,omitempty"`
	MinFunctionalLevel string `json:"minFunctionalLevel"`
}

// SetupDeclarationLookup returns the declaration of one released module. A
// module without a declaration returns the zero value.
type SetupDeclarationLookup func(moduleRef string) (SetupDeclaration, error)

// SetupGraph is the resolved setup of one plan. Order lists every workload
// after its prerequisites.
type SetupGraph struct {
	Workloads []SetupWorkload `json:"workloads"`
	Order     []string        `json:"order"`
	Conflicts []SetupConflict `json:"conflicts"`
}

// SetupWorkload is one workload's resolved depth and the steps it runs there.
// ActionRefs are the released module's setup actions the level admits;
// SkippedActionRefs are those it does not run.
type SetupWorkload struct {
	WorkloadRef          string             `json:"workloadRef"`
	AlternativeRef       string             `json:"alternativeRef"`
	ModuleRef            string             `json:"moduleRef"`
	BootstrapLevel       string             `json:"bootstrapLevel"`
	BootstrapLevelSource string             `json:"bootstrapLevelSource"`
	MinFunctionalLevel   string             `json:"minFunctionalLevel"`
	ActionRefs           []string           `json:"actionRefs"`
	SkippedActionRefs    []string           `json:"skippedActionRefs"`
	Personalization      string             `json:"personalization"`
	PersonalizationRefs  []string           `json:"personalizationRefs"`
	Requires             []SetupRequirement `json:"requires"`
}

// SetupConflict names one reason the selection cannot work. WorkloadRef is the
// workload that cannot work, TargetRef the workload whose depth, alternative
// or absence causes it.
type SetupConflict struct {
	Code          string            `json:"code"`
	WorkloadRef   string            `json:"workloadRef"`
	TargetRef     string            `json:"targetRef"`
	CurrentLevel  string            `json:"currentLevel,omitempty"`
	RequiredLevel string            `json:"requiredLevel,omitempty"`
	Message       string            `json:"message"`
	Resolutions   []SetupResolution `json:"resolutions"`
}

// SetupResolution is one complete edit that clears every conflict of the
// workload without creating another one. Set holds the bootstrapLevel values
// to write into the StackSpec, Effects everything that changes with them.
type SetupResolution struct {
	Kind            string           `json:"kind"`
	Set             []SetupLevelEdit `json:"set,omitempty"`
	RemoveWorkloads []string         `json:"removeWorkloads,omitempty"`
	// RemoveModules are the modules of those workloads: a spec.modules entry of
	// a workload that is no longer selected is refused.
	RemoveModules []string `json:"removeModules,omitempty"`
	// RemoveRoutes are the spec.routes entries that deliver those modules.
	RemoveRoutes []string           `json:"removeRoutes,omitempty"`
	Effects      []SetupLevelEffect `json:"effects,omitempty"`
}

// SetupLevelEdit is one explicit per-workload level for the StackSpec.
type SetupLevelEdit struct {
	WorkloadRef    string `json:"workloadRef"`
	BootstrapLevel string `json:"bootstrapLevel"`
}

// SetupLevelEffect is one workload whose depth an edit changes, with the steps
// that would run in addition.
type SetupLevelEffect struct {
	WorkloadRef         string   `json:"workloadRef"`
	From                string   `json:"from"`
	To                  string   `json:"to"`
	ActionRefs          []string `json:"actionRefs"`
	PersonalizationRefs []string `json:"personalizationRefs"`
}

// SetupConflictError carries the graph of a refused selection.
type SetupConflictError struct{ Graph SetupGraph }

func (e *SetupConflictError) Error() string {
	messages := make([]string, 0, len(e.Graph.Conflicts))
	for _, conflict := range e.Graph.Conflicts {
		messages = append(messages, conflict.Message)
	}
	return strings.Join(messages, "; ")
}

// SetupActionRuns reports whether automatic setup runs the action at the level.
func SetupActionRuns(level, action string) bool {
	return bootstrapLevelRank(level) >= bootstrapLevelRank(bootstrapLevelIdentity) || action == VaultOwnerInviteActionRef
}

func bootstrapLevelRank(level string) int {
	switch level {
	case bootstrapLevelTailored:
		return 2
	case bootstrapLevelIdentity:
		return 1
	default:
		return 0
	}
}

// setupSelection is one selected workload before its depth is judged.
type setupSelection struct {
	alternative string
	module      string
	// group is the workload whose explicit level this one inherits: the primary
	// workload of its use case.
	group       string
	override    string
	level       string
	source      string
	actions     []string
	declaration SetupDeclaration
	required    bool
}

// resolveSetupGraph binds every workload's setup depth and refuses a selection
// whose depths cannot work together.
func (c *Compiler) resolveSetupGraph(profile *profileView, spec *specView, resolved *resolution) error {
	install, err := resolveInstallBootstrapLevel(spec.install)
	if err != nil {
		return err
	}
	selections := make(map[string]*setupSelection, len(resolved.workloads))
	for id, workload := range resolved.workloads {
		path := "catalog.workloads." + id
		selection := &setupSelection{
			alternative: workload.alternativeID, module: workload.moduleID, override: workload.bootstrapLevel,
			required: contains(profile.requiredWorkloads, id),
		}
		if group, exists, err := optionalStringField(workload.contract, path, "useCaseRef"); err != nil {
			return err
		} else if exists && group != id {
			selection.group = group
		}
		setup, exists, err := optionalObjectField(workload.alternative, path+".alternative", "setup")
		if err != nil {
			return err
		}
		if exists {
			if selection.actions, err = stringListField(setup, path+".alternative.setup", "actionRefs", false); err != nil {
				return err
			}
		}
		if selection.declaration, err = c.setupDeclaration(workload.moduleID); err != nil {
			return err
		}
		selections[id] = selection
	}
	applySetupLevels(install, selections)
	graph := evaluateSetupGraph(selections)
	if len(graph.Conflicts) > 0 {
		for index := range graph.Conflicts {
			resolutions := setupResolutions(install, selections, graph, graph.Conflicts[index].WorkloadRef)
			for position := range resolutions {
				resolutions[position].RemoveRoutes = moduleRoutes(spec.routes, resolutions[position].RemoveModules)
			}
			graph.Conflicts[index].Resolutions = resolutions
		}
		cause := &SetupConflictError{Graph: graph}
		return &CompileError{
			Code: ErrSetupConflict, Path: "spec.workloads." + graph.Conflicts[0].WorkloadRef + ".bootstrapLevel",
			Message: cause.Error(), cause: cause,
		}
	}
	for id, workload := range resolved.workloads {
		workload.setupLevel, workload.setupLevelSource = selections[id].level, selections[id].source
	}
	return nil
}

func (c *Compiler) setupDeclaration(moduleRef string) (SetupDeclaration, error) {
	return lookupSetupDeclaration(c.options.SetupDeclaration, moduleRef)
}

func lookupSetupDeclaration(lookup SetupDeclarationLookup, moduleRef string) (SetupDeclaration, error) {
	declaration := SetupDeclaration{}
	if lookup != nil && moduleRef != "" {
		var err error
		if declaration, err = lookup(moduleRef); err != nil {
			return SetupDeclaration{}, &CompileError{Code: ErrInvalidInput, Path: "catalog.modules." + moduleRef + ".setup", Message: err.Error(), cause: err}
		}
	}
	if declaration.MinFunctionalLevel == "" {
		declaration.MinFunctionalLevel = bootstrapLevelClean
	}
	return declaration, nil
}

// SetupGraphFromPlan reads the graph of an already resolved plan: the depths
// are the plan's own, so preview and execution cannot disagree with it.
func SetupGraphFromPlan(plan map[string]any, lookup SetupDeclarationLookup) (SetupGraph, error) {
	selections := map[string]*setupSelection{}
	workloads, _ := plan["workloads"].([]any)
	for _, raw := range workloads {
		workload, _ := raw.(map[string]any)
		id, _ := workload["id"].(string)
		if id == "" {
			continue
		}
		alternative, _ := workload["alternative"].(map[string]any)
		selection := &setupSelection{}
		selection.level, _ = workload["bootstrapLevel"].(string)
		selection.source, _ = workload["bootstrapLevelSource"].(string)
		selection.alternative, _ = alternative["id"].(string)
		selection.module, _ = alternative["moduleRef"].(string)
		setup, _ := alternative["setup"].(map[string]any)
		actions, _ := setup["actionRefs"].([]any)
		for _, action := range actions {
			if ref, ok := action.(string); ok {
				selection.actions = append(selection.actions, ref)
			}
		}
		var err error
		if selection.declaration, err = lookupSetupDeclaration(lookup, selection.module); err != nil {
			return SetupGraph{}, err
		}
		selections[id] = selection
	}
	return evaluateSetupGraph(selections), nil
}

// applySetupLevels resolves every depth: bare clamp, the workload's explicit
// level, the explicit level of its use case's primary workload, then the
// stack-wide level.
func applySetupLevels(install resolvedInstallBootstrap, selections map[string]*setupSelection) {
	for _, selection := range selections {
		group := ""
		if primary, selected := selections[selection.group]; selected {
			group = primary.override
		}
		selection.level, selection.source = install.workloadBootstrapLevel(selection.override, group)
	}
}

// reachedLevel is the depth the selection's setup really reaches: a workload
// whose every action runs at clean as well has its identity setup there.
func (selection *setupSelection) reachedLevel() string {
	if bootstrapLevelRank(selection.level) > 0 || len(selection.actions) == 0 {
		return selection.level
	}
	for _, action := range selection.actions {
		if !SetupActionRuns(selection.level, action) {
			return selection.level
		}
	}
	return bootstrapLevelIdentity
}

func evaluateSetupGraph(selections map[string]*setupSelection) SetupGraph {
	graph := SetupGraph{Workloads: []SetupWorkload{}, Order: []string{}, Conflicts: []SetupConflict{}}
	ids := sortedStringMapKeys(selections)
	for _, id := range ids {
		graph.Workloads = append(graph.Workloads, selections[id].node(id))
		graph.Conflicts = append(graph.Conflicts, setupConflicts(id, selections)...)
	}
	order, cycle := setupOrder(ids, selections)
	graph.Order = order
	if len(cycle) > 0 {
		graph.Conflicts = append(graph.Conflicts, SetupConflict{
			Code: SetupConflictCycle, WorkloadRef: cycle[0], TargetRef: cycle[len(cycle)-1], Resolutions: []SetupResolution{},
			Message: fmt.Sprintf("the setups of %s wait for each other", strings.Join(cycle, ", ")),
		})
	}
	return graph
}

func (selection *setupSelection) node(id string) SetupWorkload {
	node := SetupWorkload{
		WorkloadRef: id, AlternativeRef: selection.alternative, ModuleRef: selection.module,
		BootstrapLevel: selection.level, BootstrapLevelSource: selection.source,
		MinFunctionalLevel: selection.declaration.MinFunctionalLevel,
		ActionRefs:         []string{}, SkippedActionRefs: []string{}, PersonalizationRefs: []string{},
		Requires: append([]SetupRequirement{}, selection.declaration.Requires...), Personalization: SetupPersonalizationNotRequested,
	}
	for _, action := range selection.actions {
		if SetupActionRuns(selection.level, action) {
			node.ActionRefs = append(node.ActionRefs, action)
		} else {
			node.SkippedActionRefs = append(node.SkippedActionRefs, action)
		}
	}
	if selection.level == bootstrapLevelTailored {
		node.Personalization = SetupPersonalizationUnavailable
		if len(selection.declaration.PersonalizationRefs) > 0 {
			node.Personalization = SetupPersonalizationPlanned
			node.PersonalizationRefs = append(node.PersonalizationRefs, selection.declaration.PersonalizationRefs...)
		}
	}
	return node
}

// setupConflicts lists prerequisites before the workload's own minimum, so an
// edit raises the prerequisite first and the workload may simply inherit it.
func setupConflicts(id string, selections map[string]*setupSelection) []SetupConflict {
	selection := selections[id]
	var conflicts []SetupConflict
	add := func(code, target, current, required, message string) {
		conflicts = append(conflicts, SetupConflict{
			Code: code, WorkloadRef: id, TargetRef: target, CurrentLevel: current, RequiredLevel: required,
			Message: message, Resolutions: []SetupResolution{},
		})
	}
	if declaration := selection.declaration; declaration.AlternativeRef != "" && !slices.Equal(declaration.ActionRefs, selection.actions) {
		add(SetupConflictActionMissing, id, selection.level, declaration.MinFunctionalLevel,
			fmt.Sprintf("%s setup actions do not match released module %q", id, selection.module))
	}
	judge := func(target string, candidate *setupSelection, minimum, code, message string) {
		switch {
		case bootstrapLevelRank(minimum) == 0:
		case minimum == bootstrapLevelTailored && len(candidate.declaration.PersonalizationRefs) == 0:
			add(SetupConflictActionMissing, target, candidate.level, minimum,
				fmt.Sprintf("%s needs personalization of %s, which is unavailable", id, target))
		case minimum == bootstrapLevelIdentity && len(candidate.actions) == 0:
			add(SetupConflictActionMissing, target, candidate.level, minimum,
				fmt.Sprintf("%s needs %s set up to level %s, but its selected application %q has no setup action", id, target, minimum, candidate.alternative))
		case bootstrapLevelRank(candidate.reachedLevel()) < bootstrapLevelRank(minimum):
			add(code, target, candidate.level, minimum, message)
		}
	}
	for _, requirement := range selection.declaration.Requires {
		target, selected := selections[requirement.WorkloadRef]
		if !selected {
			add(SetupConflictPrerequisiteMissing, requirement.WorkloadRef, "", requirement.MinFunctionalLevel,
				fmt.Sprintf("%s needs %s, which is not selected", id, requirement.WorkloadRef))
			continue
		}
		// A variant such as Immich Lite declares its canonical alternative
		// in the released module. Sharing a network does not imply compatibility.
		if requirement.AlternativeRef != "" && requirement.AlternativeRef != target.alternative &&
			requirement.AlternativeRef != target.declaration.AlternativeRef {
			add(SetupConflictPrerequisiteAlternative, requirement.WorkloadRef, "", "",
				fmt.Sprintf("%s works with %s=%s, but %q is selected", id, requirement.WorkloadRef, requirement.AlternativeRef, target.alternative))
			continue
		}
		// Tier 2b follows all owner actions. It cannot satisfy a prerequisite
		// for an earlier action until the executor can attest that step.
		if requirement.MinFunctionalLevel == bootstrapLevelTailored {
			add(SetupConflictActionMissing, requirement.WorkloadRef, target.level, requirement.MinFunctionalLevel,
				fmt.Sprintf("%s requires personalization of %s before owner setup, which this release cannot schedule", id, requirement.WorkloadRef))
			continue
		}
		judge(requirement.WorkloadRef, target, requirement.MinFunctionalLevel, SetupConflictPrerequisiteLevel,
			fmt.Sprintf("%s needs %s at setup level %s or higher; it is %s", id, requirement.WorkloadRef, requirement.MinFunctionalLevel, target.level))
	}
	judge(id, selection, selection.declaration.MinFunctionalLevel, SetupConflictBelowMinimum,
		fmt.Sprintf("%s works from setup level %s; it is %s", id, selection.declaration.MinFunctionalLevel, selection.level))
	return conflicts
}

// setupOrder lists prerequisites before the workloads that need them and
// returns the workloads of a cycle, which has no order.
func setupOrder(ids []string, selections map[string]*setupSelection) ([]string, []string) {
	order := make([]string, 0, len(ids))
	placed := map[string]bool{}
	for len(order) < len(ids) {
		progressed := false
		for _, id := range ids {
			if placed[id] {
				continue
			}
			ready := true
			for _, requirement := range selections[id].declaration.Requires {
				if _, selected := selections[requirement.WorkloadRef]; selected && !placed[requirement.WorkloadRef] {
					ready = false
				}
			}
			if ready {
				order, progressed = append(order, id), true
				placed[id] = true
			}
		}
		if !progressed {
			var cycle []string
			for _, id := range ids {
				if !placed[id] {
					cycle = append(cycle, id)
				}
			}
			return append(order, cycle...), cycle
		}
	}
	return order, nil
}

// setupResolutions computes the edits that make workload work. Each edit is
// applied to a copy and the whole graph is judged again; an edit that leaves
// the workload in conflict or causes a new conflict is not offered. bare never
// raises a level.
func setupResolutions(install resolvedInstallBootstrap, selections map[string]*setupSelection, before SetupGraph, workload string) []SetupResolution {
	resolutions := []SetupResolution{}
	if install.mode != bootstrapInstallModeBare {
		if raise, ok := raiseResolution(install, selections, before, workload); ok {
			resolutions = append(resolutions, raise)
		}
	}
	if removed, ok := removableWorkloads(selections, workload); ok {
		remaining := cloneSetupSelections(selections)
		modules := []string{}
		for _, id := range removed {
			if module := selections[id].module; module != "" {
				modules = append(modules, module)
			}
			delete(remaining, id)
		}
		sort.Strings(modules)
		applySetupLevels(install, remaining)
		if noNewSetupConflict(before, evaluateSetupGraph(remaining), workload) {
			resolutions = append(resolutions, SetupResolution{Kind: SetupResolutionDropWorkloads, RemoveWorkloads: removed, RemoveModules: modules})
		}
	}
	return resolutions
}

// moduleRoutes names the spec routes that deliver one of the modules.
func moduleRoutes(routes map[string]any, modules []string) []string {
	var refs []string
	for _, id := range sortedStringMapKeys(routes) {
		route, _ := routes[id].(map[string]any)
		if module, _ := route["moduleRef"].(string); module != "" && slices.Contains(modules, module) {
			refs = append(refs, id)
		}
	}
	return refs
}

func raiseResolution(install resolvedInstallBootstrap, selections map[string]*setupSelection, before SetupGraph, workload string) (SetupResolution, bool) {
	edited := cloneSetupSelections(selections)
	scope := setupPrerequisites(selections, workload)
	edits := map[string]string{}
	// Every round raises one workload; none is raised more than twice.
	for range 2*len(scope) + 1 {
		graph := evaluateSetupGraph(edited)
		var next *SetupConflict
		for index := range graph.Conflicts {
			if conflict := &graph.Conflicts[index]; slices.Contains(scope, conflict.WorkloadRef) {
				next = conflict
				break
			}
		}
		if next == nil {
			if !noNewSetupConflict(before, graph, workload) {
				return SetupResolution{}, false
			}
			resolution := SetupResolution{Kind: SetupResolutionRaiseLevel, Effects: setupEffects(before, graph)}
			for _, id := range sortedStringMapKeys(edits) {
				resolution.Set = append(resolution.Set, SetupLevelEdit{WorkloadRef: id, BootstrapLevel: edits[id]})
			}
			return resolution, len(edits) > 0
		}
		if next.Code != SetupConflictPrerequisiteLevel && next.Code != SetupConflictBelowMinimum {
			return SetupResolution{}, false
		}
		edits[next.TargetRef] = next.RequiredLevel
		edited[next.TargetRef].override = next.RequiredLevel
		applySetupLevels(install, edited)
	}
	return SetupResolution{}, false
}

func setupEffects(before, after SetupGraph) []SetupLevelEffect {
	previous := make(map[string]SetupWorkload, len(before.Workloads))
	for _, node := range before.Workloads {
		previous[node.WorkloadRef] = node
	}
	var effects []SetupLevelEffect
	for _, node := range after.Workloads {
		old := previous[node.WorkloadRef]
		if old.BootstrapLevel == node.BootstrapLevel {
			continue
		}
		effects = append(effects, SetupLevelEffect{
			WorkloadRef: node.WorkloadRef, From: old.BootstrapLevel, To: node.BootstrapLevel,
			ActionRefs:          differenceStrings(node.ActionRefs, old.ActionRefs),
			PersonalizationRefs: differenceStrings(node.PersonalizationRefs, old.PersonalizationRefs),
		})
	}
	return effects
}

func differenceStrings(values, known []string) []string {
	result := []string{}
	for _, value := range values {
		if !slices.Contains(known, value) {
			result = append(result, value)
		}
	}
	return result
}

func noNewSetupConflict(before, after SetupGraph, workload string) bool {
	known := map[string]bool{}
	for _, conflict := range before.Conflicts {
		known[conflict.Code+"\x00"+conflict.WorkloadRef+"\x00"+conflict.TargetRef] = true
	}
	for _, conflict := range after.Conflicts {
		if conflict.WorkloadRef == workload || !known[conflict.Code+"\x00"+conflict.WorkloadRef+"\x00"+conflict.TargetRef] {
			return false
		}
	}
	return true
}

// setupPrerequisites is the workload with everything it needs, transitively.
func setupPrerequisites(selections map[string]*setupSelection, workload string) []string {
	scope := []string{workload}
	for index := 0; index < len(scope); index++ {
		for _, requirement := range selections[scope[index]].declaration.Requires {
			if _, selected := selections[requirement.WorkloadRef]; selected && !slices.Contains(scope, requirement.WorkloadRef) {
				scope = append(scope, requirement.WorkloadRef)
			}
		}
	}
	return scope
}

// removableWorkloads is the workload with everything that needs it. A set that
// contains a workload the kit requires cannot be dropped.
func removableWorkloads(selections map[string]*setupSelection, workload string) ([]string, bool) {
	removed := []string{workload}
	for index := 0; index < len(removed); index++ {
		if selections[removed[index]].required {
			return nil, false
		}
		for _, id := range sortedStringMapKeys(selections) {
			for _, requirement := range selections[id].declaration.Requires {
				if requirement.WorkloadRef == removed[index] && !slices.Contains(removed, id) {
					removed = append(removed, id)
				}
			}
		}
	}
	sort.Strings(removed)
	return removed, true
}

func cloneSetupSelections(selections map[string]*setupSelection) map[string]*setupSelection {
	cloned := make(map[string]*setupSelection, len(selections))
	for id, selection := range selections {
		entry := *selection
		cloned[id] = &entry
	}
	return cloned
}
