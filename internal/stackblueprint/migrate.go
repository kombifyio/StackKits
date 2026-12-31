package stackblueprint

import (
	"fmt"
	"maps"
	"reflect"
	"regexp"
	"slices"

	"github.com/kombifyio/stackkits/internal/usecasecatalog"
)

// Migration is one release-owned step between two released catalogs. From is
// its supported range: the exact catalog digests this step reads. Steps are
// ordered oldest first. A document enters at the step that names its catalog
// and runs through every later one, so the last step always ends at the catalog
// this release embeds.
type Migration struct {
	From     []string
	Rename   []SettingRename
	Split    []SettingSplit
	Retire   []Retirement
	Installs []InstalledSetting
}

// InstalledSetting is a setting every catalog of the step only recorded and
// this release installs. Its value and its default keep their meaning.
type InstalledSetting struct{ Group, Setting string }

// SettingRename keeps the meaning and the value under another ID.
type SettingRename struct{ Group, From, To string }

// SettingSplit states for every old value what each new setting becomes. A
// value the release does not map is unresolved and stops the import.
type SettingSplit struct {
	Group, From string
	Into        map[any]map[string]any
}

// Retirement ends one setting, one application or one alternative of it.
// Substitute names the alternative a new installation would get instead.
type Retirement struct {
	Group, Setting                    string
	Workload, Alternative, Substitute string
}

// The two projections differ in the automation choices they offer. Files
// using their shared vocabulary can cross that boundary after full group
// validation. A new destination must review its incoming migrations, never
// silently inherit today's no-op translations.
func releaseMigrations(current string) []Migration {
	const (
		full   = "sha256:d235aaaea070a8db104a325d4cb7f077c65a851b76fdf6bb66ecc87e44676a1c"
		public = "sha256:e65c7cd5e46b826119c908c9646f97857d798a06e65579c65ea14a91252b7280"
	)
	var other string
	switch current {
	case full:
		other = public
	case public:
		other = full
	default:
		return nil
	}
	return []Migration{{From: []string{
		"sha256:cb370e943b3df298499086ee2b0489c13198960c9fb16344c150602b11125fd7", // through 0.72.4
		"sha256:d4b0f7fdc133beba39622e38178a4d80d60195bc2fc0fd1b4d29e6bd4ae87db1", // public 0.72.2 export
		"sha256:ea5044a8c9a6eb6a8d63828b185f4f201009bd007350e86f133c57503ce0484a", // 0.72.5
		"sha256:c8952955bac63e928a573206612e3ea9504d7644ff55df24ebaa083c7a4526d3", // 0.72.6–0.72.7
		"sha256:3a1657b2d3c821259323f44ffcfaf36a7347178cdd810f1123e6a0991b8a56a4", // public projection before named profiles
		// Adding the planned Property intent and Paperwork profile changed
		// the picker digest. All earlier profiles and installable choices
		// are unchanged in their respective projections.
		"sha256:bcfefd854a2687c3d3640db57cdd0badc636684985b310c3fd181836ae99f44d", // 0.72.8–0.72.12
		"sha256:8beab469a555046da6713e012f2b83e8f385f352ac3eb5b4974ed098a6322fbd", // corresponding public projection
		// These releases used the complete execution catalog as part of the
		// portable identity. Provider and image changes left the choices intact.
		// Recheck every submitted group against the recipient's own projection.
		"sha256:3c880f0839a85d1b4ab21996b269381560d4e8bea10a6a64e481650c0126ee47", // 0.72.13–0.72.16
		"sha256:5e6bd04560a913c5199cc7bf5e90d8e331f51f2bfa63f8d42847725061583985", // corresponding public projection
		"sha256:b02bb6e92d2541de1a354ba150b13a1d9992386e51d118f3bdc10f6b7b928dfe", // 0.72.17–0.72.21
		"sha256:5a0352da83f4696117526f61c56eb0deb36e79a701bbacc6f6699f84bade7ecb", // signed public 0.72.18
		"sha256:2450a04db3e5ee0ddd92b995a55dec4228bfc956e4bb4a407731a3d4e9abf7f4", // from 0.72.22 before the split
		"sha256:a91f1a2808871cee5285d1950494078c01fa6fbc4f66f4b7e4a9856d2c8ec163", // corresponding public projection
		"sha256:4aec4e25de8ebb4c88cfb5bb53e39e84047d2628b4a1f0c9644c7697687a6118", // before photo recognition and vault sign-up installed
		"sha256:771f9b2c8648d0dcfd5270f56c1ac06399e001eb3f261873a46a4a433976be40", // corresponding public projection
	}, Installs: []InstalledSetting{{"photos", "machine-learning"}, {"vault", "open-signups"}}}, {
		// A separate disk was only a recorded wish: it moved no data and no
		// home could accept it. A file loses nothing without the question.
		From: []string{
			"sha256:dac40a4f42b2a963048b4356c8b67ae9434ff45dcb1d736f3feca5719ab12f97", // through 0.72.55
			"sha256:468f449b09a203536a989b99c877d736f28e4e818a822c57789b0e69ddeeb8a7", // corresponding public projection
		},
		Retire: []Retirement{
			{Group: "photos", Setting: "library-volume"},
			{Group: "files", Setting: "library-volume"},
			{Group: "media", Setting: "library-volume"},
		},
	}, {From: []string{other}}}
}

