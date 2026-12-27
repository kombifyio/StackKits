package nativehost

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/netip"
	"strings"
)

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
