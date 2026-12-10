package cue

import (
	"crypto/sha256"
	"encoding/binary"
	"fmt"
	"hash"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"cuelang.org/go/cue"
	"cuelang.org/go/cue/build"
	"cuelang.org/go/cue/cuecontext"
	"cuelang.org/go/cue/load"
)

// ModuleContract represents a full extracted #ModuleContract from a module's CUE definition.
type ModuleContract struct {
	Metadata     ModuleMetadata
	Delivery     *ModuleDelivery
	Requires     *RequiresSpec
	Provides     *ProvidesSpec
	Settings     *SettingsSpec
	Services     map[string]ServiceDef
	Provisioners map[string]ProvisionerDef
	Enabled      bool
	// Placement is the module's placement eligibility (#PlacementSupport).
	// nil means the module did not declare it; the CUE safe-open defaults
	// apply (eligible for local-only/standard, not managed-serverless).
	Placement *PlacementSupport
	// Presentation is the application presentation (#ApplicationPresentation):
	// the catalog facts for the application this module ships — guide, clients
	// and vendor — keyed by the catalog application id (Metadata.Name). nil
	// means the module declares none and the catalog omits the application.
	Presentation *ApplicationPresentation
}

// PlacementSupport mirrors foundation/placement.cue #PlacementSupport: publishable
// eligibility metadata, not realization.
type PlacementSupport struct {
	LocalOnly             bool
	Standard              bool
	ManagedServerless     bool
	ManagedAppFit         bool
	MaxMemoryMB           int64
	RequiresDockerSocket  bool
	StorageClass          string
	AdmissionPrerequisite string
	MissingAdapters       []string
	RejectionReason       string
}

func (ps *PlacementSupport) IsManagedAppEligible() bool {
	return ps != nil && ps.ManagedAppFit && strings.TrimSpace(ps.AdmissionPrerequisite) == ""
}

// EligibleForPlacement reports whether the module may be composed under the
// given placement mode. Modules without a declaration follow the CUE
// safe-open defaults: local-only/standard yes, managed-serverless no.
func (mc *ModuleContract) EligibleForPlacement(mode string) bool {
	if mc.Placement == nil {
		return mode == "local-only" || mode == "standard"
	}
	switch mode {
	case "local-only":
		return mc.Placement.LocalOnly
	case "standard":
		return mc.Placement.Standard
	case "managed-serverless":
		return mc.Placement.ManagedServerless
	default:
		return false
	}
}

// ModuleMetadata identifies a module.
type ModuleMetadata struct {
	Name        string
	DisplayName string
	Version     string
	Layer       string
	Description string
	Core        bool
	// Maturity is the release classification: "default", "opt-in", or
	// "draft". Draft modules must not claim canonical test scenarios.
	Maturity      string
	TestScenarios []string
}

// ModuleDelivery declares how a module reaches the runtime.
type ModuleDelivery struct {
	Type      string
	ManagedBy string
}

// RequiresSpec declares what a module needs from other modules and infrastructure.
type RequiresSpec struct {
	Services       map[string]RequiredService
	Infrastructure InfraRequirements
}

// RequiredService is a dependency on another module.
type RequiredService struct {
	MinVersion string
	Provides   []string
	Optional   bool
}

// InfraRequirements declares infrastructure needs.
type InfraRequirements struct {
	Docker            bool
	Network           string
	DockerSocket      bool
	PersistentStorage bool
	MinMemory         string
	Arch              string
}

// ProvidesSpec declares what a module offers.
type ProvidesSpec struct {
	Capabilities map[string]bool
	Middleware   map[string]MiddlewareDef
	Endpoints    map[string]EndpointDef
}

// MiddlewareDef represents a Traefik middleware provided by a module.
type MiddlewareDef struct {
	Type        string
	Description string
}

// EndpointDef represents an endpoint provided by a module.
type EndpointDef struct {
	URL         string
	Internal    bool
	Description string
}

// SettingsSpec holds perma (immutable) and flexible (changeable) settings.
type SettingsSpec struct {
	Perma    map[string]any
	Flexible map[string]any
}

// ProvisionerDef represents a one-shot provisioner container.
type ProvisionerDef struct {
	Image       string
	Command     string
	DependsOn   string
	Networks    []string
	Environment map[string]string
}

