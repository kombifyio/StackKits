package ownapplication

import (
	"fmt"
	"maps"
	"path"
	"slices"
	"sort"
	"strconv"
	"strings"

	contract "github.com/kombifyio/stackkits/contracts/ownapplication"
	"github.com/kombifyio/stackkits/internal/architecturev2renderer"
	"github.com/kombifyio/stackkits/internal/runtimeexecutor/nativehost"
)

// composeService carries one observed container of the project towards the
// service svc it becomes. field prefixes the plan rows of the service.
type composeService struct {
	p             *adoptionPlan
	req           AdoptionRequest
	member        *observedComposeMember
	container     observedContainer
	image         observedImage
	containerName string
	service       string
	field         string
	svc           contract.Service
	version       string
	dataUsers     map[string]string
}

func (o *composeProject) observeService(m *observedComposeMember) {
	s := &composeService{
		p:             o.p,
		req:           o.req,
		member:        m,
		container:     m.container,
		image:         m.image,
		containerName: strings.TrimPrefix(m.container.Name, "/"),
		service:       m.service,
		field:         m.service,
		svc:           contract.Service{Name: m.service},
		version:       o.version,
		dataUsers:     o.dataUsers,
	}
	if s.field == "" {
		s.field = s.containerName
	}
	s.observe(o)
	o.services = append(o.services, s.svc)
	o.serviceNames = append(o.serviceNames, s.service)
}

// observe reports every setting of the container in plan order.
func (o *composeService) observe(project *composeProject) {
	if !project.projectManaged {
		o.refuseManaged()
	}
	o.checkName(project.seenServices)
	o.observeImage(project.sourceImages)
	o.observePrivileges()
	o.observeSharing()
	o.observeHostOverrides()
	o.observeData()
	o.observeEnvironment(project.allEmptyEnv)
	o.observePorts()
	o.observeResources()
	if len(o.container.Config.Healthcheck) != 0 && string(o.container.Config.Healthcheck) != "null" && string(o.container.Config.Healthcheck) != string(o.image.Config.Healthcheck) {
		o.p.row("healthcheck_from_image", o.field+".healthcheck", RowChanged, "container override", "image healthcheck", "own applications use the image's healthcheck and an HTTP readiness check", "service", o.service)
	}

	o.p.originals = append(o.p.originals, AdoptionOriginalContainer{
		Service:       o.service,
		ContainerID:   o.container.ID,
		Running:       o.container.State.Running,
		RestartPolicy: restartPolicy(o.container),
		DataSource:    o.member.dataRef,
		Data:          o.member.data,
	})
}

func (o *composeService) refuseManaged() {
	managed := strings.HasPrefix(o.containerName, "stackkit-")
	for key := range o.container.Config.Labels {
		if strings.HasPrefix(key, "io.stackkit.") {
			managed = true
		}
	}
	if managed {
		o.p.refuse("refused_already_managed", o.field+".source", o.containerName, "StackKits already manages this container", "container", o.containerName)
	}
}

func (o *composeService) checkName(seenServices map[string]bool) {
	if !contract.ValidServiceName(o.service) {
		o.p.refuse("refused_name", "service "+o.field, o.service, "Compose service name must be 1..40 lowercase DNS characters starting with a letter", "name", o.service)
	} else if seenServices[o.service] {
		o.p.refuse("refused_name", "service "+o.service, o.service, "duplicate Compose service name (scaled replicas are not admitted in a single v3 project)", "name", o.service)
	} else {
		seenServices[o.service] = true
	}
}

