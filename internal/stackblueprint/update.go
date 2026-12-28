package stackblueprint

import (
	"fmt"
	"maps"
	"reflect"
	"slices"
	"strings"

	"github.com/kombifyio/stackkits/internal/resolvedplan"
)

// Who decided a value, and what an import does with it.
const (
	OwnerBlueprint = "blueprint"
	OwnerHome      = "home"

	OutcomeUnchanged = "unchanged"
	OutcomeUpdated   = "updated"
	OutcomeKeptLocal = "kept-local"
	OutcomeReleased  = "released" // the new version no longer names it; it stays
	OutcomeConflict  = "conflict"
)

// removedFromHome explains an omission the lock must not record as one: the
// accepted application stays the ancestor of the household's own removal.
const removedFromHome = "removed from this home"

// SourceRef identifies one blueprint without repeating it.
type SourceRef struct {
	Version       string `json:"version"` // format version of the document
	Digest        string `json:"digest"`
	CatalogDigest string `json:"catalogDigest"`
}

func sourceRef(document Blueprint) (SourceRef, error) {
	digest, err := resolvedplan.CanonicalSHA256(document)
	return SourceRef{Version: document.APIVersion, Digest: digest, CatalogDigest: document.CatalogDigest}, err
}

// Update explains an import as a comparison of the accepted blueprint, this
// home and the incoming blueprint, all stated in this release's catalog.
type Update struct {
	Source     SourceRef       `json:"source"`
	Previous   *SourceRef      `json:"previous,omitempty"`
	Migrations []MigrationNote `json:"migrations"`
	Fields     []MergedField   `json:"fields"`
}

// materializedDefaults records which implicit source values this import
// made explicit. Removing one later chooses the home's own default, even
// when the next import crosses another catalog boundary.
func (u Update) materializedDefaults() []string {
	var paths []string
	for _, note := range u.Migrations {
		if note.Document == "blueprint" && note.Kind == "freeze-default" {
			paths = append(paths, note.From)
		}
	}
	slices.Sort(paths)
	return slices.Compact(paths)
}

// MergedField is one portable value of an application this home already has.
// An absent side has no value. From lists the earlier paths, oldest first.
type MergedField struct {
	Path              string   `json:"path"`
	From              []string `json:"from,omitempty"`
	Accepted          any      `json:"accepted,omitempty"`
	Home              any      `json:"home,omitempty"`
	Incoming          any      `json:"incoming,omitempty"`
	Result            any      `json:"result,omitempty"`
	Owner             string   `json:"owner"`
	Outcome           string   `json:"outcome"`
	IgnoredSetupLevel string   `json:"ignoredSetupLevel,omitempty"`
}

// reconciliation is the update state of one compilation.
type reconciliation struct {
	source   Blueprint  // the incoming document as it was read
	ancestor *Blueprint // the accepted one, in this release's catalog
	from     map[string][]string
	frozen   map[string]bool
	replaced map[string]bool   // applications the household replaced locally
	levels   map[string]string // local setup levels before any change
}

// openSource restates the incoming blueprint in this release's catalog. The
// approval keeps binding the document as it was read.
func (c *compilation) openSource() error {
	source, err := sourceRef(c.input.Blueprint)
	if err != nil {
		return err
	}
	c.update = reconciliation{source: c.input.Blueprint, from: map[string][]string{}, frozen: map[string]bool{}, replaced: map[string]bool{}}
	c.preview.Update = Update{Source: source, Migrations: []MigrationNote{}, Fields: []MergedField{}}
	migrated, t, err := c.migrateDocument(c.input.Blueprint, "blueprint", c.input.Binding.Omit)
	if err != nil {
		return err
	}
	c.input.Blueprint = migrated
	c.settle(t, true)
	return nil
}