// ModuleReader reads and extracts ModuleContracts from CUE module definitions.
type ModuleReader struct {
	ctx *cue.Context
}

// NewModuleReader creates a new ModuleReader.
func NewModuleReader() *ModuleReader {
	return &ModuleReader{
		ctx: cuecontext.New(),
	}
}

// ReadModule reads a single module from the given directory (must contain module.cue).
func (r *ModuleReader) ReadModule(modulePath string) (ModuleContract, error) {
	return r.readModule(modulePath)
}

type moduleFoundationCacheEntry struct {
	ctx         *cue.Context
	inst        *build.Instance
	importPath  string
	fingerprint [sha256.Size]byte
	builds      int
}

const (
	maxCachedModuleFoundationRoots  = 4
	maxCachedModuleFoundationBuilds = 32
)

var (
	moduleFoundationMu    sync.Mutex
	moduleFoundationCache map[string]*moduleFoundationCacheEntry
)

func hashCUEFile(h hash.Hash, label, filePath string, buf []byte) error {
	f, err := os.Open(filePath)
	if err != nil {
		return err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return err
	}
	if info.IsDir() {
		return fmt.Errorf("%s is a directory", filePath)
	}
	_, _ = h.Write([]byte(label))
	_, _ = h.Write([]byte{0})
	n, err := io.CopyBuffer(h, f, buf)
	if err != nil {
		return err
	}
	var lenBuf [8]byte
	binary.LittleEndian.PutUint64(lenBuf[:], uint64(n)) // #nosec G115 -- n is the byte count of a successful io.CopyBuffer, never negative
	_, _ = h.Write(lenBuf[:])
	return nil
}

func hashDirCUEFiles(h hash.Hash, prefix, dir string, buf []byte) bool {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return false
	}
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".cue") {
			continue
		}
		if err := hashCUEFile(h, prefix+entry.Name(), filepath.Join(dir, entry.Name()), buf); err != nil {
			return false
		}
	}
	return true
}

func moduleFoundationFingerprint(foundationImp *build.Instance, repoRoot string) ([sha256.Size]byte, bool) {
	if foundationImp == nil || foundationImp.Dir == "" {
		return [sha256.Size]byte{}, false
	}
	absRoot, err := filepath.Abs(repoRoot)
	if err != nil {
		absRoot = filepath.Clean(repoRoot)
	}
	cleanFoundationDir := filepath.Clean(foundationImp.Dir)
	for _, bf := range foundationImp.BuildFiles {
		if bf == nil {
			continue
		}
		if bf.Source != nil {
			return [sha256.Size]byte{}, false
		}
		if bf.Filename != "" {
			fileDir := filepath.Clean(filepath.Dir(bf.Filename))
			if fileDir != cleanFoundationDir && fileDir != absRoot {
				return [sha256.Size]byte{}, false
			}
		}
	}

	h := sha256.New()
	var copyBuf [32 * 1024]byte

	modCuePath := filepath.Join(absRoot, "cue.mod", "module.cue")
	if err := hashCUEFile(h, "cue.mod/module.cue", modCuePath, copyBuf[:]); err != nil {
		if os.IsNotExist(err) {
			_, _ = h.Write([]byte("cue.mod/module.cue\x00missing\x00"))
		} else {
			return [sha256.Size]byte{}, false
		}
	}
	if absRoot != cleanFoundationDir {
		if !hashDirCUEFiles(h, "root/", absRoot, copyBuf[:]) {
			return [sha256.Size]byte{}, false
		}
	}
	if !hashDirCUEFiles(h, "foundation/", cleanFoundationDir, copyBuf[:]) {
		return [sha256.Size]byte{}, false
	}

	var sum [sha256.Size]byte
	h.Sum(sum[:0])
	return sum, true
}

func findDirectModuleFoundationImport(repoRoot string, inst *build.Instance) (int, *build.Instance) {
	if repoRoot == "" || inst == nil {
		return -1, nil
	}
	absRoot, err := filepath.Abs(repoRoot)
	if err != nil {
		absRoot = filepath.Clean(repoRoot)
	}
	wantDir := filepath.Join(absRoot, "foundation")
	for i, imp := range inst.Imports {
		if imp == nil || imp.Dir == "" || imp.Err != nil {
			continue
		}
		if filepath.Clean(imp.Dir) != wantDir {
			continue
		}
		hasLocalSubImport := false
		for _, sub := range imp.Imports {
			if sub != nil && sub.Dir != "" {
				hasLocalSubImport = true
				break
			}
		}
		if !hasLocalSubImport {
			return i, imp
		}
	}
	return -1, nil
}

