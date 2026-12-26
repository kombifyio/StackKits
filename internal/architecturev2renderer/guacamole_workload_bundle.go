package architecturev2renderer

import (
	"crypto/sha256"
	_ "embed"
	"encoding/hex"
	"encoding/json"
	"encoding/xml"
	"net"
	"reflect"
	"regexp"
	"strconv"
	"strings"

	"golang.org/x/crypto/ssh"
)

const (
	guacamoleWorkloadModuleID    = "stackkits-guacamole-runtime"
	guacamoleWorkloadUnitID      = "guacamole"
	guacamoleWorkloadTemplateRef = "builtin://workloads/guacamole/bundle/v2.json"
	guacamoleWorkloadVersion     = "2.0.0"
	guacamoleWorkloadAPIVersion  = "stackkit.workload-bundle/v3"

	// Retired Guacamole pins retained for parsing/verifying existing bundles
	// after standalone `remote` retirement under D-2026-12-16-02.
	guacamoleImageRef    = "docker.io/guacamole/guacamole:1.6.0"
	guacamoleImageDigest = "sha256:f344085e618bb05e22b964b0208dbd06d3468275bac70206f93805245e067b40"
	guacamoleRelease     = "1.6.0"
	guacdImageRef        = "docker.io/guacamole/guacd:1.6.0"
	guacdImageDigest     = "sha256:8974eaa9ba32f713daf311e7cc8cd7e4cdfba1edea39eed75524e78ef4b08f4f"
)

// Schema identity is independent of the upstream release. Exact image/release
// validation below uses the generated catalog projection, so an image update
// has one source and does not require a second manual render-contract update.
//
//go:embed assets/guacamole/start.sh
var guacamoleStartupScript string

var guacamoleOwnerPasswordFile = selectedPaaSSecretFile{Slot: "owner-password", Target: "/run/secrets/owner-password", PathEnvironment: "STACKKITS_OWNER_PASSWORD_FILE", UID: 1001, GID: 1001}

func init() {
	governedCustodyNodeRights[guacamoleWorkloadModuleID] = governedCommandSecretFile("guacamole", guacamoleOwnerPasswordFile)
	registerGovernedApplication(guacamoleWorkload)
}

func guacamoleWorkloadRendererSchema() string {
	asset := sha256.Sum256([]byte(guacamoleStartupScript))
	return `stackkit.workload-bundle/v3|GuacamoleWorkloadBundle|application-adapter|route:authority-bound-module-route-v1|provider-lifecycle:not-owned|components:guacd,guacamole|compute-profile:module-compute-profile-v1|allocation:equal-resident-share-v1|connection:remote-connection-v1|xml:tmpfs-private-sha256|governed-startup:sha256:` + hex.EncodeToString(asset[:]) + `|secret-material:not-included`
}

// GuacamoleWorkloadBundleDescriptor is the closed, credential-free runtime
// artifact accepted by the selected-PaaS executor. OwnerPasswordRef is opaque.
type GuacamoleWorkloadBundleDescriptor = WorkloadBundleDescriptor

func GuacamoleWorkloadBundleRendererContract() RendererContract {
	return guacamoleWorkload().contract()
}

// ParseGuacamoleWorkloadBundle validates the closed generated artifact before
// any selected-PaaS owner may consume it.
func ParseGuacamoleWorkloadBundle(data []byte) (GuacamoleWorkloadBundleDescriptor, error) {
	return guacamoleWorkload().parse(data)
}

