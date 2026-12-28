package stackblueprint

import (
	"fmt"
	"maps"
	"slices"

	"github.com/kombifyio/stackkits/internal/resolvedplan"
)

// sourceSetup reads the portable group before applying any local repair.
// An add-on inherits the primary's explicit level when it has none of its own.
func (c *compilation) sourceSetup(groupID, ref string, group Group) string {
	primary := c.catalog[groupID].WorkloadRef
	groupLevel := ""
	if parent := group.Workloads[primary].Choice; primary != ref && parent != nil {
		groupLevel = parent.SetupLevel
	}
	return resolvedplan.WorkloadSetupLevel(text(object(c.spec["install"])["mode"]), group.SetupLevel, groupLevel, group.Workloads[ref].Choice.SetupLevel)
}

func (c *compilation) inheritedSetup(spec map[string]any, group, ref string) string {
	install := object(spec["install"])
	primary := c.catalog[group].WorkloadRef
	groupLevel := ""
	if primary != ref {
		groupLevel = text(object(object(spec["workloads"])[primary])["bootstrapLevel"])
	}
	return resolvedplan.WorkloadSetupLevel(text(install["mode"]), text(install["bootstrapLevel"]), groupLevel, "")
}

// The primary is merged first. Snapshot the effective local levels before
// that write, otherwise an add-on looks like this home changed it too.
func (c *compilation) rememberSetup() {
	c.update.levels = map[string]string{}
	workloads := object(c.spec["workloads"])
	for id := range c.input.Blueprint.Groups {
		for ref := range c.input.Blueprint.Groups[id].Workloads {
			if entry := object(workloads[ref]); entry != nil {
				own := text(entry["bootstrapLevel"])
				if own == "" || object(c.spec["install"])["mode"] == "bare" {
					own = c.inheritedSetup(c.spec, id, ref)
				}
				c.update.levels[ref] = own
			}
		}
	}
}

// A changed primary must not silently change a retained local add-on. Pin
// only levels that would otherwise change through inheritance.
func (c *compilation) preserveSetup() {
	workloads := object(c.spec["workloads"])
	for id, group := range c.input.Blueprint.Groups {
		for ref := range group.Workloads {
			before, exists := c.update.levels[ref]
			if !exists || ref == c.catalog[id].WorkloadRef {
				continue
			}
			entry := object(workloads[ref])
			if text(entry["bootstrapLevel"]) != "" {
				continue
			}
			level := before
			if choice := c.choice(ref); choice != nil && !c.update.replaced[ref] {
				level = choice.SetupLevel
			}
			if level != c.inheritedSetup(c.spec, id, ref) {
				entry["bootstrapLevel"] = level
			}
		}
	}
}

// Compare the resolved result with what this home had. New applications
// must also disclose increases above the depth requested by the document.
func (c *compilation) raisesSetup(ref, level, stack string) bool {
	if before, exists := c.update.levels[ref]; exists {
		return setupRank(level) > setupRank(before)
	}
	choice := c.choice(ref)
	if choice == nil || choice.Disposition != "add" {
		return false
	}
	request := c.sourceSetup(choice.Group, ref, c.input.Blueprint.Groups[choice.Group])
	return setupRank(level) > setupRank(stack) || setupRank(level) > setupRank(request)
}

// applySetupChoices only changes the local projection. The original source
// stays immutable for updates and for the approval digest.
func (c *compilation) applySetupChoices() {
	levels := c.input.Binding.WorkloadSetupLevels
	bare := object(c.spec["install"])["mode"] == "bare"
	for _, ref := range slices.Sorted(maps.Keys(levels)) {
		level, choice := levels[ref], c.choice(ref)
		if choice == nil || !choice.retained() || c.update.replaced[ref] || setupRank(level) < 0 || (bare && level != "clean") {
			c.fail(Issue{Code: "setup_override_not_applicable", Severity: SeverityDecision, Message: fmt.Sprintf("the requested setup level %s does not apply to %s on this home", level, ref),
				Repairs: []Repair{{Kind: "withdraw_setup_level", Patch: []PatchOp{{Op: "remove", Path: "/workloadSetupLevels/" + pointer(ref)}}}}})
			continue
		}
		if object(c.spec["workloads"])[ref] != nil || choice.SetupLevel == level {
			continue
		}
		c.preview.Update.Fields = append(c.preview.Update.Fields, MergedField{
			Path: ref + "/setup-level", Incoming: choice.SetupLevel, Result: level, Owner: OwnerHome, Outcome: OutcomeUpdated,
		})
		choice.SetupLevel = level
	}
}

