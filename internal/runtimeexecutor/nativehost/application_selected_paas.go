package nativehost

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"slices"

	"github.com/kombifyio/stackkits/contracts/runtimeexecutor"
	"github.com/kombifyio/stackkits/internal/architecturev2renderer"
)

const selectedPaaSApplicationProbeTimeoutSeconds = 10

// selectedPaaSApplicationSpec executes one closed application. The image,
// release, component graph and route stay with the application's own bundle
// parser, which pins them to the compiled CUE projection.
type selectedPaaSApplicationSpec struct {
	architecturev2renderer.Application
}

// SelectedPaaSApplicationExecutor realizes one closed application workload
// through the provider-neutral SelectedPaaSWorkloadOperations owner.
type SelectedPaaSApplicationExecutor struct {
	core *selectedPaaSWorkloadExecutor
}

// NewSelectedPaaSApplicationExecutor binds one admitted application to exact
// channel and catalog authority.
func NewSelectedPaaSApplicationExecutor(
	application architecturev2renderer.Application,
	identity runtimeexecutor.ExecutorIdentity,
	binding LocalTargetBinding,
	authority SelectedPaaSWorkloadAuthority,
	operations SelectedPaaSWorkloadOperations,
) *SelectedPaaSApplicationExecutor {
	spec := selectedPaaSApplicationSpec{application}
	return &SelectedPaaSApplicationExecutor{core: newSelectedPaaSWorkloadExecutor(
		spec.Name, identity, binding, authority, operations, spec.validate,
	)}
}

func (e *SelectedPaaSApplicationExecutor) Identity() runtimeexecutor.ExecutorIdentity {
	if e == nil || e.core == nil {
		return runtimeexecutor.ExecutorIdentity{}
	}
	return e.core.Identity()
}

func (e *SelectedPaaSApplicationExecutor) Execute(ctx context.Context, request runtimeexecutor.ExecutionRequest) (runtimeexecutor.ExecutionOutcome, error) {
	if e == nil || e.core == nil {
		return runtimeexecutor.ExecutionOutcome{}, errors.New("selected-PaaS application executor is not initialized")
	}
	return e.core.Execute(ctx, request)
}

