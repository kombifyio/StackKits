package hostpreflight

import (
	"context"
	"encoding/json"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"

	"gopkg.in/yaml.v3"
)

// priorService is what a resolved Compose definition says about one service and
// Docker can confirm about its container.
type priorService struct {
	Image string `yaml:"image"`
	Ports []struct {
		HostIP    string `yaml:"host_ip"`
		Target    int    `yaml:"target"`
		Published string `yaml:"published"`
		Protocol  string `yaml:"protocol"`
	} `yaml:"ports"`
	Volumes []struct {
		Type   string `yaml:"type"`
		Source string `yaml:"source"`
		Target string `yaml:"target"`
	} `yaml:"volumes"`
}

// runsPriorService compares the running container with the prior definition
// whose hash it carries: the same image, the listener published from the same
// port inside the container, and the same folders and volumes. Its definition
// was resolved for that hash.
func (c *composeHashCache) runsPriorService(ctx context.Context, root, runtimeDir, composePath, overlayPath, project, service string, listener ListenerRequirement, container inspectedRuntimeContainer) bool {
	entry := c.entries[composeHashCacheKey{runtimeDir: runtimeDir, composePath: composePath, overlayPath: overlayPath, project: project, projectDirectory: true}]
	if entry == nil || !entry.ok {
		return false
	}
	var document struct {
		Services map[string]priorService `yaml:"services"`
		Volumes  map[string]struct {
			Name string `yaml:"name"`
		} `yaml:"volumes"`
	}
	if yaml.Unmarshal(entry.resolved, &document) != nil {
		return false
	}
	definition, exists := document.Services[service]
	if !exists || definition.Image == "" || strings.HasPrefix(definition.Image, "-") {
		return false
	}
	image, ok := boundedDockerOutput(ctx, root, nil, "image", "inspect", "--format", "{{.Id}} {{json .Config}}", definition.Image)
	imageID, config, _ := strings.Cut(strings.TrimSpace(string(image)), " ")
	var imageConfig struct{ Volumes map[string]struct{} }
	if !ok || container.Image == "" || imageID != container.Image || json.Unmarshal([]byte(config), &imageConfig) != nil {
		return false
	}
	published := 0
	for _, port := range definition.Ports {
		if port.Published != strconv.Itoa(listener.Port) || port.Protocol != "" && port.Protocol != listener.Transport {
			continue
		}
		if len(container.HostConfig.PortBindings[strconv.Itoa(port.Target)+"/"+listener.Transport]) != 0 {
			published++
		}
	}
	if published == 0 || !publishesOnlyFrom(definition, listener, container) {
		return false
	}
	wanted := map[string]string{}
	for _, volume := range definition.Volumes {
		source := volume.Source
		switch volume.Type {
		case "bind":
			source = filepath.Clean(source)
		case "volume":
			if named := document.Volumes[source].Name; named != "" {
				source = named
			}
		case "tmpfs":
			source = ""
		default:
			continue
		}
		wanted[volume.Type+" "+filepath.Clean(volume.Target)] = source
	}
	for _, mount := range container.Mounts {
		source := mount.Name
		if mount.Type == "bind" {
			source = filepath.Clean(mount.Source)
		}
		key := mount.Type + " " + filepath.Clean(mount.Destination)
		expected, declared := wanted[key]
		if declared && expected == source {
			delete(wanted, key)
			continue
		}
		// The image itself may declare more volumes. Docker gives those a random
		// name; every other one was added by somebody.
		if _, own := imageConfig.Volumes[mount.Destination]; declared || !own || mount.Type != "volume" || !anonymousVolumeName.MatchString(mount.Name) {
			return false
		}
	}
	return len(wanted) == 0
}

var anonymousVolumeName = regexp.MustCompile(`^[0-9a-f]{64}$`)

// publishesOnlyFrom refuses a container that publishes the listener's port from
// another port inside than the definition names.
func publishesOnlyFrom(definition priorService, listener ListenerRequirement, container inspectedRuntimeContainer) bool {
	inside := map[string]bool{}
	for _, port := range definition.Ports {
		if port.Published == strconv.Itoa(listener.Port) && (port.Protocol == "" || port.Protocol == listener.Transport) {
			inside[strconv.Itoa(port.Target)+"/"+listener.Transport] = true
		}
	}
	for target, bindings := range container.HostConfig.PortBindings {
		if !strings.HasSuffix(target, "/"+listener.Transport) || inside[target] {
			continue
		}
		for _, binding := range bindings {
			if binding.HostPort == strconv.Itoa(listener.Port) {
				return false
			}
		}
	}
	return true
}
