package architecturev2renderer

import (
	"context"
	"encoding/json"
	"reflect"
	"strings"

	"github.com/kombifyio/stackkits/internal/engine"
	"github.com/kombifyio/stackkits/internal/hassoidc"
)

const (
	homeAssistantWorkloadModuleID    = "stackkits-home-assistant-runtime"
	homeAssistantWorkloadUnitID      = "home-assistant"
	homeAssistantWorkloadTemplateRef = "builtin://workloads/home-assistant/bundle/v2.json"
	homeAssistantWorkloadVersion     = "2.0.0"
	homeAssistantWorkloadOutputRef   = "workloads/home-assistant/bundle.json"
)

const homeAssistantWorkloadRendererSchema = `stackkit.workload-bundle/v2|HomeAssistantWorkloadBundle|application-adapter|route:authority-bound-module-route-v1|provider-lifecycle:not-owned|components:home-assistant|release:` +
	homeAssistantRelease + `|secret-material:not-included|native-product-mcp:/api/mcp|config-baseline:http-trusted-proxies+homelab-name+user-automation-includes|entrypoint:non-overwriting-user-config-v1|kombify-notify:owner-setting-rest-notify-v1|lan-discovery:home-only-opt-in|matter-server:optional-matterjs-server-` +
	homeAssistantMatterServerRelease + `-host-ipv6-mdns-private-unix-socket-ha-loopback-5580|homekit-bridge-lan:optional-private-rfc1918-hap-21064-v1|oidc:` + hassoidc.Version + `|patch:` + hassoidc.PatchVersion + `|patch-sha:` + hassoidc.PatchSHA256 + `|artifact:` + hassoidc.SHA256

// The baseline and the seeding entrypoint are pure config renderers of the
// engine registry (config/home-assistant-configuration-yaml and
// config/home-assistant-init-script), shared with the #AppModuleV3 pilot.
const homeAssistantInitScript = engine.HomeAssistantInitScript

func renderHomeAssistantConfigurationYAML(host string, notify bool) string {
	return engine.HomeAssistantConfigurationYAML(host, notify)
}

func renderHomeAssistantInitScript(matter, homeKit bool) string {
	return engine.HomeAssistantInitScriptFor(matter, homeKit)
}

type HomeAssistantWorkloadBundleDescriptor struct {
	WorkloadRef     string
	ModuleRef       string
	Release         string
	SiteRef         string
	NodeRef         string
	InstanceRef     string
	HomeKitBridgeIP string
	EntryComponent  SelectedPaaSWorkloadComponentDescriptor
	Components      []SelectedPaaSWorkloadComponentDescriptor
	Route           ApplicationDeliveryRouteDescriptor
}

func HomeAssistantWorkloadBundleRendererContract() RendererContract {
	return workloadBundleContract(homeAssistantWorkloadTemplateRef, homeAssistantWorkloadVersion, homeAssistantWorkloadRendererSchema)
}

type homeAssistantWorkloadBundleRenderer struct{ contract RendererContract }

func newHomeAssistantWorkloadBundleRenderer() homeAssistantWorkloadBundleRenderer {
	return homeAssistantWorkloadBundleRenderer{contract: HomeAssistantWorkloadBundleRendererContract()}
}

func (r homeAssistantWorkloadBundleRenderer) RenderUnit(ctx context.Context, unit RenderUnit) ([]UnitOutput, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	bundle, err := validateHomeAssistantWorkloadUnit(unit, r.contract)
	if err != nil {
		return nil, err
	}
	data, err := json.Marshal(bundle)
	if err != nil {
		return nil, wrap(ErrRendererFailure, "renderer.home-assistant-workload", "marshal governed workload bundle", err)
	}
	return []UnitOutput{{Ref: homeAssistantWorkloadOutputRef, Bytes: append(data, '\n')}}, nil
}

