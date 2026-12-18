package architecturev2

import (
	"errors"
	"strings"

	"github.com/kombifyio/stackkits/contracts/runtimeexecutor"
	"github.com/kombifyio/stackkits/internal/runtimeexecutor/nativehost"
)

const productCloudCoreAdapterID = "stackkits-cloud-core-local"

// productCloudCoreVariant selects one module of the closed Cloud core set.
type productCloudCoreVariant int

const (
	productCloudCoreFull productCloudCoreVariant = iota
	productCloudCoreStandalone
	productCloudCoreJoined
)

type productCloudCoreFactory struct {
	variant        productCloudCoreVariant
	runtimeVersion string
	operations     nativehost.CloudCoreOperations
}

func NewProductCloudStandaloneCoreRegistration(runtimeVersion string, operations nativehost.CloudCoreOperations) (ProductRuntimeOwnerRegistration, error) {
	registration, err := NewProductCloudCoreRegistration(runtimeVersion, operations)
	if err != nil {
		return registration, err
	}
	registration.Selector = productCloudStandaloneCoreSelector()
	registration.Factory = &productCloudCoreFactory{runtimeVersion: runtimeVersion, operations: operations, variant: productCloudCoreStandalone}
	return registration, nil
}

// NewProductCloudJoinedCoreRegistration owns the joined core of a Modern
// Homelab's Cloud member (brief M2b).
func NewProductCloudJoinedCoreRegistration(runtimeVersion string, operations nativehost.CloudCoreOperations) (ProductRuntimeOwnerRegistration, error) {
	registration, err := NewProductCloudCoreRegistration(runtimeVersion, operations)
	if err != nil {
		return registration, err
	}
	registration.Selector = productCloudJoinedCoreSelector()
	registration.Factory = &productCloudCoreFactory{runtimeVersion: runtimeVersion, operations: operations, variant: productCloudCoreJoined}
	return registration, nil
}

func NewProductCloudCoreRegistration(runtimeVersion string, operations nativehost.CloudCoreOperations) (ProductRuntimeOwnerRegistration, error) {
	if runtimeVersion == "" || runtimeVersion != strings.TrimSpace(runtimeVersion) || nilProductRuntimeOwnerValue(operations) {
		return ProductRuntimeOwnerRegistration{}, errors.New("Cloud core registration requires a runtime version and host operations owner")
	}
	return ProductRuntimeOwnerRegistration{Selector: productCloudCoreSelector(), Factory: &productCloudCoreFactory{runtimeVersion: runtimeVersion, operations: operations}}, nil
}

func (f *productCloudCoreFactory) PrepareRuntimeOwner(request ProductRuntimeOwnerRequest) (runtimeexecutor.Executor, error) {
	if f == nil || strings.TrimSpace(f.runtimeVersion) == "" || nilProductRuntimeOwnerValue(f.operations) {
		return nil, errors.New("Cloud core product factory is not initialized")
	}
	target := cloneProductRuntimeTarget(request.Target)
	health := cloneProductHealthTargets(request.HealthTargets)
	selector, adapterID, constructor := productCloudCoreSelector(), productCloudCoreAdapterID, nativehost.NewCloudCoreExecutor
	switch f.variant {
	case productCloudCoreStandalone:
		selector, adapterID, constructor = productCloudStandaloneCoreSelector(), "stackkits-cloud-core-standalone-local", nativehost.NewCloudStandaloneCoreExecutor
	case productCloudCoreJoined:
		selector, adapterID, constructor = productCloudJoinedCoreSelector(), "stackkits-cloud-core-joined-local", nativehost.NewCloudJoinedCoreExecutor
	}
	if productRuntimeOwnerSelectorForTarget(target) != selector || len(target.SiteRefs) != 1 || len(target.NodeRefs) != 1 ||
		strings.TrimSpace(target.ExecutionChannelRef) == "" || len(health) == 0 {
		return nil, errors.New("Cloud core product factory requires one channel-bound target and at least one postcondition")
	}
	healthHashes := make(map[string]string, len(health))
	for _, item := range health {
		if !productHealthTargetsRuntime(item, target) || item.SourceRef == "" || item.ContractHash == "" {
			return nil, errors.New("Cloud core health authority does not target the exact runtime")
		}
		if _, duplicate := healthHashes[item.SourceRef]; duplicate {
			return nil, errors.New("Cloud core health authority contains a duplicate source")
		}
		healthHashes[item.SourceRef] = item.ContractHash
	}
	identity, err := productRuntimeOwnerAdapterIdentity(adapterID, f.runtimeVersion, target, health)
	if err != nil {
		return nil, err
	}
	return constructor(identity, nativehost.LocalTargetBinding{SiteRef: target.SiteRefs[0], NodeRef: target.NodeRefs[0], ExecutionChannelRef: target.ExecutionChannelRef},
		nativehost.CloudCoreAuthority{ProviderContractHash: target.ProviderContractHash, ModuleContractHash: target.ModuleContractHash, HealthContractHashes: healthHashes}, f.operations), nil
}

func productCloudCoreSelector() ProductRuntimeOwnerSelector {
	return ProductRuntimeOwnerSelector{OwnerKind: "module", OwnerRef: "stackkits-cloud-core-runtime", ProviderRef: "stackkits-cloud-core",
		ModuleRef: "stackkits-cloud-core-runtime", UnitRef: "compose", RuntimeKind: "container", RuntimeDelivery: "stackkit", RuntimeEngine: "docker", WorkloadRef: "cloud-core"}
}

func productCloudStandaloneCoreSelector() ProductRuntimeOwnerSelector {
	selector := productCloudCoreSelector()
	selector.OwnerRef = "stackkits-cloud-core-standalone-runtime"
	selector.ModuleRef = selector.OwnerRef
	return selector
}

func productCloudJoinedCoreSelector() ProductRuntimeOwnerSelector {
	selector := productCloudCoreSelector()
	selector.OwnerRef = "stackkits-cloud-core-joined-runtime"
	selector.ModuleRef = selector.OwnerRef
	return selector
}

var _ ProductRuntimeOwnerFactory = (*productCloudCoreFactory)(nil)
