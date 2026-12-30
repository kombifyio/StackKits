package ownappfirewall

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
)

// An application without outbound Internet, published ports or an allowlist
// stays on an internal Docker network. That network has no way out, but the
// host has an address on its bridge, and the host firewall trusts container
// bridges: without the rules below a container reaches everything that listens
// on all addresses of the host, such as its ssh server.
//
// The rules only take something away, need no fact of the host and carry no
// grant, so they are not part of a review or a receipt. Docker starts these
// containers itself, so no watcher owns their lifetime; a systemd unit loads
// the rules before every start of Docker instead.

// HostRefusal means that the host cannot keep its ports closed to an
// application, so nothing was started.
type HostRefusal struct{ Err error }

// HostRefusalCode is the reason code of a HostRefusal.
const HostRefusalCode = "host_protection_unavailable"

func (e *HostRefusal) Error() string {
	return "the ports of this server cannot be closed to the application: " + e.Err.Error()
}
func (e *HostRefusal) Unwrap() error { return e.Err }

var internalBridge = regexp.MustCompile(`^br-[a-f0-9]{12}$`)

// InternalPolicy closes the host to the containers on the bridge Docker made
// for the internal network. They reach each other and answer the router and the
// readiness probe as before.
func InternalPolicy(network, bridge string) Policy {
	return Policy{Network: network, IngressOnly: true, InternalBridge: bridge}
}

const internalRules = 4

// internalScript drops every packet of the bridge that is addressed to the host
// and answers no connection of the host itself. The first chain repeats that
// before address translation, so that a published port of another container
// under a host address is refused as well.
func (p Policy) internalScript() string {
	var s strings.Builder
	from := fmt.Sprintf(" iifname %q ", p.InternalBridge)
	fmt.Fprintf(&s, "table inet %s {\n comment %q\n", Table(p.Network), Owner+":"+p.Network)
	fmt.Fprintf(&s, " chain before_nat { type filter hook prerouting priority -150; policy accept;\n%sct direction reply accept\n%sfib daddr type local drop\n }\n", from, from)
	fmt.Fprintf(&s, " chain host { type filter hook input priority -150; policy accept;\n%sct direction reply accept\n%sdrop\n }\n}\n", from, from)
	return s.String()
}

// families are the nft families the policy has a table in.
func (p Policy) families() []string {
	if p.InternalBridge != "" {
		return []string{"inet"}
	}
	return []string{"inet", "bridge"}
}

func internalRulesPath(network string) string {
	return filepath.Join(restoreRoot, Table(network)+".nft")
}

// AdmitInternal reports whether this host can protect itself, before anything
// of an application changes.
func AdmitInternal(ctx context.Context) error {
	if _, err := Run(ctx, "nft", []string{"-j", "list", "tables"}, nil); err != nil {
		return &HostRefusal{errors.New("nftables does not answer; install nftables and run stackkit as root")}
	}
	return nil
}

// ProtectInternal applies the rules of one application on an internal network,
// verifies them and keeps them across a restart of the host. Repeating it
// replaces the rules in one step and touches no container.
func ProtectInternal(ctx context.Context, network, bridge string) error {
	if !internalBridge.MatchString(bridge) {
		return &HostRefusal{errors.New("the network has no bridge of its own")}
	}
	if info, err := os.Stat(filepath.Join("/sys/class/net", bridge, "bridge")); err != nil || !info.IsDir() {
		return &HostRefusal{errors.New("its bridge is not in the network of this host; rootless and remote Docker are unsupported")}
	}
	g := &Guard{Policy: InternalPolicy(network, bridge), run: Run}
	if _, err := g.Apply(ctx); err != nil {
		return &HostRefusal{err}
	}
	if err := g.keepInternal(ctx); err != nil {
		return &HostRefusal{fmt.Errorf("the rules would not survive a restart: %w", err)}
	}
	return nil
}

// VerifyInternal reports whether the kernel holds the rules ProtectInternal
// applied for this bridge. It changes nothing.
func VerifyInternal(ctx context.Context, network, bridge string) error {
	kept, err := os.ReadFile(internalRulesPath(network))
	if err != nil {
		return errors.New("the ports of this server were never closed to the application")
	}
	live, err := listInternal(ctx, network)
	if err != nil || !bytes.Equal(kept, internalRulesFile(network, live)) || !bytes.Contains(live, []byte(`"`+bridge+`"`)) {
		return errors.New("the rules that close the ports of this server to the application are missing or changed")
	}
	return nil
}

func listInternal(ctx context.Context, network string) ([]byte, error) {
	return Run(ctx, "nft", []string{"list", "table", "inet", Table(network)}, nil)
}