func ParseHomeAssistantWorkloadBundle(data []byte) (HomeAssistantWorkloadBundleDescriptor, error) {
	path := "homeAssistantWorkloadBundle"
	var bundle selectedPaaSWorkloadBundle
	if err := decodeStrict(data, &bundle); err != nil {
		return HomeAssistantWorkloadBundleDescriptor{}, wrap(ErrInvalidPlan, path, "decode closed Home Assistant workload bundle", err)
	}
	if bundle.APIVersion != "stackkit.workload-bundle/v2" || bundle.Kind != "HomeAssistantWorkloadBundle" ||
		bundle.Workload.Ref != "smart-home" || bundle.Workload.AlternativeRef != "home-assistant" ||
		bundle.Workload.ModuleRef != homeAssistantWorkloadModuleID || bundle.Workload.Release != homeAssistantRelease ||
		bundle.Workload.Delivery != "application-adapter" || bundle.Workload.EntryComponent != homeAssistantWorkloadUnitID ||
		bundle.Ownership.ExecutionAdapter != "selected-application-adapter" ||
		bundle.Ownership.ProviderLifecycle != "not-owned" || bundle.Ownership.Credentials != "opaque-references-only" {
		return HomeAssistantWorkloadBundleDescriptor{}, fail(ErrInvalidPlan, path, "workload or ownership identity differs from the closed Home Assistant "+homeAssistantRelease+" contract")
	}
	if len(bundle.SecretRefs) != 0 {
		return HomeAssistantWorkloadBundleDescriptor{}, fail(ErrInvalidPlan, path+".secretRefs", "Home Assistant contract accepts no secret material")
	}
	if err := validateHomeAssistantConfigFiles(bundle.ConfigFiles, homeAssistantNotifyEnabled(bundle.Components), homeAssistantMatterEnabled(bundle.Components), homeAssistantHomeKitEnabled(bundle.Components), path+".configFiles"); err != nil {
		return HomeAssistantWorkloadBundleDescriptor{}, err
	}
	components, err := validateHomeAssistantRuntimeComponents(bundle.Components, bundle.DeliveryRoute, bundle.Target.SiteRef, path+".components")
	if err != nil {
		return HomeAssistantWorkloadBundleDescriptor{}, err
	}
	if err := validateHomeAssistantServiceEndpoint(bundle.Route, path+".route"); err != nil {
		return HomeAssistantWorkloadBundleDescriptor{}, err
	}
	if bundle.DeliveryRoute != nil {
		if err := validateParsedApplicationDeliveryRoute(*bundle.DeliveryRoute, homeAssistantWorkloadModuleID, "smart-home", 8123, path+".deliveryRoute"); err != nil {
			return HomeAssistantWorkloadBundleDescriptor{}, err
		}
	}
	descriptor := HomeAssistantWorkloadBundleDescriptor{
		WorkloadRef: "smart-home", ModuleRef: homeAssistantWorkloadModuleID, Release: homeAssistantRelease,
		SiteRef: bundle.Target.SiteRef, NodeRef: bundle.Target.NodeRef, InstanceRef: bundle.Target.InstanceRef,
		HomeKitBridgeIP: homeAssistantHomeKitBridgeIP(components),
		Components:      make([]SelectedPaaSWorkloadComponentDescriptor, len(components)),
	}
	if bundle.DeliveryRoute != nil {
		descriptor.Route = bundle.DeliveryRoute.descriptor()
	}
	for index, component := range components {
		descriptor.Components[index] = SelectedPaaSWorkloadComponentDescriptor{
			ID: component.ID, Lifecycle: component.Lifecycle,
			ImageRef: component.Image.Ref, ImageDigest: component.Image.Digest,
		}
		if component.ID == bundle.Workload.EntryComponent {
			descriptor.EntryComponent = descriptor.Components[index]
		}
	}
	return descriptor, nil
}

