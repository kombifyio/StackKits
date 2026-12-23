package commands

import (
	"context"
	"errors"
	"slices"

	"github.com/kombifyio/stackkits/internal/architecturev2"
	"github.com/kombifyio/stackkits/internal/backuplifecycle"
	"github.com/kombifyio/stackkits/internal/confinedfs"
	"github.com/kombifyio/stackkits/internal/restoreactivation"
	"github.com/kombifyio/stackkits/internal/runtimeexecutor/nativehost"
)

// retiredApplicationRuntimes finds, from this server's own signed records, what
// a completed move away left here of the applications that now come back. An
// application is returned only when all of this holds:
//
//   - the signed transfer journal records its move away as completed after an
//     activated destination;
//   - the last signed Apply that ran it on this node is exactly the Apply that
//     move retired, and no later Apply for it here was left unfinished, so
//     nothing wrote to its retained data since;
//   - the removal of that Apply signed the identity of the data volumes it kept.
//
// Every other application stays absent from the result, and the receiving side
// then refuses anything of it that exists.
func retiredApplicationRuntimes(ctx context.Context, workspace, nodeRef string, workloads []string) (map[string]restoreactivation.RetiredApplicationRuntime, error) {
	moves, err := backuplifecycle.CompletedApplicationMoves(workspace)
	if err != nil {
		return nil, err
	}
	workloads = slices.DeleteFunc(slices.Clone(workloads), func(workload string) bool { return len(moves[workload]) == 0 })
	if len(workloads) == 0 {
		return nil, nil
	}
	root, err := confinedfs.Open(workspace)
	if err != nil {
		return nil, err
	}
	defer func() { _ = root.Close() }()
	journal, err := architecturev2.NewProductApplyFileJournal(workspace)
	if err != nil {
		return nil, err
	}
	defer func() { _ = journal.Close() }()
	retired := map[string]restoreactivation.RetiredApplicationRuntime{}
	for _, workload := range workloads {
		last, _, _, err := readNewestSignedApplyWhere(workspace, root, func(record architecturev2.RetainedApplyRecord) bool {
			return record.PlacesWorkload(workload, nodeRef)
		})
		if errors.Is(err, errNoRetainedApply) {
			continue
		}
		if err != nil {
			return nil, err
		}
		if !slices.Contains(moves[workload], last.ResultHash) {
			continue
		}
		reused, err := journal.UnfinishedApplyPlacesWorkload(ctx, last.AppliedAt, workload, nodeRef)
		if err != nil {
			return nil, err
		}
		if reused {
			continue
		}
		left, found, err := nativehost.ReadRetiredApplicationRuntime(workspace, last.RequestDigest(), workload)
		if err != nil {
			return nil, err
		}
		if found {
			retired[workload] = left
		}
	}
	return retired, nil
}

// requireRetiredApplicationsAtRest is the early check of relocate-target: an
// application that comes back must find its earlier move settled here, before
// anything is admitted or its source is held.
func requireRetiredApplicationsAtRest(ctx context.Context, workspace, nodeRef string, workloads []string) error {
	retired, err := retiredApplicationRuntimes(ctx, workspace, nodeRef, workloads)
	if err != nil {
		return err
	}
	return restoreactivation.RequireRetiredApplicationsAtRest(ctx, workspace, retired)
}
