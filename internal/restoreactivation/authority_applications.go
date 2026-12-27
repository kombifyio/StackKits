package restoreactivation

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"slices"
	"sort"

	"github.com/kombifyio/stackkits/internal/localbackuppolicy"
)

type standaloneComposeApplicationBinding struct {
	WorkloadRef       string
	BundleWorkloadRef string
	ModuleRef         string
	SiteRef           string
	NodeRef           string
	Runtime           ComposeRuntime
	Volumes           []Volume
	Custody           StandaloneComposeRuntimeCustody
}

// deriveStandaloneComposeApplications selects only the local adapter rows
// whose CUE-owned lifecycle projection explicitly advertises backup/restore.
// Coolify and any unknown delivery remain outside this authority.
func deriveStandaloneComposeApplications(
	workspaceRoot string,
	plan map[string]any,
	operationID string,
) ([]ComposeRuntime, []Volume, error) {
	bindings, err := deriveStandaloneComposeApplicationBindings(workspaceRoot, plan, operationID)
	if err != nil {
		return nil, nil, err
	}
	runtimes := make([]ComposeRuntime, 0, len(bindings))
	volumes := make([]Volume, 0)
	for _, binding := range bindings {
		runtimes = append(runtimes, binding.Runtime)
		volumes = append(volumes, binding.Volumes...)
	}
	sort.Slice(volumes, func(i, j int) bool { return volumes[i].LiveName < volumes[j].LiveName })
	return runtimes, volumes, nil
}

