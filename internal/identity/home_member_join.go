package identity

import (
	"context"
	"crypto/ed25519"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net/netip"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/go-jose/go-jose/v4"
	"github.com/kombifyio/stackkits/internal/fleetmember"
	"github.com/kombifyio/stackkits/internal/localevidence"
	"github.com/kombifyio/stackkits/internal/resolvedplan"
)

// A Modern Homelab Cloud member's identity join (fabric design revision 5,
// sections 4.2, 4.3 and 5.3). Unlike a Basement server, the member gets no
// intermediate CA: Home approves its state-read client key with the Owner's
// passkey, but only for the member key Home pinned and certified, and checks
// that pin again after the passkey wait. Home renews the member's bundle
// without a passkey for the same client key and pinned key, with the
// hostnames of its own plan; the member installs a renewal only from the Home
// key its fleet custody pinned.

// HomeMemberJoinRequestSchema is the schema of a member identity join request.
const HomeMemberJoinRequestSchema = "stackkit.homelab-member-join-request/v1"

// homeMemberJoinLifetime is the life of a member bundle and of its
// joined-servers entry: 90 days, as a Basement server's intermediate.
const homeMemberJoinLifetime = localevidence.HomeJoinIntermediateLifetime

// Refusals of a member identity join, renewal and renewal install. Each Error
// text starts with its stable code.
var (
	ErrMemberJoinRequest   = errors.New("member_join_request: the member identity join request is malformed, outside its window or names no valid member")
	ErrMemberJoinSignature = errors.New("member_join_signature: the member identity join request is not signed by the pinned member key")
	ErrMemberJoinRenewal   = errors.New("member_join_renewal: Home renews a member identity bundle only for a current, Owner-approved entry and its pinned key")
	ErrMemberJoinInstall   = errors.New("member_join_renewal_install: the renewal is not a newer bundle of this member signed by the pinned Home key")
	// ErrMemberNotIdentityJoined is the one renewal refusal that is an
	// answer: Home has never joined this member's identity, so there is no
	// bundle to renew yet. The identity join issues its first one.
	ErrMemberNotIdentityJoined = fmt.Errorf("%w: Home has not joined this member's identity yet (member_not_identity_joined)", ErrMemberJoinRenewal)
)

// MemberRenewalOutcomeSchema is the document `identity join renew` writes in
// place of a bundle when the member has not joined Home's identity yet.
const MemberRenewalOutcomeSchema = "stackkit.homelab-member-renewal-outcome/v1"

// MemberRenewalNotIdentityJoined is that document's one outcome.
const MemberRenewalNotIdentityJoined = "not-identity-joined"

// HomeMemberJoinRequest is what a Cloud member sends Home to join its
// identity Authority: its StackInstance and member tuple, the pinned member
// key it signs with, and the public state-read client key Home approves.
type HomeMemberJoinRequest struct {
	Schema      string                                `json:"schema"`
	StackID     string                                `json:"stackId"`
	Member      fleetmember.MemberRef                 `json:"member"`
	MemberKeyID string                                `json:"memberKeyId"`
	ClientKey   jose.JSONWebKey                       `json:"clientKey"`
	RequestedAt time.Time                             `json:"requestedAt"`
	Nonce       string                                `json:"nonce"`
	Signature   localevidence.MemberEvidenceSignature `json:"signature"`
}

// SigningBytes are the canonical bytes the member key signs: the request
// with its signature zeroed.
func (r HomeMemberJoinRequest) SigningBytes() ([]byte, error) {
	r.Signature = localevidence.MemberEvidenceSignature{}
	return resolvedplan.CanonicalJSON(r)
}

// OwnerRef is the member's joined-server owner reference <stackId>/<nodeRef>.
func (r HomeMemberJoinRequest) OwnerRef() string {
	return r.StackID + "/" + r.Member.NodeRef
}

// ParseHomeMemberJoinRequest decodes a carried member join request strictly
// and checks its shape; the time window is checked at approval.
func ParseHomeMemberJoinRequest(raw []byte) (HomeMemberJoinRequest, error) {
	var request HomeMemberJoinRequest
	if len(raw) == 0 || len(raw) > homeJoinMaxBytes || decodeHomeJoinStrict(raw, &request) != nil || !validHomeMemberJoinRequest(request) {
		return HomeMemberJoinRequest{}, ErrMemberJoinRequest
	}
	return request, nil
}

