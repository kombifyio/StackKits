package architecturev2renderer

import (
	"bytes"
	"encoding/json"
	"strings"

	"github.com/kombifyio/stackkits/internal/resolvedplan"
)

// A plan may move a companion database or cache to a later version of its
// official image (resolvedplan companion_release.go). The module renderers
// only know the catalog defaults, so this file is the counterpart of
// workload_release.go: renderUnit hands every renderer the default image and
// volume targets, the bundle records the applied pins as
// workload.componentReleaseOverrides, and the generic delivery parser puts
// image and mount back on the component. A PostgreSQL volume that moves from
// /var/lib/postgresql/data to /var/lib/postgresql with major 18 is derived from
// the pin on both sides, never recorded.

// workloadCompanionRelease is the generated catalog authority of one movable
// companion.
type workloadCompanionRelease struct {
	Image         workloadReleaseImage
	VolumeTargets map[string]string
}

// WorkloadCompanionDefaults returns the catalog default pin of every companion
// database or cache of a module that may move, by component ID. It is empty
// for a module this build renders no override for.
func WorkloadCompanionDefaults(moduleRef string) map[string]WorkloadRelease {
	defaults := make(map[string]WorkloadRelease, len(workloadCompanionReleases[moduleRef]))
	for component, companion := range workloadCompanionReleases[moduleRef] {
		defaults[component] = WorkloadRelease(companion.Image)
	}
	return defaults
}

// companionOverride checks an image pin of a companion against its catalog
// default. applied is false for the default itself.
func companionOverride(moduleRef, componentID, ref, digest string) (override WorkloadReleaseOverride, applied, ok bool) {
	companion, known := workloadCompanionReleases[moduleRef][componentID]
	if !known {
		return WorkloadReleaseOverride{}, false, false
	}
	if ref == companion.Image.Ref && digest == companion.Image.Digest {
		return WorkloadReleaseOverride{}, false, true
	}
	separator := strings.LastIndex(ref, ":")
	if separator <= strings.LastIndex(ref, "/") {
		return WorkloadReleaseOverride{}, false, false
	}
	override = WorkloadReleaseOverride{Release: ref[separator+1:], Ref: ref, Digest: digest}
	state, err := resolvedplan.EvaluateCompanionRelease(companion.Image.Ref, resolvedplan.CompanionReleaseOverride{Version: override.Release, Ref: ref, Digest: digest})
	return override, true, err == nil && state == resolvedplan.ComponentReleaseApplied
}

// companionReleaseUnit returns the unit a module renderer receives with every
// companion at its catalog default, and the overrides it took off. A unit
// without one is returned unchanged.
func companionReleaseUnit(unit RenderUnit) (RenderUnit, map[string]WorkloadReleaseOverride, error) {
	if len(workloadCompanionReleases[unit.moduleID]) == 0 || len(unit.runtimeComponentsJSON) == 0 {
		return unit, nil, nil
	}
	path := "resolvedPlan.modules." + unit.moduleID + ".renderUnits." + unit.id + ".runtime.components"
	decoder := json.NewDecoder(bytes.NewReader(unit.runtimeComponentsJSON))
	decoder.UseNumber()
	var components []map[string]any
	if err := decoder.Decode(&components); err != nil {
		return RenderUnit{}, nil, wrap(ErrInvalidPlan, path, "decode component graph", err)
	}
	overrides := map[string]WorkloadReleaseOverride{}
	for _, component := range components {
		id, _ := component["id"].(string)
		companion, known := workloadCompanionReleases[unit.moduleID][id]
		if !known {
			continue
		}
		image, _ := component["image"].(map[string]any)
		ref, _ := image["ref"].(string)
		digest, _ := image["digest"].(string)
		override, applied, ok := companionOverride(unit.moduleID, id, ref, digest)
		if !ok {
			return RenderUnit{}, nil, fail(ErrInvalidPlan, path, "image %s of %s is neither the catalog default nor a later version of %s", ref, id, companion.Image.Ref)
		}
		if !applied {
			continue
		}
		volumes, _ := component["volumes"].([]any)
		for _, raw := range volumes {
			volume, _ := raw.(map[string]any)
			volumeID, _ := volume["id"].(string)
			declared, found := companion.VolumeTargets[volumeID]
			if !found || volume["target"] != resolvedplan.CompanionVolumeTarget(ref, declared) {
				return RenderUnit{}, nil, fail(ErrInvalidPlan, path, "volume %q of %s does not mount where %s keeps its data", volumeID, id, ref)
			}
			volume["target"] = declared
		}
		component["image"] = map[string]any{"ref": companion.Image.Ref, "digest": companion.Image.Digest}
		overrides[id] = override
	}
	if len(overrides) == 0 {
		return unit, nil, nil
	}
	encoded, err := json.Marshal(components)
	if err != nil {
		return RenderUnit{}, nil, wrap(ErrRendererFailure, path, "encode default component graph", err)
	}
	normalized := unit
	normalized.runtimeComponentsJSON = encoded
	return normalized, overrides, nil
}

