package nativehost

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"runtime"
	"strings"
	"sync"
	"time"

	"github.com/kombifyio/stackkits/internal/hostpackages"
)

// linkHandshakeWait bounds how long Verify waits for the peer: one keepalive
// interval of Home (25 s) and one handshake retry (5 s).
const linkHandshakeWait = 30 * time.Second

type OSFederationLinkOperations struct {
	root string
	mu   sync.Mutex
	// runner replaces process execution in tests; nil runs the command.
	runner func(ctx context.Context, input []byte, name string, args ...string) ([]byte, error)
	// hostRoot confines the relay's host files in tests; empty is this host.
	// dial and setHomeFirewall replace the relay's connection and the Home
	// firewall in tests; nil uses them.
	hostRoot string
	// clockSynchronized replaces the kernel's clock state in tests.
	clockSynchronized func() bool
	serverBinary      stackKitServerBinarySource
	dial              func(ctx context.Context, address string) (net.Conn, error)
	setHomeFirewall   func(ctx context.Context, link, address string) error
}

func NewOSFederationLinkOperations(root string) *OSFederationLinkOperations {
	return &OSFederationLinkOperations{root: root, hostRoot: "/", serverBinary: releaseStackKitServerBinary, clockSynchronized: hostClockSynchronized}
}

// linkSystemPath is where the link owner takes its commands from; the
// caller's PATH is never consulted.
var linkSystemPath = []string{"/usr/sbin", "/usr/bin", "/sbin", "/bin"}

var errLinkCustodyChanged = errors.New("federation: the link custody changed during verification; verify again")

// linkSystemCommand resolves name in linkSystemPath, or exec.ErrNotFound.
func linkSystemCommand(name string) (string, error) {
	for _, directory := range linkSystemPath {
		candidate := directory + "/" + name
		if info, err := os.Stat(candidate); err == nil && info.Mode().IsRegular() && info.Mode().Perm()&0o111 != 0 {
			return candidate, nil
		}
	}
	return "", exec.ErrNotFound
}

