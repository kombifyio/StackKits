package architecturev2

import (
	"fmt"
	"slices"
	"strings"

	"github.com/kombifyio/stackkits/internal/generationartifact"
)

func newApplyExecutorRegistry(registration applyExecutorRegistration) (*applyExecutorRegistry, error) {
	adapter, identity, err := registerApplyExecutorAdapter(registration)
	if err != nil {
		return nil, err
	}
	capabilities, err := registerApplyRuntimeCapabilities(registration.Capabilities)
	if err != nil {
		return nil, err
	}
	artifactContracts, err := registerApplyArtifactContracts(registration.ArtifactContracts)
	if err != nil {
		return nil, err
	}
	accessCapabilities, err := homeApplyAccess.register(registration.AccessCapabilities, capabilities)
	if err != nil {
		return nil, err
	}
	backupTargetCapabilities, err := backupTargetApplyAccess.register(registration.BackupTargetCapabilities, capabilities)
	if err != nil {
		return nil, err
	}
	return &applyExecutorRegistry{entry: applyExecutorEntry{
		identity: identity, adapter: adapter, capabilities: capabilities, accessCapabilities: accessCapabilities,
		backupTargetCapabilities: backupTargetCapabilities, artifactContracts: artifactContracts,
		trustedProducers: cloneApplyProducerTrust(registration.TrustedProducers),
	}}, nil
}

func registerApplyExecutorAdapter(registration applyExecutorRegistration) (applyRuntimeExecutor, generationartifact.ApplyExecutorIdentity, error) {
	if registration.Adapter == nil {
		return nil, generationartifact.ApplyExecutorIdentity{}, applyExecutorError(generationartifact.ErrExecutorMissing, "apply.executor", "one exact runtime executor adapter is required", nil)
	}
	adapter, err := newSharedRuntimeExecutorBridge(registration.Adapter)
	if err != nil {
		return nil, generationartifact.ApplyExecutorIdentity{}, err
	}
	identity, err := callApplyRuntimeExecutorIdentity(adapter)
	if err != nil {
		return nil, generationartifact.ApplyExecutorIdentity{}, applyExecutorError(generationartifact.ErrInvalidContract, "apply.executor.identity", "registered executor identity could not be read", err)
	}
	if err := generationartifact.ValidateApplyExecutorIdentity(identity); err != nil {
		return nil, generationartifact.ApplyExecutorIdentity{}, applyExecutorError(generationartifact.ErrInvalidContract, "apply.executor.identity", "registered executor identity is invalid", err)
	}
	return adapter, identity, nil
}

func registerApplyRuntimeCapabilities(registered []applyRuntimeCapability) (map[applyRuntimeCapability]struct{}, error) {
	capabilities := make(map[applyRuntimeCapability]struct{}, len(registered))
	for index, capability := range registered {
		path := fmt.Sprintf("apply.executor.capabilities[%d]", index)
		if !canonicalApplyRuntimeCapability(capability) {
			return nil, applyExecutorError(generationartifact.ErrInvalidContract, path, "governed runtime owner, contracts, provider, kind, delivery, and optional engine must be canonical", nil)
		}
		if _, duplicate := capabilities[capability]; duplicate {
			return nil, applyExecutorError(generationartifact.ErrInvalidContract, path, "duplicate runtime/delivery capability", nil)
		}
		capabilities[capability] = struct{}{}
	}
	return capabilities, nil
}

func canonicalApplyRuntimeCapability(capability applyRuntimeCapability) bool {
	return requiredApplyValues(capability.OwnerKind, capability.OwnerRef, capability.OwnerContractHash,
		capability.ProviderRef, capability.ProviderContractHash, capability.RuntimeKind, capability.RuntimeDelivery) &&
		trimmedApplyValues(capability.ModuleRef, capability.ModuleContractHash, capability.UnitRef, capability.UnitContractHash, capability.RuntimeEngine)
}

func registerApplyArtifactContracts(registered []applyArtifactCapability) (map[applyArtifactCapability]struct{}, error) {
	contracts := make(map[applyArtifactCapability]struct{}, len(registered))
	for index, contract := range registered {
		path := fmt.Sprintf("apply.executor.artifactContracts[%d]", index)
		if err := validateApplyArtifactContract(contract, path); err != nil {
			return nil, err
		}
		if _, duplicate := contracts[contract]; duplicate {
			return nil, applyExecutorError(generationartifact.ErrInvalidContract, path, "duplicate artifact contract", nil)
		}
		contracts[contract] = struct{}{}
	}
	return contracts, nil
}

func validateApplyArtifactContract(contract applyArtifactCapability, path string) error {
	authority := []string{contract.OwnerContractHash, contract.ProviderRef, contract.ProviderContractHash,
		contract.ModuleRef, contract.ModuleContractHash, contract.UnitRef, contract.UnitContractHash}
	if !requiredApplyValues(contract.OwnerKind, contract.Kind, contract.Format, contract.Mode) || !trimmedApplyValues(authority...) {
		return applyExecutorError(generationartifact.ErrInvalidContract, path, "artifact owner, contracts, kind, format, and mode must be canonical", nil)
	}
	switch contract.OwnerKind {
	case "plan":
		if slices.ContainsFunc(authority, func(value string) bool { return value != "" }) {
			return applyExecutorError(generationartifact.ErrInvalidContract, path, "plan-owned metadata must not carry runtime owner authority", nil)
		}
	case "render-instance":
		if slices.Contains(authority, "") {
			return applyExecutorError(generationartifact.ErrInvalidContract, path, "render-instance artifact capability requires exact provider/module/unit contracts", nil)
		}
	default:
		return applyExecutorError(generationartifact.ErrInvalidContract, path, "unsupported artifact owner kind %q", nil, contract.OwnerKind)
	}
	return nil
}