func validHomeMemberJoinRequest(request HomeMemberJoinRequest) bool {
	return request.Schema == HomeMemberJoinRequestSchema && strings.TrimSpace(request.StackID) == request.StackID && request.StackID != "" &&
		fleetmember.ValidMemberRef(request.Member.SiteRef) && fleetmember.ValidMemberRef(request.Member.NodeRef) &&
		homeJoinRefPattern.MatchString(request.OwnerRef()) && fleetmember.ValidMemberKeyID(request.MemberKeyID) &&
		!request.RequestedAt.IsZero() && request.RequestedAt.Location() == time.UTC &&
		validHomeStepUpChallenge(request.Nonce) && validHomeJoinClientKey(request.ClientKey)
}

// HomeMemberJoinSummary is the text the Hub shows the Owner verbatim: the
// member node and the code of the raw request the Cloud host showed.
func HomeMemberJoinSummary(nodeRef string, raw []byte) string {
	return "Join " + nodeRef + " (request " + MemberKeyRequestCode(raw) + ")"
}

// HomeMemberJoinAction is the step-up action of class join for exactly this
// signed member request on this Authority.
func HomeMemberJoinAction(authoritySiteRef string, request HomeMemberJoinRequest) (HomeStepUpAction, error) {
	return NewHomeStepUpAction(HomeStepUpJoin, struct {
		AuthoritySiteRef string                `json:"authoritySiteRef"`
		Request          HomeMemberJoinRequest `json:"request"`
	}{authoritySiteRef, request})
}

// ApproveHomeMemberJoin runs on Home, which holds the Owner custody. In
// order: the request's shape and window; that it is not the Authority
// itself; under the pin lock, that Home pins exactly the request's member key
// with a valid certificate it issued (RequirePinnedMemberKey); the request
// signature by that key; the hostnames, which Home derived from its own plan,
// and room in the joined-servers registry. Then approve must prove the
// Owner's passkey step-up for exactly this signed request; no lock is held
// meanwhile. Afterwards, at a fresh clock reading and under the pin lock and
// then the joined-servers lock, every fact is read and checked again (the
// Owner custody, Home trust, Authority hosts and device issuer, the pin and
// certificate, the hostnames and the room), the bundle is signed, and only
// then the pin is confirmed and the entry recorded.
func ApproveHomeMemberJoin(ctx context.Context, root string, raw []byte, issuer fleetmember.HomeVerifier, hostnames []string, approve func(context.Context, HomeStepUpAction, string) error, clock func() time.Time) (HomeTrustBundle, error) {
	if clock == nil {
		return HomeTrustBundle{}, errors.New("identity: a member join approval needs a clock")
	}
	now := clock().UTC()
	request, err := ParseHomeMemberJoinRequest(raw)
	if err != nil {
		return HomeTrustBundle{}, err
	}
	summary := HomeMemberJoinSummary(request.Member.NodeRef, raw)
	if now.Sub(request.RequestedAt) > homeJoinRequestMaxAge || request.RequestedAt.After(now.Add(HomeClockLeeway)) || len(summary) > homeStepUpSummaryMax {
		return HomeTrustBundle{}, ErrMemberJoinRequest
	}
	ownerRef := request.OwnerRef()
	if !validHomeMemberHostnames(hostnames) {
		return HomeTrustBundle{}, errors.New("identity: a member's hostnames must be 0 to 32 sorted, unique, lowercase DNS names")
	}
	signer, err := loadHomeMemberBundleSigner(root, issuer, now)
	if err != nil {
		return HomeTrustBundle{}, err
	}
	if ownerRef == signer.material.OwnerRef {
		return HomeTrustBundle{}, errors.New("identity: the Authority cannot join itself")
	}
	public, err := requireHomeMemberPin(root, issuer, request, now)
	if err != nil {
		return HomeTrustBundle{}, err
	}
	signing, err := request.SigningBytes()
	if err != nil {
		return HomeTrustBundle{}, ErrMemberJoinRequest
	}
	if localevidence.VerifyMemberJoinRequest(signing, request.Signature, public) != nil {
		return HomeTrustBundle{}, ErrMemberJoinSignature
	}
	if err := signer.hostnamesAllowed(root, ownerRef, hostnames, now); err != nil {
		return HomeTrustBundle{}, err
	}
	if _, err := homeMemberJoinedRoom(root, ownerRef); err != nil {
		return HomeTrustBundle{}, err
	}
	replaced, err := homeMemberJoinReplaces(root, request, hostnames, now)
	if err != nil {
		return HomeTrustBundle{}, err
	}
	action, err := HomeMemberJoinAction(signer.authority.SiteRef, request)
	if err != nil {
		return HomeTrustBundle{}, err
	}
	if approve == nil {
		return HomeTrustBundle{}, ErrHomeStepUpDenied
	}
	if err := approve(ctx, action, withHomeJoinReplacement(summary, replaced)); err != nil {
		return HomeTrustBundle{}, err
	}
	return commitHomeMemberJoin(root, issuer, request, hostnames, replaced, clock().UTC())
}

