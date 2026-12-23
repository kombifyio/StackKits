package nativehost

import (
	"bytes"
	"context"
	"crypto/ecdh"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"os"
	"os/exec"
	"reflect"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
)

// linkHandshakeWait bounds how long Verify waits for the peer: one keepalive
// interval of Home (25 s) and one handshake retry (5 s).
const linkHandshakeWait = 30 * time.Second

type OSFederationLinkOperations struct {
	root string
	mu   sync.Mutex
	// runner replaces process execution in tests; nil runs the command.
	runner func(ctx context.Context, input []byte, name string, args ...string) ([]byte, error)
	// hostRoot confines the relay's host files in tests; empty is this host.
	// dial and setHomeFirewall replace the relay's connection and the Home
	// firewall in tests; nil uses them.
	hostRoot string
	// clockSynchronized replaces the kernel's clock state in tests.
	clockSynchronized func() bool
	serverBinary      stackKitServerBinarySource
	dial              func(ctx context.Context, address string) (net.Conn, error)
	setHomeFirewall   func(ctx context.Context, link, address string) error
}

func NewOSFederationLinkOperations(root string) *OSFederationLinkOperations {
	return &OSFederationLinkOperations{root: root, hostRoot: "/", serverBinary: releaseStackKitServerBinary, clockSynchronized: hostClockSynchronized}
}

// linkSystemPath is where the link owner takes its commands from; the
// caller's PATH is never consulted.
var linkSystemPath = []string{"/usr/sbin", "/usr/bin", "/sbin", "/bin"}

// linkSystemCommand resolves name in linkSystemPath, or exec.ErrNotFound.
func linkSystemCommand(name string) (string, error) {
	for _, directory := range linkSystemPath {
		candidate := directory + "/" + name
		if info, err := os.Stat(candidate); err == nil && info.Mode().IsRegular() && info.Mode().Perm()&0o111 != 0 {
			return candidate, nil
		}
	}
	return "", exec.ErrNotFound
}

