package commands

import (
	"bytes"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"time"

	"github.com/kombifyio/stackkits/internal/architecturev2"
	"github.com/kombifyio/stackkits/internal/config"
	"github.com/kombifyio/stackkits/internal/fleetmember"
	"github.com/kombifyio/stackkits/internal/localevidence"
	"github.com/kombifyio/stackkits/internal/stackspecintent"
	"github.com/spf13/cobra"
)

type fleetMemberPlanUpdateResult struct {
	SchemaVersion string                     `json:"schemaVersion"`
	StackID       string                     `json:"stackId"`
	PlanHash      string                     `json:"planHash"`
	Binding       localevidence.LocalBinding `json:"localBinding"`
	HomeKeyID     string                     `json:"homeKeyId"`
	AdmittedAt    string                     `json:"admittedAt"`
	// EvidenceKeyRequestPath is the request for the same member key at the
	// new plan, which the member relays to the Foundation Node.
	EvidenceKeyRequestPath string `json:"evidenceKeyRequestPath"`
	EvidenceKeyID          string `json:"evidenceKeyId"`
}

func runFleetUpdatePlan(cmd *cobra.Command, deps fleetMemberCommandDeps, admissionPath string) error {
	workspace, err := federationWorkspace(deps.workspace())
	if err != nil {
		return err
	}
	raw, err := readFleetAdmission(workspace, admissionPath)
	if err != nil {
		return err
	}
	custody, err := fleetmember.LoadCustody(workspace)
	if fleetmember.IsNotMember(err) {
		return errors.New("fleet update-plan runs on a joined member; this workspace holds no member custody")
	}
	if err != nil {
		return err
	}
	service, err := architecturev2.NewEmbeddedService(architecturev2.StackKitsV2Contract(version))
	if err != nil {
		return fmt.Errorf("load embedded Architecture v2 authority: %w", err)
	}
	update, err := verifyFleetPlanUpdate(service, custody, raw, deps.now())
	if err != nil {
		return err
	}
	specPath, _, _, err := config.NewLoader(workspace).ResolveStackSpecPathForRead(specFile)
	if err != nil {
		return err
	}
	persisted, err := stackspecintent.Persist(stackspecintent.Request{
		WorkspaceRoot: workspace, SpecPath: specPath, Candidate: update.stackSpec,
		ExpectedSpecHash: update.heldSpecHash, BuildVersion: version, Authority: service,
	})
	if err != nil {
		return fmt.Errorf("persist the admitted StackSpec: %w", err)
	}
	var updated fleetmember.Custody
	var requestPath, evidenceKeyID string
	err = deps.mutate(workspace, "fleet update-plan", func() error {
		stored, _, err := readFleetStackSpec(workspace)
		if err != nil {
			return err
		}
		current, err := service.ValidateStackSpec(stored)
		if err != nil || current.SpecHash != persisted.SpecHash {
			return errors.New("the stored StackSpec changed after the admitted one was stored; run fleet update-plan again")
		}
		updated, err = fleetmember.CommitPlanUpdate(workspace, raw, deps.now(), func(admitted fleetmember.Verified) error {
			return replaceFleetMemberInventory(workspace, admitted)
		})
		if err != nil {
			return err
		}
		// The key request for the new plan is written under the same lock,
		// so a later update can never be overwritten by this one's request.
		requestPath, evidenceKeyID, err = issueFleetMemberEvidenceKeyRequest(workspace, deps.now(), updated)
		return err
	})
	if err != nil {
		return err
	}
	return writeCommandResult(cmd, cmd.CommandPath(), fleetMemberPlanUpdateResult{
		SchemaVersion: fleetMemberPlanUpdateResultSchema, StackID: updated.StackID, PlanHash: updated.PlanHash,
		Binding: updated.Binding, HomeKeyID: updated.Verifier.KeyID,
		AdmittedAt:             updated.Admission.IssuedAt.Format(time.RFC3339),
		EvidenceKeyRequestPath: requestPath, EvidenceKeyID: evidenceKeyID,
	})
}

// fleetPlanUpdate is a newer admission of this member whose plan this server
// recompiled exactly. Nothing is stored yet.
type fleetPlanUpdate struct {
	raw       []byte
	stackSpec []byte
	specHash  string
	// heldSpecHash is the CUE-normalized hash of the StackSpec the held
	// custody admitted, the hash the store compares, so an update that raced
	// another one never replaces the StackSpec that one stored.
	heldSpecHash string
}

func verifyFleetPlanUpdate(service *architecturev2.Service, custody fleetmember.Custody, raw []byte, now time.Time) (fleetPlanUpdate, error) {
	verified, err := fleetmember.VerifyPlanUpdate(custody, raw, now)
	if err != nil {
		return fleetPlanUpdate{}, err
	}
	resolved, err := service.Resolve(architecturev2.ResolveInput{StackSpec: verified.StackSpec, Inventory: verified.Inventory})
	if err != nil {
		return fleetPlanUpdate{}, fmt.Errorf("recompile the admitted plan: %w", err)
	}
	if err := verified.BindPlan(resolved.Plan); err != nil {
		return fleetPlanUpdate{}, err
	}
	admitted, err := service.ValidateStackSpec(verified.StackSpec)
	if err != nil {
		return fleetPlanUpdate{}, fmt.Errorf("normalize the admitted StackSpec: %w", err)
	}
	held, err := heldFleetSpecHash(service, custody)
	if err != nil {
		return fleetPlanUpdate{}, err
	}
	return fleetPlanUpdate{raw: raw, stackSpec: verified.StackSpec, specHash: admitted.SpecHash, heldSpecHash: held}, nil
}

func heldFleetSpecHash(service *architecturev2.Service, custody fleetmember.Custody) (string, error) {
	spec, err := custody.AdmittedStackSpec()
	if err != nil {
		return "", err
	}
	held, err := service.ValidateStackSpec(spec)
	if err != nil {
		return "", fmt.Errorf("normalize the held admitted StackSpec: %w", err)
	}
	return held.SpecHash, nil
}

// persistFleetMemberInventory installs the exact admitted Inventory bytes. An
// existing conventional Inventory must already be byte-identical.
func persistFleetMemberInventory(workspace string, verified fleetmember.Verified) error {
	existing, existingPath, err := locateArchitectureV2Inventory(workspace, "")
	if err != nil {
		return err
	}
	if existingPath != "" {
		if !bytes.Equal(existing, verified.Inventory) {
			return fmt.Errorf("existing Inventory %s differs from the admitted Inventory", existingPath)
		}
		return nil
	}
	target := filepath.Join(workspace, ".stackkit", "inventory."+verified.Admission.Inventory.Format)
	return persistInventoryDocument(target, verified.Inventory)
}

// replaceFleetMemberInventory installs the Inventory of a plan update at the
// existing conventional Inventory path, or .stackkit/inventory.<format>.
func replaceFleetMemberInventory(workspace string, verified fleetmember.Verified) error {
	_, target, err := locateArchitectureV2Inventory(workspace, "")
	if err != nil {
		return err
	}
	if target == "" {
		target = filepath.Join(workspace, ".stackkit", "inventory."+verified.Admission.Inventory.Format)
	}
	return persistInventoryDocument(target, verified.Inventory)
}

func fleetInventoryFormat(path string) string {
	if strings.EqualFold(filepath.Ext(path), ".json") {
		return "json"
	}
	return "yaml"
}
