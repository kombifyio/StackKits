package nativehost

import (
	"crypto/ecdh"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/kombifyio/stackkits/internal/confinedfs"
	"github.com/kombifyio/stackkits/internal/localevidence"
)

// FederationLinkListenPort is the UDP port the Cloud side of every
// StackKits-owned inter-site link listens on. The Cloud host firewall owner
// admits exactly this port on a Modern Cloud node; an imported custody that
// names another port is refused.
const FederationLinkListenPort uint16 = 51820

// federationLinkTunnelPrefix holds every tunnel address of a StackKits-owned
// link. 198.18.0.0/15 is IANA special-purpose space (RFC 2544): never
// assigned to a home LAN, never routed on the internet, and not a default of
// Docker, Tailscale or Headscale. The link owner still refuses an address
// that an existing route or interface address of the host covers.
var federationLinkTunnelPrefix = netip.MustParsePrefix("198.18.0.0/15")

// WireGuardFabricCustody resolves an external fabric into local runtime
// handles. It is private Owner custody, never a StackSpec field or executor
// artifact. Custody imported from a sealed fabric delivery also names the
// local tunnel address and public key; StackKits then owns the interface and
// creates or reconciles it from the confined private key. Custody adopted
// with `federation link bind` names neither: an external fabric owns that
// interface. Private keys never appear in this struct, logs or commands.
type WireGuardFabricCustody struct {
	// StackID is the stack a delivered link belongs to; the link owner refuses
	// a policy of another stack. Externally staged custody may omit it.
	StackID               string `json:"stackId,omitempty"`
	BindingHash           string `json:"bindingHash"`
	FabricRef             string `json:"fabricRef"`
	CustodyAttestationRef string `json:"custodyAttestationRef"`
	SiteKind              string `json:"siteKind"`
	PeerPublicKey         string `json:"peerPublicKey"`
	PeerAddress           string `json:"peerAddress"`
	LocalAddress          string `json:"localAddress,omitempty"`
	LocalPublicKey        string `json:"localPublicKey,omitempty"`
	ListenPort            uint16 `json:"listenPort,omitempty"`
	PeerEndpoint          string `json:"peerEndpoint,omitempty"`
	OriginServerName      string `json:"originServerName"`
	OriginSocket          string `json:"originSocket"`
	PeerRef               string `json:"peerRef"`
	ServicePort           uint16 `json:"servicePort"`
}

type wireGuardCustodyRecord struct {
	Schema    string                     `json:"schema"`
	Binding   localevidence.LocalBinding `json:"binding"`
	Fabric    WireGuardFabricCustody     `json:"fabric"`
	Activated bool                       `json:"activated,omitempty"`
	// KeyVersion is the delivery version of the imported private key; zero
	// for externally staged custody, which has no key here.
	KeyVersion uint64                                  `json:"keyVersion,omitempty"`
	Signature  localevidence.OwnerPolicyStateSignature `json:"signature"`
}

func WireGuardFabricInterface(fabricRef string) string {
	digest := sha256.Sum256([]byte(fabricRef))
	return "skf" + hex.EncodeToString(digest[:])[:12]
}

func wireGuardCustodyPath(fabricRef string) string {
	return ".stackkit/custody/federation-link/" + WireGuardFabricInterface(fabricRef) + ".json"
}

// wireGuardKeyPath is versioned: a new key never overwrites the one the
// signed record names, so a failed import leaves the previous custody whole.
func wireGuardKeyPath(fabricRef string, version uint64) string {
	return ".stackkit/custody/federation-link/" + WireGuardFabricInterface(fabricRef) + "." + strconv.FormatUint(version, 10) + ".key"
}

func validWireGuardPublicKey(value string) bool {
	key, err := base64.StdEncoding.DecodeString(value)
	return err == nil && len(key) == 32 && base64.StdEncoding.EncodeToString(key) == value
}

