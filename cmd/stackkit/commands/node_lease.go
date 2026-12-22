package commands

import (
	"errors"
	"fmt"
	"path/filepath"
	"sync"
	"time"

	"github.com/kombifyio/stackkits/internal/confinedfs"
	"github.com/kombifyio/stackkits/internal/nodelease"
)

// cliNodeLeaseWait bounds how long a CLI writer waits for a short automatic
// hold (one host-exec batch or watchdog cycle) before it reports the node busy.
const cliNodeLeaseWait = 30 * time.Second

var cliNodeLeases = struct {
	sync.Mutex
	held map[string]*cliNodeLease
}{held: map[string]*cliNodeLease{}}

type cliNodeLease struct {
	lease *nodelease.Lease
	depth int
}

// holdCLINodeLease takes the unified node action_lease for workspace as the
// CLI writer. A nested writer in the same process shares the outer hold, so
// one command never refuses itself; the last release frees the flock.
func holdCLINodeLease(workspace string) (func() error, error) {
	absWorkspace, err := filepath.Abs(workspace)
	if err != nil {
		return nil, err
	}
	cliNodeLeases.Lock()
	defer cliNodeLeases.Unlock()
	if held := cliNodeLeases.held[absWorkspace]; held != nil {
		held.depth++
		return releaseCLINodeLease(absWorkspace, held), nil
	}
	lease, err := nodelease.AcquireWithin(absWorkspace, nodelease.ActorCLI, "stackkit-cli", cliNodeLeaseWait)
	if err != nil {
		return nil, err
	}
	held := &cliNodeLease{lease: lease, depth: 1}
	cliNodeLeases.held[absWorkspace] = held
	return releaseCLINodeLease(absWorkspace, held), nil
}

func releaseCLINodeLease(absWorkspace string, held *cliNodeLease) func() error {
	var once sync.Once
	return func() (err error) {
		once.Do(func() {
			cliNodeLeases.Lock()
			defer cliNodeLeases.Unlock()
			held.depth--
			if held.depth > 0 {
				return
			}
			delete(cliNodeLeases.held, absWorkspace)
			err = held.lease.Release()
		})
		return err
	}
}

// withCLINodeLease runs execute under the CLI node action_lease for writers
// that do not pass through withArchitectureV2OutputLock (Compose adoption).
func withCLINodeLease(workspace string, execute func() error) (returnErr error) {
	release, err := holdCLINodeLease(workspace)
	if err != nil {
		if errors.Is(err, confinedfs.ErrOutputLockBusy) {
			return fmt.Errorf("another writer is changing this node; retry when it finishes: %w", err)
		}
		return fmt.Errorf("acquire the node action_lease: %w", err)
	}
	defer func() { returnErr = errors.Join(returnErr, release()) }()
	return execute()
}
