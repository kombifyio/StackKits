// Package servicecatalog normalizes StackKit service identity across CUE,
// the Admin registry snapshot, generated URLs, and kombify.me registration.
package servicecatalog

import (
	"sort"

	cueval "github.com/kombifyio/stackkits/internal/cue"
	"github.com/kombifyio/stackkits/internal/registry"
)

const (
	IdentityPolicyNone        = "none"
	IdentityPolicyForwardAuth = "forwardauth"
	IdentityPolicyOIDC        = "oidc"
	IdentityPolicyProvider    = "provider"
	IdentityPolicySelfAuth    = "self-auth"

	OwnerProvisioningNone     = "none"
	OwnerProvisioningRequired = "required"

	SetupPolicyManual    = "manual"
	SetupPolicyOnDemand  = "on_demand"
	SetupPolicyAutomatic = "automatic"

	dockerLogoURL = "https://cdn.simpleicons.org/docker/ffffff"
)

// Service is the canonical service-facing identity for one exposed StackKit
// endpoint. Tool and module names describe implementation; Key and slugs
// describe the product URL contract.
type Service struct {
	Key                     string               `json:"key"`
	Name                    string               `json:"name"`
	DisplayName             string               `json:"display_name"`
	Description             string               `json:"description,omitempty"`
	ToolName                string               `json:"tool_name"`
	ModuleSlug              string               `json:"module_slug"`
	Role                    string               `json:"role,omitempty"`
	DefaultTool             string               `json:"default_tool,omitempty"`
	Alternatives            []string             `json:"alternatives,omitempty"`
	LocalSlug               string               `json:"local_slug"`
	PublicSlug              string               `json:"public_slug"`
	LegacyAliases           []string             `json:"legacy_aliases,omitempty"`
	IdentityPolicy          string               `json:"identity_policy"`
	OwnerProvisioningPolicy string               `json:"owner_provisioning_policy"`
	Icon                    string               `json:"icon,omitempty"`
	LogoURL                 string               `json:"logo_url,omitempty"`
	Badge                   string               `json:"badge,omitempty"`
	Layer                   string               `json:"layer,omitempty"`
	Section                 string               `json:"section,omitempty"`
	Order                   int                  `json:"order,omitempty"`
	EnableVar               string               `json:"enable_var,omitempty"`
	GuideURL                string               `json:"guide_url,omitempty"`
	Clients                 []registry.AppClient `json:"clients,omitempty"`
	Vendor                  *registry.AppVendor  `json:"vendor,omitempty"`
	SetupPolicy             string               `json:"setup_policy,omitempty"`
	SetupActionLabel        string               `json:"setup_action_label,omitempty"`
	Delivery                Delivery             `json:"delivery,omitempty"`
	BootstrapProvider       string               `json:"bootstrap_provider,omitempty"`
	Default                 bool                 `json:"default"`

	// Template-compat fields used by the existing monolithic Base Kit template.
	// They intentionally mirror LocalSlug/PublicSlug until the template is fully
	// generated from the registry service shape.
	Nested string `json:"-"`
	Flat   string `json:"-"`
}

type Delivery struct {
	ManagedBy string `json:"managedBy,omitempty"`
}

