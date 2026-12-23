package architecturev2renderer

import (
	"bytes"
	"encoding/json"
	"reflect"
	"regexp"
	"slices"

	"github.com/kombifyio/stackkits/internal/engine"
)

// governedLANRights lists the only module components that may publish a
// non-HTTP LAN listener or receive a host device. Each right stays inert until
// the owner turns on the named workload setting; the catalog declares the
// right and the renderer materializes it only from that setting.
var governedLANRights = map[string]struct {
	component string
	listeners []selectedPaaSLANListener
	device    *selectedPaaSDevicePassthrough
}{
	"stackkits-pihole-runtime": {
		component: "pihole",
		listeners: []selectedPaaSLANListener{{Port: 53535, Protocol: "udp", SettingRef: "lan-listener"}, {Port: 53535, Protocol: "tcp", SettingRef: "lan-listener"}},
	},
	adguardHomeWorkloadModuleID: {
		component: "adguard-home",
		listeners: []selectedPaaSLANListener{{Port: 53535, Protocol: "udp", SettingRef: "lan-listener"}, {Port: 53535, Protocol: "tcp", SettingRef: "lan-listener"}},
	},
	mosquittoWorkloadModuleID: {
		component: "mosquitto",
		listeners: []selectedPaaSLANListener{{Port: 1883, Protocol: "tcp", SettingRef: "lan-listener"}},
	},
	zigbee2mqttWorkloadModuleID: {
		component: "zigbee2mqtt",
		device:    &selectedPaaSDevicePassthrough{SettingRef: "usb-device", Target: "/dev/zigbee"},
	},
	// The speech module exists to serve the household's devices on the LAN
	// (Box, phones, desktop), each with its own device token or the server
	// token, so its listener is on with the module (platform-eu2nt.8).
	speechKitWorkloadModuleID: {
		component: "speechkit",
		listeners: []selectedPaaSLANListener{{Port: speechKitPort, Protocol: "tcp"}},
	},
}

// governedHostNetwork names the only components per module that may run in
// the host's network namespace: a LAN announcer whose mDNS multicast never
// leaves a bridge network, the opt-in home-only Matter Server companion
// whose IPv6/mDNS discovery requires host interfaces while keeping its control
// socket strictly bound off LAN/wildcard addresses, or the opt-in private
// HomeKit Bridge companion whose LAN mDNS and TCP 21064 listener stay bound to
// one explicit RFC 1918 IPv4 address, or the Home Assistant LAN discovery
// helper, which only browses mDNS and publishes on a private Unix socket.
var governedHostNetwork = map[string][]string{
	speechKitWorkloadModuleID:     {speechKitDiscoveryComponentID},
	homeAssistantWorkloadModuleID: {homeAssistantMatterServerComponentID, homeAssistantHomeKitComponentID, homeAssistantLANDiscoveryComponentID},
}

// validateHostNetwork admits hostNetwork only for its governed components,
// which then carry no network, port, listener, peer network, egress, secret,
// device, or accelerator. Only the Matter Server and HomeKit Bridge companions
// may carry their governed private named volumes (zero host-path mounts); the
// SpeechKit LAN announcer carries no volume.
func validateHostNetwork(moduleRef string, component selectedPaaSRuntimeComponent, path string) error {
	if !component.HostNetwork {
		return nil
	}
	if !slices.Contains(governedHostNetwork[moduleRef], component.ID) {
		return fail(ErrInvalidPlan, path+".hostNetwork", "host networking is admitted only for the governed LAN discovery component")
	}
	if len(component.NetworkRefs) != 0 || len(component.PublishedPorts) != 0 || len(component.LANListeners) != 0 ||
		len(component.PeerNetworks) != 0 || component.Egress ||
		len(component.SecretEnvironment) != 0 || len(component.SecretFiles) != 0 || len(component.Devices) != 0 ||
		component.DevicePassthrough != nil || component.Accelerator != nil {
		return fail(ErrInvalidPlan, path+".hostNetwork", "a host-network component carries no network, port, secret or device")
	}
	if moduleRef == homeAssistantWorkloadModuleID && component.ID == homeAssistantMatterServerComponentID {
		if !reflect.DeepEqual(component.Volumes, homeAssistantMatterServerVolumes()) {
			return fail(ErrInvalidPlan, path+".hostNetwork", "Matter Server companion admits only its persistent backup-covered /data volume and private /run/matter-server socket volume")
		}
		if _, hasPort := component.Environment["PORT"]; hasPort ||
			component.Environment["LISTEN_ADDRESS"] != HomeAssistantMatterSocketPath ||
			component.Environment["DISABLE_DASHBOARD"] != "true" {
			return fail(ErrInvalidPlan, path+".hostNetwork", "Matter Server companion must disable the dashboard and bind LISTEN_ADDRESS strictly to %s with no TCP PORT", HomeAssistantMatterSocketPath)
		}
		return nil
	}
	if moduleRef == homeAssistantWorkloadModuleID && component.ID == homeAssistantHomeKitComponentID {
		if !reflect.DeepEqual(component.Volumes, []selectedPaaSRuntimeVolume{homeAssistantHomeKitSharedSocketVolume()}) {
			return fail(ErrInvalidPlan, path+".hostNetwork", "HomeKit Bridge companion admits only the private shared /run/stackkit-homekit socket volume")
		}
		if len(component.Environment) != 1 || !engine.ValidHomeKitLANIP(component.Environment[homeAssistantHomeKitLANIPEnv]) {
			return fail(ErrInvalidPlan, path+".hostNetwork", "HomeKit Bridge companion requires only canonical RFC 1918 IPv4 HOMEKIT_LAN_IP")
		}
		return nil
	}
	if moduleRef == homeAssistantWorkloadModuleID && component.ID == homeAssistantLANDiscoveryComponentID {
		if !reflect.DeepEqual(component.Volumes, []selectedPaaSRuntimeVolume{homeAssistantLANDiscoverySharedSocketVolume()}) || len(component.Environment) != 0 {
			return fail(ErrInvalidPlan, path+".hostNetwork", "the LAN discovery helper admits only its shared socket volume and no environment")
		}
		return nil
	}
	if len(component.Volumes) != 0 {
		return fail(ErrInvalidPlan, path+".hostNetwork", "a host-network announcer carries no network, port, volume, secret or device")
	}
	return nil
}

