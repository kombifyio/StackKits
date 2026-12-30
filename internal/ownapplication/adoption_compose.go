package ownapplication

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"sort"
	"strconv"
	"strings"

	contract "github.com/kombifyio/stackkits/contracts/ownapplication"
	"github.com/kombifyio/stackkits/internal/runtimeexecutor/nativehost"
)

const maxComposeProjectServices = 8

// dockerEngine names the source of an unusable inspection answer.
const dockerEngine = "Docker"

type observedComposeMember struct {
	service   string
	container observedContainer
	image     observedImage
	tcp       map[int]bool
	published map[int]bool
	bindings  []portBinding
	secrets   map[string]string
	emptyEnv  map[string]bool
	dataRef   string
	data      []AdoptionOriginalData
}

// composeProject carries the observation of one Compose project towards its
// adoption plan p. The slices members, services and serviceNames share one
// index: the services in Compose service order.
type composeProject struct {
	p       *adoptionPlan
	req     AdoptionRequest
	docker  nativehost.OwnAdoptionDocker
	project string
	// projectManaged marks a project StackKits itself installed.
	projectManaged bool
	members        []observedComposeMember
	peerSet        map[string]bool
	sortedNetworks []string
	services       []contract.Service
	serviceNames   []string
	seenServices   map[string]bool
	sourceImages   map[string]string
	allEmptyEnv    map[string]bool
	// version is homelab.own-application/v3, or v5 when a service keeps
	// several data mounts, which v3 cannot carry.
	version string
	// dataUsers names the service that already keeps a data source.
	dataUsers map[string]string
}

// observeComposeProject inspects every container of a multi-service Docker
// Compose project (2..8 services) and builds a homelab.own-application/v3
// adoption plan (v5 when a service keeps several data mounts) when --adopt-compose-project is requested.
func observeComposeProject(ctx context.Context, docker nativehost.OwnAdoptionDocker, req AdoptionRequest, project string, target observedContainer, targetImage observedImage, peerIDs []string) (*adoptionPlan, error) {
	p := &adoptionPlan{
		composeProject: project,
		serviceSources: map[string]nativehost.OwnAdoptionMount{},
		secrets:        map[string]string{},
		running:        target.State.Running,
		restart:        restartPolicy(target),
	}
	p.result = AdoptionResult{
		APIVersion:     AdoptionResultVersion,
		Phase:          req.Phase,
		ContainerID:    target.ID,
		ContainerName:  strings.TrimPrefix(target.Name, "/"),
		Rows:           []AdoptionRow{},
		HiddenKeys:     []string{},
		SecretKeys:     []string{},
		PublishedPorts: []contract.PublishedPort{},
	}

	name := deriveAdoptedName(req.Name, project)
	if !contract.ValidName(name) || strings.HasPrefix(name, "kombify") || strings.HasPrefix(name, "stackkit") {
		p.refuse("refused_name", "name", name, "choose --name: 1..40 lowercase DNS characters starting with a letter, not kombify* or stackkit*", "name", name)
	}
	p.result.Name = name

	signIn := true
	app := contract.Application{
		APIVersion: contract.APIVersionV3,
		Name:       name,
		SignIn:     &signIn,
	}

	if len(peerIDs) > maxComposeProjectServices {
		p.refuse("refused_compose_too_many_services", "compose", fmt.Sprintf("%d services", len(peerIDs)), fmt.Sprintf("an own-application/v3 project supports at most %d services", maxComposeProjectServices), "project", project, "count", strconv.Itoa(len(peerIDs)), "limit", strconv.Itoa(maxComposeProjectServices))
		p.result.Application = &app
		return p, nil
	}

	o := &composeProject{
		p:              p,
		req:            req,
		docker:         docker,
		project:        project,
		projectManaged: strings.HasPrefix(project, "stackkit-"),
		peerSet:        make(map[string]bool, len(peerIDs)),
		members:        make([]observedComposeMember, 0, len(peerIDs)),
		services:       make([]contract.Service, 0, len(peerIDs)),
		serviceNames:   make([]string, 0, len(peerIDs)),
		seenServices:   map[string]bool{},
		sourceImages:   map[string]string{},
		allEmptyEnv:    map[string]bool{},
		version:        contract.APIVersionV3,
		dataUsers:      map[string]string{},
	}
	if err := o.inspectMembers(ctx, target, targetImage, peerIDs); err != nil {
		return nil, err
	}
	if slices.ContainsFunc(o.members, func(m observedComposeMember) bool { return len(dataMounts(m.container)) > 1 }) {
		o.version = contract.APIVersionV5
	}
	if err := o.checkNetworks(ctx); err != nil {
		return nil, err
	}
	if o.projectManaged {
		p.refuse("refused_already_managed", "source", project, "StackKits already manages this Compose project", "container", project)
	}
	for idx := range o.members {
		o.observeService(&o.members[idx])
	}
	o.classifySecrets()
	routedIdx := o.selectRoutedService()
	if routedIdx != -1 {
		o.routeHTTP(routedIdx)
	}
	o.describeProject(target)
	o.keepSourceImages(routedIdx)
	applyAdoptionIntegrationOptions(p, &app, req)
	app.Services = o.services
	if o.version == contract.APIVersionV5 {
		o.routeV5(&app, routedIdx)
	}
	p.result.Application = &app
	return p, nil
}

