package nativehost

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/kombifyio/stackkits/contracts/ownapplication"
	"github.com/kombifyio/stackkits/contracts/runtimeexecutor"
	"github.com/kombifyio/stackkits/internal/architecturev2renderer"
	"github.com/kombifyio/stackkits/internal/localevidence"
	"github.com/kombifyio/stackkits/internal/logging"
	"github.com/kombifyio/stackkits/internal/ownappfirewall"
	"github.com/kombifyio/stackkits/pkg/workloadremoval"
	"gopkg.in/yaml.v3"
)

func composeComponentImage(c architecturev2renderer.ApplicationDeliveryComponentDescriptor) string {
	if c.ImageID != "" {
		return c.ImageID
	}
	if c.ImageDigest == "" {
		return c.ImageRef
	}
	return c.ImageRef + "@" + c.ImageDigest
}
func (o *osStandaloneComposeWorkloadOperations) workloadSecretMaterial(ref string) ([]byte, error) {
	if o.preview {
		return []byte("<custody-reference>"), nil
	}
	if o.trial != nil {
		return o.trial.secret(ref)
	}
	return localevidence.ResolveLocalSecretMaterial(o.workspaceRoot, ref)
}

// renderOwnApplication renders the Compose project of an own application: one
// unprivileged service per declared service with its reviewed limits, all on the
// project's private network, and one routed service behind the Core router.
func (o *osStandaloneComposeWorkloadOperations) renderOwnApplication(
	bundle architecturev2renderer.ApplicationDeliveryBundleDescriptor,
) ([]byte, []byte, map[string][]byte, error) {
	return o.renderOwnApplicationWith(bundle, architecturev2renderer.OwnApplicationCapabilities)
}

func (o *osStandaloneComposeWorkloadOperations) renderOwnApplicationWith(
	bundle architecturev2renderer.ApplicationDeliveryBundleDescriptor, capabilities []string,
) ([]byte, []byte, map[string][]byte, error) {
	if _, err := standaloneComposeCoreNetwork(bundle.Route.CoreModuleRef); err != nil {
		return nil, nil, nil, err
	}
	// An adopted application keeps the host ports its original published.
	// Docker publishes only on the firewalled bridge (with or without outbound
	// Internet), never on the internal one.
	if len(bundle.OwnApplicationPorts) != 0 && !bundle.OwnApplicationFirewalled {
		return nil, nil, nil, errors.New("own application published ports require the reviewed firewalled bridge")
	}
	network := ownApplicationNetworkName(bundle.WorkloadRef, bundle.NodeRef)
	private := standaloneComposeNetwork{Name: network, Internal: true, Labels: map[string]string{ownNetworkLabel: "v1"}}
	if bundle.OwnApplicationFirewalled {
		ipv6 := false
		private = standaloneComposeNetwork{Name: network, EnableIPv6: &ipv6, DriverOpts: map[string]string{"com.docker.network.bridge.name": ownappfirewall.Bridge(network)}, Labels: map[string]string{ownNetworkLabel: "v1", ownEgressLabel: "v1"}}
	}
	document := standaloneComposeDocument{
		Name:     "stackkit-" + bundle.WorkloadRef + "-" + bundle.NodeRef,
		Services: map[string]standaloneComposeService{},
		Networks: map[string]standaloneComposeNetwork{"own-private": private},
		Volumes:  map[string]map[string]any{},
	}
	configFiles := map[string][]byte{}
	for _, component := range bundle.Components {
		service := standaloneComposeService{
			Image:       composeComponentImage(component),
			Command:     standaloneComposeLiteralArguments(component.Command),
			Entrypoint:  standaloneComposeLiteralArguments(component.Entrypoint),
			PullPolicy:  "never",
			Restart:     "unless-stopped",
			Logging:     workloadLogging(),
			OOMScoreAdj: oomScoreAdjForRole(component.Role),
			DependsOn:   map[string]standaloneComposeDependency{},
			Environment: map[string]string{},
			// Every service stays on the project's private network: the private
			// services reach the routed one, and nothing reaches the host or
			// the Internet.
			Networks: []string{"own-private"},
			Labels: map[string]string{
				"io.stackkit.health-failure": component.HealthFailure,
				"io.stackkit.lifecycle":      component.Lifecycle,
			},
			Deploy:       componentDeploy(component.Resources),
			CapDrop:      []string{"ALL"},
			CapAdd:       slices.Clone(capabilities),
			SecurityOpt:  []string{"no-new-privileges:true"},
			PidsLimit:    architecturev2renderer.OwnApplicationPidsLimit,
			MemLimit:     component.Resources.MemoryLimit,
			MemSwapLimit: component.Resources.MemoryLimit,
			CPUs:         strconv.FormatFloat(component.Resources.CPUs, 'f', -1, 64),
		}
		if bundle.OwnApplicationFirewalled {
			service.Restart = "no"
			service.MACAddress = ownappfirewall.MAC(network)
			if bundle.OwnApplicationProject {
				service.MACAddress = ownappfirewall.MemberMAC(network, component.ID)
			}
			service.Sysctls = map[string]string{"net.ipv6.conf.all.disable_ipv6": "1", "net.ipv6.conf.default.disable_ipv6": "1"}
			// Public resolvers keep Docker's embedded DNS forwarding inside
			// the container namespace, through the bridge firewall: with a
			// host-loopback resolver Docker would forward from the host
			// namespace, around it. Ingress-only drops those queries too.
			service.DNS = []string{"1.1.1.1", "9.9.9.9"}
			service.Labels[ownEgressLabel] = "v1"
		}
		for _, dependency := range component.DependsOn {
			service.DependsOn[dependency] = standaloneComposeDependency{Condition: "service_started"}
		}
		for key, value := range component.Environment {
			service.Environment[key] = strings.ReplaceAll(value, "$", "$$")
		}
		for environmentName, slot := range component.SecretEnvironment {
			secretRef, exists := bundle.SecretRefs[slot]
			if !exists {
				return nil, nil, nil, errors.New("standalone component references an absent secret slot")
			}
			material, err := o.ownApplicationSecret(slot, secretRef)
			if err != nil {
				return nil, nil, nil, err
			}
			service.Environment[environmentName] = strings.ReplaceAll(material, "$", "$$")
		}
		for _, volume := range component.Volumes {
			ref := component.ID + "-" + volume.ID
			document.Volumes[ref] = map[string]any{}
			service.Volumes = append(service.Volumes, ref+":"+volume.Target)
		}
		if err := o.renderOwnConfigFiles(bundle, component, &service, configFiles); err != nil {
			return nil, nil, nil, err
		}
		if component.ID == bundle.EntryComponent {
			for _, port := range bundle.OwnApplicationPorts {
				binding := fmt.Sprintf("%d:%d/%s", port.HostPort, port.ContainerPort, port.Protocol)
				if port.HostIP != "" {
					binding = port.HostIP + ":" + binding
				}
				service.Ports = append(service.Ports, binding)
			}
		}
		for key, value := range o.ownRouteLabels(bundle, component.ID) {
			service.Labels[key] = value
		}
		document.Services[component.ID] = service
	}
	if o.trial != nil {
		o.trial.isolate(&document)
	}
	return finishStandaloneComposeProject(bundle, document, map[string]string{}, configFiles)
}

