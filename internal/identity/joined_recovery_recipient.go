package identity

import (
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
	"errors"
	"log/slog"
	"time"

	"github.com/go-jose/go-jose/v4"
	"github.com/go-jose/go-jose/v4/jwt"
	"github.com/kombifyio/stackkits/internal/fleetmember"
	"github.com/kombifyio/stackkits/internal/localevidence"
)

// joinedRecoveryRecipientPath keeps the newest statement this server accepted,
// in custody no container sees, so an older one never comes back.
const joinedRecoveryRecipientPath = ".stackkit/custody/recovery/homelab-recipient.json"

// publishRecoveryRecipient signs the key joined servers seal their copies to
// (host only). A key the Owner has not confirmed yet is none.
func publishRecoveryRecipient(root string, state recoveryState) error {
	recipient := state.Recipient
	if state.awaitsBrowser() {
		recipient = ""
	}
	return localevidence.WriteHomeRecoveryRecipient(root, recipient, time.Now())
}

// joinedRecoveryRecipient returns the recovery key of the homelab this server
// joined; joined is false on a server with its own identity. The verification
// state lies in a folder the core container writes, so only the signature of
// the Owner counts, checked against an anchor that container never sees.
func joinedRecoveryRecipient(root string) (recipient string, joined bool, err error) {
	verify, err := joinedOwnerAnchor(root)
	if err != nil || verify == nil {
		return "", false, err
	}
	read := func(raw []byte) (localevidence.HomeRecoveryRecipient, bool) {
		record, err := localevidence.ParseHomeRecoveryRecipient(raw)
		if err != nil || verify(record) != nil {
			return localevidence.HomeRecoveryRecipient{}, false
		}
		return record, true
	}
	release, err := localevidence.AcquireCustodyLock(root, joinedRecoveryRecipientPath, 201)
	if err != nil {
		return "", true, err
	}
	defer release()
	// A statement of a homelab this server left no longer verifies and is none.
	var kept localevidence.HomeRecoveryRecipient
	if raw, err := readHomePrivate(root, joinedRecoveryRecipientPath, recoveryStateMaxBytes); err == nil {
		kept, _ = read(raw)
	}
	// A statement from the future would hold back every later key.
	offered, latest := offeredRecoveryRecipient(root), time.Now().Add(HomeClockLeeway)
	if record, ok := read(offered); ok && record.IssuedAt.After(kept.IssuedAt) && !record.IssuedAt.After(latest) {
		kept = record
		if err := writeHomePrivate(root, joinedRecoveryRecipientPath, offered, false); err != nil {
			slog.Warn("the homelab's public recovery key was not kept; the next backup copy tries again", "error", err)
		}
	}
	return kept.Recipient, true, nil
}

// UsesHomelabRecoveryKey reports a server that joined a homelab: its Owner sets
// the recovery key up on the server that holds the sign-in.
func UsesHomelabRecoveryKey(root string) bool {
	verify, err := joinedOwnerAnchor(root)
	return err != nil || verify != nil
}

// joinedOwnerAnchor returns the check for a statement of the homelab's Owner,
// or nil on a server that did not join one.
func joinedOwnerAnchor(root string) (func(localevidence.HomeRecoveryRecipient) error, error) {
	core, err := localevidence.LoadJoinedCore(root)
	if err == nil {
		return func(r localevidence.HomeRecoveryRecipient) error {
			return r.VerifyUnderRoot(core.AuthorityRootPEM, core.AuthoritySiteRef)
		}, nil
	}
	if !errors.Is(err, localevidence.ErrJoinedCoreMissing) {
		return nil, err
	}
	custody, err := fleetmember.LoadCustody(root)
	if fleetmember.IsNotMember(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	public, err := base64.RawStdEncoding.Strict().DecodeString(custody.Verifier.PublicKey)
	if err != nil {
		return nil, err
	}
	return func(r localevidence.HomeRecoveryRecipient) error {
		return r.VerifyByPinnedOwner(custody.Verifier.OwnerRef, custody.Verifier.KeyID, ed25519.PublicKey(public), custody.Authority.SiteRef)
	}, nil
}

// offeredRecoveryRecipient is the statement in the last verification state,
// untrusted.
func offeredRecoveryRecipient(root string) []byte {
	raw, err := readHomePrivate(root, homeJoinedStateFile, homeJoinedStateMax)
	if err != nil {
		return nil
	}
	token, err := jwt.ParseSigned(string(raw), []jose.SignatureAlgorithm{jose.EdDSA})
	if err != nil {
		return nil
	}
	var claims struct {
		RecoveryRecipient json.RawMessage `json:"recoveryRecipient"`
	}
	if token.UnsafeClaimsWithoutVerification(&claims) != nil {
		return nil
	}
	return claims.RecoveryRecipient
}
