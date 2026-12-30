package localbackupruntime

import (
	"context"
	"errors"
	"fmt"
	"sort"

	"github.com/kombifyio/stackkits/internal/backupexec"
	"github.com/kombifyio/stackkits/internal/backuplifecycle"
	"github.com/kombifyio/stackkits/internal/docker"
)

func (r *Runtime) stopQuiescence(ctx context.Context, journal backuplifecycle.SnapshotQuiescence) error {
	if err := r.validateQuiescence(ctx, journal); err != nil {
		return err
	}
	for _, expected := range quiescenceStopOrder(journal) {
		current, err := r.quiescer.InspectContainer(ctx, expected.ID)
		if err != nil {
			return err
		}
		if current.Running {
			if err := r.quiescer.StopContainer(ctx, current.ID); err != nil {
				return err
			}
		} else if err := backupexec.ValidateCleanDockerStop(current); err != nil {
			return fmt.Errorf("localbackupruntime: journaled writer %q is not cleanly stopped: %w", current.ID, err)
		}
	}
	managed, err := r.quiescer.ManagedContainers(ctx)
	if err != nil {
		return err
	}
	for _, current := range managed {
		if current.Paused || current.Restarting {
			return fmt.Errorf("localbackupruntime: managed Docker container %q is paused or restarting", current.ID)
		}
		if current.Running {
			return fmt.Errorf("localbackupruntime: managed Docker container %q remains running during snapshot", current.ID)
		}
	}
	return nil
}

func (r *Runtime) restoreQuiescence(journal backuplifecycle.SnapshotQuiescence, persist func(backuplifecycle.SnapshotQuiescence) error) error {
	if err := validateQuiescencePhase(journal.Phase); err != nil {
		return err
	}
	if journal.Phase == "" {
		if len(journal.Containers) > 0 {
			return errors.New("localbackupruntime: snapshot quiescence journal has containers but no recovery phase")
		}
		return nil
	}
	if r == nil || r.quiescer == nil {
		return errors.New("localbackupruntime: snapshot quiescer is unavailable for cleanup")
	}
	if persist == nil {
		return errors.New("localbackupruntime: snapshot quiescence journal callback is required for cleanup")
	}
	if err := r.validateQuiescenceGraph(journal); err != nil {
		return err
	}
	// Manager-owned starts can wait for declared component health. Resuming the
	// writer graph needs the lifecycle budget, not one quick engine-call budget.
	ctx, cancel := context.WithTimeout(context.Background(), backupexec.LongOperationTimeout)
	defer cancel()
	if err := r.awaitRestarts(ctx); err != nil {
		return err
	}
	expectedByID := make(map[string]backuplifecycle.SnapshotQuiescedContainer, len(journal.Containers))
	for _, expected := range journal.Containers {
		expectedByID[expected.ID] = expected
	}
	managed, err := r.quiescer.ManagedContainers(ctx)
	if err != nil {
		return err
	}
	managedByID := make(map[string]backupexec.QuiesceContainer, len(managed))
	for _, current := range managed {
		if current.Paused || current.Restarting {
			return fmt.Errorf("localbackupruntime: managed Docker container %q is paused or restarting", current.ID)
		}
		managedByID[current.ID] = current
		if current.Running {
			if _, expected := expectedByID[current.ID]; !expected {
				return fmt.Errorf("localbackupruntime: running managed Docker container %q was not in the persisted quiescence set", current.ID)
			}
		}
	}
	for expectedID := range expectedByID {
		if _, present := managedByID[expectedID]; !present {
			return fmt.Errorf("localbackupruntime: persisted container %q no longer has its governed writable volume identity", expectedID)
		}
	}
	currentByID := make(map[string]backupexec.QuiesceContainer, len(journal.Containers))
	for _, expected := range journal.Containers {
		current, err := r.quiescer.InspectContainer(ctx, expected.ID)
		if err != nil {
			return err
		}
		if err := exactQuiescedContainer(expected, current); err != nil {
			return err
		}
		if current.Paused || current.Restarting {
			return fmt.Errorf("localbackupruntime: managed Docker container %q is paused or restarting", current.ID)
		}
		currentByID[expected.ID] = current
	}
	if journal.Phase == "prepared" {
		for _, expected := range quiescenceStopOrder(journal) {
			current := currentByID[expected.ID]
			if !current.Running {
				continue
			}
			settled, err := r.settleQuiescenceStop(ctx, expected)
			if err != nil {
				return err
			}
			currentByID[expected.ID] = settled
		}
	}
	// One application that does not start keeps no other one stopped. A start
	// that was cut off at its bound is asked for once more after all others:
	// StartContainer looks at the exact container first, and without this it
	// would stay stopped until the next backup.
	var failed error
	var cutOff []string
	for _, expected := range quiescenceRestoreOrder(journal) {
		current := currentByID[expected.ID]
		if expected.WasRunning && !current.Running {
			if backupexec.IsSuccessfulOneShotCompletion(current) {
				continue
			}
			if current.Lifecycle == "one-shot" {
				failed = errors.Join(failed, fmt.Errorf("localbackupruntime: recovery-required: one-shot Docker component %q cannot be restarted from the quiescence journal", current.ComponentRef))
				continue
			}
			if err := r.quiescer.StartContainer(ctx, current.ID); errors.Is(err, docker.ErrCommandBoundEnded) {
				cutOff = append(cutOff, current.ID)
			} else {
				failed = errors.Join(failed, err)
			}
		}
	}
	for _, id := range cutOff {
		failed = errors.Join(failed, r.quiescer.StartContainer(ctx, id))
	}
	if failed != nil {
		return failed
	}
	journal.Phase = "restored"
	if err := persist(journal); err != nil {
		return err
	}
	return nil
}