// marshalOwnCompose encodes an own application's Compose file with every
// argument of a start command double-quoted. An argument is free text of the
// document, often a whole script; the block form the encoder picks for one that
// starts with a line break has an indentation no parser reads back.
func marshalOwnCompose(document standaloneComposeDocument) ([]byte, error) {
	arguments := map[string]string{}
	hold := func(values []string) []string {
		held := make([]string, len(values))
		for index, value := range values {
			held[index] = fmt.Sprintf("argument-%d", len(arguments))
			arguments[held[index]] = value
		}
		return held
	}
	services := make(map[string]standaloneComposeService, len(document.Services))
	for name, service := range document.Services {
		service.Command, service.Entrypoint = hold(service.Command), hold(service.Entrypoint)
		services[name] = service
	}
	document.Services = services
	var root yaml.Node
	if err := root.Encode(document); err != nil {
		return nil, err
	}
	child := func(node *yaml.Node, key string) *yaml.Node {
		for index := 0; index+1 < len(node.Content); index += 2 {
			if node.Content[index].Value == key {
				return node.Content[index+1]
			}
		}
		return &yaml.Node{}
	}
	encoded := child(&root, "services")
	for index := 1; index < len(encoded.Content); index += 2 {
		for _, field := range []string{"command", "entrypoint"} {
			for _, argument := range child(encoded.Content[index], field).Content {
				argument.Value, argument.Style = arguments[argument.Value], yaml.DoubleQuotedStyle
			}
		}
	}
	return yaml.Marshal(&root)
}

// ownApplicationSecret resolves one single-line secret from node custody.
func (o *osStandaloneComposeWorkloadOperations) ownApplicationSecret(slot, secretRef string) (string, error) {
	material, err := o.workloadSecretMaterial(secretRef)
	if err != nil {
		return "", fmt.Errorf("resolve owner-only material for secret slot %q: %w", slot, err)
	}
	defer clear(material)
	if strings.ContainsAny(string(material), "\x00\r\n") {
		return "", errors.New("own application secrets must be single-line environment values")
	}
	return string(material), nil
}

