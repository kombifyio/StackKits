package hostpreflight

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/netip"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/kombifyio/stackkits/internal/localevidence"
)

var (
	dockerObjectID = regexp.MustCompile(`^[a-f0-9]{12,64}$`)
	composeProject = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,62}$`)
	composeService = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9._-]{0,62}$`)
)

type hostPortBinding struct {
	HostIP   string `json:"HostIp"`
	HostPort string `json:"HostPort"`
}

type inspectedRuntimeContainer struct {
	ID     string `json:"Id"`
	Name   string `json:"Name"`
	Image  string `json:"Image"`
	Mounts []struct {
		Type        string `json:"Type"`
		Name        string `json:"Name"`
		Source      string `json:"Source"`
		Destination string `json:"Destination"`
	} `json:"Mounts"`
	Config struct {
		Labels map[string]string `json:"Labels"`
		User   string            `json:"User"`
	} `json:"Config"`
	HostConfig struct {
		PortBindings map[string][]hostPortBinding `json:"PortBindings"`
	} `json:"HostConfig"`
	NetworkSettings struct {
		Ports map[string][]hostPortBinding `json:"Ports"`
	} `json:"NetworkSettings"`
	State struct {
		Running bool `json:"Running"`
	} `json:"State"`
}

func inspectHostContainers(ctx context.Context, workspace string) ([]inspectedRuntimeContainer, bool) {
	ids, ok := boundedProbeOutput(ctx, workspace, "docker", "ps", "--all", "--quiet", "--no-trunc")
	if !ok {
		return nil, false
	}
	fields := strings.Fields(string(ids))
	if len(fields) == 0 {
		return []inspectedRuntimeContainer{}, true
	}
	if len(fields) > 4096 {
		return nil, false
	}
	for _, id := range fields {
		if !dockerObjectID.MatchString(id) {
			return nil, false
		}
	}
	containers := make([]inspectedRuntimeContainer, 0, len(fields))
	for start := 0; start < len(fields); start += 32 {
		end := start + 32
		if end > len(fields) {
			end = len(fields)
		}
		data, ok := boundedProbeOutput(ctx, workspace, "docker", append([]string{"inspect"}, fields[start:end]...)...)
		var batch []inspectedRuntimeContainer
		if !ok || json.Unmarshal(data, &batch) != nil || len(batch) != end-start {
			return nil, false
		}
		containers = append(containers, batch...)
	}
	return containers, true
}

func containerBindingOverlaps(container inspectedRuntimeContainer, listener ListenerRequirement) bool {
	wanted, err := netip.ParseAddr(listener.BindAddress)
	if err != nil {
		return true
	}
	for _, publications := range []map[string][]hostPortBinding{container.HostConfig.PortBindings, container.NetworkSettings.Ports} {
		for target, bindings := range publications {
			if !strings.HasSuffix(target, "/"+listener.Transport) {
				continue
			}
			for _, binding := range bindings {
				if binding.HostPort != strconv.Itoa(listener.Port) {
					continue
				}
				address := binding.HostIP
				if address == "" {
					address = "0.0.0.0"
				}
				bound, err := netip.ParseAddr(address)
				if err != nil {
					return true
				}
				bound, wanted = bound.Unmap(), wanted.Unmap()
				if bound == wanted || (bound.Is4() == wanted.Is4() && (bound.IsUnspecified() || wanted.IsUnspecified())) || bound == netip.IPv6Unspecified() || wanted == netip.IPv6Unspecified() {
					return true
				}
			}
		}
	}
	return false
}

// coreRuntimeDirectories lists the private per-kit core runtime directories this
// workspace has rendered — `.stackkit/runtime/cloud-core-standalone` for a standalone Cloud kit,
// `.stackkit/runtime/basement-core` for Basement, and whatever a later kit core
// renders under the same root. The set is read from disk rather than named, so a
// new kit core is admitted without editing this file; that is deliberate, because
// naming one core here is what previously blocked every other kit's second Apply.
// Application bundles under `.stackkit/runtime/applications/<name>` are not core
// runtimes and are deliberately excluded: `applications` itself holds no
// compose.yaml, so it never matches.
func coreRuntimeDirectories(root string) []string {
	entries, err := os.ReadDir(filepath.Join(root, ".stackkit", "runtime"))
	if err != nil {
		return nil
	}
	directories := make([]string, 0, len(entries))
	for _, entry := range entries {
		// ReadDir reports symlinks as links rather than directories, so a
		// symlinked runtime directory is skipped instead of followed.
		if !entry.IsDir() {
			continue
		}
		directory := filepath.Join(root, ".stackkit", "runtime", entry.Name())
		info, err := os.Lstat(filepath.Join(directory, "compose.yaml"))
		if err != nil || !info.Mode().IsRegular() {
			continue
		}
		directories = append(directories, directory)
	}
	return directories
}

