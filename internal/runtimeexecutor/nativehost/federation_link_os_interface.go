package nativehost

import (
	"context"
	"crypto/ecdh"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"
)

// ensureInterface makes the kernel interface match the link custody;
// StackKits always owns the interface. It refuses a tunnel address an
// existing route or address of the host already covers, creates the
// interface when it is missing, and otherwise reconciles key, listen port,
// peer set and address to the custody in force. An interface this call
// created is deleted again when configuring it fails, so no half-created
// interface is left behind. A stored key that is not the one the custody
// signed is refused before the host is touched.
func (o *OSFederationLinkOperations) ensureInterface(ctx context.Context, record federationLinkCustody) (err error) {
	name := WireGuardFabricInterface(record.FabricRef)
	key, err := o.boundPrivateKey(record)
	if err != nil {
		return err
	}
	clear(key)
	if err := o.refuseTunnelCollision(ctx, name, record.Local.Address, record.Peer.Address); err != nil {
		return err
	}
	kind, exists, err := o.linkKind(ctx, name)
	if err != nil {
		return err
	}
	if exists && kind != "wireguard" {
		return fmt.Errorf("federation: interface %s exists and is not a WireGuard interface", name)
	}
	if !exists {
		if _, err := o.run(ctx, nil, "ip", "link", "add", "dev", name, "type", "wireguard"); err != nil {
			return err
		}
		defer func() {
			if err != nil {
				cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
				defer cancel()
				_, deleteErr := o.run(cleanup, nil, "ip", "link", "del", "dev", name)
				err = errors.Join(err, deleteErr)
			}
		}()
	}
	return o.configureInterface(ctx, name, record)
}

func (o *OSFederationLinkOperations) configureInterface(ctx context.Context, name string, record federationLinkCustody) error {
	current, err := o.run(ctx, nil, "wg", "show", name, "public-key")
	if err != nil {
		return err
	}
	if strings.TrimSpace(string(current)) != record.Local.PublicKey {
		if err := o.setPrivateKey(ctx, name, record); err != nil {
			return err
		}
		current, err = o.run(ctx, nil, "wg", "show", name, "public-key")
		if err != nil {
			return err
		}
		if strings.TrimSpace(string(current)) != record.Local.PublicKey {
			return errors.New("federation: interface key does not match the bound public key")
		}
	}
	if record.SiteKind == "cloud" {
		if _, err := o.run(ctx, nil, "wg", "set", name, "listen-port", strconv.Itoa(int(record.ListenPort))); err != nil {
			return err
		}
	}
	peers, err := o.run(ctx, nil, "wg", "show", name, "peers")
	if err != nil {
		return err
	}
	for _, peer := range strings.Fields(string(peers)) {
		if peer != record.Peer.PublicKey {
			if _, err := o.run(ctx, nil, "wg", "set", name, "peer", peer, "remove"); err != nil {
				return err
			}
		}
	}
	keepalive := "0"
	if record.SiteKind == "home" {
		keepalive = "25"
	}
	peerArgs := []string{"set", name, "peer", record.Peer.PublicKey, "allowed-ips", record.Peer.Address + "/32", "persistent-keepalive", keepalive}
	if record.SiteKind == "home" {
		peerArgs = append(peerArgs, "endpoint", record.Peer.Endpoint)
	}
	if _, err := o.run(ctx, nil, "wg", peerArgs...); err != nil {
		return err
	}
	return o.reconcileAddress(ctx, name, record.Local.Address)
}

// boundPrivateKey reads the stored private key and requires its public half to
// be the one in the signed custody. The caller clears the returned key.
func (o *OSFederationLinkOperations) boundPrivateKey(record federationLinkCustody) ([]byte, error) {
	key, err := readWireGuardKey(o.root, record.FabricRef)
	if err != nil {
		return nil, err
	}
	private, err := ecdh.X25519().NewPrivateKey(key)
	if err != nil || base64.StdEncoding.EncodeToString(private.PublicKey().Bytes()) != record.Local.PublicKey {
		clear(key)
		return nil, errors.New("federation: the stored WireGuard key is not the one the link custody signed")
	}
	return key, nil
}

