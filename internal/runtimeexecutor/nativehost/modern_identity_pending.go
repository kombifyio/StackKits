package nativehost

import "context"

// ModernIdentityUnavailableCode names a Modern identity owner this release
// does not execute: the Home trust publication and the Cloud verifier come
// with the member identity join.
const ModernIdentityUnavailableCode = "modern_identity_unavailable"

// pendingModernIdentityOperations refuses every Modern identity operation
// with the reason it is given, before the host changes. The executors keep
// their own target and policy checks; only the host side is missing.
type pendingModernIdentityOperations struct{ reason func() error }

// NewPendingModernHomeIdentityOperations and
// NewPendingModernCloudIdentityOperations are the Modern identity owners
// until the member identity join supplies their host side. reason is read on
// every call, so the stop names the current state of the node.
func NewPendingModernHomeIdentityOperations(reason func() error) ModernHomeIdentityTrustPolicyOperations {
	return pendingModernIdentityOperations{reason: reason}
}

func NewPendingModernCloudIdentityOperations(reason func() error) ModernCloudIdentityVerifierPolicyOperations {
	return pendingModernIdentityOperations{reason: reason}
}

func (o pendingModernIdentityOperations) refuse(ctx context.Context) (ModernIdentitySiteApplyObservation, error) {
	if err := ctx.Err(); err != nil {
		return ModernIdentitySiteApplyObservation{}, err
	}
	return ModernIdentitySiteApplyObservation{}, o.reason()
}

func (o pendingModernIdentityOperations) VerifyHomeSessions(ctx context.Context, _ ModernIdentitySiteRuntimePolicy) (ModernIdentitySiteApplyObservation, error) {
	return o.refuse(ctx)
}

func (o pendingModernIdentityOperations) PublishRevocationStateReferences(ctx context.Context, _ ModernIdentitySiteRuntimePolicy) (ModernIdentitySiteApplyObservation, error) {
	return o.refuse(ctx)
}

func (o pendingModernIdentityOperations) PublishVerificationKeyReferences(ctx context.Context, _ ModernIdentitySiteRuntimePolicy) (ModernIdentitySiteApplyObservation, error) {
	return o.refuse(ctx)
}

func (o pendingModernIdentityOperations) EnforceOutboundOnlyDistribution(ctx context.Context, _ ModernIdentitySiteRuntimePolicy) (ModernIdentitySiteApplyObservation, error) {
	return o.refuse(ctx)
}

func (o pendingModernIdentityOperations) ApplyInboundRevocationStateReferences(ctx context.Context, _ ModernIdentitySiteRuntimePolicy) (ModernIdentitySiteApplyObservation, error) {
	return o.refuse(ctx)
}

func (o pendingModernIdentityOperations) ApplyInboundVerificationKeyReferences(ctx context.Context, _ ModernIdentitySiteRuntimePolicy) (ModernIdentitySiteApplyObservation, error) {
	return o.refuse(ctx)
}

func (o pendingModernIdentityOperations) VerifyCloudSessions(ctx context.Context, _ ModernIdentitySiteRuntimePolicy) (ModernIdentitySiteApplyObservation, error) {
	return o.refuse(ctx)
}

func (o pendingModernIdentityOperations) DenyReverseDistribution(ctx context.Context, _ ModernIdentitySiteRuntimePolicy) (ModernIdentitySiteApplyObservation, error) {
	return o.refuse(ctx)
}

func (o pendingModernIdentityOperations) VerifyModernHomeIdentityPolicy(ctx context.Context, _ ModernIdentitySiteVerifyExpectation) (ModernIdentitySiteVerifyObservation, error) {
	_, err := o.refuse(ctx)
	return ModernIdentitySiteVerifyObservation{}, err
}

func (o pendingModernIdentityOperations) VerifyModernCloudIdentityPolicy(ctx context.Context, _ ModernIdentitySiteVerifyExpectation) (ModernIdentitySiteVerifyObservation, error) {
	_, err := o.refuse(ctx)
	return ModernIdentitySiteVerifyObservation{}, err
}

var (
	_ ModernHomeIdentityTrustPolicyOperations     = pendingModernIdentityOperations{}
	_ ModernCloudIdentityVerifierPolicyOperations = pendingModernIdentityOperations{}
)