func (o *composeService) observeImage(sourceImages map[string]string) {
	// Image: digest-pinned registry image.
	pinned, _ := pinnedImage(o.container.Config.Image, o.image.RepoDigests)
	if pinned == "" {
		o.p.refuse("refused_local_only_image", o.field+".image", o.container.Config.Image, "no registry digest: a local-only or locally built image cannot be adopted; push it to a public registry first", "image", o.container.Config.Image, "service", o.service)
	} else if _, _, err := contract.SplitImage(pinned); err != nil {
		o.p.refuse("refused_image_reference", o.field+".image", o.container.Config.Image, err.Error(), "image", o.container.Config.Image, "service", o.service)
	} else {
		o.svc.Image = pinned
		if src := sourceImageRef(o.container.Config.Image, o.image.RepoTags); src != "" {
			o.svc.SourceImage = src
			if o.service != "" {
				sourceImages[o.service] = src
			}
		}
		o.p.row("image_pinned_by_digest", o.field+".image", RowKept, o.container.Config.Image, pinned, "pinned by the digest the original runs; updates and rollback stay digest-pinned", "image", o.container.Config.Image, "pinned", pinned, "service", o.service)
	}
	if !slices.Equal(o.container.Config.Cmd, o.image.Config.Cmd) || !slices.Equal(o.container.Config.Entrypoint, o.image.Config.Entrypoint) {
		o.p.refuse("refused_custom_command", o.field+".command", fmt.Sprintf("custom entrypoint/command (%d arguments)", len(o.container.Config.Entrypoint)+len(o.container.Config.Cmd)), "a custom command or entrypoint is not admitted; own applications run the image's own command", "arguments", strconv.Itoa(len(o.container.Config.Entrypoint)+len(o.container.Config.Cmd)), "service", o.service)
	}
	if o.container.Config.User != o.image.Config.User {
		o.p.refuse("refused_user_override", o.field+".user", o.container.Config.User, "a user override is not admitted; own applications run the image's USER", "user", o.container.Config.User, "service", o.service)
	}
}

func (o *composeService) observePrivileges() {
	// Privilege and host namespaces.
	switch mode := o.container.HostConfig.NetworkMode; {
	case mode == "host":
		o.p.refuse("refused_host_network", o.field+".network", mode, "host networking is not admitted", "service", o.service)
	case strings.HasPrefix(mode, "container:"):
		o.p.refuse("refused_container_network", o.field+".network", mode, "sharing another container's network is not admitted", "mode", mode, "service", o.service)
	}
	if o.container.HostConfig.Privileged {
		o.p.refuse("refused_privileged", o.field+".privileged", "true", "privileged containers are not admitted", "service", o.service)
	}
	if len(o.container.HostConfig.CapAdd) != 0 {
		o.p.refuse("refused_added_capabilities", o.field+".capabilities", strings.Join(o.container.HostConfig.CapAdd, ","), "added capabilities are not admitted", "capabilities", strings.Join(o.container.HostConfig.CapAdd, ","), "service", o.service)
	}
	if len(o.container.HostConfig.Devices) != 0 || len(o.container.HostConfig.DeviceRequests) != 0 {
		o.p.refuse("refused_devices", o.field+".devices", strconv.Itoa(len(o.container.HostConfig.Devices)+len(o.container.HostConfig.DeviceRequests)), "device passthrough is not admitted", "count", strconv.Itoa(len(o.container.HostConfig.Devices)+len(o.container.HostConfig.DeviceRequests)), "service", o.service)
	}
}

func (o *composeService) observeSharing() {
	for _, ns := range []struct{ field, mode string }{{"pid", o.container.HostConfig.PidMode}, {"ipc", o.container.HostConfig.IpcMode}, {"uts", o.container.HostConfig.UTSMode}} {
		if ns.mode == "host" || strings.HasPrefix(ns.mode, "container:") {
			o.p.refuse("refused_shared_namespace", o.field+"."+ns.field, ns.mode, "sharing a host or container namespace is not admitted", "namespace", ns.field, "mode", ns.mode, "service", o.service)
		}
	}
	for _, option := range o.container.HostConfig.SecurityOpt {
		if strings.Contains(option, "unconfined") || strings.HasPrefix(option, "label:disable") {
			o.p.refuse("refused_relaxed_security", o.field+".security", option, "a relaxed security profile is not admitted", "option", option, "service", o.service)
		}
	}
	if len(o.container.HostConfig.VolumesFrom) != 0 {
		o.p.refuse("refused_volumes_from", o.field+".volumes-from", strings.Join(o.container.HostConfig.VolumesFrom, ","), "shared volumes from another container are not admitted", "containers", strings.Join(o.container.HostConfig.VolumesFrom, ","), "service", o.service)
	}
	if o.container.HostConfig.Runtime != "" && o.container.HostConfig.Runtime != "runc" {
		o.p.refuse("refused_custom_runtime", o.field+".runtime", o.container.HostConfig.Runtime, "a custom container runtime is not admitted", "runtime", o.container.HostConfig.Runtime, "service", o.service)
	}
	if len(o.container.HostConfig.Links) != 0 {
		o.p.refuse("refused_legacy_links", o.field+".links", strconv.Itoa(len(o.container.HostConfig.Links))+" links", "legacy container links would break when the project is rebuilt", "count", strconv.Itoa(len(o.container.HostConfig.Links)), "service", o.service)
	}
	if o.container.HostConfig.UsernsMode == "host" {
		o.p.refuse("refused_host_user_namespace", o.field+".userns", "host", "the host user namespace is not admitted", "service", o.service)
	}
}