// ownConfigFileName is the project file of one configuration file. Two
// services may read different files at the same path.
func ownConfigFileName(service, containerPath string) string {
	sum := sha256.Sum256([]byte(containerPath))
	return "files/" + service + "-" + hex.EncodeToString(sum[:8])
}

// renderOwnConfigFiles adds the reviewed configuration files of one service as
// read-only mounts. A secret a file refers to comes from node custody here and
// nowhere else; the digest label recreates the container when a file changes.
func (o *osStandaloneComposeWorkloadOperations) renderOwnConfigFiles(
	bundle architecturev2renderer.ApplicationDeliveryBundleDescriptor,
	component architecturev2renderer.ApplicationDeliveryComponentDescriptor,
	service *standaloneComposeService,
	files map[string][]byte,
) error {
	if len(component.OwnConfigFiles) == 0 {
		return nil
	}
	digest := sha256.New()
	for _, file := range component.OwnConfigFiles {
		content, err := file.Render(func(variable string) (string, error) {
			slot, declared := component.SecretEnvironment[variable]
			secretRef, exists := bundle.SecretRefs[slot]
			if !declared || !exists {
				return "", errors.New("configuration file refers to an absent secret slot")
			}
			return o.ownApplicationSecret(slot, secretRef)
		})
		if err != nil {
			return err
		}
		name := ownConfigFileName(component.ID, file.Path)
		if _, duplicate := files[name]; duplicate {
			return errors.New("own application configuration files collide")
		}
		files[name] = []byte(content)
		service.Volumes = append(service.Volumes, "./"+name+":"+file.Path+":ro")
		// The label is readable by everyone who may inspect the container, so it
		// covers the reviewed text with its references, never a secret's value.
		fmt.Fprintf(digest, "%s\x00%d\x00%s", file.Path, len(file.Content), file.Content)
	}
	addServiceConfigDigest(service, "sha256:"+hex.EncodeToString(digest.Sum(nil)))
	return nil
}

// ownRouteLabels are the router labels of every web address one container
// serves. Each address has its own router and service, named by its hostname.
func (o *osStandaloneComposeWorkloadOperations) ownRouteLabels(bundle architecturev2renderer.ApplicationDeliveryBundleDescriptor, component string) map[string]string {
	labels := map[string]string{}
	routes := 0
	for _, own := range bundle.OwnRoutes() {
		if own.Component != component {
			continue
		}
		routes++
		for key, value := range standaloneComposeRouteLabels(own.Route, o.originServes(own.Route)) {
			if _, present := labels[key]; present && strings.HasPrefix(key, "io.stackkit.route.") {
				// These describe one route; the first address keeps them.
				continue
			}
			labels[key] = value
		}
	}
	if routes == 0 {
		return nil
	}
	if routes > 1 {
		// With several router services on one container Traefik no longer picks
		// one by itself, so every router names its own.
		for _, own := range bundle.OwnRoutes() {
			if own.Component == component {
				labels["traefik.http.routers.stackkit-"+own.Route.ServiceRef+".service"] = "stackkit-" + own.Route.ServiceRef
			}
		}
	}
	labels["traefik.docker.network"] = ownApplicationNetworkName(bundle.WorkloadRef, bundle.NodeRef)
	return labels
}

// validateOwnRouteReadback requires the router labels of every web address on
// the container that serves it.
func (o *osStandaloneComposeWorkloadOperations) validateOwnRouteReadback(bundle architecturev2renderer.ApplicationDeliveryBundleDescriptor, statuses map[string]standaloneComposePS) error {
	network := ownApplicationNetworkName(bundle.WorkloadRef, bundle.NodeRef)
	for _, component := range bundle.Components {
		status := statuses[component.ID]
		observed := standaloneComposeCSVMap(status.Labels)
		expected := o.ownRouteLabels(bundle, component.ID)
		for key, value := range expected {
			if observed[key] != value {
				return fmt.Errorf("own application route readback differs at label %q", key)
			}
		}
		for key := range observed {
			if _, known := expected[key]; !known && strings.HasPrefix(key, "traefik.") {
				return errors.New("own application container gained a route label")
			}
		}
		if _, attached := standaloneComposeCSVSet(status.Networks)[network]; !attached {
			return errors.New("own application container left its private network")
		}
	}
	return nil
}

