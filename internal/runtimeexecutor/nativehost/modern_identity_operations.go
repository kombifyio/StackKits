package nativehost

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"strconv"
	"time"

	"github.com/kombifyio/stackkits/internal/fleetmember"
	"github.com/kombifyio/stackkits/internal/identity"
)

// ErrHomeIdentityListener is a Home whose sign-in state nobody could read.
var ErrHomeIdentityListener = errors.New("home_identity_listener: this Home's sign-in state listener on 127.0.0.1:" + strconv.Itoa(int(FederationLinkServicePort)) + " does not answer as it should; check the core's stackkit-server or run stackkit apply")

const (
	homeIdentityListenerAttempts = 15
	homeIdentityListenerWait     = 2 * time.Second
)

// modernHomeIdentityOperations is the Home side of the Modern identity trust
// (brief I1). Home hands out nothing at Apply: the Cloud member reads the
// revocation state and the keys from the state listener, each time with its
// own proof, once a person confirmed it. This owner proves the standing facts
// that make this safe: this node is the Authority, no other Authority's trust
// is installed here, and the listener answers and refuses a read without a
// proof. It passes on a Home without any passkey or confirmed Cloud server.
type modernHomeIdentityOperations struct {
	root string
	now  func() time.Time
}

// NewModernHomeIdentityOperations is the Home identity owner of a workspace.
func NewModernHomeIdentityOperations(workspaceRoot string) ModernHomeIdentityTrustPolicyOperations {
	return modernHomeIdentityOperations{root: workspaceRoot, now: time.Now}
}

func enforcedModernIdentity(ctx context.Context, policy ModernIdentitySiteRuntimePolicy, checks ...func(context.Context) error) (ModernIdentitySiteApplyObservation, error) {
	for _, check := range checks {
		if err := ctx.Err(); err != nil {
			return ModernIdentitySiteApplyObservation{}, err
		}
		if err := check(ctx); err != nil {
			return ModernIdentitySiteApplyObservation{}, err
		}
	}
	return ModernIdentitySiteApplyObservation{PolicyDigest: policy.PolicyDigest, Status: "enforced"}, nil
}

func readyModernIdentity(expected ModernIdentitySiteVerifyExpectation, now time.Time) ModernIdentitySiteVerifyObservation {
	return ModernIdentitySiteVerifyObservation{
		PolicyDigest: expected.PolicyDigest, Status: "ready", VerifierStatus: "enforced", DistributionStatus: "enforced", DirectionStatus: "enforced",
		ObservedAt: now.UTC().Format(time.RFC3339Nano),
	}
}

func (o modernHomeIdentityOperations) authority(context.Context) error {
	return identity.RequireHomeAuthority(o.root)
}

// listener waits: Apply reaches this owner while the core may still start.
func (o modernHomeIdentityOperations) listener(ctx context.Context) error {
	for attempt := 1; ; attempt++ {
		err := probeHomeIdentityListener(ctx)
		if err == nil || attempt == homeIdentityListenerAttempts {
			return err
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(homeIdentityListenerWait):
		}
	}
}

func (o modernHomeIdentityOperations) VerifyHomeSessions(ctx context.Context, policy ModernIdentitySiteRuntimePolicy) (ModernIdentitySiteApplyObservation, error) {
	return enforcedModernIdentity(ctx, policy, o.authority)
}

func (o modernHomeIdentityOperations) PublishRevocationStateReferences(ctx context.Context, policy ModernIdentitySiteRuntimePolicy) (ModernIdentitySiteApplyObservation, error) {
	return enforcedModernIdentity(ctx, policy, o.listener)
}

func (o modernHomeIdentityOperations) PublishVerificationKeyReferences(ctx context.Context, policy ModernIdentitySiteRuntimePolicy) (ModernIdentitySiteApplyObservation, error) {
	return enforcedModernIdentity(ctx, policy, o.listener)
}

func (o modernHomeIdentityOperations) EnforceOutboundOnlyDistribution(ctx context.Context, policy ModernIdentitySiteRuntimePolicy) (ModernIdentitySiteApplyObservation, error) {
	return enforcedModernIdentity(ctx, policy, o.authority)
}

func (o modernHomeIdentityOperations) VerifyModernHomeIdentityPolicy(ctx context.Context, expected ModernIdentitySiteVerifyExpectation) (ModernIdentitySiteVerifyObservation, error) {
	if err := VerifyModernHomeIdentity(ctx, o.root); err != nil {
		return ModernIdentitySiteVerifyObservation{}, err
	}
	return readyModernIdentity(expected, o.now()), nil
}

// VerifyModernHomeIdentity checks the Home side once, for Verify.
func VerifyModernHomeIdentity(ctx context.Context, workspaceRoot string) error {
	if err := identity.RequireHomeAuthority(workspaceRoot); err != nil {
		return err
	}
	return probeHomeIdentityListener(ctx)
}

