package hostsecurity

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/netip"
	"os"
	"strings"
)

// --- firewall ----------------------------------------------------------------

const (
	firewallUnitName = "stackkit-host-firewall.service"
	firewallUnitPath = "/etc/systemd/system/" + firewallUnitName
)

// firewallPolicyFor builds the home policy from the observed management path.
func (r *repairer) firewallPolicyFor(ctx context.Context) FirewallPolicy {
	policy := FirewallPolicy{
		SSHPorts: r.path.SSHPorts, Peers: r.path.peers, ManagementSources: r.path.sources,
		// Every home site confines the connector bridge, whether or not a
		// connector runs yet: the rule exists before the first relay does.
		RemoteConnectorIsolation:          true,
		RemoteConnectorStrictDestinations: true,
	}
	policy.InterSiteLink, policy.InterSiteAddress = r.engine.interSiteLink()
	// Kept while the sign-in connector's bridge exists, also when the record
	// that named it is lost.
	_, bridgeErr := r.engine.Host.ReadFile("/sys/class/net/" + SignInConnectorBridge + "/ifindex")
	policy.SignInConnectorIsolation = bridgeErr == nil
	if record := r.obs.recordedFirewall(); record != nil {
		policy.SignInConnectorIsolation = policy.SignInConnectorIsolation || record.Policy.SignInConnectorIsolation
		policy.Containers = record.Policy.Containers
		// Add-on public ports stay until the add-on clears them.
		policy.AddOnPublicTCP, policy.AddOnPublicUDP = record.Policy.AddOnPublicTCP, record.Policy.AddOnPublicUDP
	}
	if r.options.DeclaredListeners != nil {
		policy.DeclaredOnly = true
		for _, listener := range r.options.DeclaredListeners {
			switch listener.Transport {
			case "tcp":
				policy.DeclaredTCP = append(policy.DeclaredTCP, listener.Port)
			case "udp":
				policy.DeclaredUDP = append(policy.DeclaredUDP, listener.Port)
			}
		}
	}
	if r.path.SSHInstalled {
		if only, _ := r.obs.sshAcceptsOnlyKeys(ctx); only {
			policy.SSHFromAnywhere = true
		}
	}
	return policy.normalized()
}

// admitsManagementPath is the guard every firewall change passes before it is
// made: the policy must still admit every ssh session in use and every
// configured management network on every sshd port.
func admitsManagementPath(policy FirewallPolicy, path ManagementPath) error {
	probe := func(source netip.Addr, port int) bool {
		return policy.Admits(Packet{Source: source, Interface: "eth0", Protocol: "tcp", Port: port, SourcePort: 50000})
	}
	for _, port := range policy.SSHPorts {
		for _, peer := range path.allPeers {
			if !probe(peer, port) {
				return fmt.Errorf("the policy would cut the ssh session from %s on port %d", peer, port)
			}
		}
		for _, source := range path.sources {
			if !probe(source.Addr(), port) {
				return fmt.Errorf("the policy would cut the management network %s on port %d", source, port)
			}
		}
	}
	return nil
}

