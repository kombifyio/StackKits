package localbackupruntime

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/kombifyio/stackkits/internal/backupexec"
	"github.com/kombifyio/stackkits/internal/backuplifecycle"
	"github.com/kombifyio/stackkits/internal/localbackuppolicy"
)

// A service that ended by itself is restarted by Docker and can need more than
// one start: Pocket ID refuses to run until its own earlier registration has
// expired, which takes almost two minutes.
const (
	restartSettleTimeout = 3 * time.Minute
	restartSettlePoll    = 2 * time.Second
	restartSettledAfter  = 10 * time.Second
)

// awaitRestarts gives a managed container that Docker is restarting the time to
// come back, so a short restart does not cost the backup. It decides nothing: a
// container that is still restarting afterwards is refused by the caller.
func (r *Runtime) awaitRestarts(ctx context.Context) error {
	deadline := time.Now().Add(restartSettleTimeout)
	for {
		managed, err := r.quiescer.ManagedContainers(ctx)
		if err != nil {
			return err
		}
		settled := !slices.ContainsFunc(managed, func(container backupexec.QuiesceContainer) bool {
			// Between two attempts a crashing container looks like a running one.
			return container.Restarting || container.Running && time.Since(container.StartedAt) < restartSettledAfter
		})
		if settled || !time.Now().Before(deadline) {
			return nil
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(restartSettlePoll):
		}
	}
}

func (r *Runtime) prepareQuiescence(ctx context.Context) (backuplifecycle.SnapshotQuiescence, error) {
	if err := r.awaitRestarts(ctx); err != nil {
		return backuplifecycle.SnapshotQuiescence{}, err
	}
	observed, err := r.quiescer.ManagedContainers(ctx)
	if err != nil {
		return backuplifecycle.SnapshotQuiescence{}, err
	}
	graphDigest, err := r.quiescenceGraphDigest()
	if err != nil {
		return backuplifecycle.SnapshotQuiescence{}, fmt.Errorf("localbackupruntime: bind application graph to quiescence journal: %w", err)
	}
	// Only a fresh journal receives a capture start. Retries retain their
	// original value, including nil in legacy journals; they cannot refresh age.
	startedAt := time.Now().UTC()
	journal := backuplifecycle.SnapshotQuiescence{Phase: "prepared", GraphDigest: graphDigest, CaptureStartedAt: &startedAt}
	for _, runtime := range r.transferRuntimes {
		journal.TransferWorkloads = append(journal.TransferWorkloads, runtime.WorkloadRef)
	}
	if len(r.sourceProjection().MarketplaceServices) != 0 {
		journal.ControlVersion = 1
	}
	for _, container := range observed {
		if r.transferHoldID != nil && container.RestartPolicy != "no" && container.RestartPolicy != "unless-stopped" {
			return backuplifecycle.SnapshotQuiescence{}, errors.New("migration hold requires observed restart policy no or unless-stopped; unsupported restart behavior was not stopped")
		}
		if container.Paused || container.Restarting {
			return backuplifecycle.SnapshotQuiescence{}, fmt.Errorf("localbackupruntime: managed Docker container %q is paused or restarting", container.ID)
		}
		if !container.Running && journal.ControlVersion == 0 {
			continue
		}
		if container.Running && container.Lifecycle == "one-shot" {
			return backuplifecycle.SnapshotQuiescence{}, fmt.Errorf("localbackupruntime: one-shot Docker component %q must complete before snapshot quiescence", container.ComponentRef)
		}
		if container.Running && !backupexec.SupportedStopSignal(container.StopSignal) {
			return backuplifecycle.SnapshotQuiescence{}, fmt.Errorf("localbackupruntime: Docker component %q declares stop signal %q, which snapshot quiescence cannot use; nothing was stopped", container.ComponentRef, container.StopSignal)
		}
		journal.Containers = append(journal.Containers, backuplifecycle.SnapshotQuiescedContainer{
			ID: container.ID, Name: container.Name, WasRunning: container.Running,
			MarketplaceService: container.MarketplaceService, MarketplaceComponent: container.MarketplaceComponent,
			WorkloadRef: container.WorkloadRef, SiteRef: container.SiteRef, NodeRef: container.NodeRef,
			ComposeProject: container.ComposeProject, ComposeService: container.ComposeService,
			ComponentRef: container.ComponentRef, Image: container.Image, StopOrder: container.StopOrder,
			Mounts: snapshotQuiesceMounts(container.Mounts),
		})
		if r.transferHoldID != nil {
			journal.Containers[len(journal.Containers)-1].RestartPolicy = container.RestartPolicy
		}
		if journal.ControlVersion == 1 {
			journal.Controls = append(journal.Controls, backuplifecycle.RuntimeControl{ComponentRef: container.Name, ContainerID: container.ID, WasRunning: container.Running})
		}
	}
	return journal, nil
}

