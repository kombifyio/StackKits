package agentsurface

import (
	"bytes"
	_ "embed"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"sync"

	"github.com/kombifyio/stackkits/internal/architecturev2"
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
	ID       string `json:"id"`
	Protocol string `json:"protocol"`
	Purpose  string `json:"purpose"`
	Auth     string `json:"auth"`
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
	Command string `json:"command"`
	Purpose string `json:"purpose"`
}

type ConfigBaseline struct {
	Status         string `json:"status"`
	Reason         string `json:"reason,omitempty"`
	ModuleInputRef string `json:"moduleInputRef,omitempty"`
}

type Surface struct {
	Ref            string         `json:"ref"`
	Version        string         `json:"version,omitempty"`
	EquipPolicy    string         `json:"equipPolicy"`
	LifecycleMCP   LifecycleMCP   `json:"lifecycleMcp"`
	ProductMCPs    []ProductMCP   `json:"productMcps"`
	APIs           []API          `json:"apis"`
	Skills         []Skill        `json:"skills"`
	Operations     []Operation    `json:"operations"`
	Knowledge      *Knowledge     `json:"knowledge,omitempty"`
	CLIHelpers     []CLIHelper    `json:"cliHelpers"`
	ConfigBaseline ConfigBaseline `json:"configBaseline"`
	UIModules      []UIModule     `json:"uiModules,omitempty"`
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
	dst.ProductMCPs = slices.Clone(src.ProductMCPs)
	dst.APIs = slices.Clone(src.APIs)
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

func Project(selected []string, catalog map[string]Surface) Document {
	doc := Document{
		SchemaVersion:        SchemaVersion,
		ContainsSecretValues: false,
		UseCases:             []Surface{},
	}
	seen := map[string]struct{}{}
	var refs []string
	for _, ref := range selected {
		if ref == "" {
			continue
		}
		if _, dup := seen[ref]; dup {
			continue
		}
		seen[ref] = struct{}{}
		if _, ok := catalog[ref]; ok {
			refs = append(refs, ref)
		}
	}
	sort.Strings(refs)
	for _, ref := range refs {
		surface := catalog[ref]
		surface.Ref = ref
		if surface.ProductMCPs == nil {
			surface.ProductMCPs = []ProductMCP{}
		}
		if surface.APIs == nil {
			surface.APIs = []API{}
		}
		localSkills := make([]Skill, 0, len(surface.Skills))
		for _, skill := range surface.Skills {
			if skill.Surface == "local" {
				localSkills = append(localSkills, skill)
			}
		}
		surface.Skills = localSkills
		surface.Version = ""
		surface.Operations = []Operation{}
		surface.Knowledge = nil
		if surface.CLIHelpers == nil {
			surface.CLIHelpers = []CLIHelper{}
		}
		doc.UseCases = append(doc.UseCases, surface)
	}
	return doc
}

func Encode(doc Document) ([]byte, error) {
	data, err := json.MarshalIndent(doc, "", "  ")
	if err != nil {
		return nil, err
	}
	return append(data, '\n'), nil
}

func WriteWorkspace(root string, selected []string) error {
	catalog, err := loadEmbeddedCatalogReadOnly()
	if err != nil {
		return err
	}
	return writeWorkspaceDocument(root, Project(selected, catalog))
}

func writeWorkspaceDocument(root string, doc Document) error {
	data, err := Encode(doc)
	if err != nil {
		return err
	}
	path := filepath.Join(root, filepath.FromSlash(WorkspaceRelPath))
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return fmt.Errorf("create agent-surface directory: %w", err)
	}
	if err := os.WriteFile(path, data, 0o600); err != nil {
		return fmt.Errorf("write %s: %w", WorkspaceRelPath, err)
	}
	return nil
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
	selected := make([]string, 0, len(workloads))
	for ref := range workloads {
		selected = append(selected, ref)
	}
	catalog, err := loadEmbeddedCatalogReadOnly()
	if err != nil {
		return err
	}
	doc := Project(selected, catalog)
	if err := writeWorkspaceDocument(root, doc); err != nil {
		return err
	}
	return WriteProductMCPClients(root, spec, doc)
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
