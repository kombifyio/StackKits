package nativehost

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"time"
)

// installGuardAndActivate installs the guard and marks the custody active
// under one hold of the link lock, so a revocation flush runs before or after
// both, never between them. On Home it first takes the pin lock (the order of
// the revocation) and refuses a member whose pin no longer carries the bound
// key, so an Apply racing or following a revocation never re-admits the
// peer. The custody is read again under the locks: the guard takes its
// timeout from the lease in force now, and a link rebound since the
// interface was configured is refused.
func (o *OSFederationLinkOperations) installGuardAndActivate(ctx context.Context, record federationLinkCustody) error {
	return o.installLinkGuard(ctx, record, false)
}

// installLinkGuard is installGuardAndActivate, or for a restore the same guard
// for a link that must still be active: a restore never activates.
func (o *OSFederationLinkOperations) installLinkGuard(ctx context.Context, record federationLinkCustody, restoring bool) error {
	return o.withAdmittedCustody(record, func(_ linkLocalIdentity, current federationLinkCustody) error {
		if restoring && !current.Activated {
			return fmt.Errorf("%w: the link was stopped meanwhile", ErrLinkNotRestored)
		}
		if err := o.installGuard(ctx, current, time.Now()); err != nil || restoring {
			return err
		}
		return setFederationLinkActivationLocked(o.root, record.FabricRef, true)
	})
}

// withAdmittedCustody runs step on the custody read again under the pin lock
// (on Home) and the link lock: a link rebound since record was read, and on
// Home a member whose pin no longer carries the bound key, are refused.
func (o *OSFederationLinkOperations) withAdmittedCustody(record federationLinkCustody, step func(id linkLocalIdentity, current federationLinkCustody) error) error {
	if record.SiteKind == "home" {
		releasePins, err := lockLinkMemberPins(o.root)
		if err != nil {
			return err
		}
		defer releasePins()
	}
	release, err := lockFederationLink(o.root, record.FabricRef)
	if err != nil {
		return err
	}
	defer release()
	id, err := loadLinkLocalIdentity(o.root)
	if err != nil {
		return err
	}
	current, err := loadFederationLinkCustody(o.root, id, record.FabricRef)
	if err != nil {
		return err
	}
	if !sameLinkBinding(current, record) {
		return errors.New("federation: the link custody changed during apply; run apply again")
	}
	if current.SiteKind == "home" {
		if err := peerStillAdmitted(o.root, current); err != nil {
			return err
		}
	}
	return step(id, current)
}

// The guard admits only the link's one service port between the two tunnel
// addresses, never another address of this node or forwarded LAN traffic. The
// peer set expires in-kernel even if no StackKits process remains running to
// perform cleanup.
func wireGuardGuard(record federationLinkCustody, ttl time.Duration) []map[string]any {
	name := WireGuardFabricInterface(record.FabricRef)
	peerAddress := record.Peer.Address
	object := func(fields map[string]any) map[string]any {
		fields["family"] = "inet"
		fields["table"] = name
		return fields
	}
	match := func(left any, right any) any {
		return map[string]any{"match": map[string]any{"op": "==", "left": left, "right": right}}
	}
	meta := func(key string) any { return map[string]any{"meta": map[string]any{"key": key}} }
	payload := func(protocol, field string) any {
		return map[string]any{"payload": map[string]any{"protocol": protocol, "field": field}}
	}
	commands := []map[string]any{{"add": map[string]any{"table": map[string]any{"family": "inet", "name": name}}}, {"add": map[string]any{"set": object(map[string]any{"name": "peer", "type": "ipv4_addr", "flags": []string{"timeout"}, "timeout": int64(ttl.Seconds()), "elem": []any{peerAddress}})}}}
	for _, chain := range []string{"input", "output", "forward"} {
		commands = append(commands, map[string]any{"add": map[string]any{"chain": object(map[string]any{"name": chain, "type": "filter", "hook": chain, "prio": 0, "policy": "accept"})}})
		if chain != "forward" {
			device, address, own, port := "iifname", "saddr", "daddr", "dport"
			if chain == "output" {
				device, address, own, port = "oifname", "daddr", "saddr", "sport"
			}
			if record.SiteKind == "cloud" {
				if port == "dport" {
					port = "sport"
				} else {
					port = "dport"
				}
			}
			expr := []any{match(meta(device), name), match(payload("ip", address), "@peer"), match(payload("ip", own), record.Local.Address), match(payload("tcp", port), int(record.ServicePort))}
			if port == "sport" {
				// A source service port alone is not response authority: otherwise
				// Home could originate a new connection to arbitrary Cloud ports.
				expr = append(expr, match(map[string]any{"ct": map[string]any{"key": "state"}}, "established"))
			}
			expr = append(expr, map[string]any{"accept": nil})
			commands = append(commands, map[string]any{"add": map[string]any{"rule": object(map[string]any{"chain": chain, "expr": expr})}})
		}
		devices := []string{"iifname"}
		if chain == "output" {
			devices = []string{"oifname"}
		}
		if chain == "forward" {
			devices = append(devices, "oifname")
		}
		for _, device := range devices {
			commands = append(commands, map[string]any{"add": map[string]any{"rule": object(map[string]any{"chain": chain, "expr": []any{match(meta(device), name), map[string]any{"drop": nil}}})}})
		}
	}
	return commands
}