// settle takes over what a translation found. A retirement matters where a
// value would be lost, not in the accepted version the home has moved on from.
func (c *compilation) settle(t *translation, decide bool) {
	c.preview.Update.Migrations = append(c.preview.Update.Migrations, t.notes...)
	c.preview.Issues = append(c.preview.Issues, t.issues...)
	for ref, from := range t.from {
		if len(c.update.from[ref]) < len(from) {
			c.update.from[ref] = from
		}
	}
	for _, ended := range t.retired {
		repeated := slices.ContainsFunc(c.preview.Issues, func(issue Issue) bool { return issue.Code == ended.issue.Code && issue.Axis == ended.issue.Axis })
		if decide && !repeated && (ended.consent == "" || !slices.Contains(c.input.Binding.Consents, ended.consent)) {
			c.fail(ended.issue)
		}
	}
}

// openAncestor brings the accepted blueprint and this home's own choices to
// the same catalog as the incoming one. Only then are the three comparable.
func (c *compilation) openAncestor() error {
	if c.preview.NewHome {
		return nil
	}
	steps, lock := c.migrations, c.input.Lock
	if lock != nil {
		previous := lock.Source.SourceRef
		c.preview.Update.Previous = &previous
		omissions := lock.Binding.Omit
		omissions.Groups = append(slices.Clone(omissions.Groups), c.input.Binding.Omit.Groups...)
		omissions.Workloads = append(slices.Clone(omissions.Workloads), c.input.Binding.Omit.Workloads...)
		omissions.Preferences = append(slices.Clone(omissions.Preferences), c.input.Binding.Omit.Preferences...)
		migrated, t, err := c.migrateDocument(lock.Source.Document, "accepted", omissions)
		if err != nil {
			return err
		}
		c.settle(t, false)
		// The ancestor can influence the merge as much as the new file.
		// A recognized digest alone cannot authorize different release facts.
		if !c.blocked() {
			if err := c.checkCatalogFacts(migrated, "accepted"); err != nil {
				return err
			}
		}
		c.update.ancestor = &migrated
		var listed bool
		steps, listed = c.migrationsFrom(lock.CatalogDigest)
		if !listed {
			c.fail(Issue{Code: "catalog_mismatch", Severity: SeverityBlocked,
				Message: "the installed choices use a catalog this release cannot migrate",
				Repairs: []Repair{needs("use_matching_release", "catalogDigest="+lock.CatalogDigest)}})
			return nil
		}
		// Once the home has crossed this transition, removing a stored
		// value is a local choice to use today's default.
		if len(steps) != 0 {
			for ref := range t.frozen {
				group, _, _ := strings.Cut(ref, "/")
				alreadyStored := slices.Contains(lock.MaterializedDefaults, ref) || slices.ContainsFunc(t.from[ref], func(id string) bool {
					return slices.Contains(lock.MaterializedDefaults, group+"/"+id)
				})
				if !alreadyStored {
					c.update.frozen[ref] = true
				}
			}
		}
	}
	c.migrateHome(steps)
	return nil
}

// migrateHome renames the home's own settings. Its applications and their data
// stay: a retired one in use needs a migration of its own.
func (c *compilation) migrateHome(steps []Migration) {
	workloads := object(c.spec["workloads"])
	t := newTranslation("home", steps, Omissions{})
	for _, id := range slices.Sorted(maps.Keys(c.catalog)) {
		for _, step := range steps {
			for _, rule := range step.Retire {
				entry := object(workloads[rule.Workload])
				if rule.Group == id && rule.Workload != "" && len(entry) > 0 && (rule.Alternative == "" || entry["alternative"] == rule.Alternative) {
					t.unresolved("retired_in_use", fmt.Sprintf("this home runs %s %s, which this release no longer offers. Its data needs a migration of its own", rule.Workload, text(entry["alternative"])),
						needs("migrate_application", "workloads."+rule.Workload))
				}
			}
		}
		stored := object(object(workloads[c.catalog[id].WorkloadRef])["settings"])
		if len(stored) == 0 || len(steps) == 0 {
			continue
		}
		values := map[string]setting{}
		for key, value := range stored {
			values[key] = setting{value: value, recorded: true}
		}
		t.settings(id, values)
		clear(stored)
		for key, value := range values {
			stored[key] = value.value
		}
	}
	c.settle(t, true)
}