// routeV5 states the routed service as the one web address of a v5 document,
// behind the Homelab sign-in; plan fills in the hostname of the node.
func (o *composeProject) routeV5(app *contract.Application, routedIdx int) {
	app.APIVersion, app.SignIn = contract.APIVersionV5, nil
	if routedIdx == -1 {
		return
	}
	routed, signIn := &app.Services[routedIdx], true
	app.Routes = []contract.Route{{Service: routed.Name, Port: routed.HTTPPort, SignIn: &signIn}}
	routed.HTTPPort = 0
}

func (o *composeProject) inspectMembers(ctx context.Context, target observedContainer, targetImage observedImage, peerIDs []string) error {
	for _, id := range peerIDs {
		c, img := target, targetImage
		if id != target.ID {
			var err error
			if c, img, err = inspectComposeSibling(ctx, o.docker, id); err != nil {
				return err
			}
		}
		o.peerSet[c.ID] = true
		o.members = append(o.members, observedComposeMember{
			service:   c.Config.Labels["com.docker.compose.service"],
			container: c,
			image:     img,
			tcp:       map[int]bool{},
			published: map[int]bool{},
			secrets:   map[string]string{},
			emptyEnv:  map[string]bool{},
		})
	}

	sort.Slice(o.members, func(i, j int) bool {
		if o.members[i].service != o.members[j].service {
			return o.members[i].service < o.members[j].service
		}
		return o.members[i].container.ID < o.members[j].container.ID
	})
	return nil
}

func inspectComposeSibling(ctx context.Context, docker nativehost.OwnAdoptionDocker, id string) (observedContainer, observedImage, error) {
	raw, err := docker.InspectContainer(ctx, id)
	if err != nil {
		return observedContainer{}, observedImage{}, fmt.Errorf("inspect compose sibling %s: %w", id, err)
	}
	var containers []observedContainer
	if err := json.Unmarshal(raw, &containers); err != nil {
		return observedContainer{}, observedImage{}, fmt.Errorf("%s container inspection is not a Docker Engine answer: %w", dockerEngine, err)
	}
	if len(containers) != 1 || !imageIdentityHexPattern.MatchString(containers[0].ID) {
		return observedContainer{}, observedImage{}, fmt.Errorf("%s inspection did not return exactly one container for %s", dockerEngine, id)
	}
	c := containers[0]
	rawImage, err := docker.InspectImage(ctx, c.Image)
	if err != nil {
		return observedContainer{}, observedImage{}, fmt.Errorf("inspect image of compose sibling %s: %w", id, err)
	}
	var images []observedImage
	if json.Unmarshal(rawImage, &images) != nil || len(images) != 1 || images[0].ID != c.Image {
		return observedContainer{}, observedImage{}, fmt.Errorf("%s image inspection did not match compose sibling %s", dockerEngine, id)
	}
	return c, images[0], nil
}

