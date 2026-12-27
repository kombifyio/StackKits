package commands

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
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

type fleetAdmitMemberOptions struct {
	node      string
	inventory string
	output    string
	validFor  time.Duration
	// candidateSpec admits the member under a relocation candidate while Home
	// still runs the current StackSpec; capability is its Homelab approval.
	candidateSpec string
	capability    string
}

type fleetJoinOptions struct {
	homeKeyID string
}

type fleetMemberAdmissionResult struct {
	SchemaVersion string                       `json:"schemaVersion"`
	AdmissionPath string                       `json:"admissionPath"`
	StackID       string                       `json:"stackId"`
	PlanHash      string                       `json:"planHash"`
	Member        fleetmember.ExecutionBinding `json:"member"`
	Authority     fleetmember.ExecutionBinding `json:"authority"`
	HomeKeyID     string                       `json:"homeKeyId"`
	ValidUntil    string                       `json:"validUntil"`
}

type fleetMemberJoinResult struct {
	SchemaVersion string                     `json:"schemaVersion"`
	Outcome       string                     `json:"outcome"`
	StackID       string                     `json:"stackId"`
	PlanHash      string                     `json:"planHash"`
	Binding       localevidence.LocalBinding `json:"localBinding"`
	Authority     localevidence.LocalBinding `json:"authorityBinding"`
	HomeKeyID     string                     `json:"homeKeyId"`
	Grants        fleetmember.Grants         `json:"grants"`
	// EvidenceKeyRequestPath is the one file the member relays to the
	// Foundation Node for `stackkit fleet certify-member-key`.
	EvidenceKeyRequestPath string `json:"evidenceKeyRequestPath"`
	EvidenceKeyID          string `json:"evidenceKeyId"`
}

func runFleetAdmitMember(cmd *cobra.Command, deps fleetMemberCommandDeps, options fleetAdmitMemberOptions) error {
	node := strings.TrimSpace(options.node)
	if node == "" {
		return errors.New("fleet admit-member requires --node")
	}
	workspace, err := federationWorkspace(deps.workspace())
	if err != nil {
		return err
	}
	owner, err := localevidence.LoadOwnerCustody(workspace)
	if err != nil {
		return fmt.Errorf("fleet admit-member requires the Home owner custody: %w", err)
	}
	ownerRef, keyID, public, err := localevidence.OwnerVerificationKey(workspace)
	if err != nil {
		return err
	}
	output := strings.TrimSpace(options.output)
	if output == "" {
		output = fleetMemberAdmissionRoot + "/" + node + ".json"
	}
	outputPath, err := federationWorkspacePath(workspace, output, "member admission output")
	if err != nil {
		return err
	}
	mutate := deps.mutate
	if options.candidateSpec == "" {
		if options.capability != "" {
			return errors.New("--capability admits a relocation candidate only; pass --candidate-spec")
		}
		if mutate, err = fleetMemberDocumentMutation(deps, workspace); err != nil {
			return err
		}
	} else if strings.TrimSpace(options.output) != "" {
		// certify-member-key and relocate-finish read this admission from
		// Home's own record, so it must be stored there.
		return errors.New("an admission of a relocation candidate is kept in Home's member record; omit --output and relay the reported admissionPath")
	}
	var result fleetMemberAdmissionResult
	err = mutate(workspace, "fleet admit-member", func() error {
		var (
			spec, inventory []byte
			inventoryPath   string
			resolved        architecturev2.Result
			err             error
		)
		if options.candidateSpec == "" {
			spec, inventory, inventoryPath, resolved, err = compileFleetPlan(workspace, options.inventory, "fleet admit-member")
		} else {
			spec, inventory, inventoryPath, resolved, err = compileRelocationMemberPlan(cmd, workspace, owner, node, options)
		}
		if err != nil {
			return err
		}
		admission, err := fleetmember.Issue(fleetmember.IssueRequest{
			Plan: resolved.Plan, StackSpec: spec, Inventory: inventory,
			InventoryFormat: fleetInventoryFormat(inventoryPath),
			MemberNodeRef:   node, Authority: owner.Binding,
			OwnerRef: ownerRef, KeyID: keyID, PublicKey: public,
			Now: deps.now(), ValidFor: options.validFor,
		})
		if err != nil {
			return err
		}
		signing, err := admission.SigningBytes()
		if err != nil {
			return err
		}
		admission.Signature, err = localevidence.SignOwnerMemberAdmission(workspace, signing)
		if err != nil {
			return err
		}
		document, err := json.MarshalIndent(admission, "", "  ")
		if err != nil {
			return err
		}
		document = append(document, '\n')
		if err := writeFederationPrivateAtomic(workspace, outputPath, document); err != nil {
			return fmt.Errorf("persist member admission: %w", err)
		}
		result = fleetMemberAdmissionResult{
			SchemaVersion: fleetMemberAdmissionResultSchema, AdmissionPath: outputPath,
			StackID: admission.StackID, PlanHash: admission.PlanHash,
			Member: admission.Member, Authority: admission.Authority, HomeKeyID: keyID,
			ValidUntil: admission.ValidUntil.Format(time.RFC3339),
		}
		return nil
	})
	if err != nil {
		return err
	}
	return writeCommandResult(cmd, cmd.CommandPath(), result)
}