func guacamoleWorkload() governedWorkload {
	return governedWorkload{
		kind: "GuacamoleWorkloadBundle", name: "Guacamole", slug: "guacamole", workloadRef: "remote",
		release: guacamoleRelease, imageRef: guacamoleImageRef, imageDigest: guacamoleImageDigest, schema: guacamoleWorkloadRendererSchema(),
		apiVersion: guacamoleWorkloadAPIVersion, earlierAPIVersion: "stackkit.workload-bundle/v2",
		templateRef: guacamoleWorkloadTemplateRef, version: guacamoleWorkloadVersion,
		endpoint:    governedWorkloadEndpoint{port: 8080, dataClasses: []string{"personal"}, protocols: []string{"https"}},
		secretSlots: []string{"owner-password"},
		inputs: func(_ governedWorkload, unit RenderUnit, path string) (governedWorkloadInputs, error) {
			routeUnit, computeProfile, err := consumeModuleComputeProfile(unit, path+".compute-profile")
			if err != nil {
				return governedWorkloadInputs{}, err
			}
			route, connectionXML, err := validateGuacamoleDeliveryInputs(routeUnit, path)
			if err != nil {
				return governedWorkloadInputs{}, err
			}
			encoded, _ := json.Marshal(connectionXML)
			return governedWorkloadInputs{
				route:          route,
				computeProfile: computeProfile,
				settings:       map[string]json.RawMessage{"remote-connection-xml": encoded},
			}, nil
		},
		components: func([]selectedPaaSRuntimeComponent, string) error { return nil },
		materialize: func(_ RenderUnit, inputs governedWorkloadInputs, bundle *selectedPaaSWorkloadBundle, path string) error {
			limits, err := guacamoleSelectedComponentLimits(inputs.computeProfile)
			if err != nil {
				return err
			}
			for i := range bundle.Components {
				bundle.Components[i].Resources = limits
			}
			components, err := validateGuacamoleRuntimeComponents(bundle.Components, inputs.computeProfile, path+".runtime.components")
			if err != nil {
				return err
			}
			if _, provided := components[1].Environment["STACKKITS_REMOTE_CONNECTION_XML"]; provided {
				return fail(ErrInvalidPlan, path, "connection XML comes only from the validated public binding")
			}
			var connectionXML string
			_ = json.Unmarshal(inputs.settings["remote-connection-xml"], &connectionXML)
			components[1].Environment["STACKKITS_REMOTE_CONNECTION_XML"] = connectionXML
			bundle.Components = components
			bundle.ComputeProfile = inputs.computeProfile
			return nil
		},
		rendered: func(bundle *selectedPaaSWorkloadBundle, _ []selectedPaaSRuntimeComponent, path string) error {
			legacy := bundle.APIVersion == "stackkit.workload-bundle/v2"
			if legacy && len(bundle.ComputeProfile) != 0 {
				return fail(ErrInvalidPlan, path+".computeProfile", "retained v2 Remote artifacts cannot carry a selected v3 profile")
			}
			if !legacy && len(bundle.ComputeProfile) == 0 {
				return fail(ErrInvalidPlan, path+".computeProfile", "Remote allocation requires its selected compiler-bound profile")
			}
			components, err := validateGuacamoleRuntimeComponents(bundle.Components, bundle.ComputeProfile, path+".components")
			if err != nil {
				return err
			}
			if _, err := guacamoleConnectionFromXML(components[1].Environment["STACKKITS_REMOTE_CONNECTION_XML"]); err != nil {
				return err
			}
			bundle.ComputeProfile = nil
			return nil
		},
		describe: func(bundle selectedPaaSWorkloadBundle, descriptor *WorkloadBundleDescriptor) {
			descriptor.OwnerPasswordRef = bundle.SecretRefs["owner-password"]
		},
	}.closed()
}