func (r *Runtime) validateQuiescence(ctx context.Context, journal backuplifecycle.SnapshotQuiescence) error {
	if err := validateQuiescencePhase(journal.Phase); err != nil {
		return err
	}
	if journal.Phase == "" && len(journal.Containers) > 0 {
		return errors.New("localbackupruntime: snapshot quiescence journal has containers but no recovery phase")
	}
	if err := r.validateQuiescenceGraph(journal); err != nil {
		return err
	}
	if err := r.awaitRestarts(ctx); err != nil {
		return err
	}
	byID := make(map[string]backuplifecycle.SnapshotQuiescedContainer, len(journal.Containers))
	for _, expected := range quiescenceStopOrder(journal) {
		if journal.ControlVersion == 0 && !expected.WasRunning || expected.ID == "" || expected.Name == "" {
			return errors.New("localbackupruntime: snapshot quiescence journal has incomplete container identity")
		}
		if _, exists := byID[expected.ID]; exists {
			return fmt.Errorf("localbackupruntime: snapshot quiescence journal repeats container %q", expected.ID)
		}
		byID[expected.ID] = expected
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
	}
	managed, err := r.quiescer.ManagedContainers(ctx)
	if err != nil {
		return err
	}
	managedByID := make(map[string]struct{}, len(managed))
	for _, current := range managed {
		managedByID[current.ID] = struct{}{}
		if current.Paused || current.Restarting {
			return fmt.Errorf("localbackupruntime: managed Docker container %q is paused or restarting", current.ID)
		}
		if current.Running {
			if _, expected := byID[current.ID]; !expected {
				return fmt.Errorf("localbackupruntime: running managed Docker container %q was not in the persisted quiescence set", current.ID)
			}
		}
	}
	for expectedID := range byID {
		if _, present := managedByID[expectedID]; !present {
			return fmt.Errorf("localbackupruntime: persisted container %q no longer has its governed writable volume identity", expectedID)
		}
	}
	return nil
}

func exactQuiescedContainer(expected backuplifecycle.SnapshotQuiescedContainer, current backupexec.QuiesceContainer) error {
	if expected.RestartPolicy != "" && expected.RestartPolicy != current.RestartPolicy {
		return errors.New("migration source restart policy changed from signed hold")
	}
	if current.ID != expected.ID || current.Name != expected.Name ||
		current.MarketplaceService != expected.MarketplaceService || current.MarketplaceComponent != expected.MarketplaceComponent ||
		!slices.Equal(snapshotQuiesceMounts(current.Mounts), expected.Mounts) {
		return fmt.Errorf("localbackupruntime: Docker container %q identity or mounts differ from the persisted quiescence set", expected.ID)
	}
	if expected.ComposeProject != "" || current.ComposeProject != "" {
		if current.WorkloadRef != expected.WorkloadRef || current.SiteRef != expected.SiteRef || current.NodeRef != expected.NodeRef ||
			current.ComposeProject != expected.ComposeProject || current.ComposeService != expected.ComposeService ||
			current.ComponentRef != expected.ComponentRef || current.Image != expected.Image || current.StopOrder != expected.StopOrder {
			return fmt.Errorf("localbackupruntime: Docker container %q Compose graph identity differs from the persisted quiescence set", expected.ID)
		}
	}
	return nil
}

func (r *Runtime) validateQuiescenceGraph(journal backuplifecycle.SnapshotQuiescence) error {
	graphDigest, err := r.quiescenceGraphDigest()
	if err != nil {
		return fmt.Errorf("localbackupruntime: validate held application graph for quiescence: %w", err)
	}
	if journal.GraphDigest != graphDigest {
		return fmt.Errorf("localbackupruntime: persisted quiescence graph does not match the held application graph")
	}
	return nil
}

func validateQuiescencePhase(phase string) error {
	switch phase {
	case "", "prepared", "stopped", "snapshot-created", "restored":
		return nil
	default:
		return fmt.Errorf("localbackupruntime: snapshot quiescence journal phase %q cannot be recovered", phase)
	}
}

func snapshotQuiesceMounts(mounts []backupexec.QuiesceMount) []backuplifecycle.SnapshotQuiesceMount {
	converted := make([]backuplifecycle.SnapshotQuiesceMount, len(mounts))
	for index, mount := range mounts {
		converted[index] = backuplifecycle.SnapshotQuiesceMount{
			Type: mount.Type, Name: mount.Name, Source: mount.Source,
			Destination: mount.Destination, RW: mount.RW, Propagation: mount.Propagation,
		}
	}
	return converted
}

func (r *Runtime) quiescenceGraphDigest() (string, error) {
	if len(r.transferRuntimes) == 0 {
		return localbackuppolicy.ApplicationGraphDigest(r.sourceProjection())
	}
	encoded, err := json.Marshal(r.transferRuntimes)
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(encoded)
	return "sha256:" + hex.EncodeToString(sum[:]), nil
}