func validateHomeAssistantWorkloadUnit(unit RenderUnit, contract RendererContract) (selectedPaaSWorkloadBundle, error) {
	path := "resolvedPlan.modules." + homeAssistantWorkloadModuleID + ".renderUnits." + homeAssistantWorkloadUnitID
	if unit.ModuleID() != homeAssistantWorkloadModuleID || unit.ID() != homeAssistantWorkloadUnitID {
		return selectedPaaSWorkloadBundle{}, fail(ErrInvalidPlan, path, "renderer accepts only %s/%s", homeAssistantWorkloadModuleID, homeAssistantWorkloadUnitID)
	}
	if unit.Kind() != contract.Kind || unit.RendererRef() != contract.RendererRef ||
		unit.TemplateRef() != contract.TemplateRef || unit.Version() != contract.Version ||
		unit.ContractHash() != contract.ContractHash {
		return selectedPaaSWorkloadBundle{}, fail(ErrOutputChanged, path, "render-unit implementation identity differs from the registered Home Assistant workload contract")
	}
	engine, hasEngine := unit.RuntimeEngine()
	imageRef, hasImage := unit.ContainerImageRef()
	imageDigest, hasDigest := unit.ContainerImageDigest()
	entry, hasEntry := unit.RuntimeEntryComponentRef()
	if unit.RuntimeKind() != "container" || unit.RuntimeDelivery() != "application-adapter" ||
		!hasEngine || engine != "docker" || !hasImage || imageRef != homeAssistantImageRef ||
		!hasDigest || imageDigest != homeAssistantImageDigest || !hasEntry || entry != homeAssistantWorkloadUnitID {
		return selectedPaaSWorkloadBundle{}, fail(ErrInvalidPlan, path+".runtime", "runtime identity must match the exact Home Assistant "+homeAssistantRelease+" contract")
	}
	siteRef, hasSite := unit.SiteRef()
	nodeRef, hasNode := unit.NodeRef()
	if unit.InstanceScope() != "node-local" || !hasSite || !hasNode ||
		!exactStringList(unit.LogicalSiteRefs(), []string{siteRef}) ||
		!exactStringList(unit.LogicalNodeRefs(), []string{nodeRef}) {
		return selectedPaaSWorkloadBundle{}, fail(ErrInvalidPlan, path+".instances", "Home Assistant requires one exact node-local target")
	}
	_, hasDaemonRef := unit.DaemonRef()
	_, hasDaemonInstance := unit.DaemonInstanceRef()
	_, hasDaemonEngine := unit.DaemonEngine()
	_, hasDaemonSocket := unit.DaemonSocketPath()
	if hasDaemonRef || hasDaemonInstance || hasDaemonEngine || hasDaemonSocket {
		return selectedPaaSWorkloadBundle{}, fail(ErrInvalidPlan, path+".instances", "selected-PaaS workload receives no daemon or socket authority")
	}
	deliveryRoute, settings, err := validateApplicationDeliveryInputsWithSettings(
		unit, homeAssistantWorkloadModuleID, "smart-home", 8123,
		[]string{homeAssistantNotifySettingRef, HomeAssistantLANDiscoverySettingRef, HomeAssistantMatterServerSettingRef, HomeAssistantHomeKitSettingRef},
		path+".inputs",
	)
	if err != nil {
		return selectedPaaSWorkloadBundle{}, err
	}
	if len(unit.SecretInputRefs()) != 0 || !emptyJSONObject(unit.SecretRefsJSON()) ||
		!emptyJSONArray(unit.ProvidedInterfacesJSON()) || !emptyJSONArray(unit.RequiredInterfacesJSON()) ||
		!emptyJSONArray(unit.PrivilegedInterfaceApprovalsJSON()) || !emptyJSONArray(unit.RuntimeNetworkBindingsJSON()) {
		return selectedPaaSWorkloadBundle{}, fail(ErrInvalidPlan, path+".inputs", "Home Assistant bundle accepts no free inputs or host authority")
	}
	var placement struct {
		Scope       string `json:"scope"`
		Cardinality string `json:"cardinality"`
	}
	if err := decodeStrict(unit.PlacementJSON(), &placement); err != nil ||
		placement.Scope != "node-local" || placement.Cardinality != "one-per-node" {
		return selectedPaaSWorkloadBundle{}, fail(ErrInvalidPlan, path+".placement", "requires exact node-local/one-per-node placement")
	}
	if outputs := unit.DeclaredOutputs(); len(outputs) != 1 || outputs[0] != homeAssistantWorkloadOutputRef {
		return selectedPaaSWorkloadBundle{}, fail(ErrInvalidPlan, path+".outputs", "requires exactly output %q", homeAssistantWorkloadOutputRef)
	}
	var components []selectedPaaSRuntimeComponent
	if err := decodeStrict(unit.RuntimeComponentsJSON(), &components); err != nil {
		return selectedPaaSWorkloadBundle{}, wrap(ErrInvalidPlan, path+".runtime.components", "decode closed component graph", err)
	}
	components, err = materializeHomeAssistantLANDiscoveryAndMatter(components, settings, deliveryRoute, siteRef, path+".inputs")
	if err != nil {
		return selectedPaaSWorkloadBundle{}, err
	}
	for index := range components {
		if err := validateHomeAssistantNotify(homeAssistantWorkloadModuleID, components[index], path+".runtime.components"); err != nil {
			return selectedPaaSWorkloadBundle{}, err
		}
		if err := materializeHomeAssistantNotify(&components[index], settings, path+".inputs"); err != nil {
			return selectedPaaSWorkloadBundle{}, err
		}
	}
	components, err = validateHomeAssistantRuntimeComponents(components, deliveryRoute, siteRef, path+".runtime.components")
	if err != nil {
		return selectedPaaSWorkloadBundle{}, err
	}
	var endpoints []selectedPaaSServiceEndpoint
	if err := decodeStrict(unit.ServiceEndpointsJSON(), &endpoints); err != nil || len(endpoints) != 1 {
		return selectedPaaSWorkloadBundle{}, fail(ErrInvalidPlan, path+".serviceEndpoints", "requires one exact smart-home endpoint")
	}
	if err := validateHomeAssistantServiceEndpoint(endpoints[0], path+".serviceEndpoints"); err != nil {
		return selectedPaaSWorkloadBundle{}, err
	}
	host := ""
	if deliveryRoute != nil {
		host = strings.TrimSpace(deliveryRoute.Host)
	}
	bundle := selectedPaaSWorkloadBundle{
		APIVersion: "stackkit.workload-bundle/v2", Kind: "HomeAssistantWorkloadBundle",
		SecretRefs: map[string]string{}, Components: components, Route: endpoints[0], DeliveryRoute: deliveryRoute,
		ConfigFiles: []selectedPaaSConfigFile{
			{Path: "/config/configuration.yaml", Body: renderHomeAssistantConfigurationYAML(host, homeAssistantNotifyEnabled(components))},
			{Path: "/config/stackkits-init.sh", Body: renderHomeAssistantInitScript(homeAssistantMatterEnabled(components), homeAssistantHomeKitEnabled(components))},
		},
	}
	bundle.Workload.Ref, bundle.Workload.AlternativeRef = "smart-home", "home-assistant"
	bundle.Workload.ModuleRef, bundle.Workload.Release = homeAssistantWorkloadModuleID, homeAssistantRelease
	bundle.Workload.Delivery, bundle.Workload.EntryComponent = "application-adapter", entry
	bundle.Target.SiteRef, bundle.Target.NodeRef, bundle.Target.InstanceRef = siteRef, nodeRef, unit.InstanceID()
	bundle.Ownership.ExecutionAdapter = "selected-application-adapter"
	bundle.Ownership.ProviderLifecycle = "not-owned"
	bundle.Ownership.Credentials = "opaque-references-only"
	return bundle, nil
}

