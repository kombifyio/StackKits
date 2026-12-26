package nativehost

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/kombifyio/stackkits/contracts/runtimeexecutor"
	"github.com/kombifyio/stackkits/internal/architecturev2renderer"
	"github.com/kombifyio/stackkits/internal/localevidence"
	"github.com/kombifyio/stackkits/internal/mereach"
	"github.com/kombifyio/stackkits/internal/remotereach"
)

const (
	homePrivateRemoteAccessProviderRef      = "stackkits-home-private-remote-access"
	homePrivateRemoteAccessModuleRef        = "stackkits-home-private-remote-access-runtime"
	homePrivateRemoteAccessUnitRef          = "executor-contract"
	homePrivateRemoteAccessOutputRef        = "home/remote-access/executor-contract.json"
	homePrivateRemoteAccessArtifactPrefix   = "home-private-remote-access-executor-contract-instance-"
	homePrivateRemoteAccessHealthSourceRef  = "home-private-remote-access-health"
	homePrivateRemoteAccessMaxArtifactBytes = 512 << 10

	// HomePrivateRemoteAccessPathConnector is a reach connector that is
	// installed on this node (kombify.me tunnel mode, an own Cloudflare
	// Tunnel or a Wallet-delivered token).
	HomePrivateRemoteAccessPathConnector = "reach-connector"
	// HomePrivateRemoteAccessPathMeRegistration is the homelab's own kombify
	// Me registration: the first Apply of a kombify.me homelab happens before
	// the connector can start, and `stackkit reach enable --kombify-me` follows.
	HomePrivateRemoteAccessPathMeRegistration = "kombify-me-registration"
	// HomePrivateRemoteAccessPathNone is a Modern Homelab Home that has no
	// reach path and no route that needs one: nothing outside the home
	// network reaches it through this capability.
	HomePrivateRemoteAccessPathNone = "none"
	// HomePrivateRemoteAccessPathSwitchedOff is a homelab whose Owner switched
	// its way in from outside off (stackkit reach disable). Its applications
	// answer at home only until the Owner switches it on again.
	HomePrivateRemoteAccessPathSwitchedOff = "switched-off"
	// HomePrivateRemoteAccessPathNotClosed is a way in the Owner switched off
	// of which something is still there.
	HomePrivateRemoteAccessPathNotClosed = "switched-off-not-closed"
)

// HomePrivateRemoteAccessObservation names the remote reach path that realizes
// the capability. It carries no endpoint, token or credential.
type HomePrivateRemoteAccessObservation struct {
	Path       string `json:"path"`
	Mode       string `json:"mode,omitempty"`
	ObservedAt string `json:"observedAt"`
}

// Serves reports a way in that leads to the routes from outside.
func (o HomePrivateRemoteAccessObservation) Serves() bool {
	return o.Path == HomePrivateRemoteAccessPathConnector || o.Path == HomePrivateRemoteAccessPathMeRegistration
}

// HomePrivateRemoteAccessOperations is the finite capability of the Home
// private-remote-access owner: it proves that a standard reach path exists on
// this node. It starts nothing and exposes no generic shell or credential.
type HomePrivateRemoteAccessOperations interface {
	RequireReachPath(context.Context) (HomePrivateRemoteAccessObservation, error)
}

type osHomePrivateRemoteAccessOperations struct {
	workspace string
	now       func() time.Time
}

// NewOSHomePrivateRemoteAccessOperations reads the node's reach custody.
func NewOSHomePrivateRemoteAccessOperations(workspace string) HomePrivateRemoteAccessOperations {
	return osHomePrivateRemoteAccessOperations{workspace: workspace, now: time.Now}
}

