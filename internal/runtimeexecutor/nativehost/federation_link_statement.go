package nativehost

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/kombifyio/stackkits/internal/fleetmember"
	"github.com/kombifyio/stackkits/internal/localevidence"
	"github.com/kombifyio/stackkits/internal/resolvedplan"
)

const (
	federationLinkStatementSchema = "stackkit.federation-link-key/v1"
	federationLinkStatementMaxAge = 10 * time.Minute
	federationLinkStatementAhead  = 10 * time.Second
)

// LinkBinding is the inter-site link binding of the node's own Inventory:
// Home's adopted binding, or on the Cloud the Inventory admitted with
// `fleet join` or `fleet update-plan`. A node never takes these values from
// its peer.
type LinkBinding struct {
	StackID               string `json:"stackId"`
	FabricRef             string `json:"fabricRef"`
	BindingHash           string `json:"bindingHash"`
	CustodyAttestationRef string `json:"custodyAttestationRef"`
	// LinkContractHash is computed from the binding, never read from it
	// (resolvedplan.ComputeFederationLinkContractHash).
	LinkContractHash string           `json:"-"`
	HomeSiteRefs     []string         `json:"homeSiteRefs"`
	CloudSiteRefs    []string         `json:"cloudSiteRefs"`
	TargetNodes      []LinkTargetNode `json:"targetNodes"`
}

// LinkTargetNode is one of the binding's two target nodes.
type LinkTargetNode struct {
	SiteRef string `json:"siteRef"`
	NodeRef string `json:"nodeRef"`
}

// LinkAddresses are the tunnel addresses Homelab proposes on Home's link key.
type LinkAddresses struct {
	Home  string
	Cloud string
}

// FederationLinkStatement is one node's signed link key statement. Home's
// carries both tunnel addresses and the service port; the Cloud's carries
// neither, and no statement carries an endpoint.
type FederationLinkStatement struct {
	Schema        string        `json:"schema"`
	StackID       string        `json:"stackId"`
	FabricRef     string        `json:"fabricRef"`
	BindingHash   string        `json:"bindingHash"`
	SiteRef       string        `json:"siteRef"`
	NodeRef       string        `json:"nodeRef"`
	SiteKind      string        `json:"siteKind"`
	PublicKey     string        `json:"publicKey"`
	KeyGeneration int           `json:"keyGeneration"`
	HomeAddress   string        `json:"homeAddress,omitempty"`
	CloudAddress  string        `json:"cloudAddress,omitempty"`
	ServicePort   uint16        `json:"servicePort,omitempty"`
	IssuedAt      string        `json:"issuedAt"`
	Signature     LinkSignature `json:"signature"`
}

// SigningBytes is the canonical JSON of the statement with its signature
// zeroed.
func (s FederationLinkStatement) SigningBytes() ([]byte, error) {
	s.Signature = LinkSignature{}
	return resolvedplan.CanonicalJSON(s)
}

// LinkKeyResult is the result of `federation link key`: public values only.
type LinkKeyResult struct {
	FabricRef     string          `json:"fabricRef"`
	Interface     string          `json:"interface"`
	SiteKind      string          `json:"siteKind"`
	PublicKey     string          `json:"publicKey"`
	KeyGeneration int             `json:"keyGeneration"`
	Statement     json.RawMessage `json:"statement"`
}

// LinkBindResult is the result of `federation link bind`.
type LinkBindResult struct {
	FabricRef     string `json:"fabricRef"`
	Interface     string `json:"interface"`
	SiteKind      string `json:"siteKind"`
	PeerNodeRef   string `json:"peerNodeRef"`
	PeerPublicKey string `json:"peerPublicKey"`
	Bound         bool   `json:"bound"`
	Unchanged     bool   `json:"unchanged"`
}

// LinkRemoveResult is the result of `federation link remove`.
type LinkRemoveResult struct {
	FabricRef     string `json:"fabricRef"`
	Interface     string `json:"interface"`
	Removed       bool   `json:"removed"`
	AlreadyAbsent bool   `json:"alreadyAbsent"`
}

