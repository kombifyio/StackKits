package localevidence

import (
	"crypto/ed25519"
	"errors"
)

// The two Owner signing domains of a Modern Homelab inter-site link (fabric
// design revision 5, sections 4.1 and 4.3). Each domain is a package constant
// used only inside its own Sign/Verify functions; no exported function takes
// a domain.
const (
	ownerFederationLinkStatementDomain = "stackkit.owner-federation-link-statement/v1\x00"
	ownerFederationLinkLeaseDomain     = "stackkit.owner-federation-link-lease/v1\x00"
)

// SignOwnerFederationLinkStatement signs Home's link statement (its public
// link key and the tunnel addresses) with the Home Owner key.
func SignOwnerFederationLinkStatement(workspaceRoot string, canonical []byte) (OwnerPolicyStateSignature, error) {
	value, ownerRef, keyID, err := signOwnerRestore(workspaceRoot, canonical, ownerFederationLinkStatementDomain, "federation link statement")
	return OwnerPolicyStateSignature{OwnerRef: ownerRef, KeyID: keyID, Value: value}, err
}

// VerifyOwnerFederationLinkStatement is Home's check of its own statement.
func VerifyOwnerFederationLinkStatement(workspaceRoot string, canonical []byte, signature OwnerPolicyStateSignature) error {
	return verifyOwnerRestore(workspaceRoot, canonical, ownerFederationLinkStatementDomain,
		signature.OwnerRef, signature.KeyID, signature.Value, "federation link statement")
}

// VerifyOwnerFederationLinkStatementByPinnedOwner is the Cloud's check of
// Home's statement against the Home key it pinned at fleet join.
func VerifyOwnerFederationLinkStatementByPinnedOwner(canonical []byte, signature OwnerPolicyStateSignature, ownerRef, keyID string, public ed25519.PublicKey) error {
	if !verifyPinnedOwnerSignature(ownerFederationLinkStatementDomain, canonical, signature, ownerRef, keyID, public) {
		return errors.New("localevidence: the federation link statement does not verify against the pinned Home owner key")
	}
	return nil
}

// SignOwnerFederationLinkLease signs one link lease with the Home Owner key.
func SignOwnerFederationLinkLease(workspaceRoot string, canonical []byte) (OwnerPolicyStateSignature, error) {
	value, ownerRef, keyID, err := signOwnerRestore(workspaceRoot, canonical, ownerFederationLinkLeaseDomain, "federation link lease")
	return OwnerPolicyStateSignature{OwnerRef: ownerRef, KeyID: keyID, Value: value}, err
}

// VerifyOwnerFederationLinkLease is Home's check of a lease it signed.
func VerifyOwnerFederationLinkLease(workspaceRoot string, canonical []byte, signature OwnerPolicyStateSignature) error {
	return verifyOwnerRestore(workspaceRoot, canonical, ownerFederationLinkLeaseDomain,
		signature.OwnerRef, signature.KeyID, signature.Value, "federation link lease")
}

// VerifyOwnerFederationLinkLeaseByPinnedOwner is the Cloud's check of a lease
// against the Home key it pinned at fleet join.
func VerifyOwnerFederationLinkLeaseByPinnedOwner(canonical []byte, signature OwnerPolicyStateSignature, ownerRef, keyID string, public ed25519.PublicKey) error {
	if !verifyPinnedOwnerSignature(ownerFederationLinkLeaseDomain, canonical, signature, ownerRef, keyID, public) {
		return errors.New("localevidence: the federation link lease does not verify against the pinned Home owner key")
	}
	return nil
}
