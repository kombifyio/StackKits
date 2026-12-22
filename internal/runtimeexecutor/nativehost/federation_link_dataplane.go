package nativehost

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net"
	"net/http"
	"net/netip"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"github.com/kombifyio/stackkits/internal/federationdataplane"
	"github.com/kombifyio/stackkits/internal/hostsecurity"
	"github.com/kombifyio/stackkits/internal/identity"
)

// The relay of the inter-site link (design 6.4) is `stackkit-server
// --mode=federation-dataplane` of the release that applied, as a systemd
// service of its own account. The link owner installs it with the link, stops
// it with the link and removes it with the link; one node has one relay.
const (
	federationDataplaneUnit     = federationdataplane.ServiceUnit
	federationDataplaneUser     = "stackkit-dataplane"
	federationDataplaneUnitPath = "/etc/systemd/system/" + federationDataplaneUnit
	// The relay's own root-owned copy, like the identity signer's: no account
	// that could write the release Apply ran from can replace it.
	federationDataplaneBinary = "/usr/local/lib/stackkit/stackkit-federation-dataplane"

	// The joined Cloud core reads Home's state through the relay from its
	// server's container.
	joinedCoreNetwork   = "stackkit-cloud-core-joined"
	joinedCoreContainer = "stackkit-cloud-core-joined-stackkit-server-1"
	// linkRelayChain is the Cloud's chain in the link's guard table that keeps
	// everyone but the joined core's network from the relay.
	linkRelayChain = "relay"

	// dataplaneStartWait bounds how long Apply waits for the relay to accept.
	dataplaneStartWait = 10 * time.Second
	// dataplaneProbeTimeout covers the relay's 5 s dial on each of two hops.
	dataplaneProbeTimeout = 15 * time.Second
)

// Refusals of the link's relay. Each message starts with its code.
var (
	// ErrLinkDataplaneMissing: this node has no relay at all.
	ErrLinkDataplaneMissing = errors.New("link_dataplane_missing: this node has no relay for the link's service port 18087 (stackkit-federation-dataplane.service); run stackkit apply")
	// ErrLinkDataplaneChanged: the relay serves other addresses than the link
	// in force, for example after Docker's bridge address changed.
	ErrLinkDataplaneChanged = errors.New("link_dataplane_changed: the relay of the inter-site link is stopped or serves other addresses than this link; run stackkit apply")
	// ErrLinkDataplaneDown is row 25 of the design's failure table.
	ErrLinkDataplaneDown = errors.New("link_dataplane_down: the relay of the inter-site link is not running on this node; check stackkit-federation-dataplane.service or run stackkit apply")
	// ErrLinkJoinedStateUnavailable: Home's relay runs, but nothing answers
	// behind it.
	ErrLinkJoinedStateUnavailable = errors.New("link_joined_state_unavailable: Home's relay runs, but this node's sign-in state listener on 127.0.0.1:18087 does not answer; check the core's stackkit-server or run stackkit apply")
	// ErrLinkRelayUnanswered: the Cloud's relay runs and the tunnel is up,
	// but Home does not answer through it.
	ErrLinkRelayUnanswered = errors.New("link_relay_unanswered: this server's relay runs, but Home does not answer through the inter-site link; run stackkit verify on the Home node")
	// ErrLinkRelayAnswerUnexpected: something else answers behind the relay.
	ErrLinkRelayAnswerUnexpected = errors.New("link_relay_answer_unexpected: the answer over the inter-site link is not Home's sign-in state listener")
	// ErrLinkRelayUnreachable: the relay runs, but the one container it is
	// for does not get through to it.
	ErrLinkRelayUnreachable = errors.New("link_relay_unreachable: the relay runs, but this server's core container (stackkit-cloud-core-joined-stackkit-server-1) does not reach it; check that the container runs, then run stackkit apply")
	ErrLinkDockerGateway    = errors.New("link_docker_gateway_unavailable: the address of Docker's default bridge or the network of this server's core cannot be read, so the relay has no address the core can reach")
)

// hostPath is a fixed path of this host; tests confine it.
func (o *OSFederationLinkOperations) hostPath(path string) string {
	return filepath.Join(o.hostRoot, path)
}

