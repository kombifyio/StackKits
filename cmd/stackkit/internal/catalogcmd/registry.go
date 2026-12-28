package catalogcmd

// registry.go implements public `stackkit registry` subcommands that inspect
// and reproduce the embedded OSS-safe snapshot under internal/registry/data/.
//
//   - `bake-from-cue`  produces a snapshot purely from the local CUE
//                      module tree. Used as the OSS bootstrap path and
//                      for offline development.
//
//   - `info`           prints a human-readable summary of the currently
//                      embedded snapshot so operators can see what the
//                      CLI would serve in offline mode.
//
// The OSS contract: a pure checkout of the public kombifyio/stackKits
// repo must build and run the CLI without an account or private service.

import (
	"encoding/json"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	skcue "github.com/kombifyio/stackkits/internal/cue"
	"github.com/kombifyio/stackkits/internal/kitio"
	"github.com/kombifyio/stackkits/internal/productkits"
	"github.com/kombifyio/stackkits/internal/registry"
	"github.com/kombifyio/stackkits/internal/servicecatalog"
	"github.com/kombifyio/stackkits/internal/usecasecatalog"
	"github.com/spf13/cobra"
)

var (
	registryBakeModulesDir string
	registryBakeOutput     string

	registryInfoJSON bool
)

var registryCmd = &cobra.Command{
	Use:   "registry",
	Short: "Manage the embedded StackKits registry snapshot",
	Long: `Manage the OSS-safe registry snapshot baked into the CLI binary.

The snapshot lives at internal/registry/data/registry_snapshot.json. Inspect
the embedded data or reproduce it deterministically from the local CUE tree.`,
}

var registryBakeCmd = &cobra.Command{
	Use:   "bake-from-cue",
	Short: "Produce a registry snapshot from the local Git/CUE tree",
	Long: `Walk modules/<slug>/module.cue plus the canonical product definitions,
compute their contract hashes, and
write the resulting Snapshot to internal/registry/data/registry_snapshot.json
(or --output).

This command is the offline OSS bootstrap path and works on a pure checkout
of the public kombifyio/stackKits repo.`,
	RunE: runRegistryBakeFromCUE,
}

var registryInfoCmd = &cobra.Command{
	Use:   "info",
	Short: "Show a summary of the embedded registry snapshot",
	RunE:  runRegistryInfo,
}

func init() {
	defaultOut := defaultSnapshotPath()

	registryBakeCmd.Flags().StringVar(&registryBakeModulesDir, "modules-dir", "modules", "Directory containing module/<slug>/module.cue")
	registryBakeCmd.Flags().StringVar(&registryBakeOutput, "output", defaultOut, "Output path for the snapshot JSON")

	registryInfoCmd.Flags().BoolVar(&registryInfoJSON, "json", false, "Print the full embedded snapshot as JSON")

	registryCmd.AddCommand(registryBakeCmd)
	registryCmd.AddCommand(registryInfoCmd)
}

// defaultSnapshotPath resolves to internal/registry/data/registry_snapshot.json
// relative to the repo root when running from a checkout, or to the
// current directory otherwise. The path is only read by the two writer
// commands; the EmbeddedClient always uses the compiled-in bytes.
func defaultSnapshotPath() string {
	return filepath.Join("internal", "registry", "data", "registry_snapshot.json")
}

