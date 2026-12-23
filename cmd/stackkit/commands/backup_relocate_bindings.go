package commands

import (
	"errors"
	"fmt"
	"path/filepath"

	"github.com/kombifyio/stackkits/internal/architecturev2"
	"github.com/kombifyio/stackkits/internal/resolvedplan"
)

// The Home backup target and the inter-site link of a Modern Homelab are bound
// to the hash of the StackSpec they were issued for, so every relocation
// invalidates the bindings in the Inventory. They carry over to the successor
// StackSpec exactly as an Advanced change set carries them over
// (advancedExternalBindingSuccessors): the same target, custody, release and
// issue time. A relocation that changes the bridge itself needs a binding its
// external authority issues for the candidate.

// inventoryForRelocation returns the Inventory spec resolves with: inventory
// itself, or inventory with those bindings carried over.
func inventoryForRelocation(service *architecturev2.Service, spec, inventory []byte) ([]byte, error) {
	_, err := service.Resolve(architecturev2.ResolveInput{StackSpec: spec, Inventory: inventory})
	if err == nil {
		return inventory, nil
	}
	var compileErr *resolvedplan.CompileError
	if !errors.As(err, &compileErr) || compileErr.Code != resolvedplan.ErrExternalHomeBackupTargetBindingMismatch && compileErr.Code != resolvedplan.ErrExternalFederationLinkBindingMismatch {
		return nil, err
	}
	carried, _, carryErr := advancedExternalBindingSuccessors(service, spec, inventory)
	if carryErr != nil {
		return nil, errors.Join(err, fmt.Errorf("carry the Home bindings over to the relocation: %w", carryErr))
	}
	if _, err = service.Resolve(architecturev2.ResolveInput{StackSpec: spec, Inventory: carried}); err != nil {
		return nil, err
	}
	return carried, nil
}

// adoptRelocationBindings makes the workspace Inventory resolve spec before
// Home generates it. source is an Inventory that holds the bindings for spec:
// the one of the admission Home signed for its member under exactly this
// StackSpec, or the one the operator named. Without a source the bindings in
// the workspace Inventory are carried over. Nothing but those two kinds of
// binding changes; generation validates them against the plan as always.
func adoptRelocationBindings(service *architecturev2.Service, workspace string, spec, source []byte) error {
	return withLifecycleMutation(workspace, "backup relocate", func() error {
		return adoptRelocationBindingsLocked(service, workspace, spec, source)
	})
}

func adoptRelocationBindingsLocked(service *architecturev2.Service, workspace string, spec, source []byte) error {
	raw, path, err := locateArchitectureV2Inventory(workspace, "")
	if err != nil || path == "" {
		return err
	}
	if source == nil {
		if source, err = inventoryForRelocation(service, spec, raw); err != nil {
			return err
		}
	}
	current, err := decodeInventoryDocument(raw)
	if err != nil {
		return err
	}
	target, err := decodeInventoryDocument(source)
	if err != nil {
		return err
	}
	changed := false
	for _, kind := range []string{"externalHomeBackupTargetBindings", "externalFederationLinkBindings"} {
		equal, err := sameInventoryValue(current[kind], target[kind])
		if err != nil {
			return err
		}
		if equal {
			continue
		}
		changed = true
		if target[kind] == nil {
			delete(current, kind)
			continue
		}
		current[kind] = target[kind]
	}
	if !changed {
		return nil
	}
	relative, err := filepath.Rel(workspace, path)
	if err != nil {
		return err
	}
	encoded, err := encodeInventoryDocument(resolvedplan.InventoryFacts(current), path)
	if err != nil {
		return err
	}
	if err := writeFederationPrivateAtomic(workspace, filepath.ToSlash(relative), encoded); err != nil {
		return fmt.Errorf("persist the Home bindings of the relocation: %w", err)
	}
	return nil
}

func sameInventoryValue(left, right any) (bool, error) {
	leftHash, err := resolvedplan.CanonicalSHA256(map[string]any{"value": left})
	if err != nil {
		return false, err
	}
	rightHash, err := resolvedplan.CanonicalSHA256(map[string]any{"value": right})
	return leftHash == rightHash, err
}
