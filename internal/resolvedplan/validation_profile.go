package resolvedplan

type profileView struct {
	slug                    string
	version                 string
	allowedSiteKinds        []string
	requiredSiteKinds       []string
	minSites                int
	maxSites                int
	allowedModes            []string
	allowedAuthorityKinds   []string
	controlMemberSiteScope  string
	requiredCapabilities    []string
	defaultCapabilities     []string
	optionalCapabilities    []string
	forbiddenCapabilities   []string
	requiredWorkloads       []string
	defaultWorkloads        []string
	optionalWorkloads       []string
	forbiddenWorkloads      []string
	bridgeRequired          bool
	bridgeEdgeKinds         []string
	deviceRequired          bool
	evidence                []string
	partitionPolicy         map[string]any
	dataAuthority           string
	cloudCopyRequiresPolicy bool
	generation              map[string]any
	network                 map[string]any
	reachability            reachabilityView
	availabilityPolicies    map[string]availabilityPolicyView
	identityTrust           map[string]any
}

func parseProfile(definition map[string]any) (*profileView, error) {
	contracts, err := readProfileContracts(definition)
	if err != nil {
		return nil, err
	}
	profile := &profileView{}
	for _, populate := range []func() error{
		func() error { return populateProfileTopology(profile, contracts) },
		func() error { return populateProfileCapabilities(profile, contracts.capabilities) },
		func() error { return populateProfileWorkloads(profile, contracts.workloads) },
		func() error { return populateProfilePolicies(profile, definition, contracts) },
	} {
		if err := populate(); err != nil {
			return nil, err
		}
	}
	return profile, nil
}

type profileContracts struct {
	metadata     map[string]any
	topology     map[string]any
	controlPlane map[string]any
	capabilities map[string]any
	workloads    map[string]any
	bridge       map[string]any
	device       map[string]any
	dataDefaults map[string]any
	reachability map[string]any
}

func readProfileContracts(definition map[string]any) (profileContracts, error) {
	var contracts profileContracts
	var err error
	if contracts.metadata, err = objectField(definition, "definition", "metadata"); err != nil {
		return contracts, err
	}
	if contracts.topology, err = objectField(definition, "definition", "topology"); err != nil {
		return contracts, err
	}
	if contracts.controlPlane, err = objectField(contracts.topology, "definition.topology", "controlPlane"); err != nil {
		return contracts, err
	}
	if contracts.capabilities, err = objectField(definition, "definition", "capabilities"); err != nil {
		return contracts, err
	}
	if contracts.workloads, err = objectField(definition, "definition", "workloads"); err != nil {
		return contracts, err
	}
	if contracts.bridge, err = objectField(definition, "definition", "bridge"); err != nil {
		return contracts, err
	}
	if contracts.device, err = objectField(definition, "definition", "deviceEnrollment"); err != nil {
		return contracts, err
	}
	if contracts.dataDefaults, err = objectField(definition, "definition", "dataDefaults"); err != nil {
		return contracts, err
	}
	if contracts.reachability, err = objectField(definition, "definition", "reachability"); err != nil {
		return contracts, err
	}
	return contracts, nil
}

