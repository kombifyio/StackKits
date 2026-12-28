package stackblueprint

import (
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"reflect"
	"slices"
	"strings"

	"github.com/kombifyio/stackkits/internal/architecturev2"
	"github.com/kombifyio/stackkits/internal/resolvedplan"
	"github.com/kombifyio/stackkits/internal/runtimeprofile"
	"github.com/kombifyio/stackkits/internal/stackspecmigration"
	"github.com/kombifyio/stackkits/internal/usecasecatalog"
)

const PreviewAPIVersion = "stackkit.blueprint-preview/v1"

// Preview status. Only a ready preview carries an approval.
const (
	StatusReady           = "ready"
	StatusDecisionsNeeded = "decisions-needed"
	StatusCannotDeploy    = "cannot-deploy"
)

// Issue severity. A decision is settled in the binding, evidence by a fuller
// Inventory, and a blocked choice only by changing or omitting it.
const (
	SeverityDecision = "decision"
	SeverityEvidence = "evidence"
	SeverityBlocked  = "blocked"
)

// PreviewInput is everything a preview depends on. Current is the existing
// native StackSpec and stays empty for a new home.
type PreviewInput struct {
	Blueprint Blueprint
	// PublicationDigest is a reference into the operator's signed index.
	// Leaving it empty selects the independent private file path.
	PublicationDigest string
	Binding           Binding
	Inventory         []byte
	Current           []byte
	DataProfile       runtimeprofile.DataProfile
	// Lock is the last accepted import of this home, if there was one.
	Lock *Lock
	// target is the portable path read under the held workspace root.
	// Programmatic previews without a workspace use the default spec.
	target string
}

// Preview is the read-only answer to "what would this blueprint change here".
type Preview struct {
	APIVersion          string                            `json:"apiVersion"`
	Kind                string                            `json:"kind"`
	CLIVersion          string                            `json:"cliVersion"`
	Status              string                            `json:"status"`
	Kit                 string                            `json:"kit"`
	NewHome             bool                              `json:"newHome"`
	Execution           Execution                         `json:"execution"`
	Choices             []Choice                          `json:"choices"`
	Issues              []Issue                           `json:"issues"`
	Effects             []Effect                          `json:"effects"`
	Changes             []Change                          `json:"changes"`
	Update              Update                            `json:"update"`
	Binding             Binding                           `json:"binding"`
	Candidate           json.RawMessage                   `json:"candidate,omitempty"`
	BaseSpecHash        string                            `json:"baseSpecHash,omitempty"`
	CandidateHash       string                            `json:"candidateSpecHash,omitempty"`
	NormalizedHash      string                            `json:"normalizedIntentHash,omitempty"`
	PlanHash            string                            `json:"planHash,omitempty"`
	Feasibility         *architecturev2.FeasibilityReport `json:"feasibility,omitempty"`
	Fit                 *Fit                              `json:"fit,omitempty"`
	Publication         *PublicationReview                `json:"publication,omitempty"`
	RetainedPublication *Provenance                       `json:"retainedPublication,omitempty"`
	Approval            *Approval                         `json:"approval,omitempty"`
}

// Execution names who may dispatch the candidate. Several nodes or sites run
// only under Homelab Runtime (Advanced Mode).
type Execution struct {
	Mode     string `json:"mode"`
	Dispatch string `json:"dispatch"`
}

// Choice is one selected application of the blueprint.
type Choice struct {
	Group       string   `json:"group"`
	Workload    string   `json:"workload"`
	Alternative string   `json:"alternative"`
	Required    bool     `json:"required"`
	Disposition string   `json:"disposition"` // add, unchanged, updated, kept-local or omitted
	Status      string   `json:"status"`
	NodeRef     string   `json:"nodeRef,omitempty"`
	SetupLevel  string   `json:"setupLevel,omitempty"`
	Issues      []Issue  `json:"issues"`
	Because     []string `json:"because,omitempty"`
	// Fit states what this release has proven about the choice. It never turns
	// a choice ready, and a gap alone never holds one back.
	Fit *ChoiceFit `json:"fit,omitempty"`

	modules []string
	source  WorkloadChoice
	prefs   map[string]any
}

