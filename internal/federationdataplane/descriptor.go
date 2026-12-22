// Package federationdataplane is the data plane of a Modern Homelab's
// inter-site link: one plain TCP relay per node for the link's single service
// port. The Cloud node's relay takes connections of its own containers on the
// Docker bridge gateway and carries them into the tunnel; Home's relay takes
// them out of the tunnel to the joined-state listener on its loopback. It is
// `stackkit-server --mode=federation-dataplane`, runs as an unprivileged
// service and reads nothing but its descriptor, which the link owner
// (internal/runtimeexecutor/nativehost) writes.
package federationdataplane

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/netip"
	"os"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
)

const (
	// DescriptorPath is where the link owner writes the descriptor and
	// ServicePath where the relay's systemd unit binds it for the relay: on a
	// host with the StackKits security baseline only root enters
	// /etc/stackkit.
	DescriptorPath = "/etc/stackkit/federation-dataplane.json"
	ServicePath    = "/run/stackkit-federation-dataplane.json"
	// ServiceUnit is the relay's systemd unit.
	ServiceUnit = "stackkit-federation-dataplane.service"
	// DescriptorSchema names the descriptor's format.
	DescriptorSchema = "stackkit.federation-dataplane/v1"
	// ServicePort is the link's one service port on every hop.
	ServicePort uint16 = 18087

	// RoleHome and RoleCloud are the two ends of the link.
	RoleHome  = "home"
	RoleCloud = "cloud"

	descriptorMaxBytes = 8 << 10
)

// tunnelRange holds every tunnel address (link_addresses_invalid otherwise).
var tunnelRange = netip.MustParsePrefix("198.18.0.0/15")

// homeTarget is the joined-state listener the Home core publishes on loopback.
var homeTarget = netip.AddrPortFrom(netip.AddrFrom4([4]byte{127, 0, 0, 1}), ServicePort)

