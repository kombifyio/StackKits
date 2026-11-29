package nativehost

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/kombifyio/stackkits/internal/actionableerror"
	"github.com/kombifyio/stackkits/internal/deploymentcontract"
	"github.com/kombifyio/stackkits/internal/localevidence"
	"github.com/kombifyio/stackkits/internal/runtimeexecutor/fallback/platformdeploy"
)

// osKomodoWorkloadOperations uses the existing workload renderer and private
// node custody. Only the selected Komodo API mutates the generated project;
// the shared Compose observer reads exact images, data and router bindings.
type osKomodoWorkloadOperations struct {
	workspace string
	prepared  *osStandaloneComposeWorkloadOperations
}

// WorkloadManagerConflictError requires an explicit custody transition before
// another manager can mutate the same project and its persistent volumes.
type WorkloadManagerConflictError struct {
	Project          string
	CurrentManager   string
	RequestedManager string
}

func (e *WorkloadManagerConflictError) Error() string {
	return fmt.Sprintf("workload project %q has manager %q; request an explicit transition to %q before Apply", e.Project, e.CurrentManager, e.RequestedManager)
}

// ActionableError names the refusal; the new manager has not acted.
func (e *WorkloadManagerConflictError) ActionableError() actionableerror.Contract {
	contract, _ := actionableerror.Diagnostic(actionableerror.ReasonWorkloadManagerTransitionRequired)
	return contract
}

func NewOSKomodoWorkloadOperations(workspace string) (SelectedPaaSWorkloadOperations, error) {
	shared, err := NewOSStandaloneComposeWorkloadOperations(workspace)
	if err != nil {
		return nil, err
	}
	prepared := shared.(*osStandaloneComposeWorkloadOperations)
	prepared.adapterRef, prepared.adapterModuleRef = "komodo", "stackkits-komodo-core-runtime"
	return &osKomodoWorkloadOperations{workspace: prepared.workspaceRoot, prepared: prepared}, nil
}

// NewOSKomodoWorkloadPreparation shares the node's existing preparation,
// completion and observation without granting the provider bridge Compose up
// or down ownership. Only Komodo executes the workload.
func NewOSKomodoWorkloadPreparation(workspace string) (NativeWorkloadComposeOperations, error) {
	operations, err := NewOSKomodoWorkloadOperations(workspace)
	if err != nil {
		return nil, err
	}
	return operations.(*osKomodoWorkloadOperations).prepared, nil
}

func (o *osKomodoWorkloadOperations) ApplyWorkload(ctx context.Context, deployment SelectedPaaSWorkloadDeployment) (SelectedPaaSApplyReceipt, error) {
	// Establish signing custody before the platform API can create or update a stack.
	if _, err := localevidence.LoadOwnerCustody(o.workspace); err != nil {
		return SelectedPaaSApplyReceipt{}, err
	}
	cfg, err := platformdeploy.LoadOwnerNativeKomodoConfig(ctx, o.workspace)
	if err != nil {
		return SelectedPaaSApplyReceipt{}, err
	}
	if cfg.ServerID == "" {
		return SelectedPaaSApplyReceipt{}, errors.New("local Komodo requires its registered node server identity")
	}
	project := "stackkit-" + deployment.WorkloadRef + "-" + deployment.NodeRef
	var prior deploymentcontract.HostDeployment
	present, err := deploymentcontract.HasOwnerHostDeployment(o.workspace, project)
	if err != nil {
		return SelectedPaaSApplyReceipt{}, err
	}
	if present {
		state, err := deploymentcontract.LoadOwnerHostDeployment(o.workspace, project)
		if err == nil {
			err = deploymentcontract.RequireHostDeploymentManager(state, "komodo")
		}
		if err != nil || state.WorkloadRef != deployment.WorkloadRef || state.NodeRef != deployment.NodeRef ||
			state.SiteRef != deployment.SiteRef || state.ServerID != cfg.ServerID {
			return SelectedPaaSApplyReceipt{}, errors.New("existing Komodo project requires an explicit transition to the selected native Core before Apply")
		}
		prior = state
	} else {
		args := []string{"ps", "--all", "--filter", "label=com.docker.compose.project=" + project, "--format", "{{.ID}}"}
		raw, err := o.prepared.runner.Run(ctx, args, o.workspace)
		if err != nil {
			return SelectedPaaSApplyReceipt{}, fmt.Errorf("observe existing workload manager: %w", err)
		}
		if strings.TrimSpace(string(raw)) != "" {
			return SelectedPaaSApplyReceipt{}, &WorkloadManagerConflictError{Project: project, CurrentManager: "unclaimed", RequestedManager: "komodo"}
		}
	}
	prepared, err := o.prepared.PrepareWorkloadCompose(ctx, deployment)
	if err != nil {
		return SelectedPaaSApplyReceipt{}, err
	}
	ignored := []string{}
	for _, component := range prepared.project.bundle.Components {
		if component.Lifecycle == "one-shot" || component.HealthFailure == "degraded" {
			ignored = append(ignored, component.ID)
		}
	}
	adapter := platformdeploy.NewKomodoAdapter(cfg)
	ref, err := adapter.UpsertStack(ctx, deploymentcontract.AppManifest{
		Name: prepared.ProjectName, Platform: "komodo", ManagedBy: "komodo",
		HostDirectory: prepared.Directory, ComposePath: "compose.yaml", ComposeYAML: string(prepared.Compose),
		IgnoredServices: ignored,
	})
	if err != nil {
		return SelectedPaaSApplyReceipt{}, err
	}
	state := deploymentcontract.HostDeployment{
		WorkloadRef: deployment.WorkloadRef, InstanceRef: deployment.InstanceRef, ArtifactDigest: deployment.ArtifactDigest,
		SiteRef: deployment.SiteRef, NodeRef: deployment.NodeRef, ServerID: cfg.ServerID, Deployment: ref,
	}
	state.Handover = prior.Handover
	if err := persistKomodoDeployment(o.workspace, prepared.ProjectName, state); err != nil {
		return SelectedPaaSApplyReceipt{}, err
	}
	ref.DeploymentID, err = adapter.Deploy(ctx, ref)
	if err != nil {
		return SelectedPaaSApplyReceipt{}, err
	}
	ref.LastDeployed = time.Now().UTC()
	ref, err = adapter.ObserveDeployment(ctx, ref)
	if err != nil {
		return SelectedPaaSApplyReceipt{}, err
	}
	state.Deployment = ref
	if err := persistKomodoDeployment(o.workspace, prepared.ProjectName, state); err != nil {
		return SelectedPaaSApplyReceipt{}, err
	}
	if err := o.prepared.CompleteWorkloadCompose(ctx, prepared); err != nil {
		return SelectedPaaSApplyReceipt{}, err
	}
	return SelectedPaaSApplyReceipt{InstanceRef: deployment.InstanceRef, ArtifactDigest: deployment.ArtifactDigest, Status: "applied"}, nil
}

