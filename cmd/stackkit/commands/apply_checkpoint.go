package commands

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"slices"
	"time"

	"github.com/kombifyio/stackkits/contracts/runtimeexecutor"
	"github.com/kombifyio/stackkits/internal/applyledger"
	"github.com/kombifyio/stackkits/internal/architecturev2"
	"github.com/kombifyio/stackkits/internal/confinedfs"
	"github.com/kombifyio/stackkits/internal/runtimeexecutor/opentofu"
	"github.com/kombifyio/stackkits/internal/runtimeexecutordispatch"
)

const applyCheckpointPath = ".stackkit/runtime/apply-checkpoint.json"

type applyResumeReport struct {
	Resumed      bool     `json:"resumed"`
	SkippedRoots []string `json:"skippedRoots"`
}
type applyCheckpoint struct {
	PlanHash                 string                `json:"planHash"`
	RequestDigest            string                `json:"requestDigest"`
	CompletedRoots           []string              `json:"completedRoots"`
	Release                  *releaseApplyProgress `json:"release,omitempty"`
	existing                 bool
	workspace, node          string
	roots, previous, skipped []string
	tx                       *confinedfs.Transaction
}

// errCheckpointPlanHashMismatch refuses resuming a managed release under another plan.
var errCheckpointPlanHashMismatch = errors.New("interrupted apply checkpoint planHash does not match current ResolvedPlan")

func openApplyCheckpoint(workspace string, tx *confinedfs.Transaction, hash string, roots []string, node string) (*applyCheckpoint, error) {
	cp := &applyCheckpoint{PlanHash: hash, workspace: workspace, node: node, roots: roots, tx: tx}
	raw, info, err := tx.ReadStableBounded(applyCheckpointPath, 1<<20)
	if errors.Is(err, os.ErrNotExist) {
		return cp, nil
	}
	if err != nil {
		return nil, err
	}
	if err = json.Unmarshal(raw, cp); err != nil {
		return nil, err
	}
	if cp.PlanHash != hash {
		if cp.Release != nil {
			return nil, errCheckpointPlanHashMismatch
		}
		// The owner changed the definition after an Apply that did not finish,
		// usually to correct what stopped it. Nothing of the old plan can be
		// resumed, so every root of the new plan is applied, as after any other
		// change. Only the signed progress of a managed release stays bound to
		// its own plan.
		if err := tx.RemoveRegularFile(applyCheckpointPath, info); err != nil {
			return nil, err
		}
		return &applyCheckpoint{PlanHash: hash, workspace: workspace, node: node, roots: roots, tx: tx}, nil
	}
	for _, root := range cp.CompletedRoots {
		if !slices.Contains(roots, root) {
			return nil, fmt.Errorf("checkpoint contains unselected root %q", root)
		}
	}
	cp.existing = true
	cp.previous = slices.Clone(cp.CompletedRoots)
	return cp, nil
}

