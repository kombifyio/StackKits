package nativehost

import (
	"errors"
	"fmt"
	"github.com/kombifyio/stackkits/internal/architecturev2renderer"
	"github.com/kombifyio/stackkits/internal/engine"
	"github.com/kombifyio/stackkits/internal/localevidence"
	"gopkg.in/yaml.v3"
	"sort"
	"strconv"
	"strings"
)

// componentDeploy renders only what the component actually declared. A
// component without declared resources gets no deploy block at all: a ceiling
// invented for a footprint nobody measured would cause the very kill this
// exists to prevent.
func componentDeploy(declared *architecturev2renderer.ApplicationDeliveryResourcesDescriptor) *standaloneComposeDeploy {
	if declared == nil {
		return nil
	}
	deploy := &standaloneComposeDeploy{}
	if declared.MemoryLimit != "" || declared.CPUs > 0 {
		deploy.Resources.Limits = &standaloneComposeResourceBounds{Memory: declared.MemoryLimit, Pids: declared.PidsLimit}
		if declared.CPUs > 0 {
			deploy.Resources.Limits.CPUs = strconv.FormatFloat(declared.CPUs, 'f', -1, 64)
		}
	}
	if declared.MemoryReservation != "" {
		deploy.Resources.Reservations = &standaloneComposeResourceBounds{Memory: declared.MemoryReservation}
	}
	if deploy.Resources.Limits == nil && deploy.Resources.Reservations == nil {
		return nil
	}
	return deploy
}

// workloadLogging is the bounded log policy every workload container gets.
func workloadLogging() *standaloneComposeLogging {
	return &standaloneComposeLogging{
		Driver:  "json-file",
		Options: map[string]string{"max-size": "10m", "max-file": "3"},
	}
}

// oomScoreAdjForRole biases which container the kernel kills first when the
// host runs out of memory.
//
// The default OOM killer picks by memory footprint, which on a small device
// means it takes the database a workload cannot survive losing. The declared
// component role already says what each container is, so the bias follows it:
// stateful components are protected, and a recomputable worker such as machine
// learning is offered up first. This does not prevent an out-of-memory kill; it
// decides which one hurts least.
func oomScoreAdjForRole(role string) *int {
	scores := map[string]int{
		"database":         -500,
		"database-init":    -500,
		"cache":            -250,
		"application":      -100,
		"machine-learning": 500,
	}
	score, declared := scores[role]
	if !declared {
		return nil
	}
	return &score
}

// standaloneComposeMailNodeModuleRef is the only workload admitted to the
// ADR-0046 mail-node rights: mail ports published on every host address, the
// route host as the mail host name and a TLS-ALPN-01 router passthrough.
const standaloneComposeMailNodeModuleRef = "stackkits-stalwart-runtime"

// standaloneComposeControlPlaneModuleRef is the only workload admitted to the
// route-host binding on a private route: Paperclip's hostname guard must know
// the route host, and Paperclip is never published.
const standaloneComposeControlPlaneModuleRef = "stackkits-paperclip-runtime"

// standaloneComposeControlPlaneRouteHost binds the private route host to the
// Paperclip entry component's declared variable. Without a route nothing is
// bound and Paperclip answers only loopback.
func standaloneComposeControlPlaneRouteHost(
	bundle architecturev2renderer.ApplicationDeliveryBundleDescriptor,
	component architecturev2renderer.ApplicationDeliveryComponentDescriptor,
	service *standaloneComposeService,
) error {
	if component.ID != bundle.EntryComponent || len(component.PublishedTCPPorts) != 0 || component.ACMETLSALPNPort != 0 {
		return errors.New("the control plane binds only its route host")
	}
	if bundle.Route.Exposure == "public" {
		return errors.New("the control plane is never published")
	}
	if bundle.Route.ID == "" || bundle.Route.Host == "" {
		return nil
	}
	for _, name := range component.RouteHostEnvironment {
		if _, conflict := service.Environment[name]; conflict {
			return errors.New("control plane route-host binding conflicts with a declared variable")
		}
		service.Environment[name] = strings.ReplaceAll(bundle.Route.Host, "$", "$$")
	}
	return nil
}