// dataplaneUnit has no [Install] section: at boot only the link's boot unit
// starts the relay, so it never runs without its link.
func dataplaneUnit() []byte {
	return []byte("[Unit]\nDescription=StackKits inter-site link: relay of the Modern Homelab service port\n" +
		"After=network-online.target docker.service\nWants=network-online.target\n\n" +
		"[Service]\nType=simple\nUser=" + federationDataplaneUser + "\nGroup=" + federationDataplaneUser + "\n" +
		"BindReadOnlyPaths=" + federationdataplane.DescriptorPath + ":" + federationdataplane.ServicePath + "\n" +
		"ExecStart=" + federationDataplaneBinary + " --mode=federation-dataplane\n" +
		"Restart=on-failure\nRestartSec=5\nTimeoutStopSec=5\nUMask=0077\n" +
		"CapabilityBoundingSet=\nAmbientCapabilities=\nNoNewPrivileges=true\n" +
		"ProtectSystem=strict\nProtectHome=true\nPrivateTmp=true\nPrivateDevices=true\n" +
		"ProtectKernelTunables=true\nProtectKernelModules=true\nProtectKernelLogs=true\nProtectControlGroups=true\nProtectClock=true\nProtectHostname=true\n" +
		"RestrictAddressFamilies=AF_INET AF_UNIX\nRestrictNamespaces=true\nRestrictRealtime=true\nRestrictSUIDSGID=true\n" +
		"LockPersonality=true\nMemoryDenyWriteExecute=true\nSystemCallArchitectures=native\nSystemCallFilter=@system-service\n" +
		"MemoryMax=128M\nTasksMax=64\n")
}

// dataplaneDescriptor is the relay the custody asks for on this node.
func (o *OSFederationLinkOperations) dataplaneDescriptor(ctx context.Context, record federationLinkCustody) (federationdataplane.Descriptor, error) {
	link := WireGuardFabricInterface(record.FabricRef)
	local, localErr := netip.ParseAddr(record.Local.Address)
	peer, peerErr := netip.ParseAddr(record.Peer.Address)
	if localErr != nil || peerErr != nil {
		return federationdataplane.Descriptor{}, ErrLinkAddressesInvalid
	}
	until, err := exactFederationLinkTime(record.Lease.NotAfter)
	if err != nil {
		return federationdataplane.Descriptor{}, ErrLinkLeaseMissing
	}
	if record.SiteKind == "home" {
		return federationdataplane.NewHome(link, local, peer, until)
	}
	gateway, err := o.dockerBridgeGateway(ctx)
	if err != nil {
		return federationdataplane.Descriptor{}, err
	}
	ingress, err := o.coreBridge(ctx)
	if err != nil {
		return federationdataplane.Descriptor{}, err
	}
	return federationdataplane.NewCloud(link, ingress, gateway, peer, until)
}

type dockerNetwork struct {
	ID     string `json:"Id"`
	Driver string `json:"Driver"`
	IPAM   struct {
		Config []struct {
			Subnet  string `json:"Subnet"`
			Gateway string `json:"Gateway"`
		} `json:"Config"`
	} `json:"IPAM"`
	Options map[string]string `json:"Options"`
}

const dockerBridgeNameOption = "com.docker.network.bridge.name"

func (o *OSFederationLinkOperations) dockerBridgeNetwork(ctx context.Context, name string) (dockerNetwork, error) {
	raw, err := o.run(ctx, nil, "docker", "network", "inspect", name)
	if err != nil {
		return dockerNetwork{}, fmt.Errorf("%w: %v", ErrLinkDockerGateway, err)
	}
	var networks []dockerNetwork
	if err := json.Unmarshal(raw, &networks); err != nil || len(networks) != 1 || networks[0].Driver != "bridge" {
		return dockerNetwork{}, ErrLinkDockerGateway
	}
	return networks[0], nil
}

// coreBridge is the bridge interface of the joined core's network, by which
// its one consumer of the relay reaches this host. The core is applied before
// the link, so the network exists.
func (o *OSFederationLinkOperations) coreBridge(ctx context.Context) (string, error) {
	network, err := o.dockerBridgeNetwork(ctx, joinedCoreNetwork)
	if err != nil {
		return "", err
	}
	if name := network.Options[dockerBridgeNameOption]; name != "" {
		return name, nil
	}
	if len(network.ID) < 12 {
		return "", ErrLinkDockerGateway
	}
	return "br-" + network.ID[:12], nil
}

