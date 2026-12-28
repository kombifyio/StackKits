package stackblueprint

import (
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/kombifyio/stackkits/internal/architecturev2"
	"gopkg.in/yaml.v3"
)

func decodeIntent(document map[string]any) desiredIntent {
	var intent desiredIntent
	// The document is built from already validated scalar choices.
	if data, err := yaml.Marshal(document); err == nil {
		_ = yaml.Unmarshal(data, &intent)
	}
	return intent
}

// neededRoles are the roles the node of a selected workload must carry.
func (w Workload) neededRoles() []string {
	if w.Choice == nil {
		return nil
	}
	roles := slices.Clone(w.Choice.RequiresRoles)
	for _, module := range w.Alternatives[w.Choice.Alternative].Modules {
		roles = append(roles, module.RequiredRoles...)
	}
	return uniqueSorted(roles)
}

func (c *compilation) workload(choice Choice) Workload {
	return c.input.Blueprint.Groups[choice.Group].Workloads[choice.Workload]
}

// selectChoices lists every selected application and applies the omissions
// with everything that depends on them.
func (c *compilation) selectChoices() {
	blueprint, omissions := c.input.Blueprint, c.input.Binding.Omit
	for _, id := range slices.Sorted(maps.Keys(blueprint.Groups)) {
		group, entry := blueprint.Groups[id], c.catalog[id]
		ids := slices.Sorted(maps.Keys(group.Workloads))
		// The primary application leads, so its add-ons find it selected.
		slices.SortStableFunc(ids, func(a, b string) int {
			return boolOrder(b == entry.WorkloadRef) - boolOrder(a == entry.WorkloadRef)
		})
		for _, ref := range ids {
			workload := group.Workloads[ref]
			if workload.Choice == nil {
				continue
			}
			level := c.sourceSetup(id, ref, group)
			choice := Choice{
				Group: id, Workload: ref, Alternative: workload.Choice.Alternative, Required: workload.Required,
				Disposition: "add", SetupLevel: level, source: *workload.Choice, prefs: map[string]any{},
				modules: slices.Sorted(maps.Keys(workload.Alternatives[workload.Choice.Alternative].Modules)),
			}
			if slices.Contains(omissions.Groups, id) {
				choice.omit("group " + id)
			} else if slices.Contains(omissions.Workloads, ref) {
				choice.omit("application " + ref)
			} else if role := firstShared(omissions.Roles, workload.neededRoles()); role != "" {
				choice.omit("role " + role)
			}
			c.reconcileSelection(&choice, workload)
			if choice.retained() && ref == entry.WorkloadRef && !c.update.replaced[ref] {
				c.selectPreferences(&choice, group)
			}
			c.preview.Choices = append(c.preview.Choices, choice)
		}
	}
	c.omitDependents()
	c.checkMandatory()
	c.applySetupChoices()
}

func (choice *Choice) omit(because string) {
	choice.Disposition = "omitted"
	if !slices.Contains(choice.Because, because) {
		choice.Because = append(choice.Because, because)
	}
}

// selectPreferences keeps the installable preferences. A recorded preference
// that differs from the released default asks for something nothing installs.
func (c *compilation) selectPreferences(choice *Choice, group Group) {
	for _, id := range slices.Sorted(maps.Keys(group.Preferences)) {
		setting, value := group.Configuration[id], group.Preferences[id]
		realization := setting.Realization
		if name, ok := value.(string); ok {
			realization = setting.Options[name].Realization
		}
		ref := choice.Group + "/" + id
		switch {
		case slices.Contains(c.input.Binding.Omit.Preferences, ref):
		case realization == "install" || value == setting.Default:
			if !choice.accelerated(value) {
				choice.prefs[id] = value
			}
		default:
			choice.fail(Issue{Code: "recorded_only_selection", Severity: SeverityBlocked,
				Message: fmt.Sprintf("%s records the preference %s, which this release cannot install", choice.Group, id),
				Repairs: []Repair{omit("omit_preference", "preferences", ref), c.omitGroup(choice.Group)}})
		}
	}
}

// accelerated reports a preference that native authoring stores as the
// accelerator profile of a module instead of a workload setting.
func (choice Choice) accelerated(value any) bool {
	for _, profile := range choice.source.AcceleratorProfiles {
		if profile == value {
			return true
		}
	}
	return false
}

