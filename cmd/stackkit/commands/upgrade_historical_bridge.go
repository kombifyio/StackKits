package commands

import (
	"reflect"

	"github.com/kombifyio/stackkits/internal/architecturev2"
	"github.com/kombifyio/stackkits/internal/generationartifact"
	"github.com/kombifyio/stackkits/internal/releaseindex"
)

// publicUpgradeBridge is the proof an installed historical release gave of its
// own generation: its plan, its offline and live Verify, and its receipt.
type publicUpgradeBridge struct {
	SourceCandidate *releaseindex.PreviewSourceCacheProof
	SourceProgram   *architecturev2.ApplyProgramIdentity
	Enabled         bool
	Current         generationartifact.PlanInspection
	Verify          architectureV2VerifyReport
	LiveVerify      architectureV2VerifyReport
	Receipt         releaseindex.Receipt
	SourceContext   *historicalCloudSourceContext
}

func (bridge publicUpgradeBridge) sourceVersion() string {
	if bridge.SourceCandidate != nil {
		return "v" + bridge.SourceCandidate.Version
	}
	return bridge.Receipt.Version
}

func exactReceiptMatches(
	receipts []releaseindex.Receipt,
	expected releaseindex.Receipt,
) int {
	matches := 0
	for _, candidate := range receipts {
		if reflect.DeepEqual(candidate, expected) {
			matches++
		}
	}
	return matches
}