// resolveLinkBinding checks the binding and returns this node's target node
// and its peer's. The binding must name exactly one Home and one Cloud Site
// and two target nodes, one on each, one of them this node.
func resolveLinkBinding(binding *LinkBinding, id linkLocalIdentity) (LinkTargetNode, LinkTargetNode, error) {
	missing := func(reason string) error { return fmt.Errorf("%w: %s", ErrLinkBindingMissing, reason) }
	if binding == nil {
		return LinkTargetNode{}, LinkTargetNode{}, ErrLinkBindingMissing
	}
	if !linkBindingShaped(binding) {
		return LinkTargetNode{}, LinkTargetNode{}, missing("the binding is not one Home and one Cloud target node")
	}
	if id.stackID != "" && binding.StackID != id.stackID {
		return LinkTargetNode{}, LinkTargetNode{}, missing("the binding names another StackInstance than the member custody")
	}
	own, other := binding.HomeSiteRefs[0], binding.CloudSiteRefs[0]
	if id.siteKind == "cloud" {
		own, other = other, own
	}
	var local, peer []LinkTargetNode
	for _, node := range binding.TargetNodes {
		switch {
		case node.SiteRef == own && node.NodeRef == id.binding.NodeRef && node.SiteRef == id.binding.SiteRef:
			local = append(local, node)
		case node.SiteRef == other && strings.TrimSpace(node.NodeRef) != "":
			peer = append(peer, node)
		}
	}
	if len(local) != 1 || len(peer) != 1 {
		return LinkTargetNode{}, LinkTargetNode{}, missing("the binding names no link between this node and one peer node")
	}
	return local[0], peer[0], nil
}

// linkBindingShaped reports a binding with its references, one Home and one
// distinct Cloud Site, and two target nodes.
func linkBindingShaped(binding *LinkBinding) bool {
	return strings.TrimSpace(binding.StackID) != "" && validFederationFabricRef(binding.FabricRef) && validCoreHostBootstrapDigest(binding.BindingHash) &&
		validCustodyAttestationRef(binding.CustodyAttestationRef) &&
		len(binding.HomeSiteRefs) == 1 && len(binding.CloudSiteRefs) == 1 && len(binding.TargetNodes) == 2 &&
		binding.HomeSiteRefs[0] != binding.CloudSiteRefs[0]
}

// LinkKey makes this node's link key when it has none and returns a freshly
// signed statement of it, which it also keeps as <iface>.statement.json for
// `link bind`. Home requires both tunnel addresses (two host addresses of one
// /30 in 198.18.0.0/15 that no route or address of this host covers); the
// Cloud refuses them. Nothing is written when a check fails.
func (o *OSFederationLinkOperations) LinkKey(ctx context.Context, binding *LinkBinding, addresses *LinkAddresses, now time.Time) (LinkKeyResult, error) {
	id, err := loadLinkLocalIdentity(o.root)
	if err != nil {
		return LinkKeyResult{}, err
	}
	local, _, err := resolveLinkBinding(binding, id)
	if err != nil {
		return LinkKeyResult{}, err
	}
	statement := FederationLinkStatement{
		Schema: federationLinkStatementSchema, StackID: binding.StackID, FabricRef: binding.FabricRef, BindingHash: binding.BindingHash,
		SiteRef: local.SiteRef, NodeRef: local.NodeRef, SiteKind: id.siteKind, KeyGeneration: federationLinkKeyGeneration,
		IssuedAt: now.UTC().Format(time.RFC3339Nano),
	}
	name := WireGuardFabricInterface(binding.FabricRef)
	switch {
	case id.siteKind == "cloud" && addresses != nil:
		return LinkKeyResult{}, fmt.Errorf("%w: the Cloud takes its addresses from Home's statement", ErrLinkAddressesInvalid)
	case id.siteKind == "home" && (addresses == nil || !validLinkAddressPair(addresses.Home, addresses.Cloud)):
		return LinkKeyResult{}, ErrLinkAddressesInvalid
	case id.siteKind == "home":
		home, cloud, err := o.freeTunnelPair(ctx, name, addresses.Home, addresses.Cloud)
		if err != nil {
			return LinkKeyResult{}, err
		}
		statement.HomeAddress, statement.CloudAddress, statement.ServicePort = home, cloud, FederationLinkServicePort
	}
	release, err := lockFederationLink(o.root, binding.FabricRef)
	if err != nil {
		return LinkKeyResult{}, err
	}
	defer release()
	if statement.PublicKey, err = ensureWireGuardKey(o.root, binding.FabricRef); err != nil {
		return LinkKeyResult{}, err
	}
	signing, err := statement.SigningBytes()
	if err != nil {
		return LinkKeyResult{}, err
	}
	if statement.Signature, err = id.signStatement(signing); err != nil {
		return LinkKeyResult{}, err
	}
	raw, err := resolvedplan.CanonicalJSON(statement)
	if err != nil {
		return LinkKeyResult{}, err
	}
	if err := writeFederationLinkFile(o.root, federationLinkStatementPath(binding.FabricRef), raw, false); err != nil {
		return LinkKeyResult{}, err
	}
	return LinkKeyResult{
		FabricRef: binding.FabricRef, Interface: name, SiteKind: id.siteKind,
		PublicKey: statement.PublicKey, KeyGeneration: statement.KeyGeneration, Statement: raw,
	}, nil
}