func deriveStandaloneComposeApplicationBindings(
	workspaceRoot string,
	plan map[string]any,
	operationID string,
) ([]standaloneComposeApplicationBinding, error) {
	expectedRuntimes, err := deriveStandaloneComposeRuntimeContracts(plan)
	if err != nil {
		return nil, err
	}
	lifecycles, err := array(plan, "applicationLifecycles")
	if err != nil {
		return nil, errors.New("restoreactivation: Application lifecycle authority is absent")
	}
	supported := make(map[string]struct{}, len(lifecycles))
	for _, raw := range lifecycles {
		lifecycle, ok := raw.(map[string]any)
		if !ok {
			return nil, errors.New("restoreactivation: Application lifecycle is not an object")
		}
		delivery, deliveryErr := object(lifecycle, "delivery")
		if deliveryErr != nil || text(delivery, "kind") != "application-adapter" ||
			text(delivery, "adapterRef") != "standalone-compose" {
			continue
		}
		capabilities, capabilityErr := object(delivery, "capabilities")
		if capabilityErr != nil || capabilities["backupRestore"] != true {
			continue
		}
		workloadRef := text(lifecycle, "workloadRef")
		if !portableNamePattern.MatchString(workloadRef) {
			return nil, errors.New("restoreactivation: standalone Application lifecycle identity is invalid")
		}
		if _, duplicate := supported[workloadRef]; duplicate {
			return nil, errors.New("restoreactivation: standalone Application lifecycle identity is ambiguous")
		}
		supported[workloadRef] = struct{}{}
	}

	workloads, err := array(plan, "workloads")
	if err != nil {
		return nil, errors.New("restoreactivation: plan workloads are absent")
	}
	bindings := make([]standaloneComposeApplicationBinding, 0, len(supported))
	seenSupported := make(map[string]struct{}, len(supported))
	operationHash := sha256.Sum256([]byte(operationID))
	rollbackSuffix := "-rollback-" + hex.EncodeToString(operationHash[:8])
	for _, raw := range workloads {
		workload, ok := raw.(map[string]any)
		if !ok || text(workload, "kind") != "application" {
			continue
		}
		workloadRef := text(workload, "id")
		alternative, alternativeErr := object(workload, "alternative")
		if alternativeErr != nil {
			continue
		}
		runtimeContract, runtimeErr := object(alternative, "runtime")
		if runtimeErr != nil || text(runtimeContract, "delivery") != "application-adapter" {
			continue
		}
		adapter, adapterErr := object(runtimeContract, "adapter")
		if adapterErr != nil || text(adapter, "id") != "standalone-compose" {
			continue
		}
		if _, admitted := supported[workloadRef]; !admitted {
			// A workload without backup-enabled storage holds nothing to
			// restore; any backup-enabled volume still fails closed.
			if !holdsBackupEnabledStorage(plan, alternative) {
				continue
			}
			return nil, fmt.Errorf("restoreactivation: standalone Application %q lacks explicit backup/restore capability", workloadRef)
		}
		seenSupported[workloadRef] = struct{}{}
		nodeRefs, nodeErr := stringArray(workload, "nodeRefs")
		if nodeErr != nil || len(nodeRefs) != 1 || !portableNamePattern.MatchString(nodeRefs[0]) {
			return nil, fmt.Errorf("restoreactivation: standalone Application %q must bind one exact local node", workloadRef)
		}
		project := "stackkit-" + workloadRef + "-" + nodeRefs[0]
		infrastructure, infrastructureErr := object(alternative, "infrastructure")
		if infrastructureErr != nil {
			return nil, fmt.Errorf("restoreactivation: standalone Application %q has no storage authority", workloadRef)
		}
		storage, storageErr := object(infrastructure, "storageAllocation")
		if storageErr != nil {
			return nil, fmt.Errorf("restoreactivation: standalone Application %q has no storage allocation", workloadRef)
		}
		allocations, allocationErr := array(storage, "allocations")
		if allocationErr != nil || len(allocations) == 0 {
			return nil, fmt.Errorf("restoreactivation: standalone Application %q storage allocation is empty", workloadRef)
		}
		expectedRuntime, exists := expectedRuntimes[project]
		if !exists {
			return nil, fmt.Errorf("restoreactivation: standalone Application %q has no CUE-owned runtime graph", workloadRef)
		}
		optional, optionalErr := optionalComponentVolumes(plan, text(alternative, "moduleRef"))
		if optionalErr != nil {
			return nil, fmt.Errorf("restoreactivation: standalone Application %q: %w", workloadRef, optionalErr)
		}
		runs := func(componentRef string) bool {
			return slices.ContainsFunc(expectedRuntime.Components, func(component localbackuppolicy.ApplicationRuntimeComponent) bool {
				return component.ComponentRef == componentRef
			})
		}
		applicationVolumes := make([]Volume, 0, len(allocations))
		allLogical := make([]string, 0, len(allocations))
		backupCount := 0
		for _, rawAllocation := range allocations {
			allocation, valid := rawAllocation.(map[string]any)
			if !valid {
				return nil, errors.New("restoreactivation: standalone Application storage allocation is invalid")
			}
			componentRef, volumeRef := text(allocation, "componentRef"), text(allocation, "volumeRef")
			logicalName := componentRef + "-" + volumeRef
			if !portableNamePattern.MatchString(componentRef) || !portableNamePattern.MatchString(volumeRef) ||
				!portableNamePattern.MatchString(logicalName) {
				return nil, errors.New("restoreactivation: standalone Application volume identity is invalid")
			}
			// The allocation lists the storage of every part of the application.
			// An optional part that the home does not run has none.
			if _, gated := optional[componentRef]; gated && !runs(componentRef) {
				continue
			}
			allLogical = append(allLogical, logicalName)
			backup, _ := allocation["backup"].(bool)
			if !backup {
				continue
			}
			if text(allocation, "class") != "persistent" {
				return nil, errors.New("restoreactivation: backup-enabled standalone Application volume is not persistent")
			}
			liveName := project + "_" + logicalName
			volume := Volume{
				ComponentRef: componentRef, LogicalName: logicalName, ComposeProject: project,
				LiveName: liveName, RollbackName: liveName + rollbackSuffix,
			}
			applicationVolumes = append(applicationVolumes, volume)
			backupCount++
		}
		if backupCount == 0 {
			return nil, fmt.Errorf("restoreactivation: standalone Application %q has no backup-enabled volume", workloadRef)
		}
		for componentRef, names := range optional {
			if !runs(componentRef) {
				continue
			}
			for _, name := range names {
				if !slices.Contains(allLogical, name) {
					allLogical = append(allLogical, name)
				}
			}
		}
		custody, custodyErr := bindStandaloneComposeCustody(workspaceRoot, project, allLogical, expectedRuntime)
		if custodyErr != nil {
			return nil, fmt.Errorf("restoreactivation: bind standalone Application %q runtime custody: %w", workloadRef, custodyErr)
		}
		bindings = append(bindings, standaloneComposeApplicationBinding{
			WorkloadRef: workloadRef, BundleWorkloadRef: text(alternative, "id"),
			ModuleRef: text(alternative, "moduleRef"), SiteRef: expectedRuntime.SiteRef,
			NodeRef: expectedRuntime.NodeRef,
			Runtime: custody.Runtime, Volumes: applicationVolumes, Custody: custody,
		})
	}
	if len(seenSupported) != len(supported) {
		return nil, errors.New("restoreactivation: standalone backup/restore lifecycle has no exact selected workload")
	}
	sort.Slice(bindings, func(i, j int) bool { return bindings[i].Runtime.Project < bindings[j].Runtime.Project })
	return bindings, nil
}