// omitDependents repeats until no retained application depends on an omitted
// one: an add-on on its primary, a capability on the capabilities it requires,
// a component on the application whose network it joins.
func (c *compilation) omitDependents() {
	for changed := true; changed; {
		changed = false
		for index := range c.preview.Choices {
			choice := &c.preview.Choices[index]
			if !choice.retained() {
				continue
			}
			for _, dependency := range c.dependencies(*choice) {
				if c.omitted(dependency) {
					choice.omit("depends on " + dependency)
					changed = true
				}
			}
		}
	}
}

func (c *compilation) omitted(ref string) bool {
	return slices.ContainsFunc(c.preview.Choices, func(choice Choice) bool { return choice.Workload == ref && !choice.retained() })
}

func (c *compilation) dependencies(choice Choice) []string {
	return workloadDependencies(c.catalog[choice.Group].WorkloadRef, c.input.Blueprint.Groups[choice.Group], choice)
}

func workloadDependencies(primary string, group Group, choice Choice) []string {
	var refs []string
	if choice.Workload != primary && group.Workloads[primary].Choice != nil {
		refs = append(refs, primary)
	}
	for _, capability := range group.CapabilityRequirements {
		if !capability.offeredBy(choice.Workload, choice.Alternative) {
			continue
		}
		for _, required := range capability.Requires {
			for id, workload := range group.Workloads {
				if id != choice.Workload && workload.Choice != nil && group.CapabilityRequirements[required].offeredBy(id, workload.Choice.Alternative) {
					refs = append(refs, id)
				}
			}
		}
	}
	for _, module := range choice.modules {
		raw, err := architecturev2.EmbeddedCatalogModule(module)
		if err != nil {
			continue
		}
		for _, component := range runtimeComponents(raw) {
			for _, value := range list(component["peerNetworks"]) {
				if ref, _ := object(value)["workloadRef"].(string); ref != "" {
					refs = append(refs, ref)
				}
			}
		}
	}
	return uniqueSorted(refs)
}

func (capability Capability) offeredBy(workload, alternative string) bool {
	for _, option := range capability.Options {
		if option.Realization == "install" && option.Workload == workload &&
			(len(option.Alternatives) == 0 && (option.DefaultAlternative == "" || option.DefaultAlternative == alternative) ||
				slices.Contains(option.Alternatives, alternative)) {
			return true
		}
	}
	return false
}

// checkMandatory refuses a group that would arrive without its mandatory
// application or capability. Only omitting the whole group settles that.
func (c *compilation) checkMandatory() {
	for index := range c.preview.Choices {
		choice := &c.preview.Choices[index]
		if choice.retained() || !choice.Required || slices.Contains(c.input.Binding.Omit.Groups, choice.Group) {
			continue
		}
		choice.fail(Issue{Code: "mandatory_omitted", Severity: SeverityBlocked,
			Message: fmt.Sprintf("%s is mandatory for %s and would be left out (%s)", choice.Workload, choice.Group, strings.Join(choice.Because, ", ")),
			Repairs: []Repair{c.omitGroup(choice.Group)}})
	}
	for _, id := range slices.Sorted(maps.Keys(c.input.Blueprint.Groups)) {
		if slices.Contains(c.input.Binding.Omit.Groups, id) {
			continue
		}
		group := c.input.Blueprint.Groups[id]
		for _, name := range slices.Sorted(maps.Keys(group.CapabilityRequirements)) {
			capability := group.CapabilityRequirements[name]
			met := slices.ContainsFunc(c.preview.Choices, func(choice Choice) bool {
				return choice.retained() && choice.Group == id && capability.offeredBy(choice.Workload, choice.Alternative)
			})
			if capability.Required && !met {
				c.fail(Issue{Code: "mandatory_missing", Severity: SeverityBlocked,
					Message: fmt.Sprintf("%s selects no installable application for its mandatory capability %s", id, name),
					Repairs: []Repair{c.omitGroup(id)}})
			}
		}
	}
}