// PriorCore is the core one signed Apply ran: its definition, the directory
// under .stackkit/runtime and the Compose project.
type PriorCore struct {
	ComposePath, Runtime, Project string
}

// withPriorCoreMissingItsCompose adds the directory of the prior core when an
// interrupted Apply removed its Compose file and did not write it again. Only
// the signed definition can prove a container of such a directory.
func withPriorCoreMissingItsCompose(root string, prior PriorCore, directories []string) []string {
	directory := filepath.Join(root, ".stackkit", "runtime", prior.Runtime)
	if !isKitCoreRuntimeDirectory(root, directory) || slices.Contains(directories, directory) {
		return directories
	}
	if info, err := os.Lstat(directory); err != nil || !info.IsDir() {
		return directories
	}
	if _, err := os.Lstat(filepath.Join(directory, "compose.yaml")); errors.Is(err, os.ErrNotExist) {
		return append(directories, directory)
	}
	return directories
}

// currentWorkspaceOwnsPort admits an occupied listener only when Docker proves
// that a Compose definition rendered into this workspace created the running
// container and published that port. Ownership is derived from the container's
// own Compose labels and then re-verified against the workspace's Compose file,
// so no kit, project or service name is hard-coded. Any missing, foreign, stale,
// or unparseable evidence remains false and therefore fail-closed.
func currentWorkspaceOwnsPort(ctx context.Context, workspace string, port int) bool {
	return currentWorkspaceOwnsListener(ctx, workspace, ListenerRequirement{Transport: "tcp", BindAddress: "0.0.0.0", Port: port})
}

func currentWorkspaceOwnsListener(ctx context.Context, workspace string, listener ListenerRequirement) bool {
	return currentWorkspaceOwnsListenerWithPriorCore(ctx, workspace, listener, PriorCore{})
}

func currentWorkspaceOwnsListenerWithPriorCore(ctx context.Context, workspace string, listener ListenerRequirement, prior PriorCore) bool {
	return currentWorkspaceOwnsListenerWithStoppedIntent(ctx, workspace, listener, prior, false)
}

func currentWorkspaceOwnsListenerWithStoppedIntent(ctx context.Context, workspace string, listener ListenerRequirement, prior PriorCore, allowStopped bool) bool {
	port := listener.Port
	root, err := filepath.Abs(strings.TrimSpace(workspace))
	if err != nil || root == "" || port < 1 || port > 65535 {
		return false
	}
	var container inspectedRuntimeContainer
	if allowStopped {
		// Docker's publish filter omits stopped containers, whose host-side
		// port intent remains in HostConfig. Use the same complete inventory
		// as listener admission and require exactly one overlapping intent.
		containers, observed := inspectHostContainers(ctx, root)
		if !observed {
			return false
		}
		matches := 0
		for _, candidate := range containers {
			if containerBindingOverlaps(candidate, listener) {
				container = candidate
				matches++
			}
		}
		if matches != 1 {
			return false
		}
	} else {
		ids, ok := boundedDockerOutput(ctx, root, nil, "ps", "--filter", "publish="+strconv.Itoa(port), "--format", "{{.ID}}")
		if !ok {
			return false
		}
		fields := strings.Fields(string(ids))
		if len(fields) != 1 || !dockerObjectID.MatchString(fields[0]) {
			return false
		}
		raw, ok := boundedDockerOutput(ctx, root, nil, "inspect", fields[0])
		if !ok {
			return false
		}
		var containers []inspectedRuntimeContainer
		if json.Unmarshal(raw, &containers) != nil || len(containers) != 1 {
			return false
		}
		container = containers[0]
	}
	owned, _ := verifyContainerListener(ctx, root, listener, container, prior, allowStopped, nil)
	return owned
}

