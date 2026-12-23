package commands

import (
	"bytes"
	"context"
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
	"github.com/kombifyio/stackkits/internal/identity"
	"github.com/kombifyio/stackkits/internal/localevidence"
	"github.com/kombifyio/stackkits/internal/runtimeexecutor/nativehost"
	"github.com/kombifyio/stackkits/internal/stackspecintent"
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

type fleetAdmitMemberOptions struct {
	node      string
	inventory string
	output    string
	validFor  time.Duration
}

type fleetJoinOptions struct {
	homeKeyID string
}

type fleetCertifyMemberKeyOptions struct {
	inventory string
	output    string
	validFor  time.Duration
}

type fleetRevokeMemberKeyOptions struct {
	node string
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

type fleetMemberKeyCertifyResult struct {
	SchemaVersion   string                       `json:"schemaVersion"`
	CertificatePath string                       `json:"certificatePath"`
	RecordPath      string                       `json:"recordPath"`
	StackID         string                       `json:"stackId"`
	PlanHash        string                       `json:"planHash"`
	Member          fleetmember.ExecutionBinding `json:"member"`
	EvidenceKeyID   string                       `json:"evidenceKeyId"`
	Capability      string                       `json:"capability"`
	ValidUntil      string                       `json:"validUntil"`
	// PinState is Home's trust state of the member key after certification.
	PinState string `json:"pinState"`
}

type fleetMemberKeyRevokeResult struct {
	SchemaVersion       string `json:"schemaVersion"`
	Outcome             string `json:"outcome"`
	Node                string `json:"node"`
	StackID             string `json:"stackId"`
	KeyID               string `json:"keyId"`
	PinState            string `json:"pinState"`
	JoinedServerRemoved bool   `json:"joinedServerRemoved"`
	LinkFlushed         bool   `json:"linkFlushed"`
}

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

type fleetMemberKeyImportResult struct {
	SchemaVersion string                     `json:"schemaVersion"`
	StackID       string                     `json:"stackId"`
	PlanHash      string                     `json:"planHash"`
	Binding       localevidence.LocalBinding `json:"localBinding"`
	EvidenceKeyID string                     `json:"evidenceKeyId"`
	Capability    string                     `json:"capability"`
	ValidUntil    string                     `json:"validUntil"`
	Grants        fleetmember.Grants         `json:"grants"`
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
		Example: `  # On the Foundation Node, admit the Cloud edge declared in the plan
  stackkit fleet admit-member --node cloud-edge`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			return writeFleetFailure(cmd, runFleetAdmitMember(cmd, deps, admitOptions))
		},
	}
	admit.Flags().StringVar(&admitOptions.node, "node", "", "Member node ID from the StackSpec (an enabled worker or edge at a Cloud Site)")
	admit.Flags().StringVar(&admitOptions.inventory, "inventory", "", "Inventory declaring both execution channels (otherwise one conventional inventory file is selected)")
	admit.Flags().StringVar(&admitOptions.output, "output", "", "Workspace-confined admission output (default .stackkit/fleet/member-admissions/<node>.json)")
	admit.Flags().DurationVar(&admitOptions.validFor, "valid-for", fleetmember.MaxAdmissionValidity, "Join window of the admission (at most 24h)")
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
	command.AddCommand(admit, join, certify, importKey, revoke, updatePlan, newFleetAuthorizeMemberRemovalCommand(deps), newFleetSignMemberRecipientCommand(deps))
	return command
}