var (
	linkInterface   = regexp.MustCompile(`^skf[0-9a-f]{12}$`)
	bridgeInterface = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.-]{0,14}$`)
)

// ValidLink reports whether name is the interface name of an inter-site link.
func ValidLink(name string) bool { return linkInterface.MatchString(name) }

// Descriptor is what the relay of one node does. It holds no key and no
// secret.
type Descriptor struct {
	Schema string `json:"schema"`
	Role   string `json:"role"`
	// Link is the link's interface name, which is derived from its fabric
	// reference; the owner uses it to tell whose relay this is.
	Link string `json:"link"`
	// Listen is the one address the relay binds, Target the one address it
	// connects to.
	Listen netip.AddrPort `json:"listen"`
	Target netip.AddrPort `json:"target"`
	// Sources are the only client addresses Home's relay serves: the Cloud
	// peer and this node itself. The tunnel address is also reachable from a
	// neighbour of the node that routes it there; such a client is refused.
	Sources []netip.Addr `json:"sources,omitempty"`
	// Ingress is the bridge interface of the Cloud core's network, the only
	// one the firewall lets through to the Cloud's relay. A container's
	// address changes with every start, its network's bridge does not.
	Ingress string `json:"ingress,omitempty"`
	// NotAfter is the end of the link's lease by the wall clock. The kernel
	// counts the lease down on its own, which misses a clock that is corrected
	// later and a host that slept, so the relay looks at the time itself.
	NotAfter time.Time `json:"notAfter"`
	// Active is false after the link was stopped; the relay then serves
	// nothing.
	Active bool `json:"active"`
}

// NewHome is the descriptor of a Home node: from its tunnel address to the
// joined-state listener.
func NewHome(link string, local, peer netip.Addr, notAfter time.Time) (Descriptor, error) {
	d := Descriptor{
		Schema: DescriptorSchema, Role: RoleHome, Link: link, NotAfter: notAfter.UTC(), Active: true,
		Listen: netip.AddrPortFrom(local, ServicePort), Target: homeTarget, Sources: []netip.Addr{peer, local},
	}
	return d, d.Validate()
}

// NewCloud is the descriptor of a Cloud node: from its Docker bridge gateway
// to Home's tunnel address, for the containers behind ingress.
func NewCloud(link, ingress string, gateway, peer netip.Addr, notAfter time.Time) (Descriptor, error) {
	d := Descriptor{
		Schema: DescriptorSchema, Role: RoleCloud, Link: link, Ingress: ingress, NotAfter: notAfter.UTC(), Active: true,
		Listen: netip.AddrPortFrom(gateway, ServicePort), Target: netip.AddrPortFrom(peer, ServicePort),
	}
	return d, d.Validate()
}

// Validate admits only the two relays of the link: neither end ever binds a
// public, LAN-wide or loopback address, and neither connects anywhere but to
// the other hop.
func (d Descriptor) Validate() error {
	if d.Schema != DescriptorSchema || !ValidLink(d.Link) {
		return errors.New("federation data plane: the descriptor is not of this link format")
	}
	if d.NotAfter.IsZero() {
		return errors.New("federation data plane: the descriptor names no end of the lease")
	}
	if d.Listen.Port() != ServicePort || d.Target.Port() != ServicePort {
		return fmt.Errorf("federation data plane: the relay serves port %d only", ServicePort)
	}
	switch d.Role {
	case RoleHome:
		if !tunnelRange.Contains(d.Listen.Addr()) || d.Target != homeTarget {
			return errors.New("federation data plane: Home relays only from its tunnel address to its loopback listener")
		}
		if d.Ingress != "" || len(d.Sources) != 2 || d.Sources[0] == d.Sources[1] || d.Sources[1] != d.Listen.Addr() || !tunnelRange.Contains(d.Sources[0]) {
			return errors.New("federation data plane: Home serves only its Cloud peer and itself")
		}
	case RoleCloud:
		if !bridgeInterface.MatchString(d.Ingress) || d.Ingress == "lo" || !d.Listen.Addr().Is4() || !d.Listen.Addr().IsPrivate() || !tunnelRange.Contains(d.Target.Addr()) || len(d.Sources) != 0 {
			return errors.New("federation data plane: the Cloud relays only from its private Docker bridge gateway to Home's tunnel address")
		}
	default:
		return errors.New("federation data plane: the role must be home or cloud")
	}
	return nil
}

// Encode is the descriptor's file content.
func (d Descriptor) Encode() ([]byte, error) {
	if err := d.Validate(); err != nil {
		return nil, err
	}
	raw, err := json.MarshalIndent(d, "", "  ")
	return append(raw, '\n'), err
}

// Decode reads a descriptor strictly.
func Decode(raw []byte) (Descriptor, error) {
	var d Descriptor
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&d); err != nil {
		return Descriptor{}, fmt.Errorf("federation data plane: the descriptor cannot be read: %w", err)
	}
	if _, err := decoder.Token(); !errors.Is(err, io.EOF) {
		return Descriptor{}, errors.New("federation data plane: the descriptor holds more than one document")
	}
	return d, d.Validate()
}

// Load reads the descriptor at path. A missing file is os.ErrNotExist.
func Load(path string) (Descriptor, error) {
	file, err := os.Open(path) //nolint:gosec // the owner's fixed descriptor path
	if err != nil {
		return Descriptor{}, err
	}
	defer func() { _ = file.Close() }()
	raw, err := io.ReadAll(io.LimitReader(file, descriptorMaxBytes+1))
	if err != nil {
		return Descriptor{}, err
	}
	if len(raw) > descriptorMaxBytes {
		return Descriptor{}, errors.New("federation data plane: the descriptor is too large")
	}
	return Decode(raw)
}

var socketProcess = regexp.MustCompile(`\bpid=([0-9]+)\b`)

// ListenerOwnedBy reports whether the TCP listener on address belongs to the
// process pid and to no other, over the lines of `ss -H -l -n -t -p` (with or
// without other protocols). An address in use says nothing about who answers.
func ListenerOwnedBy(sockets string, address netip.AddrPort, pid int) bool {
	owned := false
	for _, line := range strings.Split(sockets, "\n") {
		fields := strings.Fields(line)
		column := slices.Index(fields, address.String())
		// The local address is the fourth column, or the fifth after the
		// protocol.
		if (column != 3 && column != 4) || fields[0] == "udp" {
			continue
		}
		owners := socketProcess.FindAllStringSubmatch(line, -1)
		for _, owner := range owners {
			if owner[1] != strconv.Itoa(pid) {
				return false
			}
		}
		if len(owners) == 0 {
			return false
		}
		owned = true
	}
	return owned && pid > 1
}
