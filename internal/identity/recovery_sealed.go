package identity

// Recovery setup without a terminal (Recovery Boundary in
// docs/IDENTITY-STACKKITS.md). The Owner's browser makes a key pair in memory
// and sends its public half; StackKits answers with an envelope only that
// browser opens. Whatever carries the envelope (Guard, Homelab) sees neither
// the recovery key nor the recovery code. The Owner then confirms the offline
// custody with a token from inside the envelope, and until that confirmation the
// setup may be repeated.
//
// Envelope: ECDH on P-256 with an ephemeral key, HKDF-SHA256 (salt: both raw
// public keys, info: the schema) and AES-256-GCM with the schema and the setup
// ID as additional data. Every browser opens it with WebCrypto alone.

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/ecdh"
	"crypto/hkdf"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"time"

	"github.com/kombifyio/stackkits/internal/localevidence"
)

const (
	RecoveryEnvelopeSchema    = "stackkit.recovery-envelope/v1"
	RecoveryEnvelopeAlgorithm = "ECDH-P256+HKDF-SHA256+A256GCM"
	// RecoveryLinkEnvelopeSchema is the envelope of a passkey registration link;
	// it names no setup.
	RecoveryLinkEnvelopeSchema = "stackkit.recovery-link-envelope/v1"
)

// RecoveryEnvelope carries the recovery key and code, or the passkey
// registration link of a finished recovery, encrypted to one browser.
// Every field is base64url without padding except the names and the setup ID.
type RecoveryEnvelope struct {
	Schema       string `json:"schema"`
	Algorithm    string `json:"algorithm"`
	SetupID      string `json:"setupId,omitempty"`
	EphemeralKey string `json:"ephemeralKey"`
	Nonce        string `json:"nonce"`
	Ciphertext   string `json:"ciphertext"`
}

// ParseRecoveryEnvelopeKey reads the browser's raw uncompressed P-256 public
// key (65 bytes, base64url without padding).
func ParseRecoveryEnvelopeKey(encoded string) (*ecdh.PublicKey, error) {
	raw, err := base64.RawURLEncoding.Strict().DecodeString(encoded)
	if err != nil {
		return nil, errors.New("identity: the envelope key must be a base64url P-256 public key")
	}
	key, err := ecdh.P256().NewPublicKey(raw)
	if err != nil {
		return nil, errors.New("identity: the envelope key must be an uncompressed P-256 public key")
	}
	return key, nil
}

// sealRecoverySecrets encrypts the recovery key and code and the confirmation
// token to key.
func sealRecoverySecrets(key *ecdh.PublicKey, secrets RecoverySecrets, confirmation string) (RecoveryEnvelope, error) {
	return sealRecoveryEnvelope(key, RecoveryEnvelopeSchema, RecoverySetupID(secrets.Recipient), struct {
		RecoveryKey  string `json:"recoveryKey"`
		RecoveryCode string `json:"recoveryCode"`
		Confirmation string `json:"confirmation"`
	}{secrets.RecoveryKey, secrets.RecoveryCode, confirmation})
}

// sealRecoveryLink encrypts the passkey registration link to key.
func sealRecoveryLink(key *ecdh.PublicKey, link RecoveryPasskeyLink) (RecoveryEnvelope, error) {
	return sealRecoveryEnvelope(key, RecoveryLinkEnvelopeSchema, "", link)
}

// RecoveryLinkProofID is the ID the device proof of a finishing recovery
// carries: the digest of the one-time key the link is sealed to.
func RecoveryLinkProofID(linkKey string) string {
	digest := sha256.Sum256([]byte("stackkit-recovery-link/v1\x00" + linkKey))
	return base64.RawURLEncoding.EncodeToString(digest[:])
}

