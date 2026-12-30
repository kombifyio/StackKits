package ownapplication

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"

	contract "github.com/kombifyio/stackkits/contracts/ownapplication"
	"github.com/kombifyio/stackkits/internal/architecturev2renderer"
	"github.com/kombifyio/stackkits/internal/runtimeexecutor/nativehost"
)

// containerAdoption is one observed container, the plan rows it produces and
// the application they lead to.
type containerAdoption struct {
	p     *adoptionPlan
	app   *contract.Application
	c     *observedContainer
	image *observedImage
	req   AdoptionRequest
}

// inspectAdoptionSource reads exactly one container and the image it runs.
func inspectAdoptionSource(ctx context.Context, docker nativehost.OwnAdoptionDocker, req AdoptionRequest) (*containerAdoption, error) {
	raw, err := docker.InspectContainer(ctx, req.Container)
	if err != nil {
		return nil, fmt.Errorf("inspect container %s: %w", req.Container, err)
	}
	var containers []observedContainer
	if err := json.Unmarshal(raw, &containers); err != nil {
		return nil, fmt.Errorf("Docker container inspection is not a Docker Engine answer: %w", err)
	}
	if len(containers) != 1 || !regexp.MustCompile(`^[a-f0-9]{64}$`).MatchString(containers[0].ID) {
		return nil, errors.New("Docker inspection did not return exactly one container")
	}
	c := containers[0]
	rawImage, err := docker.InspectImage(ctx, c.Image)
	if err != nil {
		return nil, fmt.Errorf("inspect image of container: %w", err)
	}
	var images []observedImage
	if json.Unmarshal(rawImage, &images) != nil || len(images) != 1 || images[0].ID != c.Image {
		return nil, errors.New("Docker image inspection did not match the container image")
	}
	return &containerAdoption{c: &c, image: &images[0], req: req}, nil
}

// observe inspects the container and builds every row that needs no node.
func observe(ctx context.Context, docker nativehost.OwnAdoptionDocker, req AdoptionRequest) (*adoptionPlan, error) {
	a, err := inspectAdoptionSource(ctx, docker, req)
	if err != nil {
		return nil, err
	}
	c := *a.c
	p := &adoptionPlan{secrets: map[string]string{}, running: c.State.Running, restart: restartPolicy(c)}
	p.result = AdoptionResult{APIVersion: AdoptionResultVersion, Phase: req.Phase, ContainerID: c.ID, ContainerName: strings.TrimPrefix(c.Name, "/"), Rows: []AdoptionRow{}, HiddenKeys: []string{}, SecretKeys: []string{}, PublishedPorts: []contract.PublishedPort{}}
	for _, network := range c.NetworkSettings.Networks {
		if p.address == "" && network.IPAddress != "" {
			p.address = network.IPAddress
		}
	}
	app := contract.Application{APIVersion: contract.APIVersionV4}
	a.p, a.app = p, &app

	// Identity: never adopt what StackKits already runs.
	labels := c.Config.Labels
	project, service := labels["com.docker.compose.project"], labels["com.docker.compose.service"]
	a.refuseManaged(project)
	configRef := "docker:" + p.result.ContainerName
	if project != "" {
		membership, err := a.observeComposeMembership(ctx, docker, project, service)
		if err != nil {
			return nil, err
		}
		if membership.adoptProject {
			return observeComposeProject(ctx, docker, req, project, c, *a.image, membership.peers)
		}
		configRef = membership.configRef
	}
	if err := a.refuseSharedNetworks(ctx, docker); err != nil {
		return nil, err
	}
	if !regexp.MustCompile(`^(?:compose|docker):[A-Za-z0-9][A-Za-z0-9_./-]{0,255}$`).MatchString(configRef) {
		configRef = "docker:" + c.ID[:12]
	}

	digest := a.pinImage()
	a.refuseImageOverrides()

	a.refusePrivileges()
	a.refuseHostCoupling()
	a.changeHostOverrides()

	a.keepData(a.dataMounts())
	a.refuseImageVolumes()
	a.recordOrigin(digest, configRef)

	environment := a.splitEnvironment()
	a.keepEmptyEnvironment(environment)
	a.hideEnvironment()
	a.classifySecrets(environment)

	tcp, published, bindings := a.collectPorts()
	a.routeHTTP(tcp, published)
	a.decideOutbound()
	a.keepPublishedPorts(bindings)

	a.describeRecreation()
	a.boundResources()

	a.nameApplication()
	a.referenceSecrets()
	applyAdoptionIntegrationOptions(p, &app, req)
	p.result.Application = &app
	return p, nil
}

