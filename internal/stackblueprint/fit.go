package stackblueprint

import (
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/kombifyio/stackkits/internal/architecturev2"
	"github.com/kombifyio/stackkits/internal/capacityfit"
	"github.com/kombifyio/stackkits/internal/resolvedplan"
	"github.com/kombifyio/stackkits/internal/usecasecatalog"
)

// Support says what this release's evidence proves. Preview.Status says whether
// the import can go ahead. An untested configuration can be ready and stays
// unverified. Who published a blueprint is another question, which nothing here
// answers.
const (
	SupportSupported    = "supported"
	SupportCompatible   = "compatible-by-composition"
	SupportUnverified   = "unverified"
	SupportIncompatible = "incompatible"
)

// Fit is the technical fit of the whole candidate.
type Fit struct {
	Support         string         `json:"support"`
	Release         string         `json:"release"`
	EvidenceRelease string         `json:"evidenceRelease"`
	Configuration   *Configuration `json:"configuration,omitempty"`
	ReceiptSHA256   string         `json:"receiptSha256,omitempty"`
	Platforms       []PlatformFit  `json:"platforms"`
	Load            []NodeLoad     `json:"load"`
}

// PlatformFit compares one node with the platforms the release was tested on.
type PlatformFit struct {
	NodeRef       string   `json:"nodeRef"`
	Zone          string   `json:"zone"`
	Architecture  string   `json:"architecture,omitempty"`
	System        string   `json:"system,omitempty"`
	TestedSystems []string `json:"testedSystems"`
	TestedRelease string   `json:"testedRelease"`
	Proven        bool     `json:"proven"`
	Gaps          []Gap    `json:"gaps"`
}

// NodeLoad sets the measured peaks of everything on a node against what the
// node was measured to have. While Unmeasured is not empty, the peak is a lower
// bound and the headroom an upper one.
type NodeLoad struct {
	NodeRef     string              `json:"nodeRef"`
	Usage       *capacityfit.Vector `json:"observedUsage,omitempty"`
	Observed    capacityfit.Vector  `json:"observed"`
	Reservation capacityfit.Vector  `json:"reservation"`
	Recommended capacityfit.Vector  `json:"recommended"`
	Phases      []PhaseLoad         `json:"phases"`
	// PeakRAMGB and PeakCPUCores assume every module peaks at the same time.
	PeakRAMGB         float64  `json:"peakRamGB"`
	PeakCPUCores      float64  `json:"peakCpuCores"`
	Historical        []string `json:"historical"`
	HeadroomStorageGB *float64 `json:"headroomStorageGB,omitempty"`
	HeadroomRAMGB     *float64 `json:"headroomRamGB,omitempty"`
	HeadroomCPUCores  *float64 `json:"headroomCpuCores,omitempty"`
	Unmeasured        []string `json:"unmeasured"`
	Gaps              []Gap    `json:"gaps"`
}

type PhaseLoad struct {
	Phase    string   `json:"phase"`
	RAMGB    float64  `json:"ramGB"`
	CPUCores float64  `json:"cpuCores"`
	Modules  []string `json:"modules"`
}

// ChoiceFit is the evidence for one application as this home would run it.
type ChoiceFit struct {
	Support      string        `json:"support"`
	Architecture string        `json:"architecture,omitempty"`
	SetupLevel   string        `json:"setupLevel,omitempty"`
	Modules      []ModuleFit   `json:"modules"`
	Evidence     []Evidence    `json:"evidence"`
	Interactions []Interaction `json:"interactions"`
	Gaps         []Gap         `json:"gaps"`
}

type ModuleFit struct {
	ID                 string      `json:"id"`
	Version            string      `json:"version"`
	ComputeProfile     string      `json:"computeProfile,omitempty"`
	AcceleratorProfile string      `json:"acceleratorProfile,omitempty"`
	Peaks              []PhasePeak `json:"peaks"`
}

// Evidence is one released result that applies to the choice. Unrecorded names
// what the result does not state and therefore does not prove.
type Evidence struct {
	Source     string   `json:"source"`
	Release    string   `json:"release"`
	Current    bool     `json:"current"`
	Phases     []string `json:"phases"`
	Unrecorded []string `json:"unrecorded"`
}

// Interaction is one other application this choice needs or shares a node with.
type Interaction struct {
	Workload string `json:"workload"`
	Kind     string `json:"kind"` // requires, required-by or shares-node
	Proven   bool   `json:"proven"`
}

// Gap is one thing the release has not proven here. Accepting it records that
// the household knows. It never becomes evidence.
type Gap struct {
	ID         string   `json:"id"`
	Code       string   `json:"code"`
	Message    string   `json:"message"`
	Acceptance string   `json:"acceptance"` // not-allowed, allowed or accepted
	Repairs    []Repair `json:"repairs"`
}

