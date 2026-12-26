package resolvedplan

import (
	"fmt"
	"sort"
)

const (
	moduleInputSourceDeviceEnrollment   = "identity.deviceEnrollment"
	moduleInputSourceHomeAuthority      = "identityTrust.homeDeviceAuthority"
	moduleInputSourceBasementVerify     = "identityTrust.basementVerification"
	moduleInputSourceCloudAuthority     = "identityTrust.cloudAuthority"
	moduleInputSourceModernHome         = "identityTrust.modernHomeAuthority"
	moduleInputSourceModernCloud        = "identityTrust.modernCloudVerification"
	moduleInputSourceHomeAccess         = "access.homeEnforcement"
	moduleInputSourceLocalAutonomy      = "localAutonomy.policy"
	moduleInputSourceNetworkRoutes      = "network.routes"
	moduleInputSourceNetworkModuleRoute = "network.moduleRoute"
	moduleInputSourceCloudHostNetwork   = "network.cloudHostSecurity"
	moduleInputSourceHostBootstrap      = "host.bootstrapRuntime"
	moduleInputSourceStorageHostRoots   = "storage.hostRoots"
	moduleInputSourceStorageBackup      = "storage.backupRoot"
	moduleInputSourceLocalKopiaBackup   = "backup.localKopiaSource"
	moduleInputSourceWorkloadCompanions = "workloads.companions"
	moduleInputSourceComputeProfile     = "modules.computeProfileBinding"
	moduleInputTypeDeviceEnrollment     = "device-enrollment-public-v1"
	moduleInputTypeHomeAuthority        = "home-device-authority-v1"
	moduleInputTypeBasementVerify       = "basement-identity-verification-v1"
	moduleInputTypeCloudAuthority       = "cloud-identity-authority-v1"
	moduleInputTypeModernHome           = "modern-home-identity-authority-v1"
	moduleInputTypeModernCloud          = "modern-cloud-identity-verification-v1"
	moduleInputTypeHomeAccess           = "home-access-enforcement-v1"
	moduleInputTypeLocalAutonomy        = "local-autonomy-policy-v1"
	moduleInputTypeNetworkRoutesV4      = "authority-bound-service-route-list-v4"
	moduleInputTypeNetworkModuleRoute   = "authority-bound-module-route-v1"
	moduleInputTypeCloudHostNetwork     = "cloud-host-security-policy-v2"
	moduleInputTypeHostBootstrap        = "host-bootstrap-runtime-v1"
	moduleInputTypeStorageHostRoots     = "host-storage-roots-v1"
	moduleInputTypeStorageBackup        = "local-backup-root-v1"
	moduleInputTypeLocalKopiaBackup     = "local-kopia-backup-source-v1"
	moduleInputTypeWorkloadCompanions   = "workload-companion-list-v1"
	moduleInputTypeComputeProfile       = "module-compute-profile-v1"
	moduleInputTypeNetworkRoutes        = moduleInputTypeNetworkRoutesV4
)

type moduleRenderInputBinding struct {
	targetRef    string
	sourceRef    string
	valueType    string
	cardinality  string
	required     bool
	defaultValue any
	hasDefault   bool
	raw          map[string]any
}

type moduleRenderInputSource struct {
	stackID       string
	kit           map[string]any
	sites         []any
	identity      map[string]any
	identityTrust map[string]any
	controlPlane  map[string]any
	data          map[string]any
	backupPolicy  map[string]any
	failurePolicy map[string]any
	network       map[string]any
	gates         map[string]any
	install       map[string]any
	system        map[string]any
	storage       map[string]any
	nodes         []any
	workloads     []any
	lifecycles    []any
	modules       []any
	// dataProfile is the plan's own dataProfile, absent for a Standard plan.
	dataProfile any
}

type moduleRenderInputTarget struct {
	siteRefs []string
	nodeRefs []string
}

