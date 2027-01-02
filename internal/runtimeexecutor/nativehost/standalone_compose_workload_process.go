package nativehost

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/kombifyio/stackkits/internal/architecturev2renderer"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
)

type osStandaloneComposeProcessRunner struct{}

func (r osStandaloneComposeProcessRunner) Run(
	ctx context.Context,
	args []string,
	directory string,
) ([]byte, error) {
	return r.run(ctx, args, directory, nil, nil)
}

// RunWithInput executes under the same closed process contract as Run while
// passing stdin directly to the child process (used so secret material such as
// Nextcloud occ config:import JSON never appears in process arguments or env).
func (r osStandaloneComposeProcessRunner) RunWithInput(
	ctx context.Context,
	args []string,
	directory string,
	stdin io.Reader,
) ([]byte, error) {
	return r.run(ctx, args, directory, stdin, nil)
}

// RunStreaming is Run under the same closed process contract that also
// forwards the live output to live. A streamed process (a model pull prints
// thousands of progress updates) is not bounded by the 256 KiB buffer: the
// writer keeps only the last bytes for diagnostics and the call returns them.
func (r osStandaloneComposeProcessRunner) RunStreaming(
	ctx context.Context,
	args []string,
	directory string,
	live io.Writer,
) ([]byte, error) {
	return r.run(ctx, args, directory, nil, live)
}

func (r osStandaloneComposeProcessRunner) run(
	ctx context.Context,
	args []string,
	directory string,
	stdin io.Reader,
	live io.Writer,
) ([]byte, error) {
	routerMutation := ownRouterNetworkMutation(args)
	if routerMutation {
		if err := r.admitOwnRouterNetworkMutation(ctx, args, directory); err != nil {
			return nil, err
		}
	}
	dockerRootQuery := slices.Equal(args, standaloneComposeDockerRootArgs)
	majorHoldDiscoveryQuery := validJellyfinDiscoveryQuery(args) || validImmichDiscoveryQuery(args) || validStalwartDiscoveryQuery(args) || validApplicationReleaseDiscoveryQuery(args)
	if !routerMutation && !dockerRootQuery && !majorHoldDiscoveryQuery && !validOwnApplicationImageQuery(args) && !validOwnNetworkQuery(args) && !validNetworkGatewayQuery(args) && !validWorkloadManagerQuery(args) && !validWorkloadVolumeCreateQuery(args, directory) && (len(args) < 9 || args[0] != "compose" || args[1] != "--project-name" ||
		args[3] != "--env-file" || filepath.Dir(args[4]) != directory ||
		filepath.Base(args[4]) != ".env" || args[5] != "-f" ||
		filepath.Dir(args[6]) != directory || filepath.Base(args[6]) != "compose.yaml") {
		return nil, &standaloneComposeProcessError{
			output: "closed-contract-rejected", cause: errors.New("invalid process contract"),
		}
	}
	executable, err := exec.LookPath("docker")
	if err != nil {
		return nil, &standaloneComposeProcessError{output: "docker-not-found", cause: err}
	}
	var admission *fullLocalComposeDocument
	if !dockerRootQuery && !majorHoldDiscoveryQuery && len(args) > 7 && args[7] == "up" {
		admission, err = admitFullLocalCompose(ctx, args[6], args[2])
		if err != nil {
			return nil, err
		}
	}
	args, registry, err := wikiRegistryCommand(fullLocalComposeUpArgs(args, 7), directory)
	if err != nil {
		return nil, err
	}
	command := exec.CommandContext(ctx, executable, append([]string{"--host", ownLocalDockerEndpoint()}, args...)...)
	command.Dir = directory
	if stdin != nil {
		command.Stdin = stdin
	}
	command.Env = []string{"LANG=C", "LC_ALL=C"}
	if registry != "" {
		command.Env = append(command.Env, "DOCKER_CONFIG="+registry)
	}
	// Docker discovers system-wide Windows plugins below ProgramFiles. Keep
	// user profiles/config and transport overrides out of this local runner.
	if runtime.GOOS == "windows" {
		if directory := os.Getenv("ProgramFiles"); directory != "" {
			command.Env = append(command.Env, "ProgramFiles="+directory)
		}
	}
	output := &standaloneComposeBoundedBuffer{remaining: standaloneComposeOutputMax}
	if live != nil {
		tail := &standaloneComposeTailBuffer{limit: 16 << 10}
		command.Stdout = io.MultiWriter(tail, live)
		command.Stderr = command.Stdout
		var runErr error
		if err := command.Run(); err != nil {
			runErr = &standaloneComposeProcessError{output: boundedBasementCoreProcessDiagnostic(tail.Bytes()), cause: err}
		}
		if err := finishFullLocalCompose(ctx, admission, runErr); err != nil {
			return nil, err
		}
		return append([]byte(nil), tail.Bytes()...), nil
	}
	command.Stdout, command.Stderr = output, output
	var runErr error
	if err := command.Run(); err != nil {
		runErr = &standaloneComposeProcessError{
			output: boundedBasementCoreProcessDiagnostic(output.Bytes()), cause: err,
		}
	} else if output.exceeded {
		runErr = &standaloneComposeProcessError{
			output: "output-exceeded", cause: errors.New("bounded process output exceeded"),
		}
	}
	if err := finishFullLocalCompose(ctx, admission, runErr); err != nil {
		return nil, err
	}
	return append([]byte(nil), output.Bytes()...), nil
}

