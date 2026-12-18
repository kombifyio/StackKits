package fleetmember

import (
	"bytes"
	"crypto/ed25519"
	"encoding/json"
	"errors"
	"fmt"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"time"

	"github.com/kombifyio/stackkits/internal/backupcustody"
	"github.com/kombifyio/stackkits/internal/confinedfs"
	"github.com/kombifyio/stackkits/internal/localevidence"
)

// The member key pin is Home-local state (fabric design revision 5, section
// 4.2): which member evidence key Home trusts for one Cloud member node, and
// in which state. It is unsigned, like the joined-servers registry, and lives
// outside the issued certificate records so CertifiedMembers stays unchanged.
// Every read-modify-write runs under LockMemberKeyPins; where the
// joined-servers lock is also needed, the pin lock is taken first.
const (
	// MemberKeyPinsRoot holds one pin file <nodeRef>.json per member node.
	MemberKeyPinsRoot  = ".stackkit/fleet/member-key-pins"
	MemberKeyPinSchema = "stackkit.member-key-pin/v1"

	memberKeyPinsLock         = ".stackkit/custody/member-key-pins"
	memberKeyPinsLockAttempts = 50
)

// MemberKeyPinState is the trust state of a pinned member key.
type MemberKeyPinState string

const (
	// MemberKeyPinnedFirstContact is written by the first certification.
	MemberKeyPinnedFirstContact MemberKeyPinState = "pinned-first-contact"
	// MemberKeyPinnedOwnerConfirmed is written by an Owner-approved key
	// replacement (and, in a later slice, the member identity join approval).
	MemberKeyPinnedOwnerConfirmed MemberKeyPinState = "pinned-owner-confirmed"
	// MemberKeyRevoked is written by fleet revoke-member-key.
	MemberKeyRevoked MemberKeyPinState = "revoked"
)

// Refusals of the pin. Each Error text starts with its stable code.
var (
	ErrMemberKeyPinned   = errors.New("member_key_pinned: Home trusts another key, StackInstance or Site for this member node")
	ErrMemberRevoked     = errors.New("member_revoked: this member key was revoked on Home and is never trusted again")
	ErrMemberUnpinned    = errors.New("member_join_unpinned: Home holds no key pin for this member")
	ErrMemberCertificate = errors.New("member_join_certificate: Home holds no valid certificate it issued for the pinned member key")
)

var (
	// memberRefPattern is the StackSpec #ContractID pattern: one path
	// segment, so a node reference can name a file only inside its directory.
	memberRefPattern   = regexp.MustCompile(`^[a-z][a-z0-9-]{0,127}$`)
	memberKeyIDPattern = regexp.MustCompile(`^ed25519://sha256/[0-9a-f]{64}$`)
)

// MemberRef names one member node of a StackInstance.
type MemberRef struct {
	SiteRef string `json:"siteRef"`
	NodeRef string `json:"nodeRef"`
}

// MemberKeyPin is the pin record of one member node.
type MemberKeyPin struct {
	Schema  string            `json:"schema"`
	StackID string            `json:"stackId"`
	Member  MemberRef         `json:"member"`
	KeyID   string            `json:"keyId"`
	State   MemberKeyPinState `json:"state"`
	// RevokedKeyIDs lists every key ever revoked for this node, sorted. A key
	// in it is refused with member_revoked in every state, so a revoked key
	// never returns, also after later replacements and revocations.
	RevokedKeyIDs []string  `json:"revokedKeyIds"`
	ChangedAt     time.Time `json:"changedAt"`
}

// CertificationDecisionKind is what a certification of a key does to the pin.
type CertificationDecisionKind string

const (
	CertificationPinFirstContact    CertificationDecisionKind = "pin-first-contact"
	CertificationKeep               CertificationDecisionKind = "keep"
	CertificationReplaceNeedsStepUp CertificationDecisionKind = "replace-needs-step-up"
)

// CertificationDecision is the outcome of DecideCertification. OldKeyID is
// set only for CertificationReplaceNeedsStepUp: the revoked key it replaces.
type CertificationDecision struct {
	Kind     CertificationDecisionKind
	OldKeyID string
}