// dockerBridgeGateway is the IPv4 gateway of Docker's default bridge, which is
// also what `host-gateway` resolves to in a container. Compose networks reach
// it as an address of the host. Docker leaves the gateway out of its answer
// when it chose the address itself in some releases; the bridge interface then
// holds it.
func (o *OSFederationLinkOperations) dockerBridgeGateway(ctx context.Context) (netip.Addr, error) {
	network, err := o.dockerBridgeNetwork(ctx, "bridge")
	if err != nil {
		return netip.Addr{}, err
	}
	for _, config := range network.IPAM.Config {
		subnet, err := netip.ParsePrefix(config.Subnet)
		if err != nil || !subnet.Addr().Is4() {
			continue
		}
		gateway, err := netip.ParseAddr(config.Gateway)
		if err != nil {
			if gateway, err = o.bridgeAddress(ctx, network.Options[dockerBridgeNameOption], subnet); err != nil {
				return netip.Addr{}, err
			}
		}
		if !subnet.Contains(gateway) || !gateway.IsPrivate() {
			return netip.Addr{}, fmt.Errorf("%w: %s is not a private address of the bridge", ErrLinkDockerGateway, gateway)
		}
		return gateway, nil
	}
	return netip.Addr{}, ErrLinkDockerGateway
}

// bridgeAddress is the host's address in subnet on the bridge interface.
func (o *OSFederationLinkOperations) bridgeAddress(ctx context.Context, bridge string, subnet netip.Prefix) (netip.Addr, error) {
	if bridge == "" {
		bridge = "docker0"
	}
	raw, err := o.run(ctx, nil, "ip", "-j", "-4", "addr", "show", "dev", bridge)
	if err != nil {
		return netip.Addr{}, fmt.Errorf("%w: %v", ErrLinkDockerGateway, err)
	}
	var interfaces []struct {
		Addresses []struct {
			Local string `json:"local"`
		} `json:"addr_info"`
	}
	if json.Unmarshal(raw, &interfaces) == nil {
		for _, entry := range interfaces {
			for _, address := range entry.Addresses {
				if local, err := netip.ParseAddr(address.Local); err == nil && subnet.Contains(local) {
					return local, nil
				}
			}
		}
	}
	return netip.Addr{}, ErrLinkDockerGateway
}

// installDataplane installs the relay for the link, restarts it, waits until it
// accepts and then lets both come back after a restart of the host. The restart
// is unconditional: an earlier Apply that stopped between writing and
// restarting leaves a relay that serves the old address.
func (o *OSFederationLinkOperations) installDataplane(ctx context.Context, record federationLinkCustody) error {
	descriptor, err := o.dataplaneDescriptor(ctx, record)
	if err != nil {
		return err
	}
	content, err := descriptor.Encode()
	if err != nil {
		return err
	}
	source, err := o.serverBinary()
	if err != nil {
		return err
	}
	binary, err := os.ReadFile(source) //nolint:gosec // the release binary beside the running CLI
	if err != nil {
		return fmt.Errorf("federation: read the stackkit-server release binary: %w", err)
	}
	bootUnit, err := linkBootUnit(o.root)
	if err != nil {
		return err
	}
	if err := o.ensureDataplaneAccount(ctx); err != nil {
		return err
	}
	for _, file := range []struct {
		path, owner string
		content     []byte
		mode        os.FileMode
	}{
		{path: federationDataplaneBinary, owner: "root:root", content: binary, mode: 0o755},
		{path: federationdataplane.DescriptorPath, owner: "root:" + federationDataplaneUser, content: content, mode: 0o640},
		{path: federationDataplaneUnitPath, owner: "root:root", content: dataplaneUnit(), mode: 0o644},
		{path: federationLinkBootUnitPath, owner: "root:root", content: bootUnit, mode: 0o644},
	} {
		if err := o.writeHostFile(ctx, file.path, file.content, file.owner, file.mode); err != nil {
			return fmt.Errorf("federation: install %s: %w", file.path, err)
		}
	}
	if _, err := o.run(ctx, nil, "systemctl", "daemon-reload"); err != nil {
		return err
	}
	if err := o.admitRelay(ctx, record, descriptor); err != nil {
		return err
	}
	if err := o.startDataplane(ctx, descriptor); err != nil {
		return err
	}
	_, err = o.run(ctx, nil, "systemctl", "enable", federationLinkBootUnit)
	return err
}

