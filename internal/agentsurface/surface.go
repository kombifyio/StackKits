package agentsurface

import (
	"bytes"
	_ "embed"
	"encoding/json"
	"fmt"
	"maps"
	"os"
	"slices"
	"sort"
	"sync"

	"github.com/kombifyio/stackkits/internal/architecturev2"
	"github.com/kombifyio/stackkits/internal/confinedfs"
)

//go:embed surfaces.json
var embeddedCatalog []byte

const (
	SchemaVersion    = "stackkit.agent-surface/v2"
	WorkspaceRelPath = ".stackkit/agent-surface.json"
)

type LifecycleMCP struct {
	Ref                  string `json:"ref"`
	Owner                string `json:"owner"`
	Endpoint             string `json:"endpoint"`
	Transport            string `json:"transport"`
	Auth                 string `json:"auth"`
	GenerateClientConfig bool   `json:"generateClientConfig"`
}

type ProductMCP struct {
	ID                   string `json:"id"`
	Owner                string `json:"owner"`
	Endpoint             string `json:"endpoint"`
	Transport            string `json:"transport"`
	Auth                 string `json:"auth"`
	GenerateClientConfig bool   `json:"generateClientConfig"`
	Reason               string `json:"reason,omitempty"`
}

type API struct {
	Alternatives []string `json:"alternatives,omitempty"`
	ID           string   `json:"id"`
	Protocol     string   `json:"protocol"`
	Purpose      string   `json:"purpose"`
	Auth         string   `json:"auth"`
}

type Skill struct {
	ID           string   `json:"id"`
	Audience     string   `json:"audience"`
	Source       string   `json:"source"`
	Path         string   `json:"path"`
	Surface      string   `json:"surface"`
	Alternatives []string `json:"alternatives"`
	Operations   []string `json:"operations"`
}

type Operation struct {
	ID           string          `json:"id"`
	Alternatives []string        `json:"alternatives"`
	InputSchema  json.RawMessage `json:"inputSchema"`
	Effect       string          `json:"effect"`
	Via          OperationRoute  `json:"via"`
}

type OperationRoute struct {
	Kind         string `json:"kind"`
	Tool         string `json:"tool,omitempty"`
	SchemaDigest string `json:"schemaDigest,omitempty"`
}

type Knowledge struct {
	Domain        string            `json:"domain"`
	Articles      []string          `json:"articles"`
	SecurityNotes map[string]string `json:"securityNotes"`
}

type CLIHelper struct {
	Requires     map[string]string `json:"requires,omitempty"`
	Alternatives []string          `json:"alternatives,omitempty"`
	Command      string            `json:"command"`
	Purpose      string            `json:"purpose"`
}

type ConfigBaseline struct {
	Status         string `json:"status"`
	Reason         string `json:"reason,omitempty"`
	ModuleInputRef string `json:"moduleInputRef,omitempty"`
}

// NodeAuth is how a caller on the node signs in to one application.
type NodeAuth struct {
	Kind       string `json:"kind"`
	HeaderName string `json:"headerName,omitempty"`
	Prefix     string `json:"prefix"`
	Username   string `json:"username,omitempty"`
}

// NodeGrant is a part of the rights in the words of the Owner's question.
type NodeGrant struct {
	Allows      string   `json:"allows"`
	Permissions []string `json:"permissions"`
}

// NodeAccess is the declared access of the paired host to one application.
// Permissions are those of all Grants.
type NodeAccess struct {
	Auth        NodeAuth    `json:"auth"`
	Credential  string      `json:"credential"`
	Grants      []NodeGrant `json:"grants"`
	Permissions []string    `json:"permissions"`
	Limit       string      `json:"limit,omitempty"`
	Household   string      `json:"household"`
}

// HouseholdOwnerShared marks an application whose owner may share it with the
// household. Until they do, no member gets this access.
const HouseholdOwnerShared = "owner-shared"

