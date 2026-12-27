package commands

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"path"
	"strings"

	"github.com/kombifyio/stackkits/internal/runtimeexecutor/nativehost"
	"github.com/kombifyio/stackkits/internal/runtimeobservation"
	stackverify "github.com/kombifyio/stackkits/internal/verify"
)

func runtimeHTTPProbeEvidence(probe stackverify.HTTPRouteProbe) (runtimeobservation.HTTPProbeEvidence, error) {
	raw, err := json.Marshal(probe)
	if err != nil {
		return runtimeobservation.HTTPProbeEvidence{}, fmt.Errorf("encode HTTP route probe evidence: %w", err)
	}
	sum := sha256.Sum256(raw)
	digest := "sha256:" + hex.EncodeToString(sum[:])
	status := runtimeobservation.HTTPProbeUnreachable
	failureClass := probe.FailureClass
	if probe.Reached {
		status = runtimeobservation.HTTPProbeReachable
	} else if failureClass == "" {
		failureClass = "http-status"
	}
	return runtimeobservation.HTTPProbeEvidence{
		Vantage: probe.Vantage, ObservedAt: probe.ObservedAt.UTC(), WorkloadRef: probe.WorkloadRef,
		ServiceRef: probe.ServiceRef, RouteRef: probe.RouteRef, URL: probe.URL, Method: probe.Method,
		Status: status, Reached: probe.Reached, StatusCode: probe.StatusCode,
		FailureClass:   failureClass,
		ObservationRef: "runtime-observation://http-probe/" + strings.TrimPrefix(digest, "sha256:"), ObservationDigest: digest,
	}, nil
}

func runtimeObservationCloudVerification(observation *nativehost.CloudCoreVerifyObservation) (string, map[string]string, error) {
	probes := map[string]string{}
	if observation == nil {
		return "", probes, nil
	}
	raw, err := json.Marshal(observation)
	if err != nil {
		return "", nil, fmt.Errorf("encode live Cloud verification observation: %w", err)
	}
	sum := sha256.Sum256(raw)
	for _, probe := range observation.Probes {
		probes[probe.RequirementID] = probe.Status
	}
	return "sha256:" + hex.EncodeToString(sum[:]), probes, nil
}

func runtimeObservationLinkDigest(verification *nativehost.FederationLinkVerification) (string, error) {
	if verification == nil {
		return "", nil
	}
	raw, err := json.Marshal(verification)
	if err != nil {
		return "", fmt.Errorf("encode live inter-site link verification: %w", err)
	}
	sum := sha256.Sum256(raw)
	return "sha256:" + hex.EncodeToString(sum[:]), nil
}

func runtimeObservationCloudServices(observation *nativehost.CloudCoreVerifyObservation) map[string]nativehost.BasementCoreServiceObservation {
	result := map[string]nativehost.BasementCoreServiceObservation{}
	if observation == nil {
		return result
	}
	serviceRefs := map[string]string{"hub": "base", "pocketid": "id", "tinyauth": "auth", "coolify": "coolify"}
	for _, service := range observation.Services {
		if ref := serviceRefs[service.Ref]; ref != "" {
			result[ref] = service
		}
	}
	return result
}

func newRuntimeObservation(input architectureV2RuntimeObservationInput, stackID string, scope runtimeObservationScope) runtimeobservation.Observation {
	hash := strings.TrimPrefix(input.Apply.ResultHash, "sha256:")
	links := []runtimeobservation.EvidenceLink{
		{Kind: "resolved-plan", Ref: path.Join(input.Plan.OutputRoot(), ".stackkit/resolved-plan.json"), Digest: input.Plan.Binding().PlanHash},
		{Kind: "apply-result", Ref: ".stackkit/evidence/apply/results/" + hash + ".json", Digest: input.Apply.ResultHash},
		{Kind: "apply-result-receipt", Ref: ".stackkit/evidence/apply/receipts/" + hash + ".json"},
	}
	if input.AccessEvidence {
		links = append(links, runtimeobservation.EvidenceLink{Kind: "access-manifest", Ref: ".stackkit/access.json"})
	}
	if input.RolloutEvidence {
		links = append(links,
			runtimeobservation.EvidenceLink{Kind: "rollout-log", Ref: ".stackkit/logs/" + input.RunID + ".jsonl"},
			runtimeobservation.EvidenceLink{Kind: "rollout-summary", Ref: ".stackkit/runs/" + input.RunID + "/summary.json"},
		)
	}
	if input.CloudVerify != nil {
		for _, artifact := range input.Plan.ApplyRequirements().Artifacts {
			// The verified Core artifact is the Compose artifact, or the Core
			// OpenTofu root main.tf under the opentofu and terramate units.
			coreArtifact := artifact.Kind == "compose" ||
				(artifact.Kind == "opentofu" || artifact.Kind == "terramate") && path.Base(artifact.OutputRef) == "main.tf"
			if artifact.ProviderRef == "stackkits-cloud-core" && coreArtifact && artifact.InstanceRef == input.CloudVerify.ProjectRef {
				links = append(links, runtimeobservation.EvidenceLink{Kind: "cloud-core-artifact", Ref: artifact.OutputRef, Digest: input.CloudVerify.ArtifactDigest})
			}
		}
	}
	source := input.Source
	if source != runtimeobservation.SourceVerifiedApplyEvidence && input.ProcessChannelRefs[scope.channel] {
		source = runtimeobservation.SourceStandardProcess
	}
	return runtimeobservation.Observation{
		SchemaVersion: runtimeobservation.SchemaVersionV2, Phase: input.Phase, Source: source,
		ObservedAt: input.ObservedAt.UTC(), Live: input.Live,
		Identity: runtimeobservation.Identity{
			StackID: stackID, PlanHash: input.Plan.Binding().PlanHash, ApplyResultHash: input.Apply.ResultHash, RunID: input.RunID,
			SiteRef: scope.site, NodeRef: scope.node, ExecutionChannelRef: scope.channel,
		},
		Services: []runtimeobservation.Service{}, Runtime: []runtimeobservation.RuntimeEvidence{}, Health: []runtimeobservation.HealthEvidence{}, EvidenceLinks: links,
	}
}

