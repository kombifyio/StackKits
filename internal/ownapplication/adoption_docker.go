package ownapplication

import (
	"encoding/json"
	"net/netip"
	"sort"
	"strconv"
	"strings"
)

type observedContainer struct {
	ID     string `json:"Id"`
	Name   string `json:"Name"`
	Image  string `json:"Image"`
	Config struct {
		Image        string                     `json:"Image"`
		Env          []string                   `json:"Env"`
		Cmd          []string                   `json:"Cmd"`
		Entrypoint   []string                   `json:"Entrypoint"`
		User         string                     `json:"User"`
		Labels       map[string]string          `json:"Labels"`
		WorkingDir   string                     `json:"WorkingDir"`
		ExposedPorts map[string]json.RawMessage `json:"ExposedPorts"`
		Healthcheck  json.RawMessage            `json:"Healthcheck"`
	} `json:"Config"`
	HostConfig struct {
		AutoRemove     bool              `json:"AutoRemove"`
		NetworkMode    string            `json:"NetworkMode"`
		Privileged     bool              `json:"Privileged"`
		CapAdd         []string          `json:"CapAdd"`
		Devices        []json.RawMessage `json:"Devices"`
		DeviceRequests []json.RawMessage `json:"DeviceRequests"`
		PortBindings   map[string][]struct {
			HostIP   string `json:"HostIp"`
			HostPort string `json:"HostPort"`
		} `json:"PortBindings"`
		RestartPolicy struct {
			Name              string `json:"Name"`
			MaximumRetryCount int    `json:"MaximumRetryCount"`
		} `json:"RestartPolicy"`
		Memory         int64             `json:"Memory"`
		NanoCpus       int64             `json:"NanoCpus"`
		PidMode        string            `json:"PidMode"`
		IpcMode        string            `json:"IpcMode"`
		UTSMode        string            `json:"UTSMode"`
		SecurityOpt    []string          `json:"SecurityOpt"`
		VolumesFrom    []string          `json:"VolumesFrom"`
		Tmpfs          map[string]string `json:"Tmpfs"`
		ReadonlyRootfs bool              `json:"ReadonlyRootfs"`
		ExtraHosts     []string          `json:"ExtraHosts"`
		DNS            []string          `json:"Dns"`
		Sysctls        map[string]string `json:"Sysctls"`
		Runtime        string            `json:"Runtime"`
		Links          []string          `json:"Links"`
		UsernsMode     string            `json:"UsernsMode"`
		CgroupnsMode   string            `json:"CgroupnsMode"`
		GroupAdd       []string          `json:"GroupAdd"`
		Ulimits        []json.RawMessage `json:"Ulimits"`
		CapDrop        []string          `json:"CapDrop"`
	} `json:"HostConfig"`
	Mounts []struct {
		Type        string `json:"Type"`
		Name        string `json:"Name"`
		Source      string `json:"Source"`
		Destination string `json:"Destination"`
		RW          bool   `json:"RW"`
	} `json:"Mounts"`
	NetworkSettings struct {
		Networks map[string]struct {
			IPAddress string `json:"IPAddress"`
		} `json:"Networks"`
	} `json:"NetworkSettings"`
	State struct {
		Running bool   `json:"Running"`
		Status  string `json:"Status"`
	} `json:"State"`
}

type observedImage struct {
	ID          string   `json:"Id"`
	RepoTags    []string `json:"RepoTags"`
	RepoDigests []string `json:"RepoDigests"`
	Config      struct {
		Env         []string                   `json:"Env"`
		Cmd         []string                   `json:"Cmd"`
		Entrypoint  []string                   `json:"Entrypoint"`
		User        string                     `json:"User"`
		Volumes     map[string]json.RawMessage `json:"Volumes"`
		Healthcheck json.RawMessage            `json:"Healthcheck"`
	} `json:"Config"`
}

// restartCode names the restart row: a firewalled application is started by
// its host firewall watcher, every other one restarts unless stopped.
func restartCode(policy string) string {
	if policy == "no" {
		return "restart_by_firewall_watcher"
	}
	return "restart_unless_stopped"
}