func (r *repairer) repairFirewall(ctx context.Context) error {
	if r.apply {
		unlock, err := r.engine.lockFirewall()
		if err != nil {
			return err
		}
		defer unlock()
	}
	if r.needsInitialHomePolicy() {
		// Check under the firewall lock. Preserve concurrent, corrupt and
		// unreadable records for investigation.
		if _, err := r.engine.Host.ReadFile(HomeFirewallPolicyPath); !errors.Is(err, os.ErrNotExist) {
			return blocked("the first Home firewall requires an absent policy record")
		}
	}
	if r.options.SiteKind != SiteHome {
		return blocked("the firewall is restored automatically for home sites only; a Cloud site is restored by the Cloud host-security owner")
	}
	if r.path.SSHInstalled && len(r.path.SSHPorts) == 0 {
		return blocked("the sshd ports could not be read, so a firewall that keeps the ssh path open cannot be built")
	}
	policy := r.firewallPolicyFor(ctx)
	keysReason := ""
	if r.path.SSHInstalled && !policy.SSHFromAnywhere {
		_, keysReason = r.obs.sshAcceptsOnlyKeys(ctx)
	}
	if err := policy.Validate(); err != nil {
		return blocked("%s", err)
	}
	if err := admitsManagementPath(policy, r.path); err != nil {
		return blocked("%s", err)
	}
	if problem := r.firstFirewallProblem(ctx, policy); problem != "" {
		return &blockedError{code: ReasonOwnAccessNotKept, reason: ReasonOwnAccessNotKept + ": " + problem}
	}
	r.firewall = &policy
	// Say it before the firewall loads. The running session is established
	// traffic, and the next sign-in is the one a narrower rule can cut.
	r.sayWhoReachesSSH(keysReason)
	if err := r.ensurePackages(ctx, "nftables"); err != nil {
		return err
	}
	if err := r.installHomeFirewallPolicy(ctx, policy); err != nil {
		return err
	}
	return nil
}

// sayWhoReachesSSH tells the owner whom the firewall will let reach SSH, before
// it is loaded. A key-only server stays open from everywhere. Any other server
// keeps today's home path, and the sentence names that before the load.
func (r *repairer) sayWhoReachesSSH(keysReason string) {
	if !r.path.SSHInstalled || r.firewall == nil {
		return
	}
	var sentence string
	if r.firewall.SSHFromAnywhere {
		sentence = "SSH stays reachable from everywhere, because this server accepts only a key."
	} else {
		who := []string{"your home network", "your private connection (for example a VPN)"}
		if len(r.path.ManagementSources) > 0 {
			who = append(who, "the networks you named for managing this server ("+strings.Join(r.path.ManagementSources, ", ")+")")
		}
		if len(r.path.SessionPeers) > 0 {
			who = append(who, "the outside addresses that are connected right now ("+strings.Join(r.path.SessionPeers, ", ")+")")
		}
		sentence = "SSH will be reachable only from " + strings.Join(who[:len(who)-1], ", ") + " and " + who[len(who)-1] + "."
		if keysReason != "" {
			sentence += " " + keysReason + ", so SSH is not opened to the internet."
		}
	}
	r.notices = append(r.notices, sentence)
	if r.apply {
		fmt.Fprintln(os.Stderr, "kombify host security: "+sentence)
	}
	if err := r.path.listenersUnread; err != nil && !errors.Is(err, ErrNoSSHSeen) {
		note := "The ports SSH listens on could not be read, so the firewall keeps to the ones it is set up for: " + err.Error() + "."
		r.notices = append(r.notices, note)
		if r.apply {
			fmt.Fprintln(os.Stderr, "kombify host security: "+note)
		}
	}
}

// installHomeFirewallPolicy is shared by baseline repair and scoped cohort
// admission. Scoped admission never installs packages or changes host input.
func (r *repairer) installHomeFirewallPolicy(ctx context.Context, policy FirewallPolicy) error {
	staging := HomeFirewallRuleset + ".new"
	prior, priorExisted := r.priorHomeTable(ctx)
	if err := r.write(staging, []byte(policy.RenderRuleset()), 0o600); err != nil {
		return err
	}
	if r.apply {
		defer func() { _ = r.engine.Host.Remove(staging) }()
		if output, err := r.engine.run(ctx, "nft", "-c", "-f", staging); err != nil || output.ExitCode != 0 {
			return fmt.Errorf("nft rejected the ruleset: %s", boundedText(output.Stderr))
		}
	}
	if _, err := r.exec(ctx, "nft", "-f", staging); err != nil {
		return err
	}
	if !r.apply {
		return nil
	}
	live, err := r.engine.run(ctx, "nft", "list", "table", "inet", HomeFirewallTable)
	if err != nil || live.ExitCode != 0 || normalizeRuleset(live.Stdout) != normalizeRuleset(policy.Render()) {
		r.rollbackFirewall(ctx, prior, priorExisted)
		return fmt.Errorf("the live firewall table does not match the policy that was just installed; the previous firewall was restored: %s", rulesetDifference(policy.Render(), live.Stdout))
	}
	record, marshalErr := json.MarshalIndent(recordedPolicy{SchemaVersion: recordedPolicySchema, Policy: policy}, "", "  ")
	if marshalErr != nil {
		return marshalErr
	}
	if err := r.write(HomeFirewallRuleset, []byte(policy.RenderRuleset()), 0o600); err != nil {
		return err
	}
	if err := r.write(HomeFirewallPolicyPath, append(record, '\n'), 0o600); err != nil {
		return err
	}
	return r.persistFirewall(ctx)
}

