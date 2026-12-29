package stackblueprint

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"reflect"
	"slices"
	"strings"

	"github.com/kombifyio/stackkits/internal/architecturev2"
	"github.com/kombifyio/stackkits/internal/capacityfit"
	"github.com/kombifyio/stackkits/internal/resolvedplan"
	"gopkg.in/yaml.v3"
)

// Effect is one right or reach the candidate has. Origin tells the kit and
// the existing home apart from what this import adds. Only the latter needs
// the household's consent.
type Effect struct {
	ID       string `json:"id"`
	Kind     string `json:"kind"`
	Workload string `json:"workload,omitempty"`
	Detail   string `json:"detail"`
	Origin   string `json:"origin"`  // base or blueprint
	Consent  string `json:"consent"` // not-required, required or given
}

// Change is one difference between the base StackSpec and the candidate.
type Change struct {
	Op     string `json:"op"`
	Path   string `json:"path"`
	Before any    `json:"before,omitempty"`
	After  any    `json:"after,omitempty"`
}

// Approval binds a consent to everything the preview was computed from. Its
// digest changes when any of them does.
type Approval struct {
	Digest string            `json:"digest"`
	Binds  map[string]string `json:"binds"`
}

// resolve compiles the candidate, checks it against the measured nodes and
// lists effects and changes.
func (c *compilation) resolve() error {
	if len(c.preview.Candidate) == 0 {
		return nil
	}
	inventory, err := c.relevantInventory()
	if err != nil {
		return err
	}
	c.inventory = inventory
	// A failed feasibility verdict still needs the resident module set
	// to distinguish the added load from measured usage on this server.
	if result, baseErr := c.service.Resolve(architecturev2.ResolveInput{StackSpec: c.base, Inventory: inventory}); baseErr == nil {
		c.basePlan = result.Plan
	}
	if err := c.compare(); err != nil {
		return err
	}
	report, err := c.service.AssessFeasibility(architecturev2.FeasibilityInput{StackSpec: c.preview.Candidate, Inventory: inventory})
	if err != nil {
		return err
	}
	report.CLIVersion = c.release
	c.preview.Feasibility = &report
	c.readFeasibility(report)
	// Never approve an inconclusive report, even when every detailed
	// reason was classified as advisory or belongs to an existing app.
	if report.Outcome != architecturev2.VerdictFeasible {
		if c.finish().Status == StatusReady {
			severity := SeverityEvidence
			if report.Outcome == architecturev2.VerdictInfeasible {
				severity = SeverityBlocked
			}
			c.fail(Issue{Code: "feasibility_unverified", Severity: severity, Message: "the proposed layout has no positive feasibility verdict", Repairs: []Repair{needs("review_feasibility", "feasibility")}})
		}
		return nil
	}
	result, err := c.service.Resolve(architecturev2.ResolveInput{StackSpec: c.preview.Candidate, Inventory: inventory})
	if err != nil {
		if report.Outcome != architecturev2.VerdictInfeasible && len(report.Errors) == 0 {
			c.fail(authoringIssue("plan_refused", err))
		}
		return nil
	}
	c.plan = result.Plan
	c.preview.PlanHash, c.preview.NormalizedHash = result.PlanHash, result.CandidateValidation().NormalizedIntentHash
	if err := c.readEffects(result.Plan); err != nil {
		return err
	}
	return nil
}

func inventoryNodes(data []byte) (map[string]any, error) {
	document, err := decodeInventory(data)
	return object(document["nodes"]), err
}

func decodeInventory(data []byte) (map[string]any, error) {
	document := map[string]any{"schemaVersion": "stackkit.inventory/v1", "nodes": map[string]any{}}
	if len(bytes.TrimSpace(data)) == 0 {
		return document, nil
	}
	if err := yaml.Unmarshal(data, &document); err != nil {
		return nil, fmt.Errorf("read Inventory: %w", err)
	}
	return document, nil
}