func moduleRenderInputBindings(unit map[string]any, unitPath string) ([]moduleRenderInputBinding, error) {
	rawBindings, err := objectListOptional(unit, "inputBindings")
	if err != nil {
		return nil, fail(ErrContractConflict, unitPath+".inputBindings", "%v", err)
	}
	publicRefs, err := stringListField(unit, unitPath, "publicInputRefs", false)
	if err != nil {
		return nil, err
	}
	secretRefs, err := stringListField(unit, unitPath, "secretInputRefs", false)
	if err != nil {
		return nil, err
	}
	planRefs, err := stringListField(unit, unitPath, "planInputRefs", false)
	if err != nil {
		return nil, err
	}
	publicSet, secretSet, planSet := moduleInputStringSet(publicRefs), moduleInputStringSet(secretRefs), moduleInputStringSet(planRefs)
	seen := make(map[string]struct{}, len(rawBindings))
	bindings := make([]moduleRenderInputBinding, 0, len(rawBindings))
	for index, raw := range rawBindings {
		path := fmt.Sprintf("%s.inputBindings[%d]", unitPath, index)
		binding, err := parseModuleRenderInputBinding(raw, path)
		if err != nil {
			return nil, err
		}
		if _, exists := publicSet[binding.targetRef]; !exists {
			return nil, fail(ErrContractConflict, path+".targetRef", "bound target %q is not a declared public input", binding.targetRef)
		}
		if _, exists := secretSet[binding.targetRef]; exists {
			return nil, fail(ErrContractConflict, path+".targetRef", "bound target %q aliases a secret input", binding.targetRef)
		}
		if _, exists := planSet[binding.targetRef]; exists {
			return nil, fail(ErrContractConflict, path+".targetRef", "bound target %q aliases a compiler plan input", binding.targetRef)
		}
		if _, duplicate := seen[binding.targetRef]; duplicate {
			return nil, fail(ErrContractConflict, path+".targetRef", "bound target %q is duplicated", binding.targetRef)
		}
		seen[binding.targetRef] = struct{}{}
		bindings = append(bindings, binding)
	}
	sort.Slice(bindings, func(i, j int) bool { return bindings[i].targetRef < bindings[j].targetRef })
	return bindings, nil
}

func parseModuleRenderInputBinding(raw map[string]any, path string) (moduleRenderInputBinding, error) {
	allowed := map[string]struct{}{
		"targetRef": {}, "sourceRef": {}, "valueType": {}, "cardinality": {}, "required": {}, "defaultValue": {},
	}
	for field := range raw {
		if _, ok := allowed[field]; !ok {
			return moduleRenderInputBinding{}, fail(ErrContractConflict, path+"."+field, "field is not part of the closed module input binding contract")
		}
	}
	targetRef, err := stringField(raw, path, "targetRef")
	if err != nil {
		return moduleRenderInputBinding{}, err
	}
	sourceRef, err := stringField(raw, path, "sourceRef")
	if err != nil {
		return moduleRenderInputBinding{}, err
	}
	valueType, err := stringField(raw, path, "valueType")
	if err != nil {
		return moduleRenderInputBinding{}, err
	}
	cardinality, err := stringField(raw, path, "cardinality")
	if err != nil {
		return moduleRenderInputBinding{}, err
	}
	requiredValue, exists := raw["required"]
	if !exists {
		return moduleRenderInputBinding{}, fail(ErrContractConflict, path+".required", "required boolean is missing")
	}
	required, ok := requiredValue.(bool)
	if !ok {
		return moduleRenderInputBinding{}, fail(ErrContractConflict, path+".required", "expected boolean")
	}
	defaultValue, hasDefault := raw["defaultValue"]
	if required && hasDefault {
		return moduleRenderInputBinding{}, fail(ErrContractConflict, path+".defaultValue", "required bindings cannot declare a default")
	}
	if !required && !hasDefault {
		return moduleRenderInputBinding{}, fail(ErrContractConflict, path+".defaultValue", "optional bindings require an exact typed default")
	}
	if err := validateModuleInputBindingShape(sourceRef, valueType, cardinality, defaultValue, hasDefault, path); err != nil {
		return moduleRenderInputBinding{}, err
	}
	clone, err := cloneObject(raw, true)
	if err != nil {
		return moduleRenderInputBinding{}, err
	}
	return moduleRenderInputBinding{
		targetRef: targetRef, sourceRef: sourceRef, valueType: valueType, cardinality: cardinality,
		required: required, defaultValue: defaultValue, hasDefault: hasDefault, raw: clone,
	}, nil
}

