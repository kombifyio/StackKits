package identity

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/go-jose/go-jose/v4"
	"github.com/kombifyio/stackkits/internal/fleetmember"
	"github.com/kombifyio/stackkits/internal/localevidence"
	"github.com/kombifyio/stackkits/internal/resolvedplan"
)

// One Authority across servers (homelab identity target §4, §14.1, P2).
// Several servers exist only under Homelab; the server that runs Pocket ID
// is the Authority and every further server joins it:
//
//  1. The joining server prepares a join request (PrepareHomeJoin): its own
//     server identity, the hostnames it serves, a fresh P-256 key for its
//     intermediate CA (host custody) and an Ed25519 key that authenticates
//     its verification-state reads (verification custody).
//  2. Homelab carries the request to the Authority, whose console raises
//     an Owner step-up of class join for exactly this request; the Owner
//     approves with a passkey in the Hub (ApproveHomeJoin). The Authority's
//     step-ca root then signs the intermediate (DNS subtrees of the server's
//     hostnames, every IP range and the identity names excluded, path length
//     0, 90 days) and its Owner key signs the trust bundle: issuer, keys,
//     Owner subject, root, revocation feed.
//  3. Homelab carries the bundle back; the joining server's console shows
//     the root fingerprint, the Owner confirms it, and InstallHomeJoin
//     verifies every signature and constraint before it installs the trust.
//
// Homelab only carries both documents: it can neither forge nor widen one.
const (
	HomeJoinRequestSchema = "stackkit.homelab-join-request/v1"
	HomeTrustBundleSchema = "stackkit.homelab-trust-bundle/v1"

	// HomeJoinedStatePath is the Authority's verification-state route on the
	// Hub host for joined servers.
	HomeJoinedStatePath = "/api/v1/identity/home/joined/state"

	homeJoinDir            = ".stackkit/custody/home-join"
	homeJoinKeyPath        = homeJoinDir + "/intermediate-key.json"
	homeJoinRequestPath    = homeJoinDir + "/request.json"
	homeJoinIntermediate   = homeJoinDir + "/intermediate.crt"
	homeJoinClientKeyPath  = ".stackkit/custody/home-verifier/join-client-key.json"
	homeJoinedTrustPath    = ".stackkit/custody/home-verifier/joined-trust.json"
	homeJoinedServersPath  = ".stackkit/custody/home-verifier/joined-servers.json"
	homeJoinKeySchema      = "stackkit.homelab-join-key/v1"
	homeJoinedServerSchema = "stackkit.homelab-joined-servers/v1"
	homeJoinMaxHostnames   = 32
	homeJoinMaxBytes       = 64 << 10
	homeJoinMaxServers     = 64
	homeJoinRequestMaxAge  = 24 * time.Hour
	// homeJoinEarlierKeyPath keeps the state-read key of the join a server left,
	// until it has joined again.
	homeJoinEarlierKeyPath = homeJoinDir + "/earlier-client-key.json"
	homeJoinSameServer     = "stackkit-join-same-server/v1\x00"
	homeJoinNonceRandom    = 24
)