// Issue is one reason a choice or the whole import is not ready.
type Issue struct {
	Code     string   `json:"code"`
	Severity string   `json:"severity"`
	Message  string   `json:"message"`
	NodeRef  string   `json:"nodeRef,omitempty"`
	Axis     string   `json:"axis,omitempty"`
	Repairs  []Repair `json:"repairs"`
}

// Repair is one machine-usable remedy. Patch is a JSON Patch for the binding
// the preview returns. A repair without one needs the named input.
type Repair struct {
	Kind  string    `json:"kind"`
	Input string    `json:"input,omitempty"`
	Patch []PatchOp `json:"patch,omitempty"`
}

type PatchOp struct {
	Op    string `json:"op"`
	Path  string `json:"path"`
	Value any    `json:"value,omitempty"`
}

func add(path string, value any) PatchOp { return PatchOp{Op: "add", Path: path, Value: value} }

func omit(kind, path, value string) Repair {
	return Repair{Kind: kind, Patch: []PatchOp{add("/omit/"+path+"/-", value)}}
}

func needs(kind, input string) Repair { return Repair{Kind: kind, Input: input} }

// Previewer compiles blueprints through one StackKits authority.
type Previewer struct {
	service         *architecturev2.Service
	release         string
	catalog         map[string]usecasecatalog.UseCase
	digest          string
	executionDigest string
	// migrations are ordered oldest first and end at this release's catalog.
	migrations []Migration
	// evidence is this release's own and has no setter.
	evidence fitEvidence
}

func NewPreviewer(release string) (*Previewer, error) {
	service, err := architecturev2.NewEmbeddedService(architecturev2.StackKitsV2Contract(release))
	if err != nil {
		return nil, err
	}
	executionDigest, entries, err := architecturev2.EmbeddedBlueprintCatalog()
	if err != nil {
		return nil, err
	}
	digest, err := CatalogDigest()
	if err != nil {
		return nil, err
	}
	catalog := make(map[string]usecasecatalog.UseCase, len(entries))
	for _, entry := range entries {
		catalog[entry.ID] = entry
	}
	evidence, err := embeddedFitEvidence()
	if err != nil {
		return nil, err
	}
	previewer := &Previewer{service: service, release: release, catalog: catalog, digest: digest, executionDigest: executionDigest, evidence: evidence}
	return previewer.WithMigrations(releaseMigrations(digest))
}

// Service is the authority every preview resolves through.
func (p *Previewer) Service() *architecturev2.Service { return p.service }

// compilation is the mutable state of one preview.
type compilation struct {
	*Previewer
	input   PreviewInput
	preview Preview
	base    []byte
	spec    map[string]any
	nodes   map[string]specNode
	update  reconciliation
	// inventory holds the facts of the bound nodes and plan the candidate they
	// resolve to.
	inventory []byte
	plan      resolvedplan.ResolvedPlan
	basePlan  resolvedplan.ResolvedPlan
}

type specNode struct {
	ID       string   `json:"id"`
	SiteRef  string   `json:"siteRef"`
	Roles    []string `json:"roles"`
	Enabled  *bool    `json:"enabled"`
	siteKind string
	control  bool
	home     bool
}