// A repeated binding must not undo an edit made after the last approval.
func (c *compilation) decideSetup(choice *Choice, field *MergedField) bool {
	level := c.input.Binding.WorkloadSetupLevels[choice.Workload]
	if object(c.spec["install"])["mode"] == "bare" {
		return false
	}
	if last := c.input.Lock; last != nil && field.Accepted != nil {
		previous := last.Binding.WorkloadSetupLevels[choice.Workload]
		if previous != "" && (level == "" || level == previous) && field.Home != previous {
			// A repeated repair is not a new decision. Compare a changed
			// source to the level actually accepted before the local edit.
			if field.Incoming != field.Accepted {
				field.Accepted = previous
			}
			field.IgnoredSetupLevel = level
			return false
		}
	}
	if setupRank(level) < 0 {
		return false
	}
	field.Owner, field.Result, field.Outcome = OwnerHome, level, OutcomeKeptLocal
	if level != field.Home {
		field.Outcome = OutcomeUpdated
	}
	return true
}

// setupRepair translates only edits the compiler has evaluated. The binding
// is patched in one step and the next preview checks the entire graph and
// requests consent for any new setup, rights or data sharing.
func (c *compilation) setupRepair(option resolvedplan.SetupResolution, path string) Repair {
	repair := needs(option.Kind, path)
	switch option.Kind {
	case resolvedplan.SetupResolutionRaiseLevel:
		if len(option.Set) == 0 || object(c.spec["install"])["mode"] == "bare" {
			return repair
		}
		levels := maps.Clone(c.input.Binding.WorkloadSetupLevels)
		fill(&levels)
		include := func(ref, level string) bool {
			choice := c.choice(ref)
			if choice == nil || !choice.retained() || c.update.replaced[ref] || setupRank(level) < 0 {
				return false
			}
			levels[ref] = level
			return true
		}
		for _, edit := range option.Set {
			if !include(edit.WorkloadRef, edit.BootstrapLevel) {
				return repair
			}
		}
		// An add-on may inherit a change to its primary application. Name every
		// affected workload, including inherited effects, before asking for consent.
		for _, effect := range option.Effects {
			if _, resident := c.update.levels[effect.WorkloadRef]; resident && c.choice(effect.WorkloadRef) == nil {
				// preserveSetup pins this local add-on. The next preview
				// checks the proposed raise with that choice still in place.
				continue
			}
			if !include(effect.WorkloadRef, effect.To) {
				return repair
			}
		}
		if len(c.input.Binding.WorkloadSetupLevels) == 0 {
			repair.Patch = []PatchOp{add("/workloadSetupLevels", levels)}
		} else {
			for _, ref := range slices.Sorted(maps.Keys(levels)) {
				if levels[ref] != c.input.Binding.WorkloadSetupLevels[ref] {
					repair.Patch = append(repair.Patch, add("/workloadSetupLevels/"+pointer(ref), levels[ref]))
				}
			}
		}
	case resolvedplan.SetupResolutionDropWorkloads:
		var ops []PatchOp
		for _, ref := range option.RemoveWorkloads {
			choice := c.choice(ref)
			if choice == nil || choice.Required || choice.Disposition != "add" {
				return repair
			}
			if c.input.Binding.WorkloadSetupLevels[ref] != "" {
				ops = append(ops, PatchOp{Op: "remove", Path: "/workloadSetupLevels/" + pointer(ref)})
			}
			ops = append(ops, add("/omit/workloads/-", ref))
		}
		repair.Patch = ops
	}
	return repair
}
