package commands

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"sort"
	"strings"
	"time"

	"github.com/kombifyio/stackkits/internal/applyledger"
	"github.com/kombifyio/stackkits/internal/architecturev2"
	"github.com/kombifyio/stackkits/internal/generationartifact"
	"github.com/kombifyio/stackkits/internal/runtimeexecutor/nativehost"
	"github.com/kombifyio/stackkits/internal/runtimeobservation"
)

type architectureV2RuntimeObservationInput struct {
	Plan               generationartifact.VerifiedPlan
	Access             *accessSummary
	Phase              runtimeobservation.Phase
	Source             runtimeobservation.Source
	Live               bool
	ObservedAt         time.Time
	RunID              string
	Apply              architecturev2.ApplyResultSummary
	Outcomes           architecturev2.ApplyObservationSummary
	FallbackSiteRef    string
	FallbackNodeRef    string
	FallbackChannelRef string
	RolloutEvidence    bool
	AccessEvidence     bool
	ProcessChannelRefs map[string]bool
	// ConfiguredRuntime names the Inventory channel of a node the plan has no
	// host binding for, such as the Cloud node whose remote owners a Modern
	// Home dispatches.
	ConfiguredRuntime *architectureV2ConfiguredStandardRuntime
	CloudVerify       *nativehost.CloudCoreVerifyObservation
	// LinkVerify is this node's live inter-site link check. Without it the
	// link is projected from the recorded Apply.
	LinkVerify *nativehost.FederationLinkVerification
	Context    context.Context
	HTTPProbe  bool
	HTTPClient *http.Client
}

type architectureV2ApplyCommandResult struct {
	Checkpoint    *applyResumeReport                `json:"checkpoint,omitempty"`
	SchemaVersion string                            `json:"schemaVersion"`
	Status        string                            `json:"status"`
	Apply         architecturev2.ApplyResultSummary `json:"apply"`
	Observations  []runtimeobservation.Observation  `json:"observations"`
	EvidenceLinks []runtimeobservation.EvidenceLink `json:"evidenceLinks"`
	// Outcomes is the per-unit account of the run. It is additive on
	// stackkit.apply-result/v2: a consumer that only reads the summary keeps
	// working, and one that wants to know which module came up can.
	Outcomes *applyledger.Ledger `json:"outcomes,omitempty"`
	// ExecutionScope names the host tuple of a multi-host Apply. Units of
	// other hosts appear in Outcomes as out_of_scope.
	ExecutionScope *generationartifact.ApplyExecutionScope `json:"executionScope,omitempty"`
	// Lifecycle reports the ADR-0055 two-tier rollout state (Tier-1 safety vs.
	// Tier-2 optional application personalization) using schema
	// stackkit.lifecycle-tiers/v1.
	Lifecycle *lifecycleTiersReport `json:"lifecycle,omitempty"`
}

type runtimeObservationPlanProjection struct {
	StackID string `json:"stackId"`
	Modules []struct {
		ID          string `json:"id"`
		RenderUnits []struct {
			ServiceEndpoints []struct {
				ServiceRef string `json:"serviceRef"`
				HealthRef  string `json:"healthRef"`
			} `json:"serviceEndpoints"`
			Instances []struct {
				ID      string `json:"id"`
				SiteRef string `json:"siteRef"`
				NodeRef string `json:"nodeRef"`
			} `json:"instances"`
		} `json:"renderUnits"`
	} `json:"modules"`
}

type runtimeObservationScope struct {
	site, node, channel string
}

type runtimeObservationServicePlacement struct {
	ref, healthRef, instanceRef, site, node string
}