func (o *composeService) observeHostOverrides() {
	if o.container.HostConfig.CgroupnsMode == "host" {
		o.p.row("cgroupns_daemon_default", o.field+".cgroupns", RowChanged, "host", "daemon default", "own applications take the daemon default cgroup namespace", "service", o.service)
	}
	if len(o.container.HostConfig.CapDrop) != 0 {
		o.p.row("capabilities_fixed_policy", o.field+".cap-drop", RowChanged, strings.Join(o.container.HostConfig.CapDrop, ","), "ALL, then "+strings.Join(architecturev2renderer.OwnApplicationCapabilities, ", "), "own applications use the fixed capability policy", "dropped", strings.Join(o.container.HostConfig.CapDrop, ","), "service", o.service)
	}
	for _, ov := range []struct {
		field string
		count int
	}{
		{"extra-hosts", len(o.container.HostConfig.ExtraHosts)},
		{"dns", len(o.container.HostConfig.DNS)},
		{"sysctls", len(o.container.HostConfig.Sysctls)},
		{"tmpfs", len(o.container.HostConfig.Tmpfs)},
		{"group-add", len(o.container.HostConfig.GroupAdd)},
		{"ulimits", len(o.container.HostConfig.Ulimits)},
	} {
		if ov.count != 0 {
			o.p.row("host_override_dropped", o.field+"."+ov.field, RowChanged, strconv.Itoa(ov.count)+" entries", "dropped", "own applications take no host-level overrides", "override", ov.field, "count", strconv.Itoa(ov.count), "service", o.service)
		}
	}
	if o.container.HostConfig.ReadonlyRootfs {
		o.p.row("read_only_root_dropped", o.field+".read-only-root", RowChanged, "true", "false", "own applications have a writable root filesystem", "service", o.service)
	}
}

// observeData keeps every named volume and every bind below an admitted data
// root: at most one per service in a v3 project, several in a v5 project.
func (o *composeService) observeData() {
	o.reportOtherMounts()
	data := dataMounts(o.container)
	switch {
	case len(data) > contract.MaxServiceVolumes:
		o.p.refuse("refused_multiple_data_mounts", o.field+".data", strconv.Itoa(len(data))+" data mounts", fmt.Sprintf("a service keeps at most %d data mounts", contract.MaxServiceVolumes), "count", strconv.Itoa(len(data)), "service", o.service)
	case o.version == contract.APIVersionV5:
		names := volumeNames(o.container, data)
		for i, index := range data {
			o.keepData(index, names[i])
		}
	case len(data) == 1:
		o.keepData(data[0], "")
	}
	declaredVols := make([]string, 0, len(o.image.Config.Volumes))
	for declared := range o.image.Config.Volumes {
		declaredVols = append(declaredVols, declared)
	}
	sort.Strings(declaredVols)
	for _, declared := range declaredVols {
		if !slices.ContainsFunc(o.svc.VolumeList(), func(kept contract.NamedVolume) bool { return contract.KeepsImageVolume(kept.MountPath, declared) }) {
			o.p.refuse("refused_image_volume", o.field+".image volume "+declared, declared, "the image declares a volume the service does not keep as its one named volume", "mountPath", declared, "service", o.service)
		}
	}
}

