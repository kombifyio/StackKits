package localevidence

import (
	"crypto/ed25519"
	"encoding/base64"
	"errors"
)

const ownerRestoreActivationDomain = "stackkit.owner-signed-restore-activation-result/v1\x00"

// OwnerRestoreActivationSignature authenticates the terminal result of moving
// one verified staged restore into the exact plan-owned live volumes.
type OwnerRestoreActivationSignature struct {
	OwnerRef string `json:"ownerRef"`
	KeyID    string `json:"keyId"`
	Value    string `json:"value"`
}

func SignOwnerRestoreActivation(
	workspaceRoot string,
	canonicalResult []byte,
) (OwnerRestoreActivationSignature, error) {
	value, ownerRef, keyID, err := signOwnerRestore(
		workspaceRoot,
		canonicalResult,
		ownerRestoreActivationDomain,
		"restore activation result",
	)
	if err != nil {
		return OwnerRestoreActivationSignature{}, err
	}
	return OwnerRestoreActivationSignature{
		OwnerRef: ownerRef,
		KeyID:    keyID,
		Value:    value,
	}, nil
}

func VerifyOwnerRestoreActivation(
	workspaceRoot string,
	canonicalResult []byte,
	signature OwnerRestoreActivationSignature,
) error {
	if len(canonicalResult) == 0 {
		return errors.New("localevidence: owner restore activation result is empty")
	}
	return verifyOwnerRestore(
		workspaceRoot,
		canonicalResult,
		ownerRestoreActivationDomain,
		signature.OwnerRef,
		signature.KeyID,
		signature.Value,
		"restore activation result",
	)
}

// memberTransferActivationRecord separates a member's transfer activation
// result from every other record under its member local custody domain.
const memberTransferActivationRecord = "stackkit.member-transfer-activation-result/v1\x00"

// SignTransferActivation signs the terminal result of activating a received
// application transfer. With Owner custody it is SignOwnerRestoreActivation,
// byte for byte; a Fleet member signs its own local record. Activating an
// ordinary staged restore stays Owner-only.
func SignTransferActivation(workspaceRoot string, canonicalResult []byte) (OwnerRestoreActivationSignature, error) {
	key, member, err := memberLocalKey(workspaceRoot)
	if err != nil {
		return OwnerRestoreActivationSignature{}, err
	}
	if !member {
		return SignOwnerRestoreActivation(workspaceRoot, canonicalResult)
	}
	if len(canonicalResult) == 0 {
		return OwnerRestoreActivationSignature{}, errors.New("localevidence: transfer activation result is empty")
	}
	signature, err := signMember(key, memberLocalCustodyDomain, append([]byte(memberTransferActivationRecord), canonicalResult...))
	if err != nil {
		return OwnerRestoreActivationSignature{}, err
	}
	return OwnerRestoreActivationSignature{OwnerRef: MemberLocalOwnerRef(key.Binding), KeyID: signature.KeyID, Value: signature.Value}, nil
}

// VerifyTransferActivation verifies a result SignTransferActivation wrote on
// this workspace.
func VerifyTransferActivation(workspaceRoot string, canonicalResult []byte, signature OwnerRestoreActivationSignature) error {
	key, member, err := memberLocalKey(workspaceRoot)
	if err != nil {
		return err
	}
	if !member {
		return VerifyOwnerRestoreActivation(workspaceRoot, canonicalResult, signature)
	}
	if len(canonicalResult) == 0 || signature.OwnerRef != MemberLocalOwnerRef(key.Binding) || signature.KeyID != key.KeyID {
		return errors.New("localevidence: transfer activation result is not signed by this member's key")
	}
	return verifyMember(memberLocalCustodyDomain, append([]byte(memberTransferActivationRecord), canonicalResult...),
		MemberEvidenceSignature{KeyID: signature.KeyID, Value: signature.Value}, key.Public())
}

// DecodeOwnerRestoreActivationSignature verifies the wire encoding without
// loading custody. It is used by strict contract decoders before local binding.
func DecodeOwnerRestoreActivationSignature(value string) ([]byte, error) {
	decoded, err := base64.RawStdEncoding.Strict().DecodeString(value)
	if err != nil || len(decoded) != ed25519.SignatureSize {
		return nil, errors.New("localevidence: restore activation signature encoding is invalid")
	}
	return decoded, nil
}
