package localevidence

import (
	"errors"
	"fmt"
)

// memberLocalCustodyDomain is the seventh member signing domain (brief B1):
// the Cloud member of a Modern Homelab signs its own local custody records
// (backup custody and host delivery custody) with its member evidence key.
// It is used only inside SignLocalPolicyState/VerifyLocalPolicyState, so a
// member custody signature can never be replayed as a recipient statement or
// any other member document, and the member key never signs an Owner domain.
const memberLocalCustodyDomain = "stackkit.member-local-custody/v1\x00"

// LocalSigner names who signs this workspace's local custody records: the
// Home Owner where Owner custody exists, otherwise the Fleet member's own
// evidence key.
type LocalSigner struct {
	OwnerRef string
	KeyID    string
	Binding  LocalBinding
	// AuthorityRef is the human authority of local records: the Owner's
	// trust on an Owner node, the member's own reference on a member.
	AuthorityRef string
	// Member is true when the records are signed by the member evidence key.
	Member bool
}

const memberLocalOwnerRefPrefix = "member:"

// MemberLocalOwnerRef is the signer reference a member writes into its local
// custody records. It never equals an Owner reference.
func MemberLocalOwnerRef(binding LocalBinding) string {
	return memberLocalOwnerRefPrefix + binding.SiteRef + "/" + binding.NodeRef
}

// memberLocalKey returns the member evidence key when the workspace is a
// Fleet member that holds one. A workspace without member custody is not a
// member, and its callers keep the Owner path unchanged.
func memberLocalKey(workspaceRoot string) (MemberEvidenceKey, bool, error) {
	denial, err := memberCustodyDenial(workspaceRoot)
	if err != nil || denial == nil {
		return MemberEvidenceKey{}, false, err
	}
	key, err := LoadMemberEvidenceKey(workspaceRoot)
	if errors.Is(err, ErrMemberEvidenceKeyMissing) {
		return MemberEvidenceKey{}, false, nil
	}
	if err != nil {
		return MemberEvidenceKey{}, false, err
	}
	if key.Binding != denial.Binding {
		return MemberEvidenceKey{}, false, errors.New("localevidence: the member evidence key belongs to another member tuple than this workspace's member custody")
	}
	return key, true, nil
}

// LoadLocalSigner returns the signer of this workspace's local custody
// records. On a workspace with Owner custody it is exactly LoadOwnerCustody.
func LoadLocalSigner(workspaceRoot string) (LocalSigner, error) {
	key, member, err := memberLocalKey(workspaceRoot)
	if err != nil {
		return LocalSigner{}, err
	}
	if member {
		ref := MemberLocalOwnerRef(key.Binding)
		return LocalSigner{OwnerRef: ref, KeyID: key.KeyID, Binding: key.Binding, AuthorityRef: ref, Member: true}, nil
	}
	owner, err := LoadOwnerCustody(workspaceRoot)
	if err != nil {
		return LocalSigner{}, err
	}
	return LocalSigner{OwnerRef: owner.OwnerRef, KeyID: owner.KeyID, Binding: owner.Binding, AuthorityRef: owner.Trust.HumanAuthorityRef}, nil
}

// SignLocalPolicyState signs one canonical local custody record. With Owner
// custody it is SignOwnerPolicyState, byte for byte; on a Fleet member it
// signs with the member evidence key under the member local custody domain.
func SignLocalPolicyState(workspaceRoot string, canonicalState []byte) (OwnerPolicyStateSignature, error) {
	key, member, err := memberLocalKey(workspaceRoot)
	if err != nil {
		return OwnerPolicyStateSignature{}, err
	}
	if !member {
		return SignOwnerPolicyState(workspaceRoot, canonicalState)
	}
	signature, err := signMember(key, memberLocalCustodyDomain, canonicalState)
	if err != nil {
		return OwnerPolicyStateSignature{}, err
	}
	return OwnerPolicyStateSignature{OwnerRef: MemberLocalOwnerRef(key.Binding), KeyID: signature.KeyID, Value: signature.Value}, nil
}

// VerifyLocalPolicyState verifies a record SignLocalPolicyState wrote on this
// workspace. An Owner record never verifies on a member and a member record
// never verifies on an Owner workspace.
func VerifyLocalPolicyState(workspaceRoot string, canonicalState []byte, signature OwnerPolicyStateSignature) error {
	key, member, err := memberLocalKey(workspaceRoot)
	if err != nil {
		return err
	}
	if !member {
		return VerifyOwnerPolicyState(workspaceRoot, canonicalState, signature)
	}
	if signature.OwnerRef != MemberLocalOwnerRef(key.Binding) || signature.KeyID != key.KeyID {
		return fmt.Errorf("localevidence: local custody record is not signed by this member's key")
	}
	return verifyMember(memberLocalCustodyDomain, canonicalState, MemberEvidenceSignature{KeyID: signature.KeyID, Value: signature.Value}, key.Public())
}

// localRecordDomains are the Owner domains of local backup records that a
// Fleet member signs for itself with its member key: restore recovery anchor,
// restore result, restore abandonment and snapshot anchor. A record's own
// domain is kept inside the member local custody domain, so a member record of
// one kind never verifies as another. Lifecycle mutation uses
// SignLocalLifecycleMutation. Every other Owner domain (restore activation,
// admissions, statements, transfers to another node, identity) stays
// Owner-only: on a member it fails as before. A relocation the member takes part
// in has its own member signatures: SignApplicationTransfer for the documents
// it exchanges with Home, SignTransferActivation for its local result.
var localRecordDomains = map[string]bool{
	ownerRestoreRecoveryDomain:    true,
	ownerRestoreResultDomain:      true,
	ownerRestoreAbandonmentDomain: true,
	ownerSnapshotAnchorDomain:     true,
}

// signMemberLocalRecord signs a local record of an admitted domain with the
// member key when the workspace is a Fleet member. handled is false on an
// Owner workspace and for every other domain.
func signMemberLocalRecord(workspaceRoot, domain string, canonical []byte) (value, ownerRef, keyID string, handled bool, err error) {
	if !localRecordDomains[domain] || len(canonical) == 0 {
		return "", "", "", false, nil
	}
	key, member, err := memberLocalKey(workspaceRoot)
	if err != nil || !member {
		return "", "", "", false, err
	}
	signature, err := signMember(key, memberLocalCustodyDomain, append([]byte(domain), canonical...))
	if err != nil {
		return "", "", "", true, err
	}
	return signature.Value, MemberLocalOwnerRef(key.Binding), signature.KeyID, true, nil
}

// verifyMemberLocalRecord is the verifying half of signMemberLocalRecord.
func verifyMemberLocalRecord(workspaceRoot, domain string, canonical []byte, ownerRef, keyID, value string) (handled bool, err error) {
	if !localRecordDomains[domain] {
		return false, nil
	}
	key, member, err := memberLocalKey(workspaceRoot)
	if err != nil || !member {
		return false, err
	}
	if len(canonical) == 0 || ownerRef != MemberLocalOwnerRef(key.Binding) || keyID != key.KeyID {
		return true, errors.New("localevidence: local record is not signed by this member's key")
	}
	return true, verifyMember(memberLocalCustodyDomain, append([]byte(domain), canonical...), MemberEvidenceSignature{KeyID: keyID, Value: value}, key.Public())
}
