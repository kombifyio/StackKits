package nativehost

import (
	"bytes"
	"crypto/ecdh"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/netip"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/kombifyio/stackkits/internal/confinedfs"
	"github.com/kombifyio/stackkits/internal/fleetmember"
	"github.com/kombifyio/stackkits/internal/localevidence"
	"github.com/kombifyio/stackkits/internal/resolvedplan"
)

// FederationLinkListenPort is the UDP port the Cloud side of every
// StackKits-owned inter-site link listens on. The Cloud host firewall owner
// admits exactly this port on a Modern Cloud node, and Home's bind accepts
// only a Cloud endpoint on it.
const FederationLinkListenPort uint16 = 51820

// FederationLinkServicePort is the one TCP service the link guard admits: the
// identity-state relay port of fabric design 6.1. It is a package constant,
// never a flag or a statement choice.
const FederationLinkServicePort uint16 = 18087

const (
	federationLinkCustodySchema = "stackkit.federation-link-custody/v2"
	federationLinkKeyGeneration = 1
	federationLinkDocumentMax   = 64 << 10
	federationLinkLockAttempts  = 50
	federationLinkCustodyDir    = ".stackkit/custody/federation-link"
)

// federationLinkTunnelPrefix holds every tunnel address of a StackKits-owned
// link. 198.18.0.0/15 is IANA special-purpose space (RFC 2544): never
// assigned to a home LAN, never routed on the internet, and not a default of
// Docker, Tailscale or Headscale. The link owner still refuses an address
// that an existing route or interface address of the host covers.
var federationLinkTunnelPrefix = netip.MustParsePrefix("198.18.0.0/15")

// Refusals of the link lifecycle. Each message starts with its code.
var (
	ErrLinkBindingMissing     = errors.New("link_binding_missing: the Inventory holds no inter-site link binding for this node")
	ErrLinkCustodyUnavailable = errors.New("link_custody_unavailable: this workspace holds neither the Home Owner custody nor a Cloud member custody with its member key")
	ErrLinkAddressesInvalid   = errors.New("link_addresses_invalid: the tunnel addresses must be the two host addresses of one /30 inside 198.18.0.0/15, proposed on Home only")
	ErrLinkVPNPolicyRouting   = errors.New("link_vpn_policy_routing: a VPN or a routing rule on this host takes the link's traffic")
	ErrLinkLockBusy           = errors.New("link_lock_busy: another StackKits step holds the link; nothing changed, try again")
	ErrLinkAddressCollision   = errors.New("link_address_collision: a route or address of this host covers a tunnel address")
	ErrLinkKeyMissing         = errors.New("link_key_missing: run 'stackkit federation link key' for the current binding first")
	ErrLinkStatementInvalid   = errors.New("link_statement_invalid: the peer link statement is malformed")
	ErrLinkStatementBinding   = errors.New("link_statement_binding: the peer link statement names another stack, fabric, binding or node")
	ErrLinkStatementSignature = errors.New("link_statement_signature: the peer link statement is not signed by the pinned peer key")
	ErrLinkStatementKey       = errors.New("link_statement_key: the peer link key is malformed, unusable or this node's own")
	ErrLinkStatementStale     = errors.New("link_statement_stale: the peer link statement is older than 10 minutes or from the future")
	ErrLinkEndpointInvalid    = errors.New("link_endpoint_invalid: Home binds with --peer-endpoint <IPv4>:51820; the Cloud binds without an endpoint")
	ErrLinkPeerKeyChanged     = errors.New("link_peer_key_changed: the peer's link key differs from the bound one; run 'stackkit federation link remove' first, or revoke and replace the member key")
	ErrLinkCustodyInvalid     = errors.New("link_custody_invalid: the link custody is not a valid record of this node")
)

// federationLinkLocal is this node's half of the link.
type federationLinkLocal struct {
	SiteRef       string `json:"siteRef"`
	NodeRef       string `json:"nodeRef"`
	PublicKey     string `json:"publicKey"`
	Address       string `json:"address"`
	KeyGeneration int    `json:"keyGeneration"`
}

