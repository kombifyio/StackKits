package nativehost

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/netip"
	"os/exec"
	"reflect"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/kombifyio/stackkits/internal/localevidence"
	"github.com/kombifyio/stackkits/internal/localorigin"
)

type OSFederationLinkOperations struct {
	root string
	mu   sync.Mutex
	// runner replaces process execution in tests; nil runs the command.
	runner func(ctx context.Context, input []byte, name string, args ...string) ([]byte, error)
}

func NewOSFederationLinkOperations(root string) *OSFederationLinkOperations {
	return &OSFederationLinkOperations{root: root}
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
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	command := exec.CommandContext(ctx, name, args...)
	command.Env = []string{"PATH=/usr/sbin:/usr/bin:/sbin:/bin", "LANG=C", "LC_ALL=C"}
	command.Stdin = bytes.NewReader(input)
	output := &cloudHostSecurityBoundedBuffer{remaining: 64 << 10}
	command.Stdout, command.Stderr = output, output
	if err := command.Run(); err != nil {
		return nil, fmt.Errorf("federation: %s operation failed: %w", name, err)
	}
	if output.exceeded {
		return nil, errors.New("federation: OS readback exceeded bound")
	}
	return output.Bytes(), nil
}

func (o *OSFederationLinkOperations) custody(p FederationLinkApplyPolicy) (WireGuardFabricCustody, error) {
	record, err := o.custodyRecord(p)
	return record.Fabric, err
}

func (o *OSFederationLinkOperations) custodyRecord(p FederationLinkApplyPolicy) (wireGuardCustodyRecord, error) {
	record, err := loadWireGuardCustody(o.root, p.Binding.FabricRef)
	if err != nil {
		return record, err
	}
	owner, err := localevidence.LoadOwnerCustody(o.root)
	if err != nil {
		return record, err
	}
	if !custodyBoundToTarget(record, owner.Binding, p) || !overlayPolicyScoped(p) {
		return record, errors.New("federation: policy differs from local external fabric custody")
	}
	return record, federationLinkBindingCurrent(p)
}

// custodyBoundToTarget reports whether the custody belongs to this Owner
// target and matches the policy's site, channel, stack and binding. Delivered
// custody must name its stack.
func custodyBoundToTarget(record wireGuardCustodyRecord, owner localevidence.LocalBinding, p FederationLinkApplyPolicy) bool {
	c := record.Fabric
	return owner == record.Binding && p.SiteRef == record.Binding.SiteRef && p.NodeRef == record.Binding.NodeRef &&
		p.ExecutionChannelRef == record.Binding.ChannelRef && p.SiteKind == c.SiteKind &&
		(c.StackID == "" || c.StackID == p.StackID) && (record.KeyVersion == 0 || c.StackID != "") &&
		p.Binding.BindingHash == c.BindingHash && p.Binding.CustodyAttestationRef == c.CustodyAttestationRef
}

// overlayPolicyScoped reports a WireGuard overlay initiated outbound, scoped
// to declared flows between exactly one Home and one Cloud site, advertising
// no routes.
func overlayPolicyScoped(p FederationLinkApplyPolicy) bool {
	return p.Overlay.Implementation == "wireguard" && p.Overlay.Initiation == "local-outbound" &&
		p.Overlay.TrafficMode == "policy-scoped" && len(p.HomeSiteRefs) == 1 && len(p.CloudSiteRefs) == 1 &&
		!p.Overlay.AdvertiseDefaultRoute && !p.Overlay.AdvertisePrivateSubnets && !p.Overlay.AllowBroadRoutes
}

// federationLinkBindingCurrent refuses a binding outside its validity window
// or valid for more than the 24 hour contract maximum.
func federationLinkBindingCurrent(p FederationLinkApplyPolicy) error {
	issued, err := exactFederationLinkTime(p.Binding.IssuedAt)
	if err != nil {
		return err
	}
	until, err := exactFederationLinkTime(p.Binding.ValidUntil)
	if err != nil || time.Now().Before(issued) || !time.Now().Before(until) || until.Sub(issued) > 24*time.Hour {
		return errors.New("federation: external binding is not currently valid")
	}
	return nil
}

