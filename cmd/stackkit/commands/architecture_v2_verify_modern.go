package commands

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"strings"
	"time"

	"github.com/kombifyio/stackkits/contracts/runtimeexecutor"
	"github.com/kombifyio/stackkits/internal/fleetmember"
	"github.com/kombifyio/stackkits/internal/generationartifact"
	"github.com/kombifyio/stackkits/internal/identity"
	"github.com/kombifyio/stackkits/internal/localevidence"
	"github.com/kombifyio/stackkits/internal/productkits"
	"github.com/kombifyio/stackkits/internal/runtimeexecutor/nativehost"
	"github.com/kombifyio/stackkits/internal/upgradelifecycle"
)

// The Home sign-in of a Modern Homelab's Cloud member.
const (
	memberIdentityWaiting = "waiting-for-home-confirmation"
	memberIdentityJoined  = "joined"
	memberIdentityStale   = "home-state-stale"
	memberIdentityInvalid = "invalid"
)

// architectureV2MemberIdentitySummary is the Cloud member's sign-in from
// Home. Only joined opens sessions there. Before the person confirms the
// member at Home it is waiting: the Access Gate refuses every launch, which
// is the expected state of a new member and not a failure.
type architectureV2MemberIdentitySummary struct {
	Status    string     `json:"status"`
	Hostnames []string   `json:"hostnames,omitempty"`
	ExpiresAt *time.Time `json:"expiresAt,omitempty"`
	StateAt   *time.Time `json:"stateAt,omitempty"`
	Code      string     `json:"code,omitempty"`
	Message   string     `json:"message,omitempty"`
}

func (s architectureV2MemberIdentitySummary) describe() string {
	switch s.Status {
	case memberIdentityWaiting:
		return s.Status + " (applications on this server open after the member is confirmed at Home)"
	case memberIdentityJoined:
		return s.Status
	default:
		return s.Status + " (" + s.Message + ")"
	}
}

// architectureV2MemberIdentity reads the trust the person installed on this
// member. Only a missing trust file means waiting; a trust that cannot be
// read, is not the pinned Home key's trust for this member, has expired or
// lost its fresh state admits nobody and is reported.
func architectureV2MemberIdentity(workspaceRoot string, custody fleetmember.Custody, now time.Time) *architectureV2MemberIdentitySummary {
	failed := func(status, code, message string) *architectureV2MemberIdentitySummary {
		return &architectureV2MemberIdentitySummary{Status: status, Code: code, Message: code + ": " + message}
	}
	status, err := identity.LoadHomeMemberJoinedStatus(workspaceRoot, custody, now)
	if errors.Is(err, fs.ErrNotExist) {
		return &architectureV2MemberIdentitySummary{Status: memberIdentityWaiting}
	}
	if err != nil {
		return failed(memberIdentityInvalid, "member_identity_invalid", "this server holds a trust that is damaged or not from its own Home for this server; join it again")
	}
	summary := &architectureV2MemberIdentitySummary{Status: memberIdentityJoined}
	switch {
	case !now.Before(status.ExpiresAt):
		summary = failed(memberIdentityInvalid, "member_identity_expired", "the trust from Home has expired and this server refuses every sign-in; join it again")
	case !status.Current:
		summary = failed(memberIdentityStale, "member_identity_stale", "this server has no recent sign-in state from Home and opens no new session")
	}
	expires := status.ExpiresAt.UTC()
	summary.Hostnames, summary.ExpiresAt, summary.StateAt = status.Hostnames, &expires, status.StateAt
	return summary
}

func architectureV2ModernPlan(plan generationartifact.VerifiedPlan) bool {
	kitSlug, _, err := architectureV2LocalVerifyIdentity(plan)
	return err == nil && kitSlug == productkits.Modern
}

// requireArchitectureV2MemberTarget refuses the OpenTofu targets on a fleet
// member: in Apply before anything on the host changes, in live Verify before
// the lookup of an Apply result such a member cannot have. The key of their
// encrypted state is derived from the Owner key, and every new root needs an
// Owner-signed preparation receipt. A member holds neither, and its closed set
// of signing domains has none for executor state.
func requireArchitectureV2MemberTarget(wd string, plan generationartifact.VerifiedPlan) error {
	if !architectureV2WorkspaceIsMember(wd) {
		return nil
	}
	target, err := upgradelifecycle.GenerationTargetForPlan(plan)
	if err != nil {
		return err
	}
	if nativehost.GenerationTargetExecutesOpenTofu(target) {
		return fmt.Errorf("member_opentofu_custody_missing: a fleet member cannot run generation target %q yet: OpenTofu state and root receipts need Owner custody, which a member never holds; only target compose runs here", target)
	}
	return nil
}