// standaloneComposeHostBindings applies the ADR-0046 mail-node rights and the
// Paperclip route-host binding to their entry components. It refuses them
// anywhere else, so every other workload keeps publishing nothing beyond its
// loopback health port.
func standaloneComposeHostBindings(
	bundle architecturev2renderer.ApplicationDeliveryBundleDescriptor,
	component architecturev2renderer.ApplicationDeliveryComponentDescriptor,
	service *standaloneComposeService,
) error {
	if len(component.PublishedTCPPorts) == 0 && len(component.RouteHostEnvironment) == 0 && component.ACMETLSALPNPort == 0 {
		return nil
	}
	if bundle.ModuleRef == standaloneComposeControlPlaneModuleRef {
		return standaloneComposeControlPlaneRouteHost(bundle, component, service)
	}
	if bundle.ModuleRef != standaloneComposeMailNodeModuleRef || component.ID != bundle.EntryComponent ||
		bundle.Route.ID == "" || bundle.Route.Host == "" || bundle.Route.Exposure != "public" {
		return errors.New("published mail ports are admitted only for the public mail node entry")
	}
	for _, port := range component.PublishedTCPPorts {
		service.Ports = append(service.Ports, fmt.Sprintf("%d:%d/tcp", port, port))
	}
	for _, name := range component.RouteHostEnvironment {
		if _, conflict := service.Environment[name]; conflict {
			return errors.New("mail node route-host binding conflicts with a declared variable")
		}
		service.Environment[name] = strings.ReplaceAll(bundle.Route.Host, "$", "$$")
	}
	if component.ACMETLSALPNPort != 0 {
		router := "stackkit-" + bundle.Route.ServiceRef + "-acme-tls-alpn"
		service.Labels["traefik.tcp.routers."+router+".entrypoints"] = "websecure"
		service.Labels["traefik.tcp.routers."+router+".rule"] = "HostSNI(`" + bundle.Route.Host + "`) && ALPN(`acme-tls/1`)"
		service.Labels["traefik.tcp.routers."+router+".tls.passthrough"] = "true"
		service.Labels["traefik.tcp.routers."+router+".service"] = router
		service.Labels["traefik.tcp.services."+router+".loadbalancer.server.port"] = strconv.Itoa(component.ACMETLSALPNPort)
	}
	return nil
}

func standaloneComposeNeedsDockerRoot(bundle architecturev2renderer.ApplicationDeliveryBundleDescriptor) bool {
	for _, component := range bundle.Components {
		for _, volume := range component.Volumes {
			if volume.SelfPath {
				return true
			}
		}
		if component.DockerLifecycleOwner {
			return true
		}
	}
	return false
}

func (o *osStandaloneComposeWorkloadOperations) render(
	bundle architecturev2renderer.ApplicationDeliveryBundleDescriptor,
) ([]byte, []byte, map[string][]byte, error) {
	return o.renderWithDockerRoot(bundle, "")
}

func (o *osStandaloneComposeWorkloadOperations) renderWithDockerRoot(
	bundle architecturev2renderer.ApplicationDeliveryBundleDescriptor,
	dockerRoot string,
) ([]byte, []byte, map[string][]byte, error) {
	return o.renderWithHostFacts(bundle, standaloneComposeHostFacts{dockerRoot: dockerRoot})
}

// renderWithHostFacts renders a curated workload from its embedded module
// declaration and an own application from its reviewed definition. Nothing else
// has a Compose project.
func (o *osStandaloneComposeWorkloadOperations) renderWithHostFacts(
	bundle architecturev2renderer.ApplicationDeliveryBundleDescriptor,
	facts standaloneComposeHostFacts,
) ([]byte, []byte, map[string][]byte, error) {
	if bundle.OwnApplication {
		return o.renderOwnApplication(bundle)
	}
	module, declared, err := engine.EmbeddedAppModuleV3(bundle.ModuleRef)
	if err != nil {
		return nil, nil, nil, fmt.Errorf("load embedded workload module: %w", err)
	}
	if !declared {
		return nil, nil, nil, errors.New("workload has no embedded module declaration")
	}
	return o.renderAppModule(module, bundle, facts)
}

// bindOwnerEnvironment binds the variables that receive the owner's identity
// from this node's custody.
func (o *osStandaloneComposeWorkloadOperations) bindOwnerEnvironment(
	component architecturev2renderer.ApplicationDeliveryComponentDescriptor,
	service *standaloneComposeService,
) error {
	if len(component.OwnerEnvironment) == 0 {
		return nil
	}
	owner, err := localevidence.LoadOwnerCustody(o.workspaceRoot)
	if err != nil {
		return fmt.Errorf("resolve workload owner identity: %w", err)
	}
	for key, field := range component.OwnerEnvironment {
		_, hasPublic := component.Environment[key]
		_, hasSecret := component.SecretEnvironment[key]
		if key == "" || field != "email" || strings.TrimSpace(owner.PocketID.Email) == "" || hasPublic || hasSecret {
			return errors.New("workload owner identity binding is invalid or ambiguous")
		}
		service.Environment[key] = strings.ReplaceAll(owner.PocketID.Email, "$", "$$")
	}
	return nil
}

