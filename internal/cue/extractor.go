package cue

import (
	"fmt"
	"path/filepath"
	"strings"

	"cuelang.org/go/cue"
	"cuelang.org/go/cue/cuecontext"
	"cuelang.org/go/cue/load"
)

// ServiceDef represents an extracted service definition from CUE.
type ServiceDef struct {
	Name          string
	DisplayName   string
	Category      string
	Type          string
	Required      bool
	Enabled       bool
	Image         string
	Tag           string
	Upstream      *UpstreamDef
	Command       []string
	Description   string
	Needs         []string
	RestartPolicy string
	Ports         []PortDef
	Volumes       []VolumeDef
	Environment   map[string]string
	Labels        map[string]string
	HealthCheck   *HealthCheckDef
	Resources     *ResourceDef
	TraefikRule   string
	TraefikPort   int
	// TraefikEnabled is true when network.traefik.enabled is set, i.e. the
	// service is externally routed and therefore requires an accessPolicy.
	TraefikEnabled bool
	// Security mirrors the module house-hardening block (#ServiceDefinition
	// allows `security` as an open extension used by every real module).
	Security *SecurityDef
	// AccessPolicy mirrors #ServiceDefinition.accessPolicy: the outer/app auth
	// posture. Required for Traefik-routed services (Golden Rules §4.1/§4.8).
	AccessPolicy *AccessPolicyDef
	OutputURL    string
	OutputDesc   string

	// Subdomain routing (from CUE #ServiceDefinition.subdomain)
	SubdomainKey    string
	SubdomainNested string
	SubdomainFlat   string

	// Dashboard card (from CUE #ServiceDefinition.dashboard)
	DashboardIcon      string
	DashboardOrder     int
	DashboardSection   string
	DashboardBadge     string
	DashboardEnableVar string
}

// ApplicationPresentation mirrors #ApplicationPresentation: the catalog
// presentation of one application — our guide for it, its official clients
// (store entries and installer downloads) and its upstream vendor. It lives
// on the module, keyed by the catalog application id (the module slug).
type ApplicationPresentation struct {
	GuideURL string
	Clients  []ServiceClient
	Vendor   *ServiceVendor
	// Embed is "allowed" or "blocked" as declared; empty means blocked.
	Embed string
}

// ServiceVendor mirrors #ServiceVendor: the upstream project of an application.
type ServiceVendor struct {
	Name    string
	Website string
	Docs    string
	License string
	Support []ServiceSupportLink
}

// ServiceSupportLink is one place to support the developers (donate, sponsor, purchase).
type ServiceSupportLink struct {
	Kind string
	URL  string
}

// ServiceClient mirrors #ServiceClient: one official store entry or installer
// download of an application for one platform.
type ServiceClient struct {
	Platform string
	Kind     string
	URL      string
}

// UpstreamDef mirrors #ServiceDefinition.upstream (ADR-0028): watch
// coordinates consumed by the Admin tool_release_watch job. Watch metadata
// only — deliberately excluded from the module contract hash.
type UpstreamDef struct {
	GitHubRepo    string
	RegistryImage string
	Track         string
	PinLine       string
	OSVEcosystem  string
	OSVName       string
}

// PortDef represents a port mapping.
type PortDef struct {
	Host      int
	Container int
	Protocol  string
}

// VolumeDef represents a volume mount.
type VolumeDef struct {
	Source   string
	Target   string
	Type     string // "bind" or "volume"
	ReadOnly bool
}

// HealthCheckDef represents a health check.
type HealthCheckDef struct {
	Test        []string
	Path        string
	Port        int
	Scheme      string
	Interval    string
	Timeout     string
	Retries     int
	StartPeriod string
}

// ResourceDef represents resource limits.
type ResourceDef struct {
	Memory    string
	MemoryMax string
	CPUs      float64
}

// SecurityDef mirrors the module house-hardening `security` block. Every real
// module declares it (noNewPrivileges + capDrop ALL is the house default);
// `stackkit module lint` asserts its presence.
type SecurityDef struct {
	NoNewPrivileges bool
	CapDrop         []string
	ReadOnly        bool
	Tmpfs           []string
}

// HasCapDropAll reports whether the service drops all Linux capabilities.
func (s *SecurityDef) HasCapDropAll() bool {
	for _, c := range s.CapDrop {
		if strings.EqualFold(c, "ALL") {
			return true
		}
	}
	return false
}

// AccessPolicyDef mirrors #ServiceDefinition.accessPolicy. Traefik-routed
// services must declare an outer auth posture (Golden Rules §4.1/§4.8).
type AccessPolicyDef struct {
	OuterAuth string
	AppAuth   string
}

