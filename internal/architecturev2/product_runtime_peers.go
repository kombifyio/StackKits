package architecturev2

import (
	"encoding/json"
	"fmt"
	"slices"

	"github.com/kombifyio/stackkits/contracts/runtimeexecutor"
	"github.com/kombifyio/stackkits/internal/engine"
)

// bindProductRuntimePeers resolves external Compose networks to exact owners
// of the same admitted Site/node channel. A network left by a previous Apply
// cannot substitute for its owner on a fresh host.
func bindProductRuntimePeers(targets []productPlannedRuntimeTarget, artifacts []runtimeexecutor.Artifact) error {
	type key struct{ channel, workload, network string }
	owners := make(map[key][]string)
	components := make([][]engine.AppModuleV3Component, len(targets))
	for i, item := range targets {
		t := item.target
		if t.WorkloadRef == "" {
			continue
		}
		module, declared, err := engine.EmbeddedAppModuleV3(t.ModuleRef)
		if err != nil {
			return fmt.Errorf("read peer networks for %q: %w", t.RequirementID, err)
		}
		if !declared {
			continue
		}
		if module.WorkloadRef != t.WorkloadRef {
			return fmt.Errorf("runtime target %q does not match the released module's workload", t.RequirementID)
		}
		components[i] = module.Components
		for network := range module.Networks {
			k := key{t.ExecutionChannelRef, t.WorkloadRef, network}
			owners[k] = append(owners[k], t.RequirementID)
		}
	}
	for i, group := range components {
		t := targets[i].target
		var deps []string
		for j := range group {
			component := &group[j]
			for _, peer := range component.Traits.PeerNetworks {
				enabled, err := runtimePeerEnabled(artifacts, t, component.EnabledBySetting, peer.SettingRef)
				if err != nil {
					return err
				}
				if !enabled {
					continue
				}
				ids := owners[key{t.ExecutionChannelRef, peer.WorkloadRef, peer.NetworkRef}]
				if len(ids) != 1 || ids[0] == t.RequirementID {
					return fmt.Errorf("runtime target %q requires one distinct owner for network %q of workload %q on its execution channel", t.RequirementID, peer.NetworkRef, peer.WorkloadRef)
				}
				deps = append(deps, ids[0])
			}
		}
		slices.Sort(deps)
		targets[i].dependsOn = slices.Compact(deps)
	}
	return nil
}

// Optional links follow the settings of the sealed plan, never the contents
// of a mutable StackSpec or a fresh inventory observation.
func runtimePeerEnabled(artifacts []runtimeexecutor.Artifact, target runtimeexecutor.RuntimeTarget, componentSetting, peerSetting string) (bool, error) {
	if componentSetting == "" && peerSetting == "" {
		return true, nil
	}
	for _, artifact := range artifacts {
		if artifact.ID != "resolved-plan" || artifact.OwnerKind != "plan" || artifact.ExecutionClass != runtimeexecutor.ArtifactExecutionClassPlan {
			continue
		}
		var plan struct {
			Workloads []struct {
				ID          string `json:"id"`
				Alternative struct {
					ModuleRef string `json:"moduleRef"`
				} `json:"alternative"`
				Settings map[string]any `json:"settings"`
			} `json:"workloads"`
		}
		if err := json.Unmarshal(artifact.Content, &plan); err != nil {
			return false, fmt.Errorf("read peer network settings for %q: %w", target.RequirementID, err)
		}
		for _, w := range plan.Workloads {
			if w.ID != target.WorkloadRef || w.Alternative.ModuleRef != target.ModuleRef {
				continue
			}
			for _, name := range []string{componentSetting, peerSetting} {
				if name == "" {
					continue
				}
				value, exists := w.Settings[name]
				enabled, ok := value.(bool)
				if exists && !ok {
					return false, fmt.Errorf("runtime target %q requires a boolean setting %q for its peer network", target.RequirementID, name)
				}
				if !enabled {
					return false, nil
				}
			}
			return true, nil
		}
	}
	return false, fmt.Errorf("runtime target %q has no matching resolved workload for its optional network", target.RequirementID)
}
