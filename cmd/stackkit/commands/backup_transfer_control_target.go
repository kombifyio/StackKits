package commands

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"
	"time"

	"filippo.io/age"
	"github.com/kombifyio/stackkits/internal/backuplifecycle"
	"github.com/kombifyio/stackkits/internal/confinedfs"
	"github.com/kombifyio/stackkits/internal/localevidence"
	"github.com/kombifyio/stackkits/internal/restoreactivation"
	"github.com/spf13/cobra"
)

type applicationTransferDestinationAdmission struct {
	APIVersion  string                                         `json:"apiVersion"`
	Destination backuplifecycle.ApplicationTransferDestination `json:"destination"`
	Signature   localevidence.ApplicationTransferSignature     `json:"signature"`
}

func runApplicationTransferTarget(cmd *cobra.Command, _ []string) error {
	workspace := getWorkDir()
	identityFile, _ := cmd.Flags().GetString("identity-file")
	expected, _ := cmd.Flags().GetString("expected-plan-hash")
	candidatePath, _ := cmd.Flags().GetString("candidate-spec")
	sourceOwner, _ := cmd.Flags().GetString("source-owner")
	expectedSpec, _ := cmd.Flags().GetString("expected-spec-hash")
	portableDigest, _ := cmd.Flags().GetString("portable-configuration-digest")
	managed, err := applicationTransferManaged(workspace)
	if err != nil {
		return err
	}
	if portableDigest != "" && !applicationTransferConfigurationDigestPattern.MatchString(portableDigest) {
		return errors.New("portable application configuration digest is invalid")
	}
	var nonce [32]byte
	if _, err = rand.Read(nonce[:]); err != nil {
		return err
	}
	nonceHex := hex.EncodeToString(nonce[:])
	// A managed node, and every relocation, receives the exact candidate and
	// records the intent it replaces. A standalone transfer keeps its
	// operator-authored, already generated receiving plan.
	// Every failure after a managed admit changed the desired intent returns
	// the node to the intent the admit recorded before it persisted.
	admitted := false
	fail := func(cause error) error {
		if !admitted {
			return cause
		}
		if _, restoreErr := restoreApplicationTransferAdmittedIntent(cmd.Context(), workspace, nonceHex); restoreErr != nil {
			return errors.Join(cause, fmt.Errorf("restore the prior receiving intent: %w", restoreErr))
		}
		return cause
	}
	// Relocation records the placement it replaces on every node, including a
	// Standard node that has no Homelab capability. relocate-abort restores
	// that record. A plain transfer on a standalone node still arrives already
	// generated and does not take a candidate here.
	relocate := strings.Contains(cmd.CommandPath(), "relocate-target")
	member, err := localevidence.IsFleetMember(workspace)
	if err != nil {
		return err
	}
	if member && !relocate {
		return errors.New("a Cloud member receives an application only from its own Home, with stackkit backup relocate-target")
	}
	if managed || relocate {
		if candidatePath == "" || sourceOwner == "" || expectedSpec == "" || portableDigest == "" {
			if managed {
				return errors.New("managed receiving admission requires --candidate-spec, --expected-spec-hash, --source-owner, --portable-configuration-digest and --capability")
			}
			return errors.New("relocation admission records the prior placement and requires --candidate-spec, --expected-spec-hash, --source-owner and --portable-configuration-digest")
		}
		admit := admitManagedApplicationTransferCandidate
		if relocate {
			admit = admitManagedApplicationRelocationCandidate
		}
		if member {
			admit = admitMemberRelocationCandidate
		}
		planHash, e := admit(cmd, workspace, candidatePath, sourceOwner, expectedSpec, portableDigest, nonceHex)
		if e != nil {
			return e
		}
		// A member's StackSpec came with Home's signed admission; a later
		// failure here changed nothing that would have to be restored.
		admitted = !member
		if expected != "" && expected != planHash {
			return fail(errors.New("generated receiving plan differs from --expected-plan-hash"))
		}
		expected = planHash
	} else if candidatePath != "" || sourceOwner != "" || expectedSpec != "" || portableDigest != "" {
		return errors.New("--candidate-spec, --expected-spec-hash, --source-owner and --portable-configuration-digest admit a managed node only; author and generate the receiving intent first")
	}
	if expected == "" {
		return errors.New("receiving admission requires --expected-plan-hash")
	}
	var identity *age.X25519Identity
	if identityFile != "" {
		identities, e := backuplifecycle.ReadEmergencyIdentities(identityFile)
		if e != nil {
			return fail(e)
		}
		if len(identities) != 1 {
			return fail(errors.New("receiving admission requires exactly one private X25519 identity"))
		}
		x, ok := identities[0].(*age.X25519Identity)
		if !ok {
			return fail(errors.New("receiving admission requires X25519 identity"))
		}
		identity = x
	} else if identity, err = newApplicationTransferIdentity(); err != nil {
		return fail(err)
	}
	current, err := inspectNativeV2TransferGeneratedAuthority(cmd.Context(), workspace, specFile)
	if err != nil {
		return fail(err)
	}
	if err = current.Plan.RequireExpectedPlanHash(expected); err != nil {
		return fail(err)
	}
	if err = restoreactivation.RequireApplicationSignInHere(current.WorkspaceRoot, current.Owner.Binding.SiteRef, current.Owner.Binding.NodeRef, current.Plan, current.Manifest); err != nil {
		return fail(err)
	}
	var plan struct {
		StackID string `json:"stackId"`
	}
	if err = json.Unmarshal(current.Plan.Canonical(), &plan); err != nil {
		return fail(err)
	}
	signer, err := localevidence.LoadApplicationTransferSigner(current.WorkspaceRoot)
	if err != nil {
		return fail(err)
	}
	admission := applicationTransferDestinationAdmission{APIVersion: "stackkit.application-transfer-destination/v1", Destination: backuplifecycle.ApplicationTransferDestination{OwnerRef: current.OwnerRef, SigningFingerprint: signer.Fingerprint, StackID: plan.StackID, SiteRef: current.Owner.Binding.SiteRef, NodeRef: current.Owner.Binding.NodeRef, PlanHash: expected, Recipient: identity.Recipient().String(), Nonce: nonceHex, PortableConfigurationDigest: portableDigest, ExpiresAt: time.Now().UTC().Add(12 * time.Hour)}}
	canonical, err := json.Marshal(admission)
	if err != nil {
		return fail(err)
	}
	admission.Signature, err = localevidence.SignApplicationTransfer(current.WorkspaceRoot, canonical)
	if err != nil {
		return fail(err)
	}
	if identityFile == "" {
		if err = persistApplicationTransferIdentity(current.WorkspaceRoot, admission.Destination.Nonce, identity); err != nil {
			return fail(err)
		}
	}
	if err = persistApplicationTransferAdmission(current.WorkspaceRoot, admission); err != nil {
		return fail(err)
	}
	return json.NewEncoder(cmd.OutOrStdout()).Encode(admission)
}

