package scaffold

import (
	"bytes"
	"embed"
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"sync"
	"text/template"

	"cuelang.org/go/cue/format"
)

//go:embed templates/*.tmpl
var templatesFS embed.FS

var scaffoldArtifacts = [...]struct {
	output   string
	tmplFile string
}{
	{output: "module.cue", tmplFile: "module.cue.tmpl"},
}

var scaffoldTemplateFuncs = template.FuncMap{
	"quote": func(s string) string { return "\"" + strings.ReplaceAll(s, "\"", "\\\"") + "\"" },
	// cuestr emits a JSON string literal, which CUE reads unchanged
	// (backslashes, quotes and control characters escaped).
	"cuestr": func(s string) (string, error) {
		b, err := json.Marshal(s)
		return string(b), err
	},
}

var parsedScaffoldTemplates = sync.OnceValues(func() (map[string]*template.Template, error) {
	parsed := make(map[string]*template.Template, len(scaffoldArtifacts))
	for _, spec := range scaffoldArtifacts {
		t, err := template.New(spec.tmplFile).Funcs(scaffoldTemplateFuncs).ParseFS(templatesFS, "templates/"+spec.tmplFile)
		if err != nil {
			return nil, err
		}
		parsed[spec.tmplFile] = t
	}
	return parsed, nil
})

// Render turns validated facts into the module's artifacts, keyed by path
// relative to the module directory. Output is deterministic: same facts →
// byte-identical files (gate G0).
func Render(f *Facts) (map[string]string, error) {
	rm := buildRenderModel(f)
	out := make(map[string]string, len(scaffoldArtifacts))
	for _, spec := range scaffoldArtifacts {
		rendered, err := renderTemplate(spec.tmplFile, rm)
		if err != nil {
			return nil, fmt.Errorf("render %s: %w", spec.output, err)
		}
		if strings.HasSuffix(spec.output, ".cue") {
			formatted, ferr := format.Source([]byte(rendered), format.Simplify())
			if ferr != nil {
				return nil, fmt.Errorf("format %s (template produced invalid CUE): %w", spec.output, ferr)
			}
			rendered = string(formatted)
		}
		out[spec.output] = rendered
	}
	return out, nil
}

func renderTemplate(file string, rm *renderModel) (string, error) {
	templates, err := parsedScaffoldTemplates()
	if err != nil {
		return "", err
	}
	t, ok := templates[file]
	if !ok {
		t, err = template.New(file).Funcs(scaffoldTemplateFuncs).ParseFS(templatesFS, "templates/"+file)
		if err != nil {
			return "", err
		}
	}
	var buf bytes.Buffer
	buf.Grow(2048)
	if err := t.Execute(&buf, rm); err != nil {
		return "", err
	}
	return buf.String(), nil
}

// --- deterministic render model ---

type renderModel struct {
	Package      string
	Slug         string
	DisplayName  string
	Description  string
	Version      string
	Layer        string
	Core         bool
	Maturity     string
	Requires     *reqModel
	Placement    placementModel
	Presentation *presentationModel
	Services     []svcModel
}

type reqModel struct {
	Services       []kvReqService
	Infrastructure infraModel
	HasServices    bool
	HasInfra       bool
}

type kvReqService struct {
	Name       string
	MinVersion string
	Provides   []string
	Optional   bool
}

type infraModel struct {
	Docker            bool
	Network           string
	DockerSocket      bool
	PersistentStorage bool
	MinMemory         string
	Arch              string
}

type placementModel struct {
	LocalOnly                 bool
	Standard                  bool
	ManagedServerless         bool
	ManagedAppRejectionReason string
}

// presentationModel renders the module-level #ApplicationPresentation block.
// Empty slices keep optional CUE fields out of the output.
type presentationModel struct {
	GuideURL string
	Clients  []FactsClient
	Vendor   *FactsVendor
}

type svcModel struct {
	Name        string
	Type        string
	Image       string
	Tag         string
	Required    bool
	Needs       []string
	Routed      bool
	TraefikRule string
	TraefikPort int
	Networks    []string
	// NetworkMode "host" is decided once in buildServiceModel: no networks.
	NetworkMode       string
	NetworkModeReason string
	Entrypoint        []string
	Command           []string
	OuterAuth         string
	AppAuth           string
	HasAccess         bool
	AccessReason      string
	AccessOwner       string
	HC                hcModel
	Resources         *FactsResources
	Security          secModel
	Volumes           []FactsVolume
	Environment       []kv
	Upstream          *upstreamModel
	Subdomain         *FactsSubdomain
	OutputDesc        string
}

