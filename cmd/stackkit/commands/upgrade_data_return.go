package commands

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"

	"github.com/kombifyio/stackkits/internal/backuplifecycle"
	"github.com/kombifyio/stackkits/internal/confinedfs"
	"github.com/kombifyio/stackkits/internal/lifecyclemutation"
	"github.com/kombifyio/stackkits/internal/resolvedplan"
	"github.com/kombifyio/stackkits/internal/restoreactivation"
	"github.com/kombifyio/stackkits/internal/runtimeexecutor/opentofu"
	"github.com/kombifyio/stackkits/internal/upgradelifecycle"
)

// An operation's journal has a fixed size, and one that is full opens for no
// command any more. A return writes two records per volume and the ones of its
// frame: hold, activation, the replay of the prior release and its end. Every
// interrupted replay writes its records again, so a return starts only with room
// for several of them.
const (
	publicUpgradeReturnFrameRecords  = 13
	publicUpgradeReturnReplayRecords = 8
	publicUpgradeReturnRetries       = 10
)

// publicUpgradeDataSession is the lifecycle session that can journal the return
// of the prior data.
type publicUpgradeDataSession interface {
	publicUpgradeLifecycleSession
	BeginUpgradeDataActivation(lifecyclemutation.UpgradeDataActivationAuthority) error
	TransitionUpgradeDataActivation(string, string, lifecyclemutation.UpgradeDataActivationProgress) error
	FinishUpgradeDataActivation() error
	PriorDataReturned() (bool, error)
	RecordRoom() (int, error)
}

// requirePublicUpgradeReplayRoom keeps a retry loop from filling the journal:
// a full one opens for no command any more.
func requirePublicUpgradeReplayRoom(mutation publicUpgradeLifecycleSession) error {
	session, ok := mutation.(interface{ RecordRoom() (int, error) })
	if !ok {
		return nil
	}
	room, err := session.RecordRoom()
	if err != nil {
		return err
	}
	// The replay's own start and the two records that end the operation.
	if needed := publicUpgradeReturnReplayRecords + 3; room < needed {
		return fmt.Errorf("the replay of the prior release was interrupted too often: it needs room for %d journal records and the operation has %d left; it stays as it is", needed, room)
	}
	return nil
}

// publicUpgradeDataReturn brings the data from before the target Apply back
// into the live volumes, so the prior release never opens data the target may
// have changed. It uses the restore point the upgrade staged and verified
// before its first side effect.
type publicUpgradeDataReturn struct {
	workspace string
	session   publicUpgradeDataSession
	runtime   restoreactivation.Runtime
	authority restoreactivation.Authority
	journal   lifecyclemutation.UpgradeDataActivationAuthority
	// projects are all Compose projects of the home that StackKits runs. The
	// ones in replaced run another payload than the restore point.
	projects, replaced []string
	// targetOnly are runtime directories only the target created.
	targetOnly []string
}

// priorDataReturned reports whether the signed history proves that the live data
// is completely the prior release's again.
func priorDataReturned(mutation publicUpgradeLifecycleSession) (bool, error) {
	session, ok := mutation.(publicUpgradeDataSession)
	if !ok {
		return false, nil
	}
	return session.PriorDataReturned()
}

