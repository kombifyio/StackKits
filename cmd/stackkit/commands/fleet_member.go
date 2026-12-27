package commands

import (
	"time"

	"github.com/kombifyio/stackkits/internal/backuplifecycle"
	"github.com/kombifyio/stackkits/internal/fleetmember"
	"github.com/kombifyio/stackkits/internal/lifecyclemutation"
	"github.com/spf13/cobra"
)

const (
	fleetMemberAdmissionResultSchema   = "stackkit.fleet-member-admission-result/v1"
	fleetMemberJoinResultSchema        = "stackkit.fleet-member-join-result/v1"
	fleetMemberKeyCertifyResultSchema  = "stackkit.fleet-member-key-certify-result/v1"
	fleetMemberKeyImportResultSchema   = "stackkit.fleet-member-key-import-result/v1"
	fleetMemberKeyRevokeResultSchema   = "stackkit.fleet-member-key-revoke-result/v1"
	fleetMemberPlanUpdateResultSchema  = "stackkit.fleet-member-plan-update-result/v1"
	fleetMemberAdmissionRoot           = ".stackkit/fleet/member-admissions"
	fleetMemberEvidenceKeyRequestPath  = ".stackkit/fleet/member-evidence-key-request.json"
	fleetMemberEvidenceKeyRequestLabel = "member evidence key request"
)

type fleetMemberCommandDeps struct {
	workspace func() string
	now       func() time.Time
	mutate    func(string, string, func() error) error
}

var fleetMemberDeps = fleetMemberCommandDeps{
	workspace: getWorkDir,
	now:       time.Now,
	mutate:    withLifecycleMutation,
}

func init() {
	rootCmd.AddCommand(newFleetCommand(fleetMemberDeps))
}