// verifyArchitectureV2ModernState verifies this node of a Modern Homelab
// under its own custody. Home runs a Basement core with the Homelab owner;
// the Cloud member runs the joined core, which has no owner binding, and
// reports the state of its sign-in from Home. Both verify their half of the
// inter-site link. A link that is not verified is part of the result, so the
// report is complete; architectureV2ModernVerifyFailure turns it into the
// failure of the command.
func verifyArchitectureV2ModernState(
	ctx context.Context,
	workspaceRoot string,
	plan generationartifact.VerifiedPlan,
	manifest generationartifact.ArtifactManifest,
	offline bool,
	appliedRequest runtimeexecutor.ExecutionRequest,
) (architectureV2OwnerVerifySummary, *architectureV2RuntimeVerifySummary, error) {
	local, err := loadArchitectureV2LocalExecution(workspaceRoot, time.Now())
	if err != nil {
		return architectureV2OwnerVerifySummary{}, nil, localApplyCustodyError(err)
	}
	ownerSummary, localBinding, err := verifyArchitectureV2OwnerCustody(workspaceRoot)
	if err != nil {
		return architectureV2OwnerVerifySummary{}, nil, err
	}
	var runtime *architectureV2RuntimeVerifySummary
	if local.member != nil {
		ownerSummary.Member.Identity = architectureV2MemberIdentity(workspaceRoot, local.member.Custody, time.Now())
		if offline {
			return ownerSummary, nil, nil
		}
		runtime, err = verifyArchitectureV2JoinedCloudState(ctx, workspaceRoot, appliedRequest, localBinding)
	} else {
		var scoped generationartifact.VerifiedPlan
		if scoped, err = local.scopedPlan(plan); err != nil {
			return ownerSummary, nil, err
		}
		ownerSummary, runtime, err = verifyArchitectureV2LocalBasementState(
			ctx, workspaceRoot, scoped, manifest, appliedRequest, ownerSummary, localBinding, offline)
	}
	if err != nil || offline {
		return ownerSummary, nil, err
	}
	link, err := nativehost.VerifyAppliedFederationLink(ctx, appliedRequest, nativehost.LocalTargetBinding{
		SiteRef: localBinding.SiteRef, NodeRef: localBinding.NodeRef, ExecutionChannelRef: localBinding.ChannelRef,
	}, nativehost.NewOSFederationLinkOperations(workspaceRoot))
	if err != nil {
		return ownerSummary, nil, fmt.Errorf("verify the inter-site link: %w", err)
	}
	runtime.FederationLink = &link
	contracts, err := verifyArchitectureV2FederationContracts(plan, appliedRequest, localBinding)
	if err != nil {
		return ownerSummary, nil, err
	}
	runtime.FederationContracts = contracts
	return ownerSummary, runtime, nil
}

// verifyArchitectureV2FederationContracts re-checks this node's federation
// policy, cross-site backup and bridge observability contracts from its
// applied request. An instance of the plan on this node that the applied
// request lacks is reported not applied. Another node's instance is neither
// checked nor failed here: that server applies and verifies it.
func verifyArchitectureV2FederationContracts(
	plan generationartifact.VerifiedPlan,
	appliedRequest runtimeexecutor.ExecutionRequest,
	localBinding localevidence.LocalBinding,
) ([]nativehost.FederationContractObservation, error) {
	checked, err := nativehost.VerifyAppliedFederationContracts(appliedRequest, nativehost.LocalTargetBinding{
		SiteRef: localBinding.SiteRef, NodeRef: localBinding.NodeRef, ExecutionChannelRef: localBinding.ChannelRef,
	})
	if err != nil {
		return nil, fmt.Errorf("verify the federation contracts of this server: %w", err)
	}
	result := make([]nativehost.FederationContractObservation, 0, len(checked))
	for _, target := range plan.ApplyRequirements().RuntimeInstances {
		owner, ok := nativehost.FederationContractOwnerForModule(target.ModuleRef)
		if !ok || len(target.SiteRefs) != 1 || len(target.NodeRefs) != 1 {
			continue
		}
		siteRef, nodeRef := target.SiteRefs[0], target.NodeRefs[0]
		if nodeRef != localBinding.NodeRef {
			result = append(result, nativehost.FederationContractObservation{
				Owner: owner, SiteRef: siteRef, NodeRef: nodeRef, Status: nativehost.FederationContractStatusOtherServer,
				Message: "the server " + nodeRef + " applies and verifies it",
			})
			continue
		}
		found := false
		for _, observation := range checked {
			if observation.Owner == owner {
				result, found = append(result, observation), true
			}
		}
		if !found {
			result = append(result, nativehost.FederationContractObservation{
				Owner: owner, SiteRef: siteRef, NodeRef: nodeRef, Status: architectureV2FederationContractNotApplied,
				Message: "this server has not applied it; run stackkit apply on this server",
			})
		}
	}
	return result, nil
}

