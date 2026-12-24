package architecturev2renderer

import (
	"reflect"
	"strings"

	"github.com/kombifyio/stackkits/internal/engine"
	"github.com/kombifyio/stackkits/internal/hassoidc"
)

const homeAssistantWorkloadRendererSchema = `stackkit.workload-bundle/v2|HomeAssistantWorkloadBundle|application-adapter|route:authority-bound-module-route-v1|provider-lifecycle:not-owned|components:home-assistant|release:` +
	homeAssistantRelease + `|secret-material:not-included|native-product-mcp:/api/mcp|config-baseline:http-trusted-proxies+homelab-name+user-automation-includes|entrypoint:non-overwriting-user-config-v1|kombify-notify:owner-setting-rest-notify-v1|lan-discovery:home-only-opt-in|matter-server:optional-matterjs-server-` +
	homeAssistantMatterServerRelease + `-host-ipv6-mdns-private-unix-socket-ha-loopback-5580|homekit-bridge-lan:optional-private-rfc1918-hap-21064-v1|lan-discovery:home-default-on-mdns-browse-private-unix-socket-v1|kombify-integration-v1|oidc:` + hassoidc.Version + `|patch:` + hassoidc.PatchVersion + `|patch-sha:` + hassoidc.PatchSHA256 + `|artifact:` + hassoidc.SHA256