// Only an exact publication and a verified current or admitted prior Compose
// definition authorize reuse. A refusal describes which evidence failed.
func verifyContainerListener(
	ctx context.Context,
	workspace string,
	listener ListenerRequirement,
	container inspectedRuntimeContainer,
	prior PriorCore,
	allowStopped bool,
	cache *composeHashCache,
) (bool, PortRefusalReason) {
	port := listener.Port
	root, err := filepath.Abs(strings.TrimSpace(workspace))
	if err != nil || root == "" || port < 1 || port > 65535 {
		return false, invalidListener
	}
	directories := coreRuntimeDirectories(root)
	if prior.ComposePath != "" {
		directories = withPriorCoreMissingItsCompose(root, prior, directories)
	}
	if len(directories) == 0 {
		return false, runtimeMissing
	}
	if !container.State.Running && !allowStopped {
		return false, stoppedWithSocket
	}
	labels := container.Config.Labels
	project := labels["com.docker.compose.project"]
	service := labels["com.docker.compose.service"]
	if !composeProject.MatchString(project) || !composeService.MatchString(service) {
		return false, composeLabelsInvalid
	}
	runtimeDir, overlay, ok := claimedRuntimeDirectory(root, project, service, labels, directories)
	if !ok {
		return false, runtimeDiffers
	}
	// The labels above are the container's own claim. Recomputing the hash from
	// this workspace's Compose file for the claimed service is what turns that
	// claim into proof: a container that did not come from this definition
	// cannot reproduce its config hash.
	compose := filepath.Join(runtimeDir, "compose.yaml")
	claimed := labels["com.docker.compose.config-hash"]
	if !isLowerHex64(claimed) {
		return false, composeHashInvalid
	}
	// Only the core's own project, running as root, can be that server.
	rootServer := service == "stackkit-server" && container.Config.User == rootServerUser &&
		isKitCoreRuntimeDirectory(root, runtimeDir) && project == "stackkit-"+filepath.Base(runtimeDir)
	expectedHash, ok := runtimeConfigHashCached(ctx, root, runtimeDir, compose, overlay, project, service, false, cache)
	if (!ok || claimed != expectedHash) && (!rootServer || !startedAsRootBeforeHandBack(ctx, root, runtimeDir, compose, project, claimed, false)) {
		if !isKitCoreRuntimeDirectory(root, runtimeDir) || !filepath.IsAbs(prior.ComposePath) ||
			filepath.Base(runtimeDir) != prior.Runtime || project != prior.Project {
			if !ok {
				return false, composeUnavailable
			}
			return false, composeDiffers
		}
		if cache == nil {
			cache = newComposeHashCache()
		}
		expectedHash, ok = runtimeConfigHashCached(ctx, root, runtimeDir, prior.ComposePath, overlay, project, service, true, cache)
		if (!ok || claimed != expectedHash) && (!rootServer || !startedAsRootBeforeHandBack(ctx, root, runtimeDir, prior.ComposePath, project, claimed, true)) {
			if !ok {
				return false, priorComposeUnavailable
			}
			return false, priorComposeDiffers
		}
		// The hash above is a label anybody can copy. Docker itself says which
		// image runs, which of its ports is published and what is mounted.
		if !cache.runsPriorService(ctx, root, runtimeDir, prior.ComposePath, overlay, project, service, listener, container) {
			return false, priorComposeDiffers
		}
	}
	if !publishesHostListener(container, listener) {
		return false, publicationDiffers
	}
	return true, ""
}

var kitCoreRuntimes = []string{"basement-core", "cloud-core-standalone", "cloud-core-joined"}

const rootServerUser = "0:0"

// startedAsRootBeforeHandBack recognises the core's own stackkit-server that a
// first root Apply started as root before the installer gave the workspace to
// its account (platform-nx6wbo). The server account is part of the config hash
// and is read from the custody owner, so that hand-back alone made the running
// server look foreign and refused the very Apply that repairs it. Everything
// else in the definition must still reproduce the container's hash.
func startedAsRootBeforeHandBack(ctx context.Context, root, runtimeDir, composePath, project, claimed string, projectDirectory bool) bool {
	hash, ok := runtimeConfigHashWithFile(ctx, root, runtimeDir, composePath, project, "stackkit-server", projectDirectory, localevidence.StackKitServerUserEnv+"="+rootServerUser)
	return ok && hash == claimed
}

// isKitCoreRuntimeDirectory reports whether runtimeDir is the runtime of a
// kit core whose prior Compose a signed source holds: the Basement core, the
// Cloud standalone core or the joined Cloud core of a Modern Homelab.
func isKitCoreRuntimeDirectory(root, runtimeDir string) bool {
	for _, core := range kitCoreRuntimes {
		if runtimeDir == filepath.Join(root, ".stackkit", "runtime", core) {
			return true
		}
	}
	return false
}

