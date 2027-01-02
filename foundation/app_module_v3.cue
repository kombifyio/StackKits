// Package foundation — #AppModuleV3, the typed application module contract of
// the StackKits target architecture (ADR-0054, ADR-0055).
//
// #AppModuleV3 coexists with #ModuleContract. A module that migrates declares
// both: its legacy `Contract` keeps describing the pre-migration delivery
// until Phase 2 deletes the legacy bundle renderers, and its `AppModuleV3`
// value is the complete container declaration internal/engine renders into
// the workload Compose model (internal/engine/workload_compose_model.go). The
// schema types every container and security field the 41 legacy workload
// bundles and the standalone Compose owner can emit, plus the eight governed
// trait families, so a migrated module never needs a module-specific Go
// renderer.
//
// Rendering rules the schema relies on (internal/engine/app_module_v3.go):
//   - A daemon gets restart "unless-stopped", bounded json-file logging and
//     the role's OOM score bias unless the component overrides them.
//   - A dependency on a one-shot or init-once component waits for
//     service_completed_successfully; every other dependency waits for
//     service_started unless dependsOnConditions overrides it.
//   - Route, host-fact and owner-enabled traits are resolved at render time
//     from the plan; nothing in this declaration carries secret material.
package foundation

import "list"

// #AppModuleV3Duration is a Compose duration ("10s", "1m30s").
#AppModuleV3Duration: =~"^([0-9]+(ns|us|ms|s|m|h))+$"

// #AppModuleV3ByteSize is a Compose byte size ("512m", "3g").
#AppModuleV3ByteSize: =~"^[0-9]+(b|k|kb|m|mb|g|gb)?$"

// #AppModuleV3AbsolutePath is an absolute container or host path.
#AppModuleV3AbsolutePath: =~"^/[^\\x00]*$"

// #AppModuleV3Image pins one OCI image by tag and digest.
#AppModuleV3Image: {
	ref:    =~"^[a-z0-9][a-z0-9._/-]*(:[A-Za-z0-9._-]+)?$"
	digest: =~"^sha256:[a-f0-9]{64}$"
}

// #AppModuleV3Delivery is the delivery contract. "opentofu-stage1" wraps the
// rendered Compose payload in the ADR-0045 Stage 1 OpenTofu root
// (internal/engine/compose_payload_opentofu.go); "compose" hands the same
// payload to the standalone Compose owner directly.
#AppModuleV3Delivery: {
	contract:  "opentofu-stage1" | "compose"
	managedBy: contract
	// resourcePrefix names the Stage 1 OpenTofu resources.
	resourcePrefix: =~"^[a-z][a-z0-9_]{0,62}$"
	// noWait drops `--wait`; #AppModuleV3 derives it from any component
	// whose health failure is "degraded", as the native executor does.
	noWait: bool
	// adoptNoRecreate renders the adoption apply of an existing Compose
	// install with `up --no-recreate`.
	adoptNoRecreate: bool | *false
}

// #AppModuleV3AdapterRef names an entry of the engine's closed adapter
// registry: a module-owned setup action, a backup hook or a probe.
#AppModuleV3SetupRef:           =~"^setup/[a-z0-9][a-z0-9-]*$"
#AppModuleV3PersonalizationRef: =~"^personalize/[a-z0-9][a-z0-9-]*$"
#AppModuleV3HookRef:            =~"^hook/[a-z0-9][a-z0-9-]*$"
#AppModuleV3ProbeRef:           =~"^probe/[a-z0-9][a-z0-9-]*$"

// #AppModuleV3ConfigRendererRef names a pure, non-I/O config renderer of the
// engine's closed ConfigRenderer registry.
#AppModuleV3ConfigRendererRef: =~"^config/[a-z0-9][a-z0-9-]*$"

// #AppModuleV3BootstrapLevel is the cumulative setup depth (ADR-0055 / D-2026-12-02-07).
#AppModuleV3BootstrapLevel: "clean" | "identity" | "tailored"

// #AppModuleV3WorkloadRequirement declares a dependency on another workload
// and the minimum functional setup depth that dependency must reach.
#AppModuleV3WorkloadRequirement: {
	workloadRef:         #AppModuleV3Slug
	alternativeRef?:     #AppModuleV3Slug
	minFunctionalLevel?: #AppModuleV3BootstrapLevel
}