func sealRecoveryEnvelope(key *ecdh.PublicKey, schema, setupID string, content any) (RecoveryEnvelope, error) {
	ephemeral, err := ecdh.P256().GenerateKey(rand.Reader)
	if err != nil {
		return RecoveryEnvelope{}, err
	}
	shared, err := ephemeral.ECDH(key)
	if err != nil {
		return RecoveryEnvelope{}, err
	}
	defer clear(shared)
	sender := ephemeral.PublicKey().Bytes()
	secret, err := hkdf.Key(sha256.New, shared, append(append([]byte{}, sender...), key.Bytes()...), schema, 32)
	if err != nil {
		return RecoveryEnvelope{}, err
	}
	defer clear(secret)
	block, err := aes.NewCipher(secret)
	if err != nil {
		return RecoveryEnvelope{}, err
	}
	sealer, err := cipher.NewGCM(block)
	if err != nil {
		return RecoveryEnvelope{}, err
	}
	nonce := make([]byte, sealer.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return RecoveryEnvelope{}, err
	}
	plain, err := json.Marshal(content)
	if err != nil {
		return RecoveryEnvelope{}, err
	}
	defer clear(plain)
	encode := base64.RawURLEncoding.EncodeToString
	return RecoveryEnvelope{
		Schema: schema, Algorithm: RecoveryEnvelopeAlgorithm, SetupID: setupID,
		EphemeralKey: encode(sender), Nonce: encode(nonce),
		Ciphertext: encode(sealer.Seal(nil, nonce, plain, []byte(schema+"\n"+setupID))),
	}, nil
}

// SealedRecoverySetup is one setup for an Owner without a terminal.
type SealedRecoverySetup struct {
	// RecoveryKey opens the first recovery set for its verification. It leaves
	// this process only inside Envelope.
	RecoveryKey string
	Envelope    RecoveryEnvelope
	// Discard takes the setup back when the secrets never reached the Owner:
	// the Authority is then as unconfigured, or as unconfirmed, as before.
	Discard func() error
}

// SetupSealedRecovery creates the recovery key and code when none exist or when
// the Owner never confirmed the present ones, and seals both to key. A
// confirmed recovery, and one from before the confirmation existed, is replaced
// only by SetupRecovery with rotate, behind the Owner's step-up.
//
// attemptID names one press of the button in the Owner's browser and works
// once: a request that arrives a second time is refused before it changes
// anything, so it cannot void a later setup the Owner is storing.
func SetupSealedRecovery(root string, key *ecdh.PublicKey, attemptID string, now time.Time) (SealedRecoverySetup, error) {
	if !recoveryAttemptPattern.MatchString(attemptID) {
		return SealedRecoverySetup{}, errors.New("identity: the setup attempt ID must be 22 to 64 base64url characters")
	}
	if err := useRecoveryAttempt(root, attemptID); err != nil {
		return SealedRecoverySetup{}, err
	}
	token := make([]byte, 32)
	if _, err := rand.Read(token); err != nil {
		return SealedRecoverySetup{}, err
	}
	confirmation := base64.RawURLEncoding.EncodeToString(token)
	var previous *recoveryState
	secrets, err := setupRecovery(root, now, recoveryDigest(confirmation), func(state *recoveryState, exists bool) error {
		if !exists {
			return nil
		}
		if !state.AcknowledgementRequired || state.AcknowledgedAt != nil {
			return ErrRecoveryConfigured
		}
		before := *state
		previous = &before
		return nil
	})
	if err != nil {
		return SealedRecoverySetup{}, err
	}
	discard := func() error { return discardRecoverySetup(root, secrets.Recipient, previous) }
	envelope, err := sealRecoverySecrets(key, secrets, confirmation)
	if err != nil {
		return SealedRecoverySetup{}, errors.Join(err, discard())
	}
	return SealedRecoverySetup{RecoveryKey: secrets.RecoveryKey, Envelope: envelope, Discard: discard}, nil
}

const (
	// The attempts outlive a setup that was taken back, so they are not part of
	// the recovery state.
	recoveryAttemptsPath   = ".stackkit/custody/recovery/setup-attempts.json"
	recoveryAttemptsSchema = "stackkit.identity-recovery-attempts/v1"
	recoveryAttemptsLimit  = 4096
	recoveryAttemptsBytes  = 512 << 10
)

var recoveryAttemptPattern = regexp.MustCompile(`^[A-Za-z0-9_-]{22,64}$`)

type recoveryAttempts struct {
	Schema string `json:"schema"`
	// Used holds the digests of every attempt ID ever accepted.
	Used []string `json:"used"`
}

