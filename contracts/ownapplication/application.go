// Package ownapplication defines Homelab-owned desired state consumed by the
// node's StackKits renderer. It grants no host, daemon or provider authority.
package ownapplication

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"reflect"
	"strings"
)

const APIVersion = "homelab.own-application/v1"
const APIVersionV2 = "homelab.own-application/v2"
const APIVersionV3 = "homelab.own-application/v3"

// APIVersionV4 is one container StackKits rebuilt from an observed container
// it did not install ("Stack it"). It is the v2 single-container form plus the
// adoption source and the host ports the original published.
const APIVersionV4 = "homelab.own-application/v4"
const BundleVersion = "stackkit.own-application-bundle/v1"
const ModuleRef = "stackkits-own-application-runtime"

// Application is deliberately closed: users supply an image, never Compose,
// capabilities, host mounts, devices or network configuration.
//
// A homelab.own-application/v3 document declares a Compose project instead of
// a single container: it lists its services and carries no image or httpPort of
// its own. homelab.own-application/v5 always declares its containers this way.
type Application struct {
	OutboundInternet *bool             `json:"outboundInternet,omitempty"`
	APIVersion       string            `json:"apiVersion"`
	Name             string            `json:"name"`
	Image            string            `json:"image,omitempty"`
	HTTPPort         int               `json:"httpPort,omitempty"`
	Hostname         string            `json:"hostname"`
	SignIn           *bool             `json:"signIn,omitempty"`
	Environment      map[string]string `json:"environment,omitempty"`
	SecretRefs       map[string]string `json:"secretRefs,omitempty"`
	Volume           *Volume           `json:"volume,omitempty"`
	Resources        Resources         `json:"resources,omitempty"`
	// Services declares the containers of a homelab.own-application/v3 or v5
	// project. The one-container forms keep their image and httpPort here.
	Services []Service `json:"services,omitempty"`
	// AdoptedFrom and PublishedPorts belong to homelab.own-application/v4
	// only: the observed source of an adopted container and the host ports it
	// published, kept so LAN host:port clients keep working.
	AdoptedFrom    *AdoptedFrom    `json:"adoptedFrom,omitempty"`
	PublishedPorts []PublishedPort `json:"publishedPorts,omitempty"`
	// EgressAllowlist grants explicit per-target IPv4 egress (LAN or API
	// host:port/protocol) under the managed own-application firewall without
	// opening general LAN or Internet access. Belongs to v2, v4 and v5 only.
	EgressAllowlist []EgressTarget `json:"egressAllowlist,omitempty"`
	// IntegrationOptions records explicit opt-in integrations chosen for this
	// own application (both default to false when omitted).
	IntegrationOptions *IntegrationOptions `json:"integrationOptions,omitempty"`
	// LocalBuild admits an image built on this node (rootless OCI build) from
	// an owner-reviewed build context instead of pulling it from a registry
	// (D-2026-12-25-10). Belongs to v2 only; see LocalBuildSource.
	LocalBuild *LocalBuildSource `json:"localBuild,omitempty"`
	// Routes are the web addresses of a homelab.own-application/v5
	// application. The one-address versions use hostname, signIn and httpPort.
	Routes []Route `json:"routes,omitempty"`
	// GeneratedSecrets are the random values the node makes for a v5
	// application; secretValues of its services take them.
	GeneratedSecrets []GeneratedSecret `json:"generatedSecrets,omitempty"`
}

// LocalBuildRegistry is the image trust class of locally built images. It is
// not a DNS name, so the registry importer (SplitImage) can never pull it.
const LocalBuildRegistry = "local-build"

// LocalBuildSource pins one locally built rootless OCI image. Security comes
// from isolation and pinning rather than from a registry: the exact image and
// build-context digests, a non-empty pinned RFC1918 egress allowlist under the
// managed own-application firewall, explicit resource caps, and no outbound
// Internet unless the owner elevated it by a named approval.
type LocalBuildSource struct {
	// ImageDigest is the sha256 digest of the locally built OCI image
	// configuration (the local image ID) the node must observe before running.
	ImageDigest string `json:"imageDigest"`
	// SourceDigest is the sha256 digest of the build context (including the
	// Dockerfile) the owner or verify harness reviewed.
	SourceDigest string `json:"sourceDigest"`
	// OutboundApprovalRef names the owner approval that elevates this local
	// build to outbound Internet. It is required exactly when outboundInternet
	// is true.
	OutboundApprovalRef string `json:"outboundApprovalRef,omitempty"`
}