// acceptedChoice is what this home accepted for one application, if anything.
func (c *compilation) acceptedChoice(group, ref string) *WorkloadChoice {
	if c.update.ancestor == nil || slices.Contains(c.input.Lock.Omitted, ref) {
		return nil
	}
	return c.update.ancestor.Groups[group].Workloads[ref].Choice
}

// reconcileSelection keeps an application the household removed or replaced
// since it accepted the blueprint. It runs before the dependency checks.
func (c *compilation) reconcileSelection(choice *Choice, workload Workload) {
	accepted := c.acceptedChoice(choice.Group, choice.Workload)
	if !choice.retained() || accepted == nil {
		return
	}
	entry, present := object(c.spec["workloads"])[choice.Workload].(map[string]any)
	local := text(entry["alternative"])
	field := MergedField{Path: choice.Workload + "/alternative", Accepted: accepted.Alternative, Incoming: choice.Alternative, Owner: OwnerHome, Outcome: OutcomeKeptLocal}
	switch {
	case !present:
		choice.omit(removedFromHome)
	case local != choice.Alternative && choice.Alternative == accepted.Alternative && workload.Alternatives[local].Realization == "install":
		field.Home, field.Result = local, local
		choice.Alternative, choice.modules = local, slices.Sorted(maps.Keys(workload.Alternatives[local].Modules))
		c.update.replaced[choice.Workload] = true
	default:
		return
	}
	c.preview.Update.Fields = append(c.preview.Update.Fields, field)
}

// portable lists the values an import writes for one application, by the path
// below it. Absent settings have no entry.
func (c *compilation) portable(groupID string, group Group, ref, module string, preferences map[string]any) map[string]any {
	workload := group.Workloads[ref]
	choice := workload.Choice
	level := c.sourceSetup(groupID, ref, group)
	values := map[string]any{"setup-level": level, "required-roles": strings.Join(sortedIDs(choice.RequiresRoles), "+")}
	size := choice.ComputeProfiles[module]
	if size == "" {
		size = workload.Alternatives[choice.Alternative].Modules[module].DefaultComputeProfile
	}
	values["compute-profile"], values["accelerator-profile"] = size, choice.AcceleratorProfiles[module]
	for id, value := range preferences {
		values["settings/"+id] = value
	}
	return values
}

// home reads the same values from the native StackSpec.
func (c *compilation) home(entry map[string]any, ref, module string, defaultSize string) (values map[string]any, stored map[string]bool) {
	native := object(object(c.spec["modules"])[module])
	level, size, accelerator := c.update.levels[ref], text(native["computeProfile"]), text(native["acceleratorProfile"])
	stored = map[string]bool{"setup-level": true, "required-roles": true, "compute-profile": size != "", "accelerator-profile": true}
	if size == "" {
		size = defaultSize
	}
	values = map[string]any{
		"setup-level": level, "compute-profile": size, "accelerator-profile": accelerator,
		"required-roles": strings.Join(uniqueSorted(stringList(object(entry["placement"])["requiresRoles"])), "+"),
	}
	for id, value := range object(entry["settings"]) {
		values["settings/"+id], stored["settings/"+id] = value, true
	}
	return values, stored
}