// admitPublicUpgradeDataReturn proves, without changing anything, that the
// complete prior data can come back: the staged copy is the signed restore
// point's, every volume belongs to an application this return can stop, and the
// staged files are there.
func admitPublicUpgradeDataReturn(
	ctx context.Context,
	workspace string,
	checkpoint publicUpgradeCheckpoint,
	snapshot upgradelifecycle.ExecutorStateSnapshot,
	mutation publicUpgradeLifecycleSession,
) (*publicUpgradeDataReturn, error) {
	session, ok := mutation.(publicUpgradeDataSession)
	if !ok {
		return nil, errors.New("this operation cannot journal the return of its data")
	}
	if len(snapshot.RuntimeOpenTofu) == 0 {
		return nil, errors.New("the restore point names no OpenTofu root to return to")
	}
	staged, err := backuplifecycle.LoadRestoreResultForOperation(workspace, "restore-"+checkpoint.OperationID)
	if err != nil {
		return nil, err
	}
	runtime, err := restoreactivation.NewDockerRuntime(workspace)
	if err != nil {
		return nil, err
	}
	back := &publicUpgradeDataReturn{workspace: workspace, session: session, runtime: runtime}
	err = (upgradelifecycle.ExecutorStateStore{}).WithRuntimeCustody(
		ctx, workspace, snapshot.ID,
		func(ctx context.Context, custody upgradelifecycle.MaterializedRuntimeCustody) error {
			authority, err := custody.BindRestore(staged)
			if err != nil {
				return err
			}
			graph := custody.Graph()
			if err := back.bind(authority, graph); err != nil {
				return err
			}
			if err := back.runtime.Inspect(ctx, back.authority); err != nil {
				return err
			}
			if err := back.runtime.ValidateStaging(ctx, back.authority); err != nil {
				return err
			}
			// The rebased Compose paths end with this callback.
			back.authority.ComposePath, back.authority.ComposeRuntimes = graph.ComposePath, graph.ComposeRuntimes
			return back.compareRuntime(snapshot, graph)
		},
	)
	if err != nil {
		return nil, err
	}
	return back, nil
}

// Only data the signed restore actually staged can be returned. Keep the
// admission of a major upgrade and rollback on the same set of volumes.
func publicUpgradeReturnAuthority(authority restoreactivation.Authority, graph restoreactivation.RuntimeRecoveryGraph) (restoreactivation.Authority, error) {
	governed := map[string]bool{graph.ComposeProject: true}
	for _, runtime := range graph.ComposeRuntimes {
		governed[runtime.Project] = true
		if runtime.Execution != "" {
			return restoreactivation.Authority{}, fmt.Errorf("%s runs outside Docker Compose; its return is not covered", runtime.Project)
		}
	}
	volumes, names := []restoreactivation.Volume{}, []string{}
	for _, volume := range authority.VolumeDetails {
		if volume.MarketplaceService != "" {
			continue
		}
		if volume.ComposeProject != "" && !governed[volume.ComposeProject] {
			return restoreactivation.Authority{}, fmt.Errorf("volume %s belongs to %s, which this return cannot stop", volume.LiveName, volume.ComposeProject)
		}
		volumes, names = append(volumes, volume), append(names, volume.LiveName)
	}
	if len(names) == 0 || !slices.IsSorted(names) {
		return restoreactivation.Authority{}, errors.New("the restore point names no volumes in their recorded order")
	}
	setHash, err := resolvedplan.CanonicalSHA256(names)
	if err != nil {
		return restoreactivation.Authority{}, err
	}
	authority.VolumeDetails, authority.Volumes, authority.ManagedVolumeSetHash = volumes, names, setHash
	return authority, nil
}

func requirePublicUpgradeReturnRoom(room, volumeCount int) error {
	needed := 2*volumeCount + publicUpgradeReturnFrameRecords + publicUpgradeReturnRetries*publicUpgradeReturnReplayRecords
	if room < needed {
		return fmt.Errorf("the return of %d volumes needs room for %d journal records and the operation has %d left", volumeCount, needed, room)
	}
	return nil
}

// bind selects the volumes to return. Data of applications the owner installed
// through the Marketplace stays as it is: a StackKits release does not change
// them.
func (back *publicUpgradeDataReturn) bind(authority restoreactivation.Authority, graph restoreactivation.RuntimeRecoveryGraph) error {
	authority, err := publicUpgradeReturnAuthority(authority, graph)
	if err != nil {
		return err
	}
	if back.session.Record().UpgradeDataActivation == nil {
		room, err := back.session.RecordRoom()
		if err != nil {
			return err
		}
		if err := requirePublicUpgradeReturnRoom(room, len(authority.Volumes)); err != nil {
			return err
		}
	}
	graphHash, err := resolvedplan.CanonicalSHA256(graph)
	if err != nil {
		return err
	}
	back.authority = authority
	back.journal = lifecyclemutation.UpgradeDataActivationAuthority{
		SourceGraphDigest: graphHash, RestoreResultID: authority.RestoreResultID,
		ManagedVolumeSetHash: authority.ManagedVolumeSetHash, LiveVolumes: authority.Volumes,
	}
	return nil
}

