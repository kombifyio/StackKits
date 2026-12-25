package commands

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/kombifyio/stackkits/internal/advancedcapability"
	"github.com/kombifyio/stackkits/internal/fleetmember"
	"github.com/spf13/cobra"
)

const fleetMemberRestoreDrillResultSchema = "stackkit.fleet-member-restore-drill-grant-result/v1"

type fleetAuthorizeMemberRestoreDrillOptions struct {
	node         string
	capability   string
	anchor       string
	operationID  string
	output       string
	ownerApprove bool
}

type fleetMemberRestoreDrillResult struct {
	SchemaVersion    string                       `json:"schemaVersion"`
	GrantPath        string                       `json:"grantPath"`
	StackID          string                       `json:"stackId"`
	PlanHash         string                       `json:"planHash"`
	Member           fleetmember.ExecutionBinding `json:"member"`
	CapabilityID     string                       `json:"capabilityId"`
	DrillID          string                       `json:"drillId"`
	SnapshotAnchorID string                       `json:"snapshotAnchorId"`
	ValidUntil       string                       `json:"validUntil"`
}

func newFleetAuthorizeMemberRestoreDrillCommand(deps fleetMemberCommandDeps) *cobra.Command {
	options := fleetAuthorizeMemberRestoreDrillOptions{}
	command := &cobra.Command{
		Use:   "authorize-member-restore-drill",
		Short: "Owner-sign one restore drill of a Cloud member's own backup",
		Long: `Sign, on the Foundation Node, Home's approval of one restore drill on a
Cloud member.

The member holds no Owner key and no Advanced trust. Home verifies the
restore.drill capability against its own Owner-approved trust and signs a grant
for exactly this member, the plan Home last admitted it under, one drill ID and
one snapshot anchor of the member's own backup. The grant is valid for 15
minutes and never longer than the capability. The member runs
"stackkit advanced restore-drill run --home-authorization <grant>" and verifies
it against the Home key it pinned at fleet join. Home gains no access to the
member's backup and the member no right on Home.

Refusals: member_restore_drill_not_admitted, member_not_confirmed (not
confirmed at home yet), member_revoked, member_key_pinned.`,
		Example: `  # On the Foundation Node; relay member-restore-drill.json to the Cloud host
  stackkit fleet authorize-member-restore-drill --node cloud-edge --capability capability.json \
    --anchor sha256:... --operation-id nightly-drill-1 --owner-approve --output member-restore-drill.json`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			return writeFleetFailure(cmd, runFleetAuthorizeMemberRestoreDrill(cmd, deps, options))
		},
	}
	flags := command.Flags()
	flags.StringVar(&options.node, "node", "", "Member node ID the drill runs on")
	flags.StringVar(&options.capability, "capability", "", "Path to a canonical stackkit.advanced-capability/v1 file that allows restore.drill")
	flags.StringVar(&options.anchor, "anchor", "", "sha256 snapshot-anchor ID of the member's backup, from its backup status")
	flags.StringVar(&options.operationID, "operation-id", "", "Lowercase drill ID the member uses (8-100 characters)")
	flags.BoolVar(&options.ownerApprove, "owner-approve", false, "Explicitly approve the member's drill")
	flags.StringVar(&options.output, "output", "", "Workspace-confined grant output (default .stackkit/fleet/member-restore-drills/<node>.json)")
	return command
}

