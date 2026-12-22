package identity

import (
	"bytes"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/subtle"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"time"

	"github.com/go-jose/go-jose/v4"
	"github.com/kombifyio/stackkits/internal/fleetmember"
	"github.com/kombifyio/stackkits/internal/localevidence"
	"github.com/kombifyio/stackkits/internal/resolvedplan"
)

// The Cloud member's own side of its identity join (brief I1). Its request and
// its new state-read key wait together in host custody, which the core's
// container does not see, until Home's answer to exactly this request is
// installed. The installed trust lies in verification custody, which that
// container writes to, so the member also keeps a record it signed with its
// member key: a trust that is not the recorded one, or older, is not this
// member's trust.
const (
	homeMemberJoinPendingPath = homeJoinDir + "/member-request.json"
	homeMemberJoinRecordPath  = homeJoinDir + "/member-joined-core.json"
	// homeMemberJoinWithdrawnPath remembers that Apply removed an invalid
	// trust, so the loss of the sign-in stays visible until this server is
	// joined again or left.
	homeMemberJoinWithdrawnPath = homeJoinDir + "/member-trust-withdrawn.json"

	homeMemberJoinPendingSchema = "stackkit.member-join-pending/v1"
	homeMemberJoinRecordSchema  = "stackkit.member-joined-core/v1"
	homeMemberWithdrawnSchema   = "stackkit.member-trust-withdrawn/v1"

	// homeMemberJoinRequestReuse is how long the same request is handed out
	// again: Home accepts it for homeJoinRequestMaxAge, and its approval waits
	// for a person.
	homeMemberJoinRequestReuse = homeJoinRequestMaxAge - time.Hour
)

// Refusals of the Cloud commands. Each Error text starts with its stable code.
var (
	ErrMemberJoinUncertified = errors.New("member_join_uncertified: this server holds no valid Home certificate for its member key; run fleet join and import Home's certificate first")
	ErrMemberJoinTrust       = errors.New("member_join_install: the trust bundle is not Home's answer to this server's pending identity join request")
	// ErrHomeMemberTrustInvalid is an installed trust that this member did not
	// install or that is not for it. An error of reading it is not one.
	ErrHomeMemberTrustInvalid = errors.New("member_identity_invalid: this server holds a trust that is damaged or not its own from its Home")
)

// homeMemberJoinPending is the request exactly as it was handed out, beside
// the private half of the state-read key it asks Home to approve.
type homeMemberJoinPending struct {
	Schema       string `json:"schema"`
	Request      string `json:"request"`
	StateReadKey string `json:"stateReadKey"`
}

// homeMemberJoinRecord is the member's signed note of the trust it installed.
type homeMemberJoinRecord struct {
	Schema              string                                `json:"schema"`
	StackID             string                                `json:"stackId"`
	Member              fleetmember.MemberRef                 `json:"member"`
	MemberKeyID         string                                `json:"memberKeyId"`
	HomeOwnerRef        string                                `json:"homeOwnerRef"`
	HomeKeyID           string                                `json:"homeKeyId"`
	ClientKeyThumbprint string                                `json:"clientKeyThumbprint"`
	TrustIssuedAt       time.Time                             `json:"trustIssuedAt"`
	Signature           localevidence.MemberEvidenceSignature `json:"signature"`
}

func (r homeMemberJoinRecord) signingBytes() ([]byte, error) {
	r.Signature = localevidence.MemberEvidenceSignature{}
	return resolvedplan.CanonicalJSON(r)
}

// HomeMemberJoinPrepared is a member's pending request: the exact bytes to
// carry to Home and the code the person compares there.
type HomeMemberJoinPrepared struct {
	Request HomeMemberJoinRequest
	Raw     []byte
	Code    string
	// Repeated is true when an earlier request is still the pending one.
	Repeated bool
}

