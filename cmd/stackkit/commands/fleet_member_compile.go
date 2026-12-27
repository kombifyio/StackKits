package commands

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/kombifyio/stackkits/internal/architecturev2"
	"github.com/kombifyio/stackkits/internal/config"
	"github.com/kombifyio/stackkits/internal/fleetmember"
	"github.com/kombifyio/stackkits/internal/localevidence"
	"github.com/spf13/cobra"
)

// compileFleetPlan compiles the current plan of a Foundation Node exactly from
// its persisted StackSpec and the shared Inventory.
func compileFleetPlan(workspace, inventoryFlag, operation string) ([]byte, []byte, string, architecturev2.Result, error) {
	spec, _, err := readFleetStackSpec(workspace)
	if err != nil {
		return nil, nil, "", architecturev2.Result{}, err
	}
	return compileFleetPlanFor(workspace, spec, inventoryFlag, operation, false)
}

// compileRelocationMemberPlan compiles the plan a member is admitted under
// while Home still runs the current StackSpec. The candidate must be exactly
// the relocation of that StackSpec onto the member; a managed Home needs the
// Homelab capability that names these candidate bytes.
func compileRelocationMemberPlan(cmd *cobra.Command, workspace string, owner localevidence.OwnerCustody, node string, options fleetAdmitMemberOptions) ([]byte, []byte, string, architecturev2.Result, error) {
	fail := func(err error) ([]byte, []byte, string, architecturev2.Result, error) {
		return nil, nil, "", architecturev2.Result{}, err
	}
	raw, err := readAdvancedRegular(resolvePathFromWorkDir(workspace, options.candidateSpec), maxAdvancedCandidateBytes, "relocation candidate StackSpec")
	if err != nil {
		return fail(err)
	}
	service, err := architecturev2.NewEmbeddedService(architecturev2.StackKitsV2Contract(version))
	if err != nil {
		return fail(fmt.Errorf("load embedded Architecture v2 authority: %w", err))
	}
	candidate, err := service.ValidateStackSpec(raw)
	if err != nil {
		return fail(err)
	}
	current, err := currentApplicationTransferIntent(workspace)
	if err != nil {
		return fail(err)
	}
	if _, err = proveApplicationRelocation(current.Canonical, candidate.CanonicalStackSpec, node); err != nil {
		return fail(err)
	}
	spec, inventory, inventoryPath, resolved, err := compileFleetPlanFor(workspace, candidate.CanonicalStackSpec, options.inventory, "fleet admit-member", true)
	if err != nil {
		return fail(err)
	}
	stackID, err := applicationTransferPlanStackID(resolved.CanonicalPlan)
	if err != nil {
		return fail(err)
	}
	if err = admitApplicationTransferReceive(cmd, workspace, stackID, applicationTransferReceiveAdmit, owner.OwnerRef, candidate.SpecHash); err != nil {
		return fail(err)
	}
	return spec, inventory, inventoryPath, resolved, nil
}

// compileAdmittedRelocationPlan is the plan certify-member-key binds a
// certificate to while Home still runs the StackSpec before the relocation: the
// one of Home's own signed admission of that candidate, never a new one.
func compileAdmittedRelocationPlan(workspace string, rawRequest []byte, options fleetCertifyMemberKeyOptions) (architecturev2.Result, error) {
	if options.inventory != "" {
		return architecturev2.Result{}, errors.New("--candidate-spec certifies the plan of Home's admission; omit --inventory")
	}
	request, err := fleetmember.DecodeEvidenceKeyRequest(rawRequest)
	if err != nil {
		return architecturev2.Result{}, err
	}
	raw, err := readAdvancedRegular(resolvePathFromWorkDir(workspace, options.candidateSpec), maxAdvancedCandidateBytes, "relocation candidate StackSpec")
	if err != nil {
		return architecturev2.Result{}, err
	}
	service, err := architecturev2.NewEmbeddedService(architecturev2.StackKitsV2Contract(version))
	if err != nil {
		return architecturev2.Result{}, fmt.Errorf("load embedded Architecture v2 authority: %w", err)
	}
	candidate, err := service.ValidateStackSpec(raw)
	if err != nil {
		return architecturev2.Result{}, err
	}
	admitted, found, err := admittedMemberPlan(workspace, request.Member.NodeRef, service)
	if err != nil {
		return architecturev2.Result{}, err
	}
	if !found || admitted.specHash != candidate.SpecHash {
		return architecturev2.Result{}, fmt.Errorf("home did not admit node %q under this relocation candidate; run fleet admit-member --candidate-spec first", request.Member.NodeRef)
	}
	return admitted.result, nil
}

// admittedMember is the plan of the admission Home last signed for a member.
type admittedMember struct {
	specHash  string
	stackSpec []byte
	inventory []byte
	result    architecturev2.Result
}

