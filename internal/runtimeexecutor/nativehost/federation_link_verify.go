package nativehost

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/kombifyio/stackkits/contracts/runtimeexecutor"
)

// Refusals of the link's Verify. Each message starts with its code.
var (
	ErrLinkHandshakeTimeout = errors.New("link_handshake_timeout: no recent WireGuard handshake with the peer; check that the other node is applied and running and that UDP 51820 reaches the Cloud server")
)

const linkStateUnverifiedCode = "link_state_unverified"

// The states of one part of FederationLinkVerification.
const (
	FederationLinkStatusVerified = "verified"
	FederationLinkStatusFailed   = "failed"

	FederationLinkPartVerified   = "verified"
	FederationLinkPartFailed     = "failed"
	FederationLinkPartMissing    = "missing"
	FederationLinkPartNotChecked = "not-checked"
)

// FederationLinkVerification is what Verify found out about this node's half
// of the inter-site link. Status is verified only when every part is; Code
// and Message name the first part that is not.
type FederationLinkVerification struct {
	Status string `json:"status"`
	// SiteKind is home or cloud; FabricRef is the opaque binding reference.
	SiteKind  string `json:"siteKind"`
	FabricRef string `json:"fabricRef"`
	// Configuration covers the lease, the member pin on Home, the guard, the
	// interface and the peer route.
	Configuration string `json:"configuration"`
	Handshake     string `json:"handshake"`
	Relay         string `json:"relay"`
	ObservedAt    string `json:"observedAt"`
	Code          string `json:"code,omitempty"`
	Message       string `json:"message,omitempty"`
}

var linkErrorCode = regexp.MustCompile(`^[a-z0-9]+(?:_[a-z0-9]+)+$`)

// fail records err as the reason the link is not verified. The errors of the
// link owner and of the member pin start with their code.
func (v *FederationLinkVerification) fail(err error) {
	v.Status, v.Code, v.Message = FederationLinkStatusFailed, linkStateUnverifiedCode, err.Error()
	if code, _, found := strings.Cut(v.Message, ":"); found && linkErrorCode.MatchString(code) {
		v.Code = code
	}
}

// VerifyAppliedFederationLink verifies this node's link contract retained in
// the sealed Product Apply request, without executing Apply again. An error
// means the request is not this node's link authority; everything found on the
// host, including a failed check, is in the result.
func VerifyAppliedFederationLink(ctx context.Context, request runtimeexecutor.ExecutionRequest, binding LocalTargetBinding, operations FederationLinkOperations) (FederationLinkVerification, error) {
	if ctx == nil || operations == nil {
		return FederationLinkVerification{}, errors.New("federation link verification requires a context and operations owner")
	}
	if err := request.Validate(); err != nil {
		return FederationLinkVerification{}, fmt.Errorf("validate applied federation link custody: %w", err)
	}
	child, authority, err := appliedFederationLinkRequest(request, binding)
	if err != nil {
		return FederationLinkVerification{}, err
	}
	evaluatedAt := time.Now().UTC()
	_, _, policy, err := validateFederationLinkRequest(child, binding, authority, evaluatedAt)
	if err != nil {
		return FederationLinkVerification{}, err
	}
	result := FederationLinkVerification{
		Status: FederationLinkStatusVerified, SiteKind: policy.SiteKind, FabricRef: policy.Binding.FabricRef,
		Configuration: FederationLinkPartVerified, Handshake: FederationLinkPartVerified, Relay: FederationLinkPartNotChecked,
	}
	observation, err := operations.VerifyInterSiteLink(ctx, cloneFederationLinkPolicy(policy))
	if ctx.Err() != nil {
		return FederationLinkVerification{}, ctx.Err()
	}
	checkedAt := time.Now().UTC()
	result.ObservedAt = checkedAt.Format(time.RFC3339Nano)
	switch {
	case errors.Is(err, ErrLinkHandshakeTimeout):
		result.Handshake = FederationLinkPartFailed
		result.fail(err)
	case err != nil:
		result.Configuration, result.Handshake = FederationLinkPartFailed, FederationLinkPartNotChecked
		result.fail(err)
	case !validFederationLinkObservation(observation, policy, FederationLinkHandshakeVerified, evaluatedAt, checkedAt):
		return FederationLinkVerification{}, errors.New("verification observation does not prove the exact federation link")
	default:
		if err := verifyLinkRelay(ctx, &result, policy, operations); err != nil {
			return FederationLinkVerification{}, err
		}
	}
	return result, nil
}