// Default returns the OSS-safe canonical service catalog used when the Admin
// registry is unavailable or its snapshot predates the services projection.
func Default() []Service {
	services := []Service{
		{
			Key: "base", Name: "base", ToolName: "dashboard", ModuleSlug: "dashboard",
			DisplayName: "Node Hub", Description: "StackKits node hub with bootstrap warnings, onboarding, recovery, and local service links.",
			LocalSlug: "base", PublicSlug: "base", LegacyAliases: []string{"dashboard", "dash"},
			IdentityPolicy: IdentityPolicyNone, OwnerProvisioningPolicy: OwnerProvisioningNone,
			Icon: "&#128421;", Badge: "L2 \u00b7 Node Hub", Section: "Platform", Order: -1, EnableVar: "enable_dashboard", GuideURL: "https://docs.kombify.io/guides/stackkits/node-hub", Default: true,
		},
		{
			Key: "home", Name: "home", ToolName: "homepage", ModuleSlug: "homepage",
			DisplayName: "Homepage", Description: "IaC-managed homelab start dashboard generated from the StackKits service catalog.",
			LocalSlug: "home", PublicSlug: "home", LegacyAliases: []string{"homepage", "homelab-dashboard"},
			IdentityPolicy: IdentityPolicyForwardAuth, OwnerProvisioningPolicy: OwnerProvisioningRequired,
			Icon: "&#8962;", Badge: "L3 \u00b7 Start", Section: "Platform", Order: 0, EnableVar: "enable_homepage", GuideURL: "https://docs.kombify.io/stackkits/apps/homepage", Default: true,
		},
		{
			Key: "auth", Name: "auth", ToolName: "tinyauth", ModuleSlug: "tinyauth",
			DisplayName: "TinyAuth", Description: "ForwardAuth gateway backed by PocketID.",
			LocalSlug: "auth", PublicSlug: "auth", LegacyAliases: []string{"tinyauth"},
			IdentityPolicy: IdentityPolicyOIDC, OwnerProvisioningPolicy: OwnerProvisioningRequired,
			Icon: "&#128274;", Badge: "L1 \u00b7 ForwardAuth", Section: "Platform", Order: 20, EnableVar: "enable_tinyauth", GuideURL: "https://docs.kombify.io/stackkits/apps/tinyauth", Default: true,
		},
		{
			Key: "id", Name: "id", ToolName: "pocketid", ModuleSlug: "pocketid",
			DisplayName: "PocketID", Description: "OIDC identity provider with passkey authentication.",
			LocalSlug: "id", PublicSlug: "id", LegacyAliases: []string{"pocketid"},
			IdentityPolicy: IdentityPolicyProvider, OwnerProvisioningPolicy: OwnerProvisioningRequired,
			Icon: "&#128100;", Badge: "L1 \u00b7 IdP", Section: "Platform", Order: 10, EnableVar: "enable_pocketid", GuideURL: "https://docs.kombify.io/stackkits/apps/pocketid", Default: true,
		},
		{
			Key: "traefik", Name: "traefik", ToolName: "traefik", ModuleSlug: "traefik",
			DisplayName: "Traefik", Description: "Routes all service traffic.",
			LocalSlug: "traefik", PublicSlug: "traefik",
			IdentityPolicy: IdentityPolicyForwardAuth, OwnerProvisioningPolicy: OwnerProvisioningRequired,
			Icon: "&#9889;", Badge: "L2 \u00b7 Reverse Proxy", Section: "Platform", Order: 30, EnableVar: "enable_traefik", GuideURL: "https://docs.kombify.io/stackkits/apps/traefik", Default: true,
		},
		{
			Key: "dokploy", Name: "dokploy", ToolName: "dokploy", ModuleSlug: "dokploy",
			DisplayName: "Dokploy", Description: "Self-hosted PaaS for deploying applications.",
			LocalSlug: "dokploy", PublicSlug: "dokploy",
			IdentityPolicy: IdentityPolicyForwardAuth, OwnerProvisioningPolicy: OwnerProvisioningRequired,
			Icon: "&#128640;", Badge: "L2 \u00b7 PaaS", Section: "Platform", Order: 40, EnableVar: "enable_dokploy", GuideURL: "https://docs.kombify.io/stackkits/apps/overview", Default: false,
		},
		{
			Key: "komodo", Name: "komodo", ToolName: "komodo", ModuleSlug: "komodo",
			DisplayName: "Komodo", Description: "Programmable self-hosted PaaS for Compose stack deployment through API keys.",
			LocalSlug: "komodo", PublicSlug: "komodo",
			IdentityPolicy: IdentityPolicyForwardAuth, OwnerProvisioningPolicy: OwnerProvisioningRequired, Alternatives: []string{"coolify"},
			Icon: "&#9881;", Badge: "L2 \u00b7 PaaS", Section: "Platform", Order: 41, EnableVar: "enable_komodo", GuideURL: "https://docs.kombify.io/stackkits/apps/komodo", Default: false,
		},
		{
			Key: "kuma", Name: "kuma", ToolName: "uptime-kuma", ModuleSlug: "uptime-kuma",
			DisplayName: "Uptime Kuma", Description: "Service uptime monitoring and status pages.",
			LocalSlug: "kuma", PublicSlug: "kuma", LegacyAliases: []string{"uptime-kuma"},
			IdentityPolicy: IdentityPolicyForwardAuth, OwnerProvisioningPolicy: OwnerProvisioningRequired,
			Icon: "&#128202;", Badge: "L2 \u00b7 Monitoring", Section: "Platform", Order: 10, EnableVar: "enable_uptime_kuma", GuideURL: "https://docs.kombify.io/stackkits/apps/uptime-kuma", SetupPolicy: SetupPolicyAutomatic, Default: true,
		},
		{
			Key: "whoami", Name: "whoami", ToolName: "whoami", ModuleSlug: "whoami",
			DisplayName: "Whoami", Description: "TinyAuth-protected HTTP echo service for routing diagnostics.",
			LocalSlug: "whoami", PublicSlug: "whoami",
			IdentityPolicy: IdentityPolicyForwardAuth, OwnerProvisioningPolicy: OwnerProvisioningRequired,
			Icon: "&#129302;", Badge: "L2 \u00b7 Routing test", Section: "Platform", Order: 20, EnableVar: "enable_whoami", GuideURL: "https://docs.kombify.io/stackkits/apps/whoami", SetupPolicy: SetupPolicyAutomatic, Default: true,
		},
		{
			Key: "vault", Name: "vault", ToolName: "vaultwarden", ModuleSlug: "vaultwarden",
			DisplayName: "Vaultwarden", Description: "Bitwarden-compatible password vault with its own app login.",
			LocalSlug: "vault", PublicSlug: "vault", LegacyAliases: []string{"vaultwarden"},
			IdentityPolicy: IdentityPolicySelfAuth, OwnerProvisioningPolicy: OwnerProvisioningNone,
			Icon: "&#128272;", Badge: "L3 \u00b7 App login", Section: "Applications", Order: 30, EnableVar: "enable_vaultwarden", GuideURL: "https://docs.kombify.io/stackkits/apps/vaultwarden", SetupPolicy: SetupPolicyOnDemand, SetupActionLabel: "Automatisierter Bootstrap", Default: true,
		},
		{
			Key: "media", Name: "media", ToolName: "jellyfin", ModuleSlug: "jellyfin",
			DisplayName: "Jellyfin", Description: "Media server with its own app login.",
			LocalSlug: "media", PublicSlug: "media", LegacyAliases: []string{"jellyfin"},
			IdentityPolicy: IdentityPolicySelfAuth, OwnerProvisioningPolicy: OwnerProvisioningNone,
			Icon: "&#127916;", Badge: "L3 \u00b7 App login", Section: "Applications", Order: 40, EnableVar: "enable_jellyfin", GuideURL: "https://docs.kombify.io/stackkits/apps/jellyfin", Default: false,
		},
		{
			Key: "photos", Name: "photos", ToolName: "immich", ModuleSlug: "immich",
			DisplayName: "Immich", Description: "Photo and video management with its own app login.",
			LocalSlug: "photos", PublicSlug: "photos", LegacyAliases: []string{"immich"},
			IdentityPolicy: IdentityPolicySelfAuth, OwnerProvisioningPolicy: OwnerProvisioningRequired,
			Icon: "&#128247;", Badge: "L3 \u00b7 App login", Section: "Applications", Order: 50, EnableVar: "enable_immich", GuideURL: "https://docs.kombify.io/stackkits/apps/immich", SetupPolicy: SetupPolicyOnDemand, SetupActionLabel: "Automatisierter Bootstrap", Default: true,
		},
		{
			Key: "files", Name: "files", ToolName: "cloudreve", ModuleSlug: "cloudreve",
			DisplayName: "Files", Description: "Document management and file sharing, backed by Cloudreve by default.",
			LocalSlug: "files", PublicSlug: "files", LegacyAliases: []string{"cloudreve", "nextcloud"},
			IdentityPolicy: IdentityPolicySelfAuth, OwnerProvisioningPolicy: OwnerProvisioningRequired,
			Icon: "&#128193;", Badge: "L3 \u00b7 Files", Section: "Applications", Order: 60, EnableVar: "enable_files", GuideURL: "https://docs.kombify.io/guides/stackkits/use-cases/documents-and-files", SetupPolicy: SetupPolicyOnDemand, Default: true,
		},
		{
			Key: "dockge", Name: "dockge", ToolName: "dockge", ModuleSlug: "dockge",
			DisplayName: "Dockge", Description: "Docker Compose stack manager.",
			LocalSlug: "dockge", PublicSlug: "dockge",
			IdentityPolicy: IdentityPolicyForwardAuth, OwnerProvisioningPolicy: OwnerProvisioningRequired,
			Icon: "&#128230;", Badge: "L2 \u00b7 Compose Manager", Section: "Platform", Order: 43, EnableVar: "enable_dockge", GuideURL: "https://docs.kombify.io/stackkits/apps/overview",
		},
		{
			Key: "coolify", Name: "coolify", ToolName: "coolify", ModuleSlug: "coolify",
			DisplayName: "Coolify", Description: "Self-hosted deployment platform.",
			LocalSlug: "coolify", PublicSlug: "coolify",
			IdentityPolicy: IdentityPolicyForwardAuth, OwnerProvisioningPolicy: OwnerProvisioningRequired, Alternatives: []string{"komodo"},
			Icon: "&#128171;", Badge: "L2 \u00b7 PaaS", Section: "Platform", Order: 42, EnableVar: "enable_coolify", GuideURL: "https://docs.kombify.io/stackkits/apps/coolify",
		},
		{
			Key: "point", Name: "point", ToolName: "kombify-point", ModuleSlug: "kombify-point",
			DisplayName: "kombify Point DNS", Description: "Local LAN DNS resolver for home service names.",
			LocalSlug: "point", PublicSlug: "point",
			IdentityPolicy: IdentityPolicyNone, OwnerProvisioningPolicy: OwnerProvisioningNone,
			Icon: "&#127760;", Badge: "L1 \u00b7 DNS", Section: "Platform", Order: 35, EnableVar: "enable_kombify_point", GuideURL: "https://docs.kombify.io/stackkits/apps/kombify-point",
		},
	}
	for i := range services {
		normalize(&services[i])
	}
	return services
}

