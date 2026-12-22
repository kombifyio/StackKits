package commands

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/kombifyio/stackkits/contracts/runtimeexecutor"
	"github.com/kombifyio/stackkits/internal/federationcontrol"
	"github.com/kombifyio/stackkits/internal/fleetmember"
	"github.com/kombifyio/stackkits/internal/generationartifact"
	"github.com/kombifyio/stackkits/internal/identity"
	"github.com/kombifyio/stackkits/internal/localevidence"
	"github.com/kombifyio/stackkits/internal/productkits"
	"github.com/kombifyio/stackkits/internal/runtimeexecutor/nativehost"
	"github.com/kombifyio/stackkits/internal/upgradelifecycle"
)

// architectureV2MemberIdentitySummary is the Cloud member's sign-in from
// Home. Only joined opens sessions there. Before the person confirms the
// member at Home it is waiting: the Access Gate refuses every launch, which
// is the expected state of a new member and not a failure.
type architectureV2MemberIdentitySummary struct{ identity.HomeMemberIdentity }

func (s architectureV2MemberIdentitySummary) describe() string {
	switch s.Status {
	case identity.HomeMemberIdentityWaiting:
		return s.Status + " (applications on this server open after the member is confirmed at Home)"
	case identity.HomeMemberIdentityJoined:
		return s.Status
	default:
		return s.Status + " (" + s.Message + ")"
	}
}

func architectureV2MemberIdentity(workspaceRoot string, custody fleetmember.Custody, now time.Time) *architectureV2MemberIdentitySummary {
	return &architectureV2MemberIdentitySummary{identity.LoadHomeMemberIdentity(workspaceRoot, custody, now)}
}

// printArchitectureV2MemberSignIn ends Apply on the Cloud member, whose core
// serves no MCP, with who can sign in there now.
func printArchitectureV2MemberSignIn(workspaceRoot string, custody fleetmember.Custody) {
	state := architectureV2MemberIdentity(workspaceRoot, custody, time.Now())
	if state.Status == identity.HomeMemberIdentityInvalid {
		printWarning("Sign-in from Home: %s", state.describe())
		return
	}
	printInfo("Sign-in from Home: %s", state.describe())
}

// The joined core reads Home's state every 15 seconds. Verify of a member
// whose link is verified waits for one read, so a restart or a new link a
// moment ago is no failure.
const (
	architectureV2MemberStateWait = 20 * time.Second
	architectureV2MemberStateLook = 2 * time.Second
)

func awaitArchitectureV2MemberIdentity(ctx context.Context, workspaceRoot string, custody fleetmember.Custody, linkVerified bool) (*architectureV2MemberIdentitySummary, error) {
	deadline := time.Now().Add(architectureV2MemberStateWait)
	for {
		summary := architectureV2MemberIdentity(workspaceRoot, custody, time.Now())
		if !linkVerified || summary.Status != identity.HomeMemberIdentityStale || !time.Now().Before(deadline) {
			return summary, nil
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(architectureV2MemberStateLook):
		}
	}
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
	if runtime.ModernOwners, err = verifyArchitectureV2ModernNodeOwners(ctx, workspaceRoot, plan, appliedRequest, localBinding); err != nil {
		return ownerSummary, nil, err
	}
	if local.member != nil {
		if ownerSummary.Member.Identity, err = awaitArchitectureV2MemberIdentity(ctx, workspaceRoot, local.member.Custody,
			link.Status == nativehost.FederationLinkStatusVerified); err != nil {
			return ownerSummary, nil, err
		}
	}
	return ownerSummary, runtime, nil
}

// The Modern owners each node runs itself besides the federation contracts.
const (
	architectureV2ModernOwnerControlAgent   = "control-agent"
	architectureV2ModernOwnerRemoteAccess   = "private-remote-access"
	architectureV2ModernOwnerPublication    = "publication"
	architectureV2ModernOwnerHomeIdentity   = "home-identity"
	architectureV2ModernOwnerCloudIdentity  = "cloud-identity"
	architectureV2ModernOwnerLocalBackup    = "local-backup"
	architectureV2ModernOwnerBackedUp       = "backed-up"
	architectureV2ModernOwnerNotBackedUp    = "not-backed-up"
	architectureV2ModernOwnerVerified       = "verified"
	architectureV2ModernOwnerNone           = "none"
	architectureV2ModernOwnerFailed         = "failed"
	architectureV2ModernControlAgentModule  = "stackkits-federation-control-agent-runtime"
	architectureV2ModernRemoteAccessModule  = "stackkits-home-private-remote-access-runtime"
	architectureV2ModernPublicationModule   = "stackkits-bridge-publication-runtime"
	architectureV2ModernHomeIdentityModule  = "stackkits-modern-home-identity-trust-policy-manifest"
	architectureV2ModernCloudIdentityModule = "stackkits-modern-cloud-identity-verifier-policy-manifest"
)