var catalogDigest = regexp.MustCompile(`^sha256:[a-f0-9]{64}$`)

// VerifyCatalogMigrations checks the actual embedded projection during
// contract proof. Both the full and public packages must have a reviewed
// reading range, even when only one projection gained a new choice.
func VerifyCatalogMigrations(release string) error {
	p, err := NewPreviewer(release)
	if err != nil {
		return err
	}
	if len(p.migrations) == 0 {
		return fmt.Errorf("review blueprint migrations for the new portable catalog %s", p.digest)
	}
	return nil
}

// WithMigrations returns a previewer with the given table. It refuses a table
// that leaves the reading of any document open.
func (p *Previewer) WithMigrations(table []Migration) (*Previewer, error) {
	seen := map[string]bool{p.digest: true}
	for index, step := range table {
		if len(step.From) == 0 {
			return nil, fmt.Errorf("blueprint migration %d names no catalog it reads", index)
		}
		for _, digest := range step.From {
			if !catalogDigest.MatchString(digest) || seen[digest] {
				return nil, fmt.Errorf("blueprint migration %d has an invalid, repeated or current catalog digest", index)
			}
			seen[digest] = true
		}
		sources := map[string]bool{}
		retire := func(group, id string) error {
			entry, known := p.catalog[group]
			current := slices.ContainsFunc(entry.Settings, func(setting usecasecatalog.Setting) bool { return setting.ID == id })
			if !known || id == "" || current || sources[group+"/"+id] {
				return fmt.Errorf("blueprint migration %d cannot retire %s/%s: it is unknown, repeated or still released", index, group, id)
			}
			sources[group+"/"+id] = true
			return nil
		}
		for _, rule := range step.Installs {
			if !slices.ContainsFunc(p.catalog[rule.Group].Settings, func(setting usecasecatalog.Setting) bool {
				return setting.ID == rule.Setting && setting.Realization == "install"
			}) {
				return nil, fmt.Errorf("blueprint migration %d names %s/%s, which this release does not install", index, rule.Group, rule.Setting)
			}
		}
		for _, rule := range step.Rename {
			if err := retire(rule.Group, rule.From); err != nil {
				return nil, err
			}
		}
		for _, rule := range step.Split {
			if err := retire(rule.Group, rule.From); err != nil {
				return nil, err
			}
		}
		for _, rule := range step.Retire {
			if (rule.Setting == "") == (rule.Workload == "") || rule.Substitute != "" && rule.Alternative == "" {
				return nil, fmt.Errorf("blueprint migration %d has an incomplete retirement in %s", index, rule.Group)
			}
			if rule.Setting != "" {
				if err := retire(rule.Group, rule.Setting); err != nil {
					return nil, err
				}
			}
		}
	}
	next := *p
	next.migrations = table
	return &next, nil
}