// FromCUE overlays CUE module dashboard metadata onto the canonical service
// identity. CUE remains authoritative for behavior; this package normalizes
// product-facing names and route slugs.
func FromCUE(entries []cueval.CatalogEntry) []Service {
	services := Default()
	byKey := map[string]int{}
	for i := range services {
		byKey[services[i].Key] = i
	}

	for _, entry := range entries {
		key := canonicalKey(entry.Key)
		idx, ok := byKey[key]
		if !ok {
			toolName := first(entry.ToolName, key)
			moduleSlug := first(entry.ModuleSlug, toolName)
			svc := Service{
				Key:                     key,
				Name:                    key,
				ToolName:                toolName,
				ModuleSlug:              moduleSlug,
				DisplayName:             first(entry.DisplayName, key),
				Description:             entry.Description,
				LocalSlug:               first(entry.Nested, key),
				PublicSlug:              first(entry.Flat, first(entry.Nested, key)),
				IdentityPolicy:          IdentityPolicyForwardAuth,
				OwnerProvisioningPolicy: OwnerProvisioningRequired,
				Icon:                    entry.Icon,
				Badge:                   entry.Badge,
				Section:                 entry.Section,
				Order:                   entry.Order,
				EnableVar:               entry.EnableVar,
				GuideURL:                entry.GuideURL,
				Clients:                 clientsFromCUE(entry.Clients),
				Vendor:                  vendorFromCUE(entry.Vendor),
			}
			normalize(&svc)
			byKey[key] = len(services)
			services = append(services, svc)
			continue
		}
		if entry.ToolName != "" && services[idx].ToolName != "" && entry.ToolName != services[idx].ToolName {
			// Another application fills the same URL slot (opencloud and
			// nextcloud for "files"). The slot keeps its default tool and
			// records the replacement instead of silently dropping it; the
			// application's own presentation facts travel in the registry
			// snapshot's per-application projection.
			services[idx].Alternatives = appendUnique(services[idx].Alternatives, entry.ToolName)
			continue
		}
		overlayFromCUE(&services[idx], entry)
	}

	sort.SliceStable(services, func(i, j int) bool {
		if services[i].Section != services[j].Section {
			return services[i].Section == "Platform"
		}
		if services[i].Order != services[j].Order {
			return services[i].Order < services[j].Order
		}
		return services[i].Key < services[j].Key
	})
	return services
}

