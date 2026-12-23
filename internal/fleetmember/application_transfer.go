package fleetmember

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"time"

	"github.com/kombifyio/stackkits/internal/backupcustody"
	"github.com/kombifyio/stackkits/internal/confinedfs"
	"github.com/kombifyio/stackkits/internal/localevidence"
)

// An application moves between Home and its joined Cloud server inside one
// StackSpec (kombify-StackKits-q9rr). Home signs its transfer documents with
// the Owner key, the Cloud server with its member evidence key under the
// member transfer domain. Neither side trusts the key a document carries: Home
// checks it against the member key it pinned, the member against the Home key
// it pinned at fleet join.
var (
	// ErrTransferPeerMember: the signer is not exactly the pinned member of
	// this StackInstance.
	ErrTransferPeerMember = errors.New("member_transfer_peer: the application transfer is signed for another StackInstance, Site, node or key than the Cloud server Home pinned")
	// ErrTransferPeerHome: a member accepts an application transfer only from
	// or to the Home that admitted it.
	ErrTransferPeerHome = errors.New("member_transfer_home: a Cloud server moves applications only with the Home key it pinned at fleet join")
	// ErrPreviousAdmissionMissing: this member keeps no admission before the
	// one it holds.
	ErrPreviousAdmissionMissing = errors.New("member_previous_admission_missing: this member holds no earlier Home admission; run fleet update-plan with Home's admission of the relocation candidate first")
)

// previousAdmissionPath keeps the last admission with another StackSpec that a
// plan update replaced. It is Home-signed, so it authenticates itself.
const previousAdmissionPath = ".stackkit/fleet/previous-member-admission.json"

// RequirePinnedTransferMember runs on Home before it trusts a transfer document
// signed by a Cloud member. signerRef and fingerprint are the signer the
// document is verified against. They must name exactly the member key Home
// pinned and certified for this StackInstance, while that pin is
// pinned-owner-confirmed. A revoked, unconfirmed, expired or replaced key, and
// a key of another node, is refused.
func RequirePinnedTransferMember(workspaceRoot string, issuer HomeVerifier, stackID, signerRef, fingerprint string, now time.Time) error {
	member, err := transferMemberRef(signerRef)
	if err != nil {
		return err
	}
	release, err := LockMemberKeyPins(workspaceRoot)
	if err != nil {
		return err
	}
	defer release()
	pin, err := ReadMemberKeyPin(workspaceRoot, member.NodeRef)
	if err != nil {
		return err
	}
	if stackID == "" || pin.StackID != stackID || pin.Member != member {
		return ErrTransferPeerMember
	}
	public, err := RequirePinnedMemberKey(workspaceRoot, issuer, stackID, pin.Member, pin.KeyID, now)
	if err != nil {
		return err
	}
	if pin.State != MemberKeyPinnedOwnerConfirmed {
		return fmt.Errorf("%w (node %s is %s)", ErrMemberNotConfirmed, member.NodeRef, pin.State)
	}
	if localevidence.ApplicationTransferFingerprint(public) != fingerprint {
		return fmt.Errorf("%w (node %s)", ErrTransferPeerMember, member.NodeRef)
	}
	return nil
}

// TransferMemberNode is the node a member transfer signer reference names.
func TransferMemberNode(signerRef string) (string, error) {
	member, err := transferMemberRef(signerRef)
	return member.NodeRef, err
}

func transferMemberRef(signerRef string) (MemberRef, error) {
	if !localevidence.IsMemberLocalOwnerRef(signerRef) {
		return MemberRef{}, ErrTransferPeerMember
	}
	_, tuple, _ := strings.Cut(signerRef, ":")
	siteRef, nodeRef, found := strings.Cut(tuple, "/")
	if !found || !ValidMemberRef(siteRef) || !ValidMemberRef(nodeRef) ||
		localevidence.MemberLocalOwnerRef(localevidence.LocalBinding{SiteRef: siteRef, NodeRef: nodeRef}) != signerRef {
		return MemberRef{}, ErrTransferPeerMember
	}
	return MemberRef{SiteRef: siteRef, NodeRef: nodeRef}, nil
}

