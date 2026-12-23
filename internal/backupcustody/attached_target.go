package backupcustody

import (
	"bytes"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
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
	ownerStoreSeedName       = "owner-store-seed.json"
	ownerStoreSeedAPIVersion = "stackkit.owner-store-seed/v1"
)

// ErrStoreUnderOtherKey refuses the owner's key for a store that holds, or may
// hold, copies under another key. Nothing in it is changed: whoever has the other
// key still opens them. The owner's copies need a new, empty store.
var ErrStoreUnderOtherKey = errors.New("this store holds copies under another key; the owner's key needs a new, empty store")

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
// OwnerKey says that this server made the key in Passphrase for this one store
// and that nobody but the owner, with the recovery key, gets it.
type AttachedS3Target struct {
	Material              S3TargetMaterial
	OwnerKey              bool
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
	OwnerKey              bool                                    `json:"ownerKey,omitempty"`
	AttachedAt            time.Time                               `json:"attachedAt"`
	Ciphertext            []byte                                  `json:"ciphertext"`
	Signature             localevidence.OwnerPolicyStateSignature `json:"signature"`
}

// ownerStoreSeed is the origin of every key this server makes for a store the
// owner alone may open. It never leaves this server: the home record leaves it
// out, because an earlier copy may be open to the provider of its store.
type ownerStoreSeed struct {
	APIVersion string                                  `json:"apiVersion"`
	Ciphertext []byte                                  `json:"ciphertext"`
	Signature  localevidence.OwnerPolicyStateSignature `json:"signature"`
}

// ownerStoreKey returns the key of one store under the owner's key. Every store
// has a key of its own, and a store attached again gets the same one.
func ownerStoreKey(workspace string, wrapping []byte, store S3TargetMaterial) ([]byte, error) {
	var record ownerStoreSeed
	var seed []byte
	switch err := HostStore(workspace).Read(ownerStoreSeedName, 16<<10, &record, &record.Signature); {
	case errors.Is(err, hostcustody.ErrMissing):
		seed = make([]byte, 32)
		defer Clear(seed)
		if _, err := rand.Read(seed); err != nil {
			return nil, errors.New("backupcustody: generate the owner's store key")
		}
		ciphertext, err := stackcrypto.EncryptWithPassphrase(seed, string(wrapping))
		if err != nil {
			return nil, errors.New("backupcustody: encrypt the owner's store key")
		}
		record = ownerStoreSeed{APIVersion: ownerStoreSeedAPIVersion, Ciphertext: ciphertext}
		if err := HostStore(workspace).Write(ownerStoreSeedName, &record, &record.Signature, true); err != nil {
			return nil, err
		}
	case err != nil:
		return nil, err
	default:
		if record.APIVersion != ownerStoreSeedAPIVersion {
			return nil, errors.New("backupcustody: the owner's store key is not a recognised record")
		}
		if seed, err = stackcrypto.DecryptWithPassphrase(record.Ciphertext, string(wrapping)); err != nil || len(seed) != 32 {
			return nil, errors.New("backupcustody: cannot decrypt the owner's store key")
		}
		defer Clear(seed)
	}
	raw, _ := json.Marshal([]string{store.Endpoint, store.Bucket, store.Prefix})
	mac := hmac.New(sha256.New, seed)
	_, _ = mac.Write([]byte("stackkit.owner-store-key/v1\x00"))
	_, _ = mac.Write(raw)
	return []byte(base64.RawURLEncoding.EncodeToString(mac.Sum(nil))), nil
}