func validateModuleInputBindingShape(sourceRef, valueType, cardinality string, defaultValue any, hasDefault bool, path string) error {
	switch sourceRef {
	case moduleInputSourceDeviceEnrollment:
		if valueType != moduleInputTypeDeviceEnrollment || cardinality != "single" {
			return fail(ErrContractConflict, path, "identity.deviceEnrollment requires type %q and single cardinality", moduleInputTypeDeviceEnrollment)
		}
		if hasDefault {
			projected, err := projectPublicDeviceEnrollment(defaultValue, path+".defaultValue")
			if err != nil {
				return err
			}
			if equal, err := canonicalEqual(defaultValue, projected); err != nil {
				return err
			} else if !equal {
				return fail(ErrContractConflict, path+".defaultValue", "device enrollment default is not the exact public projection")
			}
		}
	case moduleInputSourceHomeAuthority:
		if valueType != moduleInputTypeHomeAuthority || cardinality != "single" {
			return fail(ErrContractConflict, path, "identityTrust.homeDeviceAuthority requires type %q and single cardinality", moduleInputTypeHomeAuthority)
		}
		if hasDefault {
			return fail(ErrContractConflict, path+".defaultValue", "Home device authority is compiler-owned and cannot declare a default")
		}
	case moduleInputSourceBasementVerify:
		if valueType != moduleInputTypeBasementVerify || cardinality != "single" {
			return fail(ErrContractConflict, path, "identityTrust.basementVerification requires type %q and single cardinality", moduleInputTypeBasementVerify)
		}
		if hasDefault {
			return fail(ErrContractConflict, path+".defaultValue", "Basement identity verification is compiler-owned and cannot declare a default")
		}
	case moduleInputSourceCloudAuthority:
		if valueType != moduleInputTypeCloudAuthority || cardinality != "single" {
			return fail(ErrContractConflict, path, "identityTrust.cloudAuthority requires type %q and single cardinality", moduleInputTypeCloudAuthority)
		}
		if hasDefault {
			return fail(ErrContractConflict, path+".defaultValue", "Cloud identity authority is compiler-owned and cannot declare a default")
		}
	case moduleInputSourceModernHome:
		if valueType != moduleInputTypeModernHome || cardinality != "single" {
			return fail(ErrContractConflict, path, "identityTrust.modernHomeAuthority requires type %q and single cardinality", moduleInputTypeModernHome)
		}
		if hasDefault {
			return fail(ErrContractConflict, path+".defaultValue", "Modern Home identity authority is compiler-owned and cannot declare a default")
		}
	case moduleInputSourceModernCloud:
		if valueType != moduleInputTypeModernCloud || cardinality != "single" {
			return fail(ErrContractConflict, path, "identityTrust.modernCloudVerification requires type %q and single cardinality", moduleInputTypeModernCloud)
		}
		if hasDefault {
			return fail(ErrContractConflict, path+".defaultValue", "Modern Cloud identity verification is compiler-owned and cannot declare a default")
		}
	case moduleInputSourceHomeAccess:
		if valueType != moduleInputTypeHomeAccess || cardinality != "single" {
			return fail(ErrContractConflict, path, "access.homeEnforcement requires type %q and single cardinality", moduleInputTypeHomeAccess)
		}
		if hasDefault {
			return fail(ErrContractConflict, path+".defaultValue", "Home access enforcement is compiler-owned and cannot declare a default")
		}
	case moduleInputSourceLocalAutonomy:
		if valueType != moduleInputTypeLocalAutonomy || cardinality != "single" {
			return fail(ErrContractConflict, path, "localAutonomy.policy requires type %q and single cardinality", moduleInputTypeLocalAutonomy)
		}
		if hasDefault {
			return fail(ErrContractConflict, path+".defaultValue", "local-autonomy policy is compiler-owned and cannot declare a default")
		}
	case moduleInputSourceNetworkRoutes:
		if valueType != moduleInputTypeNetworkRoutesV4 || cardinality != "list" {
			return fail(ErrContractConflict, path, "network.routes requires current type %q and list cardinality", moduleInputTypeNetworkRoutesV4)
		}
		if hasDefault {
			projected, err := projectPublicRouteList(defaultValue, path+".defaultValue", true, true)
			if err != nil {
				return err
			}
			if equal, err := canonicalEqual(defaultValue, projected); err != nil {
				return err
			} else if !equal {
				return fail(ErrContractConflict, path+".defaultValue", "route default is not the exact secret-safe public projection")
			}
		}
	case moduleInputSourceNetworkModuleRoute:
		if valueType != moduleInputTypeNetworkModuleRoute || cardinality != "single" {
			return fail(ErrContractConflict, path, "network.moduleRoute requires type %q and single cardinality", moduleInputTypeNetworkModuleRoute)
		}
		if hasDefault && defaultValue != nil {
			return fail(ErrContractConflict, path+".defaultValue", "optional module route requires the exact null default")
		}
	case moduleInputSourceCloudHostNetwork:
		if valueType != moduleInputTypeCloudHostNetwork || cardinality != "single" {
			return fail(ErrContractConflict, path, "network.cloudHostSecurity requires type %q and single cardinality", moduleInputTypeCloudHostNetwork)
		}
		if hasDefault {
			projected, err := projectPublicCloudHostSecurityNetwork(defaultValue, nil, path+".defaultValue", true)
			if err != nil {
				return err
			}
			if equal, err := canonicalEqual(defaultValue, projected); err != nil {
				return err
			} else if !equal {
				return fail(ErrContractConflict, path+".defaultValue", "Cloud host-security default is not the exact public projection")
			}
		}
	case moduleInputSourceHostBootstrap:
		if valueType != moduleInputTypeHostBootstrap || cardinality != "single" {
			return fail(ErrContractConflict, path, "host.bootstrapRuntime requires type %q and single cardinality", moduleInputTypeHostBootstrap)
		}
		if hasDefault {
			projected, err := projectPublicHostBootstrapRuntime(defaultValue, path+".defaultValue", true)
			if err != nil {
				return err
			}
			if equal, err := canonicalEqual(defaultValue, projected); err != nil {
				return err
			} else if !equal {
				return fail(ErrContractConflict, path+".defaultValue", "host bootstrap default is not the exact public projection")
			}
		}
	case moduleInputSourceStorageHostRoots:
		if valueType != moduleInputTypeStorageHostRoots || cardinality != "single" {
			return fail(ErrContractConflict, path, "storage.hostRoots requires type %q and single cardinality", moduleInputTypeStorageHostRoots)
		}
		if hasDefault {
			projected, err := projectPublicHostStorageRoots(defaultValue, path+".defaultValue", true)
			if err != nil {
				return err
			}
			if equal, err := canonicalEqual(defaultValue, projected); err != nil {
				return err
			} else if !equal {
				return fail(ErrContractConflict, path+".defaultValue", "host storage default is not the exact public projection")
			}
		}
	case moduleInputSourceStorageBackup:
		if valueType != moduleInputTypeStorageBackup || cardinality != "single" {
			return fail(ErrContractConflict, path, "storage.backupRoot requires type %q and single cardinality", moduleInputTypeStorageBackup)
		}
		if hasDefault {
			projected, err := projectPublicLocalBackupRoot(defaultValue, path+".defaultValue", true)
			if err != nil {
				return err
			}
			if equal, err := canonicalEqual(defaultValue, projected); err != nil {
				return err
			} else if !equal {
				return fail(ErrContractConflict, path+".defaultValue", "backup-root default is not the exact public projection")
			}
		}
	case moduleInputSourceLocalKopiaBackup:
		if valueType != moduleInputTypeLocalKopiaBackup || cardinality != "single" {
			return fail(ErrContractConflict, path, "backup.localKopiaSource requires type %q and single cardinality", moduleInputTypeLocalKopiaBackup)
		}
		if hasDefault {
			return fail(ErrContractConflict, path+".defaultValue", "local Kopia backup source is compiler-owned and cannot declare a default")
		}
	case moduleInputSourceComputeProfile:
		if valueType != moduleInputTypeComputeProfile || cardinality != "single" || hasDefault {
			return fail(ErrContractConflict, path, "selected compute profile requires a compiler-owned required single binding without a default")
		}
	case moduleInputSourceWorkloadCompanions:
		if valueType != moduleInputTypeWorkloadCompanions || cardinality != "list" {
			return fail(ErrContractConflict, path, "workloads.companions requires type %q and list cardinality", moduleInputTypeWorkloadCompanions)
		}
		if hasDefault {
			if list, ok := defaultValue.([]any); !ok || len(list) != 0 {
				return fail(ErrContractConflict, path+".defaultValue", "optional workload companions require the exact empty-list default")
			}
		}
	default:
		return fail(ErrContractConflict, path+".sourceRef", "unsupported resolved-plan input source %q", sourceRef)
	}
	return nil
}