// homeMemberJoinReplaces is the entry this member's approval replaces. The member
// proved itself with the key Home pinned for it, so an entry approved under that
// key is its own.
func homeMemberJoinReplaces(root string, request HomeMemberJoinRequest, hostnames []string, now time.Time) (homeJoinReplacement, error) {
	return homeJoinReplaces(root, HomeJoinServer{OwnerRef: request.OwnerRef(), Hostnames: hostnames},
		func(entry homeJoinedServer) bool {
			return entry.MemberKeyID != "" && entry.MemberKeyID == request.MemberKeyID
		}, now)
}

// commitHomeMemberJoin is the part of an approval after the passkey wait,
// which took up to five minutes: at the fresh clock reading now, every fact
// is read again under the locks, in the order pin lock, joined-servers lock,
// and every refusal is checked; the bundle is signed, and only then the pin
// is confirmed and the entry recorded.
func commitHomeMemberJoin(root string, issuer fleetmember.HomeVerifier, request HomeMemberJoinRequest, hostnames []string, replaced homeJoinReplacement, now time.Time) (HomeTrustBundle, error) {
	ownerRef := request.OwnerRef()
	releasePins, err := fleetmember.LockMemberKeyPins(root)
	if err != nil {
		return HomeTrustBundle{}, err
	}
	defer releasePins()
	if _, err := fleetmember.RequirePinnedMemberKey(root, issuer, request.StackID, request.Member, request.MemberKeyID, now); err != nil {
		return HomeTrustBundle{}, err
	}
	releaseServers, err := localevidence.AcquireCustodyLock(root, homeJoinedServersPath, homeJoinedServersLockAttempts)
	if err != nil {
		return HomeTrustBundle{}, err
	}
	defer releaseServers()
	signer, err := loadHomeMemberBundleSigner(root, issuer, now)
	if err != nil {
		return HomeTrustBundle{}, err
	}
	if err := signer.hostnamesAllowed(root, ownerRef, hostnames, now); err != nil {
		return HomeTrustBundle{}, err
	}
	if current, err := homeMemberJoinReplaces(root, request, hostnames, now); err != nil {
		return HomeTrustBundle{}, err
	} else if current != replaced {
		return HomeTrustBundle{}, errHomeJoinReplacementChanged
	}
	issued := now.Truncate(time.Second)
	server := HomeJoinServer{OwnerRef: ownerRef, SiteRef: request.Member.SiteRef, NodeRef: request.Member.NodeRef, Hostnames: append([]string{}, hostnames...)}
	bundle, err := signer.sign(root, server, request.ClientKey.KeyID, request.Nonce, issued)
	if err != nil {
		return HomeTrustBundle{}, err
	}
	registry, err := homeMemberJoinedRegistry(root, homeJoinedServer{
		Server: server, ClientKey: request.ClientKey, ApprovedAt: issued, ExpiresAt: bundle.ExpiresAt, MemberKeyID: request.MemberKeyID,
	})
	if err != nil {
		return HomeTrustBundle{}, err
	}
	if _, err := fleetmember.ConfirmMemberKeyPin(root, request.Member.NodeRef, request.MemberKeyID, now); err != nil {
		return HomeTrustBundle{}, err
	}
	if err := writeHomePrivate(root, homeJoinedServersPath, registry, false); err != nil {
		return HomeTrustBundle{}, err
	}
	return bundle, nil
}

