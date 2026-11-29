// Package schemas - public StackKit document envelope schemas
package schemas

// #KitMaturity is the public readiness vocabulary used by every kit manifest.
#KitMaturity: "supported" | "preview" | "alpha"

// #KitAudience is the public audience vocabulary used by every kit manifest.
//
// It is the metadata boundary between the consumer/prosumer product line and
// the dedicated `kombify for Business` product line (D-2026-11-28-07). A kit
// that declares no audience is a consumer kit, so every kit published before
// this field existed keeps validating unchanged.
#KitAudience: "consumer" | "business"

// #KitMetadata is the single public stackkit.yaml metadata schema.
#KitMetadata: {
	name:        =~"^[a-z][a-z0-9-]+$"
	displayName: string
	version:     =~"^[0-9]+\\.[0-9]+\\.[0-9]+(-[a-z0-9.]+)?$"
	description: string
	summary?:    string
	author?:     string
	license:     string
	homepage?:   string
	repository?: string
	maturity:    #KitMaturity
	// audience is optional. Omitted means "consumer"; "business" marks a kit
	// that belongs to the dedicated business track and must never surface in
	// consumer/prosumer listing or onboarding unless it is explicitly asked for.
	audience?: #KitAudience
	status?:  string
	tags?:    [...string]
}

// #KitMetadataDocument validates the common public envelope while preserving
// the two intentional root document kinds from ADR-0033. Rich StackKit/v1
// fields remain open; catalog documents are kept metadata-only by the separate
// document-shape boundary test.
#KitMetadataDocument: ({
	apiVersion: "stackkit/v1"
	kind:       "StackKit"
} | {
	apiVersion: "stackkit.catalog/v1alpha1"
	kind:       "KitCatalogMetadata"
}) & {
	metadata: #KitMetadata
	supportedOS: [...string]
	...
}