const architectureV2FederationContractNotApplied = "not-applied"

// verifyArchitectureV2JoinedCloudState verifies the joined Cloud core and the
// applications of a Modern Homelab's Cloud member. It proves services and
// probes only: the owner lives at Home.
func verifyArchitectureV2JoinedCloudState(
	ctx context.Context,
	workspaceRoot string,
	appliedRequest runtimeexecutor.ExecutionRequest,
	localBinding localevidence.LocalBinding,
) (*architectureV2RuntimeVerifySummary, error) {
	if err := verifyArchitectureV2CloudCoreOpenTofuRoot(workspaceRoot, appliedRequest); err != nil {
		return nil, fmt.Errorf("verify live joined Cloud core: %w", err)
	}
	operations, err := nativehost.NewOSCloudJoinedCoreOperations(workspaceRoot)
	if err != nil {
		return nil, err
	}
	observation, err := nativehost.VerifyAppliedCloudCore(ctx, appliedRequest, nativehost.LocalTargetBinding{
		SiteRef: localBinding.SiteRef, NodeRef: localBinding.NodeRef, ExecutionChannelRef: localBinding.ChannelRef,
	}, operations)
	if err != nil {
		return nil, fmt.Errorf("verify live joined Cloud core: %w", err)
	}
	runtime := &architectureV2RuntimeVerifySummary{
		ExecutionMode: "local-runtime", Live: true,
		ProjectRef: observation.ProjectRef, Status: observation.Status,
		ServiceCount: len(observation.Services), ProbeCount: len(observation.Probes),
		cloud: &observation,
	}
	if err := verifyArchitectureV2AppliedWorkloads(ctx, workspaceRoot, appliedRequest, localBinding, runtime); err != nil {
		return nil, fmt.Errorf("verify live Cloud workloads: %w", err)
	}
	return runtime, nil
}

// architectureV2VerifyIncompleteError reports a Modern Homelab node whose
// report is complete but whose link or sign-in from Home is not verified.
type architectureV2VerifyIncompleteError struct{ reasons []string }

func (e *architectureV2VerifyIncompleteError) Error() string {
	return "verify failed: " + strings.Join(e.reasons, "; ")
}

// architectureV2ModernVerifyFailure is nil for every node outside a Modern
// Homelab, for a verified one, and for an offline Verify, which checks only
// recorded evidence.
func architectureV2ModernVerifyFailure(report architectureV2VerifyReport) error {
	if report.Offline {
		return nil
	}
	var reasons []string
	if member := report.Owner.Member; member != nil && member.Identity != nil && member.Identity.Code != "" {
		reasons = append(reasons, member.Identity.Message)
	}
	if runtime := report.Runtime; runtime != nil && runtime.FederationLink != nil &&
		runtime.FederationLink.Status != nativehost.FederationLinkStatusVerified {
		reasons = append(reasons, runtime.FederationLink.Message)
	}
	if runtime := report.Runtime; runtime != nil {
		for _, contract := range runtime.FederationContracts {
			if contract.Status == architectureV2FederationContractNotApplied {
				reasons = append(reasons, "federation_contract_not_applied: federation "+string(contract.Owner)+" "+contract.Message)
			}
		}
	}
	if len(reasons) == 0 {
		return nil
	}
	return &architectureV2VerifyIncompleteError{reasons: reasons}
}