// FromRegistry converts the Admin registry service projection into the
// generator/catalog shape. Empty registry data returns nil so callers can
// cleanly fall back to CUE/defaults.
func FromRegistry(entries []registry.Service) []Service {
	if len(entries) == 0 {
		return nil
	}
	services := make([]Service, 0, len(entries))
	for _, entry := range entries {
		svc := Service{
			Key:                     entry.Key,
			Name:                    entry.Key,
			DisplayName:             entry.DisplayName,
			Description:             entry.Description,
			ToolName:                entry.ToolName,
			ModuleSlug:              entry.ModuleSlug,
			Role:                    entry.Role,
			DefaultTool:             entry.DefaultTool,
			Alternatives:            append([]string(nil), entry.Alternatives...),
			LocalSlug:               entry.LocalSlug,
			PublicSlug:              entry.PublicSlug,
			LegacyAliases:           append([]string(nil), entry.LegacyAliases...),
			IdentityPolicy:          entry.IdentityPolicy,
			OwnerProvisioningPolicy: entry.OwnerProvisioningPolicy,
			Icon:                    entry.Icon,
			LogoURL:                 entry.LogoURL,
			Badge:                   entry.Badge,
			Layer:                   entry.Layer,
			Section:                 entry.Section,
			Order:                   entry.Order,
			EnableVar:               entry.EnableVar,
			GuideURL:                entry.GuideURL,
			Clients:                 append([]registry.AppClient(nil), entry.Clients...),
			Vendor:                  entry.Vendor,
			SetupPolicy:             entry.SetupPolicy,
			SetupActionLabel:        entry.SetupActionLabel,
			Delivery:                Delivery{ManagedBy: entry.Delivery.ManagedBy},
			BootstrapProvider:       entry.BootstrapProvider,
			Default:                 entry.Default,
		}
		normalize(&svc)
		services = append(services, svc)
	}
	sort.SliceStable(services, func(i, j int) bool {
		if services[i].Section != services[j].Section {
			return services[i].Section == "Platform"
		}
		if services[i].Order != services[j].Order {
			return services[i].Order < services[j].Order
		}
		return services[i].Key < services[j].Key
	})
	return services
}

