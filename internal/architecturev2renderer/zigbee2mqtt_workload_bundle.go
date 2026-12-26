package architecturev2renderer

import (
	"encoding/json"
	"fmt"
	"regexp"
	"slices"
)

const zigbee2mqttWorkloadRendererSchema = `stackkit.workload-bundle/v2|Zigbee2mqttWorkloadBundle|application-adapter|route:authority-bound-module-route-v1|provider-lifecycle:not-owned|components:zigbee2mqtt|release:` +
	zigbee2mqttRelease + `|secret-material:mqtt-password-reference|device:owner-chosen-serial-adapter|settings:mqtt-server,zigbee-adapter`

const zigbee2mqttWorkloadModuleID = "stackkits-zigbee2mqtt-runtime"

var (
	zigbee2mqttMQTTServerPattern = regexp.MustCompile(`^mqtts?://[A-Za-z0-9.-]+(:[0-9]{1,5})?$`)
	zigbee2mqttAdapters          = []string{"zstack", "ember", "deconz", "zigate", "zboss", "zoh"}
)

func zigbee2mqttWorkload() governedWorkload {
	return governedWorkload{
		kind: "Zigbee2mqttWorkloadBundle", name: "Zigbee2mqtt", slug: "zigbee2mqtt", workloadRef: "smart-home-zigbee",
		release: zigbee2mqttRelease, imageRef: zigbee2mqttImageRef, imageDigest: zigbee2mqttImageDigest, schema: zigbee2mqttWorkloadRendererSchema,
		endpoint:    governedWorkloadEndpoint{port: 8080, dataClasses: []string{"personal"}, protocols: []string{"https"}},
		secretSlots: []string{"mqtt-password"},
		inputs:      governedSettingInputs("usb-device", "mqtt-server", "zigbee-adapter"),
		components:  func([]selectedPaaSRuntimeComponent, string) error { return nil },
		materialize: func(_ RenderUnit, inputs governedWorkloadInputs, bundle *selectedPaaSWorkloadBundle, path string) error {
			if len(bundle.Components) != 1 {
				return fail(ErrInvalidPlan, path+".runtime.components", "Zigbee2mqtt runtime graph differs from the closed %s contract", zigbee2mqttRelease)
			}
			component := &bundle.Components[0]
			if err := validateDeclaredLANRights(zigbee2mqttWorkloadModuleID, *component, path+".runtime.components"); err != nil {
				return err
			}
			if err := materializeLANRights(component, inputs.settings, path+".inputs"); err != nil {
				return err
			}
			if len(component.Devices) != 1 {
				return fail(ErrInvalidPlan, path+".inputs.usb-device", "Zigbee2MQTT requires the owner's Zigbee adapter")
			}
			if err := applyZigbee2mqttSettings(component, inputs.settings, path+".inputs"); err != nil {
				return err
			}
			return validateZigbee2mqttRuntimeComponents(bundle.Components, path+".runtime.components")
		},
		rendered: func(bundle *selectedPaaSWorkloadBundle, _ []selectedPaaSRuntimeComponent, path string) error {
			return validateZigbee2mqttRuntimeComponents(bundle.Components, path+".components")
		},
	}.closed()
}

func validateZigbee2mqttRuntimeComponents(components []selectedPaaSRuntimeComponent, path string) error {
	if len(components) != 1 || !zigbee2mqttEnvironmentMatches(components[0].Environment) {
		return fail(ErrInvalidPlan, path, "Zigbee2mqtt runtime graph differs from the closed %s contract", zigbee2mqttRelease)
	}
	listeners, devices, err := parseLANRights(components[0], zigbee2mqttWorkloadModuleID, fmt.Sprintf("%s[0]", path))
	if err != nil {
		return err
	}
	if len(listeners) != 0 || len(devices) != 1 {
		return fail(ErrInvalidPlan, path, "Zigbee2MQTT requires the owner's Zigbee adapter")
	}
	return governedComponentGraph{
		moduleID: zigbee2mqttWorkloadModuleID, name: "Zigbee2mqtt", release: zigbee2mqttRelease,
		allowAnyResources: true, forbidAccelerator: true,
		components: []selectedPaaSRuntimeComponent{{
			ID: "zigbee2mqtt", Role: "application", Lifecycle: "daemon",
			Image:             selectedPaaSRuntimeImage{Ref: zigbee2mqttImageRef, Digest: zigbee2mqttImageDigest},
			NetworkRefs:       []string{"zigbee2mqtt-internal"},
			Environment:       components[0].Environment,
			SecretEnvironment: map[string]string{"ZIGBEE2MQTT_CONFIG_MQTT_PASSWORD": "mqtt-password"},
			Devices:           []selectedPaaSDevice{{HostPath: devices[0].HostPath, Target: devices[0].Target}},
			Volumes:           []selectedPaaSRuntimeVolume{governedVolume("data", "/app/data", true)},
			Health:            selectedPaaSRuntimeHealth{Kind: "http", Path: "/", Port: 8080},
		}},
	}.validate(components, path)
}

// zigbee2mqttEnvironmentMatches accepts the closed environment plus the two
// owner settings the renderer projects, each in its admitted form.
func zigbee2mqttEnvironmentMatches(environment map[string]string) bool {
	static := map[string]string{}
	for key, value := range environment {
		switch key {
		case "ZIGBEE2MQTT_CONFIG_MQTT_SERVER":
			if !zigbee2mqttMQTTServerPattern.MatchString(value) {
				return false
			}
		case "ZIGBEE2MQTT_CONFIG_SERIAL_ADAPTER":
			if !slices.Contains(zigbee2mqttAdapters, value) {
				return false
			}
		default:
			static[key] = value
		}
	}
	return sameEnvironment(static, map[string]string{"ZIGBEE2MQTT_DATA": "/app/data", "ZIGBEE2MQTT_CONFIG_SERIAL_PORT": "/dev/zigbee", "ZIGBEE2MQTT_CONFIG_FRONTEND_ENABLED": "true", "ZIGBEE2MQTT_CONFIG_FRONTEND_PORT": "8080", "ZIGBEE2MQTT_CONFIG_HOMEASSISTANT_ENABLED": "true", "ZIGBEE2MQTT_CONFIG_MQTT_USER": "stackkit", "Z2M_ONBOARD_NO_SERVER": "1"})
}

// applyZigbee2mqttSettings projects the owner's broker address and optional
// adapter type into the Zigbee2MQTT environment.
func applyZigbee2mqttSettings(component *selectedPaaSRuntimeComponent, settings map[string]json.RawMessage, path string) error {
	var server string
	if raw, ok := settings["mqtt-server"]; !ok || json.Unmarshal(raw, &server) != nil || !zigbee2mqttMQTTServerPattern.MatchString(server) {
		return fail(ErrInvalidPlan, path+".mqtt-server", "requires an mqtt:// or mqtts:// broker address")
	}
	component.Environment["ZIGBEE2MQTT_CONFIG_MQTT_SERVER"] = server
	if raw, ok := settings["zigbee-adapter"]; ok {
		var adapter string
		if json.Unmarshal(raw, &adapter) != nil || !slices.Contains(zigbee2mqttAdapters, adapter) {
			return fail(ErrInvalidPlan, path+".zigbee-adapter", "names an unsupported Zigbee adapter type")
		}
		component.Environment["ZIGBEE2MQTT_CONFIG_SERIAL_ADAPTER"] = adapter
	}
	return nil
}

func init() { registerGovernedApplication(zigbee2mqttWorkload) }
