package identity

// Owner recovery at the Authority (homelab identity target §9, §12, §14.9).
//
// The Owner holds two recovery secrets, each shown exactly once at setup and
// never stored by StackKits:
//
//   - the recovery key, an age hybrid (ML-KEM-768 + X25519) identity that
//     decrypts the recovery set (bundle.go). The Authority keeps only its
//     public recipient, so it can write new sets but can never read one;
//   - the recovery code, a single-use code that lets the Owner register a new
//     passkey: at the local console at once, or from an enrolled Owner device
//     after 24 hours with a notice to every Owner device, any of which (or the
//     console) can cancel the request in between.
//
// The break-glass bundle is the encrypted recovery set; there is no
// break-glass account and no long-lived Pocket ID setup token. A redeemed code
// yields one short-lived Pocket ID one-time link for the bound Owner subject.

import (
	"context"
	"crypto/rand"
	"encoding/base32"
	"encoding/base64"
	"errors"
	"io/fs"
	"strings"
	"time"

	"filippo.io/age"
	stackcrypto "github.com/kombifyio/stackkits/internal/crypto"
	"github.com/kombifyio/stackkits/internal/localevidence"
)

const (
	RecoveryRequestPath  = "/api/v1/identity/recovery/request"
	RecoveryCompletePath = "/api/v1/identity/recovery/complete"
	RecoveryCancelPath   = "/api/v1/identity/recovery/cancel"
	RecoveryNoticesPath  = "/api/v1/identity/recovery/notices"
	// RecoveryDeviceNoticesPath lets an enrolled Owner device fetch the
	// notices addressed to it with a DPoP proof (GET), until push delivery
	// (Companion Feed, Hub Web Push) carries them.
	RecoveryDeviceNoticesPath = "/api/v1/identity/recovery/device-notices"

	// RecoveryDeviceDelay is how long a recovery started from an enrolled
	// Owner device waits, with notices to every Owner device, before its code
	// registers a new passkey. It is not a caller choice.
	RecoveryDeviceDelay = 24 * time.Hour
	// RecoveryRequestWindow is how long a pending device recovery stays
	// completable once it became eligible.
	RecoveryRequestWindow = 72 * time.Hour
	// RecoveryPasskeyLinkLifetime bounds the Pocket ID one-time link a
	// redeemed recovery code yields.
	// Pocket ID issues a six-character typed login code for a lifetime of
	// 15 minutes or less, which its one-time link page does not redeem, so the
	// link lives 20 minutes and carries a full token.
	RecoveryPasskeyLinkLifetime = 20 * time.Minute
	// recoveryCompleteLimit is how often one device recovery yields a link: once,
	// and again when the answer was lost on the way.
	recoveryCompleteLimit = 3

	// Notice kinds; each notice lists the Owner devices it is addressed to.
	RecoveryNoticeRequested    = "recovery-requested"
	RecoveryNoticeCompleted    = "recovery-completed"
	RecoveryNoticeCancelled    = "recovery-cancelled"
	RecoveryNoticeRedeemed     = "recovery-redeemed-at-console"
	RecoveryNoticeCodeRejected = "recovery-code-rejected"
	RecoveryNoticeCodeRotated  = "recovery-code-rotated"
	RecoveryNoticeRotated      = "recovery-rotated"
	RecoveryNoticeRestored     = "recovery-restored"
	// RecoveryNoticePublicCertificateRenewalFailing tells the Owner devices
	// that the public-names certificate expires within 14 days because its
	// renewals keep failing (kombify-StackKits-igti.15); one per certificate.
	RecoveryNoticePublicCertificateRenewalFailing = "public-certificate-renewal-failing"

	recoveryStatePath   = ".stackkit/custody/recovery/state.json"
	recoveryStateSchema = "stackkit.identity-recovery-state/v1"
	// The secret-free notice projection in the verification custody.
	recoveryNoticesProjectionPath   = ".stackkit/custody/home-verifier/recovery-notices.json"
	recoveryNoticesProjectionSchema = "stackkit.identity-recovery-notices/v1"
	recoveryStateMaxBytes           = 512 << 10
	recoveryNoticeLimit             = 256
	recoveryCodeBytes               = 15 // 120 bits, 24 base32 characters
	recoveryCodeGroup               = 4
	// A device may present at most this many wrong codes per hour; the local
	// console is never throttled.
	recoveryDeviceFailureLimit  = 5
	recoveryDeviceFailureWindow = time.Hour
	recoveryMaxBodyBytes        = 4 << 10
)

