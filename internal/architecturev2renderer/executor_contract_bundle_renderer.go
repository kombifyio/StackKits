package architecturev2renderer

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"regexp"
	"strings"
)

type executorContractPlan interface {
	executorContractPlanMarker()
}

type executorContractBundleRenderer struct {
	spec     executorContractBundleSpec
	template []byte
	contract RendererContract
}

// CoreRuntimeExecutorBundleRendererContract returns the exact immutable
// renderer identity for the shared generation-only executor handoff.
func CoreRuntimeExecutorBundleRendererContract() RendererContract {
	return newExecutorContractBundleRenderer(executorContractBundleSpecFor(coreRuntimeModuleID)).contract
}

// LocalRuntimeExecutorBundleRendererContract returns the exact immutable
// renderer identity for the Home-local generation-only executor handoff.
func LocalRuntimeExecutorBundleRendererContract() RendererContract {
	return newExecutorContractBundleRenderer(executorContractBundleSpecFor(localRuntimeModuleID)).contract
}

// CloudPrivateAdminMeshExecutorBundleRendererContract returns the exact
// generation-only private admin-mesh handoff identity.
func CloudPrivateAdminMeshExecutorBundleRendererContract() RendererContract {
	return newExecutorContractBundleRenderer(executorContractBundleSpecFor(cloudPrivateAdminMeshModuleID)).contract
}

// ModernHomeRuntimeExecutorBundleRendererContract returns the retired Modern
// Home umbrella identity for isolated migration diagnostics only. Product v2
// plans cannot select or render it; concrete workload modules own execution.
func ModernHomeRuntimeExecutorBundleRendererContract() RendererContract {
	return newExecutorContractBundleRenderer(executorContractBundleSpecFor(modernHomeRuntimeModuleID)).contract
}

// CloudHostSecurityExecutorBundleRendererContract returns the exact typed,
// provider-free Cloud host-security handoff identity.
func CloudHostSecurityExecutorBundleRendererContract() RendererContract {
	return newCloudHostSecurityRenderer().contract
}

// CloudPublicEdgeExecutorBundleRendererContract returns the exact
// executable Cloud public-edge handoff identity.
func CloudPublicEdgeExecutorBundleRendererContract() RendererContract {
	return newExecutorContractBundleRenderer(executorContractBundleSpecFor(cloudPublicEdgeModuleID)).contract
}

// CloudOffsiteBackupExecutorBundleRendererContract returns the exact
// executable Cloud offsite-backup target binding identity.
func CloudOffsiteBackupExecutorBundleRendererContract() RendererContract {
	return newExecutorContractBundleRenderer(executorContractBundleSpecFor(cloudOffsiteBackupModuleID)).contract
}

func FederationLinkExecutorBundleRendererContract() RendererContract {
	return newExecutorContractBundleRenderer(executorContractBundleSpecFor(federationLinkModuleID)).contract
}

func FederationControlAgentExecutorBundleRendererContract() RendererContract {
	return newExecutorContractBundleRenderer(executorContractBundleSpecFor(federationControlAgentModuleID)).contract
}

func FederationBackupExecutorBundleRendererContract() RendererContract {
	return newExecutorContractBundleRenderer(executorContractBundleSpecFor(federationBackupModuleID)).contract
}

func FederationObservabilityExecutorBundleRendererContract() RendererContract {
	return newExecutorContractBundleRenderer(executorContractBundleSpecFor(federationObservabilityModuleID)).contract
}

func HomePrivateRemoteAccessExecutorBundleRendererContract() RendererContract {
	return newExecutorContractBundleRenderer(executorContractBundleSpecFor(homePrivateRemoteAccessModuleID)).contract
}

func HomePublicPublishEgressExecutorBundleRendererContract() RendererContract {
	return newExecutorContractBundleRenderer(executorContractBundleSpecFor(homePublicPublishEgressModuleID)).contract
}

func HomeEncryptedOffsiteBackupExecutorBundleRendererContract() RendererContract {
	return newExecutorContractBundleRenderer(executorContractBundleSpecFor(homeEncryptedOffsiteBackupModuleID)).contract
}

func BridgePublicationExecutorBundleRendererContract() RendererContract {
	return newExecutorContractBundleRenderer(executorContractBundleSpecFor(bridgePublicationModuleID)).contract
}

func BridgeOriginMTLSExecutorBundleRendererContract() RendererContract {
	return newExecutorContractBundleRenderer(executorContractBundleSpecFor(bridgeOriginMTLSModuleID)).contract
}

func registerExecutorContractBundleRenderers(registry *Registry) error {
	for _, spec := range executorContractBundleSpecs {
		// The shared Core runtime umbrella is no longer a catalog authority.
		// Keep its decoder temporarily for isolated migration diagnostics, but
		// never expose it through the product renderer registry.
		if spec.moduleID == coreRuntimeModuleID || spec.moduleID == localRuntimeModuleID || spec.moduleID == modernHomeRuntimeModuleID || spec.moduleID == cloudHostSecurityModuleID {
			continue
		}
		renderer := newExecutorContractBundleRenderer(spec)
		if err := registry.Register(renderer.contract, renderer); err != nil {
			return err
		}
	}
	cloudHostSecurity := newCloudHostSecurityRenderer()
	if err := registry.Register(cloudHostSecurity.contract, cloudHostSecurity); err != nil {
		return err
	}
	return nil
}

