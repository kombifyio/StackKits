package commands

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/netip"
	"path/filepath"
	"regexp"
	"strconv"
	"time"

	"cuelang.org/go/cue"
	"cuelang.org/go/cue/cuecontext"
	vpnaddon "github.com/kombifyio/stackkits/addons/vpn"
	"github.com/kombifyio/stackkits/internal/identity"
	"github.com/kombifyio/stackkits/internal/localevidence"
	"github.com/kombifyio/stackkits/internal/resolvedplan"
)

// The tools of the VPN add-on on the Authority's host. WireGuard runs on the
// host's own wireguard-tools (device_overlay_link.go); Headscale, Tailscale
// and Pangolin run the upstream images pinned in addons/vpn/tools.cue as one
// Compose project beside their custody. Every tool's secret stays in the
// add-on's custody and reaches a container only through a 0600 env file.
const (
	vpnComposeProject       = "stackkit-vpn"
	vpnHeadscaleContainer   = "stackkit-vpn-headscale"
	vpnNodeContainer        = "stackkit-vpn-node"
	vpnNewtContainer        = "stackkit-vpn-newt"
	vpnHeadscaleLocal       = "127.0.0.1:18080"
	vpnNodeInterface        = "tailscale0"
	vpnNodeTag              = "tag:stackkit-node"
	vpnDeviceTag            = "tag:stackkit-device"
	vpnHeadscaleUser        = "stackkit"
	vpnPangolinClientPrefix = "stackkit-device-"
	vpnJoinKeyLifetime      = 10 * time.Minute
	vpnToolTimeout          = 60 * time.Second
)

var vpnImagePattern = regexp.MustCompile(`^[a-z0-9.-]+(/[a-z0-9._-]+)+:[A-Za-z0-9._-]+@sha256:[0-9a-f]{64}$`)

// vpnToolImage reads one pinned component image from the embedded tool
// catalog as ref@digest; the tag never selects what runs.
func vpnToolImage(tool, component string) (string, error) {
	value := cuecontext.New().CompileString(vpnaddon.ToolsCUE)
	if value.Err() != nil {
		return "", fmt.Errorf("VPN add-on: the embedded tool catalog does not evaluate: %w", value.Err())
	}
	var pin struct {
		Ref    string `json:"ref"`
		Digest string `json:"digest"`
	}
	path := cue.MakePath(cue.Def("Tools"), cue.Str(tool), cue.Str("components"), cue.Str(component), cue.Str("image"))
	if err := value.LookupPath(path).Decode(&pin); err != nil {
		return "", fmt.Errorf("VPN add-on: no pinned image for %s/%s: %w", tool, component, err)
	}
	image := pin.Ref + "@" + pin.Digest
	if !vpnImagePattern.MatchString(image) {
		return "", fmt.Errorf("VPN add-on: the pinned image of %s/%s is not ref@sha256", tool, component)
	}
	return image, nil
}

// vpnDriver is one tool on the Authority's host.
type vpnDriver interface {
	// up starts the tool's runtime and registers the Authority as its node.
	up(ctx context.Context) error
	// down removes every device peer the tool holds and its runtime.
	down(ctx context.Context) error
	// issue creates one device's join material; it runs under the ledger lock
	// and only for an active device. The answer carries the secret once.
	issue(ctx context.Context, deviceID string) (identity.HomeVPNPeer, map[string]any, error)
	// live lists the tool's device nodes.
	live(ctx context.Context) ([]identity.HomeVPNLiveNode, error)
	// remove deletes nodes and join keys; a node or key already gone is no
	// error.
	remove(ctx context.Context, removals identity.HomeVPNRemovals) error
	// control is the tool's control endpoint the peer service carries, or nil.
	control() http.Handler
	// guard (re)applies the tool's confinement from the current ledger.
	guard(ctx context.Context) error
	// probeFrom reports whether a probe from this source came through the
	// tool (for tools whose binding is not by source address).
	probeFrom(ctx context.Context, source netip.Addr) bool
}

type vpnHost struct {
	root      string
	selection identity.HomeVPNSelection
	site      netip.Addr
	domain    string
}

func loadVPNHost(root string) (vpnHost, error) {
	selection, err := identity.LoadHomeVPNSelection(root)
	if err != nil {
		return vpnHost{}, err
	}
	return loadVPNHostFor(root, selection)
}

var vpnPlainPath = regexp.MustCompile(`^/[A-Za-z0-9/._-]+$`)

