package hostconnector

import "github.com/kombifyio/stackkits/foundation"

placementSupport: foundation.#PlacementSupport

#AddonCatalogMetadata: {
	name:        "host-connector"
	displayName: "kombify connector"
	version:     "1.0.0"
	layer:       "PLATFORM"
	description: "Optional outbound connection of this server to the kombify account it is paired with; off until the owner pairs it."
	optIn:       "owner"
	default:     false
}