// PrepareHomeMemberJoin runs on a certified Cloud member. It returns the
// pending request while Home still accepts it, byte for byte, so a repeated
// command does not invalidate the approval in progress; otherwise it makes a
// new state-read key and request. It changes nothing about an installed trust.
func PrepareHomeMemberJoin(root string, now time.Time) (HomeMemberJoinPrepared, error) {
	now = now.UTC()
	evidence, err := fleetmember.LoadMemberEvidence(root, now)
	if fleetmember.IsNotMember(err) {
		return HomeMemberJoinPrepared{}, fmt.Errorf("%w: this workspace holds no fleet member custody", ErrMemberJoinUncertified)
	}
	if err != nil {
		return HomeMemberJoinPrepared{}, fmt.Errorf("%w: %w", ErrMemberJoinUncertified, err)
	}
	release, err := localevidence.AcquireCustodyLock(root, homeMemberJoinPendingPath, homeJoinedServersLockAttempts)
	if err != nil {
		return HomeMemberJoinPrepared{}, err
	}
	defer release()
	member := fleetmember.MemberRef{SiteRef: evidence.Custody.Binding.SiteRef, NodeRef: evidence.Custody.Binding.NodeRef}
	pending, _, err := loadHomeMemberJoinPending(root)
	switch {
	case err == nil:
		age := now.Sub(pending.Request.RequestedAt)
		if age >= 0 && age < homeMemberJoinRequestReuse && pending.Request.StackID == evidence.Custody.StackID &&
			pending.Request.Member == member && pending.Request.MemberKeyID == evidence.Key.KeyID {
			pending.Repeated = true
			return pending, nil
		}
	case !errors.Is(err, fs.ErrNotExist) && !errors.Is(err, ErrMemberJoinRequest):
		return HomeMemberJoinPrepared{}, err
	}
	public, private, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return HomeMemberJoinPrepared{}, err
	}
	thumbprint, err := homeKeyThumbprint(public)
	if err != nil {
		return HomeMemberJoinPrepared{}, err
	}
	first, err := homeRandomID()
	if err != nil {
		return HomeMemberJoinPrepared{}, err
	}
	second, err := homeRandomID()
	if err != nil {
		return HomeMemberJoinPrepared{}, err
	}
	request := HomeMemberJoinRequest{
		Schema: HomeMemberJoinRequestSchema, StackID: evidence.Custody.StackID, Member: member, MemberKeyID: evidence.Key.KeyID,
		ClientKey:   jose.JSONWebKey{Key: public, KeyID: thumbprint, Algorithm: string(jose.EdDSA), Use: "sig"},
		RequestedAt: now.Truncate(time.Second), Nonce: first + second,
	}
	signing, err := request.SigningBytes()
	if err != nil {
		return HomeMemberJoinPrepared{}, err
	}
	if request.Signature, err = localevidence.SignMemberJoinRequest(evidence.Key, signing); err != nil {
		return HomeMemberJoinPrepared{}, err
	}
	raw, err := json.MarshalIndent(request, "", "  ")
	if err != nil {
		return HomeMemberJoinPrepared{}, err
	}
	raw = append(raw, '\n')
	if _, err := ParseHomeMemberJoinRequest(raw); err != nil {
		return HomeMemberJoinPrepared{}, err
	}
	der, err := x509.MarshalPKCS8PrivateKey(private)
	if err != nil {
		return HomeMemberJoinPrepared{}, err
	}
	file, err := json.Marshal(homeMemberJoinPending{
		Schema: homeMemberJoinPendingSchema, Request: base64.RawStdEncoding.EncodeToString(raw), StateReadKey: base64.RawStdEncoding.EncodeToString(der),
	})
	if err != nil {
		return HomeMemberJoinPrepared{}, err
	}
	if err := writeHomePrivate(root, homeMemberJoinPendingPath, file, false); err != nil {
		return HomeMemberJoinPrepared{}, err
	}
	return HomeMemberJoinPrepared{Request: request, Raw: raw, Code: MemberKeyRequestCode(raw)}, nil
}