// acceptableGaps is the release policy on evidence a household may do without,
// and only for an optional application this import adds. Both leave the hard
// capacity floors of the compiler in force. Custody, identity, exposure, backup,
// restore and platform gaps are never listed.
var acceptableGaps = []string{"phase_peak_unmeasured", "phase_peak_other_release"}

func (c *compilation) assessFit() {
	if c.plan == nil && len(c.inventory) > 0 {
		// A candidate that does not fit still shows by how much.
		if result, err := c.service.Resolve(architecturev2.ResolveInput{StackSpec: c.preview.Candidate, Inventory: c.inventory}); err == nil {
			c.plan = result.Plan
		}
	}
	release := releaseTag(c.release)
	fit := &Fit{Support: SupportUnverified, Release: release, EvidenceRelease: c.evidence.matrix.StackKitsVersion, Platforms: []PlatformFit{}, Load: []NodeLoad{}}
	c.preview.Fit = fit
	facts, err := inventoryNodes(c.input.Inventory)
	if err != nil {
		facts = nil // resolve reports an unreadable Inventory.
	}
	var configuration Configuration
	if c.plan != nil {
		configuration = c.configuration(release, facts)
		fit.Configuration = &configuration
	}
	for _, id := range slices.Sorted(maps.Keys(c.nodes)) {
		fit.Platforms = append(fit.Platforms, c.platform(id, object(facts[id]), configuration))
	}
	fit.Load = append(fit.Load, c.load(facts)...)

	proven := c.plan != nil && known(configuration) && len(fit.Load) == len(fit.Platforms) && !slices.ContainsFunc(fit.Platforms, func(platform PlatformFit) bool { return !platform.Proven }) &&
		!slices.ContainsFunc(fit.Load, func(load NodeLoad) bool { return len(load.Gaps) > 0 })
	exact := slices.IndexFunc(c.evidence.receipts, func(receipt ConfigurationReceipt) bool { return receipt.Covers(configuration) })
	if slices.ContainsFunc(c.preview.Choices, func(choice Choice) bool {
		_, resolved := configuration.Workloads[choice.Workload]
		return choice.retained() && !resolved
	}) {
		// The plan leaves an undecided choice out. Evidence for the rest says
		// nothing about the home that was asked for.
		proven, exact = false, -1
	}
	interactions := c.configurationInteractions(configuration)
	for index := range c.preview.Choices {
		choice := &c.preview.Choices[index]
		if choice.retained() {
			choice.Fit = c.choiceFit(choice, facts, configuration, interactions[choice.Workload])
		}
	}
	c.checkGapConsents()
	issues := slices.Clone(c.preview.Issues)
	complete := proven && len(c.preview.Choices) > 0
	for _, choice := range c.preview.Choices {
		issues = append(issues, choice.Issues...)
		if choice.Fit == nil {
			continue
		}
		covered := proven && len(choice.Fit.Gaps) == 0
		choice.Fit.Support = support(slices.Concat(c.preview.Issues, choice.Issues), exact >= 0 && covered, covered)
		complete = complete && covered
	}
	// Include the apps already sharing a server and dependencies whose
	// endpoints are on different servers, even when both were resident.
	composed := complete
	for id := range configuration.Workloads {
		composed = composed && c.proven(configuration, id)
		for _, interaction := range interactions[id] {
			composed = composed && c.proven(configuration, id, interaction.Workload)
		}
	}
	fit.Support = support(issues, exact >= 0 && complete, composed)
	if exact >= 0 {
		fit.ReceiptSHA256 = c.evidence.receipts[exact].ReceiptSHA256
	}
}

// support ranks what is known: a refusal outranks every receipt, and a missing
// fact about this home leaves a receipt without anything to compare it with.
func support(issues []Issue, exact, composed bool) string {
	switch {
	case hasSeverity(issues, SeverityBlocked):
		return SupportIncompatible
	case hasSeverity(issues, SeverityEvidence) || hasSeverity(issues, SeverityDecision):
		return SupportUnverified
	case exact:
		return SupportSupported
	case composed:
		return SupportCompatible
	}
	return SupportUnverified
}

func hasSeverity(issues []Issue, severity string) bool {
	return slices.ContainsFunc(issues, func(issue Issue) bool { return issue.Severity == severity })
}

func (c *compilation) proven(configuration Configuration, workloads ...string) bool {
	return slices.ContainsFunc(c.evidence.receipts, func(receipt ConfigurationReceipt) bool { return receipt.proves(configuration, workloads...) })
}