// relevantInventory keeps the facts of the bound nodes. A change on another
// machine then leaves an approval valid.
func (c *compilation) relevantInventory() ([]byte, error) {
	document, err := decodeInventory(c.input.Inventory)
	if err != nil {
		return nil, err
	}
	nodes := object(document["nodes"])
	for _, id := range slices.Sorted(maps.Keys(c.nodes)) {
		if _, measured := nodes[id]; !measured {
			c.fail(Issue{Code: "inventory_missing", Severity: SeverityEvidence, NodeRef: id,
				Message: "node " + id + " has no measured facts", Repairs: []Repair{needs("measure_node", "inventory.nodes."+id)}})
		}
	}
	maps.DeleteFunc(nodes, func(id string, _ any) bool { _, bound := c.nodes[id]; return !bound })
	return json.Marshal(document)
}

// readFeasibility turns the shared verdicts into issues of the choices. An
// unknown verdict is an evidence gap, never a pass.
func (c *compilation) readFeasibility(report architecturev2.FeasibilityReport) {
	infeasible := report.Outcome == architecturev2.VerdictInfeasible
	for _, issue := range report.Errors {
		found := Issue{Code: issue.Code, Severity: SeverityBlocked, Message: issue.Message, Axis: issue.Path, Repairs: []Repair{}}
		// An absent fact stops the compiler too. It is a gap, not a refusal.
		if strings.HasPrefix(issue.Path, "inventory.") {
			found.Severity, found.Repairs = SeverityEvidence, []Repair{needs("measure_node", issue.Path)}
		}
		c.fail(found)
	}
	for _, workload := range report.Workloads {
		if workload.Verdict == architecturev2.VerdictFeasible || workload.Verdict == architecturev2.VerdictUnknown && infeasible {
			continue
		}
		choice := c.choice(workload.Workload)
		for _, reason := range workload.Reasons {
			if slices.ContainsFunc(report.Advisories, func(advisory architecturev2.FeasibilityAdvisory) bool { return advisory.Code == reason.Code }) {
				continue
			}
			issue := Issue{Code: reason.Code, Severity: SeverityBlocked, Message: reason.Message, NodeRef: reason.NodeRef, Axis: reason.Axis,
				Repairs: []Repair{needs("other_node", strings.TrimSuffix("inventory.nodes."+reason.NodeRef+"."+reason.Axis, "."))}}
			if workload.Verdict == architecturev2.VerdictUnknown {
				issue.Severity = SeverityEvidence
				issue.Repairs[0].Kind = "measure_node"
			}
			// A setup conflict is independent of the hardware. Point to the
			// compiler's evaluated options instead of suggesting another host.
			if report.Setup != nil && strings.HasPrefix(reason.Code, "setup_") {
				issue.Repairs = []Repair{}
				for i, conflict := range report.Setup.Conflicts {
					if conflict.WorkloadRef != workload.Workload || conflict.Code != reason.Code {
						continue
					}
					for j, option := range conflict.Resolutions {
						path := fmt.Sprintf("/feasibility/setup/conflicts/%d/resolutions/%d", i, j)
						repair := c.setupRepair(option, path)
						if len(repair.Patch) != 0 {
							issue.Severity = SeverityDecision
						}
						issue.Repairs = append(issue.Repairs, repair)
					}
				}
			}
			if choice == nil {
				issue.Message = workload.Workload + ": " + issue.Message
				c.fail(issue)
				continue
			}
			if choice.Disposition == "add" && !slices.ContainsFunc(issue.Repairs, func(repair Repair) bool {
				return repair.Kind == resolvedplan.SetupResolutionDropWorkloads && len(repair.Patch) > 0
			}) {
				issue.Repairs = append(issue.Repairs, c.leaveOut(*choice)...)
			}
			choice.fail(issue)
		}
	}
	// A failed node can pass every workload on its own.
	for _, node := range report.Nodes {
		if node.Verdict == string(capacityfit.Fail) && !infeasible {
			c.fail(Issue{Code: "node_capacity", Severity: SeverityBlocked, NodeRef: node.NodeRef,
				Message: "node " + node.NodeRef + " cannot carry the selected applications together: " + strings.Join(node.ReasonCodes, ", "), Repairs: []Repair{needs("other_node", "inventory.nodes."+node.NodeRef)}})
		}
	}
}

