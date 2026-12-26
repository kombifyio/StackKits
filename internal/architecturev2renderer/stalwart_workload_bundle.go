package architecturev2renderer

import (
	"reflect"
	"slices"
)

const (
	stalwartWorkloadModuleID = "stackkits-stalwart-runtime"

	// StalwartACMETLSALPNPort is Stalwart's HTTPS listener. The router passes
	// only TLS-ALPN-01 challenges for the route host to it (ADR-0046).
	StalwartACMETLSALPNPort = 443
	// StalwartHostnameEnv carries the route host, which is the mail host name.
	StalwartHostnameEnv = "STALWART_HOSTNAME"
)

// StalwartPublishedPorts are the mail ports the node publishes (ADR-0046):
// SMTP, submissions, submission, IMAPS and ManageSieve.
var StalwartPublishedPorts = []int{25, 465, 587, 993, 4190}

const stalwartWorkloadRendererSchema = `stackkit.workload-bundle/v2|StalwartWorkloadBundle|application-adapter|route:authority-bound-module-route-v1,public-host-required|provider-lifecycle:not-owned|components:stalwart|egress:smtp-acme-updates|entrypoint:governed-seed-v1|published-ports:25,465,587,993,4190|acme:tls-alpn-01-router-passthrough-443|hostname:route-host|health:http-healthz-ready-8080|release:` + stalwartRelease + `|secret-material:not-included`

// validateStalwartMailRoute requires the public HTTPS route whose host becomes
// the mail host name, the MX target and the ACME certificate name.
func validateStalwartMailRoute(route *applicationDeliveryRoute, path string) error {
	if route == nil || route.Host == "" || route.Exposure != "public" || route.Protocol != "https" || !route.TLS.Required {
		return fail(ErrInvalidPlan, path, "the own mail server requires a public HTTPS route with a host name")
	}
	return nil
}

func stalwartPublishedPorts() []selectedPaaSPublishedPort {
	ports := make([]selectedPaaSPublishedPort, 0, len(StalwartPublishedPorts))
	for _, port := range StalwartPublishedPorts {
		ports = append(ports, selectedPaaSPublishedPort{Port: port, Protocol: "tcp"})
	}
	return ports
}

func validateStalwartRuntimeComponents(components []selectedPaaSRuntimeComponent, path string) error {
	entrypoint, err := pinnedStringListReadOnly(stalwartEntrypointJSON)
	if err != nil {
		return wrap(ErrInvalidPlan, path, "decode the governed Stalwart entrypoint", err)
	}
	return governedComponentGraph{
		moduleID: stalwartWorkloadModuleID, name: "Stalwart", release: stalwartRelease,
		allowAnyResources: true,
		components: []selectedPaaSRuntimeComponent{{
			ID: "stalwart", Role: "application", Lifecycle: "daemon", Egress: true,
			Image:                selectedPaaSRuntimeImage{Ref: stalwartImageRef, Digest: stalwartImageDigest},
			NetworkRefs:          []string{"mail-server-internal"},
			Entrypoint:           entrypoint,
			SecretFiles:          []selectedPaaSSecretFile{stalwartAdminPasswordFile},
			RouteHostEnvironment: map[string]string{StalwartHostnameEnv: "route-host"},
			PublishedPorts:       stalwartPublishedPorts(),
			AcmeTLSALPNPort:      StalwartACMETLSALPNPort,
			Volumes: []selectedPaaSRuntimeVolume{
				governedVolume("data", "/var/lib/stalwart", true),
				governedCacheVolume("config", "/etc/stalwart"),
			},
			Health: selectedPaaSRuntimeHealth{Kind: "http", Path: "/healthz/ready", Port: 8080},
		}},
	}.validate(components, path)
}

// componentHostBindings are the host-facing rights of a workload's entry
// component: published TCP ports, route-host variables and the ACME TLS-ALPN
// passthrough. Only the Stalwart mail node and the Paperclip route host hold any.
type componentHostBindings struct {
	PublishedTCPPorts    []int
	RouteHostEnvironment []string
	ACMETLSALPNPort      int
}