// Preview compiles the bound choices to a native StackSpec, resolves the plan
// and reports what is missing. It writes nothing and uses no network. The error
// return is reserved for inputs that cannot be read and for internal faults.
func (p *Previewer) Preview(input PreviewInput) (Preview, error) {
	c := &compilation{Previewer: p, input: input, preview: Preview{
		APIVersion: PreviewAPIVersion, Kind: "BlueprintPreview", CLIVersion: p.release,
		Kit: input.Binding.Kit, NewHome: len(input.Current) == 0, Binding: input.Binding,
		Choices: []Choice{}, Issues: []Issue{}, Effects: []Effect{}, Changes: []Change{},
	}}
	if err := c.openSource(); err != nil {
		return Preview{}, err
	}
	if input.PublicationDigest != "" {
		review, err := reviewPublication(input.PublicationDigest, c.preview.Update.Source.Digest)
		if err != nil {
			if issue, ok := publicationIssue(err); ok {
				c.fail(issue)
				return c.finish(), nil
			}
			return Preview{}, err
		}
		c.preview.Publication = review
		if review.Status != publicationListed {
			c.fail(Issue{Code: "publication_" + review.Status, Severity: SeverityBlocked,
				Message: "This public configuration is " + review.Status + " and cannot be imported.", Repairs: []Repair{}})
		}
	} else if prior := input.Lock; prior != nil && prior.Publication != nil && prior.Source.Digest == c.preview.Update.Source.Digest {
		// A private re-import of the same source must preserve safety notices
		// even without a gallery key. It grants no new public approval.
		c.preview.RetainedPublication = prior.Publication
	}
	if c.blocked() {
		return c.finish(), nil
	}
	if err := c.admitCatalogFacts(); err != nil {
		return Preview{}, err
	}
	if input.PublicationDigest != "" && !installableChoices(c.input.Blueprint) {
		c.fail(Issue{Code: "publication_unreleased", Severity: SeverityBlocked,
			Message: "A public configuration can only select released applications.", Repairs: []Repair{}})
	}
	if c.blocked() {
		return c.finish(), nil
	}
	ready, err := c.openBase()
	if err != nil {
		return Preview{}, err
	}
	if !ready {
		return c.finish(), nil
	}
	if err := c.openAncestor(); err != nil {
		return Preview{}, err
	}
	if c.blocked() {
		return c.finish(), nil
	}
	c.selectChoices()
	c.checkColocation()
	for index := range c.preview.Choices {
		c.place(&c.preview.Choices[index])
	}
	c.checkSeparation()
	if err := c.author(); err != nil {
		return Preview{}, err
	}
	if err := c.resolve(); err != nil {
		return Preview{}, err
	}
	c.assessFit()
	if c.finish().Status == StatusReady && c.plan != nil && c.preview.PlanHash != "" {
		if err := c.approve(c.plan); err != nil {
			return Preview{}, err
		}
	}
	return c.finish(), nil
}

func (c *compilation) fail(issue Issue) { c.preview.Issues = append(c.preview.Issues, issue) }

func (choice *Choice) fail(issue Issue) { choice.Issues = append(choice.Issues, issue) }

func (choice Choice) retained() bool { return choice.Disposition != "omitted" }

func (c *compilation) blocked() bool {
	return slices.ContainsFunc(c.preview.Issues, func(issue Issue) bool { return issue.Severity == SeverityBlocked })
}

// admitCatalogFacts rebuilds each group from the release's own catalog and the
// recorded choices. A document that restates requirements, realizations or
// roles differently from its pinned catalog is refused as a whole.
func (c *compilation) admitCatalogFacts() error {
	return c.checkCatalogFacts(c.input.Blueprint, "blueprint")
}

func (c *compilation) checkCatalogFacts(document Blueprint, source string) error {
	refuse := func(code, message string) {
		digest := cmp.Or(c.preview.Update.Source.CatalogDigest, document.CatalogDigest)
		repair := needs("export_again", "blueprint")
		if source == "accepted" {
			digest = c.input.Lock.Source.CatalogDigest
			repair = needs("check_accepted_receipt", LockPath)
		}
		repairs := []Repair{}
		if code != "unknown_group" {
			repairs = append(repairs, repair)
		}
		// A valid source from another projection can contain choices that
		// are unavailable here. Re-exporting alone cannot make them work.
		if code == "unknown_group" || digest != c.digest {
			repairs = append(repairs, needs("use_matching_release", "catalogDigest="+digest))
		}
		c.fail(Issue{Code: code, Severity: SeverityBlocked, Message: source + ": " + message, Repairs: repairs})
	}
	for _, id := range slices.Sorted(maps.Keys(document.Groups)) {
		group := document.Groups[id]
		entry, known := c.catalog[id]
		if !known {
			refuse("unknown_group", fmt.Sprintf("this release has no use case %q", id))
			continue
		}
		expected, selected, err := projectGroup(entry, intentOf(group, entry.WorkloadRef), group.SetupLevel)
		if err != nil || !selected {
			refuse("catalog_facts_mismatch", fmt.Sprintf("use case %q selects something this release does not offer", id))
			continue
		}
		left, err := json.Marshal(expected)
		if err != nil {
			return err
		}
		right, err := json.Marshal(group)
		if err != nil {
			return err
		}
		var want, got any
		if err := errors.Join(json.Unmarshal(left, &want), json.Unmarshal(right, &got)); err != nil {
			return err
		}
		if !reflect.DeepEqual(want, got) {
			refuse("catalog_facts_mismatch", fmt.Sprintf("use case %q states other catalog facts than the catalog it pins", id))
		}
	}
	return nil
}