// author merges what changed for applications the home already runs and adds
// the others through the same service operation that `use-cases add` uses.
func (c *compilation) author() error {
	existing := object(c.spec["workloads"])
	c.rememberSetup()
	for index := range c.preview.Choices {
		choice := &c.preview.Choices[index]
		if entry, present := existing[choice.Workload].(map[string]any); present && choice.retained() {
			c.keepExisting(choice, entry)
		}
	}
	c.releaseUnselected()
	c.preserveSetup()
	candidate, err := c.encode()
	if err != nil {
		return err
	}
	validated, err := c.service.ValidateStackSpec(candidate)
	if err != nil {
		c.fail(authoringIssue("binding_refused", err))
		return nil
	}
	for index := range c.preview.Choices {
		choice := &c.preview.Choices[index]
		if !choice.retained() {
			continue
		}
		if existing[choice.Workload] != nil {
			continue
		}
		if choice.NodeRef == "" || slices.ContainsFunc(choice.Issues, func(issue Issue) bool { return issue.Severity != SeverityEvidence }) {
			continue
		}
		module := alternativeModule(*choice)
		next, err := c.service.MaterializeUseCaseChange(validated.CanonicalStackSpec, choice.Workload, architecturev2.UseCaseChange{
			Alternative: choice.Alternative, NodeRef: choice.NodeRef, Settings: choice.prefs,
			SecretRefs: c.input.Binding.CredentialSlots[choice.Workload],
			Profiles: architecturev2.ModuleProfileOverride{
				ComputeProfile: choice.source.ComputeProfiles[module], AcceleratorProfile: choice.source.AcceleratorProfiles[module],
			},
		}, true)
		if err == nil {
			next, err = c.localize(next, *choice)
		}
		if err != nil {
			issue := authoringIssue("choice_refused", err)
			issue.Repairs = c.leaveOut(*choice)
			choice.fail(issue)
			continue
		}
		validated = next
	}
	c.preview.Candidate, c.preview.CandidateHash = validated.CanonicalStackSpec, validated.SpecHash
	return nil
}

// localize writes the blueprint's role requirement and the setup level where
// it differs from what the application would inherit on this home.
func (c *compilation) localize(current architecturev2.StackSpecValidation, choice Choice) (architecturev2.StackSpecValidation, error) {
	spec, err := decodeObject(current.CanonicalStackSpec)
	if err != nil {
		return current, err
	}
	entry := object(object(spec["workloads"])[choice.Workload])
	object(entry["placement"])["requiresRoles"] = anyList(choice.source.RequiresRoles)
	level := choice.SetupLevel
	inherited := c.inheritedSetup(spec, choice.Group, choice.Workload)
	if level != "" && (level != inherited || c.input.Binding.WorkloadSetupLevels[choice.Workload] != "") {
		entry["bootstrapLevel"] = level
	}
	data, err := encodeCanonical(spec)
	if err != nil {
		return current, err
	}
	return c.service.ValidateStackSpec(data)
}

func (c *compilation) keepExisting(choice *Choice, entry map[string]any) {
	if refs := stringList(object(entry["placement"])["nodeRefs"]); len(refs) == 1 {
		choice.NodeRef = refs[0]
	}
	if entry["alternative"] != choice.Alternative {
		choice.fail(Issue{Code: "alternative_conflict", Severity: SeverityBlocked,
			Message: fmt.Sprintf("this home runs %v for %s and the blueprint selects %s. Replacing it needs a data migration", entry["alternative"], choice.Workload, choice.Alternative),
			Repairs: c.leaveOut(*choice)})
		return
	}
	c.mergeExisting(choice, entry)
}

func (c *compilation) leaveOut(choice Choice) []Repair {
	if choice.Required {
		return []Repair{c.omitGroup(choice.Group)}
	}
	return []Repair{c.withoutSetup(omit("omit_application", "workloads", choice.Workload), []string{choice.Workload})}
}

func (c *compilation) omitGroup(group string) Repair {
	refs := slices.Sorted(maps.Keys(c.input.Blueprint.Groups[group].Workloads))
	return c.withoutSetup(omit("omit_group", "groups", group), refs)
}

func (c *compilation) withoutSetup(repair Repair, refs []string) Repair {
	var withdraw []PatchOp
	for _, ref := range refs {
		if c.input.Binding.WorkloadSetupLevels[ref] != "" {
			withdraw = append(withdraw, PatchOp{Op: "remove", Path: "/workloadSetupLevels/" + pointer(ref)})
		}
	}
	repair.Patch = append(withdraw, repair.Patch...)
	return repair
}

func (c *compilation) encode() ([]byte, error) { return encodeCanonical(c.spec) }

// seededRoleSets are the role sets the kit's own release puts on one node.
func seededRoleSets(kit string) [][]string {
	definition, err := architecturev2.EmbeddedKitDefinition(kit)
	if err != nil {
		return nil
	}
	var sets [][]string
	for _, node := range list(object(object(definition["authoring"])["initialSpec"])["nodes"]) {
		sets = append(sets, uniqueSorted(stringList(object(node)["roles"])))
	}
	return sets
}

func firstShared(left, right []string) string {
	for _, value := range left {
		if slices.Contains(right, value) {
			return value
		}
	}
	return ""
}

func boolOrder(value bool) int {
	if value {
		return 1
	}
	return 0
}