// mergeExisting compares accepted, home and incoming per value and writes only
// what the blueprint changed and the household did not.
func (c *compilation) mergeExisting(choice *Choice, entry map[string]any) {
	choice.Disposition = "unchanged"
	if c.update.replaced[choice.Workload] {
		choice.Disposition = OutcomeKeptLocal
		return
	}
	group, module := c.input.Blueprint.Groups[choice.Group], alternativeModule(*choice)
	incoming := c.portable(choice.Group, group, choice.Workload, module, choice.prefs)
	workload := group.Workloads[choice.Workload]
	home, stored := c.home(entry, choice.Workload, module, workload.Alternatives[choice.Alternative].Modules[module].DefaultComputeProfile)
	accepted := map[string]any{}
	base := c.acceptedChoice(choice.Group, choice.Workload)
	if base != nil && base.Alternative != choice.Alternative {
		base = nil // both sides moved to this application on their own
	}
	if base != nil {
		accepted = c.portable(choice.Group, c.update.ancestor.Groups[choice.Group], choice.Workload, module, c.acceptedPreferences(choice, *base))
	}
	keys := maps.Clone(incoming)
	maps.Copy(keys, accepted)
	// Local changes matter even when both documents left a setting at
	// its default. Only compare values in the portable catalog vocabulary.
	if choice.Workload == c.catalog[choice.Group].WorkloadRef {
		for id, setting := range group.Configuration {
			key := "settings/" + id
			value, present := home[key]
			if !present || !setting.accepts(value) || choice.accelerated(value) {
				continue
			}
			if name, ok := value.(string); ok {
				option := setting.Options[name]
				if option.RequiresAccelerator || option.Realization != "install" {
					continue
				}
			} else if setting.Realization != "install" {
				continue
			}
			keys[key] = value
		}
	}
	for _, key := range slices.Sorted(maps.Keys(keys)) {
		id, isSetting := strings.CutPrefix(key, "settings/")
		ref := choice.Workload + "/" + key
		if isSetting {
			ref = choice.Group + "/" + id
			if slices.Contains(c.input.Binding.Omit.Preferences, ref) {
				continue
			}
			// Leaving a setting out and stating its default mean the same.
			sides := []map[string]any{home, incoming}
			if base != nil {
				sides = append(sides, accepted)
			}
			for _, side := range sides {
				if _, stated := side[key]; !stated {
					side[key] = group.Configuration[id].Default
				}
			}
		}
		field := MergedField{Path: choice.Workload + "/" + key, Accepted: accepted[key], Home: home[key], Incoming: incoming[key]}
		if isSetting {
			for _, earlier := range c.provenance(ref) {
				field.From = append(field.From, choice.Workload+"/settings/"+earlier)
			}
		}
		// Nobody chose a default the accepted version froze. The home still
		// means it, even though its StackSpec never had to say so.
		inherited := !stored[key] && base != nil && c.update.frozen[ref]
		if inherited {
			field.Home = field.Accepted
		}
		if key != "setup-level" || !c.decideSetup(choice, &field) {
			c.decide(choice, &field, base != nil)
		}
		if key == "setup-level" {
			choice.SetupLevel = text(field.Result)
		}
		if field.Outcome == OutcomeUpdated || inherited && field.Result != nil {
			c.write(choice, module, key, field.Result)
			choice.Disposition = OutcomeUpdated
		} else if field.Owner == OwnerHome && choice.Disposition == "unchanged" {
			choice.Disposition = OutcomeKeptLocal
		}
		c.preview.Update.Fields = append(c.preview.Update.Fields, field)
	}
}

func (c *compilation) acceptedPreferences(choice *Choice, base WorkloadChoice) map[string]any {
	if choice.Workload != c.catalog[choice.Group].WorkloadRef {
		return nil
	}
	preferences := maps.Clone(c.update.ancestor.Groups[choice.Group].Preferences)
	was := Choice{source: base}
	maps.DeleteFunc(preferences, func(id string, value any) bool {
		return was.accelerated(value) || slices.Contains(c.input.Lock.Binding.Omit.Preferences, choice.Group+"/"+id)
	})
	return preferences
}

func (c *compilation) decide(choice *Choice, field *MergedField, tracked bool) {
	settle := func(owner, outcome string, result any) {
		field.Owner, field.Outcome, field.Result = owner, outcome, result
	}
	switch {
	case reflect.DeepEqual(field.Home, field.Incoming):
		settle(OwnerBlueprint, OutcomeUnchanged, field.Home)
	case !tracked, reflect.DeepEqual(field.Incoming, field.Accepted):
		settle(OwnerHome, OutcomeKeptLocal, field.Home)
	case reflect.DeepEqual(field.Home, field.Accepted):
		settle(OwnerBlueprint, OutcomeUpdated, field.Incoming)
	default:
		// Both values are part of the decision, so it never settles a later one.
		subject := fmt.Sprintf(":%s:%s:%s", field.Path, spoken(field.Home), spoken(field.Incoming))
		keep, take := "keep-home"+subject, "take-blueprint"+subject
		kept, taken := slices.Contains(c.input.Binding.Consents, keep), slices.Contains(c.input.Binding.Consents, take)
		switch {
		case kept && !taken:
			settle(OwnerHome, OutcomeKeptLocal, field.Home)
		case taken && !kept:
			settle(OwnerBlueprint, OutcomeUpdated, field.Incoming)
		default:
			settle(OwnerHome, OutcomeConflict, field.Home)
			choice.fail(Issue{Code: "merge_conflict", Severity: SeverityDecision, Axis: field.Path,
				Message: fmt.Sprintf("%s was %s. This home changed it to %s and the blueprint to %s", field.Path, spoken(field.Accepted), spoken(field.Home), spoken(field.Incoming)),
				Repairs: []Repair{
					{Kind: "keep_home", Patch: []PatchOp{add("/consents/-", keep)}},
					{Kind: "take_blueprint", Patch: []PatchOp{add("/consents/-", take)}},
				}})
		}
	}
}