func overlayFromCUE(svc *Service, entry cueval.CatalogEntry) {
	if entry.DisplayName != "" {
		svc.DisplayName = entry.DisplayName
	}
	if entry.Description != "" {
		svc.Description = entry.Description
	}
	if entry.Icon != "" {
		svc.Icon = entry.Icon
	}
	if entry.Badge != "" {
		svc.Badge = entry.Badge
	}
	if entry.Section != "" {
		svc.Section = entry.Section
	}
	if entry.Order != 0 {
		svc.Order = entry.Order
	}
	if entry.EnableVar != "" {
		svc.EnableVar = entry.EnableVar
	}
	if entry.GuideURL != "" {
		svc.GuideURL = entry.GuideURL
	}
	if len(entry.Clients) > 0 {
		svc.Clients = clientsFromCUE(entry.Clients)
	}
	if entry.Vendor != nil {
		svc.Vendor = vendorFromCUE(entry.Vendor)
	}
	normalize(svc)
}

func vendorFromCUE(vendor *cueval.ServiceVendor) *registry.AppVendor {
	if vendor == nil {
		return nil
	}
	out := &registry.AppVendor{Name: vendor.Name, Website: vendor.Website, Docs: vendor.Docs, License: vendor.License}
	for _, link := range vendor.Support {
		out.Support = append(out.Support, registry.AppSupportLink{Kind: link.Kind, URL: link.URL})
	}
	return out
}