// publishesHostPort proves the container publishes exactly this host port on a
// host-wide address. PortBindings is keyed by CONTAINER port, so the host port
// has to be read out of the binding rather than used as the lookup key —
// matching on the key only happens to work while a service maps a port onto
// itself, and fails closed the moment one does not.
func publishesHostPort(container inspectedRuntimeContainer, port int) bool {
	return publishesHostListener(container, ListenerRequirement{Transport: "tcp", BindAddress: "0.0.0.0", Port: port})
}

func publishesHostListener(container inspectedRuntimeContainer, listener ListenerRequirement) bool {
	wanted := strconv.Itoa(listener.Port)
	address, err := netip.ParseAddr(listener.BindAddress)
	if err != nil {
		return false
	}
	matches := 0
	for containerPort, bindings := range container.HostConfig.PortBindings {
		if !strings.HasSuffix(containerPort, "/"+listener.Transport) {
			continue
		}
		for _, binding := range bindings {
			if binding.HostPort != wanted {
				continue
			}
			hostIP := binding.HostIP
			if hostIP == "" {
				hostIP = "0.0.0.0"
			}
			bound, err := netip.ParseAddr(hostIP)
			if err != nil {
				return false
			}
			// Ownership of another address or protocol cannot admit this bind.
			if bound.Unmap() == address.Unmap() {
				matches++
			}
		}
	}
	return matches == 1
}

// claimedRuntimeDirectory binds the container to one of this workspace's own
// core runtime directories. Both the working directory and the Compose file path
// must match, so a container started from an identically named project outside
// this workspace is rejected.
//
// The address change of a Cloud Kit home starts its two session consumers,
// TinyAuth and the Hub, from the core's Compose file plus the session overlay
// beside it (nativehost.CloudSessionRuntime.Activate). Compose records both
// files on those two containers, so exactly that pair is admitted for exactly
// those two services, and the overlay path is returned for the hash proof.
func claimedRuntimeDirectory(root, project, service string, labels map[string]string, directories []string) (string, string, bool) {
	workingDir := filepath.Clean(labels["com.docker.compose.project.working_dir"])
	raw := labels["com.docker.compose.project.config_files"]
	configFiles := filepath.Clean(raw)
	for _, directory := range directories {
		if workingDir != directory {
			continue
		}
		compose := filepath.Join(directory, "compose.yaml")
		if configFiles == compose {
			return directory, "", true
		}
		overlay := filepath.Join(root, filepath.FromSlash(localevidence.CloudSessionOverlayPath))
		if filepath.Dir(overlay) != directory || project != "stackkit-"+filepath.Base(directory) ||
			(service != "tinyauth" && service != "hub") || raw != compose+","+overlay {
			continue
		}
		// A symlinked or missing overlay proves nothing about this workspace.
		if info, err := os.Lstat(overlay); err == nil && info.Mode().IsRegular() {
			return directory, overlay, true
		}
	}
	return "", "", false
}

type composeHashCacheKey struct {
	runtimeDir       string
	composePath      string
	overlayPath      string
	project          string
	projectDirectory bool
}

type composeHashCacheEntry struct {
	ok          bool
	resolved    []byte
	environment []string
	hashes      map[string]string
}

type composeHashCache struct {
	entries map[composeHashCacheKey]*composeHashCacheEntry
}

func newComposeHashCache() *composeHashCache {
	return &composeHashCache{entries: map[composeHashCacheKey]*composeHashCacheEntry{}}
}