// writeDescriptor replaces the relay's descriptor; the relay reads it when it
// starts.
func (o *OSFederationLinkOperations) writeDescriptor(ctx context.Context, descriptor federationdataplane.Descriptor) error {
	content, err := descriptor.Encode()
	if err != nil {
		return err
	}
	return o.writeHostFile(ctx, federationdataplane.DescriptorPath, content, "root:"+federationDataplaneUser, 0o640)
}

// extendRelay lets the running relay of record serve until the end of its new
// lease. A relay that was stopped or is another link's stays as it is. It runs
// under the link lock against the custody in force then: a step that changed
// the link meanwhile owns the relay.
//
// A running relay of this release reads its descriptor again every 5 s and
// takes a later end of an otherwise unchanged descriptor, so its open
// connections stay: the descriptor is rewritten in place (the unit binds the
// file), and the relay's own view of it is read back. Everything else (an
// earlier end, a changed or unreadable descriptor, a relay of an earlier
// release, a view that did not change) writes the descriptor atomically and
// restarts the relay with the binary of this release.
func (o *OSFederationLinkOperations) extendRelay(ctx context.Context, record federationLinkCustody) error {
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
	if !sameLinkBinding(current, record) || !current.Activated || current.Lease != record.Lease {
		return nil
	}
	installed, present, loadErr := o.installedDataplane(ctx)
	if !present {
		return nil
	}
	descriptor := installed
	if loadErr != nil {
		// A truncated or unreadable descriptor would stop the relay at its
		// next read: it is rebuilt from the custody and the relay restarted.
		if descriptor, err = o.dataplaneDescriptor(ctx, current); err != nil {
			return errors.Join(loadErr, err)
		}
	} else {
		if installed.Link != WireGuardFabricInterface(record.FabricRef) || !installed.Active {
			return nil
		}
		if descriptor.NotAfter, err = exactFederationLinkTime(current.Lease.NotAfter); err != nil {
			return err
		}
		if descriptor.NotAfter.After(installed.NotAfter) {
			if pid, follows := o.relayFollowsDescriptor(ctx); follows {
				followed, err := o.extendRunningRelay(ctx, pid, descriptor)
				if err != nil || followed {
					return err
				}
			}
		}
	}
	if err := o.installRelayBinary(ctx); err != nil {
		return err
	}
	if err := o.writeDescriptor(ctx, descriptor); err != nil {
		return err
	}
	return o.startDataplane(ctx, descriptor)
}

// extendRunningRelay rewrites the descriptor in place and reports whether the
// running relay sees the new end through its own bind of the file.
func (o *OSFederationLinkOperations) extendRunningRelay(ctx context.Context, pid int, descriptor federationdataplane.Descriptor) (bool, error) {
	content, err := descriptor.Encode()
	if err != nil {
		return false, err
	}
	if err := o.rewriteHostFileInPlace(federationdataplane.DescriptorPath, content); err != nil {
		return false, err
	}
	view := o.hostPath(filepath.Join("/proc", strconv.Itoa(pid), "root", federationdataplane.ServicePath))
	seen, err := federationdataplane.Load(view)
	if err != nil || !seen.NotAfter.Equal(descriptor.NotAfter) {
		return false, nil
	}
	// A relay that does not answer afterwards is restarted by the caller.
	if err := o.provesDataplaneListener(ctx, descriptor); err != nil {
		return false, nil
	}
	if after, _ := o.relayMainPID(ctx); after != pid {
		return false, nil
	}
	return true, nil
}

// installRelayBinary installs the relay binary of this release, so a relay
// restarted by a lease renewal after an update runs the new one and follows
// the next renewal without a restart.
func (o *OSFederationLinkOperations) installRelayBinary(ctx context.Context) error {
	source, err := o.serverBinary()
	if err != nil {
		return err
	}
	binary, err := os.ReadFile(source) //nolint:gosec // the release binary beside the running CLI
	if err != nil {
		return fmt.Errorf("federation: read the stackkit-server release binary: %w", err)
	}
	return o.writeHostFile(ctx, federationDataplaneBinary, binary, "root:root", 0o755)
}