// RenderOwnApplication uses the catalog Compose renderer without reading
// custody, creating files, resolving a tag or contacting Docker.
func RenderOwnApplication(b ownapplication.Bundle) ([]byte, error) {
	if err := ownApplicationLocalBuildAdmitted(b); err != nil {
		return nil, err
	}
	raw, err := json.Marshal(b)
	if err != nil {
		return nil, err
	}
	descriptor, err := architecturev2renderer.OwnApplicationDescriptor(raw)
	if err != nil {
		return nil, err
	}
	o := osStandaloneComposeWorkloadOperations{preview: true}
	compose, _, _, err := o.render(descriptor)
	return compose, err
}

// renderEarlierOwnApplication renders the files earlier releases wrote, the
// newest first. Both kept fewer capabilities. The older one also named the
// process limit only beside the resource limits; current Docker Compose refuses
// that file, even to read a status.
func (o *osStandaloneComposeWorkloadOperations) renderEarlierOwnApplication(bundle architecturev2renderer.ApplicationDeliveryBundleDescriptor) ([][]byte, error) {
	capabilities := []string{"CHOWN", "SETUID", "SETGID", "NET_BIND_SERVICE"}
	newer, _, _, err := o.renderOwnApplicationWith(bundle, capabilities)
	if err != nil {
		return nil, err
	}
	bundle.Components = slices.Clone(bundle.Components)
	for index := range bundle.Components {
		resources := *bundle.Components[index].Resources
		resources.PidsLimit = 0
		bundle.Components[index].Resources = &resources
	}
	older, _, _, err := o.renderOwnApplicationWith(bundle, capabilities)
	return [][]byte{newer, older}, err
}

// OwnApplicationRuntime supplies a bounded catalog-shaped input to the
// existing native Compose operations. It owns no alternative executor.
type OwnApplicationRuntime struct {
	ops *osStandaloneComposeWorkloadOperations
	// imports holds the archive of an image while it is imported; empty uses
	// the workspace.
	imports string
}

func NewOwnApplicationRuntime(workspace string) (*OwnApplicationRuntime, error) {
	ops, err := NewOSStandaloneComposeWorkloadOperations(workspace)
	if err != nil {
		return nil, err
	}
	return &OwnApplicationRuntime{ops: ops.(*osStandaloneComposeWorkloadOperations)}, nil
}

// OwnApplicationAbsent reports that this server runs nothing of an own
// application: no container of its Compose project exists, neither running nor
// stopped. Its volumes may still be there.
func OwnApplicationAbsent(ctx context.Context, workspace, project string) (bool, error) {
	runtime, err := NewOwnApplicationRuntime(workspace)
	if err != nil {
		return false, err
	}
	raw, err := runtime.ops.runner.Run(ctx, []string{"ps", "--all", "--filter", "label=com.docker.compose.project=" + project, "--format", "{{.ID}}", "--no-trunc"}, workspace)
	if err != nil {
		return false, errors.New("the containers of the own application could not be read")
	}
	return strings.TrimSpace(string(raw)) == "", nil
}

// MissingVolumes names those of the given data volumes this server does not
// have.
func (r *OwnApplicationRuntime) MissingVolumes(ctx context.Context, names []string) ([]string, error) {
	remover := standaloneComposeRemover{ops: r.ops}
	var missing []string
	for _, name := range names {
		present, err := remover.volumeNamePresent(ctx, name)
		if err != nil {
			return nil, err
		}
		if !present {
			missing = append(missing, name)
		}
	}
	return missing, nil
}

// ownLocalImageIDFormat observes the immutable local image ID of a local build.
const ownLocalImageIDFormat = "{{json .Id}}"

func validOwnApplicationImageQuery(args []string) bool {
	return len(args) == 5 && args[0] == "image" && args[1] == "inspect" && args[2] == "--format" && (args[3] == "{{json .Config}}" || args[3] == ownLocalImageIDFormat) && ownLocalImageID(args[4])
}
func ownLocalImageID(s string) bool {
	return len(s) == 71 && strings.HasPrefix(s, "sha256:") && strings.Trim(s[7:], "0123456789abcdef") == ""
}
func OwnApplicationDeployment(b ownapplication.Bundle) (SelectedPaaSWorkloadDeployment, error) {
	if !b.ImagesResolved() {
		if b.Application.IsProject() {
			return SelectedPaaSWorkloadDeployment{}, errors.New("execution requires an observed pinned image for every service")
		}
		return SelectedPaaSWorkloadDeployment{}, errors.New("execution requires an observed pinned image")
	}
	raw, err := json.Marshal(b)
	if err != nil {
		return SelectedPaaSWorkloadDeployment{}, err
	}
	d, err := architecturev2renderer.OwnApplicationDescriptor(raw)
	if err != nil {
		return SelectedPaaSWorkloadDeployment{}, err
	}
	sum := sha256.Sum256(raw)
	return SelectedPaaSWorkloadDeployment{WorkloadRef: d.WorkloadRef, ModuleRef: d.ModuleRef, UnitRef: d.WorkloadRef, Release: d.Release, SiteRef: d.SiteRef, NodeRef: d.NodeRef, InstanceRef: d.InstanceRef, ArtifactRef: "own-applications/" + d.WorkloadRef + "/bundle.json", ArtifactDigest: "sha256:" + hex.EncodeToString(sum[:]), Bundle: raw, Route: d.Route, RuntimeAdapter: runtimeexecutor.RuntimeAdapterBinding{ID: standaloneComposeAdapterRef, ModuleRef: standaloneComposeModuleRef}}, nil
}

