// Package cue provides CUE schema validation for StackKits.
//
// CatalogEntry drives domain computation and dashboard generation.
// Data is extracted from module CUE contracts (#ServiceDefinition.subdomain + .dashboard).
// Services without module contracts (Coolify, kombify Point) are included as fallbacks.
package cue

import ()

// CatalogEntry describes a service for domain computation and dashboard generation.
// Fields correspond to #ServiceDefinition.subdomain and #ServiceDefinition.dashboard in CUE.
type CatalogEntry struct {
	// Key in Terraform local.domains map (e.g., "dashboard", "auth")
	Key string
	// Subdomain for own-domain mode: {Nested}.{domain}
	Nested string
	// Subdomain for flat/kombify.me mode: {prefix}-{Flat}.{domain}
	Flat string
	// Human-readable service name
	DisplayName string
	// Tool/service implementation name from CUE
	ToolName string
	// Module slug that owns this service
	ModuleSlug string
	// Short description for dashboard card
	Description string
	// HTML entity for dashboard icon (e.g., "&#128100;")
	Icon string
	// Layer badge label (e.g., "L1 · IdP")
	Badge string
	// Dashboard section: "Platform" or "Applications"
	Section string
	// Display order within section (lower = first)
	Order int
	// Terraform enable variable name. Empty = always shown.
	EnableVar string
	// Public Mintlify guide URL for this service.
	GuideURL string
	// Official end-user clients (store entries and installer downloads).
	Clients []ServiceClient
	// Upstream project metadata; nil when the module declares none.
	Vendor *ServiceVendor
}
