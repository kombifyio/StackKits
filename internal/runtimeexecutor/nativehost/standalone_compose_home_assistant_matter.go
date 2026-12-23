package nativehost

import (
	"errors"
	"slices"
	"strings"

	"github.com/kombifyio/stackkits/internal/architecturev2renderer"
	"github.com/kombifyio/stackkits/internal/engine"
)

const (
	homeAssistantMatterComponentID        = engine.HomeAssistantMatterComponentID
	homeAssistantMatterSocketInitID       = engine.HomeAssistantMatterSocketInitID
	homeAssistantMatterSocketVolumeMount  = "matter-server-socket:" + engine.HomeAssistantMatterSocketDir
	homeAssistantMatterDataVolumeMount    = "matter-server-data:/data"
	homeAssistantHomeKitComponentID       = engine.HomeAssistantHomeKitComponentID
	homeAssistantHomeKitSocketVolumeName  = "home-assistant-" + engine.HomeAssistantHomeKitSocketVolumeID
	homeAssistantHomeKitSocketVolumeMount = homeAssistantHomeKitSocketVolumeName + ":" + engine.HomeAssistantHomeKitSocketDir
)

// validateHomeAssistantMatterRuntime verifies that an opt-in Matter Server
// deployment keeps its control socket strictly private to the Smart Home
// workload: Matter.js Server binds only the private Unix domain socket
// (/run/matter-server/ws.sock) inside an isolated named volume initialized to
// 1000:1000 0700 by matter-socket-init, Home Assistant remains bridge-isolated
// with its container-local S6 loopback adapter, and zero TCP control sockets
// are opened on the shared Home Core bridge, LAN, or host loopback.
func validateHomeAssistantMatterRuntime(
	bundle architecturev2renderer.ApplicationDeliveryBundleDescriptor,
	document *standaloneComposeDocument,
	configFiles map[string][]byte,
) error {
	matterService, hasMatter := document.Services[homeAssistantMatterComponentID]
	initService, hasInit := document.Services[homeAssistantMatterSocketInitID]
	if !hasMatter && !hasInit {
		return nil
	}
	if !hasMatter || !hasInit {
		return errors.New("Matter Server requires both matter-socket-init and matter-server services")
	}
	if bundle.ModuleRef != homeAssistantWorkloadModuleRef {
		return errors.New("Matter Server companion is admitted only for the governed Home Assistant workload")
	}
	if bundle.DataProfile.FullLocal() {
		return errors.New("Matter Server host networking is not admitted under Full Local")
	}
	if bundle.Route.ID == "" || !standaloneComposeHomeCore(bundle.Route.CoreModuleRef) || bundle.SiteRef == "cloud" {
		return errors.New("Matter Server requires a Home Core routing network on a Home site; Cloud and unrouted deployments are not admitted")
	}
	if matterService.NetworkMode != "host" || len(matterService.Networks) != 0 || len(matterService.Ports) != 0 ||
		matterService.Environment["DISABLE_DASHBOARD"] != "true" ||
		matterService.Environment["LISTEN_ADDRESS"] != architecturev2renderer.HomeAssistantMatterSocketPath ||
		matterService.Environment["STORAGE_PATH"] != "/data" {
		return errors.New("Matter Server must run in host networking with dashboard disabled, no published ports, and LISTEN_ADDRESS bound strictly to the private Unix socket")
	}
	if _, hasPort := matterService.Environment["PORT"]; hasPort {
		return errors.New("Matter Server must not declare a TCP PORT when bound to the private Unix socket")
	}
	if dep, ok := matterService.DependsOn[homeAssistantMatterSocketInitID]; !ok || dep.Condition != "service_completed_successfully" {
		return errors.New("Matter Server must wait for matter-socket-init completion before binding its Unix socket")
	}
	if !slices.Contains(matterService.Volumes, any(homeAssistantMatterDataVolumeMount)) ||
		!slices.Contains(matterService.Volumes, any(homeAssistantMatterSocketVolumeMount)) ||
		len(matterService.Volumes) != 2 {
		return errors.New("Matter Server must mount only its persistent /data volume and the private socket volume")
	}
	if initService.NetworkMode != "" || !slices.Equal(initService.Networks, []string{"home-assistant-internal"}) ||
		len(initService.Ports) != 0 || !slices.Equal(initService.Command, engine.HomeAssistantMatterSocketInitCommand) ||
		len(initService.Volumes) != 1 || initService.Volumes[0] != any(homeAssistantMatterSocketVolumeMount) {
		return errors.New("Matter socket initializer must remain internal-only and mount only the private socket volume")
	}
	haService, hasHA := document.Services[bundle.EntryComponent]
	if !hasHA {
		return errors.New("Matter Server requires the Home Assistant entry service")
	}
	if haService.NetworkMode != "" || !slices.Contains(haService.Networks, "home-assistant-internal") {
		return errors.New("Home Assistant must remain bridge-isolated when Matter Server is enabled")
	}
	if dep, ok := haService.DependsOn[homeAssistantMatterSocketInitID]; !ok || dep.Condition != "service_completed_successfully" {
		return errors.New("Home Assistant must wait for matter-socket-init completion when Matter Server is enabled")
	}
	if !slices.Contains(haService.Volumes, any(homeAssistantMatterSocketVolumeMount)) {
		return errors.New("Home Assistant is missing the private Matter socket volume mount")
	}
	for _, entry := range haService.Volumes {
		if mount, ok := entry.(string); ok && strings.HasPrefix(mount, "matter-server-data:") {
			return errors.New("Home Assistant must never mount Matter Server's private /data volume")
		}
	}
	for _, entry := range haService.ExtraHosts {
		if strings.HasPrefix(entry, homeAssistantMatterComponentID+":") {
			return errors.New("Home Assistant must not wire Matter Server over a shared bridge host mapping")
		}
	}
	_, hasHomeKit := document.Services[homeAssistantHomeKitComponentID]
	_, hasLANDiscovery := document.Services[engine.HomeAssistantLANDiscoveryComponentID]
	initRel := architecturev2renderer.StandaloneComposeConfigRelPath("/config/stackkits-init.sh")
	if string(configFiles[initRel]) != engine.HomeAssistantInitScriptFor(true, hasHomeKit, hasLANDiscovery) {
		return errors.New("Home Assistant init script must carry the governed container-loopback Matter proxy")
	}
	if _, ok := document.Volumes["matter-server-socket"]; !ok {
		return errors.New("Compose project is missing the isolated matter-server-socket volume")
	}
	if _, ok := document.Volumes["matter-server-data"]; !ok {
		return errors.New("Compose project is missing the persistent matter-server-data volume")
	}
	return nil
}

