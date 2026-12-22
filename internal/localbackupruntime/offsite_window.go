package localbackupruntime

import (
	"context"
	"errors"

	"github.com/kombifyio/stackkits/internal/backuplifecycle"
)

// WhileWritersStopped runs copyData inside its own writer stop window and takes
// no snapshot of the local repository. The off-site copy uses it after the local
// snapshot is anchored, so nothing off site can fail or roll back that snapshot,
// and a retry can copy again without a second local generation.
//
// persist receives the journal before the first stop, so a killed process leaves
// enough behind for ResumeWriters. Writers are resumed whatever copyData returns.
func (r *Runtime) WhileWritersStopped(
	ctx context.Context,
	operationID string,
	persist func(backuplifecycle.SnapshotQuiescence) error,
	copyData func(context.Context) error,
) (resultErr error) {
	if err := r.ready(ctx); err != nil {
		return err
	}
	if r.quiescer == nil || persist == nil || copyData == nil {
		return errors.New("localbackupruntime: a writer stop window requires a quiescer, a journal and a copy step")
	}
	journal, err := r.prepareQuiescence(ctx)
	if err != nil {
		return err
	}
	if err := persist(journal); err != nil {
		return err
	}
	defer func() {
		resultErr = errors.Join(resultErr, r.ResumeWriters(operationID, journal, persist))
	}()
	if err := r.stopSnapshotWriters(ctx, operationID, &journal, persist); err != nil {
		return err
	}
	journal.Phase = "stopped"
	if err := persist(journal); err != nil {
		return err
	}
	return copyData(ctx)
}

// ResumeWriters starts exactly the writers a WhileWritersStopped journal names.
// It does not wait for Kopia to settle: an unfinished off-site upload is
// discarded anyway, so it never justifies leaving applications stopped.
func (r *Runtime) ResumeWriters(
	operationID string,
	journal backuplifecycle.SnapshotQuiescence,
	persist func(backuplifecycle.SnapshotQuiescence) error,
) error {
	if journal.Phase == "restored" {
		return nil
	}
	if journal.ControlVersion == 1 {
		return r.restoreControlledQuiescence(operationID, &journal, persist)
	}
	return r.restoreQuiescence(journal, persist)
}