// hostDevicePattern admits stable serial adapter paths only: a by-id link
// or a USB/ACM tty. Block devices, GPUs and raw buses are never passed as
// owner-chosen devices; a GPU reaches a container only through a selected
// accelerator profile (workload_accelerators.go).
var hostDevicePattern = regexp.MustCompile(`^/dev/(serial/by-id/[A-Za-z0-9._:+-]+|tty(USB|ACM)[0-9]{1,3})$`)

// ValidHostDevicePath reports whether a host device path may be passed through.
func ValidHostDevicePath(path string) bool { return hostDevicePattern.MatchString(path) }

// validateDeclaredLANRights checks the catalog declaration of a component
// against the governed rights of its module before materialization.
func validateDeclaredLANRights(moduleRef string, component selectedPaaSRuntimeComponent, path string) error {
	if len(component.Devices) != 0 {
		return fail(ErrInvalidPlan, path, "catalog components declare device passthrough, never a device")
	}
	if len(component.LANListeners) == 0 && component.DevicePassthrough == nil {
		return nil
	}
	rights, ok := governedLANRights[moduleRef]
	if !ok || rights.component != component.ID ||
		!slices.Equal(component.LANListeners, rights.listeners) ||
		!sameDevicePassthrough(component.DevicePassthrough, rights.device) {
		return fail(ErrInvalidPlan, path, "LAN listeners and device passthrough are admitted only for their governed component")
	}
	return nil
}

func sameDevicePassthrough(a, b *selectedPaaSDevicePassthrough) bool {
	if a == nil || b == nil {
		return a == b
	}
	return *a == *b
}

// materializeLANRights turns the declared rights of a component into the
// enabled ones for this render: a listener only when its boolean setting is
// true, a device only when its setting names an admitted host device path.
func materializeLANRights(component *selectedPaaSRuntimeComponent, values map[string]json.RawMessage, path string) error {
	listeners := component.LANListeners
	component.LANListeners = nil
	for _, listener := range listeners {
		if listener.SettingRef == "" {
			component.LANListeners = append(component.LANListeners, listener)
			continue
		}
		raw, set := values[listener.SettingRef]
		if !set {
			continue
		}
		var enabled bool
		if err := json.Unmarshal(raw, &enabled); err != nil {
			return fail(ErrInvalidPlan, path+"."+listener.SettingRef, "must be a boolean")
		}
		if enabled {
			component.LANListeners = append(component.LANListeners, listener)
		}
	}
	if passthrough := component.DevicePassthrough; passthrough != nil {
		component.DevicePassthrough = nil
		if raw, set := values[passthrough.SettingRef]; set {
			var hostPath string
			if err := json.Unmarshal(raw, &hostPath); err != nil || !ValidHostDevicePath(hostPath) {
				return fail(ErrInvalidPlan, path+"."+passthrough.SettingRef, "must be a serial adapter path under /dev/serial/by-id or a ttyUSB/ttyACM device")
			}
			component.Devices = []selectedPaaSDevice{{HostPath: hostPath, Target: passthrough.Target}}
		}
	}
	return nil
}