// loadHomeMemberJoinPending reads the pending request and its state-read key.
// A damaged file is ErrMemberJoinRequest, a missing one fs.ErrNotExist.
func loadHomeMemberJoinPending(root string) (HomeMemberJoinPrepared, ed25519.PrivateKey, error) {
	content, err := readHomePrivate(root, homeMemberJoinPendingPath, 2*homeJoinMaxBytes)
	if errors.Is(err, errHomePrivateTooLarge) {
		return HomeMemberJoinPrepared{}, nil, ErrMemberJoinRequest
	}
	if err != nil {
		return HomeMemberJoinPrepared{}, nil, err
	}
	var file homeMemberJoinPending
	if decodeHomeJoinStrict(content, &file) != nil || file.Schema != homeMemberJoinPendingSchema {
		return HomeMemberJoinPrepared{}, nil, ErrMemberJoinRequest
	}
	raw, rawErr := base64.RawStdEncoding.Strict().DecodeString(file.Request)
	der, keyErr := base64.RawStdEncoding.Strict().DecodeString(file.StateReadKey)
	if rawErr != nil || keyErr != nil {
		return HomeMemberJoinPrepared{}, nil, ErrMemberJoinRequest
	}
	request, err := ParseHomeMemberJoinRequest(raw)
	if err != nil {
		return HomeMemberJoinPrepared{}, nil, err
	}
	key, err := x509.ParsePKCS8PrivateKey(der)
	private, ok := key.(ed25519.PrivateKey)
	if err != nil || !ok || !request.ClientKey.Key.(ed25519.PublicKey).Equal(private.Public()) {
		return HomeMemberJoinPrepared{}, nil, ErrMemberJoinRequest
	}
	return HomeMemberJoinPrepared{Request: request, Raw: raw, Code: MemberKeyRequestCode(raw)}, private, nil
}

// InstallHomeMemberJoin runs on the Cloud member. It installs a bundle only
// when the Home key the fleet custody pinned signed it as the answer to
// exactly the pending request. The record is written before the trust, so an
// interruption leaves either a waiting member or an install that a repeated
// command completes. Installing the installed trust again is a success and
// reported as such.
func InstallHomeMemberJoin(root string, bundle HomeTrustBundle, now time.Time) (already bool, err error) {
	now = now.UTC()
	refuse := func(reason string) error { return fmt.Errorf("%w: %s", ErrMemberJoinTrust, reason) }
	custody, err := fleetmember.LoadCustody(root)
	if fleetmember.IsNotMember(err) {
		return false, refuse("this workspace holds no fleet member custody")
	}
	if err != nil {
		return false, err
	}
	if err := checkHomeMemberBundle(bundle, custody, now, refuse); err != nil {
		return false, err
	}
	key, err := localevidence.LoadMemberEvidenceKey(root)
	if err != nil {
		return false, err
	}
	release, err := lockHomeMemberJoin(root)
	if err != nil {
		return false, err
	}
	defer release()
	installed, err := loadHomeMemberTrust(root, custody)
	switch {
	case err == nil && sameHomeTrustBundle(installed, bundle):
		// A newer request may wait for its own approval by now; only the one
		// this trust answers is used up.
		pending, _, pendingErr := loadHomeMemberJoinPending(root)
		if pendingErr == nil && pending.Request.Nonce == bundle.RequestNonce {
			return true, finishHomeMemberInstall(root)
		}
		return true, removeHomeMemberFiles(root, homeMemberJoinWithdrawnPath)
	case err != nil && !errors.Is(err, fs.ErrNotExist) && !errors.Is(err, ErrHomeMemberTrustInvalid):
		return false, err
	}
	pending, private, err := loadHomeMemberJoinPending(root)
	if errors.Is(err, fs.ErrNotExist) || errors.Is(err, ErrMemberJoinRequest) {
		return false, refuse("this server has no pending request; run 'stackkit identity join request --member' and have it approved at Home")
	}
	if err != nil {
		return false, err
	}
	request := pending.Request
	if subtle.ConstantTimeCompare([]byte(bundle.RequestNonce), []byte(request.Nonce)) != 1 || bundle.ClientKeyThumbprint != request.ClientKey.KeyID {
		return false, refuse("it answers another request; approve the pending request " + pending.Code + " at Home")
	}
	if request.StackID != custody.StackID || request.MemberKeyID != key.KeyID {
		return false, refuse("the pending request was signed by a member key this server no longer has; request again")
	}
	if err := writeHomeMemberJoinRecord(root, custody, key, bundle); err != nil {
		return false, err
	}
	if err := writeHomeJoinKey(root, homeJoinClientKeyPath, "state-read", private); err != nil {
		return false, err
	}
	raw, err := json.Marshal(bundle)
	if err != nil {
		return false, err
	}
	if err := writeHomePrivate(root, homeJoinedTrustPath, raw, false); err != nil {
		return false, err
	}
	invalidateHomeVerifier(root)
	return false, finishHomeMemberInstall(root)
}