// withCompanionReleaseOverrides records the applied overrides in the one
// workload bundle a module renderer produced. A module that delivers no such
// bundle at the default pins fails closed instead of running the default.
func withCompanionReleaseOverrides(unit RenderUnit, overrides map[string]WorkloadReleaseOverride, outputs []UnitOutput) ([]UnitOutput, error) {
	path := "resolvedPlan.modules." + unit.moduleID + ".renderUnits." + unit.id + ".outputs"
	recorded := 0
	result := make([]UnitOutput, len(outputs))
	for index, output := range outputs {
		result[index] = output
		var bundle selectedPaaSWorkloadBundle
		if decodeStrict(output.Bytes, &bundle) != nil || bundle.Workload.ModuleRef != unit.moduleID {
			continue
		}
		canonical, err := json.Marshal(bundle)
		if err != nil || !bytes.Equal(append(canonical, '\n'), output.Bytes) {
			return nil, fail(ErrRendererFailure, path, "workload bundle %q is not in canonical form for a companion release", output.Ref)
		}
		atDefault := 0
		for _, component := range bundle.Components {
			if _, moved := overrides[component.ID]; !moved {
				continue
			}
			companion := workloadCompanionReleases[unit.moduleID][component.ID]
			if component.Image.Ref != companion.Image.Ref || component.Image.Digest != companion.Image.Digest || component.ID == bundle.Workload.EntryComponent {
				return nil, fail(ErrRendererFailure, path, "workload bundle %q does not render the catalog default of %s", output.Ref, component.ID)
			}
			atDefault++
		}
		if atDefault != len(overrides) || len(bundle.Workload.ComponentReleaseOverrides) != 0 {
			return nil, fail(ErrRendererFailure, path, "workload bundle %q does not render every companion with its own release", output.Ref)
		}
		recorded++
		bundle.Workload.ComponentReleaseOverrides = overrides
		data, err := json.Marshal(bundle)
		if err != nil {
			return nil, wrap(ErrRendererFailure, path, "marshal workload bundle companion releases", err)
		}
		result[index] = UnitOutput{Ref: output.Ref, Bytes: append(data, '\n')}
	}
	if recorded != 1 {
		return nil, fail(ErrRendererFailure, path, "module %s delivers no single workload bundle for its companion releases", unit.moduleID)
	}
	return result, nil
}

// checkWorkloadCompanionOverride checks one recorded companion pin against the
// generated catalog authority and the default image it replaces.
func checkWorkloadCompanionOverride(moduleRef, entryComponent, componentID, imageRef, imageDigest string, recorded WorkloadReleaseOverride, path string) error {
	companion, known := workloadCompanionReleases[moduleRef][componentID]
	override, later, ok := companionOverride(moduleRef, componentID, recorded.Ref, recorded.Digest)
	if !known || !ok || !later || override != recorded || componentID == entryComponent {
		return fail(ErrInvalidPlan, path, "release of %s is not a later version of its official image", componentID)
	}
	if imageRef != companion.Image.Ref || imageDigest != companion.Image.Digest {
		return fail(ErrInvalidPlan, path, "image of %s differs from the catalog default the release replaces", componentID)
	}
	return nil
}

// applySelectedPaaSCompanionOverrides puts a bundle's recorded companion pins
// on the components of a module-specific SelectedPaaS descriptor, which
// carries no volumes.
func applySelectedPaaSCompanionOverrides(moduleRef, entryComponent string, components []SelectedPaaSWorkloadComponentDescriptor, overrides map[string]WorkloadReleaseOverride, path string) error {
	applied := 0
	for index := range components {
		component := &components[index]
		recorded, moved := overrides[component.ID]
		if !moved {
			continue
		}
		if err := checkWorkloadCompanionOverride(moduleRef, entryComponent, component.ID, component.ImageRef, component.ImageDigest, recorded, path); err != nil {
			return err
		}
		component.ImageRef, component.ImageDigest = recorded.Ref, recorded.Digest
		applied++
	}
	if applied != len(overrides) {
		return fail(ErrInvalidPlan, path, "names a component the bundle does not carry")
	}
	return nil
}

// applyWorkloadCompanionOverrides puts a bundle's recorded companion pins on
// their components after checking them against the generated catalog authority.
func applyWorkloadCompanionOverrides(descriptor *ApplicationDeliveryBundleDescriptor, overrides map[string]WorkloadReleaseOverride, path string) error {
	applied := 0
	for index := range descriptor.Components {
		component := &descriptor.Components[index]
		recorded, moved := overrides[component.ID]
		if !moved {
			continue
		}
		if err := checkWorkloadCompanionOverride(descriptor.ModuleRef, descriptor.EntryComponent, component.ID, component.ImageRef, component.ImageDigest, recorded, path); err != nil {
			return err
		}
		component.ImageRef, component.ImageDigest = recorded.Ref, recorded.Digest
		volumes := append([]ApplicationDeliveryVolumeDescriptor(nil), component.Volumes...)
		for volume := range volumes {
			volumes[volume].Target = resolvedplan.CompanionVolumeTarget(recorded.Ref, volumes[volume].Target)
		}
		component.Volumes = volumes
		applied++
	}
	if applied != len(overrides) {
		return fail(ErrInvalidPlan, path, "names a component the bundle does not carry")
	}
	return nil
}