func runRegistryBakeFromCUE(_ *cobra.Command, _ []string) error {
	reader := skcue.NewModuleReader()
	contracts, err := reader.ReadAllModules(registryBakeModulesDir)
	if err != nil {
		return fmt.Errorf("read modules: %w", err)
	}

	modules := make([]registry.Module, 0, len(contracts))
	for _, c := range contracts {
		slug := c.Metadata.Name
		if slug == "" {
			continue
		}
		hash, err := skcue.ContractHash(moduleContractToCanonicalMap(c))
		if err != nil {
			return fmt.Errorf("hash %s: %w", slug, err)
		}
		modules = append(modules, registry.Module{
			Slug:              slug,
			DisplayName:       c.Metadata.DisplayName,
			Version:           c.Metadata.Version,
			Layer:             c.Metadata.Layer,
			Description:       c.Metadata.Description,
			ContractHash:      hash,
			Core:              c.Metadata.Core,
			SupportedContexts: []string{"local", "cloud", "pi"},
		})
	}

	embeddedCatalog, err := registry.EmbeddedSnapshot()
	if err != nil {
		return fmt.Errorf("read embedded Git catalog facts: %w", err)
	}
	stackKits, err := registryStackKitsFromGit(embeddedCatalog.StackKits)
	if err != nil {
		return err
	}

	applications, err := registryApplicationsFromContracts(contracts)
	if err != nil {
		return err
	}

	snap := registry.Snapshot{
		SchemaVersion: registry.SnapshotVersion,
		Source:        "cue",
		GeneratedAt:   reproducibleNow(),
		Modules:       modules,
		Services:      registryServicesFromCatalog(servicecatalog.FromCUE(serviceCatalogEntriesFromContracts(contracts))),
		Applications:  applications,
		// Tool and service-group facts do not yet have a CUE model. Their
		// checked-in embedded projection remains the Git authority; the bake
		// carries it forward without consulting a hosted mirror.
		Tools:              embeddedCatalog.Tools,
		ServiceGroups:      embeddedCatalog.ServiceGroups,
		ToolDefaultConfigs: embeddedCatalog.ToolDefaultConfigs,
		StackKits:          stackKits,
	}
	sortSnapshot(&snap)

	if err := writeSnapshot(registryBakeOutput, snap); err != nil {
		return err
	}

	output.Success("Wrote registry snapshot to %s", registryBakeOutput)
	output.Info("source=cue services=%d modules=%d stackkits=%d", len(snap.Services), len(snap.Modules), len(snap.StackKits))
	return nil
}

func registryStackKitsFromGit(embedded []registry.StackKit) ([]registry.StackKit, error) {
	useCases, err := usecasecatalog.LoadUseCaseComputeTiers(".")
	if err != nil {
		return nil, fmt.Errorf("load native use-case alternatives: %w", err)
	}
	admittedAlternatives := make(map[string]map[string]bool, len(useCases))
	for _, useCase := range useCases {
		admittedAlternatives[useCase.ID] = make(map[string]bool, len(useCase.Alternatives))
		for _, alternative := range useCase.Alternatives {
			admittedAlternatives[useCase.ID][alternative.ID] = true
		}
	}
	embeddedBySlug := make(map[string]registry.StackKit, len(embedded))
	for _, stackKit := range embedded {
		embeddedBySlug[stackKit.Slug] = stackKit
	}
	stackKits := make([]registry.StackKit, 0, len(productkits.Slugs()))
	for _, slug := range productkits.Slugs() {
		path := filepath.Join(slug, "stackkit.yaml")
		raw, err := os.ReadFile(path) // #nosec G304 -- Product slugs come from the closed productkits.Slugs list; this reads their local definitions.
		if err != nil {
			return nil, fmt.Errorf("read product definition %s: %w", path, err)
		}
		definition, err := kitio.Import(raw)
		if err != nil {
			return nil, fmt.Errorf("import product definition %s: %w", path, err)
		}
		if definition.Metadata.Name != slug {
			return nil, fmt.Errorf("product definition %s declares metadata.name %q", path, definition.Metadata.Name)
		}
		hash, err := kitio.CanonicalHash(definition)
		if err != nil {
			return nil, fmt.Errorf("hash product definition %s: %w", path, err)
		}
		stackKit, exists := embeddedBySlug[slug]
		if !exists {
			stackKit.Modules = []registry.StackKitModule{}
		}
		stackKit.Slug = slug
		stackKit.DisplayName = definition.Metadata.DisplayName
		stackKit.Description = definition.Metadata.Description
		stackKit.Version = definition.Metadata.Version
		stackKit.ServiceSelections, err = refreshApplicationServiceSelections(stackKit.ServiceSelections, definition.Application, admittedAlternatives)
		if err != nil {
			return nil, fmt.Errorf("refresh product definition %s: %w", path, err)
		}
		profiles := append([]registry.StackKitSpecProfile(nil), stackKit.SpecProfiles...)
		defaultProfileFound := false
		for index := range profiles {
			if profiles[index].Slug == "default" {
				profiles[index].Kind = "default"
				profiles[index].IsDefault = true
				profiles[index].KitDefinitionHash = hash
				defaultProfileFound = true
				break
			}
		}
		if !defaultProfileFound {
			profiles = append(profiles, registry.StackKitSpecProfile{
				Slug:              "default",
				Kind:              "default",
				IsDefault:         true,
				KitDefinitionHash: hash,
			})
		}
		stackKit.SpecProfiles = profiles
		stackKits = append(stackKits, stackKit)
	}
	return stackKits, nil
}