func validateWireGuardCustody(c WireGuardFabricCustody) error {
	if !validWireGuardPublicKey(c.PeerPublicKey) {
		return errors.New("federation: exact public WireGuard peer key required")
	}
	if !validCoreHostBootstrapDigest(c.BindingHash) || !strings.HasPrefix(c.FabricRef, "federation-link-fabric://sha256/") ||
		!validCoreHostBootstrapDigest("sha256:"+strings.TrimPrefix(c.FabricRef, "federation-link-fabric://sha256/")) ||
		!strings.HasPrefix(c.CustodyAttestationRef, "federation-link-custody-attestation://sha256/") ||
		!validCoreHostBootstrapDigest("sha256:"+strings.TrimPrefix(c.CustodyAttestationRef, "federation-link-custody-attestation://sha256/")) ||
		(c.SiteKind != "home" && c.SiteKind != "cloud") || c.ServicePort == 0 || c.OriginServerName == "" {
		return errors.New("federation: exact external fabric custody required")
	}
	peer, err := netip.ParseAddr(c.PeerAddress)
	if err != nil || !peer.Is4() || peer.IsLoopback() || peer.String() != c.PeerAddress ||
		(!peer.IsPrivate() && !federationLinkTunnelPrefix.Contains(peer)) {
		return errors.New("federation: one canonical private IPv4 peer address required")
	}
	if c.LocalAddress != "" {
		local, localErr := netip.ParseAddr(c.LocalAddress)
		if localErr != nil || !local.Is4() || local.IsLoopback() || local.String() != c.LocalAddress || local == peer ||
			(!local.IsPrivate() && !federationLinkTunnelPrefix.Contains(local)) {
			return errors.New("federation: localAddress must be one distinct canonical private IPv4 address")
		}
	}
	if c.LocalPublicKey != "" && (!validWireGuardPublicKey(c.LocalPublicKey) || c.LocalPublicKey == c.PeerPublicKey) {
		return errors.New("federation: localPublicKey must be one public WireGuard key distinct from the peer's")
	}
	if c.PeerEndpoint != "" {
		if c.SiteKind != "home" {
			return errors.New("federation: only Home custody may carry a peerEndpoint for outbound initiation")
		}
		epHost, epPortStr, epErr := net.SplitHostPort(c.PeerEndpoint)
		epPort, epPortErr := strconv.Atoi(epPortStr)
		if epErr != nil || strings.TrimSpace(epHost) == "" || strings.ContainsAny(c.PeerEndpoint, " \t\r\n") || epPortErr != nil || epPort < 1 || epPort > 65535 {
			return errors.New("federation: peerEndpoint must be a valid host:port")
		}
	}
	host, port, err := net.SplitHostPort(c.OriginSocket)
	ip := net.ParseIP(host)
	number, numberErr := strconv.Atoi(port)
	if err != nil || ip == nil || !ip.IsLoopback() || numberErr != nil || number < 1 || number > 65535 {
		return errors.New("federation: external fabric must supply one literal loopback origin socket")
	}
	if c.SiteKind == "cloud" && !localevidence.ValidWorkloadPeerRef(c.PeerRef) {
		return errors.New("federation: installed Cloud workload peer required")
	}
	return nil
}

// validateImportedWireGuardCustody adds what StackKits needs to own the
// interface itself: both tunnel addresses inside the tunnel range, the local
// public key, and the contract listen port on the Cloud side, which the Home
// side dials.
func validateImportedWireGuardCustody(c WireGuardFabricCustody) error {
	if err := validateWireGuardCustody(c); err != nil {
		return err
	}
	local, localErr := netip.ParseAddr(c.LocalAddress)
	peer, _ := netip.ParseAddr(c.PeerAddress)
	if localErr != nil || !federationLinkTunnelPrefix.Contains(local) || !federationLinkTunnelPrefix.Contains(peer) {
		return fmt.Errorf("federation: imported tunnel addresses must lie in %s", federationLinkTunnelPrefix)
	}
	if c.LocalPublicKey == "" || strings.TrimSpace(c.StackID) == "" {
		return errors.New("federation: imported custody must name its stack and local public key")
	}
	switch c.SiteKind {
	case "cloud":
		if c.ListenPort != FederationLinkListenPort || c.PeerEndpoint != "" {
			return fmt.Errorf("federation: the Cloud side listens on UDP %d and dials no peer", FederationLinkListenPort)
		}
	case "home":
		_, endpointPort, err := net.SplitHostPort(c.PeerEndpoint)
		if c.ListenPort != 0 || err != nil || endpointPort != strconv.Itoa(int(FederationLinkListenPort)) {
			return fmt.Errorf("federation: the Home side dials the Cloud endpoint on UDP %d and listens on no fixed port", FederationLinkListenPort)
		}
	}
	return nil
}