// RenewHomeMemberJoin re-signs a member's bundle on Home without a passkey:
// the client key and the pinned key stay those the Owner approved, and the
// hostnames come from Home's own plan. Under the pin lock and then the
// joined-servers lock the current entry of ownerRef (<stackId>/<nodeRef>)
// must exist with the key it was approved under, the pin must be
// pinned-owner-confirmed for that key, and RequirePinnedMemberKey and the
// hostname check must pass; the entry's hostnames and expiry are updated
// after the bundle is signed.
func RenewHomeMemberJoin(root, ownerRef string, issuer fleetmember.HomeVerifier, hostnames []string, now time.Time) (HomeTrustBundle, error) {
	now = now.UTC()
	stackID, nodeRef, ok := splitHomeMemberOwnerRef(ownerRef)
	if !ok {
		return HomeTrustBundle{}, fmt.Errorf("%w: %q is not <stackId>/<nodeRef>", ErrMemberJoinRenewal, ownerRef)
	}
	if !validHomeMemberHostnames(hostnames) {
		return HomeTrustBundle{}, errors.New("identity: a member's hostnames must be 0 to 32 sorted, unique, lowercase DNS names")
	}
	releasePins, err := fleetmember.LockMemberKeyPins(root)
	if err != nil {
		return HomeTrustBundle{}, err
	}
	defer releasePins()
	releaseServers, err := localevidence.AcquireCustodyLock(root, homeJoinedServersPath, homeJoinedServersLockAttempts)
	if err != nil {
		return HomeTrustBundle{}, err
	}
	defer releaseServers()
	// A member Home has not joined yet is answered before Home trust and the
	// device issuer are loaded, which a fresh Home may not have yet.
	if err := homeMemberFirstContact(root, issuer, stackID, nodeRef, ownerRef, now); err != nil {
		return HomeTrustBundle{}, err
	}
	signer, err := loadHomeMemberBundleSigner(root, issuer, now)
	if err != nil {
		return HomeTrustBundle{}, err
	}
	servers, index, err := currentHomeMemberEntry(root, issuer, stackID, nodeRef, ownerRef, now)
	if err != nil {
		return HomeTrustBundle{}, err
	}
	entry := servers.Servers[index]
	if err := homeJoinHostnamesAllowed(ownerRef, hostnames, signer.address, signer.reserved, servers, now); err != nil {
		return HomeTrustBundle{}, err
	}
	server := entry.Server
	server.Hostnames = append([]string{}, hostnames...)
	bundle, err := signer.sign(root, server, entry.ClientKey.KeyID, "", now.Truncate(time.Second))
	if err != nil {
		return HomeTrustBundle{}, err
	}
	servers.Servers[index].Server = server
	servers.Servers[index].ExpiresAt = bundle.ExpiresAt
	raw, err := json.Marshal(servers)
	if err != nil {
		return HomeTrustBundle{}, err
	}
	if err := writeHomePrivate(root, homeJoinedServersPath, raw, false); err != nil {
		return HomeTrustBundle{}, err
	}
	return bundle, nil
}

// homeMemberFirstContact returns ErrMemberNotIdentityJoined only for the one
// consistent state of a member Home has never joined: a first-contact pin of
// this stack and node with this Home's valid certificate for the pinned key,
// and no joined-servers entry of ownerRef, current or removed. It returns nil
// when ownerRef has an entry, so the renewal goes on to check it, and fails
// closed with the reason for every other state. The caller holds the pin lock
// and the joined-servers lock.
func homeMemberFirstContact(root string, issuer fleetmember.HomeVerifier, stackID, nodeRef, ownerRef string, now time.Time) error {
	servers, err := loadHomeJoinedServers(root)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	if slices.ContainsFunc(servers.Servers, func(entry homeJoinedServer) bool { return entry.Server.OwnerRef == ownerRef }) {
		return nil
	}
	pin, err := fleetmember.ReadMemberKeyPin(root, nodeRef)
	if err != nil {
		return err
	}
	switch {
	case pin.State == fleetmember.MemberKeyRevoked || slices.Contains(pin.RevokedKeyIDs, pin.KeyID):
		return fmt.Errorf("%w: node %s", fleetmember.ErrMemberRevoked, nodeRef)
	case pin.StackID != stackID || pin.Member.NodeRef != nodeRef:
		return fmt.Errorf("%w: node %s is pinned for StackInstance %q, not %q", ErrMemberJoinRenewal, nodeRef, pin.StackID, stackID)
	case pin.State != fleetmember.MemberKeyPinnedFirstContact:
		return fmt.Errorf("%w: the pin of node %s is %s but Home has no joined-server entry for %s; the registry does not match the pin", ErrMemberJoinRenewal, nodeRef, pin.State, ownerRef)
	}
	if _, err := fleetmember.RequirePinnedMemberKey(root, issuer, stackID, pin.Member, pin.KeyID, now); err != nil {
		return fmt.Errorf("%w: node %s has no valid certificate for its pinned key: %w", ErrMemberJoinRenewal, nodeRef, err)
	}
	return fmt.Errorf("%w: %s", ErrMemberNotIdentityJoined, ownerRef)
}