// Use only the selected host's own facts. The CLI may run elsewhere.
func (c *compilation) system(node string, facts map[string]any) string {
	system := object(facts["observedOS"])
	if _, external := object(c.plan["externalHostBindings"])[node]; external {
		receipt := object(object(c.plan["hostConformanceReceipts"])[node])
		actual := object(receipt["facts"])
		if text(receipt["nodeRef"]) != node || actual["architecture"] != facts["arch"] ||
			(receipt["result"] != "conformant" && receipt["result"] != "degraded") {
			return ""
		}
		system = object(actual["os"])
	}
	if system["family"] != "linux" || text(system["distribution"]) == "" || text(system["version"]) == "" {
		return ""
	}
	return text(system["distribution"]) + " " + text(system["version"])
}

// VerifiedConfiguration projects the actual resolved plan for an online
// verification. This is a description, never proof that restore succeeded.
// The release collector requires the finished independent lifecycle receipt.
func VerifiedConfiguration(plan resolvedplan.ResolvedPlan, version string) *Configuration {
	if !stableRelease.MatchString(releaseTag(version)) {
		return nil
	}
	digest, entries, err := architecturev2.EmbeddedBlueprintCatalog()
	if err != nil {
		return nil
	}
	catalog := make(map[string]usecasecatalog.UseCase, len(entries))
	for _, entry := range entries {
		catalog[entry.ID] = entry
	}
	c := &compilation{Previewer: &Previewer{executionDigest: digest, catalog: catalog}, spec: plan, plan: plan}
	c.input.Binding.Kit = text(object(plan["kit"])["slug"])
	if c.indexNodes() != nil {
		return nil
	}
	doc := object(object(object(plan["source"])["inventory"])["document"])
	cfg := c.configuration(releaseTag(version), object(doc["nodes"]))
	if !known(cfg) {
		return nil
	}
	return &cfg
}

// configuration states the resolved plan the way a receipt has to.
func (c *compilation) configuration(release string, facts map[string]any) Configuration {
	kit, install := object(c.plan["kit"]), object(c.plan["install"])
	configuration := Configuration{
		Release: release, CatalogDigest: c.executionDigest, Kit: text(kit["slug"]), KitVersion: text(kit["version"]),
		Mode: c.preview.Execution.Mode, InstallMode: text(install["mode"]), SetupLevel: text(install["bootstrapLevel"]),
		Nodes: []ConfiguredNode{}, Workloads: map[string]ConfiguredWorkload{}, Effects: []string{},
	}
	effects := map[string][]string{}
	for _, effect := range planEffects(c.plan) {
		// Match the exact set of rights without publishing local route IDs.
		fingerprint, err := resolvedplan.CanonicalSHA256(effect.ID)
		if err != nil {
			return Configuration{}
		}
		effects[effect.Workload] = append(effects[effect.Workload], fingerprint)
	}
	configuration.Effects = append(configuration.Effects, effects[""]...)
	modules := c.planModules()
	moduleSet := map[string]ConfiguredModule{}
	for id, module := range modules {
		moduleSet[id] = ConfiguredModule{
			Version: text(module["version"]), ContractHash: text(module["contractHash"]),
			ComputeProfile: text(module["computeProfile"]), AcceleratorProfile: text(module["acceleratorProfile"]),
			StorageProfile: text(module["storageProfile"]),
		}
	}
	var err error
	configuration.ModuleSetHash, err = resolvedplan.CanonicalSHA256(moduleSet)
	if err != nil {
		return Configuration{}
	}
	foundation := maps.Clone(moduleSet)
	occupants := map[string][]string{}
	for _, raw := range list(c.plan["workloads"]) {
		workload := object(raw)
		id, alternative := text(workload["id"]), object(workload["alternative"])
		entry := ConfiguredWorkload{
			Alternative: text(alternative["id"]), Adapter: text(object(object(alternative["runtime"])["adapter"])["id"]),
			SetupLevel: text(workload["bootstrapLevel"]), Modules: map[string]ConfiguredModule{},
			Effects: append([]string{}, effects[id]...),
		}
		// Local paths and names may occur in public workload settings. They
		// must never be copied into an evidence artifact.
		options, refs := c.workloadFacts(id, entry.Alternative, object(workload["settings"]))
		entry.OptionsHash, err = resolvedplan.CanonicalSHA256(options)
		if err != nil {
			return Configuration{}
		}
		for _, ref := range stringList(workload["nodeRefs"]) {
			occupants[ref] = append(occupants[ref], id)
			entry.Zones = append(entry.Zones, c.nodes[ref].siteKind)
			entry.Architectures = append(entry.Architectures, text(object(facts[ref])["arch"]))
		}
		entry.Zones, entry.Architectures = uniqueSorted(entry.Zones), uniqueSorted(entry.Architectures)
		refs = append(refs, text(alternative["moduleRef"]), text(object(object(alternative["runtime"])["adapter"])["moduleRef"]))
		for _, ref := range uniqueSorted(refs) {
			if module, exists := moduleSet[ref]; exists {
				entry.Modules[ref] = module
				delete(foundation, ref)
			}
		}
		configuration.Workloads[id] = entry
	}
	configuration.FoundationHash, err = resolvedplan.CanonicalSHA256(foundation)
	if err != nil {
		return Configuration{}
	}
	for id, node := range c.nodes {
		configuration.Nodes = append(configuration.Nodes, ConfiguredNode{
			Zone: node.siteKind, Architecture: text(object(facts[id])["arch"]), System: c.system(id, object(facts[id])),
			AuthoritySite: node.home, ControlPlane: node.control,
			Roles: uniqueSorted(node.Roles), Workloads: uniqueSorted(occupants[id]),
		})
	}
	// Names are local. Equal homes list their nodes in one order without them.
	slices.SortFunc(configuration.Nodes, func(a, b ConfiguredNode) int {
		return strings.Compare(fmt.Sprintf("%#v", a), fmt.Sprintf("%#v", b))
	})
	return configuration
}