// restartIfExpired drops the progress of an ordinary Apply whose evidence
// expired. Continuing it is refused for good, and a complete Apply of the same
// plan converges the same roots. A managed release keeps its signed progress.
func (cp *applyCheckpoint) restartIfExpired(ctx context.Context, now time.Time) (*applyCheckpoint, error) {
	if len(cp.previous) == 0 || cp.Release != nil {
		return cp, nil
	}
	journal, err := architecturev2.NewProductApplyFileJournal(cp.workspace)
	if err != nil {
		return nil, err
	}
	expired, err := journal.ProductApplyRecoveryExpired(ctx, cp.RequestDigest, now)
	if err = errors.Join(err, journal.Close()); err != nil || !expired {
		return cp, err
	}
	_, info, err := cp.tx.ReadStable(applyCheckpointPath)
	if err != nil {
		return nil, err
	}
	if err := cp.tx.RemoveRegularFile(applyCheckpointPath, info); err != nil {
		return nil, err
	}
	return &applyCheckpoint{PlanHash: cp.PlanHash, workspace: cp.workspace, node: cp.node, roots: cp.roots, tx: cp.tx}, nil
}
func (cp *applyCheckpoint) context(ctx context.Context) context.Context {
	observer := runtimeexecutordispatch.JournalObserver{Completed: cp.committed}
	if len(cp.previous) > 0 {
		observer.MayRetry = func(target runtimeexecutor.RuntimeTarget) bool {
			root := cp.targetRoot(target)
			return root == "" || !slices.Contains(cp.previous, root)
		}
		observer.BeforeExecute = func(target runtimeexecutor.RuntimeTarget) error {
			if slices.Contains(cp.previous, cp.targetRoot(target)) {
				return fmt.Errorf("completed root lacks verified journal replay; refusing to reapply")
			}
			return nil
		}
	}
	return runtimeexecutordispatch.WithJournalObserver(ctx, observer)
}
func (cp *applyCheckpoint) targetRoot(target runtimeexecutor.RuntimeTarget) string {
	var root string
	if target.RuntimeAdapter != nil {
		root, _ = opentofu.WorkloadRootRelativePath("stackkit-" + target.WorkloadRef + "-" + cp.node)
	} else {
		root, _ = opentofu.ModuleRootRelativePath(target.ModuleRef)
		for _, binding := range opentofu.DefaultModuleBindings() {
			if binding.ModuleRef == target.ModuleRef {
				root, _ = opentofu.RootRelativePath(binding.RuntimeDir)
				break
			}
		}
	}
	return root
}
func (cp *applyCheckpoint) committed(digest string, target runtimeexecutor.RuntimeTarget, replayed bool) error {
	root := cp.targetRoot(target)
	if !slices.Contains(cp.roots, root) {
		return nil
	}
	if replayed && slices.Contains(cp.previous, root) && !slices.Contains(cp.skipped, root) {
		cp.skipped = append(cp.skipped, root)
	}
	if slices.Contains(cp.CompletedRoots, root) {
		return nil
	}
	// A signing or filesystem failure must leave the preceding durable
	// checkpoint as the only in-memory evidence of completed roots.
	next := *cp
	if cp.Release != nil {
		release := *cp.Release
		next.Release = &release
	}
	next.CompletedRoots = append(slices.Clone(cp.CompletedRoots), root)
	next.RequestDigest = digest
	slices.Sort(next.CompletedRoots)
	if err := next.signReleaseProgress(); err != nil {
		return err
	}
	data, err := json.Marshal(&next)
	if err != nil {
		return err
	}
	if err = cp.tx.MkdirAll(".stackkit/runtime", 0700); err != nil {
		return err
	}
	fs, err := confinedfs.Open(cp.workspace)
	if err != nil {
		return err
	}
	defer fs.Close()
	view, err := fs.View(".")
	if err != nil {
		return err
	}
	if _, err = view.WriteAtomic0600(applyCheckpointPath, data); err != nil {
		return err
	}
	cp.Release, cp.CompletedRoots, cp.RequestDigest = next.Release, next.CompletedRoots, next.RequestDigest
	rolloutEvent("apply.root", "completed", "OpenTofu root completed", map[string]string{"root": root})
	return nil
}
func (cp *applyCheckpoint) resumeReport() *applyResumeReport {
	if len(cp.skipped) == 0 {
		return nil
	}
	slices.Sort(cp.skipped)
	return &applyResumeReport{true, cp.skipped}
}
func (cp *applyCheckpoint) finish(afterApply func(func() error)) error {
	if len(cp.CompletedRoots) == 0 {
		return nil
	}
	_, info, err := cp.tx.ReadStable(applyCheckpointPath)
	if err != nil {
		return err
	}
	if afterApply == nil {
		return cp.tx.RemoveRegularFile(applyCheckpointPath, info)
	}
	workspace := cp.workspace
	afterApply(func() error {
		fs, err := confinedfs.Open(workspace)
		if err != nil {
			return err
		}
		defer fs.Close()
		tx, err := fs.BeginTransaction()
		if err != nil {
			return err
		}
		defer tx.Close()
		return tx.RemoveRegularFile(applyCheckpointPath, info)
	})
	return nil
}

// A process killed during setup never runs Apply's deferred finish. After a
// full setup retry, retire only that ordinary request. The next Apply may
// need to deliver newly issued credentials even when its plan is unchanged.
func finishRetriedApply(ctx context.Context, a nativeV2AppliedAuthority, run applyledger.Ledger) error {
	if run.Overall != applyledger.OverallApplied || run.ApplyResultHash == "" ||
		!ledgerMatchesAppliedAuthority(run, a) || a.AppliedRequestDigest == "" {
		return nil
	}
	return withLifecycleMutation(a.WorkspaceRoot, "setup", func() error {
		return withArchitectureV2OutputLock(a.WorkspaceRoot, a.OutputRoot, func(tx *confinedfs.Transaction, _ *confinedfs.OutputLock) error {
			if err := verifyNativeV2AppliedAuthorityUnchanged(ctx, tx, a, nativeV2InspectionOptions{requireApply: true, ownerSetup: true}); err != nil {
				return err
			}
			return withApplyLedgerLock(a.WorkspaceRoot, func(*confinedfs.Transaction) error {
				current, _, err := applyledger.LoadLatest(a.WorkspaceRoot)
				if err != nil || current == nil || current.Overall != applyledger.OverallApplied || !sameApplyLedgerRun(*current, run) {
					return err
				}
				return removeFinishedCheckpoint(tx, run.PlanHash, a.AppliedRequestDigest)
			})
		})
	})
}

func removeFinishedCheckpoint(tx *confinedfs.Transaction, planHash, requestDigest string) error {
	raw, info, err := tx.ReadStableBounded(applyCheckpointPath, 1<<20)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	var cp applyCheckpoint
	if err := json.Unmarshal(raw, &cp); err != nil {
		return err
	}
	if cp.Release != nil || len(cp.CompletedRoots) == 0 || planHash == "" || cp.PlanHash != planHash ||
		requestDigest == "" || cp.RequestDigest != requestDigest {
		return nil
	}
	return tx.RemoveRegularFile(applyCheckpointPath, info)
}