// ownLinkStatement reads back this node's own statement: signed by this
// node, for the current binding and node, naming the key in custody.
func (o *OSFederationLinkOperations) ownLinkStatement(id linkLocalIdentity, binding *LinkBinding, local LinkTargetNode) (FederationLinkStatement, error) {
	raw, err := readFederationLinkFile(o.root, federationLinkStatementPath(binding.FabricRef), federationLinkDocumentMax)
	if errors.Is(err, os.ErrNotExist) {
		return FederationLinkStatement{}, ErrLinkKeyMissing
	}
	if err != nil {
		return FederationLinkStatement{}, err
	}
	var statement FederationLinkStatement
	if err := decodeFederationLinkDocument(raw, &statement); err != nil {
		return FederationLinkStatement{}, fmt.Errorf("%w: %v", ErrLinkKeyMissing, err)
	}
	signing, err := statement.SigningBytes()
	if err != nil {
		return FederationLinkStatement{}, err
	}
	public, keyErr := wireGuardPublicKey(o.root, binding.FabricRef)
	if id.verifyOwnStatement(signing, statement.Signature) != nil || keyErr != nil || statement.Schema != federationLinkStatementSchema ||
		statement.StackID != binding.StackID || statement.FabricRef != binding.FabricRef || statement.BindingHash != binding.BindingHash ||
		statement.SiteRef != local.SiteRef || statement.NodeRef != local.NodeRef || statement.SiteKind != id.siteKind ||
		statement.PublicKey != public || statement.KeyGeneration != federationLinkKeyGeneration {
		return FederationLinkStatement{}, fmt.Errorf("%w: the kept statement is for another binding or key", ErrLinkKeyMissing)
	}
	return statement, nil
}

// verifiedLinkPeer is a peer statement that passed every check.
type verifiedLinkPeer struct {
	statement   FederationLinkStatement
	memberKeyID string
}

// verifyPeerLinkStatement runs the checks of brief S1b item 4 in order. On
// Home the caller holds the pin lock.
func (o *OSFederationLinkOperations) verifyPeerLinkStatement(ctx context.Context, id linkLocalIdentity, binding *LinkBinding, peer LinkTargetNode, own FederationLinkStatement, raw []byte, now time.Time) (verifiedLinkPeer, error) {
	var statement FederationLinkStatement
	if err := decodeFederationLinkDocument(raw, &statement); err != nil {
		return verifiedLinkPeer{}, fmt.Errorf("%w: %v", ErrLinkStatementInvalid, err)
	}
	peerKind := "cloud"
	if id.siteKind == "cloud" {
		peerKind = "home"
	}
	if !wellFormedLinkStatement(statement) {
		return verifiedLinkPeer{}, ErrLinkStatementInvalid
	}
	if !statementNamesPeer(statement, binding, peer, peerKind) {
		return verifiedLinkPeer{}, ErrLinkStatementBinding
	}
	signing, err := statement.SigningBytes()
	if err != nil {
		return verifiedLinkPeer{}, ErrLinkStatementInvalid
	}
	verified := verifiedLinkPeer{statement: statement}
	if verified.memberKeyID, err = o.verifyPeerSignature(id, statement, signing, now); err != nil {
		return verifiedLinkPeer{}, err
	}
	if !validWireGuardPublicKey(statement.PublicKey) || statement.PublicKey == own.PublicKey || !sharedSecretWorks(o.root, binding.FabricRef, statement.PublicKey) {
		return verifiedLinkPeer{}, ErrLinkStatementKey
	}
	issued, _ := exactFederationLinkTime(statement.IssuedAt)
	if issued.Before(now.Add(-federationLinkStatementMaxAge)) || issued.After(now.Add(federationLinkStatementAhead)) {
		return verifiedLinkPeer{}, ErrLinkStatementStale
	}
	if statement.KeyGeneration != federationLinkKeyGeneration {
		return verifiedLinkPeer{}, ErrLinkStatementKey
	}
	if id.siteKind == "cloud" {
		if !validLinkAddressPair(statement.HomeAddress, statement.CloudAddress) {
			return verifiedLinkPeer{}, ErrLinkAddressesInvalid
		}
		if err := o.refuseTunnelCollision(ctx, WireGuardFabricInterface(binding.FabricRef), statement.CloudAddress, statement.HomeAddress); err != nil {
			return verifiedLinkPeer{}, err
		}
	}
	return verified, nil
}