// workloadFacts uses the same closed vocabulary as export. An add-on has
// no settings of its own unless the release also defines it as a primary.
func (c *compilation) workloadFacts(id, alternative string, settings map[string]any) (map[string]any, []string) {
	group := Group{Configuration: map[string]Setting{}, Preferences: map[string]any{}, Templates: map[string]Template{}}
	var refs []string
	for _, key := range slices.Sorted(maps.Keys(c.catalog)) {
		entry := c.catalog[key]
		var candidates []usecasecatalog.AuthoringAlternative
		if id == entry.WorkloadRef {
			projectPreferences(&group, entry, settings)
			candidates = entry.Alternatives
		}
		for _, extra := range entry.AddOns {
			if id == extra.ID {
				candidates = append(slices.Clone(candidates), extra.Alternatives...)
			}
		}
		for _, candidate := range candidates {
			if candidate.ID != alternative {
				continue
			}
			for _, module := range candidate.Modules {
				refs = append(refs, module.ID)
			}
		}
	}
	return group.Preferences, refs
}

func (c *compilation) planModules() map[string]map[string]any {
	modules := map[string]map[string]any{}
	for _, raw := range list(c.plan["modules"]) {
		module := object(raw)
		modules[text(module["id"])] = module
	}
	return modules
}

func (c *compilation) platform(node string, facts map[string]any, configuration Configuration) PlatformFit {
	architecture := text(facts["arch"])
	zone, system := c.nodes[node].siteKind, c.system(node, facts)
	result := PlatformFit{
		NodeRef: node, Zone: zone, Architecture: architecture, System: system,
		TestedSystems: c.evidence.systems(architecture), TestedRelease: c.evidence.matrix.StackKitsVersion, Gaps: []Gap{},
	}
	gap := func(code, message string, repairs ...Repair) {
		result.Gaps = append(result.Gaps, c.gap("node:"+node, code, "", message, "", repairs...))
	}
	switch {
	case architecture == "":
		gap("architecture_unobserved", "the Inventory reports no architecture for node "+node, needs("measure_node", "inventory.nodes."+node+".arch"))
	case system == "":
		gap("system_unobserved", "the operating system of node "+node+" was not observed", needs("observe_system", "inventory.nodes."+node+".observedOS"))
	}
	// The matrix summarizes different runs and cannot bind a particular
	// platform to this kit, layout and installation mode.
	local := c.nodes[node]
	result.Proven = architecture != "" && system != "" && slices.ContainsFunc(c.evidence.receipts, func(receipt ConfigurationReceipt) bool {
		tested := receipt.Configuration
		return receipt.complete(configuration.Release) && tested.CatalogDigest == configuration.CatalogDigest &&
			tested.Kit == configuration.Kit && tested.KitVersion == configuration.KitVersion &&
			tested.Mode == configuration.Mode && tested.InstallMode == configuration.InstallMode && tested.FoundationHash == configuration.FoundationHash &&
			slices.ContainsFunc(tested.Nodes, func(n ConfiguredNode) bool {
				return n.Zone == zone && n.Architecture == architecture && n.System == system &&
					n.AuthoritySite == local.home && n.ControlPlane == local.control && slices.Equal(n.Roles, uniqueSorted(local.Roles))
			})
	})
	if !result.Proven && len(result.Gaps) == 0 {
		gap("platform_unproven", fmt.Sprintf("no lifecycle receipt of this release covers %s in %s mode on %s %s", c.preview.Kit, c.preview.Execution.Mode, system, architecture))
	}
	return result
}