func validateHomeAssistantRuntimeComponents(
	components []selectedPaaSRuntimeComponent,
	deliveryRoute *applicationDeliveryRoute,
	siteRef, path string,
) ([]selectedPaaSRuntimeComponent, error) {
	if len(components) < 1 || len(components) > 5 {
		return nil, fail(ErrInvalidPlan, path, "Home Assistant runtime graph differs from the closed "+homeAssistantRelease+" contract")
	}
	matterEnabled := homeAssistantMatterEnabled(components)
	homeKitEnabled := homeAssistantHomeKitEnabled(components)
	lanDiscoveryEnabled := homeAssistantLANDiscoveryEnabled(components)
	wantCount := 1
	if lanDiscoveryEnabled {
		wantCount++
	}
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
			if lanDiscoveryEnabled {
				want[engine.HomeAssistantLANDiscoverySocketVolumeID] = homeAssistantLANDiscoverySocketVolume()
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
		case homeAssistantLANDiscoveryComponentID:
			if deliveryRoute == nil || !engine.HomeCore(deliveryRoute.CoreModuleRef) || siteRef == "cloud" {
				return nil, fail(ErrInvalidPlan, path, "the LAN discovery helper is admitted on Home sites with a Home core only")
			}
			if err := validateHomeAssistantLANDiscoveryComponent(component, path); err != nil {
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

func validateHomeAssistantConfigFiles(files []selectedPaaSConfigFile, notify, matter, homeKit, lanDiscovery bool, path string) error {
	wantInit := engine.HomeAssistantInitScriptFor(matter, homeKit, lanDiscovery)
	if len(files) != 2 || files[0].Path != "/config/configuration.yaml" ||
		files[1].Path != "/config/stackkits-init.sh" || files[1].Body != wantInit {
		return fail(ErrInvalidPlan, path, "Home Assistant requires the closed /config/configuration.yaml and /config/stackkits-init.sh baseline")
	}
	body := files[0].Body
	if !strings.Contains(body, "name: Homelab") || !strings.Contains(body, "use_x_forwarded_for: true") || !strings.Contains(body, "trusted_proxies:") {
		return fail(ErrInvalidPlan, path, "Home Assistant baseline must name Homelab and trust reverse-proxy headers")
	}
	if !strings.Contains(body, "\nkombify:\n") || !strings.Contains(body, "\nstackkits:\n") {
		return fail(ErrInvalidPlan, path, "Home Assistant baseline must load the mounted kombify and StackKits integrations")
	}
	if !homeAssistantNotifyConfigurationConsistent(body, notify) {
		return fail(ErrInvalidPlan, path, "Home Assistant baseline includes the kombify notify platform exactly when the owner enabled it")
	}
	if strings.Contains(body, "external_url:") && !strings.Contains(body, "external_url: https://") {
		return fail(ErrInvalidPlan, path, "Home Assistant remote URL must be HTTPS")
	}
	return nil
}

const (
	homeAssistantWorkloadModuleID = "stackkits-home-assistant-runtime"
	homeAssistantWorkloadUnitID   = "home-assistant"
)

// The baseline and the seeding entrypoint are pure config renderers of the
// engine registry (config/home-assistant-configuration-yaml and
// config/home-assistant-init-script), shared with the #AppModuleV3 pilot.
func renderHomeAssistantConfigurationYAML(host string, notify bool) string {
	return engine.HomeAssistantConfigurationYAML(host, notify)
}

func renderHomeAssistantInitScript(matter, homeKit, lanDiscovery bool) string {
	return engine.HomeAssistantInitScriptFor(matter, homeKit, lanDiscovery)
}

// homeAssistantWorkload admits the component graph in its materialized form:
// LAN discovery, Matter, HomeKit and notify depend on the owner settings, the
// route and the site.
func homeAssistantWorkload() governedWorkload {
	return governedWorkload{
		kind: "HomeAssistantWorkloadBundle", name: "Home Assistant", slug: "home-assistant", workloadRef: "smart-home",
		release: homeAssistantRelease, imageRef: homeAssistantImageRef, imageDigest: homeAssistantImageDigest, schema: homeAssistantWorkloadRendererSchema,
		endpoint:         governedWorkloadEndpoint{port: 8123, dataClasses: []string{"personal"}},
		expectedStatuses: []int{200, 302},
		inputs:           governedSettingInputs(homeAssistantNotifySettingRef, HomeAssistantLANDiscoverySettingRef, HomeAssistantMatterServerSettingRef, HomeAssistantHomeKitSettingRef),
		components:       func([]selectedPaaSRuntimeComponent, string) error { return nil },
		materialize: func(unit RenderUnit, inputs governedWorkloadInputs, bundle *selectedPaaSWorkloadBundle, path string) error {
			components, err := materializeHomeAssistantLANDiscoveryAndMatter(bundle.Components, inputs.settings, inputs.route, bundle.Target.SiteRef, unit.DataProfile().FullLocal(), path+".inputs")
			if err != nil {
				return err
			}
			for index := range components {
				if err := validateHomeAssistantNotify(homeAssistantWorkloadModuleID, components[index], path+".runtime.components"); err != nil {
					return err
				}
				if err := materializeHomeAssistantNotify(&components[index], inputs.settings, path+".inputs"); err != nil {
					return err
				}
			}
			if _, err := validateHomeAssistantRuntimeComponents(components, inputs.route, bundle.Target.SiteRef, path+".runtime.components"); err != nil {
				return err
			}
			host := ""
			if inputs.route != nil {
				host = strings.TrimSpace(inputs.route.Host)
			}
			bundle.Components = components
			bundle.ConfigFiles = []selectedPaaSConfigFile{
				{Path: "/config/configuration.yaml", Body: renderHomeAssistantConfigurationYAML(host, homeAssistantNotifyEnabled(components))},
				{Path: "/config/stackkits-init.sh", Body: renderHomeAssistantInitScript(homeAssistantMatterEnabled(components), homeAssistantHomeKitEnabled(components), homeAssistantLANDiscoveryEnabled(components))},
			}
			return nil
		},
		rendered: func(bundle *selectedPaaSWorkloadBundle, _ []selectedPaaSRuntimeComponent, path string) error {
			if err := validateHomeAssistantConfigFiles(bundle.ConfigFiles, homeAssistantNotifyEnabled(bundle.Components), homeAssistantMatterEnabled(bundle.Components), homeAssistantHomeKitEnabled(bundle.Components), homeAssistantLANDiscoveryEnabled(bundle.Components), path+".configFiles"); err != nil {
				return err
			}
			if _, err := validateHomeAssistantRuntimeComponents(bundle.Components, bundle.DeliveryRoute, bundle.Target.SiteRef, path+".components"); err != nil {
				return err
			}
			bundle.ConfigFiles = nil
			return nil
		},
		describe: func(bundle selectedPaaSWorkloadBundle, descriptor *WorkloadBundleDescriptor) {
			descriptor.HomeKitBridgeIP = homeAssistantHomeKitBridgeIP(bundle.Components)
			for _, component := range descriptor.Components {
				if component.ID == bundle.Workload.EntryComponent {
					descriptor.EntryComponent = component
				}
			}
		},
	}.closed()
}

func ParseHomeAssistantWorkloadBundle(data []byte) (WorkloadBundleDescriptor, error) {
	return homeAssistantWorkload().parse(data)
}

func init() { registerGovernedApplication(homeAssistantWorkload) }
