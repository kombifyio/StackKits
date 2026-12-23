package localevidence

import (
	"bytes"
	"crypto/ed25519"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"time"

	"github.com/kombifyio/stackkits/contracts/applyevidence"
)

const (
	// HomeRecoveryRecipientRelPath is the public half of the Owner's recovery
	// key, signed by the Owner. Joined servers read it with the verification
	// state and seal their backup copies to it. Only the host writes it.
	HomeRecoveryRecipientRelPath = HomeAuthorityCustodyRelDir + "/recovery-recipient.json"

	homeRecoveryRecipientAPIVersion = "stackkit.home-recovery-recipient/v1"
	homeRecoveryRecipientDomain     = "stackkit.home-recovery-recipient/v1\x00"
	homeRecoveryRecipientMaxBytes   = 16 << 10
)

// ErrHomeRecoveryRecipientRefused is the one answer to a statement that is not
// from the Owner of the homelab this server joined.
var ErrHomeRecoveryRecipientRefused = errors.New("localevidence: the homelab's recovery key is not signed by its Owner")

// HomeRecoveryRecipient states which recovery key the Owner of a homelab
// holds. An empty Recipient states that there is none, for example while a new
// key waits for the Owner's confirmation. It is public and signs nothing.
type HomeRecoveryRecipient struct {
	APIVersion          string                    `json:"apiVersion"`
	SiteRef             string                    `json:"siteRef"`
	OwnerRef            string                    `json:"ownerRef"`
	OwnerCertificatePEM string                    `json:"ownerCertificatePem"`
	Recipient           string                    `json:"recipient"`
	IssuedAt            time.Time                 `json:"issuedAt"`
	Signature           OwnerPolicyStateSignature `json:"signature"`
}

func (r HomeRecoveryRecipient) signingBytes() ([]byte, error) {
	r.Signature = OwnerPolicyStateSignature{}
	return json.Marshal(r)
}

// ParseHomeRecoveryRecipient reads a statement without trusting it.
func ParseHomeRecoveryRecipient(raw []byte) (HomeRecoveryRecipient, error) {
	var record HomeRecoveryRecipient
	if len(raw) == 0 || len(raw) > homeRecoveryRecipientMaxBytes {
		return record, ErrHomeRecoveryRecipientRefused
	}
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	if decoder.Decode(&record) != nil || decoder.Decode(new(any)) != io.EOF ||
		record.APIVersion != homeRecoveryRecipientAPIVersion || record.IssuedAt.IsZero() {
		return HomeRecoveryRecipient{}, ErrHomeRecoveryRecipientRefused
	}
	return record, nil
}

// VerifyUnderRoot checks a statement on a server whose core joined the homelab
// at siteRef: the Owner certificate comes from the root this server is anchored
// to and made the signature. The certificate has to be valid when it signed, so
// a copy does not lose its key because a certificate ended.
func (r HomeRecoveryRecipient) VerifyUnderRoot(rootPEM, siteRef string) error {
	root, err := ParseHomeJoinRoot(rootPEM)
	if err != nil {
		return ErrHomeRecoveryRecipientRefused
	}
	owner, err := parseCertificatePEM(r.OwnerCertificatePEM, "owner")
	if err != nil || owner.CheckSignatureFrom(root) != nil || owner.IsCA || owner.Subject.CommonName != r.OwnerRef ||
		r.IssuedAt.Before(owner.NotBefore) || !r.IssuedAt.Before(owner.NotAfter) {
		return ErrHomeRecoveryRecipientRefused
	}
	public, ok := owner.PublicKey.(ed25519.PublicKey)
	if !ok || len(public) != ed25519.PublicKeySize {
		return ErrHomeRecoveryRecipientRefused
	}
	return r.VerifyByPinnedOwner(r.OwnerRef, applyevidence.ProducerKeyID(public), public, siteRef)
}