func (r *Runtime) settleQuiescenceStop(ctx context.Context, expected backuplifecycle.SnapshotQuiescedContainer) (backupexec.QuiesceContainer, error) {
	var current backupexec.QuiesceContainer
	var lastStopErr error
	for attempt := 0; attempt < 2; attempt++ {
		var err error
		current, err = r.quiescer.InspectContainer(ctx, expected.ID)
		if err != nil {
			return backupexec.QuiesceContainer{}, err
		}
		if err := exactQuiescedContainer(expected, current); err != nil {
			return backupexec.QuiesceContainer{}, err
		}
		if current.Paused || current.Restarting {
			return backupexec.QuiesceContainer{}, fmt.Errorf("localbackupruntime: managed Docker container %q is paused or restarting", current.ID)
		}
		if !current.Running {
			return current, nil
		}
		stopErr := r.quiescer.StopContainer(ctx, current.ID)
		if stopErr != nil {
			lastStopErr = stopErr
		}
		current, err = r.quiescer.InspectContainer(ctx, expected.ID)
		if err != nil {
			return backupexec.QuiesceContainer{}, err
		}
		if err := exactQuiescedContainer(expected, current); err != nil {
			return backupexec.QuiesceContainer{}, err
		}
		if current.Paused || current.Restarting {
			return backupexec.QuiesceContainer{}, fmt.Errorf("localbackupruntime: managed Docker container %q is paused or restarting", current.ID)
		}
		if !current.Running {
			return current, nil
		}
	}
	if lastStopErr != nil {
		return backupexec.QuiesceContainer{}, lastStopErr
	}
	return backupexec.QuiesceContainer{}, fmt.Errorf("localbackupruntime: managed Docker container %q remains running during cleanup", expected.ID)
}

func quiescenceRestoreOrder(journal backuplifecycle.SnapshotQuiescence) []backuplifecycle.SnapshotQuiescedContainer {
	ordered := quiescenceStopOrder(journal)
	if journal.GraphDigest == "" {
		return ordered
	}
	for left, right := 0, len(ordered)-1; left < right; left, right = left+1, right-1 {
		ordered[left], ordered[right] = ordered[right], ordered[left]
	}
	return ordered
}

// quiescenceStopOrder derives the mutation order from the held graph-bound
// component metadata. A persisted journal is an identity record and may be
// replayed after a crash; its incidental slice order must not become a second
// ordering authority. Core-only journals retain their historical order.
func quiescenceStopOrder(journal backuplifecycle.SnapshotQuiescence) []backuplifecycle.SnapshotQuiescedContainer {
	ordered := append([]backuplifecycle.SnapshotQuiescedContainer(nil), journal.Containers...)
	if journal.GraphDigest == "" {
		return ordered
	}
	sort.SliceStable(ordered, func(left, right int) bool {
		leftStore, rightStore := ordered[left].MarketplaceService != "", ordered[right].MarketplaceService != ""
		if leftStore != rightStore {
			return leftStore
		}
		leftGraph := ordered[left].ComposeProject != ""
		rightGraph := ordered[right].ComposeProject != ""
		if leftGraph != rightGraph {
			return leftGraph
		}
		if !leftGraph {
			return false
		}
		if ordered[left].StopOrder/1024 != ordered[right].StopOrder/1024 {
			return ordered[left].StopOrder/1024 < ordered[right].StopOrder/1024
		}
		if ordered[left].ComposeProject != ordered[right].ComposeProject {
			return ordered[left].ComposeProject < ordered[right].ComposeProject
		}
		if ordered[left].StopOrder != ordered[right].StopOrder {
			return ordered[left].StopOrder < ordered[right].StopOrder
		}
		if ordered[left].ComponentRef != ordered[right].ComponentRef {
			return ordered[left].ComponentRef < ordered[right].ComponentRef
		}
		return ordered[left].ID < ordered[right].ID
	})
	return ordered
}

func combineQuiescenceErrors(primary, cleanup error) error {
	if primary == nil {
		return cleanup
	}
	if cleanup == nil {
		return primary
	}
	return fmt.Errorf("%v; cleanup failed: %w", primary, cleanup)
}