// ownApplicationImagesAdmitted requires the securely imported local identity of
// every container of the own application.
func ownApplicationImagesAdmitted(b ownapplication.Bundle) error {
	if b.Application.IsProject() {
		for _, s := range b.Application.Services {
			if !ownLocalImageID(b.ImageIDs[s.Name]) {
				return errors.New("execution requires securely imported local image identity for every service")
			}
		}
		return nil
	}
	if !ownLocalImageID(b.ImageID) {
		return errors.New("execution requires securely imported local image identity")
	}
	return nil
}

// ownApplicationServiceNames lists the Compose services of the own
// application: the single container of v1 and v2, every service of a project.
func ownApplicationServiceNames(bundle architecturev2renderer.ApplicationDeliveryBundleDescriptor) []string {
	names := make([]string, 0, len(bundle.Components))
	for _, component := range bundle.Components {
		names = append(names, component.ID)
	}
	if len(names) == 0 {
		return []string{"app"}
	}
	return names
}
func (r *OwnApplicationRuntime) Apply(ctx context.Context, b ownapplication.Bundle) error {
	if err := ownApplicationImagesAdmitted(b); err != nil {
		return err
	}
	if err := ownApplicationLocalBuildAdmitted(b); err != nil {
		return err
	}
	d, err := OwnApplicationDeployment(b)
	if err != nil {
		return err
	}
	if err = r.admitImageConfiguration(ctx, b); err != nil {
		return err
	}
	project, err := r.ops.prepareWithIdentityMutation(ctx, d, false)
	if err != nil {
		return err
	}

	owned, _ := standaloneComposeVolumeDeclarations(project.bundle)
	if _, err = (standaloneComposeRemover{ops: r.ops}).declaredVolumesPresent(ctx, project, owned); err != nil {
		return err
	}
	return r.ops.applyOwnApplication(ctx, d)
}
func (r *OwnApplicationRuntime) Read(ctx context.Context, b ownapplication.Bundle, logs bool) (json.RawMessage, error) {
	d, err := OwnApplicationDeployment(b)
	if err != nil {
		return nil, err
	}
	p, err := r.ops.prepareWithIdentityMutation(ctx, d, false)
	if err != nil {
		return nil, err
	}
	if err = r.ops.verifyPersisted(p); err != nil {
		return nil, err
	}
	args := standaloneComposeArgs(p, "ps")
	services := ownApplicationServiceNames(p.bundle)
	if logs {
		args = append(standaloneComposeArgs(p, "ps")[:7], append([]string{"logs", "--no-color", "--timestamps", "--tail", "100"}, services...)...)
	}
	raw, err := r.ops.runner.Run(ctx, args, p.directory)
	if err != nil {
		return nil, errors.New("own application runtime observation failed")
	}
	if logs {
		text := string(raw)
		for _, ref := range b.Application.SecretRefList() {
			material, e := localevidence.ResolveLocalSecretMaterial(r.ops.workspaceRoot, ref)
			if e != nil {
				return nil, e
			}
			if len(material) > 0 {
				text = strings.ReplaceAll(text, string(material), "[REDACTED]")
			}
			clear(material)
		}
		return json.Marshal(map[string]any{"text": logging.RedactText(text), "limit": 100 * len(services)})
	}
	statuses, err := parseStandaloneComposeStatuses(raw)
	if err != nil {
		return nil, err
	}
	if _, err = standaloneComposeContainerIdentities(p.bundle.Components, statuses, true); err != nil {
		return nil, err
	}
	if err = r.ops.validateOwnRouteReadback(p.bundle, statuses); err != nil {
		return nil, err
	}
	return json.Marshal(statuses)
}
func (r *OwnApplicationRuntime) Control(ctx context.Context, b ownapplication.Bundle, action string, deleteData bool, generation string) error {
	d, err := OwnApplicationDeployment(b)
	if err != nil {
		return err
	}
	r.ops.preview = true // Prepare the exact scrubbed recipe without resolving secrets.
	defer func() { r.ops.preview = false }()
	p, err := r.ops.prepareWithIdentityMutation(ctx, d, false)
	if err != nil {
		return err
	}

	// Accept either the exact custody-backed recipe or the exact scrubbed recipe
	// left by an interrupted remove; never invoke Compose with edited disk bytes.
	if err = r.ops.verifyPersisted(p); err != nil {
		r.ops.preview = false
		live, prepareErr := r.ops.prepareWithIdentityMutation(ctx, d, false)
		r.ops.preview = true
		if prepareErr != nil {
			return prepareErr
		}
		if err = r.ops.verifyPersisted(live); err != nil {
			return err
		}
	}

	remover := standaloneComposeRemover{ops: r.ops}
	statuses, err := remover.readComposeStatuses(ctx, p)
	if err != nil {
		return err
	}
	present, err := remover.inspectPresentContainers(ctx, p, statuses)
	if err != nil {
		return err
	}
	var volumes map[string]dockerVolumeInspect
	if action == "remove" && b.Application.HasVolume() {
		owned, hostPaths := standaloneComposeVolumeDeclarations(p.bundle)
		if len(hostPaths) != 0 {
			return errors.New("own application may not own host paths")
		}
		disposition := workloadremoval.DataDispositionRetain
		if deleteData {
			disposition = workloadremoval.DataDispositionDelete
		}
		// Reuse the remover's durable signed pre-removal custody. This survives
		// container removal and retries; each create generation has its own key.
		request := workloadremoval.Request{WorkloadRef: b.Application.WorkloadRef(), AppliedRequestDigest: generation, DataDisposition: disposition, Applied: runtimeexecutor.ExecutionRequest{RuntimeTargets: []runtimeexecutor.RuntimeTarget{{InstanceRef: d.InstanceRef}}}}
		volumes, err = remover.admitOwnedVolumes(ctx, request, p, owned, present)
		if errors.Is(err, errVolumeCustodyAbsent) {
			// No container ever held them on this server: they came with a
			// restored home, under the exact names and labels of the project.
			volumes, err = remover.declaredVolumesPresent(ctx, p, owned)
		}
		if err != nil {
			return err
		}
	}

	if b.Application.Firewalled() {
		if b.Application.IsProject() {
			// The end of the watcher kills what still runs. A project often holds
			// a database, so its services first get their regular stop; one that
			// fails here meets that kill.
			if err = ownappfirewall.HoldProject(ownApplicationNetworkName(p.bundle.WorkloadRef, p.bundle.NodeRef)); err != nil {
				return err
			}
			_, _ = r.ops.runner.Run(ctx, standaloneComposeRemovalArgs(p, append([]string{"stop", "--timeout", "30"}, ownApplicationServiceNames(p.bundle)...)...), p.directory)
		}
		if err = ownappfirewall.StopWatcher(ctx, ownApplicationNetworkName(p.bundle.WorkloadRef, p.bundle.NodeRef), action == "remove"); err != nil {
			return err
		}
	}
	// Close router peering before teardown; a failed operation remains pending
	// in signed custody and is safely repeatable on a new reviewed request.
	if err = r.ops.detachOwnRouters(ctx, ownApplicationNetworkName(p.bundle.WorkloadRef, p.bundle.NodeRef), false); err != nil {
		return err
	}
	switch action {
	case "stop":
		if _, err = r.ops.runner.Run(ctx, standaloneComposeRemovalArgs(p, append([]string{"stop", "--timeout", "30"}, ownApplicationServiceNames(p.bundle)...)...), p.directory); err != nil {
			return err
		}
		statuses, err = remover.readComposeStatuses(ctx, p)
		if err != nil {
			return err
		}
		if _, err = remover.inspectPresentContainers(ctx, p, statuses); err != nil {
			return err
		}
		for _, status := range statuses {
			if status.State != "exited" && status.State != "dead" && status.State != "created" {
				return errors.New("own application stop has no stopped observation")
			}
		}
	case "remove":
		// The existing remover targets admitted container IDs and checks each
		// workspace/project/image binding. It never performs orphan cleanup.
		if err = remover.stopAndRemoveContainers(ctx, present); err != nil {
			return err
		}
		if err = remover.verifyAdmittedContainersAbsent(ctx, p, present); err != nil {
			return err
		}
		if deleteData {
			if err = remover.deleteOwnedVolumes(ctx, p, volumes); err != nil {
				return err
			}
		}
		if err = r.ops.detachOwnRouters(ctx, ownApplicationNetworkName(p.bundle.WorkloadRef, p.bundle.NodeRef), true); err != nil {
			return err
		}
		if b.Application.Firewalled() {
			if err = ownappfirewall.Remove(ctx, ownApplicationNetworkName(p.bundle.WorkloadRef, p.bundle.NodeRef)); err != nil {
				return err
			}
		} else if err = ownappfirewall.ReleaseInternal(ctx, ownApplicationNetworkName(p.bundle.WorkloadRef, p.bundle.NodeRef)); err != nil {
			return err
		}
		// Erase material from the owner-only runtime recipe as well as custody.
		return r.ops.persist(p)
	default:
		return fmt.Errorf("unknown own application action %s", action)
	}
	return nil
}

