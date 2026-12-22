package commands

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/kombifyio/stackkits/internal/fleetmember"
	"github.com/kombifyio/stackkits/internal/localevidence"
	"github.com/spf13/cobra"
)

const fleetMemberRemovalResultSchema = "stackkit.fleet-member-removal-grant-result/v1"

type fleetAuthorizeMemberRemovalOptions struct {
	node       string
	workload   string
	deleteData bool
	output     string
}

type fleetMemberRemovalResult struct {
	SchemaVersion   string                       `json:"schemaVersion"`
	GrantPath       string                       `json:"grantPath"`
	StackID         string                       `json:"stackId"`
	PlanHash        string                       `json:"planHash"`
	Member          fleetmember.ExecutionBinding `json:"member"`
	WorkloadRef     string                       `json:"workloadRef"`
	DataDisposition string                       `json:"dataDisposition"`
	ValidUntil      string                       `json:"validUntil"`
}

func newFleetAuthorizeMemberRemovalCommand(deps fleetMemberCommandDeps) *cobra.Command {
	options := fleetAuthorizeMemberRemovalOptions{}
	command := &cobra.Command{
		Use:   "authorize-member-removal",
		Short: "Owner-sign the removal of one application from a Cloud member",
		Long: `Sign, on the Foundation Node, Home's approval to remove one application
from a Cloud member.

The member holds no Owner key. This grant names the member, the application,
the plan Home last admitted the member under and whether its data is kept or
deleted; it is valid for 15 minutes. The member runs
"stackkit remove --workload <ref> --home-authorization <grant>" and verifies
the grant against the Home key it pinned at fleet join. A revoked member is
refused with member_revoked, a node Home never admitted with
member_removal_not_admitted.`,
		Example: `  # On the Foundation Node; relay member-removal.json to the Cloud host
  stackkit fleet authorize-member-removal --node cloud-edge --workload wiki --output member-removal.json`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			return writeFleetFailure(cmd, runFleetAuthorizeMemberRemoval(cmd, deps, options))
		},
	}
	command.Flags().StringVar(&options.node, "node", "", "Member node ID the application runs on")
	command.Flags().StringVar(&options.workload, "workload", "", "Exact workload ref of the application to remove")
	command.Flags().BoolVar(&options.deleteData, "delete-data", false, "Approve deleting the application's data volumes (default keeps them)")
	command.Flags().StringVar(&options.output, "output", "", "Workspace-confined grant output (default .stackkit/fleet/member-removals/<node>-<workload>.json)")
	return command
}

func runFleetAuthorizeMemberRemoval(cmd *cobra.Command, deps fleetMemberCommandDeps, options fleetAuthorizeMemberRemovalOptions) error {
	node, workload := strings.TrimSpace(options.node), strings.TrimSpace(options.workload)
	if !fleetmember.ValidMemberRef(node) || workload == "" {
		return errors.New("fleet authorize-member-removal requires --node and --workload")
	}
	workspace, err := federationWorkspace(deps.workspace())
	if err != nil {
		return err
	}
	_, keyID, _, err := localevidence.OwnerVerificationKey(workspace)
	if err != nil {
		return fmt.Errorf("fleet authorize-member-removal requires the Home owner custody: %w", err)
	}
	raw, err := os.ReadFile(filepath.Join(workspace, filepath.FromSlash(fleetMemberAdmissionRoot), node+".json")) // #nosec G304 -- fixed Home record of a validated node ref
	if errors.Is(err, os.ErrNotExist) {
		return fleetmember.ErrWorkloadRemovalNotAdmitted
	}
	if err != nil {
		return fmt.Errorf("read the member admission: %w", err)
	}
	var head fleetmember.Admission
	if err := json.Unmarshal(raw, &head); err != nil {
		return fmt.Errorf("decode the member admission: %w", err)
	}
	// The admission window bounded the join; here only its integrity counts.
	verified, err := fleetmember.Verify(raw, keyID, head.IssuedAt)
	if err != nil {
		return fmt.Errorf("verify the member admission: %w", err)
	}
	if verified.Admission.Member.NodeRef != node {
		return fleetmember.ErrWorkloadRemovalNotAdmitted
	}
	// A member Home admitted but never certified has applied nothing under
	// its member key: there is nothing it can remove.
	pin, err := fleetmember.ReadMemberKeyPin(workspace, node)
	if errors.Is(err, fleetmember.ErrMemberUnpinned) {
		return fmt.Errorf("%w: node %s has no certified member key", fleetmember.ErrWorkloadRemovalNotAdmitted, node)
	}
	if err != nil {
		return err
	}
	if pin.State == fleetmember.MemberKeyRevoked {
		return fleetmember.ErrMemberRevoked
	}
	disposition := fleetmember.DataDispositionRetain
	if options.deleteData {
		disposition = fleetmember.DataDispositionDelete
	}
	output := strings.TrimSpace(options.output)
	if output == "" {
		output = ".stackkit/fleet/member-removals/" + node + "-" + workload + ".json"
	}
	outputPath, err := federationWorkspacePath(workspace, output, "member removal grant output")
	if err != nil {
		return err
	}
	grant, err := fleetmember.IssueWorkloadRemoval(workspace, verified.Admission, workload, disposition, deps.now())
	if err != nil {
		return err
	}
	document, err := json.MarshalIndent(grant, "", "  ")
	if err != nil {
		return err
	}
	if err := writeFederationPrivateAtomic(workspace, outputPath, append(document, '\n')); err != nil {
		return fmt.Errorf("persist member removal grant: %w", err)
	}
	return writeCommandResult(cmd, cmd.CommandPath(), fleetMemberRemovalResult{
		SchemaVersion: fleetMemberRemovalResultSchema, GrantPath: outputPath,
		StackID: grant.StackID, PlanHash: grant.PlanHash, Member: grant.Member,
		WorkloadRef: grant.WorkloadRef, DataDisposition: grant.DataDisposition,
		ValidUntil: grant.ValidUntil.Format(time.RFC3339),
	})
}
