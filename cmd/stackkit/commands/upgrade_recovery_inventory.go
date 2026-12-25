package commands

import (
	"bytes"
	"errors"
	"fmt"
	"path"

	"github.com/kombifyio/stackkits/internal/generationartifact"
	"github.com/kombifyio/stackkits/internal/resolvedplan"
	"github.com/kombifyio/stackkits/internal/upgradelifecycle"
)

// recoveredUpgradeInventory is what the prior release regenerates from: the
// Inventory its checkpointed plan sealed, with the digest of the operations
// executable that is installed now.
type recoveredUpgradeInventory struct {
	path    string
	cleanup func()
	// plan is the checkpointed plan and document the Inventory at path, both set
	// only when document differs from the one plan sealed. The prior release then
	// writes the same plan around document, under another hash.
	plan, document []byte
}

// checkpointedPlanInventory reads the exact retained plan from verified
// checkpoint custody, with the Inventory it sealed. Generated workspace artifacts
// may have changed during a failed recovery attempt. A checkpoint of a release
// without a ResolvedPlan has neither.
func checkpointedPlanInventory(workspace string, snapshot upgradelifecycle.ExecutorStateSnapshot) (plan, sealed []byte, err error) {
	for _, artifact := range snapshot.Artifacts {
		if artifact.ID != "resolved-plan" {
			continue
		}
		data, err := (upgradelifecycle.ExecutorStateStore{}).ReadArtifact(workspace, snapshot.ID, artifact.ID)
		if err != nil {
			return nil, nil, err
		}
		if historicalCheckpointDigest(data) != artifact.SHA256 {
			return nil, nil, errors.New("recovered canonical plan differs from signed checkpoint bytes")
		}
		inspection := generationartifact.PlanInspection{Binding: snapshot.Lineage.Binding, OutputRoot: path.Dir(path.Dir(artifact.Path))}
		if _, err := generationartifact.ParseHistoricalPlan(data, inspection); err != nil {
			return nil, nil, err
		}
		sealed, err := sealedPlanInventory(data)
		if err != nil {
			return nil, nil, err
		}
		if sealed == nil {
			return nil, nil, errors.New("signed recovered plan has no sealed Inventory")
		}
		return data, sealed, nil
	}
	return nil, nil, nil
}

// requireRecoveredOperationsExecutables refuses a rollback whose prior release
// could not apply what its checkpoint sealed, before anything is stopped,
// signed or returned for it.
func requireRecoveredOperationsExecutables(workspace string, snapshot upgradelifecycle.ExecutorStateSnapshot) error {
	_, sealed, err := checkpointedPlanInventory(workspace, snapshot)
	if err != nil {
		return err
	}
	_, _, err = currentOperationsInventory(workspace, sealed)
	return err
}

func materializeRecoveredUpgradeInventory(workspace string, snapshot upgradelifecycle.ExecutorStateSnapshot) (recoveredUpgradeInventory, error) {
	none := recoveredUpgradeInventory{cleanup: func() {}}
	plan, sealed, err := checkpointedPlanInventory(workspace, snapshot)
	if err != nil || plan == nil {
		return none, err
	}
	document, refreshed, err := withCurrentOperationsDigests(workspace, sealed)
	if err != nil {
		return none, err
	}
	recovered := none
	if recovered.path, recovered.cleanup, err = writePrivateInventoryDocument(document); err != nil {
		return none, err
	}
	if refreshed {
		recovered.plan, recovered.document = plan, document
	}
	return recovered, nil
}

// validatePlan admits the plan the prior release regenerated: the checkpointed
// one, or, when the node agent replaced its operations executable since, the
// checkpointed one around the refreshed Inventory. Nothing else may differ.
func (recovered recoveredUpgradeInventory) validatePlan(
	workspace string,
	plan generationartifact.PlanInspection,
	snapshot upgradelifecycle.ExecutorStateSnapshot,
) error {
	if recovered.document == nil {
		return validateRecoveredUpgradePlan(plan, snapshot)
	}
	if err := validateUpgradePlanInspection(plan, "recovered prior target"); err != nil {
		return err
	}
	regenerated, err := forwardPublicUpgradeLivePlan(workspace, snapshot)
	if err != nil {
		return err
	}
	if _, err := generationartifact.ParseHistoricalPlan(regenerated, plan); err != nil {
		return fmt.Errorf("recovered prior plan differs from its generated ResolvedPlan: %w", err)
	}
	return requireSamePlanAroundInventory(regenerated, recovered.plan, recovered.document)
}

// requireSamePlanAroundInventory refuses a plan that is not the captured one
// with document as its Inventory. The Inventory hash and the plan hash cover the
// document, so they are the only other values that may differ.
func requireSamePlanAroundInventory(regenerated, captured, document []byte) error {
	inventory, err := decodeInventoryDocument(document)
	if err != nil {
		return err
	}
	got, err := resolvedplan.DecodeCanonicalPlan(regenerated)
	if err != nil {
		return fmt.Errorf("read the recovered prior plan: %w", err)
	}
	want, err := resolvedplan.DecodeCanonicalPlan(captured)
	if err != nil {
		return fmt.Errorf("read the checkpointed plan: %w", err)
	}
	source, _ := want["source"].(map[string]any)
	sealed, _ := source["inventory"].(map[string]any)
	if sealed == nil {
		return errors.New("the checkpointed plan records no Inventory")
	}
	sealed["document"], sealed["hash"] = inventory, got["inventoryHash"]
	want["inventoryHash"] = got["inventoryHash"]
	if fleet, ok := want["fleetLifecycle"].(map[string]any); ok {
		fleet["inventoryHash"] = got["inventoryHash"]
	}
	want["planHash"] = got["planHash"]
	left, err := resolvedplan.CanonicalJSON(got)
	if err != nil {
		return err
	}
	right, err := resolvedplan.CanonicalJSON(want)
	if err != nil {
		return err
	}
	if !bytes.Equal(left, right) {
		return errors.New("recovered prior plan differs from the captured current-state authority in more than the operations executable digest")
	}
	return nil
}