// refuseManaged never adopts what StackKits already runs.
func (a *containerAdoption) refuseManaged(project string) {
	p := a.p
	managed := strings.HasPrefix(project, "stackkit-") || strings.HasPrefix(p.result.ContainerName, "stackkit-")
	for key := range a.c.Config.Labels {
		if strings.HasPrefix(key, "io.stackkit.") {
			managed = true
		}
	}
	if managed {
		p.refuse("refused_already_managed", "source", p.result.ContainerName, "StackKits already manages this container", "container", p.result.ContainerName)
	}
}

// composeMembership is what the container's Compose project means for its
// adoption: adoptProject hands every peer to the project adoption instead.
type composeMembership struct {
	configRef    string
	peers        []string
	adoptProject bool
}

// observeComposeMembership counts the sibling services that depend on the
// container's Compose project and decides whether it can leave it.
func (a *containerAdoption) observeComposeMembership(ctx context.Context, docker nativehost.OwnAdoptionDocker, project, service string) (composeMembership, error) {
	p, c := a.p, a.c
	peers, err := docker.ComposePeers(ctx, project)
	if err != nil {
		return composeMembership{}, fmt.Errorf("inspect compose project %s: %w", project, err)
	}
	membership := composeMembership{configRef: "compose:" + project}
	seen := map[string]bool{c.ID: true}
	membership.peers = []string{c.ID}
	siblings := 0
	for _, peer := range peers {
		if peer == "" || seen[peer] {
			continue
		}
		seen[peer] = true
		membership.peers = append(membership.peers, peer)
		siblings++
	}
	if service != "" {
		membership.configRef += "/" + service
	}
	switch {
	case siblings == 0:
		// Standalone 1-service Compose project: no sibling services to
		// break, so adopt seamlessly as homelab.own-application/v4.
		observed := project
		if service != "" {
			observed = project + "/" + service
		}
		p.row("compose_single_service_adopted", "compose", RowKept, observed, "single container (homelab.own-application/v4)", "the Compose project has no sibling services; adopted cleanly as a standalone own application", "project", project, "service", service)
	case a.req.AdoptComposeProject:
		membership.adoptProject = true
	default:
		p.refuse("refused_compose_project", "compose", project+"/"+service, fmt.Sprintf("the container belongs to Compose project %s with %d sibling service(s); pass --adopt-compose-project to adopt the full project as homelab.own-application/v3", project, siblings), "project", project, "service", service, "siblings", strconv.Itoa(siblings))
	}
	return membership, nil
}

// refuseSharedNetworks keeps containers other containers reach by name.
func (a *containerAdoption) refuseSharedNetworks(ctx context.Context, docker nativehost.OwnAdoptionDocker) error {
	p, c := a.p, a.c
	for network := range c.NetworkSettings.Networks {
		if network == "bridge" || network == "host" || network == "none" {
			continue
		}
		peers, err := docker.NetworkPeers(ctx, network)
		if err != nil {
			return fmt.Errorf("inspect network %s: %w", network, err)
		}
		others := 0
		for _, peer := range peers {
			if peer != c.ID {
				others++
			}
		}
		if others != 0 {
			p.refuse("refused_shared_user_network", "network "+network, fmt.Sprintf("%d other containers", others), "other containers on this user-defined network may reach it by name (for example a database link); rebuilding it alone would break them", "network", network, "containers", strconv.Itoa(others))
		}
	}
	return nil
}

// pinImage admits a pullable registry image pinned by the digest the original
// ran, and returns that digest.
func (a *containerAdoption) pinImage() string {
	p, c := a.p, a.c
	pinned, digest := pinnedImage(c.Config.Image, a.image.RepoDigests)
	if pinned == "" {
		p.refuse("refused_local_only_image", "image", c.Config.Image, "no registry digest: a local-only or locally built image cannot be adopted; push it to a public registry first", "image", c.Config.Image)
	} else if _, _, err := contract.SplitImage(pinned); err != nil {
		p.refuse("refused_image_reference", "image", c.Config.Image, err.Error(), "image", c.Config.Image)
	} else {
		a.app.Image = pinned
		p.row("image_pinned_by_digest", "image", RowKept, c.Config.Image, pinned, "pinned by the digest the original runs; updates and rollback stay digest-pinned", "image", c.Config.Image, "pinned", pinned)
	}
	return digest
}

// refuseImageOverrides admits only the image's own command and user.
func (a *containerAdoption) refuseImageOverrides() {
	p, c, image := a.p, a.c, a.image
	if !slices.Equal(c.Config.Cmd, image.Config.Cmd) || !slices.Equal(c.Config.Entrypoint, image.Config.Entrypoint) {
		// Arguments may carry credentials: the row names only their count.
		p.refuse("refused_custom_command", "command", fmt.Sprintf("custom entrypoint/command (%d arguments)", len(c.Config.Entrypoint)+len(c.Config.Cmd)), "a custom command or entrypoint is not admitted; own applications run the image's own command", "arguments", strconv.Itoa(len(c.Config.Entrypoint)+len(c.Config.Cmd)))
	}
	if c.Config.User != image.Config.User {
		p.refuse("refused_user_override", "user", c.Config.User, "a user override is not admitted; own applications run the image's USER", "user", c.Config.User)
	}
}