// validateHomeAssistantHomeKitRuntime verifies that an opt-in private HomeKit
// Bridge deployment keeps Home Assistant bridge-isolated while bounding the
// host-networked homekit-bridge-lan announcer to unprivileged 1000:1000,
// read-only rootfs, cap_drop ALL, no-new-privileges, one RFC 1918 IPv4 address,
// the private /run/stackkit-homekit socket volume, and the pinned Python helper.
func validateHomeAssistantHomeKitRuntime(
	bundle architecturev2renderer.ApplicationDeliveryBundleDescriptor,
	document *standaloneComposeDocument,
	configFiles map[string][]byte,
) error {
	hkService, hasHomeKit := document.Services[homeAssistantHomeKitComponentID]
	if !hasHomeKit {
		return nil
	}
	if bundle.ModuleRef != homeAssistantWorkloadModuleRef {
		return errors.New("HomeKit Bridge companion is admitted only for the governed Home Assistant workload")
	}
	if bundle.DataProfile.FullLocal() {
		return errors.New("HomeKit Bridge host networking is not admitted under Full Local")
	}
	if bundle.Route.ID == "" || !standaloneComposeHomeCore(bundle.Route.CoreModuleRef) || bundle.SiteRef == "cloud" ||
		(bundle.Route.Exposure != "local" && bundle.Route.Exposure != "remote-private") {
		return errors.New("HomeKit Bridge requires a private Home Core route (local or remote-private) on a Home site")
	}
	if hkService.NetworkMode != "host" || len(hkService.Networks) != 0 || len(hkService.Ports) != 0 ||
		len(hkService.Devices) != 0 || len(hkService.ExtraHosts) != 0 || len(hkService.Secrets) != 0 ||
		hkService.User != "1000:1000" || !hkService.ReadOnly ||
		!slices.Equal(hkService.CapDrop, []string{"ALL"}) || len(hkService.CapAdd) != 0 ||
		!slices.Equal(hkService.SecurityOpt, []string{"no-new-privileges:true"}) {
		return errors.New("HomeKit Bridge must run unprivileged (1000:1000) with read_only, cap_drop ALL, no-new-privileges, host networking and no networks, ports, devices or secrets")
	}
	if len(hkService.Environment) != 1 || !engine.ValidHomeKitLANIP(hkService.Environment["HOMEKIT_LAN_IP"]) {
		return errors.New("HomeKit Bridge admits only a canonical RFC 1918 IPv4 HOMEKIT_LAN_IP")
	}
	if len(hkService.DependsOn) != 1 {
		return errors.New("HomeKit Bridge must depend only on home-assistant")
	}
	if dep, ok := hkService.DependsOn[bundle.EntryComponent]; !ok || dep.Condition != "service_started" {
		return errors.New("HomeKit Bridge must depend on home-assistant")
	}
	if len(hkService.Volumes) != 1 || hkService.Volumes[0] != any(homeAssistantHomeKitSocketVolumeMount) {
		return errors.New("HomeKit Bridge must mount only the private /run/stackkit-homekit socket volume")
	}
	if !slices.Equal(hkService.Entrypoint, standaloneComposeLiteralArguments(engine.HomeAssistantHomeKitEntrypoint())) || len(hkService.Command) != 0 {
		return errors.New("HomeKit Bridge entrypoint differs from the pinned Python announcer")
	}
	wantHealthTest := append([]string{"CMD"}, standaloneComposeLiteralArguments(engine.HomeAssistantHomeKitHealthCommand())...)
	if hkService.Healthcheck == nil || !slices.Equal(hkService.Healthcheck.Test, wantHealthTest) {
		return errors.New("HomeKit Bridge healthcheck differs from the pinned command")
	}
	haService, hasHA := document.Services[bundle.EntryComponent]
	if !hasHA {
		return errors.New("HomeKit Bridge requires the Home Assistant entry service")
	}
	if haService.NetworkMode != "" || !slices.Contains(haService.Networks, "home-assistant-internal") {
		return errors.New("Home Assistant must remain bridge-isolated when HomeKit Bridge is enabled")
	}
	if !slices.Contains(haService.Volumes, any(homeAssistantHomeKitSocketVolumeMount)) {
		return errors.New("Home Assistant is missing the private HomeKit socket volume mount")
	}
	_, hasMatter := document.Services[homeAssistantMatterComponentID]
	_, hasLANDiscovery := document.Services[engine.HomeAssistantLANDiscoveryComponentID]
	initRel := architecturev2renderer.StandaloneComposeConfigRelPath("/config/stackkits-init.sh")
	if string(configFiles[initRel]) != engine.HomeAssistantInitScriptFor(hasMatter, true, hasLANDiscovery) {
		return errors.New("Home Assistant init script must carry the governed HomeKit observer")
	}
	if _, ok := document.Volumes[homeAssistantHomeKitSocketVolumeName]; !ok {
		return errors.New("Compose project is missing the isolated home-assistant-homekit-socket volume")
	}
	return nil
}