// acquireModuleFoundationLocked returns a cached cue.Context and compiled
// foundation *build.Instance for foundationImp, compiling and caching it on
// miss, fingerprint change, or when the context's build budget would be
// exceeded. Calls needing more than half the budget get an uncached private
// context. Caller must hold moduleFoundationMu.
func acquireModuleFoundationLocked(foundationImp *build.Instance, fp [sha256.Size]byte, neededBuilds int) (*moduleFoundationCacheEntry, error) {
	cacheKey := filepath.Clean(foundationImp.Dir)
	entry := moduleFoundationCache[cacheKey]
	needsRebuild := entry == nil ||
		entry.fingerprint != fp ||
		entry.importPath != foundationImp.ImportPath ||
		entry.builds >= maxCachedModuleFoundationBuilds ||
		(entry.builds > 0 && entry.builds+neededBuilds > maxCachedModuleFoundationBuilds)
	if needsRebuild {
		ctx := cuecontext.New()
		if err := ctx.BuildInstance(foundationImp).Err(); err != nil {
			return nil, fmt.Errorf("failed to build CUE value: %w", err)
		}
		entry = &moduleFoundationCacheEntry{
			ctx:         ctx,
			inst:        foundationImp,
			importPath:  foundationImp.ImportPath,
			fingerprint: fp,
		}
		// A call that alone needs more than half the build budget can never be
		// followed by a reuse inside the budget, so retaining its context would
		// only pin the compiled foundation (hundreds of MiB) until the next
		// call. Hand it a private context that the caller drops on return.
		if neededBuilds > maxCachedModuleFoundationBuilds/2 {
			return entry, nil
		}
		if moduleFoundationCache == nil {
			moduleFoundationCache = make(map[string]*moduleFoundationCacheEntry, maxCachedModuleFoundationRoots)
		} else if _, replacing := moduleFoundationCache[cacheKey]; !replacing && len(moduleFoundationCache) >= maxCachedModuleFoundationRoots {
			clear(moduleFoundationCache)
		}
		moduleFoundationCache[cacheKey] = entry
	}
	return entry, nil
}

// ReadAllModules scans the modules directory and extracts all ModuleContracts.
//
// All module packages are loaded in one load.Instances call, so they share
// one build.Instance per imported package and foundation is parsed and
// compiled once rather than once per module. Results keep discovery order (sorted
// directory names), and a failure names the module it belongs to.
func (r *ModuleReader) ReadAllModules(modulesDir string) ([]ModuleContract, error) {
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
	cfg := cueLoadConfig(modulesDir, modulesDir)
	instances := load.Instances(args, cfg)
	if len(instances) != len(modulePaths) {
		return nil, fmt.Errorf("loaded %d CUE instances for %d modules in %s", len(instances), len(modulePaths), modulesDir)
	}
	for i, inst := range instances {
		if inst.Err != nil {
			return nil, fmt.Errorf("failed to read module %s: failed to load CUE instance: %w", modulePaths[i].Name, inst.Err)
		}
	}

	// Reuse a fingerprint-validated compiled foundation instance across calls
	// when modules import the repository's local foundation package.
	if cfg.ModuleRoot != "" {
		var firstFoundation *build.Instance
		firstFoundationIdx := -1
		for i, inst := range instances {
			if _, imp := findDirectModuleFoundationImport(cfg.ModuleRoot, inst); imp != nil {
				firstFoundation = imp
				firstFoundationIdx = i
				break
			}
		}
		if firstFoundation != nil {
			if fp, ok := moduleFoundationFingerprint(firstFoundation, cfg.ModuleRoot); ok {
				moduleFoundationMu.Lock()
				defer moduleFoundationMu.Unlock()

				entry, err := acquireModuleFoundationLocked(firstFoundation, fp, len(modulePaths))
				if err != nil {
					return nil, fmt.Errorf("failed to read module %s: %w", modulePaths[firstFoundationIdx].Name, err)
				}
				contracts := make([]ModuleContract, 0, len(modulePaths))
				for i, mp := range modulePaths {
					inst := instances[i]
					if idx, imp := findDirectModuleFoundationImport(cfg.ModuleRoot, inst); idx >= 0 && imp.ImportPath == entry.importPath {
						inst.Imports[idx] = entry.inst
					}
					entry.builds++
					contract, err := contractFromValue(entry.ctx.BuildInstance(inst), mp.Path)
					if err != nil {
						return nil, fmt.Errorf("failed to read module %s: %w", mp.Name, err)
					}
					mc, err := r.extractContract(contract)
					if err != nil {
						return nil, fmt.Errorf("failed to read module %s: %w", mp.Name, err)
					}
					contracts = append(contracts, mc)
				}
				return contracts, nil
			}
		}
	}

	// The instances share one build.Instance per imported package, and the
	// context caches compiled packages per build.Instance, so foundation is
	// compiled on the first BuildInstance and reused by the rest.
	contracts := make([]ModuleContract, 0, len(modulePaths))
	for i, mp := range modulePaths {
		contract, err := contractFromValue(r.ctx.BuildInstance(instances[i]), mp.Path)
		if err != nil {
			return nil, fmt.Errorf("failed to read module %s: %w", mp.Name, err)
		}
		mc, err := r.extractContract(contract)
		if err != nil {
			return nil, fmt.Errorf("failed to read module %s: %w", mp.Name, err)
		}
		contracts = append(contracts, mc)
	}

	return contracts, nil
}