// compareRuntime reads what the target left on disk. It is only meaningful
// before the restore point's files are written back, so the containers of a
// replaced project are removed while the data is still on hold: whatever
// containers exist afterwards run exactly the prior payload.
func (back *publicUpgradeDataReturn) compareRuntime(
	snapshot upgradelifecycle.ExecutorStateSnapshot,
	graph restoreactivation.RuntimeRecoveryGraph,
) error {
	type observed struct {
		Project string `json:"project"`
		Compose string `json:"compose"`
		Env     string `json:"env"`
	}
	var target []observed
	known := map[string]bool{}
	for _, runtime := range graph.ComposeRuntimes {
		compose, err := runtimeFileSHA256(back.workspace, runtime.Path)
		if err != nil {
			return err
		}
		environment := ""
		if runtime.EnvironmentPath != "" {
			if environment, err = runtimeFileSHA256(back.workspace, runtime.EnvironmentPath); err != nil {
				return err
			}
		}
		known[path.Dir(runtime.Path)] = true
		target = append(target, observed{runtime.Project, compose, environment})
		back.projects = append(back.projects, runtime.Project)
		if compose != runtime.Digest || environment != runtime.EnvironmentDigest {
			back.replaced = append(back.replaced, runtime.Project)
		}
	}
	captured := map[string]bool{}
	for _, root := range snapshot.RuntimeOpenTofu {
		captured[root.Root] = true
	}
	current, err := upgradelifecycle.ListOpenTofuRootDirs(back.workspace)
	if err != nil {
		return err
	}
	for _, root := range current {
		directory := path.Dir(root.Root)
		if captured[root.Root] || known[directory] {
			continue
		}
		if marker := root.Marker; marker != nil {
			// A contract root owns no containers and stays for the next upgrade.
			if marker.Kind == opentofu.RootKindModule {
				continue
			}
			if opentofu.IsPlatformProviderExecution(marker.Execution) {
				return fmt.Errorf("%s runs on another platform; its return is not covered", root.Root)
			}
			target = append(target, observed{Project: marker.ComposeProject})
			back.projects = append(back.projects, marker.ComposeProject)
			back.replaced = append(back.replaced, marker.ComposeProject)
		} else if path.Base(path.Dir(directory)) == opentofu.ModulesDir {
			continue // also a contract root, only prepared
		}
		// Without a marker the target only prepared the root: nothing of it ran.
		back.targetOnly = append(back.targetOnly, directory)
	}
	if back.journal.TargetTopologyDigest, err = resolvedplan.CanonicalSHA256(back.projects); err != nil {
		return err
	}
	back.journal.TargetCustodyDigest, err = resolvedplan.CanonicalSHA256(target)
	return err
}