func validateHomeAssistantRuntimeComponents(
	components []selectedPaaSRuntimeComponent,
	deliveryRoute *applicationDeliveryRoute,
	siteRef, path string,
) ([]selectedPaaSRuntimeComponent, error) {
	if len(components) < 1 || len(components) > 4 {
		return nil, fail(ErrInvalidPlan, path, "Home Assistant runtime graph differs from the closed "+homeAssistantRelease+" contract")
	}
	matterEnabled := homeAssistantMatterEnabled(components)
	homeKitEnabled := homeAssistantHomeKitEnabled(components)
	wantCount := 1
	if matterEnabled {
		wantCount += 2
	}
	if homeKitEnabled {
		wantCount++
	}
	if len(components) != wantCount {
		return nil, fail(ErrInvalidPlan, path, "Home Assistant runtime graph differs from the closed "+homeAssistantRelease+" contract")
	}
	seen := make(map[string]struct{}, len(components))
	hasEntry, hasMatterInit, hasMatterServer, hasHomeKit := false, false, false, false
	for _, component := range components {
		if _, duplicate := seen[component.ID]; duplicate {
			return nil, fail(ErrInvalidPlan, path, "Home Assistant runtime graph declares duplicate component %q", component.ID)
		}
		seen[component.ID] = struct{}{}
		switch component.ID {
		case homeAssistantWorkloadUnitID:
			hasEntry = true
			if component.Lifecycle != "daemon" ||
				!exactStringList(component.Entrypoint, []string{"/bin/sh", "/config/stackkits-init.sh"}) ||
				component.Image.Ref != homeAssistantImageRef || component.Image.Digest != homeAssistantImageDigest ||
				component.Health.Kind != "http" || component.Health.Path != "/" || component.Health.Port != 8123 ||
				component.HostNetwork || !exactStringList(component.NetworkRefs, []string{"home-assistant-internal"}) {
				return nil, fail(ErrInvalidPlan, path, "Home Assistant runtime graph differs from the closed "+homeAssistantRelease+" contract")
			}
			if matterEnabled {
				if !exactStringList(component.DependsOn, []string{homeAssistantMatterSocketInitComponentID}) {
					return nil, fail(ErrInvalidPlan, path+".dependsOn", "Home Assistant requires matter-socket-init when Matter Server is enabled")
				}
			} else if len(component.DependsOn) != 0 {
				return nil, fail(ErrInvalidPlan, path+".dependsOn", "Home Assistant carries no component dependency when Matter Server is off")
			}
			if err := validateHomeIdentityRights(homeAssistantWorkloadModuleID, component, path); err != nil {
				return nil, err
			}
			if err := validateHomeAssistantNotify(homeAssistantWorkloadModuleID, component, path); err != nil {
				return nil, err
			}
			want := map[string]selectedPaaSRuntimeVolume{
				"config": {ID: "config", Target: "/config", Class: "persistent", Backup: true},
			}
			if matterEnabled {
				want[homeAssistantMatterSocketVolumeID] = homeAssistantMatterSharedSocketVolume()
			}
			if homeKitEnabled {
				want[homeAssistantHomeKitSocketVolumeID] = homeAssistantHomeKitSocketVolume()
			}
			if len(component.Volumes) != len(want) {
				return nil, fail(ErrInvalidPlan, path+".volumes", "Home Assistant volumes differ from the closed contract")
			}
			for _, volume := range component.Volumes {
				expected, ok := want[volume.ID]
				if !ok || !reflect.DeepEqual(volume, expected) {
					return nil, fail(ErrInvalidPlan, path+".volumes", "Home Assistant volume %q differs from the closed contract", volume.ID)
				}
				delete(want, volume.ID)
			}
		case homeAssistantMatterSocketInitComponentID:
			hasMatterInit = true
			if deliveryRoute == nil || !engine.HomeCore(deliveryRoute.CoreModuleRef) || siteRef == "cloud" {
				return nil, fail(ErrInvalidPlan, path, "Matter Server companion is admitted on Home sites with a Home core only")
			}
			if err := validateHomeIdentityRights(homeAssistantWorkloadModuleID, component, path); err != nil {
				return nil, err
			}
			if err := validateHomeAssistantNotify(homeAssistantWorkloadModuleID, component, path); err != nil {
				return nil, err
			}
			if err := validateHomeAssistantMatterSocketInitComponent(component, path); err != nil {
				return nil, err
			}
		case homeAssistantMatterServerComponentID:
			hasMatterServer = true
			if deliveryRoute == nil || !engine.HomeCore(deliveryRoute.CoreModuleRef) || siteRef == "cloud" {
				return nil, fail(ErrInvalidPlan, path, "Matter Server companion is admitted on Home sites with a Home core only")
			}
			if err := validateHomeIdentityRights(homeAssistantWorkloadModuleID, component, path); err != nil {
				return nil, err
			}
			if err := validateHomeAssistantNotify(homeAssistantWorkloadModuleID, component, path); err != nil {
				return nil, err
			}
			if err := validateHomeAssistantMatterComponent(component, path); err != nil {
				return nil, err
			}
		case homeAssistantHomeKitComponentID:
			hasHomeKit = true
			if deliveryRoute == nil || !engine.HomeCore(deliveryRoute.CoreModuleRef) || siteRef == "cloud" ||
				(deliveryRoute.Exposure != "local" && deliveryRoute.Exposure != "remote-private") {
				return nil, fail(ErrInvalidPlan, path, "HomeKit Bridge companion is admitted only for routed private Home Core deployments (local or remote-private)")
			}
			if err := validateHomeIdentityRights(homeAssistantWorkloadModuleID, component, path); err != nil {
				return nil, err
			}
			if err := validateHomeAssistantNotify(homeAssistantWorkloadModuleID, component, path); err != nil {
				return nil, err
			}
			if err := validateHomeAssistantHomeKitComponent(component, path); err != nil {
				return nil, err
			}
		default:
			return nil, fail(ErrInvalidPlan, path, "Home Assistant runtime graph differs from the closed "+homeAssistantRelease+" contract")
		}
	}
	if !hasEntry {
		return nil, fail(ErrInvalidPlan, path, "Home Assistant runtime graph requires the home-assistant entry component")
	}
	if matterEnabled && (!hasMatterInit || !hasMatterServer) {
		return nil, fail(ErrInvalidPlan, path, "Matter Server runtime graph requires both matter-socket-init and matter-server components")
	}
	if homeKitEnabled && !hasHomeKit {
		return nil, fail(ErrInvalidPlan, path, "HomeKit Bridge runtime graph requires the homekit-bridge-lan component")
	}
	return components, nil
}

