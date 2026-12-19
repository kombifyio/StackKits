package identity

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"time"

	"github.com/kombifyio/stackkits/internal/fleetmember"
	"github.com/kombifyio/stackkits/internal/localevidence"
)

// Home's side of a Modern Homelab Cloud member's key trust (fabric design
// revision 5, sections 4.2 and 4.3): certifying the member evidence key
// against the key pin, with the Owner's passkey for replacing a revoked key,
// and revoking the key.

// homeJoinedServersLockAttempts waits up to one second for the joined-servers
// lock, so a concurrent join or state write does not fail a revocation.
const homeJoinedServersLockAttempts = 50

// MemberKeyRequestCode is the short code of a raw member request, in
// HomeJoinRequestCode's format (the first 8 bytes of its SHA-256 as four
// groups of four hex digits). The person compares it with the code the Cloud
// host shows.
func MemberKeyRequestCode(raw []byte) string {
	sum := sha256.Sum256(raw)
	code := hex.EncodeToString(sum[:8])
	return code[0:4] + "-" + code[4:8] + "-" + code[8:12] + "-" + code[12:16]
}

// HomeMemberKeyReplaceAction is the step-up action that approves exactly one
// member key replacement: {stackId, nodeRef, oldKeyId, newKeyId}.
func HomeMemberKeyReplaceAction(replacement fleetmember.MemberKeyReplacement) (HomeStepUpAction, error) {
	if replacement.StackID == "" || replacement.NodeRef == "" || replacement.OldKeyID == "" ||
		replacement.NewKeyID == "" || replacement.OldKeyID == replacement.NewKeyID {
		return HomeStepUpAction{}, ErrHomeStepUpDenied
	}
	return NewHomeStepUpAction(HomeStepUpMemberKeyReplace, replacement)
}

// HomeMemberKeyReplaceSummary is the text the Hub shows the Owner verbatim.
func HomeMemberKeyReplaceSummary(nodeRef string, request []byte) string {
	return "Replace the key of " + nodeRef + " (request " + MemberKeyRequestCode(request) + ")"
}

// HomeMemberKeyCertification wires one certification of a member evidence
// key on Home.
type HomeMemberKeyCertification struct {
	// Request is the raw member evidence key request the member relayed.
	Request []byte
	// Locked runs fn under the workspace lifecycle lock. It is taken for
	// each step and never held across the Owner's step-up wait.
	Locked func(fn func() error) error
	// Certify compiles the current plan and derives the unsigned certificate
	// for Request (fleetmember.Certify). It runs inside Locked.
	Certify func(now time.Time) (fleetmember.EvidenceKeyCertificate, error)
	// Approve raises the Owner step-up for exactly action and waits for it.
	// No lock is held meanwhile.
	Approve func(ctx context.Context, action HomeStepUpAction, summary string) error
	// Record, when set, runs inside the same Locked step right after a
	// committed certification (the CLI writes its --output copy there).
	Record func(commit fleetmember.CertificationCommit) error
	Now    func() time.Time
}

// CertifyHomeMemberKey certifies a member evidence key against its pin. A
// first contact or the pinned key is signed, pinned and recorded at once. A
// key that replaces a revoked one needs the Owner's passkey step-up bound to
// {stackId, nodeRef, oldKeyId, newKeyId}; after the wait the plan, the
// certificate and the pin are derived and decided again under the locks, and
// the replacement is written only when it is still exactly the approved one.
// A refused, denied or expired step-up writes nothing; so does a revocation or
// another certification during the wait.
func CertifyHomeMemberKey(ctx context.Context, root string, in HomeMemberKeyCertification) (fleetmember.CertificationCommit, error) {
	if len(in.Request) == 0 || in.Locked == nil || in.Certify == nil || in.Now == nil {
		return fleetmember.CertificationCommit{}, errors.New("identity: a member key certification needs its request, lock, plan and clock")
	}
	var commit fleetmember.CertificationCommit
	var pending fleetmember.EvidenceKeyCertificate
	if err := in.Locked(func() error {
		certificate, err := in.Certify(in.Now())
		if err != nil {
			return err
		}
		pending = certificate
		commit, err = fleetmember.CommitCertification(root, certificate, nil, in.Now())
		if err != nil || !commit.Committed {
			return err
		}
		return in.record(commit)
	}); err != nil {
		return fleetmember.CertificationCommit{}, err
	}
	if commit.Committed {
		return commit, nil
	}
	replacement, err := commit.Decision.Replacement(pending)
	if err != nil {
		return fleetmember.CertificationCommit{}, err
	}
	action, err := HomeMemberKeyReplaceAction(replacement)
	if err != nil {
		return fleetmember.CertificationCommit{}, err
	}
	summary := HomeMemberKeyReplaceSummary(replacement.NodeRef, in.Request)
	if in.Approve == nil || len(summary) > homeStepUpSummaryMax {
		return fleetmember.CertificationCommit{}, ErrHomeStepUpDenied
	}
	if err := in.Approve(ctx, action, summary); err != nil {
		return fleetmember.CertificationCommit{}, err
	}
	if err := in.Locked(func() error {
		certificate, err := in.Certify(in.Now())
		if err != nil {
			return err
		}
		commit, err = fleetmember.CommitCertification(root, certificate, &replacement, in.Now())
		if err != nil {
			return err
		}
		return in.record(commit)
	}); err != nil {
		return fleetmember.CertificationCommit{}, err
	}
	return commit, nil
}