func intentOf(group Group, primary string) desiredIntent {
	workloads, modules := map[string]any{}, map[string]any{}
	for id, workload := range group.Workloads {
		if workload.Choice == nil {
			continue
		}
		entry := map[string]any{
			"alternative": workload.Choice.Alternative, "bootstrapLevel": workload.Choice.SetupLevel,
			"placement": map[string]any{"requiresRoles": workload.Choice.RequiresRoles},
		}
		if id == primary {
			entry["settings"] = group.Preferences
		}
		workloads[id] = entry
		for module := range workload.Alternatives[workload.Choice.Alternative].Modules {
			modules[module] = map[string]any{
				"computeProfile":     workload.Choice.ComputeProfiles[module],
				"acceleratorProfile": workload.Choice.AcceleratorProfiles[module],
			}
		}
	}
	return decodeIntent(map[string]any{"workloads": workloads, "modules": modules})
}

// openBase selects what the choices are added to: the existing home as it is,
// or the receiving kit's own foundation with the local binding applied.
func (c *compilation) openBase() (bool, error) {
	binding := c.input.Binding
	if !c.preview.NewHome {
		current, err := c.service.ValidateStackSpec(c.input.Current)
		if err != nil {
			return false, fmt.Errorf("existing StackSpec: %w", err)
		}
		if string(current.KitProfile) != binding.Kit {
			c.fail(Issue{Code: "kit_conflict", Severity: SeverityBlocked,
				Message: fmt.Sprintf("this home runs %s and the binding names %s", current.KitProfile, binding.Kit),
				Repairs: []Repair{{Kind: "use_existing_kit", Patch: []PatchOp{{Op: "replace", Path: "/kit", Value: string(current.KitProfile)}}}}})
			return false, nil
		}
		c.base, c.preview.BaseSpecHash = current.CanonicalStackSpec, current.SpecHash
	} else {
		profile := stackspecmigration.KitProfile(binding.Kit)
		contract, err := c.service.InitialStackSpecAuthoringContract(profile)
		if err != nil {
			return false, err
		}
		if slices.Contains(contract.RequiredOverrides, "network.domain.base") && binding.Domain == "" {
			c.fail(Issue{Code: "domain_required", Severity: SeverityDecision, Message: binding.Kit + " needs the domain of this home", Repairs: []Repair{needs("set_domain", "/domain")}})
			return false, nil
		}
		level, source := binding.SetupLevel, "explicit_stack_override"
		if level == "" {
			level = c.input.Blueprint.FrozenDefaults.BootstrapLevel
		}
		initial, err := c.service.MaterializeInitialStackSpec(profile, architecturev2.AuthoringOverrides{
			DataProfile: c.input.DataProfile, CatalogDefaults: true, APIVersion: stackspecmigration.APIVersionV2Alpha2,
			Name: binding.Name, DomainBase: binding.Domain, EnableCapabilities: binding.Capabilities,
			BootstrapLevel: level, BootstrapLevelSource: source, Timezone: binding.Timezone, Locale: binding.Locale,
		})
		if err != nil {
			c.fail(authoringIssue("foundation_refused", err))
			return false, nil
		}
		c.base = initial.CanonicalStackSpec
	}
	var err error
	if c.spec, err = resolvedplan.DecodeDocument[map[string]any](c.base); err != nil {
		return false, err
	}
	if !c.bindLocal() {
		return false, nil
	}
	return true, c.indexNodes()
}