// refusePrivileges refuses host privileges and shared namespaces.
func (a *containerAdoption) refusePrivileges() {
	p, c := a.p, a.c
	switch mode := c.HostConfig.NetworkMode; {
	case mode == "host":
		p.refuse("refused_host_network", "network", mode, "host networking is not admitted")
	case strings.HasPrefix(mode, "container:"):
		p.refuse("refused_container_network", "network", mode, "sharing another container's network is not admitted", "mode", mode)
	}
	if c.HostConfig.Privileged {
		p.refuse("refused_privileged", "privileged", "true", "privileged containers are not admitted")
	}
	if len(c.HostConfig.CapAdd) != 0 {
		p.refuse("refused_added_capabilities", "capabilities", strings.Join(c.HostConfig.CapAdd, ","), "added capabilities are not admitted", "capabilities", strings.Join(c.HostConfig.CapAdd, ","))
	}
	if len(c.HostConfig.Devices) != 0 || len(c.HostConfig.DeviceRequests) != 0 {
		p.refuse("refused_devices", "devices", strconv.Itoa(len(c.HostConfig.Devices)+len(c.HostConfig.DeviceRequests)), "device passthrough is not admitted", "count", strconv.Itoa(len(c.HostConfig.Devices)+len(c.HostConfig.DeviceRequests)))
	}
	for field, mode := range map[string]string{"pid": c.HostConfig.PidMode, "ipc": c.HostConfig.IpcMode, "uts": c.HostConfig.UTSMode} {
		if mode == "host" || strings.HasPrefix(mode, "container:") {
			p.refuse("refused_shared_namespace", field, mode, "sharing a host or container namespace is not admitted", "namespace", field, "mode", mode)
		}
	}
	for _, option := range c.HostConfig.SecurityOpt {
		if strings.Contains(option, "unconfined") || strings.HasPrefix(option, "label:disable") {
			p.refuse("refused_relaxed_security", "security", option, "a relaxed security profile is not admitted", "option", option)
		}
	}
}

// refuseHostCoupling refuses settings that tie the container to other
// containers, a special runtime or the host user namespace.
func (a *containerAdoption) refuseHostCoupling() {
	p, c := a.p, a.c
	if len(c.HostConfig.VolumesFrom) != 0 {
		p.refuse("refused_volumes_from", "volumes-from", strings.Join(c.HostConfig.VolumesFrom, ","), "shared volumes from another container are not admitted", "containers", strings.Join(c.HostConfig.VolumesFrom, ","))
	}
	if c.HostConfig.Runtime != "" && c.HostConfig.Runtime != "runc" {
		p.refuse("refused_custom_runtime", "runtime", c.HostConfig.Runtime, "a custom container runtime is not admitted", "runtime", c.HostConfig.Runtime)
	}
	if len(c.HostConfig.Links) != 0 {
		p.refuse("refused_legacy_links", "links", strconv.Itoa(len(c.HostConfig.Links))+" links", "legacy container links would break when the container is rebuilt", "count", strconv.Itoa(len(c.HostConfig.Links)))
	}
	if c.HostConfig.UsernsMode == "host" {
		p.refuse("refused_host_user_namespace", "userns", "host", "the host user namespace is not admitted")
	}
}

// changeHostOverrides names the host-level settings the application drops.
func (a *containerAdoption) changeHostOverrides() {
	p, c := a.p, a.c
	if c.HostConfig.CgroupnsMode == "host" {
		p.row("cgroupns_daemon_default", "cgroupns", RowChanged, "host", "daemon default", "own applications take the daemon default cgroup namespace (host is the default only on cgroup v1 hosts)")
	}
	if len(c.HostConfig.CapDrop) != 0 {
		p.row("capabilities_fixed_policy", "cap-drop", RowChanged, strings.Join(c.HostConfig.CapDrop, ","), "ALL, then "+strings.Join(architecturev2renderer.OwnApplicationCapabilities, ", "), "own applications use the fixed capability policy", "dropped", strings.Join(c.HostConfig.CapDrop, ","))
	}
	for field, dropped := range map[string]int{"extra-hosts": len(c.HostConfig.ExtraHosts), "dns": len(c.HostConfig.DNS), "sysctls": len(c.HostConfig.Sysctls), "tmpfs": len(c.HostConfig.Tmpfs), "group-add": len(c.HostConfig.GroupAdd), "ulimits": len(c.HostConfig.Ulimits)} {
		if dropped != 0 {
			p.row("host_override_dropped", field, RowChanged, strconv.Itoa(dropped)+" entries", "dropped", "own applications take no host-level overrides", "override", field, "count", strconv.Itoa(dropped))
		}
	}
	if c.HostConfig.ReadonlyRootfs {
		p.row("read_only_root_dropped", "read-only-root", RowChanged, "true", "false", "own applications have a writable root filesystem")
	}
}