// finishHomeMemberInstall uses up the pending request of an installed trust
// and the note of one that Apply withdrew before.
func finishHomeMemberInstall(root string) error {
	return removeHomeMemberFiles(root, homeMemberJoinPendingPath, homeMemberJoinWithdrawnPath)
}

// removeHomeMemberFiles removes files in this order; a missing one is fine.
func removeHomeMemberFiles(root string, paths ...string) error {
	for _, path := range paths {
		if err := removeHomePrivate(root, path); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
	}
	return nil
}

// lockHomeMemberJoin holds the pending request, then the installed trust, so
// a request, an install, a renewal and a withdrawal never interleave.
func lockHomeMemberJoin(root string) (func(), error) {
	releasePending, err := localevidence.AcquireCustodyLock(root, homeMemberJoinPendingPath, homeJoinedServersLockAttempts)
	if err != nil {
		return nil, err
	}
	releaseTrust, err := localevidence.AcquireCustodyLock(root, homeJoinedTrustPath, homeJoinedServersLockAttempts)
	if err != nil {
		releasePending()
		return nil, err
	}
	return func() {
		releaseTrust()
		releasePending()
	}, nil
}

func sameHomeTrustBundle(a, b HomeTrustBundle) bool {
	left, leftErr := json.Marshal(a)
	right, rightErr := json.Marshal(b)
	return leftErr == nil && rightErr == nil && bytes.Equal(left, right)
}

func writeHomeMemberJoinRecord(root string, custody fleetmember.Custody, key localevidence.MemberEvidenceKey, bundle HomeTrustBundle) error {
	record := homeMemberJoinRecord{
		Schema: homeMemberJoinRecordSchema, StackID: custody.StackID,
		Member:      fleetmember.MemberRef{SiteRef: custody.Binding.SiteRef, NodeRef: custody.Binding.NodeRef},
		MemberKeyID: key.KeyID, HomeOwnerRef: custody.Verifier.OwnerRef, HomeKeyID: custody.Verifier.KeyID,
		ClientKeyThumbprint: bundle.ClientKeyThumbprint, TrustIssuedAt: bundle.IssuedAt.UTC(),
	}
	signing, err := record.signingBytes()
	if err != nil {
		return err
	}
	if record.Signature, err = localevidence.SignMemberJoinedCore(key, signing); err != nil {
		return err
	}
	raw, err := json.Marshal(record)
	if err != nil {
		return err
	}
	return writeHomePrivate(root, homeMemberJoinRecordPath, raw, false)
}

