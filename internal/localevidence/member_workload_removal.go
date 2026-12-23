package localevidence

import (
	"crypto/ed25519"
	"errors"
)

// A Modern Homelab Cloud member holds no Owner key. Removing one of its
// applications is authorized by Home: the Owner signs a member workload
// removal grant under its own domain, and the member, which verifies the grant
// against the Home key it pinned at fleet join, signs its local removal
// records with its member evidence key under the member lifecycle mutation
// domain (Cloud application removal brief). A workspace with Owner custody
// signs exactly as before.
const (
	ownerMemberWorkloadRemovalDomain = "stackkit.owner-member-workload-removal/v1\x00"
	memberLifecycleMutationDomain    = "stackkit.member-lifecycle-mutation/v1\x00"
)

// SignOwnerMemberWorkloadRemoval signs one member workload removal grant with
// the Home Owner key.
func SignOwnerMemberWorkloadRemoval(workspaceRoot string, canonical []byte) (OwnerPolicyStateSignature, error) {
	value, ownerRef, keyID, err := signOwnerRestore(workspaceRoot, canonical, ownerMemberWorkloadRemovalDomain, "member workload removal")
	return OwnerPolicyStateSignature{OwnerRef: ownerRef, KeyID: keyID, Value: value}, err
}

// VerifyOwnerMemberWorkloadRemoval verifies a removal grant against the public
// Home key the member pinned.
func VerifyOwnerMemberWorkloadRemoval(canonical []byte, signature OwnerPolicyStateSignature, ownerRef, keyID string, public ed25519.PublicKey) error {
	if !verifyPinnedOwnerSignature(ownerMemberWorkloadRemovalDomain, canonical, signature, ownerRef, keyID, public) {
		return errors.New("localevidence: member workload removal does not verify against the pinned Home owner key")
	}
	return nil
}

// SignLocalLifecycleMutation signs one local lifecycle mutation record with
// the Owner key, or, on a fleet member, with the member evidence key.
func SignLocalLifecycleMutation(workspaceRoot string, canonical []byte) (OwnerLifecycleMutationSignature, error) {
	key, member, err := localMemberSigner(workspaceRoot)
	if err != nil {
		return OwnerLifecycleMutationSignature{}, err
	}
	if !member {
		return SignOwnerLifecycleMutation(workspaceRoot, canonical)
	}
	signature, err := signMember(key, memberLifecycleMutationDomain, canonical)
	if err != nil {
		return OwnerLifecycleMutationSignature{}, err
	}
	return OwnerLifecycleMutationSignature{OwnerRef: memberSignerRef(key), KeyID: signature.KeyID, Value: signature.Value}, nil
}

// VerifyLocalLifecycleMutation verifies a record SignLocalLifecycleMutation
// wrote in the same workspace.
func VerifyLocalLifecycleMutation(workspaceRoot string, canonical []byte, signature OwnerLifecycleMutationSignature) error {
	key, member, err := localMemberSigner(workspaceRoot)
	if err != nil {
		return err
	}
	if !member {
		return VerifyOwnerLifecycleMutation(workspaceRoot, canonical, signature)
	}
	if signature.OwnerRef != memberSignerRef(key) {
		return errors.New("localevidence: lifecycle mutation was not signed by this member")
	}
	return verifyMember(memberLifecycleMutationDomain, canonical, MemberEvidenceSignature{KeyID: signature.KeyID, Value: signature.Value}, key.Public())
}

// IsFleetMember reports a workspace that holds member custody instead of
// Owner custody. The Owner custody decides first, as in LoadOwnerCustody: a
// workspace is a member only when that read is denied for member custody.
// An unreadable or invalid Owner custody is an error, never a member.
func IsFleetMember(workspaceRoot string) (bool, error) {
	_, err := LoadOwnerCustody(workspaceRoot)
	var denial *MemberSigningDenial
	switch {
	case err == nil:
		return false, nil
	case errors.As(err, &denial):
		return true, nil
	case errors.Is(err, ErrOwnerCustodyMissing):
		return false, nil
	}
	return false, err
}

func localMemberSigner(workspaceRoot string) (MemberEvidenceKey, bool, error) {
	member, err := IsFleetMember(workspaceRoot)
	if err != nil || !member {
		return MemberEvidenceKey{}, false, err
	}
	key, err := LoadMemberEvidenceKey(workspaceRoot)
	return key, err == nil, err
}

func memberSignerRef(key MemberEvidenceKey) string { return MemberLocalOwnerRef(key.Binding) }
