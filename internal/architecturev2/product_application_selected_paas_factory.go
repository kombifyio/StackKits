package architecturev2

import (
	"errors"
	"fmt"
	"strings"

	"github.com/kombifyio/stackkits/contracts/runtimeexecutor"
	"github.com/kombifyio/stackkits/internal/architecturev2renderer"
	"github.com/kombifyio/stackkits/internal/runtimeexecutor/nativehost"
)

type productApplicationSelectedPaaSFactory struct {
	application             architecturev2renderer.Application
	runtimeVersion          string
	runtimeAdapterRef       string
	runtimeAdapterModuleRef string
	operations              nativehost.SelectedPaaSWorkloadOperations
}

// NewProductApplicationRegistrations binds every admitted application to one
// explicitly selected application adapter implementation.
func NewProductApplicationRegistrations(runtimeVersion, runtimeAdapterRef, runtimeAdapterModuleRef string, operations nativehost.SelectedPaaSWorkloadOperations) ([]ProductRuntimeOwnerRegistration, error) {
	applications := architecturev2renderer.Applications()
	registrations := make([]ProductRuntimeOwnerRegistration, 0, len(applications))
	for _, application := range applications {
		registration, err := NewProductApplicationRegistration(application.Slug, runtimeVersion, runtimeAdapterRef, runtimeAdapterModuleRef, operations)
		if err != nil {
			return nil, err
		}
		registrations = append(registrations, registration)
	}
	return registrations, nil
}

// NewProductApplicationRegistration binds one admitted application by slug.
func NewProductApplicationRegistration(
	slug string,
	runtimeVersion, runtimeAdapterRef, runtimeAdapterModuleRef string,
	operations nativehost.SelectedPaaSWorkloadOperations,
) (ProductRuntimeOwnerRegistration, error) {
	application, known := architecturev2renderer.ApplicationBySlug(slug)
	if !known {
		return ProductRuntimeOwnerRegistration{}, fmt.Errorf("selected-PaaS application %q is not a closed StackKits workload", slug)
	}
	if runtimeVersion == "" || runtimeVersion != strings.TrimSpace(runtimeVersion) ||
		runtimeAdapterRef == "" || runtimeAdapterRef != strings.TrimSpace(runtimeAdapterRef) ||
		runtimeAdapterModuleRef == "" || runtimeAdapterModuleRef != strings.TrimSpace(runtimeAdapterModuleRef) ||
		nilProductRuntimeOwnerValue(operations) {
		return ProductRuntimeOwnerRegistration{}, fmt.Errorf("%s selected-PaaS product registration requires runtime version, exact adapter identity, and operations owner", application.Name)
	}
	factory := &productApplicationSelectedPaaSFactory{
		application: application, runtimeVersion: runtimeVersion,
		runtimeAdapterRef: runtimeAdapterRef, runtimeAdapterModuleRef: runtimeAdapterModuleRef, operations: operations,
	}
	return ProductRuntimeOwnerRegistration{Selector: factory.selector(), Factory: factory}, nil
}