func verifyApplicationTransferDestinationAdmission(admission applicationTransferDestinationAdmission, expectedOwner, fingerprint string, fresh ...bool) error {
	if admission.APIVersion != "stackkit.application-transfer-destination/v1" || admission.Destination.OwnerRef != expectedOwner || admission.Destination.SigningFingerprint != fingerprint || len(admission.Destination.Nonce) != 64 || ((len(fresh) == 0 || fresh[0]) && !admission.Destination.ExpiresAt.After(time.Now())) || admission.Destination.ExpiresAt.After(time.Now().Add(24*time.Hour)) {
		return errors.New("receiving admission is invalid, expired or differs from pinned destination")
	}
	signature := admission.Signature
	admission.Signature = localevidence.ApplicationTransferSignature{}
	canonical, err := json.Marshal(admission)
	if err != nil {
		return err
	}
	return localevidence.VerifyApplicationTransfer(canonical, signature, expectedOwner, fingerprint)
}

func persistApplicationTransferAdmission(workspace string, a applicationTransferDestinationAdmission) error {
	root, err := confinedfs.Open(workspace)
	if err != nil {
		return err
	}
	defer root.Close()
	tx, err := root.BeginTransaction()
	if err != nil {
		return err
	}
	defer tx.Close()
	dir := ".stackkit/backups/transfer-admissions"
	if err = tx.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	raw, err := json.Marshal(a)
	if err != nil {
		return err
	}
	return tx.WriteFileExclusive(dir+"/"+a.Destination.Nonce+".json", raw, 0o600)
}

