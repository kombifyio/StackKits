package nativehost

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"reflect"
	"slices"
	"sort"
	"strings"

	"github.com/kombifyio/stackkits/contracts/runtimeexecutor"
	"github.com/kombifyio/stackkits/internal/architecturev2renderer"
)

// SelectedPaaSWorkloadAuthority is catalog authority fixed by product-owned
// adapter registration. Workload request data can never supply these hashes.
type SelectedPaaSWorkloadAuthority struct {
	ProviderContractHash string
	ModuleContractHash   string
	UnitContractHash     string
	HealthContractHash   string
	RuntimeAdapter       SelectedPaaSRuntimeAdapterAuthority
}

type SelectedPaaSRuntimeAdapterAgentAuthority struct {
	ID                 string
	ModuleRef          string
	ModuleVersion      string
	ModuleContractHash string
}

// SelectedPaaSRuntimeAdapterAuthority identifies the one adapter
// implementation an Application Kit is allowed to call.
type SelectedPaaSRuntimeAdapterAuthority struct {
	ID                   string
	ProviderRef          string
	ProviderVersion      string
	ProviderContractHash string
	ModuleRef            string
	ModuleVersion        string
	ModuleContractHash   string
	Agents               []SelectedPaaSRuntimeAdapterAgentAuthority
}

// SelectedPaaSWorkloadDeployment is a defensive, provider-neutral request to
// an already selected PaaS integration. Bundle contains only a validated
// workload graph and opaque secret references, never secret material.
type SelectedPaaSWorkloadDeployment struct {
	WorkloadRef         string
	ModuleRef           string
	UnitRef             string
	Release             string
	SiteRef             string
	NodeRef             string
	InstanceRef         string
	ExecutionChannelRef string
	ArtifactRef         string
	ArtifactDigest      string
	Bundle              []byte
	Route               architecturev2renderer.ApplicationDeliveryRouteDescriptor
	RuntimeAdapter      runtimeexecutor.RuntimeAdapterBinding
	// RuntimeAdapterCapabilities is copied only from the verified Plan's exact
	// workload-scoped adapter requirement. It is admission authority, not a
	// caller-selected feature flag.
	RuntimeAdapterCapabilities []string
	AdapterArtifacts           []runtimeexecutor.Artifact
	// GenerationTarget is the generation target of the resolved plan the
	// request carries. Operations owners that wrap the native Compose
	// project in an OpenTofu root (ADR-0045 Stage 1) switch on it; the
	// native owner ignores it.
	GenerationTarget string
}

type SelectedPaaSApplyReceipt struct {
	InstanceRef    string `json:"instanceRef"`
	ArtifactDigest string `json:"artifactDigest"`
	Status         string `json:"status"`
}

type SelectedPaaSComponentObservation struct {
	ID          string `json:"id"`
	ImageDigest string `json:"imageDigest"`
	Status      string `json:"status"`
	Health      string `json:"health"`
	Reason      string `json:"reason,omitempty"`
}

// SelectedPaaSRouteObservation is the provider-neutral service readback.
type SelectedPaaSRouteObservation struct {
	RouteRef              string `json:"routeRef"`
	ServiceRef            string `json:"serviceRef"`
	ModuleRef             string `json:"moduleRef"`
	Exposure              string `json:"exposure"`
	Protocol              string `json:"protocol"`
	UpstreamProtocol      string `json:"upstreamProtocol"`
	HealthGateRef         string `json:"healthGateRef"`
	BackendPoolRef        string `json:"backendPoolRef"`
	Host                  string `json:"host,omitempty"`
	RoutePath             string `json:"routePath"`
	Port                  int    `json:"port"`
	TargetPort            int    `json:"targetPort"`
	TLSRequired           bool   `json:"tlsRequired"`
	TLSMode               string `json:"tlsMode"`
	TLSMinVersion         string `json:"tlsMinVersion,omitempty"`
	TLSProfileRef         string `json:"tlsProfileRef,omitempty"`
	TLSIssuerRef          string `json:"tlsIssuerRef,omitempty"`
	TLSOwnerCapabilityRef string `json:"tlsOwnerCapabilityRef,omitempty"`
	Method                string `json:"method"`
	Path                  string `json:"path"`
	Status                string `json:"status"`
	HTTPStatus            int    `json:"httpStatus"`
}

