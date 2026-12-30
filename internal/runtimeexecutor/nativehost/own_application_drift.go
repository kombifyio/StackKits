package nativehost

import (
	"context"
	"sort"
	"strings"

	"github.com/kombifyio/stackkits/contracts/ownapplication"
	"github.com/kombifyio/stackkits/internal/ownappfirewall"
)

const (
	ownApplicationRunningDrift = "own-application-running"
	ownApplicationNetworkDrift = "own-application-network-changed"
	ownApplicationHostDrift    = "own-application-host-protection-missing"
)

// Drift compares an own application with its signed record and changes nothing.
// It judges files, containers, images and health like a catalogue application,
// and what keeps an own application apart: its only network, its web addresses
// and the closed ports of this server. running is the recorded power state. A
// difference is a *StandaloneComposeDriftError; any other error proves none.
func (r *OwnApplicationRuntime) Drift(ctx context.Context, b ownapplication.Bundle, running bool) error {
	d, err := OwnApplicationDeployment(b)
	if err != nil {
		return err
	}
	project, err := r.ops.prepareWithIdentityMutation(ctx, d, false)
	if err != nil {
		return err
	}
	statuses, err := r.ops.ownApplicationStatuses(ctx, project)
	if err != nil {
		return err
	}
	if !running {
		// A start makes the files and containers of a stopped application anew.
		return stoppedOwnApplicationDrift(project, statuses)
	}
	if _, err = matchPersistedFiles(project); err != nil {
		return err
	}
	if err = classifyStandaloneComposeComponents(project, statuses); err != nil {
		return err
	}
	return r.ops.ownApplicationIsolationDrift(ctx, project, statuses)
}

// ownApplicationStatuses reads the containers of the project. Compose prints
// nothing when there are none, which a failed read could look like too, so
// Docker has to say the same.
func (o *osStandaloneComposeWorkloadOperations) ownApplicationStatuses(ctx context.Context, project standaloneComposeProject) (map[string]standaloneComposePS, error) {
	raw, err := o.runner.Run(ctx, standaloneComposeArgs(project, "ps"), project.directory)
	if err != nil {
		return nil, standaloneComposeStatusUnavailable(err)
	}
	statuses, err := parseStandaloneComposeStatusesAllowingEmpty(raw)
	if err != nil {
		return nil, standaloneComposeStatusUnavailable(err)
	}
	if len(statuses) == 0 {
		raw, err = o.runner.Run(ctx, []string{"ps", "--all", "--filter", "label=com.docker.compose.project=" + project.name, "--format", "{{.ID}}", "--no-trunc"}, o.workspaceRoot)
		if err != nil || strings.TrimSpace(string(raw)) != "" {
			return nil, standaloneComposeStatusUnavailable(err)
		}
	}
	return statuses, nil
}

func stoppedOwnApplicationDrift(project standaloneComposeProject, statuses map[string]standaloneComposePS) error {
	var running []string
	for service, status := range statuses {
		switch strings.ToLower(strings.TrimSpace(status.State)) {
		case "exited", "dead", "created", "removing":
		case "":
			return errStandaloneComposeStatusUnavailable
		default:
			running = append(running, service)
		}
	}
	if len(running) == 0 {
		return nil
	}
	sort.Strings(running)
	return standaloneComposeDrift(project, ownApplicationRunningDrift, "components "+strings.Join(running, ", ")+" run although the application was stopped")
}

// ownApplicationIsolationDrift checks what keeps the application to itself.
func (o *osStandaloneComposeWorkloadOperations) ownApplicationIsolationDrift(ctx context.Context, project standaloneComposeProject, statuses map[string]standaloneComposePS) error {
	name := ownApplicationNetworkName(project.bundle.WorkloadRef, project.bundle.NodeRef)
	var moved []string
	for _, component := range project.bundle.Components {
		status := statuses[component.ID]
		if strings.TrimSpace(status.Labels) == "" || strings.TrimSpace(status.Networks) == "" {
			return errStandaloneComposeStatusUnavailable
		}
		networks := standaloneComposeCSVSet(status.Networks)
		if _, attached := networks[name]; !attached || len(networks) != 1 {
			moved = append(moved, component.ID)
		}
	}
	if len(moved) != 0 {
		return standaloneComposeDrift(project, ownApplicationNetworkDrift, "components "+strings.Join(moved, ", ")+" are not on the private network of the application alone")
	}
	if err := o.validateOwnRouteReadback(project.bundle, statuses); err != nil {
		return standaloneComposeDrift(project, "standalone-compose-route-changed", "its web address readback differs")
	}
	network, err := o.inspectOwnNetwork(ctx, name)
	if err != nil {
		if network.Name == "" {
			return err
		}
		return standaloneComposeDrift(project, ownApplicationNetworkDrift, "its private network was made with other settings")
	}
	// A firewalled application is watched while it runs, and ends without its
	// rules (internal/ownappfirewall).
	if network.Internal {
		if err = ownappfirewall.VerifyInternal(ctx, network.Name, network.bridge()); err != nil {
			return standaloneComposeDrift(project, ownApplicationHostDrift, err.Error())
		}
	}
	return nil
}
