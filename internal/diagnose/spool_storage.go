package diagnose

import (
	"encoding/json"
	"errors"
	"fmt"
	"path"
	"strings"

	"github.com/kombifyio/stackkits/internal/confinedfs"
)

const spoolDir = ".stackkit/mcp/spool"
const spoolHeldDir = spoolDir + "/held"

var errHostJobUsed = errors.New("host job already held or recorded")

type repairSpool struct {
	tx    *confinedfs.Transaction
	files confinedfs.View
}

// Serialize local queue updates, including the attempt ledger. This lock does
// not grant permission to execute a repair or replace the node action lease.
func withRepairSpool(workspace string, run func(repairSpool) error) (err error) {
	root, err := confinedfs.Open(workspace)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, root.Close()) }()
	tx, err := root.BeginTransaction()
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, tx.Close()) }()
	lock, err := tx.TryAcquireOutputLock(spoolDir)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, lock.Release()) }()
	files, err := root.View(".")
	if err != nil {
		return err
	}
	return run(repairSpool{tx: tx, files: files})
}

func (s repairSpool) publish(file string, record any) error {
	data, err := json.MarshalIndent(record, "", "  ")
	if err != nil {
		return err
	}
	result, err := s.files.WriteAtomic0600NoReplace(file, append(data, '\n'))
	if err != nil {
		return err
	}
	if !result.Installed || !result.FileSynced || !result.DirectorySynced {
		return errors.New("host job record was not durably installed")
	}
	return nil
}

func (s repairSpool) syncDir(dir string) error {
	supported, err := s.tx.SyncDirectory(dir)
	if err != nil {
		return err
	}
	if !supported {
		return errors.New("host job storage requires durable directory updates")
	}
	return nil
}

func (s repairSpool) drain(handle func(string, []byte) SpoolReceipt) ([]SpoolReceipt, error) {
	for _, dir := range []string{SpoolPendingRelDir, spoolHeldDir, SpoolReceiptsRelDir} {
		if err := s.tx.MkdirAll(dir, 0o700); err != nil {
			return nil, err
		}
	}
	if err := s.syncDir(spoolDir); err != nil {
		return nil, err
	}
	entries, err := s.tx.Walk(SpoolPendingRelDir)
	if err != nil {
		return nil, err
	}
	var receipts []SpoolReceipt
	var batchErr error
	for _, entry := range entries {
		if entry.Info.IsDir() || path.Dir(entry.Path) != SpoolPendingRelDir || !strings.HasSuffix(entry.Path, ".json") {
			continue
		}
		receipt, err := s.consume(path.Base(entry.Path), handle)
		// A cleanup failure can follow a successful receipt commit.
		if receipt.SchemaVersion != "" {
			receipts = append(receipts, receipt)
		}
		if errors.Is(err, errHostJobUsed) {
			batchErr = errors.Join(batchErr, err)
			continue
		}
		// Stop on storage failure before running any more effects. Jobs
		// without a claim stay pending for a later drain.
		if err != nil {
			return receipts, errors.Join(batchErr, err)
		}
	}
	// A crash can leave a claim without a receipt. Keep it visible on the
	// next invocation, even when the pending directory is now empty.
	held, err := s.tx.Walk(spoolHeldDir)
	if err != nil {
		return receipts, errors.Join(batchErr, err)
	}
	if len(held) > 1 { // Walk includes the directory itself.
		batchErr = errors.Join(batchErr, errors.New("review held host jobs against their receipts before retrying"))
	}
	return receipts, batchErr
}

func (s repairSpool) requireUnused(name string) error {
	for _, dir := range []string{spoolHeldDir, SpoolReceiptsRelDir} {
		exists, _, err := s.tx.Exists(path.Join(dir, name))
		if err != nil {
			return err
		}
		if exists {
			return errHostJobUsed
		}
	}
	return nil
}

// Only pending jobs can run. From the moment a job enters held, a lost or
// uncertain outcome requires reconciliation, never an automatic second call.
func (s repairSpool) consume(name string, handle func(string, []byte) SpoolReceipt) (SpoolReceipt, error) {
	var empty SpoolReceipt
	if err := s.requireUnused(name); err != nil {
		return empty, err
	}
	pending := path.Join(SpoolPendingRelDir, name)
	held := path.Join(spoolHeldDir, name)
	if _, err := s.tx.Rename(pending, held); err != nil {
		return empty, err
	}
	for _, dir := range []string{spoolHeldDir, SpoolPendingRelDir} {
		if err := s.syncDir(dir); err != nil {
			return empty, err
		}
	}
	raw, file, err := s.tx.ReadStable(held)
	if err != nil {
		return empty, err
	}
	receipt := handle(strings.TrimSuffix(name, ".json"), raw)
	if err := s.publish(path.Join(SpoolReceiptsRelDir, name), receipt); err != nil {
		return empty, fmt.Errorf("host job held for review after receipt failure: %w", err)
	}
	if err := s.tx.RemoveRegularFile(held, file); err != nil {
		return receipt, fmt.Errorf("host job receipt saved but held cleanup failed: %w", err)
	}
	return receipt, s.syncDir(spoolHeldDir)
}