// verifyPeerSignature is step 4. On Home, under the caller's pin lock, the
// Cloud's statement must carry the pinned, certified member key, whose id it
// returns; on the Cloud, Home's statement must carry the pinned Owner key.
// Pin errors pass through; a bad signature is link_statement_signature.
func (o *OSFederationLinkOperations) verifyPeerSignature(id linkLocalIdentity, statement FederationLinkStatement, signing []byte, now time.Time) (string, error) {
	if id.siteKind != "home" {
		public, err := id.pinnedHomeKey()
		if err != nil {
			return "", err
		}
		if localevidence.VerifyOwnerFederationLinkStatementByPinnedOwner(signing, localevidence.OwnerPolicyStateSignature{
			OwnerRef: statement.Signature.OwnerRef, KeyID: statement.Signature.KeyID, Value: statement.Signature.Value,
		}, id.verifier.OwnerRef, id.verifier.KeyID, public) != nil {
			return "", ErrLinkStatementSignature
		}
		return "", nil
	}
	ownerRef, keyID, public, err := localevidence.OwnerVerificationKey(o.root)
	if err != nil {
		return "", err
	}
	issuer := fleetmember.HomeVerifier{OwnerRef: ownerRef, KeyID: keyID, PublicKey: base64.RawStdEncoding.EncodeToString(public)}
	member, err := fleetmember.RequirePinnedMemberKey(o.root, issuer, statement.StackID,
		fleetmember.MemberRef{SiteRef: statement.SiteRef, NodeRef: statement.NodeRef}, statement.Signature.KeyID, now)
	if err != nil {
		return "", err
	}
	if statement.Signature.OwnerRef != "" || localevidence.VerifyMemberFederationLinkKey(signing,
		localevidence.MemberEvidenceSignature{KeyID: statement.Signature.KeyID, Value: statement.Signature.Value}, member) != nil {
		return "", ErrLinkStatementSignature
	}
	return statement.Signature.KeyID, nil
}

// statementNamesPeer is steps 2 and 3: the statement names the binding's
// stack, fabric and hash, and the binding's other target node and its kind.
func statementNamesPeer(statement FederationLinkStatement, binding *LinkBinding, peer LinkTargetNode, peerKind string) bool {
	return statement.StackID == binding.StackID && statement.FabricRef == binding.FabricRef && statement.BindingHash == binding.BindingHash &&
		statement.SiteRef == peer.SiteRef && statement.NodeRef == peer.NodeRef && statement.SiteKind == peerKind
}

// wellFormedLinkStatement is the shape check of step 1: schema, canonical
// time, site kind, a signature, and the address fields of its side.
func wellFormedLinkStatement(s FederationLinkStatement) bool {
	if s.Schema != federationLinkStatementSchema || s.Signature.KeyID == "" || s.Signature.Value == "" {
		return false
	}
	if _, err := exactFederationLinkTime(s.IssuedAt); err != nil {
		return false
	}
	switch s.SiteKind {
	case "home":
		return s.HomeAddress != "" && s.CloudAddress != "" && s.ServicePort == FederationLinkServicePort
	case "cloud":
		return s.HomeAddress == "" && s.CloudAddress == "" && s.ServicePort == 0
	}
	return false
}