// federationLinkPeer is the verified peer half. Endpoint and MemberKeyID are
// Home's only: the Cloud's address it dials, and the pinned member key that
// signed the Cloud statement.
type federationLinkPeer struct {
	SiteRef     string `json:"siteRef"`
	NodeRef     string `json:"nodeRef"`
	PublicKey   string `json:"publicKey"`
	Address     string `json:"address"`
	Endpoint    string `json:"endpoint,omitempty"`
	MemberKeyID string `json:"memberKeyId,omitempty"`
}

// federationLinkLease is the lease in force; empty until the first install.
type federationLinkLease struct {
	IssuedAt string `json:"issuedAt,omitempty"`
	NotAfter string `json:"notAfter,omitempty"`
}

// LinkSignature is an Owner signature (Home, with ownerRef) or a member
// evidence key signature (Cloud, without).
type LinkSignature struct {
	OwnerRef string `json:"ownerRef,omitempty"`
	KeyID    string `json:"keyId"`
	Value    string `json:"value"`
}

// federationLinkCustody is the link custody record v2: private, 0600, signed
// by the Home Owner key on Home and by the member evidence key on the Cloud.
// It holds public keys and addresses only; the private key stays in its own
// 0600 file. BindingHash names the binding of one StackSpec, LinkContractHash
// the link that binding describes under any StackSpec; a record written before
// it was kept has none and holds for its exact binding only.
type federationLinkCustody struct {
	Schema                     string                     `json:"schema"`
	Binding                    localevidence.LocalBinding `json:"binding"`
	StackID                    string                     `json:"stackId"`
	FabricRef                  string                     `json:"fabricRef"`
	BindingHash                string                     `json:"bindingHash"`
	CustodyAttestationRef      string                     `json:"custodyAttestationRef"`
	LinkContractHash           string                     `json:"linkContractHash,omitempty"`
	SiteKind                   string                     `json:"siteKind"`
	Local                      federationLinkLocal        `json:"local"`
	Peer                       federationLinkPeer         `json:"peer"`
	ServicePort                uint16                     `json:"servicePort"`
	ListenPort                 uint16                     `json:"listenPort"`
	Activated                  bool                       `json:"activated"`
	Lease                      federationLinkLease        `json:"lease"`
	LastInstalledLeaseIssuedAt string                     `json:"lastInstalledLeaseIssuedAt,omitempty"`
	Signature                  LinkSignature              `json:"signature"`
}

func WireGuardFabricInterface(fabricRef string) string {
	digest := sha256.Sum256([]byte(fabricRef))
	return "skf" + hex.EncodeToString(digest[:])[:12]
}

func federationLinkPath(fabricRef, suffix string) string {
	return federationLinkCustodyDir + "/" + WireGuardFabricInterface(fabricRef) + suffix
}

func wireGuardCustodyPath(fabricRef string) string { return federationLinkPath(fabricRef, ".json") }

func federationLinkStatementPath(fabricRef string) string {
	return federationLinkPath(fabricRef, ".statement.json")
}

// wireGuardKeyPath names the key of one generation. The first Beta has only
// generation 1: a new key comes only after `link remove`.
func wireGuardKeyPath(fabricRef string, generation int) string {
	return federationLinkPath(fabricRef, "."+strconv.Itoa(generation)+".key")
}

// lockFederationLink takes the link lock of one fabric. Every nft mutation
// and every read-modify-write of its custody runs under it; where the member
// key pin lock is also needed, the pin lock is taken first.
func lockFederationLink(root, fabricRef string) (func(), error) {
	release, err := localevidence.AcquireCustodyLock(root, federationLinkPath(fabricRef, ""), federationLinkLockAttempts)
	return release, linkLockBusy(err)
}

// lockLinkMemberPins takes the member pin lock for a link step, so a busy pin
// lock ends in the same retryable code as a busy link lock.
func lockLinkMemberPins(root string) (func(), error) {
	release, err := fleetmember.LockMemberKeyPins(root)
	return release, linkLockBusy(err)
}

// LinkLockBusy gives a lock of a link step (fleet revoke-member-key included)
// that another step still holds after every attempt its own code,
// link_lock_busy: the step can run again.
func LinkLockBusy(err error) error { return linkLockBusy(err) }

