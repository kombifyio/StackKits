package nativehost

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/kombifyio/stackkits/internal/federationdataplane"
)

// The kernel forgets the WireGuard interface and the guard at a restart. The
// boot unit brings back the link the last successful Apply left: it runs the
// relay's root-owned binary as root, reads the link custody where it lies and
// is the only thing that starts the relay at boot.
const (
	federationLinkBootUnit     = "stackkit-federation-link.service"
	federationLinkBootUnitPath = "/etc/systemd/system/" + federationLinkBootUnit
	// federationLinkBootWants is what `systemctl enable` creates for the unit.
	federationLinkBootWants = "/etc/systemd/system/multi-user.target.wants/" + federationLinkBootUnit
)

// ErrLinkNotRestored: this node has no link that may come back by itself. A
// new lease or Apply brings it back.
var ErrLinkNotRestored = errors.New("link_not_restored: this node has no inter-site link to bring up after a restart")

// errLinkClockUnsynchronized: the kernel does not vouch for its time yet, so
// nothing can be said about the lease. It is tried again.
var errLinkClockUnsynchronized = errors.New("link_clock_unsynchronized: this node's clock is not synchronized yet, so the link stays closed; a new link lease or stackkit apply also brings it back")

// linkBootUnit retries on a failure that can pass, such as a Docker that is
// not up yet. A link that must not come back ends the unit without an error.
func linkBootUnit(root string) ([]byte, error) {
	absolute, err := filepath.Abs(root)
	if err != nil {
		return nil, err
	}
	if strings.ContainsAny(absolute, " \t\n\"'%$\\") {
		return nil, errors.New("federation: the workspace path holds characters a systemd unit cannot carry; move it to a plain path")
	}
	return []byte("[Unit]\nDescription=StackKits inter-site link: bring the link of the last Apply up after a restart\n" +
		"After=network-online.target time-sync.target nftables.service stackkit-host-firewall.service " + cloudHostFirewallUnitName + " docker.service\nWants=network-online.target\n" +
		"RequiresMountsFor=" + absolute + "\n\n" +
		"[Service]\nType=oneshot\nRemainAfterExit=yes\n" +
		"ExecStart=" + federationDataplaneBinary + " --mode=federation-link-restore --base-dir " + absolute + "\n" +
		"Restart=on-failure\nRestartSec=15\nTimeoutStartSec=120\nUMask=0077\n" +
		"NoNewPrivileges=true\nPrivateTmp=true\nProtectSystem=true\nRestrictAddressFamilies=AF_INET AF_INET6 AF_NETLINK AF_UNIX\n\n" +
		"[Install]\nWantedBy=multi-user.target\n"), nil
}

// haltLinkBoot ends a boot unit that is still trying, so it never works on the
// link beside its caller. disable also keeps it from the next boot. Both work
// whatever is left of the unit: systemd may still run one whose file is gone,
// or not know one whose file an interrupted Apply has written.
func (o *OSFederationLinkOperations) haltLinkBoot(ctx context.Context, disable bool) error {
	if disable {
		if err := os.Remove(o.hostPath(federationLinkBootWants)); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
	}
	return o.haltUnit(ctx, federationLinkBootUnit)
}