// LocalBuildImage is the only image reference a local build may declare:
// local-build/<name>@sha256:<64 hex>.
func LocalBuildImage(name, imageDigest string) string {
	return LocalBuildRegistry + "/" + name + "@" + imageDigest
}

// IsLocalBuild reports whether the application runs a locally built image.
func (a Application) IsLocalBuild() bool { return a.LocalBuild != nil }

// IntegrationOptions records explicit opt-in integrations chosen for an own
// application (at "Stack it" time or updated post-adoption). Both default to
// false (opt-in).
type IntegrationOptions struct {
	SecurityObservability bool `json:"securityObservability,omitempty"`
	MonitoringIntegration bool `json:"monitoringIntegration,omitempty"`
}

// MaxEgressAllowlist bounds the number of explicit per-app egress targets.
const MaxEgressAllowlist = 16

// EgressTarget is one explicit IPv4 destination a firewalled own application
// may initiate connections to (for example a LAN appliance or MCP backend).
type EgressTarget struct {
	Host     string `json:"host"`
	Port     int    `json:"port"`
	Protocol string `json:"protocol"`
}

// AdoptedFrom records the observed container an adopted application was
// rebuilt from. It is evidence of origin, never runtime authority.
type AdoptedFrom struct {
	ContainerID string `json:"containerId"`
	// ImageDigest is the registry manifest digest the original ran.
	ImageDigest string `json:"imageDigest"`
	// SourceImage is the original upstream image reference (for example
	// ghcr.io/org/app:1.2.3) observed before digest-pinning.
	SourceImage string `json:"sourceImage,omitempty"`
	// Volumes names the data source copied into the named volume:
	// volume:<name> or bind:<absolute host path>. At most one.
	Volumes []string `json:"volumes,omitempty"`
	// OriginalConfigRef names the configuration the original came from, for
	// example compose:<project>/<service> or docker:<container name>.
	OriginalConfigRef string `json:"originalConfigRef"`
}

// PublishedPort is one host port the adopted container keeps publishing.
type PublishedPort struct {
	HostIP        string `json:"hostIP,omitempty"`
	HostPort      int    `json:"hostPort"`
	ContainerPort int    `json:"containerPort"`
	Protocol      string `json:"protocol"`
}

// Service is one container of an own Compose project. In v3 exactly one
// service declares httpPort and is routed on the project hostname; v5 names
// its routes instead. Every other service stays on the private network.
type Service struct {
	Name        string            `json:"name"`
	Image       string            `json:"image"`
	SourceImage string            `json:"sourceImage,omitempty"`
	HTTPPort    int               `json:"httpPort,omitempty"`
	Environment map[string]string `json:"environment,omitempty"`
	SecretRefs  map[string]string `json:"secretRefs,omitempty"`
	Volume      *Volume           `json:"volume,omitempty"`
	Resources   Resources         `json:"resources,omitempty"`
	DependsOn   []string          `json:"dependsOn,omitempty"`
	// Command and Entrypoint replace the image's own start command. They, the
	// named volumes and the configuration files belong to v5 only.
	Command     []string      `json:"command,omitempty"`
	Entrypoint  []string      `json:"entrypoint,omitempty"`
	Volumes     []NamedVolume `json:"volumes,omitempty"`
	ConfigFiles []ConfigFile  `json:"configFiles,omitempty"`
	// SecretValues is the text of a secret variable the node fills itself,
	// with {{generated:<name>}} for each generated value in it. A variable of
	// secretRefs without one is private input of whoever creates.
	SecretValues map[string]string `json:"secretValues,omitempty"`
}