// MemberKeyReplacement is the exact key replacement the Owner approves with a
// passkey step-up; its JSON is the step-up action object.
type MemberKeyReplacement struct {
	StackID  string `json:"stackId"`
	NodeRef  string `json:"nodeRef"`
	OldKeyID string `json:"oldKeyId"`
	NewKeyID string `json:"newKeyId"`
}

// LockMemberKeyPins takes the custody lock every read-modify-write of a pin
// runs under. It waits up to 50 × 20 ms.
func LockMemberKeyPins(workspaceRoot string) (func(), error) {
	return localevidence.AcquireCustodyLock(workspaceRoot, memberKeyPinsLock, memberKeyPinsLockAttempts)
}

// ReadMemberKeyPin returns the pin of one member node, ErrMemberUnpinned when
// there is none, or the decode error of a malformed pin file.
func ReadMemberKeyPin(workspaceRoot, nodeRef string) (MemberKeyPin, error) {
	pin, found, err := loadMemberKeyPin(workspaceRoot, nodeRef)
	if err != nil {
		return MemberKeyPin{}, err
	}
	if !found {
		return MemberKeyPin{}, ErrMemberUnpinned
	}
	return pin, nil
}

// DecideCertification decides what certifying certificate's key does to the
// pin of its member node. The caller holds LockMemberKeyPins.
func DecideCertification(workspaceRoot string, certificate EvidenceKeyCertificate) (CertificationDecision, error) {
	keyID := certificate.Key.KeyID
	if !memberKeyIDPattern.MatchString(keyID) || certificate.StackID == "" || !memberRefPattern.MatchString(certificate.Member.SiteRef) {
		return CertificationDecision{}, errors.New("member evidence key certificate names no valid StackInstance, Site or key")
	}
	pin, found, err := loadMemberKeyPin(workspaceRoot, certificate.Member.NodeRef)
	if err != nil {
		return CertificationDecision{}, err
	}
	switch {
	case !found:
		return CertificationDecision{Kind: CertificationPinFirstContact}, nil
	case pin.StackID != certificate.StackID || pin.Member.SiteRef != certificate.Member.SiteRef:
		return CertificationDecision{}, fmt.Errorf("%w: node %s is pinned for StackInstance %s Site %s", ErrMemberKeyPinned, pin.Member.NodeRef, pin.StackID, pin.Member.SiteRef)
	case slices.Contains(pin.RevokedKeyIDs, keyID):
		return CertificationDecision{}, fmt.Errorf("%w: key %s of node %s", ErrMemberRevoked, keyID, pin.Member.NodeRef)
	case pin.State != MemberKeyRevoked && pin.KeyID == keyID:
		return CertificationDecision{Kind: CertificationKeep}, nil
	case pin.State != MemberKeyRevoked:
		return CertificationDecision{}, fmt.Errorf("%w: node %s is pinned to key %s; revoke it on Home before another key is certified", ErrMemberKeyPinned, pin.Member.NodeRef, pin.KeyID)
	default:
		return CertificationDecision{Kind: CertificationReplaceNeedsStepUp, OldKeyID: pin.KeyID}, nil
	}
}

// Replacement returns the key replacement a CertificationReplaceNeedsStepUp
// decision asks the Owner to approve for certificate.
func (d CertificationDecision) Replacement(certificate EvidenceKeyCertificate) (MemberKeyReplacement, error) {
	if d.Kind != CertificationReplaceNeedsStepUp || d.OldKeyID == "" {
		return MemberKeyReplacement{}, errors.New("the certification replaces no revoked member key")
	}
	return MemberKeyReplacement{
		StackID: certificate.StackID, NodeRef: certificate.Member.NodeRef,
		OldKeyID: d.OldKeyID, NewKeyID: certificate.Key.KeyID,
	}, nil
}