func newExecutorContractBundleRenderer(spec executorContractBundleSpec) executorContractBundleRenderer {
	contractJSON := spec.contractJSON
	if contractJSON == "" {
		contractJSON = executorContractBundleContract
	}
	template := []byte(fmt.Sprintf(
		`{"apiVersion":"stackkit.executor-contract-bundle/v1","kind":"ExecutorContractBundle","module":{"id":%q,"version":%q},%s,"planInputs":%s}`+"\n",
		spec.moduleID, spec.moduleVersion, contractJSON, executorContractBundleToken,
	))
	sum := sha256.Sum256(template)
	rendererVersion := spec.rendererVersion
	if rendererVersion == "" {
		rendererVersion = spec.moduleVersion
	}
	return executorContractBundleRenderer{
		spec: spec, template: template,
		contract: RendererContract{
			Kind: "native-config", RendererRef: executorContractBundleRendererRef,
			TemplateRef: spec.templateRef, Version: rendererVersion,
			ContractHash: "sha256:" + hex.EncodeToString(sum[:]),
		},
	}
}

func (r executorContractBundleRenderer) RenderUnit(ctx context.Context, unit RenderUnit) ([]UnitOutput, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	path := "resolvedPlan.modules." + r.spec.moduleID + ".renderUnits." + executorContractBundleUnitID
	if err := validateExecutorContractBundleUnit(unit, r, path); err != nil {
		return nil, err
	}
	plan, err := r.spec.decodePlan(unit.PlanInputsJSON(), path+".planInputs", r.spec)
	if err != nil {
		return nil, err
	}
	if r.spec.moduleID == bridgePublicationModuleID {
		plan, err = projectBridgePublicationForInstance(plan, unit, path)
		if err != nil {
			return nil, err
		}
	}
	if r.spec.moduleID == bridgeOriginMTLSModuleID {
		plan, err = projectBridgeOriginMTLSForInstance(plan, unit, path)
		if err != nil {
			return nil, err
		}
	}
	if r.spec.moduleID == federationLinkModuleID {
		plan, err = projectFederationLinkForInstance(plan, unit, path)
		if err != nil {
			return nil, err
		}
	}
	if r.spec.moduleID == federationControlAgentModuleID {
		plan, err = projectFederationLinkForInstance(plan, unit, path)
		if err != nil {
			return nil, err
		}
	}
	canonical, err := json.Marshal(plan)
	if err != nil {
		return nil, wrap(ErrRendererFailure, path+".planInputs", "marshal typed executor contract", err)
	}
	if err := rejectExecutorContractProjectionLeaks(canonical, path+".planInputs"); err != nil {
		return nil, err
	}
	if executorContractBundleTemplateHash(r.template) != r.contract.ContractHash || bytes.Count(r.template, []byte(executorContractBundleToken)) != 1 {
		return nil, fail(ErrOutputChanged, path+".template", "embedded executor contract does not match its registered contract")
	}
	output := bytes.Replace(r.template, []byte(executorContractBundleToken), canonical, 1)
	return []UnitOutput{{Ref: r.spec.outputRef, Bytes: output}}, nil
}

func executorContractBundleTemplateHash(template []byte) string {
	sum := sha256.Sum256(template)
	return "sha256:" + hex.EncodeToString(sum[:])
}

// admittedRouteAddresses are the only two places an executor contract names
// addresses: the public names of a Cloud route, which the typed plan has
// validated as DNS names (validateRouteAddresses). Everywhere else the key
// stands for a node or management address.
var admittedRouteAddresses = regexp.MustCompile(`\.planInputs\.(?:publicEdge|cloudAdminMesh)\.routes\[[0-9]+\]\.addresses$`)

func rejectExecutorContractProjectionLeaks(raw []byte, path string) error {
	var value any
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.UseNumber()
	if err := decoder.Decode(&value); err != nil {
		return wrap(ErrInvalidPlan, path, "scan executor contract inputs", err)
	}
	forbiddenKeys := map[string]struct{}{
		"accountref": {}, "addresses": {}, "credentialref": {}, "credentialrefs": {},
		"daemonsocketpath": {}, "inventoryfacts": {}, "managementaddress": {}, "managementcidrs": {},
		"nodes": {}, "providerlifecycle": {}, "providerref": {}, "secretrefs": {},
		"servicecidrs": {}, "socketpath": {}, "storagecidrs": {},
	}
	var walk func(any, string) error
	walk = func(current any, currentPath string) error {
		switch typed := current.(type) {
		case map[string]any:
			for key, nested := range typed {
				lowerKey := strings.ToLower(key)
				if _, forbidden := forbiddenKeys[lowerKey]; forbidden && !admittedRouteAddresses.MatchString(currentPath+"."+key) {
					return fail(ErrInvalidPlan, currentPath+"."+key, "field is outside the closed executor contract projection")
				}
				if lowerKey == "management" && !strings.HasSuffix(currentPath, ".hostRuntimePolicy.install.platform") {
					return fail(ErrInvalidPlan, currentPath+"."+key, "management authority is outside the closed executor contract projection")
				}
				if err := walk(nested, currentPath+"."+key); err != nil {
					return err
				}
			}
		case []any:
			for index, nested := range typed {
				if err := walk(nested, fmt.Sprintf("%s[%d]", currentPath, index)); err != nil {
					return err
				}
			}
		case string:
			lower := strings.ToLower(typed)
			if validSecretReference(lower) || strings.Contains(lower, ".sock") && strings.Contains(lower, "/") {
				return fail(ErrInvalidPlan, currentPath, "secret references and daemon socket paths are forbidden from executor contract artifacts")
			}
		}
		return nil
	}
	return walk(value, path)
}

