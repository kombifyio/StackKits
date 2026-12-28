package opentofu

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path"
	"path/filepath"

	"github.com/kombifyio/stackkits/internal/confinedfs"
)

// handoffRestoredRoot installs the current ordinary executor identity derived
// from verified checkpoint generation metadata, never an alleged old marker.
// A markerless root must first authenticate its exact restored file closure.
// The caller holds the complete destination lease and verified checkpoint.
func (a *GenericRestoreAdmission) handoffRestoredRoot(root, checkpoint string, marker RootMarker) error {
	if err := a.requireRoots([]string{root}); err != nil {
		return err
	}
	if err := a.CheckRoots(a.transaction.Name(), []string{root}); err != nil {
		return err
	}
	if IsPlatformProviderExecution(marker.Execution) {
		return errors.New("platform-manager recreation requires explicit recovery")
	}
	if err := validateRootMarker(filepath.Join(a.transaction.Name(), filepath.FromSlash(root)), marker); err != nil {
		return err
	}
	exists, _, err := a.transaction.Exists(path.Join(root, MarkerFile))
	if err != nil {
		return err
	}
	if !exists {
		proof, err := readRootPreparation(a.transaction, root)
		if err != nil {
			return err
		}
		if proof.Purpose != RootPreparationRecovery || proof.Authority != checkpoint {
			return errors.New("restored root handoff differs from the verified checkpoint")
		}
	}
	if err := a.transaction.CheckSiblingStaging(root, true); err != nil {
		return err
	}
	encoded, err := json.Marshal(marker)
	if err != nil {
		return err
	}
	view, err := a.fs.View(".")
	if err != nil {
		return err
	}
	return writePreparedRootFile(a.transaction, view, path.Dir(root), path.Join(root, MarkerFile), append(encoded, '\n'), true)
}

// OrdinaryRootRecreation is a verified checkpoint payload and the identity of
// its current ordinary executor. The receipt authenticates file preparation;
// the handoff marker identifies the executor that may now mutate those files.
type OrdinaryRootRecreation struct {
	RuntimeRoot string
	Marker      RootMarker
	Files       map[string][]byte
}

// RecreateOrdinaryRoots retains the admission's exact held workspace handles.
// Every destination and publication domain passes before the first write.
func (a *GenericRestoreAdmission) RecreateOrdinaryRoots(ctx context.Context, checkpoint string, batch []OrdinaryRootRecreation) error {
	var roots []string
	for _, item := range batch {
		roots = append(roots, item.RuntimeRoot)
	}
	if err := a.requireRoots(roots); err != nil {
		return err
	}
	if err := a.CheckRoots(a.transaction.Name(), roots); err != nil {
		return err
	}
	for _, item := range batch {
		if IsPlatformProviderExecution(item.Marker.Execution) {
			return errors.New("platform-manager recreation requires explicit recovery")
		}
		if err := validateRootMarker(filepath.Join(a.transaction.Name(), filepath.FromSlash(item.RuntimeRoot)), item.Marker); err != nil {
			return err
		}
		if err := a.transaction.CheckSiblingStaging(item.RuntimeRoot, true); err != nil {
			return err
		}
	}
	view, err := a.fs.View(".")
	if err != nil {
		return err
	}
	for _, item := range batch {
		if err := ctx.Err(); err != nil {
			return err
		}
		if _, err := WriteGenericRootFiles(a.transaction, view, item.RuntimeRoot, RootPreparationRecovery, checkpoint, item.Files); err != nil {
			return err
		}
		if err := a.handoffRestoredRoot(item.RuntimeRoot, checkpoint, item.Marker); err != nil {
			return err
		}
	}
	return nil
}

