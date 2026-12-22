package architecturev2

import (
	"errors"
	"fmt"
	"strings"

	"github.com/kombifyio/stackkits/contracts/runtimeexecutor"
	"github.com/kombifyio/stackkits/internal/runtimeexecutor/nativehost"
)

// productFederationContractFactory runs one of the Modern federation policy,
// cross-Site backup and bridge observability owners on the node its target
// names. Each node checks only its own instance; another node's instance is
// that node's own Apply.
type productFederationContractFactory struct {
	runtimeVersion string
	owner          nativehost.FederationContractOwner
	selector       ProductRuntimeOwnerSelector
}

// NewProductModernFederationContractRegistrations returns the node-local
// registrations of the federation policy, backup and observability owners.
func NewProductModernFederationContractRegistrations(runtimeVersion string) ([]ProductRuntimeOwnerRegistration, error) {
	if runtimeVersion == "" || runtimeVersion != strings.TrimSpace(runtimeVersion) {
		return nil, errors.New("federation contract product registrations require a runtime version")
	}
	owners := []struct {
		owner    nativehost.FederationContractOwner
		selector ProductRuntimeOwnerSelector
	}{
		{nativehost.FederationContractPolicy, productModernFederationPolicySelector()},
		{nativehost.FederationContractBackup, productFederationBackupSelector()},
		{nativehost.FederationContractObservability, productFederationObservabilitySelector()},
	}
	registrations := make([]ProductRuntimeOwnerRegistration, 0, len(owners))
	for _, item := range owners {
		registrations = append(registrations, ProductRuntimeOwnerRegistration{
			Selector: item.selector,
			Factory:  &productFederationContractFactory{runtimeVersion: runtimeVersion, owner: item.owner, selector: item.selector},
		})
	}
	return registrations, nil
}

func (f *productFederationContractFactory) PrepareRuntimeOwner(request ProductRuntimeOwnerRequest) (runtimeexecutor.Executor, error) {
	if f == nil || strings.TrimSpace(f.runtimeVersion) == "" || f.owner == "" {
		return nil, errors.New("federation contract product factory is not initialized")
	}
	target := cloneProductRuntimeTarget(request.Target)
	health := cloneProductHealthTargets(request.HealthTargets)
	if productRuntimeOwnerSelectorForTarget(target) != f.selector || len(target.SiteRefs) != 1 || len(target.NodeRefs) != 1 ||
		strings.TrimSpace(target.ExecutionChannelRef) == "" || len(health) != 1 || !productHealthTargetsRuntime(health[0], target) {
		return nil, fmt.Errorf("federation %s product factory requires one exact channel-bound Site/node target and health contract", f.owner)
	}
	identity, err := productRuntimeOwnerAdapterIdentity("stackkits-federation-"+string(f.owner)+"-local", f.runtimeVersion, target, health)
	if err != nil {
		return nil, err
	}
	return nativehost.NewFederationContractExecutor(f.owner, identity, nativehost.LocalTargetBinding{
		SiteRef: target.SiteRefs[0], NodeRef: target.NodeRefs[0], ExecutionChannelRef: target.ExecutionChannelRef,
	}, nativehost.FederationContractAuthority{
		ProviderContractHash: target.ProviderContractHash,
		ModuleContractHash:   target.ModuleContractHash,
		HealthContractHash:   health[0].ContractHash,
	}), nil
}

var _ ProductRuntimeOwnerFactory = (*productFederationContractFactory)(nil)