type Surface struct {
	ProductAlternatives []string              `json:"productAlternatives,omitempty"`
	Ref                 string                `json:"ref"`
	Version             string                `json:"version,omitempty"`
	EquipPolicy         string                `json:"equipPolicy"`
	LifecycleMCP        LifecycleMCP          `json:"lifecycleMcp"`
	ProductMCPs         []ProductMCP          `json:"productMcps"`
	APIs                []API                 `json:"apis"`
	Skills              []Skill               `json:"skills"`
	Operations          []Operation           `json:"operations"`
	Knowledge           *Knowledge            `json:"knowledge,omitempty"`
	CLIHelpers          []CLIHelper           `json:"cliHelpers"`
	ConfigBaseline      ConfigBaseline        `json:"configBaseline"`
	NodeAccess          map[string]NodeAccess `json:"nodeAccess,omitempty"`
	UIModuleRequires    map[string]string     `json:"uiModuleRequires,omitempty"`
	UIModules           []UIModule            `json:"uiModules,omitempty"`
}

type Document struct {
	SchemaVersion        string    `json:"schemaVersion"`
	ContainsSecretValues bool      `json:"containsSecretValues"`
	UseCases             []Surface `json:"useCases"`
}

type catalogFile struct {
	SchemaVersion string             `json:"schemaVersion"`
	Surfaces      map[string]Surface `json:"surfaces"`
}

var (
	embeddedCatalogOnce  sync.Once
	embeddedCatalogCache map[string]Surface
	embeddedCatalogErr   error
)

func loadEmbeddedCatalogReadOnly() (map[string]Surface, error) {
	embeddedCatalogOnce.Do(func() {
		var file catalogFile
		if err := json.Unmarshal(embeddedCatalog, &file); err != nil {
			embeddedCatalogErr = fmt.Errorf("decode embedded agent-surface catalog: %w", err)
			return
		}
		if file.SchemaVersion != SchemaVersion {
			embeddedCatalogErr = fmt.Errorf("embedded agent-surface catalog schema %q, want %s", file.SchemaVersion, SchemaVersion)
			return
		}
		if file.Surfaces == nil {
			file.Surfaces = map[string]Surface{}
		}
		embeddedCatalogCache = file.Surfaces
	})
	if embeddedCatalogErr != nil {
		return nil, embeddedCatalogErr
	}
	return embeddedCatalogCache, nil
}

func cloneSurface(src Surface) Surface {
	dst := src
	dst.ProductAlternatives = slices.Clone(src.ProductAlternatives)
	dst.UIModuleRequires = maps.Clone(src.UIModuleRequires)
	dst.ProductMCPs = slices.Clone(src.ProductMCPs)
	dst.APIs = slices.Clone(src.APIs)
	for i := range dst.APIs {
		dst.APIs[i].Alternatives = slices.Clone(src.APIs[i].Alternatives)
	}
	if src.Skills != nil {
		dst.Skills = make([]Skill, len(src.Skills))
		for i, sk := range src.Skills {
			sk.Alternatives = slices.Clone(sk.Alternatives)
			sk.Operations = slices.Clone(sk.Operations)
			dst.Skills[i] = sk
		}
	}
	if src.Operations != nil {
		dst.Operations = make([]Operation, len(src.Operations))
		for i, op := range src.Operations {
			op.Alternatives = slices.Clone(op.Alternatives)
			op.InputSchema = bytes.Clone(op.InputSchema)
			dst.Operations[i] = op
		}
	}
	if src.Knowledge != nil {
		k := *src.Knowledge
		k.Articles = slices.Clone(k.Articles)
		if k.SecurityNotes != nil {
			notes := make(map[string]string, len(k.SecurityNotes))
			for key, val := range k.SecurityNotes {
				notes[key] = val
			}
			k.SecurityNotes = notes
		}
		dst.Knowledge = &k
	}
	dst.CLIHelpers = slices.Clone(src.CLIHelpers)
	for i := range dst.CLIHelpers {
		dst.CLIHelpers[i].Requires = maps.Clone(src.CLIHelpers[i].Requires)
		dst.CLIHelpers[i].Alternatives = slices.Clone(src.CLIHelpers[i].Alternatives)
	}
	dst.NodeAccess = maps.Clone(src.NodeAccess)
	for alternative, access := range dst.NodeAccess {
		access.Permissions, access.Grants = slices.Clone(access.Permissions), slices.Clone(access.Grants)
		dst.NodeAccess[alternative] = access
	}
	if src.UIModules != nil {
		dst.UIModules = make([]UIModule, len(src.UIModules))
		for i, module := range src.UIModules {
			module.DataBinding.ResourceIDs = slices.Clone(module.DataBinding.ResourceIDs)
			module.DataBinding.Slots = slices.Clone(module.DataBinding.Slots)
			module.Surfaces = slices.Clone(module.Surfaces)
			module.Actions = slices.Clone(module.Actions)
			module.StatusOnlyActuators = slices.Clone(module.StatusOnlyActuators)
			dst.UIModules[i] = module
		}
	}
	return dst
}