// setPrivateKey hands the confined key to wg on stdin, so it never appears in
// an argument, a path wg would reopen, or a Go string.
func (o *OSFederationLinkOperations) setPrivateKey(ctx context.Context, name string, record federationLinkCustody) error {
	key, err := o.boundPrivateKey(record)
	if err != nil {
		return err
	}
	defer clear(key)
	input := make([]byte, base64.StdEncoding.EncodedLen(len(key))+1)
	defer clear(input)
	base64.StdEncoding.Encode(input, key)
	input[len(input)-1] = '\n'
	_, err = o.run(ctx, input, "wg", "set", name, "private-key", "/dev/stdin")
	return err
}

// linkUp reports whether the interface exists and is up.
func (o *OSFederationLinkOperations) linkUp(ctx context.Context, name string) (bool, error) {
	raw, err := o.run(ctx, nil, "ip", "-j", "-d", "link", "show")
	if err != nil {
		return false, err
	}
	var links []struct {
		Name  string   `json:"ifname"`
		Flags []string `json:"flags"`
	}
	if err := json.Unmarshal(raw, &links); err != nil {
		return false, err
	}
	for _, link := range links {
		if link.Name == name {
			return slices.Contains(link.Flags, "UP"), nil
		}
	}
	return false, nil
}

func (o *OSFederationLinkOperations) linkKind(ctx context.Context, name string) (string, bool, error) {
	raw, err := o.run(ctx, nil, "ip", "-j", "-d", "link", "show")
	if err != nil {
		return "", false, err
	}
	var links []struct {
		Name     string `json:"ifname"`
		LinkInfo struct {
			Kind string `json:"info_kind"`
		} `json:"linkinfo"`
	}
	if err := json.Unmarshal(raw, &links); err != nil {
		return "", false, err
	}
	for _, link := range links {
		if link.Name == name {
			return link.LinkInfo.Kind, true, nil
		}
	}
	return "", false, nil
}

// reconcileAddress leaves exactly the bound /32 on the interface.
func (o *OSFederationLinkOperations) reconcileAddress(ctx context.Context, name, local string) error {
	raw, err := o.run(ctx, nil, "ip", "-j", "addr", "show", "dev", name)
	if err != nil {
		return err
	}
	var links []struct {
		Addresses []struct {
			Family string `json:"family"`
			Local  string `json:"local"`
			Prefix int    `json:"prefixlen"`
		} `json:"addr_info"`
	}
	if err := json.Unmarshal(raw, &links); err != nil {
		return err
	}
	present := false
	for _, link := range links {
		for _, address := range link.Addresses {
			if address.Family == "inet" && address.Local == local && address.Prefix == 32 {
				present = true
				continue
			}
			if address.Family != "inet" {
				continue
			}
			if _, err := o.run(ctx, nil, "ip", "addr", "del", address.Local+"/"+strconv.Itoa(address.Prefix), "dev", name); err != nil {
				return err
			}
		}
	}
	if present {
		return nil
	}
	_, err = o.run(ctx, nil, "ip", "addr", "add", local+"/32", "dev", name)
	return err
}

// raiseLink takes the configured link up: first the guard, then the interface
// and the peer route.
func (o *OSFederationLinkOperations) raiseLink(ctx context.Context, record federationLinkCustody, restoring bool) error {
	if err := o.installLinkGuard(ctx, record, restoring); err != nil {
		return err
	}
	name := WireGuardFabricInterface(record.FabricRef)
	if _, err := o.run(ctx, nil, "ip", "link", "set", "dev", name, "up"); err != nil {
		return err
	}
	// Linux removes unicast device routes when an interface goes down. Add only
	// the adopted peer /32; never replace a route owned by another interface.
	if _, err := o.run(ctx, nil, "ip", "route", "add", record.Peer.Address+"/32", "dev", name); err != nil {
		return err
	}
	return o.refusePolicyRouting(ctx, name, record.Peer.Address)
}
