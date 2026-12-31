package localevidence

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/kombifyio/stackkits/contracts/applyevidence"
	"github.com/kombifyio/stackkits/internal/confinedfs"
)

const (
	localSecretCustodyAPIVersion = "stackkit.local-secret-custody/v1"
	localSecretCustodyKind       = "LocalSecretCustody"
	localSecretCustodyDirectory  = ".stackkit/custody/secrets"
)

type localSecretCustody struct {
	APIVersion       string                    `json:"apiVersion"`
	Kind             string                    `json:"kind"`
	OwnerRef         string                    `json:"ownerRef"`
	KeyID            string                    `json:"keyId"`
	RefDigest        string                    `json:"refDigest"`
	Material         string                    `json:"material"`
	MaterialDigest   string                    `json:"materialDigest"`
	Pending          *pendingIssuedSecret      `json:"pending,omitempty"`
	ActiveIssuanceID string                    `json:"activeIssuanceId,omitempty"`
	Signature        OwnerPolicyStateSignature `json:"signature"`
}

// MaterializeLocalSecret creates or reuses one workspace-local, owner-signed,
// owner-only secret. Neither evidence nor diagnostics contain its value or ref.
func MaterializeLocalSecret(workspaceRoot, secretRef string) error {
	refDigest, err := localSecretRefDigest(secretRef)
	if err != nil {
		return err
	}
	if _, err := loadLocalSecretCustody(workspaceRoot, refDigest); err == nil {
		return nil
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	owner, err := LoadOwnerCustody(workspaceRoot)
	if err != nil {
		return fmt.Errorf("localevidence: load owner for local secret custody: %w", err)
	}
	material := make([]byte, 32)
	if _, err := rand.Read(material); err != nil {
		return fmt.Errorf("localevidence: generate local secret material: %w", err)
	}
	materialDigest := sha256.Sum256(material)
	record := localSecretCustody{
		APIVersion: localSecretCustodyAPIVersion, Kind: localSecretCustodyKind,
		OwnerRef: owner.OwnerRef, KeyID: owner.KeyID, RefDigest: refDigest,
		Material:       base64.RawStdEncoding.EncodeToString(material),
		MaterialDigest: hex.EncodeToString(materialDigest[:]),
	}
	record.Signature, err = SignOwnerPolicyState(workspaceRoot, localSecretSigningBytes(record))
	if err != nil {
		return fmt.Errorf("localevidence: sign local secret custody: %w", err)
	}
	if err := writeLocalSecretCustody(workspaceRoot, refDigest, record); err != nil {
		return fmt.Errorf("localevidence: persist local secret custody: %w", err)
	}
	return nil
}

// ResolveLocalSecretMaterial returns a defensive copy of the text-safe secret
// material after verifying the exact owner-signed local custody record. It is
// intended only for construction-owned local runtime adapters; callers must
// not persist it outside an owner-only runtime file or include it in evidence.
func ResolveLocalSecretMaterial(workspaceRoot, secretRef string) ([]byte, error) {
	refDigest, err := localSecretRefDigest(secretRef)
	if err != nil {
		return nil, err
	}
	record, err := loadLocalSecretCustody(workspaceRoot, refDigest)
	if err != nil {
		return nil, err
	}
	if record.Kind == localIssuedSecretCustodyKind {
		// Issued secrets are handed to the application exactly as issued.
		return base64.RawStdEncoding.Strict().DecodeString(record.Material)
	}
	if record.Kind == localEncryptedIssuedSecretCustodyKind {
		return decryptLocalIssuedSecret(workspaceRoot, record)
	}
	if record.Kind == localWalletBoundSecretCustodyKind {
		binding, err := decodeWalletBindingMaterial(record)
		if err != nil {
			return nil, err
		}
		return resolveWalletBinding(workspaceRoot, binding)
	}
	return append([]byte(nil), record.Material...), nil
}

// Issued secrets are credentials an application or identity provider issues
// (an API key, an OIDC client secret). They are custodied like generated
// secrets, owner-signed and owner-only, but keep their exact issued bytes.
const (
	localIssuedSecretCustodyKind = "LocalIssuedSecretCustody"
	maxIssuedSecretBytes         = 8192
)

// StoreLocalIssuedSecret custodies an issued credential under secretRef,
// replacing a previous one so that a rotation takes effect on the next apply.
// Neither evidence nor diagnostics contain its value or ref.
func StoreLocalIssuedSecret(workspaceRoot, secretRef string, material []byte) error {
	return storeLocalIssuedSecret(workspaceRoot, secretRef, material, localIssuedSecretCustodyKind)
}

// EnsureLocalIssuedSecret custodies defaultMaterial under secretRef only when
// no local custody record exists yet, preserving any existing secret untouched.
// Creation uses atomic no-replace installation so a concurrent writer is never
// overwritten.
func EnsureLocalIssuedSecret(workspaceRoot, secretRef string, defaultMaterial []byte) error {
	refDigest, err := localSecretRefDigest(secretRef)
	if err != nil {
		return err
	}
	if _, err := loadLocalSecretCustody(workspaceRoot, refDigest); err == nil {
		return nil
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if len(defaultMaterial) == 0 || len(defaultMaterial) > maxIssuedSecretBytes {
		return errors.New("localevidence: issued secret must be 1 to 8192 bytes")
	}
	owner, err := LoadOwnerCustody(workspaceRoot)
	if err != nil {
		return fmt.Errorf("localevidence: load owner for issued secret custody: %w", err)
	}
	materialDigest := sha256.Sum256(defaultMaterial)
	record := localSecretCustody{
		APIVersion: localSecretCustodyAPIVersion, Kind: localIssuedSecretCustodyKind,
		OwnerRef: owner.OwnerRef, KeyID: owner.KeyID, RefDigest: refDigest,
		Material:       base64.RawStdEncoding.EncodeToString(defaultMaterial),
		MaterialDigest: hex.EncodeToString(materialDigest[:]),
	}
	record.Signature, err = SignOwnerPolicyState(workspaceRoot, localSecretSigningBytes(record))
	if err != nil {
		return fmt.Errorf("localevidence: sign issued secret custody: %w", err)
	}
	if err := writeLocalSecretCustodyMode(workspaceRoot, refDigest, record, false); err != nil {
		if errors.Is(err, os.ErrExist) {
			// A concurrent custody writer installed this slot first; verify it is readable and keep it.
			_, loadErr := loadLocalSecretCustody(workspaceRoot, refDigest)
			return loadErr
		}
		return fmt.Errorf("localevidence: persist issued secret custody: %w", err)
	}
	return nil
}

func storeLocalIssuedSecret(workspaceRoot, secretRef string, material []byte, kind string) error {
	refDigest, err := localSecretRefDigest(secretRef)
	if err != nil {
		return err
	}
	if len(material) == 0 || len(material) > maxIssuedSecretBytes {
		return errors.New("localevidence: issued secret must be 1 to 8192 bytes")
	}
	owner, err := LoadOwnerCustody(workspaceRoot)
	if err != nil {
		return fmt.Errorf("localevidence: load owner for issued secret custody: %w", err)
	}
	if kind == localEncryptedIssuedSecretCustodyKind {
		material, err = encryptLocalIssuedSecret(workspaceRoot, refDigest, material)
		if err != nil {
			return err
		}
	}
	materialDigest := sha256.Sum256(material)
	record := localSecretCustody{
		APIVersion: localSecretCustodyAPIVersion, Kind: kind,
		OwnerRef: owner.OwnerRef, KeyID: owner.KeyID, RefDigest: refDigest,
		Material:       base64.RawStdEncoding.EncodeToString(material),
		MaterialDigest: hex.EncodeToString(materialDigest[:]),
	}
	record.Signature, err = SignOwnerPolicyState(workspaceRoot, localSecretSigningBytes(record))
	if err != nil {
		return fmt.Errorf("localevidence: sign issued secret custody: %w", err)
	}
	if err := writeLocalSecretCustody(workspaceRoot, refDigest, record); err != nil {
		return fmt.Errorf("localevidence: persist issued secret custody: %w", err)
	}
	return nil
}

// RemoveLocalIssuedSecret deletes the issued credential custodied under
// secretRef so that no later apply can hand it to an application. It never
// removes a generated secret and succeeds when nothing is custodied.
func RemoveLocalIssuedSecret(workspaceRoot, secretRef string) (returnErr error) {
	refDigest, err := localSecretRefDigest(secretRef)
	if err != nil {
		return err
	}
	record, err := loadLocalSecretCustody(workspaceRoot, refDigest)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if record.Kind != localIssuedSecretCustodyKind && record.Kind != localEncryptedIssuedSecretCustodyKind && record.Kind != localWalletBoundSecretCustodyKind {
		return errors.New("localevidence: only an issued or Wallet-bound secret can be removed from custody")
	}
	root, err := confinedfs.Open(workspaceRoot)
	if err != nil {
		return err
	}
	defer func() { returnErr = errors.Join(returnErr, root.Close()) }()
	transaction, err := root.BeginTransaction()
	if err != nil {
		return err
	}
	defer func() { returnErr = errors.Join(returnErr, transaction.Close()) }()
	relative := filepath.ToSlash(filepath.Join(localSecretCustodyDirectory, refDigest+".json"))
	_, info, err := transaction.ReadStable(relative)
	if err != nil {
		return fmt.Errorf("localevidence: read issued secret custody before removal: %w", err)
	}
	return transaction.RemoveRegularFile(relative, info)
}

// SecretObserver proves that the exact opaque secret locator in an Apply
// expectation resolves to valid owner-only local custody.
type SecretObserver struct{ workspaceRoot string }

func NewSecretObserver(workspaceRoot string) (*SecretObserver, error) {
	if strings.TrimSpace(workspaceRoot) == "" {
		return nil, errors.New("localevidence: secret observer requires a workspace root")
	}
	return &SecretObserver{workspaceRoot: workspaceRoot}, nil
}

func (o *SecretObserver) Observe(_ context.Context, expectation applyevidence.Expectation) (map[string]string, error) {
	if o == nil || strings.TrimSpace(o.workspaceRoot) == "" {
		return nil, errors.New("localevidence: secret observer is not configured")
	}
	refDigest := strings.TrimSpace(expectation.Subject.ContractHash)
	if len(refDigest) != sha256.Size*2 {
		return nil, errors.New("secret expectation has no valid opaque custody locator")
	}
	if _, err := hex.DecodeString(refDigest); err != nil || strings.ToLower(refDigest) != refDigest {
		return nil, errors.New("secret expectation has no valid opaque custody locator")
	}
	record, err := loadLocalSecretCustody(o.workspaceRoot, refDigest)
	if err != nil {
		return nil, err
	}
	// Apply evidence covers the value the next authorized deployment will
	// consume. Runtime inspection still resolves the last activated value.
	materialDigest := record.MaterialDigest
	if record.Pending != nil {
		materialDigest = record.Pending.Digest
	}
	return map[string]string{
		"custody.refDigest": record.RefDigest, "custody.materialDigest": materialDigest,
		"custody.ownerRef": record.OwnerRef, "custody.keyId": record.KeyID, "custody.ownerOnly": "true",
	}, nil
}

func localSecretRefDigest(secretRef string) (string, error) {
	secretRef = strings.TrimSpace(secretRef)
	if !strings.HasPrefix(secretRef, "secret://") || len(secretRef) <= len("secret://") {
		return "", errors.New("localevidence: local secret reference must use secret://")
	}
	digest := sha256.Sum256([]byte(secretRef))
	return hex.EncodeToString(digest[:]), nil
}

func localSecretCustodyPath(workspaceRoot, refDigest string) (string, error) {
	return confinedCustodyPath(workspaceRoot, filepath.ToSlash(filepath.Join(localSecretCustodyDirectory, refDigest+".json")))
}

func writeLocalSecretCustody(workspaceRoot, refDigest string, record localSecretCustody) error {
	return writeLocalSecretCustodyMode(workspaceRoot, refDigest, record, true)
}

func writeLocalSecretCustodyMode(workspaceRoot, refDigest string, record localSecretCustody, replace bool) error {
	raw, err := json.MarshalIndent(record, "", "  ")
	if err != nil {
		return err
	}
	root, err := confinedfs.Open(workspaceRoot)
	if err != nil {
		return err
	}
	defer func() { _ = root.Close() }()
	transaction, err := root.BeginTransaction()
	if err != nil {
		return err
	}
	if err := transaction.MkdirAll(localSecretCustodyDirectory, 0o700); err != nil {
		_ = transaction.Close()
		return err
	}
	if err := transaction.Close(); err != nil {
		return err
	}
	view, err := root.View(localSecretCustodyDirectory)
	if err != nil {
		return err
	}
	var result confinedfs.AtomicWriteResult
	if replace {
		result, err = view.WriteAtomic0600(refDigest+".json", raw)
	} else {
		result, err = view.WriteAtomic0600NoReplace(refDigest+".json", raw)
	}
	if err != nil || !result.Installed || !result.FileSynced || ((record.Kind == localEncryptedIssuedSecretCustodyKind || record.Pending != nil) && !result.DirectorySynced) {
		if err == nil {
			err = errors.New("atomic write did not install and sync local secret custody")
		}
		return err
	}
	path, err := localSecretCustodyPath(workspaceRoot, refDigest)
	if err != nil {
		return err
	}
	return restrictFileToCurrentUser(path)
}

func loadLocalSecretCustody(workspaceRoot, refDigest string) (localSecretCustody, error) {
	root, err := confinedfs.Open(workspaceRoot)
	if err != nil {
		return localSecretCustody{}, err
	}
	defer func() { _ = root.Close() }()
	transaction, err := root.BeginTransaction()
	if err != nil {
		return localSecretCustody{}, err
	}
	defer func() { _ = transaction.Close() }()
	relative := filepath.ToSlash(filepath.Join(localSecretCustodyDirectory, refDigest+".json"))
	raw, info, err := transaction.ReadStable(relative)
	if err != nil {
		return localSecretCustody{}, fmt.Errorf("localevidence: read local secret custody: %w", err)
	}
	if info == nil || info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular() {
		return localSecretCustody{}, errors.New("localevidence: local secret custody is not a regular file")
	}
	path, err := localSecretCustodyPath(workspaceRoot, refDigest)
	if err != nil {
		return localSecretCustody{}, err
	}
	if err := requireFilePrivateToCurrentUser(path); err != nil {
		return localSecretCustody{}, err
	}
	return decodeLocalSecretCustody(workspaceRoot, refDigest, raw)
}

// decodeLocalSecretCustody returns the record in raw only if it is whole,
// belongs to refDigest and carries the current owner's signature.
func decodeLocalSecretCustody(workspaceRoot, refDigest string, raw []byte) (localSecretCustody, error) {
	var record localSecretCustody
	decoder := json.NewDecoder(strings.NewReader(string(raw)))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&record); err != nil {
		return localSecretCustody{}, errors.New("localevidence: local secret custody is malformed")
	}
	material, err := base64.RawStdEncoding.Strict().DecodeString(record.Material)
	validLength := len(material) == 32
	if record.Kind == localIssuedSecretCustodyKind {
		validLength = len(material) > 0 && len(material) <= maxIssuedSecretBytes
	}
	if record.Kind == localEncryptedIssuedSecretCustodyKind {
		validLength = len(material) > 0 && len(material) <= maxIssuedSecretBytes+1024
	}
	if record.Kind == localWalletBoundSecretCustodyKind {
		validLength = len(material) > 0 && len(material) <= maxWalletBindingBytes
	}
	if err != nil || !validLength {
		return localSecretCustody{}, errors.New("localevidence: local secret custody material is malformed")
	}
	digest := sha256.Sum256(material)
	if record.APIVersion != localSecretCustodyAPIVersion || (record.Kind != localSecretCustodyKind && record.Kind != localIssuedSecretCustodyKind && record.Kind != localEncryptedIssuedSecretCustodyKind && record.Kind != localWalletBoundSecretCustodyKind) ||
		record.RefDigest != refDigest || record.MaterialDigest != hex.EncodeToString(digest[:]) {
		return localSecretCustody{}, errors.New("localevidence: local secret custody integrity check failed")
	}
	owner, err := LoadOwnerCustody(workspaceRoot)
	if err != nil {
		return localSecretCustody{}, err
	}
	if record.OwnerRef != owner.OwnerRef || record.KeyID != owner.KeyID ||
		record.Signature.OwnerRef != owner.OwnerRef || record.Signature.KeyID != owner.KeyID {
		return localSecretCustody{}, errors.New("localevidence: local secret custody is not bound to the current owner")
	}
	if err := VerifyOwnerPolicyState(workspaceRoot, localSecretSigningBytes(record), record.Signature); err != nil {
		return localSecretCustody{}, errors.New("localevidence: local secret custody owner signature does not verify")
	}
	if err := record.validateIssuance(); err != nil {
		return localSecretCustody{}, err
	}
	return record, nil
}

func localSecretSigningBytes(record localSecretCustody) []byte {
	value := struct {
		APIVersion, Kind, OwnerRef, KeyID, RefDigest, MaterialDigest string
		Pending                                                      *pendingIssuedSecret `json:"pending,omitempty"`
		ActiveIssuanceID                                             string               `json:"activeIssuanceId,omitempty"`
	}{
		record.APIVersion, record.Kind, record.OwnerRef, record.KeyID, record.RefDigest, record.MaterialDigest, record.Pending, record.ActiveIssuanceID,
	}
	raw, _ := json.Marshal(value)
	return raw
}

var _ Observer = (*SecretObserver)(nil)