// loadHomeMemberTrust is the installed trust of a member after every check
// that does not depend on the time: signed by the pinned Home key, for this
// member, and the one this member recorded, or a newer one for the same
// state-read key. A trust that fails one is ErrHomeMemberTrustInvalid, a
// missing one fs.ErrNotExist, and an error of reading stays that error.
//
//nolint:gocyclo // One ordered list of independent refusals.
func loadHomeMemberTrust(root string, custody fleetmember.Custody) (HomeTrustBundle, error) {
	invalid := func(reason string) (HomeTrustBundle, error) {
		return HomeTrustBundle{}, fmt.Errorf("%w: %s", ErrHomeMemberTrustInvalid, reason)
	}
	bundle, err := LoadHomeJoinedTrust(root)
	if errors.Is(err, ErrHomeJoinRefused) {
		return invalid("it is damaged")
	}
	if err != nil {
		return HomeTrustBundle{}, err
	}
	if !signedByPinnedHome(bundle, custody) {
		return invalid("the pinned Home key did not sign it")
	}
	if !namesMember(bundle, custody) || bundle.IntermediateCertificatePEM != "" {
		return invalid("it names another server")
	}
	raw, err := readHomePrivate(root, homeMemberJoinRecordPath, homeJoinMaxBytes)
	if errors.Is(err, fs.ErrNotExist) {
		return invalid("this server has no record of installing it")
	}
	if errors.Is(err, errHomePrivateTooLarge) {
		return invalid("this server's record of it is damaged")
	}
	if err != nil {
		return HomeTrustBundle{}, err
	}
	var record homeMemberJoinRecord
	if decodeHomeJoinStrict(raw, &record) != nil || record.Schema != homeMemberJoinRecordSchema {
		return invalid("this server's record of it is damaged")
	}
	key, err := localevidence.LoadMemberEvidenceKey(root)
	if err != nil {
		return HomeTrustBundle{}, err
	}
	signing, err := record.signingBytes()
	if err != nil || record.MemberKeyID != key.KeyID || localevidence.VerifyMemberJoinedCore(signing, record.Signature, key.Public()) != nil {
		return invalid("this server's current member key did not sign the record of it")
	}
	if record.StackID != custody.StackID || record.Member != (fleetmember.MemberRef{SiteRef: custody.Binding.SiteRef, NodeRef: custody.Binding.NodeRef}) ||
		record.HomeOwnerRef != custody.Verifier.OwnerRef || record.HomeKeyID != custody.Verifier.KeyID ||
		record.ClientKeyThumbprint != bundle.ClientKeyThumbprint {
		return invalid("this server recorded another trust")
	}
	if bundle.IssuedAt.Before(record.TrustIssuedAt) {
		return invalid("it is older than the one this server installed last")
	}
	if _, err := readHomePrivate(root, homeJoinClientKeyPath, 8<<10); errors.Is(err, fs.ErrNotExist) {
		return invalid("its state-read key is missing")
	} else if errors.Is(err, errHomePrivateTooLarge) {
		return invalid("its state-read key is damaged")
	} else if err != nil {
		return HomeTrustBundle{}, err
	}
	client, err := loadHomeJoinKey(root, homeJoinClientKeyPath, "state-read")
	private, ok := client.(ed25519.PrivateKey)
	if err != nil || !ok {
		return invalid("its state-read key is damaged")
	}
	if thumbprint, err := homeKeyThumbprint(private.Public().(ed25519.PublicKey)); err != nil || thumbprint != bundle.ClientKeyThumbprint {
		return invalid("the state-read key here is another one")
	}
	return bundle, nil
}

// homeMemberWithdrawn is the note of a trust that Apply removed.
type homeMemberWithdrawn struct {
	Schema string    `json:"schema"`
	Reason string    `json:"reason"`
	At     time.Time `json:"at"`
}

