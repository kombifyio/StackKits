package commands

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"time"

	"github.com/kombifyio/stackkits/internal/architecturev2"
	"github.com/kombifyio/stackkits/internal/fleetmember"
	"github.com/kombifyio/stackkits/internal/identity"
	"github.com/kombifyio/stackkits/internal/localevidence"
	"github.com/kombifyio/stackkits/internal/runtimeexecutor/nativehost"
	"github.com/spf13/cobra"
)

type fleetCertifyMemberKeyOptions struct {
	inventory     string
	output        string
	validFor      time.Duration
	candidateSpec string
}

type fleetRevokeMemberKeyOptions struct {
	node string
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
	mutate, err := fleetMemberDocumentMutation(deps, workspace)
	if err != nil {
		return err
	}
	// The workspace lock is taken for each step and released during the
	// Owner's step-up wait for a key replacement; the Owner custody, the plan
	// and the pin are read again after it.
	commit, err := identity.CertifyHomeMemberKey(commandContext(cmd), workspace, identity.HomeMemberKeyCertification{
		Request: raw,
		Locked: func(step func() error) error {
			return mutate(workspace, "fleet certify-member-key", step)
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
			var resolved architecturev2.Result
			if options.candidateSpec == "" {
				_, _, _, resolved, err = compileFleetPlan(workspace, options.inventory, "fleet certify-member-key")
			} else {
				resolved, err = compileAdmittedRelocationPlan(workspace, raw, options)
			}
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

func resolveFleetInputPath(workspace, candidate string) string {
	if filepath.IsAbs(candidate) {
		return candidate
	}
	return filepath.Join(workspace, candidate)
}