func runFleetJoin(cmd *cobra.Command, deps fleetMemberCommandDeps, admissionPath string, options fleetJoinOptions) error {
	if strings.TrimSpace(options.homeKeyID) == "" {
		return errors.New("fleet join requires --home-key-id from the Foundation Node's admit-member result")
	}
	workspace, err := federationWorkspace(deps.workspace())
	if err != nil {
		return err
	}
	raw, err := readFleetAdmission(workspace, admissionPath)
	if err != nil {
		return err
	}
	verified, err := fleetmember.Verify(raw, options.homeKeyID, deps.now())
	if err != nil {
		return err
	}
	if existing, joined, err := currentFleetMember(workspace, verified); err != nil || joined {
		if err != nil {
			return err
		}
		result := newFleetMemberJoinResult("already-joined", existing)
		if err := deps.mutate(workspace, "fleet join", func() error {
			var err error
			result.EvidenceKeyRequestPath, result.EvidenceKeyID, err = issueFleetMemberEvidenceKeyRequest(workspace, deps.now(), existing)
			return err
		}); err != nil {
			return err
		}
		return writeCommandResult(cmd, cmd.CommandPath(), result)
	}
	service, err := architecturev2.NewEmbeddedService(architecturev2.StackKitsV2Contract(version))
	if err != nil {
		return fmt.Errorf("load embedded Architecture v2 authority: %w", err)
	}
	resolved, err := service.Resolve(architecturev2.ResolveInput{StackSpec: verified.StackSpec, Inventory: verified.Inventory})
	if err != nil {
		return fmt.Errorf("recompile the admitted plan: %w", err)
	}
	if err := verified.BindPlan(resolved.Plan); err != nil {
		return err
	}
	specPath, _, _, err := config.NewLoader(workspace).ResolveStackSpecPathForRead(specFile)
	if err != nil {
		return err
	}
	// Persist holds the lifecycle lock itself and accepts only an absent or
	// identical canonical StackSpec, so a foreign workspace is never replaced.
	if _, err := stackspecintent.Persist(stackspecintent.Request{
		WorkspaceRoot: workspace, SpecPath: specPath, Candidate: verified.StackSpec,
		BuildVersion: version, Authority: service,
	}); err != nil {
		return fmt.Errorf("persist the admitted StackSpec: %w", err)
	}
	var custody fleetmember.Custody
	err = deps.mutate(workspace, "fleet join", func() error {
		if _, joined, err := currentFleetMember(workspace, verified); err != nil || joined {
			if err != nil {
				return err
			}
			return errors.New("another join of this workspace completed concurrently")
		}
		if err := persistFleetMemberInventory(workspace, verified); err != nil {
			return err
		}
		custody = fleetmember.NewCustody(verified, deps.now())
		return fleetmember.Persist(workspace, custody)
	})
	if err != nil {
		return err
	}
	result := newFleetMemberJoinResult("joined", custody)
	if err := deps.mutate(workspace, "fleet join", func() error {
		var err error
		result.EvidenceKeyRequestPath, result.EvidenceKeyID, err = issueFleetMemberEvidenceKeyRequest(workspace, deps.now(), custody)
		return err
	}); err != nil {
		return err
	}
	return writeCommandResult(cmd, cmd.CommandPath(), result)
}

// currentFleetMember refuses a Foundation Node workspace and reports whether
// this exact member binding and plan already joined.
func currentFleetMember(workspace string, verified fleetmember.Verified) (fleetmember.Custody, bool, error) {
	if _, err := localevidence.LoadOwnerKey(workspace); !errors.Is(err, localevidence.ErrOwnerKeyMissing) {
		if err != nil {
			return fleetmember.Custody{}, false, err
		}
		return fleetmember.Custody{}, false, errors.New("this workspace holds Home owner signing custody; join a member from a separate host workspace")
	}
	existing, err := fleetmember.LoadCustody(workspace)
	if fleetmember.IsNotMember(err) {
		return fleetmember.Custody{}, false, nil
	}
	if err != nil {
		return fleetmember.Custody{}, false, err
	}
	if existing.Binding != verified.Admission.Member.LocalBinding() ||
		existing.StackID != verified.Admission.StackID || existing.PlanHash != verified.Admission.PlanHash {
		return fleetmember.Custody{}, false, fmt.Errorf(
			"this workspace already joined as member %s/%s/%s at plan %s; a changed plan or binding needs a new member lifecycle operation",
			existing.Binding.SiteRef, existing.Binding.NodeRef, existing.Binding.ChannelRef, existing.PlanHash,
		)
	}
	return existing, true, nil
}

func newFleetMemberJoinResult(outcome string, custody fleetmember.Custody) fleetMemberJoinResult {
	return fleetMemberJoinResult{
		SchemaVersion: fleetMemberJoinResultSchema, Outcome: outcome,
		StackID: custody.StackID, PlanHash: custody.PlanHash,
		Binding: custody.Binding, Authority: custody.Authority,
		HomeKeyID: custody.Verifier.KeyID, Grants: custody.Grants,
	}
}

func readFleetAdmission(workspace, candidate string) ([]byte, error) {
	path := candidate
	if !filepath.IsAbs(path) {
		path = filepath.Join(workspace, path)
	}
	file, err := os.Open(path) // #nosec G304 -- The operator selects the local admission document and StackSpec; reads are local and validated below.
	if err != nil {
		return nil, fmt.Errorf("open member admission: %w", err)
	}
	defer func() { _ = file.Close() }()
	raw, err := io.ReadAll(io.LimitReader(file, fleetmember.MaxAdmissionBytes+1))
	if err != nil {
		return nil, fmt.Errorf("read member admission: %w", err)
	}
	return raw, nil
}