func runtimeObservationProcessChannelRefs(configured *architectureV2ConfiguredStandardRuntime) map[string]bool {
	refs := map[string]bool{}
	if configured == nil {
		return refs
	}
	for _, binding := range configured.bindings {
		if channelRef := strings.TrimSpace(binding.ChannelRef); channelRef != "" {
			refs[channelRef] = true
		}
	}
	return refs
}

func runtimeObservationExecutionMode(observations []runtimeobservation.Observation, processChannels map[string]bool) string {
	hasProcess, hasLocal := false, false
	for _, observation := range observations {
		if processChannels[observation.Identity.ExecutionChannelRef] {
			hasProcess = true
		} else {
			hasLocal = true
		}
	}
	switch {
	case hasProcess && hasLocal:
		return "hybrid-runtime"
	case hasProcess:
		return "standard-process"
	default:
		return "local-runtime"
	}
}

func observationScope(siteRefs, nodeRefs []string, hostChannel map[string]string, input architectureV2RuntimeObservationInput) (runtimeObservationScope, error) {
	if len(siteRefs) != 1 || len(nodeRefs) != 1 {
		return runtimeObservationScope{}, errors.New("requires exactly one Site and node")
	}
	scope := runtimeObservationScope{site: siteRefs[0], node: nodeRefs[0], channel: hostChannel[nodeRefs[0]]}
	if scope.channel == "" && scope.site == input.FallbackSiteRef && scope.node == input.FallbackNodeRef {
		scope.channel = input.FallbackChannelRef
	}
	if scope.channel == "" && input.ConfiguredRuntime != nil {
		for _, binding := range input.ConfiguredRuntime.bindings {
			if binding.SiteRef != scope.site || binding.NodeRef != scope.node {
				continue
			}
			if scope.channel != "" {
				return runtimeObservationScope{}, errors.New("has more than one execution channel")
			}
			scope.channel = strings.TrimSpace(binding.ChannelRef)
		}
	}
	if scope.channel == "" {
		return runtimeObservationScope{}, errors.New("has no exact execution channel")
	}
	return scope, nil
}

func scopeMatches(siteRefs, nodeRefs []string, scope runtimeObservationScope) bool {
	return len(siteRefs) == 1 && len(nodeRefs) == 1 && siteRefs[0] == scope.site && nodeRefs[0] == scope.node
}

func runtimeObservationServicePlacements(projection runtimeObservationPlanProjection, input architectureV2RuntimeObservationInput) []runtimeObservationServicePlacement {
	var result []runtimeObservationServicePlacement
	for _, module := range projection.Modules {
		for _, unit := range module.RenderUnits {
			instances := unit.Instances
			if len(instances) == 0 && input.FallbackSiteRef != "" && input.FallbackNodeRef != "" {
				instances = append(instances, struct {
					ID      string `json:"id"`
					SiteRef string `json:"siteRef"`
					NodeRef string `json:"nodeRef"`
				}{SiteRef: input.FallbackSiteRef, NodeRef: input.FallbackNodeRef})
			}
			for _, endpoint := range unit.ServiceEndpoints {
				ref := architectureV2AccessServiceKey(endpoint.ServiceRef)
				if ref == "" {
					continue
				}
				for _, instance := range instances {
					result = append(result, runtimeObservationServicePlacement{ref: ref, healthRef: endpoint.HealthRef, instanceRef: instance.ID, site: instance.SiteRef, node: instance.NodeRef})
				}
			}
		}
	}
	return result
}

// runtimeObservationServiceStatus derives process state from runtime evidence
// for the exact rendered instance. A health result is intentionally excluded:
// a reachable probe can coexist with a stale or independently managed runtime.
func runtimeObservationServiceStatus(evidence []runtimeobservation.RuntimeEvidence, instanceRef string) runtimeobservation.ServiceStatus {
	if strings.TrimSpace(instanceRef) == "" {
		return runtimeobservation.StatusUnknown
	}
	status := runtimeobservation.StatusUnknown
	for _, item := range evidence {
		if item.InstanceRef != instanceRef {
			continue
		}
		candidate := runtimeObservationStatus(item.Status)
		if candidate == runtimeobservation.StatusError {
			return candidate
		}
		if candidate == runtimeobservation.StatusRunning || (candidate == runtimeobservation.StatusStarting && status == runtimeobservation.StatusUnknown) {
			status = candidate
		}
		if candidate == runtimeobservation.StatusStopped && status == runtimeobservation.StatusUnknown {
			status = candidate
		}
	}
	return status
}

func runtimeObservationStatus(value string) runtimeobservation.ServiceStatus {
	switch strings.ToLower(strings.TrimSpace(value)) {
	case "running", "ready", "applied", "succeeded", "success", "healthy", "enforced":
		return runtimeobservation.StatusRunning
	case "starting", "pending", "queued", "in-progress":
		return runtimeobservation.StatusStarting
	case "stopped", "removed", "absent":
		return runtimeobservation.StatusStopped
	case "failed", "error", "unhealthy", "recovery-required":
		return runtimeobservation.StatusError
	default:
		return runtimeobservation.StatusUnknown
	}
}
