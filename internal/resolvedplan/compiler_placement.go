package resolvedplan

func buildPlacement(workloads []any) ([]any, error) {
	if len(workloads) == 0 {
		return []any{}, nil
	}
	result := make([]any, 0, len(workloads))
	for _, rawWorkload := range workloads {
		workload, err := asObject(rawWorkload, "workloads")
		if err != nil {
			return nil, err
		}
		id, err := stringField(workload, "workloads", "id")
		if err != nil {
			return nil, err
		}
		siteRefs, err := stringListField(workload, "workloads."+id, "siteRefs", true)
		if err != nil {
			return nil, err
		}
		nodeRefs, err := stringListField(workload, "workloads."+id, "nodeRefs", true)
		if err != nil {
			return nil, err
		}
		result = append(result, map[string]any{
			"workloadRef": id, "siteRefs": stringSliceAny(siteRefs),
			"nodeRefs": stringSliceAny(nodeRefs),
			"reason":   "matched explicit site, node, and role constraints",
		})
	}
	return result, nil
}

func (c *Compiler) buildData(profile *profileView, spec *specView, resolved *resolution) (map[string]any, error) {
	data := map[string]any{"defaultAuthority": profile.dataAuthority}
	var err error
	if spec.data != nil {
		data, err = cloneObject(spec.data, true)
		if err != nil {
			return nil, err
		}
	}
	bindings, _, err := optionalObjectField(data, "resolvedPlan.data", "bindings")
	if err != nil {
		return nil, err
	}
	if bindings == nil {
		bindings = map[string]any{}
	}
	defaultAuthority, err := stringField(data, "resolvedPlan.data", "defaultAuthority")
	if err != nil {
		return nil, err
	}
	for _, workloadID := range resolved.workloadIDs {
		workload := resolved.workloads[workloadID]
		bindingRef, err := c.workloadDataBindingRef(workload)
		if err != nil {
			return nil, err
		}
		if bindingRef == "" {
			continue
		}
		if existing, exists := bindings[bindingRef]; exists {
			if err := requireCloudSitesBoundByData(spec, workload, bindingRef, existing); err != nil {
				return nil, err
			}
			continue
		}
		if defaultAuthority == "per-workload" {
			return nil, fail(ErrInvalidInput, "spec.data.bindings."+bindingRef, "data-bearing workload %q requires an explicit binding", workloadID)
		}
		var authoritySites []string
		for _, site := range spec.sites {
			if site.kind == defaultAuthority && contains(workload.siteRefs, site.id) {
				authoritySites = append(authoritySites, site.id)
			}
		}
		if len(authoritySites) != 1 {
			return nil, fail(ErrInvalidInput, "spec.data.bindings."+bindingRef, "data-bearing workload %q needs one explicit primary site; default authority %q matched %d workload sites", workloadID, defaultAuthority, len(authoritySites))
		}
		classes, err := stringListField(workload.contract, "catalog.workloads."+workloadID, "dataClasses", true)
		if err != nil {
			return nil, err
		}
		binding := map[string]any{
			"classes": stringSliceAny(classes), "primarySiteRef": authoritySites[0],
			"replicaSiteRefs": []any{}, "cloudCopyAllowed": false,
		}
		if err := requireCloudSitesBoundByData(spec, workload, bindingRef, binding); err != nil {
			return nil, err
		}
		bindings[bindingRef] = binding
	}
	for _, workloadID := range resolved.workloadIDs {
		workload := resolved.workloads[workloadID]
		if err := requireNoSecretOnCloudMember(workloadID, workload.moduleID, workload.siteRefs, spec, c.catalog); err != nil {
			return nil, err
		}
	}
	data["bindings"] = bindings
	return data, nil
}