// dataMounts returns the indexes of the mounts that hold application data,
// ordered by their container path.
func dataMounts(c observedContainer) []int {
	var data []int
	for i, mt := range c.Mounts {
		switch {
		case strings.HasSuffix(mt.Source, "docker.sock") || strings.HasSuffix(mt.Destination, "docker.sock"),
			mt.Type == "bind" && !mt.RW && (mt.Source == "/etc/localtime" || mt.Source == "/etc/timezone"),
			mt.Type == "bind" && (mt.Source == "/" || !contract.AdoptableBindSource(mt.Source)):
		case mt.Type == "bind" || mt.Type == "volume":
			data = append(data, i)
		}
	}
	slices.SortStableFunc(data, func(a, b int) int { return strings.Compare(c.Mounts[a].Destination, c.Mounts[b].Destination) })
	return data
}

// volumeNames names each data mount of a v5 service: data for the only one,
// otherwise the last part of its container path, made unique.
func volumeNames(c observedContainer, data []int) []string {
	if len(data) == 1 {
		return []string{"data"}
	}
	names, used := make([]string, 0, len(data)), map[string]bool{}
	for _, index := range data {
		base := deriveAdoptedName("", path.Base(c.Mounts[index].Destination))
		if base == "" {
			base = "data"
		}
		name := base
		for n := 2; used[name]; n++ {
			suffix := "-" + strconv.Itoa(n)
			name = strings.TrimRight(base[:min(len(base), 40-len(suffix))], "-") + suffix
		}
		used[name] = true
		names = append(names, name)
	}
	return names
}

// reportOtherMounts reports every mount that is not application data.
func (o *composeService) reportOtherMounts() {
	for _, mt := range o.container.Mounts {
		switch {
		case strings.HasSuffix(mt.Source, "docker.sock") || strings.HasSuffix(mt.Destination, "docker.sock"):
			o.p.refuse("refused_docker_socket", o.field+".mount "+mt.Destination, mt.Source, "the Docker socket is never mounted into an own application", "mountPath", mt.Destination, "service", o.service)
		case mt.Type == "tmpfs":
			o.p.row("tmpfs_mount_dropped", o.field+".mount "+mt.Destination, RowChanged, "tmpfs", "dropped", "own applications keep no tmpfs mounts", "mountPath", mt.Destination, "service", o.service)
		case mt.Type == "bind" && !mt.RW && (mt.Source == "/etc/localtime" || mt.Source == "/etc/timezone"):
			o.p.row("timezone_mount_dropped", o.field+".mount "+mt.Destination, RowChanged, mt.Source, "dropped", "set the TZ environment variable for the time zone", "mountPath", mt.Destination, "source", mt.Source, "service", o.service)
		case mt.Type == "bind" && (mt.Source == "/" || !contract.AdoptableBindSource(mt.Source)):
			o.p.refuse("refused_bind_outside_data_roots", o.field+".mount "+mt.Destination, mt.Source, "a bind mount outside "+strings.Join(contract.AdoptedDataRoots, ", ")+" is not admitted", "mountPath", mt.Destination, "source", mt.Source, "dataRoots", strings.Join(contract.AdoptedDataRoots, ","), "service", o.service)
		case mt.Type == "bind" || mt.Type == "volume":
		default:
			o.p.refuse("refused_mount_type", o.field+".mount "+mt.Destination, mt.Type, "unsupported mount type", "mountPath", mt.Destination, "type", mt.Type, "service", o.service)
		}
	}
}