func useRecoveryAttempt(root, attemptID string) error {
	release, err := localevidence.AcquireCustodyLock(root, recoveryAttemptsPath, 201)
	if err != nil {
		return err
	}
	defer release()
	attempts := recoveryAttempts{Schema: recoveryAttemptsSchema}
	raw, err := readHomePrivate(root, recoveryAttemptsPath, recoveryAttemptsBytes)
	switch {
	case errors.Is(err, fs.ErrNotExist):
	case err != nil:
		return err
	case json.Unmarshal(raw, &attempts) != nil || attempts.Schema != recoveryAttemptsSchema:
		return errors.New("identity: unreadable recovery setup attempts")
	}
	digest := recoveryDigest(attemptID)
	if slices.Contains(attempts.Used, digest) {
		return ErrRecoveryAttemptUsed
	}
	if len(attempts.Used) >= recoveryAttemptsLimit {
		return errors.New("identity: too many recovery setups were started from a browser; run `stackkit break-glass setup --owner-approve` on the server")
	}
	attempts.Used = append(attempts.Used, digest)
	if raw, err = json.Marshal(attempts); err != nil {
		return err
	}
	return writeHomePrivate(root, recoveryAttemptsPath, raw, false)
}

func discardRecoverySetup(root, recipient string, previous *recoveryState) error {
	if previous == nil {
		release, err := localevidence.AcquireCustodyLock(root, recoveryStatePath, 201)
		if err != nil {
			return err
		}
		defer release()
		state, err := loadRecoveryState(root)
		if errors.Is(err, fs.ErrNotExist) {
			return nil
		}
		if err != nil || state.Recipient != recipient || state.AcknowledgedAt != nil {
			return err
		}
		return os.Remove(filepath.Join(root, filepath.FromSlash(recoveryStatePath)))
	}
	return updateRecoveryState(root, false, func(state *recoveryState, _ bool) error {
		if state.Recipient != recipient || state.AcknowledgedAt != nil {
			return nil
		}
		// The caller put the previous set file back, so its record holds again.
		notices := state.Notices
		*state = *previous
		state.Notices = notices
		return nil
	})
}

// AcknowledgeRecovery records that the Owner stored the recovery key and code
// offline. setupID, when given, must name the current ones, so a confirmation
// of a setup that was replaced meanwhile is refused. A sealed setup is confirmed
// only with its setup ID and the confirmation token from inside its envelope:
// whoever holds the token has opened the envelope. Confirming again changes
// nothing.
func AcknowledgeRecovery(root, setupID, confirmation string, now time.Time) error {
	return updateRecoveryState(root, false, func(state *recoveryState, _ bool) error {
		if setupID != "" && setupID != RecoverySetupID(state.Recipient) {
			return ErrRecoverySetupReplaced
		}
		if state.AcknowledgedAt != nil {
			return nil
		}
		if state.ConfirmationDigest != "" &&
			(setupID == "" || subtle.ConstantTimeCompare([]byte(recoveryDigest(confirmation)), []byte(state.ConfirmationDigest)) != 1) {
			return ErrRecoveryConfirmationRequired
		}
		if state.ConfirmationDigest == "" && confirmation != "" {
			return ErrRecoverySetupReplaced
		}
		acknowledged := now.UTC()
		state.AcknowledgedAt = &acknowledged
		return nil
	})
}

// RecoverySetupID names one recovery key by its public recipient.
func RecoverySetupID(recipient string) string { return recoveryDigest(recipient) }

func recoveryDigest(value string) string {
	digest := sha256.Sum256([]byte(value))
	return "sha256:" + hex.EncodeToString(digest[:])
}

// recoveryPausePath names the containers a recovery set write is about to
// pause. It exists only while they may be paused, so a run that was killed in
// between is put right by break-glass resume or by the next one.
const recoveryPausePath = ".stackkit/custody/recovery/paused-runtime.json"

// RecordRecoveryPause notes the containers before they are paused.
func RecordRecoveryPause(root string, containers []string) error {
	raw, err := json.Marshal(containers)
	if err != nil {
		return err
	}
	return writeHomePrivate(root, recoveryPausePath, raw, false)
}

// RecoveryPause returns the noted containers, none when nothing was left paused.
func RecoveryPause(root string) ([]string, error) {
	raw, err := readHomePrivate(root, recoveryPausePath, 64<<10)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var containers []string
	if json.Unmarshal(raw, &containers) != nil {
		return nil, errors.New("identity: unreadable record of the paused identity runtime")
	}
	return containers, nil
}

// ClearRecoveryPause removes the note once every container runs again.
func ClearRecoveryPause(root string) error {
	err := os.Remove(filepath.Join(root, filepath.FromSlash(recoveryPausePath)))
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	return err
}