// UnmarshalJSON keeps the v1 wire shape closed even when a caller decodes a
// bundle directly rather than calling Parse. An explicit null is not a bool.
func (a *Application) UnmarshalJSON(raw []byte) error {
	type wire Application
	var value wire
	if err := Decode(raw, &value); err != nil {
		return err
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(raw, &fields); err != nil {
		return err
	}
	if err := closeV5Fields(value.APIVersion, fields); err != nil {
		return err
	}
	if flag, present := fields["outboundInternet"]; present {
		if !egressVersion(value.APIVersion) || bytes.Equal(bytes.TrimSpace(flag), []byte("null")) {
			return errors.New("outboundInternet is a boolean field of homelab.own-application/v2, v4 and v5 only")
		}
	}
	if rawAllow, present := fields["egressAllowlist"]; present {
		if !egressVersion(value.APIVersion) || bytes.Equal(bytes.TrimSpace(rawAllow), []byte("null")) {
			return errors.New("egressAllowlist is a field of homelab.own-application/v2, v4 and v5 only")
		}
	}
	for _, field := range []string{"adoptedFrom", "publishedPorts"} {
		if raw, present := fields[field]; present {
			if value.APIVersion != APIVersionV4 || bytes.Equal(bytes.TrimSpace(raw), []byte("null")) {
				return fmt.Errorf("%s is a field of homelab.own-application/v4 only", field)
			}
		}
	}
	if rawLocal, present := fields["localBuild"]; present {
		if value.APIVersion != APIVersionV2 || bytes.Equal(bytes.TrimSpace(rawLocal), []byte("null")) {
			return errors.New("localBuild is an object field of homelab.own-application/v2 only")
		}
	}
	if rawIntegration, present := fields["integrationOptions"]; present && bytes.Equal(bytes.TrimSpace(rawIntegration), []byte("null")) {
		return errors.New("integrationOptions must be an object when present")
	}
	*a = Application(value)
	return nil
}

type Volume struct {
	MountPath string `json:"mountPath"`
}
type Resources struct {
	MemoryMiB int     `json:"memoryMiB,omitempty"`
	CPUs      float64 `json:"cpus,omitempty"`
}

func Decode(raw []byte, target any) error {
	if len(raw) == 0 || len(raw) > 64<<10 {
		return errors.New("own application document must be 1..65536 bytes")
	}
	if err := closedKeys(json.NewDecoder(bytes.NewReader(raw)), reflect.TypeOf(target)); err != nil {
		return err
	}
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(target); err != nil {
		return fmt.Errorf("closed own application contract: %w", err)
	}
	if decoder.Decode(new(any)) != io.EOF {
		return errors.New("own application document must contain one JSON value")
	}
	return nil
}
func Parse(raw []byte) (Application, error) {
	var a Application
	if err := Decode(raw, &a); err != nil {
		return a, err
	}
	return a, a.Validate()
}

// closedKeys refuses a repeated object key, and a key that is not exactly the
// name of a field of t. The decoder itself ignores case: without this check
// "SignIn" would silently replace the "signIn" beside it. A map takes any key.
// A type that decodes itself checks its own fields.
func closedKeys(decoder *json.Decoder, t reflect.Type) error {
	token, err := decoder.Token()
	if err != nil {
		return err
	}
	delim, container := token.(json.Delim)
	if !container {
		return nil
	}
	for t != nil && !decodesItself(t) && t.Kind() == reflect.Pointer {
		t = t.Elem()
	}
	var fields map[string]reflect.Type
	var element reflect.Type
	switch {
	case t == nil || decodesItself(t):
	case t.Kind() == reflect.Struct:
		fields = map[string]reflect.Type{}
		jsonFields(t, fields)
	case t.Kind() == reflect.Map || t.Kind() == reflect.Slice || t.Kind() == reflect.Array:
		element = t.Elem()
	}
	switch delim {
	case '{':
		seen := map[string]bool{}
		for decoder.More() {
			token, err = decoder.Token()
			if err != nil {
				return err
			}
			key, ok := token.(string)
			if !ok {
				return errors.New("invalid JSON object key")
			}
			if seen[key] {
				return errors.New("own application JSON repeats an object key")
			}
			seen[key] = true
			next := element
			if fields != nil {
				if next, ok = fields[key]; !ok {
					return fmt.Errorf("unknown field %.80q; field names are case-sensitive", key)
				}
			}
			if err = closedKeys(decoder, next); err != nil {
				return err
			}
		}
	case '[':
		for decoder.More() {
			if err = closedKeys(decoder, element); err != nil {
				return err
			}
		}
	default:
		return errors.New("invalid JSON container")
	}
	_, err = decoder.Token()
	return err
}

func decodesItself(t reflect.Type) bool {
	return reflect.PointerTo(t).Implements(reflect.TypeFor[json.Unmarshaler]())
}

// jsonFields collects the exact JSON names of a struct's fields, those of
// embedded structs included.
func jsonFields(t reflect.Type, fields map[string]reflect.Type) {
	for field := range t.Fields() {
		tag, _, _ := strings.Cut(field.Tag.Get("json"), ",")
		embedded := field.Type
		if embedded.Kind() == reflect.Pointer {
			embedded = embedded.Elem()
		}
		switch {
		case field.Tag.Get("json") == "-":
		case field.Anonymous && tag == "" && embedded.Kind() == reflect.Struct:
			jsonFields(embedded, fields)
		case !field.IsExported():
		case tag == "":
			fields[field.Name] = field.Type
		default:
			fields[tag] = field.Type
		}
	}
}