// architectureV2ModernOwnerSummary is one Modern node-local owner in Verify.
type architectureV2ModernOwnerSummary struct {
	Owner   string `json:"owner"`
	SiteRef string `json:"siteRef"`
	NodeRef string `json:"nodeRef"`
	Status  string `json:"status"`
	Message string `json:"message"`
}

// verifyArchitectureV2ModernNodeOwners reports the control agent, private
// remote access, publication and identity owner of a Modern Homelab per node. Another node's
// instance is that server's. An instance of this node that its applied
// request lacks is not applied, and one whose live state does not hold has
// failed. A Cloud node without a publication instance publishes nothing,
// because the compiler selects the publication module only for a declared
// publication.
func verifyArchitectureV2ModernNodeOwners(
	ctx context.Context,
	workspaceRoot string,
	plan generationartifact.VerifiedPlan,
	appliedRequest runtimeexecutor.ExecutionRequest,
	localBinding localevidence.LocalBinding,
) ([]architectureV2ModernOwnerSummary, error) {
	owners := map[string]string{
		architectureV2ModernControlAgentModule:  architectureV2ModernOwnerControlAgent,
		architectureV2ModernRemoteAccessModule:  architectureV2ModernOwnerRemoteAccess,
		architectureV2ModernPublicationModule:   architectureV2ModernOwnerPublication,
		architectureV2ModernHomeIdentityModule:  architectureV2ModernOwnerHomeIdentity,
		architectureV2ModernCloudIdentityModule: architectureV2ModernOwnerCloudIdentity,
	}
	facts, err := architectureV2ReadModernPlanFacts(plan)
	if err != nil {
		return nil, err
	}
	nodeBinding := nativehost.LocalTargetBinding{SiteRef: localBinding.SiteRef, NodeRef: localBinding.NodeRef, ExecutionChannelRef: localBinding.ChannelRef}
	var result []architectureV2ModernOwnerSummary
	publicationHere := false
	for _, target := range plan.ApplyRequirements().RuntimeInstances {
		owner, ok := owners[target.ModuleRef]
		if !ok || len(target.SiteRefs) != 1 || len(target.NodeRefs) != 1 {
			continue
		}
		summary := architectureV2ModernOwnerSummary{Owner: owner, SiteRef: target.SiteRefs[0], NodeRef: target.NodeRefs[0]}
		if summary.SiteRef != localBinding.SiteRef || summary.NodeRef != localBinding.NodeRef {
			summary.Status, summary.Message = nativehost.FederationContractStatusOtherServer, "the server "+summary.NodeRef+" applies and verifies it"
			result = append(result, summary)
			continue
		}
		publicationHere = publicationHere || owner == architectureV2ModernOwnerPublication
		if !architectureV2AppliedModuleOnNode(appliedRequest, target.ModuleRef, nodeBinding) {
			summary.Status, summary.Message = architectureV2FederationContractNotApplied, "this server has not applied it; run stackkit apply on this server"
			result = append(result, summary)
			continue
		}
		summary.Status = architectureV2ModernOwnerVerified
		switch owner {
		case architectureV2ModernOwnerControlAgent:
			summary.Message = "outbound only; this server accepts no control path from the other site"
			want, err := nativehost.AppliedFederationControlAgentRecord(appliedRequest, nodeBinding)
			if err == nil {
				err = federationcontrol.VerifyAgentPolicyRecord(workspaceRoot, time.Now(), localBinding, want)
			}
			if err != nil {
				summary.Status, summary.Message = architectureV2ModernOwnerFailed, err.Error()
			}
		case architectureV2ModernOwnerRemoteAccess:
			observation, err := nativehost.NewModernHomePrivateRemoteAccessOperations(workspaceRoot, facts.hasRemotePrivateRoute()).RequireReachPath(ctx)
			switch {
			case err != nil:
				summary.Status, summary.Message = architectureV2ModernOwnerFailed, err.Error()
			case observation.Path == nativehost.HomePrivateRemoteAccessPathNone:
				summary.Status, summary.Message = architectureV2ModernOwnerNone, "no route needs remote access and none is set up; this home is reachable only from inside"
			default:
				summary.Message = "reachable from outside through " + observation.Path
			}
		case architectureV2ModernOwnerHomeIdentity:
			if summary.Message, err = architectureV2HomeIdentityMessage(ctx, workspaceRoot, time.Now()); err != nil {
				summary.Status, summary.Message = architectureV2ModernOwnerFailed, err.Error()
			}
		case architectureV2ModernOwnerCloudIdentity:
			// The state of the trust itself is owner.member.identity.
			summary.Message = "only Home signs people in here"
			if err := identity.RequireHomeSignInOnly(workspaceRoot); err != nil {
				summary.Status, summary.Message = architectureV2ModernOwnerFailed, err.Error()
			}
		case architectureV2ModernOwnerPublication:
			summary.Status, summary.Message = architectureV2ModernOwnerFailed, nativehost.BridgePublicationUnavailableCode+": this server applied a publication it does not support"
		}
		result = append(result, summary)
	}
	result = append(result, architectureV2ModernLocalBackup(ctx, workspaceRoot, localBinding))
	if !publicationHere && localBinding.SiteRef != "" && facts.siteKind(localBinding.SiteRef) == "cloud" {
		result = append(result, architectureV2ModernOwnerSummary{
			Owner: architectureV2ModernOwnerPublication, SiteRef: localBinding.SiteRef, NodeRef: localBinding.NodeRef,
			Status: architectureV2ModernOwnerNone, Message: "the plan publishes no Home service on this server",
		})
	}
	return result, nil
}