func newFleetCommand(deps fleetMemberCommandDeps) *cobra.Command {
	command := &cobra.Command{
		Use:   "fleet",
		Short: "Admit and join member hosts of one StackInstance",
		Long: `Bind a physical host to an existing member node of this StackInstance.

The Home owner on the Foundation Node signs a member admission for one enabled
non-controller node at a Cloud Site. The member host verifies it against the
pinned Home key, recompiles the same plan from the admitted StackSpec and
Inventory, and keeps verify-only member custody: no enrollment, signing,
credential issuance, or ControlAuthority. Both hosts must run the same
StackKits version.

Join also generates a member evidence key and writes one request file. The
Home owner certifies it with certify-member-key; after import-member-key the
member applies and verifies only its own Site/node/channel tuple and signs that
evidence with the certified key.

The Foundation Node pins the first key it certifies for a member node and
refuses any other key until revoke-member-key revoked it; a replacement then
needs the Owner's passkey, and a revoked key is never trusted again. A joined
member moves to a newer admission of its own tuple with update-plan.`,
		Annotations: map[string]string{noDeployObservabilityAnnotation: "true"},
	}
	admitOptions := fleetAdmitMemberOptions{}
	admit := &cobra.Command{
		Use:   "admit-member",
		Short: "Owner-sign a member admission for one Cloud edge node",
		Long: `Owner-sign the admission of one member node under the current StackSpec.

With --candidate-spec the admission carries a relocation candidate instead:
the exact placement change of this StackSpec that moves applications onto the
member. Home keeps running the current StackSpec until relocate-finish, so the
member can receive the application first. Any other difference between the
candidate and the current StackSpec is refused.`,
		Example: `  # On the Foundation Node, admit the Cloud edge declared in the plan
  stackkit fleet admit-member --node cloud-edge

  # Admit the member under a candidate from backup relocate-candidate
  stackkit fleet admit-member --node cloud-edge --candidate-spec relocated.yaml`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			return writeFleetFailure(cmd, runFleetAdmitMember(cmd, deps, admitOptions))
		},
	}
	admit.Flags().StringVar(&admitOptions.node, "node", "", "Member node ID from the StackSpec (an enabled worker or edge at a Cloud Site)")
	admit.Flags().StringVar(&admitOptions.inventory, "inventory", "", "Inventory declaring both execution channels (otherwise one conventional inventory file is selected)")
	admit.Flags().StringVar(&admitOptions.output, "output", "", "Workspace-confined admission output (default .stackkit/fleet/member-admissions/<node>.json)")
	admit.Flags().DurationVar(&admitOptions.validFor, "valid-for", fleetmember.MaxAdmissionValidity, "Join window of the admission (at most 24h)")
	admit.Flags().StringVar(&admitOptions.candidateSpec, "candidate-spec", "", "Relocation candidate StackSpec that moves applications onto this member")
	admit.Flags().StringVar(&admitOptions.capability, "capability", "", "Managed node: Homelab receive capability for this exact relocation candidate")
	joinOptions := fleetJoinOptions{}
	join := &cobra.Command{
		Use:   "join <admission-file>",
		Short: "Join this host as the verify-only member named by an admission",
		Example: `  # On the Cloud host, in an empty deployment directory
  stackkit fleet join member-admission.json --home-key-id <homeKeyId>`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			return writeFleetFailure(cmd, runFleetJoin(cmd, deps, args[0], joinOptions))
		},
	}
	join.Flags().StringVar(&joinOptions.homeKeyID, "home-key-id", "", "Home owner key ID from admit-member, compared out of band")
	certifyOptions := fleetCertifyMemberKeyOptions{}
	certify := &cobra.Command{
		Use:   "certify-member-key <request-file>",
		Short: "Owner-certify a joined member's evidence key for its own tuple",
		Long: `Certify the member evidence key a joined member generated at join.

The certificate lets the member sign Apply and Verify evidence for its own
Site/node/execution-channel tuple and nothing else: no enrollment, identity
signing, credential issuance, ControlAuthority, or Owner authority. The
Foundation Node records every certificate it issues and from then on leaves
that member's local runtime targets to the member.

The first certified key of a member node is pinned (pinned-first-contact);
the same key is certified again for a new plan, any other key is refused with
member_key_pinned. After revoke-member-key, a new key is certified only when
the Owner approves "Replace the key of <node>" with a passkey in the Hub
(pinned-owner-confirmed); a revoked key is refused with member_revoked.`,
		Example: `  # On the Foundation Node, with the request file the member relayed
  stackkit fleet certify-member-key member-evidence-key-request.json --output member-evidence-key.json`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			return writeFleetFailure(cmd, runFleetCertifyMemberKey(cmd, deps, args[0], certifyOptions))
		},
	}
	certify.Flags().StringVar(&certifyOptions.inventory, "inventory", "", "Inventory declaring both execution channels (otherwise one conventional inventory file is selected)")
	certify.Flags().StringVar(&certifyOptions.candidateSpec, "candidate-spec", "", "Relocation candidate this member was admitted under with admit-member --candidate-spec, while Home still runs the current StackSpec")
	certify.Flags().StringVar(&certifyOptions.output, "output", "", "Additional workspace-confined certificate output to relay to the member")
	certify.Flags().DurationVar(&certifyOptions.validFor, "valid-for", fleetmember.DefaultEvidenceKeyValidity, "Certificate validity (at most 2160h)")
	revokeOptions := fleetRevokeMemberKeyOptions{}
	revoke := &cobra.Command{
		Use:   "revoke-member-key",
		Short: "Revoke a Cloud member's evidence key on the Foundation Node",
		Long: `End the Foundation Node's trust in a member node's evidence key.

The key pin moves to revoked, the member's inter-site link is closed at once
(its peer set is flushed and its lease cleared) and its joined server entry is
removed, so Home refuses that key for certification, its identity state reads
and the link from then on. A revoked key is never trusted again; a new key needs the Owner's
passkey when it is certified. The member stays the executor of its own runtime
targets. When the link cannot be closed the key stays revoked and the command
fails; running it again closes the link, completes an interrupted revocation
and reports already-revoked.

The pin and the joined server registry are Home-local files: restoring the
Foundation Node from a backup taken before a revocation brings the revoked key
back, so run revoke-member-key again after such a restore.`,
		Example: `  # On the Foundation Node
  stackkit fleet revoke-member-key --node cloud-edge`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			return writeFleetFailure(cmd, runFleetRevokeMemberKey(cmd, deps, revokeOptions))
		},
	}
	revoke.Flags().StringVar(&revokeOptions.node, "node", "", "Member node ID whose key pin is revoked")
	updatePlan := &cobra.Command{
		Use:   "update-plan <admission-file>",
		Short: "Move this joined member to a newer admission of its own tuple",
		Long: `Replace this member's plan with a newer Owner-signed admission.

The admission must be signed by the pinned Home key, lie inside its join
window, name the same StackInstance, member and authority tuple and Inventory
format, and be issued after the admission this member holds. The member
recompiles the admitted plan, replaces the StackSpec (compare-and-swap against
the held admission), the Inventory, and its custody last, and writes a new
member evidence key request for the Foundation Node to certify.`,
		Example: `  # On the Foundation Node: stackkit fleet admit-member --node cloud-edge
  # On the Cloud host, with the new admission
  stackkit fleet update-plan member-admission.json`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			return writeFleetFailure(cmd, runFleetUpdatePlan(cmd, deps, args[0]))
		},
	}
	importKey := &cobra.Command{
		Use:   "import-member-key <certificate-file>",
		Short: "Import the Home owner certificate for this member's evidence key",
		Example: `  # On the Cloud host, with the certificate the Foundation Node returned
  stackkit fleet import-member-key member-evidence-key.json`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			return writeFleetFailure(cmd, runFleetImportMemberKey(cmd, deps, args[0]))
		},
	}
	command.AddCommand(admit, join, certify, importKey, revoke, updatePlan, newFleetAuthorizeMemberRemovalCommand(deps), newFleetAuthorizeMemberRestoreDrillCommand(deps), newFleetSignMemberRecipientCommand(deps))
	return command
}

func writeFleetFailure(cmd *cobra.Command, err error) error {
	if err == nil {
		return nil
	}
	return writeMachineCommandFailure(cmd, err)
}

// fleetMemberDocumentMutation is the lifecycle lock Home issues a member
// document under. While Home holds the source of a relocation, every ordinary
// mutation is refused. The destination or its unwind still needs a member
// admission and certificate then, and issuing one changes no runtime, StackSpec
// or plan, so it runs under exactly the lease of that held export.
func fleetMemberDocumentMutation(deps fleetMemberCommandDeps, workspace string) (func(string, string, func() error) error, error) {
	operation, held, err := backuplifecycle.HeldApplicationTransferSource(workspace)
	if err != nil {
		return nil, err
	}
	if !held {
		return deps.mutate, nil
	}
	return func(workspace, command string, execute func() error) error {
		join, err := currentLifecycleMutationJoin(command)
		if err != nil {
			return err
		}
		return lifecyclemutation.WithSnapshotMutation(workspace, join, operation, execute)
	}, nil
}