func validateGuacamoleRuntimeComponents(components []selectedPaaSRuntimeComponent, profile json.RawMessage, path string) ([]selectedPaaSRuntimeComponent, error) {
	limits, err := guacamoleSelectedComponentLimits(profile)
	if err != nil {
		return nil, wrap(ErrInvalidPlan, path+".resources", "validate the selected Remote allocation", err)
	}
	environment := map[string]string{"GUACD_HOSTNAME": "guacd", "GUACD_PORT": "4822", "WEBAPP_CONTEXT": "ROOT", "GUACAMOLE_HOME": "/dev/shm/stackkits-guacamole"}
	byID := make(map[string]selectedPaaSRuntimeComponent, len(components))
	for _, component := range components {
		byID[component.ID] = component
	}
	if guacamole, ok := byID["guacamole"]; ok {
		if connectionXML, exists := guacamole.Environment["STACKKITS_REMOTE_CONNECTION_XML"]; exists {
			if _, err := guacamoleConnectionFromXML(connectionXML); err != nil {
				return nil, err
			}
			environment["STACKKITS_REMOTE_CONNECTION_XML"] = connectionXML
		}
	}
	graph := governedComponentGraph{
		moduleID: guacamoleWorkloadModuleID, name: "Guacamole", release: guacamoleRelease,
		forbidAccelerator: true,
		components: []selectedPaaSRuntimeComponent{
			{
				ID: "guacd", Role: "application", Lifecycle: "daemon", Egress: true,
				Image:       selectedPaaSRuntimeImage{Ref: guacdImageRef, Digest: guacdImageDigest},
				NetworkRefs: []string{"guacamole-internal"},
				Health:      selectedPaaSRuntimeHealth{Kind: "command", Command: []string{"nc", "-z", "127.0.0.1", "4822"}},
				Resources:   limits,
			},
			{
				ID: "guacamole", Role: "application", Lifecycle: "daemon",
				Image:       selectedPaaSRuntimeImage{Ref: guacamoleImageRef, Digest: guacamoleImageDigest},
				DependsOn:   []string{"guacd"},
				NetworkRefs: []string{"guacamole-internal"},
				Command:     []string{"/bin/sh", "-ec", guacamoleStartupScript},
				Environment: environment,
				SecretFiles: []selectedPaaSSecretFile{guacamoleOwnerPasswordFile},
				Health:      selectedPaaSRuntimeHealth{Kind: "http", Port: 8080, Path: "/"},
				Resources:   limits,
			},
		},
	}
	if err := graph.validate(components, path); err != nil {
		return nil, err
	}
	// Return in dependency order (guacd, guacamole) for callers indexing components[1].
	return []selectedPaaSRuntimeComponent{byID["guacd"], byID["guacamole"]}, nil
}

// Destination credentials are deliberately absent: Guacamole prompts the owner.
type guacamoleConnection struct {
	Protocol string `json:"protocol"`
	Hostname string `json:"hostname"`
	Port     int    `json:"port"`
	HostKey  string `json:"host-key,omitempty"`
}

var guacamoleHostnamePattern = regexp.MustCompile(`^[a-zA-Z0-9](?:[a-zA-Z0-9.-]*[a-zA-Z0-9])?$`)

func validateGuacamoleConnection(c guacamoleConnection) error {
	path := "remote-connection"
	if c.Protocol != "ssh" && c.Protocol != "rdp" && c.Protocol != "vnc" {
		return fail(ErrInvalidPlan, path, "requires explicit SSH, RDP or VNC protocol")
	}
	if len(c.Hostname) > 253 || c.Hostname == "" || (net.ParseIP(c.Hostname) == nil && !guacamoleHostnamePattern.MatchString(c.Hostname)) || c.Port < 1 || c.Port > 65535 {
		return fail(ErrInvalidPlan, path, "requires an explicit destination hostname and port")
	}
	if c.Protocol != "ssh" {
		if c.HostKey != "" {
			return fail(ErrInvalidPlan, path, "SSH host-key applies only to SSH destinations")
		}
		return nil
	}
	parts := strings.Fields(c.HostKey)
	host := c.Hostname
	if c.Port != 22 || strings.Contains(host, ":") {
		host = "[" + host + "]:" + strconv.Itoa(c.Port)
	}
	if len(parts) != 3 || len(c.HostKey) > 16384 || strings.ContainsAny(c.HostKey, "\r\n") || parts[0] != host {
		return fail(ErrInvalidPlan, path, "SSH requires one exact same-host OpenSSH known_hosts entry")
	}
	key, _, options, rest, err := ssh.ParseAuthorizedKey([]byte(parts[1] + " " + parts[2]))
	if err != nil || len(options) != 0 || len(rest) != 0 || key.Type() != parts[1] {
		return fail(ErrInvalidPlan, path, "SSH host-key is not an exact OpenSSH public key")
	}
	return nil
}