//nolint:gocyclo // The exact unit boundary intentionally checks every authority class in one place.
func validateExecutorContractBundleUnit(unit RenderUnit, renderer executorContractBundleRenderer, path string) error {
	contract := renderer.contract
	if unit.ModuleID() != renderer.spec.moduleID || unit.ID() != executorContractBundleUnitID {
		return fail(ErrInvalidPlan, path, "renderer accepts only %s/%s", renderer.spec.moduleID, executorContractBundleUnitID)
	}
	// The contract hash stays: it is the integrity anchor for the embedded
	// executor contract. The surrounding kind/renderer/template/version
	// equality was a frozen-shape assertion and was dropped.
	if unit.ContractHash() != contract.ContractHash {
		return fail(ErrOutputChanged, path, "render-unit contract hash differs from the registered executor contract")
	}
	nodeLocal := renderer.spec.moduleID == cloudHostSecurityModuleID || renderer.spec.moduleID == cloudPublicEdgeModuleID || renderer.spec.moduleID == cloudOffsiteBackupModuleID || renderer.spec.moduleID == federationLinkModuleID ||
		renderer.spec.moduleID == federationControlAgentModuleID || renderer.spec.moduleID == federationBackupModuleID || renderer.spec.moduleID == federationObservabilityModuleID ||
		renderer.spec.moduleID == homePrivateRemoteAccessModuleID || renderer.spec.moduleID == bridgePublicationModuleID || renderer.spec.moduleID == bridgeOriginMTLSModuleID
	if nodeLocal {
		siteRef, hasSite := unit.SiteRef()
		nodeRef, hasNode := unit.NodeRef()
		if unit.InstanceScope() != "node-local" || !hasSite || !hasNode ||
			!stringListContains(unit.LogicalSiteRefs(), siteRef) || !stringListContains(unit.LogicalNodeRefs(), nodeRef) {
			return fail(ErrInvalidPlan, path+".instances", "node-local executor contract requires a governed Site/node instance")
		}
	} else {
		if unit.InstanceScope() != "module" {
			return fail(ErrInvalidPlan, path+".instances", "executor contract requires module-scoped ownership")
		}
		if _, present := unit.SiteRef(); present {
			return fail(ErrInvalidPlan, path+".instances", "module-scoped executor contract must not receive a site binding")
		}
		if _, present := unit.NodeRef(); present {
			return fail(ErrInvalidPlan, path+".instances", "module-scoped executor contract must not receive a node binding")
		}
	}
	if _, present := unit.DaemonRef(); present {
		return fail(ErrInvalidPlan, path+".instances", "executor contract must not receive daemon authority")
	}
	if _, present := unit.DaemonInstanceRef(); present {
		return fail(ErrInvalidPlan, path+".instances", "executor contract must not receive daemon instance authority")
	}
	if _, present := unit.DaemonEngine(); present {
		return fail(ErrInvalidPlan, path+".instances", "executor contract must not receive daemon engine authority")
	}
	if _, present := unit.DaemonSocketPath(); present {
		return fail(ErrInvalidPlan, path+".instances", "executor contract must not receive daemon socket authority")
	}
	if len(unit.PublicInputRefs()) != 0 || len(unit.SecretInputRefs()) != 0 || !emptyJSONObject(unit.ValuesJSON()) || !emptyJSONObject(unit.SecretRefsJSON()) {
		return fail(ErrInvalidPlan, path+".inputs", "executor contract accepts only its closed compiler-owned projection")
	}
	if !emptyJSONArray(unit.ServiceEndpointsJSON()) || !emptyJSONArray(unit.ProvidedInterfacesJSON()) || !emptyJSONArray(unit.RequiredInterfacesJSON()) || !emptyJSONArray(unit.PrivilegedInterfaceApprovalsJSON()) || !emptyJSONArray(unit.RuntimeNetworkBindingsJSON()) {
		return fail(ErrInvalidPlan, path+".interfaces", "generation-only executor contract must not receive service, network, interface, approval, or socket authority")
	}
	if !stringListContains(unit.DeclaredOutputs(), renderer.spec.outputRef) {
		return fail(ErrInvalidPlan, path+".outputs", "executor contract requires output %q", renderer.spec.outputRef)
	}
	return nil
}