// linkLockBusy gives a lock that another step still holds after every
// attempt its own code: the step changed nothing and can run again.
func linkLockBusy(err error) error {
	var busy *confinedfs.OutputLockBusyError
	if err != nil && !errors.Is(err, ErrLinkLockBusy) && (errors.As(err, &busy) || errors.Is(err, confinedfs.ErrOutputLockBusy)) {
		return fmt.Errorf("%w (%v)", ErrLinkLockBusy, err)
	}
	return err
}

func validWireGuardPublicKey(value string) bool {
	key, err := base64.StdEncoding.Strict().DecodeString(value)
	return err == nil && len(key) == 32 && base64.StdEncoding.EncodeToString(key) == value
}

func validCustodyAttestationRef(ref string) bool {
	digest, ok := strings.CutPrefix(ref, "federation-link-custody-attestation://sha256/")
	return ok && validCoreHostBootstrapDigest("sha256:"+digest)
}

func validFederationFabricRef(fabricRef string) bool {
	digest, ok := strings.CutPrefix(fabricRef, "federation-link-fabric://sha256/")
	return ok && validCoreHostBootstrapDigest("sha256:"+digest)
}

// linkLocalIdentity is who this node is and how it signs its link records: a
// workspace with Owner custody is Home and signs with the Owner key; a
// workspace with fleet member custody and its member evidence key is the
// Cloud and signs with the member key. Any other workspace is refused.
type linkLocalIdentity struct {
	binding  localevidence.LocalBinding
	siteKind string
	stackID  string // the Cloud's admitted StackInstance; empty on Home
	root     string
	member   *localevidence.MemberEvidenceKey
	verifier fleetmember.HomeVerifier // the Cloud's pinned Home key
}

func loadLinkLocalIdentity(root string) (linkLocalIdentity, error) {
	owner, ownerErr := localevidence.LoadOwnerCustody(root)
	if ownerErr == nil {
		return linkLocalIdentity{binding: owner.Binding, siteKind: "home", root: root}, nil
	}
	custody, err := fleetmember.LoadCustody(root)
	if err != nil {
		return linkLocalIdentity{}, fmt.Errorf("%w: %v", ErrLinkCustodyUnavailable, errors.Join(ownerErr, err))
	}
	key, err := localevidence.LoadMemberEvidenceKey(root)
	if err != nil {
		return linkLocalIdentity{}, fmt.Errorf("%w: %v", ErrLinkCustodyUnavailable, err)
	}
	if key.StackID != custody.StackID || key.Binding != custody.Binding {
		return linkLocalIdentity{}, fmt.Errorf("%w: the member key belongs to another member", ErrLinkCustodyUnavailable)
	}
	return linkLocalIdentity{binding: custody.Binding, siteKind: "cloud", stackID: custody.StackID, root: root, member: &key, verifier: custody.Verifier}, nil
}

func (id linkLocalIdentity) signCustody(canonical []byte) (LinkSignature, error) {
	if id.member != nil {
		signature, err := localevidence.SignMemberLinkCustody(*id.member, canonical)
		return LinkSignature{KeyID: signature.KeyID, Value: signature.Value}, err
	}
	signature, err := localevidence.SignOwnerPolicyState(id.root, canonical)
	return LinkSignature{OwnerRef: signature.OwnerRef, KeyID: signature.KeyID, Value: signature.Value}, err
}

func (id linkLocalIdentity) verifyCustody(canonical []byte, signature LinkSignature) error {
	if id.member != nil {
		if signature.OwnerRef != "" {
			return errors.New("federation: a member link custody carries no Owner reference")
		}
		return localevidence.VerifyMemberLinkCustody(canonical, localevidence.MemberEvidenceSignature{KeyID: signature.KeyID, Value: signature.Value}, id.member.Public())
	}
	return localevidence.VerifyOwnerPolicyState(id.root, canonical, localevidence.OwnerPolicyStateSignature{OwnerRef: signature.OwnerRef, KeyID: signature.KeyID, Value: signature.Value})
}

func (id linkLocalIdentity) signStatement(canonical []byte) (LinkSignature, error) {
	if id.member != nil {
		signature, err := localevidence.SignMemberFederationLinkKey(*id.member, canonical)
		return LinkSignature{KeyID: signature.KeyID, Value: signature.Value}, err
	}
	signature, err := localevidence.SignOwnerFederationLinkStatement(id.root, canonical)
	return LinkSignature{OwnerRef: signature.OwnerRef, KeyID: signature.KeyID, Value: signature.Value}, err
}