func (c *compilation) choice(workload string) *Choice {
	for index := range c.preview.Choices {
		if c.preview.Choices[index].Workload == workload && c.preview.Choices[index].retained() {
			return &c.preview.Choices[index]
		}
	}
	return nil
}

// readEffects lists access, devices, listeners, egress, data sharing and the
// settings that open an application beyond its safe default, and
// asks for consent to each one the base does not have.
func (c *compilation) readEffects(plan resolvedplan.ResolvedPlan) error {
	opened, err := settingEffects(c.basePlan)
	if err != nil {
		return err
	}
	base := map[string]bool{}
	for _, effect := range append(planEffects(c.basePlan), opened...) {
		base[effect.ID] = true
	}
	if opened, err = settingEffects(plan); err != nil {
		return err
	}
	effects := append(planEffects(plan), opened...)
	stack, _ := object(plan["install"])["bootstrapLevel"].(string)
	for _, raw := range list(plan["workloads"]) {
		workload := object(raw)
		id := text(workload["id"])
		level, _ := workload["bootstrapLevel"].(string)
		if c.raisesSetup(id, level, stack) {
			consent := "setup:" + id + ":" + level
			// Re-raising a level after a local edit needs a fresh decision.
			// Consents from the last import cannot authorize its successor.
			if last := c.input.Lock; last != nil {
				consent += ":" + last.Approval.Digest
			} else if !c.preview.NewHome {
				consent += ":" + c.preview.BaseSpecHash
			}
			effects = append(effects, Effect{ID: consent, Kind: "setup", Workload: id, Detail: "raises the setup level of " + id + " to " + level})
		}
	}
	for _, effect := range effects {
		effect.Origin, effect.Consent = "blueprint", "required"
		choice := c.choice(effect.Workload)
		switch {
		case base[effect.ID]:
			effect.Origin, effect.Consent = "base", "not-required"
		case slices.Contains(c.input.Binding.Consents, effect.ID):
			effect.Consent = "given"
		default:
			issue := Issue{Code: "consent_required", Severity: SeverityDecision, Message: effect.Detail, Axis: effect.Kind,
				Repairs: []Repair{{Kind: "consent", Patch: []PatchOp{add("/consents/-", effect.ID)}}}}
			if choice == nil {
				c.fail(issue)
			} else {
				issue.Repairs = append(issue.Repairs, c.leaveOut(*choice)...)
				choice.fail(issue)
			}
		}
		c.preview.Effects = append(c.preview.Effects, effect)
	}
	return nil
}

// settingEffects lists the owner settings in use that open an application
// beyond its safe default. The catalog marks them with widens
// (docs/USE_CASE_STANDARD.md D4).
func settingEffects(plan resolvedplan.ResolvedPlan) ([]Effect, error) {
	var effects []Effect
	for _, raw := range list(plan["workloads"]) {
		workload := object(raw)
		id, settings := text(workload["id"]), object(workload["settings"])
		if len(settings) == 0 {
			continue
		}
		contract, err := architecturev2.EmbeddedCatalogWorkload(id)
		if err != nil {
			return nil, err
		}
		chosen := text(object(workload["alternative"])["id"])
		for _, raw := range list(contract["alternatives"]) {
			alternative := object(raw)
			if text(alternative["id"]) != chosen {
				continue
			}
			for _, raw := range list(object(object(alternative["inputs"])["settings"])["descriptors"]) {
				setting := object(raw)
				key, widens := text(setting["key"]), text(setting["widens"])
				if widens == "" || settings[key] != true {
					continue
				}
				kind, detail := "access", id+" opens up beyond its safe default ("+widens+")"
				switch widens {
				case "self-signup":
					detail = "anyone who can open " + id + " can create an account"
				case "external-data":
					kind, detail = "data-sharing", id+" may send data to an outside provider"
				}
				effects = append(effects, Effect{ID: kind + ":" + id + ":" + key, Kind: kind, Workload: id, Detail: detail})
			}
		}
	}
	return effects, nil
}

