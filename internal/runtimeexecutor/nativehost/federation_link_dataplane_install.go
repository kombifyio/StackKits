package nativehost

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/kombifyio/stackkits/internal/federationdataplane"
)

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