// requireCloudSitesBoundByData refuses a data-bearing workload whose resolved
// placement reaches a cloud site that its data binding does not name as the
// primary or a replica site. Only a named site is subject to the binding's
// cloud-copy policy (the person's consent), so an unnamed cloud site would hold
// the data without it, whoever wrote the placement.
func requireCloudSitesBoundByData(spec *specView, workload *resolvedWorkloadSelection, bindingRef string, rawBinding any) error {
	path := "spec.data.bindings." + bindingRef
	binding, err := asObject(rawBinding, path)
	if err != nil {
		return err
	}
	primary, err := stringField(binding, path, "primarySiteRef")
	if err != nil {
		return err
	}
	replicas, err := stringListField(binding, path, "replicaSiteRefs", false)
	if err != nil {
		return err
	}
	for _, site := range spec.sites {
		if site.kind != "cloud" || !contains(workload.siteRefs, site.id) || site.id == primary || contains(replicas, site.id) {
			continue
		}
		return fail(ErrProfileMismatch, path, "data-bearing workload %q is placed on cloud site %q, which its data binding does not name; a cloud placement requires the binding's cloud-copy consent", workload.id, site.id)
	}
	return nil
}

func (c *Compiler) workloadDataBindingRef(workload *resolvedWorkloadSelection) (string, error) {
	// External instances retain data under their authenticated runtime owner.
	// They must never acquire a local StackKits volume or proxy-origin binding.
	module := c.catalog.modules[workload.moduleID]
	runtime, err := objectField(module, "catalog.modules."+workload.moduleID, "runtime")
	if err != nil {
		return "", err
	}
	if runtime["kind"] == "external" {
		settings, err := objectField(runtime, "catalog.modules."+workload.moduleID+".runtime", "settings")
		if err != nil {
			return "", err
		}
		if settings["dataCustody"] != "external-instance-owner" {
			return "", fail(ErrContractConflict, "catalog.modules."+workload.moduleID, "external application requires explicit instance data custody")
		}
		return "", nil
	}
	dataClasses, err := stringListField(workload.contract, "catalog.workloads."+workload.id, "dataClasses", true)
	if err != nil {
		return "", err
	}
	if len(dataClasses) == 0 {
		return "", nil
	}
	infrastructure, exists, err := optionalObjectField(workload.alternative, "catalog.workloads."+workload.id+".alternative", "infrastructure")
	if err != nil {
		return "", err
	}
	if exists {
		dataBinding, err := objectField(infrastructure, "catalog.workloads."+workload.id+".alternative.infrastructure", "dataBinding")
		if err != nil {
			return "", err
		}
		return stringField(dataBinding, "catalog.workloads."+workload.id+".alternative.infrastructure.dataBinding", "bindingRef")
	}
	return c.legacyWorkloadDataBindingRef(workload)
}

func (c *Compiler) legacyWorkloadDataBindingRef(workload *resolvedWorkloadSelection) (string, error) {
	route, err := objectField(workload.alternative, "catalog.workloads."+workload.id+".alternative", "route")
	if err != nil {
		return "", err
	}
	serviceRef, err := stringField(route, "catalog.workloads."+workload.id+".alternative.route", "serviceRef")
	if err != nil {
		return "", err
	}
	healthRef, err := stringField(route, "catalog.workloads."+workload.id+".alternative.route", "healthRef")
	if err != nil {
		return "", err
	}
	module := c.catalog.modules[workload.moduleID]
	units, err := objectListField(module, "catalog.modules."+workload.moduleID, "renderUnits")
	if err != nil {
		return "", err
	}
	for _, unit := range units {
		endpoints, err := objectListOptional(unit, "serviceEndpoints")
		if err != nil {
			return "", err
		}
		for _, endpoint := range endpoints {
			candidateService, err := stringField(endpoint, "catalog.modules."+workload.moduleID+".serviceEndpoints", "serviceRef")
			if err != nil {
				return "", err
			}
			candidateHealth, err := stringField(endpoint, "catalog.modules."+workload.moduleID+".serviceEndpoints", "healthRef")
			if err != nil {
				return "", err
			}
			if candidateService != serviceRef || candidateHealth != healthRef {
				continue
			}
			endpointData, exists, err := optionalObjectField(endpoint, "catalog.modules."+workload.moduleID+".serviceEndpoints", "data")
			if err != nil || !exists {
				return "", err
			}
			return stringField(endpointData, "catalog.modules."+workload.moduleID+".serviceEndpoints.data", "bindingRef")
		}
	}
	return "", fail(ErrContractConflict, "catalog.workloads."+workload.id+".alternative.route", "selected route has no exact module service endpoint")
}