func exactApplicationDeliveryRouteObservation(
	actual SelectedPaaSRouteObservation,
	expected architecturev2renderer.ApplicationDeliveryRouteDescriptor,
) bool {
	return actual.RouteRef == expected.ID && actual.ServiceRef == expected.ServiceRef &&
		actual.ModuleRef == expected.ModuleRef &&
		actual.Exposure == expected.Exposure && actual.Protocol == expected.Protocol &&
		actual.UpstreamProtocol == expected.UpstreamProtocol &&
		actual.HealthGateRef == expected.HealthGateRef &&
		actual.BackendPoolRef == expected.BackendPoolRef &&
		actual.Host == expected.Host && actual.RoutePath == expected.Path &&
		actual.Port == expected.Port && actual.TargetPort == expected.TargetPort &&
		actual.TLSRequired == expected.TLSRequired && actual.TLSMode == expected.TLSMode &&
		actual.TLSMinVersion == expected.TLSMinVersion &&
		actual.TLSProfileRef == expected.TLSProfileRef &&
		actual.TLSIssuerRef == expected.TLSIssuerRef &&
		actual.TLSOwnerCapabilityRef == expected.TLSOwnerCapabilityRef
}

type SelectedPaaSWorkloadObservation struct {
	WorkloadRef    string                             `json:"workloadRef"`
	Release        string                             `json:"release"`
	InstanceRef    string                             `json:"instanceRef"`
	ArtifactDigest string                             `json:"artifactDigest"`
	Status         string                             `json:"status"`
	Components     []SelectedPaaSComponentObservation `json:"components"`
	Route          SelectedPaaSRouteObservation       `json:"route"`
}

// SelectedPaaSWorkloadOperations is implemented by the selected PaaS owner.
// It intentionally has no provider/server lifecycle, lease, generation,
// endpoint selection, credential, generic command, or filesystem method.
type SelectedPaaSWorkloadOperations interface {
	ApplyWorkload(context.Context, SelectedPaaSWorkloadDeployment) (SelectedPaaSApplyReceipt, error)
	ObserveWorkload(context.Context, SelectedPaaSWorkloadDeployment) (SelectedPaaSWorkloadObservation, error)
}

// SelectedPaaSWorkloadObservationValidator is an optional extension of an
// operations owner. Existing operations implementations remain source
// compatible while restore verification can require the selected owner's
// semantic status-code and component validation.
type SelectedPaaSWorkloadObservationValidator interface {
	ValidateWorkloadObservation(SelectedPaaSWorkloadDeployment, SelectedPaaSWorkloadObservation) error
}

const (
	jellyfinWorkloadModuleRef      = "stackkits-jellyfin-runtime"
	pterodactylWorkloadModuleRef   = "stackkits-pterodactyl-runtime"
	paperlessWorkloadModuleRef     = "stackkits-paperless-runtime"
	roundcubeWorkloadModuleRef     = "stackkits-roundcube-runtime"
	stalwartWorkloadModuleRef      = "stackkits-stalwart-runtime"
	homeAssistantWorkloadModuleRef = "stackkits-home-assistant-runtime"
)