// A native Komodo Apply always establishes an explicit signed manager claim,
// including when it refreshes an installation's older implicit v1 claim.
func persistKomodoDeployment(workspace, project string, state deploymentcontract.HostDeployment) error {
	state.Manager = "komodo"
	return deploymentcontract.SaveOwnerHostDeployment(workspace, project, state)
}

func (o *osKomodoWorkloadOperations) ObserveWorkload(ctx context.Context, deployment SelectedPaaSWorkloadDeployment) (SelectedPaaSWorkloadObservation, error) {
	project := "stackkit-" + deployment.WorkloadRef + "-" + deployment.NodeRef
	state, err := deploymentcontract.LoadOwnerHostDeployment(o.workspace, project)
	if err != nil {
		return SelectedPaaSWorkloadObservation{}, err
	}
	cfg, err := platformdeploy.LoadOwnerKomodoConfigForServer(ctx, o.workspace, state.ServerID)
	if err != nil {
		return SelectedPaaSWorkloadObservation{}, err
	}
	if state.WorkloadRef != deployment.WorkloadRef || state.InstanceRef != deployment.InstanceRef ||
		state.ArtifactDigest != deployment.ArtifactDigest || state.SiteRef != deployment.SiteRef ||
		state.NodeRef != deployment.NodeRef || state.ServerID != cfg.ServerID {
		return SelectedPaaSWorkloadObservation{}, errors.New("Komodo deployment custody differs from the exact workload target")
	}
	if err := deploymentcontract.RequireHostDeploymentManager(state, "komodo"); err != nil {
		return SelectedPaaSWorkloadObservation{}, err
	}
	if _, err := platformdeploy.NewKomodoAdapter(cfg).ObserveDeployment(ctx, state.Deployment); err != nil {
		return SelectedPaaSWorkloadObservation{}, fmt.Errorf("observe selected Komodo deployment: %w", err)
	}
	return o.prepared.ObserveWorkload(ctx, deployment)
}

func (o *osKomodoWorkloadOperations) ValidateWorkloadObservation(deployment SelectedPaaSWorkloadDeployment, observation SelectedPaaSWorkloadObservation) error {
	return o.prepared.ValidateWorkloadObservation(deployment, observation)
}

func validWorkloadManagerQuery(args []string) bool {
	if len(args) != 6 || args[0] != "ps" || args[1] != "--all" || args[2] != "--filter" ||
		!strings.HasPrefix(args[3], "label=com.docker.compose.project=stackkit-") || args[4] != "--format" || args[5] != "{{.ID}}" {
		return false
	}
	project := strings.TrimPrefix(args[3], "label=com.docker.compose.project=")
	for _, char := range project {
		if !(char >= 'a' && char <= 'z' || char >= '0' && char <= '9' || char == '-') {
			return false
		}
	}
	return len(project) <= 128
}