func (o *OSFederationLinkOperations) EstablishInterSiteLink(ctx context.Context, p FederationLinkApplyPolicy) (result FederationLinkObservation, err error) {
	o.mu.Lock()
	defer o.mu.Unlock()
	record, err := o.custodyRecord(p)
	if err != nil {
		return result, err
	}
	c := record.Fabric
	name := WireGuardFabricInterface(c.FabricRef)
	if err := o.ensureInterface(ctx, record); err != nil {
		return result, err
	}
	if err := o.verifyInterface(ctx, c, false, 0); err != nil {
		return result, err
	}
	if err := o.reconcileObsolete(ctx, p); err != nil {
		return result, err
	}
	if _, err := o.run(ctx, nil, "ip", "link", "set", "dev", name, "down"); err != nil {
		return result, err
	}
	defer func() {
		if err != nil {
			cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
			defer cancel()
			_, stopErr := o.run(cleanup, nil, "ip", "link", "set", "dev", name, "down")
			if stopErr == nil {
				stopErr = setWireGuardActivation(o.root, c.FabricRef, false)
			}
			err = errors.Join(err, stopErr)
		}
	}()
	if err = o.installGuard(ctx, c, p); err != nil {
		return result, err
	}
	if err = setWireGuardActivation(o.root, c.FabricRef, true); err != nil {
		return result, err
	}
	if _, err = o.run(ctx, nil, "ip", "link", "set", "dev", name, "up"); err != nil {
		return result, err
	}
	// Linux removes unicast device routes when an interface goes down. Add only
	// the adopted peer /32; never replace a route owned by another interface.
	if _, err = o.run(ctx, nil, "ip", "route", "add", c.PeerAddress+"/32", "dev", name); err != nil {
		return result, err
	}
	// Both Sites may apply concurrently. Wait only for the first authenticated
	// WireGuard handshake, with a bounded bootstrap window; no ready receipt is
	// emitted while the other Site is still down.
	wait, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	for {
		if err = o.verifyInterface(wait, c, true, time.Duration(p.Partition.MaxStaleVerificationSeconds)*time.Second); err == nil {
			break
		}
		select {
		case <-wait.Done():
			return result, fmt.Errorf("federation: initial peer handshake unavailable: %w", err)
		case <-time.After(200 * time.Millisecond):
		}
	}
	return o.observe(ctx, c, p, "established")
}

func (o *OSFederationLinkOperations) RemoveObsoleteInterSiteLink(ctx context.Context, p FederationLinkExpectation) (FederationLinkObservation, error) {
	o.mu.Lock()
	defer o.mu.Unlock()
	c, err := o.custody(p)
	if err != nil {
		return FederationLinkObservation{}, err
	}
	if err := o.reconcileObsolete(ctx, p); err != nil {
		return FederationLinkObservation{}, err
	}
	return o.observe(ctx, c, p, "obsolete-removed")
}

func (o *OSFederationLinkOperations) reconcileObsolete(ctx context.Context, p FederationLinkExpectation) error {
	previous, err := activatedWireGuardCustodies(o.root)
	if err != nil {
		return err
	}
	for _, record := range previous {
		// Only interfaces that this Owner actually activated are reconciled.
		// External keys/interfaces and merely imported custody remain untouched.
		if record.Fabric.FabricRef != p.Binding.FabricRef {
			if err := o.stopInterSiteLink(ctx, record.Fabric.FabricRef); err != nil {
				return err
			}
		}
	}
	return nil
}

func (o *OSFederationLinkOperations) VerifyInterSiteLink(ctx context.Context, p FederationLinkExpectation) (FederationLinkObservation, error) {
	return o.verify(ctx, p, "ready")
}

func (o *OSFederationLinkOperations) verify(ctx context.Context, p FederationLinkExpectation, status string) (FederationLinkObservation, error) {
	o.mu.Lock()
	defer o.mu.Unlock()
	c, err := o.custody(p)
	if err != nil {
		return FederationLinkObservation{}, err
	}
	return o.observe(ctx, c, p, status)
}