func (spec selectedPaaSApplicationSpec) validate(
	request runtimeexecutor.ExecutionRequest,
	binding LocalTargetBinding,
	authority SelectedPaaSWorkloadAuthority,
) (selectedPaaSValidatedRequest, error) {
	if len(request.RuntimeTargets) != 1 || len(request.HealthTargets) == 0 || len(request.AccessBindings) != 0 {
		return selectedPaaSValidatedRequest{}, fmt.Errorf("%s selected-PaaS executor requires exactly one runtime, governed health targets, and no access binding", spec.Name)
	}
	target := request.RuntimeTargets[0]
	artifact, exists := runtimeExecutorArtifactByID(request.Artifacts, firstRuntimeArtifactRef(target.ArtifactRefs))
	if !exists {
		return selectedPaaSValidatedRequest{}, fmt.Errorf("%s selected-PaaS workload artifact is absent", spec.Name)
	}
	instanceRef := spec.UnitRef + "-node-" + binding.NodeRef
	daemonBindings := len(target.DaemonBindings)
	if spec.DockerLifecycleOwner {
		if len(target.DaemonBindings) != 1 {
			return selectedPaaSValidatedRequest{}, fmt.Errorf("%s requires exactly one approved Docker daemon binding", spec.Name)
		}
		daemon := target.DaemonBindings[0]
		if daemon.Ref != "docker-default" || daemon.Engine != "docker" || daemon.SocketPath != "/var/run/docker.sock" || daemon.InstanceRef == "" {
			return selectedPaaSValidatedRequest{}, fmt.Errorf("%s daemon binding is not the approved docker-default socket", spec.Name)
		}
		instanceRef += "-daemon-" + daemon.InstanceRef
		daemonBindings = 0
	}
	if target.OwnerKind != "module" || target.OwnerRef != spec.ModuleRef || target.OwnerContractHash != authority.ModuleContractHash ||
		target.ProviderRef != spec.ProviderRef() || target.ProviderContractHash != authority.ProviderContractHash ||
		target.ModuleRef != spec.ModuleRef || target.ModuleContractHash != authority.ModuleContractHash ||
		target.UnitRef != spec.UnitRef || target.UnitContractHash != authority.UnitContractHash ||
		!spec.admitsUnitContract(target) ||
		target.RuntimeKind != "container" || target.RuntimeDelivery != "selected-paas" || target.RuntimeEngine != "docker" ||
		target.WorkloadRef != spec.WorkloadRef || target.InstanceRef != instanceRef ||
		target.ExecutionChannelRef != binding.ExecutionChannelRef ||
		!slices.Equal(target.SiteRefs, []string{binding.SiteRef}) || !slices.Equal(target.NodeRefs, []string{binding.NodeRef}) ||
		daemonBindings != 0 || len(target.AccessCapabilities) != 0 || len(target.AccessBindingRefs) != 0 ||
		len(target.BackupTargetCapabilities) != 0 || len(target.BackupTargetBindingRefs) != 0 ||
		!slices.Equal(target.ArtifactRefs, []string{artifact.ID}) {
		return selectedPaaSValidatedRequest{}, fmt.Errorf("runtime target is not the exact bound %s selected-PaaS contract", spec.Name)
	}
	adapterArtifacts, err := validateSelectedPaaSRuntimeAdapter(target.RuntimeAdapter, request.Artifacts, authority.RuntimeAdapter)
	if err != nil {
		return selectedPaaSValidatedRequest{}, err
	}
	if artifact.ID != spec.ArtifactRef+"-instance-"+instanceRef || artifact.Kind != "native-config" ||
		artifact.Format != "json" || artifact.Mode != "0640" || artifact.OwnerKind != "render-instance" ||
		artifact.OwnerRef != instanceRef || artifact.OwnerContractHash != authority.UnitContractHash ||
		artifact.ProviderRef != spec.ProviderRef() || artifact.ProviderContractHash != authority.ProviderContractHash ||
		artifact.ModuleRef != spec.ModuleRef || artifact.ModuleContractHash != authority.ModuleContractHash ||
		artifact.UnitRef != spec.UnitRef || artifact.UnitContractHash != authority.UnitContractHash ||
		artifact.InstanceRef != instanceRef || artifact.OutputRef != spec.OutputRef() ||
		!slices.Equal(artifact.SiteRefs, target.SiteRefs) || !slices.Equal(artifact.NodeRefs, target.NodeRefs) ||
		len(artifact.Content) == 0 || len(artifact.Content) > spec.MaxBundleBytes {
		return selectedPaaSValidatedRequest{}, fmt.Errorf("artifact is not the exact target-bound %s workload bundle", spec.Name)
	}
	sum := sha256.Sum256(artifact.Content)
	if artifact.Digest != "sha256:"+hex.EncodeToString(sum[:]) {
		return selectedPaaSValidatedRequest{}, fmt.Errorf("%s artifact digest does not match immutable content", spec.Name)
	}
	identity, err := spec.Parse(artifact.Content)
	if err != nil {
		return selectedPaaSValidatedRequest{}, fmt.Errorf("validate closed %s workload bundle: %w", spec.Name, err)
	}
	bundle, err := architecturev2renderer.ParseApplicationDeliveryWorkloadBundle(artifact.Content)
	if err != nil {
		return selectedPaaSValidatedRequest{}, fmt.Errorf("validate %s workload delivery envelope: %w", spec.Name, err)
	}
	entry, found := standaloneApplicationComponent(bundle.Components, bundle.EntryComponent)
	expectedEntryHealthKind := "http"
	if spec.HealthKind == "tcp" && bundle.Route.ID == "" {
		expectedEntryHealthKind = "command"
	}
	if identity.WorkloadRef != target.WorkloadRef || identity.ModuleRef != target.ModuleRef ||
		identity.SiteRef != binding.SiteRef || identity.NodeRef != binding.NodeRef || identity.InstanceRef != instanceRef ||
		bundle.WorkloadRef != identity.WorkloadRef || bundle.ModuleRef != identity.ModuleRef ||
		bundle.SiteRef != identity.SiteRef || bundle.NodeRef != identity.NodeRef || bundle.InstanceRef != identity.InstanceRef ||
		!found || entry.ID != spec.EntryComponent || entry.HealthKind != expectedEntryHealthKind ||
		target.ImageRef != entry.ImageRef || target.ImageDigest != entry.ImageDigest {
		return selectedPaaSValidatedRequest{}, fmt.Errorf("%s workload bundle differs from the authorized runtime target", spec.Name)
	}
	if err := pinSelectedPaaSApplicationHealth(spec.Application, bundle); err != nil {
		return selectedPaaSValidatedRequest{}, err
	}
	if err := spec.validateHealth(request.HealthTargets, target, authority, bundle.Route, entry); err != nil {
		return selectedPaaSValidatedRequest{}, err
	}
	deployment := SelectedPaaSWorkloadDeployment{
		WorkloadRef: bundle.WorkloadRef, ModuleRef: bundle.ModuleRef, UnitRef: target.UnitRef,
		Release: bundle.Release, SiteRef: bundle.SiteRef, NodeRef: bundle.NodeRef,
		InstanceRef: bundle.InstanceRef, ExecutionChannelRef: binding.ExecutionChannelRef,
		ArtifactRef: artifact.ID, ArtifactDigest: artifact.Digest, Bundle: append([]byte(nil), artifact.Content...),
		Route:          bundle.Route,
		RuntimeAdapter: *target.RuntimeAdapter, AdapterArtifacts: adapterArtifacts,
	}
	return selectedPaaSValidatedRequest{
		target: target, health: append([]runtimeexecutor.HealthTarget(nil), request.HealthTargets...), deployment: deployment,
		validateObservation: func(observation SelectedPaaSWorkloadObservation) error {
			return ValidateSelectedPaaSWorkloadObservation(deployment, observation)
		},
	}, nil
}