// restorableLink is the custody of the link the relay's descriptor names, when
// it may come back without Apply: activated by it, its member still pinned and
// its lease in force. Everything else is ErrLinkNotRestored, except a clock
// that cannot judge the lease: after a start a host may hold any time, at which
// an ended lease looks valid or a valid one ended. synchronized says that the
// caller may trust the clock.
func (o *OSFederationLinkOperations) restorableLink(ctx context.Context, synchronized bool) (federationLinkCustody, federationdataplane.Descriptor, error) {
	refuse := func(reason error) (federationLinkCustody, federationdataplane.Descriptor, error) {
		return federationLinkCustody{}, federationdataplane.Descriptor{}, fmt.Errorf("%w: %w", ErrLinkNotRestored, reason)
	}
	descriptor, present, err := o.installedDataplane(ctx)
	if err != nil {
		return refuse(err)
	}
	if !present || !descriptor.Active {
		return refuse(errors.New("its relay is not installed or was stopped"))
	}
	id, err := loadLinkLocalIdentity(o.root)
	if err != nil {
		return refuse(err)
	}
	records, err := activatedFederationLinkCustodies(o.root, id)
	if err != nil {
		return refuse(err)
	}
	for _, record := range records {
		if WireGuardFabricInterface(record.FabricRef) != descriptor.Link {
			continue
		}
		if record.SiteKind == "home" {
			if err := peerStillAdmitted(o.root, record); err != nil {
				return refuse(err)
			}
		}
		if !synchronized {
			return federationLinkCustody{}, federationdataplane.Descriptor{}, errLinkClockUnsynchronized
		}
		now := time.Now()
		if _, err := leaseGuardTimeout(record, now); err != nil {
			return refuse(err)
		}
		issued, err := exactFederationLinkTime(record.Lease.IssuedAt)
		if err != nil {
			return refuse(err)
		}
		if issued.After(now.Add(federationLinkLeaseAhead)) {
			return federationLinkCustody{}, federationdataplane.Descriptor{}, errors.New("federation: this node's clock is behind the link lease; waiting for the time")
		}
		return record, descriptor, nil
	}
	return refuse(errors.New("no activated link custody"))
}

// RestoreInterSiteLink brings the link of the last successful Apply back after
// a restart: interface, guard and relay, in that order, and reads them back.
// The custody stays as it is, also after a failure, so a later attempt can
// succeed; a failed attempt leaves the interface down and the relay stopped and
// not admitted. It waits for a synchronized clock.
func (o *OSFederationLinkOperations) RestoreInterSiteLink(ctx context.Context) (string, error) {
	o.mu.Lock()
	defer o.mu.Unlock()
	return o.restoreLink(ctx, o.clockSynchronized())
}

// reopenLink brings the link back for a lease that was just installed. Its
// check found the clock between the lease's issue and end, which is what Apply
// relies on too, so a host that never reports a synchronized clock has this
// way back. After a failure the boot unit goes on trying.
func (o *OSFederationLinkOperations) reopenLink(ctx context.Context) error {
	_, err := o.restoreLink(ctx, true)
	if err != nil && !errors.Is(err, ErrLinkNotRestored) {
		_, _ = o.run(ctx, nil, "systemctl", "restart", "--no-block", federationLinkBootUnit)
	}
	return err
}

func (o *OSFederationLinkOperations) restoreLink(ctx context.Context, synchronized bool) (link string, err error) {
	record, installed, err := o.restorableLink(ctx, synchronized)
	if err != nil {
		return "", err
	}
	want, err := o.dataplaneDescriptor(ctx, record)
	if err != nil {
		return "", err
	}
	if !sameDataplane(installed, want) {
		return "", ErrLinkDataplaneChanged
	}
	name := installed.Link
	if err := o.ensureInterface(ctx, record); err != nil {
		return "", err
	}
	defer func() {
		if err != nil {
			cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
			defer cancel()
			relayErr := errors.Join(o.haltDataplane(cleanup), o.closeRelay(cleanup, installed))
			_, linkErr := o.run(cleanup, nil, "ip", "link", "set", "dev", name, "down")
			err = errors.Join(err, relayErr, linkErr)
		}
	}()
	if err = o.verifyInterface(ctx, record, false); err != nil {
		return "", err
	}
	if _, err = o.run(ctx, nil, "ip", "link", "set", "dev", name, "down"); err != nil {
		return "", err
	}
	opened, err := o.openLinkHostFirewall(ctx, record)
	defer func() {
		// A failed restore takes back the firewall rules this run opened.
		if err != nil {
			cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
			defer cancel()
			err = errors.Join(err, opened.undo(cleanup, o))
		}
	}()
	if err != nil {
		return "", err
	}
	if err = o.raiseLink(ctx, record, true); err != nil {
		return "", err
	}
	if err = o.writeDescriptor(ctx, want); err != nil {
		return "", err
	}
	if err = o.admitRelay(ctx, record, want); err != nil {
		return "", err
	}
	if err = o.startDataplane(ctx, want); err != nil {
		return "", err
	}
	if err = o.verifyGuard(ctx, record, time.Now()); err != nil {
		return "", err
	}
	return name, o.verifyInterface(ctx, record, true)
}