// readModule loads a single module's CUE and extracts its Contract.
func (r *ModuleReader) readModule(modulePath string) (ModuleContract, error) {
	cfg := cueLoadConfig(modulePath, modulePath)

	instances := load.Instances([]string{"."}, cfg)
	if len(instances) == 0 {
		return ModuleContract{}, fmt.Errorf("no CUE files found in %s", modulePath)
	}

	inst := instances[0]
	if inst.Err != nil {
		return ModuleContract{}, fmt.Errorf("failed to load CUE instance: %w", inst.Err)
	}

	if idx, foundationImp := findDirectModuleFoundationImport(cfg.ModuleRoot, inst); idx >= 0 {
		if fp, ok := moduleFoundationFingerprint(foundationImp, cfg.ModuleRoot); ok {
			moduleFoundationMu.Lock()
			defer moduleFoundationMu.Unlock()

			entry, err := acquireModuleFoundationLocked(foundationImp, fp, 1)
			if err != nil {
				return ModuleContract{}, err
			}
			inst.Imports[idx] = entry.inst
			entry.builds++
			contract, err := contractFromValue(entry.ctx.BuildInstance(inst), modulePath)
			if err != nil {
				return ModuleContract{}, err
			}
			return r.extractContract(contract)
		}
	}

	contract, err := contractFromValue(r.ctx.BuildInstance(inst), modulePath)
	if err != nil {
		return ModuleContract{}, err
	}
	return r.extractContract(contract)
}

// contractFromValue checks a built module value and returns its Contract field.
func contractFromValue(value cue.Value, modulePath string) (cue.Value, error) {
	if err := value.Err(); err != nil {
		return cue.Value{}, fmt.Errorf("failed to build CUE value: %w", err)
	}
	contract := value.LookupPath(cue.ParsePath("Contract"))
	if !contract.Exists() {
		return cue.Value{}, fmt.Errorf("module at %s has no Contract definition", modulePath)
	}
	return contract, nil
}