// ownApplicationRouteLabels are the router labels of one web address beyond
// those of a catalog application: the Access Gate in front of it, and the
// Gate's own paths on its host. A Home core has two listeners. The only one of
// a Cloud Kit core is public and has the remote Gate, which the catalog labels
// already name.
func ownApplicationRouteLabels(route architecturev2renderer.ApplicationDeliveryRouteDescriptor, originServed bool) map[string]string {
	home := standaloneComposeHomeCore(route.CoreModuleRef)
	gate := "stackkit-access-gate-remote@docker"
	if home {
		gate = "stackkit-access-gate-lan@docker"
	}
	labels := map[string]string{"traefik.http.routers.stackkit-" + route.ServiceRef + ".middlewares": gate}
	if route.IngressAuth != "forward-auth" {
		return labels
	}
	id := "stackkit-" + route.ServiceRef + "-gate"
	rule := "Host(`" + route.Host + "`) && PathPrefix(`/.well-known/stackkit/`)"
	labels["traefik.http.routers."+id+".rule"] = rule
	labels["traefik.http.routers."+id+".priority"] = "2000"
	labels["traefik.http.routers."+id+".entrypoints"] = "websecure"
	labels["traefik.http.routers."+id+".tls"] = "true"
	if !originServed {
		labels["traefik.http.routers."+id+".tls.certresolver"] = "stackkits"
	}
	labels["traefik.http.routers."+id+".middlewares"] = gate
	labels["traefik.http.routers."+id+".service"] = "stackkit-gate@docker"
	if home && (route.Exposure == "public" || route.Exposure == "remote-private") {
		labels["traefik.http.routers."+id+"-remote.rule"] = rule
		labels["traefik.http.routers."+id+"-remote.priority"] = "2000"
		labels["traefik.http.routers."+id+"-remote.entrypoints"] = "remote"
		labels["traefik.http.routers."+id+"-remote.service"] = "stackkit-gate@docker"
	}
	return labels
}