func loadVPNHostFor(root string, selection identity.HomeVPNSelection) (vpnHost, error) {
	// The workspace path lands in Compose, systemd and nftables text; it
	// must be absolute and plain.
	root, err := filepath.Abs(root)
	if err != nil {
		return vpnHost{}, err
	}
	if !vpnPlainPath.MatchString(root) {
		return vpnHost{}, errors.New("VPN add-on: the workspace path must hold only letters, digits, '/', '.', '_' and '-'")
	}
	raw, err := localevidence.BasementLANDNSResolverAddress(root)
	if err != nil {
		return vpnHost{}, fmt.Errorf("VPN add-on: no node site address in custody (apply the StackKit first): %w", err)
	}
	site, err := netip.ParseAddr(raw)
	if err != nil || !site.Is4() {
		return vpnHost{}, errors.New("VPN add-on: the node site address must be IPv4")
	}
	host := vpnHost{root: root, selection: selection, site: site}
	if address, addressErr := localevidence.LocalIdentityRuntimeAddress(root); addressErr == nil {
		host.domain = address.Domain
	}
	return host, nil
}

// localOnly reports a homelab declared local-only, which lab.home and its
// isolated child zones are by contract (homelab identity target §5).
func (h vpnHost) localOnly() bool { return resolvedplan.IsLocalOnlyZone(h.domain) }

func (h vpnHost) dir(parts ...string) string {
	return filepath.Join(append([]string{h.root, filepath.FromSlash(identity.HomeVPNCustodyDir)}, parts...)...)
}

// peerServiceOrigins are the origins a device's proof may name: the node
// site address and, where the Owner declared it, the public address.
func (h vpnHost) peerServiceOrigins() []string {
	origins := []string{"https://" + net.JoinHostPort(h.site.String(), strconv.Itoa(identity.HomeVPNPeerServicePort))}
	if public := h.publicPeerService(); public != "" {
		origins = append(origins, public)
	}
	return origins
}

// publicPeerService is the peer service's public origin: Headscale's control
// endpoint is the peer service itself, WireGuard's peer service shares the
// UDP endpoint's host.
func (h vpnHost) publicPeerService() string {
	host, port, err := net.SplitHostPort(h.selection.Endpoint)
	if err != nil {
		return ""
	}
	switch h.selection.Tool {
	case identity.HomeVPNToolWireGuard:
		port = strconv.Itoa(identity.HomeVPNPeerServicePort)
	case identity.HomeVPNToolHeadscale:
	default:
		return ""
	}
	if port == "443" {
		return "https://" + vpnURLHost(host)
	}
	return "https://" + net.JoinHostPort(host, port)
}

func vpnURLHost(host string) string {
	if address, err := netip.ParseAddr(host); err == nil && address.Is6() {
		return "[" + host + "]"
	}
	return host
}

func (h vpnHost) endpointHost() string {
	host, _, err := net.SplitHostPort(h.selection.Endpoint)
	if err != nil {
		return ""
	}
	return host
}

func (h vpnHost) probeURL() string {
	return "https://" + net.JoinHostPort(h.site.String(), strconv.Itoa(identity.HomeVPNPeerServicePort)) + identity.HomeVPNConfirmPath
}

func (h vpnHost) dnsHint() map[string]any {
	if !h.localOnly() {
		return nil
	}
	return map[string]any{"servers": []string{h.site.String()}, "domains": []string{h.domain}}
}

func newVPNDriver(h vpnHost) (vpnDriver, error) {
	switch h.selection.Tool {
	case identity.HomeVPNToolWireGuard:
		return wireguardVPNDriver{h: h}, nil
	case identity.HomeVPNToolHeadscale:
		return &headscaleVPNDriver{h: h}, nil
	case identity.HomeVPNToolTailscale:
		return &tailscaleVPNDriver{h: h, api: tailscaleAPIBase, client: &http.Client{Timeout: 30 * time.Second}}, nil
	case identity.HomeVPNToolPangolin:
		return &pangolinVPNDriver{h: h, client: &http.Client{Timeout: 30 * time.Second}}, nil
	}
	return nil, fmt.Errorf("VPN add-on: unknown tool %q", h.selection.Tool)
}

// ---- WireGuard --------------------------------------------------------------

type wireguardVPNDriver struct{ h vpnHost }

func (d wireguardVPNDriver) up(ctx context.Context) error {
	_, err := ensureHomeOverlayInterface(ctx, d.h.root, time.Now())
	return err
}

func (d wireguardVPNDriver) down(ctx context.Context) error { return teardownHomeOverlayInterface(ctx) }

func (wireguardVPNDriver) issue(context.Context, string) (identity.HomeVPNPeer, map[string]any, error) {
	return identity.HomeVPNPeer{}, nil, errors.New("VPN add-on: WireGuard peers are bound by their public key")
}
func (wireguardVPNDriver) live(context.Context) ([]identity.HomeVPNLiveNode, error) { return nil, nil }
func (wireguardVPNDriver) remove(context.Context, identity.HomeVPNRemovals) error   { return nil }
func (wireguardVPNDriver) control() http.Handler                                    { return nil }

// guard is applied by every resync of the interface.
func (wireguardVPNDriver) guard(context.Context) error { return nil }

// WireGuard binds by the source address of the device's own peer.
func (wireguardVPNDriver) probeFrom(context.Context, netip.Addr) bool { return false }