// WithdrawInvalidHomeMemberTrust is what Apply does about the installed trust
// of a member: a trust that is not this member's is removed, so nobody is let
// in by it, and noted for Verify and `identity join status`. Every other state
// admits only whom Home vouches for and stays untouched, a missing, expired or
// not yet valid trust included.
func WithdrawInvalidHomeMemberTrust(root string, custody fleetmember.Custody, now time.Time) error {
	release, err := lockHomeMemberJoin(root)
	if err != nil {
		return err
	}
	defer release()
	_, err = loadHomeMemberTrust(root, custody)
	switch {
	case err == nil, errors.Is(err, fs.ErrNotExist):
		return nil
	case !errors.Is(err, ErrHomeMemberTrustInvalid):
		return err
	}
	note, noteErr := json.Marshal(homeMemberWithdrawn{Schema: homeMemberWithdrawnSchema, Reason: err.Error(), At: now.UTC()})
	if noteErr != nil {
		return noteErr
	}
	// The note is written first: an interruption leaves an invalid trust that
	// the next Apply removes, never a removal nobody hears of.
	if err := writeHomePrivate(root, homeMemberJoinWithdrawnPath, note, false); err != nil {
		return err
	}
	return removeHomeMemberTrust(root)
}

// removeHomeMemberTrust removes the installed trust first, then what only
// served it. The pending request stays: it answers for itself.
func removeHomeMemberTrust(root string) error {
	defer invalidateHomeVerifier(root)
	return removeHomeMemberFiles(root, homeJoinedTrustPath, homeJoinedStateFile, homeJoinedStateReadPath, homeAccountGroupsPath, homeJoinClientKeyPath, homeMemberJoinRecordPath)
}

// leaveHomeMemberJoin is `identity join leave` on a member: no trust, no
// pending request, and a request approved later cannot be installed.
func leaveHomeMemberJoin(root string) error {
	release, err := lockHomeMemberJoin(root)
	if err != nil {
		return err
	}
	defer release()
	if err := removeHomeMemberTrust(root); err != nil {
		return err
	}
	return finishHomeMemberInstall(root)
}

// The member's sign-in from Home as Verify and `identity join status` report
// it. Only joined opens sessions.
const (
	HomeMemberIdentityWaiting = "waiting-for-home-confirmation"
	HomeMemberIdentityJoined  = "joined"
	HomeMemberIdentityStale   = "home-state-stale"
	HomeMemberIdentityExpired = "expired"
	HomeMemberIdentityInvalid = "invalid"
)

// HomeMemberIdentity is the state of a member's identity join. Code and
// Message are set for every state that a person has to act on.
type HomeMemberIdentity struct {
	Status      string     `json:"status"`
	RequestCode string     `json:"requestCode,omitempty"`
	RequestedAt *time.Time `json:"requestedAt,omitempty"`
	Hostnames   []string   `json:"hostnames,omitempty"`
	ExpiresAt   *time.Time `json:"expiresAt,omitempty"`
	StateAt     *time.Time `json:"stateAt,omitempty"`
	Code        string     `json:"code,omitempty"`
	Message     string     `json:"message,omitempty"`
}

func (identity HomeMemberIdentity) failed(status, code, message string) HomeMemberIdentity {
	identity.Status, identity.Code, identity.Message = status, code, code+": "+message
	return identity
}