func LoadEmbeddedCatalog() (map[string]Surface, error) {
	cached, err := loadEmbeddedCatalogReadOnly()
	if err != nil {
		return nil, err
	}
	out := make(map[string]Surface, len(cached))
	for k, v := range cached {
		out[k] = cloneSurface(v)
	}
	return out, nil
}

// DeclaredNodeAccess returns the declared access of the paired host to one
// alternative of a use case.
func DeclaredNodeAccess(useCase, alternative string) (NodeAccess, bool, error) {
	catalog, err := loadEmbeddedCatalogReadOnly()
	if err != nil {
		return NodeAccess{}, false, err
	}
	access, declared := catalog[useCase].NodeAccess[alternative]
	access.Permissions = slices.Clone(access.Permissions)
	return access, declared, nil
}

// EveryNodeAccess calls each with every declared access, in a stable order.
func EveryNodeAccess(each func(useCase, alternative string, access NodeAccess)) error {
	catalog, err := loadEmbeddedCatalogReadOnly()
	if err != nil {
		return err
	}
	for _, useCase := range slices.Sorted(maps.Keys(catalog)) {
		for _, alternative := range slices.Sorted(maps.Keys(catalog[useCase].NodeAccess)) {
			each(useCase, alternative, catalog[useCase].NodeAccess[alternative])
		}
	}
	return nil
}

// Project emits only the interfaces of applications selected for each use case.
func Project(selected map[string]string, catalog map[string]Surface) (Document, error) {
	groups, err := architecturev2.GroupSelectedApplications(selected)
	if err != nil {
		return Document{}, err
	}
	doc := Document{SchemaVersion: SchemaVersion, UseCases: []Surface{}}
	var refs []string
	for ref := range groups {
		if _, ok := catalog[ref]; ok {
			refs = append(refs, ref)
		}
	}
	sort.Strings(refs)
	for _, ref := range refs {
		surface := cloneSurface(catalog[ref])
		surface.Ref = ref
		choices := groups[ref]
		selectedHere := func(alternatives []string) bool {
			if len(alternatives) == 0 {
				return true
			}
			for _, choice := range choices {
				if slices.Contains(alternatives, choice) {
					return true
				}
			}
			return false
		}
		hasProduct := choices[ref] != "" && (len(surface.ProductAlternatives) == 0 || slices.Contains(surface.ProductAlternatives, choices[ref]))
		surface.ProductAlternatives = nil
		for workload, required := range surface.UIModuleRequires {
			if choices[workload] != required {
				surface.UIModules = nil
				break
			}
		}
		surface.UIModuleRequires = nil
		if !hasProduct {
			surface.ProductMCPs = nil
			surface.UIModules = nil
			surface.ConfigBaseline = ConfigBaseline{Status: "omitted", Reason: "The selected alternative uses its own setup."}
		}
		if surface.ProductMCPs == nil {
			surface.ProductMCPs = []ProductMCP{}
		}
		apis := make([]API, 0, len(surface.APIs))
		for _, api := range surface.APIs {
			if (hasProduct || len(api.Alternatives) > 0) && selectedHere(api.Alternatives) {
				api.Alternatives = nil
				apis = append(apis, api)
			}
		}
		surface.APIs = apis
		helpers := make([]CLIHelper, 0, len(surface.CLIHelpers))
	helperLoop:
		for _, helper := range surface.CLIHelpers {
			for workload, choice := range helper.Requires {
				if choices[workload] != choice {
					continue helperLoop
				}
			}
			helper.Requires = nil
			if (hasProduct || len(helper.Alternatives) > 0) && selectedHere(helper.Alternatives) {
				helper.Alternatives = nil
				helpers = append(helpers, helper)
			}
		}
		surface.CLIHelpers = helpers
		skills := make([]Skill, 0, len(surface.Skills))
		for _, skill := range surface.Skills {
			if skill.Surface == "local" && (hasProduct || len(skill.Alternatives) > 0) && selectedHere(skill.Alternatives) {
				skills = append(skills, skill)
			}
		}
		surface.Skills = skills
		if choices[ref] == "" {
			if len(apis)+len(skills)+len(helpers) == 0 {
				continue
			}
			surface.ConfigBaseline.Reason = "Only companion workloads are selected."
		}
		surface.Version = ""
		surface.Operations = []Operation{}
		surface.Knowledge = nil
		surface.NodeAccess = nil
		doc.UseCases = append(doc.UseCases, surface)
	}
	return doc, nil
}