func (id linkLocalIdentity) verifyOwnStatement(canonical []byte, signature LinkSignature) error {
	if id.member != nil {
		if signature.OwnerRef != "" {
			return errors.New("federation: a member link statement carries no Owner reference")
		}
		return localevidence.VerifyMemberFederationLinkKey(canonical, localevidence.MemberEvidenceSignature{KeyID: signature.KeyID, Value: signature.Value}, id.member.Public())
	}
	return localevidence.VerifyOwnerFederationLinkStatement(id.root, canonical, localevidence.OwnerPolicyStateSignature{OwnerRef: signature.OwnerRef, KeyID: signature.KeyID, Value: signature.Value})
}

// pinnedHomeKey is the Cloud's pinned Home Owner key.
func (id linkLocalIdentity) pinnedHomeKey() (ed25519.PublicKey, error) {
	public, err := base64.RawStdEncoding.Strict().DecodeString(id.verifier.PublicKey)
	if err != nil || len(public) != ed25519.PublicKeySize {
		return nil, errors.New("federation: the pinned Home key is malformed")
	}
	return public, nil
}

// custodySigningBytes is the canonical JSON of the record with its signature
// zeroed.
func custodySigningBytes(record federationLinkCustody) ([]byte, error) {
	record.Signature = LinkSignature{}
	return resolvedplan.CanonicalJSON(record)
}

func validLinkTunnelAddress(value string) bool {
	address, err := netip.ParseAddr(value)
	return err == nil && address.Is4() && address.String() == value && federationLinkTunnelPrefix.Contains(address)
}

// validLinkAddressPair admits the two host addresses of one /30 inside the
// tunnel prefix, in either order.
func validLinkAddressPair(first, second string) bool {
	if !validLinkTunnelAddress(first) || !validLinkTunnelAddress(second) || first == second {
		return false
	}
	a, _ := netip.ParseAddr(first)
	b, _ := netip.ParseAddr(second)
	network := netip.PrefixFrom(a, 30).Masked()
	if network != netip.PrefixFrom(b, 30).Masked() {
		return false
	}
	base := network.Addr().As4()
	hosts := map[netip.Addr]bool{}
	for _, offset := range []byte{1, 2} {
		host := base
		host[3] += offset
		hosts[netip.AddrFrom4(host)] = true
	}
	return hosts[a] && hosts[b]
}

// validLinkEndpoint admits one canonical unicast IPv4 literal on the Cloud's
// listen port.
func validLinkEndpoint(value string) bool {
	endpoint, err := netip.ParseAddrPort(value)
	if err != nil || endpoint.Port() != FederationLinkListenPort || endpoint.String() != value {
		return false
	}
	address := endpoint.Addr()
	return address.Is4() && !address.IsLoopback() && !address.IsUnspecified() && !address.IsMulticast() &&
		!address.IsLinkLocalUnicast() && !federationLinkTunnelPrefix.Contains(address) && address != netip.AddrFrom4([4]byte{255, 255, 255, 255})
}

// validateFederationLinkCustody checks one record's shape: refs, both keys,
// addresses of one /30, the ports of its side and a lease that is empty or
// complete.
func validateFederationLinkCustody(c federationLinkCustody) error {
	invalid := func(reason string) error { return fmt.Errorf("%w: %s", ErrLinkCustodyInvalid, reason) }
	if c.Schema != federationLinkCustodySchema {
		return invalid("not a link custody v2 record")
	}
	if strings.TrimSpace(c.StackID) == "" || !validFederationFabricRef(c.FabricRef) || !validCoreHostBootstrapDigest(c.BindingHash) ||
		!validCustodyAttestationRef(c.CustodyAttestationRef) || (c.LinkContractHash != "" && !validCoreHostBootstrapDigest(c.LinkContractHash)) {
		return invalid("binding references")
	}
	if c.Local.SiteRef != c.Binding.SiteRef || c.Local.NodeRef != c.Binding.NodeRef || c.Peer.SiteRef == "" || c.Peer.NodeRef == "" ||
		(c.Peer.SiteRef == c.Local.SiteRef && c.Peer.NodeRef == c.Local.NodeRef) {
		return invalid("nodes")
	}
	if !validWireGuardPublicKey(c.Local.PublicKey) || !validWireGuardPublicKey(c.Peer.PublicKey) || c.Local.PublicKey == c.Peer.PublicKey ||
		c.Local.KeyGeneration != federationLinkKeyGeneration {
		return invalid("link keys")
	}
	if !validLinkAddressPair(c.Local.Address, c.Peer.Address) || c.ServicePort != FederationLinkServicePort {
		return invalid("addresses or service port")
	}
	if reason := federationLinkSideInvalid(c); reason != "" {
		return invalid(reason)
	}
	return nil
}