func (p *Previewer) migrationsFrom(digest string) ([]Migration, bool) {
	if digest == p.digest {
		return nil, true
	}
	for index, step := range p.migrations {
		if slices.Contains(step.From, digest) {
			return p.migrations[index:], true
		}
	}
	return nil, false
}

// MigrationNote is one translation a document went through.
type MigrationNote struct {
	Document string   `json:"document"` // blueprint, accepted or home
	Kind     string   `json:"kind"`     // rename, split, retire, substitute or freeze-default
	From     string   `json:"from"`
	To       []string `json:"to"`
}

// setting is one portable value on its way through the steps. A value that is
// not recorded is the default its catalog had, which stays frozen.
type setting struct {
	value    any
	recorded bool
	from     []string // earlier IDs, oldest first
}

// retired is a choice the release ended. With a consent the household can
// accept the consequence, without one only an omission settles it.
type retired struct {
	issue   Issue
	consent string
}

type translation struct {
	document string
	steps    []Migration
	omit     Omissions
	notes    []MigrationNote
	issues   []Issue
	retired  []retired
	from     map[string][]string // group/setting to its earlier IDs
	frozen   map[string]bool     // group/setting or workload/compute-profile
}

func newTranslation(document string, steps []Migration, omit Omissions) *translation {
	return &translation{document: document, steps: steps, omit: omit, from: map[string][]string{}, frozen: map[string]bool{}}
}

func (t *translation) note(kind, from string, to ...string) {
	t.notes = append(t.notes, MigrationNote{Document: t.document, Kind: kind, From: from, To: append([]string{}, to...)})
}

func (t *translation) unresolved(code, message string, repairs ...Repair) {
	t.issues = append(t.issues, Issue{Code: code, Severity: SeverityBlocked, Message: t.document + ": " + message, Repairs: append([]Repair{}, repairs...)})
}

func (t *translation) retire(ref, consent, severity, message string, repairs ...Repair) {
	issue := Issue{Code: "retired_choice", Severity: severity, Message: message, Axis: ref, Repairs: append([]Repair{}, repairs...)}
	if consent != "" {
		issue.Repairs = append([]Repair{{Kind: "consent", Patch: []PatchOp{add("/consents/-", consent)}}}, issue.Repairs...)
	}
	t.retired = append(t.retired, retired{issue: issue, consent: consent})
}

func (t *translation) settingRepair(ref string) Repair {
	if t.document == "home" {
		return needs("resolve_local_setting", ref)
	}
	return omit("omit_preference", "preferences", ref)
}

// put stores a translated value. Two recorded values for one setting are only
// compatible when they are equal.
func (t *translation) put(group string, values map[string]setting, id string, incoming setting) {
	present, exists := values[id]
	switch {
	case !exists, !present.recorded && incoming.recorded:
		values[id] = incoming
	case present.recorded && !incoming.recorded:
	case reflect.DeepEqual(present.value, incoming.value):
		present.from = incoming.from
		values[id] = present
	default:
		t.unresolved("migration_ambiguous", fmt.Sprintf("%s/%s holds %v and its earlier setting %s holds %v", group, id, present.value, incoming.from[len(incoming.from)-1], incoming.value),
			t.settingRepair(group+"/"+id))
	}
}

// settings runs one group's values through the steps, in place.
func (t *translation) settings(group string, values map[string]setting) {
	ref := func(id string) string { return group + "/" + id }
	dropOmitted := func() {
		maps.DeleteFunc(values, func(id string, _ setting) bool { return slices.Contains(t.omit.Preferences, ref(id)) })
	}
	for _, step := range t.steps {
		dropOmitted()
		for _, rule := range step.Rename {
			old, exists := values[rule.From]
			if rule.Group != group || !exists {
				continue
			}
			delete(values, rule.From)
			old.from = append(slices.Clone(old.from), rule.From)
			t.note("rename", ref(rule.From), ref(rule.To))
			t.put(group, values, rule.To, old)
		}
		for _, rule := range step.Split {
			if rule.Group == group {
				t.split(values, rule)
			}
		}
		for _, rule := range step.Retire {
			old, exists := values[rule.Setting]
			if rule.Group != group || rule.Setting == "" || !exists {
				continue
			}
			delete(values, rule.Setting)
			if old.recorded {
				t.note("retire", ref(rule.Setting))
				t.retire(ref(rule.Setting), "retire:"+ref(rule.Setting), SeverityDecision, fmt.Sprintf("this release no longer offers %s. Its value %v would be dropped", ref(rule.Setting), old.value))
			}
		}
	}
	dropOmitted()
	for id, value := range values {
		if len(value.from) > 0 {
			t.from[ref(id)] = value.from
		}
	}
}

