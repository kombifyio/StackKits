package nativehost

import (
	"context"
	"errors"
	"fmt"
	"net/netip"
	"os"
	"os/exec"
	"slices"
	"strconv"
	"strings"

	"github.com/kombifyio/stackkits/internal/federationdataplane"
)

// The Cloud's own host firewall (S2b). The StackKits Cloud table admits the
// link's UDP port in the hybrid network mode, but a firewall that came with the
// VPS image filters input as well, and nftables and iptables drop a packet that
// any one of them drops. The link owner therefore opens the link's port, and
// the relay's port for the joined core's bridge, in the two firewall managers
// of managed VPS images it supports: ufw and firewalld. Any other firewall is
// not read: a closed port shows as link_handshake_timeout in Verify. Home dials
// out and needs no inbound rule.
//
// The link owner never takes over a rule of the owner: a port that is already
// open stays as it is and is not recorded, so removal leaves it. A firewalld
// entry is absent only when its query answers "no" (exit status 1); any other
// failure keeps the marker, so a later removal still knows the entry.

const (
	linkFirewallComment  = "stackkit-federation-link"
	relayFirewallComment = "stackkit-federation-relay"
	// linkFirewalldMarker records the zone where the link opened its port in
	// firewalld; relayFirewalldMarker the zone and rich rule of the relay.
	linkFirewalldMarker  = "/etc/stackkit/federation-link-firewalld-zone"
	relayFirewalldMarker = "/etc/stackkit/federation-relay-firewalld"
)

// hostFirewallChange is what one call opened, so that a failed Apply or
// restore takes back exactly that and nothing of an earlier run.
type hostFirewallChange struct {
	ufw       []string // the ufw rule arguments added, as given to `ufw`
	firewalld string   // the marker of what this call opened in firewalld
}

// undo closes what the call opened. It reports what it could not close.
func (c hostFirewallChange) undo(ctx context.Context, o *OSFederationLinkOperations) error {
	var errs []error
	for index := len(c.ufw) - 1; index >= 0; index-- {
		if _, err := o.run(ctx, nil, "ufw", append([]string{"delete"}, strings.Fields(c.ufw[index])...)...); err != nil {
			errs = append(errs, err)
		}
	}
	switch c.firewalld {
	case linkFirewalldMarker:
		errs = append(errs, o.closeLinkFirewalld(ctx, strconv.Itoa(int(FederationLinkListenPort))+"/udp"))
	case relayFirewalldMarker:
		errs = append(errs, o.closeRelayFirewalld(ctx))
	}
	return errors.Join(errs...)
}

// ufwActive reports whether ufw filters input now. A host without ufw is not
// active; any other failure is an error.
func (o *OSFederationLinkOperations) ufwActive(ctx context.Context) (bool, error) {
	raw, err := o.run(ctx, nil, "ufw", "status")
	if errors.Is(err, exec.ErrNotFound) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return strings.HasPrefix(strings.TrimSpace(string(raw)), "Status: active"), nil
}

// firewalldRunning reports whether firewalld runs and whether it is installed.
// `firewall-cmd --state` exits non-zero when it does not run.
func (o *OSFederationLinkOperations) firewalldRunning(ctx context.Context) (running, installed bool, err error) {
	raw, err := o.run(ctx, nil, "firewall-cmd", "--state")
	if errors.Is(err, exec.ErrNotFound) {
		return false, false, nil
	}
	var exit *exec.ExitError
	if errors.As(err, &exit) {
		return false, true, nil
	}
	if err != nil {
		return false, true, err
	}
	return strings.TrimSpace(string(raw)) == "running", true, nil
}