// federationLinkSideInvalid checks the ports and peer fields of the record's
// side and its lease; it returns why the record is invalid, or "".
func federationLinkSideInvalid(c federationLinkCustody) string {
	switch c.SiteKind {
	case "home":
		if c.ListenPort != 0 || !validLinkEndpoint(c.Peer.Endpoint) || !fleetmember.ValidMemberKeyID(c.Peer.MemberKeyID) {
			return "Home dials the Cloud endpoint and names the pinned member key"
		}
	case "cloud":
		if c.ListenPort != FederationLinkListenPort || c.Peer.Endpoint != "" || c.Peer.MemberKeyID != "" {
			return "the Cloud listens on UDP 51820 and dials no peer"
		}
	default:
		return "site kind"
	}
	if (c.Lease.IssuedAt == "") != (c.Lease.NotAfter == "") {
		return "lease"
	}
	for _, stamp := range []string{c.Lease.IssuedAt, c.Lease.NotAfter, c.LastInstalledLeaseIssuedAt} {
		if stamp != "" {
			if _, err := exactFederationLinkTime(stamp); err != nil {
				return "lease times"
			}
		}
	}
	return ""
}

// readFederationLinkFile reads one confined private link file within the
// document bound; it must be a regular 0600 file.
func readFederationLinkFile(root, relative string, limit int64) ([]byte, error) {
	fs, err := confinedfs.Open(root)
	if err != nil {
		return nil, err
	}
	defer func() { _ = fs.Close() }()
	tx, err := fs.BeginTransaction()
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Close() }()
	raw, info, err := tx.ReadStableBounded(relative, limit)
	if err != nil {
		clear(raw)
		return nil, err
	}
	if info == nil || !info.Mode().IsRegular() || info.Mode().Perm() != 0o600 {
		clear(raw)
		return nil, fmt.Errorf("federation: %s is not a private 0600 file", relative)
	}
	return raw, nil
}

// writeFederationLinkFile writes one private link file atomically; noReplace
// refuses an existing file (the key is never overwritten).
func writeFederationLinkFile(root, relative string, data []byte, noReplace bool) error {
	fs, err := confinedfs.Open(root)
	if err != nil {
		return err
	}
	defer func() { _ = fs.Close() }()
	tx, err := fs.BeginTransaction()
	if err != nil {
		return err
	}
	defer func() { _ = tx.Close() }()
	if err := tx.MkdirAll(filepath.ToSlash(filepath.Dir(relative)), 0o700); err != nil {
		return err
	}
	view, err := fs.View(".")
	if err != nil {
		return err
	}
	write := view.WriteAtomic0600
	if noReplace {
		write = view.WriteAtomic0600NoReplace
	}
	result, err := write(relative, data)
	if err != nil {
		return err
	}
	if !result.Installed || !result.FileSynced {
		return errors.New("federation: link custody was not durably installed")
	}
	_, err = tx.SyncDirectory(filepath.ToSlash(filepath.Dir(relative)))
	return err
}

// removeFederationLinkFile deletes one link file; an absent file is no error.
// It reports whether a file was removed.
func removeFederationLinkFile(root, relative string) (bool, error) {
	fs, err := confinedfs.Open(root)
	if err != nil {
		return false, err
	}
	defer func() { _ = fs.Close() }()
	tx, err := fs.BeginTransaction()
	if err != nil {
		return false, err
	}
	defer func() { _ = tx.Close() }()
	exists, info, err := tx.Exists(relative)
	if err != nil || !exists {
		return false, err
	}
	if !info.Mode().IsRegular() {
		return false, fmt.Errorf("federation: %s is not a regular file", relative)
	}
	return true, tx.RemoveRegularFile(relative, info)
}