// VerifyByPinnedOwner checks a statement against the Owner key this server
// pinned when it joined.
func (r HomeRecoveryRecipient) VerifyByPinnedOwner(ownerRef, keyID string, public ed25519.PublicKey, siteRef string) error {
	canonical, err := r.signingBytes()
	if err != nil || siteRef == "" || r.SiteRef != siteRef || r.OwnerRef != ownerRef ||
		!verifyPinnedOwnerSignature(homeRecoveryRecipientDomain, canonical, r.Signature, ownerRef, keyID, public) {
		return ErrHomeRecoveryRecipientRefused
	}
	return nil
}

// WriteHomeRecoveryRecipient signs which recovery key the Owner holds and
// writes it for the core (host only). An unchanged statement stays as it is.
func WriteHomeRecoveryRecipient(workspaceRoot, recipient string, now time.Time) error {
	owner, err := LoadHomeJoinIssuerMaterial(workspaceRoot)
	if err != nil {
		return err
	}
	path, err := confinedCustodyPath(workspaceRoot, HomeRecoveryRecipientRelPath)
	if err != nil {
		return err
	}
	// The core reads it as the custody owner, like the public Authority record.
	own := func(file string) error { return chownToCustodyOwner(filepath.Dir(path), file) }
	record := HomeRecoveryRecipient{
		APIVersion: homeRecoveryRecipientAPIVersion, SiteRef: owner.SiteRef, OwnerRef: owner.OwnerRef,
		OwnerCertificatePEM: owner.OwnerCertificatePEM, Recipient: recipient, IssuedAt: now.UTC().Truncate(time.Second),
	}
	if raw, readErr := ReadHomeRecoveryRecipient(workspaceRoot); readErr == nil {
		if prior, parseErr := ParseHomeRecoveryRecipient(raw); parseErr == nil && prior.VerifyUnderRoot(owner.RootCertificatePEM, owner.SiteRef) == nil {
			if prior.Recipient == recipient && prior.OwnerRef == record.OwnerRef && prior.OwnerCertificatePEM == record.OwnerCertificatePEM {
				return own(path)
			}
			// Joined servers take only a newer statement, also after this
			// server's clock was set back.
			if !record.IssuedAt.After(prior.IssuedAt) {
				record.IssuedAt = prior.IssuedAt.Add(time.Second)
			}
		}
	}
	canonical, err := record.signingBytes()
	if err != nil {
		return err
	}
	value, ownerRef, keyID, err := signOwnerRestore(workspaceRoot, canonical, homeRecoveryRecipientDomain, "homelab recovery key")
	if err != nil {
		return err
	}
	record.Signature = OwnerPolicyStateSignature{OwnerRef: ownerRef, KeyID: keyID, Value: value}
	// A clock outside the life of the Owner certificate signs nothing a joined
	// server could keep.
	if err := record.VerifyUnderRoot(owner.RootCertificatePEM, owner.SiteRef); err != nil {
		return fmt.Errorf("%w: check the clock of this server", err)
	}
	if err := writePrivateJSONOwned(path, record, own); err != nil {
		return fmt.Errorf("localevidence: persist the homelab's public recovery key: %w", err)
	}
	return nil
}

// ReadHomeRecoveryRecipient returns the statement the host wrote, as it is.
func ReadHomeRecoveryRecipient(workspaceRoot string) ([]byte, error) {
	path, err := confinedCustodyPath(workspaceRoot, HomeRecoveryRecipientRelPath)
	if err != nil {
		return nil, err
	}
	file, err := os.Open(path) //nolint:gosec // fixed path below the explicit workspace
	if err != nil {
		return nil, err
	}
	defer func() { _ = file.Close() }()
	raw, err := io.ReadAll(io.LimitReader(file, homeRecoveryRecipientMaxBytes+1))
	if err == nil && len(raw) > homeRecoveryRecipientMaxBytes {
		err = ErrHomeRecoveryRecipientRefused
	}
	return raw, err
}