// BindWireGuardFabric records the local Owner's adoption of external handles.
// It does not create a fabric, select peers, copy keys or activate networking.
func BindWireGuardFabric(root string, custody WireGuardFabricCustody) error {
	if err := validateWireGuardCustody(custody); err != nil {
		return err
	}
	if custody.LocalPublicKey != "" {
		return errors.New("federation: an external fabric is adopted without a local key; a StackKits-owned link arrives as a sealed fabric delivery")
	}
	owner, err := localevidence.LoadOwnerCustody(root)
	if err != nil {
		return err
	}
	record := wireGuardCustodyRecord{Schema: "stackkit.wireguard-fabric-custody/v1", Binding: owner.Binding, Fabric: custody}
	if previous, err := loadWireGuardCustody(root, custody.FabricRef); err == nil {
		if previous.Binding != owner.Binding {
			return errors.New("federation: existing fabric custody belongs to another target")
		}
		if previous.KeyVersion != 0 {
			return errors.New("federation: delivered fabric custody is replaced only by a newer delivery")
		}
		if previous.Fabric == custody {
			return nil
		}
		if previous.Activated {
			return errors.New("federation: stop current local activation before replacing its custody")
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return writeWireGuardCustody(root, record)
}

// ImportWireGuardFabricCustody installs one delivered link key with its
// custody. Every refusal happens before anything is written: the custody and
// key must be exact, the key must derive the delivered public key, the Owner
// must hold this target, and an existing record must be readable, belong to
// this Owner and target, keep its site kind and carry an older version. The
// key then goes to a new versioned 0600 file and the Owner-signed record is
// rewritten to name it; if that write fails the new file is removed and the
// previous custody stays in force. An active link keeps running on its
// current key until the next apply reconciles the interface to the new one.
// The caller owns privateKey and clears it.
func ImportWireGuardFabricCustody(root string, custody WireGuardFabricCustody, privateKey []byte, version uint64) error {
	if err := validateDeliveredWireGuardKey(custody, privateKey, version); err != nil {
		return err
	}
	owner, err := localevidence.LoadOwnerCustody(root)
	if err != nil {
		return err
	}
	previous, err := loadWireGuardCustody(root, custody.FabricRef)
	existing := err == nil
	if err := admitWireGuardReplacement(previous, existing, err, owner.Binding, custody, version); err != nil {
		return err
	}
	keyPath := wireGuardKeyPath(custody.FabricRef, version)
	if err := writeWireGuardKey(root, keyPath, privateKey); err != nil {
		return err
	}
	record := wireGuardCustodyRecord{Schema: "stackkit.wireguard-fabric-custody/v1", Binding: owner.Binding, Fabric: custody, KeyVersion: version}
	if existing {
		record.Activated = previous.Activated
	}
	if err := writeWireGuardCustody(root, record); err != nil {
		return errors.Join(err, removeWireGuardKey(root, keyPath))
	}
	if existing && previous.KeyVersion != 0 {
		// The superseded key is no longer named by any record.
		_ = removeWireGuardKey(root, wireGuardKeyPath(custody.FabricRef, previous.KeyVersion))
	}
	return nil
}

// validateDeliveredWireGuardKey checks the delivery itself: a positive
// version, exact imported custody, and a private key that derives the
// delivered public key.
func validateDeliveredWireGuardKey(custody WireGuardFabricCustody, privateKey []byte, version uint64) error {
	if version == 0 {
		return errors.New("federation: a fabric delivery needs a positive version")
	}
	if err := validateImportedWireGuardCustody(custody); err != nil {
		return err
	}
	if len(privateKey) != 32 {
		return errors.New("federation: exact 32-byte WireGuard private key required")
	}
	derived, err := ecdh.X25519().NewPrivateKey(privateKey)
	if err != nil || base64.StdEncoding.EncodeToString(derived.PublicKey().Bytes()) != custody.LocalPublicKey {
		return errors.New("federation: the delivered private key does not match the delivered public key")
	}
	return nil
}

// admitWireGuardReplacement decides whether the delivery may replace the
// custody in force: it must belong to this Owner target, keep its site kind,
// be newer, and not take over an externally staged link that is active. An
// unreadable record refuses the delivery.
func admitWireGuardReplacement(previous wireGuardCustodyRecord, existing bool, loadErr error, owner localevidence.LocalBinding, custody WireGuardFabricCustody, version uint64) error {
	switch {
	case !existing && !errors.Is(loadErr, os.ErrNotExist):
		return loadErr
	case !existing:
		return nil
	case previous.Binding != owner:
		return errors.New("federation: existing fabric custody belongs to another target")
	case previous.Fabric.SiteKind != custody.SiteKind:
		return errors.New("federation: a fabric delivery cannot change the site kind of existing custody")
	case version <= previous.KeyVersion:
		return errors.New("federation: the fabric delivery is not newer than the custody in force")
	case previous.KeyVersion == 0 && previous.Activated:
		return errors.New("federation: an externally staged link is active; stop it before StackKits takes it over")
	}
	return nil
}

func writeWireGuardKey(root, keyPath string, key []byte) error {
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
	if err := tx.MkdirAll(filepath.ToSlash(filepath.Dir(keyPath)), 0700); err != nil {
		return err
	}
	view, err := fs.View(".")
	if err != nil {
		return err
	}
	result, err := view.WriteAtomic0600NoReplace(keyPath, key)
	if err != nil {
		return err
	}
	if !result.Installed || !result.FileSynced {
		return errors.New("federation: WireGuard private key custody was not durably installed")
	}
	_, err = tx.SyncDirectory(filepath.ToSlash(filepath.Dir(keyPath)))
	return err
}

func removeWireGuardKey(root, keyPath string) error {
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
	raw, info, err := tx.ReadStableBounded(keyPath, 64)
	clear(raw)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	return tx.RemoveRegularFile(keyPath, info)
}

// readWireGuardKey returns the private key the record names. The file must be
// a regular 0600 file of exactly 32 bytes; anything else fails closed. The
// caller clears the returned key.
func readWireGuardKey(root string, record wireGuardCustodyRecord) ([]byte, error) {
	if record.KeyVersion == 0 {
		return nil, errors.New("federation: the fabric custody holds no delivered key")
	}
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
	raw, info, err := tx.ReadStableBounded(wireGuardKeyPath(record.Fabric.FabricRef, record.KeyVersion), 64)
	if err != nil {
		clear(raw)
		return nil, err
	}
	if info == nil || !info.Mode().IsRegular() || info.Mode().Perm() != 0o600 || len(raw) != 32 {
		clear(raw)
		return nil, errors.New("federation: stored WireGuard private key custody is invalid or not 0600")
	}
	return raw, nil
}

func writeWireGuardCustody(root string, record wireGuardCustodyRecord) error {
	record.Signature = localevidence.OwnerPolicyStateSignature{}
	unsigned, err := json.Marshal(record)
	if err != nil {
		return err
	}
	record.Signature, err = localevidence.SignOwnerPolicyState(root, unsigned)
	if err != nil {
		return err
	}
	raw, err := json.Marshal(record)
	if err != nil {
		return err
	}
	fs, err := confinedfs.Open(root)
	if err != nil {
		return err
	}
	defer fs.Close()
	tx, err := fs.BeginTransaction()
	if err != nil {
		return err
	}
	defer tx.Close()
	path := wireGuardCustodyPath(record.Fabric.FabricRef)
	if err := tx.MkdirAll(filepath.ToSlash(filepath.Dir(path)), 0700); err != nil {
		return err
	}
	view, err := fs.View(".")
	if err != nil {
		return err
	}
	result, err := view.WriteAtomic0600(path, raw)
	if err != nil {
		return err
	}
	if !result.Installed || !result.FileSynced {
		return errors.New("federation: custody write was not durably installed")
	}
	_, err = tx.SyncDirectory(filepath.ToSlash(filepath.Dir(path)))
	return err
}

func setWireGuardActivation(root, fabricRef string, active bool) error {
	record, err := loadWireGuardCustody(root, fabricRef)
	if err != nil {
		return err
	}
	record.Activated = active
	return writeWireGuardCustody(root, record)
}

func activatedWireGuardCustodies(root string) ([]wireGuardCustodyRecord, error) {
	fs, err := confinedfs.Open(root)
	if err != nil {
		return nil, err
	}
	defer fs.Close()
	tx, err := fs.BeginTransaction()
	if err != nil {
		return nil, err
	}
	defer tx.Close()
	entries, err := tx.Walk(".stackkit/custody/federation-link")
	if err != nil {
		return nil, err
	}
	var result []wireGuardCustodyRecord
	for _, entry := range entries {
		if !strings.HasSuffix(entry.Path, ".json") {
			continue
		}
		raw, _, err := tx.ReadStableBounded(entry.Path, 64<<10)
		if err != nil {
			return nil, err
		}
		var hint wireGuardCustodyRecord
		if err := json.Unmarshal(raw, &hint); err != nil {
			return nil, err
		}
		if entry.Path != wireGuardCustodyPath(hint.Fabric.FabricRef) {
			return nil, errors.New("federation: substituted custody path")
		}
		record, err := loadWireGuardCustody(root, hint.Fabric.FabricRef)
		if err != nil {
			return nil, err
		}
		if record.Activated {
			result = append(result, record)
		}
	}
	return result, nil
}

func loadWireGuardCustody(root, fabricRef string) (wireGuardCustodyRecord, error) {
	var record wireGuardCustodyRecord
	fs, err := confinedfs.Open(root)
	if err != nil {
		return record, err
	}
	defer fs.Close()
	tx, err := fs.BeginTransaction()
	if err != nil {
		return record, err
	}
	defer tx.Close()
	raw, _, err := tx.ReadStableBounded(wireGuardCustodyPath(fabricRef), 64<<10)
	if err != nil {
		return record, err
	}
	if err := json.Unmarshal(raw, &record); err != nil {
		return record, err
	}
	signature := record.Signature
	record.Signature = localevidence.OwnerPolicyStateSignature{}
	unsigned, err := json.Marshal(record)
	if err != nil {
		return record, err
	}
	if err := localevidence.VerifyOwnerPolicyState(root, unsigned, signature); err != nil {
		return record, err
	}
	if record.Schema != "stackkit.wireguard-fabric-custody/v1" || record.Fabric.FabricRef != fabricRef {
		return record, errors.New("federation: substituted external fabric custody")
	}
	return record, validateWireGuardCustody(record.Fabric)
}