// WriteCertifiedPin writes the pin a certification decided. The caller holds
// LockMemberKeyPins. The decision is taken again here and must equal
// decision, so a revocation or certification in between is never
// overwritten. A first contact writes pinned-first-contact, keep writes
// nothing, and a replacement writes pinned-owner-confirmed for the new key.
func WriteCertifiedPin(workspaceRoot string, certificate EvidenceKeyCertificate, decision CertificationDecision, now time.Time) (MemberKeyPin, error) {
	current, err := DecideCertification(workspaceRoot, certificate)
	if err != nil {
		return MemberKeyPin{}, err
	}
	if current != decision {
		return MemberKeyPin{}, fmt.Errorf("%w: the pin of node %s changed while the certification was decided", ErrMemberKeyPinned, certificate.Member.NodeRef)
	}
	switch decision.Kind {
	case CertificationKeep:
		return ReadMemberKeyPin(workspaceRoot, certificate.Member.NodeRef)
	case CertificationPinFirstContact:
		pin := MemberKeyPin{
			Schema: MemberKeyPinSchema, StackID: certificate.StackID,
			Member: MemberRef{SiteRef: certificate.Member.SiteRef, NodeRef: certificate.Member.NodeRef},
			KeyID:  certificate.Key.KeyID, State: MemberKeyPinnedFirstContact,
			RevokedKeyIDs: []string{}, ChangedAt: pinTime(now),
		}
		return pin, persistMemberKeyPin(workspaceRoot, pin)
	case CertificationReplaceNeedsStepUp:
		pin, err := ReadMemberKeyPin(workspaceRoot, certificate.Member.NodeRef)
		if err != nil {
			return MemberKeyPin{}, err
		}
		pin.KeyID, pin.State, pin.ChangedAt = certificate.Key.KeyID, MemberKeyPinnedOwnerConfirmed, pinTime(now)
		return pin, persistMemberKeyPin(workspaceRoot, pin)
	}
	return MemberKeyPin{}, errors.New("unknown member key certification decision")
}

// CertificationCommit is the result of CommitCertification. When Committed is
// false the decision is CertificationReplaceNeedsStepUp and nothing was
// signed or written.
type CertificationCommit struct {
	Committed   bool
	Decision    CertificationDecision
	Certificate EvidenceKeyCertificate
	Document    []byte
	RecordPath  string
	Pin         MemberKeyPin
}

// CommitCertification signs and records one unsigned certificate under the
// pin lock, which it takes itself. Without an approved replacement it
// certifies a first contact or the pinned key and reports a needed
// replacement without writing anything; with one, the decision taken now must
// still be exactly that replacement, else it refuses and writes nothing. The
// certificate is signed before any state is written; then the pin is written,
// then the issued certificate record, so a failure never leaves a recorded
// certificate the pin does not back.
func CommitCertification(workspaceRoot string, certificate EvidenceKeyCertificate, approved *MemberKeyReplacement, now time.Time) (CertificationCommit, error) {
	release, err := LockMemberKeyPins(workspaceRoot)
	if err != nil {
		return CertificationCommit{}, err
	}
	defer release()
	decision, err := DecideCertification(workspaceRoot, certificate)
	if err != nil {
		return CertificationCommit{}, err
	}
	if approved == nil && decision.Kind == CertificationReplaceNeedsStepUp {
		return CertificationCommit{Decision: decision}, nil
	}
	if approved != nil {
		replacement, err := decision.Replacement(certificate)
		if err != nil || replacement != *approved {
			return CertificationCommit{}, fmt.Errorf("%w: the pin of node %s changed during the Owner step-up", ErrMemberKeyPinned, certificate.Member.NodeRef)
		}
	}
	signing, err := certificate.SigningBytes()
	if err != nil {
		return CertificationCommit{}, err
	}
	if certificate.Signature, err = localevidence.SignOwnerMemberEvidenceKey(workspaceRoot, signing); err != nil {
		return CertificationCommit{}, err
	}
	document, err := json.MarshalIndent(certificate, "", "  ")
	if err != nil {
		return CertificationCommit{}, err
	}
	document = append(document, '\n')
	pin, err := WriteCertifiedPin(workspaceRoot, certificate, decision, now)
	if err != nil {
		return CertificationCommit{}, err
	}
	record := IssuedEvidenceKeysRoot + "/" + certificate.Member.NodeRef + ".json"
	if err := writeFleetPrivateRecord(workspaceRoot, record, document); err != nil {
		return CertificationCommit{}, fmt.Errorf("record issued member evidence key certificate: %w", err)
	}
	return CertificationCommit{
		Committed: true, Decision: decision, Certificate: certificate,
		Document: document, RecordPath: record, Pin: pin,
	}, nil
}

