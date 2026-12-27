package nativehost

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"time"

	"github.com/kombifyio/stackkits/internal/federationdataplane"
	"github.com/kombifyio/stackkits/internal/hostsecurity"
)

func (o *OSFederationLinkOperations) startDataplane(ctx context.Context, descriptor federationdataplane.Descriptor) error {
	if _, err := o.run(ctx, nil, "systemctl", "restart", federationDataplaneUnit); err != nil {
		return fmt.Errorf("%w (%v)", ErrLinkDataplaneDown, err)
	}
	return o.waitDataplaneAccepts(ctx, descriptor)
}

// ensureDataplaneAccount creates the relay's account: no login, no home, no
// group but its own.
func (o *OSFederationLinkOperations) ensureDataplaneAccount(ctx context.Context) error {
	if raw, err := o.run(ctx, nil, "id", "-u", federationDataplaneUser); err == nil {
		if uid, parseErr := strconv.Atoi(strings.TrimSpace(string(raw))); parseErr != nil || uid <= 0 {
			return fmt.Errorf("federation: the account %s is not an unprivileged account", federationDataplaneUser)
		}
		return nil
	}
	if _, err := o.run(ctx, nil, "useradd", "--system", "--user-group", "--no-create-home", "--home-dir", "/nonexistent", "--shell", "/usr/sbin/nologin", federationDataplaneUser); err != nil {
		return fmt.Errorf("federation: create the relay's account: %w", err)
	}
	return nil
}

// writeHostFile replaces a fixed host file atomically, with its owner and mode
// set before it appears.
func (o *OSFederationLinkOperations) writeHostFile(ctx context.Context, path string, content []byte, owner string, mode os.FileMode) error {
	target := o.hostPath(path)
	directory := filepath.Dir(target)
	if err := os.MkdirAll(directory, 0o755); err != nil { //nolint:gosec // /etc/stackkit and the program directory are world-readable
		return err
	}
	temporary, err := os.CreateTemp(directory, ".stackkit-dataplane-*")
	if err != nil {
		return err
	}
	defer func() { _ = os.Remove(temporary.Name()) }()
	if _, err = temporary.Write(content); err == nil {
		err = temporary.Sync()
	}
	if closeErr := temporary.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return err
	}
	if _, err := o.run(ctx, nil, "chown", owner, temporary.Name()); err != nil {
		return err
	}
	if err := os.Chmod(temporary.Name(), mode); err != nil {
		return err
	}
	return os.Rename(temporary.Name(), target)
}

// unitState is systemd's state of a unit; a unit it does not know is inactive,
// a crashed one it will start again is activating.
func (o *OSFederationLinkOperations) unitState(ctx context.Context, unit string) (string, error) {
	raw, err := o.run(ctx, nil, "systemctl", "show", "-p", "ActiveState", "--value", unit)
	if errors.Is(err, exec.ErrNotFound) {
		return "inactive", nil
	}
	return strings.TrimSpace(string(raw)), err
}

func unitStopped(state string) bool { return state == "inactive" || state == "failed" }

// provesDataplaneListener requires that the relay's own process holds the
// relay's address: another process there would also accept a connection.
func (o *OSFederationLinkOperations) provesDataplaneListener(ctx context.Context, descriptor federationdataplane.Descriptor) error {
	raw, err := o.run(ctx, nil, "systemctl", "show", "-p", "MainPID", "--value", federationDataplaneUnit)
	if err != nil {
		return err
	}
	pid, _ := strconv.Atoi(strings.TrimSpace(string(raw)))
	sockets, err := o.run(ctx, nil, "ss", "-H", "-l", "-n", "-t", "-p", "sport", "=", ":"+strconv.Itoa(int(descriptor.Listen.Port())))
	if err != nil {
		return err
	}
	if !federationdataplane.ListenerOwnedBy(string(sockets), descriptor.Listen, pid) {
		return errors.New("its address is not held by the relay")
	}
	return nil
}

// waitDataplaneAccepts waits until the relay itself takes a connection on its
// address: a started service has not bound yet.
func (o *OSFederationLinkOperations) waitDataplaneAccepts(ctx context.Context, descriptor federationdataplane.Descriptor) error {
	wait, cancel := context.WithTimeout(ctx, dataplaneStartWait)
	defer cancel()
	for {
		err := o.provesDataplaneListener(wait, descriptor)
		if err == nil {
			var connection net.Conn
			if connection, err = o.dialRelay(wait, descriptor.Listen.String()); err == nil {
				return connection.Close()
			}
		}
		select {
		case <-wait.Done():
			if ctx.Err() != nil {
				return ctx.Err()
			}
			return fmt.Errorf("%w (%v)", ErrLinkDataplaneDown, err)
		case <-time.After(200 * time.Millisecond):
		}
	}
}

func (o *OSFederationLinkOperations) dialRelay(ctx context.Context, address string) (net.Conn, error) {
	if o.dial != nil {
		return o.dial(ctx, address)
	}
	return (&net.Dialer{Timeout: 5 * time.Second}).DialContext(ctx, "tcp4", address)
}

