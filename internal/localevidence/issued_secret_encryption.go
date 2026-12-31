package localevidence

import (
	"bytes"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"runtime"
	"strings"

	"github.com/kombifyio/stackkits/internal/confinedfs"
	stackcrypto "github.com/kombifyio/stackkits/internal/crypto"
)

const localEncryptedIssuedSecretCustodyKind = "LocalEncryptedIssuedSecretCustody"

// StoreEncryptedLocalIssuedSecret retains the existing owner-bound secret://
// custody and resolver, with encrypted material. It creates no owner/root key.
// A lifecycle caller must serialize updates and retain its own durable intent.
func StoreEncryptedLocalIssuedSecret(workspace, ref string, material []byte) error {
	return storeLocalIssuedSecret(workspace, ref, material, localEncryptedIssuedSecretCustodyKind)
}

// ResolveEncryptedLocalIssuedSecret refuses a legacy plaintext record rather
// than silently downgrading a consumer that requires encryption at rest.
func ResolveEncryptedLocalIssuedSecret(workspace, ref string) ([]byte, error) {
	digest, err := localSecretRefDigest(ref)
	if err != nil {
		return nil, err
	}
	record, err := loadLocalSecretCustody(workspace, digest)
	if err != nil {
		return nil, err
	}
	if record.Kind != localEncryptedIssuedSecretCustodyKind {
		return nil, errors.New("localevidence: encrypted issued custody required")
	}
	return decryptLocalIssuedSecret(workspace, record)
}

// This follows the established owner-derived OpenTofu wrapping-key pattern,
// with a separate domain and the full current node binding plus opaque ref.
func withIssuedSecretKey(workspace, refDigest string, use func([]byte) ([]byte, error)) ([]byte, error) {
	owner, err := LoadOwnerCustody(workspace)
	if err != nil {
		return nil, err
	}
	key, err := LoadOwnerKey(workspace)
	if err != nil {
		return nil, err
	}
	if key.OwnerRef != owner.OwnerRef || key.KeyID != owner.KeyID {
		return nil, errors.New("localevidence: issued secret owner mismatch")
	}
	seed := key.private.Seed()
	defer clear(seed)
	mac := hmac.New(sha256.New, seed)
	_, _ = mac.Write([]byte("stackkit.owner-encrypted-issued-secret/v1\x00"))
	identity, _ := json.Marshal(struct {
		Owner, Key, Ref string
		Binding         LocalBinding
	}{owner.OwnerRef, owner.KeyID, refDigest, owner.Binding})
	_, _ = mac.Write(identity)
	wrapping := mac.Sum(nil)
	defer clear(wrapping)
	return use(wrapping)
}

// The wrapping key is an HMAC under the owner's random Ed25519 seed, so the
// record needs no slow derivation. Records written before this keep their high
// work factor, and open as before, until RewriteSlowIssuedSecrets.
func encryptLocalIssuedSecret(workspace, ref string, plaintext []byte) ([]byte, error) {
	return withIssuedSecretKey(workspace, ref, func(key []byte) ([]byte, error) {
		return stackcrypto.EncryptWithDerivedKey(plaintext, key)
	})
}

func decryptLocalIssuedSecret(workspace string, record localSecretCustody) ([]byte, error) {
	ciphertext, err := base64.RawStdEncoding.Strict().DecodeString(record.Material)
	if err != nil {
		return nil, errors.New("localevidence: malformed encrypted issued secret")
	}
	plaintext, err := withIssuedSecretKey(workspace, record.RefDigest, func(key []byte) ([]byte, error) {
		return stackcrypto.DecryptWithPassphrase(ciphertext, base64.RawStdEncoding.EncodeToString(key))
	})
	if err != nil || len(plaintext) == 0 || len(plaintext) > maxIssuedSecretBytes {
		clear(plaintext)
		return nil, errors.New("localevidence: encrypted issued secret cannot be opened")
	}
	return plaintext, nil
}

