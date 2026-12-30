package nativehost

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"github.com/kombifyio/stackkits/internal/architecturev2renderer"
	"time"
)

// WorkloadComposeStopped reads the containers of a prepared project once. It
// starts and waits for nothing.
func (o *osStandaloneComposeWorkloadOperations) WorkloadComposeStopped(ctx context.Context, prepared NativeWorkloadCompose) (bool, error) {
	project := prepared.project
	if project.name == "" || project.name != prepared.ProjectName {
		return false, errors.New("standalone Compose observation requires a prepared project")
	}
	raw, err := o.runner.Run(ctx, standaloneComposeArgs(project, "ps"), project.directory)
	if err != nil {
		return false, fmt.Errorf("standalone Docker Compose observation failed: %w", err)
	}
	if len(bytes.TrimSpace(raw)) == 0 {
		return true, nil
	}
	statuses, err := parseStandaloneComposeStatuses(raw)
	if err != nil {
		return false, err
	}
	for _, component := range project.bundle.Components {
		if component.Lifecycle == "one-shot" {
			continue
		}
		switch status, exists := statuses[component.ID]; {
		case !exists, status.State == "exited", status.State == "dead", status.State == "created":
			return true, nil
		}
	}
	return false, nil
}

// CompleteWorkloadCompose runs every step after `docker compose up`: the
// game node's Wings recreation and the blocking-component and application
// HTTP readiness waits, within the workload Apply budget.
func (o *osStandaloneComposeWorkloadOperations) CompleteWorkloadCompose(ctx context.Context, prepared NativeWorkloadCompose) error {
	if ctx == nil {
		return errors.New("standalone Compose operations require a context")
	}
	if prepared.project.name == "" || prepared.project.name != prepared.ProjectName {
		return errors.New("standalone Compose completion requires a prepared project")
	}
	ctx, cancel := context.WithTimeout(ctx, standaloneComposeApplyBudget)
	defer cancel()
	if err := o.completeWorkloadCompose(ctx, prepared.project); err != nil {
		return err
	}
	if slot := prepared.project.activation; slot != nil {
		if err := o.verifyPersisted(prepared.project); err != nil {
			return err
		}
		return slot.Activate(o.workspaceRoot)
	}
	return nil
}

func (o *osStandaloneComposeWorkloadOperations) completeWorkloadCompose(ctx context.Context, project standaloneComposeProject) error {
	if project.bundle.OwnApplicationFirewalled {
		if project.firewall == nil {
			return errors.New("own application firewalled start requires managed firewall verification")
		}
		if err := project.firewall.VerifyWatcher(ctx); err != nil {
			return errors.Join(err, o.removeFailedOwnStart(context.WithoutCancel(ctx), project))
		}
	}

	if project.bundle.ModuleRef == "stackkits-adguard-home-runtime" {
		// AdGuard persists UI edits in its own configuration volume. Its
		// governed startup restores the plan-owned policy only when it runs.
		if _, err := o.runner.Run(ctx, standaloneComposeRecreateArgs(project, "adguard-home"), project.directory); err != nil {
			return fmt.Errorf("activate the plan-owned Network policy: %w", err)
		}
	}
	if gameNode, ok := architecturev2renderer.GameNodeModuleFor(project.bundle.ModuleRef); ok {
		// Wings reads the configuration its bootstrap just converged only at
		// start. Recreating Wings leaves running game servers attached.
		if _, err := o.runner.Run(ctx, standaloneComposeRecreateArgs(project, gameNode.WingsComponent), project.directory); err != nil {
			return fmt.Errorf("restart the game node with its converged configuration: %w", err)
		}
	}
	if err := o.waitForBlockingComponents(ctx, project); err != nil {
		return err
	}
	if project.bundle.OwnApplication {
		return o.completeOwnApplication(ctx, project)
	}
	if project.bundle.Route.ID == "" && project.entry.HealthKind == "command" {
		return o.waitForApplicationTCP(ctx, project)
	}
	return o.waitForApplicationHTTP(ctx, project)
}

func (o *osStandaloneComposeWorkloadOperations) waitForBlockingComponents(
	ctx context.Context,
	project standaloneComposeProject,
) error {
	return o.waitForComponentReadiness(ctx, project, func(statuses map[string]standaloneComposePS) (bool, error) {
		if project.firewall != nil && project.bundle.OwnApplicationProject {
			statuses = ownRestartingStatuses(statuses)
		}
		return blockingStandaloneComposeReadiness(project.bundle.Components, statuses)
	})
}

func (o *osStandaloneComposeWorkloadOperations) waitForComponentReadiness(
	ctx context.Context,
	project standaloneComposeProject,
	validate func(map[string]standaloneComposePS) (bool, error),
) error {
	for {
		raw, err := o.runner.Run(ctx, standaloneComposeArgs(project, "ps"), project.directory)
		if err != nil {
			return fmt.Errorf("standalone Docker Compose readiness observation failed: %w", err)
		}
		statuses, err := parseStandaloneComposeStatuses(raw)
		if project.runtimeProject != "" && len(bytes.TrimSpace(raw)) == 0 {
			statuses, err = map[string]standaloneComposePS{}, nil
		}
		if err != nil {
			return err
		}
		ready, err := validate(statuses)
		if err != nil {
			return err
		}
		if ready {
			return nil
		}
		timer := time.NewTimer(time.Second)
		select {
		case <-ctx.Done():
			timer.Stop()
			return fmt.Errorf("standalone Docker Compose blocking component readiness did not complete: %w", ctx.Err())
		case <-timer.C:
		}
	}
}

func blockingStandaloneComposeReadiness(
	components []architecturev2renderer.ApplicationDeliveryComponentDescriptor,
	statuses map[string]standaloneComposePS,
) (bool, error) {
	for _, component := range components {
		if component.HealthFailure == "degraded" {
			continue
		}
		status, exists := statuses[component.ID]
		if !exists {
			return false, nil
		}
		if status.Image != composeComponentImage(component) {
			return false, fmt.Errorf("standalone Compose blocking component %q differs from its pinned image", component.ID)
		}
		if component.Lifecycle == "one-shot" {
			if status.State == "exited" && status.ExitCode == 0 {
				continue
			}
			if status.State == "exited" {
				return false, fmt.Errorf("standalone Compose blocking one-shot component %q failed", component.ID)
			}
			return false, nil
		}
		if status.State == "exited" || status.State == "dead" {
			return false, fmt.Errorf("standalone Compose blocking daemon component %q stopped", component.ID)
		}
		if status.State != "running" {
			return false, nil
		}
		if len(component.HealthCommand) > 0 {
			if status.Health == "healthy" {
				continue
			}
			if status.Health == "unhealthy" {
				return false, fmt.Errorf("standalone Compose blocking daemon component %q is unhealthy", component.ID)
			}
			return false, nil
		}
		if status.Health != "" && status.Health != "healthy" {
			if status.Health == "unhealthy" {
				return false, fmt.Errorf("standalone Compose blocking daemon component %q is unhealthy", component.ID)
			}
			return false, nil
		}
	}
	return true, nil
}
