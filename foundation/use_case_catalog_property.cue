// Property Management (Hausverwaltung, Haus & Vermietung) is a planned use
// case: discoverable and selectable in creation surfaces, never installed.
// It serves private owners and landlords as well as businesses and needs no
// self-employment. kombify Paperwork is the intended provider (its optional
// property-management templates: shared property records, maintenance and
// inspections, damage cases, quotes, invoices and follow-up deadlines). Until
// an admitted edition or a curated open-source alternative passes the
// StackKits use-case gates, nothing here installs, connects or enrolls
// anything. Candidate paths and their limits:
// docs/use-case-expansion/property-management.md.

package foundation

UseCaseCatalog: entries: property: {
	slug:        "property"
	displayName: "Property Management"
	description: "Planned: keep your own home or rental in order, as a private owner or landlord or as a business, no self-employment needed. Shared property records, maintenance and inspections, damage cases, quotes, invoices and follow-up deadlines. kombify Paperwork is the intended provider; nothing is installed yet."
	owner:       "stackkits"
	mainUseCase: id: "property"
	docs: "/guides/stackkits/use-cases/property-management"
	components: {
		// The connector would bind an owner's Paperwork instance with its
		// optional property-management templates. It is recorded only:
		// nothing deploys on the Node and no account is connected.
		paperwork: {id: "paperwork", name: "kombify Paperwork", role: "alternative", kind: "connector"}
	}
	planned: {
		reason: "Planned use case. kombify Paperwork is the intended provider; no StackKits workload exists yet, so nothing is installed, connected or enrolled."
		candidates: ["paperwork"]
	}
}
