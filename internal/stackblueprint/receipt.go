package stackblueprint

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"reflect"
	"strings"

	"github.com/kombifyio/stackkits/internal/config"
	"github.com/kombifyio/stackkits/internal/confinedfs"
	"github.com/kombifyio/stackkits/internal/localevidence"
	"github.com/kombifyio/stackkits/internal/resolvedplan"
	"github.com/kombifyio/stackkits/internal/stackspecintent"
)

// The next receipt has the same format as the final one. Its approval binds
// both StackSpec revisions and the preceding receipt. A rename publishes it
// without requiring space for a second copy after the intent has changed.
const pendingLockPath = ".stackkit/blueprint-lock.pending.json"

type receiptState struct {
	active    *Lock
	pending   os.FileInfo
	installed bool
}

// ReadWorkspace reads the local intent and its effective ancestor without
// writing. A crash before publishing the StackSpec leaves the old receipt in
// force. Afterwards the new receipt is authoritative even before its rename.
func (p *Previewer) ReadWorkspace(workspace, specPath string, input *PreviewInput) (returnErr error) {
	dir, spec, err := stackspecintent.ResolvePath(workspace, specPath)
	if err != nil {
		return err
	}
	if err := checkSpecTarget(spec); err != nil {
		return err
	}
	root, err := confinedfs.Open(dir)
	if err != nil {
		return err
	}
	defer func() { returnErr = errors.Join(returnErr, root.Close()) }()
	tx, err := root.BeginTransaction()
	if err != nil {
		return err
	}
	defer func() { returnErr = errors.Join(returnErr, tx.Close()) }()
	var current []byte
	if exists, _, err := tx.Exists(spec); err != nil {
		return err
	} else if exists {
		current, _, err = tx.ReadStable(spec)
		if err != nil {
			return err
		}
		if len(current) == 0 {
			return errors.New("the local StackSpec is empty")
		}
	}
	state, err := p.receipts(tx, input.Blueprint, spec, current)
	if err != nil {
		return err
	}
	input.Current, input.Lock, input.target = current, state.active, spec
	return nil
}

func checkSpecTarget(spec string) error {
	if strings.EqualFold(spec, LockPath) || strings.EqualFold(spec, pendingLockPath) {
		return errors.New("StackSpec path cannot be an import receipt")
	}
	return nil
}

func targetDigest(spec string) string {
	if spec == "" {
		spec = config.GetDefaultSpecPath()
	}
	return stackspecintent.Revision([]byte(spec))
}

func readReceipt(tx *confinedfs.Transaction, path string, original *Blueprint) (*Lock, os.FileInfo, error) {
	exists, _, err := tx.Exists(path)
	if err != nil || !exists {
		return nil, nil, err
	}
	data, info, err := tx.ReadStableBounded(path, maxLockBytes)
	if err != nil {
		return nil, nil, err
	}
	lock, err := decodeLock(data, original)
	if err != nil {
		return nil, nil, fmt.Errorf("invalid local receipt %s: %w", path, err)
	}
	return lock, info, nil
}

func (p *Previewer) receipts(tx *confinedfs.Transaction, incoming Blueprint, spec string, current []byte) (receiptState, error) {
	var state receiptState
	active, _, err := readReceipt(tx, LockPath, &incoming)
	if err != nil {
		return state, err
	}
	if active != nil {
		if target := active.Approval.Binds["target"]; target != "" && target != targetDigest(spec) {
			return state, errors.New("the local import receipt belongs to a different StackSpec path. Restore the original filename and use --spec with that exact spelling")
		}
	}
	next, info, err := readReceipt(tx, pendingLockPath, nil)
	if err != nil {
		return state, err
	}
	if next == nil {
		return receiptState{active: active}, nil
	}
	var previous string
	if active != nil {
		if previous, err = resolvedplan.CanonicalSHA256(active); err != nil {
			return state, err
		}
	}
	binds := next.Approval.Binds
	if binds["target"] != targetDigest(spec) || previous != binds["lock"] || !stackspecintent.IsCanonicalSHA256(binds["candidateSpec"]) ||
		binds["candidateSpec"] == binds["baseSpec"] {
		return state, errors.New("unfinished import does not follow the local receipt")
	}
	// Use the very same CUE-normalized identity as the CAS writer. Even
	// after publication, reformatting YAML must not strand the receipt.
	var revision string
	if len(current) > 0 {
		validated, err := p.service.ValidateStackSpec(current)
		if err != nil {
			return state, err
		}
		revision = validated.SpecHash
	}
	switch revision {
	case binds["candidateSpec"]:
		return receiptState{active: next, pending: info, installed: true}, nil
	case binds["baseSpec"]:
		return receiptState{active: active, pending: info}, nil
	default:
		start := binds["baseSpec"]
		if start == "" {
			start = "absent"
		}
		return state, fmt.Errorf("the StackSpec changed during an unfinished import. Keep your edits separately and restore the starting (%s) or approved (%s) revision named by %s before retrying", start, binds["candidateSpec"], pendingLockPath)
	}
}