func (t *translation) split(values map[string]setting, rule SettingSplit) {
	old, exists := values[rule.From]
	if !exists {
		return
	}
	source := rule.Group + "/" + rule.From
	var parts map[string]any
	switch old.value.(type) {
	case bool, string:
		parts = rule.Into[old.value]
	}
	delete(values, rule.From)
	if len(parts) == 0 {
		t.unresolved("split_unresolved", fmt.Sprintf("%s was split and this release does not say what %v becomes", source, old.value), t.settingRepair(source))
		return
	}
	targets := slices.Sorted(maps.Keys(parts))
	refs := make([]string, len(targets))
	for index, id := range targets {
		refs[index] = rule.Group + "/" + id
		t.put(rule.Group, values, id, setting{value: parts[id], recorded: old.recorded, from: append(slices.Clone(old.from), rule.From)})
	}
	t.note("split", source, refs...)
}

// migrateDocument restates a blueprint in this release's catalog. The source is
// never changed. A document cannot attest its own compatibility.
func (p *Previewer) migrateDocument(source Blueprint, name string, omissions Omissions) (Blueprint, *translation, error) {
	steps, listed := p.migrationsFrom(source.CatalogDigest)
	t := newTranslation(name, steps, omissions)
	if source.CatalogDigest == p.digest {
		return source, t, nil
	}
	result := source
	result.CatalogDigest = p.digest
	if !listed {
		t.unresolved("catalog_mismatch", "this release has no migration from the source catalog",
			needs("use_matching_release", "catalogDigest="+source.CatalogDigest))
		return result, t, nil
	}
	if len(steps) == 1 && len(steps[0].Rename)+len(steps[0].Split)+len(steps[0].Retire) == 0 {
		// The catalog is restated only after the caller validates its facts.
		result.Groups = installedSettings(source.Groups, steps[0].Installs)
		return result, t, nil
	}
	result.Groups = map[string]Group{}
	for _, id := range slices.Sorted(maps.Keys(source.Groups)) {
		issues, ended, notes := len(t.issues), len(t.retired), len(t.notes)
		group, retained, err := p.migrateGroup(t, id, source.Groups[id])
		if err != nil {
			return Blueprint{}, nil, err
		}
		if slices.Contains(omissions.Groups, id) && (len(t.issues) > issues || len(t.retired) > ended) {
			t.issues, t.retired, t.notes = t.issues[:issues], t.retired[:ended], t.notes[:notes]
			continue
		}
		if retained {
			result.Groups[id] = group
		}
	}
	return result, t, nil
}

// installedSettings restates the one fact that changed about a setting the
// source catalog recorded. Every other fact stays as the document states it, so
// the caller still refuses a document that differs from its catalog.
func installedSettings(source map[string]Group, installs []InstalledSetting) map[string]Group {
	groups := maps.Clone(source)
	for _, rule := range installs {
		group, known := groups[rule.Group]
		setting, stated := group.Configuration[rule.Setting]
		if !known || !stated || setting.Realization != "recorded" {
			continue
		}
		setting.Realization = "install"
		group.Configuration = maps.Clone(group.Configuration)
		group.Configuration[rule.Setting] = setting
		groups[rule.Group] = group
	}
	return groups
}

