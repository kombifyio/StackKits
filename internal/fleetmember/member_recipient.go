package fleetmember

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"regexp"
	"time"

	"github.com/kombifyio/stackkits/internal/hostcustody"
	"github.com/kombifyio/stackkits/internal/localevidence"
	"github.com/kombifyio/stackkits/pkg/hostdelivery"
)

// memberRecipientMaxAge bounds how old a member recipient statement may be
// when Home countersigns it; the delivering authority's own bound is two
// minutes, so Home never extends it.
const memberRecipientMaxAge = 2 * time.Minute

// memberAuthorityFingerprint is the fingerprint form hostdelivery.Fingerprint
// already returns. An authority key id keeps the form ParseAuthorityKey
// accepts: one to 128 bytes, which includes sha256:<64 hex>.
var memberAuthorityFingerprint = regexp.MustCompile(`^sha256:[0-9a-f]{64}$`)

var (
	// ErrMemberNotConfirmed: the person has not confirmed this Cloud server at
	// home yet (pin pinned-first-contact), so Home lets no secret reach it.
	ErrMemberNotConfirmed = errors.New("member_not_confirmed: the person has not confirmed this Cloud server at home yet; confirm it in the Home Hub, then try again")
	// ErrMemberRecipientOtherNode: the statement names another StackInstance,
	// Site or node than the pinned member it is signed for.
	ErrMemberRecipientOtherNode = errors.New("member_recipient_other_node: the recipient statement names another StackInstance, Site or node than its member key")
	// ErrMemberRecipientInvalid: the statement is malformed, stale or not
	// signed by the pinned member key.
	ErrMemberRecipientInvalid = errors.New("member_recipient_invalid: the member recipient statement is malformed, not fresh or not signed by the pinned member key")
)

// CountersignMemberRecipient runs on Home. It verifies a Cloud member's
// recipient statement against the member key Home pinned and certified, only
// while that pin is pinned-owner-confirmed, and then signs the ordinary host
// recipient statement for the member's own Site and node with Home's Owner
// key. The Wallet Store and Homelab verify that statement exactly as for any
// other node; the member never holds or receives an Owner key.
func CountersignMemberRecipient(workspaceRoot string, issuer HomeVerifier, raw []byte, challenge string, now time.Time) (hostdelivery.Statement, error) {
	if len(raw) > 64<<10 {
		return hostdelivery.Statement{}, ErrMemberRecipientInvalid
	}
	var member hostcustody.MemberRecipientStatement
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&member); err != nil || member.APIVersion != hostcustody.MemberRecipientStatementAPIVersion {
		return hostdelivery.Statement{}, ErrMemberRecipientInvalid
	}
	var trailing struct{}
	if err := decoder.Decode(&trailing); !errors.Is(err, io.EOF) {
		return hostdelivery.Statement{}, ErrMemberRecipientInvalid
	}
	if !memberRecipientAuthority(member.AuthorityKeyID, member.AuthorityFingerprint) {
		return hostdelivery.Statement{}, ErrMemberRecipientInvalid
	}
	now = now.UTC()
	issued, err := time.Parse(time.RFC3339Nano, member.IssuedAt)
	if challenge == "" || member.Challenge != challenge || err != nil || issued.After(now.Add(time.Minute)) || now.Sub(issued) > memberRecipientMaxAge {
		return hostdelivery.Statement{}, ErrMemberRecipientInvalid
	}
	if !ValidMemberRef(member.SiteRef) || !ValidMemberRef(member.NodeRef) || !ValidMemberKeyID(member.MemberKeyID) {
		return hostdelivery.Statement{}, ErrMemberRecipientInvalid
	}
	recipient, err := base64.RawStdEncoding.Strict().DecodeString(member.RecipientKey)
	if err != nil || len(recipient) != 32 || hostdelivery.Fingerprint(recipient) != member.Fingerprint || member.Generation == 0 {
		return hostdelivery.Statement{}, ErrMemberRecipientInvalid
	}
	release, err := LockMemberKeyPins(workspaceRoot)
	if err != nil {
		return hostdelivery.Statement{}, err
	}
	defer release()
	pin, err := ReadMemberKeyPin(workspaceRoot, member.NodeRef)
	if err != nil {
		return hostdelivery.Statement{}, err
	}
	if pin.StackID != member.StackID || pin.Member.SiteRef != member.SiteRef || pin.Member.NodeRef != member.NodeRef {
		return hostdelivery.Statement{}, ErrMemberRecipientOtherNode
	}
	public, err := RequirePinnedMemberKey(workspaceRoot, issuer, member.StackID, pin.Member, member.MemberKeyID, now)
	if err != nil {
		return hostdelivery.Statement{}, err
	}
	if pin.State != MemberKeyPinnedOwnerConfirmed {
		return hostdelivery.Statement{}, fmt.Errorf("%w (node %s is %s)", ErrMemberNotConfirmed, member.NodeRef, pin.State)
	}
	payload, err := member.SigningBytes()
	if err != nil || localevidence.VerifyMemberRecipientKey(payload, member.Signature, public) != nil {
		return hostdelivery.Statement{}, ErrMemberRecipientInvalid
	}
	ownerRef, keyID, ownerPublic, err := localevidence.OwnerVerificationKey(workspaceRoot)
	if err != nil {
		return hostdelivery.Statement{}, err
	}
	if ownerRef != issuer.OwnerRef || keyID != issuer.KeyID || base64.RawStdEncoding.EncodeToString(ownerPublic) != issuer.PublicKey {
		return hostdelivery.Statement{}, errors.New("fleetmember: the Owner custody differs from the issuer of the member certificates")
	}
	statement := hostdelivery.Statement{
		APIVersion: hostdelivery.StatementAPIVersion, SiteRef: member.SiteRef, NodeRef: member.NodeRef,
		RecipientKey: member.RecipientKey, Fingerprint: member.Fingerprint, Generation: member.Generation,
		Challenge: member.Challenge, IssuedAt: member.IssuedAt,
		OwnerKeyID: keyID, OwnerPublic: base64.RawStdEncoding.EncodeToString(ownerPublic),
		AuthorityKeyID: member.AuthorityKeyID, AuthorityFingerprint: member.AuthorityFingerprint,
	}
	signing, err := statement.SigningBytes()
	if err != nil {
		return hostdelivery.Statement{}, err
	}
	signature, err := localevidence.SignOwnerPolicyState(workspaceRoot, signing)
	if err != nil {
		return hostdelivery.Statement{}, err
	}
	statement.Signature = hostdelivery.Signature{OwnerRef: signature.OwnerRef, KeyID: signature.KeyID, Value: signature.Value}
	return statement, nil
}

func memberRecipientAuthority(keyID, fingerprint string) bool {
	if keyID == "" && fingerprint == "" {
		return true
	}
	if keyID == "" || fingerprint == "" || len(keyID) > 128 {
		return false
	}
	return memberAuthorityFingerprint.MatchString(fingerprint)
}
