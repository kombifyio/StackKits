package resolvedplan

import "fmt"

func populateSpecContracts(profile *profileView, spec map[string]any, view *specView) error {
	if err := parseControlPlane(profile, spec, view); err != nil {
		return err
	}
	if err := populateSpecAccessContracts(profile, spec, view); err != nil {
		return err
	}
	if err := populateSpecPolicyContracts(profile, spec, view); err != nil {
		return err
	}
	return populateSpecWorkloadContracts(profile, spec, view)
}

func populateSpecAccessContracts(profile *profileView, spec map[string]any, view *specView) error {
	var err error
	if view.capabilities, err = objectField(spec, "spec", "capabilities"); err != nil {
		return err
	}
	if view.addons, _, err = optionalObjectField(spec, "spec", "addons"); err != nil {
		return err
	}
	if view.access, _, err = optionalObjectField(spec, "spec", "access"); err != nil {
		return err
	}
	if err := validateAccessPolicies(profile, view.access); err != nil {
		return err
	}
	if view.bridge, _, err = optionalObjectField(spec, "spec", "bridge"); err != nil {
		return err
	}
	if profile.bridgeRequired && view.bridge == nil {
		return fail(ErrProfileMismatch, "spec.bridge", "%s requires an explicit bridge contract", profile.slug)
	}
	if view.availability, err = objectField(spec, "spec", "availability"); err != nil {
		return err
	}
	view.availabilityEnabled, err = boolFieldDefault(view.availability, "spec.availability", "enabled", false)
	return err
}

func validateAccessPolicies(profile *profileView, policies map[string]any) error {
	for _, policyID := range sortedStringMapKeys(policies) {
		path := "spec.access." + policyID
		policy, err := asObject(policies[policyID], path)
		if err != nil {
			return err
		}
		exposure, err := stringField(policy, path, "exposure")
		if err != nil {
			return err
		}
		if !contains(profile.reachability.allowedAccessExposures, exposure) {
			return fail(ErrProfileMismatch, path+".exposure", "access exposure %q is not allowed by the kit reachability contract", exposure)
		}
	}
	return nil
}

func populateSpecPolicyContracts(profile *profileView, spec map[string]any, view *specView) error {
	var err error
	if view.deviceEnrollment, _, err = optionalObjectField(spec, "spec", "deviceEnrollment"); err != nil {
		return err
	}
	if profile.deviceRequired != (view.deviceEnrollment != nil) {
		return fail(ErrProfileMismatch, "spec.deviceEnrollment", "device enrollment presence does not match %s", profile.slug)
	}
	if view.partitionPolicy, err = objectField(spec, "spec", "partitionPolicy"); err != nil {
		return err
	}
	if view.backupPolicy, err = objectField(spec, "spec", "backupPolicy"); err != nil {
		return err
	}
	if view.driftPolicy, err = objectField(spec, "spec", "driftPolicy"); err != nil {
		return err
	}
	if view.notifications, _, err = optionalObjectField(spec, "spec", "notifications"); err != nil {
		return err
	}
	if view.observability, _, err = optionalObjectField(spec, "spec", "observability"); err != nil {
		return err
	}
	equal, err := jsonEqual(view.partitionPolicy, profile.partitionPolicy)
	if err != nil {
		return err
	}
	if !equal {
		return fail(ErrProfileMismatch, "spec.partitionPolicy", "partition policy must equal the selected kit definition")
	}
	return nil
}

func populateSpecWorkloadContracts(profile *profileView, spec map[string]any, view *specView) error {
	var err error
	if view.workloads, _, err = optionalObjectField(spec, "spec", "workloads"); err != nil {
		return err
	}
	if view.modules, _, err = optionalObjectField(spec, "spec", "modules"); err != nil {
		return err
	}
	if view.routes, _, err = optionalObjectField(spec, "spec", "routes"); err != nil {
		return err
	}
	if view.lanDiscovery, _, err = optionalObjectField(spec, "spec", "lanDiscovery"); err != nil {
		return err
	}
	if view.data, _, err = optionalObjectField(spec, "spec", "data"); err != nil {
		return err
	}
	if view.data == nil && profile.dataAuthority == "policy" {
		return fail(ErrProfileMismatch, "spec.data", "profile requires explicit per-workload data authority")
	}
	if view.data != nil {
		if err := validateDefinitionDataPolicy(profile, view); err != nil {
			return err
		}
	}
	return nil
}