func (p *Previewer) migrateGroup(t *translation, id string, source Group) (Group, bool, error) {
	omitGroup := omit("omit_group", "groups", id)
	entry, known := p.catalog[id]
	if !known {
		t.unresolved("unsupported_transition", "this release has no use case "+id, omitGroup)
		return Group{}, false, nil
	}
	// Selections first: they decide which modules carry a profile.
	target := Group{SetupLevel: source.SetupLevel, Workloads: map[string]Workload{}, Preferences: map[string]any{}}
	for _, ref := range slices.Sorted(maps.Keys(source.Workloads)) {
		workload := source.Workloads[ref]
		if workload.Choice == nil {
			continue
		}
		if choice, retained := t.selection(id, ref, workload, entry); retained {
			target.Workloads[ref] = choice
		}
	}
	if len(target.Workloads) == 0 {
		return Group{}, false, nil
	}
	current, _, err := projectGroup(entry, intentOf(target, entry.WorkloadRef), source.SetupLevel)
	if err != nil {
		t.unresolved("unsupported_transition", err.Error(), omitGroup)
		return Group{}, false, nil // Reported as an unresolved choice.
	}
	for _, ref := range slices.Sorted(maps.Keys(target.Workloads)) {
		t.freezeProfiles(id, ref, source.Workloads[ref], target.Workloads[ref], current.Workloads[ref])
	}
	t.preferences(id, source, target, current)
	result, retained, err := projectGroup(entry, intentOf(target, entry.WorkloadRef), source.SetupLevel)
	if err != nil {
		t.unresolved("unsupported_transition", err.Error(), omitGroup)
		return Group{}, false, nil // Reported as an unresolved choice.
	}
	for _, key := range slices.Sorted(maps.Keys(target.Preferences)) {
		// An accelerator setting travels as the profile of its module.
		if result.Preferences[key] != target.Preferences[key] && result.Workloads[entry.WorkloadRef].Choice != nil {
			t.unresolved("unsupported_transition", fmt.Sprintf("this release cannot record %s/%s as %v", id, key, target.Preferences[key]), omit("omit_preference", "preferences", id+"/"+key))
		}
	}
	return result, retained, nil
}

// preferences fills target with the recorded settings under their current IDs and
// with every earlier default this release would otherwise change.
func (t *translation) preferences(id string, source, target, current Group) {
	values := map[string]setting{}
	for key, config := range source.Configuration {
		if value, recorded := source.Preferences[key]; recorded {
			values[key] = setting{value: value, recorded: true}
		} else if config.Workload == "" && config.Realization == "install" {
			values[key] = setting{value: config.Default}
		}
	}
	t.settings(id, values)
	for _, key := range slices.Sorted(maps.Keys(values)) {
		value, config := values[key], current.Configuration[key]
		switch {
		case value.recorded && (config.Workload != "" || !config.accepts(value.value)):
			t.unresolved("unsupported_transition", fmt.Sprintf("this release does not offer %v for %s/%s", value.value, id, key), omit("omit_preference", "preferences", id+"/"+key))
		case value.recorded:
			target.Preferences[key] = value.value
		case config.Realization == "install" && config.Workload == "" && config.Default != value.value:
			if !config.accepts(value.value) {
				t.unresolved("unsupported_transition", fmt.Sprintf("this release cannot keep the earlier default %v of %s/%s", value.value, id, key), omit("omit_preference", "preferences", id+"/"+key))
				continue
			}
			target.Preferences[key] = value.value
			t.frozen[id+"/"+key] = true
			t.note("freeze-default", id+"/"+key, id+"/"+key)
		}
	}
}