func verifyApplicationTransferIssuedAdmission(workspace string, t backuplifecycle.ApplicationTransfer, fresh bool) error {
	if len(t.Destination.Nonce) != 64 {
		return errors.New("invalid receiving admission nonce")
	}
	if _, err := hex.DecodeString(t.Destination.Nonce); err != nil {
		return err
	}
	root, err := confinedfs.Open(workspace)
	if err != nil {
		return err
	}
	defer root.Close()
	tx, err := root.BeginTransaction()
	if err != nil {
		return err
	}
	defer tx.Close()
	raw, _, err := tx.ReadStable(".stackkit/backups/transfer-admissions/" + t.Destination.Nonce + ".json")
	if err != nil {
		return errors.New("destination has not issued this transfer admission")
	}
	var a applicationTransferDestinationAdmission
	if err = json.Unmarshal(raw, &a); err != nil {
		return err
	}
	if a.Destination != t.Destination || a.APIVersion != "stackkit.application-transfer-destination/v1" {
		return errors.New("transfer differs from exact destination-issued admission")
	}
	signer, err := localevidence.LoadApplicationTransferSigner(workspace)
	if err != nil {
		return err
	}
	fingerprint := signer.Fingerprint
	if fingerprint != a.Destination.SigningFingerprint || signer.OwnerRef != a.Destination.OwnerRef {
		return errors.New("destination key/owner changed since issued admission")
	}
	signature := a.Signature
	a.Signature = localevidence.ApplicationTransferSignature{}
	canonical, err := json.Marshal(a)
	if err != nil {
		return err
	}
	if err = localevidence.VerifyApplicationTransfer(canonical, signature, signer.OwnerRef, fingerprint); err != nil {
		return err
	}
	if fresh && !a.Destination.ExpiresAt.After(time.Now()) {
		return errors.New("destination-issued admission expired")
	}
	return nil
}

type applicationTransferAdmissionConsumption struct {
	TransferID        string                                         `json:"transferId"`
	SourceOwner       string                                         `json:"sourceOwner"`
	SourceFingerprint string                                         `json:"sourceFingerprint"`
	CiphertextDigest  string                                         `json:"ciphertextDigest"`
	Destination       backuplifecycle.ApplicationTransferDestination `json:"destination"`
	Signature         localevidence.OwnerPolicyStateSignature        `json:"signature"`
}

func consumeApplicationTransferAdmission(workspace string, t backuplifecycle.ApplicationTransfer, sourceFingerprint, ciphertextDigest string) error {
	if withdrawn, err := applicationTransferAdmissionWithdrawn(workspace, t.Destination.Nonce); err != nil {
		return err
	} else if withdrawn {
		return errors.New("the receiving admission was withdrawn; nothing is adopted")
	}
	record := applicationTransferAdmissionConsumption{TransferID: t.ID, SourceOwner: t.SourceOwner, SourceFingerprint: sourceFingerprint, CiphertextDigest: strings.TrimPrefix(ciphertextDigest, "sha256:"), Destination: t.Destination}
	canonical, err := json.Marshal(record)
	if err != nil {
		return err
	}
	root, err := confinedfs.Open(workspace)
	if err != nil {
		return err
	}
	defer root.Close()
	tx, err := root.BeginTransaction()
	if err != nil {
		return err
	}
	defer tx.Close()
	file := ".stackkit/backups/transfer-admissions/" + t.Destination.Nonce + "-consumed.json"
	raw, _, err := tx.ReadStable(file)
	if err == nil {
		var prior applicationTransferAdmissionConsumption
		if err = json.Unmarshal(raw, &prior); err != nil {
			return err
		}
		signature := prior.Signature
		prior.Signature = localevidence.OwnerPolicyStateSignature{}
		signed, e := json.Marshal(prior)
		if e != nil {
			return e
		}
		if e = localevidence.VerifyLocalPolicyState(workspace, signed, signature); e != nil {
			return e
		}
		if string(signed) != string(canonical) {
			return errors.New("destination-issued nonce was already consumed by a different exact source/ciphertext/transfer")
		}
		return nil
	}
	if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	record.Signature, err = localevidence.SignLocalPolicyState(workspace, canonical)
	if err != nil {
		return err
	}
	raw, err = json.Marshal(record)
	if err != nil {
		return err
	}
	return tx.WriteFileExclusive(file, raw, 0o600)
}