// An old approval can only confirm the exact installed receipt, never authorize
// a new intent. The installed plan is rechecked. Only the starting spec,
// ancestor and decision report differ once the approved apps are resident.
func (l Lock) resumes(installed *Lock, digest string) bool {
	binds := l.Approval.Binds
	if installed == nil || digest != installed.Approval.Digest || binds["candidateSpec"] != binds["baseSpec"] || !l.repeats(installed) {
		return false
	}
	for name, value := range binds {
		switch name {
		case "baseSpec", "lock", "fit":
			continue
		}
		if installed.Approval.Binds[name] != value {
			return false
		}
	}
	return true
}

func receiptBytes(lock Lock) ([]byte, error) {
	data, err := json.MarshalIndent(lock, "", "  ")
	if err != nil {
		return nil, err
	}
	data = append(data, '\n')
	if len(data) > maxLockBytes {
		return nil, errors.New("the approved blueprint receipt exceeds its local size limit")
	}
	if _, err := decodeLock(data, nil); err != nil {
		return nil, fmt.Errorf("the approved receipt could not be read back: %w", err)
	}
	return data, nil
}

func promoteReceipt(tx *confinedfs.Transaction, expected []byte, prior os.FileInfo) error {
	staged, info, err := tx.ReadStableBounded(pendingLockPath, maxLockBytes)
	if err != nil {
		return err
	}
	if (prior != nil && !os.SameFile(prior, info)) || !bytes.Equal(staged, expected) {
		return errors.New("the staged import receipt changed")
	}
	if _, err := tx.ReplaceRegularFile(pendingLockPath, LockPath); err != nil {
		return fmt.Errorf("the approved StackSpec was saved. Retry the same import to confirm its receipt: %w", err)
	}
	return nil
}

func (p *Previewer) prepareReceipt(workspace string, input PreviewInput, lock Lock, resume bool) stackspecintent.PrepareReceipt {
	return func(tx *confinedfs.Transaction, view confinedfs.View, spec string, before []byte) (func() error, error) {
		if err := checkSpecTarget(spec); err != nil {
			return nil, err
		}
		if targetDigest(spec) != lock.Approval.Binds["target"] {
			return nil, ErrStaleApproval
		}
		state, err := p.receipts(tx, input.Blueprint, spec, before)
		if err != nil {
			return nil, err
		}
		if !reflect.DeepEqual(state.active, input.Lock) || (resume && state.pending != nil && !state.installed) {
			return nil, ErrStaleApproval
		}
		if input.PublicationDigest != "" {
			if lock.Publication == nil || lock.Publication.Digest != input.PublicationDigest {
				return nil, ErrStaleApproval
			}
			review, err := reviewPublication(lock.Publication.Digest, lock.Source.Digest)
			if err != nil {
				return nil, err
			}
			if review.Status != publicationListed || review.Provenance != *lock.Publication {
				return nil, ErrStaleApproval
			}
		}
		if state.installed {
			staged, err := receiptBytes(*state.active)
			if err != nil {
				return nil, err
			}
			if err := promoteReceipt(tx, staged, state.pending); err != nil {
				return nil, err
			}
		} else if state.pending != nil {
			// A fresh approval of this exact base supersedes an uninstalled
			// proposal. Never remove the previous, installed receipt.
			if err := tx.RemoveRegularFile(pendingLockPath, state.pending); err != nil {
				return nil, err
			}
		}
		sameSpec := lock.Approval.Binds["candidateSpec"] == lock.Approval.Binds["baseSpec"]
		if sameSpec && lock.repeats(input.Lock) && input.Lock.Approval.Binds["target"] != "" {
			return func() error { return nil }, nil
		}
		data, err := receiptBytes(lock)
		if err != nil {
			return nil, err
		}
		if err := tx.MkdirAll(".stackkit", 0o750); err != nil {
			return nil, err
		}
		if sameSpec {
			// Only the receipt changes. A single atomic write is sufficient.
			return func() error {
				if _, err := view.WriteAtomic0600(LockPath, data); err != nil {
					return err
				}
				return localevidence.HandWorkspaceFileToOwner(workspace, LockPath)
			}, nil
		}
		if _, err := view.WriteAtomic0600NoReplace(pendingLockPath, data); err != nil {
			return nil, fmt.Errorf("stage the approved import receipt before saving the StackSpec: %w", err)
		}
		if err := localevidence.HandWorkspaceFileToOwner(workspace, pendingLockPath); err != nil {
			return nil, err
		}
		return func() error { return promoteReceipt(tx, data, nil) }, nil
	}
}