type guacamoleXMLParameter struct {
	Name  string `xml:"name,attr"`
	Value string `xml:",chardata"`
}
type guacamoleXMLConnection struct {
	XMLName    xml.Name                `xml:"connection"`
	Name       string                  `xml:"name,attr"`
	Protocol   string                  `xml:"protocol"`
	Parameters []guacamoleXMLParameter `xml:"param"`
}

func guacamoleConnectionXML(c guacamoleConnection) (string, error) {
	if err := validateGuacamoleConnection(c); err != nil {
		return "", err
	}
	connection := guacamoleXMLConnection{Name: "Remote", Protocol: c.Protocol, Parameters: []guacamoleXMLParameter{{"hostname", c.Hostname}, {"port", strconv.Itoa(c.Port)}}}
	if c.Protocol == "ssh" {
		connection.Parameters = append(connection.Parameters, guacamoleXMLParameter{"host-key", c.HostKey})
	}
	data, err := xml.Marshal(connection)
	if err != nil {
		return "", fail(ErrInvalidPlan, "remote-connection", "cannot encode public destination")
	}
	return string(data), nil
}

func guacamoleConnectionFromXML(raw string) (guacamoleConnection, error) {
	c := guacamoleConnection{}
	var decoded guacamoleXMLConnection
	if raw == "" || len(raw) > 32768 || xml.Unmarshal([]byte(raw), &decoded) != nil {
		return c, fail(ErrInvalidPlan, "remote-connection", "public connection XML is invalid")
	}
	c.Protocol = decoded.Protocol
	for _, p := range decoded.Parameters {
		switch p.Name {
		case "hostname":
			c.Hostname = p.Value
		case "port":
			c.Port, _ = strconv.Atoi(p.Value)
		case "host-key":
			c.HostKey = p.Value
		default:
			return c, fail(ErrInvalidPlan, "remote-connection", "destination credentials and overrides are not admitted")
		}
	}
	canonical, err := guacamoleConnectionXML(c)
	if err != nil {
		return c, err
	}
	if canonical != raw {
		return c, fail(ErrInvalidPlan, "remote-connection", "XML differs from the canonical public connection")
	}
	return c, nil
}

func validateGuacamoleDeliveryInputs(unit RenderUnit, path string) (*applicationDeliveryRoute, string, error) {
	if !exactStringList(unit.PublicInputRefs(), []string{"delivery-route", "remote-connection"}) || len(unit.PlanInputRefs()) != 0 || !emptyJSONObject(unit.PlanInputsJSON()) {
		return nil, "", fail(ErrInvalidPlan, path, "requires only the exact delivery route and public remote destination")
	}
	var bindings []rawModuleRenderInputBinding
	expected := []rawModuleRenderInputBinding{
		{TargetRef: "delivery-route", SourceRef: "network.moduleRoute", ValueType: "authority-bound-module-route-v1", Cardinality: "single", DefaultValue: json.RawMessage("null")},
	}
	if decodeStrict(unit.InputBindingsJSON(), &bindings) != nil || !reflect.DeepEqual(bindings, expected) {
		return nil, "", fail(ErrInvalidPlan, path, "remote binding identity differs from the compiler-owned contract")
	}
	var values struct {
		Route      *applicationDeliveryRoute `json:"delivery-route"`
		Connection guacamoleConnection       `json:"remote-connection"`
	}
	if err := decodeStrict(unit.ValuesJSON(), &values); err != nil {
		return nil, "", wrap(ErrInvalidPlan, path, "decode closed remote inputs", err)
	}
	connectionXML, err := guacamoleConnectionXML(values.Connection)
	if err != nil {
		return nil, "", err
	}
	if values.Route != nil {
		if err := validateParsedApplicationDeliveryRoute(*values.Route, guacamoleWorkloadModuleID, "remote", 8080, path+".delivery-route"); err != nil {
			return nil, "", err
		}
	}
	return values.Route, connectionXML, nil
}