// BindLink verifies the peer's statement and writes this node's link custody
// v2 with activation off and an empty lease. Home needs the Cloud's endpoint
// (<IPv4>:51820) and verifies the statement under the pinned member key,
// holding the pin lock until the custody is written; the Cloud refuses an
// endpoint and verifies under the pinned Home key. A bound peer key is
// replaced only on Home, and only after the bound member key was revoked.
// An identical rebind writes nothing. Nothing is written when a check fails.
// A changed bind of an active link first closes it: the running relay and the
// interface still serve the previous peer. Only Apply opens the link again,
// after it configured the new one.
func (o *OSFederationLinkOperations) BindLink(ctx context.Context, binding *LinkBinding, peerStatement []byte, peerEndpoint string, now time.Time) (LinkBindResult, error) {
	id, err := loadLinkLocalIdentity(o.root)
	if err != nil {
		return LinkBindResult{}, err
	}
	local, peer, err := resolveLinkBinding(binding, id)
	if err != nil {
		return LinkBindResult{}, err
	}
	if (id.siteKind == "home" && !validLinkEndpoint(peerEndpoint)) || (id.siteKind == "cloud" && peerEndpoint != "") {
		return LinkBindResult{}, ErrLinkEndpointInvalid
	}
	// The pin lock comes before the link lock (as in the revocation); every
	// file read that decides the bind runs under the link lock.
	if id.siteKind == "home" {
		releasePins, err := lockLinkMemberPins(o.root)
		if err != nil {
			return LinkBindResult{}, err
		}
		defer releasePins()
	}
	release, err := lockFederationLink(o.root, binding.FabricRef)
	if err != nil {
		return LinkBindResult{}, err
	}
	defer release()
	own, err := o.ownLinkStatement(id, binding, local)
	if err != nil {
		return LinkBindResult{}, err
	}
	verified, err := o.verifyPeerLinkStatement(ctx, id, binding, peer, own, peerStatement, now)
	if err != nil {
		return LinkBindResult{}, err
	}
	record := newFederationLinkCustody(id, binding, own, verified, peerEndpoint)
	result := LinkBindResult{
		FabricRef: binding.FabricRef, Interface: WireGuardFabricInterface(binding.FabricRef), SiteKind: id.siteKind,
		PeerNodeRef: peer.NodeRef, PeerPublicKey: record.Peer.PublicKey, Bound: true,
	}
	existing, err := loadFederationLinkCustody(o.root, id, binding.FabricRef)
	switch {
	case errors.Is(err, os.ErrNotExist):
	case err != nil:
		return LinkBindResult{}, err
	default:
		if err := o.admitPeerReplacement(id, existing, record); err != nil {
			return LinkBindResult{}, err
		}
		record.Activated, record.Lease, record.LastInstalledLeaseIssuedAt = existing.Activated, existing.Lease, existing.LastInstalledLeaseIssuedAt
		record.Signature = existing.Signature
		if reflect.DeepEqual(record, existing) {
			result.Unchanged = true
			return result, nil
		}
		// A changed bind starts closed and without a lease: the lease in force
		// was signed and installed for the bound peer. The last installed time
		// stays for replay protection.
		if existing.Activated {
			if err := o.closeLink(ctx, binding.FabricRef); err != nil {
				return LinkBindResult{}, err
			}
		}
		record.Activated, record.Lease = false, federationLinkLease{}
	}
	return result, writeFederationLinkCustody(o.root, id, record)
}

// admitPeerReplacement is decision 14: a different peer key replaces the
// bound one only on Home, when the bound member key is among the pin's
// revoked keys (the replaced Cloud of design 5.2). The caller holds the pin
// lock.
func (o *OSFederationLinkOperations) admitPeerReplacement(id linkLocalIdentity, existing, record federationLinkCustody) error {
	if existing.Peer.PublicKey == record.Peer.PublicKey {
		return nil
	}
	if id.siteKind != "home" {
		return ErrLinkPeerKeyChanged
	}
	pin, err := fleetmember.ReadMemberKeyPin(o.root, existing.Peer.NodeRef)
	if err != nil {
		return err
	}
	if !slices.Contains(pin.RevokedKeyIDs, existing.Peer.MemberKeyID) {
		return ErrLinkPeerKeyChanged
	}
	return nil
}