// keepData copies one data mount into the named volume name of the service; an
// empty name is the one volume of a v3 service.
func (o *composeService) keepData(index int, name string) {
	mt := o.container.Mounts[index]
	source := nativehost.OwnAdoptionMount{Type: mt.Type, Source: mt.Source}
	ref := "bind:" + mt.Source
	if mt.Type == "volume" {
		source.Source, ref = mt.Name, "volume:"+mt.Name
	}
	data := AdoptionData{Service: o.service, Name: name, Source: ref, MountPath: mt.Destination}
	if name == "" {
		o.member.dataRef = ref
		o.svc.Volume = &contract.Volume{MountPath: mt.Destination}
	} else {
		// Each mount gets its own copy, so storage two mounts share, also one
		// directory inside the other, would silently become diverging copies.
		for _, used := range slices.Sorted(maps.Keys(o.dataUsers)) {
			if used == ref || strings.HasPrefix(used, ref+"/") || strings.HasPrefix(ref, used+"/") {
				o.p.refuse("refused_shared_data_mount", data.field(), ref, "service "+o.dataUsers[used]+" already keeps this data; own applications share no storage between mounts", "source", ref, "mountPath", mt.Destination, "service", o.service)
				return
			}
		}
		o.dataUsers[ref] = o.service
		o.member.data = append(o.member.data, AdoptionOriginalData{Name: name, Source: ref})
		o.svc.Volumes = append(o.svc.Volumes, contract.NamedVolume{Name: name, MountPath: mt.Destination})
	}
	o.p.serviceSources[data.key()] = source
	reason := "copied into the service's named volume; the original stays untouched"
	if !mt.RW {
		reason += "; the mount becomes writable"
	}
	o.p.row("volume_copied_checksummed", strings.Replace(data.field(), o.service, o.field, 1), RowKept, ref+" at "+mt.Destination, "named volume at "+mt.Destination, reason, "source", ref, "mountPath", mt.Destination, "madeWritable", strconv.FormatBool(!mt.RW), "service", o.service)
	o.p.result.ServiceData = append(o.p.result.ServiceData, data)
}

// observeEnvironment moves every value the container adds to its image into
// custody and keeps the empty ones.
func (o *composeService) observeEnvironment(allEmptyEnv map[string]bool) {
	environment := o.splitEnvironment(allEmptyEnv)
	if len(environment) > 64 || len(o.member.secrets) > 64 {
		o.p.refuse("refused_environment_count", o.field+".environment", strconv.Itoa(len(environment))+" variables, "+strconv.Itoa(len(o.member.secrets))+" secrets", "at most 64 environment variables and 64 secrets per service", "variables", strconv.Itoa(len(environment)), "secrets", strconv.Itoa(len(o.member.secrets)), "limit", "64", "service", o.service)
	}
	if len(environment) != 0 {
		o.svc.Environment = environment
		keys := make([]string, 0, len(environment))
		for key := range environment {
			keys = append(keys, key)
		}
		sort.Strings(keys)
		o.p.row("environment_empty_kept", o.field+".environment", RowKept, strings.Join(keys, ","), "empty values", "", "names", strings.Join(keys, ","), "service", o.service)
	}
	if len(o.member.secrets) != 0 {
		o.referenceSecrets()
	}
}

// splitEnvironment returns the empty variables; values go to member and plan
// secrets.
func (o *composeService) splitEnvironment(allEmptyEnv map[string]bool) map[string]string {
	imageEnv := map[string]bool{}
	for _, entry := range o.image.Config.Env {
		imageEnv[entry] = true
	}
	environment := map[string]string{}
	for _, entry := range o.container.Config.Env {
		if imageEnv[entry] {
			continue
		}
		key, value, found := strings.Cut(entry, "=")
		if !found || !envName.MatchString(key) || len(key) > 128 {
			o.p.refuse("refused_environment_entry", o.field+".environment", "an entry without a valid NAME=value form", "an environment entry without a valid name is not admitted", "service", o.service)
			continue
		}
		if strings.ContainsAny(value, "\x00\r\n") {
			o.p.refuse("refused_multiline_environment", o.field+".environment "+key, "", "a multi-line environment value is not admitted", "name", key, "service", o.service)
			continue
		}
		if value == "" {
			environment[key] = ""
			o.member.emptyEnv[key] = true
			allEmptyEnv[contract.SecretSlotKey(o.service, key)] = true
			continue
		}
		if len(value) > 8192 {
			o.p.refuse("refused_environment_value_size", o.field+".environment "+key, "", "an environment value is limited to 8192 bytes", "name", key, "limitBytes", "8192", "service", o.service)
			continue
		}
		o.member.secrets[key] = value
		slot := contract.SecretSlotKey(o.service, key)
		o.p.secrets[slot] = value
	}
	return environment
}