func buildArchitectureV2RuntimeObservations(input architectureV2RuntimeObservationInput) ([]runtimeobservation.Observation, error) {
	if len(input.Plan.Canonical()) == 0 {
		return nil, errors.New("runtime observation requires a verified ResolvedPlan")
	}
	var projection runtimeObservationPlanProjection
	if err := json.Unmarshal(input.Plan.Canonical(), &projection); err != nil {
		return nil, fmt.Errorf("decode runtime observation plan projection: %w", err)
	}
	projection.StackID = strings.TrimSpace(projection.StackID)
	if projection.StackID == "" || input.Apply.ResultHash == "" || input.ObservedAt.IsZero() || strings.TrimSpace(input.RunID) == "" {
		return nil, errors.New("runtime observation requires stack, Apply result, time, and run identities")
	}

	requirements := input.Plan.ApplyRequirements()
	hostChannel := make(map[string]string, len(requirements.Hosts))
	for _, host := range requirements.Hosts {
		if host.NodeRef != "" && host.ExecutionChannelRef != "" {
			hostChannel[host.NodeRef] = host.ExecutionChannelRef
		}
	}
	runtimeByID := make(map[string]generationartifact.ApplyRuntimeRequirement, len(requirements.RuntimeInstances))
	for _, item := range requirements.RuntimeInstances {
		runtimeByID[item.ID] = item
	}
	healthByID := make(map[string]generationartifact.ApplyHealthRequirement, len(requirements.HealthRequirements))
	for _, item := range requirements.HealthRequirements {
		healthByID[item.ID] = item
	}
	cloudDigest, cloudProbes, err := runtimeObservationCloudVerification(input.CloudVerify)
	if err != nil {
		return nil, err
	}
	linkDigest, err := runtimeObservationLinkDigest(input.LinkVerify)
	if err != nil {
		return nil, err
	}

	groups := map[runtimeObservationScope]*runtimeobservation.Observation{}
	for _, outcome := range input.Outcomes.Runtime {
		requirement, ok := runtimeByID[outcome.RequirementID]
		if !ok || requirement.InstanceRef != outcome.InstanceRef {
			return nil, fmt.Errorf("runtime observation outcome %q is not bound to the verified plan", outcome.RequirementID)
		}
		scope, err := observationScope(requirement.SiteRefs, requirement.NodeRefs, hostChannel, input)
		if err != nil {
			return nil, fmt.Errorf("runtime observation outcome %q: %w", outcome.RequirementID, err)
		}
		observation := groups[scope]
		if observation == nil {
			created := newRuntimeObservation(input, projection.StackID, scope)
			observation = &created
			groups[scope] = observation
		}
		status, observationRef, observationDigest := outcome.Status, outcome.ObservationRef, outcome.ObservationDigest
		if input.CloudVerify != nil && outcome.InstanceRef == input.CloudVerify.ProjectRef {
			status = input.CloudVerify.Status
			observationRef = "runtime-observation://cloud-core/" + input.CloudVerify.ProjectRef
			observationDigest = cloudDigest
		}
		if input.LinkVerify != nil && requirement.ModuleRef == nativehost.FederationLinkModuleRef {
			// The link's runtime is this node's own half: guard, interface and
			// custody. Handshake and relay belong to its health.
			status = input.LinkVerify.Configuration
			observationRef = "runtime-observation://federation-link/" + outcome.InstanceRef
			observationDigest = linkDigest
		}
		observation.Runtime = append(observation.Runtime, runtimeobservation.RuntimeEvidence{
			RequirementID: outcome.RequirementID, InstanceRef: outcome.InstanceRef, Status: status,
			ObservationRef: observationRef, ObservationDigest: observationDigest,
			SiteRef: scope.site, NodeRef: scope.node, ExecutionChannelRef: scope.channel,
		})
	}
	if len(groups) == 0 {
		scope := runtimeObservationScope{site: strings.TrimSpace(input.FallbackSiteRef), node: strings.TrimSpace(input.FallbackNodeRef), channel: strings.TrimSpace(input.FallbackChannelRef)}
		if scope.site == "" || scope.node == "" || scope.channel == "" {
			return nil, errors.New("runtime observation has no exact runtime or fallback Site/node/channel identity")
		}
		created := newRuntimeObservation(input, projection.StackID, scope)
		groups[scope] = &created
	}

	healthStatus := make(map[string]string, len(input.Outcomes.Health))
	for _, outcome := range input.Outcomes.Health {
		requirement, ok := healthByID[outcome.RequirementID]
		if !ok || requirement.TargetRef != outcome.TargetRef {
			return nil, fmt.Errorf("health observation outcome %q is not bound to the verified plan", outcome.RequirementID)
		}
		status, observationRef, observationDigest := outcome.Status, outcome.ObservationRef, outcome.ObservationDigest
		if liveStatus, ok := cloudProbes[outcome.RequirementID]; ok {
			status = liveStatus
			observationRef = "health-observation://cloud-core/" + outcome.RequirementID
			observationDigest = cloudDigest
		}
		if requirement.SourceRef == nativehost.FederationLinkHealthSourceRef {
			// Apply proves this node's half of the link, not the peer. Only a
			// live Verify proves more, or that the link no longer holds.
			status = nativehost.FederationLinkConfigured
			if input.LinkVerify != nil {
				status = input.LinkVerify.Status
				observationRef = "health-observation://federation-link/" + outcome.RequirementID
				observationDigest = linkDigest
			}
		}
		healthStatus[requirement.SourceRef] = status
		for scope, observation := range groups {
			if !scopeMatches(requirement.SiteRefs, requirement.NodeRefs, scope) {
				continue
			}
			observation.Health = append(observation.Health, runtimeobservation.HealthEvidence{
				RequirementID: outcome.RequirementID, TargetRef: outcome.TargetRef, SourceRef: requirement.SourceRef,
				Status: status, ObservationRef: observationRef, ObservationDigest: observationDigest,
				SiteRef: scope.site, NodeRef: scope.node,
			})
		}
	}

	placements := runtimeObservationServicePlacements(projection, input)
	cloudServices := runtimeObservationCloudServices(input.CloudVerify)
	accessByRef := map[string]accessService{}
	if input.Access != nil {
		for _, service := range input.Access.Services {
			accessByRef[service.Key] = service
		}
	}
	for scope, observation := range groups {
		seen := map[string]bool{}
		for _, placement := range placements {
			if placement.site != scope.site || placement.node != scope.node || seen[placement.ref] {
				continue
			}
			seen[placement.ref] = true
			service := runtimeobservation.Service{Ref: placement.ref, Status: runtimeobservation.StatusUnknown, Health: runtimeobservation.HealthUnknown, HealthRef: placement.healthRef}
			if access, ok := accessByRef[placement.ref]; ok {
				service.URL = access.URL
			}
			// Health proves reachability of the probe target, not that the
			// workload runtime is running. Keep those axes independent and
			// derive service status only from the bound runtime evidence.
			service.Status = runtimeObservationServiceStatus(observation.Runtime, placement.instanceRef)
			switch healthStatus[placement.healthRef] {
			case "healthy":
				service.Health = runtimeobservation.HealthHealthy
			case "unhealthy":
				service.Health = runtimeobservation.HealthUnhealthy
			case "starting":
				service.Health = runtimeobservation.HealthStarting
			case "not-required":
				service.Health = runtimeobservation.HealthNotRequired
			}
			if live, ok := cloudServices[placement.ref]; ok {
				service.Status = runtimeobservation.ServiceStatus(live.Status)
				service.Health = runtimeobservation.HealthStatus(live.Health)
			}
			observation.Services = append(observation.Services, service)
		}
		if len(observation.Services) == 0 {
			for _, access := range accessByRef {
				observation.Services = append(observation.Services, runtimeobservation.Service{Ref: access.Key, URL: access.URL, Status: runtimeobservation.StatusUnknown, Health: runtimeobservation.HealthUnknown})
			}
		}
	}
	if input.HTTPProbe {
		if err := appendArchitectureV2HTTPProbes(input, projection.StackID, requirements, hostChannel, groups); err != nil {
			return nil, err
		}
	}

	keys := make([]runtimeObservationScope, 0, len(groups))
	for scope := range groups {
		keys = append(keys, scope)
	}
	sort.Slice(keys, func(i, j int) bool {
		if keys[i].site != keys[j].site {
			return keys[i].site < keys[j].site
		}
		if keys[i].node != keys[j].node {
			return keys[i].node < keys[j].node
		}
		return keys[i].channel < keys[j].channel
	})
	result := make([]runtimeobservation.Observation, 0, len(keys))
	for _, scope := range keys {
		observation := *groups[scope]
		sort.Slice(observation.Services, func(i, j int) bool { return observation.Services[i].Ref < observation.Services[j].Ref })
		sort.Slice(observation.Runtime, func(i, j int) bool {
			return observation.Runtime[i].RequirementID < observation.Runtime[j].RequirementID
		})
		sort.Slice(observation.Health, func(i, j int) bool { return observation.Health[i].RequirementID < observation.Health[j].RequirementID })
		sort.Slice(observation.EvidenceLinks, func(i, j int) bool {
			if observation.EvidenceLinks[i].Kind != observation.EvidenceLinks[j].Kind {
				return observation.EvidenceLinks[i].Kind < observation.EvidenceLinks[j].Kind
			}
			return observation.EvidenceLinks[i].Ref < observation.EvidenceLinks[j].Ref
		})
		if err := observation.Validate(); err != nil {
			return nil, err
		}
		result = append(result, observation)
	}
	return result, nil
}