func populateProfileTopology(profile *profileView, contracts profileContracts) error {
	var err error
	if profile.slug, err = stringField(contracts.metadata, "definition.metadata", "slug"); err != nil {
		return err
	}
	if profile.version, err = stringField(contracts.metadata, "definition.metadata", "version"); err != nil {
		return err
	}
	if profile.allowedSiteKinds, err = stringListField(contracts.topology, "definition.topology", "allowedSiteKinds", true); err != nil {
		return err
	}
	if profile.requiredSiteKinds, err = stringListField(contracts.topology, "definition.topology", "requiredSiteKinds", true); err != nil {
		return err
	}
	if profile.minSites, err = intField(contracts.topology, "definition.topology", "minSites"); err != nil {
		return err
	}
	if profile.maxSites, err = intField(contracts.topology, "definition.topology", "maxSites"); err != nil {
		return err
	}
	if profile.allowedModes, err = stringListField(contracts.controlPlane, "definition.topology.controlPlane", "allowedModes", true); err != nil {
		return err
	}
	if profile.allowedAuthorityKinds, err = stringListField(contracts.controlPlane, "definition.topology.controlPlane", "allowedAuthorityKinds", true); err != nil {
		return err
	}
	profile.controlMemberSiteScope, _, err = optionalStringField(contracts.controlPlane, "definition.topology.controlPlane", "memberSiteScope")
	if err != nil {
		return err
	}
	if profile.controlMemberSiteScope == "" {
		profile.controlMemberSiteScope = "any"
	}
	if profile.controlMemberSiteScope != "any" && profile.controlMemberSiteScope != "authority-site" {
		return fail(ErrInvalidInput, "definition.topology.controlPlane.memberSiteScope", "unsupported member site scope %q", profile.controlMemberSiteScope)
	}
	return nil
}

func populateProfileCapabilities(profile *profileView, capabilities map[string]any) error {
	var err error
	if profile.requiredCapabilities, err = stringListField(capabilities, "definition.capabilities", "required", true); err != nil {
		return err
	}
	if profile.defaultCapabilities, err = stringListField(capabilities, "definition.capabilities", "defaults", false); err != nil {
		return err
	}
	if profile.optionalCapabilities, err = stringListField(capabilities, "definition.capabilities", "optional", false); err != nil {
		return err
	}
	profile.forbiddenCapabilities, err = stringListField(capabilities, "definition.capabilities", "forbidden", false)
	return err
}

func populateProfileWorkloads(profile *profileView, workloads map[string]any) error {
	var err error
	if profile.requiredWorkloads, err = stringListField(workloads, "definition.workloads", "required", false); err != nil {
		return err
	}
	if profile.defaultWorkloads, err = stringListField(workloads, "definition.workloads", "defaults", false); err != nil {
		return err
	}
	if profile.optionalWorkloads, err = stringListField(workloads, "definition.workloads", "optional", false); err != nil {
		return err
	}
	profile.forbiddenWorkloads, err = stringListField(workloads, "definition.workloads", "forbidden", false)
	return err
}

func populateProfilePolicies(profile *profileView, definition map[string]any, contracts profileContracts) error {
	var err error
	if profile.bridgeRequired, err = boolFieldDefault(contracts.bridge, "definition.bridge", "required", false); err != nil {
		return err
	}
	if profile.bridgeEdgeKinds, err = stringListField(contracts.bridge, "definition.bridge", "edgeKinds", false); err != nil {
		return err
	}
	if profile.deviceRequired, err = boolFieldDefault(contracts.device, "definition.deviceEnrollment", "required", false); err != nil {
		return err
	}
	if profile.evidence, err = stringListField(definition, "definition", "evidenceScenarios", true); err != nil {
		return err
	}
	if profile.partitionPolicy, err = objectField(definition, "definition", "partitionPolicy"); err != nil {
		return err
	}
	if profile.dataAuthority, err = stringField(contracts.dataDefaults, "definition.dataDefaults", "authority"); err != nil {
		return err
	}
	if profile.cloudCopyRequiresPolicy, err = requiredBoolField(contracts.dataDefaults, "definition.dataDefaults", "cloudCopyRequiresPolicy"); err != nil {
		return err
	}
	if profile.generation, err = objectField(definition, "definition", "generation"); err != nil {
		return err
	}
	if profile.network, err = objectField(definition, "definition", "network"); err != nil {
		return err
	}
	if profile.availabilityPolicies, err = parseAvailabilityPolicies(definition); err != nil {
		return err
	}
	if profile.identityTrust, err = objectField(definition, "definition", "identityTrust"); err != nil {
		return err
	}
	profile.reachability, err = parseReachabilityContract(contracts.reachability)
	return err
}