// bindLocal writes nodes and storage. On an existing home these are the
// home's own facts: a binding may state them but not change them.
func (c *compilation) bindLocal() bool {
	conflict := func(what string) bool {
		c.fail(Issue{Code: "local_topology_conflict", Severity: SeverityBlocked,
			Message: "the binding would change " + what + " of the existing home. An import never moves an existing home",
			Repairs: []Repair{needs("match_existing_home", "stack-spec")}})
		return false
	}
	if c.input.Binding.Domain != "" && !c.preview.NewHome {
		network, _ := c.spec["network"].(map[string]any)
		domain, _ := network["domain"].(map[string]any)
		if domain["base"] != c.input.Binding.Domain {
			return conflict("the domain")
		}
	}
	storage, _ := c.spec["storage"].(map[string]any)
	for key, path := range c.input.Binding.Storage {
		if !c.preview.NewHome && storage[key] != path {
			return conflict("storage." + key)
		}
		if storage == nil {
			storage = map[string]any{}
			c.spec["storage"] = storage
		}
		storage[key] = path
	}
	raw, _ := c.spec["nodes"].([]any)
	// A single bound server on a new single-node kit names the seed.
	// Keep every reference to that node aligned before native validation.
	if c.preview.NewHome && len(raw) == 1 && len(c.input.Binding.Nodes) == 1 {
		seed := object(raw[0])
		original := text(seed["id"])
		for id := range c.input.Binding.Nodes {
			if original != "" && id != original {
				seed["id"] = id
				rebindSeedNode(c.spec, original, id)
			}
		}
	}
	seen := map[string]bool{}
	for _, value := range raw {
		node, _ := value.(map[string]any)
		id, _ := node["id"].(string)
		bound, stated := c.input.Binding.Nodes[id]
		if !stated {
			continue
		}
		seen[id] = true
		if bound.Site != "" && bound.Site != node["siteRef"] {
			return conflict("the site of node " + id)
		}
		have := uniqueSorted(stringList(node["roles"]))
		if slices.Equal(have, bound.Roles) {
			continue
		}
		// An added role is a co-location decision; a missing one would take
		// a duty away from a running node.
		if !c.preview.NewHome && !subset(have, bound.Roles) {
			return conflict("the roles of node " + id)
		}
		node["roles"] = anyList(bound.Roles)
	}
	for _, id := range slices.Sorted(maps.Keys(c.input.Binding.Nodes)) {
		if seen[id] {
			continue
		}
		bound := c.input.Binding.Nodes[id]
		if !c.preview.NewHome {
			return conflict("the set of nodes (" + id + ")")
		}
		site := bound.Site
		if site == "" {
			plane, _ := c.spec["controlPlane"].(map[string]any)
			site, _ = plane["authoritySiteRef"].(string)
		}
		raw = append(raw, map[string]any{
			"id": id, "siteRef": site, "roles": anyList(bound.Roles),
			"hardware": map[string]any{}, "failureDomain": "node-" + id,
		})
	}
	c.spec["nodes"] = raw
	c.bindArchitecture(raw)
	return true
}

// bindArchitecture takes the CPU architecture of a new home from its
// Inventory. The kit default would otherwise contradict an arm64 host.
func (c *compilation) bindArchitecture(nodes []any) {
	if !c.preview.NewHome {
		return
	}
	facts, err := inventoryNodes(c.input.Inventory)
	if err != nil {
		return // resolve reports an unreadable Inventory.
	}
	for _, value := range nodes {
		node, _ := value.(map[string]any)
		id, _ := node["id"].(string)
		fact, _ := facts[id].(map[string]any)
		hardware, _ := node["hardware"].(map[string]any)
		if arch, _ := fact["arch"].(string); arch != "" && hardware != nil {
			hardware["arch"] = arch
		}
	}
}