// StopInterSiteLink withdraws local activation without deleting the external
// interface, keys, routing setup or custody. Readback must prove it is down.
func (o *OSFederationLinkOperations) StopInterSiteLink(ctx context.Context, fabricRef string) error {
	o.mu.Lock()
	defer o.mu.Unlock()
	return o.stopInterSiteLink(ctx, fabricRef)
}

func (o *OSFederationLinkOperations) stopInterSiteLink(ctx context.Context, fabricRef string) error {
	record, err := loadWireGuardCustody(o.root, fabricRef)
	if err != nil {
		return err
	}
	owner, err := localevidence.LoadOwnerCustody(o.root)
	if err != nil || owner.Binding != record.Binding {
		return errors.New("federation: stop target differs from local Owner")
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
	return setWireGuardActivation(o.root, fabricRef, false)
}

// ensureInterface makes the kernel interface match delivered custody. An
// externally staged fabric (no delivered key) is left to its owner and only
// verified. For delivered custody StackKits owns the interface: it refuses a
// tunnel address an existing route or address of the host already covers,
// creates the interface when it is missing, and otherwise reconciles key,
// listen port, peer set and address to the custody in force, so a renewal or
// key rotation takes effect on the next apply. An interface this call
// created is deleted again when configuring it fails, so no half-created
// interface is left for the next run to mistake for a staged one.
func (o *OSFederationLinkOperations) ensureInterface(ctx context.Context, record wireGuardCustodyRecord) (err error) {
	if record.KeyVersion == 0 {
		return nil
	}
	c := record.Fabric
	name := WireGuardFabricInterface(c.FabricRef)
	if err := o.refuseTunnelCollision(ctx, name, c); err != nil {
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

func (o *OSFederationLinkOperations) configureInterface(ctx context.Context, name string, record wireGuardCustodyRecord) error {
	c := record.Fabric
	current, err := o.run(ctx, nil, "wg", "show", name, "public-key")
	if err != nil {
		return err
	}
	if strings.TrimSpace(string(current)) != c.LocalPublicKey {
		if err := o.setPrivateKey(ctx, name, record); err != nil {
			return err
		}
		current, err = o.run(ctx, nil, "wg", "show", name, "public-key")
		if err != nil {
			return err
		}
		if strings.TrimSpace(string(current)) != c.LocalPublicKey {
			return errors.New("federation: interface key does not match the delivered public key")
		}
	}
	if c.SiteKind == "cloud" {
		if _, err := o.run(ctx, nil, "wg", "set", name, "listen-port", strconv.Itoa(int(c.ListenPort))); err != nil {
			return err
		}
	}
	peers, err := o.run(ctx, nil, "wg", "show", name, "peers")
	if err != nil {
		return err
	}
	for _, peer := range strings.Fields(string(peers)) {
		if peer != c.PeerPublicKey {
			if _, err := o.run(ctx, nil, "wg", "set", name, "peer", peer, "remove"); err != nil {
				return err
			}
		}
	}
	keepalive := "0"
	if c.SiteKind == "home" {
		keepalive = "25"
	}
	peerArgs := []string{"set", name, "peer", c.PeerPublicKey, "allowed-ips", c.PeerAddress + "/32", "persistent-keepalive", keepalive}
	if c.SiteKind == "home" {
		peerArgs = append(peerArgs, "endpoint", c.PeerEndpoint)
	}
	if _, err := o.run(ctx, nil, "wg", peerArgs...); err != nil {
		return err
	}
	return o.reconcileAddress(ctx, name, c.LocalAddress)
}

// setPrivateKey hands the confined key to wg on stdin, so it never appears in
// an argument, a path wg would reopen, or a Go string.
func (o *OSFederationLinkOperations) setPrivateKey(ctx context.Context, name string, record wireGuardCustodyRecord) error {
	key, err := readWireGuardKey(o.root, record)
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

// reconcileAddress leaves exactly the delivered /32 on the interface.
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
func (o *OSFederationLinkOperations) refuseTunnelCollision(ctx context.Context, name string, c WireGuardFabricCustody) error {
	routes, err := o.run(ctx, nil, "ip", "-j", "-4", "route", "show", "table", "all")
	if err != nil {
		return err
	}
	addresses, err := o.run(ctx, nil, "ip", "-j", "-4", "addr", "show")
	if err != nil {
		return err
	}
	return tunnelCollision(name, c, routes, addresses)
}

// tunnelCollision is the collision rule over `ip -j -4 route show table all`
// and `ip -j -4 addr show`: any prefix other than a default route, held by
// another device or by no device, that contains the local or the peer tunnel
// address refuses the link. A route it cannot read refuses it too.
func tunnelCollision(name string, c WireGuardFabricCustody, routesJSON, addressesJSON []byte) error {
	local, localErr := netip.ParseAddr(c.LocalAddress)
	peer, peerErr := netip.ParseAddr(c.PeerAddress)
	if localErr != nil || peerErr != nil {
		return errors.New("federation: tunnel addresses are invalid")
	}
	conflict := func(prefix netip.Prefix, owner string) error {
		if prefix.Bits() > 0 && (prefix.Contains(local) || prefix.Contains(peer)) {
			return fmt.Errorf("federation: tunnel addresses %s and %s overlap %s on %s; the link would shadow that network", c.LocalAddress, c.PeerAddress, prefix, owner)
		}
		return nil
	}
	if err := routeCollision(name, routesJSON, conflict); err != nil {
		return err
	}
	return addressCollision(name, addressesJSON, conflict)
}

// routeCollision applies conflict to every route other than a default route
// or the link's own; an unreadable route refuses.
func routeCollision(name string, routesJSON []byte, conflict func(netip.Prefix, string) error) error {
	var routes []struct {
		Dst string `json:"dst"`
		Dev string `json:"dev"`
	}
	if err := json.Unmarshal(routesJSON, &routes); err != nil {
		return fmt.Errorf("federation: host routes cannot be read: %w", err)
	}
	for _, route := range routes {
		if route.Dev == name || route.Dst == "default" {
			continue
		}
		prefix, ok := parseRouteDestination(route.Dst)
		if !ok {
			return fmt.Errorf("federation: route %q cannot be read; refusing to add the tunnel", route.Dst)
		}
		owner := route.Dev
		if owner == "" {
			owner = "a route without device"
		}
		if err := conflict(prefix, owner); err != nil {
			return err
		}
	}
	return nil
}

// addressCollision applies conflict to every IPv4 address of another
// interface; an unreadable address refuses.
func addressCollision(name string, addressesJSON []byte, conflict func(netip.Prefix, string) error) error {
	var links []struct {
		Name      string `json:"ifname"`
		Addresses []struct {
			Local  string `json:"local"`
			Prefix int    `json:"prefixlen"`
		} `json:"addr_info"`
	}
	if err := json.Unmarshal(addressesJSON, &links); err != nil {
		return fmt.Errorf("federation: host addresses cannot be read: %w", err)
	}
	for _, link := range links {
		if link.Name == name {
			continue
		}
		for _, address := range link.Addresses {
			parsed, err := netip.ParseAddr(address.Local)
			if err != nil || !parsed.Is4() || address.Prefix < 0 || address.Prefix > 32 {
				return fmt.Errorf("federation: address %q on %s cannot be read; refusing to add the tunnel", address.Local, link.Name)
			}
			if err := conflict(netip.PrefixFrom(parsed, address.Prefix).Masked(), link.Name); err != nil {
				return err
			}
		}
	}
	return nil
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

func (o *OSFederationLinkOperations) verifyInterface(ctx context.Context, c WireGuardFabricCustody, active bool, maxHandshakeAge time.Duration) error {
	name := WireGuardFabricInterface(c.FabricRef)
	key, err := base64.StdEncoding.DecodeString(c.PeerPublicKey)
	if err != nil || len(key) != 32 {
		return errors.New("federation: exact external WireGuard peer key required")
	}
	raw, err := o.run(ctx, nil, "wg", "show", name, "allowed-ips")
	if err != nil {
		return err
	}
	if strings.Join(strings.Fields(string(raw)), " ") != c.PeerPublicKey+" "+c.PeerAddress+"/32" {
		return errors.New("federation: external interface has undeclared peers or broad routes")
	}
	raw, err = o.run(ctx, nil, "wg", "show", name, "persistent-keepalive")
	if err != nil {
		return err
	}
	want := c.PeerPublicKey + " off"
	if c.SiteKind == "home" {
		want = c.PeerPublicKey + " 25"
	}
	if strings.Join(strings.Fields(string(raw)), " ") != want {
		return errors.New("federation: only Home may initiate periodic link traffic")
	}
	raw, err = o.run(ctx, nil, "ip", "-j", "route", "show", "table", "all", "dev", name)
	if err != nil {
		return err
	}
	var routes []struct {
		Dst  string `json:"dst"`
		Type string `json:"type"`
	}
	if err := json.Unmarshal(raw, &routes); err != nil {
		return err
	}
	peerRoute := false
	for _, route := range routes {
		// Linux creates this interface-local multicast entry even with address
		// generation disabled. It cannot match the sole IPv4 WireGuard AllowedIP,
		// and the guard drops all IPv6 input/output/forwarding on the interface.
		if route.Type == "multicast" && route.Dst == "ff00::/8" {
			continue
		}
		if route.Type != "local" && route.Dst != c.PeerAddress && route.Dst != c.PeerAddress+"/32" {
			return errors.New("federation: interface advertises an undeclared route")
		}
		peerRoute = peerRoute || route.Dst == c.PeerAddress || route.Dst == c.PeerAddress+"/32"
	}
	if active {
		if !peerRoute {
			return errors.New("federation: adopted peer route is absent")
		}
		raw, err := o.run(ctx, nil, "wg", "show", name, "latest-handshakes")
		if err != nil {
			return err
		}
		fields := strings.Fields(string(raw))
		if len(fields) != 2 || fields[0] != c.PeerPublicKey {
			return errors.New("federation: authenticated peer handshake absent")
		}
		stamp, err := strconv.ParseInt(fields[1], 10, 64)
		if err != nil || stamp <= 0 || time.Since(time.Unix(stamp, 0)) > maxHandshakeAge || time.Unix(stamp, 0).After(time.Now()) {
			return errors.New("federation: authenticated peer handshake stale")
		}
	}
	return nil
}

func (o *OSFederationLinkOperations) observe(ctx context.Context, c WireGuardFabricCustody, p FederationLinkExpectation, status string) (FederationLinkObservation, error) {
	if err := o.verifyGuard(ctx, c, p); err != nil {
		return FederationLinkObservation{}, err
	}
	if c.SiteKind == "cloud" {
		status, err := localorigin.ProbePeerOrigin(ctx, o.root, c.PeerRef, c.OriginSocket, c.OriginServerName)
		if err != nil {
			return FederationLinkObservation{}, err
		}
		if status < 200 || status >= 400 {
			return FederationLinkObservation{}, errors.New("federation: Home mTLS origin denied workload request")
		}
	} else {
		if _, err := localorigin.Observe(ctx, o.root, c.OriginServerName); err != nil {
			return FederationLinkObservation{}, err
		}
	}
	if err := o.verifyInterface(ctx, c, true, time.Duration(p.Partition.MaxStaleVerificationSeconds)*time.Second); err != nil {
		return FederationLinkObservation{}, err
	}
	if _, err := o.custody(p); err != nil {
		return FederationLinkObservation{}, err
	}
	now := time.Now().UTC().Format(time.RFC3339Nano)
	return FederationLinkObservation{
		PolicyDigest: p.PolicyDigest, Status: status, EvaluatedAt: p.EvaluatedAt, ObservedAt: now, ConfigurationObservedAt: now,
		StackID: p.StackID, SiteRef: p.SiteRef, NodeRef: p.NodeRef, SiteKind: p.SiteKind, ExecutionChannelRef: p.ExecutionChannelRef,
		BindingRef: p.Binding.BindingRef, FabricRef: p.Binding.FabricRef, CustodyAttestationRef: p.Binding.CustodyAttestationRef,
		RequirementsHash: p.Binding.RequirementsHash, BindingHash: p.Binding.BindingHash, BridgeContractHash: p.Binding.BridgeContractHash,
		BindingIssuedAt: p.Binding.IssuedAt, BindingValidUntil: p.Binding.ValidUntil,
		HomeSiteRefs: p.HomeSiteRefs, CloudSiteRefs: p.CloudSiteRefs, PeerSiteRefs: p.Overlay.PeerSiteRefs,
		OverlayContractRef: p.Overlay.ContractRef, Implementation: p.Overlay.Implementation, Initiation: p.Overlay.Initiation, TrafficMode: p.Overlay.TrafficMode,
		OnCloudLoss: p.Partition.OnCloudLoss, OnLinkLoss: p.Partition.OnLinkLoss, CloudEdge: p.Partition.CloudEdge,
		MaxStaleVerificationSeconds: p.Partition.MaxStaleVerificationSeconds, LocalIdentityAuthorityAvailable: true, DenyNewCrossSiteSessions: true,
		LocalAgentConfigured: true, PeerAuthenticated: true, CustodyVerified: true, InitiatesLink: c.SiteKind == "home", AcceptsOnlyAuthenticatedPeers: true,
		OutboundEstablished: true, DeclaredFlowsOnly: true, DefaultDeny: true, LocalAuthorityContinues: true, NewCrossSiteSessionsFailClosed: true,
	}, nil
}

// The guard is independent of the external fabric's routing implementation.
// It admits only one service over one authenticated /32 peer, never forwarded
// LAN traffic. The peer set expires in-kernel with the opaque binding even if
// no StackKits process remains running to perform cleanup.
func wireGuardGuard(c WireGuardFabricCustody, ttl time.Duration) []map[string]any {
	name := WireGuardFabricInterface(c.FabricRef)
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
	commands := []map[string]any{{"add": map[string]any{"table": map[string]any{"family": "inet", "name": name}}}, {"add": map[string]any{"set": object(map[string]any{"name": "peer", "type": "ipv4_addr", "flags": []string{"timeout"}, "timeout": int64(ttl.Seconds()), "elem": []any{c.PeerAddress}})}}}
	for _, chain := range []string{"input", "output", "forward"} {
		commands = append(commands, map[string]any{"add": map[string]any{"chain": object(map[string]any{"name": chain, "type": "filter", "hook": chain, "prio": 0, "policy": "accept"})}})
		if chain != "forward" {
			device, address, port := "iifname", "saddr", "dport"
			if chain == "output" {
				device, address, port = "oifname", "daddr", "sport"
			}
			if c.SiteKind == "cloud" {
				if port == "dport" {
					port = "sport"
				} else {
					port = "dport"
				}
			}
			expr := []any{match(meta(device), name), match(payload("ip", address), "@peer"), match(payload("tcp", port), int(c.ServicePort))}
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

func (o *OSFederationLinkOperations) installGuard(ctx context.Context, c WireGuardFabricCustody, p FederationLinkApplyPolicy) error {
	until, _ := exactFederationLinkTime(p.Binding.ValidUntil)
	ttl := time.Until(until)
	if ttl < time.Second {
		return errors.New("federation: binding expires before bounded kernel activation")
	}
	commands := wireGuardGuard(c, ttl)
	name := WireGuardFabricInterface(c.FabricRef)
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

func (o *OSFederationLinkOperations) verifyGuard(ctx context.Context, c WireGuardFabricCustody, p FederationLinkApplyPolicy) error {
	raw, err := o.run(ctx, nil, "nft", "-j", "list", "table", "inet", WireGuardFabricInterface(c.FabricRef))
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
	until, _ := exactFederationLinkTime(p.Binding.ValidUntil)
	for _, entry := range live.Objects {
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
				peerActive = element["val"] == c.PeerAddress && expires > 0 && expires <= time.Until(until).Seconds()+1
			}
		}
	}
	var expectedRules, expectedChains []any
	// Normalize numbers through the same JSON representation as nft readback.
	normalized, _ := json.Marshal(wireGuardGuard(c, time.Minute))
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
		return errors.New("federation: live default-deny guard or binding expiry differs from authority")
	}
	return nil
}
