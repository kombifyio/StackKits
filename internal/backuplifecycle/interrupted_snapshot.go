package backuplifecycle

import "errors"

// SnapshotWriterResume starts the writers one interrupted snapshot stopped. It
// settles what is left of that snapshot's copy first and records the journal
// after each phase.
type SnapshotWriterResume func(RepositorySnapshotRequest, SnapshotQuiescence, func(SnapshotQuiescence) error) error

// ResumeInterruptedSnapshots starts the writers of every local snapshot that was
// cut off (a killed process, a power cut) after it stopped them. A later
// snapshot only stops and starts writers that run, so nothing else would start
// them. The interrupted operation stays pending: it gets no anchor here, so it
// never counts as a backup.
//
// except names the operation the caller is about to continue; that run resumes
// its own journal. A snapshot of an earlier Apply is left alone, because the
// Apply recreated and started its containers.
func ResumeInterruptedSnapshots(workspace string, lineage AuthorityLineage, except string, resume SnapshotWriterResume) error {
	if resume == nil {
		return errors.New("backuplifecycle: resuming an interrupted snapshot requires a writer resume")
	}
	service := &Service{workspaceRoot: workspace}
	var interrupted []snapshotOperation
	if err := eachSnapshotOperation(workspace, func(op snapshotOperation) error {
		if op.Input.OperationID != except && op.Input.Lineage.ApplyResultHash == lineage.ApplyResultHash && writersHeld(op) {
			interrupted = append(interrupted, op)
		}
		return nil
	}); err != nil {
		return err
	}
	var failed error
	for _, op := range interrupted {
		request := RepositorySnapshotRequest{
			OwnerRef: op.Input.OwnerRef, AuthorityRef: op.Input.AuthorityRef, Lineage: op.Input.Lineage,
			PolicyArtifactDigest: op.Input.PolicyArtifactDigest, OperationID: op.Input.OperationID,
		}
		path := operationDirectory + "/" + operationKey(op.Input.OperationID) + ".json"
		failed = errors.Join(failed, resume(request, cloneSnapshotQuiescence(*op.Quiescence), func(quiescence SnapshotQuiescence) error {
			return service.persistSnapshotQuiescence(path, op.Input, quiescence)
		}))
	}
	return failed
}

// writersHeld reports whether a snapshot ended without starting the writers it
// stopped. An application move keeps its writers stopped on purpose, and a
// controlled journal is resumed only by its own operation.
func writersHeld(op snapshotOperation) bool {
	q := op.Quiescence
	if op.State != "pending" || q == nil || q.TransferHoldID != "" || q.ControlVersion != 0 ||
		len(op.Input.Workloads) != 0 || len(q.TransferWorkloads) != 0 {
		return false
	}
	return q.Phase == "prepared" || q.Phase == "stopped" || q.Phase == "snapshot-created"
}
