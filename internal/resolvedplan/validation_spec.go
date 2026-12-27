package resolvedplan

import "sort"

type specView struct {
	apiVersion          string
	legacyComputeTier   bool
	stackID             string
	fleetRef            string
	kitSlug             string
	kitVersion          string
	sites               []siteView
	nodes               []nodeView
	siteByID            map[string]siteView
	nodeByID            map[string]nodeView
	siteKinds           map[string]struct{}
	controlPlane        map[string]any
	authoritySiteRef    string
	controlMode         string
	availabilityEnabled bool
	capabilities        map[string]any
	addons              map[string]any
	access              map[string]any
	bridge              map[string]any
	availability        map[string]any
	deviceEnrollment    map[string]any
	partitionPolicy     map[string]any
	backupPolicy        map[string]any
	driftPolicy         map[string]any
	notifications       map[string]any
	observability       map[string]any
	workloads           map[string]any
	modules             map[string]any
	routes              map[string]any
	lanDiscovery        map[string]any
	data                map[string]any
	originalSpec        map[string]any
	originalDefinition  map[string]any
	originalInventory   map[string]any
	source              map[string]any
	install             map[string]any
	generation          map[string]any
	system              map[string]any
	storage             map[string]any
	network             map[string]any
	container           map[string]any
}

func parseSpec(profile *profileView, definition, spec, inventory map[string]any) (*specView, error) {
	apiVersion, err := stringField(spec, "spec", "apiVersion")
	if err != nil {
		return nil, err
	}
	identity, err := parseSpecIdentity(profile, spec)
	if err != nil {
		return nil, err
	}
	siteObjects, err := objectListField(spec, "spec", "sites")
	if err != nil {
		return nil, err
	}
	if len(siteObjects) < profile.minSites || len(siteObjects) > profile.maxSites {
		return nil, fail(ErrProfileMismatch, "spec.sites", "profile requires %d..%d sites, got %d", profile.minSites, profile.maxSites, len(siteObjects))
	}
	view := &specView{
		apiVersion: apiVersion, legacyComputeTier: apiVersion == architectureAPIVersionV2Alpha1,
		stackID: identity.stackID, fleetRef: identity.fleetRef, kitSlug: profile.slug, kitVersion: identity.kitVersion,
		siteByID: make(map[string]siteView, len(siteObjects)),
		nodeByID: make(map[string]nodeView), siteKinds: make(map[string]struct{}),
		originalSpec: spec, originalDefinition: definition, originalInventory: inventory,
	}
	if err := populateSpecRuntime(profile, spec, view); err != nil {
		return nil, err
	}
	if err := populateSpecSites(profile, view, siteObjects); err != nil {
		return nil, err
	}

	nodeObjects, err := objectListField(spec, "spec", "nodes")
	if err != nil {
		return nil, err
	}
	if err := populateSpecNodes(view, nodeObjects); err != nil {
		return nil, err
	}
	if err := populateSpecContracts(profile, spec, view); err != nil {
		return nil, err
	}
	if err := validateInventory(view, inventory); err != nil {
		return nil, err
	}
	sort.Slice(view.sites, func(i, j int) bool { return view.sites[i].id < view.sites[j].id })
	sort.Slice(view.nodes, func(i, j int) bool { return view.nodes[i].id < view.nodes[j].id })
	return view, nil
}

type specIdentity struct {
	stackID    string
	fleetRef   string
	kitVersion string
}

func parseSpecIdentity(profile *profileView, spec map[string]any) (specIdentity, error) {
	var identity specIdentity
	kit, err := objectField(spec, "spec", "kit")
	if err != nil {
		return identity, err
	}
	slug, err := stringField(kit, "spec.kit", "slug")
	if err != nil {
		return identity, err
	}
	if slug != profile.slug {
		return identity, fail(ErrProfileMismatch, "spec.kit.slug", "spec selects %q but definition is %q", slug, profile.slug)
	}
	var hasVersion bool
	identity.kitVersion, hasVersion, err = optionalStringField(kit, "spec.kit", "version")
	if err != nil {
		return identity, err
	}
	if hasVersion && identity.kitVersion != profile.version {
		return identity, fail(ErrProfileMismatch, "spec.kit.version", "spec requests %q but definition is %q", identity.kitVersion, profile.version)
	}
	metadata, err := objectField(spec, "spec", "metadata")
	if err != nil {
		return identity, err
	}
	identity.stackID, hasVersion, err = optionalStringField(metadata, "spec.metadata", "stackId")
	if err != nil {
		return identity, err
	}
	if !hasVersion {
		identity.stackID, err = stringField(metadata, "spec.metadata", "name")
		if err != nil {
			return identity, err
		}
	}
	identity.fleetRef, _, err = optionalStringField(metadata, "spec.metadata", "fleetRef")
	return identity, err
}

func populateSpecRuntime(profile *profileView, spec map[string]any, view *specView) error {
	var err error
	if view.source, err = objectField(spec, "spec", "source"); err != nil {
		return err
	}
	if view.install, err = objectField(spec, "spec", "install"); err != nil {
		return err
	}
	if view.generation, err = objectField(spec, "spec", "generation"); err != nil {
		return err
	}
	if err := validateGenerationSelection(profile, view.generation); err != nil {
		return err
	}
	if view.system, err = objectField(spec, "spec", "system"); err != nil {
		return err
	}
	if view.storage, err = objectField(spec, "spec", "storage"); err != nil {
		return err
	}
	if view.network, err = objectField(spec, "spec", "network"); err != nil {
		return err
	}
	if err := validateNetworkSelection(profile, view.network); err != nil {
		return err
	}
	view.container, _, err = optionalObjectField(spec, "spec", "container")
	return err
}

func validateGenerationSelection(profile *profileView, generation map[string]any) error {
	strategy, err := stringField(generation, "spec.generation", "strategy")
	if err != nil {
		return err
	}
	target, err := stringField(generation, "spec.generation", "target")
	if err != nil {
		return err
	}
	allowedStrategies, err := stringListField(profile.generation, "definition.generation", "allowedStrategies", true)
	if err != nil {
		return err
	}
	allowedTargets, err := stringListField(profile.generation, "definition.generation", "allowedTargets", true)
	if err != nil {
		return err
	}
	if !contains(allowedStrategies, strategy) || !contains(allowedTargets, target) {
		return fail(ErrProfileMismatch, "spec.generation", "strategy %q and target %q are not allowed by %s", strategy, target, profile.slug)
	}
	return nil
}

func validateNetworkSelection(profile *profileView, network map[string]any) error {
	requestedMode, err := stringField(network, "spec.network", "mode")
	if err != nil {
		return err
	}
	profileMode, err := stringField(profile.network, "definition.network", "mode")
	if err != nil {
		return err
	}
	if requestedMode != profileMode {
		return fail(ErrProfileMismatch, "spec.network.mode", "network mode %q does not match %s mode %q", requestedMode, profile.slug, profileMode)
	}
	return nil
}
