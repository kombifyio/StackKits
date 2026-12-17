// Package foundation extends the central product-intent catalog.
// ADR-0054 (D-2026-11-27-20) and D-2026-12-16-02: Coolify 4.7.5+ is the sole
// active Layer-3 Marketplace and Custom-Apps extensibility module; Runtipi is
// retired from the Marketplace catalog.
package foundation

#MainUseCaseTitles: marketplace: "Marketplace"

UseCaseCatalog: entries: marketplace: {
	slug:        "marketplace"
	displayName: "Marketplace"
	description: "Your own app store for applications you run on your homelab, at home and in the cloud (Coolify 4.7.5+)."
	owner:       "stackkits"
	mainUseCase: id: "marketplace"
	docs: "/guides/stackkits/use-cases/marketplace"
	notApplicable: "delivery-adapter": reason: "Host-delivered application: Marketplace is installed directly on the node by its native StackKits host runtime (compose and opentofu targets) rather than through a Layer-2 application delivery adapter, so runtime.compatibility adapter rows do not apply."
	components: coolify: {
		id:   "coolify"
		name: "Coolify"
		role: "primary"
		kind: "application"
	}
}