// parseLANRights validates the enabled rights a rendered bundle carries.
func parseLANRights(component selectedPaaSRuntimeComponent, moduleRef, path string) ([]ApplicationDeliveryLANListener, []ApplicationDeliveryDevice, error) {
	if len(component.LANListeners) == 0 && len(component.Devices) == 0 && component.DevicePassthrough == nil {
		return nil, nil, nil
	}
	rights, ok := governedLANRights[moduleRef]
	if !ok || rights.component != component.ID || component.DevicePassthrough != nil {
		return nil, nil, fail(ErrInvalidPlan, path, "LAN listeners and devices are admitted only for their governed component")
	}
	var listeners []ApplicationDeliveryLANListener
	for _, listener := range component.LANListeners {
		if !slices.Contains(rights.listeners, listener) {
			return nil, nil, fail(ErrInvalidPlan, path+".lanListeners", "listener differs from the governed declaration")
		}
		listeners = append(listeners, ApplicationDeliveryLANListener{Port: listener.Port, Protocol: listener.Protocol})
	}
	var devices []ApplicationDeliveryDevice
	for _, device := range component.Devices {
		if rights.device == nil || device.Target != rights.device.Target || !ValidHostDevicePath(device.HostPath) || len(component.Devices) != 1 {
			return nil, nil, fail(ErrInvalidPlan, path+".devices", "device differs from the governed passthrough")
		}
		devices = append(devices, ApplicationDeliveryDevice{HostPath: device.HostPath, Target: device.Target})
	}
	return listeners, devices, nil
}

// validateApplicationDeliveryInputsWithSettings accepts the compiler-owned
// delivery route plus the named owner settings of the workload, and returns
// the route and the raw values of the settings the owner set.
func validateApplicationDeliveryInputsWithSettings(
	unit RenderUnit,
	moduleRef, serviceRef string,
	targetPort int,
	settings []string,
	path string,
) (*applicationDeliveryRoute, map[string]json.RawMessage, error) {
	if !sameStringSet(unit.PublicInputRefs(), append([]string{applicationDeliveryRouteInputRef}, settings...)) ||
		len(unit.PlanInputRefs()) != 0 || !emptyJSONObject(unit.PlanInputsJSON()) {
		return nil, nil, fail(ErrInvalidPlan, path, "requires the delivery route and the declared owner settings only")
	}
	if err := validateDeliveryRouteBindingOnly(unit, path); err != nil {
		return nil, nil, err
	}
	var values map[string]json.RawMessage
	if err := decodeStrict(unit.ValuesJSON(), &values); err != nil {
		return nil, nil, wrap(ErrInvalidPlan, path+".values", "decode delivery inputs", err)
	}
	settingValues := map[string]json.RawMessage{}
	var route *applicationDeliveryRoute
	for key, raw := range values {
		switch {
		case key == applicationDeliveryRouteInputRef:
			if string(raw) == "null" {
				continue
			}
			route = &applicationDeliveryRoute{}
			if err := decodeStrict(raw, route); err != nil {
				return nil, nil, wrap(ErrInvalidPlan, path+".values.delivery-route", "decode exact delivery route", err)
			}
		case slices.Contains(settings, key):
			settingValues[key] = raw
		default:
			return nil, nil, fail(ErrInvalidPlan, path+".values", "carries an undeclared input")
		}
	}
	if route != nil {
		if err := validateParsedApplicationDeliveryRoute(*route, moduleRef, serviceRef, targetPort, path+".values.delivery-route"); err != nil {
			return nil, nil, err
		}
	}
	return route, settingValues, nil
}

// validateDeliveryRouteBindingOnly requires exactly the compiler-owned route
// binding; owner settings reach the unit as plain workload values.
func validateDeliveryRouteBindingOnly(unit RenderUnit, path string) error {
	var bindings []struct {
		TargetRef    string          `json:"targetRef"`
		SourceRef    string          `json:"sourceRef"`
		ValueType    string          `json:"valueType"`
		Cardinality  string          `json:"cardinality"`
		Required     bool            `json:"required"`
		DefaultValue json.RawMessage `json:"defaultValue"`
	}
	if err := decodeStrict(unit.InputBindingsJSON(), &bindings); err != nil || len(bindings) != 1 ||
		bindings[0].TargetRef != applicationDeliveryRouteInputRef ||
		bindings[0].SourceRef != applicationDeliveryRouteSourceRef ||
		bindings[0].ValueType != applicationDeliveryRouteValueType ||
		bindings[0].Cardinality != applicationDeliveryRouteCardinality || bindings[0].Required ||
		string(bytes.TrimSpace(bindings[0].DefaultValue)) != "null" {
		return fail(ErrInvalidPlan, path+".inputBindings", "delivery route binding identity differs from the compiler-owned contract")
	}
	return nil
}
