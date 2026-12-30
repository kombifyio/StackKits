// Package ownappfirewall owns the closed network authorization boundary for
// own-application v2. It never changes the host's general firewall or Docker tables.
package ownappfirewall

import (
	"crypto/sha256"
	_ "embed"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/netip"
	"slices"
	"strings"
	"sync"
)

// Registry snapshots retrieved 2026-11-12. All registry entries are denied,
// including globally reachable exceptions: this policy grants ordinary public
// unicast destinations, not special-purpose services or translation mechanisms.
// Sources: https://www.iana.org/assignments/iana-ipv4-special-registry/
// https://www.iana.org/assignments/iana-ipv6-special-registry/
// Multicast and deprecated compatible/site-local space supplement those registries.
//
//go:embed special-use.json
var registryJSON []byte

type SpecialUse struct {
	Prefix   string `json:"prefix"`
	Name     string `json:"name"`
	Registry string `json:"registry"`
}

type parsedSpecialRanges struct {
	entries    []SpecialUse
	prefixes   []netip.Prefix
	ipv4Ranges []SpecialUse
}

var specialRangesOnce = sync.OnceValue(func() parsedSpecialRanges {
	var entries []SpecialUse
	if err := json.Unmarshal(registryJSON, &entries); err != nil {
		panic(err)
	}
	prefixes := make([]netip.Prefix, len(entries))
	ipv4Ranges := make([]SpecialUse, 0, len(entries))
	for i, row := range entries {
		p := netip.MustParsePrefix(row.Prefix)
		prefixes[i] = p
		if p.Addr().Is4() {
			ipv4Ranges = append(ipv4Ranges, row)
		}
	}
	return parsedSpecialRanges{entries: entries, prefixes: prefixes, ipv4Ranges: ipv4Ranges}
})

// ruleComment is the registry name without the quotation marks two entries
// carry: nft knows no escape inside a comment and refused the whole ruleset.
func (r SpecialUse) ruleComment() string { return strings.ReplaceAll(r.Name, `"`, "") }

func SpecialRanges() []SpecialUse {
	return slices.Clone(specialRangesOnce().entries)
}

func identity(network string) string {
	s := sha256.Sum256([]byte(network))
	return hex.EncodeToString(s[:])
}
func Table(network string) string  { return "stackkit_own_" + identity(network)[:16] }
func Bridge(network string) string { return "sko" + identity(network)[:12] }
func MAC(network string) string    { return macFromIdentity(identity(network)) }

func macFromIdentity(h string) string {
	return "02:" + h[:2] + ":" + h[2:4] + ":" + h[4:6] + ":" + h[6:8] + ":" + h[8:10]
}

const Owner = "stackkit.own-egress/v1"

// Policy is the static ruleset of one firewalled own application. A firewalled
// application has outbound Internet, published host ports, explicit per-target
// egress allowlist entries, or any combination of them. IngressOnly is the
// variant without general outbound Internet: the container may only answer
// connections made to it (plus initiate connections to explicitly allowlisted
// IPv4 host:port/protocol targets when EgressAllowlist is non-empty), so it
// needs no uplink, gateway, egress echo or host facts at all.
type Policy struct {
	Network     string `json:"network"`
	IngressOnly bool   `json:"ingressOnly,omitempty"`
	// InternalBridge is the bridge of an application on an internal network,
	// which only closes the host (InternalPolicy). It is empty for a firewalled
	// application.
	InternalBridge string `json:"internalBridge,omitempty"`
	// Members are the services of a firewalled project, sorted; empty for the
	// one container of a v2 or v4 application (WithMembers).
	Members         []string      `json:"members,omitempty"`
	EgressAllowlist []AllowTarget `json:"egressAllowlist,omitempty"`
	HomePrefixes    []string      `json:"homePrefixes"`
	Gateway         string        `json:"gateway"`
	Uplink          string        `json:"uplink"`
	UplinkSource    string        `json:"uplinkSource"`
	NextHops        []string      `json:"nextHops"`
}

// MaxAllowlistTargets bounds explicit per-app egress targets in one ruleset.
const MaxAllowlistTargets = 16

// AllowTarget is one explicit IPv4 destination a firewalled own application may
// reach without opening general LAN or Internet access.
type AllowTarget struct {
	Host     string `json:"host"`
	Port     int    `json:"port"`
	Protocol string `json:"protocol"`
}