// ValidateSelectedPaaSWorkloadObservation applies the product-owned semantic
// observation contract after an operations owner has read the runtime. The
// standalone Compose prober deliberately reports the observed HTTP status but
// does not decide whether that status satisfies the selected application
// contract; restore verification must use this boundary rather than trusting
// the generic Status field.
func ValidateSelectedPaaSWorkloadObservation(
	deployment SelectedPaaSWorkloadDeployment,
	observation SelectedPaaSWorkloadObservation,
) error {
	switch deployment.ModuleRef {
	case immichWorkloadModuleRef, immichLiteWorkloadModuleRef:
		descriptor, err := architecturev2renderer.ParseImmichWorkloadBundle(deployment.Bundle)
		if err != nil {
			return fmt.Errorf("validate Immich workload observation contract: %w", err)
		}
		return validateImmichSelectedPaaSObservation(observation, deployment, descriptor)
	case cloudreveModuleRef:
		descriptor, err := architecturev2renderer.ParseCloudreveWorkloadBundle(deployment.Bundle)
		if err != nil {
			return fmt.Errorf("validate Cloudreve workload observation contract: %w", err)
		}
		return validateCloudreveObservation(observation, deployment, descriptor)
	case vaultwardenModuleRef:
		descriptor, err := architecturev2renderer.ParseVaultwardenWorkloadBundle(deployment.Bundle)
		if err != nil {
			return fmt.Errorf("validate Vaultwarden workload observation contract: %w", err)
		}
		return validateVaultwardenObservation(observation, deployment, descriptor)
	case jellyfinWorkloadModuleRef:
		return validateSelectedPaaSApplicationObservation(SelectedPaaSApplicationJellyfin, deployment, observation)
	case pterodactylWorkloadModuleRef:
		return validateSelectedPaaSApplicationObservation(SelectedPaaSApplicationPterodactyl, deployment, observation)
	case "stackkits-calagopus-runtime":
		return validateSelectedPaaSApplicationObservation(SelectedPaaSApplicationCalagopus, deployment, observation)
	case "stackkits-pelican-runtime":
		return validateSelectedPaaSApplicationObservation(SelectedPaaSApplicationPelican, deployment, observation)
	case paperlessWorkloadModuleRef:
		return validateSelectedPaaSApplicationObservation(SelectedPaaSApplicationPaperless, deployment, observation)
	case roundcubeWorkloadModuleRef:
		return validateSelectedPaaSApplicationObservation(SelectedPaaSApplicationRoundcube, deployment, observation)
	case stalwartWorkloadModuleRef:
		return validateSelectedPaaSApplicationObservation(SelectedPaaSApplicationStalwart, deployment, observation)
	case "stackkits-private-ai-runtime":
		if _, err := architecturev2renderer.ParsePrivateAIWorkloadBundle(deployment.Bundle); err != nil {
			return err
		}
		bundle, err := architecturev2renderer.ParseApplicationDeliveryWorkloadBundle(deployment.Bundle)
		if err != nil {
			return err
		}
		return validateStandaloneApplicationObservation(observation, deployment, bundle, []int{200})
	case "stackkits-anythingllm-runtime":
		return validateSelectedPaaSApplicationObservation(SelectedPaaSApplicationAnythingLLM, deployment, observation)
	case "stackkits-emby-runtime":
		return validateSelectedPaaSApplicationObservation(SelectedPaaSApplicationEmby, deployment, observation)
	case "stackkits-forgejo-runtime":
		return validateSelectedPaaSApplicationObservation(SelectedPaaSApplicationForgejo, deployment, observation)
	case "stackkits-gitea-runtime":
		return validateSelectedPaaSApplicationObservation(SelectedPaaSApplicationGitea, deployment, observation)
	case "stackkits-passbolt-runtime":
		return validateSelectedPaaSApplicationObservation(SelectedPaaSApplicationPassbolt, deployment, observation)
	case "stackkits-nextcloud-runtime":
		return validateSelectedPaaSApplicationObservation(SelectedPaaSApplicationNextcloud, deployment, observation)
	case "stackkits-ente-photos-runtime":
		return validateSelectedPaaSApplicationObservation(SelectedPaaSApplicationEntePhotos, deployment, observation)
	case "stackkits-navidrome-runtime":
		return validateSelectedPaaSApplicationObservation(SelectedPaaSApplicationNavidrome, deployment, observation)
	case "stackkits-audiobookshelf-runtime":
		return validateSelectedPaaSApplicationObservation(SelectedPaaSApplicationAudiobookshelf, deployment, observation)
	case "stackkits-esphome-runtime":
		return validateSelectedPaaSApplicationObservation(SelectedPaaSApplicationEsphome, deployment, observation)
	case "stackkits-euro-office-runtime":
		return validateSelectedPaaSApplicationObservation(SelectedPaaSApplicationEurooffice, deployment, observation)
	case "stackkits-mosquitto-runtime":
		return validateSelectedPaaSApplicationObservation(SelectedPaaSApplicationMosquitto, deployment, observation)
	case "stackkits-zigbee2mqtt-runtime":
		return validateSelectedPaaSApplicationObservation(SelectedPaaSApplicationZigbee2mqtt, deployment, observation)
	case "stackkits-immich-public-proxy-runtime":
		return validateSelectedPaaSApplicationObservation(SelectedPaaSApplicationImmichPublicProxy, deployment, observation)
	case "stackkits-comfyui-runtime":
		return validateSelectedPaaSApplicationObservation(SelectedPaaSApplicationComfyUI, deployment, observation)
	case "stackkits-openhands-runtime":
		return validateSelectedPaaSApplicationObservation(SelectedPaaSApplicationOpenHands, deployment, observation)
	case "stackkits-paperclip-runtime":
		return validateSelectedPaaSApplicationObservation(SelectedPaaSApplicationPaperclip, deployment, observation)
	case "stackkits-hermes-runtime":
		return validateSelectedPaaSApplicationObservation(SelectedPaaSApplicationHermes, deployment, observation)
	case "stackkits-speechkit-runtime":
		return validateSelectedPaaSApplicationObservation(SelectedPaaSApplicationSpeechKit, deployment, observation)
	case "stackkits-immich-kiosk-runtime":
		return validateSelectedPaaSApplicationObservation(SelectedPaaSApplicationImmichKiosk, deployment, observation)
	case "stackkits-searxng-runtime":
		return validateSelectedPaaSApplicationObservation(SelectedPaaSApplicationSearxng, deployment, observation)
	case "stackkits-tika-runtime":
		return validateSelectedPaaSApplicationObservation(SelectedPaaSApplicationTika, deployment, observation)
	case "stackkits-docling-runtime":
		return validateSelectedPaaSApplicationObservation(SelectedPaaSApplicationDocling, deployment, observation)
	case "stackkits-litellm-runtime":
		return validateSelectedPaaSApplicationObservation(SelectedPaaSApplicationLitellm, deployment, observation)
	case "stackkits-qdrant-runtime":
		return validateSelectedPaaSApplicationObservation(SelectedPaaSApplicationQdrant, deployment, observation)
	case "stackkits-immich-power-tools-runtime":
		return validateSelectedPaaSApplicationObservation(SelectedPaaSApplicationImmichPowerTools, deployment, observation)
	case homeAssistantWorkloadModuleRef:
		return validateSelectedPaaSApplicationObservation(SelectedPaaSApplicationHomeAssistant, deployment, observation)
	case "stackkits-adguard-home-runtime":
		return validateSelectedPaaSApplicationObservation(SelectedPaaSApplicationAdguardHome, deployment, observation)
	case "stackkits-workbench-host-runtime":
		return validateSelectedPaaSApplicationObservation(SelectedPaaSApplicationWorkbenchHost, deployment, observation)
	case "stackkits-opencode-runtime":
		return validateSelectedPaaSApplicationObservation(SelectedPaaSApplicationOpenCode, deployment, observation)
	case "stackkits-woodpecker-runtime":
		return validateSelectedPaaSApplicationObservation(SelectedPaaSApplicationWoodpecker, deployment, observation)
	case "stackkits-forgejo-runner-runtime":
		return validateSelectedPaaSApplicationObservation(SelectedPaaSApplicationForgejoRunner, deployment, observation)
	case "stackkits-redroid-runtime":
		return validateSelectedPaaSApplicationObservation(SelectedPaaSApplicationRedroid, deployment, observation)
	case "stackkits-dockur-windows-runtime":
		return validateSelectedPaaSApplicationObservation(SelectedPaaSApplicationDockurWindows, deployment, observation)
	case "stackkits-browserless-runtime":
		return validateSelectedPaaSApplicationObservation(SelectedPaaSApplicationBrowserless, deployment, observation)
	case "stackkits-ntfy-live-runtime":
		return validateSelectedPaaSApplicationObservation(SelectedPaaSApplicationNtfyLive, deployment, observation)
	case "stackkits-n8n-runtime":
		return validateSelectedPaaSApplicationObservation(SelectedPaaSApplicationN8n, deployment, observation)
	case "stackkits-activepieces-runtime":
		return validateSelectedPaaSApplicationObservation(SelectedPaaSApplicationActivepieces, deployment, observation)
	case "stackkits-opencloud-runtime":
		return validateSelectedPaaSApplicationObservation(SelectedPaaSApplicationOpencloud, deployment, observation)
	case "stackkits-guacamole-runtime":
		return validateSelectedPaaSApplicationObservation(SelectedPaaSApplicationGuacamole, deployment, observation)
	default:
		for _, app := range architecturev2renderer.PrivateServices() {
			if deployment.ModuleRef == app.ModuleID() {
				return validateSelectedPaaSApplicationObservation(SelectedPaaSApplication(app.Slug), deployment, observation)
			}
		}
		if application, internal := internalSelectedPaaSModules[deployment.ModuleRef]; internal {
			return validateSelectedPaaSApplicationObservation(application, deployment, observation)
		}
		return errors.New("selected-PaaS workload has no product-owned observation validator")
	}
}

