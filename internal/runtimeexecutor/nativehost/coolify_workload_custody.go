package nativehost

import (
	"context"
	"errors"
	"fmt"
	"regexp"

	"github.com/kombifyio/stackkits/internal/architecturev2renderer"
	"github.com/kombifyio/stackkits/internal/deploymentcontract"
	"github.com/kombifyio/stackkits/internal/extensions/coolify/platformdeploy"
)

// LoadOwnedCoolifyServiceConfig resolves only an existing signed node service.
func LoadOwnedCoolifyServiceConfig(ctx context.Context, workspace, project string) (platformdeploy.HTTPConfig, deploymentcontract.DeploymentRef, error) {
	state, err := deploymentcontract.LoadOwnerHostDeployment(workspace, project)
	if err != nil {
		return platformdeploy.HTTPConfig{}, deploymentcontract.DeploymentRef{}, err
	}
	if err := deploymentcontract.RequireHostDeploymentManager(state, "coolify"); err != nil {
		return platformdeploy.HTTPConfig{}, deploymentcontract.DeploymentRef{}, err
	}
	ops, err := NewOSCoolifyWorkloadOperations(workspace)
	if err != nil {
		return platformdeploy.HTTPConfig{}, deploymentcontract.DeploymentRef{}, err
	}
	cfg, _, err := ops.(*osCoolifyWorkloadOperations).configuration(ctx, SelectedPaaSWorkloadDeployment{WorkloadRef: state.WorkloadRef, InstanceRef: state.InstanceRef, ArtifactDigest: state.ArtifactDigest, SiteRef: state.SiteRef, NodeRef: state.NodeRef})
	if err != nil {
		return cfg, deploymentcontract.DeploymentRef{}, err
	}
	if cfg.ServerID != state.ServerID {
		return cfg, deploymentcontract.DeploymentRef{}, errors.New("Coolify service differs from the node server")
	}
	return cfg, state.Deployment, nil
}

func coolifyOwnedWorkload(ctx context.Context, workspace string, deployment SelectedPaaSWorkloadDeployment) (*osCoolifyWorkloadOperations, deploymentcontract.HostDeployment, standaloneComposeProject, error) {
	ops, err := NewOSCoolifyWorkloadOperations(workspace)
	if err != nil {
		return nil, deploymentcontract.HostDeployment{}, standaloneComposeProject{}, err
	}
	o := ops.(*osCoolifyWorkloadOperations)
	state, project, err := o.owned(ctx, deployment)
	if err != nil {
		return nil, state, project, err
	}
	return o, state, project, nil
}

func (o *osCoolifyWorkloadOperations) owned(ctx context.Context, deployment SelectedPaaSWorkloadDeployment) (deploymentcontract.HostDeployment, standaloneComposeProject, error) {
	state, present, err := o.manager(deployment)
	if err != nil {
		return state, standaloneComposeProject{}, err
	}
	if !present || state.ArtifactDigest != deployment.ArtifactDigest {
		return state, standaloneComposeProject{}, errors.New("Coolify custody differs from the exact workload artifact")
	}
	project, err := o.prepared.prepareWithIdentityMutation(ctx, deployment, false)
	if err != nil {
		return state, project, err
	}
	if err := o.prepared.verifyPersisted(project); err != nil {
		return state, project, err
	}
	project.runtimeProject = state.Deployment.ExternalID
	return state, project, nil
}