func setupRank(level string) int {
	return slices.Index([]string{"clean", "identity", "tailored"}, level)
}

func planEffects(plan resolvedplan.ResolvedPlan) []Effect {
	owners, settings := map[string]string{}, map[string]map[string]any{}
	for _, raw := range list(plan["workloads"]) {
		workload := object(raw)
		id := text(workload["id"])
		module := text(object(workload["alternative"])["moduleRef"])
		owners[module], settings[module] = id, object(workload["settings"])
	}
	var effects []Effect
	record := func(kind, module, detail string, parts ...string) {
		effects = append(effects, Effect{ID: kind + ":" + strings.Join(parts, ":"), Kind: kind, Workload: owners[module], Detail: detail})
	}
	for _, raw := range list(object(plan["network"])["routes"]) {
		route := object(raw)
		access := object(route["access"])
		id, module := text(route["id"]), text(route["moduleRef"])
		if exposure := text(access["policyExposure"]); exposure != "local-only" && exposure != "" {
			record("access", module, fmt.Sprintf("%s is reachable away from home (%s, %s)", text(route["host"]), exposure, text(access["authentication"])), id, exposure, text(access["authentication"]))
		}
	}
	for id, raw := range object(object(plan["data"])["bindings"]) {
		if object(raw)["cloudCopyAllowed"] == true {
			effects = append(effects, Effect{ID: "data-sharing:" + id + ":cloud-copy", Kind: "data-sharing", Workload: id, Detail: "data of " + id + " may be copied to a cloud site"})
		}
	}
	for _, raw := range list(plan["modules"]) {
		module := object(raw)
		id := text(module["id"])
		if profile := text(module["acceleratorProfile"]); profile != "" && profile != "cpu" && profile != "none" {
			record("device", id, "uses the "+profile+" graphics processor", id, "accelerator", profile)
		}
		for _, component := range runtimeComponents(module) {
			componentEffects(record, id, component, settings[id])
		}
	}
	slices.SortFunc(effects, func(a, b Effect) int { return strings.Compare(a.ID, b.ID) })
	return slices.CompactFunc(effects, func(a, b Effect) bool { return a.ID == b.ID })
}

func componentEffects(record func(kind, module, detail string, parts ...string), module string, component, settings map[string]any) {
	name := text(component["id"])
	// Rights behind an owner setting stay inert until it is on.
	active := func(raw any) bool {
		ref := text(object(raw)["settingRef"])
		value := settings[ref]
		return ref == "" || value != nil && value != false && value != ""
	}
	if gate := text(component["enabledBySetting"]); gate != "" && settings[gate] != true {
		return
	}
	if component["egress"] == true {
		record("egress", module, name+" downloads from the internet", module, name)
	}
	if component["hostNetwork"] == true {
		record("host-network", module, name+" runs in the network of the server", module, name)
	}
	if component["dockerLifecycleOwner"] != nil {
		record("container-control", module, name+" starts and stops containers on the server", module, name)
	}
	if passthrough := component["devicePassthrough"]; passthrough != nil && active(passthrough) {
		record("device", module, name+" uses a device connected to the server", module, name, "passthrough")
	}
	for _, capability := range stringList(component["hostKernelCapabilities"]) {
		record("device", module, name+" uses the kernel interface "+capability, module, name, capability)
	}
	for _, field := range []string{"publishedPorts", "lanListeners"} {
		for _, listener := range list(component[field]) {
			if active(listener) {
				port := fmt.Sprintf("%v/%v", object(listener)["port"], object(listener)["protocol"])
				record("listener", module, name+" opens port "+port+" on the server", module, name, port)
			}
		}
	}
	if port := component["acmeTlsAlpnPort"]; port != nil {
		record("listener", module, name+" answers certificate checks", module, name, fmt.Sprintf("%v/acme", port))
	}
	for _, peer := range list(component["peerNetworks"]) {
		ref := text(object(peer)["workloadRef"])
		record("data-sharing", module, name+" reaches the data of "+ref, module, name, ref)
	}
}