// run is internal to this owner. Callers supply only typed policy/custody;
// the invocations below never read WireGuard private keys or execute a shell.
func (o *OSFederationLinkOperations) run(ctx context.Context, input []byte, name string, args ...string) ([]byte, error) {
	if o.runner != nil {
		return o.runner(ctx, input, name, args...)
	}
	if runtime.GOOS != "linux" {
		return nil, errors.New("federation: external WireGuard activation requires Linux")
	}
	path, err := linkSystemCommand(name)
	if err != nil {
		return nil, fmt.Errorf("federation: %s operation failed: %w", name, err)
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	command := exec.CommandContext(ctx, path, args...)
	command.Env = []string{"PATH=" + strings.Join(linkSystemPath, ":"), "LANG=C", "LC_ALL=C"}
	command.Stdin = bytes.NewReader(input)
	// Only stdout is the readback: a warning on stderr never reaches a JSON
	// parser. stderr names the cause of a failure.
	output := &cloudHostSecurityBoundedBuffer{remaining: 64 << 10}
	diagnostics := &cloudHostSecurityBoundedBuffer{remaining: 512}
	command.Stdout, command.Stderr = output, diagnostics
	if err := command.Run(); err != nil {
		if text := strings.TrimSpace(diagnostics.String()); text != "" {
			return nil, fmt.Errorf("federation: %s operation failed: %w (%s)", name, err, text)
		}
		return nil, fmt.Errorf("federation: %s operation failed: %w", name, err)
	}
	if output.exceeded {
		return nil, errors.New("federation: OS readback exceeded bound")
	}
	return output.Bytes(), nil
}

// custodyRecord loads this node's link custody v2 for the policy: a record of
// this node for its site, stack, binding and attestation, and an overlay
// scoped to one Home and one Cloud Site. On Home the pin of the bound member
// must still carry the bound member key; on both nodes a lease must be in
// force. The binding itself has no validity window: the lease bounds the
// link.
func (o *OSFederationLinkOperations) custodyRecord(p FederationLinkApplyPolicy) (federationLinkCustody, error) {
	id, err := loadLinkLocalIdentity(o.root)
	if err != nil {
		return federationLinkCustody{}, err
	}
	record, err := loadFederationLinkCustody(o.root, id, p.Binding.FabricRef)
	if err != nil {
		return record, err
	}
	if !custodyBoundToTarget(record, p) || !overlayPolicyScoped(p) {
		return record, errors.New("federation: policy differs from local link custody")
	}
	if record.SiteKind == "home" {
		if err := peerStillAdmitted(o.root, record); err != nil {
			return record, err
		}
	}
	_, err = leaseInForce(record, time.Now())
	return record, err
}

// custodyBoundToTarget reports whether the custody matches the policy's site,
// node, channel, site kind, stack, link and attestation.
func custodyBoundToTarget(record federationLinkCustody, p FederationLinkApplyPolicy) bool {
	return p.SiteRef == record.Binding.SiteRef && p.NodeRef == record.Binding.NodeRef &&
		p.ExecutionChannelRef == record.Binding.ChannelRef && p.SiteKind == record.SiteKind && p.StackID == record.StackID &&
		record.holdsBinding(p.Binding.BindingHash, p.Binding.LinkContractHash) && p.Binding.CustodyAttestationRef == record.CustodyAttestationRef
}

// overlayPolicyScoped reports a WireGuard overlay initiated outbound, scoped
// to declared flows between exactly one Home and one Cloud site, advertising
// no routes.
func overlayPolicyScoped(p FederationLinkApplyPolicy) bool {
	return p.Overlay.Implementation == "wireguard" && p.Overlay.Initiation == "local-outbound" &&
		p.Overlay.TrafficMode == "policy-scoped" && len(p.HomeSiteRefs) == 1 && len(p.CloudSiteRefs) == 1 &&
		!p.Overlay.AdvertiseDefaultRoute && !p.Overlay.AdvertisePrivateSubnets && !p.Overlay.AllowBroadRoutes
}

// EstablishInterSiteLink configures and activates this node's half of the
// link with its relay and reads the configuration back. It does not wait for
// the peer: the other Site may not have applied yet, so the handshake belongs
// to Verify.
func (o *OSFederationLinkOperations) EstablishInterSiteLink(ctx context.Context, p FederationLinkApplyPolicy) (result FederationLinkObservation, err error) {
	o.mu.Lock()
	defer o.mu.Unlock()
	record, err := o.custodyRecord(p)
	if err != nil {
		return result, err
	}
	// Apply refuses a lease with under 60 s left before it touches the host,
	// so an ending lease never downs a running link. The guard checks again
	// under the locks.
	if _, err := leaseGuardTimeout(record, time.Now()); err != nil {
		return result, err
	}
	if err := o.ensureLinkTools(ctx); err != nil {
		return result, err
	}
	name := WireGuardFabricInterface(record.FabricRef)
	if err := o.haltLinkBoot(ctx, false); err != nil {
		return result, err
	}
	if err := o.ensureInterface(ctx, record); err != nil {
		return result, err
	}
	if err := o.verifyInterface(ctx, record, false); err != nil {
		return result, err
	}
	if err := o.reconcileObsolete(ctx, p); err != nil {
		return result, err
	}
	// The relay starts again at the end; it never runs while its interface is
	// down.
	if err := o.haltDataplane(ctx); err != nil {
		return result, err
	}
	if _, err := o.run(ctx, nil, "ip", "link", "set", "dev", name, "down"); err != nil {
		return result, err
	}
	defer func() {
		if err != nil {
			cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
			defer cancel()
			relayErr := o.stopDataplane(cleanup, record.FabricRef)
			_, stopErr := o.run(cleanup, nil, "ip", "link", "set", "dev", name, "down")
			if stopErr == nil {
				stopErr = setFederationLinkActivation(o.root, record.FabricRef, false)
			}
			err = errors.Join(err, relayErr, stopErr)
		}
	}()
	opened, err := o.openLinkHostFirewall(ctx, record)
	defer func() {
		// A failed Apply takes back the firewall rules this run opened.
		if err != nil {
			cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
			defer cancel()
			err = errors.Join(err, opened.undo(cleanup, o))
		}
	}()
	if err != nil {
		return result, err
	}
	if err = o.raiseLink(ctx, record, false); err != nil {
		return result, err
	}
	// The relay needs no answer of the peer: Apply proves that it accepts on
	// this node, and Verify proves the path.
	if err = o.installDataplane(ctx, record); err != nil {
		return result, err
	}
	if result, err = o.observe(ctx, p, FederationLinkConfigured); err != nil {
		return result, err
	}
	return result, o.adoptAppliedBinding(record, p)
}

// ensureLinkTools installs the distribution's wireguard-tools when the wg
// command is absent: a stock server image has the kernel's WireGuard but not
// the command that configures it.
func (o *OSFederationLinkOperations) ensureLinkTools(ctx context.Context) error {
	if o.runner != nil || runtime.GOOS != "linux" {
		return nil
	}
	if _, err := linkSystemCommand("wg"); err == nil {
		return nil
	}
	apt, err := linkSystemCommand("apt-get")
	if err != nil {
		return errors.New("federation: the wg command is missing on this server; install wireguard-tools and repeat")
	}
	// A new server often still installs its first updates and holds the lock.
	ctx, cancel := context.WithTimeout(ctx, 6*time.Minute)
	defer cancel()
	var problems string
	for _, step := range [][]string{{"update"}, {"install", "-y", "--no-install-recommends", "wireguard-tools"}} {
		command := exec.CommandContext(ctx, apt, append([]string{"-q", "-o", "DPkg::Lock::Timeout=240"}, step...)...) // #nosec G204 -- fixed apt-get arguments.
		command.Env = []string{"PATH=" + strings.Join(linkSystemPath, ":"), "LANG=C", "LC_ALL=C", "DEBIAN_FRONTEND=noninteractive", "NEEDRESTART_SUSPEND=1"}
		output, stepErr := command.CombinedOutput()
		if err = stepErr; err != nil {
			problems = strings.TrimSpace(string(output))
			problems = problems[max(0, len(problems)-400):]
		}
	}
	// The package lists can be current without an update, so only the
	// installation decides.
	if err != nil {
		return fmt.Errorf("federation: wireguard-tools could not be installed; check that this server is online and repeat: %w (%s)", err, problems)
	}
	return nil
}

// adoptAppliedBinding makes the custody name the binding this Apply proved,
// when it held the same link under another StackSpec, and keeps the contract
// hash a record written before it was kept lacks. Peer, addresses, lease and
// activation stay as they are.
func (o *OSFederationLinkOperations) adoptAppliedBinding(record federationLinkCustody, p FederationLinkApplyPolicy) error {
	if record.BindingHash == p.Binding.BindingHash && record.LinkContractHash == p.Binding.LinkContractHash {
		return nil
	}
	return o.withAdmittedCustody(record, func(id linkLocalIdentity, current federationLinkCustody) error {
		current.BindingHash, current.LinkContractHash = p.Binding.BindingHash, p.Binding.LinkContractHash
		return writeFederationLinkCustody(o.root, id, current)
	})
}

// raiseLink takes the configured link up: first the guard, then the interface
// and the peer route.
func (o *OSFederationLinkOperations) raiseLink(ctx context.Context, record federationLinkCustody, restoring bool) error {
	if err := o.installLinkGuard(ctx, record, restoring); err != nil {
		return err
	}
	name := WireGuardFabricInterface(record.FabricRef)
	if _, err := o.run(ctx, nil, "ip", "link", "set", "dev", name, "up"); err != nil {
		return err
	}
	// Linux removes unicast device routes when an interface goes down. Add only
	// the adopted peer /32; never replace a route owned by another interface.
	if _, err := o.run(ctx, nil, "ip", "route", "add", record.Peer.Address+"/32", "dev", name); err != nil {
		return err
	}
	return o.refusePolicyRouting(ctx, name, record.Peer.Address)
}

// refusePolicyRouting requires that the kernel sends the peer's tunnel address
// through the link. A VPN that takes all traffic by policy routing (an exit
// node, a rule ahead of the main table) would carry it elsewhere; StackKits
// does not change the host's routing rules, it names the VPN.
func (o *OSFederationLinkOperations) refusePolicyRouting(ctx context.Context, name, peer string) error {
	raw, err := o.run(ctx, nil, "ip", "-j", "-4", "route", "get", peer)
	if err != nil {
		return err
	}
	return linkPolicyRouted(name, peer, raw)
}

// linkPolicyRouted reads `ip -j -4 route get <peer>`: one route that leaves by
// the link's interface, or link_vpn_policy_routing.
func linkPolicyRouted(name, peer string, raw []byte) error {
	var routes []struct {
		Dev   string `json:"dev"`
		Table string `json:"table"`
	}
	if err := json.Unmarshal(raw, &routes); err != nil || len(routes) != 1 {
		return fmt.Errorf("federation: the route to the peer %s cannot be read", peer)
	}
	if routes[0].Dev != name {
		return fmt.Errorf("%w: the kernel sends the peer's tunnel address %s through %s, not through %s", ErrLinkVPNPolicyRouting, peer, routes[0].Dev, name)
	}
	return nil
}

// installGuardAndActivate installs the guard and marks the custody active
// under one hold of the link lock, so a revocation flush runs before or after
// both, never between them. On Home it first takes the pin lock (the order of
// the revocation) and refuses a member whose pin no longer carries the bound
// key, so an Apply racing or following a revocation never re-admits the
// peer. The custody is read again under the locks: the guard takes its
// timeout from the lease in force now, and a link rebound since the
// interface was configured is refused.
func (o *OSFederationLinkOperations) installGuardAndActivate(ctx context.Context, record federationLinkCustody) error {
	return o.installLinkGuard(ctx, record, false)
}

// installLinkGuard is installGuardAndActivate, or for a restore the same guard
// for a link that must still be active: a restore never activates.
func (o *OSFederationLinkOperations) installLinkGuard(ctx context.Context, record federationLinkCustody, restoring bool) error {
	return o.withAdmittedCustody(record, func(_ linkLocalIdentity, current federationLinkCustody) error {
		if restoring && !current.Activated {
			return fmt.Errorf("%w: the link was stopped meanwhile", ErrLinkNotRestored)
		}
		if err := o.installGuard(ctx, current, time.Now()); err != nil || restoring {
			return err
		}
		return setFederationLinkActivationLocked(o.root, record.FabricRef, true)
	})
}

// withAdmittedCustody runs step on the custody read again under the pin lock
// (on Home) and the link lock: a link rebound since record was read, and on
// Home a member whose pin no longer carries the bound key, are refused.
func (o *OSFederationLinkOperations) withAdmittedCustody(record federationLinkCustody, step func(id linkLocalIdentity, current federationLinkCustody) error) error {
	if record.SiteKind == "home" {
		releasePins, err := lockLinkMemberPins(o.root)
		if err != nil {
			return err
		}
		defer releasePins()
	}
	release, err := lockFederationLink(o.root, record.FabricRef)
	if err != nil {
		return err
	}
	defer release()
	id, err := loadLinkLocalIdentity(o.root)
	if err != nil {
		return err
	}
	current, err := loadFederationLinkCustody(o.root, id, record.FabricRef)
	if err != nil {
		return err
	}
	if !sameLinkBinding(current, record) {
		return errors.New("federation: the link custody changed during apply; run apply again")
	}
	if current.SiteKind == "home" {
		if err := peerStillAdmitted(o.root, current); err != nil {
			return err
		}
	}
	return step(id, current)
}

func (o *OSFederationLinkOperations) reconcileObsolete(ctx context.Context, p FederationLinkExpectation) error {
	id, err := loadLinkLocalIdentity(o.root)
	if err != nil {
		return err
	}
	previous, err := activatedFederationLinkCustodies(o.root, id)
	if err != nil {
		return err
	}
	for _, record := range previous {
		// Only links this node activated are reconciled; a bound link that
		// was never activated stays untouched.
		if record.FabricRef != p.Binding.FabricRef {
			if err := o.stopInterSiteLink(ctx, record.FabricRef); err != nil {
				return err
			}
		}
	}
	return nil
}

// VerifyInterSiteLink reads this node's half of the link back and requires a
// handshake with the bound peer. It changes nothing.
func (o *OSFederationLinkOperations) VerifyInterSiteLink(ctx context.Context, p FederationLinkExpectation) (FederationLinkObservation, error) {
	o.mu.Lock()
	defer o.mu.Unlock()
	return o.observe(ctx, p, FederationLinkHandshakeVerified)
}

// stopInterSiteLink takes down an obsolete link this node activated, its relay
// first, reads back that it is down and clears its activation. Deleting it is
// `link remove`.
func (o *OSFederationLinkOperations) stopInterSiteLink(ctx context.Context, fabricRef string) error {
	id, err := loadLinkLocalIdentity(o.root)
	if err != nil {
		return err
	}
	if _, err := loadFederationLinkCustody(o.root, id, fabricRef); err != nil {
		return err
	}
	if err := o.stopDataplane(ctx, fabricRef); err != nil {
		return err
	}
	name := WireGuardFabricInterface(fabricRef)
	if _, err := o.run(ctx, nil, "ip", "link", "set", "dev", name, "down"); err != nil {
		return err
	}
	raw, err := o.run(ctx, nil, "ip", "-j", "link", "show", "dev", name)
	if err != nil {
		return err
	}
	var links []struct {
		Flags []string `json:"flags"`
	}
	if err := json.Unmarshal(raw, &links); err != nil {
		return err
	}
	if len(links) != 1 {
		return errors.New("federation: stopped interface missing")
	}
	for _, flag := range links[0].Flags {
		if flag == "UP" {
			return errors.New("federation: interface remained active")
		}
	}
	if err := o.closeLinkHostFirewall(ctx, FederationLinkListenPort); err != nil {
		return err
	}
	return setFederationLinkActivation(o.root, fabricRef, false)
}

// ensureInterface makes the kernel interface match the link custody;
// StackKits always owns the interface. It refuses a tunnel address an
// existing route or address of the host already covers, creates the
// interface when it is missing, and otherwise reconciles key, listen port,
// peer set and address to the custody in force. An interface this call
// created is deleted again when configuring it fails, so no half-created
// interface is left behind. A stored key that is not the one the custody
// signed is refused before the host is touched.
func (o *OSFederationLinkOperations) ensureInterface(ctx context.Context, record federationLinkCustody) (err error) {
	name := WireGuardFabricInterface(record.FabricRef)
	key, err := o.boundPrivateKey(record)
	if err != nil {
		return err
	}
	clear(key)
	if err := o.refuseTunnelCollision(ctx, name, record.Local.Address, record.Peer.Address); err != nil {
		return err
	}
	kind, exists, err := o.linkKind(ctx, name)
	if err != nil {
		return err
	}
	if exists && kind != "wireguard" {
		return fmt.Errorf("federation: interface %s exists and is not a WireGuard interface", name)
	}
	if !exists {
		if _, err := o.run(ctx, nil, "ip", "link", "add", "dev", name, "type", "wireguard"); err != nil {
			return err
		}
		defer func() {
			if err != nil {
				cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
				defer cancel()
				_, deleteErr := o.run(cleanup, nil, "ip", "link", "del", "dev", name)
				err = errors.Join(err, deleteErr)
			}
		}()
	}
	return o.configureInterface(ctx, name, record)
}

func (o *OSFederationLinkOperations) configureInterface(ctx context.Context, name string, record federationLinkCustody) error {
	current, err := o.run(ctx, nil, "wg", "show", name, "public-key")
	if err != nil {
		return err
	}
	if strings.TrimSpace(string(current)) != record.Local.PublicKey {
		if err := o.setPrivateKey(ctx, name, record); err != nil {
			return err
		}
		current, err = o.run(ctx, nil, "wg", "show", name, "public-key")
		if err != nil {
			return err
		}
		if strings.TrimSpace(string(current)) != record.Local.PublicKey {
			return errors.New("federation: interface key does not match the bound public key")
		}
	}
	if record.SiteKind == "cloud" {
		if _, err := o.run(ctx, nil, "wg", "set", name, "listen-port", strconv.Itoa(int(record.ListenPort))); err != nil {
			return err
		}
	}
	peers, err := o.run(ctx, nil, "wg", "show", name, "peers")
	if err != nil {
		return err
	}
	for _, peer := range strings.Fields(string(peers)) {
		if peer != record.Peer.PublicKey {
			if _, err := o.run(ctx, nil, "wg", "set", name, "peer", peer, "remove"); err != nil {
				return err
			}
		}
	}
	keepalive := "0"
	if record.SiteKind == "home" {
		keepalive = "25"
	}
	peerArgs := []string{"set", name, "peer", record.Peer.PublicKey, "allowed-ips", record.Peer.Address + "/32", "persistent-keepalive", keepalive}
	if record.SiteKind == "home" {
		peerArgs = append(peerArgs, "endpoint", record.Peer.Endpoint)
	}
	if _, err := o.run(ctx, nil, "wg", peerArgs...); err != nil {
		return err
	}
	return o.reconcileAddress(ctx, name, record.Local.Address)
}

// boundPrivateKey reads the stored private key and requires its public half to
// be the one in the signed custody. The caller clears the returned key.
func (o *OSFederationLinkOperations) boundPrivateKey(record federationLinkCustody) ([]byte, error) {
	key, err := readWireGuardKey(o.root, record.FabricRef)
	if err != nil {
		return nil, err
	}
	private, err := ecdh.X25519().NewPrivateKey(key)
	if err != nil || base64.StdEncoding.EncodeToString(private.PublicKey().Bytes()) != record.Local.PublicKey {
		clear(key)
		return nil, errors.New("federation: the stored WireGuard key is not the one the link custody signed")
	}
	return key, nil
}

// setPrivateKey hands the confined key to wg on stdin, so it never appears in
// an argument, a path wg would reopen, or a Go string.
func (o *OSFederationLinkOperations) setPrivateKey(ctx context.Context, name string, record federationLinkCustody) error {
	key, err := o.boundPrivateKey(record)
	if err != nil {
		return err
	}
	defer clear(key)
	input := make([]byte, base64.StdEncoding.EncodedLen(len(key))+1)
	defer clear(input)
	base64.StdEncoding.Encode(input, key)
	input[len(input)-1] = '\n'
	_, err = o.run(ctx, input, "wg", "set", name, "private-key", "/dev/stdin")
	return err
}

// linkUp reports whether the interface exists and is up.
func (o *OSFederationLinkOperations) linkUp(ctx context.Context, name string) (bool, error) {
	raw, err := o.run(ctx, nil, "ip", "-j", "-d", "link", "show")
	if err != nil {
		return false, err
	}
	var links []struct {
		Name  string   `json:"ifname"`
		Flags []string `json:"flags"`
	}
	if err := json.Unmarshal(raw, &links); err != nil {
		return false, err
	}
	for _, link := range links {
		if link.Name == name {
			return slices.Contains(link.Flags, "UP"), nil
		}
	}
	return false, nil
}

func (o *OSFederationLinkOperations) linkKind(ctx context.Context, name string) (string, bool, error) {
	raw, err := o.run(ctx, nil, "ip", "-j", "-d", "link", "show")
	if err != nil {
		return "", false, err
	}
	var links []struct {
		Name     string `json:"ifname"`
		LinkInfo struct {
			Kind string `json:"info_kind"`
		} `json:"linkinfo"`
	}
	if err := json.Unmarshal(raw, &links); err != nil {
		return "", false, err
	}
	for _, link := range links {
		if link.Name == name {
			return link.LinkInfo.Kind, true, nil
		}
	}
	return "", false, nil
}

// reconcileAddress leaves exactly the bound /32 on the interface.
func (o *OSFederationLinkOperations) reconcileAddress(ctx context.Context, name, local string) error {
	raw, err := o.run(ctx, nil, "ip", "-j", "addr", "show", "dev", name)
	if err != nil {
		return err
	}
	var links []struct {
		Addresses []struct {
			Family string `json:"family"`
			Local  string `json:"local"`
			Prefix int    `json:"prefixlen"`
		} `json:"addr_info"`
	}
	if err := json.Unmarshal(raw, &links); err != nil {
		return err
	}
	present := false
	for _, link := range links {
		for _, address := range link.Addresses {
			if address.Family == "inet" && address.Local == local && address.Prefix == 32 {
				present = true
				continue
			}
			if address.Family != "inet" {
				continue
			}
			if _, err := o.run(ctx, nil, "ip", "addr", "del", address.Local+"/"+strconv.Itoa(address.Prefix), "dev", name); err != nil {
				return err
			}
		}
	}
	if present {
		return nil
	}
	_, err = o.run(ctx, nil, "ip", "addr", "add", local+"/32", "dev", name)
	return err
}

// refuseTunnelCollision fails closed when a route or an interface address of
// the host, other than the link's own, covers either tunnel address: such a
// /32 on the link would shadow a host of the owner's network.
func (o *OSFederationLinkOperations) refuseTunnelCollision(ctx context.Context, name, local, peer string) error {
	routes, err := o.run(ctx, nil, "ip", "-j", "-4", "route", "show", "table", "all")
	if err != nil {
		return err
	}
	addresses, err := o.run(ctx, nil, "ip", "-j", "-4", "addr", "show")
	if err != nil {
		return err
	}
	return tunnelCollision(name, local, peer, routes, addresses)
}

// freeTunnelPair returns the proposed tunnel addresses when no route or
// address of the host covers them, and otherwise the first free /30 after
// them in the tunnel range, wrapping around. The link's own interface does not
// count against it. Only a host without any free /30 refuses
// (link_address_collision with the proposal's reason).
func (o *OSFederationLinkOperations) freeTunnelPair(ctx context.Context, name, home, cloud string) (string, string, error) {
	routes, err := o.run(ctx, nil, "ip", "-j", "-4", "route", "show", "table", "all")
	if err != nil {
		return "", "", err
	}
	addresses, err := o.run(ctx, nil, "ip", "-j", "-4", "addr", "show")
	if err != nil {
		return "", "", err
	}
	return nextFreeTunnelPair(name, home, cloud, routes, addresses)
}

// nextFreeTunnelPair is freeTunnelPair over the readbacks of
// `ip -j -4 route show table all` and `ip -j -4 addr show`, decoded once.
func nextFreeTunnelPair(name, home, cloud string, routesJSON, addressesJSON []byte) (string, string, error) {
	held, readErr := hostPrefixes(name, routesJSON, addressesJSON)
	if readErr != nil {
		return "", "", wrapLinkCollision(readErr)
	}
	first := pairCollision(held, home, cloud)
	if first == nil || errors.Is(first, ErrLinkAddressesInvalid) {
		return home, cloud, first
	}
	start, err := netip.ParseAddr(home)
	if err != nil || !federationLinkTunnelPrefix.Contains(start) {
		return "", "", ErrLinkAddressesInvalid
	}
	base := federationLinkTunnelPrefix.Addr().As4()
	origin := uint32(base[0])<<24 | uint32(base[1])<<16 | uint32(base[2])<<8 | uint32(base[3])
	offset := start.As4()
	block := (uint32(offset[0])<<24 | uint32(offset[1])<<16 | uint32(offset[2])<<8 | uint32(offset[3]) - origin) / 4
	blocks := uint32(1) << (32 - federationLinkTunnelPrefix.Bits() - 2)
	for step := uint32(1); step < blocks; step++ {
		at := origin + ((block+step)%blocks)*4
		candidateHome := netip.AddrFrom4([4]byte{byte(at >> 24), byte(at >> 16), byte(at >> 8), byte(at + 1)}).String()
		candidateCloud := netip.AddrFrom4([4]byte{byte(at >> 24), byte(at >> 16), byte(at >> 8), byte(at + 2)}).String()
		if pairCollision(held, candidateHome, candidateCloud) == nil {
			return candidateHome, candidateCloud, nil
		}
	}
	return "", "", first
}

// tunnelCollision is the collision rule over `ip -j -4 route show table all`
// and `ip -j -4 addr show`: any prefix other than a default route, held by
// another device or by no device, that contains the local or the peer tunnel
// address refuses the link. A route it cannot read refuses it too. Every
// refusal is link_address_collision.
func tunnelCollision(name, localAddress, peerAddress string, routesJSON, addressesJSON []byte) error {
	held, err := hostPrefixes(name, routesJSON, addressesJSON)
	if err != nil {
		return wrapLinkCollision(err)
	}
	return pairCollision(held, localAddress, peerAddress)
}

// heldPrefix is a route or an address of the host and the device that holds it.
type heldPrefix struct {
	prefix netip.Prefix
	owner  string
}

// pairCollision refuses a tunnel pair that one of the held prefixes covers.
func pairCollision(held []heldPrefix, localAddress, peerAddress string) error {
	local, localErr := netip.ParseAddr(localAddress)
	peer, peerErr := netip.ParseAddr(peerAddress)
	if localErr != nil || peerErr != nil {
		return ErrLinkAddressesInvalid
	}
	for _, h := range held {
		// A split default route (0.0.0.0/1 and 128.0.0.0/1, as a full-tunnel
		// VPN sets it) is a default route: the link's /32 is more specific.
		if h.prefix.Bits() > 1 && (h.prefix.Contains(local) || h.prefix.Contains(peer)) {
			return fmt.Errorf("%w: tunnel addresses %s and %s overlap %s on %s; the link would shadow that network", ErrLinkAddressCollision, localAddress, peerAddress, h.prefix, h.owner)
		}
	}
	return nil
}

func wrapLinkCollision(err error) error {
	if err == nil || errors.Is(err, ErrLinkAddressCollision) {
		return err
	}
	return fmt.Errorf("%w: %v", ErrLinkAddressCollision, err)
}

// hostPrefixes reads every route other than a default route, a throw route or
// the link's own, and every IPv4 address of another interface. A route or an
// address it cannot read is an error.
func hostPrefixes(name string, routesJSON, addressesJSON []byte) ([]heldPrefix, error) {
	var routes []struct {
		Type string `json:"type"`
		Dst  string `json:"dst"`
		Dev  string `json:"dev"`
	}
	if err := json.Unmarshal(routesJSON, &routes); err != nil {
		return nil, fmt.Errorf("federation: host routes cannot be read: %w", err)
	}
	var held []heldPrefix
	for _, route := range routes {
		// A throw route sends the lookup on to the next rule; it carries no
		// traffic itself.
		if route.Dev == name || route.Dst == "default" || route.Type == "throw" {
			continue
		}
		prefix, ok := parseRouteDestination(route.Dst)
		if !ok {
			return nil, fmt.Errorf("federation: route %q cannot be read; refusing to add the tunnel", route.Dst)
		}
		owner := route.Dev
		if owner == "" {
			owner = "a route without device"
		}
		held = append(held, heldPrefix{prefix, owner})
	}
	var links []struct {
		Name      string `json:"ifname"`
		Addresses []struct {
			Local  string `json:"local"`
			Prefix int    `json:"prefixlen"`
		} `json:"addr_info"`
	}
	if err := json.Unmarshal(addressesJSON, &links); err != nil {
		return nil, fmt.Errorf("federation: host addresses cannot be read: %w", err)
	}
	for _, link := range links {
		if link.Name == name {
			continue
		}
		for _, address := range link.Addresses {
			parsed, err := netip.ParseAddr(address.Local)
			if err != nil || !parsed.Is4() || address.Prefix < 0 || address.Prefix > 32 {
				return nil, fmt.Errorf("federation: address %q on %s cannot be read; refusing to add the tunnel", address.Local, link.Name)
			}
			held = append(held, heldPrefix{netip.PrefixFrom(parsed, address.Prefix).Masked(), link.Name})
		}
	}
	return held, nil
}

func parseRouteDestination(dst string) (netip.Prefix, bool) {
	if strings.Contains(dst, "/") {
		prefix, err := netip.ParsePrefix(dst)
		return prefix.Masked(), err == nil && prefix.Addr().Is4()
	}
	addr, err := netip.ParseAddr(dst)
	if err != nil || !addr.Is4() {
		return netip.Prefix{}, false
	}
	return netip.PrefixFrom(addr, 32), true
}

// verifyInterface proves the interface carries exactly the bound peer, its /32
// and no other route; active also requires what activation adds: the peer
// route and this node's own end of the interface.
func (o *OSFederationLinkOperations) verifyInterface(ctx context.Context, record federationLinkCustody, active bool) error {
	name := WireGuardFabricInterface(record.FabricRef)
	peerKey, peerAddress := record.Peer.PublicKey, record.Peer.Address
	if !validWireGuardPublicKey(peerKey) {
		return errors.New("federation: exact WireGuard peer key required")
	}
	raw, err := o.run(ctx, nil, "wg", "show", name, "allowed-ips")
	if err != nil {
		return err
	}
	if strings.Join(strings.Fields(string(raw)), " ") != peerKey+" "+peerAddress+"/32" {
		return errors.New("federation: external interface has undeclared peers or broad routes")
	}
	raw, err = o.run(ctx, nil, "wg", "show", name, "persistent-keepalive")
	if err != nil {
		return err
	}
	want := peerKey + " off"
	if record.SiteKind == "home" {
		want = peerKey + " 25"
	}
	if strings.Join(strings.Fields(string(raw)), " ") != want {
		return errors.New("federation: only Home may initiate periodic link traffic")
	}
	raw, err = o.run(ctx, nil, "ip", "-j", "route", "show", "table", "all", "dev", name)
	if err != nil {
		return err
	}
	peerRoute, err := linkPeerRoute(raw, peerAddress)
	if err != nil || !active {
		return err
	}
	if !peerRoute {
		return errors.New("federation: adopted peer route is absent")
	}
	return o.verifyLocalInterface(ctx, name, record)
}

// verifyLocalInterface proves this node's own end: the custody's public key,
// exactly the bound /32 as IPv4 address, a WireGuard interface that is up, and
// on the Cloud the bound listen port.
func (o *OSFederationLinkOperations) verifyLocalInterface(ctx context.Context, name string, record federationLinkCustody) error {
	raw, err := o.run(ctx, nil, "wg", "show", name, "public-key")
	if err != nil {
		return err
	}
	if strings.TrimSpace(string(raw)) != record.Local.PublicKey {
		return errors.New("federation: interface key does not match the bound public key")
	}
	if record.SiteKind == "cloud" {
		if raw, err = o.run(ctx, nil, "wg", "show", name, "listen-port"); err != nil {
			return err
		}
		if strings.TrimSpace(string(raw)) != strconv.Itoa(int(record.ListenPort)) {
			return errors.New("federation: interface does not listen on the bound UDP port")
		}
	}
	if raw, err = o.run(ctx, nil, "ip", "-j", "-d", "addr", "show", "dev", name); err != nil {
		return err
	}
	return localInterfaceBound(raw, name, record.Local.Address)
}

func localInterfaceBound(raw []byte, name, local string) error {
	var links []struct {
		Name     string   `json:"ifname"`
		Flags    []string `json:"flags"`
		LinkInfo struct {
			Kind string `json:"info_kind"`
		} `json:"linkinfo"`
		Addresses []struct {
			Family string `json:"family"`
			Local  string `json:"local"`
			Prefix int    `json:"prefixlen"`
		} `json:"addr_info"`
	}
	if err := json.Unmarshal(raw, &links); err != nil {
		return fmt.Errorf("federation: interface state cannot be read: %w", err)
	}
	if len(links) != 1 || links[0].Name != name || links[0].LinkInfo.Kind != "wireguard" {
		return errors.New("federation: the link's WireGuard interface is absent")
	}
	if !slices.Contains(links[0].Flags, "UP") {
		return errors.New("federation: the link's interface is down")
	}
	bound := false
	for _, address := range links[0].Addresses {
		if address.Family != "inet" {
			continue
		}
		if address.Local != local || address.Prefix != 32 {
			return errors.New("federation: interface holds an undeclared address")
		}
		bound = true
	}
	if !bound {
		return errors.New("federation: the bound tunnel address is absent from the interface")
	}
	return nil
}

// verifyHandshake requires a handshake of the bound peer within maxAge. It
// waits up to linkHandshakeWait, because Home may start its next attempt only
// with its next keepalive; that deadline also bounds each read.
func (o *OSFederationLinkOperations) verifyHandshake(ctx context.Context, record federationLinkCustody, maxAge time.Duration) error {
	name := WireGuardFabricInterface(record.FabricRef)
	wait, cancel := context.WithTimeout(ctx, linkHandshakeWait)
	defer cancel()
	last := errors.New("federation: authenticated peer handshake absent")
	for {
		raw, err := o.run(wait, nil, "wg", "show", name, "latest-handshakes")
		if err == nil {
			if last = freshLinkHandshake(raw, record.Peer.PublicKey, maxAge); last == nil {
				return nil
			}
		} else if wait.Err() == nil {
			return err
		}
		select {
		case <-wait.Done():
			if ctx.Err() != nil {
				return ctx.Err()
			}
			return fmt.Errorf("%w (%v)", ErrLinkHandshakeTimeout, last)
		case <-time.After(500 * time.Millisecond):
		}
	}
}

// linkPeerRoute reads the interface's routes: only the peer /32 and local
// routes are admitted; it reports whether the peer route is present.
func linkPeerRoute(raw []byte, peerAddress string) (bool, error) {
	var routes []struct {
		Dst  string `json:"dst"`
		Type string `json:"type"`
	}
	if err := json.Unmarshal(raw, &routes); err != nil {
		return false, err
	}
	peerRoute := false
	for _, route := range routes {
		// Linux creates this interface-local multicast entry even with address
		// generation disabled. It cannot match the sole IPv4 WireGuard AllowedIP,
		// and the guard drops all IPv6 input/output/forwarding on the interface.
		if route.Type == "multicast" && route.Dst == "ff00::/8" {
			continue
		}
		if route.Type != "local" && route.Dst != peerAddress && route.Dst != peerAddress+"/32" {
			return false, errors.New("federation: interface advertises an undeclared route")
		}
		peerRoute = peerRoute || route.Dst == peerAddress || route.Dst == peerAddress+"/32"
	}
	return peerRoute, nil
}

// freshLinkHandshake requires one authenticated handshake of the peer within
// maxAge.
func freshLinkHandshake(raw []byte, peerKey string, maxAge time.Duration) error {
	fields := strings.Fields(string(raw))
	if len(fields) != 2 || fields[0] != peerKey {
		return errors.New("federation: authenticated peer handshake absent")
	}
	stamp, err := strconv.ParseInt(fields[1], 10, 64)
	if err != nil || stamp <= 0 || time.Since(time.Unix(stamp, 0)) > maxAge || time.Unix(stamp, 0).After(time.Now()) {
		return errors.New("federation: authenticated peer handshake stale")
	}
	return nil
}

var errLinkCustodyChanged = errors.New("federation: the link custody changed during verification; verify again")

// activeCustodyRecord is custodyRecord (policy, binding, member pin and lease
// in force now) of an activated link.
func (o *OSFederationLinkOperations) activeCustodyRecord(p FederationLinkExpectation) (federationLinkCustody, error) {
	record, err := o.custodyRecord(p)
	if err == nil && !record.Activated {
		err = errors.New("federation: this node's link custody is not activated; run apply")
	}
	return record, err
}

// proveLocalLink proves the kernel matches the custody in force: the guard
// with the lease's expiry, then the interface. The host reads can outlive the
// lease, the member pin or the binding, so the custody is checked again after
// the last of them.
func (o *OSFederationLinkOperations) proveLocalLink(ctx context.Context, p FederationLinkExpectation) (federationLinkCustody, error) {
	record, err := o.activeCustodyRecord(p)
	if err != nil {
		return record, err
	}
	if err := o.verifyGuard(ctx, record, time.Now()); err != nil {
		return record, err
	}
	if err := o.verifyInterface(ctx, record, true); err != nil {
		return record, err
	}
	current, err := o.activeCustodyRecord(p)
	if err != nil {
		return current, err
	}
	if !sameLinkBinding(current, record) {
		return current, errLinkCustodyChanged
	}
	return current, nil
}

// observe proves this node's half of the link, and for a handshake-verified
// status also the peer's fresh handshake. The wait for that handshake can
// outlive the lease, the member pin or the binding, so the local half is
// proven again after it, also when no handshake came: a timeout is reported
// only for a half that still holds. It reads nothing about publications: a stack without
// them has the same link.
func (o *OSFederationLinkOperations) observe(ctx context.Context, p FederationLinkExpectation, status string) (FederationLinkObservation, error) {
	record, err := o.proveLocalLink(ctx, p)
	if err != nil {
		return FederationLinkObservation{}, err
	}
	peerProven := status == FederationLinkHandshakeVerified
	if peerProven {
		handshakeErr := o.verifyHandshake(ctx, record, time.Duration(p.Partition.MaxStaleVerificationSeconds)*time.Second)
		if handshakeErr != nil && !errors.Is(handshakeErr, ErrLinkHandshakeTimeout) {
			return FederationLinkObservation{}, handshakeErr
		}
		current, err := o.proveLocalLink(ctx, p)
		if err != nil {
			return FederationLinkObservation{}, err
		}
		if !sameLinkBinding(current, record) {
			return FederationLinkObservation{}, errLinkCustodyChanged
		}
		if handshakeErr != nil {
			return FederationLinkObservation{}, handshakeErr
		}
	}
	now := time.Now().UTC().Format(time.RFC3339Nano)
	return FederationLinkObservation{
		PolicyDigest: p.PolicyDigest, Status: status, EvaluatedAt: p.EvaluatedAt, ObservedAt: now, ConfigurationObservedAt: now,
		StackID: p.StackID, SiteRef: p.SiteRef, NodeRef: p.NodeRef, SiteKind: p.SiteKind, ExecutionChannelRef: p.ExecutionChannelRef,
		BindingRef: p.Binding.BindingRef, FabricRef: p.Binding.FabricRef, CustodyAttestationRef: p.Binding.CustodyAttestationRef,
		RequirementsHash: p.Binding.RequirementsHash, BindingHash: p.Binding.BindingHash, BridgeContractHash: p.Binding.BridgeContractHash,
		BindingIssuedAt: p.Binding.IssuedAt, HomeSiteRefs: p.HomeSiteRefs, CloudSiteRefs: p.CloudSiteRefs, PeerSiteRefs: p.Overlay.PeerSiteRefs,
		OverlayContractRef: p.Overlay.ContractRef, Implementation: p.Overlay.Implementation, Initiation: p.Overlay.Initiation, TrafficMode: p.Overlay.TrafficMode,
		OnCloudLoss: p.Partition.OnCloudLoss, OnLinkLoss: p.Partition.OnLinkLoss, CloudEdge: p.Partition.CloudEdge,
		MaxStaleVerificationSeconds: p.Partition.MaxStaleVerificationSeconds, LocalIdentityAuthorityAvailable: true, DenyNewCrossSiteSessions: true,
		LocalAgentConfigured: true, PeerAuthenticated: peerProven, CustodyVerified: true, InitiatesLink: record.SiteKind == "home", AcceptsOnlyAuthenticatedPeers: true,
		OutboundEstablished: peerProven, DeclaredFlowsOnly: true, DefaultDeny: true, LocalAuthorityContinues: true, NewCrossSiteSessionsFailClosed: true,
	}, nil
}

// The guard admits only the link's one service port between the two tunnel
// addresses, never another address of this node or forwarded LAN traffic. The
// peer set expires in-kernel even if no StackKits process remains running to
// perform cleanup.
func wireGuardGuard(record federationLinkCustody, ttl time.Duration) []map[string]any {
	name := WireGuardFabricInterface(record.FabricRef)
	peerAddress := record.Peer.Address
	object := func(fields map[string]any) map[string]any {
		fields["family"] = "inet"
		fields["table"] = name
		return fields
	}
	match := func(left any, right any) any {
		return map[string]any{"match": map[string]any{"op": "==", "left": left, "right": right}}
	}
	meta := func(key string) any { return map[string]any{"meta": map[string]any{"key": key}} }
	payload := func(protocol, field string) any {
		return map[string]any{"payload": map[string]any{"protocol": protocol, "field": field}}
	}
	commands := []map[string]any{{"add": map[string]any{"table": map[string]any{"family": "inet", "name": name}}}, {"add": map[string]any{"set": object(map[string]any{"name": "peer", "type": "ipv4_addr", "flags": []string{"timeout"}, "timeout": int64(ttl.Seconds()), "elem": []any{peerAddress}})}}}
	for _, chain := range []string{"input", "output", "forward"} {
		commands = append(commands, map[string]any{"add": map[string]any{"chain": object(map[string]any{"name": chain, "type": "filter", "hook": chain, "prio": 0, "policy": "accept"})}})
		if chain != "forward" {
			device, address, own, port := "iifname", "saddr", "daddr", "dport"
			if chain == "output" {
				device, address, own, port = "oifname", "daddr", "saddr", "sport"
			}
			if record.SiteKind == "cloud" {
				if port == "dport" {
					port = "sport"
				} else {
					port = "dport"
				}
			}
			expr := []any{match(meta(device), name), match(payload("ip", address), "@peer"), match(payload("ip", own), record.Local.Address), match(payload("tcp", port), int(record.ServicePort))}
			if port == "sport" {
				// A source service port alone is not response authority: otherwise
				// Home could originate a new connection to arbitrary Cloud ports.
				expr = append(expr, match(map[string]any{"ct": map[string]any{"key": "state"}}, "established"))
			}
			expr = append(expr, map[string]any{"accept": nil})
			commands = append(commands, map[string]any{"add": map[string]any{"rule": object(map[string]any{"chain": chain, "expr": expr})}})
		}
		devices := []string{"iifname"}
		if chain == "output" {
			devices = []string{"oifname"}
		}
		if chain == "forward" {
			devices = append(devices, "oifname")
		}
		for _, device := range devices {
			commands = append(commands, map[string]any{"add": map[string]any{"rule": object(map[string]any{"chain": chain, "expr": []any{match(meta(device), name), map[string]any{"drop": nil}}})}})
		}
	}
	return commands
}

// installGuard recreates the guard table with the peer set's timeout taken
// from the lease in force: T = min(lease.notAfter - now, 24 h), refused when
// no lease is installed or less than 60 s are left. Keeping open connections
// across a refresh is a later slice; Apply still deletes and recreates the
// table.
func (o *OSFederationLinkOperations) installGuard(ctx context.Context, record federationLinkCustody, now time.Time) error {
	ttl, err := leaseGuardTimeout(record, now)
	if err != nil {
		return err
	}
	commands := wireGuardGuard(record, ttl)
	name := WireGuardFabricInterface(record.FabricRef)
	if _, err := o.run(ctx, nil, "nft", "list", "table", "inet", name); err == nil {
		commands = append([]map[string]any{{"delete": map[string]any{"table": map[string]any{"family": "inet", "name": name}}}}, commands...)
	}
	raw, err := json.Marshal(map[string]any{"nftables": commands})
	if err != nil {
		return err
	}
	_, err = o.run(ctx, raw, "nft", "-j", "-f", "-")
	return err
}

// verifyGuard reads the guard table back: the chains and rules exactly as
// wireGuardGuard writes them, and one peer element whose expires is at most
// lease.notAfter - now + 1 s. The Cloud's relay chain in the same table is
// judged with the relay (verifyRelayChain).
func (o *OSFederationLinkOperations) verifyGuard(ctx context.Context, record federationLinkCustody, now time.Time) error {
	until, err := leaseInForce(record, now)
	if err != nil {
		return err
	}
	left := min(until.Sub(now), FederationLinkLeaseMax).Seconds() + 1
	raw, err := o.run(ctx, nil, "nft", "-j", "list", "table", "inet", WireGuardFabricInterface(record.FabricRef))
	if err != nil {
		return err
	}
	var live struct {
		Objects []map[string]map[string]any `json:"nftables"`
	}
	if err := json.Unmarshal(raw, &live); err != nil {
		return err
	}
	var actualRules, actualChains []any
	peerActive := false
	for _, entry := range live.Objects {
		if record.SiteKind == "cloud" && (entry["rule"]["chain"] == linkRelayChain || entry["chain"]["name"] == linkRelayChain) {
			continue
		}
		if rule := entry["rule"]; rule != nil {
			actualRules = append(actualRules, []any{rule["chain"], rule["expr"]})
		}
		if chain := entry["chain"]; chain != nil {
			actualChains = append(actualChains, []any{chain["name"], chain["hook"], chain["type"], chain["prio"], chain["policy"]})
		}
		if set := entry["set"]; set != nil && set["name"] == "peer" && set["type"] == "ipv4_addr" {
			elements, _ := set["elem"].([]any)
			if len(elements) == 1 {
				wrapped, _ := elements[0].(map[string]any)
				element, _ := wrapped["elem"].(map[string]any)
				expires, _ := element["expires"].(float64)
				peerActive = element["val"] == record.Peer.Address && expires > 0 && expires <= left
			}
		}
	}
	var expectedRules, expectedChains []any
	// Normalize numbers through the same JSON representation as nft readback.
	normalized, _ := json.Marshal(wireGuardGuard(record, time.Minute))
	var desired []map[string]map[string]map[string]any
	_ = json.Unmarshal(normalized, &desired)
	for _, entry := range desired {
		if rule := entry["add"]["rule"]; rule != nil {
			expectedRules = append(expectedRules, []any{rule["chain"], rule["expr"]})
		}
		if chain := entry["add"]["chain"]; chain != nil {
			expectedChains = append(expectedChains, []any{chain["name"], chain["hook"], chain["type"], chain["prio"], chain["policy"]})
		}
	}
	if !peerActive || !reflect.DeepEqual(actualRules, expectedRules) || !reflect.DeepEqual(actualChains, expectedChains) {
		return errors.New("federation: live default-deny guard or lease expiry differs from authority")
	}
	return nil
}
