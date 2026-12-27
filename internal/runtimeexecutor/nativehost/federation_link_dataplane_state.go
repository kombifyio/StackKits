package nativehost

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"reflect"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"github.com/kombifyio/stackkits/internal/federationdataplane"
	"github.com/kombifyio/stackkits/internal/identity"
)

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
