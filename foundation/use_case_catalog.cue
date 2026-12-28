// Package foundation -- Dynamic StackKits product use-case catalog.
//
// This is the single product-intent registry for documentation projections.
// It deliberately has no maturity or progress field: implementation progress is
// derived from Package CUE, Architecture v2 workloads/lifecycles, modules, and
// source-SHA-bound evidence by `stackkit docs`.
package foundation

import "list"

#UseCaseCompletenessGate:
	"product-intent" |
	"use-case-package" |
	"runtime-workload" |
	"component-closure" |
	"delivery-adapter" |
	"setup-network-auth-data-backup" |
	"application-lifecycle" |
	"source-sha-tests" |
	"runtime-evidence" |
	"release-documentation"

#UseCaseCatalogComponent: {
	id:   =~"^[a-z][a-z0-9-]+$"
	name: string & =~"^.+$"
	role: "primary" | "alternative" | "supporting" | "connector" | "bridge"
	kind: "application" | "module" | "service" | "connector" | "bridge"
}

#UseCaseNotApplicable: {
	// An explicit, CUE-owned reason is required so a generator can never hide a
	// missing contract behind an unreviewed not-applicable result.
	reason: string & =~"^.+$"
}

// A decision an operator can make about a use case before it is installed.
//
// This is the product's answer to "what can I set and decide?" per use case.
// Until it existed, every consumer surface (the Homelab creation wizard
// first) could only show the same three facts for every use case, because the
// catalog carried nothing else that differs between them (owner finding
// 2026-09-05). Keep each list SHORT: a setting earns its place by being a
// decision a homelab owner actually makes, not by existing in the product.
#UseCaseSettingOption: {
	id:   =~"^[a-z][a-z0-9-]+$"
	name: string & =~"^.+$"
	// One-line consequence of choosing it, customer-facing.
	note?: string & =~"^.+$"
	// Overrides the setting's realization for this option, so a recorded
	// setting can still say that its default choice is what installs.
	realization?: "install" | "recorded"
	// The server memory in GB this option needs to run well. A consumer that
	// knows the target server recommends the largest option that fits.
	minMemoryGb?: int & >0
	// The option needs a GPU or other accelerator to be usable in practice.
	needsAccelerator?: bool
	// The option widens exposure; it can never be the setting's default.
	widens?: #UseCaseWidening
}

// How a setting or option widens a use case beyond the safe default
// (docs/USE_CASE_STANDARD.md D4): reachable without an account, open account
// creation, or user data sent to an outside provider.
#UseCaseWidening: "public-access" | "self-signup" | "external-data"

#UseCaseSetting: {
	id:   =~"^[a-z][a-z0-9-]+$"
	name: string & =~"^.+$"
	kind: "choice" | "toggle" | "text"
	// Which drawer group it belongs to. Fixed vocabulary so consumers can order
	// and label groups consistently across use cases.
	group: "backend" | "profile" | "storage" | "hardware" | "access" | "features"
	// Whether the summary line of the large card carries it, or only the
	// advanced drawer does. Level two vs level three of the depth model.
	depth: "summary" | "advanced"
	// One sentence, customer-facing, said once next to the control.
	help?: string & =~"^.+$"
	if kind == "choice" {
		options: [...#UseCaseSettingOption] & [_, _, ...]
		default: string
		// D4: the default option never widens exposure.
		_safeDefault: [for option in options if option.id == default && option.widens != _|_ {option.id}] & []
	}
	if kind == "toggle" {
		default: bool
	}

	// D4: a toggle that widens exposure is off by default.
	widens?: #UseCaseWidening
	if widens != _|_ {
		kind:    "toggle"
		default: false
	}
	if kind == "text" {
		default:      string
		placeholder?: string
	}

	// Whether the pinned release applies this decision at install time, or
	// only records it against the homelab for a later release to honour. A
	// consumer shows a recorded setting as such; it never hides it, because
	// the creation surface shows the target state (owner decision 2026-09-05).
	realization: "install" | "recorded"

	// The Architecture v2 application workload this toggle selects in the
	// StackSpec when it is on (an add-on such as a music server, or another
	// use case such as the document archive). Such a toggle installs.
	workloadRef?: =~"^[a-z][a-z0-9-]+$"
	if workloadRef != _|_ {
		kind:        "toggle"
		realization: "install"
	}

	// The Architecture v2 module whose accelerator profile this choice
	// selects: every option except the default is the ID of one of the
	// module's acceleratorProfiles, applied with `stackkit init
	// --module-accelerator-profile <module>=<option>`. The default option
	// selects no profile (CPU). The catalog generator checks the options.
	acceleratorProfileOf?: =~"^[a-z][a-z0-9-]+$"
	if acceleratorProfileOf != _|_ {
		kind:        "choice"
		realization: "install"
	}
}

// One tool that can realize a capability module.
#UseCaseCapabilityOption: {
	id:    =~"^[a-z][a-z0-9-]+$" & !="off"
	name:  string & =~"^.+$"
	note?: string & =~"^.+$"

	// install: the pinned release installs the option through the named
	// Architecture v2 application workload alternative. recorded: the option is
	// planned; authoring refuses it until its workload lands, never a silent
	// no-op. Several options may share one workload alternative (a bundle).
	realization: "install" | "recorded"
	// pending names what a recorded option waits for; authoring repeats it in
	// the refusal so the owner learns the exact blocker, not only "planned".
	pending?: string & =~"^.+$"
	if pending != _|_ {
		realization: "recorded"
	}
	workloadRef?:    =~"^[a-z][a-z0-9-]+$"
	alternativeRef?: =~"^[a-z][a-z0-9-]+$"
	if realization == "install" {
		workloadRef:    =~"^[a-z][a-z0-9-]+$"
		alternativeRef: =~"^[a-z][a-z0-9-]+$"
	}
	if workloadRef != _|_ || alternativeRef != _|_ {
		realization: "install"
	}

	// alternativeRefs lists every alternative of workloadRef that installs
	// this tool (a bundle shared by several alternatives, such as Ollama in
	// both chat compositions). alternativeRef is the one resolved when no
	// other module of the use case decides the workload; another module may
	// pick any listed alternative without a conflict.
	alternativeRefs?: [...=~"^[a-z][a-z0-9-]+$"] & list.MinItems(1)
	if alternativeRefs != _|_ {
		realization:                    "install"
		_alternativeRefsIncludePrimary: list.Contains(alternativeRefs, alternativeRef) & true
		_alternativeRefsUnique:         list.UniqueItems(alternativeRefs) & true
	}
}

// A capability module is an independently selectable part of one use case
// (for example speech or image generation inside Private AI). Its ID is a
// stable authoring identity: `stackkit init --use-case-capability
// <use-case>.<capability>=<option|off>`. Each has one default tool and at
// most one alternative. Selections are closed: unknown IDs, unmet
// dependencies, recorded options and contradictory workload choices are
// refused. Selecting the use case without a capability choice resolves the
// enabledByDefault composition, which must equal the use case's previous
// selection so existing authoring keeps its exact StackSpec.
#UseCaseCapabilityModule: {
	id:    =~"^[a-z][a-z0-9-]+$"
	name:  string & =~"^.+$"
	help?: string & =~"^.+$"
	// A required capability is part of every selection; it cannot be off.
	required:         bool | *false
	enabledByDefault: bool | *false
	if required {
		enabledByDefault: true
	}

	// Capabilities that must be enabled together with this one.
	requires: [...=~"^[a-z][a-z0-9-]+$"] | *[]
	// The realizing module must run with an explicit accelerator profile.
	requiresAccelerator: bool | *false
	default:             #UseCaseCapabilityOption
	alternative?: #UseCaseCapabilityOption & {id: !=default.id}
	_notSelfRequired: [for ref in requires if ref == id {ref}] & []
}

// A bundle groups capability modules of one use case under one customer-facing
// choice (owner request 2026-10-13: Private AI offers five bundles instead of
// ten modules). It is catalog grouping only: turning a bundle on selects its
// defaults through the same `--use-case-capability` authoring, so StackSpec,
// resolver and workloads never see a bundle. A use case that declares bundles
// places every capability module in exactly one of them.
#UseCaseBundle: {
	id:    =~"^[a-z][a-z0-9-]+$"
	name:  string & =~"^.+$"
	help?: string & =~"^.+$"
	// Concrete things a person does with the bundle, in customer language.
	examples?: [...string & =~"^.+$"] & list.MinItems(1)
	// The capability modules this bundle groups, in display order. A module
	// several bundles need may appear in each of them; it installs once.
	capabilities: [...=~"^[a-z][a-z0-9-]+$"] & list.MinItems(1)
	// The modules turning the bundle on selects; the others stay individual
	// choices inside it. A bundle that is on by default selects exactly its
	// enabledByDefault modules, so the default composition never changes.
	defaults: [...=~"^[a-z][a-z0-9-]+$"] & list.MinItems(1)
	// Derived facts, checked by the catalog generator: a bundle is required
	// when it holds a required module and on by default when it holds a module
	// that is on by default.
	required:         bool | *false
	enabledByDefault: bool | *false
	if required {
		enabledByDefault: true
	}

	// For experienced owners only; consumers never preselect it.
	advanced: bool | *false
	if advanced {
		enabledByDefault: false
	}

	// Consumers recommend the bundle when the Node has a GPU; it still runs
	// without one.
	recommendsAccelerator: bool | *false
	// Its installing modules run in a gVisor sandbox; the host needs the runsc
	// runtime (`stackkit host remediate --apply gvisor-runsc`).
	requiresSandbox:     bool | *false
	_capabilitiesUnique: list.UniqueItems(capabilities) & true
	_defaultsUnique:     list.UniqueItems(defaults) & true
	_defaultsInBundle: [for ref in defaults {list.Contains(capabilities, ref) & true}]
}