// admitsUnitContract requires the compiled contract of the application's own
// renderer or, for a bundle of an earlier release, an admitted entry image.
func (spec selectedPaaSApplicationSpec) admitsUnitContract(target runtimeexecutor.RuntimeTarget) bool {
	if !spec.AdmitsEarlierContract {
		return target.UnitContractHash == spec.RendererContract().ContractHash
	}
	_, _, admitted := architecturev2renderer.WorkloadEntryImageRelease(spec.ModuleRef, target.ImageRef, target.ImageDigest)
	return admitted
}

// pinSelectedPaaSApplicationHealth applies the application's health pin.
func pinSelectedPaaSApplicationHealth(application architecturev2renderer.Application, bundle architecturev2renderer.ApplicationDeliveryBundleDescriptor) error {
	pin := application.HealthPin
	if pin == nil {
		return nil
	}
	for _, component := range bundle.Components {
		if (component.ID == bundle.EntryComponent && (component.HealthKind != "http" || component.HealthPort != pin.Port || component.HealthPath != pin.Path)) ||
			(pin.Blocking && component.HealthFailure != "blocking") {
			return fmt.Errorf("%s component %q differs from the governed health contract", application.Name, component.ID)
		}
	}
	return nil
}

// validateSelectedPaaSApplicationObservation applies the application's own
// closed parser and HTTP status set to a runtime readback.
func validateSelectedPaaSApplicationObservation(
	application architecturev2renderer.Application,
	deployment SelectedPaaSWorkloadDeployment,
	observation SelectedPaaSWorkloadObservation,
) error {
	if _, err := application.Parse(deployment.Bundle); err != nil {
		return fmt.Errorf("validate %s workload observation contract: %w", application.Name, err)
	}
	bundle, err := architecturev2renderer.ParseApplicationDeliveryWorkloadBundle(deployment.Bundle)
	if err != nil {
		return fmt.Errorf("validate %s workload observation envelope: %w", application.Name, err)
	}
	if err := pinSelectedPaaSApplicationHealth(application, bundle); err != nil {
		return err
	}
	return validateStandaloneApplicationObservation(observation, deployment, bundle, application.ExpectedStatuses)
}

// validateHealth admits exactly the module postcondition and, only for a
// routed bundle, the runtime-owned backend probe of the entry component.
func (spec selectedPaaSApplicationSpec) validateHealth(
	health []runtimeexecutor.HealthTarget,
	target runtimeexecutor.RuntimeTarget,
	authority SelectedPaaSWorkloadAuthority,
	route architecturev2renderer.ApplicationDeliveryRouteDescriptor,
	entry architecturev2renderer.ApplicationDeliveryComponentDescriptor,
) error {
	moduleHealthID := "module-" + spec.ModuleRef + "-" + spec.HealthRef
	moduleHealth := 0
	for _, requirement := range health {
		if requirement.TargetKind == "module" {
			if requirement.RequirementID != moduleHealthID || requirement.RuntimeRequirementID != "" ||
				requirement.SourceRef != spec.HealthRef || requirement.ContractHash != authority.HealthContractHash ||
				requirement.Phase != "continuous" || requirement.Kind != spec.HealthKind || requirement.TargetRef != spec.ModuleRef ||
				requirement.Probe != nil || requirement.RouteRef != "" || requirement.BackendPoolRef != "" ||
				!slices.Equal(requirement.SiteRefs, target.SiteRefs) || !slices.Equal(requirement.NodeRefs, target.NodeRefs) {
				return fmt.Errorf("health target is not the exact %s postcondition", spec.Name)
			}
			moduleHealth++
			continue
		}
		probe := requirement.Probe
		if route.ID == "" || requirement.TargetKind != "route" || requirement.RuntimeRequirementID != target.RequirementID ||
			requirement.TargetRef != route.ID || requirement.RouteRef != route.ID ||
			requirement.BackendPoolRef == "" || requirement.BackendPoolRef != route.BackendPoolRef ||
			requirement.SourceRef != moduleHealthID || requirement.Phase != "post-apply" || requirement.Kind != "http" ||
			probe == nil || probe.Protocol != "http" || probe.Port != entry.HealthPort ||
			probe.TimeoutSeconds != selectedPaaSApplicationProbeTimeoutSeconds ||
			probe.Method != "GET" || probe.FollowRedirects || probe.Path != entry.HealthPath ||
			!slices.Equal(probe.ExpectedStatuses, spec.ExpectedStatuses) ||
			!slices.Equal(requirement.SiteRefs, target.SiteRefs) || !slices.Equal(requirement.NodeRefs, target.NodeRefs) {
			return fmt.Errorf("route health target is not the exact runtime-owned %s backend probe", spec.Name)
		}
	}
	if moduleHealth != 1 {
		return fmt.Errorf("%s request requires exactly one module health target", spec.Name)
	}
	return nil
}
