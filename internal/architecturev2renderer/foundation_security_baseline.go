package architecturev2renderer

import (
	"bytes"
	"context"
	"encoding/json"

	"github.com/kombifyio/stackkits/internal/securitybaseline"
)

const (
	securityBaselineModuleID    = "security-baseline"
	securityBaselineUnitID      = "host-policy"
	securityBaselineRendererRef = "stackkit"
	securityBaselineTemplateRef = "builtin://foundation/security-baseline/apply.sh"
	securityBaselineVersion     = "1.0.0"
	securityBaselineOutputRef   = "foundation/security-baseline/apply.sh"
)

// SecurityBaselineRendererContract returns the exact built-in implementation
// identity for the canonical Architecture v2 host policy. The hash binds the
// catalog contract to the rendered script bytes, not merely to a renderer
// function name.
func SecurityBaselineRendererContract() (RendererContract, error) {
	policy, err := securitybaseline.RenderV2HostPolicy()
	if err != nil {
		return RendererContract{}, wrap(ErrRendererFailure, "renderer.security-baseline", "render canonical host policy", err)
	}
	return RendererContract{
		Kind:         "host",
		RendererRef:  securityBaselineRendererRef,
		TemplateRef:  securityBaselineTemplateRef,
		Version:      securityBaselineVersion,
		ContractHash: securitybaseline.ContractHash(policy),
	}, nil
}