// RequireReachPath fails closed with the way to enable one when the node has
// neither a reach connector nor a kombify Me registration of its own.
func (o osHomePrivateRemoteAccessOperations) RequireReachPath(context.Context) (HomePrivateRemoteAccessObservation, error) {
	observedAt := o.now().UTC().Format(time.RFC3339Nano)
	reach := remotereach.Host{Workspace: o.workspace}
	// The Owner's decision counts before anything that could serve a route.
	if off, err := reach.SwitchedOff(); err == nil && off {
		path := HomePrivateRemoteAccessPathSwitchedOff
		if len(reach.LeftOnDisk()) != 0 {
			path = HomePrivateRemoteAccessPathNotClosed
		}
		return HomePrivateRemoteAccessObservation{Path: path, ObservedAt: observedAt}, nil
	}
	if state, err := reach.Load(); err == nil {
		return HomePrivateRemoteAccessObservation{Path: HomePrivateRemoteAccessPathConnector, Mode: state.Mode, ObservedAt: observedAt}, nil
	}
	if o.registeredHere() {
		return HomePrivateRemoteAccessObservation{Path: HomePrivateRemoteAccessPathMeRegistration, Mode: remotereach.ModeKombifyMe, ObservedAt: observedAt}, nil
	}
	return HomePrivateRemoteAccessObservation{}, errors.New("a route with exposure remote-private needs a remote reach path, and this node has none: " +
		"for a kombify.me homelab run 'stackkit reach registration enroll --email <email>' (or 'stackkit reach registration set --base <base> --key-file <file>') and then 'sudo stackkit reach enable --kombify-me'; " +
		"for your own Cloudflare Tunnel or a Wallet-delivered token apply once with the route at home only (exposure local), run 'sudo stackkit reach enable --owner-token-file <file>' " +
		"or '--wallet-item <tenant>/<item>', and apply again. Without a reach path the route would be reachable from the LAN only")
}

// registeredHere reports whether kombify Me registered the address this homelab
// runs at. A homelab on another domain keeps its registration for the sign-in
// name, and that serves no route.
func (o osHomePrivateRemoteAccessOperations) registeredHere() bool {
	registration, err := mereach.LoadRegistration(o.workspace)
	if err != nil {
		return false
	}
	address, err := localevidence.LocalIdentityRuntimeAddress(o.workspace)
	if err != nil {
		return false
	}
	domain := strings.ToLower(strings.Trim(address.Domain, "."))
	return domain == registration.Base+"."+mereach.Zone || domain == mereach.Zone && strings.EqualFold(address.SubdomainPrefix, registration.Base)
}

type modernHomePrivateRemoteAccessOperations struct {
	reach              HomePrivateRemoteAccessOperations
	remotePrivateRoute bool
	now                func() time.Time
}

// NewModernHomePrivateRemoteAccessOperations is the owner on a Modern
// Homelab's Home. The Modern Kit always requires the capability, also when
// no route is exposed remote-private. It reports the node's reach path when
// one exists and refuses as the standalone owner does when a remote-private
// route needs one; without such a route it reports that nothing is set up.
func NewModernHomePrivateRemoteAccessOperations(workspace string, remotePrivateRoute bool) HomePrivateRemoteAccessOperations {
	return modernHomePrivateRemoteAccessOperations{
		reach: NewOSHomePrivateRemoteAccessOperations(workspace), remotePrivateRoute: remotePrivateRoute, now: time.Now,
	}
}

func (o modernHomePrivateRemoteAccessOperations) RequireReachPath(ctx context.Context) (HomePrivateRemoteAccessObservation, error) {
	observation, err := o.reach.RequireReachPath(ctx)
	if err == nil || o.remotePrivateRoute {
		return observation, err
	}
	return HomePrivateRemoteAccessObservation{Path: HomePrivateRemoteAccessPathNone, ObservedAt: o.now().UTC().Format(time.RFC3339Nano)}, nil
}

// HomePrivateRemoteAccessAuthority is service-owned catalog authority selected
// at adapter registration. Request data can never define these hashes.
type HomePrivateRemoteAccessAuthority struct {
	ProviderContractHash string
	ModuleContractHash   string
	HealthContractHash   string
}

// HomePrivateRemoteAccessExecutor realizes the private-remote-access capability
// through the standard reach paths (target section 8): the remote listener
// serves remote-private routes behind the Access Gate, and this owner refuses
// an Apply that has no reach path to serve them through.
type HomePrivateRemoteAccessExecutor struct {
	identity   runtimeexecutor.ExecutorIdentity
	binding    LocalTargetBinding
	authority  HomePrivateRemoteAccessAuthority
	operations HomePrivateRemoteAccessOperations
}

