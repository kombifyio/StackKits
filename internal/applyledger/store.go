package applyledger

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"

	"github.com/kombifyio/stackkits/internal/confinedfs"
)

// FileName is the per-unit account stored beside a rollout run's events and
// summary, so the truth about a rollout survives the process that produced it.
const FileName = "outcomes.json"

// Store writes a ledger beside the current rollout run's other durable
// evidence. Keeping the path and encoding here gives every producer and reader
// one storage contract.
func Store(runRoot string, ledger Ledger) (string, error) {
	data, err := json.MarshalIndent(ledger, "", "  ")
	if err != nil {
		return "", err
	}
	path := filepath.Join(runRoot, FileName)
	root, err := confinedfs.Open(runRoot)
	if err != nil {
		return "", err
	}
	defer root.Close()
	view, err := root.View(".")
	if err != nil {
		return "", err
	}
	if _, err := view.WriteAtomic0600(FileName, append(data, '\n')); err != nil {
		return "", err
	}
	return path, nil
}

// Latest returns the most recent per-unit account in a workspace, or nil when
// no run recorded one.
//
// It lives here rather than in a caller because more than one surface has to
// answer the same question -- what did the last Apply actually do -- and two
// readers would eventually disagree about where the answer is kept.
func Latest(workspace string) *Ledger {
	ledger, _, _ := LoadLatest(workspace)
	return ledger
}

// LoadLatest also returns the exact run directory for an update. A malformed
// newest record is an error so writers cannot replace an unrelated older run.
func LoadLatest(workspace string) (*Ledger, string, error) {
	runs := filepath.Join(workspace, ".stackkit", "runs")
	entries, err := os.ReadDir(runs)
	if errors.Is(err, os.ErrNotExist) {
		return nil, "", nil
	}
	if err != nil {
		return nil, "", err
	}
	names := make([]string, 0, len(entries))
	for _, entry := range entries {
		if entry.IsDir() {
			names = append(names, entry.Name())
		}
	}
	sort.Sort(sort.Reverse(sort.StringSlice(names)))
	for _, name := range names {
		runRoot := filepath.Join(runs, name)
		ledger, err := Load(runRoot)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		return ledger, runRoot, err
	}
	return nil, "", nil
}

// Load reads one exact run ledger.
func Load(runRoot string) (*Ledger, error) {
	root, err := confinedfs.Open(runRoot)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	tx, err := root.BeginTransaction()
	if err != nil {
		return nil, err
	}
	defer tx.Close()
	raw, _, err := tx.ReadStableBounded(FileName, 8<<20)
	if err != nil {
		return nil, err
	}
	var ledger Ledger
	if err := json.Unmarshal(raw, &ledger); err != nil {
		return nil, fmt.Errorf("decode Apply outcome ledger: %w", err)
	}
	if ledger.SchemaVersion != SchemaVersion || ledger.RunID != "" && ledger.RunID != filepath.Base(runRoot) {
		return nil, errors.New("Apply outcome ledger has invalid schema or run identity")
	}
	return &ledger, nil
}