// architectureV2HomeIdentityMessage proves Home's side of the sign-in of its
// Cloud servers and names the ones a person confirmed.
func architectureV2HomeIdentityMessage(ctx context.Context, workspaceRoot string, now time.Time) (string, error) {
	if err := nativehost.VerifyModernHomeIdentity(ctx, workspaceRoot); err != nil {
		return "", err
	}
	servers, err := identity.ListHomeJoinedServers(workspaceRoot)
	if err != nil {
		return "", err
	}
	var confirmed []string
	for _, server := range servers {
		switch {
		case !server.Member || server.Removed:
		case !now.Before(server.ExpiresAt):
			confirmed = append(confirmed, server.NodeRef+" (expired "+server.ExpiresAt.UTC().Format(time.DateOnly)+")")
		default:
			confirmed = append(confirmed, server.NodeRef+" (until "+server.ExpiresAt.UTC().Format(time.DateOnly)+")")
		}
	}
	if len(confirmed) == 0 {
		return "no Cloud server confirmed yet", nil
	}
	return "confirmed Cloud servers: " + strings.Join(confirmed, ", "), nil
}

func architectureV2AppliedModuleOnNode(applied runtimeexecutor.ExecutionRequest, moduleRef string, binding nativehost.LocalTargetBinding) bool {
	for _, target := range applied.RuntimeTargets {
		if target.ModuleRef == moduleRef && slices.Equal(target.SiteRefs, []string{binding.SiteRef}) &&
			slices.Equal(target.NodeRefs, []string{binding.NodeRef}) && target.ExecutionChannelRef == binding.ExecutionChannelRef {
			return true
		}
	}
	return false
}

// architectureV2ModernPlanFacts is the part of the canonical plan the Modern
// node-local Verify reads: route exposures and Site kinds.
type architectureV2ModernPlanFacts struct {
	Network struct {
		Routes []struct {
			Access struct {
				Exposure string `json:"exposure"`
			} `json:"access"`
		} `json:"routes"`
	} `json:"network"`
	Sites []struct {
		ID   string `json:"id"`
		Kind string `json:"kind"`
	} `json:"sites"`
}

func architectureV2ReadModernPlanFacts(plan generationartifact.VerifiedPlan) (architectureV2ModernPlanFacts, error) {
	var facts architectureV2ModernPlanFacts
	if err := json.Unmarshal(plan.Canonical(), &facts); err != nil {
		return facts, fmt.Errorf("read the Modern routes and Sites of the plan: %w", err)
	}
	return facts, nil
}

func (facts architectureV2ModernPlanFacts) hasRemotePrivateRoute() bool {
	for _, route := range facts.Network.Routes {
		if route.Access.Exposure == "remote-private" {
			return true
		}
	}
	return false
}

func (facts architectureV2ModernPlanFacts) siteKind(siteRef string) string {
	for _, site := range facts.Sites {
		if site.ID == siteRef {
			return site.Kind
		}
	}
	return ""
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
		for _, owner := range runtime.ModernOwners {
			switch owner.Status {
			case architectureV2FederationContractNotApplied:
				reasons = append(reasons, "modern_owner_not_applied: "+owner.Owner+" "+owner.Message)
			case architectureV2ModernOwnerFailed:
				reasons = append(reasons, "modern_owner_failed: "+owner.Owner+" "+owner.Message)
			}
		}
	}
	if len(reasons) == 0 {
		return nil
	}
	return &architectureV2VerifyIncompleteError{reasons: reasons}
}