const mebibytesPerGibibyte = 1024

// load adds up what runs on each node at once. An undeclared or unmeasured
// value stays unknown and is never counted as zero.
func (c *compilation) load(facts map[string]any) []NodeLoad {
	if c.plan == nil {
		return nil
	}
	assessment, err := resolvedplan.AssessCapacity(c.plan)
	if err != nil {
		c.fail(Issue{Code: "capacity_unavailable", Severity: SeverityEvidence, Message: "the resolved plan has no usable capacity assessment", Repairs: []Repair{needs("review_feasibility", "feasibility")}})
		return nil
	}
	modules := c.planModules()
	// Compare resolved assignments, including shared modules and adapters.
	// With an unresolvable baseline, do not count a resident module twice.
	resident := map[string][]string{}
	baseKnown := c.preview.NewHome
	if !baseKnown && c.basePlan != nil {
		if before, err := resolvedplan.AssessCapacity(c.basePlan); err == nil {
			baseKnown = true
			for _, node := range before.Nodes {
				resident[node.NodeRef] = node.Demand.ModuleRefs
			}
		}
	}
	var result []NodeLoad
	for _, node := range assessment.Nodes {
		load := NodeLoad{NodeRef: node.NodeRef, Reservation: node.Demand.Reservation, Recommended: node.Demand.Recommended, Phases: []PhaseLoad{}, Unmeasured: []string{}, Gaps: []Gap{}}
		load.Historical = []string{}
		fact := object(facts[node.NodeRef])
		if raw := object(fact["observedUsage"]); raw != nil {
			data, marshalErr := json.Marshal(raw)
			var usage capacityfit.Vector
			if marshalErr == nil && json.Unmarshal(data, &usage) == nil && usage.CPUCores != nil && usage.RAMGB != nil && usage.StorageGB != nil {
				load.Usage = &usage
			}
		}
		// Only the Inventory measures a node. Declared hardware is a wish.
		if node.Origin == capacityfit.Inventory {
			for _, check := range node.Checks {
				if check.Axis != capacityfit.DataStorage && check.Observed != nil {
					load.Observed.Set(check.Axis, *check.Observed)
				}
			}
		}
		phases := map[string]PhaseLoad{}
		var addedRAM, addedCPU, confirmedRAM, addedConfirmed float64
		addsLoad := false
		for _, id := range node.Demand.ModuleRefs {
			added := baseKnown && !slices.Contains(resident[node.NodeRef], id)
			addsLoad = addsLoad || added
			peaks := c.evidence.measuredPeaks(modules[id], text(fact["arch"]), releaseTag(c.release))
			if len(peaks) == 0 {
				load.Unmeasured = append(load.Unmeasured, id)
				continue
			}
			if !currentPeaks(peaks, releaseTag(c.release)) {
				load.Historical = append(load.Historical, id)
			}
			var memory, cpu, confirmed float64
			for _, peak := range peaks {
				if peak.current(releaseTag(c.release)) {
					confirmed = max(confirmed, peak.MemoryMiB/mebibytesPerGibibyte)
				}
				memory, cpu = max(memory, peak.MemoryMiB/mebibytesPerGibibyte), max(cpu, peak.CPUPercent/100)
				phase := phases[peak.Phase]
				phase.Phase, phase.Modules = peak.Phase, append(phase.Modules, id)
				phase.RAMGB += peak.MemoryMiB / mebibytesPerGibibyte
				phase.CPUCores += peak.CPUPercent / 100
				phases[peak.Phase] = phase
			}
			confirmedRAM += confirmed
			if added {
				addedConfirmed += confirmed
				addedRAM += memory
				addedCPU += cpu
			}
			load.PeakRAMGB += memory
			load.PeakCPUCores += cpu
		}
		for _, name := range slices.Sorted(maps.Keys(phases)) {
			load.Phases = append(load.Phases, phases[name])
		}
		// Current usage already includes resident workloads. Compare the
		// whole plan with today's load plus only new modules.
		if load.Usage != nil {
			confirmedRAM = max(confirmedRAM, *load.Usage.RAMGB+addedConfirmed)
			load.PeakRAMGB = max(load.PeakRAMGB, *load.Usage.RAMGB+addedRAM)
			load.PeakCPUCores = max(load.PeakCPUCores, *load.Usage.CPUCores+addedCPU)
			if load.Observed.StorageGB != nil {
				free := *load.Observed.StorageGB - *load.Usage.StorageGB
				load.HeadroomStorageGB = &free
			}
		}
		rest := func(observed *float64, peak float64) *float64 {
			if observed == nil || load.Usage == nil && len(load.Unmeasured) == len(node.Demand.ModuleRefs) {
				return nil
			}
			left := *observed - peak
			return &left
		}
		load.HeadroomRAMGB, load.HeadroomCPUCores = rest(load.Observed.RAMGB, load.PeakRAMGB), rest(load.Observed.CPUCores, load.PeakCPUCores)
		if !baseKnown {
			const message = "the existing configuration could not be resolved for a concurrent load comparison"
			load.Gaps = append(load.Gaps, c.gap("node:"+node.NodeRef, "baseline_unresolved", "", message, ""))
			addsLoad = slices.ContainsFunc(c.preview.Choices, func(choice Choice) bool {
				return choice.retained() && choice.Disposition == "add" && choice.NodeRef == node.NodeRef
			})
			if addsLoad {
				c.fail(Issue{Code: "baseline_unresolved", Severity: SeverityEvidence, NodeRef: node.NodeRef, Message: message,
					Repairs: []Repair{needs("review_existing_home", "stack-spec")}})
			}
		}
		c.judgeLoad(&load, addsLoad, confirmedRAM)
		result = append(result, load)
	}
	return result
}