// RevokeMemberKeyPin moves the pin of nodeRef to revoked and adds its key to
// the revoked keys. It is idempotent: an already revoked pin is returned with
// alreadyRevoked true and is not written. A missing pin is ErrMemberUnpinned.
// The caller holds LockMemberKeyPins.
func RevokeMemberKeyPin(workspaceRoot, nodeRef string, now time.Time) (pin MemberKeyPin, alreadyRevoked bool, err error) {
	pin, err = ReadMemberKeyPin(workspaceRoot, nodeRef)
	if err != nil {
		return MemberKeyPin{}, false, err
	}
	if pin.State == MemberKeyRevoked {
		return pin, true, nil
	}
	pin.State, pin.ChangedAt = MemberKeyRevoked, pinTime(now)
	pin.RevokedKeyIDs = append(slices.Clone(pin.RevokedKeyIDs), pin.KeyID)
	slices.Sort(pin.RevokedKeyIDs)
	return pin, false, persistMemberKeyPin(workspaceRoot, pin)
}

// RequirePinnedMemberKey returns the certified public key of a member only
// when Home pins exactly keyID for this StackInstance, Site and node, the pin
// is not revoked, and Home's own issued certificate for the node, signed by
// issuer, certifies that key for the same tuple and is valid at now. The
// caller holds LockMemberKeyPins.
func RequirePinnedMemberKey(workspaceRoot string, issuer HomeVerifier, stackID string, member MemberRef, keyID string, now time.Time) (ed25519.PublicKey, error) {
	pin, err := ReadMemberKeyPin(workspaceRoot, member.NodeRef)
	if err != nil {
		return nil, err
	}
	if pin.StackID != stackID || pin.Member.SiteRef != member.SiteRef {
		return nil, fmt.Errorf("%w: node %s is pinned for another StackInstance or Site", ErrMemberUnpinned, member.NodeRef)
	}
	if pin.State == MemberKeyRevoked || slices.Contains(pin.RevokedKeyIDs, keyID) {
		return nil, fmt.Errorf("%w: node %s", ErrMemberRevoked, member.NodeRef)
	}
	if pin.KeyID != keyID {
		return nil, fmt.Errorf("%w: node %s is pinned to key %s", ErrMemberKeyPinned, member.NodeRef, pin.KeyID)
	}
	raw, found, err := readFleetPrivateRecord(workspaceRoot, IssuedEvidenceKeysRoot+"/"+member.NodeRef+".json", "issued member evidence key certificate")
	if err != nil || !found {
		return nil, fmt.Errorf("%w: node %s: %v", ErrMemberCertificate, member.NodeRef, err)
	}
	certificate, public, err := verifyEvidenceKeyCertificateIntegrity(raw, issuer)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrMemberCertificate, err)
	}
	now = now.UTC()
	if certificate.StackID != stackID || certificate.Member.SiteRef != member.SiteRef || certificate.Member.NodeRef != member.NodeRef ||
		certificate.Key.KeyID != keyID || now.Add(admissionClockSkew).Before(certificate.IssuedAt) || !now.Before(certificate.ValidUntil) {
		return nil, fmt.Errorf("%w: the issued certificate of node %s is for another tuple or key, or not valid now", ErrMemberCertificate, member.NodeRef)
	}
	return public, nil
}

