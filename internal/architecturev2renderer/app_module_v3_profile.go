package architecturev2renderer

import (
	"encoding/json"
	"slices"

	"github.com/kombifyio/stackkits/internal/engine"
	"github.com/kombifyio/stackkits/internal/resolvedplan"
)

const profileBundleFormat = "workload-bundle/v3"

// A profile is a single module budget. The compiler supplies its exact
// binding, never individual resource overrides. The graph still verifies
// every component before materialization and after reading the bundle.
func profiledAppModuleApplication(base governedWorkload, module engine.AppModuleV3, expected []selectedPaaSRuntimeComponent) (Application, error) {
	index := slices.IndexFunc(module.Components, func(c engine.AppModuleV3Component) bool {
		return c.ResourcesFromComputeProfile
	})
	if index < 0 || expected[index].Resources == nil {
		return Application{}, fail(ErrInvalidPlan, module.ModuleRef+".resources", "a profiled component requires declared default resources")
	}
	owner := expected[index]
	profiles, err := resolvedplan.ModuleComputeProfileHashes(module.ModuleRef, owner.ID, module.Catalog.ComputeProfiles)
	if err != nil {
		return Application{}, wrap(ErrInvalidPlan, module.ModuleRef+".catalog.computeProfiles", "bind component profiles", err)
	}
	w := base
	w.components = func(components []selectedPaaSRuntimeComponent, path string) error {
		// The catalog graph may omit the CPU ceiling supplied by the
		// compiler binding. The declared memory defaults must still match.
		for i, component := range components {
			if component.ID == owner.ID && component.Resources != nil && component.Resources.CPUs == 0 {
				components = slices.Clone(components)
				limits := *component.Resources
				limits.CPUs = owner.Resources.CPUs
				components[i].Resources = &limits
				break
			}
		}
		return base.components(components, path)
	}
	w.materialize = func(unit RenderUnit, inputs governedWorkloadInputs, bundle *selectedPaaSWorkloadBundle, path string) error {
		if err := base.materialize(unit, inputs, bundle, path); err != nil {
			return err
		}
		limits, _, err := catalogProfileLimits(inputs.computeProfile, module.ModuleRef, profiles, nil)
		if err != nil {
			return wrap(ErrInvalidPlan, path+".inputs.compute-profile", "compute selected limits", err)
		}
		for i := range bundle.Components {
			if bundle.Components[i].ID == owner.ID {
				bundle.Components[i].Resources = limits
				bundle.ComputeProfile = inputs.computeProfile
				return nil
			}
		}
		return fail(ErrInvalidPlan, path+".runtime.components", "missing profile consumer %q", owner.ID)
	}
	w.rendered = func(bundle *selectedPaaSWorkloadBundle, components []selectedPaaSRuntimeComponent, path string) error {
		limits, _, err := catalogProfileLimits(bundle.ComputeProfile, module.ModuleRef, profiles, module.Catalog.RetainedProfileHashes)
		if err != nil {
			return wrap(ErrInvalidPlan, path+".computeProfile", "validate selected limits", err)
		}
		for i := range components {
			if components[i].ID != owner.ID {
				continue
			}
			if got := components[i].Resources; got == nil || *got != *limits {
				return fail(ErrInvalidPlan, path+".components."+owner.ID+".resources", "limits differ from the selected profile")
			}
			// Only the parser's comparison copy returns to the declaration.
			defaults := *owner.Resources
			components[i].Resources = &defaults
			bundle.ComputeProfile = nil
			return base.rendered(bundle, components, path)
		}
		return fail(ErrInvalidPlan, path+".components", "missing profile consumer %q", owner.ID)
	}
	app := governedApplication(w)
	app.profiledBundle = true
	if module.ModuleRef == mosquittoWorkloadModuleID {
		app.parse = withRetainedMosquittoBundles(base, owner, module.Catalog.RetainedProfileHashes, app.parse)
	}
	if module.ModuleRef == adguardHomeWorkloadModuleID {
		app.parse = withRetainedAdguardHomeV2(base, owner, app.parse)
	}
	return app, nil
}

// Network settings are opt-in. A missing setting never enables a peer.
// The closed plan graph already proved the full ordered list of rights.
func materializeAppModulePeers(module engine.AppModuleV3, component *selectedPaaSRuntimeComponent, values map[string]json.RawMessage, path string) error {
	if len(component.PeerNetworks) == 0 {
		return nil
	}
	index := slices.IndexFunc(module.Components, func(c engine.AppModuleV3Component) bool { return c.ID == component.ID })
	if index < 0 || len(module.Components[index].Traits.PeerNetworks) != len(component.PeerNetworks) {
		return fail(ErrInvalidPlan, path, "peer networks differ from their declaration")
	}
	declared := module.Components[index].Traits.PeerNetworks
	peers := component.PeerNetworks
	component.PeerNetworks = nil
	for i, peer := range declared {
		if peer.SettingRef != "" {
			raw, ok := values[peer.SettingRef]
			if !ok {
				continue
			}
			var enabled *bool
			if err := json.Unmarshal(raw, &enabled); err != nil || enabled == nil {
				return fail(ErrInvalidPlan, path+"."+peer.SettingRef, "expected a boolean peer choice")
			}
			if !*enabled {
				continue
			}
		}
		component.PeerNetworks = append(component.PeerNetworks, peers[i])
	}
	return nil
}

func restoreAppModulePeers(declared engine.AppModuleV3Component, got *selectedPaaSRuntimeComponent, expected selectedPaaSRuntimeComponent, choices map[string]bool, path string) error {
	if !matchesAppModulePeers(declared, got.PeerNetworks, choices) {
		return fail(ErrInvalidPlan, path+"."+got.ID+".peerNetworks", "networks differ from the permitted choices")
	}
	for _, listener := range expected.LANListeners {
		if !sameNetworkChoice(choices, listener.SettingRef, slices.Contains(got.LANListeners, listener)) {
			return fail(ErrInvalidPlan, path+"."+got.ID+".lanListeners", "listeners differ from the permitted choices")
		}
	}
	got.PeerNetworks = slices.Clone(expected.PeerNetworks)
	return nil
}

// One setting denotes one decision across the entire component graph.
func sameNetworkChoice(choices map[string]bool, setting string, present bool) bool {
	if setting == "" {
		return present
	}
	if earlier, known := choices[setting]; known {
		return earlier == present
	}
	choices[setting] = present
	return true
}

// Only the ordered subset selected by whole boolean choices is valid.
// Unconditional peers cannot be removed or replaced by an optional peer.
func matchesAppModulePeers(declared engine.AppModuleV3Component, actual []selectedPaaSPeerNetwork, choices map[string]bool) bool {
	for _, peer := range declared.Traits.PeerNetworks {
		want := selectedPaaSPeerNetwork{WorkloadRef: peer.WorkloadRef, NetworkRef: peer.NetworkRef}
		present := len(actual) > 0 && actual[0] == want
		if !sameNetworkChoice(choices, peer.SettingRef, present) {
			return false
		}
		if present {
			actual = actual[1:]
		}
	}
	return len(actual) == 0
}