func newFederationLinkCustody(id linkLocalIdentity, binding *LinkBinding, own FederationLinkStatement, peer verifiedLinkPeer, endpoint string) federationLinkCustody {
	home := own
	if id.siteKind == "cloud" {
		home = peer.statement
	}
	record := federationLinkCustody{
		Schema: federationLinkCustodySchema, Binding: id.binding, StackID: binding.StackID, FabricRef: binding.FabricRef,
		BindingHash: binding.BindingHash, CustodyAttestationRef: binding.CustodyAttestationRef, LinkContractHash: binding.LinkContractHash, SiteKind: id.siteKind,
		Local: federationLinkLocal{SiteRef: own.SiteRef, NodeRef: own.NodeRef, PublicKey: own.PublicKey, Address: home.HomeAddress, KeyGeneration: own.KeyGeneration},
		Peer: federationLinkPeer{
			SiteRef: peer.statement.SiteRef, NodeRef: peer.statement.NodeRef, PublicKey: peer.statement.PublicKey, Address: home.CloudAddress,
			Endpoint: endpoint, MemberKeyID: peer.memberKeyID,
		},
		ServicePort: FederationLinkServicePort,
	}
	if id.siteKind == "cloud" {
		record.Local.Address, record.Peer.Address = home.CloudAddress, home.HomeAddress
		record.ListenPort = FederationLinkListenPort
	}
	return record
}

// closeLink stops the relay, takes the interface down and empties the peer set
// of fabricRef, whichever of them exist. It does not touch the custody.
func (o *OSFederationLinkOperations) closeLink(ctx context.Context, fabricRef string) error {
	state, err := o.linkState(ctx, fabricRef)
	if err != nil {
		return err
	}
	name := WireGuardFabricInterface(fabricRef)
	if err := o.stopDataplane(ctx, fabricRef); err != nil {
		return err
	}
	if state.link {
		if _, err := o.run(ctx, nil, "ip", "link", "set", "dev", name, "down"); err != nil {
			return err
		}
	}
	if !state.table {
		return nil
	}
	return o.flushPeerSet(ctx, name)
}

// RemoveLink deletes the link of fabricRef on this node: the relay, the
// interface (its peer route goes with it), the nft table, the custody, the
// statement and every key file, then reads back that none is left. It verifies
// no custody signature and deletes only paths derived from fabricRef, so it
// also clears a corrupt record; each step is idempotent.
func (o *OSFederationLinkOperations) RemoveLink(ctx context.Context, fabricRef string) (LinkRemoveResult, error) {
	if !validFederationFabricRef(fabricRef) {
		return LinkRemoveResult{}, errors.New("federation: --fabric-ref must be one federation-link-fabric://sha256/<digest> reference")
	}
	if err := requireLinkCustodyHolder(o.root); err != nil {
		return LinkRemoveResult{}, err
	}
	release, err := lockFederationLink(o.root, fabricRef)
	if err != nil {
		return LinkRemoveResult{}, err
	}
	defer release()
	name := WireGuardFabricInterface(fabricRef)
	before, err := o.linkState(ctx, fabricRef)
	if err != nil {
		return LinkRemoveResult{}, err
	}
	// The relay ends before its interface and route, the guard outlasts both.
	if before.relay {
		if err := o.removeDataplane(ctx, fabricRef); err != nil {
			return LinkRemoveResult{}, err
		}
	}
	if before.link {
		if _, err := o.run(ctx, nil, "ip", "link", "del", "dev", name); err != nil {
			return LinkRemoveResult{}, err
		}
	}
	if before.table {
		if _, err := o.run(ctx, nil, "nft", "delete", "table", "inet", name); err != nil {
			return LinkRemoveResult{}, err
		}
	}
	// The Cloud's host firewall loses the link's port and the relay's rule
	// before the custody that says a link was here; the relay's rule also when
	// an earlier attempt already removed the relay.
	if err := errors.Join(o.closeLinkHostFirewall(ctx, FederationLinkListenPort), o.closeRelayHostFirewall(ctx)); err != nil {
		return LinkRemoveResult{}, err
	}
	for _, file := range before.files {
		if _, err := removeFederationLinkFile(o.root, file); err != nil {
			return LinkRemoveResult{}, err
		}
	}
	after, err := o.linkState(ctx, fabricRef)
	if err != nil {
		return LinkRemoveResult{}, err
	}
	if after.present() {
		return LinkRemoveResult{}, fmt.Errorf("federation: link %s is still present after removal", name)
	}
	return LinkRemoveResult{FabricRef: fabricRef, Interface: name, Removed: true, AlreadyAbsent: !before.present()}, nil
}