func clientsFromCUE(clients []cueval.ServiceClient) []registry.AppClient {
	if len(clients) == 0 {
		return nil
	}
	out := make([]registry.AppClient, 0, len(clients))
	for _, client := range clients {
		out = append(out, registry.AppClient{Platform: client.Platform, Kind: client.Kind, URL: client.URL})
	}
	return out
}

// WithDefaultFallbacks merges default catalog metadata into a partial catalog
// and appends default services that are missing entirely.
func WithDefaultFallbacks(services []Service) []Service {
	if len(services) == 0 {
		return services
	}
	defaults := Default()
	byKey := make(map[string]Service, len(defaults))
	for _, svc := range defaults {
		byKey[svc.Key] = svc
	}
	seen := make(map[string]bool, len(services))
	out := append([]Service(nil), services...)
	for i := range out {
		key := canonicalKey(out[i].Key)
		seen[key] = true
		if fallback, ok := byKey[key]; ok {
			mergeMissingDefaultFields(&out[i], fallback)
		}
		normalize(&out[i])
	}
	for _, fallback := range defaults {
		if !seen[fallback.Key] {
			out = append(out, fallback)
		}
	}
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].Section != out[j].Section {
			return out[i].Section == "Platform"
		}
		if out[i].Order != out[j].Order {
			return out[i].Order < out[j].Order
		}
		return out[i].Key < out[j].Key
	})
	return out
}

func mergeMissingDefaultFields(svc *Service, fallback Service) {
	// Default membership is a rollout contract, not registry decoration. Keep
	// known service defaults pinned to the local StackKit/CUE-derived catalog so
	// an Admin mirror snapshot cannot silently redefine BaseKit composition.
	svc.Default = fallback.Default
	if fallback.Key == "base" {
		svc.IdentityPolicy = fallback.IdentityPolicy
		svc.OwnerProvisioningPolicy = fallback.OwnerProvisioningPolicy
	}
	if svc.GuideURL == "" {
		svc.GuideURL = fallback.GuideURL
	}
	if svc.LogoURL == "" {
		svc.LogoURL = fallback.LogoURL
	}
	if len(svc.Clients) == 0 {
		svc.Clients = append([]registry.AppClient(nil), fallback.Clients...)
	}
	if svc.Vendor == nil {
		svc.Vendor = fallback.Vendor
	}
	if svc.Layer == "" {
		svc.Layer = fallback.Layer
	}
	if svc.Role == "" {
		svc.Role = fallback.Role
	}
	if svc.DefaultTool == "" {
		svc.DefaultTool = fallback.DefaultTool
	}
	if len(svc.Alternatives) == 0 {
		svc.Alternatives = append([]string(nil), fallback.Alternatives...)
	}
	if svc.Delivery.ManagedBy == "" {
		svc.Delivery = fallback.Delivery
	}
	if svc.BootstrapProvider == "" {
		svc.BootstrapProvider = fallback.BootstrapProvider
	}
	if svc.SetupPolicy == "" {
		svc.SetupPolicy = fallback.SetupPolicy
	}
	if svc.SetupActionLabel == "" {
		svc.SetupActionLabel = fallback.SetupActionLabel
	}
}