// verifyLinkRelay proves the relay path of a link whose tunnel is up. A
// failure of the custody meanwhile (lease, pin, binding) is the
// configuration's, not the relay's.
func verifyLinkRelay(ctx context.Context, result *FederationLinkVerification, policy FederationLinkExpectation, operations FederationLinkOperations) error {
	err := operations.VerifyInterSiteRelay(ctx, cloneFederationLinkPolicy(policy))
	if ctx.Err() != nil {
		return ctx.Err()
	}
	result.ObservedAt = time.Now().UTC().Format(time.RFC3339Nano)
	switch {
	case err == nil:
		result.Relay = FederationLinkPartVerified
		return nil
	case errors.Is(err, ErrLinkDataplaneMissing):
		result.Relay = FederationLinkPartMissing
	case isLinkRelayFailure(err):
		result.Relay = FederationLinkPartFailed
	default:
		result.Configuration = FederationLinkPartFailed
	}
	result.fail(err)
	return nil
}

func isLinkRelayFailure(err error) bool {
	for _, relay := range []error{ErrLinkDataplaneChanged, ErrLinkDataplaneDown, ErrLinkJoinedStateUnavailable, ErrLinkRelayUnanswered, ErrLinkRelayAnswerUnexpected, ErrLinkRelayUnreachable, ErrLinkDockerGateway} {
		if errors.Is(err, relay) {
			return true
		}
	}
	return false
}

// appliedFederationLinkRequest selects this node's link target, its health
// contract and its artifact from the sealed request.
func appliedFederationLinkRequest(root runtimeexecutor.ExecutionRequest, binding LocalTargetBinding) (runtimeexecutor.ExecutionRequest, FederationLinkAuthority, error) {
	refuse := func(reason string) (runtimeexecutor.ExecutionRequest, FederationLinkAuthority, error) {
		return runtimeexecutor.ExecutionRequest{}, FederationLinkAuthority{}, errors.New("applied runtime custody " + reason)
	}
	child := runtimeexecutor.ExecutionRequest{RequestDigest: root.RequestDigest}
	for _, target := range root.RuntimeTargets {
		if target.ModuleRef == federationLinkModuleRef && slices.Equal(target.NodeRefs, []string{binding.NodeRef}) {
			child.RuntimeTargets = append(child.RuntimeTargets, target)
		}
	}
	if len(child.RuntimeTargets) != 1 {
		return refuse("requires exactly one federation link target of this node")
	}
	target := child.RuntimeTargets[0]
	for _, health := range root.HealthTargets {
		if health.SourceRef == federationLinkHealthSourceRef && slices.Equal(health.NodeRefs, target.NodeRefs) {
			child.HealthTargets = append(child.HealthTargets, health)
		}
	}
	for _, artifact := range root.Artifacts {
		if slices.Contains(target.ArtifactRefs, artifact.ID) {
			child.Artifacts = append(child.Artifacts, artifact)
		}
	}
	if len(child.HealthTargets) != 1 {
		return refuse("requires exactly one federation link health contract of this node")
	}
	return child, FederationLinkAuthority{
		ProviderContractHash: target.ProviderContractHash, ModuleContractHash: target.ModuleContractHash,
		HealthContractHash: child.HealthTargets[0].ContractHash,
	}, nil
}