// selectedPaaSExpectedHTTPStatusesForModule returns the governed HTTP readiness
// status codes accepted during standalone Compose Apply for moduleRef, keeping
// Apply readiness aligned with each module's declared health contract.
func selectedPaaSExpectedHTTPStatusesForModule(moduleRef string) []int {
	moduleToApp := map[string]SelectedPaaSApplication{
		jellyfinWorkloadModuleRef:               SelectedPaaSApplicationJellyfin,
		pterodactylWorkloadModuleRef:            SelectedPaaSApplicationPterodactyl,
		"stackkits-calagopus-runtime":           SelectedPaaSApplicationCalagopus,
		"stackkits-pelican-runtime":             SelectedPaaSApplicationPelican,
		paperlessWorkloadModuleRef:              SelectedPaaSApplicationPaperless,
		roundcubeWorkloadModuleRef:              SelectedPaaSApplicationRoundcube,
		stalwartWorkloadModuleRef:               SelectedPaaSApplicationStalwart,
		"stackkits-anythingllm-runtime":         SelectedPaaSApplicationAnythingLLM,
		"stackkits-emby-runtime":                SelectedPaaSApplicationEmby,
		"stackkits-forgejo-runtime":             SelectedPaaSApplicationForgejo,
		"stackkits-gitea-runtime":               SelectedPaaSApplicationGitea,
		"stackkits-passbolt-runtime":            SelectedPaaSApplicationPassbolt,
		"stackkits-nextcloud-runtime":           SelectedPaaSApplicationNextcloud,
		"stackkits-ente-photos-runtime":         SelectedPaaSApplicationEntePhotos,
		"stackkits-navidrome-runtime":           SelectedPaaSApplicationNavidrome,
		"stackkits-audiobookshelf-runtime":      SelectedPaaSApplicationAudiobookshelf,
		"stackkits-esphome-runtime":             SelectedPaaSApplicationEsphome,
		"stackkits-euro-office-runtime":         SelectedPaaSApplicationEurooffice,
		"stackkits-mosquitto-runtime":           SelectedPaaSApplicationMosquitto,
		"stackkits-zigbee2mqtt-runtime":         SelectedPaaSApplicationZigbee2mqtt,
		"stackkits-immich-public-proxy-runtime": SelectedPaaSApplicationImmichPublicProxy,
		"stackkits-comfyui-runtime":             SelectedPaaSApplicationComfyUI,
		"stackkits-openhands-runtime":           SelectedPaaSApplicationOpenHands,
		"stackkits-paperclip-runtime":           SelectedPaaSApplicationPaperclip,
		"stackkits-hermes-runtime":              SelectedPaaSApplicationHermes,
		"stackkits-speechkit-runtime":           SelectedPaaSApplicationSpeechKit,
		"stackkits-immich-kiosk-runtime":        SelectedPaaSApplicationImmichKiosk,
		"stackkits-searxng-runtime":             SelectedPaaSApplicationSearxng,
		"stackkits-tika-runtime":                SelectedPaaSApplicationTika,
		"stackkits-docling-runtime":             SelectedPaaSApplicationDocling,
		"stackkits-litellm-runtime":             SelectedPaaSApplicationLitellm,
		"stackkits-qdrant-runtime":              SelectedPaaSApplicationQdrant,
		"stackkits-immich-power-tools-runtime":  SelectedPaaSApplicationImmichPowerTools,
		homeAssistantWorkloadModuleRef:          SelectedPaaSApplicationHomeAssistant,
		"stackkits-adguard-home-runtime":        SelectedPaaSApplicationAdguardHome,
		"stackkits-workbench-host-runtime":      SelectedPaaSApplicationWorkbenchHost,
		"stackkits-opencode-runtime":            SelectedPaaSApplicationOpenCode,
		"stackkits-woodpecker-runtime":          SelectedPaaSApplicationWoodpecker,
		"stackkits-forgejo-runner-runtime":      SelectedPaaSApplicationForgejoRunner,
		"stackkits-redroid-runtime":             SelectedPaaSApplicationRedroid,
		"stackkits-dockur-windows-runtime":      SelectedPaaSApplicationDockurWindows,
		"stackkits-browserless-runtime":         SelectedPaaSApplicationBrowserless,
		"stackkits-ntfy-live-runtime":           SelectedPaaSApplicationNtfyLive,
		"stackkits-n8n-runtime":                 SelectedPaaSApplicationN8n,
		"stackkits-activepieces-runtime":        SelectedPaaSApplicationActivepieces,
		"stackkits-opencloud-runtime":           SelectedPaaSApplicationOpencloud,
		"stackkits-guacamole-runtime":           SelectedPaaSApplicationGuacamole,
	}
	if app, ok := moduleToApp[moduleRef]; ok {
		if spec, known := selectedPaaSApplicationSpecFor(app); known && len(spec.expectedStatuses) > 0 {
			return spec.expectedStatuses
		}
	}
	if app, internal := internalSelectedPaaSModules[moduleRef]; internal {
		if spec, known := selectedPaaSApplicationSpecFor(app); known && len(spec.expectedStatuses) > 0 {
			return spec.expectedStatuses
		}
	}
	return []int{http.StatusOK, http.StatusFound}
}