func NewHomePrivateRemoteAccessExecutor(identity runtimeexecutor.ExecutorIdentity, binding LocalTargetBinding, authority HomePrivateRemoteAccessAuthority, operations HomePrivateRemoteAccessOperations) *HomePrivateRemoteAccessExecutor {
	return &HomePrivateRemoteAccessExecutor{identity: identity, binding: binding, authority: authority, operations: operations}
}

func (e *HomePrivateRemoteAccessExecutor) Identity() runtimeexecutor.ExecutorIdentity {
	return e.identity
}

func (e *HomePrivateRemoteAccessExecutor) Execute(ctx context.Context, request runtimeexecutor.ExecutionRequest) (runtimeexecutor.ExecutionOutcome, error) {
	if ctx == nil {
		return runtimeexecutor.ExecutionOutcome{}, errors.New("Home private-remote-access executor requires a context")
	}
	if e == nil || e.operations == nil || strings.TrimSpace(e.binding.SiteRef) == "" || strings.TrimSpace(e.binding.NodeRef) == "" || strings.TrimSpace(e.binding.ExecutionChannelRef) == "" ||
		!validCoreHostBootstrapDigest(e.authority.ProviderContractHash) || !validCoreHostBootstrapDigest(e.authority.ModuleContractHash) || !validCoreHostBootstrapDigest(e.authority.HealthContractHash) {
		return runtimeexecutor.ExecutionOutcome{}, errors.New("Home private-remote-access executor requires one explicit Home target binding")
	}
	if err := request.Validate(); err != nil {
		return runtimeexecutor.ExecutionOutcome{}, fmt.Errorf("validate sealed Home private-remote-access request: %w", err)
	}
	target, health, err := validateHomePrivateRemoteAccessRequest(request, e.binding, e.authority)
	if err != nil {
		return runtimeexecutor.ExecutionOutcome{}, err
	}
	observation, err := e.operations.RequireReachPath(ctx)
	if err != nil {
		return runtimeexecutor.ExecutionOutcome{}, err
	}
	evidence, err := json.Marshal(observation)
	if err != nil {
		return runtimeexecutor.ExecutionOutcome{}, fmt.Errorf("marshal Home private-remote-access evidence: %w", err)
	}
	digest := sha256.Sum256(evidence)
	digestString := "sha256:" + hex.EncodeToString(digest[:])
	return runtimeexecutor.ExecutionOutcome{
		Runtime: []runtimeexecutor.RuntimeOutcome{{RequirementID: target.RequirementID, InstanceRef: target.InstanceRef, Status: runtimeexecutor.RuntimeStatusApplied,
			ObservationRef: "runtime-observation://home-private-remote-access/" + target.InstanceRef, ObservationDigest: digestString}},
		Health: []runtimeexecutor.HealthOutcome{{RequirementID: health.RequirementID, TargetRef: health.TargetRef, Status: runtimeexecutor.HealthStatusHealthy,
			ObservationRef: "health-observation://home-private-remote-access/" + target.InstanceRef, ObservationDigest: digestString}},
	}, nil
}

