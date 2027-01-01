package nativehost

import (
	"context"
	"errors"
	"fmt"
	"net/netip"
	"os"
	"regexp"
	"slices"
	"strings"

	"github.com/kombifyio/stackkits/internal/hostsecurity"
)

// cloudHostSSHBaseRule keeps the authenticated execution channel on the
// standard port. The other ports SSH takes sign-ins on follow right behind it.
const cloudHostSSHBaseRule = "\t\ttcp dport 22 accept"

var cloudHostSSHRulePattern = regexp.MustCompile(`^(ip6? daddr [0-9a-f:.]+|meta nfproto ipv[46]) tcp dport [0-9]+ accept$`)

// cloudHostSSHRules are the rules for the ports SSH takes sign-ins on from
// outside, beyond port 22. They are only added to the policy. What cannot be
// read, or is set up to move, stops the step before it changes anything.
func (o *osCloudHostSecurityOperations) cloudHostSSHRules(ctx context.Context, policy CloudFirewallPolicy) (rules []string, kept bool, err error) {
	listeners, err := o.settledSSH(ctx)
	if errors.Is(err, hostsecurity.ErrNoSSHSeen) {
		return o.cloudHostSSHRulesWithoutSSH(ctx, policy)
	}
	if err != nil {
		return nil, false, fmt.Errorf("the Cloud host firewall was not changed: %w", err)
	}
	for _, listener := range listeners {
		if rule := hostsecurity.CloudSSHRule(listener); rule != "" {
			rules = append(rules, rule)
		}
	}
	slices.Sort(rules)
	return slices.Compact(rules), false, nil
}

// settledSSH are the listeners of SSH, when its configuration names the same
// ones. Otherwise the reload that follows the firewall would move SSH to a port
// the firewall does not admit.
func (o *osCloudHostSecurityOperations) settledSSH(ctx context.Context) ([]netip.AddrPort, error) {
	listeners, err := hostsecurity.CloudSSHListeners(func(args []string) (string, error) {
		raw, err := o.runner.Run(ctx, args)
		return string(raw), err
	})
	if errors.Is(err, hostsecurity.ErrNoSSHSeen) {
		return nil, err
	}
	if err != nil {
		return nil, fmt.Errorf("the ports you sign in on over SSH could not be read: %w", err)
	}
	if err := ensureCloudHostSecuritySSHDRuntimeDirectory(); err != nil {
		return nil, err
	}
	raw, err := o.runner.Run(ctx, cloudHostSecuritySSHDEffectiveArgs())
	if err != nil {
		return nil, fmt.Errorf("observe the effective sshd configuration: %w", err)
	}
	var configured []string
	for _, line := range strings.Split(string(raw), "\n") {
		if address, named := strings.CutPrefix(line, "listenaddress "); named {
			configured = append(configured, address)
		}
	}
	if !hostsecurity.CloudSSHSettled(listeners, configured) {
		return nil, fmt.Errorf("SSH listens on %s, but its configuration names %s; both must name the same addresses and ports. Bring them into line, sign in once to check it, and apply again", joinAddresses(listeners), strings.Join(configured, ", "))
	}
	return listeners, nil
}

func joinAddresses(listeners []netip.AddrPort) string {
	out := make([]string, len(listeners))
	for i, listener := range listeners {
		out[i] = listener.String()
	}
	return strings.Join(out, ", ")
}

// sshReloadMovesNothing is the same look before the hardening. Without any SSH
// there is nothing to reload.
func (o *osCloudHostSecurityOperations) sshReloadMovesNothing(ctx context.Context) error {
	_, err := o.settledSSH(ctx)
	if errors.Is(err, hostsecurity.ErrNoSSHSeen) {
		state, stateErr := o.runner.Run(ctx, cloudHostSecurityIsActiveArgs("ssh"))
		if stateErr == nil && strings.TrimSpace(string(state)) != "active" {
			return nil
		}
	}
	if err != nil {
		return fmt.Errorf("SSH was not hardened: %w", err)
	}
	return nil
}

// onlyStandardSSHPort reports whether everything that could start SSH again
// names port 22 alone.
func (o *osCloudHostSecurityOperations) onlyStandardSSHPort(ctx context.Context) bool {
	if ensureCloudHostSecuritySSHDRuntimeDirectory() != nil {
		return false
	}
	configured, configErr := o.runner.Run(ctx, cloudHostSecuritySSHDEffectiveArgs())
	sockets, socketErr := o.runner.Run(ctx, hostsecurity.CloudSSHSocketsArgs())
	if configErr != nil || socketErr != nil {
		return false
	}
	return !slices.ContainsFunc(strings.Split(string(configured)+"\n"+string(sockets), "\n"), func(line string) bool {
		if port, named := strings.CutPrefix(line, "port "); named {
			return port != "22"
		}
		address, named := strings.CutPrefix(line, "listenaddress ")
		address, _, _ = strings.Cut(address, " ") // "rdomain name" may follow
		if socket, stream := strings.CutSuffix(line, " (Stream)"); stream {
			address, named = socket, true
		}
		return named && !strings.HasSuffix(address, ":22")
	})
}