// run stops the home, puts the prior data back volume by volume and hands the
// operation to the replay of the prior release. Every step is journaled before
// it starts, and an interrupted return continues at its open volume.
func (back *publicUpgradeDataReturn) run(ctx context.Context) error {
	record := back.session.Record()
	if state := record.UpgradeDataActivation; state == nil {
		if err := back.session.BeginUpgradeDataActivation(back.journal); err != nil {
			return fmt.Errorf("start the return of the prior data: %w", err)
		}
	} else if state.Authority.SourceGraphDigest != back.journal.SourceGraphDigest ||
		state.Authority.RestoreResultID != back.journal.RestoreResultID ||
		state.Authority.ManagedVolumeSetHash != back.journal.ManagedVolumeSetHash {
		return errors.New("the interrupted return belongs to another restore point")
	}
	// Repeated after an interruption: a restarted server starts containers.
	for _, project := range back.projects {
		if err := restoreactivation.HoldApplicationProject(ctx, back.workspace, back.authority, project); err != nil {
			return err
		}
	}
	if err := holdOtherContainers(ctx, back.workspace, record.OperationID, back.authority); err != nil {
		return err
	}
	for _, project := range back.replaced {
		if err := restoreactivation.RemoveHeldProject(ctx, back.workspace, project); err != nil {
			return err
		}
	}
	state := *back.session.Record().UpgradeDataActivation
	phase := back.session.Record().Phase
	progress := lifecyclemutation.UpgradeDataActivationProgress{
		CompletedPrefix: append([]string{}, state.CompletedPrefix...), InFlight: state.InFlight,
	}
	transition := func(next string) error {
		if err := back.session.TransitionUpgradeDataActivation(phase, next, progress); err != nil {
			return err
		}
		phase = next
		return nil
	}
	if phase == lifecyclemutation.PhaseRollbackDataQuiesceStarted {
		if err := transition(lifecyclemutation.PhaseRollbackDataQuiesced); err != nil {
			return err
		}
	}
	if phase != lifecyclemutation.PhaseRollbackDataActivationSucceeded {
		for _, volume := range back.authority.VolumeDetails[len(progress.CompletedPrefix):] {
			if progress.InFlight == nil {
				progress.InFlight = &lifecyclemutation.UpgradeDataActivationStep{Volume: volume.LiveName}
				if err := transition(lifecyclemutation.PhaseRollbackDataCopyStarted); err != nil {
					return err
				}
			}
			if _, err := restoreactivation.ActivateStagedVolume(ctx, back.runtime, back.authority, volume); err != nil {
				return fmt.Errorf("return the data of %s: %w", volume.LiveName, err)
			}
			progress.InFlight = nil
			progress.CompletedPrefix = append(progress.CompletedPrefix, volume.LiveName)
			if err := transition(lifecyclemutation.PhaseRollbackDataCopySucceeded); err != nil {
				return err
			}
		}
		if err := transition(lifecyclemutation.PhaseRollbackDataActivationSucceeded); err != nil {
			return err
		}
	}
	if err := back.forgetTarget(); err != nil {
		return err
	}
	// The list stays as it is: the end of the return looks at each one again and
	// reports those that do not run then.
	if _, err := editHeldContainers(back.workspace, record.OperationID, func(held []restoreactivation.HeldContainer) []restoreactivation.HeldContainer {
		restoreactivation.RestartContainers(ctx, back.workspace, held)
		return held
	}); err != nil {
		return err
	}
	return back.session.FinishUpgradeDataActivation()
}

// publicUpgradeHeldRoot keeps, per operation, the containers outside StackKits
// that a return stopped. The list is written before they stop, so an interrupted
// return still knows them.
const publicUpgradeHeldRoot = ".stackkit/upgrades/held"

// holdOtherContainers stops every running container that still uses a volume of
// the return: none of the home's own projects starts it again.
func holdOtherContainers(ctx context.Context, workspace, operationID string, authority restoreactivation.Authority) error {
	running, err := restoreactivation.VolumeContainers(ctx, workspace, authority)
	if err != nil || len(running) == 0 {
		return err
	}
	if _, err := editHeldContainers(workspace, operationID, func(held []restoreactivation.HeldContainer) []restoreactivation.HeldContainer {
		for _, container := range running {
			if !slices.Contains(held, container) {
				held = append(held, container)
			}
		}
		return held
	}); err != nil {
		return fmt.Errorf("record the containers the return stops: %w", err)
	}
	return restoreactivation.StopContainers(ctx, workspace, running)
}

// restartHeldContainers starts the containers holdOtherContainers stopped and
// returns the names of those that do not run. They stay on the list, so another
// call tries them again.
func restartHeldContainers(ctx context.Context, workspace, operationID string) ([]string, error) {
	var names []string
	_, err := editHeldContainers(workspace, operationID, func(held []restoreactivation.HeldContainer) []restoreactivation.HeldContainer {
		stopped := restoreactivation.RestartContainers(ctx, workspace, held)
		for _, container := range stopped {
			names = append(names, container.Name)
		}
		return stopped
	})
	return names, err
}

func notRestartedText(names []string) string {
	return "not started again: " + strings.Join(names, ", ")
}