// ConfirmMemberKeyPin moves a pin that carries keyID and is not revoked to
// pinned-owner-confirmed; an already confirmed pin is returned unchanged. The
// caller holds LockMemberKeyPins.
func ConfirmMemberKeyPin(workspaceRoot, nodeRef, keyID string, now time.Time) (MemberKeyPin, error) {
	pin, err := ReadMemberKeyPin(workspaceRoot, nodeRef)
	if err != nil {
		return MemberKeyPin{}, err
	}
	if pin.State == MemberKeyRevoked || slices.Contains(pin.RevokedKeyIDs, keyID) {
		return MemberKeyPin{}, fmt.Errorf("%w: node %s", ErrMemberRevoked, nodeRef)
	}
	if pin.KeyID != keyID {
		return MemberKeyPin{}, fmt.Errorf("%w: node %s is pinned to key %s", ErrMemberKeyPinned, nodeRef, pin.KeyID)
	}
	if pin.State == MemberKeyPinnedOwnerConfirmed {
		return pin, nil
	}
	pin.State, pin.ChangedAt = MemberKeyPinnedOwnerConfirmed, pinTime(now)
	return pin, persistMemberKeyPin(workspaceRoot, pin)
}

func memberKeyPinPath(nodeRef string) (string, error) {
	if !memberRefPattern.MatchString(nodeRef) {
		return "", fmt.Errorf("member node reference %q is not one StackSpec node ID", nodeRef)
	}
	return MemberKeyPinsRoot + "/" + nodeRef + ".json", nil
}

func pinTime(now time.Time) time.Time {
	return now.UTC().Truncate(time.Second)
}

// ValidMemberRef reports whether ref is one StackSpec node or Site ID: a
// single path segment that can name a file only inside its directory.
func ValidMemberRef(ref string) bool {
	return memberRefPattern.MatchString(ref)
}

// ValidMemberKeyID reports whether keyID has the member evidence key ID form.
func ValidMemberKeyID(keyID string) bool {
	return memberKeyIDPattern.MatchString(keyID)
}

// loadMemberKeyPin reads one pin through the confined workspace root. The
// file must be a plain regular file private to its owner (mode 0600), decode
// strictly with every field present, hold a consistent state and name the
// node it is filed under.
func loadMemberKeyPin(workspaceRoot, nodeRef string) (MemberKeyPin, bool, error) {
	relative, err := memberKeyPinPath(nodeRef)
	if err != nil {
		return MemberKeyPin{}, false, err
	}
	raw, found, err := readFleetPrivateRecord(workspaceRoot, relative, "member key pin of node "+nodeRef)
	if err != nil || !found {
		return MemberKeyPin{}, false, err
	}
	var pin MemberKeyPin
	if err := decodeStrictBounded(raw, &pin, "member key pin"); err != nil {
		return MemberKeyPin{}, false, err
	}
	// A null or missing revokedKeyIds would read as "nothing revoked"; the
	// writer always writes the list, so its absence is a damaged pin.
	if pin.RevokedKeyIDs == nil {
		return MemberKeyPin{}, false, fmt.Errorf("member key pin of node %s has no revoked keys list", nodeRef)
	}
	if err := pin.validate(); err != nil {
		return MemberKeyPin{}, false, fmt.Errorf("member key pin of node %s: %w", nodeRef, err)
	}
	if pin.Member.NodeRef != nodeRef {
		return MemberKeyPin{}, false, fmt.Errorf("member key pin filed as node %s names node %s", nodeRef, pin.Member.NodeRef)
	}
	return pin, true, nil
}

// readFleetPrivateRecord reads one record Home wrote with
// writeFleetPrivateRecord, through the confined workspace root: it must be a
// plain regular file of mode 0600, private to its owner, and at most
// MaxEvidenceKeyBytes. found is false only when the file does not exist.
func readFleetPrivateRecord(workspaceRoot, relative, label string) ([]byte, bool, error) {
	root, err := confinedfs.Open(workspaceRoot)
	if err != nil {
		return nil, false, err
	}
	defer func() { _ = root.Close() }()
	transaction, err := root.BeginTransaction()
	if err != nil {
		return nil, false, err
	}
	defer func() { _ = transaction.Close() }()
	exists, _, err := transaction.Exists(relative)
	if err != nil {
		return nil, false, fmt.Errorf("%s: %w", label, err)
	}
	if !exists {
		return nil, false, nil
	}
	raw, info, err := transaction.ReadStableBounded(relative, MaxEvidenceKeyBytes)
	if err != nil {
		return nil, false, fmt.Errorf("read %s: %w", label, err)
	}
	if !info.Mode().IsRegular() || info.Mode().Perm() != 0o600 {
		return nil, false, fmt.Errorf("%s has mode %s, want 0600", label, info.Mode())
	}
	if err := backupcustody.RequirePrivatePath(filepath.Join(workspaceRoot, filepath.FromSlash(relative)), false); err != nil {
		return nil, false, fmt.Errorf("%s: %w", label, err)
	}
	return raw, true, nil
}