// probeHomeIdentityListener asks this node's own state listener without a
// proof and requires exactly its refusal.
func probeHomeIdentityListener(ctx context.Context) error {
	probe, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	address := net.JoinHostPort("127.0.0.1", strconv.Itoa(int(FederationLinkServicePort)))
	request, err := http.NewRequestWithContext(probe, http.MethodGet, "http://"+address+identity.HomeJoinedStatePath, nil)
	if err != nil {
		return err
	}
	client := http.Client{
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		Transport:     &http.Transport{Proxy: nil, DisableKeepAlives: true},
	}
	response, err := client.Do(request)
	if err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return fmt.Errorf("%w: %w", ErrHomeIdentityListener, err)
	}
	defer func() { _ = response.Body.Close() }()
	body, err := io.ReadAll(io.LimitReader(response.Body, 16<<10))
	if err != nil || !identity.HomeJoinedStateRefusal(response.StatusCode, body) {
		return fmt.Errorf("%w (status %d)", ErrHomeIdentityListener, response.StatusCode)
	}
	return nil
}

// modernCloudIdentityOperations is the Cloud side (brief I1). The joined
// core's gate admits a person only by the trust Home signed for this member
// and a state at most HomeJoinedStateLaunchAge old, so a member without a
// trust, with an expired one or without a fresh state admits nobody: Apply
// passes there and Verify reports it. A trust that is not this member's is
// the one thing Apply cannot leave: it is removed, and Verify reports that
// until the server is joined again.
//
// The policy's workload verifier is enforced as closed: the joined core admits
// no route a workload credential could use (brief M2b).
type modernCloudIdentityOperations struct {
	root string
	now  func() time.Time
}

// NewModernCloudIdentityOperations is the Cloud identity owner of a workspace.
func NewModernCloudIdentityOperations(workspaceRoot string) ModernCloudIdentityVerifierPolicyOperations {
	return modernCloudIdentityOperations{root: workspaceRoot, now: time.Now}
}

func (o modernCloudIdentityOperations) trust(context.Context) error {
	custody, err := fleetmember.LoadCustody(o.root)
	if err != nil {
		return fmt.Errorf("this server is not a member of the homelab: %w", err)
	}
	return identity.WithdrawInvalidHomeMemberTrust(o.root, custody, o.now())
}

func (o modernCloudIdentityOperations) homeOnly(context.Context) error {
	return identity.RequireHomeSignInOnly(o.root)
}

func (o modernCloudIdentityOperations) ApplyInboundRevocationStateReferences(ctx context.Context, policy ModernIdentitySiteRuntimePolicy) (ModernIdentitySiteApplyObservation, error) {
	return enforcedModernIdentity(ctx, policy, func(context.Context) error {
		if enforced := int(identity.HomeJoinedStateLaunchAge / time.Second); policy.MaxStaleSeconds < enforced {
			return fmt.Errorf("member_identity_staleness: the plan allows a sign-in state of at most %d seconds, but this release admits one of up to %d", policy.MaxStaleSeconds, enforced)
		}
		return nil
	}, o.trust)
}

func (o modernCloudIdentityOperations) ApplyInboundVerificationKeyReferences(ctx context.Context, policy ModernIdentitySiteRuntimePolicy) (ModernIdentitySiteApplyObservation, error) {
	return enforcedModernIdentity(ctx, policy, o.trust)
}

func (o modernCloudIdentityOperations) VerifyCloudSessions(ctx context.Context, policy ModernIdentitySiteRuntimePolicy) (ModernIdentitySiteApplyObservation, error) {
	return enforcedModernIdentity(ctx, policy, o.homeOnly, o.trust)
}

func (o modernCloudIdentityOperations) DenyReverseDistribution(ctx context.Context, policy ModernIdentitySiteRuntimePolicy) (ModernIdentitySiteApplyObservation, error) {
	return enforcedModernIdentity(ctx, policy, o.homeOnly)
}

func (o modernCloudIdentityOperations) VerifyModernCloudIdentityPolicy(ctx context.Context, expected ModernIdentitySiteVerifyExpectation) (ModernIdentitySiteVerifyObservation, error) {
	for _, check := range []func(context.Context) error{o.homeOnly, o.trust} {
		if err := check(ctx); err != nil {
			return ModernIdentitySiteVerifyObservation{}, err
		}
	}
	return readyModernIdentity(expected, o.now()), nil
}

var (
	_ ModernHomeIdentityTrustPolicyOperations     = modernHomeIdentityOperations{}
	_ ModernCloudIdentityVerifierPolicyOperations = modernCloudIdentityOperations{}
)