// editHeldContainers replaces the recorded list with what edit returns.
func editHeldContainers(
	workspace, operationID string,
	edit func([]restoreactivation.HeldContainer) []restoreactivation.HeldContainer,
) (held []restoreactivation.HeldContainer, returnErr error) {
	root, err := confinedfs.Open(workspace)
	if err != nil {
		return nil, err
	}
	defer func() { returnErr = errors.Join(returnErr, root.Close()) }()
	transaction, err := root.BeginTransaction()
	if err != nil {
		return nil, err
	}
	defer func() { returnErr = errors.Join(returnErr, transaction.Close()) }()
	view, err := root.View(".")
	if err != nil {
		return nil, err
	}
	file := publicUpgradeHeldRoot + "/" + operationID + ".json"
	raw, info, err := transaction.ReadStableBounded(file, 1<<20)
	switch {
	case err == nil:
		if err := decodeUpgradeExactJSON(raw, &held); err != nil {
			return nil, fmt.Errorf("read the containers the return stopped: %w", err)
		}
	case !errors.Is(err, os.ErrNotExist):
		return nil, err
	}
	next := edit(slices.Clone(held))
	if slices.Equal(next, held) {
		return next, nil
	}
	if len(next) == 0 {
		return nil, transaction.RemoveRegularFile(file, info)
	}
	canonical, err := resolvedplan.CanonicalJSON(next)
	if err != nil {
		return nil, err
	}
	if err := transaction.MkdirAll(publicUpgradeHeldRoot, 0o700); err != nil {
		return nil, err
	}
	// Replaced as a whole: an interruption leaves the old list or the new one.
	_, err = view.WriteAtomic0600(file, canonical)
	return next, err
}

// forgetTarget removes what only the interrupted target Apply can continue: its
// progress, and the runtime directories of applications the prior release does
// not have. Their data volumes stay.
func (back *publicUpgradeDataReturn) forgetTarget() (returnErr error) {
	root, err := confinedfs.Open(back.workspace)
	if err != nil {
		return err
	}
	defer func() { returnErr = errors.Join(returnErr, root.Close()) }()
	transaction, err := root.BeginTransaction()
	if err != nil {
		return err
	}
	defer func() { returnErr = errors.Join(returnErr, transaction.Close()) }()
	_, info, err := transaction.ReadStableBounded(applyCheckpointPath, 1<<20)
	if err == nil {
		err = transaction.RemoveRegularFile(applyCheckpointPath, info)
	}
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("retire the progress of the target Apply: %w", err)
	}
	for _, directory := range back.targetOnly {
		if err := transaction.RemoveTree(directory); err != nil {
			return fmt.Errorf("remove the target's %s: %w", directory, err)
		}
	}
	return nil
}

// runtimeFileSHA256 is the digest of one runtime file, or "" when the target
// removed it.
func runtimeFileSHA256(workspace, relative string) (string, error) {
	digest, err := executableFileSHA256(filepath.Join(workspace, filepath.FromSlash(relative)))
	if errors.Is(err, os.ErrNotExist) {
		return "", nil
	}
	return digest, err
}

// startPriorRuntimes brings every runtime of the prior release up again: the
// containers the return only stopped, and the ones it removed. The prior Apply
// and Verify run afterwards and decide, so a runtime that does not start yet is
// left to them.
func startPriorRuntimes(ctx context.Context, workspace string, snapshot upgradelifecycle.ExecutorStateSnapshot) error {
	var graph restoreactivation.RuntimeRecoveryGraph
	if err := (upgradelifecycle.ExecutorStateStore{}).WithRuntimeCustody(
		ctx, workspace, snapshot.ID,
		func(_ context.Context, custody upgradelifecycle.MaterializedRuntimeCustody) error {
			graph = custody.Graph()
			return nil
		},
	); err != nil {
		return err
	}
	for _, runtime := range graph.ComposeRuntimes {
		if err := restoreactivation.StartHeldRuntime(ctx, workspace, runtime); err != nil {
			if ctx.Err() != nil {
				return err
			}
			printWarning("%v", err)
		}
	}
	return nil
}