// Extractor reads CUE service definitions and returns Go structs.
type Extractor struct {
	ctx         *cue.Context
	stackkitDir string
}

// NewExtractor creates a new CUE service extractor.
func NewExtractor(stackkitDir string) *Extractor {
	return &Extractor{
		ctx:         cuecontext.New(),
		stackkitDir: stackkitDir,
	}
}

// ExtractServicesFromModules scans the modules directory and extracts services
// from each module's Contract. This replaces the legacy variant-based extraction.
//
// All module packages are loaded in one load.Instances call so they share one
// build.Instance per imported package and foundation is parsed and compiled
// once rather than once per module.
func (e *Extractor) ExtractServicesFromModules(modulesDir string) ([]ServiceDef, error) {
	modulePaths, err := discoverModulePaths(modulesDir)
	if err != nil {
		return nil, err
	}
	if len(modulePaths) == 0 {
		return nil, nil
	}

	args := make([]string, len(modulePaths))
	for i, mp := range modulePaths {
		args[i] = "./" + filepath.ToSlash(mp.Name)
	}
	instances := load.Instances(args, cueLoadConfig(modulesDir, modulesDir))
	if len(instances) != len(modulePaths) {
		return nil, fmt.Errorf("loaded %d CUE instances for %d modules in %s", len(instances), len(modulePaths), modulesDir)
	}

	var allServices []ServiceDef
	for i, mp := range modulePaths {
		inst := instances[i]
		if inst.Err != nil {
			return nil, fmt.Errorf("failed to extract services from module %s: failed to load CUE instance: %w", mp.Name, inst.Err)
		}
		value := e.ctx.BuildInstance(inst)
		if err := value.Err(); err != nil {
			return nil, fmt.Errorf("failed to extract services from module %s: failed to build CUE value: %w", mp.Name, err)
		}
		services := value.LookupPath(cue.ParsePath("Contract.services"))
		if !services.Exists() {
			continue
		}
		extracted, err := e.extractFromCollection(services)
		if err != nil {
			return nil, fmt.Errorf("failed to extract services from module %s: %w", mp.Name, err)
		}
		allServices = append(allServices, extracted...)
	}

	return allServices, nil
}

// extractModuleServices loads a single module's CUE package and extracts its services.
func (e *Extractor) extractModuleServices(modulePath string) ([]ServiceDef, error) {
	cfg := cueLoadConfig(modulePath, modulePath)

	instances := load.Instances([]string{"."}, cfg)
	if len(instances) == 0 {
		return nil, fmt.Errorf("no CUE files found in %s", modulePath)
	}

	inst := instances[0]
	if inst.Err != nil {
		return nil, fmt.Errorf("failed to load CUE instance: %w", inst.Err)
	}

	value := e.ctx.BuildInstance(inst)
	if err := value.Err(); err != nil {
		return nil, fmt.Errorf("failed to build CUE value: %w", err)
	}

	// Look up Contract.services — the map of service definitions in this module
	services := value.LookupPath(cue.ParsePath("Contract.services"))
	if !services.Exists() {
		return nil, nil // Module with no services is valid (e.g., infrastructure-only modules)
	}

	return e.extractFromCollection(services)
}

// extractFromCollection iterates over the fields in a service collection
// and extracts each service definition.
func (e *Extractor) extractFromCollection(collection cue.Value) ([]ServiceDef, error) {
	var services []ServiceDef

	iter, err := collection.Fields(cue.Optional(true))
	if err != nil {
		return nil, fmt.Errorf("failed to iterate service collection: %w", err)
	}

	for iter.Next() {
		svc, err := e.extractService(iter.Value())
		if err != nil {
			return nil, fmt.Errorf("failed to extract service %s: %w", iter.Selector().String(), err)
		}
		services = append(services, svc)
	}

	return services, nil
}