// extractContract extracts a ModuleContract from a CUE Contract value.
func (r *ModuleReader) extractContract(v cue.Value) (ModuleContract, error) {
	mc := ModuleContract{
		Enabled:  true,
		Services: make(map[string]ServiceDef),
	}

	// Metadata
	if meta := v.LookupPath(cue.ParsePath("metadata")); meta.Exists() {
		mc.Metadata = r.extractMetadata(meta)
	}

	// Delivery
	if delivery := v.LookupPath(cue.ParsePath("delivery")); delivery.Exists() {
		mc.Delivery = r.extractDelivery(delivery)
	}

	// Enabled
	if en := v.LookupPath(cue.ParsePath("enabled")); en.Exists() {
		b, _ := en.Bool()
		mc.Enabled = b
	}

	// Requires
	if req := v.LookupPath(cue.ParsePath("requires")); req.Exists() {
		mc.Requires = r.extractRequires(req)
	}

	// Provides
	if prov := v.LookupPath(cue.ParsePath("provides")); prov.Exists() {
		mc.Provides = r.extractProvides(prov)
	}

	// Settings
	if settings := v.LookupPath(cue.ParsePath("settings")); settings.Exists() {
		mc.Settings = r.extractSettings(settings)
	}

	// Services
	if services := v.LookupPath(cue.ParsePath("services")); services.Exists() {
		iter, err := services.Fields(cue.Optional(true))
		if err != nil {
			return mc, fmt.Errorf("failed to iterate services: %w", err)
		}
		for iter.Next() {
			svcName := strings.Trim(iter.Selector().String(), "\"")
			svc, err := r.extractServiceDef(iter.Value())
			if err != nil {
				return mc, fmt.Errorf("failed to extract service %s: %w", svcName, err)
			}
			mc.Services[svcName] = svc
		}
	}

	// Application presentation
	if pres := v.LookupPath(cue.ParsePath("presentation")); pres.Exists() {
		mc.Presentation = extractPresentation(pres)
	}

	// Placement eligibility
	if ps := v.LookupPath(cue.ParsePath("placementSupport")); ps.Exists() {
		if err := ps.Validate(cue.Concrete(true)); err != nil {
			return mc, fmt.Errorf("invalid placement support: %w", err)
		}
		mc.Placement = r.extractPlacementSupport(ps)
	}

	// Provisioners
	if provs := v.LookupPath(cue.ParsePath("provisioners")); provs.Exists() {
		mc.Provisioners = make(map[string]ProvisionerDef)
		iter, err := provs.Fields(cue.Optional(true))
		if err != nil {
			return mc, fmt.Errorf("failed to iterate provisioners: %w", err)
		}
		for iter.Next() {
			name := strings.Trim(iter.Selector().String(), "\"")
			prov := r.extractProvisioner(iter.Value())
			mc.Provisioners[name] = prov
		}
	}

	return mc, nil
}

func (r *ModuleReader) extractMetadata(v cue.Value) ModuleMetadata {
	meta := ModuleMetadata{Core: true}
	meta.Name = stringField(v, "name")
	meta.DisplayName = stringField(v, "displayName")
	meta.Version = stringField(v, "version")
	meta.Layer = stringField(v, "layer")
	meta.Description = stringField(v, "description")
	meta.Maturity = stringField(v, "maturity")
	if core := v.LookupPath(cue.ParsePath("core")); core.Exists() {
		b, _ := core.Bool()
		meta.Core = b
	}
	if scenarios := v.LookupPath(cue.ParsePath("testScenarios")); scenarios.Exists() {
		iter, _ := scenarios.List()
		for iter.Next() {
			if s, err := iter.Value().String(); err == nil && s != "" {
				meta.TestScenarios = append(meta.TestScenarios, s)
			}
		}
	}
	return meta
}

// extractPlacementSupport decodes a #PlacementSupport value. CUE fills the
// schema defaults (*true/*true/*false), so concrete bools are always present.
func (r *ModuleReader) extractPlacementSupport(v cue.Value) *PlacementSupport {
	ps := &PlacementSupport{LocalOnly: true, Standard: true}
	if b := v.LookupPath(cue.ParsePath("local_only")); b.Exists() {
		if val, err := b.Bool(); err == nil {
			ps.LocalOnly = val
		}
	}
	if b := v.LookupPath(cue.ParsePath("standard")); b.Exists() {
		if val, err := b.Bool(); err == nil {
			ps.Standard = val
		}
	}
	if b := v.LookupPath(cue.ParsePath("managed_serverless")); b.Exists() {
		if val, err := b.Bool(); err == nil {
			ps.ManagedServerless = val
		}
	}
	ps.ManagedAppFit, _ = v.LookupPath(cue.ParsePath("managed_app_fit")).Bool()
	ps.MaxMemoryMB, _ = v.LookupPath(cue.ParsePath("max_memory_mb")).Int64()
	ps.RequiresDockerSocket, _ = v.LookupPath(cue.ParsePath("requires_docker_socket")).Bool()
	ps.StorageClass, _ = v.LookupPath(cue.ParsePath("storage_class")).String()
	ps.AdmissionPrerequisite, _ = v.LookupPath(cue.ParsePath("admission_prerequisite")).String()
	if adapters := v.LookupPath(cue.ParsePath("missing_adapters")); adapters.Exists() {
		iter, _ := adapters.List()
		for iter.Next() {
			if s, err := iter.Value().String(); err == nil && s != "" {
				ps.MissingAdapters = append(ps.MissingAdapters, s)
			}
		}
	}
	ps.RejectionReason = stringField(v, "rejection_reason")
	return ps
}