func canonicalKey(key string) string {
	switch key {
	case "dashboard":
		return "base"
	case "pocketid":
		return "id"
	default:
		return key
	}
}

func normalize(svc *Service) {
	if canonicalKey(svc.Key) == "point" && svc.DisplayName == "Kombify Point DNS" {
		svc.DisplayName = "kombify Point DNS"
	}
	if svc.Name == "" {
		svc.Name = svc.Key
	}
	if svc.ToolName == "" {
		svc.ToolName = svc.Key
	}
	if svc.ModuleSlug == "" {
		svc.ModuleSlug = svc.ToolName
	}
	if svc.DefaultTool == "" {
		svc.DefaultTool = svc.ToolName
	}
	if svc.LocalSlug == "" {
		svc.LocalSlug = svc.Key
	}
	if svc.PublicSlug == "" {
		svc.PublicSlug = svc.LocalSlug
	}
	applyPlatformLayerOverrides(svc)
	if svc.Layer == "" {
		switch svc.Section {
		case "Platform":
			svc.Layer = "L2-platform"
		case "Applications":
			svc.Layer = "L3-application"
		}
	}
	if svc.SetupPolicy == "" {
		if svc.Section == "Platform" {
			svc.SetupPolicy = SetupPolicyAutomatic
		} else {
			svc.SetupPolicy = SetupPolicyManual
		}
	}
	if (svc.SetupPolicy == SetupPolicyOnDemand || svc.SetupPolicy == SetupPolicyAutomatic) &&
		svc.Section == "Applications" && svc.SetupActionLabel == "" {
		svc.SetupActionLabel = "Automatisierter Bootstrap"
	}
	if svc.Role == "" {
		svc.Role = roleForService(*svc)
	}
	if svc.Delivery.ManagedBy == "" {
		svc.Delivery.ManagedBy = deliveryManagerForService(*svc)
	}
	if svc.BootstrapProvider == "" {
		svc.BootstrapProvider = bootstrapProviderForService(*svc)
	}
	if svc.LogoURL == "" {
		svc.LogoURL = logoURLForKey(svc.Key, svc.ToolName)
	}
	svc.Nested = svc.LocalSlug
	svc.Flat = svc.PublicSlug
}

func applyPlatformLayerOverrides(svc *Service) {
	switch svc.Key {
	case "base":
		svc.Section = "Platform"
		svc.Layer = "L2-platform"
		if svc.Badge == "" || hasL3Badge(svc.Badge) {
			svc.Badge = "L2 \u00b7 Node Hub"
		}
	case "home":
		svc.Section = "Platform"
		svc.Layer = "L2-platform"
		if svc.Badge == "" || hasL3Badge(svc.Badge) {
			svc.Badge = "L2 \u00b7 Start"
		}
	case "kuma":
		svc.Section = "Platform"
		svc.Layer = "L2-platform"
		svc.SetupPolicy = SetupPolicyAutomatic
		if svc.Badge == "" || hasL3Badge(svc.Badge) {
			svc.Badge = "L2 \u00b7 Monitoring"
		}
	case "whoami":
		svc.Section = "Platform"
		svc.Layer = "L2-platform"
		svc.SetupPolicy = SetupPolicyAutomatic
		if svc.Badge == "" || hasL3Badge(svc.Badge) {
			svc.Badge = "L2 \u00b7 Routing test"
		}
	}
}

