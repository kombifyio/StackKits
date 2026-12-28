package localevidence

import (
	"bytes"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"strings"
)

// IssuedSecretTarget binds a deferred credential to one use of a slot.
// The signed record also binds the owner, node custody and opaque locator.
type IssuedSecretTarget struct {
	Module, Workload, Instance, Site, Node, Adapter, Slot string
}

func (t IssuedSecretTarget) valid() bool {
	for _, field := range []string{t.Module, t.Workload, t.Instance, t.Site, t.Node, t.Adapter, t.Slot} {
		if strings.TrimSpace(field) == "" {
			return false
		}
	}
	return true
}

type pendingIssuedSecret struct {
	Target     IssuedSecretTarget `json:"target"`
	IssuanceID string             `json:"issuanceId"`
	Ciphertext string             `json:"ciphertext"`
	Digest     string             `json:"digest"`
}

func (p pendingIssuedSecret) valid() bool {
	raw, err := base64.RawStdEncoding.Strict().DecodeString(p.Ciphertext)
	sum := sha256.Sum256(raw)
	return err == nil && len(raw) > 0 && len(raw) <= maxIssuedSecretBytes+1024 &&
		p.Target.valid() && validIssuanceID(p.IssuanceID) && p.Digest == hex.EncodeToString(sum[:])
}

func (record localSecretCustody) validateIssuance() error {
	if record.ActiveIssuanceID != "" && ((record.Kind != localEncryptedIssuedSecretCustodyKind && record.Kind != localIssuedSecretCustodyKind) || !validIssuanceID(record.ActiveIssuanceID)) {
		return errors.New("localevidence: invalid active issuance")
	}
	if record.Pending != nil && (record.Kind == localWalletBoundSecretCustodyKind || !record.Pending.valid() || record.Pending.Digest == record.MaterialDigest) {
		return errors.New("localevidence: invalid pending credential")
	}
	return nil
}

func validIssuanceID(id string) bool {
	return id != "" && len(id) <= 128 && strings.TrimSpace(id) == id
}

// IssuedSecretSlot is opened under the existing setup or Apply writer lock.
// It retains an opaque comparison token, never the material or its locator.
type IssuedSecretSlot struct {
	target                       IssuedSecretTarget
	refDigest, current, pending  string
	issuanceID, activeIssuanceID string
	issued                       bool
	walletBound                  bool
}

func OpenIssuedSecretSlot(workspace, ref string, target IssuedSecretTarget) (IssuedSecretSlot, error) {
	digest, err := localSecretRefDigest(ref)
	if err != nil || !target.valid() {
		return IssuedSecretSlot{}, errors.New("localevidence: invalid issued credential target")
	}
	record, err := loadLocalSecretCustody(workspace, digest)
	if err != nil {
		return IssuedSecretSlot{}, err
	}
	s := IssuedSecretSlot{target: target, refDigest: digest, current: record.MaterialDigest}
	s.walletBound = record.Kind == localWalletBoundSecretCustodyKind
	s.issued = record.Kind == localEncryptedIssuedSecretCustodyKind || record.Kind == localIssuedSecretCustodyKind
	s.activeIssuanceID = record.ActiveIssuanceID
	if p := record.Pending; p != nil {
		if p.Target != target {
			return IssuedSecretSlot{}, errors.New("localevidence: pending credential belongs to a different workload target")
		}
		s.pending, s.issuanceID = p.Digest, p.IssuanceID
	}
	return s, nil
}

func (s IssuedSecretSlot) Pending() bool { return s.pending != "" }

// PendingIssuanceID is the issuer's resource ID for readback, not a credential.
func (s IssuedSecretSlot) PendingIssuanceID() string { return s.issuanceID }

// ActiveIssuance returns the ID authenticated with the delivered ciphertext.
// An issued value without an ID is not a fresh slot. Its identity is unproven.
func (s IssuedSecretSlot) ActiveIssuance() (string, bool) { return s.activeIssuanceID, s.issued }

// CanStage must be checked before asking the issuer to rotate anything.
// Wallet-managed values remain readable by their ordinary resolver.
func (s IssuedSecretSlot) CanStage() bool {
	return s.target.valid() && !s.walletBound && !s.Pending()
}

func (s IssuedSecretSlot) read(workspace string) (localSecretCustody, error) {
	if !s.target.valid() || s.refDigest == "" {
		return localSecretCustody{}, errors.New("localevidence: unopened issued credential slot")
	}
	record, err := loadLocalSecretCustody(workspace, s.refDigest)
	if err != nil {
		return localSecretCustody{}, err
	}
	p := record.Pending
	if record.MaterialDigest != s.current || record.ActiveIssuanceID != s.activeIssuanceID || record.Kind == localWalletBoundSecretCustodyKind ||
		(p != nil) != s.Pending() || p != nil && (p.Digest != s.pending || p.Target != s.target || p.IssuanceID != s.issuanceID) {
		return localSecretCustody{}, errors.New("localevidence: issued credential changed during setup or Apply")
	}
	return record, nil
}

func (s IssuedSecretSlot) save(workspace string, record localSecretCustody) error {
	signature, err := SignOwnerPolicyState(workspace, localSecretSigningBytes(record))
	if err != nil {
		return err
	}
	record.Signature = signature
	return writeLocalSecretCustody(workspace, s.refDigest, record)
}