// relayMainPID is the main process of the relay's unit, 0 when none runs.
func (o *OSFederationLinkOperations) relayMainPID(ctx context.Context) (int, error) {
	raw, err := o.run(ctx, nil, "systemctl", "show", "-p", "MainPID", "--value", federationDataplaneUnit)
	if err != nil {
		return 0, err
	}
	pid, _ := strconv.Atoi(strings.TrimSpace(string(raw)))
	return pid, nil
}

// relayFollowsDescriptor reports the running relay's main process when it
// runs the stackkit-server of this release, which follows a new lease end
// without a restart. A relay started from an earlier release does not; it is
// restarted once, as before.
func (o *OSFederationLinkOperations) relayFollowsDescriptor(ctx context.Context) (int, bool) {
	state, err := o.unitState(ctx, federationDataplaneUnit)
	if err != nil || state != "active" || o.serverBinary == nil {
		return 0, false
	}
	pid, err := o.relayMainPID(ctx)
	if err != nil || pid <= 0 {
		return 0, false
	}
	source, err := o.serverBinary()
	if err != nil {
		return 0, false
	}
	running, runningErr := fileDigest(o.hostPath(filepath.Join("/proc", strconv.Itoa(pid), "exe")))
	release, releaseErr := fileDigest(source)
	return pid, runningErr == nil && releaseErr == nil && running == release
}

func fileDigest(path string) ([sha256.Size]byte, error) {
	file, err := os.Open(path) //nolint:gosec // a fixed host path or the release's own binary
	if err != nil {
		return [sha256.Size]byte{}, err
	}
	defer func() { _ = file.Close() }()
	digest := sha256.New()
	if _, err := io.Copy(digest, file); err != nil {
		return [sha256.Size]byte{}, err
	}
	return [sha256.Size]byte(digest.Sum(nil)), nil
}

// rewriteHostFileInPlace replaces the content of an existing host file without
// replacing the file, so a bind mount of it sees the new content. A reader may
// see a partial write; the relay ignores a descriptor it cannot decode.
func (o *OSFederationLinkOperations) rewriteHostFileInPlace(path string, content []byte) error {
	file, err := os.OpenFile(o.hostPath(path), os.O_WRONLY, 0) //nolint:gosec // a fixed host path
	if err != nil {
		return err
	}
	_, err = file.WriteAt(content, 0)
	if err == nil {
		err = file.Truncate(int64(len(content)))
	}
	if err == nil {
		err = file.Sync()
	}
	return errors.Join(err, file.Close())
}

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

// installedDataplane reads the relay's descriptor. present reports any trace
// of the relay, also one that still runs after its files were deleted; a
// descriptor that cannot be read is an error with present true.
func (o *OSFederationLinkOperations) installedDataplane(ctx context.Context) (descriptor federationdataplane.Descriptor, present bool, err error) {
	descriptor, err = federationdataplane.Load(o.hostPath(federationdataplane.DescriptorPath))
	if err == nil {
		return descriptor, true, nil
	}
	if !errors.Is(err, os.ErrNotExist) {
		return descriptor, true, err
	}
	for _, path := range []string{federationLinkBootUnitPath, federationDataplaneUnitPath, federationDataplaneBinary} {
		if _, statErr := os.Lstat(o.hostPath(path)); statErr == nil {
			return descriptor, true, err
		} else if !errors.Is(statErr, os.ErrNotExist) {
			return descriptor, true, statErr
		}
	}
	for _, unit := range []string{federationDataplaneUnit, federationLinkBootUnit} {
		state, stateErr := o.unitState(ctx, unit)
		if stateErr != nil {
			return descriptor, false, stateErr
		}
		if !unitStopped(state) {
			return descriptor, true, err
		}
	}
	return descriptor, false, nil
}

// ownsDataplane reports whether the installed relay is the one of fabricRef.
// A relay whose descriptor is missing or unreadable serves no other link, so
// it counts as this one's.
func (o *OSFederationLinkOperations) ownsDataplane(ctx context.Context, fabricRef string) (federationdataplane.Descriptor, bool, error) {
	descriptor, present, err := o.installedDataplane(ctx)
	if !present {
		return descriptor, false, err
	}
	return descriptor, err != nil || descriptor.Link == WireGuardFabricInterface(fabricRef), nil
}

