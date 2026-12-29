package ownapplication

import (
	"slices"
	"sort"
	"strconv"
	"strings"

	contract "github.com/kombifyio/stackkits/contracts/ownapplication"
)

// splitEnvironment reads what the container sets beyond its image. Every value
// is hidden by default: it moves into application-scoped encrypted secret
// custody, and plans, logs and receipts carry only its name. An empty value
// has nothing to hide and is returned as a plain variable.
func (a *containerAdoption) splitEnvironment() map[string]string {
	p := a.p
	imageEnv := map[string]bool{}
	for _, entry := range a.image.Config.Env {
		imageEnv[entry] = true
	}
	environment := map[string]string{}
	for _, entry := range a.c.Config.Env {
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
	return environment
}

// keepEmptyEnvironment keeps the empty variables, within the admitted count.
func (a *containerAdoption) keepEmptyEnvironment(environment map[string]string) {
	p := a.p
	if len(environment) > 64 || len(p.secrets) > 64 {
		p.refuse("refused_environment_count", "environment", strconv.Itoa(len(environment))+" variables, "+strconv.Itoa(len(p.secrets))+" secrets", "at most 64 environment variables and 64 secrets", "variables", strconv.Itoa(len(environment)), "secrets", strconv.Itoa(len(p.secrets)), "limit", "64")
	}
	if len(environment) == 0 {
		return
	}
	a.app.Environment = environment
	keys := make([]string, 0, len(environment))
	for key := range environment {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	p.row("environment_empty_kept", "environment", RowKept, strings.Join(keys, ","), "empty values", "", "names", strings.Join(keys, ","))
}

// hideEnvironment names the variables whose values move into custody.
func (a *containerAdoption) hideEnvironment() {
	p := a.p
	if len(p.secrets) == 0 {
		return
	}
	for key := range p.secrets {
		p.result.HiddenKeys = append(p.result.HiddenKeys, key)
		if secretKey.MatchString(strings.ToUpper(key)) {
			p.result.SecretKeys = append(p.result.SecretKeys, key)
		}
	}
	sort.Strings(p.result.HiddenKeys)
	p.row("environment_values_to_custody", "environment-values", RowChanged, strings.Join(p.result.HiddenKeys, ","), "secretRefs", "every value moves into encrypted node custody (0600, application-scoped); plans, logs and receipts carry names only and values never leave the node", "names", strings.Join(p.result.HiddenKeys, ","))
}

// classifySecrets adds the names the request marks as credentials.
func (a *containerAdoption) classifySecrets(environment map[string]string) {
	p := a.p
	for _, key := range a.req.SecretEnv {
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
}

// collectPorts returns the container's TCP ports, those published on the host
// and every host binding in a stable order.
func (a *containerAdoption) collectPorts() (tcp, published map[int]bool, bindings []portBinding) {
	c := a.c
	tcp = map[int]bool{}
	published = map[int]bool{}
	for spec := range c.Config.ExposedPorts {
		if port, proto, ok := parsePortSpec(spec); ok && proto == "tcp" {
			tcp[port] = true
		}
	}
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
	return tcp, published, bindings
}

// routeHTTP selects the one routed HTTP port.
func (a *containerAdoption) routeHTTP(tcp, published map[int]bool) {
	p := a.p
	httpPort := a.req.HTTPPort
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
		a.app.HTTPPort = httpPort
		p.row("http_port_routed", "http-port", RowKept, joinPorts(candidates), strconv.Itoa(httpPort), "routed on https://own-<name>.<domain> behind Homelab sign-in; readiness needs HTTP 2xx/3xx on /", "port", strconv.Itoa(httpPort), "candidates", joinPorts(candidates))
	}
}

// decideOutbound keeps Internet access unless the original or the request has none.
func (a *containerAdoption) decideOutbound() {
	p := a.p
	outbound := a.c.HostConfig.NetworkMode != "none"
	switch {
	case !outbound:
		p.row("outbound_none_kept", "outbound-internet", RowKept, "none", "off", "")
	case a.req.NoOutbound:
		outbound = false
		p.row("outbound_turned_off", "outbound-internet", RowChanged, "on", "off", "--no-outbound: the application keeps no Internet access; its published ports stay, answering only connections made to it")
	default:
		p.row("outbound_kept_firewalled", "outbound-internet", RowKept, "on", "on", "public IPv4 only through the managed host firewall; no home, host or special-use destinations; IPv6 off")
	}
	if outbound {
		enabled := true
		a.app.OutboundInternet = &enabled
	}
	p.result.OutboundInternet = outbound
}

// keepPublishedPorts keeps the host ports LAN clients use.
func (a *containerAdoption) keepPublishedPorts(bindings []portBinding) {
	p, app := a.p, a.app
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
	if app.PublishedPorts != nil {
		p.result.PublishedPorts = app.PublishedPorts
	}
}

// describeRecreation names what changes because the container is rebuilt.
func (a *containerAdoption) describeRecreation() {
	p, c, app := a.p, a.c, a.app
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
	if len(c.Config.Healthcheck) != 0 && string(c.Config.Healthcheck) != "null" && string(c.Config.Healthcheck) != string(a.image.Config.Healthcheck) {
		p.row("healthcheck_from_image", "healthcheck", RowChanged, "container override", "image healthcheck", "own applications use the image's healthcheck and an HTTP readiness check")
	}
}

// boundResources limits the application: own applications are always bounded.
func (a *containerAdoption) boundResources() {
	p, c := a.p, a.c
	memory := a.req.MemoryMiB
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
	cpus := a.req.CPUs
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
	a.app.Resources = contract.Resources{MemoryMiB: memory, CPUs: cpus}
	limits := strconv.Itoa(memory) + " MiB, " + strconv.FormatFloat(cpus, 'f', -1, 64) + " CPUs"
	if observedMemory+", "+observedCPUs+" CPUs" != limits {
		p.row("resources_bounded", "resources", RowChanged, observedMemory+", "+observedCPUs+" CPUs", limits, "own applications are bounded (64..8192 MiB, 0.1..4 CPUs); set --memory-mib and --cpus to choose", "memoryMiB", strconv.Itoa(memory), "cpus", strconv.FormatFloat(cpus, 'f', -1, 64))
	}
}

// nameApplication takes the requested name or derives one from the container.
func (a *containerAdoption) nameApplication() {
	p := a.p
	name := a.req.Name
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
	a.app.Name = name
	p.result.Name = name
}

// referenceSecrets points every hidden variable at its custody entry.
func (a *containerAdoption) referenceSecrets() {
	p, app := a.p, a.app
	if len(p.secrets) == 0 {
		return
	}
	app.SecretRefs = map[string]string{}
	for key := range p.secrets {
		app.SecretRefs[key] = "secret://own-" + app.Name + "/" + key
	}
}
