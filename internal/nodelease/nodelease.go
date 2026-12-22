// Package nodelease is the unified node action_lease (ADR-0054 §1, ADR-0051):
// one workspace-wide, non-blocking OS flock plus a generation token that every
// host writer (the CLI, including Homelab Advanced dispatch, the host-exec
// spool consumer and the watchdog) holds while it changes the node. A writer
// that finds the lease held stops or skips; no agent or watchdog clears it.
package nodelease

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/kombifyio/stackkits/internal/confinedfs"
)

// Actor identifies which host writer holds the lease.
type Actor string

const (
	ActorCLI             Actor = "cli"
	ActorHostExec        Actor = "host-exec"
	ActorWatchdog        Actor = "watchdog"
	ActorHomelabAdvanced Actor = "homelab-advanced"
)

const (
	outputRoot   = ".stackkit/runtime/node-action-lease"
	metaFile     = ".stackkit/runtime/.node-action-lease.json"
	pollInterval = 250 * time.Millisecond
)

var (
	// ErrActiveProtected is returned when host-exec or the watchdog attempts
	// to clear a lease, or when a live process still owns the OS flock.
	ErrActiveProtected = errors.New("active node action_lease cannot be cleared")
	// ErrInvalidActor is returned for an unrecognized actor.
	ErrInvalidActor = errors.New("invalid node action_lease actor")
)

// HeldError reports that another writer holds the lease. Holder is the
// secret-free metadata of that writer when it could be read.
type HeldError struct {
	Holder Record
}

func (e *HeldError) Error() string {
	if e.Holder.Actor == "" {
		return "another writer holds the node action_lease"
	}
	return fmt.Sprintf("the node action_lease is held by %s (%s, pid %d, since %s)",
		e.Holder.Actor, e.Holder.Operation, e.Holder.PID, e.Holder.AcquiredAt.Format(time.RFC3339))
}

// Unwrap keeps errors.Is(err, confinedfs.ErrOutputLockBusy) true.
func (e *HeldError) Unwrap() error { return confinedfs.ErrOutputLockBusy }

// Record is the secret-free metadata persisted beside the OS flock for
// diagnostics and generation fencing.
type Record struct {
	SchemaVersion string    `json:"schemaVersion"`
	Generation    string    `json:"generation"`
	Actor         Actor     `json:"actor"`
	Operation     string    `json:"operation"`
	PID           int       `json:"pid"`
	AcquiredAt    time.Time `json:"acquiredAt"`
}

// Lease is the held workspace-wide lease.
type Lease struct {
	workspace string
	fs        *confinedfs.Root
	tx        *confinedfs.Transaction
	lock      *confinedfs.OutputLock
	record    Record
}

// Record returns the lease's immutable generation and actor metadata.
func (l *Lease) Record() Record {
	if l == nil {
		return Record{}
	}
	return l.record
}

// Generation returns the fencing token of this holder.
func (l *Lease) Generation() string {
	if l == nil {
		return ""
	}
	return l.record.Generation
}

// ValidActor reports whether actor is an admitted writer.
func ValidActor(actor Actor) bool {
	switch actor {
	case ActorCLI, ActorHostExec, ActorWatchdog, ActorHomelabAdvanced:
		return true
	default:
		return false
	}
}

// Acquire takes the lease without waiting. A held lease returns *HeldError.
func Acquire(workspace string, actor Actor, operation string) (*Lease, error) {
	if !ValidActor(actor) {
		return nil, fmt.Errorf("%w: %q", ErrInvalidActor, actor)
	}
	operation = strings.TrimSpace(operation)
	if operation == "" {
		return nil, errors.New("node action_lease requires an operation name")
	}
	absWorkspace, err := filepath.Abs(workspace)
	if err != nil {
		return nil, fmt.Errorf("resolve workspace for node lease: %w", err)
	}
	fs, err := confinedfs.Open(absWorkspace)
	if err != nil {
		return nil, fmt.Errorf("open workspace root for node lease: %w", err)
	}
	tx, err := fs.BeginTransaction()
	if err != nil {
		_ = fs.Close()
		return nil, fmt.Errorf("begin workspace transaction for node lease: %w", err)
	}
	lock, err := tx.TryAcquireOutputLock(outputRoot)
	if err != nil {
		_ = tx.Close()
		_ = fs.Close()
		if errors.Is(err, confinedfs.ErrOutputLockBusy) {
			holder, _ := ReadRecord(absWorkspace)
			return nil, &HeldError{Holder: holder}
		}
		return nil, err
	}
	release := func() {
		_ = lock.Release()
		_ = tx.Close()
		_ = fs.Close()
	}
	genBytes := make([]byte, 16)
	if _, err := rand.Read(genBytes); err != nil {
		release()
		return nil, fmt.Errorf("generate lease fencing token: %w", err)
	}
	record := Record{
		SchemaVersion: "stackkit.node-action-lease/v1",
		Generation:    hex.EncodeToString(genBytes),
		Actor:         actor,
		Operation:     operation,
		PID:           os.Getpid(),
		AcquiredAt:    time.Now().UTC(),
	}
	metaPath := filepath.Join(absWorkspace, filepath.FromSlash(metaFile))
	if err := os.MkdirAll(filepath.Dir(metaPath), 0o700); err != nil {
		release()
		return nil, fmt.Errorf("prepare node lease metadata dir: %w", err)
	}
	encoded, err := json.MarshalIndent(record, "", "  ")
	if err != nil {
		release()
		return nil, err
	}
	if err := writeFileAtomic(filepath.Dir(metaPath), filepath.Base(metaPath), append(encoded, '\n'), 0o600); err != nil {
		release()
		return nil, fmt.Errorf("write node lease metadata: %w", err)
	}
	return &Lease{workspace: absWorkspace, fs: fs, tx: tx, lock: lock, record: record}, nil
}