func runtimeConfigHashCached(
	ctx context.Context,
	root, runtimeDir, composePath, overlayPath, project, service string,
	projectDirectory bool,
	cache *composeHashCache,
) (string, bool) {
	if cache == nil && overlayPath == "" {
		return runtimeConfigHashWithFile(ctx, root, runtimeDir, composePath, project, service, projectDirectory)
	}
	if cache == nil {
		cache = newComposeHashCache()
	}
	key := composeHashCacheKey{
		runtimeDir:       runtimeDir,
		composePath:      composePath,
		overlayPath:      overlayPath,
		project:          project,
		projectDirectory: projectDirectory,
	}
	entry, loaded := cache.entries[key]
	if !loaded {
		entry = &composeHashCacheEntry{hashes: map[string]string{}}
		cache.entries[key] = entry
		interpolation, err := localevidence.ComposeInterpolationEnvironment(root)
		if err != nil {
			return "", false
		}
		environment := append(os.Environ(), interpolation...)
		args := []string{"compose", "--project-name", project}
		if projectDirectory {
			args = append(args, "--project-directory", runtimeDir)
		}
		// Compose's config --hash does not resolve env_file the same way as up:
		// its hash can differ from the running container's config-hash label even
		// when both use this exact definition. Resolve the complete model once
		// per Compose file, then hash all services without persisting secrets.
		args = append(args, "-f", composePath)
		if overlayPath != "" {
			args = append(args, "-f", overlayPath)
		}
		args = append(args, "config")
		resolved, ok := boundedDockerOutput(ctx, runtimeDir, environment, args...)
		if !ok || len(resolved) == 0 {
			return "", false
		}
		entry.ok = true
		entry.resolved = resolved
		entry.environment = environment
		if rawAll, okAll := boundedDockerOutputWithInput(ctx, runtimeDir, environment, resolved,
			"compose", "--project-name", project, "-f", "-", "config", "--hash", "*"); okAll {
			for name, hash := range parseComposeServiceHashes(rawAll) {
				entry.hashes[name] = hash
			}
		}
	}
	if !entry.ok {
		return "", false
	}
	if hash, exists := entry.hashes[service]; exists {
		return hash, hash != ""
	}
	raw, ok := boundedDockerOutputWithInput(ctx, runtimeDir, entry.environment, entry.resolved,
		"compose", "--project-name", project, "-f", "-", "config", "--hash", service)
	hash, parsed := parseSingleComposeServiceHash(raw, service)
	if !ok || !parsed {
		entry.hashes[service] = ""
		return "", false
	}
	entry.hashes[service] = hash
	return hash, true
}

func isLowerHex64(value string) bool {
	if len(value) != 64 {
		return false
	}
	for _, ch := range value {
		if (ch < '0' || ch > '9') && (ch < 'a' || ch > 'f') {
			return false
		}
	}
	return true
}

func parseSingleComposeServiceHash(raw []byte, service string) (string, bool) {
	fields := strings.Fields(string(raw))
	if len(fields) != 2 || fields[0] != service || !isLowerHex64(fields[1]) {
		return "", false
	}
	return fields[1], true
}

func parseComposeServiceHashes(raw []byte) map[string]string {
	hashes := map[string]string{}
	for _, line := range strings.Split(string(raw), "\n") {
		fields := strings.Fields(line)
		if len(fields) != 2 || !composeService.MatchString(fields[0]) || !isLowerHex64(fields[1]) {
			continue
		}
		hashes[fields[0]] = fields[1]
	}
	return hashes
}

func runtimeConfigHashWithFile(ctx context.Context, root, runtimeDir, composePath, project, service string, projectDirectory bool, overrides ...string) (string, bool) {
	interpolation, err := localevidence.ComposeInterpolationEnvironment(root)
	if err != nil {
		return "", false
	}
	environment := append(append(os.Environ(), interpolation...), overrides...)
	args := []string{"compose", "--project-name", project}
	if projectDirectory {
		args = append(args, "--project-directory", runtimeDir)
	}
	// Compose's config --hash does not resolve env_file the same way as up:
	// its hash can differ from the running container's config-hash label even
	// when both use this exact definition. Resolve the complete model first,
	// then hash that model without persisting its secret environment values.
	args = append(args, "-f", composePath, "config")
	resolved, ok := boundedDockerOutput(ctx, runtimeDir, environment, args...)
	if !ok || len(resolved) == 0 {
		return "", false
	}
	raw, ok := boundedDockerOutputWithInput(ctx, runtimeDir, environment, resolved,
		"compose", "--project-name", project, "-f", "-", "config", "--hash", service)
	if !ok {
		return "", false
	}
	return parseSingleComposeServiceHash(raw, service)
}

func boundedDockerOutput(ctx context.Context, directory string, environment []string, args ...string) ([]byte, bool) {
	return boundedDockerOutputWithInput(ctx, directory, environment, nil, args...)
}

func boundedDockerOutputWithInput(ctx context.Context, directory string, environment []string, input []byte, args ...string) ([]byte, bool) {
	bounded, cancel := context.WithTimeout(ctx, probeTimeout)
	defer cancel()
	command := exec.CommandContext(bounded, "docker", args...) //nolint:gosec // fixed command plus validated Docker object/port data
	command.Dir = directory
	if environment != nil {
		command.Env = environment
	}
	if input != nil {
		command.Stdin = bytes.NewReader(input)
	}
	output, err := command.Output()
	return output, err == nil && len(output) <= 1<<20 && bounded.Err() == nil
}