func (c *compilation) approve(plan resolvedplan.ResolvedPlan) error {
	blueprint, err := resolvedplan.CanonicalSHA256(c.update.source)
	if err != nil {
		return err
	}
	binding, err := resolvedplan.CanonicalSHA256(c.input.Binding)
	if err != nil {
		return err
	}
	fit, err := resolvedplan.CanonicalSHA256(struct {
		Summary *Fit
		Choices []Choice
	}{c.preview.Fit, c.preview.Choices})
	if err != nil {
		return err
	}
	authority := object(plan["authority"])
	binds := map[string]string{
		"fit":      fit,
		"baseSpec": c.preview.BaseSpecHash, "binding": binding, "blueprint": blueprint, "candidateSpec": c.preview.CandidateHash,
		"catalog": text(authority["catalogHash"]), "compiler": text(plan["compilerVersion"]), "inventory": text(plan["inventoryHash"]),
		"kitPolicy": text(object(plan["kit"])["definitionHash"]), "plan": c.preview.PlanHash, "policy": text(authority["authorityFingerprint"]),
	}
	binds["blueprintCatalog"] = c.digest
	binds["executionCatalog"] = c.executionDigest
	if review := c.preview.Publication; review != nil {
		if binds["publication"], err = resolvedplan.CanonicalSHA256(review.Provenance); err != nil {
			return err
		}
	} else if retained := c.preview.RetainedPublication; retained != nil {
		if binds["retainedPublication"], err = resolvedplan.CanonicalSHA256(retained); err != nil {
			return err
		}
	}
	binds["target"] = targetDigest(c.input.target)
	if binds["localChoices"], err = localChoicesDigest(localChoices(c.preview)); err != nil {
		return err
	}
	if binds["materializedDefaults"], err = resolvedplan.CanonicalSHA256(c.preview.Update.materializedDefaults()); err != nil {
		return err
	}
	if c.input.Lock != nil {
		if binds["lock"], err = resolvedplan.CanonicalSHA256(c.input.Lock); err != nil {
			return err
		}
	}
	for name, value := range binds {
		if value == "" && name != "baseSpec" {
			return errors.New("the resolved plan carries no " + name + " identity to approve")
		}
	}
	digest, err := resolvedplan.CanonicalSHA256(binds)
	if err != nil {
		return err
	}
	c.preview.Approval = &Approval{Digest: digest, Binds: binds}
	return nil
}

func (c *compilation) compare() error {
	before, err := decodeObject(c.base)
	if err != nil {
		return err
	}
	after, err := decodeObject(c.preview.Candidate)
	if err != nil {
		return err
	}
	c.preview.Changes = append(c.preview.Changes, difference("", before, after)...)
	return nil
}

func difference(path string, before, after map[string]any) []Change {
	keys := maps.Clone(before)
	maps.Copy(keys, after)
	var changes []Change
	for _, key := range slices.Sorted(maps.Keys(keys)) {
		at := path + "/" + pointer(key)
		old, had := before[key]
		value, has := after[key]
		left, leftObject := old.(map[string]any)
		right, rightObject := value.(map[string]any)
		switch {
		case !has:
			changes = append(changes, Change{Op: "remove", Path: at, Before: old})
		case !had:
			changes = append(changes, Change{Op: "add", Path: at, After: value})
		case leftObject && rightObject:
			changes = append(changes, difference(at, left, right)...)
		case !reflect.DeepEqual(old, value):
			changes = append(changes, Change{Op: "replace", Path: at, Before: old, After: value})
		}
	}
	return changes
}

func object(value any) map[string]any {
	result, _ := value.(map[string]any)
	return result
}

func list(value any) []any {
	result, _ := value.([]any)
	return result
}

func text(value any) string {
	result, _ := value.(string)
	return result
}

func decodeObject(data []byte) (map[string]any, error) {
	return resolvedplan.DecodeDocument[map[string]any](data)
}

func encodeCanonical(value map[string]any) ([]byte, error) { return resolvedplan.CanonicalJSON(value) }