// issuedSecretRewriteSuffix names the new record beside the one it replaces.
// Nothing else reads that name.
const issuedSecretRewriteSuffix = ".rewrite"

// RewriteSlowIssuedSecrets writes every encrypted issued secret that still has
// the slow derivation once more without it. The caller holds the lifecycle lock,
// under which every other writer of these records runs. The error of one record
// leaves that record as it was and does not keep the others. On Windows nothing
// is rewritten: who may read the file could not be carried over there.
func RewriteSlowIssuedSecrets(workspace string) error {
	if runtime.GOOS == "windows" {
		return nil
	}
	directory, err := confinedCustodyPath(workspace, localSecretCustodyDirectory)
	if err != nil {
		return err
	}
	entries, err := os.ReadDir(directory)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return errors.New("localevidence: list issued secrets")
	}
	var failed error
	for _, entry := range entries {
		refDigest, found := strings.CutSuffix(entry.Name(), ".json")
		if !found || len(refDigest) != sha256.Size*2 || !entry.Type().IsRegular() {
			continue
		}
		if err := rewriteSlowIssuedSecret(workspace, refDigest); err != nil {
			failed = errors.Join(failed, err)
		}
	}
	return failed
}

func rewriteSlowIssuedSecret(workspace, refDigest string) (returnErr error) {
	record, err := loadLocalSecretCustody(workspace, refDigest)
	if err != nil {
		return err
	}
	// A credential that waits for its activation is replaced by that anyway.
	if record.Kind != localEncryptedIssuedSecretCustodyKind || record.Pending != nil {
		return nil
	}
	ciphertext, err := base64.RawStdEncoding.Strict().DecodeString(record.Material)
	if err != nil {
		return errors.New("localevidence: malformed encrypted issued secret")
	}
	if stackcrypto.DerivedKeyWork(ciphertext) {
		return nil
	}
	root, err := confinedfs.Open(workspace)
	if err != nil {
		return err
	}
	defer func() { returnErr = errors.Join(returnErr, root.Close()) }()
	transaction, err := root.BeginTransaction()
	if err != nil {
		return err
	}
	defer func() { returnErr = errors.Join(returnErr, transaction.Close()) }()

	var plaintext []byte
	defer func() { clear(plaintext) }()
	name := localSecretCustodyDirectory + "/" + refDigest + ".json"
	return transaction.RewriteRegularFile(name, name+issuedSecretRewriteSuffix, func(old []byte) ([]byte, error) {
		current, err := decodeLocalSecretCustody(workspace, refDigest, old)
		if err != nil {
			return nil, err
		}
		if current.Signature != record.Signature {
			return nil, errors.New("localevidence: the issued secret changed while it was rewritten")
		}
		if plaintext, err = decryptLocalIssuedSecret(workspace, current); err != nil {
			return nil, err
		}
		ciphertext, err := encryptLocalIssuedSecret(workspace, refDigest, plaintext)
		if err != nil {
			return nil, err
		}
		digest := sha256.Sum256(ciphertext)
		current.Material, current.MaterialDigest = base64.RawStdEncoding.EncodeToString(ciphertext), hex.EncodeToString(digest[:])
		if current.Signature, err = SignOwnerPolicyState(workspace, localSecretSigningBytes(current)); err != nil {
			return nil, err
		}
		return json.MarshalIndent(current, "", "  ")
	}, func(written []byte) error {
		next, err := decodeLocalSecretCustody(workspace, refDigest, written)
		if err != nil {
			return err
		}
		opened, err := decryptLocalIssuedSecret(workspace, next)
		if err != nil {
			return err
		}
		defer clear(opened)
		if !bytes.Equal(opened, plaintext) || next.ActiveIssuanceID != record.ActiveIssuanceID {
			return errors.New("localevidence: the rewritten issued secret differs")
		}
		return nil
	})
}