// run is internal to this owner. Callers supply only typed policy/custody;
// the invocations below never read WireGuard private keys or execute a shell.
func (o *OSFederationLinkOperations) run(ctx context.Context, input []byte, name string, args ...string) ([]byte, error) {
	if o.runner != nil {
		return o.runner(ctx, input, name, args...)
	}
	if runtime.GOOS != "linux" {
		return nil, errors.New("federation: external WireGuard activation requires Linux")
	}
	path, err := linkSystemCommand(name)
	if err != nil {
		return nil, fmt.Errorf("federation: %s operation failed: %w", name, err)
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	command := exec.CommandContext(ctx, path, args...)
	command.Env = []string{"PATH=" + strings.Join(linkSystemPath, ":"), "LANG=C", "LC_ALL=C"}
	command.Stdin = bytes.NewReader(input)
	// Only stdout is the readback: a warning on stderr never reaches a JSON
	// parser. stderr names the cause of a failure.
	output := &cloudHostSecurityBoundedBuffer{remaining: 64 << 10}
	diagnostics := &cloudHostSecurityBoundedBuffer{remaining: 512}
	command.Stdout, command.Stderr = output, diagnostics
	if err := command.Run(); err != nil {
		if text := strings.TrimSpace(diagnostics.String()); text != "" {
			return nil, fmt.Errorf("federation: %s operation failed: %w (%s)", name, err, text)
		}
		return nil, fmt.Errorf("federation: %s operation failed: %w", name, err)
	}
	if output.exceeded {
		return nil, errors.New("federation: OS readback exceeded bound")
	}
	return output.Bytes(), nil
}

// custodyRecord loads this node's link custody v2 for the policy: a record of
// this node for its site, stack, binding and attestation, and an overlay
// scoped to one Home and one Cloud Site. On Home the pin of the bound member
// must still carry the bound member key; on both nodes a lease must be in
// force. The binding itself has no validity window: the lease bounds the
// link.
func (o *OSFederationLinkOperations) custodyRecord(p FederationLinkApplyPolicy) (federationLinkCustody, error) {
	id, err := loadLinkLocalIdentity(o.root)
	if err != nil {
		return federationLinkCustody{}, err
	}
	record, err := loadFederationLinkCustody(o.root, id, p.Binding.FabricRef)
	if err != nil {
		return record, err
	}
	if !custodyBoundToTarget(record, p) || !overlayPolicyScoped(p) {
		return record, errors.New("federation: policy differs from local link custody")
	}
	if record.SiteKind == "home" {
		if err := peerStillAdmitted(o.root, record); err != nil {
			return record, err
		}
	}
	_, err = leaseInForce(record, time.Now())
	return record, err
}

// custodyBoundToTarget reports whether the custody matches the policy's site,
// node, channel, site kind, stack, link and attestation.
func custodyBoundToTarget(record federationLinkCustody, p FederationLinkApplyPolicy) bool {
	return p.SiteRef == record.Binding.SiteRef && p.NodeRef == record.Binding.NodeRef &&
		p.ExecutionChannelRef == record.Binding.ChannelRef && p.SiteKind == record.SiteKind && p.StackID == record.StackID &&
		record.holdsBinding(p.Binding.BindingHash, p.Binding.LinkContractHash) && p.Binding.CustodyAttestationRef == record.CustodyAttestationRef
}

// overlayPolicyScoped reports a WireGuard overlay initiated outbound, scoped
// to declared flows between exactly one Home and one Cloud site, advertising
// no routes.
func overlayPolicyScoped(p FederationLinkApplyPolicy) bool {
	return p.Overlay.Implementation == "wireguard" && p.Overlay.Initiation == "local-outbound" &&
		p.Overlay.TrafficMode == "policy-scoped" && len(p.HomeSiteRefs) == 1 && len(p.CloudSiteRefs) == 1 &&
		!p.Overlay.AdvertiseDefaultRoute && !p.Overlay.AdvertisePrivateSubnets && !p.Overlay.AllowBroadRoutes
}

// EstablishInterSiteLink configures and activates this node's half of the
// link with its relay and reads the configuration back. It does not wait for
// the peer: the other Site may not have applied yet, so the handshake belongs
// to Verify.
func (o *OSFederationLinkOperations) EstablishInterSiteLink(ctx context.Context, p FederationLinkApplyPolicy) (result FederationLinkObservation, err error) {
	o.mu.Lock()
	defer o.mu.Unlock()
	record, err := o.custodyRecord(p)
	if err != nil {
		return result, err
	}
	// Apply refuses a lease with under 60 s left before it touches the host,
	// so an ending lease never downs a running link. The guard checks again
	// under the locks.
	if _, err := leaseGuardTimeout(record, time.Now()); err != nil {
		return result, err
	}
	if err := o.ensureLinkTools(ctx); err != nil {
		return result, err
	}
	name := WireGuardFabricInterface(record.FabricRef)
	if err := o.haltLinkBoot(ctx, false); err != nil {
		return result, err
	}
	if err := o.ensureInterface(ctx, record); err != nil {
		return result, err
	}
	if err := o.verifyInterface(ctx, record, false); err != nil {
		return result, err
	}
	if err := o.reconcileObsolete(ctx, p); err != nil {
		return result, err
	}
	// The relay starts again at the end; it never runs while its interface is
	// down.
	if err := o.haltDataplane(ctx); err != nil {
		return result, err
	}
	if _, err := o.run(ctx, nil, "ip", "link", "set", "dev", name, "down"); err != nil {
		return result, err
	}
	defer func() {
		if err != nil {
			cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
			defer cancel()
			relayErr := o.stopDataplane(cleanup, record.FabricRef)
			_, stopErr := o.run(cleanup, nil, "ip", "link", "set", "dev", name, "down")
			if stopErr == nil {
				stopErr = setFederationLinkActivation(o.root, record.FabricRef, false)
			}
			err = errors.Join(err, relayErr, stopErr)
		}
	}()
	opened, err := o.openLinkHostFirewall(ctx, record)
	defer func() {
		// A failed Apply takes back the firewall rules this run opened.
		if err != nil {
			cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
			defer cancel()
			err = errors.Join(err, opened.undo(cleanup, o))
		}
	}()
	if err != nil {
		return result, err
	}
	if err = o.raiseLink(ctx, record, false); err != nil {
		return result, err
	}
	// The relay needs no answer of the peer: Apply proves that it accepts on
	// this node, and Verify proves the path.
	if err = o.installDataplane(ctx, record); err != nil {
		return result, err
	}
	if result, err = o.observe(ctx, p, FederationLinkConfigured); err != nil {
		return result, err
	}
	return result, o.adoptAppliedBinding(record, p)
}

// ensureLinkTools installs the distribution's wireguard-tools when the wg
// command is absent: a stock server image has the kernel's WireGuard but not
// the command that configures it.
func (o *OSFederationLinkOperations) ensureLinkTools(ctx context.Context) error {
	if o.runner != nil || runtime.GOOS != "linux" {
		return nil
	}
	if _, err := linkSystemCommand("wg"); err == nil {
		return nil
	}
	if _, err := linkSystemCommand("apt-get"); err != nil {
		return errors.New("federation: the wg command is missing on this server; install wireguard-tools and repeat")
	}
	ctx, cancel := context.WithTimeout(ctx, 8*time.Minute)
	defer cancel()
	if err := hostpackages.Install(ctx, runPackageTool, "link-tools", "wireguard-tools"); err != nil {
		return fmt.Errorf("federation: wireguard-tools could not be installed; check that this server is online and repeat: %w", err)
	}
	return nil
}

// adoptAppliedBinding makes the custody name the binding this Apply proved,
// when it held the same link under another StackSpec, and keeps the contract
// hash a record written before it was kept lacks. Peer, addresses, lease and
// activation stay as they are.
func (o *OSFederationLinkOperations) adoptAppliedBinding(record federationLinkCustody, p FederationLinkApplyPolicy) error {
	if record.BindingHash == p.Binding.BindingHash && record.LinkContractHash == p.Binding.LinkContractHash {
		return nil
	}
	return o.withAdmittedCustody(record, func(id linkLocalIdentity, current federationLinkCustody) error {
		current.BindingHash, current.LinkContractHash = p.Binding.BindingHash, p.Binding.LinkContractHash
		return writeFederationLinkCustody(o.root, id, current)
	})
}

func (o *OSFederationLinkOperations) reconcileObsolete(ctx context.Context, p FederationLinkExpectation) error {
	id, err := loadLinkLocalIdentity(o.root)
	if err != nil {
		return err
	}
	previous, err := activatedFederationLinkCustodies(o.root, id)
	if err != nil {
		return err
	}
	for _, record := range previous {
		// Only links this node activated are reconciled; a bound link that
		// was never activated stays untouched.
		if record.FabricRef != p.Binding.FabricRef {
			if err := o.stopInterSiteLink(ctx, record.FabricRef); err != nil {
				return err
			}
		}
	}
	return nil
}

// stopInterSiteLink takes down an obsolete link this node activated, its relay
// first, reads back that it is down and clears its activation. Deleting it is
// `link remove`.
func (o *OSFederationLinkOperations) stopInterSiteLink(ctx context.Context, fabricRef string) error {
	id, err := loadLinkLocalIdentity(o.root)
	if err != nil {
		return err
	}
	if _, err := loadFederationLinkCustody(o.root, id, fabricRef); err != nil {
		return err
	}
	if err := o.stopDataplane(ctx, fabricRef); err != nil {
		return err
	}
	name := WireGuardFabricInterface(fabricRef)
	if _, err := o.run(ctx, nil, "ip", "link", "set", "dev", name, "down"); err != nil {
		return err
	}
	raw, err := o.run(ctx, nil, "ip", "-j", "link", "show", "dev", name)
	if err != nil {
		return err
	}
	var links []struct {
		Flags []string `json:"flags"`
	}
	if err := json.Unmarshal(raw, &links); err != nil {
		return err
	}
	if len(links) != 1 {
		return errors.New("federation: stopped interface missing")
	}
	for _, flag := range links[0].Flags {
		if flag == "UP" {
			return errors.New("federation: interface remained active")
		}
	}
	if err := o.closeLinkHostFirewall(ctx, FederationLinkListenPort); err != nil {
		return err
	}
	return setFederationLinkActivation(o.root, fabricRef, false)
}