// extractPresentation decodes a #ApplicationPresentation value: guide URL,
// official clients, the upstream vendor and the embed decision.
func extractPresentation(v cue.Value) *ApplicationPresentation {
	p := &ApplicationPresentation{
		GuideURL: stringField(v, "guideUrl"),
		Embed:    stringField(v, "embed"),
	}
	if list, err := v.LookupPath(cue.ParsePath("clients")).List(); err == nil {
		for list.Next() {
			item := list.Value()
			p.Clients = append(p.Clients, ServiceClient{
				Platform: stringField(item, "platform"),
				Kind:     stringField(item, "kind"),
				URL:      stringField(item, "url"),
			})
		}
	}
	if vendor := v.LookupPath(cue.ParsePath("vendor")); vendor.Exists() {
		nv := &ServiceVendor{
			Name:    stringField(vendor, "name"),
			Website: stringField(vendor, "website"),
			Docs:    stringField(vendor, "docs"),
			License: stringField(vendor, "license"),
		}
		if list, err := vendor.LookupPath(cue.ParsePath("support")).List(); err == nil {
			for list.Next() {
				item := list.Value()
				nv.Support = append(nv.Support, ServiceSupportLink{Kind: stringField(item, "kind"), URL: stringField(item, "url")})
			}
		}
		p.Vendor = nv
	}
	return p
}

func (r *ModuleReader) extractDelivery(v cue.Value) *ModuleDelivery {
	return &ModuleDelivery{
		Type:      stringField(v, "type"),
		ManagedBy: stringField(v, "managedBy"),
	}
}

func (r *ModuleReader) extractRequires(v cue.Value) *RequiresSpec {
	req := &RequiresSpec{
		Services: make(map[string]RequiredService),
	}

	if svcs := v.LookupPath(cue.ParsePath("services")); svcs.Exists() {
		iter, _ := svcs.Fields(cue.Optional(true))
		for iter.Next() {
			name := strings.Trim(iter.Selector().String(), "\"")
			rs := RequiredService{}
			rs.MinVersion = stringField(iter.Value(), "minVersion")
			rs.Optional = false
			if opt := iter.Value().LookupPath(cue.ParsePath("optional")); opt.Exists() {
				b, _ := opt.Bool()
				rs.Optional = b
			}
			if provides := iter.Value().LookupPath(cue.ParsePath("provides")); provides.Exists() {
				listIter, _ := provides.List()
				for listIter.Next() {
					s, _ := listIter.Value().String()
					rs.Provides = append(rs.Provides, s)
				}
			}
			req.Services[name] = rs
		}
	}

	if infra := v.LookupPath(cue.ParsePath("infrastructure")); infra.Exists() {
		req.Infrastructure = InfraRequirements{}
		if docker := infra.LookupPath(cue.ParsePath("docker")); docker.Exists() {
			b, _ := docker.Bool()
			req.Infrastructure.Docker = b
		}
		req.Infrastructure.Network = stringField(infra, "network")
		if ds := infra.LookupPath(cue.ParsePath("dockerSocket")); ds.Exists() {
			b, _ := ds.Bool()
			req.Infrastructure.DockerSocket = b
		}
		if ps := infra.LookupPath(cue.ParsePath("persistentStorage")); ps.Exists() {
			b, _ := ps.Bool()
			req.Infrastructure.PersistentStorage = b
		}
		req.Infrastructure.MinMemory = stringField(infra, "minMemory")
		req.Infrastructure.Arch = stringField(infra, "arch")
	}

	return req
}