// Customer copy a template or a first step carries in both product
// languages. Consumers show the page locale's text and fall back to `en`, so
// Homelab, Cloud and the agents say the same words without a message catalog
// of their own.
#UseCaseCopy: {
	de: string & =~"^.+$"
	en: string & =~"^.+$"
}

// A ready-made start for one use case: the backend, fixed values for some of
// its declared settings and the first steps it preselects (owner-approved
// concept "Anwendungsfall-Onboarding", 2026-12-09). Choosing a template only
// sets start values; every decision stays editable afterwards. A value the
// catalog declares no setting for (for example who may open the app, which the
// Homelab creation asks in its own access step) is not part of a template.
#UseCaseTemplate: {
	id:      =~"^[a-z][a-z0-9-]+$"
	label:   #UseCaseCopy
	summary: #UseCaseCopy
	// The component id of the primary or an alternative the template starts
	// with.
	alternative: =~"^[a-z][a-z0-9-]+$"
	// Start values of declared settings, keyed by setting id: a bool for a
	// toggle, an option id for a choice. Every other setting keeps its catalog
	// default. The catalog generator checks each value against its setting.
	settings: [=~"^[a-z][a-z0-9-]+$"]: bool | string
	// The first steps the template preselects, by id. Each must apply to the
	// template's alternative.
	firstSteps: [...=~"^[a-z][a-z0-9-]+$"]
	// Exactly one template of a use case is the recommended one.
	recommended:       bool | *false
	_firstStepsUnique: list.UniqueItems(firstSteps) & true
}

// What a first step asks of the person, from a closed vocabulary every
// consumer can render: put the app on a device, turn on its backup, bring an
// existing library over, invite the household, or show something on a screen.
#UseCaseFirstStepKind: "install_client" | "connect_backup" | "import_from" | "invite_household" | "show_on_screen"

// Where an import_from step brings an existing library from.
#UseCaseImportSource: "google-photos"

// One task right after the rollout that gets a use case into real use. Kubi
// offers it once the use case is ready; Homelab, Cloud and Kubi share one
// state per household, ticked off by the derived completion predicate.
#UseCaseFirstStep: {
	id:      =~"^[a-z][a-z0-9-]+$"
	kind:    #UseCaseFirstStepKind
	label:   #UseCaseCopy
	summary: #UseCaseCopy
	// The component ids of the primary or alternatives the step applies to.
	// A step that names no alternative of the installed backend is not
	// offered. install_client and connect_backup steps point at the official
	// clients the release lists for that application (module
	// presentation.clients).
	alternatives: [...=~"^[a-z][a-z0-9-]+$"] & list.MinItems(1)
	// Kubi can do the step itself through the use case's admitted operations.
	// Without it Kubi guides and the person does the step.
	agent: bool
	// The person may leave the step out.
	optional: bool | *true
	// The derived predicate that ticks the step off by itself, for example
	// the first photo arriving from a phone. Never a manual checkbox.
	completion: =~"^[a-z][a-z0-9-]+$"
	source?:    #UseCaseImportSource
	if kind == "import_from" {
		source: #UseCaseImportSource
	}
	if kind != "import_from" {
		_sourceOnlyForImport: [if source != _|_ {source}] & []
	}
	_alternativesUnique: list.UniqueItems(alternatives) & true
}

// The owner-accepted main intents (D-2026-12-16-02), keyed by id.
// Layer-3 application use cases map 1:1 to their catalog slug (11 intents,
// plus the planned `property` intent, which installs nothing yet).
// Layer-1/Layer-2 user-selectable platform services (`network`, `wiki`) are
// grouped under `platform` and cataloged alongside proxy, tunnel and VPN
// choices in `foundation/platform_catalog.cue`.
#MainUseCaseTitles: {
	photos:       "Photos"
	files:        "Documents & Files"
	vault:        "Vault"
	media:        "Media"
	"smart-home": "Smart Home"
	dev:          "Dev"
	mail:         "Mail"
	game:         "Game"
	automation:   "Automation"
	ai:           "AI"
	marketplace:  "Marketplace"
	property:     "Property Management"
	platform:     "Platform Services (L1/L2)"
}

#MainUseCase: {
	id: or([for id, _ in #MainUseCaseTitles {id}])
	title: #MainUseCaseTitles[id]
}

// A planned use case: discoverable and selectable as an intent, never
// installed. It names the components that may realize it later and why
// nothing installs today. Consumers show it as planned and keep it out of
// every install, create and recommendation request; `stackkit init` refuses
// it because no application workload exists for it.
#UseCasePlanned: {
	// Customer-facing: why nothing installs yet.
	reason: string & =~"^.+$"
	// The components of the entry that may realize it later, in order.
	candidates: [...=~"^[a-z][a-z0-9-]+$"] & list.MinItems(1)
	_candidatesUnique: list.UniqueItems(candidates) & true
}

