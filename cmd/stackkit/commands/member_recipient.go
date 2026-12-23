package commands

import (
	"io"
	"time"

	"github.com/spf13/cobra"

	"github.com/kombifyio/stackkits/internal/backupcustody"
	"github.com/kombifyio/stackkits/internal/fleetmember"
	"github.com/kombifyio/stackkits/internal/hostcustody"
	"github.com/kombifyio/stackkits/internal/localevidence"
)

// nodeRecipientStatement is the recipient statement this server prints. A
// server with Owner custody signs the host recipient statement itself. The
// Cloud member of a Modern Homelab holds no Owner key: it prints the member
// recipient statement, which Home countersigns with
// `stackkit fleet sign-member-recipient` before any authority seals to it.
func nodeRecipientStatement(workspace, challenge string, now time.Time) (any, error) {
	signer, err := localevidence.LoadLocalSigner(workspace)
	if err == nil && signer.Member {
		return hostcustody.MemberRecipientStatementFor(backupcustody.HostStore(workspace), challenge, now)
	}
	return hostcustody.RecipientStatement(backupcustody.HostStore(workspace), challenge, now)
}

// cloudMemberSigner reports a workspace whose local records are signed by a
// member evidence key. It does not require Home's certificate.
func cloudMemberSigner(workspace string) bool {
	signer, err := localevidence.LoadLocalSigner(workspace)
	return err == nil && signer.Member
}

// isModernCloudMember reports a Cloud member whose evidence key Home certified
// for exactly this key. An expired certificate still counts: backup run and
// its schedule keep working when Home has been unreachable for weeks. A
// missing or foreign certificate does not.
func isModernCloudMember(workspace string) bool {
	if !cloudMemberSigner(workspace) {
		return false
	}
	_, err := fleetmember.LoadIssuedMemberEvidence(workspace)
	return err == nil
}

// requireCurrentMemberCertificate refuses backup target recipient, import and
// status when Home's certificate for this key is missing, expired or foreign.
// Backup run and the schedule do not call it.
func requireCurrentMemberCertificate(workspace string) error {
	if !cloudMemberSigner(workspace) {
		return nil
	}
	_, err := fleetmember.LoadMemberEvidence(workspace, time.Now().UTC())
	return err
}

func newFleetSignMemberRecipientCommand(deps fleetMemberCommandDeps) *cobra.Command {
	var challenge string
	command := &cobra.Command{
		Use:   "sign-member-recipient <statement-file|->",
		Short: "Countersign a Cloud member's recipient key on Home",
		Long: `Countersign the recipient statement of the Cloud server of a Modern Homelab.

The Cloud server holds no Owner key. It prints a statement of its recipient key
signed by its own member key ('stackkit backup target recipient' on the Cloud
server). On Home this command checks that statement against the member key Home
pinned and certified for that server, and only when the person confirmed the
Cloud server at home (pin state pinned-owner-confirmed). It then prints the
ordinary host recipient statement for that server, signed by Home's Owner key,
to which a delivering authority seals the off-site store. No secret passes
through Home.

Refusals: member_not_confirmed (not confirmed at home yet), member_revoked,
member_key_pinned, member_recipient_other_node, member_recipient_invalid.`,
		Example: `  # On Home, with the statement the Cloud server printed
  stackkit fleet sign-member-recipient cloud-recipient.json --challenge "$CHALLENGE"`,
		Args:        cobra.ExactArgs(1),
		Annotations: map[string]string{noDeployObservabilityAnnotation: "true"},
		RunE: func(cmd *cobra.Command, args []string) error {
			workspace, err := federationWorkspace(deps.workspace())
			if err != nil {
				return err
			}
			var raw []byte
			if args[0] == "-" {
				raw, err = io.ReadAll(io.LimitReader(cmd.InOrStdin(), 64<<10))
			} else {
				raw, err = readFleetAdmission(workspace, args[0])
			}
			if err != nil {
				return err
			}
			issuer, err := identityJoinMemberIssuer(workspace)
			if err != nil {
				return err
			}
			statement, err := fleetmember.CountersignMemberRecipient(workspace, issuer, raw, challenge, deps.now())
			if err != nil {
				return err
			}
			return writeCommandResult(cmd, cmd.CommandPath(), statement)
		},
	}
	command.Flags().StringVar(&challenge, "challenge", "", "The delivering authority's challenge the member statement answers")
	return command
}
