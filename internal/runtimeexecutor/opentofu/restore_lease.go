package opentofu

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"sort"

	"github.com/kombifyio/stackkits/internal/confinedfs"
)

// GenericRestoreAdmission holds the destination project locks until generic
// recovery has finished its writes and engine calls. It is local to one
// operation and must be closed before invoking a governed recovery child.
type GenericRestoreAdmission struct {
	fs          *confinedfs.Root
	transaction *confinedfs.Transaction
	locks       []*confinedfs.OutputLock
	roots       map[string]bool
	closeErr    error
}

// A context borrows a live operation lease; only its acquiring caller closes it.
// It is never transferred to a governed executable or to a detached process.
type genericAdmissionContextKey struct{}

func (a *GenericRestoreAdmission) Context(ctx context.Context) context.Context {
	return context.WithValue(ctx, genericAdmissionContextKey{}, a)
}

// WithoutGenericRestoreAdmission keeps cancellation and lifecycle authority,
// but requires a governed child to acquire its normal executor admission.
func WithoutGenericRestoreAdmission(ctx context.Context) context.Context {
	return context.WithValue(ctx, genericAdmissionContextKey{}, struct{}{})
}

// AdmitGenericOperation acquires the complete current/destination batch at a
// public execution entry, or checks a nested call against its caller's lease.
// The returned release is a no-op for borrowed admission.
func AdmitGenericOperation(ctx context.Context, workspace string, roots []string) (context.Context, func() error, error) {
	return admitGenericOperation(ctx, workspace, roots, true)
}

// AdmitSelectedGenericOperation admits a sealed operation's explicit ordinary
// destinations without discovering unrelated managers. A containing lease is
// still borrowed and rechecked in full. This does not select or recover owners.
func AdmitSelectedGenericOperation(ctx context.Context, workspace string, roots []string) (context.Context, func() error, error) {
	return admitGenericOperation(ctx, workspace, roots, false)
}

// A single workload owns only its explicit project. Inventory, recovery and
// workspace execution use discovery instead. Either scope borrows a containing
// lease in full: CheckRoots rechecks all its members and rejects extensions.
func admitGenericOperation(ctx context.Context, workspace string, roots []string, discover bool) (context.Context, func() error, error) {
	if ctx == nil {
		return ctx, nil, errors.New("generic operation requires a context")
	}
	if a, ok := ctx.Value(genericAdmissionContextKey{}).(*GenericRestoreAdmission); ok {
		if err := a.CheckRoots(workspace, roots); err != nil {
			return ctx, nil, err
		}
		return ctx, func() error { return nil }, nil
	}
	a, err := acquireGenericRestoreAdmission(workspace, roots, discover)
	if err != nil {
		return ctx, nil, err
	}
	return a.Context(ctx), a.Close, nil
}

// Close releases all project locks in reverse order, then their held workspace.
func (a *GenericRestoreAdmission) Close() error {
	if a == nil {
		return nil
	}
	for index := len(a.locks) - 1; index >= 0; index-- {
		a.closeErr = errors.Join(a.closeErr, a.locks[index].Release())
	}
	a.locks = nil
	if a.transaction != nil {
		a.closeErr = errors.Join(a.closeErr, a.transaction.Close())
		a.transaction = nil
	}
	if a.fs != nil {
		a.closeErr = errors.Join(a.closeErr, a.fs.Close())
		a.fs = nil
	}
	return a.closeErr
}

// requireRoots prevents a nested writer from extending the lease's fixed set.
func (a *GenericRestoreAdmission) requireRoots(roots []string) error {
	if a == nil || a.transaction == nil {
		return errors.New("generic restore admission is closed")
	}
	for _, root := range roots {
		if !a.roots[root] {
			return fmt.Errorf("generic restore destination %s is outside the held admission", root)
		}
	}
	return requireGenericRestoreDestinations(a.transaction, roots)
}

// CheckRoots validates reuse by a nested lifecycle reader/writer. Reuse is
// workspace-bound and cannot extend the already locked destination set.
func (a *GenericRestoreAdmission) CheckRoots(workspace string, roots []string) error {
	if a == nil || a.transaction == nil {
		return errors.New("generic restore admission is closed")
	}
	absolute, err := filepath.Abs(workspace)
	if err != nil {
		return err
	}
	if absolute != a.transaction.Name() {
		return errors.New("generic restore admission belongs to another workspace")
	}
	if err := a.requireRoots(roots); err != nil {
		return err
	}
	all := make([]string, 0, len(a.roots))
	for root := range a.roots {
		all = append(all, root)
	}
	sort.Strings(all)
	return requireGenericRestoreDestinations(a.transaction, all)
}

// RequireGenericRestoreAdmission is a point check for nested writers whose
// entry point already holds AcquireGenericRestoreAdmission. It checks only
// the supplied destinations and never reacquires their project locks.
func RequireGenericRestoreAdmission(workspaceRoot string, runtimeRoots []string) (returnErr error) {
	fs, err := confinedfs.Open(workspaceRoot)
	if err != nil {
		return err
	}
	defer func() { returnErr = errors.Join(returnErr, fs.Close()) }()
	tx, err := fs.BeginTransaction()
	if err != nil {
		return err
	}
	defer func() { returnErr = errors.Join(returnErr, tx.Close()) }()
	roots, err := genericRestoreDestinations(tx, runtimeRoots, false)
	if err != nil {
		return err
	}
	return requireGenericRestoreDestinations(tx, roots)
}