func (c *compilation) judgeLoad(load *NodeLoad, addsLoad bool, confirmedRAM float64) {
	gap := func(code, message string, repairs ...Repair) {
		load.Gaps = append(load.Gaps, c.gap("node:"+load.NodeRef, code, "", message, "", repairs...))
	}
	if load.Observed.RAMGB == nil || load.Observed.CPUCores == nil || load.Observed.StorageGB == nil {
		gap("capacity_unmeasured", "the capacity of node "+load.NodeRef+" is not fully measured", needs("measure_node", "inventory.nodes."+load.NodeRef))
	}
	if load.Usage == nil {
		gap("concurrent_usage_unknown", "the current usage of node "+load.NodeRef+" was not measured", needs("measure_usage", "inventory.nodes."+load.NodeRef+".observedUsage"))
	}
	if len(load.Historical) > 0 {
		gap("historical_peaks", "measurements from earlier or unidentified releases are estimates for "+strings.Join(load.Historical, ", "))
	}
	if load.HeadroomStorageGB != nil && *load.HeadroomStorageGB < 0 {
		gap("storage_headroom_exceeded", "the measured storage usage is greater than the capacity of node "+load.NodeRef)
	}
	if len(load.Unmeasured) > 0 {
		gap("concurrent_load_incomplete", "the peak of node "+load.NodeRef+" leaves out modules without a measurement: "+strings.Join(load.Unmeasured, ", "))
	}
	if load.HeadroomCPUCores != nil && *load.HeadroomCPUCores < 0 {
		gap("cpu_headroom_exceeded", fmt.Sprintf("the measured peaks on node %s add up to %.1f cores of %g", load.NodeRef, load.PeakCPUCores, *load.Observed.CPUCores))
	}
	if load.HeadroomRAMGB == nil || *load.HeadroomRAMGB >= 0 {
		return
	}
	message := fmt.Sprintf("the measured peaks on node %s add up to %.1f GB of %g GB memory", load.NodeRef, load.PeakRAMGB, *load.Observed.RAMGB)
	gap("memory_headroom_exceeded", message)
	// Memory that does not exist stops an addition. What already runs there is
	// no reason to refuse an import that adds nothing to the node.
	if addsLoad && confirmedRAM > *load.Observed.RAMGB {
		message = fmt.Sprintf("current measurements alone require %.1f GB on node %s with %g GB memory", confirmedRAM, load.NodeRef, *load.Observed.RAMGB)
		c.fail(Issue{Code: "measured_peak_exceeds_node", Severity: SeverityBlocked, NodeRef: load.NodeRef, Axis: string(capacityfit.RAM),
			Message: message, Repairs: []Repair{needs("other_node", "inventory.nodes."+load.NodeRef+".ramGB")}})
	}
}