// extractService extracts a single service definition from a CUE value.
func (e *Extractor) extractService(v cue.Value) (ServiceDef, error) {
	svc := ServiceDef{
		Enabled:       true,
		RestartPolicy: "unless-stopped",
		Environment:   make(map[string]string),
		Labels:        make(map[string]string),
	}

	// Basic fields
	svc.Name = stringField(v, "name")
	svc.DisplayName = stringField(v, "displayName")
	svc.Category = stringField(v, "category")
	svc.Type = stringField(v, "type")
	svc.Image = stringField(v, "image")
	svc.Tag = stringField(v, "tag")
	if up := v.LookupPath(cue.ParsePath("upstream")); up.Exists() {
		svc.Upstream = &UpstreamDef{
			GitHubRepo:    stringField(up, "github.repo"),
			RegistryImage: stringField(up, "registry.image"),
			Track:         stringFieldOr(up, "track", "minor"),
			PinLine:       stringField(up, "pinLine"),
			OSVEcosystem:  stringField(up, "osv.ecosystem"),
			OSVName:       stringField(up, "osv.name"),
		}
	}
	svc.Command = stringOrListField(v, "command")
	svc.Description = stringField(v, "description")
	svc.RestartPolicy = stringFieldOr(v, "restartPolicy", "unless-stopped")

	if req := v.LookupPath(cue.ParsePath("required")); req.Exists() {
		b, _ := req.Bool()
		svc.Required = b
	}
	if en := v.LookupPath(cue.ParsePath("enabled")); en.Exists() {
		b, _ := en.Bool()
		svc.Enabled = b
	}

	// Needs (dependencies)
	if needs := v.LookupPath(cue.ParsePath("needs")); needs.Exists() {
		iter, _ := needs.List()
		for iter.Next() {
			s, _ := iter.Value().String()
			svc.Needs = append(svc.Needs, s)
		}
	}

	// Network: ports
	if ports := v.LookupPath(cue.ParsePath("network.ports")); ports.Exists() {
		iter, _ := ports.List()
		for iter.Next() {
			p := iter.Value()
			pd := PortDef{
				Protocol: stringFieldOr(p, "protocol", "tcp"),
			}
			if h := p.LookupPath(cue.ParsePath("host")); h.Exists() {
				n, _ := h.Int64()
				pd.Host = int(n)
			}
			if c := p.LookupPath(cue.ParsePath("container")); c.Exists() {
				n, _ := c.Int64()
				pd.Container = int(n)
			}
			svc.Ports = append(svc.Ports, pd)
		}
	}

	// Network: traefik
	if traefik := v.LookupPath(cue.ParsePath("network.traefik")); traefik.Exists() {
		svc.TraefikRule = stringField(traefik, "rule")
		if port := traefik.LookupPath(cue.ParsePath("port")); port.Exists() {
			n, _ := port.Int64()
			svc.TraefikPort = int(n)
		}
		if en := traefik.LookupPath(cue.ParsePath("enabled")); en.Exists() {
			b, _ := en.Bool()
			svc.TraefikEnabled = b
		}
	}

	// Security (house-hardening block, consumed by `stackkit module lint`).
	if sec := v.LookupPath(cue.ParsePath("security")); sec.Exists() {
		sd := &SecurityDef{}
		if b := sec.LookupPath(cue.ParsePath("noNewPrivileges")); b.Exists() {
			val, _ := b.Bool()
			sd.NoNewPrivileges = val
		}
		if b := sec.LookupPath(cue.ParsePath("readOnly")); b.Exists() {
			val, _ := b.Bool()
			sd.ReadOnly = val
		}
		if caps := sec.LookupPath(cue.ParsePath("capDrop")); caps.Exists() {
			iter, _ := caps.List()
			for iter.Next() {
				if s, err := iter.Value().String(); err == nil {
					sd.CapDrop = append(sd.CapDrop, s)
				}
			}
		}
		if tm := sec.LookupPath(cue.ParsePath("tmpfs")); tm.Exists() {
			iter, _ := tm.List()
			for iter.Next() {
				if s, err := iter.Value().String(); err == nil {
					sd.Tmpfs = append(sd.Tmpfs, s)
				}
			}
		}
		svc.Security = sd
	}

	// Access policy (required for Traefik-routed services).
	if ap := v.LookupPath(cue.ParsePath("accessPolicy")); ap.Exists() {
		svc.AccessPolicy = &AccessPolicyDef{
			OuterAuth: stringField(ap, "outerAuth"),
			AppAuth:   stringField(ap, "appAuth"),
		}
	}

	// Volumes
	if vols := v.LookupPath(cue.ParsePath("volumes")); vols.Exists() {
		iter, _ := vols.List()
		for iter.Next() {
			vol := iter.Value()
			vd := VolumeDef{
				Source: stringField(vol, "source"),
				Target: stringField(vol, "target"),
				Type:   stringFieldOr(vol, "type", "volume"),
			}
			if ro := vol.LookupPath(cue.ParsePath("readOnly")); ro.Exists() {
				b, _ := ro.Bool()
				vd.ReadOnly = b
			}
			svc.Volumes = append(svc.Volumes, vd)
		}
	}

	// Environment
	if env := v.LookupPath(cue.ParsePath("environment")); env.Exists() {
		iter, _ := env.Fields()
		for iter.Next() {
			k := iter.Selector().String()
			// Remove quotes from CUE field selectors
			k = strings.Trim(k, "\"")
			s, _ := iter.Value().String()
			svc.Environment[k] = s
		}
	}

	// Labels
	if labels := v.LookupPath(cue.ParsePath("labels")); labels.Exists() {
		iter, _ := labels.Fields()
		for iter.Next() {
			k := iter.Selector().String()
			k = strings.Trim(k, "\"")
			s, _ := iter.Value().String()
			svc.Labels[k] = s
		}
	}

	// Health check
	if hc := v.LookupPath(cue.ParsePath("healthCheck")); hc.Exists() {
		if en := hc.LookupPath(cue.ParsePath("enabled")); en.Exists() {
			b, _ := en.Bool()
			if b {
				hcd := &HealthCheckDef{
					Path:        stringField(hc, "http.path"),
					Scheme:      stringFieldOr(hc, "http.scheme", "http"),
					Interval:    stringFieldOr(hc, "interval", "30s"),
					Timeout:     stringFieldOr(hc, "timeout", "5s"),
					StartPeriod: stringFieldOr(hc, "startPeriod", "10s"),
				}
				if port := hc.LookupPath(cue.ParsePath("http.port")); port.Exists() {
					n, _ := port.Int64()
					hcd.Port = int(n)
				}
				if test := hc.LookupPath(cue.ParsePath("test")); test.Exists() {
					iter, _ := test.List()
					for iter.Next() {
						s, _ := iter.Value().String()
						hcd.Test = append(hcd.Test, s)
					}
				}
				if len(hcd.Test) == 0 {
					if command := stringField(hc, "command"); command != "" {
						hcd.Test = []string{"CMD-SHELL", command}
					}
				}
				if retries := hc.LookupPath(cue.ParsePath("retries")); retries.Exists() {
					n, _ := retries.Int64()
					hcd.Retries = int(n)
				}
				svc.HealthCheck = hcd
			}
		}
	}

	// Resources
	if res := v.LookupPath(cue.ParsePath("resources")); res.Exists() {
		rd := &ResourceDef{
			Memory:    stringField(res, "memory"),
			MemoryMax: stringField(res, "memoryMax"),
		}
		if cpus := res.LookupPath(cue.ParsePath("cpus")); cpus.Exists() {
			f, _ := cpus.Float64()
			rd.CPUs = f
		}
		svc.Resources = rd
	}

	// Output
	if out := v.LookupPath(cue.ParsePath("output")); out.Exists() {
		svc.OutputURL = stringField(out, "url")
		svc.OutputDesc = stringField(out, "description")
	}

	// Subdomain routing
	if sub := v.LookupPath(cue.ParsePath("subdomain")); sub.Exists() {
		svc.SubdomainKey = stringField(sub, "key")
		svc.SubdomainNested = stringField(sub, "nested")
		svc.SubdomainFlat = stringField(sub, "flat")
	}

	// Dashboard card
	if dash := v.LookupPath(cue.ParsePath("dashboard")); dash.Exists() {
		svc.DashboardIcon = stringField(dash, "icon")
		svc.DashboardSection = stringField(dash, "section")
		svc.DashboardBadge = stringField(dash, "badge")
		svc.DashboardEnableVar = stringField(dash, "enableVar")
		if order := dash.LookupPath(cue.ParsePath("order")); order.Exists() {
			n, _ := order.Int64()
			svc.DashboardOrder = int(n)
		}
	}

	return svc, nil
}

// stringField extracts a string from a CUE value path, returning "" on error.
func stringField(v cue.Value, path string) string {
	f := v.LookupPath(cue.ParsePath(path))
	if !f.Exists() {
		return ""
	}
	s, _ := f.String()
	return s
}

func stringOrListField(v cue.Value, path string) []string {
	f := v.LookupPath(cue.ParsePath(path))
	if !f.Exists() {
		return nil
	}
	if iter, err := f.List(); err == nil {
		var values []string
		for iter.Next() {
			if s, err := iter.Value().String(); err == nil {
				values = append(values, s)
			}
		}
		return values
	}
	if s, err := f.String(); err == nil && s != "" {
		return []string{s}
	}
	return nil
}

// stringFieldOr extracts a string with a default fallback.
func stringFieldOr(v cue.Value, path, def string) string {
	s := stringField(v, path)
	if s == "" {
		return def
	}
	return s
}