// installGuard recreates the guard table with the peer set's timeout taken
// from the lease in force: T = min(lease.notAfter - now, 24 h), refused when
// no lease is installed or less than 60 s are left. Keeping open connections
// across a refresh is a later slice; Apply still deletes and recreates the
// table.
func (o *OSFederationLinkOperations) installGuard(ctx context.Context, record federationLinkCustody, now time.Time) error {
	ttl, err := leaseGuardTimeout(record, now)
	if err != nil {
		return err
	}
	commands := wireGuardGuard(record, ttl)
	name := WireGuardFabricInterface(record.FabricRef)
	if _, err := o.run(ctx, nil, "nft", "list", "table", "inet", name); err == nil {
		commands = append([]map[string]any{{"delete": map[string]any{"table": map[string]any{"family": "inet", "name": name}}}}, commands...)
	}
	raw, err := json.Marshal(map[string]any{"nftables": commands})
	if err != nil {
		return err
	}
	_, err = o.run(ctx, raw, "nft", "-j", "-f", "-")
	return err
}

// verifyGuard reads the guard table back: the chains and rules exactly as
// wireGuardGuard writes them, and one peer element whose expires is at most
// lease.notAfter - now + 1 s. The Cloud's relay chain in the same table is
// judged with the relay (verifyRelayChain).
func (o *OSFederationLinkOperations) verifyGuard(ctx context.Context, record federationLinkCustody, now time.Time) error {
	until, err := leaseInForce(record, now)
	if err != nil {
		return err
	}
	left := min(until.Sub(now), FederationLinkLeaseMax).Seconds() + 1
	raw, err := o.run(ctx, nil, "nft", "-j", "list", "table", "inet", WireGuardFabricInterface(record.FabricRef))
	if err != nil {
		return err
	}
	var live struct {
		Objects []map[string]map[string]any `json:"nftables"`
	}
	if err := json.Unmarshal(raw, &live); err != nil {
		return err
	}
	var actualRules, actualChains []any
	peerActive := false
	for _, entry := range live.Objects {
		if record.SiteKind == "cloud" && (entry["rule"]["chain"] == linkRelayChain || entry["chain"]["name"] == linkRelayChain) {
			continue
		}
		if rule := entry["rule"]; rule != nil {
			actualRules = append(actualRules, []any{rule["chain"], rule["expr"]})
		}
		if chain := entry["chain"]; chain != nil {
			actualChains = append(actualChains, []any{chain["name"], chain["hook"], chain["type"], chain["prio"], chain["policy"]})
		}
		if set := entry["set"]; set != nil && set["name"] == "peer" && set["type"] == "ipv4_addr" {
			elements, _ := set["elem"].([]any)
			if len(elements) == 1 {
				wrapped, _ := elements[0].(map[string]any)
				element, _ := wrapped["elem"].(map[string]any)
				expires, _ := element["expires"].(float64)
				peerActive = element["val"] == record.Peer.Address && expires > 0 && expires <= left
			}
		}
	}
	var expectedRules, expectedChains []any
	// Normalize numbers through the same JSON representation as nft readback.
	normalized, _ := json.Marshal(wireGuardGuard(record, time.Minute))
	var desired []map[string]map[string]map[string]any
	_ = json.Unmarshal(normalized, &desired)
	for _, entry := range desired {
		if rule := entry["add"]["rule"]; rule != nil {
			expectedRules = append(expectedRules, []any{rule["chain"], rule["expr"]})
		}
		if chain := entry["add"]["chain"]; chain != nil {
			expectedChains = append(expectedChains, []any{chain["name"], chain["hook"], chain["type"], chain["prio"], chain["policy"]})
		}
	}
	if !peerActive || !reflect.DeepEqual(actualRules, expectedRules) || !reflect.DeepEqual(actualChains, expectedChains) {
		return errors.New("federation: live default-deny guard or lease expiry differs from authority")
	}
	return nil
}