// cloudHostSSHRulesWithoutSSH decides while SSH is switched off. The firewall in
// force stays as it is while it still is this policy. One that has to change, or
// a first one, could close a port SSH comes back on, unless we never opened one
// and everything that could start SSH names port 22, which stays open.
func (o *osCloudHostSecurityOperations) cloudHostSSHRulesWithoutSSH(ctx context.Context, policy CloudFirewallPolicy) (ssh []string, kept bool, err error) {
	stop := func(why string) ([]string, bool, error) {
		return nil, false, fmt.Errorf("the Cloud host firewall was not changed: %s, and renewing it could close the port you sign in on over SSH: %w", why, hostsecurity.ErrNoSSHSeen)
	}
	raw, err := os.ReadFile(cloudHostFirewallBootBase)
	saved := string(raw)
	switch {
	case errors.Is(err, os.ErrNotExist):
		if present, err := o.cloudHostTablePresent(ctx); err != nil {
			return stop("nobody can tell whether there is one (" + err.Error() + ")")
		} else if present {
			return stop("its saved copy is missing")
		}
	case err != nil:
		return stop("its saved copy could not be read")
	case !strings.HasPrefix(saved, cloudHostFirewallPreamble) || !strings.HasSuffix(saved, "\n}\n"):
		return stop("its saved copy is not complete")
	default:
		for _, line := range strings.Split(saved, "\n") {
			if rule := strings.TrimSpace(line); cloudHostSSHRulePattern.MatchString(rule) {
				ssh = append(ssh, rule)
			}
		}
		slices.Sort(ssh)
		if saved == renderCloudHostFirewallRuleset(policy, ssh) {
			observed, err := o.observeFirewall(ctx)
			if err == nil && withoutDelegatedCloudHostRules(observed) == renderCloudHostFirewallTable(policy, ssh) {
				fmt.Fprintln(os.Stderr, "kombify host security: the firewall was not renewed and stays as it is, because no SSH service is running")
				return ssh, true, nil
			}
		}
	}
	if len(ssh) == 0 && o.onlyStandardSSHPort(ctx) {
		return nil, false, nil
	}
	return stop("there is none yet, it has to change for this setup, or the one in force is not the saved one")
}

// cloudHostTablePresent installs nft first where it is missing: without it
// nothing can tell whether there is a table.
func (o *osCloudHostSecurityOperations) cloudHostTablePresent(ctx context.Context) (bool, error) {
	if err := o.ensureManagedTooling(ctx, "nft"); err != nil {
		return false, err
	}
	raw, err := o.runner.Run(ctx, cloudHostFirewallTablesArgs())
	return slices.Contains(strings.Split(string(raw), "\n"), "table inet "+cloudHostSecurityTable), err
}

// withoutDelegatedCloudHostRules empties the chains other owners fill. They are
// empty right after the table was installed, and filled in one that was kept.
func withoutDelegatedCloudHostRules(table string) string {
	var out []string
	delegated := false
	for _, line := range strings.Split(table, "\n") {
		switch line {
		case "\tchain " + cloudHostSecurityEdgeChain + " {", "\tchain " + cloudHostSecurityRelayChain + " {":
			delegated = true
		case "\t}":
			delegated = false
		default:
			if delegated {
				continue
			}
		}
		out = append(out, line)
	}
	return strings.Join(out, "\n")
}

// splitCloudHostSSHRules puts the IPv6 rules before the line that closes IPv6.
// IPv6 itself needs its neighbor discovery and the address lease, which arrive
// as new packets; the hop limit proves that they come from the same link.
func splitCloudHostSSHRules(rules []string) (v4, v6 []string) {
	for _, rule := range rules {
		if strings.HasPrefix(rule, "ip6 ") || strings.HasPrefix(rule, "meta nfproto ipv6 ") {
			v6 = append(v6, "\t\t"+rule)
		} else {
			v4 = append(v4, "\t\t"+rule)
		}
	}
	if len(v6) > 0 {
		v6 = append([]string{
			"\t\ticmpv6 type { nd-neighbor-solicit, nd-neighbor-advert } ip6 hoplimit 255 accept",
			"\t\tip6 saddr fe80::/10 icmpv6 type nd-router-advert ip6 hoplimit 255 accept",
			"\t\tip6 saddr fe80::/10 udp sport 547 udp dport 546 accept",
		}, v6...)
	}
	return v4, v6
}
