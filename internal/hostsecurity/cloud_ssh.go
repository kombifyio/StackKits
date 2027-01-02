package hostsecurity

import (
	"context"
	"errors"
	"fmt"
	"net/netip"
	"os"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/kombifyio/stackkits/internal/federationdataplane"
)

var (
	sshHolderPattern = regexp.MustCompile(`\("([^"]+)",pid=(\d+),`)
	// sharedAddresses are those of carrier networks and VPNs such as Tailscale.
	sharedAddresses = netip.MustParsePrefix("100.64.0.0/10")
)

// CloudSSHListenersArgs and CloudSSHSocketsArgs are the two looks
// CloudSSHListeners takes.
func CloudSSHListenersArgs() []string {
	return []string{"ss", "-H", "-l", "-t", "-n", "-p"}
}

func CloudSSHSocketsArgs() []string {
	return []string{"systemctl", "show", "--property=ActiveState,Listen", "ssh.socket", "sshd.socket"}
}

// ErrNoSSHSeen: the listeners could be read, and none of them is one of SSH.
var ErrNoSSHSeen = errors.New("no SSH service is running")

// CloudSSHListeners are the addresses on which an sshd of this server takes
// sign-ins now, whoever started it, or systemd on its behalf. It fails when any
// part of them cannot be read, and with ErrNoSSHSeen when there are none.
func CloudSSHListeners(look func(args []string) (string, error)) ([]netip.AddrPort, error) {
	open, err := look(CloudSSHListenersArgs())
	if err != nil {
		return nil, err
	}
	units, err := look(CloudSSHSocketsArgs())
	if err != nil {
		return nil, err
	}
	var sockets []netip.AddrPort
	for _, unit := range strings.Split(units, "\n\n") {
		lines := strings.Split(unit, "\n")
		if !slices.Contains(lines, "ActiveState=active") {
			continue
		}
		for _, line := range lines {
			if address, stream := strings.CutSuffix(strings.TrimPrefix(line, "Listen="), " (Stream)"); stream {
				parsed := parseSSHListener(address)
				if len(parsed) == 0 {
					return nil, fmt.Errorf("the address %q of an SSH socket could not be read", address)
				}
				sockets = append(sockets, parsed...)
			}
		}
	}
	var listeners []netip.AddrPort
	for _, line := range strings.Split(open, "\n") {
		fields := strings.Fields(line)
		if len(fields) < 5 {
			continue
		}
		addresses := parseSSHListener(fields[3])
		for _, holder := range sshHolderPattern.FindAllStringSubmatch(line, -1) {
			socket := holder[2] == "1" && slices.ContainsFunc(addresses, func(address netip.AddrPort) bool {
				return slices.Contains(sockets, address)
			})
			daemon := false
			if !socket && holder[1] == sshdBinary {
				if daemon, err = isHostSSHDaemon(holder[2]); err != nil {
					return nil, err
				}
			}
			if (socket || daemon) && len(addresses) == 0 {
				return nil, fmt.Errorf("the address %q of SSH could not be read", fields[3])
			}
			if socket || daemon {
				listeners = append(listeners, addresses...)
			}
		}
	}
	// systemd closes the old port of a socket when it reads another one for it,
	// and opens that one only when the socket is restarted.
	for _, socket := range sockets {
		if !slices.Contains(listeners, socket) {
			return nil, fmt.Errorf("the SSH socket is set up for %s, but does not listen there; restart it", socket)
		}
	}
	if len(listeners) == 0 {
		return nil, ErrNoSSHSeen
	}
	return listeners, nil
}

// CloudSSHSettled reports whether sshd listens where its configuration says, so
// that reading it again moves nothing. configured are the listenaddress values
// of sshd -T. An address the server does not have yet, or a family it does not
// use, is no difference as long as the port is seen on another one. Nobody signs
// in from outside on localhost, so those addresses do not count.
func CloudSSHSettled(listeners []netip.AddrPort, configured []string) bool {
	var wanted []netip.AddrPort
	for _, value := range configured {
		address, _, _ := strings.Cut(value, " ") // "rdomain name" may follow
		parsed := parseSSHListener(address)
		if len(parsed) == 0 {
			return false
		}
		wanted = append(wanted, parsed...)
	}
	if len(wanted) == 0 {
		return false
	}
	local := func(address netip.AddrPort) bool { return address.Addr().IsLoopback() }
	listeners, wanted = slices.DeleteFunc(slices.Clone(listeners), local), slices.DeleteFunc(wanted, local)
	stays := func(listener netip.AddrPort) bool {
		return slices.ContainsFunc(wanted, func(want netip.AddrPort) bool {
			return want == listener || want.Port() == listener.Port() && want.Addr().IsUnspecified() && want.Addr().Is4() == listener.Addr().Is4()
		})
	}
	return !slices.ContainsFunc(listeners, func(listener netip.AddrPort) bool { return !stays(listener) }) &&
		!slices.ContainsFunc(wanted, func(want netip.AddrPort) bool {
			return !slices.ContainsFunc(listeners, func(listener netip.AddrPort) bool { return listener.Port() == want.Port() })
		})
}

// CloudSSHRule is the rule of the Cloud firewall that admits exactly this
// listener. It is empty where there is none: IPv4 port 22 is admitted by the
// base rule, which sits after the line that closes IPv6, so an IPv6 listener
// on port 22 needs its own rule in front of that line. An address only this
// server or a private network reaches is not opened, and an earlier rule keeps
// the port of the relay between two sites for that relay. The unspecified
// address of a family stands for every address of that family.
func CloudSSHRule(listener netip.AddrPort) string {
	address, family, number := listener.Addr(), "ip", "4"
	if listener.Port() == federationdataplane.ServicePort || address.IsLoopback() || address.IsPrivate() || address.IsLinkLocalUnicast() || sharedAddresses.Contains(address) || (listener.Port() == 22 && address.Is4()) {
		return ""
	}
	if !address.Is4() {
		family, number = "ip6", "6"
	}
	match := family + " daddr " + address.String()
	if address.IsUnspecified() {
		match = "meta nfproto ipv" + number
	}
	return match + " tcp dport " + strconv.Itoa(int(listener.Port())) + " accept"
}