func (f *productApplicationSelectedPaaSFactory) PrepareRuntimeOwner(request ProductRuntimeOwnerRequest) (runtimeexecutor.Executor, error) {
	if f == nil || strings.TrimSpace(f.application.Name) == "" || strings.TrimSpace(f.runtimeVersion) == "" ||
		strings.TrimSpace(f.runtimeAdapterRef) == "" || strings.TrimSpace(f.runtimeAdapterModuleRef) == "" ||
		nilProductRuntimeOwnerValue(f.operations) {
		return nil, errors.New("selected-PaaS application product factory is not initialized")
	}
	target := cloneProductRuntimeTarget(request.Target)
	health := cloneProductHealthTargets(request.HealthTargets)
	if productRuntimeOwnerSelectorForTarget(target) != f.selector() || target.RuntimeAdapter == nil ||
		len(target.SiteRefs) != 1 || len(target.NodeRefs) != 1 ||
		strings.TrimSpace(target.ExecutionChannelRef) == "" || len(health) == 0 {
		return nil, fmt.Errorf("%s selected-PaaS product factory requires one exact channel-bound workload, adapter, and health contract", f.application.Name)
	}
	moduleHealthIndex := -1
	for index, requirement := range health {
		if !productHealthTargetsRuntime(requirement, target) {
			return nil, fmt.Errorf("%s selected-PaaS product factory received Health outside its exact runtime authority", f.application.Name)
		}
		if requirement.TargetKind == "module" {
			if moduleHealthIndex >= 0 {
				return nil, fmt.Errorf("%s selected-PaaS product factory received more than one module Health contract", f.application.Name)
			}
			moduleHealthIndex = index
		}
	}
	if moduleHealthIndex < 0 {
		return nil, fmt.Errorf("%s selected-PaaS product factory requires its exact module Health contract", f.application.Name)
	}
	identity, err := productRuntimeOwnerAdapterIdentity("stackkits-"+f.application.Slug+"-selected-paas", f.runtimeVersion, target, health)
	if err != nil {
		return nil, err
	}
	authority := nativehost.SelectedPaaSWorkloadAuthority{
		ProviderContractHash: target.ProviderContractHash,
		ModuleContractHash:   target.ModuleContractHash,
		UnitContractHash:     target.UnitContractHash,
		HealthContractHash:   health[moduleHealthIndex].ContractHash,
		RuntimeAdapter:       selectedPaaSRuntimeAdapterAuthority(*target.RuntimeAdapter),
	}
	return nativehost.NewSelectedPaaSApplicationExecutor(f.application, identity, nativehost.LocalTargetBinding{
		SiteRef: target.SiteRefs[0], NodeRef: target.NodeRefs[0], ExecutionChannelRef: target.ExecutionChannelRef,
	}, authority, f.operations), nil
}

func (f *productApplicationSelectedPaaSFactory) selector() ProductRuntimeOwnerSelector {
	return productApplicationSelector(f.application, f.runtimeAdapterRef, f.runtimeAdapterModuleRef)
}

func productApplicationSelector(application architecturev2renderer.Application, runtimeAdapterRef, runtimeAdapterModuleRef string) ProductRuntimeOwnerSelector {
	return ProductRuntimeOwnerSelector{
		OwnerKind: "module", OwnerRef: application.ModuleRef,
		ProviderRef: application.ProviderRef(), ModuleRef: application.ModuleRef, UnitRef: application.UnitRef,
		RuntimeKind: "container", RuntimeDelivery: sharedApplicationAdapterRuntimeDelivery, RuntimeEngine: "docker", WorkloadRef: application.WorkloadRef,
		RuntimeAdapterRef: runtimeAdapterRef, RuntimeAdapterModuleRef: runtimeAdapterModuleRef,
	}
}

var _ ProductRuntimeOwnerFactory = (*productApplicationSelectedPaaSFactory)(nil)

func selectedPaaSRuntimeAdapterAuthority(binding runtimeexecutor.RuntimeAdapterBinding) nativehost.SelectedPaaSRuntimeAdapterAuthority {
	authority := nativehost.SelectedPaaSRuntimeAdapterAuthority{
		ID: binding.ID, ProviderRef: binding.ProviderRef, ProviderVersion: binding.ProviderVersion,
		ProviderContractHash: binding.ProviderContractHash, ModuleRef: binding.ModuleRef,
		ModuleVersion: binding.ModuleVersion, ModuleContractHash: binding.ModuleContractHash,
		Agents: make([]nativehost.SelectedPaaSRuntimeAdapterAgentAuthority, len(binding.Agents)),
	}
	for index, agent := range binding.Agents {
		authority.Agents[index] = nativehost.SelectedPaaSRuntimeAdapterAgentAuthority{
			ID: agent.ID, ModuleRef: agent.ModuleRef, ModuleVersion: agent.ModuleVersion, ModuleContractHash: agent.ModuleContractHash,
		}
	}
	return authority
}
