package nativehost

import (
	"context"
	"fmt"
	"time"
)

// BridgePublicationUnavailableCode refuses a Modern Homelab publication: the
// first Beta publishes no Home service on the Cloud server.
const BridgePublicationUnavailableCode = "bridge_publication_unavailable"

type noBridgePublicationOperations struct{ now func() time.Time }

// NewNoBridgePublicationOperations is the publication owner of a Modern
// Homelab Cloud member in the first Beta. The compiler selects the
// publication module only for a non-empty bridge.publications, so a zero
// publication homelab never reaches this owner. Any publication it receives
// is refused before the host changes; it writes no route table and the Cloud
// edge publishes nothing.
func NewNoBridgePublicationOperations() BridgePublicationOperations {
	return noBridgePublicationOperations{now: time.Now}
}

func (o noBridgePublicationOperations) ApplyServicePublications(ctx context.Context, policy BridgePublicationApplyPolicy) (BridgePublicationObservation, error) {
	return o.observe(ctx, policy, "applied")
}

func (o noBridgePublicationOperations) RemoveObsoleteServicePublications(ctx context.Context, expectation BridgePublicationExpectation) (BridgePublicationObservation, error) {
	return o.observe(ctx, expectation, "obsolete-removed")
}

func (o noBridgePublicationOperations) VerifyServicePublications(ctx context.Context, expectation BridgePublicationExpectation) (BridgePublicationObservation, error) {
	return o.observe(ctx, expectation, "ready")
}

func (o noBridgePublicationOperations) observe(ctx context.Context, policy BridgePublicationApplyPolicy, status string) (BridgePublicationObservation, error) {
	if err := ctx.Err(); err != nil {
		return BridgePublicationObservation{}, err
	}
	if count := len(policy.Publications); count != 0 {
		return BridgePublicationObservation{}, fmt.Errorf("%s: publishing a Home service on the Cloud server is not available yet, and this plan declares %d publication(s); remove them from bridge.publications", BridgePublicationUnavailableCode, count)
	}
	return BridgePublicationObservation{
		PolicyDigest: policy.PolicyDigest, Status: status, EvaluatedAt: policy.EvaluatedAt,
		ObservedAt: o.now().UTC().Format(time.RFC3339Nano), Publications: []BridgePublicationRuleObservation{},
	}, nil
}

var _ BridgePublicationOperations = noBridgePublicationOperations{}