//nolint:gocyclo // Keep the exact fail-closed authority checks linear and auditable at this executor boundary.
func validateHomePrivateRemoteAccessRequest(request runtimeexecutor.ExecutionRequest, binding LocalTargetBinding, authority HomePrivateRemoteAccessAuthority) (runtimeexecutor.RuntimeTarget, runtimeexecutor.HealthTarget, error) {
	emptyTarget, emptyHealth := runtimeexecutor.RuntimeTarget{}, runtimeexecutor.HealthTarget{}
	if !validCoreHostBootstrapDigest(request.RequestDigest) || len(request.RuntimeTargets) != 1 || len(request.HealthTargets) != 1 || len(request.AccessBindings) != 0 {
		return emptyTarget, emptyHealth, errors.New("Home private-remote-access executor requires exactly one runtime, one health target, and no access binding")
	}
	target := request.RuntimeTargets[0]
	contract := architecturev2renderer.HomePrivateRemoteAccessExecutorBundleRendererContract()
	if target.OwnerKind != "module" || target.OwnerRef != homePrivateRemoteAccessModuleRef || target.OwnerVersion != "" ||
		target.ProviderRef != homePrivateRemoteAccessProviderRef || target.ProviderContractHash != authority.ProviderContractHash ||
		target.ModuleRef != homePrivateRemoteAccessModuleRef || target.ModuleContractHash != authority.ModuleContractHash || target.OwnerContractHash != authority.ModuleContractHash ||
		target.UnitRef != homePrivateRemoteAccessUnitRef || target.UnitContractHash != contract.ContractHash || target.RuntimeKind != "host" || target.RuntimeDelivery != "stackkit" || target.RuntimeEngine != "" ||
		target.WorkloadRef != "" || target.ImageRef != "" || len(target.DaemonBindings) != 0 || len(target.AccessCapabilities) != 0 || len(target.AccessBindingRefs) != 0 ||
		!slices.Equal(target.SiteRefs, []string{binding.SiteRef}) || !slices.Equal(target.NodeRefs, []string{binding.NodeRef}) || target.ExecutionChannelRef != binding.ExecutionChannelRef || len(target.ArtifactRefs) != 1 {
		return emptyTarget, emptyHealth, errors.New("runtime target is not the exact bound Home private-remote-access contract")
	}
	wantInstance := homePrivateRemoteAccessUnitRef + "-node-" + binding.NodeRef
	wantArtifactID := homePrivateRemoteAccessArtifactPrefix + wantInstance
	wantRequirementID := homePrivateRemoteAccessModuleRef + "/" + homePrivateRemoteAccessUnitRef + "/" + wantInstance
	if target.RequirementID != wantRequirementID || target.InstanceRef != wantInstance || target.ArtifactRefs[0] != wantArtifactID {
		return emptyTarget, emptyHealth, errors.New("runtime target does not bind the exact node-local Home private-remote-access artifact")
	}
	health := request.HealthTargets[0]
	wantHealthRequirementID := "module-" + homePrivateRemoteAccessModuleRef + "-" + homePrivateRemoteAccessHealthSourceRef + "-node-" + binding.NodeRef
	if health.RequirementID != wantHealthRequirementID || health.SourceRef != homePrivateRemoteAccessHealthSourceRef || health.ContractHash != authority.HealthContractHash ||
		health.Phase != "post-apply" || health.Kind != "contract" || health.TargetKind != "module" || health.TargetRef != homePrivateRemoteAccessModuleRef ||
		health.RouteRef != "" || health.BackendPoolRef != "" || !slices.Equal(health.SiteRefs, target.SiteRefs) || !slices.Equal(health.NodeRefs, target.NodeRefs) {
		return emptyTarget, emptyHealth, errors.New("health target is not the exact Home private-remote-access postcondition")
	}
	artifact, err := exactOwnedArtifactWithPlanMetadata(request.Artifacts, wantArtifactID)
	if err != nil {
		return emptyTarget, emptyHealth, fmt.Errorf("select Home private-remote-access artifact: %w", err)
	}
	if artifact.Kind != "native-config" || artifact.Format != "json" || artifact.Mode != "0640" || artifact.OwnerKind != "render-instance" || artifact.OwnerRef != wantInstance ||
		artifact.OwnerContractHash != target.UnitContractHash || artifact.ProviderRef != homePrivateRemoteAccessProviderRef || artifact.ProviderContractHash != target.ProviderContractHash ||
		artifact.ModuleRef != homePrivateRemoteAccessModuleRef || artifact.ModuleContractHash != target.ModuleContractHash || artifact.UnitRef != homePrivateRemoteAccessUnitRef ||
		artifact.UnitContractHash != target.UnitContractHash || artifact.InstanceRef != wantInstance || artifact.OutputRef != homePrivateRemoteAccessOutputRef ||
		!slices.Equal(artifact.SiteRefs, target.SiteRefs) || !slices.Equal(artifact.NodeRefs, target.NodeRefs) ||
		len(artifact.Content) == 0 || len(artifact.Content) > homePrivateRemoteAccessMaxArtifactBytes {
		return emptyTarget, emptyHealth, errors.New("artifact is not the exact CUE-owned Home private-remote-access instance")
	}
	digest := sha256.Sum256(artifact.Content)
	if artifact.Digest != "sha256:"+hex.EncodeToString(digest[:]) {
		return emptyTarget, emptyHealth, errors.New("Home private-remote-access artifact digest does not match its immutable content")
	}
	return target, health, nil
}

var _ runtimeexecutor.Executor = (*HomePrivateRemoteAccessExecutor)(nil)
