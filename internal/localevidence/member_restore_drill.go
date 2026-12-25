package localevidence

import (
	"crypto/ed25519"
	"errors"
)

// ownerMemberRestoreDrillDomain separates Home's approval of one restore drill
// on its Cloud member from every other document the Owner key signs.
const ownerMemberRestoreDrillDomain = "stackkit.owner-member-restore-drill/v1\x00"

// SignOwnerMemberRestoreDrill signs one member restore drill grant with the
// Home Owner key.
func SignOwnerMemberRestoreDrill(workspaceRoot string, canonical []byte) (OwnerPolicyStateSignature, error) {
	value, ownerRef, keyID, err := signOwnerRestore(workspaceRoot, canonical, ownerMemberRestoreDrillDomain, "member restore drill")
	return OwnerPolicyStateSignature{OwnerRef: ownerRef, KeyID: keyID, Value: value}, err
}

// VerifyOwnerMemberRestoreDrill verifies a drill grant against the public Home
// key the member pinned.
func VerifyOwnerMemberRestoreDrill(canonical []byte, signature OwnerPolicyStateSignature, ownerRef, keyID string, public ed25519.PublicKey) error {
	if !verifyPinnedOwnerSignature(ownerMemberRestoreDrillDomain, canonical, signature, ownerRef, keyID, public) {
		return errors.New("localevidence: member restore drill does not verify against the pinned Home owner key")
	}
	return nil
}