func refreshApplicationServiceSelections(existing []registry.StackKitServiceSelection, applications map[string]kitio.ApplicationDef, admittedAlternatives map[string]map[string]bool) ([]registry.StackKitServiceSelection, error) {
	applicationsByGroup := make(map[string]kitio.ApplicationDef, len(applications))
	for key, application := range applications {
		for _, alternative := range application.Alternatives {
			if !admittedAlternatives[key][alternative] {
				return nil, fmt.Errorf("application %s advertises alternative %s without an Architecture v2 alternative", key, alternative)
			}
		}
		if group, ok := kitio.ApplicationToGroup[key]; ok {
			applicationsByGroup[group] = application
		}
	}
	refreshed := append([]registry.StackKitServiceSelection(nil), existing...)
	for index := range refreshed {
		application, ok := applicationsByGroup[refreshed[index].ServiceGroupSlug]
		if !ok {
			continue
		}
		refreshed[index].SelectedModuleSlug = application.DefaultTool
		refreshed[index].AlternativeModuleSlugs = append([]string(nil), application.Alternatives...)
	}
	return refreshed, nil
}

// reproducibleNow returns a deterministic timestamp when SOURCE_DATE_EPOCH is
// set (the reproducible-builds convention), so that repeated CUE bakes of the
// same source tree are byte-identical. The public-export pipeline pins this to
// the source commit time so the curated export and the pushed mirror carry the
// exact same snapshot and the parity audit holds. Falls back to the wall clock
// when the variable is absent or unparseable.
func reproducibleNow() time.Time {
	if epoch := strings.TrimSpace(os.Getenv("SOURCE_DATE_EPOCH")); epoch != "" {
		if secs, err := strconv.ParseInt(epoch, 10, 64); err == nil {
			return time.Unix(secs, 0).UTC()
		}
	}
	return time.Now().UTC()
}

func runRegistryInfo(_ *cobra.Command, _ []string) error {
	snap, err := registry.EmbeddedSnapshot()
	if err != nil {
		return err
	}
	if registryInfoJSON {
		out, err := json.MarshalIndent(snap, "", "  ")
		if err != nil {
			return err
		}
		fmt.Println(string(out))
		return nil
	}

	fmt.Printf("Embedded registry snapshot\n")
	fmt.Printf("  schema_version : %d\n", snap.SchemaVersion)
	fmt.Printf("  source         : %s\n", snap.Source)
	fmt.Printf("  generated_at   : %s\n", snap.GeneratedAt.Format(time.RFC3339))
	if snap.ContentHash != "" {
		fmt.Printf("  content_hash   : %s\n", snap.ContentHash)
	}
	fmt.Printf("  tools          : %d\n", len(snap.Tools))
	fmt.Printf("  services       : %d\n", len(snap.Services))
	fmt.Printf("  modules        : %d\n", len(snap.Modules))
	fmt.Printf("  stackkits      : %d\n", len(snap.StackKits))
	fmt.Printf("  service_groups : %d\n", len(snap.ServiceGroups))
	fmt.Printf("  tool_defaults  : %d\n", len(snap.ToolDefaultConfigs))

	if len(snap.Modules) > 0 {
		fmt.Println()
		fmt.Println("Modules (contract version and hash):")
		for _, m := range snap.Modules {
			fmt.Printf("  %-22s %-10s %s\n", m.Slug, m.Version, shortHash(m.ContractHash))
		}
	}
	if len(snap.StackKits) > 0 {
		fmt.Println()
		fmt.Println("StackKits:")
		for _, sk := range snap.StackKits {
			fmt.Printf("  %-22s (%d modules)\n", sk.Slug, len(sk.Modules))
		}
	}
	return nil
}