// RequireHomeTransferPeer runs on a member. The other side of its application
// transfer is always the Home that admitted it: the same StackInstance, the
// pinned Owner and the pinned Home key.
func RequireHomeTransferPeer(custody Custody, stackID, ownerRef, fingerprint string) error {
	public, err := base64.RawStdEncoding.Strict().DecodeString(custody.Verifier.PublicKey)
	if err != nil {
		return ErrTransferPeerHome
	}
	if stackID == "" || stackID != custody.StackID || ownerRef == "" || ownerRef != custody.Verifier.OwnerRef ||
		fingerprint != localevidence.ApplicationTransferFingerprint(public) {
		return ErrTransferPeerHome
	}
	return nil
}

// HoldsAdmission reports whether custody was installed from exactly raw.
func (c Custody) HoldsAdmission(raw []byte) bool {
	verified, err := Verify(raw, c.Verifier.KeyID, c.Admission.IssuedAt)
	return err == nil && verified.Digest == c.AdmissionDigest
}

// retainPreviousAdmission keeps the admission a plan update replaces when the
// update carries another StackSpec. An update for the same StackSpec keeps the
// earlier record, so a renewed plan never hides the intent before a move.
func retainPreviousAdmission(workspaceRoot string, held, next Admission) error {
	if held.SpecHash == next.SpecHash {
		return nil
	}
	raw, err := json.Marshal(held)
	if err != nil {
		return err
	}
	if len(raw) > MaxAdmissionBytes {
		return errors.New("the held member admission exceeds its bound")
	}
	if err := writeFleetPrivateRecord(workspaceRoot, previousAdmissionPath, raw); err != nil {
		return fmt.Errorf("retain the previous member admission: %w", err)
	}
	return nil
}

// PreviousStackSpec returns the StackSpec Home admitted this member under
// before the one it holds. The record is Home-signed: it must verify against
// the pinned Home key, name the same StackInstance, member and authority tuple
// and be older than the held admission.
func PreviousStackSpec(workspaceRoot string, custody Custody) ([]byte, error) {
	raw, found, err := readPreviousAdmission(workspaceRoot)
	if err != nil {
		return nil, err
	}
	if !found {
		return nil, ErrPreviousAdmissionMissing
	}
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	var head Admission
	if err := decoder.Decode(&head); err != nil {
		return nil, fmt.Errorf("decode the previous member admission: %w", err)
	}
	// The admission window bounded the join; here only its integrity counts.
	verified, err := Verify(raw, custody.Verifier.KeyID, head.IssuedAt)
	if err != nil {
		return nil, fmt.Errorf("verify the previous member admission: %w", err)
	}
	admission, held := verified.Admission, custody.Admission
	if admission.Verifier != custody.Verifier || admission.StackID != held.StackID ||
		admission.Member != held.Member || admission.Authority != held.Authority || !admission.IssuedAt.Before(held.IssuedAt) {
		return nil, ErrPreviousAdmissionMissing
	}
	return verified.StackSpec, nil
}

func readPreviousAdmission(workspaceRoot string) ([]byte, bool, error) {
	root, err := confinedfs.Open(workspaceRoot)
	if err != nil {
		return nil, false, err
	}
	defer func() { _ = root.Close() }()
	transaction, err := root.BeginTransaction()
	if err != nil {
		return nil, false, err
	}
	defer func() { _ = transaction.Close() }()
	exists, _, err := transaction.Exists(previousAdmissionPath)
	if err != nil || !exists {
		return nil, false, err
	}
	raw, info, err := transaction.ReadStableBounded(previousAdmissionPath, MaxAdmissionBytes)
	if err != nil {
		return nil, false, fmt.Errorf("read the previous member admission: %w", err)
	}
	if !info.Mode().IsRegular() || info.Mode().Perm() != 0o600 {
		return nil, false, fmt.Errorf("the previous member admission has mode %s, want 0600", info.Mode())
	}
	if err := backupcustody.RequirePrivatePath(filepath.Join(workspaceRoot, filepath.FromSlash(previousAdmissionPath)), false); err != nil {
		return nil, false, fmt.Errorf("the previous member admission: %w", err)
	}
	return raw, true, nil
}