func validateHomeAssistantConfigFiles(files []selectedPaaSConfigFile, notify, matter, homeKit bool, path string) error {
	wantInit := engine.HomeAssistantInitScriptFor(matter, homeKit)
	if len(files) != 2 || files[0].Path != "/config/configuration.yaml" ||
		files[1].Path != "/config/stackkits-init.sh" || files[1].Body != wantInit {
		return fail(ErrInvalidPlan, path, "Home Assistant requires the closed /config/configuration.yaml and /config/stackkits-init.sh baseline")
	}
	body := files[0].Body
	if !strings.Contains(body, "name: Homelab") || !strings.Contains(body, "use_x_forwarded_for: true") || !strings.Contains(body, "trusted_proxies:") {
		return fail(ErrInvalidPlan, path, "Home Assistant baseline must name Homelab and trust reverse-proxy headers")
	}
	if !homeAssistantNotifyConfigurationConsistent(body, notify) {
		return fail(ErrInvalidPlan, path, "Home Assistant baseline includes the kombify notify platform exactly when the owner enabled it")
	}
	if strings.Contains(body, "external_url:") && !strings.Contains(body, "external_url: https://") {
		return fail(ErrInvalidPlan, path, "Home Assistant remote URL must be HTTPS")
	}
	return nil
}

func validateHomeAssistantServiceEndpoint(endpoint selectedPaaSServiceEndpoint, path string) error {
	if endpoint.ServiceRef != "smart-home" || endpoint.UpstreamProtocol != "http" || endpoint.TargetPort != 8123 ||
		endpoint.RequiredPrivilege != "user" || endpoint.OriginSelector != "control-authority-site" ||
		endpoint.HealthRef != "home-assistant-http" || !validBundleApplicationIngressAuth(endpoint.IngressAuth) || endpoint.Data.BindingRef != "smart-home" ||
		endpoint.Data.Locality != "primary-site" || !exactStringList(endpoint.Data.RequiredClasses, []string{"personal"}) ||
		!exactStringList(endpoint.AllowedIngressProtocols, []string{"http", "https"}) ||
		!sameStringSet(endpoint.AllowedExposures, []string{"local", "remote-private", "public"}) {
		return fail(ErrInvalidPlan, path, "smart-home route authority differs from the governed Home Assistant endpoint")
	}
	return nil
}