// requireLinkCustodyHolder admits Owner custody or member custody (decision
// 8). Removal needs no member key: it signs and verifies nothing.
func requireLinkCustodyHolder(root string) error {
	_, ownerErr := localevidence.LoadOwnerCustody(root)
	if ownerErr == nil {
		return nil
	}
	if _, err := fleetmember.LoadCustody(root); err != nil {
		return fmt.Errorf("%w: %v", ErrLinkCustodyUnavailable, errors.Join(ownerErr, err))
	}
	return nil
}

type federationLinkState struct {
	link, table, relay bool
	files              []string
}

func (s federationLinkState) present() bool {
	return s.link || s.table || s.relay || len(s.files) > 0
}

// linkState is what of the link of fabricRef exists on this host: the
// interface, the nft table, the relay and the custody, statement and key files.
func (o *OSFederationLinkOperations) linkState(ctx context.Context, fabricRef string) (federationLinkState, error) {
	name := WireGuardFabricInterface(fabricRef)
	kind, link, err := o.linkKind(ctx, name)
	if err != nil {
		return federationLinkState{}, err
	}
	if link && kind != "wireguard" {
		return federationLinkState{}, fmt.Errorf("federation: interface %s is not a WireGuard link of this owner", name)
	}
	table, err := o.nftTableExists(ctx, name)
	if err != nil {
		return federationLinkState{}, err
	}
	files, err := federationLinkFiles(o.root)
	if err != nil {
		return federationLinkState{}, err
	}
	_, relay, err := o.ownsDataplane(ctx, fabricRef)
	if err != nil {
		return federationLinkState{}, err
	}
	state := federationLinkState{link: link, table: table, relay: relay}
	for _, file := range files {
		base := strings.TrimPrefix(file, federationLinkCustodyDir+"/")
		if base == name+".json" || base == name+".statement.json" || federationLinkKeyFile(name, base) {
			state.files = append(state.files, file)
		}
	}
	return state, nil
}

// federationLinkKeyFile reports <iface>.<n>.key for any generation n.
func federationLinkKeyFile(name, base string) bool {
	generation, ok := strings.CutPrefix(base, name+".")
	if !ok {
		return false
	}
	generation, ok = strings.CutSuffix(generation, ".key")
	if !ok {
		return false
	}
	_, err := strconv.ParseUint(generation, 10, 32)
	return err == nil
}

// nftTableExists reads `nft -j list tables`; an unreadable answer is an error,
// never "absent".
func (o *OSFederationLinkOperations) nftTableExists(ctx context.Context, name string) (bool, error) {
	raw, err := o.run(ctx, nil, "nft", "-j", "list", "tables")
	if err != nil {
		return false, err
	}
	var listing struct {
		Objects []map[string]json.RawMessage `json:"nftables"`
	}
	if err := json.Unmarshal(raw, &listing); err != nil {
		return false, fmt.Errorf("federation: nft tables cannot be read: %w", err)
	}
	for _, object := range listing.Objects {
		table, ok := object["table"]
		if !ok {
			continue
		}
		var fields struct {
			Family string `json:"family"`
			Name   string `json:"name"`
		}
		if err := json.Unmarshal(table, &fields); err != nil {
			return false, fmt.Errorf("federation: nft tables cannot be read: %w", err)
		}
		if fields.Family == "inet" && fields.Name == name {
			return true, nil
		}
	}
	return false, nil
}