func (r *OwnApplicationRuntime) admitImageConfiguration(ctx context.Context, b ownapplication.Bundle) error {
	if b.Application.IsProject() {
		for _, s := range b.Application.Services {
			metadata, err := r.ops.runner.Run(ctx, []string{"image", "inspect", "--format", "{{json .Config}}", b.ImageIDs[s.Name]}, r.ops.workspaceRoot)
			if err != nil {
				return errors.New("own application image configuration observation failed")
			}
			if err = s.AdmitImageConfiguration(metadata); err != nil {
				return err
			}
		}
		return nil
	}
	metadata, err := r.ops.runner.Run(ctx, []string{"image", "inspect", "--format", "{{json .Config}}", b.ImageID}, r.ops.workspaceRoot)
	if err != nil {
		return errors.New("own application image configuration observation failed")
	}
	return b.Application.AdmitImageConfiguration(metadata)
}

// ImageVersionLabel reads the org.opencontainers.image.version label of the
// one admitted local image b names. A digest-pinned adopted image has no tag,
// so a tag update compares against this label; an image without it returns "".
func (r *OwnApplicationRuntime) ImageVersionLabel(ctx context.Context, b ownapplication.Bundle) (string, error) {
	if !ownLocalImageID(b.ImageID) {
		return "", errors.New("image version label requires the admitted local image")
	}
	metadata, err := r.ops.runner.Run(ctx, []string{"image", "inspect", "--format", "{{json .Config}}", b.ImageID}, r.ops.workspaceRoot)
	if err != nil {
		return "", errors.New("own application image configuration observation failed")
	}
	var config struct {
		Labels map[string]string `json:"Labels"`
	}
	if err = json.Unmarshal(metadata, &config); err != nil {
		return "", errors.New("own application image configuration is malformed")
	}
	return strings.TrimSpace(config.Labels["org.opencontainers.image.version"]), nil
}