// coolifyCoreHostPattern is a single DNS label: Docker answers it itself.
var coolifyCoreHostPattern = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$`)

// coreAddress names the entry container of this node's signed Coolify service.
// Coolify names each container of a service "<component>-<service UUID>" on
// every deployment (bootstrap/helpers/parsers.php), so the name outlives a
// redeploy and belongs to no other service. The component name alone would not
// do: every application on the core network with such a component answers to
// it. A Coolify that names the container otherwise is refused.
func (o *osCoolifyWorkloadOperations) coreAddress(ctx context.Context, deployment SelectedPaaSWorkloadDeployment) (string, error) {
	state, project, err := o.owned(ctx, deployment)
	if err != nil {
		return "", err
	}
	if project.bundle.Route.ID == "" {
		return "", errors.New("the workload has no route and no address on the core network")
	}
	entry, err := o.prepared.admitEntryContainer(ctx, project)
	if err != nil {
		return "", fmt.Errorf("verify the Coolify-managed application: %w", err)
	}
	host := project.bundle.EntryComponent + "-" + state.Deployment.ExternalID
	if entry.Name != host || !coolifyCoreHostPattern.MatchString(host) {
		return "", errors.New("Coolify does not name the application container after its signed service")
	}
	return fmt.Sprintf("http://%s:%d", host, project.bundle.Route.TargetPort), nil
}

// ObserveCoolifyContainerCustody verifies node-owned files and the signed
// service before observing exact component containers. It works while stopped.
func ObserveCoolifyContainerCustody(ctx context.Context, workspace string, deployment SelectedPaaSWorkloadDeployment) (map[string]string, error) {
	o, _, project, err := coolifyOwnedWorkload(ctx, workspace, deployment)
	if err != nil {
		return nil, err
	}
	raw, err := o.prepared.runner.Run(ctx, standaloneComposeArgs(project, "ps"), project.directory)
	if err != nil {
		return nil, err
	}
	statuses, err := parseStandaloneComposeStatuses(raw)
	if err != nil {
		return nil, err
	}
	if err := o.prepared.verifyPersisted(project); err != nil {
		return nil, err
	}
	return standaloneComposeContainerIdentities(project.bundle.Components, statuses, true)
}

// ControlCoolifyWorkloadComponent delegates quiescence to the retained manager.
// The caller supplies a declared component reference, never an API credential.
func ControlCoolifyWorkloadComponent(ctx context.Context, workspace string, deployment SelectedPaaSWorkloadDeployment, componentRef, action string) error {
	o, state, project, err := coolifyOwnedWorkload(ctx, workspace, deployment)
	if err != nil {
		return err
	}
	component, found := standaloneComposeComponent(project.bundle.Components, componentRef)
	if !found || component.Lifecycle != "daemon" {
		return errors.New("Coolify quiescence requires a declared daemon component")
	}
	cfg, _, err := o.configuration(ctx, deployment)
	if err != nil {
		return err
	}
	if cfg.ServerID != state.ServerID {
		return errors.New("Coolify component control server differs from node custody")
	}
	adapter := platformdeploy.NewCoolifyAdapter(cfg)
	components, err := adapter.ServiceComponents(ctx, state.Deployment)
	if err != nil {
		return err
	}
	uuid := ""
	for _, candidate := range components {
		if candidate.Name == componentRef {
			if uuid != "" {
				return errors.New("Coolify component name is ambiguous")
			}
			uuid = candidate.UUID
		}
	}
	if uuid == "" {
		return errors.New("Coolify service has no exact declared component")
	}
	identities, err := ObserveCoolifyContainerCustody(ctx, workspace, deployment)
	if err != nil {
		return err
	}
	if err := adapter.ControlServiceComponent(ctx, state.Deployment, uuid, action); err != nil {
		return err
	}
	return o.prepared.waitForComponentReadiness(ctx, project, func(statuses map[string]standaloneComposePS) (bool, error) {
		observed, exists := statuses[componentRef]
		if !exists || observed.ID != identities[componentRef] {
			return false, errors.New("Coolify component control changed the held container identity")
		}
		if observed.Image != component.ImageRef+"@"+component.ImageDigest {
			return false, errors.New("Coolify component control changed the held image")
		}
		if action == "stop" {
			return observed.State == "exited", nil
		}
		if observed.State != "running" {
			return false, nil
		}
		return blockingStandaloneComposeReadiness(
			[]architecturev2renderer.ApplicationDeliveryComponentDescriptor{component}, statuses,
		)
	})
}