// AttachS3Target stores the off-site store of this server, or replaces it. With
// ownerKey the server makes the key of the copies itself, which needs a store
// without copies under another key. The caller holds the owner-authorized
// lifecycle mutation.
func AttachS3Target(workspace string, material S3TargetMaterial, policy CopyPolicy, ownerKey bool) (AttachedS3Target, error) {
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
	existing, existingErr := LoadAttachedS3Target(workspace)
	defer Clear(existing.Material.Passphrase)
	if ownerKey {
		if len(material.Passphrase) != 0 {
			return AttachedS3Target{}, errors.New("backupcustody: a store under the owner's key takes no passphrase")
		}
		if material.Passphrase, err = ownerStoreKey(workspace, wrapping, checked); err != nil {
			return AttachedS3Target{}, err
		}
		// The copies in the attached store are written with the key it was
		// attached with. A lost seed was just made anew for the stores to come
		// and yields another key for this one.
		if existingErr == nil && existing.OwnerKey && sameStore(existing.Material, checked) {
			material.Passphrase = bytes.Clone(existing.Material.Passphrase)
		}
		checked.Passphrase = material.Passphrase
	}
	targetRef, custodyRef, err := S3TargetReferences(workspace, checked)
	if err != nil {
		return AttachedS3Target{}, err
	}
	material.Endpoint = checked.Endpoint
	attached := AttachedS3Target{Material: material, OwnerKey: ownerKey, Policy: policy, BackupTargetRef: targetRef, CustodyAttestationRef: custodyRef,
		AttachedAt: time.Now().UTC().Truncate(time.Second)}
	create := errors.Is(existingErr, ErrMissing)
	switch {
	case existingErr == nil:
		if err := acceptKeyChange(existing, attached); err != nil {
			return AttachedS3Target{}, err
		}
		attached.AttachedAt = existing.AttachedAt
		if reflect.DeepEqual(existing, attached) {
			return attached, nil
		}
	case !create:
		return AttachedS3Target{}, existingErr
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
		BackupTargetRef: targetRef, CustodyAttestationRef: custodyRef, Policy: policy, OwnerKey: ownerKey, AttachedAt: attached.AttachedAt, Ciphertext: ciphertext}
	if err := HostStore(workspace).Write(attachedTargetName, &record, &record.Signature, create); err != nil {
		return AttachedS3Target{}, err
	}
	return attached, nil
}

func sameStore(a, b S3TargetMaterial) bool {
	return a.Endpoint == b.Endpoint && a.Bucket == b.Bucket && a.Prefix == b.Prefix
}

// acceptKeyChange keeps a store to the one key its copies are written with.
func acceptKeyChange(existing, next AttachedS3Target) error {
	// A copy the server encrypted with its own key is closed to whoever
	// provides the store. A later delivery must not open the next one.
	if serversKey := len(existing.Material.Passphrase) == 0; serversKey && len(next.Material.Passphrase) != 0 {
		return errors.New("backupcustody: this server encrypts its off-site copies with its own key and accepts no key of a provider")
	}
	if existing.OwnerKey && len(next.Material.Passphrase) == 0 {
		return errors.New("backupcustody: the owner alone holds the key of these copies; attach the store with ownerKey")
	}
	// Between the owner's key and a provider's lies a new store: neither key
	// opens the copies of the other.
	same := sameStore(existing.Material, next.Material)
	if same && next.OwnerKey && !existing.OwnerKey {
		return ErrStoreUnderOtherKey
	}
	if same && existing.OwnerKey != next.OwnerKey {
		return errors.New("backupcustody: this store holds copies under another key; the change needs a store of its own")
	}
	return nil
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
	return AttachedS3Target{Material: material, OwnerKey: record.OwnerKey, Policy: record.Policy, BackupTargetRef: record.BackupTargetRef,
		CustodyAttestationRef: record.CustodyAttestationRef, AttachedAt: record.AttachedAt}, nil
}

// SealedStoreKeyPath is where a server notes which recovery key opens the copies
// in the attached store. The note holds no secret.
const SealedStoreKeyPath = ".stackkit/runtime/offsite-key.json"

// SealedStoreKey is that note. Former is the note of the store before this one,
// while this one holds no complete copy: the home still comes back from that one.
type SealedStoreKey struct {
	BackupTargetRef string          `json:"backupTargetRef"`
	RecoverySetupID string          `json:"recoverySetupId"`
	Former          *SealedStoreKey `json:"former,omitempty"`
}

// ReadSealedStoreKey returns the note, or nil.
func ReadSealedStoreKey(workspace string) *SealedStoreKey {
	raw, err := os.ReadFile(filepath.Join(workspace, filepath.FromSlash(SealedStoreKeyPath))) // #nosec G304 -- fixed name in the workspace.
	var note SealedStoreKey
	if err != nil || json.Unmarshal(raw, &note) != nil {
		return nil
	}
	return &note
}

// NeedsFormerRecoveryKey reports that copies the home can only come back from
// open with an earlier recovery key and not with the one named here. While a new
// store holds no complete copy, that is true of the store before it as well.
func NeedsFormerRecoveryKey(workspace, recoverySetupID string) bool {
	for store := ReadSealedStoreKey(workspace); store != nil; store = store.Former {
		if store.RecoverySetupID != "" && store.RecoverySetupID != recoverySetupID {
			return true
		}
	}
	return false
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