// #AppModuleV3Capabilities declares required/provided capabilities, explicit
// conflicts, and workload prerequisites once at the module boundary.
#AppModuleV3Capabilities: {
	required: [...#AppModuleV3Slug] | *[]
	provided: [...#AppModuleV3Slug] | *[]
	conflicts: [...#AppModuleV3Slug] | *[]
	requiresWorkloads: [...#AppModuleV3WorkloadRequirement] | *[]
}

// #AppModuleV3Effects is the module's derived host, network, exposure and
// data-handling footprint, computed directly from its components, route and
// backup declaration so catalog facts and renderers can never drift.
#AppModuleV3Effects: {
	egress:                 bool
	hostNetwork:            bool
	lanListeners:           bool
	publishedPorts:         bool
	devicePassthrough:      bool
	accelerator:            bool
	sandboxRuntime:         bool
	hostKernelCapabilities: bool
	peerNetworks:           [...string]
	persistentBackup:       bool
	maxExposure:            "none" | "local" | "remote-private" | "public"
	dataClasses:            [...("personal" | "secret" | "system")]
}

// #AppModuleV3HealthPin pins the entry HTTP probe for runtime observation.
#AppModuleV3HealthPin: {
	port:     int & >0 & <65536
	path:     =~"^/"
	blocking: bool | *false
}

// #AppModuleV3CatalogMeta carries optional delivery and catalog presentation
// metadata so standard modules need no per-app Go deployment graph.
#AppModuleV3CatalogMeta: {
	// Keep the declaration for an earlier installation after catalog removal.
	// An unknown module reference without this marker is an error.
	retired?:                  true
	displayName?:              string & !=""
	description?:              string & !=""
	bundleKind?:               string & !=""
	unitRef?:                  #AppModuleV3Slug
	artifactRef?:              #AppModuleV3Slug
	templateRef?:              string & !=""
	templateVersion?:          string & !=""
	_templatePair:             ((templateRef != _|_) == (templateVersion != _|_)) & true
	expectedStatuses?:         [...(int & >=100 & <=599)] & list.MinItems(1) & list.UniqueItems()
	admitsEarlierContract?:    bool
	healthPin?:                #AppModuleV3HealthPin
	maxBundleBytes?:           int & >0
	routeProtocols?:           [...("http" | "https")]
	originSelector?:           "control-authority-site" | "single-site"
	dataBinding?:              "workload" | "none"
	dataClasses?:              [...("personal" | "secret" | "system")]
	routeRequired?:            bool
	routePrivateOnly?:         bool
	routeNativeOnly?:          bool
	routeAuthRequired?:        bool
	routeRequiredOnOIDC?:      bool
	originOptional?:           bool
	originUnsetAdmitted?:      bool
	// A plan with a renderer-owned bootstrap never supplies the entry command.
	renderEntrypoint?: true
	// The workload bundle schema describes the stable wire format. Its
	// component graph and image pins are checked separately at both ends.
	schemaFormat?:             "workload-bundle/v2" | "workload-bundle/v3"
	schemaBoundary?:           string
	_exactSchema: (schemaFormat == _|_ || (schemaBoundary != _|_ && schemaBoundary != "" && (admitsEarlierContract == _|_ || admitsEarlierContract == false))) & true
	if schemaFormat != _|_ if schemaFormat == "workload-bundle/v3" {
		computeProfiles:    #ModuleComputeProfilesV2
		// Exact applied profiles for this recipe. Never a source of new allocations.
		retainedProfileHashes?: [#AppModuleV3Slug]: [...#ContentHash] & list.UniqueItems()
		forbidAccelerator:  true
		allowAnyResources?: false
		renderEntrypoint?:  _|_
	}
	supportedSiteKinds?:       [...("home" | "cloud")]
	allowAnyResources?:        bool
	forbidAccelerator?:        bool
	unorderedDependsOn?:       bool
	secretRefPins?:            [#AppModuleV3Slug]: string
	omitDescriptorComponents?: bool
}

// #AppModuleV3Lifecycle is the three-tier lifecycle. requiredSafetyInit names
// the one-shot components every apply must complete before the entry starts
// (schema or database creation); optionalAppsetupRef is the owner-triggered
// application setup that never blocks an apply. Tier-2b optionalPersonalizationRef
// is non-blocking and idempotent and runs only under tailored; for an application
// tailored through its own API it is personalize/application-settings and
// tailoring says what is set.
#AppModuleV3Lifecycle: {
	minFunctionalLevel:          #AppModuleV3BootstrapLevel | *"clean"
	requiredSafetyInit:          [...#AppModuleV3Slug] | *[]
	optionalAppsetupRef?:        #AppModuleV3SetupRef
	optionalPersonalizationRef?: #AppModuleV3PersonalizationRef
	setupMode?:                  "manual" | "automatic" | "on-demand"
	setupActionRefs?:            [...#AppModuleV3Slug]
	tailoring?:                  #AppModuleV3Tailoring
	if tailoring != _|_ {
		optionalPersonalizationRef: "personalize/application-settings"
		setupActionRefs: [_]
	}
}

// #AppModuleV3ApiPath is a path of the application's own API.
#AppModuleV3ApiPath: =~"^/[A-Za-z0-9/_.-]*$" & !~"\\.\\.|//"

// #AppModuleV3ApiField names a field of a JSON object; a dot descends into a
// nested object.
#AppModuleV3ApiField: =~"^[A-Za-z0-9_-]+(\\.[A-Za-z0-9_-]+)*$"

// #AppModuleV3HouseholdFact is something the applied plan already says about
// the household: the name of the homelab, and the language, country and time
// zone of system.locale and system.timezone. language is "de", locale "de-DE".
// identity is the look of the Stack Identity: its colour, logo and background.
#AppModuleV3HouseholdFact: "home-name" | "language" | "locale" | "country" | "time-zone" | "identity"

// #AppModuleV3Tailoring sets an application up for the household it runs in,
// after its owner setup and only at the tailored level. It uses the
// application's documented API and the owner account the module's setup action
// keeps on the node. internal/appsetup/tailoring.go executes every declaration
// with the same rules (ADR-0055 §4): a value is written only while it is the
// application's own default or the value StackKits set last, a value a person
// changed is theirs for good, and the receipt names settings, never values.
#AppModuleV3Tailoring: {
	// installation stays the same for one installation; a new one starts a new
	// record. It is readable without signing in unless signedIn says otherwise.
	installation: {path: #AppModuleV3ApiPath, field: #AppModuleV3ApiField, signedIn?: true}
	// answer is set for an application that wraps every answer and reports an
	// error in codeField (0 is success) instead of the HTTP status.
	answer?: {codeField: #AppModuleV3ApiField, dataField: #AppModuleV3ApiField}
	// signIn exchanges the owner account for a session. A value may hold
	// {username}, {email} or {password}, a session header {token}.
	signIn: {
		path: #AppModuleV3ApiPath
		headers?: [string]: string
		body: [string]:     string
		tokenField: #AppModuleV3ApiField
		sessionHeaders: [string]: string
		// signOutPath ends the session. An application that wants its refresh
		// token for that names it here as {refreshToken}.
		signOutPath?:       #AppModuleV3ApiPath
		signOutMethod?:     "DELETE"
		refreshTokenField?: #AppModuleV3ApiField
		signOutBody?: [string]:    string
		signOutHeaders?: [string]: string
	}
	documents?: [...#AppModuleV3TailoringDocument] & list.MinItems(1)
	folders?: [...#AppModuleV3TailoringFolders] & list.MinItems(1)
	pictures?: [...#AppModuleV3TailoringPicture] & list.MinItems(1)
	// starter names the adapter that puts example content into a library that
	// is still empty, once: photos and the household's pictures, or its logo,
	// wallpapers and letter template. What a person deletes does not come back.
	starter?: "immich-photos" | "cloudreve-files"
}

// #AppModuleV3TailoringPicture is one picture of the Stack Identity the
// application keeps as a file. GET path answers the picture it shows now, POST
// path replaces it; enabled is the setting that shows it, off by default.
#AppModuleV3TailoringPicture: {
	id:       #AppModuleV3Slug
	title:    string & !=""
	picture:  "logo" | "background-dark" | "background-light"
	path:     #AppModuleV3ApiPath
	encoding: "raw" | "base64"
	enabled: {path: #AppModuleV3ApiPath, writeMethod: "POST" | "PUT" | "PATCH", field: #AppModuleV3ApiField}
}

// #AppModuleV3TailoringDocument is one JSON settings document. writeBody
// "document" returns the whole document with only the declared fields changed;
// "fields" sends the changed fields alone, inside writeField if it is set.
// readBody is set for an application that answers its settings to a POST.
#AppModuleV3TailoringDocument: {
	path:        #AppModuleV3ApiPath
	writeMethod: "POST" | "PUT" | "PATCH"
	writeBody:   "document" | "fields"
	readBody?: {...}
	writeField?: #AppModuleV3ApiField
	if writeField != _|_ {
		writeBody: "fields"
	}
	settings: [...{
		id: #AppModuleV3Slug
		// title is what the receipt and the preview call the setting.
		title: string & !=""
		field: #AppModuleV3ApiField
		fact:  #AppModuleV3HouseholdFact
		// defaults are the values the application starts with.
		defaults: [...(string | null)] & list.MinItems(1)
		// allowed lists the values the application offers, as objects with
		// that field. A fact it does not offer sets nothing.
		allowed?: {path: #AppModuleV3ApiPath, field: #AppModuleV3ApiField}
		// template makes the value from the Stack Identity.
		template?: #AppModuleV3IdentityTemplate
		if fact == "identity" {
			template: _
		}
		if template != _|_ {
			fact: "identity"
		}
	}] & list.MinItems(1)
}

// #AppModuleV3TailoringFolders turns folders the household already has into
// entries of the application, such as media folders into libraries. As soon as a
// person adds an entry of their own, the list is theirs.
#AppModuleV3TailoringFolders: {
	id:    #AppModuleV3Slug
	title: string & !=""
	// entries lists what exists; locations holds the folders of an entry.
	entries: {path: #AppModuleV3ApiPath, name: #AppModuleV3ApiField, locations: #AppModuleV3ApiField}
	// prepared are locations the module's own setup action adds.
	prepared?: [...#AppModuleV3AbsolutePath]
	// browse lists the folders the application itself can read.
	browse: {path: #AppModuleV3ApiPath, query?: [string]: string, name: #AppModuleV3ApiField, location: #AppModuleV3ApiField}
	// create adds one entry; its strings may hold {name}, {location} and {kind}.
	create: {path: #AppModuleV3ApiPath, query?: [string]: string, body?: {...}}
	kinds: [...{
		id:    #AppModuleV3Slug
		title: string & !=""
		kind:  string & !=""
		// names are the folder names this kind goes by, in lower case with
		// spaces instead of dots, hyphens and underscores.
		names: [...(string & !="")] & list.MinItems(1)
	}] & list.MinItems(1)
}

// #AppModuleV3Route is the governed service endpoint of the entry component.
// The concrete route (host, exposure, TLS, core owner) comes from the plan.
#AppModuleV3Route: {
	serviceRef:        #AppModuleV3Slug
	targetPort:        int & >0 & <65536
	upstreamProtocol:  "http" | "https"
	ingressAuth:       "native" | "forward-auth"
	healthRef:         #AppModuleV3Slug
	requiredPrivilege: "user" | "admin" | "owner" | "vault"
	allowedExposures: [...("local" | "remote-private" | "public")]
	companionSubdomains?: [...#AppModuleV3Slug]
}

// #AppModuleV3Backup exports the owning mounts selected by the components.
// The module names only the hook and probe around a snapshot.
#AppModuleV3Backup: {
	volumes: [...{componentRef: #AppModuleV3Slug, volumeRef: #AppModuleV3Slug}]
	hookRef?:  #AppModuleV3HookRef
	probeRef?: #AppModuleV3ProbeRef
}

// #AppModuleV3ConfigFile is one generated, read-only configuration file
// mounted into the component volume that owns its target path.
#AppModuleV3ConfigFile: {
	componentRef:      #AppModuleV3Slug
	target:            #AppModuleV3AbsolutePath
	configRendererRef: #AppModuleV3ConfigRendererRef
}

// #AppModuleV3SecretSlot is one opaque custody secret slot. The declaration
// never carries material; the node adapter resolves the slot at Apply.
#AppModuleV3SecretSlot: {
	purpose: string & !=""
	// person marks a secret the Owner types or hands on themselves, so the Hub
	// shows it to them after their passkey: to sign in to the application, as the
	// key other programs use it with, or for its administration page. account is
	// the name that goes with it; without one the application asks for no name.
	person?: {
		use:      "sign-in" | "client" | "administration"
		account?: "owner" | "admin" | "owner-email"
	}
}

// #AppModuleV3Volume is one container mount.
#AppModuleV3Volume: {
	id:       #AppModuleV3Slug
	// Mount targets are literal, canonical container paths in Compose.
	target:   #AppModuleV3AbsolutePath & !~"[:$\\r\\n]|//|^/.+/$|(^|/)\\.{1,2}(/|$)"
	class:    "persistent" | "cache" | "ephemeral"
	backup:   bool | *false
	readOnly: bool | *false
	// sharedFrom mounts another component's volume of this workload;
	// admitted only for governed inter-component mounts.
	sharedFrom?: {
		componentRef: #AppModuleV3Slug
		volumeRef:    #AppModuleV3Slug
	}
	// selfPath additionally mounts the volume at its own path on the host in
	// every component that mounts it, because the Docker lifecycle owner hands
	// that path to the containers it creates. The node adapter owns the path.
	selfPath?: bool
	// ownerSource binds an owner-custodied host directory read-only here when
	// the plan names one; without it the named volume stays.
	ownerSource?: "media-library"
	if ownerSource != _|_ {
		readOnly: true
		backup:   false
	}
	if class != "persistent" {
		backup: false
	}
}

// #AppModuleV3RouteSource names a value derived from the plan's delivery
// route. "https-base-url" carries the route path without a trailing slash,
// "https-origin" excludes the path. The trusted sources cover every address of
// the route. "https-base-url-list" is the base URL as a JSON list. A component
// other than the entry binds only the base URL, its list, the route host or a
// source with a subdomain, which names a declared companion subdomain.
#AppModuleV3RouteSource: "https-root-url" | "https-base-url" | "https-base-url-list" | "https-origin" | "https-authority" |
	"https-trusted-origins" | "https-trusted-authorities" | "route-host" |
	=~"^(https-companion-origin|companion-host)/[a-z0-9][a-z0-9-]{0,62}$"

// #AppModuleV3Companion is the wiring of the entry component to one add-on
// workload, rendered only while that add-on is selected on the node.
#AppModuleV3Companion: {
	workloadRef:    #AppModuleV3Slug
	alternativeRef: #AppModuleV3Slug
	environment: [#AppModuleV3EnvName]: string
	// secretEnvironment maps a variable to a secret slot of the add-on.
	secretEnvironment: [#AppModuleV3EnvName]: #AppModuleV3Slug
	// trustedAuthorities are the internal hosts the add-on calls this
	// application by; they join "https-trusted-authorities".
	trustedAuthorities: [...#AppModuleV3Slug] | *[]
}

// #AppModuleV3Health is the component health contract. "http" is probed by
// the node adapter through the loopback health port; "command" renders a
// Compose health check; "completion" is a one-shot's exit status; "image" is
// the pinned image's own state, for a daemon without a probe of its own.
#AppModuleV3Health: {
	kind: "http" | "command" | "completion" | "image"
	if kind == "http" {
		path: =~"^/"
		port: int & >0 & <65536
		// startPeriod belongs to an image whose own HEALTHCHECK waits its whole
		// interval, 30 seconds or more, before it looks for the first time. The
		// router leaves a starting container out, so the app stays away that
		// long after every start. Docker looks every 5 seconds in this period.
		startPeriod?: #AppModuleV3Duration
	}
	if kind == "command" {
		command: [string, ...string]
		interval:    #AppModuleV3Duration | *"10s"
		timeout:     #AppModuleV3Duration | *"5s"
		retries:     int & >0 | *12
		startPeriod: #AppModuleV3Duration | *"10s"
		// startInterval pins the image's own HEALTHCHECK start interval,
		// which Docker otherwise merges into the Compose health check.
		startInterval?: #AppModuleV3Duration
	}
}

// #AppModuleV3Resources is the measured per-container ceiling
// (deploy.resources).
#AppModuleV3Resources: {
	memoryLimit?:       #AppModuleV3ByteSize
	memoryReservation?: #AppModuleV3ByteSize
	cpus?:              number & >0
}

// #AppModuleV3Ulimit is one Compose ulimit.
#AppModuleV3Ulimit: int | {soft: int, hard: int}

// #AppModuleV3Security types every retained container hardening field.
#AppModuleV3Security: {
	capDrop?: [...string]
	capAdd?: [...string]
	securityOpt?: [...string]
	sysctls?: [string]: string
	tmpfs?: [...#AppModuleV3AbsolutePath]
	user?:     =~"^[0-9a-z_][0-9a-z_-]*(:[0-9a-z_][0-9a-z_-]*)?$"
	readOnly?: bool
	shmSize?:  #AppModuleV3ByteSize
	ulimits?: [string]: #AppModuleV3Ulimit
	pidsLimit?:    int & >0
	memLimit?:     #AppModuleV3ByteSize
	memswapLimit?: #AppModuleV3ByteSize
	cpus?:         number & >0
	// oomScoreAdj overrides the role-derived OOM bias.
	oomScoreAdj?: int & >=-1000 & <=1000
}

// #AppModuleV3Logging overrides the bounded default log policy.
#AppModuleV3Logging: {
	driver: "json-file" | "local" | "journald" | "none"
	options: [string]: string
}

// #AppModuleV3SecretFile delivers a custody secret as a 0400 file.
#AppModuleV3SecretFile: {
	slot:            #AppModuleV3Slug
	target:          #AppModuleV3AbsolutePath
	pathEnvironment: #AppModuleV3EnvName
	uid:             int & >=0
	gid:             int & >=0
	// encoding is the form the image reads: "bcrypt-base64" delivers only the
	// verifier; "yaml" delivers the value under key, and pathEnvironment then
	// carries the image's `!<file> <key>` reference. Without it the file is the
	// value itself.
	encoding?: "bcrypt-base64" | "yaml"
	if encoding != _|_ if encoding == "yaml" {
		key: string & !=""
	}
}

// #AppModuleV3Traits are the eight governed trait families. Each is admitted
// per module by the engine; a trait outside its admitted module fails the
// render closed.
#AppModuleV3Traits: {
	// hostNetwork runs the component in the host network namespace (governed
	// LAN-discovery components such as the LAN announcer or opt-in home-only
	// Matter Server); lanListeners are owner-enabled non-HTTP LAN ports.
	hostNetwork?: bool
	lanListeners?: [...{
		port:     int & >0 & <65536
		protocol: "tcp" | "udp"
		// Without a setting the listener is on with the module.
		settingRef?: #AppModuleV3Slug
	}]
	// publishedPorts are host ports published on every host address (the
	// ADR-0046 mail node).
	publishedPorts?: [...{
		hostPort:      int & >0 & <65536
		containerPort: int & >0 & <65536
		protocol:      "tcp" | "udp"
		hostIP?:       string
	}]
	// devicePassthrough are host devices whose path the owner chooses.
	devicePassthrough?: [...{
		target:     #AppModuleV3AbsolutePath
		settingRef: #AppModuleV3Slug
	}]
	// accelerator is the GPU grant of a selected accelerator profile.
	accelerator?: {
		access:     "cdi" | "rocm-device-nodes"
		profileRef: #AppModuleV3Slug
	}
	// acceleratorProfiles are the GPU grants the owner may select; none runs
	// the component on the CPU.
	acceleratorProfiles?: [#AppModuleV3Slug]: {
		access: "cdi" | "rocm-device-nodes"
		image?: #AppModuleV3Image
	}
	// sandboxRuntime runs the component under a registered OCI runtime;
	// companionEnv is the governed wiring to its companion workload.
	sandboxRuntime?: {
		runtime: "runsc"
		companionEnv?: [#AppModuleV3EnvName]: string
	}
	// hostKernelCapabilities names Linux kernel device interfaces required by
	// governed ephemeral test-emulator components (/dev/kvm, Android binder).
	hostKernelCapabilities?: [...("kvm" | "android-binder" | "tun")] & list.MinItems(1)
	// peerNetworks join internal networks of other workloads on the node.
	// A settingRef makes the peer an owner choice.
	peerNetworks?: [...{workloadRef: #AppModuleV3Slug, networkRef: #AppModuleV3Slug, settingRef?: #AppModuleV3Slug}]
	// bundledPlugin installs a pinned, governed plugin. Its files reach the
	// container through the node adapter, which owns the host facts
	// (identity issuer, owner binding) the plugin needs.
	bundledPlugin?: {
		kind:    "hass-oidc" | "jellyfin-sso"
		version: string & !=""
		sha256:  =~"^sha256:[a-f0-9]{64}$"
		if kind == "jellyfin-sso" {
			sourceUrl: =~"^https://"
		}
		// Extra pinned artifacts (patch, vendored dependencies) by name.
		artifacts?: [string]: =~"^(sha256:[a-f0-9]{64}|[a-z0-9.-]+)$"
	}
	// acmeTLSALPNPort passes ACME TLS-ALPN challenges for the route host through
	// the edge to this port, so the component obtains its own certificate.
	acmeTLSALPNPort?: int & >0 & <65536
	// routeHostLoopback resolves the route host to loopback inside the
	// component, which serves its own node origin there.
	routeHostLoopback?: bool
	// dockerLifecycleOwner grants the Docker socket (ADR-0043 game node), which
	// the node adapter binds; ownHostSSH is the governed host SSH right of an
	// own application.
	dockerLifecycleOwner?: bool
	ownHostSSH?:           bool

	// Host-fact traits: the node adapter binds them from workspace custody
	// at Apply. They are declared here so the contract is complete; the
	// engine reports them as pending host facts instead of rendering them.
	homeIdentityAccess?: {
		caBundleTarget: #AppModuleV3AbsolutePath
		caBundleEnvironment: [...#AppModuleV3EnvName]
	}
	pocketIDClient?: {
		publicClient:  bool | *false
		// withoutPKCE is for an application that sends no PKCE challenge. Its
		// client stays confidential: the secret guards the code exchange.
		withoutPKCE?:  true
		// besideOwnLogin is for an application with a password of its own beside
		// the home sign-in. It starts without the sign-in, which its setup adds
		// to the running application; a failure leaves the password.
		besideOwnLogin?:  true
		callbackPath?: =~"^/"
		callbackURLs?: [...string]
		environment: [#AppModuleV3EnvName]: string
		configuration?: {
			target: #AppModuleV3AbsolutePath
			body:   string
		}
	}
	homeAssistantNotify?: {
		settingRef: #AppModuleV3Slug
		target:     #AppModuleV3AbsolutePath
	}
}

// #AppModuleV3Component is one container.
#AppModuleV3Component: {
	id:   #AppModuleV3Slug
	role: "application" | "database" | "database-init" | "cache" | "machine-learning" | "worker" | "proxy" | "agent" | "bootstrap"
	// lifecycle: "init-once" is a one-shot that the node adapter runs only
	// on the first apply of an instance.
	lifecycle:         "daemon" | "one-shot" | "init-once"
	healthFailure:     *"blocking" | "degraded"
	enabledBySetting?: #AppModuleV3Slug
	image:             #AppModuleV3Image
	// Recheck this image capability on each pin change. A release module
	// may choose a built-in reader, never a path, secret value or script.
	nativeSecretReader?: "file-suffix" | "env-file"
	pullPolicy?:         "always" | "missing" | "never"
	// restart overrides the lifecycle-derived restart policy.
	restart?: "no" | "always" | "on-failure" | "unless-stopped"
	runtime?: string & !=""
	command?: [...string]
	entrypoint?: [...string]
	// commandOptions append their arguments to the command, in order, unless
	// the owner enabled the setting or selected a GPU profile.
	commandOptions?: [...{
		arguments: [string, ...string]
		unlessSetting?:     #AppModuleV3Slug
		unlessAccelerated?: bool
	}]
	// settingVariants change the component by the value of an owner setting.
	settingVariants?: [...#AppModuleV3SettingVariant]
	// offlineModel replaces the command of a Full Local run: it imports the
	// model the offline bundle carries, mounted read-only at target.
	offlineModel?: {
		command: [string, ...string]
		target: #AppModuleV3AbsolutePath
	}
	init?:       bool
	stopSignal?: "SIGTERM" | "SIGINT" | "SIGQUIT" | "SIGHUP" | "SIGUSR1"
	dependsOn: [...#AppModuleV3Slug] | *[]
	dependsOnConditions?: [#AppModuleV3Slug]: "service_started" | "service_healthy" | "service_completed_successfully"
	environment: [#AppModuleV3EnvName]:       string
	// secretEnvironment maps a variable to a declared secret slot.
	secretEnvironment: [#AppModuleV3EnvName]: #AppModuleV3Slug
	// environmentFromRoute binds a variable to a value derived from the
	// plan's delivery route of the entry component.
	environmentFromRoute?: [#AppModuleV3EnvName]: #AppModuleV3RouteSource
	// ownerEnvironment binds a variable to the owner's identity, which the node
	// adapter resolves from custody at Apply.
	ownerEnvironment?: [#AppModuleV3EnvName]: "email"
	// settingEnvironment variables carry values the plan computed from the
	// owner's settings; one the plan leaves out is absent.
	settingEnvironment?: [...#AppModuleV3EnvName]
	// restoreActivationEnvironment variables are "true" only when restore
	// activation created the container.
	restoreActivationEnvironment?: [...#AppModuleV3EnvName]
	companions?: [...#AppModuleV3Companion]
	secretFiles: [...#AppModuleV3SecretFile] | *[]
	volumes: [...#AppModuleV3Volume] | *[]
	// networks are the project networks; only a host-network announcer
	// (traits.hostNetwork) joins none (enforced by the engine validator).
	networks: [...#AppModuleV3Slug]
	// egress joins the outbound-only workload bridge.
	egress:     bool | *false
	health:     #AppModuleV3Health
	resources?: #AppModuleV3Resources
	// resourcesFromComputeProfile takes the ceiling from the compute profile the
	// plan selected; resources then states the default profile's.
	resourcesFromComputeProfile?: bool
	security?:                    #AppModuleV3Security
	logging?:                     #AppModuleV3Logging
	dns?: [...string]
	extraHosts?: [...string]
	macAddress?: =~"^([0-9a-f]{2}:){5}[0-9a-f]{2}$"
	labels: [string]: string
	traits: #AppModuleV3Traits

	if lifecycle != "daemon" {
		health: kind: "completion"
	}
}

// #AppModuleV3Network is one project network.
#AppModuleV3Network: {
	internal: bool | *true
}

// #AppModuleV3 is one application module.
#AppModuleV3: {
	apiVersion:     "stackkit.app-module/v3"
	moduleRef:      =~"^stackkits-[a-z0-9-]+-runtime$"
	workloadRef:    #AppModuleV3Slug
	alternativeRef: #AppModuleV3Slug
	release:        string & !=""
	entryComponent: #AppModuleV3Slug
	delivery:       #AppModuleV3Delivery
	lifecycle:      #AppModuleV3Lifecycle
	settings:       [...#AppModuleV3Setting] | *[]
	capabilities:   #AppModuleV3Capabilities | *{}
	catalog?:       #AppModuleV3CatalogMeta
	route?:         #AppModuleV3Route
	// ownAccount says how a person gets their account where neither the home
	// sign-in nor a secret of the Owner (secrets.person) opens the application:
	// the setup prepares the Owner's account ("prepared"), they make it on the
	// first opening, sign in with their mailbox or with the account of another
	// application of this homelab, or the Hub
	// hands them a one-time link to the first account ("hub-link").
	ownAccount?: "prepared" | "first-opening" | "mailbox" | "connected-app" | "hub-link"
	// Use the very same probe the compiler attaches to the route. Keep the
	// ordinary [200] implicit so unchanged declarations retain their identity.
	if route != _|_ if _appModuleV3RouteHealth[moduleRef] != _|_ {
		let gate = _appModuleV3RouteHealth[moduleRef][route.healthRef]
		_entryProbe: [for c in components if c.id == entryComponent {
			kind: c.health.kind
			path: c.health.path
			port: c.health.port
		}] & [{kind: "http", path: gate.path, port: gate.port}]
		// Nativehost rejects a route that differs from its fixed backend
		// probe (selectedPaaSApplicationProbeTimeoutSeconds).
		_nativeHostProbeTimeout: gate.timeoutSeconds & 10
		if catalog != _|_ if catalog.expectedStatuses != _|_ {
			_statusMatch: (catalog.expectedStatuses == gate.expectedStatuses) & true
		}
		if len(gate.expectedStatuses) != 1 || gate.expectedStatuses[0] != 200 {
			// Materialize the list here too. A late reference from an
			// otherwise absent catalog cannot add list fields in CUE v0.15.
			catalog: expectedStatuses: [for status in gate.expectedStatuses {status}]
		}
	}
	// servicePort is the TCP port of an entry a health command observes. No HTTP
	// route delivers it; the node binds it on loopback only.
	servicePort?: int & >0 & <65536
	secrets: [#AppModuleV3Slug]: #AppModuleV3SecretSlot
	configFiles: [...#AppModuleV3ConfigFile] | *[]
	// The exact legacy schema has no field for a config file digest.
	if catalog != _|_ if catalog.schemaFormat != _|_ {
		configFiles: []
	}
	if catalog != _|_ if catalog.renderEntrypoint != _|_ {
		_bootstrapSchema: (catalog.schemaFormat != _|_ && catalog.schemaFormat == "workload-bundle/v2") & true
		_bootstrap: [for c in components if c.id == entryComponent {c.entrypoint}] & [["/bin/sh", "-ec", string & =~"\\S"]]
	}
	// Name each backed volume once, even when a helper mounts it too.
	_backupVolumes: [
		for c in components for v in c.volumes if v.backup if v.sharedFrom == _|_ {
			componentRef: c.id
			volumeRef:    v.id
		},
	]
	backup?: #AppModuleV3Backup & {volumes: _backupVolumes}
	if len(_backupVolumes) > 0 {
		backup: {
			hookRef:  #AppModuleV3HookRef
			probeRef: #AppModuleV3ProbeRef
		}
	}
	// A shared mount follows its owner's policy. The engine also checks
	// that the owner exists, including opt-in sockets added at render time.
	_sharedVolumePolicies: [
		for c in components for v in c.volumes if v.sharedFrom != _|_
		for owner in components if owner.id == v.sharedFrom.componentRef
		for source in owner.volumes if source.id == v.sharedFrom.volumeRef {
			class:  v.class & source.class
			backup: v.backup & source.backup
		},
	]
	networks: [#AppModuleV3Slug]: #AppModuleV3Network
	components: [#AppModuleV3Component, ...#AppModuleV3Component]

	_allPeerNetworks: [for c in components if c.traits.peerNetworks != _|_ for p in c.traits.peerNetworks {"\(p.workloadRef)/\(p.networkRef)"}]
	_hasPersistentVolumes: len([for c in components for v in c.volumes if v.class == "persistent" {v.id}]) > 0
	_accelComponents: [for c in components if c.traits.accelerator != _|_ {c.id}]
	_accelProfileComponents: [for c in components if c.traits.acceleratorProfiles != _|_ if len(c.traits.acceleratorProfiles) > 0 {c.id}]
	_hasCatalogDataClasses: [if catalog != _|_ if catalog.dataClasses != _|_ {true}]
	_hasCatalogDataBindingNone: [if catalog != _|_ if catalog.dataBinding != _|_ if catalog.dataBinding == "none" {true}]
	_isVaultRoute: [if route != _|_ if route.requiredPrivilege == "vault" {true}]
	effects: #AppModuleV3Effects & {
		egress:                 len([for c in components if c.egress {c.id}]) > 0
		hostNetwork:            len([for c in components if c.traits.hostNetwork != _|_ if c.traits.hostNetwork {c.id}]) > 0
		lanListeners:           len([for c in components if c.traits.lanListeners != _|_ if len(c.traits.lanListeners) > 0 {c.id}]) > 0
		publishedPorts:         len([for c in components if c.traits.publishedPorts != _|_ if len(c.traits.publishedPorts) > 0 {c.id}]) > 0
		devicePassthrough:      len([for c in components if c.traits.devicePassthrough != _|_ if len(c.traits.devicePassthrough) > 0 {c.id}]) > 0
		accelerator:            len(_accelComponents) > 0 || len(_accelProfileComponents) > 0
		sandboxRuntime:         len([for c in components if c.traits.sandboxRuntime != _|_ {c.id}]) > 0
		hostKernelCapabilities: len([for c in components if c.traits.hostKernelCapabilities != _|_ if len(c.traits.hostKernelCapabilities) > 0 {c.id}]) > 0
		peerNetworks:           list.SortStrings(_allPeerNetworks)
		persistentBackup: len(_backupVolumes) > 0
		if route == _|_ {
			maxExposure: "none"
		}
		if route != _|_ {
			maxExposure: [
				if list.Contains(route.allowedExposures, "public") {"public"},
				if list.Contains(route.allowedExposures, "remote-private") {"remote-private"},
				if list.Contains(route.allowedExposures, "local") {"local"},
				"none",
			][0]
		}
		if len(_hasCatalogDataClasses) > 0 {
			dataClasses: catalog.dataClasses
		}
		if len(_hasCatalogDataClasses) == 0 {
			if len(_hasCatalogDataBindingNone) > 0 {
				dataClasses: []
			}
			if len(_hasCatalogDataBindingNone) == 0 {
				if len(_isVaultRoute) > 0 {
					dataClasses: ["secret"]
				}
				if len(_isVaultRoute) == 0 {
					if _hasPersistentVolumes {
						dataClasses: ["personal"]
					}
					if !_hasPersistentVolumes {
						dataClasses: []
					}
				}
			}
		}
	}

	delivery: noWait: len([for c in components if c.healthFailure == "degraded" {c.id}]) > 0

	_settingIDs: [for s in settings {s.id}]
	_settingIDsUnique: list.UniqueItems(_settingIDs) & true
	_booleanSettings: [for s in settings if s.type == "boolean" {s.id}]
	_peerChoices: [for c in components if c.traits.peerNetworks != _|_ for p in c.traits.peerNetworks if p.settingRef != _|_ {list.Contains(_booleanSettings, p.settingRef) & true}]
	// A single budget has exactly one consumer. A multi-component
	// allocation requires explicit accounting for every component.
	if catalog != _|_ if catalog.schemaFormat != _|_ if catalog.schemaFormat == "workload-bundle/v3" {
		_singleComponent: len(components) & 1
		_profileOwners: [for c in components if c.resourcesFromComputeProfile != _|_ if c.resourcesFromComputeProfile {c.id}] & [_]
		_boundProfiles: list.Contains([AppModuleV3CatalogComputeProfiles[moduleRef]], catalog.computeProfiles) & true
		_budgetOwners: [for _, p in catalog.computeProfiles {p.components & [_profileOwners[0]]}]
	}

	_componentIDs: [for c in components {c.id}]
	_componentIDsUnique: list.UniqueItems(_componentIDs) & true
	_entryDeclared:      list.Contains(_componentIDs, entryComponent) & true
	_entryAlwaysOn: [for c in components if c.id == entryComponent && c.enabledBySetting != _|_ {c.id}] & list.MaxItems(0)
	_safetyInitDeclared: [for ref in lifecycle.requiredSafetyInit {list.Contains(_componentIDs, ref) & true}]
	_dependenciesDeclared: [for c in components for dep in c.dependsOn {list.Contains(_componentIDs, dep) & true}]
	_networksDeclared: [for c in components for n in c.networks {networks[n] != _|_ & true}]
	_secretSlotsDeclared: [for c in components for _, slot in c.secretEnvironment {secrets[slot] != _|_ & true}]
	_configOwnersDeclared: [for f in configFiles {list.Contains(_componentIDs, f.componentRef) & true}]
}

// The compiler hashes each profile body independently of its name. Project
// the same catalog here so the bundle reader can verify the pair as well.
AppModuleV3CatalogComputeProfiles: {
	for module in ArchitectureV2Catalog.modules if module.computeProfiles != _|_ {
		(module.metadata.id): module.computeProfiles
	}
}

// AppModuleV3CatalogImages projects the immutable runtime image authority of
// ArchitectureV2Catalog into #AppModuleV3Image values, so a migrated module
// pins its images by reference instead of owning a second set of versions.
AppModuleV3CatalogImages: {
	for module in ArchitectureV2Catalog.modules if module.runtime.components != _|_ {
		(module.metadata.id): {
			for component in module.runtime.components if component.image.digest != _|_ {
				(component.id): #AppModuleV3Image & {ref: component.image.ref, digest: component.image.digest}
			}
		}
	}
}

// Index the released HTTP contracts once. Retired modules keep their own
// declarations when they no longer have an active catalog entry.
_appModuleV3RouteHealth: {
	for module in ArchitectureV2Catalog.modules {
		(module.metadata.id): {
			for gate in module.health if gate.kind == "http" {
				(gate.id): gate
			}
		}
	}
}

// AppModuleV3CatalogTemplates binds a workload to the exact render unit
// that supplies its template. A bundle format and the application's release
// have independent versions.
AppModuleV3CatalogTemplates: {
	for module in ArchitectureV2Catalog.modules if module.renderUnits != _|_ {
		(module.metadata.id): {
			for unit in module.renderUnits if unit.kind == "native-config" && unit.rendererRef == "stackkit" {
				(unit.id): {
					unitRef:         unit.id
					templateRef:     unit.templateRef
					templateVersion: unit.version
				}
			}
		}
	}
}

// AppModuleV3CatalogCompanions projects the governed add-on wiring of
// ArchitectureV2Catalog into #AppModuleV3Companion values by component, so a
// module references it instead of owning a second copy.
AppModuleV3CatalogCompanions: {
	for module in ArchitectureV2Catalog.modules if module.runtime.components != _|_ {
		(module.metadata.id): {
			for component in module.runtime.components if component.companionEnvironment != _|_ {
				(component.id): [for wiring in component.companionEnvironment {
					workloadRef:    wiring.workloadRef
					alternativeRef: wiring.alternativeRef
					environment:    wiring.environment
					secretEnvironment: {
						if component.companionSecretEnvironment != _|_ {
							for binding in component.companionSecretEnvironment if binding.workloadRef == wiring.workloadRef && binding.alternativeRef == wiring.alternativeRef {
								binding.secretEnvironment
							}
						}
					}
				}]
			}
		}
	}
}

// AppModuleV3CatalogAccelerators projects the selectable accelerator profiles
// of ArchitectureV2Catalog into the grants of each component.
AppModuleV3CatalogAccelerators: {
	for module in ArchitectureV2Catalog.modules if module.acceleratorProfiles != _|_ {
		(module.metadata.id): {
			for profileRef, profile in module.acceleratorProfiles for componentRef in profile.components {
				(componentRef): (profileRef): {
					access: profile.accelerator.access
					if profile.accelerator.images != _|_ if profile.accelerator.images[componentRef] != _|_ {
						image: {ref: profile.accelerator.images[componentRef].ref, digest: profile.accelerator.images[componentRef].digest}
					}
				}
			}
		}
	}
}