// stopDataplane stops the relay of fabricRef, marks it inactive and takes the
// link off the boot path, so a restart of the host brings neither back.
// Without a relay it does nothing.
func (o *OSFederationLinkOperations) stopDataplane(ctx context.Context, fabricRef string) error {
	descriptor, owns, err := o.ownsDataplane(ctx, fabricRef)
	if err != nil || !owns {
		return err
	}
	var descriptorErr error
	if descriptor.Active {
		descriptor.Active = false
		descriptorErr = o.writeDescriptor(ctx, descriptor)
	}
	return errors.Join(o.haltLinkBoot(ctx, true), descriptorErr, o.haltDataplane(ctx), o.closeRelay(ctx, descriptor))
}

// haltDataplane stops the relay.
func (o *OSFederationLinkOperations) haltDataplane(ctx context.Context) error {
	return o.haltUnit(ctx, federationDataplaneUnit)
}

// haltUnit stops the unit systemd has loaded, whether its file is still there
// or not, and confirms it. A unit that does not run needs no stop.
func (o *OSFederationLinkOperations) haltUnit(ctx context.Context, unit string) error {
	state, err := o.unitState(ctx, unit)
	if err != nil || unitStopped(state) {
		return err
	}
	if _, err := o.run(ctx, nil, "systemctl", "stop", unit); err != nil {
		return err
	}
	if state, err = o.unitState(ctx, unit); err == nil && !unitStopped(state) {
		err = fmt.Errorf("federation: %s is still running after it was stopped", unit)
	}
	return err
}

// closeRelay withdraws the relay's admission. An unreadable descriptor names no
// role; each side changes nothing on a node without its firewall. The relay
// chain of the link's own table stays until the table goes.
func (o *OSFederationLinkOperations) closeRelay(ctx context.Context, descriptor federationdataplane.Descriptor) error {
	var homeErr, cloudErr error
	if descriptor.Role != federationdataplane.RoleCloud {
		homeErr = o.homeFirewall(ctx, "", "")
	}
	if descriptor.Role != federationdataplane.RoleHome {
		cloudErr = errors.Join(o.setCloudRelayAdmission(ctx, nil), o.closeRelayHostFirewall(ctx))
	}
	return errors.Join(homeErr, cloudErr)
}

// removeDataplane deletes the relay of fabricRef: service, units, descriptor
// and binary. The account stays, as with a distribution package: it owns no
// file and can log in nowhere.
func (o *OSFederationLinkOperations) removeDataplane(ctx context.Context, fabricRef string) error {
	if _, owns, err := o.ownsDataplane(ctx, fabricRef); err != nil || !owns {
		return err
	}
	// Stopped and marked inactive first: a firewall repair meanwhile must not
	// read an active link and admit it again.
	if err := o.stopDataplane(ctx, fabricRef); err != nil {
		return err
	}
	remove := func(paths ...string) error {
		for _, path := range paths {
			if err := os.Remove(o.hostPath(path)); err != nil && !errors.Is(err, os.ErrNotExist) {
				return err
			}
		}
		return nil
	}
	if err := remove(federationLinkBootUnitPath, federationDataplaneUnitPath, federationDataplaneBinary); err != nil {
		return err
	}
	if _, err := o.run(ctx, nil, "systemctl", "daemon-reload"); err != nil {
		return err
	}
	// The descriptor goes last: it says whose relay a partial removal left.
	return remove(federationdataplane.DescriptorPath)
}

// sameDataplane compares what two relays do. How long they may is the lease's,
// which a renewal changes.
func sameDataplane(a, b federationdataplane.Descriptor) bool {
	a.NotAfter, b.NotAfter = time.Time{}, time.Time{}
	return reflect.DeepEqual(a, b)
}

// VerifyInterSiteRelay proves the relay path of this node's half of a link
// whose handshake is proven: the installed relay is the one the custody in
// force asks for, it runs, and Home's joined-state listener answers through
// it. On the Cloud the request comes from the joined core's container and the
// answer crossed the host firewall, both relays and the tunnel; on Home it
// crossed Home's relay. The probe carries no proof, so the listener refuses it:
// that refusal is the answer that identifies it. The custody is read again
// afterwards, because the probe can outlive the lease, the pin or the binding.
func (o *OSFederationLinkOperations) VerifyInterSiteRelay(ctx context.Context, p FederationLinkExpectation) error {
	o.mu.Lock()
	defer o.mu.Unlock()
	record, err := o.activeCustodyRecord(p)
	if err != nil {
		return err
	}
	relayErr := o.proveDataplane(ctx, record)
	current, err := o.activeCustodyRecord(p)
	if err != nil {
		return err
	}
	if !sameLinkBinding(current, record) {
		return errLinkCustodyChanged
	}
	return relayErr
}