// NewProductRegistry returns the exact built-in renderer set for product
// Architecture v2 plans. Registration has no version, prefix, or latest
// fallback: every future template change needs a new governed contract.
func NewProductRegistry() (*Registry, error) {
	policy, err := securitybaseline.RenderV2HostPolicy()
	if err != nil {
		return nil, wrap(ErrRendererFailure, "renderer.security-baseline", "render canonical host policy", err)
	}
	contract := RendererContract{
		Kind:         "host",
		RendererRef:  securityBaselineRendererRef,
		TemplateRef:  securityBaselineTemplateRef,
		Version:      securityBaselineVersion,
		ContractHash: securitybaseline.ContractHash(policy),
	}
	registry := NewRegistry()
	if err := registry.Register(HomeAssistantInstanceRendererContract(), homeAssistantInstanceRenderer{}); err != nil {
		return nil, err
	}
	if err := registry.Register(contract, securityBaselineHostPolicyRenderer{policy: append([]byte(nil), policy...), contract: contract}); err != nil {
		return nil, err
	}
	homeHostSecurity := newHomeHostSecurityRenderer()
	if err := registry.Register(homeHostSecurity.contract, homeHostSecurity); err != nil {
		return nil, err
	}
	coreHostBootstrap := newCoreHostBootstrapRenderer()
	if err := registry.Register(coreHostBootstrap.contract, coreHostBootstrap); err != nil {
		return nil, err
	}
	homeBackupTarget := newHomeBackupTargetRenderer()
	if err := registry.Register(homeBackupTarget.contract, homeBackupTarget); err != nil {
		return nil, err
	}
	localKopiaRuntime := newLocalKopiaRuntimeRenderer()
	if err := registry.Register(localKopiaRuntime.contract, localKopiaRuntime); err != nil {
		return nil, err
	}
	monitoringAgent := newMonitoringAgentIntentRenderer()
	if err := registry.Register(monitoringAgent.contract, monitoringAgent); err != nil {
		return nil, err
	}
	socketProxy := newSocketProxyComposeRenderer()
	if err := registry.Register(socketProxy.contract, socketProxy); err != nil {
		return nil, err
	}
	localAutonomy := newLocalAutonomyPolicyRenderer()
	if err := registry.Register(localAutonomy.contract, localAutonomy); err != nil {
		return nil, err
	}
	homeAccess := newHomeAccessPolicyRenderer()
	if err := registry.Register(homeAccess.contract, homeAccess); err != nil {
		return nil, err
	}
	homeLANDiscovery := newHomeLANDiscoveryPolicyRenderer()
	if err := registry.Register(homeLANDiscovery.contract, homeLANDiscovery); err != nil {
		return nil, err
	}
	homeLANDNS := newHomeLANDNSPolicyRenderer()
	if err := registry.Register(homeLANDNS.contract, homeLANDNS); err != nil {
		return nil, err
	}
	homeDeviceAuthority := newHomeDeviceAuthorityPolicyRenderer()
	if err := registry.Register(homeDeviceAuthority.contract, homeDeviceAuthority); err != nil {
		return nil, err
	}
	basementIdentityVerification := newBasementIdentityTrustPolicyRenderer()
	if err := registry.Register(basementIdentityVerification.contract, basementIdentityVerification); err != nil {
		return nil, err
	}
	cloudIdentityAuthority := newCloudIdentityTrustPolicyRenderer()
	if err := registry.Register(cloudIdentityAuthority.contract, cloudIdentityAuthority); err != nil {
		return nil, err
	}
	if err := registerExecutorContractBundleRenderers(registry); err != nil {
		return nil, err
	}
	publicTLS := newPublicTLSExecutorContractRenderer()
	if err := registry.Register(publicTLS.contract, publicTLS); err != nil {
		return nil, err
	}
	internalPKI := newInternalPKIRenderer()
	if err := registry.Register(internalPKI.contract, internalPKI); err != nil {
		return nil, err
	}
	haAvailability := newHAAvailabilityRenderer()
	if err := registry.Register(haAvailability.contract, haAvailability); err != nil {
		return nil, err
	}
	immichWorkload := newImmichWorkloadBundleRenderer()
	if err := registry.Register(immichWorkload.contract, immichWorkload); err != nil {
		return nil, err
	}
	immichLiteWorkload := newImmichLiteWorkloadBundleRenderer()
	if err := registry.Register(immichLiteWorkload.contract, immichLiteWorkload); err != nil {
		return nil, err
	}
	cloudreveWorkload := newCloudreveWorkloadBundleRenderer()
	if err := registry.Register(cloudreveWorkload.contract, cloudreveWorkload); err != nil {
		return nil, err
	}
	vaultwardenWorkload := newVaultwardenWorkloadBundleRenderer()
	if err := registry.Register(vaultwardenWorkload.contract, vaultwardenWorkload); err != nil {
		return nil, err
	}
	jellyfinWorkload := newJellyfinWorkloadBundleRenderer()
	if err := registry.Register(jellyfinWorkload.contract, jellyfinWorkload); err != nil {
		return nil, err
	}
	forgejoWorkload := newForgejoWorkloadBundleRenderer()
	if err := registry.Register(forgejoWorkload.contract, forgejoWorkload); err != nil {
		return nil, err
	}
	embyWorkload := newEmbyWorkloadBundleRenderer()
	if err := registry.Register(embyWorkload.contract, embyWorkload); err != nil {
		return nil, err
	}
	passboltWorkload := newPassboltWorkloadBundleRenderer()
	if err := registry.Register(passboltWorkload.contract, passboltWorkload); err != nil {
		return nil, err
	}
	ntfyLive := newSingleContainerWorkloadBundleRenderer(ntfyLiveWorkload())
	if err := registry.Register(ntfyLive.contract, ntfyLive); err != nil {
		return nil, err
	}
	n8nWorkload := newN8nWorkloadBundleRenderer()
	if err := registry.Register(n8nWorkload.contract, n8nWorkload); err != nil {
		return nil, err
	}
	activepiecesWorkload := newActivepiecesWorkloadBundleRenderer()
	if err := registry.Register(activepiecesWorkload.contract, activepiecesWorkload); err != nil {
		return nil, err
	}
	opencloudWorkload := newOpencloudWorkloadBundleRenderer()
	if err := registry.Register(opencloudWorkload.contract, opencloudWorkload); err != nil {
		return nil, err
	}
	nextcloudWorkload := newNextcloudWorkloadBundleRenderer()
	if err := registry.Register(nextcloudWorkload.contract, nextcloudWorkload); err != nil {
		return nil, err
	}
	entePhotosWorkload := newEntePhotosWorkloadBundleRenderer()
	if err := registry.Register(entePhotosWorkload.contract, entePhotosWorkload); err != nil {
		return nil, err
	}
	navidromeWorkload := newNavidromeWorkloadBundleRenderer()
	if err := registry.Register(navidromeWorkload.contract, navidromeWorkload); err != nil {
		return nil, err
	}
	audiobookshelfWorkload := newAudiobookshelfWorkloadBundleRenderer()
	if err := registry.Register(audiobookshelfWorkload.contract, audiobookshelfWorkload); err != nil {
		return nil, err
	}
	esphomeWorkload := newEsphomeWorkloadBundleRenderer()
	if err := registry.Register(esphomeWorkload.contract, esphomeWorkload); err != nil {
		return nil, err
	}
	for _, newInternalWorkload := range internalWorkloadBundleRenderers {
		contract, renderer := newInternalWorkload()
		if err := registry.Register(contract, renderer); err != nil {
			return nil, err
		}
	}
	euroofficeWorkload := newEuroofficeWorkloadBundleRenderer()
	if err := registry.Register(euroofficeWorkload.contract, euroofficeWorkload); err != nil {
		return nil, err
	}
	mosquittoWorkload := newMosquittoWorkloadBundleRenderer()
	if err := registry.Register(mosquittoWorkload.contract, mosquittoWorkload); err != nil {
		return nil, err
	}
	zigbee2mqttWorkload := newZigbee2mqttWorkloadBundleRenderer()
	if err := registry.Register(zigbee2mqttWorkload.contract, zigbee2mqttWorkload); err != nil {
		return nil, err
	}
	immichPublicProxyWorkload := newImmichPublicProxyWorkloadBundleRenderer()
	if err := registry.Register(immichPublicProxyWorkload.contract, immichPublicProxyWorkload); err != nil {
		return nil, err
	}
	comfyUIWorkload := newComfyUIWorkloadBundleRenderer()
	if err := registry.Register(comfyUIWorkload.contract, comfyUIWorkload); err != nil {
		return nil, err
	}
	openHandsWorkload := newOpenHandsWorkloadBundleRenderer()
	if err := registry.Register(openHandsWorkload.contract, openHandsWorkload); err != nil {
		return nil, err
	}
	paperclipWorkload := newPaperclipWorkloadBundleRenderer()
	if err := registry.Register(paperclipWorkload.contract, paperclipWorkload); err != nil {
		return nil, err
	}
	hermesWorkload := newHermesWorkloadBundleRenderer()
	if err := registry.Register(hermesWorkload.contract, hermesWorkload); err != nil {
		return nil, err
	}
	speechKitWorkload := newSpeechKitWorkloadBundleRenderer()
	if err := registry.Register(speechKitWorkload.contract, speechKitWorkload); err != nil {
		return nil, err
	}
	immichKioskWorkload := newImmichKioskWorkloadBundleRenderer()
	if err := registry.Register(immichKioskWorkload.contract, immichKioskWorkload); err != nil {
		return nil, err
	}
	immichPowerToolsWorkload := newImmichPowerToolsWorkloadBundleRenderer()
	if err := registry.Register(immichPowerToolsWorkload.contract, immichPowerToolsWorkload); err != nil {
		return nil, err
	}
	for _, app := range PrivateServices() {
		workload, err := app.recipe()
		if err != nil {
			return nil, err
		}
		renderer := newSingleContainerWorkloadBundleRenderer(workload)
		if err := registry.Register(renderer.contract, renderer); err != nil {
			return nil, err
		}
	}
	for _, workload := range []singleContainerWorkload{searxngWorkload(), tikaWorkload(), doclingWorkload(), litellmWorkload(), qdrantWorkload(), workbenchHostWorkload(), opencodeWorkload(), forgejoRunnerWorkload(), dockurWindowsWorkload(), browserlessWorkload()} {
		renderer := newSingleContainerWorkloadBundleRenderer(workload)
		if err := registry.Register(renderer.contract, renderer); err != nil {
			return nil, err
		}
	}
	woodpeckerWorkload := newWoodpeckerWorkloadBundleRenderer()
	if err := registry.Register(woodpeckerWorkload.contract, woodpeckerWorkload); err != nil {
		return nil, err
	}
	redroidWorkload := newRedroidWorkloadBundleRenderer()
	if err := registry.Register(redroidWorkload.contract, redroidWorkload); err != nil {
		return nil, err
	}
	if len(AdmittedWorkloadReleases(wikiWorkloadModuleID)) > 0 {
		renderer := newSingleContainerWorkloadBundleRenderer(wikiWorkload())
		if err := registry.Register(renderer.contract, renderer); err != nil {
			return nil, err
		}
	}
	giteaWorkload := newGiteaWorkloadBundleRenderer()
	if err := registry.Register(giteaWorkload.contract, giteaWorkload); err != nil {
		return nil, err
	}
	pterodactylWorkload := newPterodactylWorkloadBundleRenderer()
	if err := registry.Register(pterodactylWorkload.contract, pterodactylWorkload); err != nil {
		return nil, err
	}
	for _, platform := range []gamePlatform{calagopusPlatform, pelicanPlatform} {
		gameWorkload := newGamePlatformWorkloadBundleRenderer(platform)
		if err := registry.Register(gameWorkload.contract, gameWorkload); err != nil {
			return nil, err
		}
	}
	paperlessWorkload := newPaperlessWorkloadBundleRenderer()
	if err := registry.Register(paperlessWorkload.contract, paperlessWorkload); err != nil {
		return nil, err
	}
	adguardHomeWorkload := newAdguardHomeWorkloadBundleRenderer()
	if err := registry.Register(adguardHomeWorkload.contract, adguardHomeWorkload); err != nil {
		return nil, err
	}
	guacamoleWorkload := newGuacamoleWorkloadBundleRenderer()
	if err := registry.Register(guacamoleWorkload.contract, guacamoleWorkload); err != nil {
		return nil, err
	}
	roundcubeWorkload := newRoundcubeWorkloadBundleRenderer()
	if err := registry.Register(roundcubeWorkload.contract, roundcubeWorkload); err != nil {
		return nil, err
	}
	stalwartWorkload := newStalwartWorkloadBundleRenderer()
	if err := registry.Register(stalwartWorkload.contract, stalwartWorkload); err != nil {
		return nil, err
	}
	privateAIWorkload := newPrivateAIWorkloadBundleRenderer()
	if err := registry.Register(privateAIWorkload.contract, privateAIWorkload); err != nil {
		return nil, err
	}
	anythingLLMWorkload := newAnythingLLMWorkloadBundleRenderer()
	if err := registry.Register(anythingLLMWorkload.contract, anythingLLMWorkload); err != nil {
		return nil, err
	}
	homeAssistantWorkload := newHomeAssistantWorkloadBundleRenderer()
	if err := registry.Register(homeAssistantWorkload.contract, homeAssistantWorkload); err != nil {
		return nil, err
	}
	basementCoreCompose := newBasementCoreComposeRenderer()
	if err := registry.Register(basementCoreCompose.contract, basementCoreCompose); err != nil {
		return nil, err
	}
	basementCoreOpenTofu := newBasementCoreOpenTofuRenderer()
	if err := registry.Register(basementCoreOpenTofu.contract, basementCoreOpenTofu); err != nil {
		return nil, err
	}
	basementCoreTerramate := newBasementCoreTerramateRenderer()
	if err := registry.Register(basementCoreTerramate.contract, basementCoreTerramate); err != nil {
		return nil, err
	}
	basementCoreLiteCompose := newBasementCoreLiteComposeBoundRenderer()
	if err := registry.Register(basementCoreLiteCompose.inner.contract, basementCoreLiteCompose); err != nil {
		return nil, err
	}
	basementCoreLiteOpenTofu := newBasementCoreLiteOpenTofuBoundRenderer()
	if err := registry.Register(basementCoreLiteOpenTofu.contract, basementCoreLiteOpenTofu); err != nil {
		return nil, err
	}
	basementCoreLiteTerramate := newBasementCoreLiteTerramateRenderer()
	if err := registry.Register(basementCoreLiteTerramate.contract, basementCoreLiteTerramate); err != nil {
		return nil, err
	}
	cloudCoreCompose := newCloudCoreComposeRenderer()
	if err := registry.Register(cloudCoreCompose.contract, cloudCoreCompose); err != nil {
		return nil, err
	}
	cloudStandaloneCoreCompose := newCloudStandaloneCoreComposeRenderer()
	if err := registry.Register(cloudStandaloneCoreCompose.contract, cloudStandaloneCoreCompose); err != nil {
		return nil, err
	}
	cloudCoreOpenTofu := newCloudCoreOpenTofuRenderer()
	if err := registry.Register(cloudCoreOpenTofu.contract, cloudCoreOpenTofu); err != nil {
		return nil, err
	}
	cloudStandaloneCoreOpenTofu := newCloudStandaloneCoreOpenTofuRenderer()
	if err := registry.Register(cloudStandaloneCoreOpenTofu.contract, cloudStandaloneCoreOpenTofu); err != nil {
		return nil, err
	}
	cloudCoreTerramate := newCloudCoreTerramateRenderer()
	if err := registry.Register(cloudCoreTerramate.contract, cloudCoreTerramate); err != nil {
		return nil, err
	}
	cloudStandaloneCoreTerramate := newCloudStandaloneCoreTerramateRenderer()
	if err := registry.Register(cloudStandaloneCoreTerramate.contract, cloudStandaloneCoreTerramate); err != nil {
		return nil, err
	}
	cloudJoinedCoreCompose := newCloudJoinedCoreComposeRenderer()
	if err := registry.Register(cloudJoinedCoreCompose.contract, cloudJoinedCoreCompose); err != nil {
		return nil, err
	}
	cloudJoinedCoreOpenTofu := newCloudJoinedCoreOpenTofuRenderer()
	if err := registry.Register(cloudJoinedCoreOpenTofu.contract, cloudJoinedCoreOpenTofu); err != nil {
		return nil, err
	}
	cloudJoinedCoreTerramate := newCloudJoinedCoreTerramateRenderer()
	if err := registry.Register(cloudJoinedCoreTerramate.contract, cloudJoinedCoreTerramate); err != nil {
		return nil, err
	}
	for _, companion := range newTerramateCompanionRenderers() {
		if err := registry.Register(companion.contract, companion); err != nil {
			return nil, err
		}
	}
	coolifyAdapter := newCoolifyRuntimeAdapterRenderer()
	if err := registry.Register(coolifyAdapter.contract, coolifyAdapter); err != nil {
		return nil, err
	}
	standaloneComposeAdapter := newStandaloneComposeRuntimeAdapterRenderer()
	if err := registry.Register(standaloneComposeAdapter.contract, standaloneComposeAdapter); err != nil {
		return nil, err
	}
	komodoCore := newKomodoCoreRenderer()
	komodoBootstrap := newKomodoBootstrapRenderer()
	if err := registry.Register(MarketplaceCoolifyRendererContract(), marketplaceCoolifyRenderer{}); err != nil {
		return nil, err
	}
	// Runtipi is an explicit, non-default Marketplace alternative; its
	// workload adapter runs Files on that same installation.
	if err := registry.Register(MarketplaceRuntipiRendererContract(), marketplaceRuntipiRenderer{}); err != nil {
		return nil, err
	}
	runtipiAdapter := newRuntipiRuntimeAdapterRenderer()
	if err := registry.Register(runtipiAdapter.contract, runtipiAdapter); err != nil {
		return nil, err
	}
	if err := registry.Register(KomodoBootstrapRendererContract(), komodoBootstrap); err != nil {
		return nil, err
	}
	if err := registry.Register(komodoCore.contract, komodoCore); err != nil {
		return nil, err
	}
	komodoPeriphery := newKomodoPeripheryRenderer()
	if err := registry.Register(komodoPeriphery.contract, komodoPeriphery); err != nil {
		return nil, err
	}
	for _, extension := range productRegistryExtensions {
		if err := extension(registry); err != nil {
			return nil, err
		}
	}
	return registry, nil
}