func (in HomeMemberKeyCertification) record(commit fleetmember.CertificationCommit) error {
	if in.Record == nil {
		return nil
	}
	return in.Record(commit)
}

// HomeMemberKeyRevocation is the outcome of RevokeHomeMemberKey.
type HomeMemberKeyRevocation struct {
	Pin                 fleetmember.MemberKeyPin
	AlreadyRevoked      bool
	LinkFlushed         bool
	JoinedServerRemoved bool
}

// HomeMemberLinkFlush is step 2 of a revocation: it closes Home's link to the
// member of pin at once and reports whether Home holds such a link. identity
// cannot import the link owner, so the caller passes it in.
type HomeMemberLinkFlush func(pin fleetmember.MemberKeyPin) (bool, error)

// RevokeHomeMemberKey ends a Cloud member's key trust on Home. It requires
// the Home owner custody and, under the pin lock, (1) moves the pin to
// revoked, (2) runs flush, which empties Home's nft peer set of the member's
// link and clears its lease under the link lock, and (3) marks the member's
// joined-servers entry <stackId>/<nodeRef> removed under the joined-servers
// lock. Every step is idempotent, so a run that failed in step 2 or 3 is
// completed by running it again; an absent link, registry or entry counts as
// done, an unreadable registry is an error. The link lock and the
// joined-servers lock are never held together.
func RevokeHomeMemberKey(root, nodeRef string, now time.Time, flush HomeMemberLinkFlush) (HomeMemberKeyRevocation, error) {
	if flush == nil {
		return HomeMemberKeyRevocation{}, errors.New("revoking a member key needs the link flush of step 2")
	}
	if _, err := localevidence.LoadOwnerCustody(root); err != nil {
		return HomeMemberKeyRevocation{}, fmt.Errorf("revoking a member key requires the Home owner custody: %w", err)
	}
	// A host that never pinned this node (every Home that is not a Modern
	// Home) is refused before any lock file is created.
	if _, err := fleetmember.ReadMemberKeyPin(root, nodeRef); err != nil {
		return HomeMemberKeyRevocation{}, err
	}
	release, err := fleetmember.LockMemberKeyPins(root)
	if err != nil {
		return HomeMemberKeyRevocation{}, err
	}
	defer release()
	pin, alreadyRevoked, err := fleetmember.RevokeMemberKeyPin(root, nodeRef, now)
	if err != nil {
		return HomeMemberKeyRevocation{}, err
	}
	revocation := HomeMemberKeyRevocation{Pin: pin, AlreadyRevoked: alreadyRevoked}
	flushed, err := flush(pin)
	if err != nil {
		return revocation, fmt.Errorf("the member key is revoked, but the link was not closed; run the revocation again: %w", err)
	}
	revocation.LinkFlushed = flushed
	removed, err := removeHomeMemberJoinedServer(root, pin.StackID+"/"+pin.Member.NodeRef, now)
	if err != nil {
		return revocation, fmt.Errorf("the member key is revoked, but its joined server entry was not removed; run the revocation again: %w", err)
	}
	revocation.JoinedServerRemoved = removed
	return revocation, nil
}

// removeHomeMemberJoinedServer marks every current joined-servers entry with
// exactly ownerRef removed (one, unless the registry was edited by hand) and
// reports whether it removed any. An absent registry or entry is not an
// error; an unreadable registry is.
func removeHomeMemberJoinedServer(root, ownerRef string, now time.Time) (bool, error) {
	release, err := localevidence.AcquireCustodyLock(root, homeJoinedServersPath, homeJoinedServersLockAttempts)
	if err != nil {
		return false, err
	}
	defer release()
	servers, err := loadHomeJoinedServers(root)
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	removed := false
	at := now.UTC()
	for index, entry := range servers.Servers {
		if entry.Removed || entry.Server.OwnerRef != ownerRef {
			continue
		}
		servers.Servers[index].Removed, servers.Servers[index].RemovedAt = true, &at
		removed = true
	}
	if !removed {
		return false, nil
	}
	raw, err := json.Marshal(servers)
	if err != nil {
		return false, err
	}
	if err := writeHomePrivate(root, homeJoinedServersPath, raw, false); err != nil {
		return false, err
	}
	return true, nil
}
