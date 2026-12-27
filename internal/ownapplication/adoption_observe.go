package ownapplication

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"

	contract "github.com/kombifyio/stackkits/contracts/ownapplication"
	"github.com/kombifyio/stackkits/internal/runtimeexecutor/nativehost"
)

// observe inspects the container and builds every row that needs no node.
func observe(ctx context.Context, docker nativehost.OwnAdoptionDocker, req AdoptionRequest) (*adoptionPlan, error) {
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
	image := images[0]
	p := &adoptionPlan{secrets: map[string]string{}, running: c.State.Running, restart: restartPolicy(c)}
	p.result = AdoptionResult{APIVersion: AdoptionResultVersion, Phase: req.Phase, ContainerID: c.ID, ContainerName: strings.TrimPrefix(c.Name, "/"), Rows: []AdoptionRow{}, HiddenKeys: []string{}, SecretKeys: []string{}, PublishedPorts: []contract.PublishedPort{}}
	for _, network := range c.NetworkSettings.Networks {
		if p.address == "" && network.IPAddress != "" {
			p.address = network.IPAddress
		}
	}
	app := contract.Application{APIVersion: contract.APIVersionV4}

	// Identity: never adopt what StackKits already runs.
	labels := c.Config.Labels
	project, service := labels["com.docker.compose.project"], labels["com.docker.compose.service"]
	managed := strings.HasPrefix(project, "stackkit-") || strings.HasPrefix(p.result.ContainerName, "stackkit-")
	for key := range labels {
		if strings.HasPrefix(key, "io.stackkit.") {
			managed = true
		}
	}
	if managed {
		p.refuse("refused_already_managed", "source", p.result.ContainerName, "StackKits already manages this container", "container", p.result.ContainerName)
	}
	configRef := "docker:" + p.result.ContainerName
	if project != "" {
		peers, err := docker.ComposePeers(ctx, project)
		if err != nil {
			return nil, fmt.Errorf("inspect compose project %s: %w", project, err)
		}
		seen := map[string]bool{c.ID: true}
		allPeers := []string{c.ID}
		siblings := 0
		for _, peer := range peers {
			if peer == "" || seen[peer] {
				continue
			}
			seen[peer] = true
			allPeers = append(allPeers, peer)
			siblings++
		}
		if service != "" {
			configRef = "compose:" + project + "/" + service
		} else {
			configRef = "compose:" + project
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
		case req.AdoptComposeProject:
			return observeComposeProject(ctx, docker, req, project, c, image, allPeers)
		default:
			p.refuse("refused_compose_project", "compose", project+"/"+service, fmt.Sprintf("the container belongs to Compose project %s with %d sibling service(s); pass --adopt-compose-project to adopt the full project as homelab.own-application/v3", project, siblings), "project", project, "service", service, "siblings", strconv.Itoa(siblings))
		}
	}
	for network := range c.NetworkSettings.Networks {
		if network == "bridge" || network == "host" || network == "none" {
			continue
		}
		peers, err := docker.NetworkPeers(ctx, network)
		if err != nil {
			return nil, fmt.Errorf("inspect network %s: %w", network, err)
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
	if !regexp.MustCompile(`^(?:compose|docker):[A-Za-z0-9][A-Za-z0-9_./-]{0,255}$`).MatchString(configRef) {
		configRef = "docker:" + c.ID[:12]
	}

	// Image: a pullable registry image pinned by the digest the original ran.
	pinned, digest := pinnedImage(c.Config.Image, image.RepoDigests)
	if pinned == "" {
		p.refuse("refused_local_only_image", "image", c.Config.Image, "no registry digest: a local-only or locally built image cannot be adopted; push it to a public registry first", "image", c.Config.Image)
	} else if _, _, err := contract.SplitImage(pinned); err != nil {
		p.refuse("refused_image_reference", "image", c.Config.Image, err.Error(), "image", c.Config.Image)
	} else {
		app.Image = pinned
		p.row("image_pinned_by_digest", "image", RowKept, c.Config.Image, pinned, "pinned by the digest the original runs; updates and rollback stay digest-pinned", "image", c.Config.Image, "pinned", pinned)
	}
	if !slices.Equal(c.Config.Cmd, image.Config.Cmd) || !slices.Equal(c.Config.Entrypoint, image.Config.Entrypoint) {
		// Arguments may carry credentials: the row names only their count.
		p.refuse("refused_custom_command", "command", fmt.Sprintf("custom entrypoint/command (%d arguments)", len(c.Config.Entrypoint)+len(c.Config.Cmd)), "a custom command or entrypoint is not admitted; own applications run the image's own command", "arguments", strconv.Itoa(len(c.Config.Entrypoint)+len(c.Config.Cmd)))
	}
	if c.Config.User != image.Config.User {
		p.refuse("refused_user_override", "user", c.Config.User, "a user override is not admitted; own applications run the image's USER", "user", c.Config.User)
	}

	// Privilege and host namespaces.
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
	if c.HostConfig.CgroupnsMode == "host" {
		p.row("cgroupns_daemon_default", "cgroupns", RowChanged, "host", "daemon default", "own applications take the daemon default cgroup namespace (host is the default only on cgroup v1 hosts)")
	}
	if len(c.HostConfig.CapDrop) != 0 {
		p.row("capabilities_fixed_policy", "cap-drop", RowChanged, strings.Join(c.HostConfig.CapDrop, ","), "ALL, then CHOWN, SETUID, SETGID, NET_BIND_SERVICE", "own applications use the fixed capability policy", "dropped", strings.Join(c.HostConfig.CapDrop, ","))
	}
	for field, dropped := range map[string]int{"extra-hosts": len(c.HostConfig.ExtraHosts), "dns": len(c.HostConfig.DNS), "sysctls": len(c.HostConfig.Sysctls), "tmpfs": len(c.HostConfig.Tmpfs), "group-add": len(c.HostConfig.GroupAdd), "ulimits": len(c.HostConfig.Ulimits)} {
		if dropped != 0 {
			p.row("host_override_dropped", field, RowChanged, strconv.Itoa(dropped)+" entries", "dropped", "own applications take no host-level overrides", "override", field, "count", strconv.Itoa(dropped))
		}
	}
	if c.HostConfig.ReadonlyRootfs {
		p.row("read_only_root_dropped", "read-only-root", RowChanged, "true", "false", "own applications have a writable root filesystem")
	}

	// Data: at most one named volume or bind below an admitted data root.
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
	if len(data) > 1 {
		p.refuse("refused_multiple_data_mounts", "data", strconv.Itoa(len(data))+" data mounts", "more than one data mount is not admitted; own applications keep one named volume", "count", strconv.Itoa(len(data)))
	}
	if len(data) == 1 {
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
	for declared := range image.Config.Volumes {
		if app.Volume == nil || declared != app.Volume.MountPath {
			p.refuse("refused_image_volume", "image volume "+declared, declared, "the image declares a volume the application does not keep as its one named volume", "mountPath", declared)
		}
	}
	if app.AdoptedFrom == nil {
		app.AdoptedFrom = &contract.AdoptedFrom{}
	}
	app.AdoptedFrom.ContainerID = c.ID
	app.AdoptedFrom.ImageDigest = digest
	app.AdoptedFrom.OriginalConfigRef = configRef
	if src := sourceImageRef(c.Config.Image, image.RepoTags); src != "" {
		app.AdoptedFrom.SourceImage = src
		p.result.SourceImage = src
	}

	// Environment: what the container sets beyond its image. Every value is
	// hidden by default: it moves into application-scoped encrypted secret
	// custody, and plans, logs and receipts carry only its name. An empty value
	// has nothing to hide and stays a plain variable.
	imageEnv := map[string]bool{}
	for _, entry := range image.Config.Env {
		imageEnv[entry] = true
	}
	environment := map[string]string{}
	for _, entry := range c.Config.Env {
		if imageEnv[entry] {
			continue
		}
		key, value, found := strings.Cut(entry, "=")
		if !found || !envName.MatchString(key) || len(key) > 128 {
			// An invalid name may itself be a value: show nothing of it.
			p.refuse("refused_environment_entry", "environment", "an entry without a valid NAME=value form", "an environment entry without a valid name is not admitted")
			continue
		}
		if strings.ContainsAny(value, "\x00\r\n") {
			p.refuse("refused_multiline_environment", "environment "+key, "", "a multi-line environment value is not admitted", "name", key)
			continue
		}
		if value == "" {
			environment[key] = ""
			continue
		}
		if len(value) > 8192 {
			p.refuse("refused_environment_value_size", "environment "+key, "", "an environment value is limited to 8192 bytes", "name", key, "limitBytes", "8192")
			continue
		}
		p.secrets[key] = value
	}
	if len(environment) > 64 || len(p.secrets) > 64 {
		p.refuse("refused_environment_count", "environment", strconv.Itoa(len(environment))+" variables, "+strconv.Itoa(len(p.secrets))+" secrets", "at most 64 environment variables and 64 secrets", "variables", strconv.Itoa(len(environment)), "secrets", strconv.Itoa(len(p.secrets)), "limit", "64")
	}
	if len(environment) != 0 {
		app.Environment = environment
		keys := make([]string, 0, len(environment))
		for key := range environment {
			keys = append(keys, key)
		}
		sort.Strings(keys)
		p.row("environment_empty_kept", "environment", RowKept, strings.Join(keys, ","), "empty values", "", "names", strings.Join(keys, ","))
	}
	if len(p.secrets) != 0 {
		for key := range p.secrets {
			p.result.HiddenKeys = append(p.result.HiddenKeys, key)
			if secretKey.MatchString(strings.ToUpper(key)) {
				p.result.SecretKeys = append(p.result.SecretKeys, key)
			}
		}
		sort.Strings(p.result.HiddenKeys)
		p.row("environment_values_to_custody", "environment-values", RowChanged, strings.Join(p.result.HiddenKeys, ","), "secretRefs", "every value moves into encrypted node custody (0600, application-scoped); plans, logs and receipts carry names only and values never leave the node", "names", strings.Join(p.result.HiddenKeys, ","))
	}
	for _, key := range req.SecretEnv {
		_, hidden := p.secrets[key]
		_, empty := environment[key]
		switch {
		case !hidden && !empty:
			p.refuse("refused_unknown_secret_env", "secret "+key, "", "--secret-env names a variable the container does not set", "name", key)
		case hidden && !slices.Contains(p.result.SecretKeys, key):
			p.result.SecretKeys = append(p.result.SecretKeys, key)
		}
	}
	sort.Strings(p.result.SecretKeys)
	if len(p.result.SecretKeys) != 0 {
		p.row("secrets_classified", "secrets", RowKept, strings.Join(p.result.SecretKeys, ","), "classified secret", "named like a credential or marked with --secret-env; never shown, logged or returned, and rotated with app own --action update --secrets-file", "names", strings.Join(p.result.SecretKeys, ","))
	}

	// Ports: one routed HTTP port, and the host ports LAN clients use.
	tcp := map[int]bool{}
	published := map[int]bool{}
	for spec := range c.Config.ExposedPorts {
		if port, proto, ok := parsePortSpec(spec); ok && proto == "tcp" {
			tcp[port] = true
		}
	}
	var bindings []portBinding
	for spec, list := range c.HostConfig.PortBindings {
		port, proto, ok := parsePortSpec(spec)
		if !ok {
			continue
		}
		if proto == "tcp" {
			tcp[port] = true
		}
		for _, b := range list {
			bindings = append(bindings, portBinding{spec: spec, ip: b.HostIP, host: b.HostPort, port: port, proto: proto})
			if proto == "tcp" {
				published[port] = true
			}
		}
	}
	sort.Slice(bindings, func(i, j int) bool {
		return bindings[i].spec+bindings[i].ip+bindings[i].host < bindings[j].spec+bindings[j].ip+bindings[j].host
	})
	httpPort := req.HTTPPort
	candidates := sortedPorts(tcp)
	if httpPort == 0 {
		switch {
		case len(candidates) == 1:
			httpPort = candidates[0]
		case len(sortedPorts(published)) == 1:
			httpPort = sortedPorts(published)[0]
		}
	}
	if httpPort < 1 || httpPort > 65535 {
		p.refuse("refused_http_port_ambiguous", "http-port", joinPorts(candidates), "choose the web port with --http-port; own applications serve HTTP on one port", "candidates", joinPorts(candidates))
	} else {
		app.HTTPPort = httpPort
		p.row("http_port_routed", "http-port", RowKept, joinPorts(candidates), strconv.Itoa(httpPort), "routed on https://own-<name>.<domain> behind Homelab sign-in; readiness needs HTTP 2xx/3xx on /", "port", strconv.Itoa(httpPort), "candidates", joinPorts(candidates))
	}

	outbound := c.HostConfig.NetworkMode != "none"
	switch {
	case !outbound:
		p.row("outbound_none_kept", "outbound-internet", RowKept, "none", "off", "")
	case req.NoOutbound:
		outbound = false
		p.row("outbound_turned_off", "outbound-internet", RowChanged, "on", "off", "--no-outbound: the application keeps no Internet access; its published ports stay, answering only connections made to it")
	default:
		p.row("outbound_kept_firewalled", "outbound-internet", RowKept, "on", "on", "public IPv4 only through the managed host firewall; no home, host or special-use destinations; IPv6 off")
	}
	if outbound {
		enabled := true
		app.OutboundInternet = &enabled
	}
	for _, b := range bindings {
		// Each binding keeps exactly its original host address: never widened
		// (127.0.0.1 stays 127.0.0.1, 0.0.0.0 stays IPv4-only).
		address := b.ip
		if address == "" {
			address = "*"
		}
		observed := address + ":" + b.host + "->" + b.spec
		ip := b.ip
		hostPort, err := strconv.Atoi(b.host)
		switch {
		case b.host == "" || err != nil:
			p.row("port_random_dropped", "port "+b.spec, RowChanged, observed, "dropped", "a random host port is not kept", "binding", observed)
		case ip != "" && !isIPv4(ip):
			if !hasIPv4Twin(bindings, b.spec, b.host) {
				p.row("port_ipv6_only_dropped", "port "+b.spec, RowChanged, observed, "dropped", "IPv6-only host bindings are not kept", "binding", observed)
			}
		case b.proto == "tcp" && (hostPort == 80 || hostPort == 443):
			p.row("port_router_owned_dropped", "port "+b.spec, RowChanged, observed, "dropped", "the installation router owns 80 and 443; use the own-<name> hostname", "binding", observed, "hostPort", b.host)
		default:
			port := contract.PublishedPort{HostIP: ip, HostPort: hostPort, ContainerPort: b.port, Protocol: b.proto}
			if !slices.Contains(app.PublishedPorts, port) {
				app.PublishedPorts = append(app.PublishedPorts, port)
				p.row("port_kept", "port "+b.spec, RowKept, observed, observed, "same host address and port, so clients keep using host:port; it stays exactly as reachable and as unauthenticated as before", "hostIP", ip, "hostPort", b.host, "containerPort", strconv.Itoa(b.port), "protocol", b.proto)
			}
		}
	}
	p.result.OutboundInternet = outbound
	if app.PublishedPorts != nil {
		p.result.PublishedPorts = app.PublishedPorts
	}

	restart := "unless-stopped"
	reason := "own applications restart unless stopped"
	if app.Firewalled() {
		restart, reason = "no", "the managed host firewall starts it: after a host reboot its restore unit starts it again once the reviewed rules are restored and verified"
	}
	if p.restart != restart {
		p.row(restartCode(restart), "restart", RowChanged, p.restart, restart, reason, "from", p.restart, "to", restart)
	}
	networks := make([]string, 0, len(c.NetworkSettings.Networks))
	for network := range c.NetworkSettings.Networks {
		networks = append(networks, network)
	}
	sort.Strings(networks)
	p.row("own_private_network", "networks", RowChanged, strings.Join(networks, ","), "own private network", "no container reached it by name; it joins its own private network", "networks", strings.Join(networks, ","))
	signIn := true
	app.SignIn = &signIn
	p.row("hostname_route_with_sign_in", "access", RowChanged, "published ports only", "https://own-<name>.<domain> with Homelab sign-in, plus the kept ports", "the new hostname route requires Homelab sign-in and follows the installation's exposure; nothing becomes publicly reachable that was not before")
	p.row("container_recreated", "recreation", RowChanged, "container "+c.ID[:12], "a new container (new container ID)", "the original is stopped, never edited, and kept stopped with restart policy no; it is recreated as a new container, so there is downtime (see the downtime row)", "containerId", c.ID[:12])
	if len(c.Config.Healthcheck) != 0 && string(c.Config.Healthcheck) != "null" && string(c.Config.Healthcheck) != string(image.Config.Healthcheck) {
		p.row("healthcheck_from_image", "healthcheck", RowChanged, "container override", "image healthcheck", "own applications use the image's healthcheck and an HTTP readiness check")
	}

	// Resources: own applications are always bounded.
	memory := req.MemoryMiB
	observedMemory := "unlimited"
	if c.HostConfig.Memory > 0 {
		observedMemory = strconv.FormatInt(c.HostConfig.Memory>>20, 10) + " MiB"
		if memory == 0 {
			memory = int(c.HostConfig.Memory >> 20)
		}
	}
	if memory == 0 {
		memory = adoptedDefaultMemoryMiB
	}
	memory = min(max(memory, 64), 8192)
	cpus := req.CPUs
	observedCPUs := "unlimited"
	if c.HostConfig.NanoCpus > 0 {
		observedCPUs = strconv.FormatFloat(float64(c.HostConfig.NanoCpus)/1e9, 'f', -1, 64)
		if cpus == 0 {
			cpus = float64(c.HostConfig.NanoCpus) / 1e9
		}
	}
	if cpus == 0 {
		cpus = adoptedDefaultCPUs
	}
	cpus = min(max(cpus, 0.1), 4)
	app.Resources = contract.Resources{MemoryMiB: memory, CPUs: cpus}
	limits := strconv.Itoa(memory) + " MiB, " + strconv.FormatFloat(cpus, 'f', -1, 64) + " CPUs"
	if observedMemory+", "+observedCPUs+" CPUs" != limits {
		p.row("resources_bounded", "resources", RowChanged, observedMemory+", "+observedCPUs+" CPUs", limits, "own applications are bounded (64..8192 MiB, 0.1..4 CPUs); set --memory-mib and --cpus to choose", "memoryMiB", strconv.Itoa(memory), "cpus", strconv.FormatFloat(cpus, 'f', -1, 64))
	}

	{
		name := req.Name
		if name == "" {
			name = strings.Trim(nameCleaner.ReplaceAllString(strings.ToLower(p.result.ContainerName), "-"), "-")
			if name != "" && (name[0] < 'a' || name[0] > 'z') {
				name = "app-" + name
			}
			if len(name) > 40 {
				name = strings.Trim(name[:40], "-")
			}
		}
		if !contract.ValidName(name) || strings.HasPrefix(name, "kombify") || strings.HasPrefix(name, "stackkit") {
			p.refuse("refused_name", "name", name, "choose --name: 1..40 lowercase DNS characters starting with a letter, not kombify* or stackkit*", "name", name)
		}
		app.Name = name
		p.result.Name = name
	}
	if len(p.secrets) != 0 {
		app.SecretRefs = map[string]string{}
		for key := range p.secrets {
			app.SecretRefs[key] = "secret://own-" + app.Name + "/" + key
		}
	}
	applyAdoptionIntegrationOptions(p, &app, req)
	p.result.Application = &app
	return p, nil
}
