package localevidence

import "crypto/ed25519"

// The member signing domains of a Modern Homelab Cloud member (fabric design
// revision 5, section 4.1, and its application relocation). Each domain is a
// package constant used only inside its own Sign/Verify pair, and no exported
// function takes a domain, so the member evidence key signs under exactly
// these domains, the evidence key request, the member Apply result, the member
// lifecycle mutation of a Home-authorized workload removal
// (member_workload_removal.go), the member local custody records
// (local_signer.go) and the ownership records of the member's own OpenTofu
// roots (member_opentofu.go), never under an Owner domain: Owner signing
// loads the Owner key from Owner custody, and a workspace with Owner custody
// holds no member key.
const (
	memberJoinRequestDomain        = "stackkit.member-join-request/v1\x00"
	memberFederationLinkKeyDomain  = "stackkit.member-federation-link-key/v1\x00"
	memberLinkCustodyDomain        = "stackkit.member-link-custody/v1\x00"
	memberJoinedCoreDomain         = "stackkit.member-joined-core/v1\x00"
	memberControlAgentPolicyDomain = "stackkit.member-control-agent-policy/v1\x00"
	memberRecipientKeyDomain       = "stackkit.member-recipient-key/v1\x00"
	// memberApplicationTransferDomain is the member's side of an application
	// relocation between Home and its joined Cloud server
	// (kombify-StackKits-q9rr): receiving admission, export manifest, export
	// receipt and activation or abort outcome. The apiVersion inside each
	// document separates them from each other.
	memberApplicationTransferDomain = "stackkit.member-application-transfer/v1\x00"
)

// SignMemberJoinRequest signs a member identity join request.
func SignMemberJoinRequest(key MemberEvidenceKey, canonical []byte) (MemberEvidenceSignature, error) {
	return signMember(key, memberJoinRequestDomain, canonical)
}

// VerifyMemberJoinRequest verifies a member identity join request against the
// pinned, certified member key.
func VerifyMemberJoinRequest(canonical []byte, signature MemberEvidenceSignature, public ed25519.PublicKey) error {
	return verifyMember(memberJoinRequestDomain, canonical, signature, public)
}

// SignMemberFederationLinkKey signs the member's federation link statement.
func SignMemberFederationLinkKey(key MemberEvidenceKey, canonical []byte) (MemberEvidenceSignature, error) {
	return signMember(key, memberFederationLinkKeyDomain, canonical)
}

// VerifyMemberFederationLinkKey verifies a member federation link statement.
func VerifyMemberFederationLinkKey(canonical []byte, signature MemberEvidenceSignature, public ed25519.PublicKey) error {
	return verifyMember(memberFederationLinkKeyDomain, canonical, signature, public)
}

// SignMemberLinkCustody signs the member's link custody record.
func SignMemberLinkCustody(key MemberEvidenceKey, canonical []byte) (MemberEvidenceSignature, error) {
	return signMember(key, memberLinkCustodyDomain, canonical)
}

// VerifyMemberLinkCustody verifies a member link custody record.
func VerifyMemberLinkCustody(canonical []byte, signature MemberEvidenceSignature, public ed25519.PublicKey) error {
	return verifyMember(memberLinkCustodyDomain, canonical, signature, public)
}

// SignMemberJoinedCore signs the member's joined core binding.
func SignMemberJoinedCore(key MemberEvidenceKey, canonical []byte) (MemberEvidenceSignature, error) {
	return signMember(key, memberJoinedCoreDomain, canonical)
}

// VerifyMemberJoinedCore verifies a member joined core binding.
func VerifyMemberJoinedCore(canonical []byte, signature MemberEvidenceSignature, public ed25519.PublicKey) error {
	return verifyMember(memberJoinedCoreDomain, canonical, signature, public)
}

// SignMemberControlAgentPolicy signs the member's control agent record.
func SignMemberControlAgentPolicy(key MemberEvidenceKey, canonical []byte) (MemberEvidenceSignature, error) {
	return signMember(key, memberControlAgentPolicyDomain, canonical)
}

// VerifyMemberControlAgentPolicy verifies a member control agent record.
func VerifyMemberControlAgentPolicy(canonical []byte, signature MemberEvidenceSignature, public ed25519.PublicKey) error {
	return verifyMember(memberControlAgentPolicyDomain, canonical, signature, public)
}

// SignMemberRecipientKey signs the member's backup recipient key statement.
func SignMemberRecipientKey(key MemberEvidenceKey, canonical []byte) (MemberEvidenceSignature, error) {
	return signMember(key, memberRecipientKeyDomain, canonical)
}

// VerifyMemberRecipientKey verifies a member backup recipient key statement.
func VerifyMemberRecipientKey(canonical []byte, signature MemberEvidenceSignature, public ed25519.PublicKey) error {
	return verifyMember(memberRecipientKeyDomain, canonical, signature, public)
}

// SignMemberApplicationTransfer signs one application transfer document of
// this member. The Owner's transfer documents keep their own Owner domain.
func SignMemberApplicationTransfer(key MemberEvidenceKey, canonical []byte) (MemberEvidenceSignature, error) {
	return signMember(key, memberApplicationTransferDomain, canonical)
}

// VerifyMemberApplicationTransfer verifies a member's application transfer
// document. Home resolves the public key from its pinned, confirmed and
// unrevoked member keys first.
func VerifyMemberApplicationTransfer(canonical []byte, signature MemberEvidenceSignature, public ed25519.PublicKey) error {
	return verifyMember(memberApplicationTransferDomain, canonical, signature, public)
}