var forbiddenAllowPrefixes = []netip.Prefix{
	netip.MustParsePrefix("0.0.0.0/8"),
	netip.MustParsePrefix("127.0.0.0/8"),
	netip.MustParsePrefix("169.254.0.0/16"),
	netip.MustParsePrefix("168.63.129.16/32"),
	netip.MustParsePrefix("224.0.0.0/4"),
	netip.MustParsePrefix("240.0.0.0/4"),
}

// ValidateAllowlist validates and returns a canonically sorted copy of targets.
func ValidateAllowlist(targets []AllowTarget) ([]AllowTarget, error) {
	if len(targets) == 0 {
		return nil, nil
	}
	if len(targets) > MaxAllowlistTargets {
		return nil, fmt.Errorf("own firewall: at most %d allowlisted egress targets permitted", MaxAllowlistTargets)
	}
	seen := make(map[AllowTarget]bool, len(targets))
	out := make([]AllowTarget, 0, len(targets))
	for _, t := range targets {
		if t.Protocol != "tcp" && t.Protocol != "udp" {
			return nil, fmt.Errorf("own firewall: allowlist protocol %q must be tcp or udp", t.Protocol)
		}
		if t.Port < 1 || t.Port > 65535 {
			return nil, fmt.Errorf("own firewall: allowlist port %d must be 1..65535", t.Port)
		}
		ip, err := netip.ParseAddr(t.Host)
		if err != nil || !ip.Is4() || ip.String() != t.Host {
			return nil, fmt.Errorf("own firewall: allowlist host %q must be a canonical IPv4 address", t.Host)
		}
		for _, prefix := range forbiddenAllowPrefixes {
			if prefix.Contains(ip) {
				return nil, fmt.Errorf("own firewall: allowlist destination %s is in forbidden range %s", t.Host, prefix)
			}
		}
		if seen[t] {
			return nil, fmt.Errorf("own firewall: duplicate allowlist target %s:%d/%s", t.Host, t.Port, t.Protocol)
		}
		seen[t] = true
		out = append(out, t)
	}
	slices.SortFunc(out, func(a, b AllowTarget) int {
		if c := strings.Compare(a.Host, b.Host); c != 0 {
			return c
		}
		if a.Port != b.Port {
			if a.Port < b.Port {
				return -1
			}
			return 1
		}
		return strings.Compare(a.Protocol, b.Protocol)
	})
	return out, nil
}

var definitionDigestOnce = sync.OnceValue(func() string {
	// The two comments nft could not read are part of the first definition. No
	// enforcement changed with them, so the definition keeps their text and the
	// receipts of running applications stay valid.
	template := Policy{Network: "definition", HomePrefixes: []string{"198.51.100.0/24"}, Gateway: "192.0.2.1", Uplink: "uplink"}.Script()
	for _, row := range specialRangesOnce().ipv4Ranges {
		template = strings.ReplaceAll(template, `comment "`+row.ruleComment()+`"`, fmt.Sprintf("comment %q", row.Name))
	}
	return digest(struct {
		Version   string
		Registry  json.RawMessage
		Template  string
		Ingress   string
		Allowlist string
	}{
		Owner + ";ipv4-only;public-dns;boot-restore-reviewed-snapshot;host-connected-prefixes;default-gateway-only;egress-echo-required;watcher-3s;egress-refresh-30s-max-age-90s;deny-all-nexthops;deny-all-nondefault-routes;ingress-only-replies-for-published-ports;per-app-egress-allowlist-v1", registryJSON,
		template,
		IngressPolicy("definition").Script(),
		Policy{Network: "definition", IngressOnly: true, EgressAllowlist: []AllowTarget{{Host: "192.0.2.10", Port: 8123, Protocol: "tcp"}}}.Script(),
	})
})

// DefinitionDigest binds the rule compiler, registry data, dynamic host
// exclusion contract and restart policy to review and signed receipts. Changing
// enforcement requires changing this definition, and invalidates older reviews.
func DefinitionDigest() string {
	return definitionDigestOnce()
}
func digest(v any) string {
	raw, _ := json.Marshal(v)
	s := sha256.Sum256(raw)
	return "sha256:" + hex.EncodeToString(s[:])
}
func (p Policy) Digest() string {
	return digest(struct{ Script, UplinkSource string }{p.Script(), p.UplinkSource})
}