// federationLinkFiles lists the regular files below the link custody
// directory; an absent directory has none.
func federationLinkFiles(root string) ([]string, error) {
	fs, err := confinedfs.Open(root)
	if err != nil {
		return nil, err
	}
	defer func() { _ = fs.Close() }()
	tx, err := fs.BeginTransaction()
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Close() }()
	exists, _, err := tx.Exists(federationLinkCustodyDir)
	if err != nil || !exists {
		return nil, err
	}
	entries, err := tx.Walk(federationLinkCustodyDir)
	if err != nil {
		return nil, err
	}
	var files []string
	for _, entry := range entries {
		if entry.Info != nil && entry.Info.Mode().IsRegular() {
			files = append(files, entry.Path)
		}
	}
	return files, nil
}

// ensureWireGuardKey returns the public key of the generation-1 link key,
// creating the key when it is absent. The private key never leaves this
// package except into its 0600 file and onto wg's stdin.
func ensureWireGuardKey(root, fabricRef string) (string, error) {
	public, err := wireGuardPublicKey(root, fabricRef)
	if !errors.Is(err, os.ErrNotExist) {
		return public, err
	}
	private, err := ecdh.X25519().GenerateKey(rand.Reader)
	if err != nil {
		return "", err
	}
	key := private.Bytes()
	defer clear(key)
	if err := writeFederationLinkFile(root, wireGuardKeyPath(fabricRef, federationLinkKeyGeneration), key, true); err != nil {
		return "", err
	}
	return wireGuardPublicKey(root, fabricRef)
}

// wireGuardPublicKey derives the public key of the existing link key; it
// never creates one.
func wireGuardPublicKey(root, fabricRef string) (string, error) {
	key, err := readWireGuardKey(root, fabricRef)
	if err != nil {
		return "", err
	}
	defer clear(key)
	private, err := ecdh.X25519().NewPrivateKey(key)
	if err != nil {
		return "", errors.New("federation: stored WireGuard private key is invalid")
	}
	return base64.StdEncoding.EncodeToString(private.PublicKey().Bytes()), nil
}

// readWireGuardKey returns the generation-1 private key. The file must be a
// regular 0600 file of exactly 32 bytes; anything else fails closed. The
// caller clears the returned key.
func readWireGuardKey(root, fabricRef string) ([]byte, error) {
	raw, err := readFederationLinkFile(root, wireGuardKeyPath(fabricRef, federationLinkKeyGeneration), 64)
	if err != nil {
		return nil, err
	}
	if len(raw) != 32 {
		clear(raw)
		return nil, errors.New("federation: stored WireGuard private key custody is invalid or not 0600")
	}
	return raw, nil
}

// sharedSecretWorks reports whether an X25519 exchange between the local key
// and peer succeeds; Go's ecdh refuses low-order points.
func sharedSecretWorks(root, fabricRef, peer string) bool {
	key, err := readWireGuardKey(root, fabricRef)
	if err != nil {
		return false
	}
	defer clear(key)
	private, err := ecdh.X25519().NewPrivateKey(key)
	if err != nil {
		return false
	}
	raw, err := base64.StdEncoding.Strict().DecodeString(peer)
	if err != nil {
		return false
	}
	public, err := ecdh.X25519().NewPublicKey(raw)
	if err != nil {
		return false
	}
	secret, err := private.ECDH(public)
	clear(secret)
	return err == nil
}

func writeFederationLinkCustody(root string, id linkLocalIdentity, record federationLinkCustody) error {
	record.Schema = federationLinkCustodySchema
	if err := validateFederationLinkCustody(record); err != nil {
		return err
	}
	unsigned, err := custodySigningBytes(record)
	if err != nil {
		return err
	}
	if record.Signature, err = id.signCustody(unsigned); err != nil {
		return err
	}
	raw, err := resolvedplan.CanonicalJSON(record)
	if err != nil {
		return err
	}
	return writeFederationLinkFile(root, wireGuardCustodyPath(record.FabricRef), raw, false)
}