// priorHomeTable captures the table this repair is about to replace, so a
// failed install can put it back.
func (r *repairer) priorHomeTable(ctx context.Context) (string, bool) {
	output, err := r.engine.run(ctx, "nft", "list", "table", "inet", HomeFirewallTable)
	if err != nil || output.ExitCode != 0 {
		return "", false
	}
	return output.Stdout, true
}

func (r *repairer) rollbackFirewall(ctx context.Context, prior string, existed bool) {
	if !existed {
		_, _ = r.engine.run(ctx, "nft", "delete", "table", "inet", HomeFirewallTable)
		return
	}
	restore := "table inet " + HomeFirewallTable + "\ndelete table inet " + HomeFirewallTable + "\n" + prior
	staging := HomeFirewallRuleset + ".restore"
	if err := r.engine.Host.WriteFile(staging, []byte(restore), 0o600); err == nil {
		_, _ = r.engine.run(ctx, "nft", "-f", staging)
		_ = r.engine.Host.Remove(staging)
	}
}

// firewallUnit loads the ruleset before the network comes up. Without
// DefaultDependencies=no the unit waits for sysinit.target, which waits for
// cloud-init and the network it has to precede: systemd then drops a unit from
// the boot or the host never finishes booting.
func (r *repairer) firewallUnit() []byte {
	nft, _ := r.engine.toolPath("nft")
	return []byte(strings.Join([]string{
		"# Managed by StackKits host security. Do not edit.",
		"[Unit]",
		"Description=StackKits host security inbound firewall",
		"DefaultDependencies=no",
		"Wants=network-pre.target",
		"Before=network-pre.target shutdown.target",
		"Before=docker.service containerd.service",
		"After=local-fs.target nftables.service",
		"Conflicts=shutdown.target",
		"",
		"[Service]",
		"Type=oneshot",
		"RemainAfterExit=yes",
		"ExecStart=" + nft + " -f " + HomeFirewallRuleset,
		"ExecStop=" + nft + " delete table inet " + HomeFirewallTable,
		"",
		"[Install]",
		"WantedBy=multi-user.target", "",
	}, "\n"))
}

// refreshFirewallUnit rewrites an existing unit that differs from the current
// one. systemd reads the new order at the next boot; nothing restarts.
func (r *repairer) refreshFirewallUnit(ctx context.Context) error {
	installed, exists := r.readPrevious(firewallUnitPath)
	if !r.apply || !exists || !r.systemdRunning() || bytes.Equal(installed, r.firewallUnit()) {
		return nil
	}
	return r.persistFirewall(ctx)
}

// persistFirewall makes the table survive a reboot with a oneshot unit that
// loads the recorded ruleset. The management path it admits was built from the
// sessions in use at repair time.
func (r *repairer) persistFirewall(ctx context.Context) error {
	if !r.systemdRunning() {
		r.changes = append(r.changes, "no systemd: the ruleset is not reloaded at boot; verification will report drift after a reboot")
		return nil
	}
	if err := r.write(firewallUnitPath, r.firewallUnit(), 0o644); err != nil {
		return err
	}
	if _, err := r.exec(ctx, "systemctl", "daemon-reload"); err != nil {
		return err
	}
	_, err := r.exec(ctx, "systemctl", "enable", firewallUnitName)
	return err
}
