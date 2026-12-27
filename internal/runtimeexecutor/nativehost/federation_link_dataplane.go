package nativehost

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/netip"
	"path/filepath"
	"time"

	"github.com/kombifyio/stackkits/internal/federationdataplane"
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