func validateStandaloneApplicationObservation(
	observation SelectedPaaSWorkloadObservation,
	deployment SelectedPaaSWorkloadDeployment,
	bundle architecturev2renderer.ApplicationDeliveryBundleDescriptor,
	expectedHTTPStatuses []int,
) error {
	entry, found := standaloneApplicationComponent(bundle.Components, bundle.EntryComponent)
	unroutedCommandHealth := found && bundle.Route.ID == "" && entry.HealthKind == "command"
	if deployment.WorkloadRef != bundle.WorkloadRef || deployment.ModuleRef != bundle.ModuleRef ||
		deployment.Release != bundle.Release || deployment.SiteRef != bundle.SiteRef ||
		deployment.NodeRef != bundle.NodeRef || deployment.InstanceRef != bundle.InstanceRef ||
		!reflect.DeepEqual(deployment.Route, bundle.Route) || observation.WorkloadRef != deployment.WorkloadRef ||
		observation.Release != deployment.Release || observation.InstanceRef != deployment.InstanceRef ||
		observation.ArtifactDigest != deployment.ArtifactDigest ||
		!exactApplicationDeliveryRouteObservation(observation.Route, bundle.Route) ||
		observation.Route.Status != "healthy" ||
		(!unroutedCommandHealth && !slices.Contains(expectedHTTPStatuses, observation.Route.HTTPStatus)) ||
		len(observation.Components) != len(bundle.Components) {
		return errors.New("selected-PaaS observation does not prove the exact running workload and route")
	}
	if !unroutedCommandHealth {
		if !found || entry.HealthKind != "http" || entry.HealthPath == "" || observation.Route.Method != "GET" || observation.Route.Path != entry.HealthPath {
			return errors.New("selected-PaaS observation does not prove the exact workload health route")
		}
	} else {
		if bundle.ServicePort <= 0 || observation.Route.Method != "TCP" || observation.Route.Path != "" || observation.Route.HTTPStatus != 0 {
			return errors.New("selected-PaaS observation does not prove TCP readiness for the unrouted command-health workload")
		}
	}
	seen := make(map[string]struct{}, len(observation.Components))
	degraded := false
	for _, actual := range observation.Components {
		if _, duplicate := seen[actual.ID]; duplicate {
			return errors.New("selected-PaaS observation repeats a workload component")
		}
		seen[actual.ID] = struct{}{}
		expected, found := standaloneApplicationComponent(bundle.Components, actual.ID)
		if !found || actual.ImageDigest != expected.ImageDigest {
			return errors.New("selected-PaaS observation does not prove the exact workload component image")
		}
		wantStatus, wantHealth := "running", "healthy"
		if expected.Lifecycle == "one-shot" {
			wantStatus, wantHealth = "completed", "completed"
		}
		if actual.Status == wantStatus && actual.Health == wantHealth && actual.Reason == "" {
			continue
		}
		if expected.HealthFailure != "degraded" || actual.Status != "degraded" ||
			actual.Reason == "" || actual.Health == "healthy" || actual.Health == "completed" {
			return errors.New("selected-PaaS observation does not prove the exact workload component state")
		}
		degraded = true
	}
	wantWorkloadStatus := "running"
	if degraded {
		wantWorkloadStatus = "degraded"
	}
	if observation.Status != wantWorkloadStatus {
		return errors.New("selected-PaaS observation does not report the workload health impact")
	}
	return nil
}