// AllowsDestination is the address portion of the policy. IPv6 is deliberately
// denied entirely; IPv4-mapped IPv6 is not unwrapped into an IPv4 permission.
// The ingress-only variant allows no destination at all.
func (p Policy) AllowsDestination(addr netip.Addr) bool {
	if p.IngressOnly || !addr.Is4() || !addr.IsGlobalUnicast() {
		return false
	}
	addrStr := addr.String()
	if addrStr == p.Gateway || addrStr == "168.63.129.16" {
		return false
	}
	for _, hop := range p.NextHops {
		if addrStr == hop {
			return false
		}
	}
	for _, prefix := range specialRangesOnce().prefixes {
		if prefix.Contains(addr) {
			return false
		}
	}
	for _, raw := range p.HomePrefixes {
		if netip.MustParsePrefix(raw).Contains(addr) {
			return false
		}
	}
	return true
}

// AllowsTarget reports whether the policy permits initiating a connection to a
// specific IPv4 host, port and transport protocol ("tcp" or "udp"). Explicit
// EgressAllowlist targets are admitted even under IngressOnly or for LAN space,
// while loopback, link-local/metadata, multicast, unspecified, broadcast and
// IPv6 destinations are always denied.
func (p Policy) AllowsTarget(addr netip.Addr, port int, protocol string) bool {
	if !addr.Is4() || port < 1 || port > 65535 || (protocol != "tcp" && protocol != "udp") {
		return false
	}
	for _, prefix := range forbiddenAllowPrefixes {
		if prefix.Contains(addr) {
			return false
		}
	}
	addrStr := addr.String()
	for _, target := range p.EgressAllowlist {
		if target.Host == addrStr && target.Port == port && target.Protocol == protocol {
			return true
		}
	}
	return p.AllowsDestination(addr)
}

// Rules exist before the bridge or container. Inet prerouting runs after
// conntrack but before DNAT; forward repeats destination checks after DNAT.
// Bridge filtering covers same-bridge peers without depending on br_netfilter.
// Only conntrack replies to admitted inbound requests may return to a private
// peer. The application cannot initiate even a connection to its ingress router.
const EgressSet = "household_egress_v4"

// IngressPolicy is the complete static policy of a firewalled application
// without outbound Internet. It depends on the network name only.
func IngressPolicy(network string) Policy { return Policy{Network: network, IngressOnly: true} }

// IngressPolicyWithAllowlist builds a default-deny ingress-only policy that
// additionally permits initiating connections only to the validated allowlist.
func IngressPolicyWithAllowlist(network string, targets []AllowTarget) (Policy, error) {
	clean, err := ValidateAllowlist(targets)
	if err != nil {
		return Policy{}, err
	}
	return Policy{Network: network, IngressOnly: true, EgressAllowlist: clean}, nil
}

