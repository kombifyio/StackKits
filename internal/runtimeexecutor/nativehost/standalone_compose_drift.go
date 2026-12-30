package nativehost

import (
	"context"
	"errors"
	"fmt"
	"strings"
)

// errStandaloneComposeStatusUnavailable marks a standalone Compose status
// readback that cannot prove the runtime state. Only an observed difference
// may advance an approved reconcile, so this stays out of the drift carrier
// and leaves the previous deployment in place.
var errStandaloneComposeStatusUnavailable = errors.New("runtime-status-unavailable: check Docker Compose status and retry verification")

// standaloneComposeStatusUnavailable keeps the bounded, sanitized process
// excerpt as the only operator-facing detail of a failed status read.
func standaloneComposeStatusUnavailable(cause error) error {
	var processErr *standaloneComposeProcessError
	if errors.As(cause, &processErr) {
		return fmt.Errorf("%w (%s)", errStandaloneComposeStatusUnavailable, processErr)
	}
	return errStandaloneComposeStatusUnavailable
}

// classifiesStandaloneComposeDrift limits the status classification to the
// StackKits-owned no-PaaS adapter. Selected platforms reuse the observation
// but keep their own drift contract.
func (o *osStandaloneComposeWorkloadOperations) classifiesStandaloneComposeDrift() bool {
	return o.adapterRef == "" || o.adapterRef == standaloneComposeAdapterRef
}

// readStandaloneComposeVerifyStatus runs one Compose status read for Verify.
// A failed, empty or malformed readback is unavailable, never drift.
func (o *osStandaloneComposeWorkloadOperations) readStandaloneComposeVerifyStatus(
	ctx context.Context,
	project standaloneComposeProject,
) (map[string]standaloneComposePS, error) {
	raw, err := o.runner.Run(ctx, standaloneComposeArgs(project, "ps"), project.directory)
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	if err != nil {
		if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
			return nil, err
		}
		return nil, standaloneComposeStatusUnavailable(err)
	}
	statuses, err := parseStandaloneComposeStatuses(raw)
	if err != nil {
		return nil, standaloneComposeStatusUnavailable(err)
	}
	return statuses, nil
}

// classifyStandaloneComposeStatus returns typed drift only for a complete
// readback that proves a difference, errStandaloneComposeStatusUnavailable
// for a readback that cannot prove the state, and nil when the status shows
// no difference the strict observer must not judge itself (ready, starting,
// or a component the bundle admits as degraded).
func classifyStandaloneComposeStatus(
	project standaloneComposeProject,
	statuses map[string]standaloneComposePS,
	originServed bool,
) error {
	if err := classifyStandaloneComposeComponents(project, statuses); err != nil {
		return err
	}
	route := project.bundle.Route
	entry := statuses[project.bundle.EntryComponent]
	if route.ID != "" {
		// An unsupported core owner is a plan fault, not runtime drift.
		if _, err := standaloneComposeCoreNetwork(route.CoreModuleRef); err != nil {
			return err
		}
		// Every Compose container carries labels and a network. A readback
		// without them did not report the route, so it cannot prove a change.
		// An unrouted workload needs no route evidence.
		if strings.TrimSpace(entry.Labels) == "" || strings.TrimSpace(entry.Networks) == "" {
			return errStandaloneComposeStatusUnavailable
		}
	}
	if err := validateStandaloneComposeRouteReadback(entry, route, originServed); err != nil {
		return standaloneComposeDrift(project, "standalone-compose-route-changed", fmt.Sprintf("entry component %q route readback differs", project.bundle.EntryComponent))
	}
	return nil
}

func standaloneComposeDrift(project standaloneComposeProject, code, detail string) error {
	return &StandaloneComposeDriftError{
		projectRef: project.name, code: code,
		detail: boundedBasementCoreProcessDiagnostic([]byte(detail)),
	}
}

// classifyStandaloneComposeComponents compares the containers of a workload
// with its authorized components: their set, images and health.
func classifyStandaloneComposeComponents(project standaloneComposeProject, statuses map[string]standaloneComposePS) error {
	// Validate the full observation before comparing it. Rows without an
	// image or state cannot prove a change.
	for _, status := range statuses {
		if strings.TrimSpace(status.Image) == "" || strings.TrimSpace(status.State) == "" {
			return errStandaloneComposeStatusUnavailable
		}
	}
	components := project.bundle.Components
	if missing := standaloneComposeMissingComponents(components, statuses); missing != "" {
		return standaloneComposeDrift(project, "standalone-compose-service-set-changed", "components "+missing+" have no container")
	}
	if len(statuses) != len(components) {
		return standaloneComposeDrift(project, "standalone-compose-service-set-changed", "the project runs services outside the authorized component graph")
	}
	var changedImages, changedHealth []string
	unavailable := false
	for _, component := range components {
		status := statuses[component.ID]
		if status.Image != composeComponentImage(component) {
			changedImages = append(changedImages, component.ID)
			continue
		}
		if component.HealthFailure == "degraded" {
			continue
		}
		switch standaloneComposeHealthEvidence(component.Lifecycle == "one-shot", len(component.HealthCommand) > 0, status) {
		case standaloneComposeHealthChanged:
			changedHealth = append(changedHealth, component.ID)
		case standaloneComposeHealthUnknown:
			unavailable = true
		}
	}
	if len(changedImages) != 0 {
		return standaloneComposeDrift(project, "standalone-compose-image-changed", "components "+strings.Join(changedImages, ", ")+" differ from their pinned images")
	}
	if len(changedHealth) != 0 {
		return standaloneComposeDrift(project, "standalone-compose-health-changed", "components "+strings.Join(changedHealth, ", ")+" are stopped, failed or unhealthy")
	}
	if unavailable {
		return errStandaloneComposeStatusUnavailable
	}
	return nil
}

type standaloneComposeHealthClass int

const (
	standaloneComposeHealthNoDifference standaloneComposeHealthClass = iota
	standaloneComposeHealthChanged
	standaloneComposeHealthUnknown
)

// standaloneComposeHealthEvidence separates a known fault from a state the
// readback cannot judge. Docker Compose reports state and health separately;
// a stopped daemon proves a difference even when its health check has no
// result. A starting health check is left to the readiness wait.
func standaloneComposeHealthEvidence(oneShot, healthRequired bool, status standaloneComposePS) standaloneComposeHealthClass {
	state := strings.ToLower(strings.TrimSpace(status.State))
	health := strings.ToLower(strings.TrimSpace(status.Health))
	if oneShot {
		switch state {
		case "exited":
			if status.ExitCode == 0 {
				return standaloneComposeHealthNoDifference
			}
			return standaloneComposeHealthChanged
		case "dead", "created", "paused", "removing":
			return standaloneComposeHealthChanged
		default:
			return standaloneComposeHealthUnknown
		}
	}
	switch state {
	case "exited", "dead", "created", "paused", "restarting", "removing":
		return standaloneComposeHealthChanged
	case "running":
	default:
		return standaloneComposeHealthUnknown
	}
	switch health {
	case "healthy", "starting":
		return standaloneComposeHealthNoDifference
	case "unhealthy":
		return standaloneComposeHealthChanged
	case "":
		if healthRequired {
			return standaloneComposeHealthUnknown
		}
		return standaloneComposeHealthNoDifference
	default:
		return standaloneComposeHealthUnknown
	}
}