var (
	ErrRecoveryNotConfigured = errors.New("identity: recovery is not set up on this Authority; run `stackkit break-glass setup --owner-approve`")
	ErrRecoveryConfigured    = errors.New("identity: recovery is already set up; replace it with `stackkit break-glass setup --rotate --owner-approve`")
	// ErrRecoveryDenied is the one answer to a wrong, consumed or throttled
	// code and to a refused device proof, so a refusal reveals no reason.
	ErrRecoveryDenied  = errors.New("identity: recovery code or Owner device proof refused")
	ErrRecoveryNotYet  = errors.New("identity: a device recovery becomes eligible 24 hours after it was requested")
	ErrRecoveryPending = errors.New("identity: another Owner device recovery is pending; cancel it first")
	// ErrRecoveryCancelUsed refuses a device's second cancellation of another
	// device's recovery under one recovery code.
	ErrRecoveryCancelUsed = errors.New("identity: this device already cancelled a recovery; remove the other device, or replace the recovery code with `stackkit break-glass code`")
	// ErrRecoverySetupReplaced refuses a confirmation of a key and code that a
	// later setup replaced: whoever confirms holds secrets that recover nothing.
	ErrRecoverySetupReplaced = errors.New("identity: this recovery key and code were replaced by a later setup")

	// ErrRecoveryConfirmationRequired refuses to confirm a setup made for a
	// browser without the token only that browser could read.
	ErrRecoveryConfirmationRequired = errors.New("identity: this recovery was set up in the Homelab app and is confirmed there; to use the terminal instead, run `stackkit break-glass setup --owner-approve`")
	// ErrRecoveryAttemptUsed refuses a sealed setup request that arrived again.
	ErrRecoveryAttemptUsed = errors.New("identity: this setup request was used before; start a new one")

	recoveryCodeEncoding = base32.StdEncoding.WithPadding(base32.NoPadding)
)

// RecoverySecrets are shown to the Owner once and never persisted.
type RecoverySecrets struct {
	// RecoveryKey decrypts every recovery set ("AGE-SECRET-KEY-PQ-1...").
	RecoveryKey string `json:"recoveryKey"`
	// RecoveryCode registers a new Owner passkey once.
	RecoveryCode string `json:"recoveryCode"`
	// Recipient is the public half the Authority keeps to write sets.
	Recipient string `json:"recipient"`
}

// RecoveryRequest is a pending recovery started from an enrolled Owner device.
type RecoveryRequest struct {
	ID          string    `json:"id"`
	Device      string    `json:"device"`
	Account     string    `json:"account"`
	RequestedAt time.Time `json:"requestedAt"`
	EligibleAt  time.Time `json:"eligibleAt"`
	ExpiresAt   time.Time `json:"expiresAt"`
}

// RecoveryNotice is one recovery event addressed to the Owner devices that
// were enrolled when it happened. Delivery (Companion Feed, Hub Web Push,
// State Console) reads these records; they hold no secret.
type RecoveryNotice struct {
	ID         string     `json:"id"`
	Kind       string     `json:"kind"`
	Account    string     `json:"account"`
	Devices    []string   `json:"devices"`
	Origin     string     `json:"origin"`
	RequestID  string     `json:"requestId,omitempty"`
	EligibleAt *time.Time `json:"eligibleAt,omitempty"`
	ExpiresAt  *time.Time `json:"expiresAt,omitempty"`
	// CertificateExpiresAt is the expiry of the public-names certificate a
	// renewal-failing notice warns about.
	CertificateExpiresAt *time.Time `json:"certificateExpiresAt,omitempty"`
	CreatedAt            time.Time  `json:"createdAt"`
}

// RecoveryStatus is the secret-free recovery state of the Authority.
type RecoveryStatus struct {
	Configured   bool             `json:"configured"`
	Recipient    string           `json:"recipient,omitempty"`
	ConfiguredAt time.Time        `json:"configuredAt,omitzero"`
	CodeIssuedAt time.Time        `json:"codeIssuedAt,omitzero"`
	CodeConsumed bool             `json:"codeConsumed"`
	Pending      *RecoveryRequest `json:"pending,omitempty"`
	// SetWrittenAt and SetIdentityOrigin describe the last recovery set this
	// Authority wrote: a set binds the identity origin it was written under,
	// so after a domain move only a set of the new origin restores it.
	SetWrittenAt      time.Time `json:"setWrittenAt,omitzero"`
	SetIdentityOrigin string    `json:"setIdentityOrigin,omitempty"`
	// SetVerification says what was proven about that set after it was written
	// (RecoverySetReadBack or RecoverySetOpened); a set written by an earlier
	// StackKits has none. SetOffServerCopy is true once the bound backup target
	// accepted a copy of exactly that set.
	SetVerification  string `json:"setVerification,omitempty"`
	SetOffServerCopy bool   `json:"setOffServerCopy"`
	// SetupID names the current key and code without revealing them.
	SetupID string `json:"setupId,omitempty"`
	// AcknowledgementRequired is false only for a recovery set up before
	// StackKits asked the Owner to confirm the offline custody.
	AcknowledgementRequired bool      `json:"acknowledgementRequired"`
	AcknowledgedAt          time.Time `json:"acknowledgedAt,omitzero"`
	// AwaitsBrowser is true while a setup made for the Homelab app is not
	// confirmed: only the browser that opened it can confirm it.
	AwaitsBrowser bool `json:"awaitsBrowser,omitempty"`
	// NoticesUnpublished is true while the Owner devices do not see the latest
	// recovery notices; StackKits publishes them again on its own.
	NoticesUnpublished bool `json:"noticesUnpublished,omitempty"`
}