func spoken(value any) string {
	if value == nil || value == "" {
		return "unset"
	}
	if _, nested := value.(map[string]any); nested {
		return "local-value"
	}
	return strings.Join(strings.Fields(fmt.Sprint(value)), "_")
}

func (c *compilation) write(choice *Choice, module, key string, value any) {
	ref := choice.Workload
	entry := object(object(c.spec["workloads"])[ref])
	put := func(target map[string]any, name string) {
		if value == nil || value == "" {
			delete(target, name)
		} else {
			target[name] = value
		}
	}
	child := func(parent map[string]any, name string) map[string]any {
		if object(parent[name]) == nil {
			parent[name] = map[string]any{}
		}
		return object(parent[name])
	}
	switch key {
	case "setup-level":
		if value == c.inheritedSetup(c.spec, choice.Group, ref) && c.input.Binding.WorkloadSetupLevels[ref] == "" {
			value = nil
		}
		put(entry, "bootstrapLevel")
	case "required-roles":
		child(entry, "placement")["requiresRoles"] = anyList(strings.FieldsFunc(text(value), func(r rune) bool { return r == '+' }))
	case "compute-profile":
		put(child(child(c.spec, "modules"), module), "computeProfile")
	case "accelerator-profile":
		put(child(child(c.spec, "modules"), module), "acceleratorProfile")
	default:
		put(child(entry, "settings"), strings.TrimPrefix(key, "settings/"))
	}
}

// provenance lists the earlier IDs of one setting, including the ones an
// earlier import already recorded in the lock.
func (c *compilation) provenance(ref string) []string {
	from := c.update.from[ref]
	if c.input.Lock == nil {
		return from
	}
	group, id, _ := strings.Cut(ref, "/")
	oldest := id
	if len(from) > 0 {
		oldest = from[0]
	}
	path := c.catalog[group].WorkloadRef + "/settings/"
	for _, override := range c.input.Lock.Overrides {
		if override.Path == path+oldest {
			earlier := make([]string, len(override.From))
			for index, value := range override.From {
				earlier[index] = strings.TrimPrefix(value, path)
			}
			return append(earlier, from...)
		}
	}
	return from
}

// releaseUnselected names the applications the new version no longer selects. An import
// never removes them; they belong to the household from now on.
func (c *compilation) releaseUnselected() {
	if c.update.ancestor == nil {
		return
	}
	existing := object(c.spec["workloads"])
	for _, id := range slices.Sorted(maps.Keys(c.update.ancestor.Groups)) {
		if slices.Contains(c.input.Binding.Omit.Groups, id) {
			continue
		}
		for _, ref := range slices.Sorted(maps.Keys(c.update.ancestor.Groups[id].Workloads)) {
			entry, present := existing[ref].(map[string]any)
			if accepted := c.acceptedChoice(id, ref); accepted != nil && present && c.input.Blueprint.Groups[id].Workloads[ref].Choice == nil {
				c.preview.Update.Fields = append(c.preview.Update.Fields, MergedField{Path: ref + "/alternative", Accepted: accepted.Alternative,
					Home: entry["alternative"], Result: entry["alternative"], Owner: OwnerHome, Outcome: OutcomeReleased})
			}
		}
	}
}