func (r *OwnApplicationRuntime) FirewallReceipt() *ownappfirewall.Receipt {
	return r.ops.ownFirewallReceipt
}

func (o *osStandaloneComposeWorkloadOperations) removeFailedOwnStart(ctx context.Context, p standaloneComposeProject) error {
	ctx, cancel := context.WithTimeout(ctx, standaloneComposeApplyBudget)
	defer cancel()
	if err := ownappfirewall.StopWatcher(ctx, ownApplicationNetworkName(p.bundle.WorkloadRef, p.bundle.NodeRef), false); err != nil {
		return err
	}
	remover := standaloneComposeRemover{ops: o}
	statuses, err := remover.readComposeStatuses(ctx, p)
	if err != nil {
		return err
	}
	present, err := remover.inspectPresentContainers(ctx, p, statuses)
	if err != nil {
		return err
	}
	if err = remover.stopAndRemoveContainers(ctx, present); err != nil {
		return err
	}
	return remover.verifyAdmittedContainersAbsent(ctx, p, present)
}

// ReconcilePendingTeardown is used only for a newly reviewed reconciliation of
// signed pending custody, and for an application this server has no container
// of. It reconstructs its exact scrubbed recipe after an interrupted prepare or
// a restored home, before the remover observes and verifies container IDs.
// Normal stop/remove never repairs a mismatched on-disk recipe this way.
func (r *OwnApplicationRuntime) ReconcilePendingTeardown(ctx context.Context, b ownapplication.Bundle) error {
	d, err := OwnApplicationDeployment(b)
	if err != nil {
		return err
	}
	r.ops.preview = true
	defer func() { r.ops.preview = false }()
	p, err := r.ops.prepareWithIdentityMutation(ctx, d, false)
	if err != nil {
		return err
	}
	return r.ops.persist(p)
}

// ExpectFirewallRuleset binds native apply to the concrete host facts shown in
// review, including connected prefixes, gateways, next hops and uplink source.
func (r *OwnApplicationRuntime) ExpectFirewallRuleset(digest string) {
	r.ops.ownFirewallRuleset = digest
}
func (o *osStandaloneComposeWorkloadOperations) startWorkload(ctx context.Context, p standaloneComposeProject) error {
	if p.firewall == nil {
		_, err := o.runner.Run(ctx, standaloneComposeArgs(p, "up"), p.directory)
		return err
	}
	raw, err := o.runner.Run(ctx, standaloneComposeArgs(p, "ps"), p.directory)
	if err != nil {
		return err
	}
	statuses, err := parseStandaloneComposeStatuses(raw)
	if err != nil {
		return err
	}
	if p.bundle.OwnApplicationProject {
		containers := []ownappfirewall.Container{}
		for _, component := range ownStartOrder(p.bundle.Components) {
			status, ok := statuses[component]
			if !ok {
				return errors.New("own firewall: exact stopped project container unavailable")
			}
			containers = append(containers, ownappfirewall.Container{Service: component, ID: status.ID})
		}
		return p.firewall.StartProjectWatcher(ctx, containers)
	}
	status, ok := statuses[p.bundle.EntryComponent]
	if !ok {
		return errors.New("own firewall: exact stopped app container unavailable")
	}
	return p.firewall.StartWatcher(ctx, status.ID)
}

// ownStartOrder lists the services of a project so that each one follows the
// services it depends on; the contract admitted the graph without a cycle.
func ownStartOrder(components []architecturev2renderer.ApplicationDeliveryComponentDescriptor) []string {
	order, placed := []string{}, map[string]bool{}
	var place func(id string)
	place = func(id string) {
		if placed[id] {
			return
		}
		placed[id] = true
		for _, component := range components {
			if component.ID != id {
				continue
			}
			for _, dependency := range component.DependsOn {
				place(dependency)
			}
			order = append(order, id)
		}
	}
	for _, component := range components {
		place(component.ID)
	}
	return order
}

// ownRestartingStatuses reports a failed service of a firewalled project the
// way Docker reports one it restarts itself: the watcher starts it again.
func ownRestartingStatuses(statuses map[string]standaloneComposePS) map[string]standaloneComposePS {
	observed := make(map[string]standaloneComposePS, len(statuses))
	for service, status := range statuses {
		if status.State == "exited" && ownappfirewall.RestartsExit(status.ExitCode) {
			status.State = "restarting"
		}
		observed[service] = status
	}
	return observed
}
