package nativehost

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"
)

// VerifyInterSiteLink reads this node's half of the link back and requires a
// handshake with the bound peer. It changes nothing.
func (o *OSFederationLinkOperations) VerifyInterSiteLink(ctx context.Context, p FederationLinkExpectation) (FederationLinkObservation, error) {
	o.mu.Lock()
	defer o.mu.Unlock()
	return o.observe(ctx, p, FederationLinkHandshakeVerified)
}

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