func standaloneApplicationComponent(
	components []architecturev2renderer.ApplicationDeliveryComponentDescriptor,
	id string,
) (architecturev2renderer.ApplicationDeliveryComponentDescriptor, bool) {
	index := slices.IndexFunc(components, func(component architecturev2renderer.ApplicationDeliveryComponentDescriptor) bool {
		return component.ID == id
	})
	if index < 0 {
		return architecturev2renderer.ApplicationDeliveryComponentDescriptor{}, false
	}
	return components[index], true
}

type selectedPaaSValidatedRequest struct {
	target              runtimeexecutor.RuntimeTarget
	health              []runtimeexecutor.HealthTarget
	deployment          SelectedPaaSWorkloadDeployment
	validateObservation func(SelectedPaaSWorkloadObservation) error
}

type selectedPaaSRequestValidator func(
	runtimeexecutor.ExecutionRequest,
	LocalTargetBinding,
	SelectedPaaSWorkloadAuthority,
) (selectedPaaSValidatedRequest, error)

type selectedPaaSWorkloadExecutor struct {
	productName string
	identity    runtimeexecutor.ExecutorIdentity
	binding     LocalTargetBinding
	authority   SelectedPaaSWorkloadAuthority
	operations  SelectedPaaSWorkloadOperations
	validate    selectedPaaSRequestValidator
}

func newSelectedPaaSWorkloadExecutor(
	productName string,
	identity runtimeexecutor.ExecutorIdentity,
	binding LocalTargetBinding,
	authority SelectedPaaSWorkloadAuthority,
	operations SelectedPaaSWorkloadOperations,
	validate selectedPaaSRequestValidator,
) *selectedPaaSWorkloadExecutor {
	return &selectedPaaSWorkloadExecutor{
		productName: productName, identity: identity, binding: binding,
		authority: authority, operations: operations, validate: validate,
	}
}

func (executor *selectedPaaSWorkloadExecutor) Identity() runtimeexecutor.ExecutorIdentity {
	if executor == nil {
		return runtimeexecutor.ExecutorIdentity{}
	}
	return executor.identity
}