func (o *composeService) referenceSecrets() {
	name := o.p.result.Name
	o.svc.SecretRefs = map[string]string{}
	hiddenKeys := make([]string, 0, len(o.member.secrets))
	for key := range o.member.secrets {
		slot := contract.SecretSlotKey(o.service, key)
		o.svc.SecretRefs[key] = "secret://own-" + name + "/" + o.service + "/" + key
		hiddenKeys = append(hiddenKeys, key)
		o.p.result.HiddenKeys = append(o.p.result.HiddenKeys, slot)
		if secretKey.MatchString(strings.ToUpper(key)) {
			o.p.result.SecretKeys = append(o.p.result.SecretKeys, slot)
		}
	}
	sort.Strings(hiddenKeys)
	o.p.row("environment_values_to_custody", o.field+".environment-values", RowChanged, strings.Join(hiddenKeys, ","), "secretRefs", "every value moves into encrypted node custody (0600, application-scoped); plans, logs and receipts carry names only and values never leave the node", "names", strings.Join(hiddenKeys, ","), "service", o.service)
}

func (o *composeService) observePorts() {
	for spec := range o.container.Config.ExposedPorts {
		if port, proto, ok := parsePortSpec(spec); ok && proto == "tcp" {
			o.member.tcp[port] = true
		}
	}
	for spec, list := range o.container.HostConfig.PortBindings {
		port, proto, ok := parsePortSpec(spec)
		if !ok {
			continue
		}
		if proto == "tcp" {
			o.member.tcp[port] = true
		}
		for _, b := range list {
			o.member.bindings = append(o.member.bindings, portBinding{spec: spec, ip: b.HostIP, host: b.HostPort, port: port, proto: proto})
			if proto == "tcp" {
				o.member.published[port] = true
			}
		}
	}
	sort.Slice(o.member.bindings, func(i, j int) bool {
		return o.member.bindings[i].spec+o.member.bindings[i].ip+o.member.bindings[i].host < o.member.bindings[j].spec+o.member.bindings[j].ip+o.member.bindings[j].host
	})
	for _, b := range o.member.bindings {
		address := b.ip
		if address == "" {
			address = "*"
		}
		observed := address + ":" + b.host + "->" + b.spec
		o.p.row("port_dropped_v3_project", o.field+".port "+b.spec, RowChanged, observed, "dropped (routed via https://own-<name>.<domain>)", o.version+" projects keep all services on an isolated private network without host port bindings", "binding", observed, "service", o.service)
	}
}

func (o *composeService) observeResources() {
	memory := o.req.MemoryMiB
	observedMemory := "unlimited"
	if o.container.HostConfig.Memory > 0 {
		observedMemory = strconv.FormatInt(o.container.HostConfig.Memory>>20, 10) + " MiB"
		if memory == 0 {
			memory = int(o.container.HostConfig.Memory >> 20)
		}
	}
	if memory == 0 {
		memory = adoptedDefaultMemoryMiB
	}
	memory = min(max(memory, 64), 8192)
	cpus := o.req.CPUs
	observedCPUs := "unlimited"
	if o.container.HostConfig.NanoCpus > 0 {
		observedCPUs = strconv.FormatFloat(float64(o.container.HostConfig.NanoCpus)/1e9, 'f', -1, 64)
		if cpus == 0 {
			cpus = float64(o.container.HostConfig.NanoCpus) / 1e9
		}
	}
	if cpus == 0 {
		cpus = adoptedDefaultCPUs
	}
	cpus = min(max(cpus, 0.1), 4)
	o.svc.Resources = contract.Resources{MemoryMiB: memory, CPUs: cpus}
	limits := strconv.Itoa(memory) + " MiB, " + strconv.FormatFloat(cpus, 'f', -1, 64) + " CPUs"
	if observedMemory+", "+observedCPUs+" CPUs" != limits {
		o.p.row("resources_bounded", o.field+".resources", RowChanged, observedMemory+", "+observedCPUs+" CPUs", limits, "own applications are bounded (64..8192 MiB, 0.1..4 CPUs); set --memory-mib and --cpus to choose", "memoryMiB", strconv.Itoa(memory), "cpus", strconv.FormatFloat(cpus, 'f', -1, 64), "service", o.service)
	}
}
