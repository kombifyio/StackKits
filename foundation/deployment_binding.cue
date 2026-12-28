// DeploymentBinding is the receiving household's local half of a portable
// StackBlueprint: kit, nodes and roles, storage, domain, credential slots and
// consent. It never travels with the blueprint.
package foundation

import "list"

#DeploymentBinding: {
	apiVersion!: "stackkit.binding/v1"
	kind!:       "DeploymentBinding"
	kit!:        "basement-kit" | "cloud-kit" | "modern-homelab"
	name?:       #BindingID
	domain?:     =~"^[a-z0-9]([a-z0-9.-]{0,251}[a-z0-9])?$"
	timezone?:   =~"^[A-Za-z0-9_+/-]{1,64}$"
	locale?:     =~"^[A-Za-z0-9_.@-]{1,32}$"
	setupLevel?: "clean" | "identity" | "tailored"
	// Local, explicit decisions for selected workloads only.
	workloadSetupLevels?: [#BindingID]: "clean" | "identity" | "tailored"
	// Nodes are StackSpec node IDs. An omitted map keeps the kit's own nodes, or
	// the nodes of the existing home. Measured facts stay in the Inventory.
	nodes?: [#BindingID]: {
		site?:  #BindingID
		roles!: #BindingRoles
	}
	placements?: [#BindingID]: #BindingID
	storage?: {
		dataRoot?:   #BindingPath
		backupRoot?: #BindingPath
		stacksRoot?: #BindingPath
	}
	capabilities?: [...#BindingID] & list.MaxItems(64)
	credentialSlots?: [#BindingID]: [#BindingID]: =~"^secret://[^[:space:]]{1,240}$"
	// A confirmation accepts what the blueprint permits. It cannot permit it.
	coLocations?: [...{node!: #BindingID, roles!: #BindingRoles, confirmed!: bool}] & list.MaxItems(32)
	omit?: {
		roles?: [...#BindingRole] & list.MaxItems(4)
		groups?: [...#BindingID] & list.MaxItems(128)
		workloads?: [...#BindingID] & list.MaxItems(128)
		// group/setting pairs.
		preferences?: [...=~"^[a-z][a-z0-9-]{0,95}/[a-z][a-z0-9-]{0,95}$"] & list.MaxItems(256)
	}
	// Exact effect IDs from the preview, one per accepted wider access.
	consents?: [...=~"^[a-z0-9][^[:cntrl:][:space:]]{0,255}$"] & list.MaxItems(512)
}

#BindingID:    =~"^[a-z][a-z0-9-]{0,95}$"
#BindingRole:  "controller" | "worker" | "storage" | "edge"
#BindingRoles: [...#BindingRole] & list.MinItems(1) & list.MaxItems(4)
#BindingPath:  =~"^/[^[:cntrl:]]{1,255}$"
