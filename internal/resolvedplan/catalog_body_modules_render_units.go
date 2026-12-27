package resolvedplan

import (
	"fmt"
	"reflect"
)

func validateResolvedRenderUnitBodies(module, contract map[string]any, kitSlug, path string) error {
	haveUnits, err := objectListField(module, path, "renderUnits")
	if err != nil {
		return err
	}
	allWantUnits, err := objectListField(contract, "catalog.modules", "renderUnits")
	if err != nil {
		return err
	}
	moduleID, err := stringField(module, path, "id")
	if err != nil {
		return err
	}
	target, err := stringField(module, path, "renderTarget")
	if err != nil {
		return err
	}
	wantUnits, _, _, err := selectExplicitModuleRenderVariant(moduleID, contract, allWantUnits, target)
	if err != nil {
		return err
	}
	haveByID, err := indexObjectsByID(haveUnits, path+".renderUnits")
	if err != nil {
		return err
	}
	wantByID, err := indexObjectsByID(wantUnits, "catalog.modules.renderUnits")
	if err != nil {
		return err
	}
	if !sameStringSet(mapKeys(haveByID), mapKeys(wantByID)) {
		return fmt.Errorf("%s.renderUnits is not the exact bound render-unit set", path)
	}
	for _, id := range mapKeys(haveByID) {
		have := haveByID[id]
		want := wantByID[id]
		unitPath := path + ".renderUnits." + id
		for _, field := range []string{"id", "kind", "rendererRef", "applyMode", "templateRef", "version", "contractHash"} {
			if !reflect.DeepEqual(have[field], want[field]) {
				return fmt.Errorf("%s.%s does not match the bound render-unit body", unitPath, field)
			}
		}
		for _, field := range []string{"publicInputRefs", "secretInputRefs", "planInputRefs", "outputs"} {
			haveList, err := stringListField(have, unitPath, field, false)
			if err != nil {
				return err
			}
			wantList, err := stringListField(want, "catalog.modules.renderUnits."+id, field, false)
			if err != nil {
				return err
			}
			if !reflect.DeepEqual(sortStringsUnique(haveList), sortStringsUnique(wantList)) {
				return fmt.Errorf("%s.%s does not match the bound render-unit body", unitPath, field)
			}
		}
		if equal, err := canonicalEqual(
			map[string]any{"inputBindings": have["inputBindings"], "secretInputBindings": have["secretInputBindings"]},
			map[string]any{"inputBindings": want["inputBindings"], "secretInputBindings": want["secretInputBindings"]},
		); err != nil {
			return err
		} else if !equal {
			return fmt.Errorf("%s input bindings do not match the bound render-unit body", unitPath)
		}
		if err := requireCatalogObjectField(have, want, unitPath, "placement"); err != nil {
			return err
		}
		if err := validateResolvedServiceEndpointBodies(have, want, unitPath); err != nil {
			return err
		}
		if err := validateResolvedRuntimeListenerBodies(have, want, kitSlug, unitPath); err != nil {
			return err
		}
		if err := validateResolvedProvidedInterfaceBodies(have, want, unitPath); err != nil {
			return err
		}
		if err := validateResolvedRequirementBodies(have, want, unitPath); err != nil {
			return err
		}
	}
	return nil
}

func validateResolvedServiceEndpointBodies(haveUnit, wantUnit map[string]any, path string) error {
	return validateResolvedIndexedBodies(
		haveUnit,
		wantUnit,
		path,
		"serviceEndpoints",
		"service endpoint",
		indexServiceEndpointBodies,
	)
}

func validateResolvedRuntimeListenerBodies(haveUnit, wantUnit map[string]any, kitSlug, path string) error {
	// The plan carries the catalog's listeners as projected for its own Kit.
	want, err := projectKitRuntimeListeners(wantUnit, "catalog.modules."+path, kitSlug)
	if err != nil {
		return err
	}
	return validateResolvedIndexedBodies(
		haveUnit,
		map[string]any{"runtimeListeners": objectMapsAsAny(want)},
		path,
		"runtimeListeners",
		"runtime listener",
		indexObjectsByID,
	)
}

func indexServiceEndpointBodies(values []map[string]any, path string) (map[string]map[string]any, error) {
	result := make(map[string]map[string]any, len(values))
	for index, value := range values {
		serviceRef, err := stringField(value, fmt.Sprintf("%s[%d]", path, index), "serviceRef")
		if err != nil {
			return nil, err
		}
		if _, duplicate := result[serviceRef]; duplicate {
			return nil, fmt.Errorf("%s duplicates serviceRef %q", path, serviceRef)
		}
		result[serviceRef] = value
	}
	return result, nil
}

func validateResolvedProvidedInterfaceBodies(haveUnit, wantUnit map[string]any, path string) error {
	return validateResolvedIndexedBodies(
		haveUnit,
		wantUnit,
		path,
		"providesInterfaces",
		"provider-interface",
		indexObjectsByID,
	)
}

type resolvedBodyIndexer func([]map[string]any, string) (map[string]map[string]any, error)

func validateResolvedIndexedBodies(
	haveUnit, wantUnit map[string]any,
	path, field, bodyKind string,
	index resolvedBodyIndexer,
) error {
	have, err := objectListOptional(haveUnit, field)
	if err != nil {
		return err
	}
	want, err := objectListOptional(wantUnit, field)
	if err != nil {
		return err
	}
	haveByKey, err := index(have, path+"."+field)
	if err != nil {
		return err
	}
	wantByKey, err := index(want, "catalog.modules.renderUnits."+field)
	if err != nil {
		return err
	}
	if !sameStringSet(mapKeys(haveByKey), mapKeys(wantByKey)) {
		return fmt.Errorf("%s.%s is not the exact bound %s set", path, field, bodyKind)
	}
	for _, key := range mapKeys(haveByKey) {
		if equal, err := canonicalEqual(haveByKey[key], wantByKey[key]); err != nil {
			return err
		} else if !equal {
			return fmt.Errorf("%s.%s.%s does not match the bound %s body", path, field, key, bodyKind)
		}
	}
	return nil
}

func validateResolvedRequirementBodies(haveUnit, wantUnit map[string]any, path string) error {
	have, err := objectListOptional(haveUnit, "requiresInterfaces")
	if err != nil {
		return err
	}
	want, err := objectListOptional(wantUnit, "requiresInterfaces")
	if err != nil {
		return err
	}
	haveByID, err := indexObjectsByID(have, path+".requiresInterfaces")
	if err != nil {
		return err
	}
	wantByID, err := indexObjectsByID(want, "catalog.modules.renderUnits.requiresInterfaces")
	if err != nil {
		return err
	}
	if !sameStringSet(mapKeys(haveByID), mapKeys(wantByID)) {
		return fmt.Errorf("%s.requiresInterfaces is not the exact bound requirement set", path)
	}
	for _, id := range mapKeys(haveByID) {
		projection, err := cloneObject(haveByID[id], false)
		if err != nil {
			return err
		}
		delete(projection, "providerBindings")
		if equal, err := canonicalEqual(projection, wantByID[id]); err != nil {
			return err
		} else if !equal {
			return fmt.Errorf("%s.requiresInterfaces.%s does not match the bound requirement body", path, id)
		}
	}
	return nil
}
