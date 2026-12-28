// StackBlueprint is a portable, data-only snapshot of recorded desired choices.
// Binding to a target host and applying the choices are separate operations.
package foundation

import "list"

#StackBlueprint: {
	apiVersion!:    "stackkit.blueprint/v1"
	kind!:          "StackBlueprint"
	catalogDigest!: =~"^sha256:[a-f0-9]{64}$"
	// The catalog digest is the exact compatibility pin for this format.
	intent!:         "recorded-desired"
	frozenDefaults!: #BlueprintFrozenDefaults
	groups!:         close({[#BlueprintID]: #BlueprintGroup})
	// Absent constraints permit no co-location beyond the receiving kit's own.
	roleConstraints?: #BlueprintRoleConstraints
}

// coLocation names role sets one node may carry after local confirmation.
// separation names roles that never share a node.
#BlueprintRoleConstraints: {
	coLocation?: [...#BlueprintRoleSet] & list.MaxItems(16)
	separation?: [...#BlueprintRoleSet] & list.MaxItems(16)
}

#BlueprintRoleSet: [...("controller" | "worker" | "storage" | "edge")] & list.MinItems(2) & list.MaxItems(4)

#BlueprintFrozenDefaults: {
	bootstrapLevel!: #BlueprintSetupLevel
}

#BlueprintID:          =~"^[a-z][a-z0-9-]{0,95}$"
#BlueprintSetupLevel:  "clean" | "identity" | "tailored"
#BlueprintRoles:       [...("controller" | "worker" | "storage" | "edge")] & list.MaxItems(4)
#BlueprintIDs:         [...#BlueprintID] & list.MaxItems(128)
#BlueprintValue:       bool | #BlueprintID
#BlueprintRealization: "install" | "recorded"

#BlueprintGroup: {
	setupLevel!: #BlueprintSetupLevel
	workloads!: [#BlueprintID]:              #BlueprintWorkload
	preferences!: [#BlueprintID]:            #BlueprintValue
	configuration!: [#BlueprintID]:          #BlueprintSetting
	templates!: [#BlueprintID]:              #BlueprintTemplate
	capabilityRequirements!: [#BlueprintID]: #BlueprintCapability
	capabilityBundles!: [#BlueprintID]:      #BlueprintBundle
}

#BlueprintWorkload: {
	required!: bool
	// An absent choice is an unselected optional workload.
	choice?: {
		alternative!:   #BlueprintID
		setupLevel?:    #BlueprintSetupLevel
		requiresRoles!: #BlueprintRoles
		computeProfiles!: [#BlueprintID]: #BlueprintID
		acceleratorProfiles?: #BlueprintAcceleratorProfiles
	}
	defaultAlternative?: #BlueprintID
	supportedSiteKinds!: [...("home" | "cloud")] & list.MaxItems(2)
	exclusiveNode!:      bool
	alternatives!: [#BlueprintID]: #BlueprintAlternative
}

// Only catalog-declared module and profile pairs can travel as accelerator
// choices. CPU operation has no accelerator profile.
#BlueprintAcceleratorProfiles: close({
	"stackkits-anythingllm-runtime"?: "amd" | "nvidia"
	"stackkits-comfyui-runtime"?:     "nvidia"
	"stackkits-private-ai-runtime"?:  "amd" | "nvidia"
})

#BlueprintAlternative: {
	realization!: #BlueprintRealization
	setupMode?:   "manual" | "automatic" | "on-demand"
	modules!: [#BlueprintID]: #BlueprintModule
}

#BlueprintModule: {
	requiredRoles!:         #BlueprintRoles
	authoritySite!:         "any" | "control-authority-site" | "non-control-authority-sites"
	controlPlaneMembers!:   "any" | "only" | "exclude"
	defaultComputeProfile?: #BlueprintID
	computeProfiles!: [#BlueprintID]: #BlueprintComputeProfile
}

#BlueprintComputeProfile: {
	minimumResources?: {
		cpuCores?:                    number & >=0
		ramGB?:                       number & >=0
		storageGB?:                   number & >=0
		amd64MicroarchitectureLevel?: int & >=1 & <=4
		architectures?:               [...("amd64" | "arm64")] & list.MaxItems(2)
	}
}

#BlueprintSetting: #BlueprintToggleSetting | #BlueprintChoiceSetting

#BlueprintToggleSetting: {
	realization!: #BlueprintRealization
	workload?:    #BlueprintID
	type!:        "toggle"
	default!:     bool
}

#BlueprintChoiceSetting: {
	realization!: #BlueprintRealization
	workload?:    #BlueprintID
	type!:        "choice"
	default!:     #BlueprintID
	options!: [#BlueprintID]: {
		realization!:         #BlueprintRealization
		minimumMemoryGB?:     int & >0
		requiresAccelerator!: bool
	}
}

#BlueprintTemplate: {
	alternative!: #BlueprintID
	settings!: [#BlueprintID]: #BlueprintValue
}

#BlueprintCapability: {
	required!:            bool
	enabledByDefault!:    bool
	requires!:            #BlueprintIDs
	requiresAccelerator!: bool
	defaultOption!:       #BlueprintID
	options!: [#BlueprintID]: {
		realization!:        #BlueprintRealization
		workload?:           #BlueprintID
		defaultAlternative?: #BlueprintID
		alternatives!:       #BlueprintIDs
	}
}

#BlueprintBundle: {
	capabilities!:          #BlueprintIDs
	defaults!:              #BlueprintIDs
	required!:              bool
	enabledByDefault!:      bool
	requiresSandbox!:       bool
	recommendsAccelerator!: bool
}