// checkNetworks checks the user-defined networks across the project: sibling
// containers in the same Compose project are expected peers; only external
// containers refuse.
func (o *composeProject) checkNetworks(ctx context.Context) error {
	o.sortedNetworks = composeNetworks(o.members)
	for _, netName := range o.sortedNetworks {
		peers, err := o.docker.NetworkPeers(ctx, netName)
		if err != nil {
			return fmt.Errorf("inspect network %s: %w", netName, err)
		}
		others := 0
		for _, peer := range peers {
			if !o.peerSet[peer] {
				others++
			}
		}
		if others != 0 {
			o.p.refuse("refused_shared_user_network", "network "+netName, fmt.Sprintf("%d other containers", others), "containers outside this Compose project share the network; rebuilding the project on its own private network would break them", "network", netName, "containers", strconv.Itoa(others))
		}
	}
	return nil
}

// composeNetworks names the user-defined networks of the project in order.
func composeNetworks(members []observedComposeMember) []string {
	projectNetworks := map[string]bool{}
	for _, m := range members {
		for netName := range m.container.NetworkSettings.Networks {
			if netName == "bridge" || netName == "host" || netName == "none" {
				continue
			}
			projectNetworks[netName] = true
		}
	}
	sortedNetworks := make([]string, 0, len(projectNetworks))
	for netName := range projectNetworks {
		sortedNetworks = append(sortedNetworks, netName)
	}
	sort.Strings(sortedNetworks)
	return sortedNetworks
}

func (o *composeProject) classifySecrets() {
	sort.Strings(o.p.result.HiddenKeys)
	for _, key := range o.req.SecretEnv {
		if !o.classifySecretEnv(key) {
			o.p.refuse("refused_unknown_secret_env", "secret "+key, "", "--secret-env names a variable no service in the project sets", "name", key)
		}
	}
	sort.Strings(o.p.result.SecretKeys)
	if len(o.p.result.SecretKeys) != 0 {
		o.p.row("secrets_classified", "secrets", RowKept, strings.Join(o.p.result.SecretKeys, ","), "classified secret", "named like a credential or marked with --secret-env; never shown, logged or returned, and rotated with app own --action update --secrets-file", "names", strings.Join(o.p.result.SecretKeys, ","))
	}
}

// classifySecretEnv marks the values --secret-env names as credentials and
// reports whether the project sets such a variable.
func (o *composeProject) classifySecretEnv(key string) bool {
	if _, hidden := o.p.secrets[key]; hidden {
		o.markSecretKey(key)
		return true
	}
	if o.allEmptyEnv[key] {
		return true
	}
	if strings.Contains(key, ".") {
		return false
	}
	matched := false
	for _, m := range o.members {
		slot := contract.SecretSlotKey(m.service, key)
		if _, hidden := o.p.secrets[slot]; hidden {
			matched = true
			o.markSecretKey(slot)
		} else if m.emptyEnv[key] {
			matched = true
		}
	}
	return matched
}

func (o *composeProject) markSecretKey(key string) {
	if !slices.Contains(o.p.result.SecretKeys, key) {
		o.p.result.SecretKeys = append(o.p.result.SecretKeys, key)
	}
}

// selectRoutedService selects the single routed HTTP service for
// homelab.own-application/v3, or -1 after a refusal.
func (o *composeProject) selectRoutedService() int {
	if o.req.HTTPService == "" {
		return o.routedServiceByPorts()
	}
	for i, m := range o.members {
		if m.service == o.req.HTTPService {
			return i
		}
	}
	o.p.refuse("refused_http_service_ambiguous", "http-service", o.req.HTTPService, "--http-service does not match any service in Compose project "+o.project+"; choose one of: "+strings.Join(o.serviceNames, ", "), "candidates", strings.Join(o.serviceNames, ","))
	return -1
}

func (o *composeProject) routedServiceByPorts() int {
	var publishedCandidates, exposedCandidates []int
	for i, m := range o.members {
		if len(m.published) > 0 {
			publishedCandidates = append(publishedCandidates, i)
		}
		if len(m.tcp) > 0 {
			exposedCandidates = append(exposedCandidates, i)
		}
	}
	switch {
	case len(publishedCandidates) == 1:
		return publishedCandidates[0]
	case len(publishedCandidates) > 1:
		names := o.memberServices(publishedCandidates)
		o.p.refuse("refused_http_service_ambiguous", "http-service", strings.Join(names, ","), "multiple services publish TCP ports; choose the routed web service with --http-service", "candidates", strings.Join(names, ","))
	case len(exposedCandidates) == 1:
		return exposedCandidates[0]
	default:
		names := o.memberServices(exposedCandidates)
		observed := strings.Join(names, ",")
		if observed == "" {
			observed = "none"
		}
		o.p.refuse("refused_http_service_ambiguous", "http-service", observed, "choose the routed web service with --http-service; an own-application/v3 project routes HTTP to one service", "candidates", strings.Join(names, ","))
	}
	return -1
}