func (r *ModuleReader) extractProvides(v cue.Value) *ProvidesSpec {
	prov := &ProvidesSpec{
		Capabilities: make(map[string]bool),
		Middleware:   make(map[string]MiddlewareDef),
		Endpoints:    make(map[string]EndpointDef),
	}

	if caps := v.LookupPath(cue.ParsePath("capabilities")); caps.Exists() {
		iter, _ := caps.Fields(cue.Optional(true))
		for iter.Next() {
			name := strings.Trim(iter.Selector().String(), "\"")
			b, _ := iter.Value().Bool()
			prov.Capabilities[name] = b
		}
	}

	if mw := v.LookupPath(cue.ParsePath("middleware")); mw.Exists() {
		iter, _ := mw.Fields(cue.Optional(true))
		for iter.Next() {
			name := strings.Trim(iter.Selector().String(), "\"")
			md := MiddlewareDef{
				Type:        stringField(iter.Value(), "type"),
				Description: stringField(iter.Value(), "description"),
			}
			prov.Middleware[name] = md
		}
	}

	if eps := v.LookupPath(cue.ParsePath("endpoints")); eps.Exists() {
		iter, _ := eps.Fields(cue.Optional(true))
		for iter.Next() {
			name := strings.Trim(iter.Selector().String(), "\"")
			ep := EndpointDef{
				URL:         stringField(iter.Value(), "url"),
				Description: stringField(iter.Value(), "description"),
			}
			if internal := iter.Value().LookupPath(cue.ParsePath("internal")); internal.Exists() {
				b, _ := internal.Bool()
				ep.Internal = b
			}
			prov.Endpoints[name] = ep
		}
	}

	return prov
}

func (r *ModuleReader) extractSettings(v cue.Value) *SettingsSpec {
	s := &SettingsSpec{
		Perma:    make(map[string]any),
		Flexible: make(map[string]any),
	}

	if perma := v.LookupPath(cue.ParsePath("perma")); perma.Exists() {
		iter, _ := perma.Fields(cue.Optional(true))
		for iter.Next() {
			name := strings.Trim(iter.Selector().String(), "\"")
			s.Perma[name] = cueValueToGo(iter.Value())
		}
	}

	if flex := v.LookupPath(cue.ParsePath("flexible")); flex.Exists() {
		iter, _ := flex.Fields(cue.Optional(true))
		for iter.Next() {
			name := strings.Trim(iter.Selector().String(), "\"")
			s.Flexible[name] = cueValueToGo(iter.Value())
		}
	}

	return s
}

func (r *ModuleReader) extractServiceDef(v cue.Value) (ServiceDef, error) {
	// Reuse the existing extractService logic from Extractor
	ctx := v.Context()
	if ctx == nil {
		ctx = r.ctx
	}
	ext := &Extractor{ctx: ctx}
	return ext.extractService(v)
}

func (r *ModuleReader) extractProvisioner(v cue.Value) ProvisionerDef {
	p := ProvisionerDef{
		Environment: make(map[string]string),
	}
	p.Image = stringField(v, "image")
	p.Command = stringField(v, "command")
	p.DependsOn = stringField(v, "dependsOn")

	if nets := v.LookupPath(cue.ParsePath("networks")); nets.Exists() {
		iter, _ := nets.List()
		for iter.Next() {
			s, _ := iter.Value().String()
			p.Networks = append(p.Networks, s)
		}
	}

	if env := v.LookupPath(cue.ParsePath("environment")); env.Exists() {
		iter, _ := env.Fields()
		for iter.Next() {
			k := strings.Trim(iter.Selector().String(), "\"")
			s, _ := iter.Value().String()
			p.Environment[k] = s
		}
	}

	return p
}

// cueValueToGo extracts a concrete Go value from a CUE value.
func cueValueToGo(v cue.Value) any {
	if s, err := v.String(); err == nil {
		return s
	}
	if b, err := v.Bool(); err == nil {
		return b
	}
	if n, err := v.Int64(); err == nil {
		return n
	}
	if f, err := v.Float64(); err == nil {
		return f
	}
	return nil
}

// ModulesByName returns a map of module name → ModuleContract for quick lookup.
func ModulesByName(modules []ModuleContract) map[string]ModuleContract {
	m := make(map[string]ModuleContract, len(modules))
	for _, mod := range modules {
		m[mod.Metadata.Name] = mod
	}
	return m
}