func Encode(doc Document) ([]byte, error) {
	data, err := json.MarshalIndent(doc, "", "  ")
	if err != nil {
		return nil, err
	}
	return append(data, '\n'), nil
}

func WriteWorkspaceFromSpec(root, specPath string) error {
	raw, err := os.ReadFile(specPath)
	if err != nil {
		return fmt.Errorf("read stack spec for agent-surface: %w", err)
	}
	spec, err := architecturev2.DecodeYAMLObject(raw, "StackSpec")
	if err != nil {
		return fmt.Errorf("decode stack spec for agent-surface: %w", err)
	}
	workloads, _ := spec["workloads"].(map[string]any)
	selected := make(map[string]string, len(workloads))
	for ref, raw := range workloads {
		workload, _ := raw.(map[string]any)
		if workload["enabled"] == false {
			continue
		}
		selected[ref], _ = workload["alternative"].(string)
	}
	catalog, err := loadEmbeddedCatalogReadOnly()
	if err != nil {
		return err
	}
	doc, err := Project(selected, catalog)
	if err != nil {
		return err
	}
	data, err := Encode(doc)
	if err != nil {
		return err
	}
	fs, err := confinedfs.Open(root)
	if err != nil {
		return err
	}
	defer fs.Close()
	view, err := fs.View(".")
	if err != nil {
		return err
	}
	tx, err := fs.BeginTransaction()
	if err != nil {
		return err
	}
	defer tx.Close()
	lock, err := tx.TryAcquireOutputLock(AgentDirRelPath)
	if err != nil {
		return err
	}
	defer lock.Release()
	if err := writeProductMCPClients(tx, view, specDomainBase(spec), doc); err != nil {
		return err
	}
	if _, err := view.WriteAtomic0600(WorkspaceRelPath, data); err != nil {
		return fmt.Errorf("write %s: %w", WorkspaceRelPath, err)
	}
	return nil
}

func CatalogBytes(surfaces map[string]Surface) ([]byte, error) {
	for ref, surface := range surfaces {
		if err := ValidateUIModules(surface.UIModules); err != nil {
			return nil, fmt.Errorf("%s agentSurface.uiModules: %w", ref, err)
		}
	}
	file := catalogFile{SchemaVersion: SchemaVersion, Surfaces: surfaces}
	if file.Surfaces == nil {
		file.Surfaces = map[string]Surface{}
	}
	data, err := json.MarshalIndent(file, "", "  ")
	if err != nil {
		return nil, err
	}
	return append(bytes.TrimRight(data, "\n"), '\n'), nil
}