// internalRulesFile replaces the table in one transaction, whether it exists or
// not. The listing is the form in which nft reads its own rules back.
func internalRulesFile(network string, listing []byte) []byte {
	table := "table inet " + Table(network)
	return append([]byte(table+"\ndelete "+table+"\n"), listing...)
}

// keepInternal writes the verified rules for the next boot. A host without
// systemd keeps them until it restarts; the next Apply installs them again.
func (g *Guard) keepInternal(ctx context.Context) error {
	network := g.Policy.Network
	listing, err := listInternal(ctx, network)
	if err != nil {
		return err
	}
	if err = ensureTrustedDir(restoreRoot, true); err != nil {
		return err
	}
	if err = replaceFile(restoreRoot, internalRulesPath(network), internalRulesFile(network, listing), 0o600); err != nil {
		return err
	}
	if _, err = os.Stat(systemdRunning); err != nil {
		return nil
	}
	nft, err := exec.LookPath("nft")
	if err != nil {
		return err
	}
	unit, err := InternalUnitFile(network, nft)
	if err != nil {
		return err
	}
	if err = ensureTrustedDir(unitRoot, false); err != nil {
		return err
	}
	if err = replaceFile(unitRoot, restoreUnitPath(network), []byte(unit), 0o644); err != nil {
		return err
	}
	if err = ensureTrustedDir(nftablesDropIns(), false); err != nil {
		return err
	}
	if err = replaceFile(nftablesDropIns(), internalDropInPath(network), []byte(internalDropInFile(network, nft)), 0o644); err != nil {
		return err
	}
	for _, arguments := range [][]string{{"daemon-reload"}, {"enable", RestoreUnit(network)}} {
		if _, err = runSystem(ctx, "systemctl", arguments, nil); err != nil {
			return errors.New("the unit that loads them before Docker is not enabled")
		}
	}
	return nil
}

// InternalUnitFile renders the unit that loads the rules before Docker starts
// the container again, and after nftables.service, whose start clears every
// rule of the host. It stays inactive, so each of the two pulls it in anew.
func InternalUnitFile(network, nft string) (string, error) {
	if !isValidUnitExecutable(nft) || filepath.Clean(nft) != nft {
		return "", errors.New("own firewall: the unit requires a plain absolute nft path")
	}
	return "[Unit]\n" +
		"Description=StackKits own application host protection (" + Table(network) + ")\n" +
		"RequiresMountsFor=" + restoreRoot + "\n" +
		"After=nftables.service\n" +
		"Before=docker.service\n\n" +
		"[Service]\n" +
		"Type=oneshot\n" +
		"ExecStart=" + nft + " -f " + internalRulesPath(network) + "\n\n" +
		"[Install]\n" +
		"WantedBy=docker.service nftables.service\n", nil
}

// nftablesDropIns holds what StackKits adds to nftables.service. A reload or a
// stop of that service clears every rule of the host and starts no unit, so the
// service itself loads the rules of an application again.
func nftablesDropIns() string { return filepath.Join(unitRoot, "nftables.service.d") }

func internalDropInPath(network string) string {
	return filepath.Join(nftablesDropIns(), Table(network)+".conf")
}

// internalDropInFile never fails nftables.service: a rules file that is gone or
// refused leaves the host as the service made it, and drift names it.
func internalDropInFile(network, nft string) string {
	load := "=-" + nft + " -f " + internalRulesPath(network) + "\n"
	return "[Service]\nExecReload" + load + "ExecStopPost" + load
}

// ReleaseInternal removes what ProtectInternal left for a network that is gone.
// It does nothing for an application that never had the rules.
func ReleaseInternal(ctx context.Context, network string) error {
	if _, err := os.Lstat(internalRulesPath(network)); errors.Is(err, os.ErrNotExist) && AdmitInternal(ctx) != nil {
		return nil
	}
	if err := removeFile(internalDropInPath(network)); err != nil {
		return err
	}
	_ = os.Remove(nftablesDropIns()) // only once it is empty
	if _, err := os.Lstat(restoreUnitPath(network)); err == nil {
		if err = disableRestore(ctx, network, true); err != nil {
			return err
		}
	}
	if err := (&Guard{Policy: Policy{Network: network}, run: Run}).Remove(ctx); err != nil {
		return err
	}
	return removeFile(internalRulesPath(network))
}

// replaceFile is writeAtomic for a file that often stays the same.
func replaceFile(root, path string, content []byte, mode os.FileMode) error {
	if current, err := os.ReadFile(path); err == nil && bytes.Equal(current, content) {
		return nil
	}
	return writeAtomic(root, path, content, mode)
}
