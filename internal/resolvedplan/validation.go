package resolvedplan

import "bytes"

func validateInputs(input Input) (*profileView, *specView, error) {
	definition := map[string]any(input.Definition)
	spec := map[string]any(input.Spec)
	inventory := map[string]any(input.Inventory)
	if len(definition) == 0 || len(spec) == 0 || len(inventory) == 0 {
		return nil, nil, fail(ErrInvalidInput, "input", "definition, spec, and inventory are required")
	}
	for _, document := range []struct {
		path  string
		value map[string]any
	}{{"definition", definition}, {"spec", spec}, {"inventory", inventory}} {
		if err := validateSecretReferences(document.value, document.path, ""); err != nil {
			return nil, nil, err
		}
	}

	definitionAPI, err := requireArchitectureDiscriminator(definition, "definition", "KitDefinition")
	if err != nil {
		return nil, nil, err
	}
	_, err = requireArchitectureDiscriminator(spec, "spec", "StackSpec")
	if err != nil {
		return nil, nil, err
	}
	// A v2alpha1 Definition remains a valid legacy authority for a v2alpha2
	// forward spec. The spec version alone selects the native/compatibility
	// boundary; unknown or mixed future versions fail closed here.
	if definitionAPI != architectureAPIVersionV2Alpha1 && definitionAPI != architectureAPIVersionV2Alpha2 {
		return nil, nil, fail(ErrInvalidInput, "definition.apiVersion", "unsupported architecture API version %q", definitionAPI)
	}
	schemaVersion, err := stringField(inventory, "inventory", "schemaVersion")
	if err != nil {
		return nil, nil, err
	}
	if schemaVersion != "stackkit.inventory/v1" {
		return nil, nil, fail(ErrInvalidInput, "inventory.schemaVersion", "unsupported schema %q", schemaVersion)
	}

	profile, err := parseProfile(definition)
	if err != nil {
		return nil, nil, err
	}
	view, err := parseSpec(profile, definition, spec, inventory)
	if err != nil {
		return nil, nil, err
	}
	return profile, view, nil
}

const (
	architectureAPIVersionV2Alpha1 = "stackkit/v2alpha1"
	architectureAPIVersionV2Alpha2 = "stackkit/v2alpha2"
)

func requireArchitectureDiscriminator(object map[string]any, path, kind string) (string, error) {
	apiVersion, err := stringField(object, path, "apiVersion")
	if err != nil {
		return "", err
	}
	actualKind, err := stringField(object, path, "kind")
	if err != nil {
		return "", err
	}
	if apiVersion != architectureAPIVersionV2Alpha1 && apiVersion != architectureAPIVersionV2Alpha2 {
		return "", fail(ErrInvalidInput, path+".apiVersion", "unsupported architecture API version %q", apiVersion)
	}
	if actualKind != kind {
		return "", fail(ErrInvalidInput, path+".kind", "expected kind %q, got %q", kind, actualKind)
	}
	return apiVersion, nil
}

func requireDiscriminator(object map[string]any, path, apiVersion, kind string) error {
	actualAPI, err := stringField(object, path, "apiVersion")
	if err != nil {
		return err
	}
	actualKind, err := stringField(object, path, "kind")
	if err != nil {
		return err
	}
	if actualAPI != apiVersion || actualKind != kind {
		return fail(ErrInvalidInput, path, "expected %s %s, got %s %s", apiVersion, kind, actualAPI, actualKind)
	}
	return nil
}

func jsonEqual(left, right any) (bool, error) {
	leftJSON, err := canonicalJSON(left, false)
	if err != nil {
		return false, err
	}
	rightJSON, err := canonicalJSON(right, false)
	if err != nil {
		return false, err
	}
	return bytes.Equal(leftJSON, rightJSON), nil
}