func (executor *selectedPaaSWorkloadExecutor) Execute(
	ctx context.Context,
	request runtimeexecutor.ExecutionRequest,
) (runtimeexecutor.ExecutionOutcome, error) {
	if ctx == nil {
		return runtimeexecutor.ExecutionOutcome{}, errors.New("selected-PaaS workload executor requires a context")
	}
	if executor == nil || executor.operations == nil || executor.validate == nil ||
		strings.TrimSpace(executor.productName) == "" ||
		strings.TrimSpace(executor.binding.SiteRef) == "" ||
		strings.TrimSpace(executor.binding.NodeRef) == "" ||
		strings.TrimSpace(executor.binding.ExecutionChannelRef) == "" ||
		!validCoreHostBootstrapDigest(executor.authority.ProviderContractHash) ||
		!validCoreHostBootstrapDigest(executor.authority.ModuleContractHash) ||
		!validCoreHostBootstrapDigest(executor.authority.UnitContractHash) ||
		!validCoreHostBootstrapDigest(executor.authority.HealthContractHash) ||
		!validSelectedPaaSRuntimeAdapterAuthority(executor.authority.RuntimeAdapter) {
		return runtimeexecutor.ExecutionOutcome{}, errors.New(
			"selected-PaaS workload executor requires one authenticated target and exact catalog authority",
		)
	}
	validated, err := executor.validate(request, executor.binding, executor.authority)
	if err != nil {
		return runtimeexecutor.ExecutionOutcome{}, err
	}
	if validated.deployment.GenerationTarget, err = GenerationTargetFromArtifacts(request.Artifacts); err != nil {
		return runtimeexecutor.ExecutionOutcome{}, err
	}
	receipt, err := executor.operations.ApplyWorkload(
		ctx, defensiveSelectedPaaSDeployment(validated.deployment),
	)
	if err != nil {
		return runtimeexecutor.ExecutionOutcome{}, fmt.Errorf(
			"apply exact %s selected-PaaS workload bundle: %w", executor.productName, err,
		)
	}
	if receipt.InstanceRef != validated.deployment.InstanceRef ||
		receipt.ArtifactDigest != validated.deployment.ArtifactDigest ||
		receipt.Status != "applied" {
		return runtimeexecutor.ExecutionOutcome{}, errors.New(
			"selected-PaaS apply receipt does not bind the exact target and artifact",
		)
	}
	observation, err := executor.operations.ObserveWorkload(
		ctx, defensiveSelectedPaaSDeployment(validated.deployment),
	)
	if err != nil {
		return runtimeexecutor.ExecutionOutcome{}, fmt.Errorf(
			"observe exact %s selected-PaaS workload bundle: %w", executor.productName, err,
		)
	}
	observation.Components = append([]SelectedPaaSComponentObservation(nil), observation.Components...)
	sort.Slice(observation.Components, func(i, j int) bool {
		return observation.Components[i].ID < observation.Components[j].ID
	})
	if err := validated.validateObservation(observation); err != nil {
		return runtimeexecutor.ExecutionOutcome{}, err
	}
	evidence, err := json.Marshal(struct {
		Apply       SelectedPaaSApplyReceipt        `json:"apply"`
		Observation SelectedPaaSWorkloadObservation `json:"observation"`
	}{Apply: receipt, Observation: observation})
	if err != nil {
		return runtimeexecutor.ExecutionOutcome{}, fmt.Errorf(
			"marshal %s selected-PaaS evidence: %w", executor.productName, err,
		)
	}
	digestBytes := sha256.Sum256(evidence)
	digest := "sha256:" + hex.EncodeToString(digestBytes[:])
	healthOutcomes := make([]runtimeexecutor.HealthOutcome, len(validated.health))
	for index, requirement := range validated.health {
		healthOutcomes[index] = runtimeexecutor.HealthOutcome{
			RequirementID: requirement.RequirementID,
			TargetRef:     requirement.TargetRef,
			Status:        runtimeexecutor.HealthStatusHealthy,
			ObservationRef: "health-observation://selected-paas/" +
				validated.target.InstanceRef + "/" + requirement.RequirementID,
			ObservationDigest: digest,
		}
	}
	return runtimeexecutor.ExecutionOutcome{
		Runtime: []runtimeexecutor.RuntimeOutcome{{
			RequirementID: validated.target.RequirementID,
			InstanceRef:   validated.target.InstanceRef,
			Status:        runtimeexecutor.RuntimeStatusApplied,
			ObservationRef: "runtime-observation://selected-paas/" +
				validated.target.InstanceRef,
			ObservationDigest: digest,
		}},
		Health: healthOutcomes,
	}, nil
}

func validSelectedPaaSRuntimeAdapterAuthority(authority SelectedPaaSRuntimeAdapterAuthority) bool {
	if strings.TrimSpace(authority.ID) == "" || strings.TrimSpace(authority.ProviderRef) == "" ||
		strings.TrimSpace(authority.ProviderVersion) == "" || strings.TrimSpace(authority.ModuleRef) == "" ||
		strings.TrimSpace(authority.ModuleVersion) == "" ||
		!validCoreHostBootstrapDigest(authority.ProviderContractHash) ||
		!validCoreHostBootstrapDigest(authority.ModuleContractHash) {
		return false
	}
	seen := map[string]struct{}{}
	for _, agent := range authority.Agents {
		if strings.TrimSpace(agent.ID) == "" || strings.TrimSpace(agent.ModuleRef) == "" ||
			strings.TrimSpace(agent.ModuleVersion) == "" ||
			!validCoreHostBootstrapDigest(agent.ModuleContractHash) {
			return false
		}
		if _, duplicate := seen[agent.ID]; duplicate {
			return false
		}
		seen[agent.ID] = struct{}{}
	}
	return true
}