// RecoveryPasskeyLink is the Pocket ID one-time link a redeemed code yields.
type RecoveryPasskeyLink struct {
	URL       string    `json:"passkeyRegistrationUrl"`
	ExpiresAt time.Time `json:"expiresAt"`
}

// RecoveryPasskeyIssuer mints the one-time link for the bound Owner subject.
type RecoveryPasskeyIssuer func(ctx context.Context, subject string) (RecoveryPasskeyLink, error)

// RecoveryDeviceRequest is a recovery call by an enrolled Owner device: a DPoP
// proof by its registry key for the exact route, and the recovery code where
// the route takes one. No device credential is needed: the device may no
// longer pass a user verification once the passkey is gone.
type RecoveryDeviceRequest struct {
	Method string
	Proof  string
	Code   string
	// IDToken is the Owner's passkey sign-in that pins the proof's key
	// (RecoveryOwnerDevicePath only).
	IDToken string
	// LinkKey is the browser's one-time public key the registration link is
	// sealed to (RecoveryCompletePath only). The device proof names it
	// (RecoveryLinkProofID), so nobody on the way can put in their own.
	LinkKey string
}

// SetupRecovery creates the recovery key and code once and returns both for a
// single display; only the public recipient and a slow verifier of the code
// are stored. With rotate it replaces an existing key and code (the Owner
// lost one of them but still runs the Authority): every pending device
// recovery ends and sets written before stay readable only with the old key. A
// setup that waits for a browser's confirmation is replaced without rotate, as
// the browser itself may.
func SetupRecovery(root string, rotate bool, now time.Time) (RecoverySecrets, error) {
	return setupRecovery(root, now, "", func(state *recoveryState, exists bool) error {
		if exists && !rotate && !state.awaitsBrowser() {
			return ErrRecoveryConfigured
		}
		return nil
	})
}

// setupRecovery replaces the recovery key and code when admit allows it.
// confirmationDigest binds the confirmation of a sealed setup to its envelope.
func setupRecovery(root string, now time.Time, confirmationDigest string, admit func(state *recoveryState, exists bool) error) (RecoverySecrets, error) {
	now = now.UTC()
	if _, err := localevidence.LoadOwnerCustody(root); err != nil {
		return RecoverySecrets{}, err
	}
	var secrets RecoverySecrets
	err := updateRecoveryState(root, true, func(state *recoveryState, exists bool) error {
		if err := admit(state, exists); err != nil {
			return err
		}
		identity, err := age.GenerateHybridIdentity()
		if err != nil {
			return err
		}
		authKey, err := recoverySetAuthKey(identity)
		if err != nil {
			return err
		}
		code, record, err := newRecoveryCode(now)
		if err != nil {
			return err
		}
		secrets = RecoverySecrets{RecoveryKey: identity.String(), RecoveryCode: code, Recipient: identity.Recipient().String()}
		state.Recipient, state.ConfiguredAt, state.Code, state.SetAuthKey = secrets.Recipient, now, record, authKey
		state.DeviceFailures = nil
		// A set written under the replaced key no longer restores with the
		// new one: recovery is not ready again until the next written set.
		state.LastSet = nil
		state.AcknowledgementRequired, state.AcknowledgedAt, state.ConfirmationDigest = true, nil, confirmationDigest
		if exists {
			ended := state.Pending
			state.Pending = nil
			addRecoveryNotice(root, state, RecoveryNoticeRotated, "console", ended, now)
		}
		return nil
	})
	if err != nil {
		return RecoverySecrets{}, err
	}
	return secrets, nil
}

// RotateRecoveryCode replaces the recovery code, for example after it was
// consumed, and returns the new code for a single display. A pending device
// recovery ends, because it was bound to the old code.
func RotateRecoveryCode(root string, now time.Time) (string, error) {
	now = now.UTC()
	var code string
	err := updateRecoveryState(root, false, func(state *recoveryState, _ bool) error {
		next, record, err := newRecoveryCode(now)
		if err != nil {
			return err
		}
		code, state.Code, state.DeviceFailures = next, record, nil
		ended := state.Pending
		state.Pending = nil
		addRecoveryNotice(root, state, RecoveryNoticeCodeRotated, "console", ended, now)
		return nil
	})
	return code, err
}