// LoadHomeMemberIdentity evaluates the member's identity join at now. It
// changes nothing. A pending request is reported beside the state.
func LoadHomeMemberIdentity(root string, custody fleetmember.Custody, now time.Time) HomeMemberIdentity {
	var result HomeMemberIdentity
	if pending, _, err := loadHomeMemberJoinPending(root); err == nil {
		at := pending.Request.RequestedAt
		result.RequestCode, result.RequestedAt = pending.Code, &at
	}
	bundle, err := loadHomeMemberTrust(root, custody)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		if _, err := readHomePrivate(root, homeMemberJoinWithdrawnPath, homeJoinMaxBytes); !errors.Is(err, fs.ErrNotExist) {
			return result.failed(HomeMemberIdentityInvalid, "member_identity_invalid", "this server held a trust that was damaged or not its own from its Home; it was removed and nobody signs in here until this server is joined again")
		}
		result.Status = HomeMemberIdentityWaiting
		return result
	case errors.Is(err, ErrHomeMemberTrustInvalid):
		return result.failed(HomeMemberIdentityInvalid, "member_identity_invalid", "this server holds a trust that is damaged or not its own from its Home; join it again")
	case err != nil:
		return result.failed(HomeMemberIdentityInvalid, "member_identity_unreadable", "this server's trust from Home cannot be read: "+err.Error())
	}
	status := homeJoinedStatus(root, bundle, now)
	expires := status.ExpiresAt.UTC()
	result.Hostnames, result.ExpiresAt, result.StateAt = status.Hostnames, &expires, status.StateAt
	switch {
	case bundle.IssuedAt.After(now.Add(HomeClockLeeway)):
		return result.failed(HomeMemberIdentityStale, "member_identity_clock", "Home issued this server's trust later than this server's clock says it is; set the clock of this server, or of Home if that one is wrong")
	case !now.Before(status.ExpiresAt):
		return result.failed(HomeMemberIdentityExpired, "member_identity_expired", "the trust from Home has expired and this server refuses every sign-in; renew it at Home")
	case status.Current:
		result.Status = HomeMemberIdentityJoined
		return result
	}
	switch loadHomeJoinedStateRead(root, bundle, now) {
	case homeJoinedStateReadRefused:
		return result.failed(HomeMemberIdentityStale, "member_identity_refused", "Home no longer accepts this server: it was removed or revoked there, or its confirmation expired; no new session opens here")
	case homeJoinedStateReadClock:
		return result.failed(HomeMemberIdentityStale, "member_identity_clock", "the clocks of this server and of Home differ too much, so no new session opens here; set the wrong one")
	case homeJoinedStateReadUnverified:
		return result.failed(HomeMemberIdentityStale, "member_identity_unverified", "Home's answer does not match this server's trust; renew the trust at Home")
	default:
		return result.failed(HomeMemberIdentityStale, "member_identity_stale", "this server has no recent sign-in state from Home and opens no new session until Home answers again")
	}
}

// HomeMemberStateRead reports whether the core of this member has read Home's
// state under exactly the trust issued at issuedAt, and how its last read
// ended ("" before the first).
func HomeMemberStateRead(root string, issuedAt time.Time) (current bool, outcome string) {
	read, err := readHomeJoinedStateRead(root)
	if err != nil || !read.TrustIssuedAt.Equal(issuedAt) {
		return false, ""
	}
	return read.Outcome == homeJoinedStateReadCurrent, read.Outcome
}

// RequireHomeSignInOnly proves that this Cloud member signs nobody in on its
// own authority: it holds no device credential issuer and no device registry,
// which only Home has. One that is there and cannot be read counts as held:
// the core's own server writes that directory and might read it.
func RequireHomeSignInOnly(root string) error {
	refused := errors.New("member_identity_authority: this Cloud server holds a device credential issuer or device registry of its own; only Home signs people in")
	if _, err := readHomePrivate(root, homeDeviceIssuerPath, homeDeviceIssuerMaxBytes); !errors.Is(err, fs.ErrNotExist) {
		return errors.Join(refused, err)
	}
	registry, err := loadHomeDeviceRegistry(root)
	if err != nil && !errors.Is(err, fs.ErrNotExist) || len(registry.Devices) > 0 {
		return errors.Join(refused, err)
	}
	return nil
}

// RequireHomeAuthority proves that this node is the homelab's identity
// Authority and that no trust of another one is installed here, so sign-in
// facts only leave Home and never arrive.
func RequireHomeAuthority(root string) error {
	if homeJoined(root) {
		return errors.New("home_identity_direction: this Home joined another Authority itself; run 'stackkit identity join leave' first")
	}
	if _, err := homeAuthority(root); err != nil {
		return fmt.Errorf("home_identity_direction: this server is not the homelab's identity Authority: %w", err)
	}
	return nil
}