// cloudSSHRules are the rules a Cloud server needs for SSH beyond the IPv4
// port 22 base rule. every is false when one of them gets none.
func (o *observation) cloudSSHRules(ctx context.Context) (rules []string, every, settled bool, err error) {
	listeners, settled, err := o.sshListeners(ctx)
	if err != nil {
		return nil, false, false, err
	}
	every = true
	for _, listener := range listeners {
		if listener.Addr().IsLoopback() || (listener.Port() == 22 && listener.Addr().Is4()) {
			continue
		}
		rule := CloudSSHRule(listener)
		rules, every = append(rules, rule), every && rule != ""
	}
	return rules, every, settled, nil
}

// sshListeners are the addresses sshd listens on now. settled is false when it
// is set up for other ones.
func (o *observation) sshListeners(ctx context.Context) (listeners []netip.AddrPort, settled bool, err error) {
	settings, failure := o.sshdEffective(ctx)
	if settings == nil {
		return nil, false, errors.New(failure)
	}
	listeners, err = CloudSSHListeners(func(args []string) (string, error) {
		output, err := o.engine.run(ctx, args[0], args[1:]...)
		if err == nil && output.ExitCode != 0 {
			err = errors.New(strings.TrimSpace(fmt.Sprintf("%s ended with %d %s", args[0], output.ExitCode, boundedText(output.Stderr))))
		}
		return output.Stdout, err
	})
	return listeners, CloudSSHSettled(listeners, settings.values["listenaddress"]), err
}

// parseSSHListener reads an address as ss and systemd print it. "*" stands
// for both families.
func parseSSHListener(value string) []netip.AddrPort {
	index := strings.LastIndex(value, ":")
	host, number := value[:max(index, 0)], value[index+1:]
	port, err := strconv.ParseUint(number, 10, 16)
	if err != nil || port == 0 {
		return nil
	}
	if host == "*" {
		return []netip.AddrPort{netip.AddrPortFrom(netip.IPv4Unspecified(), uint16(port)), netip.AddrPortFrom(netip.IPv6Unspecified(), uint16(port))}
	}
	host, _, _ = strings.Cut(strings.Trim(host, "[]"), "%")
	address, err := netip.ParseAddr(host)
	if err != nil {
		return nil
	}
	return []netip.AddrPort{netip.AddrPortFrom(address.Unmap(), uint16(port))}
}

// isHostSSHDaemon tells an sshd of this server from a program that only
// carries its name, one inside a container, and the process of a signed-in
// person, which holds the ports that person forwards.
func isHostSSHDaemon(pid string) (bool, error) {
	info, err := os.Stat("/proc/" + pid)
	if err != nil {
		return false, fmt.Errorf("a process with an SSH port could not be read: %w", err)
	}
	here, hereErr := os.Readlink("/proc/1/ns/pid")
	there, thereErr := os.Readlink("/proc/" + pid + "/ns/pid")
	title, titleErr := os.ReadFile("/proc/" + pid + "/cmdline") // #nosec G304 -- pid holds digits only.
	if err := errors.Join(hereErr, thereErr, titleErr); err != nil {
		return false, fmt.Errorf("a process with an SSH port could not be read: %w", err)
	}
	owner, ok := processOwner(info)
	if !ok || len(title) == 0 {
		return false, errors.New("a process with an SSH port could not be read")
	}
	return owner == 0 && here == there &&
		(!strings.HasPrefix(string(title), "sshd: ") || strings.Contains(string(title), " [listener]")), nil
}

// cloudSSHPort compares the SSH ports with the Cloud firewall in force.
func (o *observation) cloudSSHPort(ctx context.Context, c Control, observed string, configured []int) Control {
	const closed = "the Cloud firewall in force does not admit ssh on every address and port it listens on"
	rules, every, settled, err := o.cloudSSHRules(ctx)
	switch {
	case errors.Is(err, ErrNoSSHSeen) && slices.Equal(configured, []int{22}):
		return o.finish(c, StateCompliant, observed+"; no SSH is listening now", "")
	case errors.Is(err, ErrNoSSHSeen):
		return o.unknown(c, "no SSH is listening now, so its ports cannot be compared with the Cloud firewall")
	case err != nil:
		return o.unknown(c, "the addresses and ports ssh listens on could not be read: "+err.Error())
	case !every:
		return o.finish(c, StateDrifted, observed, closed)
	case !settled:
		return o.finish(c, StateDrifted, observed, "ssh listens on other addresses or ports than sshd is set up for, so the next reload of ssh moves it")
	case len(rules) > 0:
		table, err := o.engine.run(ctx, "nft", "list", "table", "inet", CloudFirewallTable)
		if err != nil || table.ExitCode != 0 && !strings.Contains(table.Stderr, "No such file or directory") {
			return o.unknown(c, "the Cloud firewall in force could not be read")
		}
		if slices.ContainsFunc(rules, func(rule string) bool { return !strings.Contains(table.Stdout, "\t"+rule+"\n") }) {
			return o.finish(c, StateDrifted, observed, closed)
		}
	}
	return o.finish(c, StateCompliant, observed+"; admitted by the Cloud ruleset", "")
}