// LoadRecoveryStatus reads the secret-free recovery state.
func LoadRecoveryStatus(root string) (RecoveryStatus, error) {
	state, err := loadRecoveryState(root)
	if errors.Is(err, fs.ErrNotExist) {
		return RecoveryStatus{}, nil
	}
	if err != nil {
		return RecoveryStatus{}, err
	}
	status := RecoveryStatus{
		Configured: true, Recipient: state.Recipient, ConfiguredAt: state.ConfiguredAt,
		CodeIssuedAt: state.Code.IssuedAt, CodeConsumed: state.Code.ConsumedAt != nil, Pending: state.Pending,
	}
	status.SetupID, status.AcknowledgementRequired = RecoverySetupID(state.Recipient), state.AcknowledgementRequired
	status.AwaitsBrowser = state.awaitsBrowser()
	status.NoticesUnpublished = !recoveryNoticesPublished(root, state.Notices)
	if state.AcknowledgedAt != nil {
		status.AcknowledgedAt = *state.AcknowledgedAt
	}
	if state.LastSet != nil {
		status.SetWrittenAt, status.SetIdentityOrigin = state.LastSet.WrittenAt, state.LastSet.IdentityOrigin
		status.SetVerification, status.SetOffServerCopy = state.LastSet.Verification, state.LastSet.OffServerCopy
	}
	return status, nil
}

// RecoveryRecipient is the public recipient of the recovery key the Owner
// holds. The Authority holds nothing that decrypts what is sealed to it. A
// sealed setup the Owner has not confirmed counts as none: closing the page
// voids its key, and a backup sealed to it could never be opened again.
func RecoveryRecipient(root string) (*age.HybridRecipient, error) {
	// A joined server has no recovery of its own: the key of the homelab counts.
	if recipient, joined, err := joinedRecoveryRecipient(root); err != nil {
		return nil, err
	} else if joined && recipient == "" {
		return nil, ErrRecoveryNotConfigured
	} else if joined {
		return age.ParseHybridRecipient(recipient)
	}
	state, err := loadRecoveryState(root)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, ErrRecoveryNotConfigured
	}
	if err != nil {
		return nil, err
	}
	if state.awaitsBrowser() {
		return nil, ErrRecoveryNotConfigured
	}
	return age.ParseHybridRecipient(state.Recipient)
}

// FormatRecoveryCode prints a code in groups of four for the Owner to write down.
func FormatRecoveryCode(code string) string {
	normalized, ok := normalizeRecoveryCode(code)
	if !ok {
		return ""
	}
	groups := make([]string, 0, len(normalized)/recoveryCodeGroup)
	for start := 0; start < len(normalized); start += recoveryCodeGroup {
		groups = append(groups, normalized[start:start+recoveryCodeGroup])
	}
	return strings.Join(groups, "-")
}

func newRecoveryCode(now time.Time) (string, recoveryCodeRecord, error) {
	raw := make([]byte, recoveryCodeBytes)
	if _, err := rand.Read(raw); err != nil {
		return "", recoveryCodeRecord{}, err
	}
	code := recoveryCodeEncoding.EncodeToString(raw)
	clear(raw)
	verifier, err := stackcrypto.HashPassphrase(code)
	if err != nil {
		return "", recoveryCodeRecord{}, err
	}
	return FormatRecoveryCode(code), recoveryCodeRecord{Verifier: verifier, IssuedAt: now}, nil
}

// normalizeRecoveryCode accepts a code with or without separators, in any
// case, and with the digits a person may write for look-alike letters.
func normalizeRecoveryCode(code string) (string, bool) {
	var out strings.Builder
	for _, r := range strings.ToUpper(code) {
		switch {
		case r == '-' || r == ' ' || r == '\t':
			continue
		case r == '0':
			r = 'O'
		case r == '1':
			r = 'I'
		case r == '8':
			r = 'B'
		}
		if !(r >= 'A' && r <= 'Z' || r >= '2' && r <= '7') {
			return "", false
		}
		out.WriteRune(r)
	}
	normalized := out.String()
	if len(normalized) != recoveryCodeEncoding.EncodedLen(recoveryCodeBytes) {
		return "", false
	}
	return normalized, true
}

// codeMatches reports whether code is the current, unconsumed recovery code.
func (s *recoveryState) codeMatches(code string) bool {
	return s.Code.ConsumedAt == nil && s.codeIs(code)
}

// codeIs is codeMatches for a code that may be used up.
func (s *recoveryState) codeIs(code string) bool {
	normalized, ok := normalizeRecoveryCode(code)
	return ok && s.Code.Verifier != "" && stackcrypto.VerifyPassphrase(normalized, s.Code.Verifier)
}

func randomRecoveryID() (string, error) {
	raw := make([]byte, 16)
	if _, err := rand.Read(raw); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(raw), nil
}