#UseCaseCatalogEntry: {
	slug:        #UseCaseSlug
	displayName: string & =~"^.+$"
	description: string & =~"^.+$"
	owner:       "stackkits"
	layer:       #UseCaseLayer | *"application"
	components: [ComponentID=#UseCaseSlug]: #UseCaseCatalogComponent & {id: ComponentID}

	// The main use case this entry is grouped under on consumer surfaces. Set
	// only the id; the title is derived from #MainUseCaseTitles.
	mainUseCase: #MainUseCase

	// Gates are derived, never manually marked complete. This map is the only
	// permitted exception and is validated to carry an explanatory reason.
	notApplicable?: [#UseCaseCompletenessGate]: #UseCaseNotApplicable

	// Decisions an operator makes about this use case; see #UseCaseSetting.
	// The backend alternative and the compute profile are NOT listed here:
	// consumers derive those from `components` (role alternative) and the
	// package's computeTiers, so they never drift from the workload graph.
	settings?: [...#UseCaseSetting]

	// Independently selectable capability modules; see
	// #UseCaseCapabilityModule. Only a use case composed of such modules
	// declares them.
	capabilities?: [...#UseCaseCapabilityModule]
	if capabilities != _|_ {
		_capabilityIDsUnique: list.UniqueItems([for capability in capabilities {capability.id}]) & true
		_capabilityRequiresKnown: [for capability in capabilities for ref in capability.requires {
			matches: [for candidate in capabilities if candidate.id == ref {ref}] & list.MinItems(1)
		}]
	}

	// Customer-facing groups of the capability modules; see #UseCaseBundle.
	bundles?: [...#UseCaseBundle] & list.MinItems(2)
	if bundles != _|_ {
		_bundleIDsUnique: list.UniqueItems([for bundle in bundles {bundle.id}]) & true
		_bundledCapabilities: [for bundle in bundles for ref in bundle.capabilities {ref}]
		// A module in no bundle stays in the catalog but setup does not offer
		// it; the generator checks that every required or default module is
		// in a bundle.
		_bundledCapabilitiesKnown: [for ref in _bundledCapabilities {list.Contains([for capability in capabilities {capability.id}], ref) & true}]
	}

	// Ready-made starts for this use case; see #UseCaseTemplate. A template
	// row holds at most four.
	templates?: [...#UseCaseTemplate] & list.MinItems(2) & list.MaxItems(4)
	if templates != _|_ {
		_templateIDsUnique:      list.UniqueItems([for template in templates {template.id}]) & true
		_oneRecommendedTemplate: len([for template in templates if template.recommended {template.id}]) & 1
		_templateAlternativesAreBackends: [for template in templates {
			matches: [for componentID, component in components if componentID == template.alternative && (component.role == "primary" || component.role == "alternative") {componentID}] & list.MinItems(1)
		}]
		// D4: a template never turns on a setting that widens exposure.
		if settings != _|_ {
			_templatesNeverWiden: [for template in templates for setting in settings if setting.widens != _|_ && template.settings[setting.id] != _|_ if template.settings[setting.id] == true {setting.id}] & []
		}
		if firstSteps == _|_ {
			_templatesWithoutFirstSteps: [for template in templates for ref in template.firstSteps {ref}] & []
		}
		if firstSteps != _|_ {
			_templateFirstStepsApply: [for template in templates for ref in template.firstSteps {
				matches: [for step in firstSteps if step.id == ref && list.Contains(step.alternatives, template.alternative) {ref}] & list.MinItems(1)
			}]
		}
	}

	// What gets the use case into real use right after the rollout; see
	// #UseCaseFirstStep. Simplicity over completeness: at most four.
	firstSteps?: [...#UseCaseFirstStep] & list.MinItems(1) & list.MaxItems(4)
	if firstSteps != _|_ {
		_firstStepIDsUnique: list.UniqueItems([for step in firstSteps {step.id}]) & true
		_firstStepAlternativesAreBackends: [for step in firstSteps for ref in step.alternatives {
			matches: [for componentID, component in components if componentID == ref && (component.role == "primary" || component.role == "alternative") {componentID}] & list.MinItems(1)
		}]
	}

	// Path of this use case's guide on docs.kombify.io. Entries sharing a main
	// use case share its guide.
	docs: =~"^/[a-z0-9/-]+$"

	// Set only for a planned use case; see #UseCasePlanned. A planned entry
	// has nothing to configure and lists no installable application, so no
	// consumer can present it as deployable.
	planned?: #UseCasePlanned
	if planned != _|_ {
		_plannedHasNoSetup: [
			if settings != _|_ {"settings"},
			if capabilities != _|_ {"capabilities"},
			if bundles != _|_ {"bundles"},
			if templates != _|_ {"templates"},
			if firstSteps != _|_ {"firstSteps"},
		] & []
		_plannedInstallsNothing: [for id, component in components if component.kind == "application" {id}] & []
		_plannedCandidatesAreComponents: [for ref in planned.candidates {components[ref].id & ref}]
	}
}

// The stable identities of the multi-goal profiles. Consumers key their own
// presentation (icon, colour, copy) on them; none of that belongs here.
#UseCaseBlueprintProfileID: "family" | "documents-media" | "self-employed" | "paperwork-beta" | "infinity"

// A profile is a named set of use cases one person starts together. It names
// goals only: never hardware, provider packages, credentials or approvals, and
// it never decides whether a use case can be delivered. Every list keeps its
// authored order, and every goal is an application entry of this catalog.
#UseCaseBlueprintProfile: {
	id: #UseCaseBlueprintProfileID
	// The goals the profile selects. allGoals selects every application use
	// case the consumer's release offers, so goals stays empty and no second
	// list of the whole catalog exists.
	allGoals?: true
	goals: [...#UseCaseSlug]
	if allGoals == _|_ {
		goals: list.MinItems(1)
	}
	if allGoals != _|_ {
		goals: []
	}
	// The small executable start, and what it leaves for later.
	standardGoals: [...#UseCaseSlug] & list.MinItems(1)
	expansion: [...#UseCaseSlug]
	// The goals a person may leave for later in this profile: the expansion
	// and any standard goal that is not essential to the start.
	allowedExpansion: [...#UseCaseSlug]
	// The goals a blueprint of this profile installs, and the add-on workloads
	// of those goals it may carry.
	blueprintGoals: [...#UseCaseSlug] & list.MinItems(1)
	optionalWorkloads?: [...=~"^[a-z][a-z0-9-]+$"] & list.MinItems(1)

	_listsUnique: [for refs in [goals, standardGoals, expansion, allowedExpansion, blueprintGoals] {list.UniqueItems(refs) & true}]
	if optionalWorkloads != _|_ {
		_optionalWorkloadsUnique: list.UniqueItems(optionalWorkloads) & true
	}
	_expansionIsLater: [for ref in expansion if list.Contains(standardGoals, ref) {ref}] & []
	_expansionIsAllowed: [for ref in expansion {list.Contains(allowedExpansion, ref) & true}]
	if allGoals == _|_ {
		_refsInProfile: [for refs in [standardGoals, expansion, allowedExpansion, blueprintGoals] for ref in refs {list.Contains(goals, ref) & true}]
	}
}

#UseCaseCatalog: {
	apiVersion: "stackkits-use-case-catalog/v1"
	entries: [Slug=#UseCaseSlug]: #UseCaseCatalogEntry & {slug: Slug}

	// In display order. The generator additionally closes optionalWorkloads
	// over the add-on workloads of the profile's blueprint goals.
	blueprintProfiles: [...#UseCaseBlueprintProfile] & list.MinItems(1)
	_blueprintProfileIDsUnique: list.UniqueItems([for profile in blueprintProfiles {profile.id}]) & true
	_blueprintProfileGoals: [for slug, entry in entries if entry.layer == "application" {slug}]
	_blueprintProfileGoalsKnown: [for profile in blueprintProfiles for refs in [profile.goals, profile.standardGoals, profile.expansion, profile.allowedExpansion, profile.blueprintGoals] for ref in refs {
		list.Contains(_blueprintProfileGoals, ref) & true
	}]
	// A planned use case is never part of what a blueprint installs or of
	// the executable start of a profile.
	_plannedGoals: [for slug, entry in entries if entry.planned != _|_ {slug}]
	_blueprintProfilesInstallNoPlannedGoal: [for profile in blueprintProfiles for refs in [profile.standardGoals, profile.blueprintGoals] for ref in refs if list.Contains(_plannedGoals, ref) {ref}] & []
	// The Paperwork beta profile is derived from catalog facts, not names:
	// its goals are exactly the application use cases that list the
	// `paperwork` component, planned ones included.
	_paperworkBetaGoals: [for profile in blueprintProfiles if profile.id == "paperwork-beta" for ref in profile.goals {ref}]
	_paperworkUseCases: [for slug, entry in entries if entry.layer == "application" && entry.components.paperwork != _|_ {slug}]
	_paperworkBetaGoalsCarryPaperwork: [for ref in _paperworkBetaGoals {list.Contains(_paperworkUseCases, ref) & true}]
	_paperworkUseCasesInBeta: [for slug in _paperworkUseCases {list.Contains(_paperworkBetaGoals, slug) & true}]
}

// UseCaseCatalog is intentionally a map rather than a fixed list. Adding a
// typed entry changes all generated catalog projections without changing any
// generator code or a hand-maintained count.
UseCaseCatalog: #UseCaseCatalog & {
	blueprintProfiles: [
		{
			id: "family"
			goals: ["photos", "files", "media", "smart-home", "vault"]
			standardGoals: ["photos", "files", "media", "vault"]
			expansion: ["smart-home"]
			allowedExpansion: ["smart-home", "photos", "media"]
			blueprintGoals: ["photos", "files", "vault"]
			optionalWorkloads: ["photos-kiosk"]
		},
		{
			id: "documents-media"
			goals: ["files", "photos", "media"]
			standardGoals: ["files", "photos", "media"]
			expansion: []
			allowedExpansion: ["photos", "media"]
			blueprintGoals: ["files", "photos", "media"]
		},
		{
			id: "self-employed"
			goals: ["files", "vault", "mail", "ai", "automation"]
			standardGoals: ["files", "vault", "mail", "automation"]
			expansion: ["ai"]
			allowedExpansion: ["automation", "ai"]
			// Automation is an expansion when the public catalog cannot install it.
			blueprintGoals: ["files", "vault", "mail"]
		},
		{
			// Paperwork beta testers start every use case kombify Paperwork can
			// serve in one step: Documents & Files and Mail (Paperwork is a
			// recorded alternative there) and the planned Property Management.
			// The blueprint installs only the executable goals with their
			// defaults; Property Management stays a planned intent.
			id: "paperwork-beta"
			goals: ["files", "mail", "property"]
			standardGoals: ["files", "mail"]
			expansion: []
			allowedExpansion: []
			blueprintGoals: ["files", "mail"]
		},
		{
			id:       "infinity"
			allGoals: true
			goals: []
			standardGoals: ["files", "vault", "mail", "dev"]
			expansion: ["photos", "media", "smart-home", "ai", "game", "automation", "marketplace"]
			allowedExpansion: ["photos", "media", "smart-home", "ai", "game", "automation", "marketplace"]
			blueprintGoals: ["files", "vault", "mail", "dev"]
		},
	]
	entries: {
		"smart-home": {
			slug:        "smart-home"
			displayName: "Smart Home"
			description: "We recommend Home Assistant for guided device setup and Assist. Choose openHAB for its bindings and rules. Both run on a private route."
			owner:       "stackkits"
			mainUseCase: id: "smart-home"
			docs: "/guides/stackkits/use-cases/smart-home"
			components: {
				"home-assistant": {id: "home-assistant", name: "Home Assistant", role: "primary", kind: "application"}
				openhab: {id: "openhab", name: "openHAB", role: "alternative", kind: "application"}
				mosquitto: {id: "mosquitto", name: "Eclipse Mosquitto", role: "supporting", kind: "service"}
				zigbee2mqtt: {id: "zigbee2mqtt", name: "Zigbee2MQTT", role: "supporting", kind: "application"}
				esphome: {id: "esphome", name: "ESPHome", role: "supporting", kind: "application"}
			}
			settings: [
				{
					id:    "operating-form"
					name:  "Home Assistant installation"
					kind:  "choice"
					group: "profile"
					depth: "summary"
					help:  "Choose Container, or a dedicated Home Assistant OS appliance. Home Assistant OS only works on a device StackKits has separately approved for it."
					options: [
						{id: "container", name: "Container", note: "Home Assistant Core. You manage the host services around it yourself; no Supervisor or Apps."},
						{id: "haos", name: "Home Assistant OS", note: "Dedicated appliance with Supervisor and Apps. Home Assistant OS handles its own system maintenance."},
					]
					default:     "container"
					realization: "install"
				},
				{
					id:    "instance-origin"
					name:  "Existing installation"
					kind:  "choice"
					group: "profile"
					depth: "summary"
					help:  "An existing Home Assistant is only looked at; its accounts, integrations and settings stay as they are. Moving it onto this Node is a separate step that takes a backup first."
					options: [
						{id: "new", name: "Create new"},
						{id: "existing", name: "Connect existing", note: "Keeps your current setup as it is. Managing it needs a separate permission."},
					]
					default:     "new"
					realization: "install"
				},
				{
					id:          "device-passthrough"
					name:        "USB devices"
					kind:        "toggle"
					group:       "hardware"
					depth:       "summary"
					help:        "Let Home Assistant use a Zigbee, Z-Wave or other USB stick plugged into this Node."
					default:     false
					realization: "recorded"
				},
				{
					id:          "lan-discovery"
					name:        "Allow discovery on the home network"
					kind:        "toggle"
					group:       "access"
					depth:       "advanced"
					help:        "A new Home Assistant on a home node finds devices on the home network unless this setting is explicitly false. Turn it on to add the Matter Server or the Apple Home bridge. Home Assistant stays on its private bridge."
					default:     false
					realization: "install"
				},
				{
					id:          "matter-server"
					name:        "Local Matter Server"
					kind:        "toggle"
					group:       "features"
					depth:       "advanced"
					help:        "Add Matter Server to a new Home Assistant Container on a home node. Enable home network discovery first, then pair devices in Home Assistant."
					default:     false
					realization: "install"
				},
				{
					id:          "homekit-bridge-ip"
					name:        "Apple Home bridge address"
					kind:        "text"
					group:       "access"
					depth:       "advanced"
					help:        "Leave blank to keep the bridge off. With home discovery enabled, enter this node’s private IPv4 address to announce the bridge on that interface and accept Apple Home connections on TCP 21064."
					default:     ""
					placeholder: "192.168.1.20"
					realization: "install"
				},
				{
					id:          "mqtt-broker"
					name:        "MQTT broker"
					kind:        "toggle"
					group:       "features"
					depth:       "advanced"
					help:        "Add Eclipse Mosquitto so MQTT devices, Zigbee2MQTT and ESPHome can talk to Home Assistant."
					default:     false
					realization: "install"
					workloadRef: "smart-home-mqtt"
				},
				{
					id:          "zigbee-bridge"
					name:        "Zigbee devices"
					kind:        "toggle"
					group:       "features"
					depth:       "summary"
					help:        "Add Zigbee2MQTT to use Zigbee lights and sensors without vendor hubs. You choose the Zigbee USB adapter and the MQTT broker address."
					default:     false
					realization: "install"
					workloadRef: "smart-home-zigbee"
				},
				{
					id:          "esphome"
					name:        "ESPHome devices"
					kind:        "toggle"
					group:       "features"
					depth:       "advanced"
					help:        "Add ESPHome to build and update firmware for your own ESP32 sensors and switches."
					default:     false
					realization: "install"
					workloadRef: "smart-home-esphome"
				},
				{
					id:          "kombify-notify"
					name:        "Companion Feed notices"
					kind:        "toggle"
					group:       "features"
					depth:       "advanced"
					help:        "Add the opt-in notify.kombify action so Home Assistant automations can send short notices through the local node agent."
					default:     false
					realization: "install"
				},
			]
		}
		photos: {
			slug:        "photos"
			displayName: "Photos and Memories"
			description: "Family photo and video vault with mobile backup, search, and shared memories."
			owner:       "stackkits"
			mainUseCase: id: "photos"
			docs: "/guides/stackkits/use-cases/photos"
			components: {
				immich: {id: "immich", name: "Immich", role: "primary", kind: "application"}
				"immich-lite": {id: "immich-lite", name: "Immich Lite (no smart search)", role: "alternative", kind: "application"}
				"ente-photos": {id: "ente-photos", name: "Ente Photos", role: "alternative", kind: "application"}
				"immich-public-proxy": {id: "immich-public-proxy", name: "Immich Public Proxy", role: "supporting", kind: "application"}
				"immich-kiosk": {id: "immich-kiosk", name: "Immich Kiosk", role: "supporting", kind: "application"}
				"immich-power-tools": {id: "immich-power-tools", name: "Immich Power Tools", role: "supporting", kind: "application"}
			}
			settings: [
				{
					id:          "machine-learning"
					name:        "Smart search and faces"
					kind:        "toggle"
					group:       "features"
					depth:       "summary"
					help:        "Recognise faces and search photos by what is in them. Needs more memory on the Node."
					default:     true
					realization: "recorded"
				},
				{
					id:    "library-volume"
					name:  "Where photos are stored"
					kind:  "choice"
					group: "storage"
					depth: "advanced"
					help:  "A dedicated disk keeps a growing library off the system disk."
					options: [
						{id: "kit-storage", name: "Kit storage", note: "Shared storage of this StackKit"},
						{id: "dedicated-disk", name: "Dedicated disk", note: "An extra disk on the Node, just for photos"},
					]
					default:     "kit-storage"
					realization: "recorded"
				},
				{
					id:          "public-sharing"
					name:        "Public share links"
					kind:        "toggle"
					group:       "access"
					depth:       "summary"
					help:        "Add Immich Public Proxy so people without an account can open the albums you share, while Immich itself stays private."
					widens:      "public-access"
					default:     false
					realization: "install"
					workloadRef: "photos-share"
				},
				{
					id:          "kiosk"
					name:        "Photo frame and TV slideshow"
					kind:        "toggle"
					group:       "features"
					depth:       "advanced"
					help:        "Add Immich Kiosk to show albums or people as a slideshow on a photo frame, TV or tablet."
					default:     false
					realization: "install"
					workloadRef: "photos-kiosk"
				},
				{
					id:          "power-tools"
					name:        "Library power tools"
					kind:        "toggle"
					group:       "features"
					depth:       "advanced"
					help:        "Add Immich Power Tools for bulk work: merge people, fix missing locations and tidy albums."
					default:     false
					realization: "install"
					workloadRef: "photos-tools"
				},
			]
			// Who may open the library is the Homelab creation's access step,
			// not a catalog setting, so no template sets it.
			templates: [
				{
					id: "family"
					label: {de: "Familie", en: "Family"}
					summary: {
						de: "Fotos von allen Handys im Haushalt, gemeinsame Alben, Bilder auf den Fernseher."
						en: "Photos from every phone in the household, shared albums, pictures on the TV."
					}
					alternative: "immich"
					settings: {
						"machine-learning": true
						"library-volume":   "kit-storage"
						kiosk:              true
					}
					firstSteps: ["phone-backup", "google-import", "invite-household", "first-album-on-tv"]
					recommended: true
				},
				{
					id: "just-me"
					label: {de: "Nur für mich", en: "Just me"}
					summary: {
						de: "Deine eigenen Fotos sichern und wiederfinden."
						en: "Back up and find your own photos."
					}
					alternative: "immich"
					settings: "machine-learning": true
					firstSteps: ["phone-backup", "google-import"]
				},
				{
					id: "big-library"
					label: {de: "Große Sammlung", en: "Big library"}
					summary: {
						de: "Eigene Festplatte und Werkzeuge für viele Fotos."
						en: "Its own disk and tools for a large library."
					}
					alternative: "immich"
					settings: {
						"library-volume": "dedicated-disk"
						"power-tools":    true
					}
					firstSteps: ["phone-backup", "google-import"]
				},
				{
					id: "private-encrypted"
					label: {de: "Privat verschlüsselt", en: "Private and encrypted"}
					summary: {
						de: "Mit Ente statt Immich, Ende-zu-Ende verschlüsselt."
						en: "Ente instead of Immich, end-to-end encrypted."
					}
					alternative: "ente-photos"
					firstSteps: ["phone-backup"]
				},
			]
			// Kubi's Photos operations admit Immich only, so every step Kubi
			// does names Immich alone. Immich Lite has no client listing.
			firstSteps: [
				{
					id:   "phone-backup"
					kind: "connect_backup"
					label: {de: "Handy-Backup einrichten", en: "Set up phone backup"}
					summary: {
						de: "App per QR-Code aufs Handy, dann Backup an. Abgehakt, sobald das erste Foto ankommt."
						en: "Get the app with a QR code, then turn on backup. Done once the first photo arrives."
					}
					alternatives: ["immich", "ente-photos"]
					agent:      false
					completion: "first-phone-upload"
				},
				{
					id:     "google-import"
					kind:   "import_from"
					source: "google-photos"
					label: {de: "Google Fotos übernehmen", en: "Bring over Google Photos"}
					summary: {
						de: "Mit Alben, Datum und Ort. Zwei Tipps bei Google, den Rest macht Kubi."
						en: "With albums, dates and places. Two taps at Google, Kubi does the rest."
					}
					alternatives: ["immich"]
					agent:      true
					completion: "import-finished"
				},
				{
					id:   "invite-household"
					kind: "invite_household"
					label: {de: "Haushalt einladen", en: "Invite your household"}
					summary: {
						de: "Alle aus deinem Haushalt bekommen Zugang und ein gemeinsames Album."
						en: "Everyone in your household gets access and a shared album."
					}
					alternatives: ["immich"]
					agent:      true
					completion: "household-member-joined"
				},
				{
					id:   "first-album-on-tv"
					kind: "show_on_screen"
					label: {de: "Erstes Album am Fernseher", en: "First album on the TV"}
					summary: {
						de: "Kubi zeigt dein neuestes Album auf dem Bildschirm, den du wählst."
						en: "Kubi shows your newest album on the screen you pick."
					}
					alternatives: ["immich"]
					agent:      true
					completion: "album-shown-on-screen"
				},
			]
		}
		media: {
			slug:        "media"
			displayName: "Media Library"
			description: "Private media library and streaming for your household's own collection. We recommend Jellyfin: StackKits prepares its administrator and it stays fully open source. Choose Emby for its own TV and mobile apps; you complete Emby's first-run wizard yourself and some client features need an Emby Premiere licence."
			owner:       "stackkits"
			mainUseCase: id: "media"
			docs: "/guides/stackkits/use-cases/media"
			components: {
				jellyfin: {id: "jellyfin", name: "Jellyfin", role: "primary", kind: "application"}
				emby: {id: "emby", name: "Emby", role: "alternative", kind: "application"}
				navidrome: {id: "navidrome", name: "Navidrome", role: "supporting", kind: "application"}
				audiobookshelf: {id: "audiobookshelf", name: "Audiobookshelf", role: "supporting", kind: "application"}
			}
			settings: [
				{
					id:    "hardware-transcoding"
					name:  "Hardware transcoding"
					kind:  "choice"
					group: "hardware"
					depth: "summary"
					help:  "Use the Node's GPU to convert video for phones and TVs."
					options: [
						{id: "auto", name: "Automatic", note: "Use a GPU when the Node has one"},
						{id: "off", name: "Off", note: "Software only; fine for one stream at a time"},
						{id: "on", name: "Always", note: "Requires a supported GPU"},
					]
					default:     "auto"
					realization: "recorded"
				},
				{
					id:    "library-volume"
					name:  "Where media is stored"
					kind:  "choice"
					group: "storage"
					depth: "advanced"
					help:  "A dedicated disk keeps a large library off the system disk."
					options: [
						{id: "kit-storage", name: "Kit storage", note: "Shared storage of this StackKit"},
						{id: "dedicated-disk", name: "Dedicated disk", note: "An extra disk on the Node, just for media"},
					]
					default:     "kit-storage"
					realization: "recorded"
				},
				{
					id:          "music-server"
					name:        "Music streaming"
					kind:        "toggle"
					group:       "features"
					depth:       "summary"
					help:        "Add Navidrome to stream your music library to Subsonic-compatible apps."
					default:     false
					realization: "install"
					workloadRef: "media-music"
				},
				{
					id:          "audiobooks"
					name:        "Audiobooks and podcasts"
					kind:        "toggle"
					group:       "features"
					depth:       "advanced"
					help:        "Add Audiobookshelf for audiobooks and podcasts with progress sync on your phone."
					default:     false
					realization: "install"
					workloadRef: "media-audiobooks"
				},
			]
		}
		vault: {
			slug:        "vault"
			displayName: "Password Vault"
			description: "Private password and secure-note vault. You stay in control of its updates and recovery. We recommend Vaultwarden for a personal vault with official Bitwarden clients. Choose Passbolt CE when a household shares secrets as a team; you complete Passbolt's own first-administrator registration in its browser extension."
			owner:       "stackkits"
			mainUseCase: id: "vault"
			docs: "/guides/stackkits/use-cases/vault"
			components: {
				vaultwarden: {id: "vaultwarden", name: "Vaultwarden", role: "primary", kind: "application"}
				passbolt: {id: "passbolt", name: "Passbolt CE", role: "alternative", kind: "application"}
			}
			settings: [
				{
					id:          "open-signups"
					name:        "Open sign-ups"
					kind:        "toggle"
					group:       "access"
					depth:       "advanced"
					help:        "Let people create their own vault account. Off means the owner invites them."
					widens:      "self-signup"
					default:     false
					realization: "recorded"
				},
			]
		}
		files: {
			slug:        "files"
			displayName: "File Storage and Documents"
			description: "We recommend Cloudreve for file sharing, Nextcloud with Euro-Office for collaborative editing and Paperless-ngx for OCR. Choose OpenCloud for filesystem storage or Papra for a lightweight archive."
			owner:       "stackkits"
			mainUseCase: id: "files"
			docs: "/guides/stackkits/use-cases/documents-and-files"
			// The archive runs independently of the store. Only Nextcloud can
			// share the private editor network with Euro-Office.
			components: {
				cloudreve: {id: "cloudreve", name: "Cloudreve", role: "primary", kind: "application"}
				nextcloud: {id: "nextcloud", name: "Nextcloud", role: "alternative", kind: "application"}
				opencloud: {id: "opencloud", name: "OpenCloud", role: "alternative", kind: "application"}
				// D-2026-11-13-20: Until the self-hostable edition's image is
				// published, the alternative binds the owner's hosted instance.
				paperwork: {id: "paperwork", name: "kombify Paperwork", role: "alternative", kind: "connector"}
				"euro-office": {id: "euro-office", name: "Euro-Office", role: "supporting", kind: "application"}
				"paperless-ngx": {id: "paperless-ngx", name: "Paperless-ngx", role: "supporting", kind: "application"}
				papra: {id: "papra", name: "Papra", role: "supporting", kind: "application"}
			}
			settings: [
				{
					id:          "paperless"
					name:        "Document archive"
					kind:        "toggle"
					group:       "features"
					depth:       "summary"
					help:        "Add Paperless-ngx to scan, read (OCR) and search your paper documents next to your files."
					default:     false
					realization: "install"
					workloadRef: "documents"
				},
				{
					id:          "office-editing"
					name:        "Office editing"
					kind:        "toggle"
					group:       "features"
					depth:       "summary"
					help:        "Add Euro-Office to edit documents, spreadsheets and presentations in the browser. Requires Nextcloud (files=nextcloud) on the same node and connects through the eurooffice app with custodied JWT."
					default:     false
					realization: "install"
					workloadRef: "files-office"
				},
				{
					id:    "library-volume"
					name:  "Where files are stored"
					kind:  "choice"
					group: "storage"
					depth: "advanced"
					help:  "A dedicated disk keeps your files off the system disk."
					options: [
						{id: "kit-storage", name: "Kit storage", note: "Shared storage of this StackKit"},
						{id: "dedicated-disk", name: "Dedicated disk", note: "An extra disk on the Node, just for files"},
					]
					default:     "kit-storage"
					realization: "recorded"
				},
			]
			capabilities: [
				{
					id:       "storage"
					name:     "File storage"
					help:     "Store and share files with Cloudreve or choose Nextcloud to use Euro-Office."
					required: true
					default: {id: "cloudreve", name: "Cloudreve", realization: "install", workloadRef: "files", alternativeRef: "cloudreve"}
					alternative: {id: "nextcloud", name: "Nextcloud", note: "Select Nextcloud for editing in the browser. OpenCloud is available through --use-case-alternative files=opencloud", realization: "install", workloadRef: "files", alternativeRef: "nextcloud"}
				},
				{
					id:   "office"
					name: "Browser office editing"
					help: "Connect Euro-Office to Nextcloud on the same node and verify the editor connection."
					requires: ["storage"]
					default: {id: "euro-office", name: "Euro-Office", note: "Requires files.storage=nextcloud on the same node. The editor uses a private network and signed requests.", realization: "install", workloadRef: "files-office", alternativeRef: "euro-office"}
				},
				{
					id: "archive"
					name: "Document archive"
					help: "Add an independent archive for scanned documents. We recommend Paperless-ngx for OCR and search. Choose Papra to run one container with SQLite."
					default: {id: "paperless-ngx", name: "Paperless-ngx", realization: "install", workloadRef: "documents", alternativeRef: "paperless-ngx"}
					alternative: {id: "papra", name: "Papra", note: "Local document storage and full-text search on a private route.", realization: "install", workloadRef: "documents", alternativeRef: "papra"}
				},
			]
		}
		ai: {
			slug:        "ai"
			displayName: "Private AI"
			description: "Private AI at home: run language models on your own hardware and use them through chat and other AI tools."
			owner:       "stackkits"
			mainUseCase: id: "ai"
			docs: "/guides/stackkits/use-cases/personal-ai"
			components: {
				ollama: {id: "ollama", name: "Ollama", role: "primary", kind: "application"}
				"open-webui": {id: "open-webui", name: "Open WebUI", role: "supporting", kind: "application"}
				anythingllm: {id: "anythingllm", name: "AnythingLLM", role: "alternative", kind: "application"}
				searxng: {id: "searxng", name: "SearXNG", role: "supporting", kind: "application"}
				tika: {id: "tika", name: "Apache Tika", role: "supporting", kind: "application"}
				docling: {id: "docling", name: "Docling", role: "supporting", kind: "application"}
				comfyui: {id: "comfyui", name: "ComfyUI", role: "supporting", kind: "application"}
				hermes: {id: "hermes", name: "Hermes Agent", role: "supporting", kind: "application"}
				paperclip: {id: "paperclip", name: "Paperclip", role: "supporting", kind: "application"}
				litellm: {id: "litellm", name: "LiteLLM", role: "supporting", kind: "application"}
				speechkit: {id: "speechkit", name: "kombify SpeechKit", role: "supporting", kind: "application"}
				qdrant: {id: "qdrant", name: "Qdrant", role: "supporting", kind: "application"}
			}
			settings: [
				{
					id:    "accelerator"
					name:  "Accelerator"
					kind:  "choice"
					group: "hardware"
					depth: "summary"
					help:  "Local models run far faster on a GPU."
					options: [
						{id: "cpu", name: "CPU only", note: "Works everywhere; small models only"},
						{id: "nvidia", name: "NVIDIA GPU", note: "Needs the NVIDIA driver 550 or newer; StackKits sets up the NVIDIA Container Toolkit"},
						{id: "amd", name: "AMD GPU", note: "ROCm-capable card with the amdgpu driver; amd64 only"},
					]
					default:              "cpu"
					realization:          "install"
					acceleratorProfileOf: "stackkits-private-ai-runtime"
				},
				{
					id:    "model-size"
					name:  "Model size"
					kind:  "choice"
					group: "features"
					depth: "advanced"
					help:  "Larger models answer better and need more memory."
					options: [
						// minMemoryGb is the whole server, not the model alone:
						// the model plus the system and the other modules.
						{id: "small", name: "Small", note: "Around 4 GB of memory, e.g. Qwen 3.5 4B", minMemoryGb: 8},
						{id: "medium", name: "Medium", note: "Around 8 GB of memory, e.g. Qwen 3.5 9B", minMemoryGb: 16},
						{id: "large", name: "Large", note: "16 GB of memory or more, e.g. Qwen 3.5 27B", minMemoryGb: 32, needsAccelerator: true},
					]
					default: "small"
					// The ai workload setting of the same id: the size of every
					// selected model pack (reviewed tags in the Private AI renderer).
					realization: "install"
				},
				{
					// Owner request 2026-10-10: offer "only my own interface" on top
					// of a provider the operator already pays for. Recorded until an
					// external-inference composition (chat without Ollama) lands.
					id:    "inference-location"
					name:  "Where the models run"
					kind:  "choice"
					group: "profile"
					depth: "summary"
					help:  "Run models on your own hardware, or use only your own interface with a provider you already pay for."
					options: [
						{id: "local", name: "On my own hardware", note: "Models run on this Node; private, no per-message cost", realization: "install"},
						{id: "external", name: "Only my own interface", widens: "external-data", note: "Your own chat on top of OpenAI, Anthropic or another provider; no models on your hardware"},
					]
					default:     "local"
					realization: "recorded"
				},
				{
					// Owner request 2026-10-10: choose which models are pulled during
					// setup. Each pack toggle is the ai workload setting of the same id
					// (private-ai chat alternative): Apply pulls the selected packs into
					// Ollama and verifies them; a failed pull fails the Apply.
					id:          "model-pack-general"
					name:        "General chat model"
					kind:        "toggle"
					group:       "features"
					depth:       "advanced"
					help:        "Download an everyday chat model during setup so the first chat works offline."
					default:     true
					realization: "install"
				},
				{
					id:          "model-pack-coding"
					name:        "Coding model"
					kind:        "toggle"
					group:       "features"
					depth:       "advanced"
					help:        "Download a coding model for your editor and for coding agents."
					default:     false
					realization: "install"
				},
				{
					// Owner decision 2026-10-14: ComfyUI must not depend on a GPU.
					// Without one it can generate through external providers (the
					// ComfyUI API nodes, signed in inside ComfyUI with the owner's own
					// Comfy.org account). The ai-image-video workload setting of the
					// same id; StackKits stores no credential.
					id:          "comfyui-api-nodes"
					name:        "External image and video providers"
					kind:        "toggle"
					group:       "features"
					depth:       "advanced"
					help:        "Let ComfyUI generate through external providers, so it works without a GPU. Off by default: nothing leaves the Node. When on, you sign in to your own Comfy.org account inside ComfyUI, prompts and images are sent to those providers, and their use may cost money on your provider account."
					widens:      "external-data"
					default:     false
					realization: "install"
				},
				{
					id:          "model-pack-vision"
					name:        "Vision model"
					kind:        "toggle"
					group:       "features"
					depth:       "advanced"
					help:        "Download a model that understands images you drop into the chat."
					default:     false
					realization: "install"
				},
			]
			// docs/use-case-expansion/ai-agents.md "Plan (owner request
			// 2026-09-27)". Inference and chat keep the existing private-ai
			// composition by default; chat=anythingllm selects the second
			// alternative of the same ai workload (Ollama plus AnythingLLM),
			// which is why the Ollama option lists both alternatives. Web
			// search and document parsing install as separate add-on
			// workloads wired into the chat module; authoring refuses an
			// add-on the selected chat module cannot use. Every other module
			// is recorded until its workload lands. Speech is wired (workload
			// ai-speech, alternative speechkit, chat wiring) but stays recorded:
			// no SpeechKit release contains the OpenAI-compatible audio routes
			// of SpeechKit #638 yet and ghcr.io/kombifyio/speechkit-server is
			// not publicly pullable. The flip is documented in
			// docs/use-case-expansion/ai-agents.md.
			// D-2026-12-16-02: Private AI keeps Inference, Chat/RAG/Vectors,
			// Creative Studio, Personal Assistant (Hermes) and Agent Control
			// Plane (Paperclip). Coding agent harnesses (T3 Code / Workbench
			// host, OpenCode, OpenHands) moved to the `dev` use case.
			bundles: [
				{
					id:   "local-ai"
					name: "My local AI"
					help: "Own and run your AI models on your hardware, offline, with no subscription and no outside provider."
					examples: ["Load models from a reviewed list and compare them", "Keep one model for coding and one that understands images", "Use your own AI from your phone, editor or Home Assistant with a token"]
					capabilities: ["inference", "observability"]
					defaults: ["inference"]
					required: true
				},
				{
					id:   "private-chat"
					name: "My private Chat"
					help: "Write, ask and think with an AI without your data leaving the house."
					examples: ["Draft an email, translate or summarise", "Ask questions with web search", "Ask questions about your own PDFs, with one account per family member"]
					capabilities: ["chat", "web-search", "document-parsing", "vectors"]
					defaults: ["chat"]
					enabledByDefault: true
				},
				{
					id:   "creative-studio"
					name: "Creative studio"
					help: "Create images and improve old photos, on the CPU, a GPU or an optional external provider."
					examples: ["Design an invitation card or an avatar", "Upscale an old photo", "Create an image from the chat or a short clip from an image"]
					capabilities: ["image-video"]
					defaults: ["image-video"]
				},
				{
					id:   "personal-assistant"
					name: "My personal assistant"
					help: "Takes small tasks off your hands and remembers things; it drafts first and every further permission is yours to grant."
					examples: ["Summarise appointments and weather each morning", "Remind you and prepare research", "Draft replies and reach you through a messenger"]
					capabilities: ["assistant", "web-search"]
					defaults: ["assistant"]
					advanced: true
				},
				{
					id:   "agent-teams"
					name: "Agent control plane"
					help: "Organise your personal agents, budgets, approvals and tasks in a gVisor-isolated control plane."
					examples: ["Assign bounded tasks and budgets to Hermes", "Review and approve agent actions in one place"]
					capabilities: ["agent-control-plane"]
					defaults: ["agent-control-plane"]
					advanced:        true
					requiresSandbox: true
				},
			]
			capabilities: [
				{
					id:       "inference"
					name:     "Inference"
					help:     "Runs the models you download. Every other AI module uses it."
					required: true
					default: {id: "ollama", name: "Ollama", realization: "install", workloadRef: "ai", alternativeRef: "private-ai", alternativeRefs: ["private-ai", "anythingllm"]}
					alternative: {id: "llama-cpp", name: "llama.cpp server", note: "For small or non-NVIDIA nodes", realization: "recorded"}
				},
				{
					id:               "chat"
					name:             "Chat and knowledge"
					help:             "Chat with your local models and your own documents."
					enabledByDefault: true
					requires: ["inference"]
					default: {id: "open-webui", name: "Open WebUI", realization: "install", workloadRef: "ai", alternativeRef: "private-ai"}
					alternative: {id: "anythingllm", name: "AnythingLLM", note: "Workspaces with built-in chat over your documents (RAG), agents and a multi-user mode. It reads documents itself, so Tika and Docling are not available with it", realization: "install", workloadRef: "ai", alternativeRef: "anythingllm"}
				},
				{
					id:   "speech"
					name: "Speech"
					help: "Speak to your assistant and hear answers; recognition runs on your device where it can."
					requires: ["inference"]
					default: {id: "speechkit", name: "kombify SpeechKit", note: "Local speech providers only", realization: "recorded", pending: "waiting for a SpeechKit release with OpenAI audio endpoints and a public image"}
				},
				{
					id:   "web-search"
					name: "Web search"
					help: "Private web search for chat and the assistant: it asks several search engines on your behalf."
					requires: ["inference"]
					default: {id: "searxng", name: "SearXNG", realization: "install", workloadRef: "ai-search", alternativeRef: "searxng"}
				},
				{
					id:   "document-parsing"
					name: "Document parsing"
					help: "Reads PDFs and office files so chat can answer from them."
					requires: ["inference", "chat"]
					default: {id: "tika", name: "Apache Tika", note: "Text-based documents only; cannot read scans (no OCR)", realization: "install", workloadRef: "ai-documents", alternativeRef: "tika"}
					alternative: {id: "docling", name: "Docling", note: "For scanned and complex layouts; needs more memory", realization: "install", workloadRef: "ai-documents", alternativeRef: "docling"}
				},
				{
					id:   "image-video"
					name: "Image and video"
					help: "Create and edit images and short videos from reviewed workflow templates."
					requires: ["inference"]
					default: {id: "comfyui", name: "ComfyUI", note: "No GPU needed: runs on the CPU (slow; upscaling, and text-to-image with 32 GB RAM), on an NVIDIA GPU with 8 GB for fast images (video needs 16 GB of VRAM), or through optional external providers with the comfyui-api-nodes setting", realization: "install", workloadRef: "ai-image-video", alternativeRef: "comfyui"}
					alternative: {id: "invokeai", name: "InvokeAI", realization: "recorded"}
				},
				{
					id:   "assistant"
					name: "Personal assistant"
					help: "An assistant with memory that drafts and inspects first; every further permission is a separate grant."
					requires: ["inference"]
					default: {id: "hermes", name: "Hermes Agent", note: "Experimental; one owner, inspect and draft by default", realization: "install", workloadRef: "ai-assistant", alternativeRef: "hermes"}
					// OpenBot needs a CopilotKit Intelligence server and API key and has
					// no degraded mode; self-hosting Intelligence is a paid CopilotKit
					// plan, so it stays recorded.
					alternative: {id: "openbot", name: "OpenBot", note: "Supervised AI coworker with its own workspace; needs a paid CopilotKit Intelligence plan to self-host", realization: "recorded"}
				},
				{
					id:   "agent-control-plane"
					name: "Agent control plane"
					help: "Organizes agents, their budgets and approvals."
					// Paperclip installs as the add-on workload ai-control-plane
					// with its own PostgreSQL in a gVisor-isolated container (the
					// host needs the runsc runtime). It drives the installed Hermes
					// through its hermes_gateway adapter; Paperclip ships no
					// OpenHands adapter, so the harness is not a dependency.
					// Langflow stays recorded: its custom Python components run
					// in-process before any sandbox and it needs its own module.
					requires: ["inference"]
					default: {id: "paperclip", name: "Paperclip", note: "Runs in a gVisor sandbox; the host needs the runsc runtime", realization: "install", workloadRef: "ai-control-plane", alternativeRef: "paperclip"}
					alternative: {id: "langflow", name: "Langflow", note: "Visual agent and flow builder; runs flow code in-process", realization: "recorded"}
				},
				{
					id:   "observability"
					name: "Model router and API access"
					help: "One address your apps and devices can use like the OpenAI API, protected by a token."
					requires: ["inference"]
					// LiteLLM installs as the add-on workload ai-gateway in front
					// of the node's Ollama; apps and devices authenticate with
					// its master key. Langfuse stays recorded: tracing needs its
					// own PostgreSQL and ClickHouse stack.
					default: {id: "litellm", name: "LiteLLM", note: "Apps and devices use the master key from owner custody", realization: "install", workloadRef: "ai-gateway", alternativeRef: "litellm"}
					alternative: {id: "langfuse", name: "Langfuse", note: "Traces and budgets", realization: "recorded", pending: "needs its own PostgreSQL and ClickHouse stack"}
				},
				{
					id:   "vectors"
					name: "Vector store"
					help: "Stores the searchable index of your documents (the embeddings, or vectors) in Qdrant instead of the chat tool's built-in store (Chroma in Open WebUI, LanceDB in AnythingLLM). Off by default."
					requires: ["inference", "chat"]
					// Qdrant installs as the add-on workload ai-vectors on the
					// private AI network. The chat module is wired to it and embeds
					// with bge-m3 on the node's Ollama (the owner pulls the model).
					// Vectors already in the built-in store are not moved: documents
					// are indexed again after the switch. The fully local profile
					// keeps its embedded sqlite-vec store inside the product that
					// owns the knowledge base, so nothing is installed for it here.
					default: {id: "qdrant", name: "Qdrant", note: "Open source from Berlin with its own MCP server; the API key comes from owner custody", realization: "install", workloadRef: "ai-vectors", alternativeRef: "qdrant"}
				},
			]
		}
		dev: {
			slug:        "dev"
			displayName: "Developer Platform"
			description: "Agent-first software engineering: private Git hosting, CI/CD workflows, coding agent orchestrators and sandboxed harnesses, and KVM-gated test emulators."
			owner:       "stackkits"
			mainUseCase: id: "dev"
			docs: "/guides/stackkits/use-cases/development"
			components: {
				gitea:            {id: "gitea", name: "Gitea", role: "primary", kind: "application"}
				forgejo:          {id: "forgejo", name: "Forgejo", role: "alternative", kind: "application"}
				"workbench-host": {id: "workbench-host", name: "Workbench host (T3 Code)", role: "supporting", kind: "application"}
				opencode:         {id: "opencode", name: "OpenCode Server", role: "supporting", kind: "application"}
				openhands:        {id: "openhands", name: "OpenHands", role: "supporting", kind: "application"}
				woodpecker:       {id: "woodpecker", name: "Woodpecker CI", role: "supporting", kind: "application"}
				"forgejo-runner": {id: "forgejo-runner", name: "Forgejo Actions Runner", role: "supporting", kind: "application"}
				redroid:          {id: "redroid", name: "Redroid (Android)", role: "supporting", kind: "application"}
				"dockur-windows": {id: "dockur-windows", name: "Windows Test VM (dockur/windows)", role: "supporting", kind: "application"}
				browserless:      {id: "browserless", name: "Browserless / Playwright", role: "supporting", kind: "application"}
			}
			settings: [
				{id: "workbench-host", name: "Workbench host (T3 Code)", kind: "toggle", group: "features", depth: "summary", help: "Run coding agent orchestration through Connect with the Desktop switched off.", default: false, realization: "install", workloadRef: "dev-workbench"},
			]
			// D-2026-12-16-02: Dev is realigned away from traditional IDEs and
			// Guacamole remote desktops toward Git, CI/CD, agent CLIs and
			// orchestrators (T3 Code/Workbench host, OpenCode, OpenHands) and
			// KVM-gated Windows, Android and browser test environments.
			bundles: [
				{
					id:   "source-control"
					name: "Private Git"
					help: "Host private Git repositories on your own node with Gitea or Forgejo."
					examples: ["Keep private repositories and LFS data under local custody", "Optionally deploy Git repos through Marketplace (Coolify)"]
					capabilities: ["git"]
					defaults: ["git"]
					required: true
				},
				{
					id:   "agentic-dev"
					name: "Agent CLIs & Orchestrators"
					help: "Run coding agent orchestrators and sandboxed harnesses beside your repositories."
					examples: ["Drive multi-agent coding sessions through T3 Code / Workbench host or sandboxed OpenCode Server", "Run autonomous coding tasks inside a gVisor-isolated OpenHands sandbox"]
					capabilities: ["agent-orchestrator", "agent-harness"]
					defaults: ["agent-orchestrator"]
					requiresSandbox: true
				},
				{
					id:   "ci-and-testing"
					name: "CI/CD & Test Emulators"
					help: "Self-hosted build pipelines and ephemeral Windows, Android and browser test targets."
					examples: ["Run host-Docker-socket-free CI workflows with Woodpecker CI or Forgejo Actions Runner", "Verify mobile, desktop and web apps on Linux KVM-hosted test emulators and Browserless"]
					capabilities: ["ci-workflows", "test-devices", "browser-testing"]
					defaults: ["ci-workflows"]
					advanced: true
				},
			]
			capabilities: [
				{
					id:       "git"
					name:     "Source control"
					help:     "Self-hosted private Git forge with HTTPS custody."
					required: true
					default: {id: "gitea", name: "Gitea", realization: "install", workloadRef: "dev", alternativeRef: "gitea"}
					alternative: {id: "forgejo", name: "Forgejo", note: "Community-governed Git forge alternative", realization: "install", workloadRef: "dev", alternativeRef: "forgejo"}
				},
				{
					id:   "agent-orchestrator"
					name: "Agent orchestrator"
					help: "Headless coding agent CLI and session orchestrator (T3 Code / Workbench host by default, OpenCode selectable; D-2026-11-13-10, D-2026-12-16-02)."
					default: {id: "workbench-host", name: "T3 Code / Workbench host", note: "Pinned headless Workbench Cloud Linux host (`kombify serve`)", realization: "install", workloadRef: "dev-workbench", alternativeRef: "workbench-host"}
					alternative: {id: "opencode", name: "OpenCode Server", note: "Model-agnostic open-source coding agent server (`opencode serve`) running under gVisor (`runsc`)", realization: "install", workloadRef: "dev-workbench", alternativeRef: "opencode"}
				},
				{
					id:   "agent-harness"
					name: "Sandboxed coding harness"
					help: "Autonomous coding agent running inside an isolated workspace with no host Docker socket."
					default: {id: "openhands", name: "OpenHands", note: "Runs in a gVisor sandbox; the host needs the runsc runtime", realization: "install", workloadRef: "ai-harness", alternativeRef: "openhands"}
					alternative: {id: "goose", name: "Goose", note: "CLI and companion server; no self-hostable multi-user web surface yet", realization: "recorded", pending: "waiting for self-hostable container release"}
				},
				{
					id:   "ci-workflows"
					name: "Self-hosted CI/CD"
					help: "Host-Docker-socket-free build and test pipelines isolated under gVisor (`runsc`)."
					default: {id: "woodpecker", name: "Woodpecker CI", note: "Woodpecker CI v3 control plane paired with a gVisor-isolated local-backend agent (no host Docker socket)", realization: "install", workloadRef: "dev-ci", alternativeRef: "woodpecker"}
					alternative: {id: "forgejo-runner", name: "Forgejo Actions Runner", note: "GitHub Actions-compatible runner executing in gVisor host mode (`docker_host: \"-\"`, no host Docker socket)", realization: "install", workloadRef: "dev-ci", alternativeRef: "forgejo-runner"}
				},
				{
					id:   "test-devices"
					name: "Windows & Android test emulators"
					help: "Ephemeral KVM-accelerated OS and device emulators with non-backed-up disks on Linux hosts with verified /dev/kvm."
					default: {id: "redroid", name: "Redroid (Android)", note: "Ephemeral Android 16 container over private ADB; fails closed without Linux /dev/kvm and binder/ashmem", realization: "install", workloadRef: "dev-test-devices", alternativeRef: "redroid"}
					alternative: {id: "dockur-windows", name: "Windows Test VM (dockur/windows)", note: "Ephemeral KVM Windows VM with built-in Web-VNC behind forward-auth; fails closed without Linux /dev/kvm", realization: "install", workloadRef: "dev-test-devices", alternativeRef: "dockur-windows"}
				},
				{
					id:   "browser-testing"
					name: "Headless browser test grid"
					help: "Isolated Chromium/Playwright browser pool for CI and agent verification (standard container, no /dev/kvm required)."
					default: {id: "browserless", name: "Browserless / Playwright", note: "Stateless headless Chromium grid reachable over private HTTPS/WebSocket with custody token auth", realization: "install", workloadRef: "dev-browser-testing", alternativeRef: "browserless"}
				},
			]
		}
		mail: {
			slug:        "mail"
			displayName: "Private Mail"
			description: "We recommend Roundcube for a private webmail client with device setup for your existing mailbox. Choose SnappyMail for a lighter, mobile-friendly interface with built-in PGP, or kombify Paperwork with kombify Cloud. To host mail too, add Stalwart on a dedicated Cloud node (D-2026-12-16-02)."
			owner:       "stackkits"
			mainUseCase: id: "mail"
			docs: "/guides/stackkits/use-cases/mail"
			components: {
				roundcube: {id: "roundcube", name: "Roundcube Webmail", role: "primary", kind: "application"}
				snappymail: {id: "snappymail", name: "SnappyMail", role: "alternative", kind: "application"}
				// D-2026-11-13-20: Until its self-hostable edition's image is
				// published, Paperwork binds the hosted instance; nothing is deployed on the Node.
				paperwork: {id: "paperwork", name: "kombify Paperwork", role: "alternative", kind: "connector"}
				stalwart: {id: "stalwart", name: "Stalwart Mail Server", role: "supporting", kind: "application"}
			}
			capabilities: [{
				id:       "node-role"
				name:     "Mail on this node"
				help:     "Choose Roundcube for an existing mailbox, or SnappyMail through --use-case-alternative mail=snappymail. To host mail too, create a separate Cloud Kit on a dedicated node with a fixed public IPv4 and select Stalwart there. Publish the DNS records after setup."
				required: true
				default: {id: "roundcube", name: "Roundcube Webmail", realization: "install", workloadRef: "mail", alternativeRef: "roundcube"}
				alternative: {id: "stalwart", name: "Stalwart Mail Server", note: "Dedicated Cloud node only. Keep the webmail client on another node.", realization: "install", workloadRef: "mail-server", alternativeRef: "stalwart"}
			}]
			settings: [
				{
					id:          "mail-domain"
					name:        "Mail domain"
					kind:        "text"
					group:       "access"
					depth:       "summary"
					help:        "The domain your addresses end in, e.g. example.com. You need to own it."
					default:     ""
					placeholder: "example.com"
					realization: "recorded"
				},
			]
		}
		game: {
			slug:        "game"
			displayName: "Game Server"
			description: "Self-hosted game servers for friends and family through Calagopus (or Pterodactyl), with curated Minecraft Java, Paper and Bedrock, Terraria and Valheim profiles."
			owner:       "stackkits"
			mainUseCase: id: "game"
			docs: "/guides/stackkits/use-cases/game"
			components: {
				calagopus: {id: "calagopus", name: "Calagopus Panel", role: "primary", kind: "application"}
				pterodactyl: {id: "pterodactyl", name: "Pterodactyl", role: "alternative", kind: "application"}
			}
			settings: [
				{
					id:    "edition"
					name:  "Minecraft edition"
					kind:  "choice"
					group: "profile"
					depth: "summary"
					help:  "Java and Bedrock players cannot join each other's worlds; choose the edition your players use."
					options: [
						{id: "java", name: "Minecraft Java", note: "PC and Mac players"},
						{id: "bedrock", name: "Minecraft Bedrock", note: "Console, phone, tablet and Windows players"},
					]
					default:     "java"
					realization: "recorded"
				},
			]
		}
		// D-2026-12-16-02: Layer-2 user-selectable platform service (see also
		// foundation/platform_catalog.cue `dns-filter`).
		network: {
			slug:        "network"
			displayName: "DNS Filtering (Platform)"
			description: PlatformCatalog.entries["dns-filter"].description
			owner:       "stackkits"
			layer:       "platform"
			mainUseCase: id: "platform"
			docs:        "/guides/stackkits/use-cases/network"
			components: "adguard-home": {id: "adguard-home", name: "AdGuard Home", role: "primary", kind: "application"}
			components: pihole: {id: "pihole", name: "Pi-hole", role: "alternative", kind: "application"}
		}
		// D-2026-12-16-02: Layer-2 user-selectable platform service (see also
		// foundation/platform_catalog.cue `it-wiki`).
		wiki: {
			slug:        "wiki"
			displayName: "Personal IT Wiki (Platform)"
			description: PlatformCatalog.entries["it-wiki"].description
			owner:       "stackkits"
			layer:       "platform"
			mainUseCase: id: "platform"
			docs:        "/guides/stackkits/use-cases/wiki"
			components: wiki: {id: "wiki", name: "kombify Wiki", role: "primary", kind: "application"}
			components: dokuwiki: {id: "dokuwiki", name: "DokuWiki", role: "alternative", kind: "application"}
		}

	}
}