// AcquireWithin retries Acquire until wait elapses while the lease is held by
// an automatic writer (host-exec or watchdog), whose holds are short. A lease
// held by the CLI or Homelab Advanced dispatch is reported at once.
func AcquireWithin(workspace string, actor Actor, operation string, wait time.Duration) (*Lease, error) {
	deadline := time.Now().Add(wait)
	for {
		lease, err := Acquire(workspace, actor, operation)
		var held *HeldError
		if err == nil || !errors.As(err, &held) || time.Now().After(deadline) {
			return lease, err
		}
		if held.Holder.Actor != ActorHostExec && held.Holder.Actor != ActorWatchdog {
			return nil, err
		}
		time.Sleep(pollInterval)
	}
}

// VerifyGeneration proves that the persisted metadata still matches this
// holder's generation token (fencing against stale writers).
func (l *Lease) VerifyGeneration() error {
	if l == nil || l.lock == nil {
		return errors.New("node action_lease is not active")
	}
	cur, err := ReadRecord(l.workspace)
	if err != nil {
		return fmt.Errorf("verify node lease generation: %w", err)
	}
	if cur.Generation != l.record.Generation {
		return fmt.Errorf("node lease generation mismatch: expected %s, found %s", l.record.Generation, cur.Generation)
	}
	return nil
}

// Release frees the OS flock and clears this holder's metadata.
func (l *Lease) Release() error {
	if l == nil {
		return nil
	}
	metaPath := filepath.Join(l.workspace, filepath.FromSlash(metaFile))
	if cur, err := ReadRecord(l.workspace); err == nil && cur.Generation == l.record.Generation {
		_ = os.Remove(metaPath)
	}
	var lockErr, txErr, fsErr error
	if l.lock != nil {
		lockErr = l.lock.Release()
		l.lock = nil
	}
	if l.tx != nil {
		txErr = l.tx.Close()
		l.tx = nil
	}
	if l.fs != nil {
		fsErr = l.fs.Close()
		l.fs = nil
	}
	return errors.Join(lockErr, txErr, fsErr)
}

// ReadRecord reads the current lease metadata if present.
func ReadRecord(workspace string) (Record, error) {
	absWorkspace, err := filepath.Abs(workspace)
	if err != nil {
		return Record{}, err
	}
	raw, err := os.ReadFile(filepath.Join(absWorkspace, filepath.FromSlash(metaFile)))
	if err != nil {
		return Record{}, err
	}
	var rec Record
	if err := json.Unmarshal(raw, &rec); err != nil {
		return Record{}, fmt.Errorf("decode node lease metadata: %w", err)
	}
	return rec, nil
}

// ClearActive enforces the ADR-0054 / ADR-0051 invariant: host-exec and the
// watchdog never clear a lease, and an interactive CLI call refuses while a
// live holder owns the OS flock. It only removes stale metadata.
func ClearActive(workspace string, requester Actor) error {
	if requester == ActorHostExec || requester == ActorWatchdog {
		return fmt.Errorf("%w: actor %q is forbidden from clearing node leases", ErrActiveProtected, requester)
	}
	if !ValidActor(requester) {
		return fmt.Errorf("%w: %q", ErrInvalidActor, requester)
	}
	absWorkspace, err := filepath.Abs(workspace)
	if err != nil {
		return err
	}
	fs, err := confinedfs.Open(absWorkspace)
	if err != nil {
		return err
	}
	defer fs.Close()
	tx, err := fs.BeginTransaction()
	if err != nil {
		return err
	}
	defer tx.Close()
	lock, err := tx.TryAcquireOutputLock(outputRoot)
	if err != nil {
		if errors.Is(err, confinedfs.ErrOutputLockBusy) {
			return fmt.Errorf("%w: a live process currently holds the OS advisory flock", ErrActiveProtected)
		}
		return err
	}
	defer lock.Release()
	metaPath := filepath.Join(absWorkspace, filepath.FromSlash(metaFile))
	if err := os.Remove(metaPath); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}

func writeFileAtomic(directory, name string, data []byte, mode os.FileMode) error {
	temporary, err := os.CreateTemp(directory, "."+name+".tmp-*")
	if err != nil {
		return fmt.Errorf("stage %s: %w", name, err)
	}
	temporaryName := temporary.Name()
	defer func() { _ = os.Remove(temporaryName) }()
	_, writeErr := temporary.Write(data)
	chmodErr := temporary.Chmod(mode)
	syncErr := temporary.Sync()
	closeErr := temporary.Close()
	if err := errors.Join(writeErr, chmodErr, syncErr, closeErr); err != nil {
		return fmt.Errorf("write %s: %w", name, err)
	}
	target := filepath.Join(directory, name)
	if info, err := os.Lstat(target); err == nil && (!info.Mode().IsRegular() || info.Mode()&os.ModeSymlink != 0) {
		return fmt.Errorf("node lease metadata %s is not a regular file", name)
	}
	return os.Rename(temporaryName, target)
}