// applyAccessFamily is one closed family of access capabilities: the
// references it admits and how it names each refusal.
type applyAccessFamily struct {
	path           string
	capabilityRefs []string
	notCanonical   string
	noAuthority    string
	duplicate      string
	unbound        string
	unsupported    string
}

var homeApplyAccess = applyAccessFamily{
	path:           "apply.executor.accessCapabilities",
	capabilityRefs: []string{"private-remote-access", "public-publish-egress"},
	notCanonical:   "exact runtime authority and closed Home access capability contracts must be canonical",
	noAuthority:    "access capability has no exact registered runtime authority",
	duplicate:      "duplicate Home access capability",
	unbound:        "Home access binding %q has no exact governed runtime authority",
	unsupported:    "selected adapter does not consume exact Home access capability %q",
}

var backupTargetApplyAccess = applyAccessFamily{
	path:           "apply.executor.backupTargetCapabilities",
	capabilityRefs: []string{"offsite-object-backup"},
	notCanonical:   "exact runtime authority and Cloud backup-target capability contracts must be canonical",
	noAuthority:    "backup-target capability has no exact registered runtime authority",
	duplicate:      "duplicate Cloud backup-target capability",
	unbound:        "Cloud backup-target binding %q has no exact governed runtime authority",
	unsupported:    "selected adapter does not consume exact Cloud backup-target capability %q",
}

func (f applyAccessFamily) register(registered []applyAccessCapability, runtime map[applyRuntimeCapability]struct{}) (map[applyAccessCapability]struct{}, error) {
	capabilities := make(map[applyAccessCapability]struct{}, len(registered))
	for index, capability := range registered {
		path := fmt.Sprintf("%s[%d]", f.path, index)
		if !slices.Contains(f.capabilityRefs, capability.CapabilityRef) || !canonicalApplyAccessAuthority(capability) {
			return nil, applyExecutorError(generationartifact.ErrInvalidContract, path, f.notCanonical, nil)
		}
		if !matchesApplyRuntimeAuthority(capability, runtime) {
			return nil, applyExecutorError(generationartifact.ErrInvalidContract, path, f.noAuthority, nil)
		}
		if _, duplicate := capabilities[capability]; duplicate {
			return nil, applyExecutorError(generationartifact.ErrInvalidContract, path, f.duplicate, nil)
		}
		capabilities[capability] = struct{}{}
	}
	return capabilities, nil
}

func (f applyAccessFamily) unboundError(bindingID string) error {
	return applyExecutorError(generationartifact.ErrBindingMismatch, f.path, f.unbound, nil, bindingID)
}

// requireSupport requires that the adapter registered the exact capability a
// bound runtime requirement needs.
func (f applyAccessFamily) requireSupport(registered map[applyAccessCapability]struct{}, runtime generationartifact.ApplyRuntimeRequirement, capabilityRef, capabilityContractHash string) error {
	capability := applyAccessCapability{
		OwnerKind: runtime.OwnerKind, OwnerRef: runtime.OwnerRef, OwnerContractHash: runtime.OwnerContractHash,
		ProviderRef: runtime.ProviderRef, ProviderContractHash: runtime.ProviderContractHash,
		ModuleRef: runtime.ModuleRef, ModuleContractHash: runtime.ModuleContractHash,
		UnitRef: runtime.UnitRef, UnitContractHash: runtime.UnitContractHash,
		CapabilityRef: capabilityRef, CapabilityContractHash: capabilityContractHash,
	}
	if _, supported := registered[capability]; !supported {
		return applyExecutorError(generationartifact.ErrExecutorMissing, f.path, f.unsupported, nil, capabilityRef)
	}
	return nil
}

func canonicalApplyAccessAuthority(capability applyAccessCapability) bool {
	return requiredApplyValues(capability.OwnerKind, capability.OwnerRef, capability.ProviderRef) &&
		trimmedApplyValues(capability.ModuleRef, capability.UnitRef) &&
		validApplySHA256(capability.OwnerContractHash) && validApplySHA256(capability.ProviderContractHash) &&
		validApplySHA256(capability.ModuleContractHash) && validApplySHA256(capability.UnitContractHash) && validApplySHA256(capability.CapabilityContractHash)
}

// matchesApplyRuntimeAuthority reports whether a registered runtime capability
// carries the same owner, provider, module and unit authority. What it runs
// (kind, delivery, engine) is not part of that authority.
func matchesApplyRuntimeAuthority(capability applyAccessCapability, runtime map[applyRuntimeCapability]struct{}) bool {
	authority := applyRuntimeCapability{
		OwnerKind: capability.OwnerKind, OwnerRef: capability.OwnerRef, OwnerContractHash: capability.OwnerContractHash,
		ProviderRef: capability.ProviderRef, ProviderContractHash: capability.ProviderContractHash,
		ModuleRef: capability.ModuleRef, ModuleContractHash: capability.ModuleContractHash,
		UnitRef: capability.UnitRef, UnitContractHash: capability.UnitContractHash,
	}
	for candidate := range runtime {
		candidate.RuntimeKind, candidate.RuntimeDelivery, candidate.RuntimeEngine = "", "", ""
		if candidate == authority {
			return true
		}
	}
	return false
}

// requiredApplyValues reports whether every value is present and canonical.
func requiredApplyValues(values ...string) bool {
	return !slices.Contains(values, "") && trimmedApplyValues(values...)
}

// trimmedApplyValues reports whether no value carries surrounding whitespace.
func trimmedApplyValues(values ...string) bool {
	for _, value := range values {
		if value != strings.TrimSpace(value) {
			return false
		}
	}
	return true
}
