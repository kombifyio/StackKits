package ownappfirewall

import (
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
)

// MaxMembers bounds the containers of one firewalled project.
const MaxMembers = 8

// MemberMAC is the fixed address of one service of a firewalled project on its
// network. The rules name every member by it; the one container of a v2 or v4
// application keeps MAC.
func MemberMAC(network, service string) string {
	return macFromIdentity(identity(network + "\x00" + service))
}

// WithMembers turns the policy of one container into the policy of a project:
// the same destinations for every service, and connections between them on
// their own bridge.
func (p Policy) WithMembers(services []string) (Policy, error) {
	members := slices.Clone(services)
	slices.Sort(members)
	if len(members) == 0 || len(members) > MaxMembers {
		return Policy{}, fmt.Errorf("own firewall: a project has 1..%d containers", MaxMembers)
	}
	seen := map[string]bool{}
	for _, service := range members {
		mac := MemberMAC(p.Network, service)
		if service == "" || strings.ContainsAny(service, "\x00\r\n\"\\ ") || seen[mac] {
			return Policy{}, errors.New("own firewall: project containers need distinct plain names")
		}
		seen[mac] = true
	}
	p.Members = members
	return p, nil
}

func (p Policy) memberMACs() []string {
	macs := make([]string, 0, len(p.Members))
	for _, service := range p.Members {
		macs = append(macs, MemberMAC(p.Network, service))
	}
	return macs
}

// projectScript is Script for several containers on one bridge. It differs
// from the one-container rules in two points only. Every rule that names the
// container exists once per member. And a member may open a connection to
// another member: on a host whose bridge netfilter is on, such a packet also
// passes the inet hooks, where its private destination would be dropped, so
// those chains accept a frame addressed to a member that stays on this bridge.
// The router reaches the members the same way and is still never reachable
// from them.
func (p Policy) projectScript() string {
	t, b, macs := Table(p.Network), Bridge(p.Network), p.memberMACs()
	prefix := fmt.Sprintf(" iifname %q ", b)
	var s strings.Builder
	fmt.Fprintf(&s, "table inet %s {\n comment %q\n", t, Owner+":"+p.Network)
	if !p.IngressOnly {
		fmt.Fprintf(&s, " set %s { type ipv4_addr; }\n", EgressSet)
	}
	rule := func(format string, arguments ...any) { fmt.Fprintf(&s, prefix+format+"\n", arguments...) }
	for _, chain := range []struct{ name, hook string }{{"before_nat", "prerouting"}, {"after_nat", "forward"}, {"host", "input"}} {
		fmt.Fprintf(&s, " chain %s { type filter hook %s priority -150; policy accept;\n", chain.name, chain.hook)
		rule("meta nfproto ipv6 drop")
		for _, mac := range macs {
			rule("ether saddr %s ct direction reply accept", mac)
		}
		if chain.name == "host" {
			rule("drop")
			s.WriteString(" }\n")
			continue
		}
		// A frame addressed to a member may still name a host address that a
		// later DNAT rule forwards elsewhere, so local destinations are refused
		// first and forwarding accepts only what leaves on this same bridge.
		rule("fib daddr type local drop")
		for _, mac := range macs {
			if chain.name == "after_nat" {
				rule("oifname %q ether daddr %s accept comment \"project member\"", b, mac)
			} else {
				rule("ether daddr %s accept comment \"project member\"", mac)
			}
		}
		if len(p.EgressAllowlist) > 0 {
			rule("ip daddr 127.0.0.0/8 drop comment \"loopback\"")
			rule("ip daddr 169.254.0.0/16 drop comment \"link-local\"")
			rule("ip daddr 168.63.129.16 drop comment \"provider internal service\"")
			for _, target := range p.EgressAllowlist {
				for _, mac := range macs {
					rule("ether saddr %s ip daddr %s %s dport %d accept comment \"allowlisted egress\"", mac, target.Host, target.Protocol, target.Port)
				}
			}
		}
		if p.IngressOnly {
			rule("drop")
			s.WriteString(" }\n")
			continue
		}
		rule("ip daddr @%s drop", EgressSet)
		rule("ip daddr %s drop comment \"default gateway\"", p.Gateway)
		rule("ip daddr 168.63.129.16 drop comment \"provider internal service\"")
		for _, hop := range p.NextHops {
			rule("ip daddr %s drop comment \"host route next hop\"", hop)
		}
		for _, row := range specialRangesOnce().ipv4Ranges {
			rule("ip daddr %s drop comment %q", row.Prefix, row.ruleComment())
		}
		for _, subnet := range p.HomePrefixes {
			rule("ip daddr %s drop comment %q", subnet, "host-connected network")
		}
		if chain.name == "after_nat" {
			rule("oifname != %q drop", p.Uplink)
			rule("rt ip nexthop != %s drop", p.Gateway)
		}
		s.WriteString(" }\n")
	}
	s.WriteString("}\n")
	fmt.Fprintf(&s, "table bridge %s {\n comment %q\n", t, Owner+":"+p.Network)
	fmt.Fprintf(&s, " chain ipv6 { type filter hook prerouting priority -300; policy accept;\n meta ibrname %q ether type ip6 drop\n }\n", b)
	s.WriteString(" chain peers { type filter hook forward priority 0; policy accept;\n")
	for _, mac := range macs {
		fmt.Fprintf(&s, " meta ibrname %q ether type ip ether daddr %s accept\n", b, mac)
	}
	for _, mac := range macs {
		fmt.Fprintf(&s, " meta ibrname %q ether type ip ether saddr %s ct direction reply accept\n", b, mac)
	}
	fmt.Fprintf(&s, " meta ibrname %q ether type ip drop\n }\n}\n", b)
	return s.String()
}

// projectRules is the exact number of rules a project script installs.
func (p Policy) projectRules() int {
	rules := 0
	for _, line := range strings.Split(p.projectScript(), "\n") {
		if strings.HasPrefix(line, " iifname ") || strings.HasPrefix(line, " meta ibrname ") {
			rules++
		}
	}
	return rules
}

var projectDefinitionDigestOnce = sync.OnceValue(func() string {
	members := []string{"a", "b"}
	return digest(struct {
		Version, Single string
		Registry        json.RawMessage
		Scripts         []string
	}{
		Owner + ";project-members-v1;member-to-member-on-own-bridge;watcher-restarts-failed-members", DefinitionDigest(), registryJSON,
		[]string{
			Policy{Network: "definition", Members: members, HomePrefixes: []string{"198.51.100.0/24"}, Gateway: "192.0.2.1", Uplink: "uplink", EgressAllowlist: []AllowTarget{{Host: "192.0.2.10", Port: 8123, Protocol: "tcp"}}}.Script(),
			Policy{Network: "definition", Members: members, IngressOnly: true, EgressAllowlist: []AllowTarget{{Host: "192.0.2.10", Port: 8123, Protocol: "tcp"}}}.Script(),
		},
	})
})

// ProjectDefinitionDigest is DefinitionDigest for a firewalled project. The
// one-container definition is part of it, so a change to either side of the
// shared contract invalidates the reviews it concerns.
func ProjectDefinitionDigest() string { return projectDefinitionDigestOnce() }

// DefinitionDigest binds this policy to the rule compiler that renders it.
func (p Policy) DefinitionDigest() string {
	if len(p.Members) != 0 {
		return ProjectDefinitionDigest()
	}
	return DefinitionDigest()
}