// handoffPreparedExecutor establishes current ordinary ownership before Core or
// contract native side effects. The exact artifact identity was validated by
// the creator; this is not a historical checkpoint marker.
func (a *GenericRestoreAdmission) handoffPreparedExecutor(root string, marker RootMarker, authority string) error {
	if err := a.requireRoots([]string{root}); err != nil {
		return err
	}
	if err := a.CheckRoots(a.transaction.Name(), []string{root}); err != nil {
		return err
	}
	if IsPlatformProviderExecution(marker.Execution) || !validDigest(authority) {
		return errors.New("ordinary executor handoff requires its exact artifact authority")
	}
	if err := validateRootMarker(filepath.Join(a.transaction.Name(), filepath.FromSlash(root)), marker); err != nil {
		return err
	}
	exists, _, err := a.transaction.Exists(root)
	if err != nil {
		return err
	}
	if !exists {
		return publishOrdinaryRoot(a.fs, a.transaction, root, marker, authority)
	}
	marked, _, err := a.transaction.Exists(path.Join(root, MarkerFile))
	if err != nil {
		return err
	}
	if marked {
		prepared, _, err := a.transaction.Exists(path.Join(root, RootPreparationFile))
		if err != nil {
			return err
		}
		if prepared {
			return a.transaction.CheckSiblingStaging(root, true)
		}
		return nil
	}
	if _, err := readRootPreparation(a.transaction, root); err != nil {
		return err
	}
	if err := a.transaction.CheckSiblingStaging(root, true); err != nil {
		return err
	}
	encoded, err := json.Marshal(marker)
	if err != nil {
		return err
	}
	view, err := a.fs.View(".")
	if err != nil {
		return err
	}
	return writePreparedRootFile(a.transaction, view, path.Dir(root), path.Join(root, MarkerFile), append(encoded, '\n'), true)
}

// publishOrdinaryRoot publishes the current marker and signed digest-only
// ownership receipt together, under the caller's held destination lease. Staging
// stays on the destination filesystem, outside the authenticated root closure.
func publishOrdinaryRoot(fs *confinedfs.Root, tx *confinedfs.Transaction, root string, marker RootMarker, authority string) error {
	if IsPlatformProviderExecution(marker.Execution) || !validDigest(authority) {
		return errors.New("ordinary root publication requires exact executor authority")
	}
	if err := validateRootMarker(filepath.Join(tx.Name(), filepath.FromSlash(root)), marker); err != nil {
		return err
	}
	if err := tx.CheckSiblingStaging(root, true); err != nil {
		return err
	}
	encoded, err := json.Marshal(marker)
	if err != nil {
		return err
	}
	view, err := fs.View(".")
	if err != nil {
		return err
	}
	// Publish the first root and its truthful current executor identity together.
	// Staging is on the project filesystem, outside the authenticated closure.
	if err := tx.MkdirAll(path.Dir(root), 0700); err != nil {
		return err
	}
	stage, err := tx.CreatePrivateDirectoryAt(path.Dir(root), "stackkit-executor-root-")
	if err != nil {
		return err
	}
	defer func() {
		if stage != "" {
			_ = tx.RemoveTree(stage)
		}
	}()
	result, err := view.WriteAtomic0600(path.Join(stage, MarkerFile), append(encoded, '\n'))
	if err != nil {
		return err
	}
	if !result.DirectorySynced {
		return fmt.Errorf("ordinary ownership publication requires directory durability: %w", errors.ErrUnsupported)
	}
	proof := rootPreparation{SchemaVersion: "stackkit.opentofu-root-preparation/v1", Root: root,
		Purpose: rootPreparationOwned, Authority: authority,
		Files: map[string]preparedRootFile{path.Join(root, MarkerFile): {SHA256: []string{digestBytes(append(encoded, '\n'))}}}}
	if err := writeRootPreparation(tx, view, stage, proof); err != nil {
		return err
	}
	installed, err := tx.Rename(stage, root)
	if installed {
		stage = ""
	}
	if err != nil {
		return err
	}
	supported, err := tx.SyncDirectory(path.Dir(root))
	if err != nil {
		return err
	}
	if !supported {
		return fmt.Errorf("ordinary ownership publication requires directory durability: %w", errors.ErrUnsupported)
	}
	return nil
}
