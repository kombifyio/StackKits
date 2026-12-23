package localevidence

import (
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"strings"

	"github.com/kombifyio/stackkits/contracts/applyevidence"
)

const applicationTransferDomain = "stackkit.owner-application-transfer/v1\x00"

// ApplicationTransferSignature travels with application data, never with an
// Owner private key. The receiving Owner must independently pin OwnerRef/KeyID.
// Between Home and its joined Cloud server the Cloud side signs with its member
// evidence key: OwnerRef is then its member reference (MemberLocalOwnerRef).
type ApplicationTransferSignature struct {
	OwnerRef  string `json:"ownerRef"`
	KeyID     string `json:"keyId"`
	PublicKey string `json:"publicKey"`
	Value     string `json:"value"`
}

// SignApplicationTransfer signs one transfer document of this workspace: with
// the Owner key under the Owner transfer domain, or on a Fleet member with its
// member evidence key under the member transfer domain, never the other way.
func SignApplicationTransfer(workspace string, canonical []byte) (ApplicationTransferSignature, error) {
	member, isMember, err := memberLocalKey(workspace)
	if err != nil {
		return ApplicationTransferSignature{}, err
	}
	if isMember {
		signature, signErr := SignMemberApplicationTransfer(member, canonical)
		if signErr != nil {
			return ApplicationTransferSignature{}, signErr
		}
		return ApplicationTransferSignature{
			OwnerRef: MemberLocalOwnerRef(member.Binding), KeyID: signature.KeyID,
			PublicKey: base64.RawStdEncoding.EncodeToString(member.Public()), Value: signature.Value,
		}, nil
	}
	value, owner, keyID, err := signOwnerRestore(workspace, canonical, applicationTransferDomain, "application transfer")
	if err != nil {
		return ApplicationTransferSignature{}, err
	}
	key, err := LoadOwnerKey(workspace)
	if err != nil {
		return ApplicationTransferSignature{}, err
	}
	return ApplicationTransferSignature{OwnerRef: owner, KeyID: keyID, PublicKey: base64.RawStdEncoding.EncodeToString(key.Public()), Value: value}, nil
}

// VerifyApplicationTransfer verifies a transfer document against the signer and
// key the caller pinned independently. The pinned signer selects the domain: a
// member reference verifies only under the member transfer domain, every other
// signer only under the Owner transfer domain.
func VerifyApplicationTransfer(canonical []byte, signature ApplicationTransferSignature, expectedOwner, expectedFingerprint string) error {
	public, err := base64.RawStdEncoding.Strict().DecodeString(signature.PublicKey)
	if err != nil || len(public) != ed25519.PublicKeySize || expectedOwner == "" || expectedFingerprint == "" || signature.OwnerRef != expectedOwner || ApplicationTransferFingerprint(public) != expectedFingerprint || applyevidence.ProducerKeyID(ed25519.PublicKey(public)) != signature.KeyID {
		return errors.New("application transfer source differs from independently pinned Owner/key")
	}
	if IsMemberLocalOwnerRef(expectedOwner) {
		return VerifyMemberApplicationTransfer(canonical, MemberEvidenceSignature{KeyID: signature.KeyID, Value: signature.Value}, public)
	}
	value, err := base64.RawStdEncoding.Strict().DecodeString(signature.Value)
	if err != nil || !ed25519.Verify(ed25519.PublicKey(public), ownerRestoreDigest(applicationTransferDomain, canonical), value) {
		return errors.New("application transfer source signature does not verify")
	}
	return nil
}

func ApplicationTransferFingerprint(public []byte) string {
	sum := sha256.Sum256(public)
	return "sha256:" + hex.EncodeToString(sum[:])
}

// ApplicationTransferSigner is the identity this workspace signs transfer
// documents with.
type ApplicationTransferSigner struct {
	OwnerRef    string
	Fingerprint string
	Binding     LocalBinding
	// Member is true on a Fleet member, which signs with its member key.
	Member bool
}

// LoadApplicationTransferSigner names this workspace's own transfer signer, so
// it can verify the documents it signed itself.
func LoadApplicationTransferSigner(workspace string) (ApplicationTransferSigner, error) {
	member, isMember, err := memberLocalKey(workspace)
	if err != nil {
		return ApplicationTransferSigner{}, err
	}
	if isMember {
		return ApplicationTransferSigner{
			OwnerRef: MemberLocalOwnerRef(member.Binding), Fingerprint: ApplicationTransferFingerprint(member.Public()),
			Binding: member.Binding, Member: true,
		}, nil
	}
	owner, err := LoadOwnerCustody(workspace)
	if err != nil {
		return ApplicationTransferSigner{}, err
	}
	key, err := LoadOwnerKey(workspace)
	if err != nil {
		return ApplicationTransferSigner{}, err
	}
	if key.OwnerRef != owner.OwnerRef || key.KeyID != owner.KeyID {
		return ApplicationTransferSigner{}, errors.New("localevidence: transfer signer differs from established owner")
	}
	return ApplicationTransferSigner{OwnerRef: owner.OwnerRef, Fingerprint: ApplicationTransferFingerprint(key.Public()), Binding: owner.Binding}, nil
}

// IsMemberLocalOwnerRef reports the signer reference of a Fleet member.
func IsMemberLocalOwnerRef(ref string) bool {
	return strings.HasPrefix(ref, memberLocalOwnerRefPrefix)
}
