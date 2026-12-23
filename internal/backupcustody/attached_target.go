package backupcustody

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"reflect"
	"time"

	stackcrypto "github.com/kombifyio/stackkits/internal/crypto"
	"github.com/kombifyio/stackkits/internal/hostcustody"
	"github.com/kombifyio/stackkits/internal/localbackuppolicy"
	"github.com/kombifyio/stackkits/internal/localevidence"
)

const (
	attachedTargetName       = "attached-s3-target.json"
	attachedTargetAPIVersion = "stackkit.attached-backup-target/v1"
)

// CopyPolicy says how long copies stay in an attached store and whether photo
// libraries go there. Whoever provides the store sets it; the backup on the
// server's own disk keeps its own policy.
type CopyPolicy struct {
	Retention localbackuppolicy.Retention `json:"retention"`
	Photos    bool                        `json:"photos"`
}

// AttachedS3Target is an off-site store attached to a running server. It is no
// part of the Plan: a missing or failing store never keeps the server from
// being set up, changed or backed up locally. Passphrase is empty when the
// provider does not hold the key; the copy then uses the server's own one.
type AttachedS3Target struct {
	Material              S3TargetMaterial
	Policy                CopyPolicy
	BackupTargetRef       string
	CustodyAttestationRef string
	AttachedAt            time.Time
}

type attachedTargetRecord struct {
	APIVersion            string                                  `json:"apiVersion"`
	SiteRef               string                                  `json:"siteRef"`
	NodeRef               string                                  `json:"nodeRef"`
	BackupTargetRef       string                                  `json:"backupTargetRef"`
	CustodyAttestationRef string                                  `json:"custodyAttestationRef"`
	Policy                CopyPolicy                              `json:"policy"`
	AttachedAt            time.Time                               `json:"attachedAt"`
	Ciphertext            []byte                                  `json:"ciphertext"`
	Signature             localevidence.OwnerPolicyStateSignature `json:"signature"`
}

// AttachS3Target stores the off-site store of this server, or replaces it.
// The caller holds the owner-authorized lifecycle mutation.
func AttachS3Target(workspace string, material S3TargetMaterial, policy CopyPolicy) (AttachedS3Target, error) {
	if err := policy.Retention.Validate(); err != nil {
		return AttachedS3Target{}, err
	}
	site, node, err := attachedTargetServer(workspace)
	if err != nil {
		return AttachedS3Target{}, err
	}
	_, wrapping, err := Establish(workspace)
	if err != nil {
		return AttachedS3Target{}, err
	}
	defer Clear(wrapping)
	checked := material
	if len(checked.Passphrase) == 0 {
		material.Passphrase, checked.Passphrase = nil, wrapping
	}
	checked, err = canonicalS3Material(checked)
	if err != nil {
		return AttachedS3Target{}, err
	}
	targetRef, custodyRef, err := S3TargetReferences(workspace, checked)
	if err != nil {
		return AttachedS3Target{}, err
	}
	material.Endpoint = checked.Endpoint
	attached := AttachedS3Target{Material: material, Policy: policy, BackupTargetRef: targetRef, CustodyAttestationRef: custodyRef,
		AttachedAt: time.Now().UTC().Truncate(time.Second)}
	existing, err := LoadAttachedS3Target(workspace)
	defer Clear(existing.Material.Passphrase)
	create := errors.Is(err, ErrMissing)
	switch {
	case err == nil:
		// A copy the server encrypted with its own key is closed to whoever
		// provides the store. A later delivery must not open the next one.
		if len(existing.Material.Passphrase) == 0 && len(material.Passphrase) != 0 {
			return AttachedS3Target{}, errors.New("backupcustody: this server encrypts its off-site copies with its own key and accepts no key of a provider")
		}
		attached.AttachedAt = existing.AttachedAt
		if reflect.DeepEqual(existing, attached) {
			return attached, nil
		}
	case !create:
		return AttachedS3Target{}, err
	}
	plaintext, err := json.Marshal(material)
	if err != nil {
		return AttachedS3Target{}, errors.New("backupcustody: encode S3 material")
	}
	defer Clear(plaintext)
	ciphertext, err := stackcrypto.EncryptWithPassphrase(plaintext, string(wrapping))
	if err != nil {
		return AttachedS3Target{}, errors.New("backupcustody: encrypt S3 material")
	}
	record := attachedTargetRecord{APIVersion: attachedTargetAPIVersion, SiteRef: site, NodeRef: node,
		BackupTargetRef: targetRef, CustodyAttestationRef: custodyRef, Policy: policy, AttachedAt: attached.AttachedAt, Ciphertext: ciphertext}
	if err := HostStore(workspace).Write(attachedTargetName, &record, &record.Signature, create); err != nil {
		return AttachedS3Target{}, err
	}
	return attached, nil
}

// LoadAttachedS3Target returns the attached store, or ErrMissing. The caller
// clears the passphrase.
func LoadAttachedS3Target(workspace string) (AttachedS3Target, error) {
	var record attachedTargetRecord
	if err := HostStore(workspace).Read(attachedTargetName, 64<<10, &record, &record.Signature); errors.Is(err, hostcustody.ErrMissing) {
		return AttachedS3Target{}, ErrMissing
	} else if err != nil {
		return AttachedS3Target{}, err
	}
	site, node, err := attachedTargetServer(workspace)
	if err != nil {
		return AttachedS3Target{}, err
	}
	if record.APIVersion != attachedTargetAPIVersion || record.SiteRef != site || record.NodeRef != node {
		return AttachedS3Target{}, errors.New("backupcustody: the attached backup target belongs to another server")
	}
	material, err := decryptS3Target(workspace, s3TargetRecord{Ciphertext: record.Ciphertext})
	if err != nil {
		return AttachedS3Target{}, err
	}
	return AttachedS3Target{Material: material, Policy: record.Policy, BackupTargetRef: record.BackupTargetRef,
		CustodyAttestationRef: record.CustodyAttestationRef, AttachedAt: record.AttachedAt}, nil
}

// attachedTargetServer names this server by its own verified custody: a store
// attached to another server is never used here. A Cloud member of a Modern
// Homelab holds no Owner key; its member custody names the server instead.
func attachedTargetServer(workspace string) (site, node string, err error) {
	signer, err := localevidence.LoadLocalSigner(workspace)
	if err != nil {
		return "", "", err
	}
	return signer.Binding.SiteRef, signer.Binding.NodeRef, nil
}

// Digest identifies the store and the way copies are kept in it, so a result
// recorded for another store or policy is never taken for this one.
func (t AttachedS3Target) Digest() string {
	raw, _ := json.Marshal([]any{t.CustodyAttestationRef, t.Policy})
	sum := sha256.Sum256(raw)
	return "sha256:" + hex.EncodeToString(sum[:])
}

// CanonicalS3Target checks the material a reader of a store received and writes
// its endpoint the way Kopia does. An empty passphrase stays empty: the reader
// then finds the key next to the copies, sealed to the owner's recovery key.
func CanonicalS3Target(material S3TargetMaterial) (S3TargetMaterial, error) {
	checked := material
	if len(checked.Passphrase) == 0 {
		checked.Passphrase = []byte("none") // only its form is checked
	}
	checked, err := canonicalS3Material(checked)
	if err != nil {
		return S3TargetMaterial{}, err
	}
	material.Endpoint = checked.Endpoint
	return material, nil
}