// writeSnapshot serializes snap to a pretty-printed JSON file at path.
// The file uses the same 2-space indent as hand-written fixtures so
// diffs stay small.
func writeSnapshot(path string, snap registry.Snapshot) error {
	data, err := json.MarshalIndent(snap, "", "  ")
	if err != nil {
		return fmt.Errorf("marshal snapshot: %w", err)
	}
	// Trailing newline for POSIX friendliness + git hygiene.
	data = append(data, '\n')

	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil { // #nosec G301 -- Generated documentation and source catalogs are public artifacts; their directories must be traversable.
		return fmt.Errorf("mkdir %s: %w", filepath.Dir(path), err)
	}
	if err := os.WriteFile(path, data, 0o644); err != nil { // #nosec G304 G306 G703 -- The operator selects this public registry snapshot output; it contains no credentials and is intentionally readable.
		return fmt.Errorf("write %s: %w", path, err)
	}
	return nil
}

func serviceCatalogEntriesFromContracts(contracts []skcue.ModuleContract) []skcue.CatalogEntry {
	var entries []skcue.CatalogEntry
	for _, contract := range contracts {
		for _, svc := range contract.Services {
			if svc.SubdomainKey == "" {
				continue
			}
			displayName := svc.DisplayName
			if displayName == "" {
				displayName = contract.Metadata.DisplayName
			}
			description := svc.Description
			if description == "" {
				description = contract.Metadata.Description
			}
			if description == "" {
				description = svc.OutputDesc
			}
			entry := skcue.CatalogEntry{
				Key:         svc.SubdomainKey,
				Nested:      svc.SubdomainNested,
				Flat:        svc.SubdomainFlat,
				ToolName:    svc.Name,
				ModuleSlug:  contract.Metadata.Name,
				DisplayName: displayName,
				Description: description,
				Icon:        svc.DashboardIcon,
				Badge:       svc.DashboardBadge,
				Section:     svc.DashboardSection,
				Order:       svc.DashboardOrder,
				EnableVar:   svc.DashboardEnableVar,
			}
			// Guide, clients and vendor are application-level facts on the
			// module (#ApplicationPresentation), shared by its service rows.
			if contract.Presentation != nil {
				entry.GuideURL = contract.Presentation.GuideURL
				entry.Clients = append([]skcue.ServiceClient(nil), contract.Presentation.Clients...)
				entry.Vendor = contract.Presentation.Vendor
			}
			entries = append(entries, entry)
		}
	}
	return entries
}

// registryApplicationsFromContracts projects every module that declares
// application presentation (#ApplicationPresentation) into one entry keyed by
// the catalog application id (the module slug). Unlike the service slots,
// applications that share a subdomain (cloudreve, opencloud, nextcloud on
// "files") each keep their own entry, and applications without a subdomain are
// included too. The service key is the module's subdomain slot when all its
// routed services agree on one key.
func registryApplicationsFromContracts(contracts []skcue.ModuleContract) ([]registry.Application, error) {
	byID := map[string]string{}
	var applications []registry.Application
	for _, contract := range contracts {
		pres := contract.Presentation
		if pres == nil || (pres.GuideURL == "" && len(pres.Clients) == 0 && pres.Vendor == nil && pres.Embed == "") {
			continue
		}
		id := contract.Metadata.Name
		if id == "" {
			return nil, fmt.Errorf("module without a name declares application presentation")
		}
		if _, dup := byID[id]; dup {
			return nil, fmt.Errorf("application %s declares presentation metadata twice", id)
		}
		byID[id] = id
		serviceKey, err := moduleApplicationServiceKey(contract)
		if err != nil {
			return nil, err
		}
		app := registry.Application{
			ToolName:    id,
			ModuleSlug:  id,
			DisplayName: contract.Metadata.DisplayName,
			ServiceKey:  serviceKey,
			GuideURL:    pres.GuideURL,
			Embed:       pres.Embed,
		}
		for _, client := range pres.Clients {
			app.Clients = append(app.Clients, registry.AppClient{Platform: client.Platform, Kind: client.Kind, URL: client.URL})
		}
		if v := pres.Vendor; v != nil {
			vendor := &registry.AppVendor{Name: v.Name, Website: v.Website, Docs: v.Docs, License: v.License}
			for _, link := range v.Support {
				vendor.Support = append(vendor.Support, registry.AppSupportLink{Kind: link.Kind, URL: link.URL})
			}
			app.Vendor = vendor
		}
		applications = append(applications, app)
	}
	return applications, nil
}