type hcModel struct {
	HTTP     bool
	Path     string
	Port     int
	Scheme   string
	Command  string
	Interval string
	Timeout  string
	Retries  int
}

type secModel struct {
	NoNewPrivileges bool
	CapDrop         []string
	ReadOnly        bool
	Tmpfs           []string
	PidsLimit       int
}

type upstreamModel struct {
	GitHub        string
	RegistryImage string
	Track         string
	PinLine       string
	OSVEcosystem  string
	OSVName       string
	HasGitHub     bool
	HasOSV        bool
}

type kv struct {
	Key   string
	Value string
}

func pkgName(slug string) string {
	var b strings.Builder
	for _, r := range slug {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') {
			b.WriteRune(r)
		} else {
			b.WriteRune('_')
		}
	}
	return b.String()
}

func deref(b *bool, def bool) bool {
	if b == nil {
		return def
	}
	return *b
}

// isDBType reports whether a service type is an internal data sidecar that
// should sit on the isolated db network and never be routed.
func isDBType(t string) bool {
	switch t {
	case "database", "cache", "storage", "block-storage", "distributed-storage":
		return true
	}
	return false
}

func buildRenderModel(f *Facts) *renderModel {
	rm := &renderModel{
		Package:     pkgName(f.Slug),
		Slug:        f.Slug,
		DisplayName: f.DisplayName,
		Description: f.Description,
		Version:     "0.1.0",
		Layer:       f.Layer,
		Core:        deref(f.Core, false),
		Maturity:    "draft", // scaffold output is always draft (ADR-0027 §5)
	}

	rm.Requires = buildRequires(f)
	rm.Placement = buildPlacement(f)
	rm.Presentation = buildPresentation(f)

	for i := range f.Services {
		rm.Services = append(rm.Services, buildServiceModel(f, &f.Services[i]))
	}
	return rm
}

// buildRequires renders the requires block deterministically.
func buildRequires(f *Facts) *reqModel {
	if f.Requires == nil {
		return nil
	}
	req := &reqModel{}
	names := make([]string, 0, len(f.Requires.Services))
	for n := range f.Requires.Services {
		names = append(names, n)
	}
	sort.Strings(names)
	for _, n := range names {
		s := f.Requires.Services[n]
		req.Services = append(req.Services, kvReqService{Name: n, MinVersion: s.MinVersion, Provides: s.Provides, Optional: s.Optional})
	}
	req.HasServices = len(req.Services) > 0
	if f.Requires.Infrastructure != nil {
		in := f.Requires.Infrastructure
		req.Infrastructure = infraModel{
			Docker:            deref(in.Docker, true),
			Network:           in.Network,
			DockerSocket:      in.DockerSocket,
			PersistentStorage: in.PersistentStorage,
			MinMemory:         in.MinMemory,
			Arch:              in.Arch,
		}
		req.HasInfra = true
	}
	return req
}

// buildPresentation copies the validated facts presentation verbatim; the
// order of the client list is the author's display order.
func buildPresentation(f *Facts) *presentationModel {
	if f.Presentation == nil {
		return nil
	}
	return &presentationModel{
		GuideURL: f.Presentation.GuideURL,
		Clients:  f.Presentation.Clients,
		Vendor:   f.Presentation.Vendor,
	}
}

// buildPlacement resolves eligibility; managed-serverless is forced off when a
// module needs the Docker socket.
func buildPlacement(f *Facts) placementModel {
	dockerSocket := f.Requires != nil && f.Requires.Infrastructure != nil && f.Requires.Infrastructure.DockerSocket
	pm := placementModel{LocalOnly: true, Standard: true}
	if f.Placement != nil {
		pm.LocalOnly = deref(f.Placement.LocalOnly, true)
		pm.Standard = deref(f.Placement.Standard, true)
		pm.ManagedServerless = f.Placement.ManagedServerless
		pm.ManagedAppRejectionReason = strings.TrimSpace(f.Placement.ManagedAppRejectionReason)
	}
	if dockerSocket {
		pm.ManagedServerless = false
	}
	return pm
}