func (c *compilation) choiceFit(choice *Choice, facts map[string]any, configuration Configuration, interactions []Interaction) *ChoiceFit {
	architecture := text(object(facts[choice.NodeRef])["arch"])
	resolved := configuration.Workloads[choice.Workload]
	fit := &ChoiceFit{Support: SupportUnverified, Architecture: architecture, SetupLevel: choice.SetupLevel,
		Modules: []ModuleFit{}, Evidence: []Evidence{}, Interactions: []Interaction{}, Gaps: []Gap{}}
	if resolved.SetupLevel != "" {
		fit.SetupLevel = resolved.SetupLevel
	}
	gap := func(code, peer, message string) {
		var scope string
		if slices.Contains(acceptableGaps, code) && c.optional(*choice) && architecture != "" && choice.NodeRef != "" {
			if module, ok := resolved.Modules[peer]; ok && module.Version != "" {
				var err error
				scope, err = resolvedplan.CanonicalSHA256([]string{configuration.Release, configuration.CatalogDigest, configuration.Kit, configuration.Mode,
					choice.NodeRef, architecture, choice.Alternative, fit.SetupLevel, module.Version, module.ContractHash,
					module.ComputeProfile, module.StorageProfile, module.AcceleratorProfile})
				if err != nil {
					scope = ""
				}
			}
		}
		fit.Gaps = append(fit.Gaps, c.gap("workload:"+choice.Workload, code, peer, message, scope))
	}
	exact := c.plan != nil && c.proven(configuration, choice.Workload)
	var phases []string
	if exact {
		phases = lifecycle
		fit.Evidence = append(fit.Evidence, Evidence{Source: "configuration-receipt", Release: configuration.Release, Current: true, Phases: phases, Unrecorded: []string{}})
	}
	if choice.Workload == c.catalog[choice.Group].WorkloadRef && choice.Alternative == c.workload(*choice).DefaultAlternative && c.preview.Execution.Mode == "standard" {
		if found := c.evidence.application(choice.Group, resolved.Adapter, c.preview.Kit, architecture); found != nil {
			tested := c.evidence.matrix.StackKitsVersion
			current := stableRelease.MatchString(tested) && tested == releaseTag(c.release)
			fit.Evidence = append(fit.Evidence, Evidence{Source: "compatibility-matrix", Release: tested, Current: current, Phases: found,
				Unrecorded: []string{"alternative", "setup-level", "options", "module-versions", "other-applications"}})
			if current {
				phases = append(slices.Clone(phases), found...)
			}
		}
	}
	for _, phase := range lifecycle {
		if !slices.Contains(phases, phase) {
			gap(phase+"_unproven", "", fmt.Sprintf("no receipt of this release shows %s of %s on this platform", phase, choice.Workload))
		}
	}
	if !exact {
		gap("configuration_unproven", "", fmt.Sprintf("no receipt covers %s with this alternative, setup level, options and module versions", choice.Workload))
	}
	c.modulePeaks(choice, fit, gap)
	for _, interaction := range interactions {
		interaction.Proven = c.plan != nil && c.proven(configuration, choice.Workload, interaction.Workload)
		fit.Interactions = append(fit.Interactions, interaction)
		if !interaction.Proven {
			gap("interaction_unproven", interaction.Workload, fmt.Sprintf("no receipt covers %s together with %s", choice.Workload, interaction.Workload))
		}
	}
	return fit
}

func (c *compilation) modulePeaks(choice *Choice, fit *ChoiceFit, gap func(code, peer, message string)) {
	modules := c.planModules()
	for _, id := range choice.modules {
		module := modules[id]
		entry := ModuleFit{ID: id, Version: text(module["version"]), ComputeProfile: text(module["computeProfile"]), AcceleratorProfile: text(module["acceleratorProfile"]), Peaks: []PhasePeak{}}
		if module == nil {
			raw, err := architecturev2.EmbeddedCatalogModule(id)
			if err == nil {
				entry.Version = text(object(raw["metadata"])["version"])
			}
			entry.ComputeProfile, entry.AcceleratorProfile = choice.source.ComputeProfiles[id], choice.source.AcceleratorProfiles[id]
		} else {
			entry.Peaks = append(entry.Peaks, c.evidence.measuredPeaks(module, fit.Architecture, releaseTag(c.release))...)
		}
		fit.Modules = append(fit.Modules, entry)
		switch {
		case len(entry.Peaks) == 0:
			gap("phase_peak_unmeasured", id, fmt.Sprintf("the peak load of %s was not measured for this profile and architecture", id))
		case slices.ContainsFunc(entry.Peaks, func(p PhasePeak) bool { return p.pin() == "" }):
			gap("phase_peak_release_unknown", id, fmt.Sprintf("the release used to measure %s is unknown", id))
		case !currentPeaks(entry.Peaks, releaseTag(c.release)):
			gap("phase_peak_other_release", id, fmt.Sprintf("the peak load of %s was measured on another release", id))
		}
	}
}

// A profile with any historical phase remains an estimate.
func currentPeaks(peaks []PhasePeak, release string) bool {
	return stableRelease.MatchString(release) && len(peaks) > 0 && !slices.ContainsFunc(peaks, func(peak PhasePeak) bool {
		return !peak.current(release)
	})
}