// selection applies the retirements to one chosen application. The returned
// workload carries only what intentOf reads.
func (t *translation) selection(group, ref string, source Workload, entry usecasecatalog.UseCase) (Workload, bool) {
	choice := *source.Choice
	choice.ComputeProfiles, choice.AcceleratorProfiles = maps.Clone(choice.ComputeProfiles), maps.Clone(choice.AcceleratorProfiles)
	fill(&choice.ComputeProfiles)
	leaveOut, severity := omit("omit_application", "workloads", ref), SeverityDecision
	if source.Required || ref == entry.WorkloadRef {
		leaveOut, severity = omit("omit_group", "groups", group), SeverityBlocked
	}
	// Requiredness is owned by the release. A file cannot demote the
	// catalog's primary application into an optional add-on.
	required := source.Required || ref == entry.WorkloadRef
	omitted := !required && slices.Contains(t.omit.Workloads, ref)
	for _, step := range t.steps {
		for _, rule := range step.Retire {
			if rule.Group != group || rule.Workload != ref || rule.Alternative != "" && rule.Alternative != choice.Alternative {
				continue
			}
			subject := ref
			if rule.Alternative != "" {
				subject += "/" + rule.Alternative
			}
			if rule.Substitute == "" {
				if !omitted {
					t.note("retire", subject)
					t.retire(subject, "", severity, "this release no longer offers "+subject, leaveOut)
				}
				return Workload{}, false
			}
			t.note("substitute", subject, ref+"/"+rule.Substitute)
			if !omitted {
				t.retire(subject, "substitute:"+subject+":"+rule.Substitute, SeverityDecision, fmt.Sprintf("this release no longer offers %s and would use %s instead", subject, rule.Substitute), leaveOut)
			}
			choice.Alternative, choice.ComputeProfiles, choice.AcceleratorProfiles = rule.Substitute, map[string]string{}, map[string]string{}
		}
	}
	released := slices.ContainsFunc(entry.AddOns, func(addOn usecasecatalog.AuthoringWorkload) bool {
		return addOn.ID == ref && offers(addOn.Alternatives, choice.Alternative)
	}) ||
		ref == entry.WorkloadRef && offers(entry.Alternatives, choice.Alternative)
	if !released {
		if !omitted {
			t.unresolved("unsupported_transition", fmt.Sprintf("this release does not offer %s as %s", ref, choice.Alternative), leaveOut)
		}
		return Workload{}, false
	}
	if omitted {
		// The omitted option is shown, but its obsolete profiles cannot
		// block an import or influence the projected group.
		choice.ComputeProfiles, choice.AcceleratorProfiles = map[string]string{}, map[string]string{}
	}
	modules := map[string]Module{}
	for id := range choice.ComputeProfiles {
		modules[id] = Module{}
	}
	for id := range choice.AcceleratorProfiles {
		modules[id] = Module{}
	}
	return Workload{Choice: &choice, Alternatives: map[string]Alternative{choice.Alternative: {Modules: modules}}}, true
}

func offers(alternatives []usecasecatalog.AuthoringAlternative, id string) bool {
	return slices.ContainsFunc(alternatives, func(alternative usecasecatalog.AuthoringAlternative) bool { return alternative.ID == id })
}

// freezeProfiles keeps the size an application had by default when the release
// changed that default, and refuses a recorded size that is gone.
func (t *translation) freezeProfiles(group, ref string, source, target, current Workload) {
	choice := target.Choice
	if choice.Alternative != source.Choice.Alternative || (!source.Required && !current.Required && slices.Contains(t.omit.Workloads, ref)) {
		return
	}
	profiles := target.Alternatives[choice.Alternative].Modules
	before, now := source.Alternatives[choice.Alternative].Modules, current.Alternatives[choice.Alternative].Modules
	for _, id := range slices.Sorted(maps.Keys(before)) {
		wanted, recorded := choice.ComputeProfiles[id]
		if !recorded {
			wanted = before[id].DefaultComputeProfile
		}
		if wanted == "" || !recorded && wanted == now[id].DefaultComputeProfile {
			continue
		}
		if _, offered := now[id].ComputeProfiles[wanted]; !offered {
			repair := omit("omit_application", "workloads", ref)
			if source.Required || current.Required {
				repair = omit("omit_group", "groups", group)
			}
			t.unresolved("unsupported_transition", fmt.Sprintf("this release has no size %s for %s", wanted, ref), repair)
			continue
		}
		if !recorded {
			choice.ComputeProfiles[id], profiles[id] = wanted, Module{}
			t.frozen[ref+"/compute-profile"] = true
			t.note("freeze-default", ref+"/compute-profile", ref+"/compute-profile")
		}
	}
}