// buildServiceModel renders one service (house security defaults applied).
func buildServiceModel(f *Facts, s *FactsService) svcModel {
	sm := svcModel{
		Name:        s.Name,
		Type:        s.Type,
		Image:       s.Image,
		Tag:         s.Tag,
		Required:    deref(s.Required, true),
		Needs:       s.Needs,
		Routed:      s.Routed,
		Subdomain:   s.Subdomain,
		Resources:   s.Resources,
		HC:          buildHealthCheck(s.HealthCheck),
		Security:    buildSecurity(s.Security),
		Environment: sortedEnv(s.Environment),
		Entrypoint:  s.Entrypoint,
		Command:     s.Command,
	}
	sm.NetworkMode, sm.NetworkModeReason = s.NetworkMode, s.NetworkModeReason
	for _, v := range s.Volumes {
		if v.Type == "" {
			v.Type = "volume"
		}
		sm.Volumes = append(sm.Volumes, v)
	}
	if s.Routed {
		sm.OutputDesc = f.DisplayName + " dashboard"
	} else {
		sm.OutputDesc = f.DisplayName + " " + s.Type + " (internal)"
	}
	if s.Routed && s.Traefik != nil {
		sm.TraefikRule = s.Traefik.Rule
		sm.TraefikPort = s.Traefik.Port
	}
	switch {
	case sm.NetworkMode != "": // the service joins no network
	case len(s.Networks) > 0:
		sm.Networks = s.Networks
	case isDBType(s.Type):
		sm.Networks = []string{"base_net_db"}
	default:
		sm.Networks = []string{"base_net"}
	}
	if s.Routed {
		outer, app := "tinyauth-pocketid", "self-auth"
		if s.AccessPolicy != nil {
			outer = firstNonEmpty(s.AccessPolicy.OuterAuth, outer)
			app = firstNonEmpty(s.AccessPolicy.AppAuth, app)
		}
		sm.OuterAuth, sm.AppAuth, sm.HasAccess = outer, app, true
		if s.AccessPolicy != nil {
			sm.AccessReason = s.AccessPolicy.Reason
			sm.AccessOwner = s.AccessPolicy.OwnerBootstrap
		}
	}
	if s.Upstream != nil {
		sm.Upstream = buildUpstream(s)
	}
	return sm
}

func buildHealthCheck(hc *FactsHealthCheck) hcModel {
	m := hcModel{
		Interval: firstNonEmpty(hc.Interval, "30s"),
		Timeout:  firstNonEmpty(hc.Timeout, "10s"),
		Retries:  firstPositive(hc.Retries, 3),
	}
	if hc.Type == "command" || (hc.Type == "" && hc.Command != "") {
		m.Command = hc.Command
	} else {
		m.HTTP = true
		m.Path = firstNonEmpty(hc.Path, "/")
		m.Port = hc.Port
		m.Scheme = firstNonEmpty(hc.Scheme, "http")
	}
	return m
}

func buildSecurity(sec *FactsSecurity) secModel {
	out := secModel{NoNewPrivileges: true, CapDrop: []string{"ALL"}}
	if sec != nil {
		out.ReadOnly = sec.ReadOnly
		out.Tmpfs = sec.Tmpfs
		out.PidsLimit = sec.PidsLimit
		if len(sec.CapDrop) > 0 && !containsFold(sec.CapDrop, "ALL") {
			out.CapDrop = append([]string{"ALL"}, sec.CapDrop...)
		}
	}
	return out
}

func sortedEnv(env map[string]string) []kv {
	if len(env) == 0 {
		return nil
	}
	keys := make([]string, 0, len(env))
	for k := range env {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	out := make([]kv, 0, len(keys))
	for _, k := range keys {
		out = append(out, kv{Key: k, Value: env[k]})
	}
	return out
}

func buildUpstream(s *FactsService) *upstreamModel {
	um := &upstreamModel{
		GitHub:        s.Upstream.GitHub,
		RegistryImage: firstNonEmpty(s.Upstream.RegistryImage, s.Image),
		Track:         firstNonEmpty(s.Upstream.Track, "minor"),
		PinLine:       s.Upstream.PinLine,
	}
	um.HasGitHub = um.GitHub != ""
	if s.Upstream.OSV != nil {
		um.OSVEcosystem = s.Upstream.OSV.Ecosystem
		um.OSVName = s.Upstream.OSV.Name
		um.HasOSV = um.OSVEcosystem != ""
	}
	return um
}

func firstNonEmpty(a, b string) string {
	if a != "" {
		return a
	}
	return b
}

func firstPositive(a, b int) int {
	if a > 0 {
		return a
	}
	return b
}

func containsFold(list []string, want string) bool {
	for _, s := range list {
		if strings.EqualFold(s, want) {
			return true
		}
	}
	return false
}