// moduleApplicationServiceKey returns the subdomain key the application fills:
// the single key every routed service of the module agrees on, empty when the
// module routes nothing, and an error when the services disagree (the address
// slot of one application must not be ambiguous).
func moduleApplicationServiceKey(contract skcue.ModuleContract) (string, error) {
	keys := make([]string, 0, 2)
	for _, name := range slices.Sorted(maps.Keys(contract.Services)) {
		key := contract.Services[name].SubdomainKey
		if key == "" {
			continue
		}
		if !slices.Contains(keys, key) {
			keys = append(keys, key)
		}
	}
	switch len(keys) {
	case 0:
		return "", nil
	case 1:
		return keys[0], nil
	default:
		return "", fmt.Errorf("application %s routes its services under several subdomain keys (%s); the catalog cannot derive one address slot", contract.Metadata.Name, strings.Join(keys, ", "))
	}
}

func registryServicesFromCatalog(catalog []servicecatalog.Service) []registry.Service {
	services := make([]registry.Service, 0, len(catalog))
	for _, svc := range catalog {
		services = append(services, registry.Service{
			Key:                     svc.Key,
			DisplayName:             svc.DisplayName,
			Description:             svc.Description,
			ToolName:                svc.ToolName,
			ModuleSlug:              svc.ModuleSlug,
			Alternatives:            append([]string(nil), svc.Alternatives...),
			LocalSlug:               svc.LocalSlug,
			PublicSlug:              svc.PublicSlug,
			LegacyAliases:           append([]string(nil), svc.LegacyAliases...),
			IdentityPolicy:          svc.IdentityPolicy,
			OwnerProvisioningPolicy: svc.OwnerProvisioningPolicy,
			Icon:                    svc.Icon,
			LogoURL:                 svc.LogoURL,
			Badge:                   svc.Badge,
			Layer:                   svc.Layer,
			Section:                 svc.Section,
			Order:                   svc.Order,
			EnableVar:               svc.EnableVar,
			Default:                 svc.Default,
			GuideURL:                svc.GuideURL,
			Clients:                 append([]registry.AppClient(nil), svc.Clients...),
			Vendor:                  svc.Vendor,
			SetupPolicy:             svc.SetupPolicy,
			SetupActionLabel:        svc.SetupActionLabel,
		})
	}
	return services
}

// sortSnapshot deterministically orders all slices so two snapshots
// that encode the same data hash identically.
func sortSnapshot(snap *registry.Snapshot) {
	sort.Slice(snap.Tools, func(i, j int) bool { return snap.Tools[i].Slug < snap.Tools[j].Slug })
	sort.Slice(snap.Services, func(i, j int) bool { return snap.Services[i].Key < snap.Services[j].Key })
	sort.Slice(snap.Applications, func(i, j int) bool { return snap.Applications[i].ToolName < snap.Applications[j].ToolName })
	sort.Slice(snap.Modules, func(i, j int) bool { return snap.Modules[i].Slug < snap.Modules[j].Slug })
	sort.Slice(snap.StackKits, func(i, j int) bool { return snap.StackKits[i].Slug < snap.StackKits[j].Slug })
	for i := range snap.StackKits {
		kit := &snap.StackKits[i]
		sort.Slice(kit.Modules, func(a, b int) bool { return kit.Modules[a].Slug < kit.Modules[b].Slug })
		sort.Slice(kit.ServiceSelections, func(a, b int) bool {
			return kit.ServiceSelections[a].ServiceGroupSlug < kit.ServiceSelections[b].ServiceGroupSlug
		})
		sort.Slice(kit.SpecProfiles, func(a, b int) bool {
			return kit.SpecProfiles[a].Slug < kit.SpecProfiles[b].Slug
		})
		sort.Slice(kit.ToolConfigs, func(a, b int) bool {
			if kit.ToolConfigs[a].ServiceGroupSlug != kit.ToolConfigs[b].ServiceGroupSlug {
				return kit.ToolConfigs[a].ServiceGroupSlug < kit.ToolConfigs[b].ServiceGroupSlug
			}
			return kit.ToolConfigs[a].ModuleSlug < kit.ToolConfigs[b].ModuleSlug
		})
	}
	sort.Slice(snap.ServiceGroups, func(i, j int) bool {
		return snap.ServiceGroups[i].Slug < snap.ServiceGroups[j].Slug
	})
	sort.Slice(snap.ToolDefaultConfigs, func(i, j int) bool {
		return snap.ToolDefaultConfigs[i].ToolSlug < snap.ToolDefaultConfigs[j].ToolSlug
	})
}
