package restoreactivation

import "github.com/kombifyio/stackkits/internal/generationartifact"

// DeriveNodeRuntimeRecoveryGraph derives the recovery graph of the one node a
// restore drill runs on. Both servers of a Modern Homelab hold the same complete
// plan, each with another core, so the graph is read from the part of the plan
// on that node. Every other kit has one node and gets the graph
// DeriveRuntimeRecoveryGraph returns. It authorizes no activation.
func DeriveNodeRuntimeRecoveryGraph(
	workspaceRoot string,
	plan generationartifact.VerifiedPlan,
	manifest generationartifact.ArtifactManifest,
	operationID, siteRef, nodeRef string,
) (RuntimeRecoveryGraph, error) {
	return deriveTransferRuntimeGraph(workspaceRoot, plan, manifest, operationID, siteRef, nodeRef)
}
