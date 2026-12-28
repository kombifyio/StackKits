package commands

import (
	"errors"
	"fmt"
	"path/filepath"
	"time"

	"github.com/kombifyio/stackkits/internal/applyledger"
	"github.com/kombifyio/stackkits/internal/confinedfs"
)

const applyLedgerRuns = ".stackkit/runs"

const retrySetupCommand = "stackkit retry-appsetup"

// Once the runtime result is persisted, retrying setup verifies that exact
// result and resumes its hooks without another runtime convergence. Release
// and lifecycle callers retain their own continuation protocol.
func pendingPostApply(ledger applyledger.Ledger, managed bool) applyledger.Ledger {
	command := retrySetupCommand
	if managed {
		command = "stackkit apply"
	}
	ledger.Overall = applyledger.OverallPendingPostApply
	ledger.Next = &applyledger.Next{Resumable: true, Command: command}
	return ledger
}

// withApplyLedgerLock serializes publication across commands and processes.
// Mutating post-apply hooks run outside it, then publish only to their own run.
func withApplyLedgerLock(workspace string, publish func(*confinedfs.Transaction) error) error {
	root, err := confinedfs.Open(workspace)
	if err != nil {
		return err
	}
	defer root.Close()
	tx, err := root.BeginTransaction()
	if err != nil {
		return err
	}
	defer tx.Close()
	lock, err := tx.TryAcquireOutputLock(applyLedgerRuns)
	if err != nil {
		return err
	}
	defer lock.Release()
	return publish(tx)
}

func storeNewApplyLedger(workspace string, ledger applyledger.Ledger) (applyledger.Ledger, error) {
	err := withApplyLedgerLock(workspace, func(tx *confinedfs.Transaction) error {
		return writeNewApplyLedger(workspace, tx, &ledger)
	})
	return ledger, err
}

func writeNewApplyLedger(workspace string, tx *confinedfs.Transaction, ledger *applyledger.Ledger) error {
	ledger.RunID = time.Now().UTC().Format("20060102-150405.000000000") + "-apply"
	if rolloutRecorder != nil {
		ledger.RunID = rolloutRecorder.RunID()
	}
	runDir := applyLedgerRuns + "/" + ledger.RunID
	if err := tx.MkdirAll(runDir, 0o750); err != nil {
		return err
	}
	_, err := applyledger.Store(filepath.Join(workspace, filepath.FromSlash(runDir)), *ledger)
	return err
}

// updateApplyLedger checks both the journal run and the applied authority
// before updating either the bootstrap record or that run's outcome ledger.
func updateApplyLedger(workspace string, expected applyledger.Ledger, update func(applyledger.Ledger) (applyledger.Ledger, error)) (applyledger.Ledger, error) {
	var updated applyledger.Ledger
	err := withApplyLedgerLock(workspace, func(*confinedfs.Transaction) error {
		current, runRoot, err := applyledger.LoadLatest(workspace)
		if err != nil {
			return err
		}
		if current == nil || !sameApplyLedgerRun(*current, expected) {
			return errors.New("Apply run or plan changed during post-apply setup")
		}
		updated, err = update(*current)
		_, writeErr := applyledger.Store(runRoot, updated)
		return errors.Join(err, writeErr)
	})
	return updated, err
}

func sameApplyLedgerRun(current, expected applyledger.Ledger) bool {
	return current.RunID == expected.RunID && current.PlanHash == expected.PlanHash &&
		current.ApplyResultHash == expected.ApplyResultHash && current.ObservedAt.Equal(expected.ObservedAt)
}

func persistApplyLedger(workspace string, ledger applyledger.Ledger) {
	if _, err := storeNewApplyLedger(workspace, ledger); err != nil {
		printWarning("Apply outcome ledger could not be persisted: %v", err)
	}
}

func latestApplyLedger(workspace string) *applyledger.Ledger {
	ledger, _, err := applyledger.LoadLatest(workspace)
	if err != nil {
		printWarning("%v", fmt.Errorf("read Apply outcomes: %w", err))
	}
	return ledger
}

// currentConvergedLedger recovers the missing outcome projection of an older
// CLI's no-log Apply from its owner-signed result. Runtime units outside that
// exact result are out of scope. An observed newer attempt takes precedence.
func currentConvergedLedger(workspace string, authority nativeV2AppliedAuthority) (*applyledger.Ledger, error) {
	var result *applyledger.Ledger
	err := withApplyLedgerLock(workspace, func(tx *confinedfs.Transaction) error {
		current, _, err := applyledger.LoadLatest(workspace)
		if err != nil {
			return err
		}
		if current != nil && ledgerMatchesAppliedAuthority(*current, authority) {
			result = current
			return nil
		}
		if authority.AppliedAt.IsZero() || authority.Lineage.ApplyResultHash == "" ||
			current != nil && !current.ObservedAt.Before(authority.AppliedAt) {
			return errors.New("the current Apply outcome ledger does not match the verified applied result")
		}
		runtimes := make(map[string]bool)
		for _, observation := range authority.ApplyObservations.Runtime {
			runtimes[observation.RequirementID] = true
		}
		ledger := applyledger.Applied(authority.Plan.ApplyRequirements(), authority.Plan.Binding().PlanHash, authority.AppliedAt)
		ledger = applyledger.WithExecutionScope(ledger, func(subject applyledger.Subject) bool {
			return runtimes[subject.RequirementID]
		})
		ledger.ApplyResultHash = authority.Lineage.ApplyResultHash
		ledger = pendingPostApply(ledger, false)
		if err := writeNewApplyLedger(workspace, tx, &ledger); err != nil {
			return err
		}
		result = &ledger
		return nil
	})
	return result, err
}