// currentHomeMemberEntry finds the one current joined-servers entry of
// ownerRef and requires it to be a member entry whose approved key the pin
// still holds, Owner-confirmed, with a valid certificate. The caller holds the
// pin lock and the joined-servers lock.
func currentHomeMemberEntry(root string, issuer fleetmember.HomeVerifier, stackID, nodeRef, ownerRef string, now time.Time) (homeJoinedServers, int, error) {
	servers, err := loadHomeJoinedServers(root)
	if errors.Is(err, fs.ErrNotExist) {
		return homeJoinedServers{}, 0, fmt.Errorf("%w: Home has no joined servers", ErrMemberJoinRenewal)
	}
	if err != nil {
		return homeJoinedServers{}, 0, err
	}
	index := -1
	for current, entry := range servers.Servers {
		if entry.Removed || entry.Server.OwnerRef != ownerRef {
			continue
		}
		if index >= 0 {
			return homeJoinedServers{}, 0, fmt.Errorf("%w: several current entries are %s", ErrMemberJoinRenewal, ownerRef)
		}
		index = current
	}
	if index < 0 {
		return homeJoinedServers{}, 0, fmt.Errorf("%w: %s has no current joined-server entry", ErrMemberJoinRenewal, ownerRef)
	}
	entry := servers.Servers[index]
	if entry.MemberKeyID == "" || entry.Server.NodeRef != nodeRef || entry.IntermediateSerial != "" {
		return homeJoinedServers{}, 0, fmt.Errorf("%w: %s is not a member entry", ErrMemberJoinRenewal, ownerRef)
	}
	pin, err := fleetmember.ReadMemberKeyPin(root, nodeRef)
	if err != nil {
		return homeJoinedServers{}, 0, err
	}
	switch {
	case pin.State == fleetmember.MemberKeyRevoked || slices.Contains(pin.RevokedKeyIDs, entry.MemberKeyID):
		return homeJoinedServers{}, 0, fmt.Errorf("%w: node %s", fleetmember.ErrMemberRevoked, nodeRef)
	case pin.KeyID != entry.MemberKeyID:
		return homeJoinedServers{}, 0, fmt.Errorf("%w: node %s is pinned to another key than its join was approved under", fleetmember.ErrMemberKeyPinned, nodeRef)
	case pin.State != fleetmember.MemberKeyPinnedOwnerConfirmed:
		return homeJoinedServers{}, 0, fmt.Errorf("%w: the pin of node %s is not Owner-confirmed", ErrMemberJoinRenewal, nodeRef)
	}
	member := fleetmember.MemberRef{SiteRef: entry.Server.SiteRef, NodeRef: nodeRef}
	if _, err := fleetmember.RequirePinnedMemberKey(root, issuer, stackID, member, entry.MemberKeyID, now); err != nil {
		return homeJoinedServers{}, 0, err
	}
	return servers, index, nil
}