func validateSelectedPaaSRuntimeAdapter(
	binding *runtimeexecutor.RuntimeAdapterBinding,
	artifacts []runtimeexecutor.Artifact,
	authority SelectedPaaSRuntimeAdapterAuthority,
) ([]runtimeexecutor.Artifact, error) {
	if binding == nil || binding.ID != authority.ID ||
		binding.ProviderRef != authority.ProviderRef ||
		binding.ProviderVersion != authority.ProviderVersion ||
		binding.ProviderContractHash != authority.ProviderContractHash ||
		binding.ModuleRef != authority.ModuleRef ||
		binding.ModuleVersion != authority.ModuleVersion ||
		binding.ModuleContractHash != authority.ModuleContractHash ||
		len(binding.Agents) != len(authority.Agents) {
		return nil, errors.New(
			"runtime adapter does not match the service-owned selected-PaaS authority",
		)
	}
	result := make([]runtimeexecutor.Artifact, 0, len(binding.ArtifactRefs)+len(binding.Agents))
	if err := appendSelectedPaaSAdapterArtifacts(
		&result, artifacts, binding.ProviderRef, binding.ProviderContractHash,
		binding.ModuleRef, binding.ModuleContractHash, binding.ArtifactRefs,
	); err != nil {
		return nil, err
	}
	for index, agent := range binding.Agents {
		expected := authority.Agents[index]
		if agent.ID != expected.ID || agent.ModuleRef != expected.ModuleRef ||
			agent.ModuleVersion != expected.ModuleVersion ||
			agent.ModuleContractHash != expected.ModuleContractHash {
			return nil, errors.New(
				"runtime adapter agent does not match the service-owned selected-PaaS authority",
			)
		}
		if err := appendSelectedPaaSAdapterArtifacts(
			&result, artifacts, binding.ProviderRef, binding.ProviderContractHash,
			agent.ModuleRef, agent.ModuleContractHash, agent.ArtifactRefs,
		); err != nil {
			return nil, err
		}
	}
	return result, nil
}

func appendSelectedPaaSAdapterArtifacts(
	result *[]runtimeexecutor.Artifact,
	artifacts []runtimeexecutor.Artifact,
	providerRef, providerHash, moduleRef, moduleHash string,
	refs []string,
) error {
	for _, ref := range refs {
		artifact, exists := runtimeExecutorArtifactByID(artifacts, ref)
		if !exists ||
			artifact.ExecutionClass != runtimeexecutor.ArtifactExecutionClassContractHandoff ||
			artifact.ProviderRef != providerRef || artifact.ProviderContractHash != providerHash ||
			artifact.ModuleRef != moduleRef || artifact.ModuleContractHash != moduleHash {
			return fmt.Errorf(
				"selected-PaaS adapter artifact %q does not match its exact module authority", ref,
			)
		}
		artifact.SiteRefs = append([]string(nil), artifact.SiteRefs...)
		artifact.NodeRefs = append([]string(nil), artifact.NodeRefs...)
		artifact.Content = append([]byte(nil), artifact.Content...)
		*result = append(*result, artifact)
	}
	return nil
}

func runtimeExecutorArtifactByID(
	artifacts []runtimeexecutor.Artifact,
	id string,
) (runtimeexecutor.Artifact, bool) {
	for _, artifact := range artifacts {
		if artifact.ID == id {
			return artifact, true
		}
	}
	return runtimeexecutor.Artifact{}, false
}

func firstRuntimeArtifactRef(refs []string) string {
	if len(refs) != 1 {
		return ""
	}
	return refs[0]
}

func defensiveSelectedPaaSDeployment(
	input SelectedPaaSWorkloadDeployment,
) SelectedPaaSWorkloadDeployment {
	input.Bundle = append([]byte(nil), input.Bundle...)
	request := runtimeexecutor.CloneExecutionRequest(runtimeexecutor.ExecutionRequest{
		RuntimeTargets: []runtimeexecutor.RuntimeTarget{{RuntimeAdapter: &input.RuntimeAdapter}},
		Artifacts:      input.AdapterArtifacts,
	})
	input.RuntimeAdapter = *request.RuntimeTargets[0].RuntimeAdapter
	input.AdapterArtifacts = request.Artifacts
	return input
}