func (o *composeProject) memberServices(indexes []int) []string {
	names := make([]string, 0, len(indexes))
	for _, i := range indexes {
		names = append(names, o.members[i].service)
	}
	return names
}

func (o *composeProject) routeHTTP(routedIdx int) {
	rm := o.members[routedIdx]
	httpPort := o.req.HTTPPort
	candidates := sortedPorts(rm.tcp)
	if httpPort == 0 {
		switch {
		case len(candidates) == 1:
			httpPort = candidates[0]
		case len(sortedPorts(rm.published)) == 1:
			httpPort = sortedPorts(rm.published)[0]
		}
	}
	if httpPort < 1 || httpPort > 65535 {
		o.p.refuse("refused_http_port_ambiguous", rm.service+".http-port", joinPorts(candidates), "choose the web port with --http-port; own applications serve HTTP on one port", "candidates", joinPorts(candidates), "service", rm.service)
	} else {
		o.services[routedIdx].HTTPPort = httpPort
		o.p.row("http_port_routed", rm.service+".http-port", RowKept, joinPorts(candidates), strconv.Itoa(httpPort), "routed on https://own-<name>.<domain> behind Homelab sign-in; readiness needs HTTP 2xx/3xx on /", "port", strconv.Itoa(httpPort), "candidates", joinPorts(candidates), "service", rm.service)
	}
	o.p.running = rm.container.State.Running
	o.p.address = ""
	for _, network := range rm.container.NetworkSettings.Networks {
		if o.p.address == "" && network.IPAddress != "" {
			o.p.address = network.IPAddress
		}
	}
}

func (o *composeProject) describeProject(target observedContainer) {
	o.p.row("compose_project_adopted", "compose", RowKept, o.project+" ("+strings.Join(o.serviceNames, ", ")+")", fmt.Sprintf("%s (%d services)", o.version, len(o.serviceNames)), "all services of the Compose project are adopted together on an isolated project bridge so inter-service DNS names keep working", "project", o.project, "services", strings.Join(o.serviceNames, ","), "count", strconv.Itoa(len(o.serviceNames)))
	o.p.row("own_private_network", "networks", RowChanged, strings.Join(o.sortedNetworks, ","), "isolated project bridge network", "services reach each other by Compose service name on the project's private network with no outbound Internet", "networks", strings.Join(o.sortedNetworks, ","))
	o.p.row("hostname_route_with_sign_in", "access", RowChanged, "Compose project", "https://own-<name>.<domain> with Homelab sign-in", "the routed service is served behind Homelab sign-in; all other services stay private on the project bridge")
	o.p.row("container_recreated", "recreation", RowChanged, fmt.Sprintf("%d containers in %s", len(o.members), o.project), "recreated managed "+strings.TrimPrefix(o.version, "homelab.own-application/")+" project", "all original project containers are stopped, never edited, and retained with restart policy no for 7-day --restore-original", "containerId", target.ID[:12])
}

func (o *composeProject) keepSourceImages(routedIdx int) {
	if len(o.sourceImages) > 0 {
		o.p.result.SourceImages = o.sourceImages
		if routedIdx != -1 {
			if src := o.services[routedIdx].SourceImage; src != "" {
				o.p.result.SourceImage = src
			}
		}
	}
}

func deriveAdoptedName(explicit, source string) string {
	if explicit != "" {
		return explicit
	}
	name := strings.Trim(nameCleaner.ReplaceAllString(strings.ToLower(source), "-"), "-")
	if name != "" && (name[0] < 'a' || name[0] > 'z') {
		name = "app-" + name
	}
	if len(name) > 40 {
		name = strings.Trim(name[:40], "-")
	}
	return name
}