// InstallHomeJoinRenewal runs on the Cloud member. It requires the fleet
// member custody and this member's own installed trust, and installs bundle
// only when the Home key the custody pinned signed it, it changes nothing but
// the times and the hostnames (and the issuer keys and revocations it
// carries), it carries no intermediate and no request nonce, and it is newer
// than the installed one in both times, valid now and at most 90 days long.
// An expired installed trust is renewed. The trust is written before the
// record, so an interruption leaves a valid, newer trust. Installing the
// installed trust again is a success and reported as such.
func InstallHomeJoinRenewal(root string, bundle HomeTrustBundle, now time.Time) (already bool, err error) {
	now = now.UTC()
	custody, err := fleetmember.LoadCustody(root)
	if fleetmember.IsNotMember(err) {
		return false, fmt.Errorf("%w: this workspace holds no fleet member custody", ErrMemberJoinInstall)
	}
	if err != nil {
		return false, err
	}
	// The installed bundle is read, compared and replaced under one lock, so
	// two renewals installed at once never roll back the newer one.
	release, err := lockHomeMemberJoin(root)
	if err != nil {
		return false, err
	}
	defer release()
	installed, err := loadHomeMemberTrust(root, custody)
	if err != nil {
		return false, fmt.Errorf("%w: no installed member identity bundle: %w", ErrMemberJoinInstall, err)
	}
	key, err := localevidence.LoadMemberEvidenceKey(root)
	if err != nil {
		return false, err
	}
	if sameHomeTrustBundle(installed, bundle) {
		refuse := func(reason string) error { return fmt.Errorf("%w: %s", ErrMemberJoinInstall, reason) }
		if err := checkHomeMemberBundle(bundle, custody, now, refuse); err != nil {
			return false, err
		}
		return true, writeHomeMemberJoinRecord(root, custody, key, bundle)
	}
	if err := verifyHomeJoinRenewal(bundle, installed, custody, now); err != nil {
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
	return false, writeHomeMemberJoinRecord(root, custody, key, bundle)
}

// signedByPinnedHome reports whether the Home key this member's fleet custody
// pinned signed bundle.
func signedByPinnedHome(bundle HomeTrustBundle, custody fleetmember.Custody) bool {
	public, err := base64.RawStdEncoding.Strict().DecodeString(custody.Verifier.PublicKey)
	return err == nil && len(public) == ed25519.PublicKeySize &&
		bundle.Schema == HomeTrustBundleSchema && bundle.OwnerRef == custody.Verifier.OwnerRef &&
		localevidence.VerifyHomeTrustBundleByPinnedOwner(homeTrustBundleBytes(bundle), bundle.Signature,
			custody.Verifier.OwnerRef, custody.Verifier.KeyID, ed25519.PublicKey(public)) == nil
}

// namesMember reports whether bundle was issued for this member's homelab,
// Site and node.
func namesMember(bundle HomeTrustBundle, custody fleetmember.Custody) bool {
	return bundle.Server.OwnerRef == custody.StackID+"/"+custody.Binding.NodeRef &&
		bundle.Server.SiteRef == custody.Binding.SiteRef && bundle.Server.NodeRef == custody.Binding.NodeRef
}

// verifyHomeJoinRenewal is the whole check of a renewal against the installed
// member bundle and the member custody. Each refusal is ErrMemberJoinInstall
// with its reason.
//
//nolint:gocyclo // One ordered list of independent refusals.
func verifyHomeJoinRenewal(bundle, installed HomeTrustBundle, custody fleetmember.Custody, now time.Time) error {
	refuse := func(reason string) error { return fmt.Errorf("%w: %s", ErrMemberJoinInstall, reason) }
	if installed.OwnerRef != custody.Verifier.OwnerRef || !signedByPinnedHome(bundle, custody) {
		return refuse("signature: not signed by the pinned Home key")
	}
	if bundle.IntermediateCertificatePEM != "" || installed.IntermediateCertificatePEM != "" {
		return refuse("intermediate: a member bundle carries no intermediate CA")
	}
	if bundle.RequestNonce != "" {
		return refuse("nonce: a renewal answers no request")
	}
	same := func(a, b string) bool { return subtle.ConstantTimeCompare([]byte(a), []byte(b)) == 1 }
	if bundle.AuthoritySiteRef != installed.AuthoritySiteRef || bundle.Server.OwnerRef != installed.Server.OwnerRef ||
		bundle.Server.SiteRef != installed.Server.SiteRef || bundle.Server.NodeRef != installed.Server.NodeRef ||
		bundle.Server.LANAddress != installed.Server.LANAddress || !same(bundle.ClientKeyThumbprint, installed.ClientKeyThumbprint) ||
		bundle.IdentityDomain != installed.IdentityDomain || bundle.IdentitySubdomainPrefix != installed.IdentitySubdomainPrefix ||
		bundle.IdentitySignInHost != installed.IdentitySignInHost ||
		!same(bundle.RootCertificatePEM, installed.RootCertificatePEM) || !namesMember(bundle, custody) {
		return refuse("identity: the Authority, member, client key, identity domain or root changed")
	}
	if err := checkHomeMemberBundle(bundle, custody, now, refuse); err != nil {
		return err
	}
	if !bundle.IssuedAt.After(installed.IssuedAt) || !bundle.ExpiresAt.After(installed.ExpiresAt) {
		return refuse("times: not newer than the installed bundle")
	}
	return nil
}

// checkHomeMemberBundle is what a first trust and a renewal have in common:
// the pinned Home key signed it for this member, without an intermediate, for
// names inside the homelab's domain, valid now, with the Authority's own
// issuer and origins.
//
//nolint:gocyclo // One ordered list of independent refusals.
func checkHomeMemberBundle(bundle HomeTrustBundle, custody fleetmember.Custody, now time.Time, refuse func(string) error) error {
	if !signedByPinnedHome(bundle, custody) {
		return refuse("signature: not signed by the pinned Home key")
	}
	if bundle.IntermediateCertificatePEM != "" {
		return refuse("intermediate: a member bundle carries no intermediate CA")
	}
	if !namesMember(bundle, custody) || bundle.AuthoritySiteRef != custody.Authority.SiteRef || bundle.Server.LANAddress != "" {
		return refuse("identity: issued for another homelab, Site or node")
	}
	address := bundle.identityAddress()
	if bundle.Server.Hostnames == nil || !validHomeMemberHostnames(bundle.Server.Hostnames) {
		return refuse("hostnames: 0 to 32 sorted, unique, lowercase DNS names")
	}
	if homeJoinHostnamesAllowed(bundle.Server.OwnerRef, bundle.Server.Hostnames, address, homeJoinIdentityNames(address), homeJoinedServers{}, now) != nil {
		return refuse("hostnames: outside the homelab domain or over an identity name")
	}
	if bundle.IssuedAt.Location() != time.UTC || bundle.ExpiresAt.Location() != time.UTC || !bundle.ExpiresAt.After(bundle.IssuedAt) ||
		bundle.ExpiresAt.Sub(bundle.IssuedAt) > homeMemberJoinLifetime {
		return refuse("times: not UTC, or not a life of at most 90 days")
	}
	if bundle.IssuedAt.After(now.Add(HomeClockLeeway)) || !now.Before(bundle.ExpiresAt) {
		return refuse("times: not valid now")
	}
	if verifyHomeJoinIssuer(bundle) != nil {
		return refuse("issuer: the device issuer or Pocket ID pin is invalid")
	}
	hub := "https://" + address.ServiceHost("base")
	if !validHomeJoinOrigins(bundle, address, hub) {
		return refuse("origins: the Hub or Pocket ID origin is not the Authority's")
	}
	if bundle.AuthorityLANAddress != "" {
		if parsed, parseErr := netip.ParseAddr(bundle.AuthorityLANAddress); parseErr != nil || parsed.String() != bundle.AuthorityLANAddress || !ObservedLANAddress(bundle.AuthorityLANAddress) {
			return refuse("origins: the Authority LAN address is invalid")
		}
	}
	return nil
}

// requireHomeMemberPin runs RequirePinnedMemberKey for request under the pin
// lock and returns the certified member key.
func requireHomeMemberPin(root string, issuer fleetmember.HomeVerifier, request HomeMemberJoinRequest, now time.Time) (ed25519.PublicKey, error) {
	release, err := fleetmember.LockMemberKeyPins(root)
	if err != nil {
		return nil, err
	}
	defer release()
	return fleetmember.RequirePinnedMemberKey(root, issuer, request.StackID, request.Member, request.MemberKeyID, now)
}

// homeMemberBundleSigner is what Home signs a member bundle from: its Owner
// custody, current public trust, identity address, Authority record and
// device credential issuer.
type homeMemberBundleSigner struct {
	material  localevidence.HomeJoinIssuerMaterial
	trust     HomePublicTrust
	address   localevidence.IdentityRuntimeAddress
	authority localevidence.HomeAuthorityPublic
	device    homeDeviceIssuer
	reserved  []string
}

// loadHomeMemberBundleSigner loads the signer and refuses an issuer other
// than Home's own Owner key: the member certificate it checks must be one
// this Home issued.
func loadHomeMemberBundleSigner(root string, issuer fleetmember.HomeVerifier, now time.Time) (homeMemberBundleSigner, error) {
	material, err := localevidence.LoadHomeJoinIssuerMaterial(root)
	if err != nil {
		return homeMemberBundleSigner{}, err
	}
	if issuer.OwnerRef != material.OwnerRef || issuer.KeyID != material.KeyID {
		return homeMemberBundleSigner{}, errors.New("identity: the member certificate issuer is not this Home's Owner key")
	}
	trust, err := loadCurrentHomeTrust(root, now)
	if err != nil {
		return homeMemberBundleSigner{}, errors.New("identity: no current Home trust; run 'stackkit device trust' on the Authority first")
	}
	address, err := homeIdentityAddress(root)
	if err != nil {
		return homeMemberBundleSigner{}, err
	}
	authority, err := homeAuthority(root)
	if err != nil {
		return homeMemberBundleSigner{}, err
	}
	device, err := loadHomeDeviceIssuer(root)
	if err != nil {
		return homeMemberBundleSigner{}, errors.New("identity: the Authority has no device credential issuer yet; enroll a device first")
	}
	reserved := append(homeJoinIdentityNames(address), loadHomeAuthorityHosts(root)...)
	return homeMemberBundleSigner{material: material, trust: trust, address: address, authority: authority, device: device, reserved: reserved}, nil
}

// hostnamesAllowed checks hostnames against the identity names, Authority
// hosts and the names of other current joined servers in the registry.
func (s homeMemberBundleSigner) hostnamesAllowed(root, ownerRef string, hostnames []string, now time.Time) error {
	servers, err := loadHomeJoinedServers(root)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	return homeJoinHostnamesAllowed(ownerRef, hostnames, s.address, s.reserved, servers, now)
}

// sign builds and signs one member bundle: no intermediate, issued at issued
// and valid for 90 days.
func (s homeMemberBundleSigner) sign(root string, server HomeJoinServer, thumbprint, nonce string, issued time.Time) (HomeTrustBundle, error) {
	bundle := HomeTrustBundle{
		Schema: HomeTrustBundleSchema, AuthoritySiteRef: s.authority.SiteRef, OwnerRef: s.material.OwnerRef, OwnerSubject: s.trust.PocketID.Subject,
		RootCertificatePEM: s.material.RootCertificatePEM, OwnerCertificatePEM: s.material.OwnerCertificatePEM,
		PocketID: s.trust.PocketID, RevokedSubjects: append([]string{}, s.trust.RevokedSubjects...),
		DeviceIssuer: HomeJoinDeviceIssuer{
			Issuer: s.device.issuer, Audience: s.device.audience, KeyID: s.device.keyID,
			Key: jose.JSONWebKey{Key: s.device.key, KeyID: s.device.keyID, Algorithm: string(jose.EdDSA), Use: "sig"},
		},
		IdentityDomain: s.address.Domain, IdentitySubdomainPrefix: s.address.SubdomainPrefix, IdentitySignInHost: s.address.OwnSignInHost(), AuthorityLANAddress: s.authority.LANSiteAddress,
		VerificationState: "https://" + s.address.ServiceHost("base") + HomeJoinedStatePath,
		Server:            server, ClientKeyThumbprint: thumbprint, RequestNonce: nonce,
		IssuedAt: issued, ExpiresAt: issued.Add(homeMemberJoinLifetime),
	}
	signature, err := localevidence.SignHomeTrustBundle(root, homeTrustBundleBytes(bundle))
	if err != nil {
		return HomeTrustBundle{}, err
	}
	bundle.Signature = signature
	return bundle, nil
}

// homeMemberJoinedRoom loads the joined-servers registry without the entries
// of ownerRef and refuses it with ErrHomeRegistryFull when it has no room for
// one more; it writes nothing.
func homeMemberJoinedRoom(root, ownerRef string) (homeJoinedServers, error) {
	servers, err := loadHomeJoinedServers(root)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return homeJoinedServers{}, err
	}
	servers.Servers = slices.DeleteFunc(servers.Servers, func(other homeJoinedServer) bool {
		return other.Server.OwnerRef == ownerRef
	})
	if len(servers.Servers) >= homeJoinMaxServers {
		return homeJoinedServers{}, ErrHomeRegistryFull
	}
	return servers, nil
}