type securityBaselineHostPolicyRenderer struct {
	policy   []byte
	contract RendererContract
}

func (r securityBaselineHostPolicyRenderer) RenderUnit(ctx context.Context, unit RenderUnit) ([]UnitOutput, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if err := validateSecurityBaselineUnit(unit, r.contract); err != nil {
		return nil, err
	}
	if len(r.policy) == 0 || securitybaseline.ContractHash(r.policy) != r.contract.ContractHash {
		return nil, fail(ErrOutputChanged, "renderer.security-baseline.policy", "embedded host policy does not match its registered contract hash")
	}
	return []UnitOutput{{Ref: securityBaselineOutputRef, Bytes: append([]byte(nil), r.policy...)}}, nil
}

//nolint:gocyclo // Keep the exact fail-closed authority checks linear and auditable at this renderer boundary.
func validateSecurityBaselineUnit(unit RenderUnit, contract RendererContract) error {
	path := "resolvedPlan.modules." + securityBaselineModuleID + ".renderUnits." + securityBaselineUnitID
	if unit.ModuleID() != securityBaselineModuleID || unit.ID() != securityBaselineUnitID {
		return fail(ErrInvalidPlan, path, "renderer accepts only %s/%s", securityBaselineModuleID, securityBaselineUnitID)
	}
	if unit.Kind() != contract.Kind || unit.RendererRef() != contract.RendererRef || unit.TemplateRef() != contract.TemplateRef || unit.Version() != contract.Version || unit.ContractHash() != contract.ContractHash {
		return fail(ErrOutputChanged, path, "render-unit implementation identity differs from the registered security-baseline contract")
	}
	if unit.InstanceScope() != "node-local" {
		return fail(ErrInvalidPlan, path+".instances."+unit.InstanceID()+".scope", "security baseline must be node-local")
	}
	if _, present := unit.SiteRef(); !present {
		return fail(ErrInvalidPlan, path+".instances."+unit.InstanceID()+".siteRef", "an exact site is required")
	}
	if _, present := unit.NodeRef(); !present {
		return fail(ErrInvalidPlan, path+".instances."+unit.InstanceID()+".nodeRef", "an exact node is required")
	}
	if _, present := unit.DaemonRef(); present {
		return fail(ErrInvalidPlan, path+".instances."+unit.InstanceID()+".daemonRef", "host policy must not bind a runtime daemon")
	}
	if _, present := unit.DaemonInstanceRef(); present {
		return fail(ErrInvalidPlan, path+".instances."+unit.InstanceID()+".daemonInstanceRef", "host policy must not bind a runtime daemon instance")
	}
	if _, present := unit.DaemonEngine(); present {
		return fail(ErrInvalidPlan, path+".instances."+unit.InstanceID()+".daemonEngine", "host policy must not receive a daemon engine")
	}
	if _, present := unit.DaemonSocketPath(); present {
		return fail(ErrInvalidPlan, path+".instances."+unit.InstanceID()+".daemonSocketPath", "host policy must not receive a daemon socket")
	}
	if len(unit.PublicInputRefs()) != 0 || len(unit.SecretInputRefs()) != 0 || !emptyJSONObject(unit.ValuesJSON()) || !emptyJSONObject(unit.SecretRefsJSON()) {
		return fail(ErrInvalidPlan, path+".inputs", "security-baseline v1.0.0 is an input-free policy contract")
	}
	if !emptyJSONArray(unit.ServiceEndpointsJSON()) || !emptyJSONArray(unit.ProvidedInterfacesJSON()) || !emptyJSONArray(unit.RequiredInterfacesJSON()) || !emptyJSONArray(unit.RuntimeNetworkBindingsJSON()) {
		return fail(ErrInvalidPlan, path+".interfaces", "host policy must not widen service, daemon, or runtime-network authority")
	}
	var placement struct {
		Scope       string `json:"scope"`
		Cardinality string `json:"cardinality"`
		DaemonRef   string `json:"daemonRef,omitempty"`
	}
	if err := json.Unmarshal(unit.PlacementJSON(), &placement); err != nil || placement.Scope != "node-local" || placement.Cardinality != "one-per-node" || placement.DaemonRef != "" {
		return fail(ErrInvalidPlan, path+".placement", "security baseline requires exact node-local/one-per-node placement")
	}
	outputs := unit.DeclaredOutputs()
	if len(outputs) != 1 || outputs[0] != securityBaselineOutputRef {
		return fail(ErrInvalidPlan, path+".outputs", "security baseline requires exactly output %q", securityBaselineOutputRef)
	}
	return nil
}

func emptyJSONObject(value []byte) bool {
	return bytes.Equal(bytes.TrimSpace(value), []byte("{}"))
}

func emptyJSONArray(value []byte) bool {
	return bytes.Equal(bytes.TrimSpace(value), []byte("[]"))
}
