package applicationlifecycle

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"time"

	"github.com/kombifyio/stackkits/internal/backupcustody"
	"github.com/kombifyio/stackkits/internal/confinedfs"
)

func (store Store) Load(contract Contract) (State, error) {
	if err := validateContract(contract); err != nil {
		return State{}, err
	}
	state, exists, err := store.load(contract.WorkloadRef)
	if err != nil {
		return State{}, err
	}
	if !exists {
		return newState(contract), nil
	}
	if err := validateState(state, contract); err != nil {
		return State{}, err
	}
	return state, nil
}

func (store Store) mutate(contract Contract, change func(*State) error) (State, error) {
	if err := validateContract(contract); err != nil {
		return State{}, err
	}
	root, err := confinedfs.Open(filepath.Clean(store.Workspace))
	if err != nil {
		return State{}, fmt.Errorf("open application lifecycle workspace: %w", err)
	}
	defer root.Close()
	transaction, err := root.BeginTransaction()
	if err != nil {
		return State{}, fmt.Errorf("begin application lifecycle transaction: %w", err)
	}
	defer transaction.Close()
	if err := transaction.MkdirAll(stateRoot, 0o700); err != nil {
		return State{}, fmt.Errorf("create application lifecycle state root: %w", err)
	}
	lock, err := transaction.TryAcquireOutputLock(stateRoot)
	if err != nil {
		return State{}, fmt.Errorf("acquire application lifecycle state lock: %w", err)
	}
	defer lock.Release()
	state, exists, err := loadWithTransaction(transaction, contract.WorkloadRef)
	if err != nil {
		return State{}, err
	}
	if !exists {
		state = newState(contract)
	} else if err := validateState(state, contract); err != nil {
		return State{}, err
	}
	if err := change(&state); err != nil {
		return State{}, err
	}
	state.UpdatedAt = operationUpdatedAt(state)
	state.StateDigest = stateDigest(state)
	raw, err := json.MarshalIndent(state, "", "  ")
	if err != nil {
		return State{}, fmt.Errorf("encode application lifecycle state: %w", err)
	}
	raw = append(raw, '\n')
	view, err := root.View(stateRoot)
	if err != nil {
		return State{}, fmt.Errorf("open application lifecycle state view: %w", err)
	}
	fileName := contract.WorkloadRef + ".json"
	result, err := view.WriteAtomic0600(fileName, raw)
	if err != nil || !result.Installed || !result.FileSynced {
		if err == nil {
			err = errors.New("atomic state write was not installed and synced")
		}
		return State{}, fmt.Errorf("persist application lifecycle state: %w", err)
	}
	absoluteRoot := filepath.Join(root.Name(), filepath.FromSlash(stateRoot))
	if err := backupcustody.ProtectPrivatePath(absoluteRoot, true); err != nil {
		return State{}, fmt.Errorf("protect application lifecycle state root: %w", err)
	}
	if err := backupcustody.ProtectPrivatePath(filepath.Join(absoluteRoot, fileName), false); err != nil {
		return State{}, fmt.Errorf("protect application lifecycle state: %w", err)
	}
	return state, nil
}

func (store Store) load(workloadRef string) (State, bool, error) {
	root, err := confinedfs.Open(filepath.Clean(store.Workspace))
	if err != nil {
		return State{}, false, fmt.Errorf("open application lifecycle workspace: %w", err)
	}
	defer root.Close()
	transaction, err := root.BeginTransaction()
	if err != nil {
		return State{}, false, fmt.Errorf("begin application lifecycle read: %w", err)
	}
	defer transaction.Close()
	return loadWithTransaction(transaction, workloadRef)
}

func loadWithTransaction(transaction *confinedfs.Transaction, workloadRef string) (State, bool, error) {
	relative := stateRoot + "/" + workloadRef + ".json"
	exists, info, err := transaction.Exists(relative)
	if err != nil {
		return State{}, false, fmt.Errorf("inspect application lifecycle state: %w", err)
	}
	if !exists {
		return State{}, false, nil
	}
	if !info.Mode().IsRegular() || info.Size() <= 0 || info.Size() > 1<<20 {
		return State{}, false, errors.New("application lifecycle state file is invalid")
	}
	raw, _, err := transaction.ReadStable(relative)
	if err != nil {
		return State{}, false, fmt.Errorf("read application lifecycle state: %w", err)
	}
	var state State
	decoder := json.NewDecoder(strings.NewReader(string(raw)))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&state); err != nil {
		return State{}, false, fmt.Errorf("decode application lifecycle state: %w", err)
	}
	return state, true, nil
}

func validateState(state State, contract Contract) error {
	if state.APIVersion != APIVersion || state.WorkloadRef != contract.WorkloadRef {
		return errors.New("persisted application lifecycle state belongs to a different workload")
	}
	if err := validateAuthority(state.Authority); err != nil || state.Authority.PackageRef != contract.PackageRef {
		return errors.New("persisted application lifecycle state belongs to a different package authority")
	}
	previous := ""
	for index, operation := range state.Operations {
		if err := validateAuthority(operation.Authority); err != nil ||
			operation.Authority.PackageRef != contract.PackageRef {
			return fmt.Errorf("application lifecycle operation authority is invalid at index %d", index)
		}
		if operation.DataDeleted && (operation.Stage != "remove" || operation.Status != StatusSucceeded) {
			return fmt.Errorf("application lifecycle deletion disposition is invalid at index %d", index)
		}
		if operation.PreviousDigest != previous || operation.Digest != operationDigest(operation) {
			return fmt.Errorf("application lifecycle operation digest chain is invalid at index %d", index)
		}
		previous = operation.Digest
	}
	if state.StateDigest != stateDigest(state) {
		return errors.New("application lifecycle state digest is invalid")
	}
	if len(state.Operations) == 0 && state.CurrentOperation != "" {
		return errors.New("application lifecycle current operation has no history")
	}
	if len(state.Operations) > 0 && state.CurrentOperation != state.Operations[len(state.Operations)-1].ID {
		return errors.New("application lifecycle current operation differs from history")
	}
	if len(state.Operations) > 0 && state.Authority != state.Operations[len(state.Operations)-1].Authority {
		return errors.New("application lifecycle current authority differs from history")
	}
	return nil
}

func operationDigest(operation Operation) string {
	operation.Digest = ""
	raw, _ := json.Marshal(operation)
	sum := sha256.Sum256(raw)
	return "sha256:" + hex.EncodeToString(sum[:])
}

func stateDigest(state State) string {
	state.StateDigest = ""
	raw, _ := json.Marshal(state)
	sum := sha256.Sum256(raw)
	return "sha256:" + hex.EncodeToString(sum[:])
}

func operationUpdatedAt(state State) time.Time {
	if len(state.Operations) == 0 {
		return time.Now().UTC()
	}
	return state.Operations[len(state.Operations)-1].UpdatedAt
}