//nolint:gocyclo // Data-policy validation is an explicit kit-specific invariant matrix and must report every invalid combination.
func validateDefinitionDataPolicy(profile *profileView, view *specView) error {
	defaultAuthority, err := stringField(view.data, "spec.data", "defaultAuthority")
	if err != nil {
		return err
	}
	wantAuthority := profile.dataAuthority
	if wantAuthority == "policy" {
		wantAuthority = "per-workload"
	}
	if defaultAuthority != wantAuthority {
		return fail(ErrProfileMismatch, "spec.data.defaultAuthority", "data authority %q does not match %s definition authority %q", defaultAuthority, profile.slug, wantAuthority)
	}
	// Cloud Kit's definition is itself the authority for native cloud data.
	// The typed copy policy below protects a Home-authoritative definition from
	// silently turning a cloud edge into a primary, replica, or future copy target.
	if !profile.cloudCopyRequiresPolicy || profile.dataAuthority != "home" {
		return nil
	}
	bindings, exists, err := optionalObjectField(view.data, "spec.data", "bindings")
	if err != nil || !exists {
		return err
	}
	for _, bindingID := range sortedStringMapKeys(bindings) {
		path := "spec.data.bindings." + bindingID
		binding, err := asObject(bindings[bindingID], path)
		if err != nil {
			return err
		}
		classes, err := stringListField(binding, path, "classes", true)
		if err != nil {
			return err
		}
		primarySiteRef, err := stringField(binding, path, "primarySiteRef")
		if err != nil {
			return err
		}
		primarySite, primaryExists := view.siteByID[primarySiteRef]
		if !primaryExists {
			return fail(ErrProfileMismatch, path+".primarySiteRef", "unknown site %q", primarySiteRef)
		}
		replicaSiteRefs, err := stringListField(binding, path, "replicaSiteRefs", false)
		if err != nil {
			return err
		}
		cloudReplica := false
		for index, replicaSiteRef := range replicaSiteRefs {
			replicaSite, replicaExists := view.siteByID[replicaSiteRef]
			if !replicaExists {
				return fail(ErrProfileMismatch, fmt.Sprintf("%s.replicaSiteRefs[%d]", path, index), "unknown site %q", replicaSiteRef)
			}
			cloudReplica = cloudReplica || replicaSite.kind == "cloud"
		}
		cloudPrimary := primarySite.kind == "cloud"
		cloudCopyAllowed, err := boolFieldDefault(binding, path, "cloudCopyAllowed", false)
		if err != nil {
			return err
		}
		if (cloudPrimary || cloudReplica) && !cloudCopyAllowed {
			return fail(ErrProfileMismatch, path+".cloudCopyAllowed", "cloud primary or replica placement requires an explicit cloud-copy opt-in")
		}
		if !cloudCopyAllowed && !cloudPrimary && !cloudReplica {
			continue
		}
		policy, policyExists, err := optionalObjectField(binding, path, "cloudCopyPolicy")
		if err != nil {
			return err
		}
		if !policyExists {
			return fail(ErrProfileMismatch, path+".cloudCopyPolicy", "cloud copy, primary, or replica placement requires a typed policy")
		}
		if _, err := stringField(policy, path+".cloudCopyPolicy", "policyRef"); err != nil {
			return err
		}
		allowedClasses, err := stringListField(policy, path+".cloudCopyPolicy", "allowedClasses", true)
		if err != nil {
			return err
		}
		for _, class := range classes {
			if !contains(allowedClasses, class) {
				return fail(ErrProfileMismatch, path+".cloudCopyPolicy.allowedClasses", "data class %q is not approved for cloud copy", class)
			}
		}
		if cloudPrimary {
			allowed, err := boolFieldDefault(policy, path+".cloudCopyPolicy", "allowPrimary", false)
			if err != nil {
				return err
			}
			if !allowed {
				return fail(ErrProfileMismatch, path+".cloudCopyPolicy.allowPrimary", "cloud primary placement is not approved")
			}
		}
		if cloudReplica {
			allowed, err := boolFieldDefault(policy, path+".cloudCopyPolicy", "allowReplicas", false)
			if err != nil {
				return err
			}
			if !allowed {
				return fail(ErrProfileMismatch, path+".cloudCopyPolicy.allowReplicas", "cloud replica placement is not approved")
			}
		}
	}
	return nil
}