func (p MemberKeyPin) validate() error {
	if p.Schema != MemberKeyPinSchema {
		return errors.New("unsupported member key pin schema")
	}
	if p.StackID == "" || !memberRefPattern.MatchString(p.Member.SiteRef) || !memberRefPattern.MatchString(p.Member.NodeRef) ||
		!memberKeyIDPattern.MatchString(p.KeyID) || p.ChangedAt.IsZero() || p.ChangedAt.Location() != time.UTC {
		return errors.New("member key pin is incomplete")
	}
	switch p.State {
	case MemberKeyPinnedFirstContact, MemberKeyPinnedOwnerConfirmed, MemberKeyRevoked:
	default:
		return fmt.Errorf("member key pin state %q is unknown", p.State)
	}
	for index, revoked := range p.RevokedKeyIDs {
		if !memberKeyIDPattern.MatchString(revoked) || (index > 0 && p.RevokedKeyIDs[index-1] >= revoked) {
			return errors.New("member key pin revoked keys are malformed, unsorted or repeated")
		}
	}
	if (p.State == MemberKeyRevoked) != slices.Contains(p.RevokedKeyIDs, p.KeyID) {
		return errors.New("member key pin state contradicts its revoked keys")
	}
	return nil
}

func persistMemberKeyPin(workspaceRoot string, pin MemberKeyPin) error {
	if pin.RevokedKeyIDs == nil {
		pin.RevokedKeyIDs = []string{}
	}
	if err := pin.validate(); err != nil {
		return err
	}
	relative, err := memberKeyPinPath(pin.Member.NodeRef)
	if err != nil {
		return err
	}
	var document bytes.Buffer
	encoder := json.NewEncoder(&document)
	encoder.SetIndent("", "  ")
	if err := encoder.Encode(pin); err != nil {
		return err
	}
	if err := writeFleetPrivateRecord(workspaceRoot, relative, document.Bytes()); err != nil {
		return fmt.Errorf("persist member key pin of node %s: %w", pin.Member.NodeRef, err)
	}
	return nil
}

// writeFleetPrivateRecord writes one owner-private (0600) record below the
// confined workspace root atomically: a synced temporary file renamed into
// place, in a 0700 parent.
func writeFleetPrivateRecord(workspaceRoot, relative string, data []byte) error {
	root, err := confinedfs.Open(workspaceRoot)
	if err != nil {
		return err
	}
	defer func() { _ = root.Close() }()
	transaction, err := root.BeginTransaction()
	if err != nil {
		return err
	}
	defer func() { _ = transaction.Close() }()
	parent := path.Dir(relative)
	if err := transaction.MkdirAll(parent, 0o700); err != nil {
		return err
	}
	if err := backupcustody.ProtectPrivatePath(filepath.Join(workspaceRoot, filepath.FromSlash(parent)), true); err != nil {
		return err
	}
	view, err := root.View(".")
	if err != nil {
		return err
	}
	result, err := view.WriteAtomic0600(relative, data)
	if err != nil {
		return err
	}
	if !result.Installed || !result.FileSynced {
		return fmt.Errorf("atomic write of %s returned incomplete durability evidence", relative)
	}
	absolute := filepath.Join(workspaceRoot, filepath.FromSlash(relative))
	if err := backupcustody.ProtectPrivatePath(absolute, false); err != nil {
		return err
	}
	if err := backupcustody.RequirePrivatePath(absolute, false); err != nil {
		return err
	}
	return root.VerifyPathIdentity()
}