// sourceImageRef returns the original upstream image reference (for example
// ghcr.io/org/app:1.2.3) so update and CVE evaluation can query the upstream
// registry instead of failing on a local sha256 image ID.
func sourceImageRef(configured string, repoTags []string) string {
	ref := strings.TrimSpace(configured)
	if ref != "" && !bareImageIDPattern.MatchString(ref) && len(ref) <= 512 && !strings.ContainsAny(ref, "\x00\r\n") {
		return ref
	}
	for _, candidate := range repoTags {
		tag := strings.TrimSpace(candidate)
		if tag == "" || tag == "<none>:<none>" || bareImageIDPattern.MatchString(tag) || len(tag) > 512 || strings.ContainsAny(tag, "\x00\r\n") {
			continue
		}
		return tag
	}
	return ""
}

func restartPolicy(c observedContainer) string {
	policy := c.HostConfig.RestartPolicy.Name
	if policy == "" {
		return "no"
	}
	if policy == "on-failure" && c.HostConfig.RestartPolicy.MaximumRetryCount > 0 {
		return policy + ":" + strconv.Itoa(c.HostConfig.RestartPolicy.MaximumRetryCount)
	}
	return policy
}

// pinnedImage returns the registry reference pinned by the digest the
// original runs, preferring the repository the container names.
func pinnedImage(configured string, repoDigests []string) (string, string) {
	want := normalizeRepository(configured)
	chosen := ""
	for _, candidate := range repoDigests {
		repository, digest, ok := strings.Cut(candidate, "@")
		if !ok || !strings.HasPrefix(digest, "sha256:") {
			continue
		}
		pinned := normalizeRepository(repository) + "@" + digest
		if normalizeRepository(repository) == want {
			return pinned, digest
		}
		if chosen == "" {
			chosen = pinned
		}
	}
	if chosen == "" {
		return "", ""
	}
	_, digest, _ := strings.Cut(chosen, "@")
	return chosen, digest
}

// normalizeRepository spells a Docker reference as registry/repository
// without tag or digest: nginx is docker.io/library/nginx.
func normalizeRepository(reference string) string {
	reference, _, _ = strings.Cut(reference, "@")
	if slash, colon := strings.LastIndex(reference, "/"), strings.LastIndex(reference, ":"); colon > slash {
		reference = reference[:colon]
	}
	first, rest, found := strings.Cut(reference, "/")
	switch {
	case !found:
		return "docker.io/library/" + reference
	case !strings.ContainsAny(first, ".:") && first != "localhost":
		return "docker.io/" + reference
	case first == "index.docker.io" || first == "registry-1.docker.io":
		return "docker.io/" + rest
	}
	return reference
}

func parsePortSpec(spec string) (int, string, bool) {
	port, proto, found := strings.Cut(spec, "/")
	if !found {
		proto = "tcp"
	}
	n, err := strconv.Atoi(port)
	if err != nil || n < 1 || n > 65535 || (proto != "tcp" && proto != "udp") {
		return 0, "", false
	}
	return n, proto, true
}

func sortedPorts(ports map[int]bool) []int {
	list := make([]int, 0, len(ports))
	for port := range ports {
		list = append(list, port)
	}
	sort.Ints(list)
	return list
}

func joinPorts(ports []int) string {
	parts := make([]string, 0, len(ports))
	for _, port := range ports {
		parts = append(parts, strconv.Itoa(port))
	}
	return strings.Join(parts, ",")
}

func isIPv4(value string) bool {
	ip, err := netip.ParseAddr(value)
	return err == nil && ip.Is4()
}

// portBinding is one observed host binding of a container port.
type portBinding struct {
	spec  string
	ip    string
	host  string
	port  int
	proto string
}

// hasIPv4Twin reports whether the same container port is also bound on IPv4
// (or every address) at the same host port, so its IPv6 twin adds nothing.
func hasIPv4Twin(bindings []portBinding, spec, host string) bool {
	for _, b := range bindings {
		if b.spec == spec && b.host == host && (b.ip == "" || isIPv4(b.ip)) {
			return true
		}
	}
	return false
}