// standaloneComposeTailBuffer keeps the last limit bytes written to it.
type standaloneComposeTailBuffer struct {
	bytes.Buffer
	limit int
}

func (b *standaloneComposeTailBuffer) Write(value []byte) (int, error) {
	_, _ = b.Buffer.Write(value)
	if extra := b.Len() - b.limit; extra > 0 {
		b.Next(extra)
	}
	return len(value), nil
}

type standaloneComposeBoundedBuffer struct {
	bytes.Buffer
	remaining int
	exceeded  bool
}

func (b *standaloneComposeBoundedBuffer) Write(value []byte) (int, error) {
	original := len(value)
	if len(value) > b.remaining {
		value = value[:b.remaining]
		b.exceeded = true
	}
	b.remaining -= len(value)
	_, _ = b.Buffer.Write(value)
	return original, nil
}

type standaloneComposePS struct {
	ID       string `json:"ID"`
	Name     string `json:"Name"`
	Service  string `json:"Service"`
	Image    string `json:"Image"`
	State    string `json:"State"`
	Health   string `json:"Health"`
	ExitCode int    `json:"ExitCode"`
	Labels   string `json:"Labels"`
	Networks string `json:"Networks"`
}

func parseStandaloneComposeStatuses(raw []byte) (map[string]standaloneComposePS, error) {
	raw = bytes.TrimSpace(raw)
	var values []standaloneComposePS
	if len(raw) == 0 {
		return nil, errors.New("standalone Compose returned no service status")
	}
	if raw[0] == '[' {
		if err := json.Unmarshal(raw, &values); err != nil {
			return nil, errors.New("standalone Compose status is malformed")
		}
	} else {
		for _, line := range bytes.Split(raw, []byte{'\n'}) {
			var value standaloneComposePS
			if err := json.Unmarshal(bytes.TrimSpace(line), &value); err != nil {
				return nil, errors.New("standalone Compose status is malformed")
			}
			values = append(values, value)
		}
	}
	result := make(map[string]standaloneComposePS, len(values))
	for _, value := range values {
		if value.Service == "" {
			return nil, errors.New("standalone Compose status has no service identity")
		}
		if _, duplicate := result[value.Service]; duplicate {
			return nil, errors.New("standalone Compose status duplicates a service")
		}
		result[value.Service] = value
	}
	return result, nil
}

func validateStandaloneComposeRouteReadback(
	status standaloneComposePS,
	route architecturev2renderer.ApplicationDeliveryRouteDescriptor,
	originServed bool,
) error {
	labels := standaloneComposeCSVMap(status.Labels)
	networks := standaloneComposeCSVSet(status.Networks)
	if route.ID == "" {
		for key := range labels {
			if strings.HasPrefix(key, "traefik.http.") ||
				strings.HasPrefix(key, "io.stackkit.route.") ||
				key == "traefik.enable" || key == "traefik.docker.network" {
				return errors.New("unrouted standalone workload gained route labels")
			}
		}
		for _, network := range []string{"stackkit-basement-core", "stackkit-cloud-core", "stackkit-cloud-core-standalone", "stackkit-cloud-core-joined"} {
			if _, exists := networks[network]; exists {
				return errors.New("unrouted standalone workload joined a routing network")
			}
		}
		return nil
	}
	routingNetwork, err := standaloneComposeCoreNetwork(route.CoreModuleRef)
	if err != nil {
		return err
	}
	for key, expected := range standaloneComposeRouteLabels(route, originServed) {
		if labels[key] != expected {
			return fmt.Errorf("standalone Compose route readback differs at label %q", key)
		}
	}
	if _, exists := networks[routingNetwork]; !exists {
		return errors.New("standalone Compose route readback lacks the routing network")
	}
	return nil
}

// standaloneComposeCSVMap parses the comma-joined labels `docker compose ps`
// reports. A label value may itself hold commas (a router's middleware chain,
// "stackkit-access-gate-lan@docker,stackkit-forward-auth@docker"): a field
// without "=" continues the previous value.
func standaloneComposeCSVMap(raw string) map[string]string {
	result := map[string]string{}
	previous := ""
	for _, field := range strings.Split(raw, ",") {
		key, value, found := strings.Cut(strings.TrimSpace(field), "=")
		switch {
		case found && key != "":
			result[key], previous = value, key
		case !found && previous != "" && key != "":
			result[previous] += "," + key
		}
	}
	return result
}

func standaloneComposeCSVSet(raw string) map[string]struct{} {
	result := map[string]struct{}{}
	for _, field := range strings.Split(raw, ",") {
		if value := strings.TrimSpace(field); value != "" {
			result[value] = struct{}{}
		}
	}
	return result
}