// parseComponentHostBindings admits the ADR-0046 mail-node fields only for
// the Stalwart entry component with its exact port set and a public route
// host, and the private route-host binding only for the Paperclip entry
// component. Every other workload keeps the loopback-only publication rule.
func parseComponentHostBindings(component selectedPaaSRuntimeComponent, moduleRef string, route *applicationDeliveryRoute, path string) (componentHostBindings, error) {
	if len(component.PublishedPorts) == 0 && len(component.RouteHostEnvironment) == 0 && component.AcmeTLSALPNPort == 0 {
		return componentHostBindings{}, nil
	}
	// The Paperclip entry component binds the route host alone (its private
	// hostname guard), never a port or the ACME passthrough.
	if moduleRef == paperclipWorkloadModuleID {
		return parsePaperclipRouteHostFields(component, route, path)
	}
	if moduleRef != stalwartWorkloadModuleID || component.ID != "stalwart" {
		return componentHostBindings{}, fail(ErrInvalidPlan, path, "published mail ports, route-host binding and ACME passthrough are admitted only for the governed mail node")
	}
	if !reflect.DeepEqual(component.PublishedPorts, stalwartPublishedPorts()) ||
		!reflect.DeepEqual(component.RouteHostEnvironment, map[string]string{StalwartHostnameEnv: "route-host"}) ||
		component.AcmeTLSALPNPort != StalwartACMETLSALPNPort {
		return componentHostBindings{}, fail(ErrInvalidPlan, path, "mail-node ports, host binding or ACME passthrough differ from the closed Stalwart contract")
	}
	if err := validateStalwartMailRoute(route, path); err != nil {
		return componentHostBindings{}, err
	}
	return componentHostBindings{
		PublishedTCPPorts:    slices.Clone(StalwartPublishedPorts),
		RouteHostEnvironment: []string{StalwartHostnameEnv},
		ACMETLSALPNPort:      StalwartACMETLSALPNPort,
	}, nil
}

func stalwartWorkload() governedWorkload {
	return governedWorkload{
		kind: "StalwartWorkloadBundle", name: "Stalwart", slug: "stalwart", workloadRef: "mail-server",
		release: stalwartRelease, imageRef: stalwartImageRef, imageDigest: stalwartImageDigest, schema: stalwartWorkloadRendererSchema,
		templateRef: "builtin://workloads/stalwart/bundle/v1.json", version: "1.0.0",
		endpoint:    governedWorkloadEndpoint{port: 8080, dataClasses: []string{"personal"}, protocols: []string{"https"}, exposures: []string{"public"}},
		secretSlots: []string{"admin-password"},
		inputs: func(w governedWorkload, unit RenderUnit, path string) (governedWorkloadInputs, error) {
			inputs, err := governedRouteInputs(w, unit, path)
			if err != nil {
				return inputs, err
			}
			return inputs, validateStalwartMailRoute(inputs.route, path)
		},
		components: validateStalwartRuntimeComponents,
		rendered: func(bundle *selectedPaaSWorkloadBundle, _ []selectedPaaSRuntimeComponent, path string) error {
			return validateStalwartMailRoute(bundle.DeliveryRoute, path+".deliveryRoute")
		},
		// The Stalwart descriptor carries the mail host instead of components.
		describe: func(bundle selectedPaaSWorkloadBundle, descriptor *WorkloadBundleDescriptor) {
			descriptor.Components = nil
			descriptor.MailHost, descriptor.AdminPasswordRef = bundle.DeliveryRoute.Host, bundle.SecretRefs["admin-password"]
		},
	}.closed()
}

func ParseStalwartWorkloadBundle(data []byte) (WorkloadBundleDescriptor, error) {
	return stalwartWorkload().parse(data)
}

func init() { registerGovernedApplication(stalwartWorkload) }