func moduleRenderInputBindingsAny(bindings []moduleRenderInputBinding) []any {
	result := make([]any, 0, len(bindings))
	for _, binding := range bindings {
		result = append(result, binding.raw)
	}
	return result
}

func moduleInputStringSet(values []string) map[string]struct{} {
	result := make(map[string]struct{}, len(values))
	for _, value := range values {
		result[value] = struct{}{}
	}
	return result
}

// publicDeviceEnrollmentFields is the closed key set of #DeviceEnrollmentPolicy.
// The public projection is the policy itself: none of its keys falls into the
// secret-like namespace of #PublicSettings.
var publicDeviceEnrollmentFields = []string{
	"mode", "authoritySiteRef", "accountBinding", "homeAttestation", "atHome", "away", "completion",
	"privilegedAccountPasskeys", "requireDeviceGeneratedKey", "requirePossessionProof", "custodyClasses",
	"maxDevicesPerAccount", "rateLimit", "revocation", "lifetimes",
}

func projectPublicDeviceEnrollment(value any, path string) (map[string]any, error) {
	input, err := asObject(value, path)
	if err != nil {
		return nil, err
	}
	if len(input) != len(publicDeviceEnrollmentFields) {
		return nil, fail(ErrInvalidInput, path, "device enrollment must be the closed enrollment policy")
	}
	for _, field := range publicDeviceEnrollmentFields {
		if _, exists := input[field]; !exists {
			return nil, fail(ErrInvalidInput, path+"."+field, "device enrollment policy field is missing")
		}
	}
	if mode, err := stringField(input, path, "mode"); err != nil || mode != "person" {
		return nil, fail(ErrInvalidInput, path+".mode", "device enrollment is enrollment by the person")
	}
	if attestation, err := stringField(input, path, "homeAttestation"); err != nil || attestation != "authority-lan-listener" {
		return nil, fail(ErrInvalidInput, path+".homeAttestation", "home is attested only by the Authority's LAN listener")
	}
	return cloneObject(input, false)
}