// admitRelay opens this node's firewall for the relay, before it starts. On
// Home the link's interface reaches the service port on the tunnel address
// through the StackKits Home firewall, which drops what it does not name; a
// baseline repair that installs the firewall later reads the same descriptor
// (hostsecurity), so the order of the two owners does not matter. On the Cloud
// the joined core's network reaches the relay's address: the relay chain of the
// link's own table drops everyone else, also when the host firewall is not
// loaded, and the host firewall's delegated chain admits it.
func (o *OSFederationLinkOperations) admitRelay(ctx context.Context, record federationLinkCustody, descriptor federationdataplane.Descriptor) error {
	if record.SiteKind == "home" {
		if err := o.homeFirewall(ctx, descriptor.Link, descriptor.Listen.Addr().String()); err != nil {
			return fmt.Errorf("federation: admit the inter-site link in the Home firewall: %w", err)
		}
		return nil
	}
	if err := o.nft(ctx, append(replaceNFTChain(descriptor.Link, linkRelayChain, inputHook), nftRules(descriptor.Link, linkRelayChain, relayGuardRules(descriptor))...)); err != nil {
		return fmt.Errorf("federation: guard the relay's address: %w", err)
	}
	if err := o.setCloudRelayAdmission(ctx, relayGuardRules(descriptor)[:1]); err != nil {
		return err
	}
	change, err := o.openRelayHostFirewall(ctx, descriptor)
	if err != nil {
		cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
		defer cancel()
		return errors.Join(err, change.undo(cleanup, o))
	}
	return nil
}

// relayGuardRules admit the joined core's network to the relay's address and
// drop every other source of its port but this host itself.
func relayGuardRules(descriptor federationdataplane.Descriptor) [][]any {
	match := func(op string, left, right any) any {
		return map[string]any{"match": map[string]any{"op": op, "left": left, "right": right}}
	}
	ingress := map[string]any{"meta": map[string]any{"key": "iifname"}}
	payload := func(protocol string) any {
		return map[string]any{"payload": map[string]any{"protocol": protocol, "field": map[string]string{"ip": "daddr", "tcp": "dport"}[protocol]}}
	}
	port := match("==", payload("tcp"), int(descriptor.Listen.Port()))
	return [][]any{
		{match("==", ingress, descriptor.Ingress), match("==", payload("ip"), descriptor.Listen.Addr().String()), port, map[string]any{"accept": nil}},
		{match("!=", ingress, "lo"), port, map[string]any{"drop": nil}},
	}
}

var inputHook = map[string]any{"type": "filter", "hook": "input", "prio": 0, "policy": "accept"}

// replaceNFTChain creates the chain when it is missing and empties it.
func replaceNFTChain(table, chain string, hook map[string]any) []map[string]any {
	body := map[string]any{"family": "inet", "table": table, "name": chain}
	flush := maps.Clone(body)
	maps.Copy(body, hook)
	return []map[string]any{{"add": map[string]any{"chain": body}}, {"flush": map[string]any{"chain": flush}}}
}

func nftRules(table, chain string, rules [][]any) []map[string]any {
	commands := make([]map[string]any, 0, len(rules))
	for _, expr := range rules {
		commands = append(commands, map[string]any{"add": map[string]any{"rule": map[string]any{"family": "inet", "table": table, "chain": chain, "expr": expr}}})
	}
	return commands
}

func (o *OSFederationLinkOperations) nft(ctx context.Context, commands []map[string]any) error {
	raw, err := json.Marshal(map[string]any{"nftables": commands})
	if err != nil {
		return err
	}
	_, err = o.run(ctx, raw, "nft", "-j", "-f", "-")
	return err
}

// setCloudRelayAdmission fills or, without rules, empties the chain the Cloud
// host firewall delegates to the link. The firewall's boot unit loads that
// chain empty, so after a restart only a link that comes back fills it again.
// Without the firewall there is nothing to open.
func (o *OSFederationLinkOperations) setCloudRelayAdmission(ctx context.Context, rules [][]any) error {
	loaded, err := o.nftTableExists(ctx, cloudHostSecurityTable)
	if err != nil || !loaded {
		return err
	}
	if err := o.nft(ctx, append(replaceNFTChain(cloudHostSecurityTable, cloudHostSecurityRelayChain, nil), nftRules(cloudHostSecurityTable, cloudHostSecurityRelayChain, rules)...)); err != nil {
		return fmt.Errorf("federation: set the relay's rule in the Cloud host firewall: %w", err)
	}
	return nil
}

// verifyRelayChain reads the relay chain back: exactly the rules admitRelay
// wrote, on the input hook.
func (o *OSFederationLinkOperations) verifyRelayChain(ctx context.Context, descriptor federationdataplane.Descriptor) error {
	raw, err := o.run(ctx, nil, "nft", "-j", "list", "chain", "inet", descriptor.Link, linkRelayChain)
	if err != nil {
		return err
	}
	var live struct {
		Objects []map[string]map[string]any `json:"nftables"`
	}
	if err := json.Unmarshal(raw, &live); err != nil {
		return err
	}
	var rules []any
	hooked := false
	for _, entry := range live.Objects {
		if chain := entry["chain"]; chain != nil {
			hooked = chain["hook"] == inputHook["hook"] && chain["policy"] == inputHook["policy"]
		}
		if rule := entry["rule"]; rule != nil {
			rules = append(rules, rule["expr"])
		}
	}
	var want []any
	normalized, _ := json.Marshal(relayGuardRules(descriptor))
	_ = json.Unmarshal(normalized, &want)
	if !hooked || !reflect.DeepEqual(rules, want) {
		return errors.New("the relay's firewall rules differ")
	}
	return nil
}

func (o *OSFederationLinkOperations) homeFirewall(ctx context.Context, link, address string) error {
	if o.setHomeFirewall != nil {
		return o.setHomeFirewall(ctx, link, address)
	}
	_, err := hostsecurity.Engine{Host: hostsecurity.LocalHost{}}.SetInterSiteLink(ctx, link, address)
	return err
}