func runFleetAuthorizeMemberRestoreDrill(cmd *cobra.Command, deps fleetMemberCommandDeps, options fleetAuthorizeMemberRestoreDrillOptions) error {
	node, capabilityPath := strings.TrimSpace(options.node), strings.TrimSpace(options.capability)
	anchorID, drillID := strings.TrimSpace(options.anchor), strings.TrimSpace(options.operationID)
	if !fleetmember.ValidMemberRef(node) || capabilityPath == "" ||
		!nativeV2BackupDigestPattern.MatchString(anchorID) || !restoreDrillIDPattern.MatchString(drillID) {
		return errors.New("fleet authorize-member-restore-drill requires --node, --capability, a sha256 --anchor and an --operation-id of 8-100 lowercase characters")
	}
	if !options.ownerApprove {
		return errors.New("owner_approval_required: fleet authorize-member-restore-drill requires explicit --owner-approve")
	}
	workspace, err := federationWorkspace(deps.workspace())
	if err != nil {
		return err
	}
	issuer, err := identityJoinMemberIssuer(workspace)
	if err != nil {
		return err
	}
	now := deps.now()
	admission, err := admitAdvancedRestoreDrill(workspace, resolvePathFromWorkDir(workspace, capabilityPath), now)
	if err != nil {
		return err
	}
	if admission.grant.BackupRenewal != nil {
		// It renews a store of the server it names; the grant carries none.
		return errors.New("a capability that renews a managed backup target cannot approve a member restore drill")
	}
	verified, found, err := readRecordedMemberAdmission(workspace, issuer.KeyID, node)
	if err != nil {
		return err
	}
	if !found || verified.Admission.StackID != admission.scope.StackID {
		return fleetmember.ErrRestoreDrillNotAdmitted
	}
	output := strings.TrimSpace(options.output)
	if output == "" {
		output = ".stackkit/fleet/member-restore-drills/" + node + ".json"
	}
	outputPath, err := federationWorkspacePath(workspace, output, "member restore drill grant output")
	if err != nil {
		return err
	}
	grant, err := fleetmember.IssueRestoreDrill(workspace, issuer, verified.Admission, fleetmember.RestoreDrillRequest{
		CapabilityID: admission.grant.CapabilityID, CapabilitySHA256: architectureV2ApplicationLifecycleDigest(admission.capabilityRaw),
		CapabilityExpiresAt: admission.grant.ExpiresAt, DrillID: drillID, SnapshotAnchorID: anchorID,
	}, now)
	if err != nil {
		return err
	}
	document, err := json.MarshalIndent(grant, "", "  ")
	if err != nil {
		return err
	}
	if err := writeFederationPrivateAtomic(workspace, outputPath, append(document, '\n')); err != nil {
		return fmt.Errorf("persist member restore drill grant: %w", err)
	}
	return writeCommandResult(cmd, cmd.CommandPath(), fleetMemberRestoreDrillResult{
		SchemaVersion: fleetMemberRestoreDrillResultSchema, GrantPath: outputPath,
		StackID: grant.StackID, PlanHash: grant.PlanHash, Member: grant.Member, CapabilityID: grant.CapabilityID,
		DrillID: grant.DrillID, SnapshotAnchorID: grant.SnapshotAnchorID, ValidUntil: grant.ValidUntil.Format(time.RFC3339),
	})
}

// admitMemberRestoreDrill admits a drill on a Cloud member by Home's signed
// approval alone: the member holds no Advanced trust, so the approval stands
// in for the capability Home verified, for this one drill and until it ends.
func admitMemberRestoreDrill(workspace, grantPath, drillID, anchorID string, now time.Time) (advancedRestoreDrillAdmission, error) {
	raw, err := readAdvancedRegular(grantPath, maxAdvancedTrustBundleBytes, "Home restore drill approval")
	if err != nil {
		return advancedRestoreDrillAdmission{}, fmt.Errorf("%w: %v", fleetmember.ErrRestoreDrillAuthorization, err)
	}
	custody, err := fleetmember.LoadCustody(workspace)
	if err != nil {
		return advancedRestoreDrillAdmission{}, err
	}
	approved, err := fleetmember.VerifyRestoreDrill(custody, raw, drillID, anchorID, now)
	if err != nil {
		return advancedRestoreDrillAdmission{}, err
	}
	return advancedRestoreDrillAdmission{
		grant: advancedcapability.Grant{
			CapabilityID: approved.CapabilityID, StackID: approved.StackID, OwnerRef: approved.Verifier.OwnerRef,
			AllowedOperations: []string{advancedcapability.OperationRestoreDrill},
			IssuedAt:          approved.IssuedAt, ExpiresAt: approved.ValidUntil, KeyID: approved.Verifier.KeyID,
		},
		capabilityRaw: raw,
		scope:         advancedRestoreDrillScope{StackID: approved.StackID, OwnerRef: approved.Verifier.OwnerRef},
	}, nil
}

// memberRestoreDrillReason is the code of a refused approval, empty for every
// other error.
func memberRestoreDrillReason(err error) string {
	for _, refusal := range []error{
		fleetmember.ErrRestoreDrillRequired, fleetmember.ErrRestoreDrillAuthorization, fleetmember.ErrRestoreDrillPlanChanged,
	} {
		if errors.Is(err, refusal) {
			code, _, _ := strings.Cut(refusal.Error(), ":")
			return code
		}
	}
	return ""
}