// dataMounts returns the indexes of the mounts that carry data: at most one
// named volume or bind below an admitted data root is kept.
func (a *containerAdoption) dataMounts() []int {
	p, c := a.p, a.c
	var data []int
	for i, m := range c.Mounts {
		switch {
		case strings.HasSuffix(m.Source, "docker.sock") || strings.HasSuffix(m.Destination, "docker.sock"):
			p.refuse("refused_docker_socket", "mount "+m.Destination, m.Source, "the Docker socket is never mounted into an own application", "mountPath", m.Destination)
		case m.Type == "tmpfs":
			p.row("tmpfs_mount_dropped", "mount "+m.Destination, RowChanged, "tmpfs", "dropped", "own applications keep no tmpfs mounts", "mountPath", m.Destination)
		case m.Type == "bind" && !m.RW && (m.Source == "/etc/localtime" || m.Source == "/etc/timezone"):
			p.row("timezone_mount_dropped", "mount "+m.Destination, RowChanged, m.Source, "dropped", "set the TZ environment variable for the time zone", "mountPath", m.Destination, "source", m.Source)
		case m.Type == "bind" && (m.Source == "/" || !contract.AdoptableBindSource(m.Source)):
			p.refuse("refused_bind_outside_data_roots", "mount "+m.Destination, m.Source, "a bind mount outside "+strings.Join(contract.AdoptedDataRoots, ", ")+" is not admitted", "mountPath", m.Destination, "source", m.Source, "dataRoots", strings.Join(contract.AdoptedDataRoots, ","))
		case m.Type == "bind" || m.Type == "volume":
			data = append(data, i)
		default:
			p.refuse("refused_mount_type", "mount "+m.Destination, m.Type, "unsupported mount type", "mountPath", m.Destination, "type", m.Type)
		}
	}
	return data
}

// keepData copies the one data mount into the application's named volume.
func (a *containerAdoption) keepData(data []int) {
	p, c, app := a.p, a.c, a.app
	if len(data) > 1 {
		p.refuse("refused_multiple_data_mounts", "data", strconv.Itoa(len(data))+" data mounts", "more than one data mount is not admitted; own applications keep one named volume", "count", strconv.Itoa(len(data)))
	}
	if len(data) != 1 {
		return
	}
	m := c.Mounts[data[0]]
	source := nativehost.OwnAdoptionMount{Type: m.Type, Source: m.Source}
	ref := "bind:" + m.Source
	if m.Type == "volume" {
		source.Source, ref = m.Name, "volume:"+m.Name
	}
	p.source = &source
	app.Volume = &contract.Volume{MountPath: m.Destination}
	app.AdoptedFrom = &contract.AdoptedFrom{Volumes: []string{ref}}
	reason := "copied into the application's named volume; the original stays untouched"
	if !m.RW {
		reason += "; the mount becomes writable"
	}
	p.row("volume_copied_checksummed", "data", RowKept, ref+" at "+m.Destination, "named volume at "+m.Destination, reason, "source", ref, "mountPath", m.Destination, "madeWritable", strconv.FormatBool(!m.RW))
	p.result.Data = &AdoptionData{Source: ref, MountPath: m.Destination}
}

// refuseImageVolumes refuses declared volumes the application would not keep.
func (a *containerAdoption) refuseImageVolumes() {
	app := a.app
	for declared := range a.image.Config.Volumes {
		if app.Volume == nil || !contract.KeepsImageVolume(app.Volume.MountPath, declared) {
			a.p.refuse("refused_image_volume", "image volume "+declared, declared, "the image declares a volume the application does not keep as its one named volume", "mountPath", declared)
		}
	}
}

// recordOrigin binds the application to the container it was adopted from.
func (a *containerAdoption) recordOrigin(digest, configRef string) {
	app := a.app
	if app.AdoptedFrom == nil {
		app.AdoptedFrom = &contract.AdoptedFrom{}
	}
	app.AdoptedFrom.ContainerID = a.c.ID
	app.AdoptedFrom.ImageDigest = digest
	app.AdoptedFrom.OriginalConfigRef = configRef
	if src := sourceImageRef(a.c.Config.Image, a.image.RepoTags); src != "" {
		app.AdoptedFrom.SourceImage = src
		a.p.result.SourceImage = src
	}
}
