package hostconformance

import (
	"context"
	"encoding/json"
	"fmt"
	"regexp"
	"slices"
	"sort"
	"strings"
)

// containerRuntimeNamePattern bounds the runtime names a daemon may report;
// they travel into the inventory and the plan.
var containerRuntimeNamePattern = regexp.MustCompile(`^[a-z][a-z0-9._-]*$`)

// GvisorRunscNetworkArg makes runsc use the network namespace Docker created
// for the container instead of gVisor's own netstack. Docker's embedded DNS
// (127.0.0.11) is an iptables redirect inside that namespace, which netstack
// never sees, so a sandboxed component could not resolve the services it
// talks to (Paperclip its PostgreSQL, OpenHands the node's Ollama). The
// container keeps its Docker networks and their internal-only egress rule;
// gVisor still intercepts every syscall and owns the filesystem view.
const GvisorRunscNetworkArg = "--network=host"

// DockerRuntimes retains the registration separately from admission. A
// differently configured runsc belongs to the operator and must not be
// overwritten by an installer looking for a missing runtime.
type DockerRuntimes struct {
	Runtimes          []string `json:"runtimes,omitempty"`
	RunscNeedsNetwork bool     `json:"runscNeedsNetwork,omitempty"`
}

// Usable returns the runtimes eligible for governed workloads. The inventory
// carries only these names and keeps nil for an unobserved daemon.
func (d DockerRuntimes) Usable() []string {
	if !d.RunscNeedsNetwork {
		return d.Runtimes
	}
	return slices.DeleteFunc(slices.Clone(d.Runtimes), func(name string) bool { return name == "runsc" })
}

// ObserveContainerRuntimes reads the local Docker daemon's runtime registrations.
func ObserveContainerRuntimes(ctx context.Context, source LocalSource) DockerRuntimes {
	if source == nil {
		source = osLocalSource{}
	}
	if _, err := source.LookPath("docker"); err != nil {
		return DockerRuntimes{}
	}
	output, err := source.Run(ctx, "docker", "info", "--format", "{{json .Runtimes}}")
	if err != nil {
		return DockerRuntimes{}
	}
	return ParseDockerRuntimes(output)
}

// ParseDockerRuntimes parses the name-to-configuration map from docker info.
// An absent, null or unreadable map does not prove a registration is missing.
func ParseDockerRuntimes(output []byte) DockerRuntimes {
	var runtimes map[string]struct {
		RuntimeArgs []string `json:"runtimeArgs"`
	}
	if err := json.Unmarshal(output, &runtimes); err != nil || runtimes == nil {
		return DockerRuntimes{}
	}
	result := DockerRuntimes{Runtimes: make([]string, 0, len(runtimes))}
	for name, runtime := range runtimes {
		if name == "runsc" {
			result.RunscNeedsNetwork = !usesDockerNetwork(runtime.RuntimeArgs)
		}
		if containerRuntimeNamePattern.MatchString(name) {
			result.Runtimes = append(result.Runtimes, name)
		}
	}
	sort.Strings(result.Runtimes)
	return result
}

// A conflicting network option could override the expected one.
func usesDockerNetwork(args []string) bool {
	if !slices.Contains(args, GvisorRunscNetworkArg) {
		return false
	}
	for _, arg := range args {
		flag, _, _ := strings.Cut(arg, "=")
		if (flag == "-network" || flag == "--network") && arg != GvisorRunscNetworkArg {
			return false
		}
	}
	return true
}

func validateContainerRuntimeFacts(runtimes []string) error {
	seen := map[string]bool{}
	for _, runtime := range runtimes {
		if !containerRuntimeNamePattern.MatchString(runtime) {
			return fmt.Errorf("container runtime name %q is malformed", runtime)
		}
		if seen[runtime] {
			return fmt.Errorf("container runtime %q is reported twice", runtime)
		}
		seen[runtime] = true
	}
	return nil
}

func containerRuntimesDocument(runtimes []string) []any {
	result := make([]any, 0, len(runtimes))
	for _, runtime := range runtimes {
		result = append(result, runtime)
	}
	return result
}