// BindActiveIssuance signs a missing issuer ID without changing the value
// installed on the node. Setup first checks the value at the issuer and
// compares the returned ID with the authenticated owner's listing.
func (s IssuedSecretSlot) BindActiveIssuance(workspace, id string) (IssuedSecretSlot, error) {
	if !s.issued || !s.CanStage() || s.activeIssuanceID != "" || !validIssuanceID(id) {
		return IssuedSecretSlot{}, errors.New("localevidence: cannot bind an active issuance")
	}
	record, err := s.read(workspace)
	if err != nil {
		return IssuedSecretSlot{}, err
	}
	record.ActiveIssuanceID = id
	if err := s.save(workspace, record); err != nil {
		return IssuedSecretSlot{}, err
	}
	s.activeIssuanceID = id
	return s, nil
}

// ForIssuerReadback returns only the issuance setup is reconciling. The
// issuer authenticates these bytes before setup accepts a key ID. The caller
// clears the result after the request and never puts it in a receipt.
func (s IssuedSecretSlot) ForIssuerReadback(workspace string) ([]byte, error) {
	if s.Pending() {
		record, err := s.replacement(workspace)
		if err != nil {
			return nil, err
		}
		return decryptLocalIssuedSecret(workspace, record)
	}
	if !s.issued {
		return nil, errors.New("localevidence: no issued credential to check")
	}
	record, err := s.read(workspace)
	if err != nil {
		return nil, err
	}
	if record.Kind == localIssuedSecretCustodyKind {
		return base64.RawStdEncoding.Strict().DecodeString(record.Material)
	}
	return decryptLocalIssuedSecret(workspace, record)
}

// Stage leaves the running material untouched. The active value and the
// encrypted replacement share one atomic owner-signed record.
func (s IssuedSecretSlot) Stage(workspace, issuanceID string, material []byte) error {
	if !s.CanStage() {
		return errors.New("localevidence: cannot stage issued credential")
	}
	return s.stage(workspace, issuanceID, material)
}

// ReplaceRejectedPending is reserved for owner-approved recovery after the
// issuer rejected the pending value. The signed target, ID and ciphertext
// must still be the ones checked by the caller. The active slot is unchanged.
func (s IssuedSecretSlot) ReplaceRejectedPending(workspace, rejectedID, issuanceID string, material []byte) error {
	if !s.Pending() || s.walletBound || rejectedID != s.issuanceID || !validIssuanceID(rejectedID) {
		return errors.New("localevidence: rejected pending issuance does not match")
	}
	return s.stage(workspace, issuanceID, material)
}

func (s IssuedSecretSlot) stage(workspace, issuanceID string, material []byte) error {
	if !validIssuanceID(issuanceID) || len(material) == 0 || len(material) > maxIssuedSecretBytes {
		return errors.New("localevidence: cannot stage issued credential")
	}
	record, err := s.read(workspace)
	if err != nil {
		return err
	}
	// Immich rotates the value of an existing key in place. Its resource ID
	// stays the same, while the replacement bytes must differ.
	if s.issued || s.Pending() {
		current, err := s.ForIssuerReadback(workspace)
		if err != nil {
			return err
		}
		same := bytes.Equal(material, current)
		clear(current)
		if same {
			return errors.New("localevidence: issued credential has not changed")
		}
	}
	ciphertext, err := encryptLocalIssuedSecret(workspace, s.refDigest, material)
	if err != nil {
		return err
	}
	sum := sha256.Sum256(ciphertext)
	record.Pending = &pendingIssuedSecret{Target: s.target, IssuanceID: issuanceID,
		Ciphertext: base64.RawStdEncoding.EncodeToString(ciphertext), Digest: hex.EncodeToString(sum[:])}
	return s.save(workspace, record)
}

func (s IssuedSecretSlot) replacement(workspace string) (localSecretCustody, error) {
	if !s.Pending() {
		return localSecretCustody{}, errors.New("localevidence: no pending issued credential")
	}
	record, err := s.read(workspace)
	if err != nil {
		return localSecretCustody{}, err
	}
	record.Kind = localEncryptedIssuedSecretCustodyKind
	record.Material, record.MaterialDigest = record.Pending.Ciphertext, record.Pending.Digest
	record.ActiveIssuanceID = record.Pending.IssuanceID
	record.Pending = nil
	return record, nil
}

// ForApply is for the named slot of the applying service only. Inspection,
// backup and setup keep using ResolveLocalSecretMaterial.
func (s IssuedSecretSlot) ForApply(workspace, ref, slot string) ([]byte, error) {
	digest, err := localSecretRefDigest(ref)
	if err != nil || s.refDigest != digest || s.target.Slot != slot {
		return nil, errors.New("localevidence: incorrect activation slot")
	}
	record, err := s.replacement(workspace)
	if err != nil {
		return nil, err
	}
	return decryptLocalIssuedSecret(workspace, record)
}

// Activate promotes the exact prepared ciphertext after workload readiness.
func (s IssuedSecretSlot) Activate(workspace string) error {
	record, err := s.replacement(workspace)
	if err != nil {
		return err
	}
	return s.save(workspace, record)
}