var (
	// ErrHomeJoinRefused is the one answer to a join request or trust bundle
	// that does not verify, does not match or is not allowed.
	ErrHomeJoinRefused = errors.New("identity: the join request or trust bundle was refused")
	homeJoinRefPattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._:/-]{0,127}$`)
	homeJoinHostname   = regexp.MustCompile(`^(?:[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?\.)+[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?$`)
)

// HomeJoinServer is the joining server as it identifies itself: its own
// lifecycle identity (ownerRef, site and node) and the names it serves.
type HomeJoinServer struct {
	OwnerRef  string   `json:"ownerRef"`
	SiteRef   string   `json:"siteRef"`
	NodeRef   string   `json:"nodeRef"`
	Hostnames []string `json:"hostnames"`
	// LANAddress is where the server's own LAN resolver says it answers. The
	// Owner approves it with the request; the homelab zone points the
	// server's names only there.
	LANAddress string `json:"lanAddress,omitempty"`
}

// HomeJoinRequest is what the joining server sends to the Authority. It holds
// public keys only, and the Authority root fingerprint the Owner entered on
// the joining server.
type HomeJoinRequest struct {
	Schema                string          `json:"schema"`
	Server                HomeJoinServer  `json:"server"`
	AuthorityRoot         string          `json:"authorityRoot"`
	IntermediatePublicKey string          `json:"intermediatePublicKey"`
	ClientKey             jose.JSONWebKey `json:"clientKey"`
	RequestedAt           time.Time       `json:"requestedAt"`
	Nonce                 string          `json:"nonce"`
}

type homeJoinPrivateKey struct {
	Schema string `json:"schema"`
	Kind   string `json:"kind"`
	PKCS8  string `json:"pkcs8"`
}

// PrepareHomeJoin runs on the joining server's host. authorityRoot is the
// root fingerprint the Owner read at the Authority and entered here; only a
// bundle under that root ever installs. It generates the intermediate CA key
// into host custody and the state-read key into verification custody and
// returns the request Homelab carries. A server that already holds an
// Authority's device registry, or already joined, cannot request.
func PrepareHomeJoin(root string, hostnames []string, authorityRoot string, now time.Time) (HomeJoinRequest, error) {
	owner, err := localevidence.LoadOwnerCustody(root)
	if err != nil {
		return HomeJoinRequest{}, err
	}
	if homeActsAsAuthority(root) {
		return HomeJoinRequest{}, errors.New("identity: this server already is an Authority with enrolled devices; a further server joins without its own registry")
	}
	if homeJoined(root) {
		return HomeJoinRequest{}, errors.New("identity: this server already joined an Authority; run 'stackkit identity join leave' first")
	}
	// A server joins before its first apply: its core then starts on the
	// joined intermediate, and no ingress certificate of its own root remains.
	if _, err := os.Stat(filepath.Join(root, ".stackkit", "runtime", "basement-core", "compose.yaml")); err == nil {
		return HomeJoinRequest{}, errors.New("identity: this server's core is already applied; a server joins after stackkit init and before its first apply")
	}
	intermediate, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return HomeJoinRequest{}, err
	}
	client, clientPrivate, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return HomeJoinRequest{}, err
	}
	publicDER, err := x509.MarshalPKIXPublicKey(&intermediate.PublicKey)
	if err != nil {
		return HomeJoinRequest{}, err
	}
	first, err := homeRandomID()
	if err != nil {
		return HomeJoinRequest{}, err
	}
	second, err := homeRandomID()
	if err != nil {
		return HomeJoinRequest{}, err
	}
	thumbprint, err := homeKeyThumbprint(client)
	if err != nil {
		return HomeJoinRequest{}, err
	}
	request := HomeJoinRequest{
		Schema: HomeJoinRequestSchema, AuthorityRoot: strings.ToLower(strings.TrimSpace(authorityRoot)),
		Server:                HomeJoinServer{OwnerRef: owner.OwnerRef, SiteRef: owner.Binding.SiteRef, NodeRef: owner.Binding.NodeRef, Hostnames: normalizeHomeJoinHostnames(hostnames)},
		IntermediatePublicKey: string(pem.EncodeToMemory(&pem.Block{Type: "PUBLIC KEY", Bytes: publicDER})),
		ClientKey:             jose.JSONWebKey{Key: client, KeyID: thumbprint, Algorithm: string(jose.EdDSA), Use: "sig"},
		RequestedAt:           now.UTC().Truncate(time.Second), Nonce: first + second,
	}
	earlier := earlierHomeJoinKey(root)
	if !validHomeJoinRequest(request) || len(HomeJoinSummary(request)) > homeStepUpSummaryMax {
		return HomeJoinRequest{}, errors.New("identity: a join request needs the Authority's root fingerprint (64 hex characters), this server's owner, site and node references and 1 to 32 lowercase hostnames that fit the Owner's approval text")
	}
	// The joined core serves step-ca and TinyAuth under this server's own
	// domain, so the intermediate must cover those names.
	if own, ownErr := localevidence.LocalIdentityRuntimeAddress(root); ownErr == nil {
		if _, address, siteErr := localevidence.BasementLANDNSSite(root); siteErr == nil {
			request.Server.LANAddress = address.String()
			if !validHomeJoinRequest(request) || len(HomeJoinSummary(request)) > homeStepUpSummaryMax {
				return HomeJoinRequest{}, errors.New("identity: this server's LAN address is not a private address the homelab zone can name")
			}
		}
		ownDomain := strings.TrimSuffix(strings.ToLower(strings.TrimSpace(own.Domain)), ".")
		for _, name := range localevidence.JoinedCoreNames(ownDomain) {
			if !slices.ContainsFunc(request.Server.Hostnames, func(tree string) bool { return name == tree || strings.HasSuffix(name, "."+tree) }) {
				return HomeJoinRequest{}, errors.New("identity: include this server's own domain " + ownDomain + " as a hostname: its joined core serves " + name)
			}
		}
		if resolvedplan.IsLocalOnlyChildZone(ownDomain) {
			for _, host := range request.Server.Hostnames {
				if host != ownDomain && !strings.HasSuffix(host, "."+ownDomain) {
					return HomeJoinRequest{}, errors.New("identity: a local-only joined server on " + ownDomain + " may request hostnames only inside " + ownDomain + ", not " + host)
				}
			}
		}
	}
	if earlier != nil {
		request.Nonce = signHomeJoinSameServer(earlier, request)
	}
	if err := writeHomeJoinKey(root, homeJoinKeyPath, "intermediate-ca", intermediate); err != nil {
		return HomeJoinRequest{}, err
	}
	if err := writeHomeJoinKey(root, homeJoinClientKeyPath, "state-read", clientPrivate); err != nil {
		return HomeJoinRequest{}, err
	}
	raw, err := json.Marshal(request)
	if err != nil {
		return HomeJoinRequest{}, err
	}
	return request, writeHomePrivate(root, homeJoinRequestPath, raw, false)
}

// earlierHomeJoinKey is the state-read key of the join this server left, if it
// had one. The key in place belongs to that join as long as no request is
// pending; a request repeated before it was answered finds it kept aside.
func earlierHomeJoinKey(root string) ed25519.PrivateKey {
	if key, err := loadHomeJoinKey(root, homeJoinEarlierKeyPath, "state-read"); err == nil {
		private, _ := key.(ed25519.PrivateKey)
		return private
	}
	if _, err := readHomePrivate(root, homeJoinRequestPath, homeJoinMaxBytes); !errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	key, err := loadHomeJoinKey(root, homeJoinClientKeyPath, "state-read")
	if err != nil {
		return nil
	}
	private, ok := key.(ed25519.PrivateKey)
	if !ok || writeHomeJoinKey(root, homeJoinEarlierKeyPath, "state-read", private) != nil {
		return nil
	}
	return private
}

// homeJoinSameServerBytes are what a server that joined before signs with the key
// of that join: the whole request, its new keys and names included, with the
// random part of the nonce.
func homeJoinSameServerBytes(request HomeJoinRequest) []byte {
	request.Nonce = request.Nonce[:homeJoinNonceRandom]
	raw, _ := json.Marshal(request)
	return append([]byte(homeJoinSameServer), raw...)
}

// signHomeJoinSameServer returns the nonce of a request that proves the server
// was joined before: the random part and the signature. An Authority on an earlier
// release reads requests strictly and would refuse another field; to it this is a
// nonce like any other.
func signHomeJoinSameServer(key ed25519.PrivateKey, request HomeJoinRequest) string {
	return request.Nonce[:homeJoinNonceRandom] + base64.RawURLEncoding.EncodeToString(ed25519.Sign(key, homeJoinSameServerBytes(request)))
}

// provesSameHomeJoinServer reports a request signed with the state-read key the
// Owner approved for entry. The owner reference alone proves nothing: every joined
// server reads those of all others in its state.
func provesSameHomeJoinServer(entry homeJoinedServer, request HomeJoinRequest) bool {
	key, ok := entry.ClientKey.Key.(ed25519.PublicKey)
	if !ok || len(key) != ed25519.PublicKeySize || len(request.Nonce) <= homeJoinNonceRandom {
		return false
	}
	signature, err := base64.RawURLEncoding.Strict().DecodeString(request.Nonce[homeJoinNonceRandom:])
	return err == nil && len(signature) == ed25519.SignatureSize && ed25519.Verify(key, homeJoinSameServerBytes(request), signature)
}

// homeJoinReplacement is what an approval does to an entry that is still joined
// under the same owner reference.
type homeJoinReplacement struct {
	// Entry names the replaced approval, Text its server as the Owner reads it.
	Entry, Text string
	// Same is true only with proof that it is the same server.
	Same bool
	// Apps is what happens to the phone apps with a personal address there: "",
	// "go on" or "must be set up again".
	Apps string
}

// homeJoinReplaces returns what recording server would replace, or nothing. same
// decides whether the entry's own server asks.
func homeJoinReplaces(root string, server HomeJoinServer, same func(homeJoinedServer) bool, now time.Time) (homeJoinReplacement, error) {
	servers, err := loadHomeJoinedServers(root)
	if errors.Is(err, fs.ErrNotExist) {
		return homeJoinReplacement{}, nil
	}
	if err != nil {
		return homeJoinReplacement{}, err
	}
	index := slices.IndexFunc(servers.Servers, func(entry homeJoinedServer) bool {
		return !entry.Removed && entry.Server.OwnerRef == server.OwnerRef
	})
	if index < 0 {
		return homeJoinReplacement{}, nil
	}
	entry := servers.Servers[index]
	replaced := homeJoinReplacement{
		Entry: entry.IntermediateSerial + "\x00" + entry.ClientKey.KeyID, Text: homeJoinServerText(entry.Server), Same: same(entry),
		Apps: homeJoinedAppAddressesAfter(root, entry, server, same(entry), now),
	}
	return replaced, nil
}

// homeJoinServerText names a joined server by what tells it from others: every
// Basement server is node main.
func homeJoinServerText(server HomeJoinServer) string {
	text := server.NodeRef
	if server.LANAddress != "" {
		text += " at " + server.LANAddress
	}
	if names := strings.Join(server.Hostnames, ", "); len(server.Hostnames) > 1 && len(names) > homeStepUpSummaryMax {
		text += fmt.Sprintf(" as %s +%d", server.Hostnames[0], len(server.Hostnames)-1)
	} else if names != "" {
		text += " as " + names
	}
	return text
}

// withHomeJoinReplacement adds to an approval text which joined server the
// approval replaces, before the request code that ends it.
func withHomeJoinReplacement(summary string, replaced homeJoinReplacement) string {
	if replaced.Entry == "" {
		return summary
	}
	text := "; replaces " + replaced.Text + ", not shown to be the same server"
	if replaced.Same {
		text = "; replaces " + replaced.Text + ", the same server"
	}
	if replaced.Apps != "" {
		text += "; phone apps " + replaced.Apps
	}
	at := strings.LastIndex(summary, " (request ")
	return summary[:at] + text + summary[at:]
}

// errHomeJoinReplacementChanged ends an approval whose text was no longer true.
var errHomeJoinReplacementChanged = errors.New("identity: the server this join replaces changed while the Owner was approving; approve the request again")

// HomeJoinRequestCode is the short digest of a request both consoles show:
// the joining server when it writes the request and the Hub in the Owner's
// step-up, so a carrier that swapped a key or a hostname is seen.
func HomeJoinRequestCode(request HomeJoinRequest) string {
	raw, _ := json.Marshal(request)
	sum := sha256.Sum256(raw)
	code := hex.EncodeToString(sum[:8])
	return code[0:4] + "-" + code[4:8] + "-" + code[8:12] + "-" + code[12:16]
}

// ParseHomeJoinRequest decodes a carried join request strictly.
func ParseHomeJoinRequest(raw []byte) (HomeJoinRequest, error) {
	var request HomeJoinRequest
	if len(raw) == 0 || len(raw) > homeJoinMaxBytes || decodeHomeJoinStrict(raw, &request) != nil || !validHomeJoinRequest(request) {
		return HomeJoinRequest{}, ErrHomeJoinRefused
	}
	return request, nil
}

// HomeJoinAction is the step-up action of class join for exactly this
// request on this Authority: the Owner's passkey approves these hostnames,
// these keys and this server, nothing else.
func HomeJoinAction(root string, request HomeJoinRequest) (HomeStepUpAction, error) {
	authority, err := homeAuthority(root)
	if err != nil {
		return HomeStepUpAction{}, err
	}
	return NewHomeStepUpAction(HomeStepUpJoin, struct {
		AuthoritySiteRef string          `json:"authoritySiteRef"`
		Request          HomeJoinRequest `json:"request"`
	}{authority.SiteRef, request})
}

// homeStepUpSummaryMax is the longest text a step-up request carries.
const homeStepUpSummaryMax = 200

// homeStepUpTextMax is the longest text the Owner is shown: a summary and the
// joined server its approval replaces. The longest node, address and host name fit
// with everything the Owner has to know, so nothing of it is ever cut.
const homeStepUpTextMax = 4 * homeStepUpSummaryMax

// HomeJoinSummary is the text the Hub shows the Owner for the step-up: the
// server, every hostname and the request code. A request whose text does
// not fit is refused, never shortened.
func HomeJoinSummary(request HomeJoinRequest) string {
	server := request.Server.NodeRef
	if request.Server.LANAddress != "" {
		server += " at " + request.Server.LANAddress
	}
	return "Join " + server + " as " + strings.Join(request.Server.Hostnames, ", ") + " (request " + HomeJoinRequestCode(request) + ")"
}

// ApproveHomeJoin runs on the Authority's host, which holds the Owner
// custody. approve must prove the Owner's passkey step-up for exactly
// HomeJoinAction(request) (VerifyHomeStepUp through the console's request);
// only then does the root sign the intermediate and the Owner key the
// bundle. The joined server is recorded for the verification-state route
// and the Hub's launch hosts.
func ApproveHomeJoin(ctx context.Context, root string, request HomeJoinRequest, approve func(context.Context, HomeStepUpAction, string) error, now time.Time) (HomeTrustBundle, error) {
	now = now.UTC()
	if !validHomeJoinRequest(request) || now.Sub(request.RequestedAt) > homeJoinRequestMaxAge || request.RequestedAt.After(now.Add(HomeClockLeeway)) ||
		len(HomeJoinSummary(request)) > homeStepUpSummaryMax {
		return HomeTrustBundle{}, ErrHomeJoinRefused
	}
	material, err := localevidence.LoadHomeJoinIssuerMaterial(root)
	if err != nil {
		return HomeTrustBundle{}, err
	}
	if request.Server.OwnerRef == material.OwnerRef {
		return HomeTrustBundle{}, errors.New("identity: the Authority cannot join itself")
	}
	rootCert, err := localevidence.ParseHomeJoinRoot(material.RootCertificatePEM)
	if err != nil || localevidence.HomeJoinRootFingerprint(rootCert) != request.AuthorityRoot {
		return HomeTrustBundle{}, errors.New("identity: the joining server pinned another Authority's root; the Owner enters this Authority's root fingerprint there")
	}
	trust, err := loadCurrentHomeTrust(root, now)
	if err != nil {
		return HomeTrustBundle{}, errors.New("identity: no current Home trust; run 'stackkit device trust' on the Authority first")
	}
	address, err := homeIdentityAddress(root)
	if err != nil {
		return HomeTrustBundle{}, err
	}
	authority, err := homeAuthority(root)
	if err != nil {
		return HomeTrustBundle{}, err
	}
	issuer, err := loadHomeDeviceIssuer(root)
	if err != nil {
		return HomeTrustBundle{}, errors.New("identity: the Authority has no device credential issuer yet; enroll a device first")
	}
	public, err := parseHomeJoinIntermediateKey(request.IntermediatePublicKey)
	if err != nil {
		return HomeTrustBundle{}, err
	}
	excluded := homeJoinIdentityNames(address)
	reserved := append(slices.Clone(excluded), loadHomeAuthorityHosts(root)...)
	check := func() error {
		servers, loadErr := loadHomeJoinedServers(root)
		if loadErr != nil && !errors.Is(loadErr, fs.ErrNotExist) {
			return loadErr
		}
		if err := refuseHomeMemberRef(root, servers, request.Server.OwnerRef); err != nil {
			return err
		}
		return homeJoinHostnamesAllowed(request.Server.OwnerRef, request.Server.Hostnames, address, reserved, servers, now)
	}
	if err := check(); err != nil {
		return HomeTrustBundle{}, err
	}
	same := func(entry homeJoinedServer) bool { return provesSameHomeJoinServer(entry, request) }
	replaced, err := homeJoinReplaces(root, request.Server, same, now)
	if err != nil {
		return HomeTrustBundle{}, err
	}
	action, err := HomeJoinAction(root, request)
	if err != nil {
		return HomeTrustBundle{}, err
	}
	if approve == nil {
		return HomeTrustBundle{}, ErrHomeStepUpDenied
	}
	if err := approve(ctx, action, withHomeJoinReplacement(HomeJoinSummary(request), replaced)); err != nil {
		return HomeTrustBundle{}, err
	}
	// The approval took up to five minutes; another join may have taken a
	// name meanwhile, so the names are checked again under the registry lock.
	release, err := localevidence.AcquireCustodyLock(root, homeJoinedServersPath, homeJoinedServersLockAttempts)
	if err != nil {
		return HomeTrustBundle{}, err
	}
	defer release()
	if err := check(); err != nil {
		return HomeTrustBundle{}, err
	}
	// The Owner approved what the text said.
	if current, currentErr := homeJoinReplaces(root, request.Server, same, now); currentErr != nil {
		return HomeTrustBundle{}, currentErr
	} else if current != replaced {
		return HomeTrustBundle{}, errHomeJoinReplacementChanged
	}
	// A removed server whose sign-in clients could not be deleted then does not
	// return with them: they end before it is current again.
	if servers, loadErr := loadHomeJoinedServers(root); loadErr == nil && slices.ContainsFunc(servers.Servers, func(entry homeJoinedServer) bool {
		return entry.Removed && entry.Server.OwnerRef == request.Server.OwnerRef
	}) {
		if _, err := endHomeJoinedClients(ctx, root, request.Server); err != nil {
			return HomeTrustBundle{}, fmt.Errorf("identity: the sign-in clients of the removed server are not confirmed deleted: %w", err)
		}
	}
	der, err := localevidence.IssueHomeJoinIntermediate(root, localevidence.HomeJoinIntermediateRequest{
		CommonName: "StackKits intermediate " + request.Server.NodeRef, PublicKey: public,
		Permitted: request.Server.Hostnames, Excluded: excluded,
	}, now)
	if err != nil {
		return HomeTrustBundle{}, err
	}
	intermediate, err := x509.ParseCertificate(der)
	if err != nil {
		return HomeTrustBundle{}, err
	}
	bundle := HomeTrustBundle{
		Schema: HomeTrustBundleSchema, AuthoritySiteRef: authority.SiteRef, OwnerRef: material.OwnerRef, OwnerSubject: trust.PocketID.Subject,
		RootCertificatePEM: material.RootCertificatePEM, OwnerCertificatePEM: material.OwnerCertificatePEM,
		PocketID: trust.PocketID, RevokedSubjects: append([]string{}, trust.RevokedSubjects...),
		DeviceIssuer: HomeJoinDeviceIssuer{
			Issuer: issuer.issuer, Audience: issuer.audience, KeyID: issuer.keyID,
			Key: jose.JSONWebKey{Key: issuer.key, KeyID: issuer.keyID, Algorithm: string(jose.EdDSA), Use: "sig"},
		},
		IdentityDomain: address.Domain, IdentitySubdomainPrefix: address.SubdomainPrefix, IdentitySignInHost: address.OwnSignInHost(), AuthorityLANAddress: authority.LANSiteAddress,
		VerificationState: "https://" + address.ServiceHost("base") + HomeJoinedStatePath,
		Server:            request.Server, ClientKeyThumbprint: request.ClientKey.KeyID, RequestNonce: request.Nonce,
		IntermediateCertificatePEM: string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})),
		IssuedAt:                   now.Truncate(time.Second), ExpiresAt: intermediate.NotAfter.UTC(),
	}
	if bundle.Signature, err = localevidence.SignHomeTrustBundle(root, homeTrustBundleBytes(bundle)); err != nil {
		return HomeTrustBundle{}, err
	}
	if err := recordHomeJoinedServer(root, request, intermediate, now); err != nil {
		return HomeTrustBundle{}, err
	}
	return bundle, nil
}

// refuseHomeMemberRef refuses the reference of a Cloud member, joined, removed or
// only pinned: a member joins with its own pinned key and never this way. Its
// reference is <StackInstance>/<node>; an ordinary server's may hold a slash too, so
// only the record of a member decides.
func refuseHomeMemberRef(root string, servers homeJoinedServers, ref string) error {
	refused := errors.New("identity: the request names a Cloud server of this homelab as itself")
	if slices.ContainsFunc(servers.Servers, func(entry homeJoinedServer) bool { return entry.MemberKeyID != "" && entry.Server.OwnerRef == ref }) {
		return refused
	}
	cut := strings.LastIndex(ref, "/")
	if cut < 0 || !fleetmember.ValidMemberRef(ref[cut+1:]) {
		return nil
	}
	pin, err := fleetmember.ReadMemberKeyPin(root, ref[cut+1:])
	if errors.Is(err, fleetmember.ErrMemberUnpinned) || err == nil && pin.StackID != ref[:cut] {
		return nil
	}
	return errors.Join(refused, err)
}

// homeJoinIdentityNames are the Authority's identity names a further
// server's intermediate never covers: Pocket ID, the Hub, TinyAuth and the
// LAN enrollment listener.
func homeJoinIdentityNames(address localevidence.IdentityRuntimeAddress) []string {
	names := []string{address.ServiceHost("id"), address.ServiceHost("base"), address.ServiceHost("auth")}
	if host := address.OwnSignInHost(); host != "" {
		names = append(names, host)
	}
	if homeJoinHostname.MatchString(HomeEnrollmentServerName) {
		names = append(names, HomeEnrollmentServerName)
	}
	return names
}

// homeJoinHostnamesAllowed admits only names inside the homelab domain that
// cover no identity name or Authority host and no name of another joined
// server whose intermediate is still valid (a removed server's intermediate
// stays valid to its expiry, so its names stay reserved until then).
// ownerRef is the joining server's own owner reference: its own earlier entry
// does not reserve its names against itself.
func homeJoinHostnamesAllowed(ownerRef string, hostnames []string, address localevidence.IdentityRuntimeAddress, reserved []string, servers homeJoinedServers, now time.Time) error {
	overlaps := func(a, b string) bool { return a == b || strings.HasSuffix(a, "."+b) || strings.HasSuffix(b, "."+a) }
	for _, host := range hostnames {
		if !strings.HasSuffix(host, "."+address.Domain) {
			return errors.New("identity: a joined server's hostname must lie inside the homelab domain " + address.Domain)
		}
		for _, name := range reserved {
			if overlaps(host, name) {
				return errors.New("identity: a joined server's hostname cannot cover the Authority's name " + name)
			}
		}
		for _, other := range servers.Servers {
			if (other.Removed && !now.Before(other.ExpiresAt)) || other.Server.OwnerRef == ownerRef {
				continue
			}
			for _, held := range other.Server.Hostnames {
				if overlaps(host, held) {
					return errors.New("identity: the hostname " + host + " overlaps a name of joined server " + other.Server.NodeRef)
				}
			}
		}
	}
	return nil
}

func normalizeHomeJoinHostnames(hostnames []string) []string {
	out := []string{}
	for _, host := range hostnames {
		host = strings.TrimSuffix(strings.ToLower(strings.TrimSpace(host)), ".")
		if host != "" && !slices.Contains(out, host) {
			out = append(out, host)
		}
	}
	slices.Sort(out)
	return out
}

func validHomeJoinServer(server HomeJoinServer) bool {
	if !homeJoinRefPattern.MatchString(server.OwnerRef) || !homeJoinRefPattern.MatchString(server.SiteRef) || !homeJoinRefPattern.MatchString(server.NodeRef) ||
		len(server.Hostnames) == 0 || len(server.Hostnames) > homeJoinMaxHostnames || !slices.IsSorted(server.Hostnames) {
		return false
	}
	for index, host := range server.Hostnames {
		if len(host) > 253 || !homeJoinHostname.MatchString(host) || (index > 0 && server.Hostnames[index-1] == host) {
			return false
		}
	}
	return server.LANAddress == "" || homeZoneAddress(server.LANAddress)
}

func validHomeJoinRequest(request HomeJoinRequest) bool {
	if request.Schema != HomeJoinRequestSchema || !validHomeJoinServer(request.Server) || !validHomeStepUpChallenge(request.Nonce) ||
		request.RequestedAt.IsZero() || request.RequestedAt.Location() != time.UTC || !validHomeDigest(request.AuthorityRoot) {
		return false
	}
	if _, err := parseHomeJoinIntermediateKey(request.IntermediatePublicKey); err != nil {
		return false
	}
	return validHomeJoinClientKey(request.ClientKey)
}

func validHomeJoinClientKey(key jose.JSONWebKey) bool {
	public, ok := key.Key.(ed25519.PublicKey)
	if !ok || len(public) != ed25519.PublicKeySize || !key.IsPublic() || key.Algorithm != string(jose.EdDSA) || key.Use != "sig" {
		return false
	}
	thumbprint, err := homeKeyThumbprint(public)
	return err == nil && thumbprint == key.KeyID
}

func parseHomeJoinIntermediateKey(raw string) (*ecdsa.PublicKey, error) {
	block, rest := pem.Decode([]byte(raw))
	if block == nil || block.Type != "PUBLIC KEY" || len(bytes.TrimSpace(rest)) != 0 {
		return nil, ErrHomeJoinRefused
	}
	parsed, err := x509.ParsePKIXPublicKey(block.Bytes)
	public, ok := parsed.(*ecdsa.PublicKey)
	if err != nil || !ok || public.Curve != elliptic.P256() {
		return nil, ErrHomeJoinRefused
	}
	return public, nil
}

// homeActsAsAuthority reports a server that holds a device credential issuer
// or registry entries of its own.
func homeActsAsAuthority(root string) bool {
	if _, err := loadHomeDeviceIssuer(root); err == nil {
		return true
	}
	registry, err := loadHomeDeviceRegistry(root)
	return err == nil && len(registry.Devices) > 0
}

func writeHomeJoinKey(root, path, kind string, key any) error {
	der, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		return err
	}
	raw, err := json.Marshal(homeJoinPrivateKey{Schema: homeJoinKeySchema, Kind: kind, PKCS8: base64.RawStdEncoding.EncodeToString(der)})
	if err != nil {
		return err
	}
	return writeHomePrivate(root, path, raw, false)
}

func loadHomeJoinKey(root, path, kind string) (any, error) {
	raw, err := readHomePrivate(root, path, 8<<10)
	if err != nil {
		return nil, err
	}
	var file homeJoinPrivateKey
	if decodeHomeJoinStrict(raw, &file) != nil || file.Schema != homeJoinKeySchema || file.Kind != kind {
		return nil, errors.New("identity: unreadable join key custody")
	}
	der, err := base64.RawStdEncoding.Strict().DecodeString(file.PKCS8)
	if err != nil {
		return nil, errors.New("identity: unreadable join key custody")
	}
	return x509.ParsePKCS8PrivateKey(der)
}

func decodeHomeJoinStrict(raw []byte, into any) error {
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(into); err != nil {
		return err
	}
	if decoder.Decode(new(any)) != io.EOF {
		return errors.New("identity: trailing data")
	}
	return nil
}