func (p Policy) Script() string {
	if p.InternalBridge != "" {
		return p.internalScript()
	}
	if len(p.Members) != 0 {
		return p.projectScript()
	}
	h := identity(p.Network)
	t, b, m := "stackkit_own_"+h[:16], "sko"+h[:12], macFromIdentity(h)
	var s strings.Builder
	if p.IngressOnly {
		s.Grow(1024 + 128*len(p.EgressAllowlist))
	} else {
		s.Grow(4096 + 128*len(p.EgressAllowlist))
	}
	prefix := fmt.Sprintf("iifname %q ", b)
	fmt.Fprintf(&s, "table inet %s {\n comment %q\n", t, Owner+":"+p.Network)
	if p.IngressOnly {
		// Without outbound Internet every packet the bridge sources is dropped
		// before NAT, in forwarding and towards the host, except conntrack
		// replies of the exact container to a connection made to it (and any
		// explicitly allowlisted IPv4 host:port/protocol destinations in
		// before_nat/after_nat; the host chain still drops everything).
		for _, chain := range []struct{ name, hook string }{{"before_nat", "prerouting"}, {"after_nat", "forward"}, {"host", "input"}} {
			fmt.Fprintf(&s, " chain %s { type filter hook %s priority -150; policy accept;\n", chain.name, chain.hook)
			fmt.Fprintf(&s, " %smeta nfproto ipv6 drop\n %sether saddr %s ct direction reply accept\n", prefix, prefix, m)
			if chain.name != "host" && len(p.EgressAllowlist) > 0 {
				fmt.Fprintf(&s, " %sfib daddr type local drop\n", prefix)
				fmt.Fprintf(&s, " %sip daddr 127.0.0.0/8 drop comment \"loopback\"\n", prefix)
				fmt.Fprintf(&s, " %sip daddr 169.254.0.0/16 drop comment \"link-local\"\n", prefix)
				fmt.Fprintf(&s, " %sip daddr 168.63.129.16 drop comment \"provider internal service\"\n", prefix)
				for _, target := range p.EgressAllowlist {
					fmt.Fprintf(&s, " %sether saddr %s ip daddr %s %s dport %d accept comment \"allowlisted egress\"\n", prefix, m, target.Host, target.Protocol, target.Port)
				}
			}
			fmt.Fprintf(&s, " %sdrop\n }\n", prefix)
		}
		s.WriteString("}\n")
		p.bridgeTable(&s, t, b, m)
		return s.String()
	}
	ipv4Ranges := specialRangesOnce().ipv4Ranges
	fmt.Fprintf(&s, " set %s { type ipv4_addr; }\n", EgressSet)
	for _, chain := range []struct {
		name, hook string
		priority   int
	}{{"before_nat", "prerouting", -150}, {"after_nat", "forward", -150}, {"host", "input", -150}} {
		fmt.Fprintf(&s, " chain %s { type filter hook %s priority %d; policy accept;\n", chain.name, chain.hook, chain.priority)
		fmt.Fprintf(&s, " %smeta nfproto ipv6 drop\n %sether saddr %s ct direction reply accept\n", prefix, prefix, m)
		if chain.name == "host" {
			fmt.Fprintf(&s, " %sdrop\n", prefix)
		} else {
			fmt.Fprintf(&s, " %sfib daddr type local drop\n", prefix)
			if len(p.EgressAllowlist) > 0 {
				fmt.Fprintf(&s, " %sip daddr 127.0.0.0/8 drop comment \"loopback\"\n", prefix)
				fmt.Fprintf(&s, " %sip daddr 169.254.0.0/16 drop comment \"link-local\"\n", prefix)
				fmt.Fprintf(&s, " %sip daddr 168.63.129.16 drop comment \"provider internal service\"\n", prefix)
				for _, target := range p.EgressAllowlist {
					fmt.Fprintf(&s, " %sether saddr %s ip daddr %s %s dport %d accept comment \"allowlisted egress\"\n", prefix, m, target.Host, target.Protocol, target.Port)
				}
			}
			fmt.Fprintf(&s, " %sip daddr @%s drop\n %sip daddr %s drop comment \"default gateway\"\n", prefix, EgressSet, prefix, p.Gateway)
			fmt.Fprintf(&s, " %sip daddr 168.63.129.16 drop comment \"provider internal service\"\n", prefix)
			for _, hop := range p.NextHops {
				fmt.Fprintf(&s, " %sip daddr %s drop comment \"host route next hop\"\n", prefix, hop)
			}
			for _, row := range ipv4Ranges {
				fmt.Fprintf(&s, " %sip daddr %s drop comment \"%s\"\n", prefix, row.Prefix, row.ruleComment())
			}
			for _, subnet := range p.HomePrefixes {
				fmt.Fprintf(&s, " %sip daddr %s drop comment %q\n", prefix, subnet, "host-connected network")
			}
			if chain.name == "after_nat" {
				fmt.Fprintf(&s, " %soifname != %q drop\n %srt ip nexthop != %s drop\n", prefix, p.Uplink, prefix, p.Gateway)
			}
		}
		s.WriteString(" }\n")
	}
	s.WriteString("}\n")
	p.bridgeTable(&s, t, b, m)
	return s.String()
}

// bridgeTable is shared by both variants: no IPv6 on the bridge, and a
// same-bridge peer only reaches the application or receives its replies.
func (p Policy) bridgeTable(s *strings.Builder, t, b, m string) {
	fmt.Fprintf(s, "table bridge %s {\n comment %q\n", t, Owner+":"+p.Network)
	fmt.Fprintf(s, " chain ipv6 { type filter hook prerouting priority -300; policy accept;\n meta ibrname %q ether type ip6 drop\n }\n", b)
	fmt.Fprintf(s, " chain peers { type filter hook forward priority 0; policy accept;\n meta ibrname %q ether type ip ether daddr %s accept\n meta ibrname %q ether type ip ether saddr %s ct direction reply accept\n meta ibrname %q ether type ip drop\n }\n}\n", b, m, b, m, b)
}