func (c *compilation) indexNodes() error {
	data, err := json.Marshal(c.spec)
	if err != nil {
		return err
	}
	var spec struct {
		Nodes        []specNode                  `json:"nodes"`
		Sites        []struct{ ID, Kind string } `json:"sites"`
		ControlPlane struct {
			AuthoritySiteRef string   `json:"authoritySiteRef"`
			Members          []string `json:"members"`
		} `json:"controlPlane"`
	}
	if err := json.Unmarshal(data, &spec); err != nil {
		return err
	}
	kinds := map[string]string{}
	for _, site := range spec.Sites {
		kinds[site.ID] = site.Kind
	}
	c.nodes = map[string]specNode{}
	for _, node := range spec.Nodes {
		if node.Enabled != nil && !*node.Enabled {
			continue
		}
		node.siteKind = kinds[node.SiteRef]
		node.control = slices.Contains(spec.ControlPlane.Members, node.ID)
		node.home = node.SiteRef == spec.ControlPlane.AuthoritySiteRef
		c.nodes[node.ID] = node
	}
	if len(c.nodes) == 0 {
		return fmt.Errorf("deployment binding has no enabled node")
	}
	c.preview.Execution = Execution{Mode: "standard", Dispatch: "stackkits"}
	if len(spec.Nodes) > 1 || len(spec.Sites) > 1 || c.input.Binding.Kit == "modern-homelab" || object(c.spec["install"])["mode"] == "advanced" {
		c.preview.Execution = Execution{Mode: "advanced", Dispatch: "homelab"}
	}
	return nil
}

func authoringIssue(code string, err error) Issue {
	issue := Issue{Code: code, Severity: SeverityBlocked, Message: err.Error(), Repairs: []Repair{}}
	var choice *architecturev2.ChoiceError
	if errors.As(err, &choice) {
		issue.Code = "choice_" + string(choice.Problem)
	}
	return issue
}

// finish derives every status from its issues, worst first.
func (c *compilation) finish() Preview {
	worst := StatusReady
	raise := func(current *string, issues []Issue) {
		for _, issue := range issues {
			if issue.Severity == SeverityBlocked {
				*current = StatusCannotDeploy
				return
			}
			*current = StatusDecisionsNeeded
		}
	}
	for index := range c.preview.Choices {
		choice := &c.preview.Choices[index]
		choice.Status = StatusReady
		raise(&choice.Status, choice.Issues)
		if choice.Status == StatusCannotDeploy || choice.Status == StatusDecisionsNeeded && worst == StatusReady {
			worst = choice.Status
		}
		if choice.Issues == nil {
			choice.Issues = []Issue{}
		}
	}
	global := StatusReady
	raise(&global, c.preview.Issues)
	if global == StatusCannotDeploy || global == StatusDecisionsNeeded && worst == StatusReady {
		worst = global
	}
	c.preview.Status = worst
	if worst != StatusReady {
		c.preview.Approval = nil
	}
	return c.preview
}

func stringList(value any) []string {
	raw, _ := value.([]any)
	result := make([]string, 0, len(raw))
	for _, item := range raw {
		if text, ok := item.(string); ok {
			result = append(result, text)
		}
	}
	return result
}

func anyList(values []string) []any {
	result := make([]any, len(values))
	for index, value := range values {
		result[index] = value
	}
	return result
}

func pointer(token string) string {
	return strings.ReplaceAll(strings.ReplaceAll(token, "~", "~0"), "/", "~1")
}

// rebindSeedNode visits only structural node references on a fresh kit.
// User settings, secret references and free-form strings are never rewritten.
func rebindSeedNode(value any, oldID, newID string) {
	switch item := value.(type) {
	case map[string]any:
		for key, child := range item {
			switch key {
			case "settings", "secretRefs":
				continue
			case "nodeRef", "primaryNodeRef":
				if child == oldID {
					item[key] = newID
				}
			case "members", "nodeRefs":
				for i, ref := range list(child) {
					if ref == oldID {
						list(child)[i] = newID
					}
				}
			default:
				rebindSeedNode(child, oldID, newID)
			}
		}
	case []any:
		for _, child := range item {
			rebindSeedNode(child, oldID, newID)
		}
	}
}