func writeFleetFailure(cmd *cobra.Command, err error) error {
	if err == nil {
		return nil
	}
	return writeMachineCommandFailure(cmd, err)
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
	var result fleetMemberAdmissionResult
	err = deps.mutate(workspace, "fleet admit-member", func() error {
		spec, inventory, inventoryPath, resolved, err := compileFleetPlan(workspace, options.inventory, "fleet admit-member")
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

// issueFleetMemberEvidenceKeyRequest establishes the member evidence key
// once and writes the proof-of-possession request the member relays to the
// Foundation Node. The private key never leaves member custody.
func issueFleetMemberEvidenceKeyRequest(workspace string, now time.Time, custody fleetmember.Custody) (string, string, error) {
	key, err := localevidence.EstablishMemberEvidenceKey(workspace, custody.StackID, custody.Binding)
	if err != nil {
		return "", "", err
	}
	request, err := fleetmember.NewEvidenceKeyRequest(custody, key, now)
	if err != nil {
		return "", "", err
	}
	document, err := json.MarshalIndent(request, "", "  ")
	if err != nil {
		return "", "", err
	}
	if err := writeFederationPrivateAtomic(workspace, fleetMemberEvidenceKeyRequestPath, append(document, '\n')); err != nil {
		return "", "", fmt.Errorf("persist %s: %w", fleetMemberEvidenceKeyRequestLabel, err)
	}
	return fleetMemberEvidenceKeyRequestPath, key.KeyID, nil
}

func runFleetCertifyMemberKey(cmd *cobra.Command, deps fleetMemberCommandDeps, requestPath string, options fleetCertifyMemberKeyOptions) error {
	workspace, err := federationWorkspace(deps.workspace())
	if err != nil {
		return err
	}
	// A workspace without the Owner custody is refused before any lock file
	// is created; the custody is read again inside each locked step.
	if _, err := localevidence.LoadOwnerCustody(workspace); err != nil {
		return fmt.Errorf("fleet certify-member-key requires the Home owner custody: %w", err)
	}
	raw, err := fleetmember.ReadBounded(resolveFleetInputPath(workspace, requestPath))
	if err != nil {
		return fmt.Errorf("read %s: %w", fleetMemberEvidenceKeyRequestLabel, err)
	}
	var output string
	if strings.TrimSpace(options.output) != "" {
		output, err = federationWorkspacePath(workspace, options.output, "member evidence key certificate output")
		if err != nil {
			return err
		}
	}
	// The workspace lock is taken for each step and released during the
	// Owner's step-up wait for a key replacement; the Owner custody, the plan
	// and the pin are read again after it.
	commit, err := identity.CertifyHomeMemberKey(commandContext(cmd), workspace, identity.HomeMemberKeyCertification{
		Request: raw,
		Locked: func(step func() error) error {
			return deps.mutate(workspace, "fleet certify-member-key", step)
		},
		Certify: func(now time.Time) (fleetmember.EvidenceKeyCertificate, error) {
			owner, err := localevidence.LoadOwnerCustody(workspace)
			if err != nil {
				return fleetmember.EvidenceKeyCertificate{}, fmt.Errorf("fleet certify-member-key requires the Home owner custody: %w", err)
			}
			ownerRef, keyID, public, err := localevidence.OwnerVerificationKey(workspace)
			if err != nil {
				return fleetmember.EvidenceKeyCertificate{}, err
			}
			_, _, _, resolved, err := compileFleetPlan(workspace, options.inventory, "fleet certify-member-key")
			if err != nil {
				return fleetmember.EvidenceKeyCertificate{}, err
			}
			return fleetmember.Certify(fleetmember.CertifyRequest{
				Request: raw, Plan: resolved.Plan, Authority: owner.Binding,
				OwnerRef: ownerRef, KeyID: keyID, PublicKey: public,
				Now: now, ValidFor: options.validFor,
			})
		},
		Approve: func(ctx context.Context, action identity.HomeStepUpAction, summary string) error {
			return awaitIdentityOwnerStepUp(ctx, cmd, workspace, action, summary)
		},
		// The --output copy is written under the same workspace lock as the
		// certification it copies.
		Record: func(commit fleetmember.CertificationCommit) error {
			if output == "" {
				return nil
			}
			if err := writeFederationPrivateAtomic(workspace, output, commit.Document); err != nil {
				return fmt.Errorf("persist member evidence key certificate: %w", err)
			}
			return nil
		},
		Now: deps.now,
	})
	if err != nil {
		return err
	}
	certificatePath := commit.RecordPath
	if output != "" {
		certificatePath = output
	}
	certificate := commit.Certificate
	return writeCommandResult(cmd, cmd.CommandPath(), fleetMemberKeyCertifyResult{
		SchemaVersion: fleetMemberKeyCertifyResultSchema, CertificatePath: certificatePath, RecordPath: commit.RecordPath,
		StackID: certificate.StackID, PlanHash: certificate.PlanHash, Member: certificate.Member,
		EvidenceKeyID: certificate.Key.KeyID, Capability: certificate.Capability,
		ValidUntil: certificate.ValidUntil.Format(time.RFC3339), PinState: string(commit.Pin.State),
	})
}

func runFleetRevokeMemberKey(cmd *cobra.Command, deps fleetMemberCommandDeps, options fleetRevokeMemberKeyOptions) error {
	node := strings.TrimSpace(options.node)
	if node == "" {
		return errors.New("fleet revoke-member-key requires --node")
	}
	workspace, err := federationWorkspace(deps.workspace())
	if err != nil {
		return err
	}
	// The revocation takes the pin, link and joined-servers locks, never the
	// workspace lock, so an apply or a pending key replacement cannot hold
	// it off. Step 2 closes the member's inter-site link at once.
	flush := func(pin fleetmember.MemberKeyPin) (bool, error) {
		return nativehost.FlushFederationLinkPeer(cmd.Context(), workspace, pin)
	}
	revocation, err := identity.RevokeHomeMemberKey(workspace, node, deps.now(), flush)
	if err != nil {
		// A pin, link or joined-servers lock that another step holds is the
		// same retryable link_lock_busy as in every other link step.
		return nativehost.LinkLockBusy(err)
	}
	outcome := "revoked"
	if revocation.AlreadyRevoked {
		outcome = "already-revoked"
	}
	return writeCommandResult(cmd, cmd.CommandPath(), fleetMemberKeyRevokeResult{
		SchemaVersion: fleetMemberKeyRevokeResultSchema, Outcome: outcome, Node: revocation.Pin.Member.NodeRef,
		StackID: revocation.Pin.StackID, KeyID: revocation.Pin.KeyID, PinState: string(revocation.Pin.State),
		JoinedServerRemoved: revocation.JoinedServerRemoved, LinkFlushed: revocation.LinkFlushed,
	})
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
	verified, err := fleetmember.VerifyPlanUpdate(custody, raw, deps.now())
	if err != nil {
		return err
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
	// The compare-and-swap expects the CUE-normalized hash of the StackSpec
	// the held custody admitted, the hash the store compares, so an update
	// that raced another one never replaces the StackSpec that one stored.
	heldSpec, err := custody.AdmittedStackSpec()
	if err != nil {
		return err
	}
	held, err := service.ValidateStackSpec(heldSpec)
	if err != nil {
		return fmt.Errorf("normalize the held admitted StackSpec: %w", err)
	}
	specPath, _, _, err := config.NewLoader(workspace).ResolveStackSpecPathForRead(specFile)
	if err != nil {
		return err
	}
	persisted, err := stackspecintent.Persist(stackspecintent.Request{
		WorkspaceRoot: workspace, SpecPath: specPath, Candidate: verified.StackSpec,
		ExpectedSpecHash: held.SpecHash, BuildVersion: version, Authority: service,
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

func runFleetImportMemberKey(cmd *cobra.Command, deps fleetMemberCommandDeps, certificatePath string) error {
	workspace, err := federationWorkspace(deps.workspace())
	if err != nil {
		return err
	}
	raw, err := fleetmember.ReadBounded(resolveFleetInputPath(workspace, certificatePath))
	if err != nil {
		return fmt.Errorf("read member evidence key certificate: %w", err)
	}
	var result fleetMemberKeyImportResult
	err = deps.mutate(workspace, "fleet import-member-key", func() error {
		evidence, err := fleetmember.ImportEvidenceKeyCertificate(workspace, raw, deps.now())
		if err != nil {
			return err
		}
		result = fleetMemberKeyImportResult{
			SchemaVersion: fleetMemberKeyImportResultSchema,
			StackID:       evidence.Certificate.StackID, PlanHash: evidence.Certificate.PlanHash,
			Binding: evidence.Custody.Binding, EvidenceKeyID: evidence.Key.KeyID,
			Capability: evidence.Certificate.Capability, Grants: evidence.Certificate.Grants,
			ValidUntil: evidence.Certificate.ValidUntil.Format(time.RFC3339),
		}
		return nil
	})
	if err != nil {
		return err
	}
	return writeCommandResult(cmd, cmd.CommandPath(), result)
}

// compileFleetPlan compiles the current plan of a Foundation Node exactly from
// its persisted StackSpec and the shared Inventory.
func compileFleetPlan(workspace, inventoryFlag, operation string) ([]byte, []byte, string, architecturev2.Result, error) {
	spec, _, err := readFleetStackSpec(workspace)
	if err != nil {
		return nil, nil, "", architecturev2.Result{}, err
	}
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

func resolveFleetInputPath(workspace, candidate string) string {
	if filepath.IsAbs(candidate) {
		return candidate
	}
	return filepath.Join(workspace, candidate)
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
