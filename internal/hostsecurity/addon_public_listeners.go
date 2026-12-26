package hostsecurity

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"

	"github.com/kombifyio/stackkits/internal/federationdataplane"
)

// SetAddOnPublicListeners opens (or, with empty lists, closes) the public
// ports of an add-on the Owner switched on in the StackKits Home firewall,
// such as the VPN add-on's WireGuard endpoint and peer service. Without a
// StackKits Home firewall record there is nothing to open and it reports
// false; a live table that differs from its record is refused, never
// replaced. The policy is recorded, so baseline repairs keep the ports.
func (e Engine) SetAddOnPublicListeners(ctx context.Context, tcp, udp []int) (bool, error) {
	tcp, udp = sortedUniquePorts(tcp), sortedUniquePorts(udp)
	return e.amendHomeFirewall(ctx, func(policy *FirewallPolicy) bool {
		current := policy.normalized()
		if slices.Equal(tcp, current.AddOnPublicTCP) && slices.Equal(udp, current.AddOnPublicUDP) {
			return false
		}
		policy.AddOnPublicTCP, policy.AddOnPublicUDP = tcp, udp
		return true
	})
}

// SetInterSiteLink admits the service port of a Modern Homelab's inter-site
// link on its WireGuard interface and this node's tunnel address in the
// StackKits Home firewall, or closes it with two empty values, under the same
// rules as SetAddOnPublicListeners. A baseline repair reads the link from the
// relay's descriptor instead, so it also admits a link that was applied before
// there was a firewall.
func (e Engine) SetInterSiteLink(ctx context.Context, link, address string) (bool, error) {
	return e.amendHomeFirewall(ctx, func(policy *FirewallPolicy) bool {
		if policy.InterSiteLink == link && policy.InterSiteAddress == address {
			return false
		}
		policy.InterSiteLink, policy.InterSiteAddress = link, address
		return true
	})
}

// SetSignInConnectorIsolation confines the sign-in connector's bridge in the
// StackKits Home firewall before that bridge exists, or drops the rules after it
// is gone, under the same rules as SetAddOnPublicListeners.
func (e Engine) SetSignInConnectorIsolation(ctx context.Context, on bool) (bool, error) {
	return e.amendHomeFirewall(ctx, func(policy *FirewallPolicy) bool {
		if policy.SignInConnectorIsolation == on {
			return false
		}
		policy.SignInConnectorIsolation = on
		return true
	})
}

// interSiteLink is the interface and tunnel address of the link whose relay
// this Home node runs, or empty. A descriptor that cannot be read admits
// nothing.
func (e Engine) interSiteLink() (link, address string) {
	if relay, ok := e.interSiteRelay(); ok && relay.Role == federationdataplane.RoleHome {
		return relay.Link, relay.Listen.Addr().String()
	}
	return "", ""
}

func (e Engine) interSiteRelay() (federationdataplane.Descriptor, bool) {
	raw, err := e.Host.ReadFile(federationdataplane.DescriptorPath)
	if err != nil {
		return federationdataplane.Descriptor{}, false
	}
	relay, err := federationdataplane.Decode(raw)
	return relay, err == nil && relay.Active
}

// amendHomeFirewall changes one owner's part of the recorded Home firewall.
// change reports whether it changed the policy; without a change a live table
// stays as it is.
func (e Engine) amendHomeFirewall(ctx context.Context, change func(*FirewallPolicy) bool) (bool, error) {
	if e.Host.Geteuid() != 0 {
		return false, errors.New("changing the Home firewall requires root")
	}
	unlock, err := e.lockFirewall()
	if err != nil {
		return false, err
	}
	defer unlock()
	raw, err := e.Host.ReadFile(HomeFirewallPolicyPath)
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	var record recordedPolicy
	if json.Unmarshal(raw, &record) != nil || record.SchemaVersion != recordedPolicySchema {
		return false, errors.New("existing Home firewall record is invalid")
	}
	policy := record.Policy
	if err := policy.Validate(); err != nil {
		return false, fmt.Errorf("existing Home firewall record: %w", err)
	}
	if policy.ContainerOnly {
		return false, nil // host input is not StackKits-managed here
	}
	query, err := e.run(ctx, "nft", "list", "table", "inet", HomeFirewallTable)
	if err != nil {
		return false, err
	}
	if query.ExitCode != 0 && !strings.Contains(query.Stderr, "No such file or directory") {
		return false, fmt.Errorf("cannot establish existing Home firewall ownership: %s", boundedText(query.Stderr))
	}
	if query.ExitCode == 0 && normalizeRuleset(query.Stdout) != normalizeRuleset(policy.Render()) {
		return false, errors.New("Home firewall differs from its recorded ownership; refusing to replace it (run stackkit host security repair)")
	}
	if !change(&policy) && query.ExitCode == 0 {
		return true, nil
	}
	if err := policy.Validate(); err != nil {
		return false, err
	}
	r := &repairer{engine: e, apply: true}
	if err := r.installHomeFirewallPolicy(ctx, policy); err != nil {
		return false, err
	}
	return true, nil
}