func admittedMemberPlan(workspace, node string, service *architecturev2.Service) (admittedMember, bool, error) {
	_, keyID, _, err := localevidence.OwnerVerificationKey(workspace)
	if err != nil {
		return admittedMember{}, false, err
	}
	verified, found, err := readRecordedMemberAdmission(workspace, keyID, node)
	if err != nil || !found {
		return admittedMember{}, false, err
	}
	spec, err := service.ValidateStackSpec(verified.StackSpec)
	if err != nil {
		return admittedMember{}, false, fmt.Errorf("normalize the admitted StackSpec: %w", err)
	}
	resolved, err := service.Resolve(architecturev2.ResolveInput{StackSpec: verified.StackSpec, Inventory: verified.Inventory})
	if err != nil {
		return admittedMember{}, false, fmt.Errorf("recompile the admitted plan: %w", err)
	}
	if err := verified.BindPlan(resolved.Plan); err != nil {
		return admittedMember{}, false, err
	}
	return admittedMember{specHash: spec.SpecHash, stackSpec: verified.StackSpec, inventory: verified.Inventory, result: resolved}, true, nil
}

// readRecordedMemberAdmission reads the admission Home last signed for node
// from Home's own record. Its window bounded the member's join; here only its
// integrity counts.
func readRecordedMemberAdmission(workspace, homeKeyID, node string) (fleetmember.Verified, bool, error) {
	if !fleetmember.ValidMemberRef(node) {
		return fleetmember.Verified{}, false, nil
	}
	raw, err := os.ReadFile(filepath.Join(workspace, filepath.FromSlash(fleetMemberAdmissionRoot), node+".json")) // #nosec G304 -- fixed Home record of a validated node ref
	if errors.Is(err, os.ErrNotExist) {
		return fleetmember.Verified{}, false, nil
	}
	if err != nil {
		return fleetmember.Verified{}, false, fmt.Errorf("read the member admission: %w", err)
	}
	var head fleetmember.Admission
	if err := json.Unmarshal(raw, &head); err != nil {
		return fleetmember.Verified{}, false, fmt.Errorf("decode the member admission: %w", err)
	}
	verified, err := fleetmember.Verify(raw, homeKeyID, head.IssuedAt)
	if err != nil {
		return fleetmember.Verified{}, false, fmt.Errorf("verify the member admission: %w", err)
	}
	return verified, verified.Admission.Member.NodeRef == node, nil
}

// compileFleetPlanFor compiles spec with the shared Inventory of the persisted
// generation. For a relocation candidate that is the Inventory Home's current
// plan was generated from, with the bindings of the StackSpec carried over, so
// the admitted plan differs only in the placement.
func compileFleetPlanFor(workspace string, spec []byte, inventoryFlag, operation string, relocation bool) ([]byte, []byte, string, architecturev2.Result, error) {
	inventory, inventoryPath, err := locateArchitectureV2Inventory(workspace, inventoryFlag)
	if err != nil {
		return nil, nil, "", architecturev2.Result{}, err
	}
	if len(inventory) == 0 {
		return nil, nil, "", architecturev2.Result{}, fmt.Errorf("%s requires an Inventory that declares the Home and member execution channels", operation)
	}
	service, err := architecturev2.NewEmbeddedService(architecturev2.StackKitsV2Contract(version))
	if err != nil {
		return nil, nil, "", architecturev2.Result{}, fmt.Errorf("load embedded Architecture v2 authority: %w", err)
	}
	if relocation {
		if inventory, err = inventoryForRelocation(service, spec, inventory); err != nil {
			return nil, nil, "", architecturev2.Result{}, err
		}
	}
	if strings.TrimSpace(inventoryFlag) == "" {
		// A read such as `stackkit plan` records a new free-space sample. The
		// member must join the plan Home generated, not one with that sample.
		if inventory, err = inventoryForPersistedGeneration(service, workspace, spec, inventory); err != nil {
			return nil, nil, "", architecturev2.Result{}, err
		}
	}
	resolved, err := service.Resolve(architecturev2.ResolveInput{StackSpec: spec, Inventory: inventory})
	if err != nil {
		return nil, nil, "", architecturev2.Result{}, err
	}
	return spec, inventory, inventoryPath, resolved, nil
}

func readFleetStackSpec(workspace string) ([]byte, string, error) {
	specPath, _, _, err := config.NewLoader(workspace).ResolveStackSpecPathForRead(specFile)
	if err != nil {
		return nil, "", err
	}
	spec, err := os.ReadFile(specPath) // #nosec G304 -- The operator selects the local admission document and StackSpec; reads are local and validated below.
	if err != nil {
		return nil, "", fmt.Errorf("read StackSpec %s: %w", specPath, err)
	}
	return spec, specPath, nil
}