// configurationInteractions uses resolved placements, including defaults and
// applications outside the import. Dependency edges also cross node boundaries.
func (c *compilation) configurationInteractions(configuration Configuration) map[string][]Interaction {
	edges := map[string]map[string]string{}
	connect := func(id, other, kind string) {
		if id == other || id == "" || other == "" {
			return
		}
		if edges[id] == nil {
			edges[id] = map[string]string{}
		}
		if edges[id][other] != "requires" {
			edges[id][other] = kind
		}
	}
	for _, node := range configuration.Nodes {
		for _, id := range node.Workloads {
			for _, peer := range node.Workloads {
				connect(id, peer, "shares-node")
			}
		}
	}
	groups := map[string]Group{}
	for key, entry := range c.catalog {
		group := Group{Workloads: map[string]Workload{}, CapabilityRequirements: map[string]Capability{}, CapabilityBundles: map[string]CapabilityBundle{}}
		include := func(id string) {
			if resolved, exists := configuration.Workloads[id]; exists {
				group.Workloads[id] = Workload{Choice: &WorkloadChoice{Alternative: resolved.Alternative}}
			}
		}
		include(entry.WorkloadRef)
		for _, extra := range entry.AddOns {
			include(extra.ID)
		}
		if len(group.Workloads) > 0 {
			projectCapabilities(&group, entry)
			groups[key] = group
		}
	}
	for id, app := range configuration.Workloads {
		choice := Choice{Workload: id, Alternative: app.Alternative, modules: slices.Sorted(maps.Keys(app.Modules))}
		var dependencies []string
		matched := false
		for key, group := range groups {
			if _, ok := group.Workloads[id]; !ok {
				continue
			}
			matched = true
			dependencies = append(dependencies, workloadDependencies(c.catalog[key].WorkloadRef, group, choice)...)
		}
		if !matched {
			dependencies = workloadDependencies(id, Group{}, choice)
		}
		for _, peer := range dependencies {
			connect(id, peer, "requires")
			if _, present := configuration.Workloads[peer]; present {
				connect(peer, id, "required-by")
			}
		}
	}
	result := map[string][]Interaction{}
	for id, peers := range edges {
		for _, peer := range slices.Sorted(maps.Keys(peers)) {
			result[id] = append(result[id], Interaction{Workload: peer, Kind: peers[peer]})
		}
	}
	return result
}

// An optional add-on cannot waive evidence if removing it would also
// eliminate the only selected provider of a required capability.
func (c *compilation) optional(choice Choice) bool {
	if choice.Required || choice.Disposition != "add" {
		return false
	}
	for _, cap := range c.input.Blueprint.Groups[choice.Group].CapabilityRequirements {
		if !cap.Required || !cap.offeredBy(choice.Workload, choice.Alternative) {
			continue
		}
		if !slices.ContainsFunc(c.preview.Choices, func(other Choice) bool {
			return other.retained() && other.Group == choice.Group && other.Workload != choice.Workload && cap.offeredBy(other.Workload, other.Alternative)
		}) {
			return false
		}
	}
	return true
}

func (c *compilation) gap(subject, code, peer, message, scope string, repairs ...Repair) Gap {
	id := strings.TrimSuffix("evidence-gap:"+subject+":"+code+":"+peer, ":")
	gap := Gap{ID: id, Code: code, Message: message, Acceptance: "not-allowed", Repairs: append([]Repair{}, repairs...)}
	if scope != "" && len(id)+1+len(scope) <= 256 && slices.Contains(acceptableGaps, code) {
		id += ":" + scope
		gap.ID = id
		gap.Acceptance = "allowed"
		if slices.Contains(c.input.Binding.Consents, id) {
			gap.Acceptance = "accepted"
		} else {
			gap.Repairs = append(gap.Repairs, Repair{Kind: "accept_gap", Patch: []PatchOp{add("/consents/-", id)}})
		}
	}
	return gap
}

// A stale or invented gap cannot travel as an acceptance. Remove in reverse
// order so each suggested JSON Patch still addresses its original consent.
func (c *compilation) checkGapConsents() {
	accepted := map[string]bool{}
	for _, choice := range c.preview.Choices {
		if choice.Fit == nil {
			continue
		}
		for _, gap := range choice.Fit.Gaps {
			if gap.Acceptance == "accepted" {
				accepted[gap.ID] = true
			}
		}
	}
	for index, id := range slices.Backward(c.input.Binding.Consents) {
		if !strings.HasPrefix(id, "evidence-gap:") || accepted[id] {
			continue
		}
		c.fail(Issue{Code: "gap_not_acceptable", Severity: SeverityDecision, Message: "this release does not let a household accept " + id,
			Repairs: []Repair{{Kind: "withdraw_consent", Patch: []PatchOp{{Op: "remove", Path: fmt.Sprintf("/consents/%d", index)}}}}})
	}
}