// decodeFederationLinkDocument decodes one closed JSON document strictly:
// unknown fields and trailing values are refused.
func decodeFederationLinkDocument(raw []byte, into any) error {
	if len(raw) == 0 || len(raw) > federationLinkDocumentMax {
		return errors.New("federation: empty or oversized link document")
	}
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(into); err != nil {
		return err
	}
	var trailing any
	if err := decoder.Decode(&trailing); !errors.Is(err, io.EOF) {
		return errors.New("federation: trailing data after the link document")
	}
	return nil
}

// loadFederationLinkCustody reads and verifies the record of fabricRef: a v2
// record of this node, signed by this node's key. A v1 record is refused.
func loadFederationLinkCustody(root string, id linkLocalIdentity, fabricRef string) (federationLinkCustody, error) {
	var record federationLinkCustody
	raw, err := readFederationLinkFile(root, wireGuardCustodyPath(fabricRef), federationLinkDocumentMax)
	if err != nil {
		return record, err
	}
	if err := decodeFederationLinkDocument(raw, &record); err != nil {
		return federationLinkCustody{}, fmt.Errorf("%w: %v", ErrLinkCustodyInvalid, err)
	}
	unsigned, err := custodySigningBytes(record)
	if err != nil {
		return federationLinkCustody{}, err
	}
	if err := id.verifyCustody(unsigned, record.Signature); err != nil {
		return federationLinkCustody{}, fmt.Errorf("%w: %v", ErrLinkCustodyInvalid, err)
	}
	if record.FabricRef != fabricRef || record.Binding != id.binding || record.SiteKind != id.siteKind ||
		(id.stackID != "" && record.StackID != id.stackID) {
		return federationLinkCustody{}, fmt.Errorf("%w: the record belongs to another fabric or node", ErrLinkCustodyInvalid)
	}
	return record, validateFederationLinkCustody(record)
}

// federationLinkCustodies loads every link custody record of this node.
func federationLinkCustodies(root string, id linkLocalIdentity) ([]federationLinkCustody, error) {
	files, err := federationLinkFiles(root)
	if err != nil {
		return nil, err
	}
	var records []federationLinkCustody
	for _, file := range files {
		name := strings.TrimPrefix(file, federationLinkCustodyDir+"/")
		if !strings.HasSuffix(name, ".json") || strings.HasSuffix(name, ".statement.json") {
			continue
		}
		raw, err := readFederationLinkFile(root, file, federationLinkDocumentMax)
		if err != nil {
			return nil, err
		}
		var hint struct {
			FabricRef string `json:"fabricRef"`
		}
		if err := json.Unmarshal(raw, &hint); err != nil || file != wireGuardCustodyPath(hint.FabricRef) {
			return nil, fmt.Errorf("%w: substituted custody path %s", ErrLinkCustodyInvalid, file)
		}
		record, err := loadFederationLinkCustody(root, id, hint.FabricRef)
		if err != nil {
			return nil, err
		}
		records = append(records, record)
	}
	return records, nil
}

func activatedFederationLinkCustodies(root string, id linkLocalIdentity) ([]federationLinkCustody, error) {
	records, err := federationLinkCustodies(root, id)
	if err != nil {
		return nil, err
	}
	var active []federationLinkCustody
	for _, record := range records {
		if record.Activated {
			active = append(active, record)
		}
	}
	return active, nil
}

// setFederationLinkActivation rewrites the activation flag under the link
// lock.
func setFederationLinkActivation(root, fabricRef string, active bool) error {
	release, err := lockFederationLink(root, fabricRef)
	if err != nil {
		return err
	}
	defer release()
	return setFederationLinkActivationLocked(root, fabricRef, active)
}

// setFederationLinkActivationLocked is setFederationLinkActivation for a
// caller that holds the link lock.
func setFederationLinkActivationLocked(root, fabricRef string, active bool) error {
	id, err := loadLinkLocalIdentity(root)
	if err != nil {
		return err
	}
	record, err := loadFederationLinkCustody(root, id, fabricRef)
	if err != nil {
		return err
	}
	if record.Activated == active {
		return nil
	}
	record.Activated = active
	return writeFederationLinkCustody(root, id, record)
}