// bindComponentHostTraits binds the rights a component resolves on this node:
// identity, CI trust and the owner-enabled notify gateway. The document holds
// the routing network the identity binding requires.
func (o *osStandaloneComposeWorkloadOperations) bindComponentHostTraits(
	bundle architecturev2renderer.ApplicationDeliveryBundleDescriptor,
	component architecturev2renderer.ApplicationDeliveryComponentDescriptor,
	facts standaloneComposeHostFacts,
	document standaloneComposeDocument,
	service *standaloneComposeService,
	secretValues map[string]string,
	configFiles map[string][]byte,
) error {
	if err := applyHomeAssistantIntegrations(bundle.ModuleRef, component.ID, service, configFiles); err != nil {
		return err
	}
	if err := applyJellyfinSSOPlugin(component.JellyfinSSOPlugin, service, configFiles); err != nil {
		return err
	}
	if err := applyHomeAssistantOIDC(o.workspaceRoot, bundle.Route.CoreModuleRef, component.HomeAssistantOIDC, service, configFiles); err != nil {
		return err
	}
	// It changes the service only after its last refusal, so an application with a
	// password of its own runs without the home sign-in; its setup says why.
	if err := applyHomeIdentityAccess(o.workspaceRoot, bundle.Route.CoreModuleRef, document.Networks["stackkit-routing"], component.HomeIdentityAccess, service, configFiles); err != nil && !bundle.SignInBesideOwnLogin() {
		return err
	}
	if err := applyDevCIFabricTrust(o.workspaceRoot, bundle, component, service, configFiles); err != nil {
		return err
	}
	if err := applyHomeAssistantNotify(component.HomeAssistantNotify, facts.notify, service, configFiles); err != nil {
		return err
	}
	if err := applyPocketIDClientEnvironment(o.workspaceRoot, bundle, component, service, secretValues, configFiles); err != nil {
		return err
	}
	if len(component.SettingFiles) != 0 {
		files := make(map[string][]byte, len(component.SettingFiles))
		for target, body := range component.SettingFiles {
			files[target] = []byte(body)
		}
		if err := mountServiceFiles(service, configFiles, files, "a file of the household's look shadows another runtime file"); err != nil {
			return err
		}
	}
	applyApplicationPassword(bundle, component, facts.applicationPassword, service, secretValues)
	return nil
}

// finishStandaloneComposeProject validates the host-bound companions, applies
// the Full Local network and writes the Compose definition and its private
// .env. Every render path ends here.
func finishStandaloneComposeProject(
	bundle architecturev2renderer.ApplicationDeliveryBundleDescriptor,
	document standaloneComposeDocument,
	secretValues map[string]string,
	configFiles map[string][]byte,
) ([]byte, []byte, map[string][]byte, error) {
	if err := validateHomeAssistantMatterRuntime(bundle, &document, configFiles); err != nil {
		return nil, nil, nil, err
	}
	if err := validateHomeAssistantHomeKitRuntime(bundle, &document, configFiles); err != nil {
		return nil, nil, nil, err
	}
	if bundle.DataProfile.FullLocal() {
		if bundle.LocalNetwork == nil {
			return nil, nil, nil, errors.New("Full Local requires its plan-bound network")
		}
		if err := bundle.LocalNetwork.Validate(); err != nil {
			return nil, nil, nil, err
		}
		for key, network := range document.Networks {
			if network.External {
				continue
			}
			name := network.Name
			if name == "" {
				name = document.Name + "_" + key
				network.Name = name
			}
			network.DriverOpts, network.Labels = architecturev2renderer.FullLocalNetworkOptions(bundle.LocalNetwork.StackID, name)
			network.Labels[architecturev2renderer.FullLocalResolverLabel] = bundle.LocalNetwork.Resolver
			document.Networks[key] = network
		}
		for key, service := range document.Services {
			service.DNS = []string{bundle.LocalNetwork.Resolver}
			service.Restart = "no"
			document.Services[key] = service
		}
	}
	var compose []byte
	var err error
	if bundle.OwnApplication {
		compose, err = marshalOwnCompose(document)
	} else {
		compose, err = yaml.Marshal(document)
	}
	if err != nil {
		return nil, nil, nil, fmt.Errorf("marshal standalone Compose definition: %w", err)
	}
	variables := make([]string, 0, len(secretValues))
	for variable := range secretValues {
		variables = append(variables, variable)
	}
	sort.Strings(variables)
	var environment strings.Builder
	for _, variable := range variables {
		environment.WriteString(variable)
		environment.WriteByte('=')
		environment.WriteString(secretValues[variable])
		environment.WriteByte('\n')
	}
	return compose, []byte(environment.String()), configFiles, nil
}