func (o *OSFederationLinkOperations) proveDataplane(ctx context.Context, record federationLinkCustody) error {
	installed, present, err := o.installedDataplane(ctx)
	switch {
	case !present || errors.Is(err, os.ErrNotExist):
		return ErrLinkDataplaneMissing
	case err != nil:
		return fmt.Errorf("%w (%v)", ErrLinkDataplaneChanged, err)
	}
	want, err := o.dataplaneDescriptor(ctx, record)
	if err != nil {
		return err
	}
	if !sameDataplane(installed, want) {
		return ErrLinkDataplaneChanged
	}
	state, err := o.unitState(ctx, federationDataplaneUnit)
	if err != nil {
		return err
	}
	if state != "active" {
		return ErrLinkDataplaneDown
	}
	if err := o.provesDataplaneListener(ctx, want); err != nil {
		return fmt.Errorf("%w (%v)", ErrLinkDataplaneDown, err)
	}
	if want.Role == federationdataplane.RoleCloud {
		if err := o.verifyRelayChain(ctx, want); err != nil {
			return fmt.Errorf("%w (%v)", ErrLinkDataplaneChanged, err)
		}
	}
	return o.probeRelay(ctx, want)
}

// joinedCoreProcess is the host's process ID of the joined core's server
// container, whose network namespace is where the relay's consumer sits.
func (o *OSFederationLinkOperations) joinedCoreProcess(ctx context.Context) (int, error) {
	raw, err := o.run(ctx, nil, "docker", "inspect", "--type", "container", "--format", "{{.State.Pid}}", joinedCoreContainer)
	if err != nil {
		return 0, ErrLinkRelayUnreachable
	}
	pid, err := strconv.Atoi(strings.TrimSpace(string(raw)))
	if err != nil || pid <= 1 {
		return 0, ErrLinkRelayUnreachable
	}
	return pid, nil
}

// probeRelay asks for the joined state without a proof and requires exactly
// the listener's refusal of it. Its errors carry no address, because they are
// part of the Verify report; the relay's log names the target it could not
// reach.
func (o *OSFederationLinkOperations) probeRelay(ctx context.Context, descriptor federationdataplane.Descriptor) error {
	probe, cancel := context.WithTimeout(ctx, dataplaneProbeTimeout)
	defer cancel()
	dial, refused := o.dialRelay, ErrLinkDataplaneDown
	if descriptor.Role == federationdataplane.RoleCloud {
		pid, err := o.joinedCoreProcess(probe)
		if err != nil {
			return err
		}
		refused = ErrLinkRelayUnreachable
		if o.dial == nil {
			dial = func(ctx context.Context, address string) (net.Conn, error) {
				return dialFromProcessNetwork(ctx, pid, address)
			}
		}
	}
	// The transport dials in its own goroutine, which can outlive the request.
	var accepted atomic.Bool
	client := http.Client{
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		Transport: &http.Transport{
			Proxy: nil, DisableKeepAlives: true,
			DialContext: func(ctx context.Context, _, address string) (net.Conn, error) {
				connection, err := dial(ctx, address)
				if err == nil {
					accepted.Store(true)
				}
				return connection, err
			},
		},
	}
	request, err := http.NewRequestWithContext(probe, http.MethodGet, "http://"+descriptor.Listen.String()+identity.HomeJoinedStatePath, nil)
	if err != nil {
		return err
	}
	response, err := client.Do(request)
	if err != nil {
		switch {
		case ctx.Err() != nil:
			return ctx.Err()
		case !accepted.Load():
			return refused
		case descriptor.Role == federationdataplane.RoleHome:
			return ErrLinkJoinedStateUnavailable
		default:
			return ErrLinkRelayUnanswered
		}
	}
	defer func() { _ = response.Body.Close() }()
	body, err := io.ReadAll(io.LimitReader(response.Body, 16<<10))
	if err != nil {
		return ErrLinkRelayAnswerUnexpected
	}
	if !identity.HomeJoinedStateRefusal(response.StatusCode, body) {
		return fmt.Errorf("%w (status %d)", ErrLinkRelayAnswerUnexpected, response.StatusCode)
	}
	return nil
}