func hasL3Badge(value string) bool {
	return len(value) >= 2 && value[:2] == "L3"
}

func roleForService(svc Service) string {
	switch svc.Key {
	case "base":
		return "node-hub"
	case "auth":
		return "auth-gateway"
	case "id":
		return "identity-provider"
	case "traefik":
		return "router"
	case "coolify", "komodo", "dokploy":
		return "paas"
	case "kuma":
		return "monitoring"
	case "whoami":
		return "routing-diagnostic"
	case "vault":
		return "vault"
	case "photos":
		return "photos"
	case "files":
		return "files"
	default:
		if svc.Section == "Applications" {
			return "application"
		}
		return "platform"
	}
}

func deliveryManagerForService(svc Service) string {
	switch svc.Key {
	case "base", "auth", "id", "traefik", "coolify", "komodo", "dokploy", "point":
		return "stackkit"
	case "home", "kuma", "whoami", "vault", "photos", "files", "media":
		return "selected-paas"
	default:
		if svc.Section == "Applications" {
			return "selected-paas"
		}
		return "stackkit"
	}
}

func bootstrapProviderForService(svc Service) string {
	switch svc.Key {
	case "coolify":
		return "coolify"
	case "komodo":
		return "komodo"
	case "dokploy":
		return "dokploy-draft"
	case "vault":
		return "vaultwarden-admin-handoff"
	case "photos":
		return "immich-owner-bootstrap"
	case "files":
		return svc.ToolName + "-owner-bootstrap"
	case "kuma":
		return "kuma-platform-bootstrap"
	default:
		return svc.ToolName
	}
}

func logoURLForKey(key, tool string) string {
	switch key {
	case "base":
		return "https://stackkit.cc/favicon.svg"
	case "home":
		return "https://cdn.simpleicons.org/homeassistant/ffffff"
	case "auth":
		return "https://cdn.simpleicons.org/openid/ffffff"
	case "id":
		return "https://cdn.simpleicons.org/openid/ffffff"
	case "traefik":
		return "https://cdn.simpleicons.org/traefikproxy/ffffff"
	case "dokploy":
		return dockerLogoURL
	case "komodo":
		return dockerLogoURL
	case "coolify":
		return "https://cdn.simpleicons.org/coolify/ffffff"
	case "kuma":
		return "https://cdn.simpleicons.org/uptimekuma/ffffff"
	case "whoami":
		return "https://cdn.simpleicons.org/httpie/ffffff"
	case "vault":
		return "https://cdn.simpleicons.org/bitwarden/ffffff"
	case "media":
		return "https://cdn.simpleicons.org/jellyfin/ffffff"
	case "photos":
		return "https://cdn.simpleicons.org/immich/ffffff"
	case "files":
		return "https://cdn.simpleicons.org/nextcloud/ffffff"
	case "dockge":
		return dockerLogoURL
	case "point":
		return "https://cdn.simpleicons.org/cloudflare/ffffff"
	default:
		switch tool {
		case "coolify":
			return "https://cdn.simpleicons.org/coolify/ffffff"
		case "jellyfin":
			return "https://cdn.simpleicons.org/jellyfin/ffffff"
		case "immich":
			return "https://cdn.simpleicons.org/immich/ffffff"
		case "vaultwarden":
			return "https://cdn.simpleicons.org/bitwarden/ffffff"
		case "nextcloud":
			return "https://cdn.simpleicons.org/nextcloud/ffffff"
		default:
			return ""
		}
	}
}

func appendUnique(values []string, value string) []string {
	for _, existing := range values {
		if existing == value {
			return values
		}
	}
	out := append(append([]string(nil), values...), value)
	sort.Strings(out)
	return out
}

func first(values ...string) string {
	for _, value := range values {
		if value != "" {
			return value
		}
	}
	return ""
}