// ufwAdded reads `ufw show added`, which lists the rules ufw keeps whether it
// is active or not, one `ufw ...` command per line, without the leading
// "ufw ".
func (o *OSFederationLinkOperations) ufwAdded(ctx context.Context) ([]string, error) {
	raw, err := o.run(ctx, nil, "ufw", "show", "added")
	if errors.Is(err, exec.ErrNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var rules []string
	for _, line := range strings.Split(string(raw), "\n") {
		if rule, ok := strings.CutPrefix(strings.TrimSpace(line), "ufw "); ok {
			rules = append(rules, rule)
		}
	}
	return rules, nil
}

// ufwRulesWithComment returns every added rule that carries comment, as
// arguments of `ufw` with the comment's quotes removed.
func ufwRulesWithComment(added []string, comment string) []string {
	var rules []string
	for _, rule := range added {
		if body, ok := strings.CutSuffix(rule, " comment '"+comment+"'"); ok {
			rules = append(rules, body+" comment "+comment)
		}
	}
	return rules
}

// ufwHoldsRule reports an added rule of the owner, without the link's
// comment, equal to body.
func ufwHoldsRule(added []string, body string) bool {
	for _, rule := range added {
		if rule == body || (strings.HasPrefix(rule, body+" comment '") && !strings.Contains(rule, "'stackkit-federation-")) {
			return true
		}
	}
	return false
}

// ufwOpensPort reports an added rule of the owner that allows port (e.g.
// "51820/udp") to any address. ufw prints such a rule in its short form
// whatever form it was given in (`allow in 51820/udp`, `allow proto udp to any
// port 51820`): "allow [log|log-all] 51820/udp", or without the protocol.
func ufwOpensPort(added []string, port string) bool {
	number, _, _ := strings.Cut(port, "/")
	for _, rule := range added {
		if strings.Contains(rule, "comment '"+linkFirewallComment+"'") {
			continue
		}
		rule, _, _ = strings.Cut(rule, " comment '")
		fields := strings.Fields(rule)
		if len(fields) == 3 && fields[0] == "allow" && (fields[1] == "log" || fields[1] == "log-all") {
			fields = []string{fields[0], fields[2]}
		}
		if len(fields) == 2 && fields[0] == "allow" && (fields[1] == port || fields[1] == number) {
			return true
		}
	}
	return false
}

// openLinkHostFirewall admits the link's UDP port in ufw and firewalld of the
// Cloud and reads it back. It returns what this call opened.
func (o *OSFederationLinkOperations) openLinkHostFirewall(ctx context.Context, record federationLinkCustody) (hostFirewallChange, error) {
	var change hostFirewallChange
	if record.SiteKind != "cloud" {
		return change, nil
	}
	port := strconv.Itoa(int(record.ListenPort)) + "/udp"
	active, err := o.ufwActive(ctx)
	if err != nil {
		return change, err
	}
	if active {
		added, err := o.ufwAdded(ctx)
		if err != nil {
			return change, err
		}
		if !ufwOpensPort(added, port) && len(ufwRulesWithComment(added, linkFirewallComment)) == 0 {
			rule := "allow " + port + " comment " + linkFirewallComment
			if _, err := o.run(ctx, nil, "ufw", strings.Fields(rule)...); err != nil {
				return change, err
			}
			change.ufw = append(change.ufw, rule)
			if added, err = o.ufwAdded(ctx); err != nil || len(ufwRulesWithComment(added, linkFirewallComment)) == 0 {
				return change, errors.Join(err, fmt.Errorf("federation: ufw does not list the link's rule for %s", port))
			}
		}
	}
	running, _, err := o.firewalldRunning(ctx)
	if err != nil || !running {
		return change, err
	}
	name, err := o.firewalldDefaultZone(ctx)
	if err != nil {
		return change, err
	}
	recorded, present, err := o.readMarker(linkFirewalldMarker)
	if err != nil {
		return change, err
	}
	if present && recorded != name {
		// The default zone changed since (or the marker is damaged, which
		// closing refuses): the port leaves the recorded zone first.
		if err := o.closeLinkFirewalld(ctx, port); err != nil {
			return change, err
		}
		present = false
	}
	entry := "port=" + port
	if !present {
		runtimeOpen, permanentOpen, err := o.firewalldLayers(ctx, name, entry)
		if err != nil {
			return change, err
		}
		if runtimeOpen || permanentOpen {
			// The owner's own port: neither taken over nor recorded. A
			// permanent-only port is what the owner keeps; it is loaded now.
			if !runtimeOpen {
				return change, o.firewalldAdd(ctx, false, name, entry)
			}
			return change, nil
		}
		if err := o.writeHostFile(ctx, linkFirewalldMarker, []byte(name+"\n"), "root:root", 0o600); err != nil {
			return change, err
		}
	}
	opened, err := o.firewalldEnsure(ctx, name, entry)
	if opened || !present {
		change.firewalld = linkFirewalldMarker
	}
	return change, err
}

// firewalldDefaultZone is the default zone of a running firewalld.
func (o *OSFederationLinkOperations) firewalldDefaultZone(ctx context.Context) (string, error) {
	zone, err := o.run(ctx, nil, "firewall-cmd", "--get-default-zone")
	if err != nil {
		return "", err
	}
	name := strings.TrimSpace(string(zone))
	if !validFirewalldZone(name) {
		return "", errors.New("federation: firewalld names no default zone")
	}
	return name, nil
}

func validFirewalldZone(zone string) bool {
	return zone != "" && !strings.ContainsAny(zone, " /\t\n'\"")
}

// firewalldQuery asks whether zone holds entry ("port=51820/udp",
// "rich-rule=..."), at runtime or permanently; offline asks the configuration
// of a firewalld that does not run. Only the documented "no", exit status 1,
// is absent; every other failure is an error.
func (o *OSFederationLinkOperations) firewalldQuery(ctx context.Context, offline, permanent bool, zone, entry string) (bool, error) {
	command, args := "firewall-cmd", []string{"--zone=" + zone, "--query-" + entry}
	if offline {
		command = "firewall-offline-cmd"
	} else if permanent {
		args = append([]string{"--permanent"}, args...)
	}
	_, err := o.run(ctx, nil, command, args...)
	var exit *exec.ExitError
	if errors.As(err, &exit) && exit.ExitCode() == 1 {
		return false, nil
	}
	return err == nil, err
}

// firewalldLayers asks a running firewalld for entry at runtime and
// permanently.
func (o *OSFederationLinkOperations) firewalldLayers(ctx context.Context, zone, entry string) (runtime, permanent bool, err error) {
	if runtime, err = o.firewalldQuery(ctx, false, false, zone, entry); err != nil {
		return false, false, err
	}
	permanent, err = o.firewalldQuery(ctx, false, true, zone, entry)
	return runtime, permanent, err
}

func (o *OSFederationLinkOperations) firewalldAdd(ctx context.Context, permanent bool, zone, entry string) error {
	args := []string{"--zone=" + zone, "--add-" + entry}
	if permanent {
		args = append([]string{"--permanent"}, args...)
	}
	if _, err := o.run(ctx, nil, "firewall-cmd", args...); err != nil {
		return err
	}
	if present, err := o.firewalldQuery(ctx, false, permanent, zone, entry); err != nil || !present {
		return errors.Join(err, fmt.Errorf("federation: firewalld does not list %s in zone %s", entry, zone))
	}
	return nil
}

// firewalldEnsure adds entry to zone where it is missing, at runtime and
// permanently, reads it back, and reports whether it added any.
func (o *OSFederationLinkOperations) firewalldEnsure(ctx context.Context, zone, entry string) (bool, error) {
	opened := false
	for _, permanent := range []bool{false, true} {
		present, err := o.firewalldQuery(ctx, false, permanent, zone, entry)
		if err != nil {
			return opened, err
		}
		if !present {
			if err := o.firewalldAdd(ctx, permanent, zone, entry); err != nil {
				return true, err
			}
			opened = true
		}
	}
	return opened, nil
}

// closeLinkHostFirewall takes back what openLinkHostFirewall added: the ufw
// rule with the link's comment, also while ufw is inactive, and the firewalld
// port in the recorded zone. Closing a closed port changes nothing.
func (o *OSFederationLinkOperations) closeLinkHostFirewall(ctx context.Context, listenPort uint16) error {
	if err := o.deleteUfwRules(ctx, linkFirewallComment, ""); err != nil {
		return err
	}
	return o.closeLinkFirewalld(ctx, strconv.Itoa(int(listenPort))+"/udp")
}

// deleteUfwRules deletes every added ufw rule with comment except keep and
// reads back that none is left.
func (o *OSFederationLinkOperations) deleteUfwRules(ctx context.Context, comment, keep string) error {
	added, err := o.ufwAdded(ctx)
	if err != nil {
		return err
	}
	deleted := false
	for _, rule := range ufwRulesWithComment(added, comment) {
		if rule == keep {
			continue
		}
		if _, err := o.run(ctx, nil, "ufw", append([]string{"delete"}, strings.Fields(rule)...)...); err != nil {
			return err
		}
		deleted = true
	}
	if !deleted {
		return nil
	}
	if added, err = o.ufwAdded(ctx); err != nil {
		return err
	}
	for _, rule := range ufwRulesWithComment(added, comment) {
		if rule != keep {
			return fmt.Errorf("federation: ufw still keeps the rule %q", rule)
		}
	}
	return nil
}

func (o *OSFederationLinkOperations) closeLinkFirewalld(ctx context.Context, port string) error {
	zone, present, err := o.readMarker(linkFirewalldMarker)
	if err != nil || !present {
		return err
	}
	if !validFirewalldZone(zone) {
		return fmt.Errorf("federation: the firewalld marker %s names no zone; remove port %s by hand and delete the marker", linkFirewalldMarker, port)
	}
	if err := o.firewalldRemove(ctx, zone, "port="+port); err != nil {
		return err
	}
	return o.removeMarker(linkFirewalldMarker)
}

// firewalldRemove removes entry from zone at runtime and permanently and reads
// back that it is gone. A firewalld that does not run is changed offline (its
// runtime is gone with it); a host without firewalld has nothing left.
func (o *OSFederationLinkOperations) firewalldRemove(ctx context.Context, zone, entry string) error {
	running, installed, err := o.firewalldRunning(ctx)
	if err != nil || !installed {
		return err
	}
	type layer struct{ offline, permanent bool }
	layers := []layer{{true, true}}
	if running {
		layers = []layer{{false, false}, {false, true}}
	}
	for _, l := range layers {
		present, err := o.firewalldQuery(ctx, l.offline, l.permanent, zone, entry)
		if err != nil || !present {
			if err != nil {
				return err
			}
			continue
		}
		command, args := "firewall-cmd", []string{"--zone=" + zone, "--remove-" + entry}
		if l.offline {
			command = "firewall-offline-cmd"
		} else if l.permanent {
			args = append([]string{"--permanent"}, args...)
		}
		if _, err := o.run(ctx, nil, command, args...); err != nil {
			return err
		}
		if present, err = o.firewalldQuery(ctx, l.offline, l.permanent, zone, entry); err != nil || present {
			return errors.Join(err, fmt.Errorf("federation: firewalld still lists %s in zone %s", entry, zone))
		}
	}
	return nil
}

// readMarker reads a marker file: present reports that it exists, also when
// it is empty.
func (o *OSFederationLinkOperations) readMarker(path string) (string, bool, error) {
	raw, err := os.ReadFile(o.hostPath(path))
	if errors.Is(err, os.ErrNotExist) {
		return "", false, nil
	}
	return strings.TrimSpace(string(raw)), err == nil, err
}

func (o *OSFederationLinkOperations) removeMarker(path string) error {
	if err := os.Remove(o.hostPath(path)); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}

// openRelayHostFirewall admits the joined core's network to the Cloud relay's
// address and port in ufw and firewalld, as the StackKits Cloud table and the
// link's own relay chain do: ufw's "deny incoming" drops a container's
// connection to the host as well. An earlier admission of the link that no
// longer fits is replaced; one that fits stays. A rule of the owner that
// already admits the same is left alone and not recorded.
func (o *OSFederationLinkOperations) openRelayHostFirewall(ctx context.Context, descriptor federationdataplane.Descriptor) (hostFirewallChange, error) {
	var change hostFirewallChange
	if descriptor.Role != federationdataplane.RoleCloud {
		return change, nil
	}
	address, port := descriptor.Listen.Addr().String(), strconv.Itoa(int(descriptor.Listen.Port()))
	body := "allow in on " + descriptor.Ingress + " to " + address + " port " + port + " proto tcp"
	rule := body + " comment " + relayFirewallComment
	if err := o.deleteUfwRules(ctx, relayFirewallComment, rule); err != nil {
		return change, err
	}
	active, err := o.ufwActive(ctx)
	if err != nil {
		return change, err
	}
	if active {
		added, err := o.ufwAdded(ctx)
		if err != nil {
			return change, err
		}
		if !slices.Contains(ufwRulesWithComment(added, relayFirewallComment), rule) && !ufwHoldsRule(added, body) {
			if _, err := o.run(ctx, nil, "ufw", strings.Fields(rule)...); err != nil {
				return change, err
			}
			change.ufw = append(change.ufw, rule)
			if added, err = o.ufwAdded(ctx); err != nil || !slices.Contains(ufwRulesWithComment(added, relayFirewallComment), rule) {
				return change, errors.Join(err, errors.New("federation: ufw does not list the relay's rule"))
			}
		}
	}
	running, _, err := o.firewalldRunning(ctx)
	if err != nil || !running {
		return change, errors.Join(err, o.closeRelayFirewalldUnless(ctx, ""))
	}
	zone, err := o.run(ctx, nil, "firewall-cmd", "--get-zone-of-interface="+descriptor.Ingress)
	name := strings.TrimSpace(string(zone))
	if err != nil {
		name, err = o.firewalldDefaultZone(ctx)
	}
	if err != nil {
		return change, err
	}
	if !validFirewalldZone(name) {
		return change, fmt.Errorf("federation: firewalld names no zone for %s", descriptor.Ingress)
	}
	subnet, err := o.coreSubnet(ctx)
	if err != nil {
		return change, err
	}
	entry := `rich-rule=rule family="ipv4" source address="` + subnet.String() + `" destination address="` + address + `" port port="` + port + `" protocol="tcp" accept`
	marker := name + "\n" + entry
	if err := o.closeRelayFirewalldUnless(ctx, marker); err != nil {
		return change, err
	}
	_, present, err := o.readMarker(relayFirewalldMarker)
	if err != nil {
		return change, err
	}
	if !present {
		runtimeOpen, permanentOpen, err := o.firewalldLayers(ctx, name, entry)
		if err != nil {
			return change, err
		}
		if runtimeOpen || permanentOpen {
			if !runtimeOpen {
				return change, o.firewalldAdd(ctx, false, name, entry)
			}
			return change, nil
		}
		if err := o.writeHostFile(ctx, relayFirewalldMarker, []byte(marker+"\n"), "root:root", 0o600); err != nil {
			return change, err
		}
	}
	opened, err := o.firewalldEnsure(ctx, name, entry)
	if opened || !present {
		change.firewalld = relayFirewalldMarker
	}
	return change, err
}

// coreSubnet is the IPv4 subnet of the joined core's network, the only source
// the relay serves on the Cloud.
func (o *OSFederationLinkOperations) coreSubnet(ctx context.Context) (netip.Prefix, error) {
	network, err := o.dockerBridgeNetwork(ctx, joinedCoreNetwork)
	if err != nil {
		return netip.Prefix{}, err
	}
	for _, config := range network.IPAM.Config {
		if subnet, err := netip.ParsePrefix(config.Subnet); err == nil && subnet.Addr().Is4() {
			return subnet.Masked(), nil
		}
	}
	return netip.Prefix{}, fmt.Errorf("%w: the joined core's network has no IPv4 subnet", ErrLinkDockerGateway)
}

// closeRelayHostFirewall takes back what openRelayHostFirewall added.
func (o *OSFederationLinkOperations) closeRelayHostFirewall(ctx context.Context) error {
	if err := o.deleteUfwRules(ctx, relayFirewallComment, ""); err != nil {
		return err
	}
	return o.closeRelayFirewalld(ctx)
}

func (o *OSFederationLinkOperations) closeRelayFirewalld(ctx context.Context) error {
	return o.closeRelayFirewalldUnless(ctx, "")
}

// closeRelayFirewalldUnless removes the recorded relay rule unless the marker
// records keep. A marker without a zone and a rule is an error.
func (o *OSFederationLinkOperations) closeRelayFirewalldUnless(ctx context.Context, keep string) error {
	recorded, present, err := o.readMarker(relayFirewalldMarker)
	if err != nil || !present || (keep != "" && recorded == keep) {
		return err
	}
	zone, entry, _ := strings.Cut(recorded, "\n")
	if !validFirewalldZone(zone) || !strings.HasPrefix(entry, "rich-rule=rule ") {
		return fmt.Errorf("federation: the firewalld marker %s names no zone and rule; remove the relay's rule by hand and delete the marker", relayFirewalldMarker)
	}
	if err := o.firewalldRemove(ctx, zone, entry); err != nil {
		return err
	}
	return o.removeMarker(relayFirewalldMarker)
}
