// The module and its authoring catalog consume the same typed field list.
package foundation

import "list"

// #AppModuleV3Slug is a DNS-safe identifier for components, networks,
// volumes and workload references.
#AppModuleV3Slug: =~"^[a-z0-9][a-z0-9-]{0,62}$"

// #AppModuleV3EnvName is a container environment variable name.
#AppModuleV3EnvName: =~"^[A-Za-z_][A-Za-z0-9_]*$"

// How a setting or option widens a use case or an application beyond the safe
// default (docs/USE_CASE_STANDARD.md D4): reachable without an account, open
// account creation, or user data sent to an outside provider.
#UseCaseWidening: "public-access" | "self-signup" | "external-data"

// #AppModuleV3Setting declares one typed owner setting owned by the module.
#AppModuleV3Setting: {
	id: #AppModuleV3Slug
	// time-zone is an IANA name such as Europe/Berlin.
	// identity is the Stack Identity itself: no owner sets it, the compiler does
	// at the tailored level, and the variants make the look of the app from it.
	type:     "boolean" | "string" | "integer" | "enum" | "time-zone" | "path" | "ipv4" | "url" | "object" | "identity"
	required: bool | *false
	// default is what the app runs with while the owner has set nothing. The
	// engine refuses a default that differs from the component's own variable.
	default?: bool | string | int
	enumValues?: [...string] & list.MinItems(1)

	// label makes the setting editable in the generic configurator; device
	// paths, endpoints and structured inputs keep their dedicated editors.
	label?: string & !=""
	// help says in one sentence what the setting does for the owner.
	help?: string & !=""
	// enumLabels are the words shown for an option; one without an entry shows
	// its value.
	enumLabels?: [string]: string & !=""
	// min, max and step bound a whole number; unit is shown behind it.
	min?:  int
	max?:  int
	step?: int & >0
	unit?: string & !=""
	// maxLength and pattern (RE2, matched against the whole value) bound a
	// text. An empty text always means unset.
	maxLength?: int & >0
	pattern?:   string & !=""
	// widens names how turning the setting on opens the app beyond the safe
	// default (docs/USE_CASE_STANDARD.md D4).
	widens?: #UseCaseWidening

	// planInput marks a setting the compiler, the route or the app's own
	// renderer interprets; the module's render unit names it in
	// publicInputRefs. Every other setting takes effect only through the
	// components' settingVariants.
	planInput?: true

	// household names the fact the tailored level fills an unset setting from:
	// the name of a homelab with a Stack Identity.
	household?: "home-name"

	if household != _|_ {type: "string"}
	if type == "enum" {enumValues: [_, ...]}
	if widens != _|_ {
		type:    "boolean"
		default: false
	}
}

// #AppModuleV3SettingVariant is what one value of an owner setting changes in a
// component. Without a value it applies to any value the owner set; default
// marks the variant of an unset setting. A setting no variant answers refuses
// the render.
#AppModuleV3SettingVariant: {
	settingRef: #AppModuleV3Slug
	value?:     string & !=""
	default?:   bool
	// arguments append to the command.
	arguments?: [string, ...string]
	// environment replaces declared variables of the same name;
	// valueEnvironment receives the setting's value.
	environment?: [#AppModuleV3EnvName]: string
	valueEnvironment?: #AppModuleV3EnvName
	// "{value}" in an argument or an environment value is the setting's value;
	// factor first converts a whole number into the unit the app reads
	// (1048576: MB to bytes).
	factor?: int & >1
	// jsonEnvironment sets one field of the JSON object a variable holds, so
	// several settings share one inline configuration. value replaces the
	// setting's own value.
	jsonEnvironment?: {
		name: #AppModuleV3EnvName
		path: [string & !="", ...string & !=""]
		value?: bool | int | string
	}
	secretEnvironment?: [#AppModuleV3EnvName]: #AppModuleV3Slug
	// egress joins the outbound-only workload bridge.
	egress?: bool
	// template makes the text of the variant from an identity setting; one the
	// identity cannot fill leaves the variant out.
	template?: #AppModuleV3IdentityTemplate
	// file mounts that text read-only at this path, readable for the app.
	file?: =~"^/[^\\x00]*$" & !~"[:$\\r\\n]|//|(^|/)\\.{1,2}(/|$)"
	if file != _|_ {template: _}
	// signInConfiguration sets one text field of the JSON file the component's
	// pocketIDClient trait writes, for an app that reads all settings from it.
	signInConfiguration?: path: [string & !="", ...string & !=""]
}

// #AppModuleV3SettingSet projects the module fields into the authoring catalog.
// Only fields with a UI label are editable through the generic configurator.
#AppModuleV3SettingSet: {
	fields: [...#AppModuleV3Setting]
	// notApplicable says why an application whose fields all belong to the
	// compiler has nothing its owner can set.
	notApplicable?: reason: !=""
	let moduleOwned = [for s in fields if s.planInput == _|_ && s.type != "identity" {s.id}]
	let fromHousehold = [for s in fields if s.household != _|_ || s.type == "identity" {s}]
	inputs: {
		allowedRefs: [for s in fields if s.type != "identity" {s.id}]
		requiredRefs: [for s in fields if s.required {s.id}]
		if len(moduleOwned) > 0 {moduleRefs: moduleOwned}
		if len(fromHousehold) > 0 {
			household: {for s in fromHousehold {(s.id): [if s.household != _|_ {s.household}, "identity"][0]}}
		}
		if notApplicable != _|_ {"notApplicable": notApplicable}
		descriptors: [for s in fields if s.label != _|_ {
			key:   s.id
			label: s.label
			if s.type == "boolean" {type: "boolean"}
			if s.type == "integer" {type: "number", step: *s.step | 1}
			if s.type != "boolean" && s.type != "integer" {type: "string"}
			if s.type == "enum" {options: s.enumValues}
			if s.type == "time-zone" {format: "time-zone"}
			if s.enumLabels != _|_ {optionLabels: s.enumLabels}
			for key in ["help", "default", "min", "max", "unit", "maxLength", "pattern", "widens"] if s[key] != _|_ {
				(key): s[key]
			}
		}]
	}
}

// #AppModuleV3IdentityTemplate is a value made from the Stack Identity. A part
// names at least one placeholder of internal/resolvedplan/brand_look.go, such
// as {accent}, {accent-ink}, {logo}, {background-dark} or {home-name}; a part
// this identity cannot fill, such as a logo it does not have, is left out. The
// format decides how {home-name} is escaped, and css does not admit it.
#AppModuleV3IdentityTemplate: {
	format: "css" | "html" | "json" | "plain"
	parts: [...(string & =~"\\{[a-z-]+\\}")] & list.MinItems(1)
}