// homeMemberJoinedRegistry returns the joined-servers registry with entry
// recorded, replacing every entry with the same owner reference, or
// ErrHomeRegistryFull; it writes nothing. The caller holds the joined-servers
// lock when it writes the result.
func homeMemberJoinedRegistry(root string, entry homeJoinedServer) ([]byte, error) {
	servers, err := homeMemberJoinedRoom(root, entry.Server.OwnerRef)
	if err != nil {
		return nil, err
	}
	servers.Servers = append(servers.Servers, entry)
	sort.Slice(servers.Servers, func(i, j int) bool { return servers.Servers[i].Server.OwnerRef < servers.Servers[j].Server.OwnerRef })
	return json.Marshal(servers)
}

// splitHomeMemberOwnerRef splits <stackId>/<nodeRef> at its last slash; the
// node reference must be one StackSpec node ID.
func splitHomeMemberOwnerRef(ownerRef string) (string, string, bool) {
	cut := strings.LastIndex(ownerRef, "/")
	if cut <= 0 || !homeJoinRefPattern.MatchString(ownerRef) {
		return "", "", false
	}
	stackID, nodeRef := ownerRef[:cut], ownerRef[cut+1:]
	return stackID, nodeRef, strings.TrimSpace(stackID) == stackID && fleetmember.ValidMemberRef(nodeRef)
}

// validHomeMemberHostnames admits 0 to 32 sorted, unique, lowercase DNS
// names; the homelab domain and reservations are checked separately.
func validHomeMemberHostnames(hostnames []string) bool {
	if len(hostnames) > homeJoinMaxHostnames || !slices.IsSorted(hostnames) {
		return false
	}
	for index, host := range hostnames {
		if len(host) > 253 || !homeJoinHostname.MatchString(host) || (index > 0 && hostnames[index-1] == host) {
			return false
		}
	}
	return true
}
