package hostcustody

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"time"

	"github.com/kombifyio/stackkits/internal/localevidence"
	"github.com/kombifyio/stackkits/pkg/hostdelivery"
)

// MemberRecipientStatementAPIVersion is the statement a Cloud member of a
// Modern Homelab prints for its recipient key. It is signed by the member
// evidence key, never by an Owner key; Home verifies it against the pinned
// member key and countersigns the ordinary host recipient statement.
const MemberRecipientStatementAPIVersion = "stackkit.member-recipient-statement/v1"

// MemberRecipientStatement proves that the recipient key belongs to this
// member node, answers the delivering authority's challenge and names the
// authority the node pinned for this generation.
type MemberRecipientStatement struct {
	APIVersion           string                                `json:"apiVersion"`
	StackID              string                                `json:"stackId"`
	SiteRef              string                                `json:"siteRef"`
	NodeRef              string                                `json:"nodeRef"`
	MemberKeyID          string                                `json:"memberKeyId"`
	RecipientKey         string                                `json:"recipientKey"`
	Fingerprint          string                                `json:"fingerprint"`
	Generation           uint64                                `json:"generation"`
	Challenge            string                                `json:"challenge"`
	IssuedAt             string                                `json:"issuedAt"`
	AuthorityKeyID       string                                `json:"authorityKeyId,omitempty"`
	AuthorityFingerprint string                                `json:"authorityFingerprint,omitempty"`
	Signature            localevidence.MemberEvidenceSignature `json:"signature"`
}

// SigningBytes is the canonical payload the member key signs.
func (s MemberRecipientStatement) SigningBytes() ([]byte, error) {
	s.Signature = localevidence.MemberEvidenceSignature{}
	return json.Marshal(s)
}

// MemberRecipientStatementFor is RecipientStatement on a Fleet member: the
// same recipient record and authority pin, signed by the member evidence key
// under the member recipient key domain.
func MemberRecipientStatementFor(store Store, challenge string, now time.Time) (MemberRecipientStatement, error) {
	if challenge == "" || len(challenge) > statementMaxChallenge {
		return MemberRecipientStatement{}, errors.New("hostcustody: recipient challenge is empty or oversized")
	}
	key, err := localevidence.LoadMemberEvidenceKey(store.Workspace())
	if err != nil {
		return MemberRecipientStatement{}, err
	}
	if err := EstablishRecipient(store); err != nil {
		return MemberRecipientStatement{}, err
	}
	record, err := readRecipient(store)
	if err != nil {
		return MemberRecipientStatement{}, err
	}
	if err := pruneRetired(store, record.Generation, now); err != nil {
		return MemberRecipientStatement{}, err
	}
	state, _, err := readState(store, record.Generation)
	if err != nil {
		return MemberRecipientStatement{}, err
	}
	if state.DetachedAt != "" {
		return MemberRecipientStatement{}, ErrDetached
	}
	public, err := base64.RawStdEncoding.DecodeString(record.PublicKey)
	if err != nil {
		return MemberRecipientStatement{}, errors.New("hostcustody: recipient record is invalid")
	}
	statement := MemberRecipientStatement{
		APIVersion: MemberRecipientStatementAPIVersion, StackID: key.StackID, SiteRef: key.Binding.SiteRef, NodeRef: key.Binding.NodeRef,
		MemberKeyID: key.KeyID, RecipientKey: record.PublicKey, Fingerprint: hostdelivery.Fingerprint(public), Generation: record.Generation,
		Challenge: challenge, IssuedAt: now.UTC().Format(time.RFC3339Nano),
	}
	if state.Authority != nil {
		statement.AuthorityKeyID, statement.AuthorityFingerprint = state.Authority.KeyID, state.Authority.Fingerprint()
	}
	payload, err := statement.SigningBytes()
	if err != nil {
		return MemberRecipientStatement{}, err
	}
	if statement.Signature, err = localevidence.SignMemberRecipientKey(key, payload); err != nil {
		return MemberRecipientStatement{}, err
	}
	return statement, nil
}