// FlushFederationLinkPeer is step 2 of `fleet revoke-member-key` on Home: it
// closes the link to the revoked member at once. It selects the Home link
// custody whose stack and peer node are the pin's (none: false, nil) and,
// under the link lock, flushes the nft peer set when the table exists, reads
// back that the set is empty and clears the lease in custody, keeping the
// last installed lease time. It is idempotent.
func FlushFederationLinkPeer(ctx context.Context, root string, pin fleetmember.MemberKeyPin) (bool, error) {
	return NewOSFederationLinkOperations(root).FlushPeer(ctx, pin)
}

// FlushPeer is FlushFederationLinkPeer on this owner's host.
func (o *OSFederationLinkOperations) FlushPeer(ctx context.Context, pin fleetmember.MemberKeyPin) (bool, error) {
	id, err := loadLinkLocalIdentity(o.root)
	if err != nil {
		return false, err
	}
	if id.siteKind != "home" {
		return false, errors.New("federation: only Home flushes a member's link")
	}
	records, err := federationLinkCustodies(o.root, id)
	if err != nil {
		return false, err
	}
	flushed := false
	for _, record := range records {
		if record.StackID != pin.StackID || record.Peer.NodeRef != pin.Member.NodeRef {
			continue
		}
		if err := o.flushLinkPeer(ctx, id, record.FabricRef, pin); err != nil {
			return false, err
		}
		flushed = true
	}
	return flushed, nil
}

func (o *OSFederationLinkOperations) flushLinkPeer(ctx context.Context, id linkLocalIdentity, fabricRef string, pin fleetmember.MemberKeyPin) error {
	release, err := lockFederationLink(o.root, fabricRef)
	if err != nil {
		return err
	}
	defer release()
	record, err := loadFederationLinkCustody(o.root, id, fabricRef)
	if err != nil {
		return err
	}
	if record.StackID != pin.StackID || record.Peer.NodeRef != pin.Member.NodeRef {
		return fmt.Errorf("federation: link %s was rebound during the revocation; run the revocation again", WireGuardFabricInterface(fabricRef))
	}
	name := WireGuardFabricInterface(fabricRef)
	table, err := o.nftTableExists(ctx, name)
	if err != nil {
		return err
	}
	if table {
		if err := o.flushPeerSet(ctx, name); err != nil {
			return err
		}
	}
	if record.Lease == (federationLinkLease{}) {
		return nil
	}
	record.Lease = federationLinkLease{}
	return writeFederationLinkCustody(o.root, id, record)
}

// flushPeerSet empties the guard's peer set and reads that back.
func (o *OSFederationLinkOperations) flushPeerSet(ctx context.Context, name string) error {
	flush, err := json.Marshal(map[string]any{"nftables": []map[string]any{{"flush": map[string]any{"set": map[string]any{"family": "inet", "table": name, "name": "peer"}}}}})
	if err != nil {
		return err
	}
	if _, err := o.run(ctx, flush, "nft", "-j", "-f", "-"); err != nil {
		return err
	}
	return o.requireEmptyPeerSet(ctx, name)
}

// requireEmptyPeerSet reads back `nft -j list set inet <iface> peer`: exactly
// one set named peer without elements.
func (o *OSFederationLinkOperations) requireEmptyPeerSet(ctx context.Context, name string) error {
	raw, err := o.run(ctx, nil, "nft", "-j", "list", "set", "inet", name, "peer")
	if err != nil {
		return err
	}
	var listing struct {
		Objects []map[string]json.RawMessage `json:"nftables"`
	}
	if err := json.Unmarshal(raw, &listing); err != nil {
		return fmt.Errorf("federation: the peer set cannot be read: %w", err)
	}
	sets := 0
	for _, object := range listing.Objects {
		set, ok := object["set"]
		if !ok {
			continue
		}
		var fields struct {
			Name     string            `json:"name"`
			Table    string            `json:"table"`
			Elements []json.RawMessage `json:"elem"`
		}
		if err := json.Unmarshal(set, &fields); err != nil || fields.Name != "peer" || fields.Table != name || len(fields.Elements) != 0 {
			return errors.New("federation: the peer set still admits the member after the flush")
		}
		sets++
	}
	if sets != 1 {
		return errors.New("federation: the peer set cannot be read back")
	}
	return nil
}
