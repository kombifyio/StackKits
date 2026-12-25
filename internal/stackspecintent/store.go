// Package stackspecintent owns the only first-party persistence contract for
// canonical StackSpec v2 intent.
package stackspecintent

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"strings"

	"github.com/kombifyio/stackkits/internal/architecturev2"
	"github.com/kombifyio/stackkits/internal/confinedfs"
	"github.com/kombifyio/stackkits/internal/lifecyclemutation"
	"github.com/kombifyio/stackkits/internal/localevidence"
	"github.com/kombifyio/stackkits/internal/resolvedplan"
	"github.com/kombifyio/stackkits/internal/runtimeprofile"
	"github.com/kombifyio/stackkits/internal/stackspecmigration"
)

type Outcome string

const (
	OutcomeCreated        Outcome = "created"
	OutcomeAlreadyApplied Outcome = "already-applied"
	OutcomeReplaced       Outcome = "replaced"
)

type ErrorCode string

const (
	ErrInvalidCandidate ErrorCode = "invalid-candidate"
	ErrInvalidExpected  ErrorCode = "invalid-expected-hash"
	ErrCASRequired      ErrorCode = "compare-and-swap-required"
	ErrCASConflict      ErrorCode = "compare-and-swap-conflict"
	ErrMissingTarget    ErrorCode = "compare-and-swap-missing-target"
	ErrInvalidCurrent   ErrorCode = "invalid-current-intent"
	ErrResumeRequired   ErrorCode = "already-applied-intent-required"
)

type Error struct {
	Code              ErrorCode
	CurrentSpecHash   string
	CandidateSpecHash string
	Cause             error
}

func (e *Error) Error() string {
	if e == nil {
		return "StackSpec intent persistence failed"
	}
	if e.Cause != nil {
		return e.Cause.Error()
	}
	return string(e.Code)
}

func (e *Error) Unwrap() error {
	if e == nil {
		return nil
	}
	return e.Cause
}

type Request struct {
	WorkspaceRoot    string
	SpecPath         string
	Candidate        []byte
	ExpectedSpecHash string
	BuildVersion     string
	Authority        *architecturev2.Service
	// AdmitPrivilegedRouteSettlement lets an explicit candidate replace a stored
	// intent the current contract refuses for privileged access policies
	// without the owner opt-in, when it is exactly their settlement. A writer
	// that authors intent itself (a kit template) never sets it, so a template
	// default can never stand in for the owner's choice.
	AdmitPrivilegedRouteSettlement bool
	// RequireAlreadyApplied admits only an unchanged existing canonical intent.
	// It cannot create or replace intent, even with a matching expected hash.
	RequireAlreadyApplied bool
}

type Result struct {
	Outcome          Outcome
	KitProfile       stackspecmigration.KitProfile
	SpecHash         string
	PreviousSpecHash string
	Canonical        []byte

	// Settlement is set when the replaced intent was refused for privileged
	// access policies without the owner opt-in and the candidate settled them.
	// PreviousSpecHash is then the Revision of the stored bytes.
	Settlement *Settlement
}

// Persist acquires the non-blocking intent writer lock before validating
// candidate and current intent through the same embedded CUE authority. It
// performs exact-hash CAS beneath one held workspace root and never accepts v1.
func Persist(request Request) (result Result, returnErr error) {
	err := lifecyclemutation.WithIdleMutation(
		request.WorkspaceRoot,
		lifecyclemutation.JoinRequest{},
		func() error {
			var persistErr error
			result, persistErr = persist(request)
			return persistErr
		},
	)
	return result, err
}

// PersistWithSnapshotLease reuses the canonical CAS writer beneath the exact
// existing snapshot/transfer lease. The caller must already have verified the
// terminal outcome authorizing the intent change; no new lease is acquired.
func PersistWithSnapshotLease(ctx context.Context, operation string, request Request) (result Result, returnErr error) {
	err := lifecyclemutation.WithAppGroupCustodyTransaction(ctx, request.WorkspaceRoot, operation, func(*confinedfs.Transaction, confinedfs.View) error {
		var persistErr error
		result, persistErr = persist(request)
		return persistErr
	})
	return result, err
}

func persist(request Request) (result Result, returnErr error) {
	absoluteRoot, err := filepath.Abs(request.WorkspaceRoot)
	if err != nil {
		return result, fmt.Errorf("resolve workspace root: %w", err)
	}
	absoluteSpec := request.SpecPath
	if !filepath.IsAbs(absoluteSpec) {
		absoluteSpec = filepath.Join(absoluteRoot, absoluteSpec)
	}
	absoluteSpec, err = filepath.Abs(absoluteSpec)
	if err != nil {
		return result, fmt.Errorf("resolve StackSpec path: %w", err)
	}
	relative, err := filepath.Rel(absoluteRoot, absoluteSpec)
	if err != nil || relative == ".." || strings.HasPrefix(relative, ".."+string(filepath.Separator)) || filepath.IsAbs(relative) {
		return result, fmt.Errorf("StackSpec path must stay beneath the workspace: %s", request.SpecPath)
	}
	portable := filepath.ToSlash(relative)

	root, err := confinedfs.Open(absoluteRoot)
	if err != nil {
		return result, err
	}
	defer func() { returnErr = errors.Join(returnErr, root.Close()) }()
	transaction, err := root.BeginTransaction()
	if err != nil {
		return result, err
	}
	defer func() { returnErr = errors.Join(returnErr, transaction.Close()) }()

	lock, err := transaction.TryAcquireOutputLock(filepath.ToSlash(filepath.Join("intent-authoring", portable)))
	if err != nil {
		return result, fmt.Errorf("acquire non-blocking StackSpec intent lock: %w", err)
	}
	lockClosed := false
	defer func() {
		if !lockClosed {
			returnErr = errors.Join(returnErr, lock.Close())
		}
	}()

	// Contending writers must fail before CUE work. Validation stays beneath
	// the held root and lock, before any intent directory or file is written.
	authority := request.Authority
	if authority == nil {
		service, err := architecturev2.NewEmbeddedService(architecturev2.StackKitsV2Contract(request.BuildVersion))
		if err != nil {
			return result, fmt.Errorf("load embedded StackSpec v2 authority: %w", err)
		}
		authority = service
	}
	candidate, err := authority.ValidateStackSpec(request.Candidate)
	if err != nil {
		return result, &Error{Code: ErrInvalidCandidate, Cause: fmt.Errorf("validate candidate StackSpec v2: %w", err)}
	}
	if err := admitPersistedDataProfile(candidate.CanonicalStackSpec); err != nil {
		return result, &Error{Code: ErrInvalidCandidate, Cause: err}
	}
	result.KitProfile = candidate.KitProfile
	result.SpecHash = candidate.SpecHash
	result.Canonical = append([]byte(nil), candidate.CanonicalStackSpec...)

	expected := strings.TrimSpace(request.ExpectedSpecHash)
	if expected != "" && !IsCanonicalSHA256(expected) {
		return result, &Error{
			Code: ErrInvalidExpected, CandidateSpecHash: result.SpecHash,
			Cause: fmt.Errorf("expected_spec_hash must be lowercase sha256:<64-hex>"),
		}
	}

	parent := filepath.ToSlash(filepath.Dir(relative))
	parentExists := true
	if parent != "." {
		parentExists, _, err = transaction.Exists(parent)
		if err != nil {
			return result, err
		}
	}
	if !parentExists && expected != "" {
		return result, &Error{
			Code: ErrMissingTarget, CandidateSpecHash: result.SpecHash,
			Cause: fmt.Errorf("expected_spec_hash was supplied but no current intent exists"),
		}
	}
	if !parentExists {
		if request.RequireAlreadyApplied {
			return result, &Error{Code: ErrResumeRequired, CandidateSpecHash: result.SpecHash,
				Cause: fmt.Errorf("resume requires an already-applied canonical StackSpec v2 intent")}
		}
		if err := transaction.MkdirAll(parent, 0o750); err != nil {
			return result, err
		}
	}

	view, err := root.View(".")
	if err != nil {
		return result, err
	}
	exists, info, err := transaction.Exists(portable)
	if err != nil {
		return result, err
	}
	if !exists {
		if request.RequireAlreadyApplied {
			return result, &Error{Code: ErrResumeRequired, CandidateSpecHash: result.SpecHash,
				Cause: fmt.Errorf("resume requires an already-applied canonical StackSpec v2 intent")}
		}
		if expected != "" {
			return result, &Error{
				Code: ErrMissingTarget, CandidateSpecHash: result.SpecHash,
				Cause: fmt.Errorf("expected_spec_hash was supplied but no current intent exists"),
			}
		}
		if _, err := view.WriteAtomic0600NoReplace(portable, result.Canonical); err != nil {
			return result, fmt.Errorf("create canonical StackSpec v2 intent: %w", err)
		}
		result.Outcome = OutcomeCreated
	} else {
		if !info.Mode().IsRegular() {
			return result, &Error{Code: ErrInvalidCurrent, CandidateSpecHash: result.SpecHash, Cause: fmt.Errorf("existing intent target is not a regular file")}
		}
		currentRaw, _, err := transaction.ReadStable(portable)
		if err != nil {
			return result, fmt.Errorf("read stable current StackSpec intent: %w", err)
		}
		current, err := authority.ValidateStackSpec(currentRaw)
		var ownerDecision *resolvedplan.PrivilegedRouteOwnerDecision
		if err != nil && request.AdmitPrivilegedRouteSettlement && errors.As(err, &ownerDecision) {
			// The stored intent predates the owner opt-in rule for privileged
			// routes. Only the settlement of exactly the refused policies may
			// replace it; nothing is inferred from the stored value.
			settlement, settleErr := admitStoredIntentSettlement(authority, currentRaw, candidate, ownerDecision.SettlementPolicyRefs(), expected, request.RequireAlreadyApplied)
			if settleErr != nil {
				return result, settleErr
			}
			if _, err := view.WriteAtomic0600(portable, result.Canonical); err != nil {
				return result, fmt.Errorf("replace the stored intent with its privileged route settlement under CAS lock: %w", err)
			}
			result.PreviousSpecHash, result.Outcome, result.Settlement = Revision(currentRaw), OutcomeReplaced, &settlement
		} else {
			if err != nil {
				return result, &Error{
					Code: ErrInvalidCurrent, CandidateSpecHash: result.SpecHash,
					Cause: fmt.Errorf("existing intent is not CUE-valid StackSpec v2; migrate or repair it explicitly: %w", err),
				}
			}
			if err := admitPersistedDataProfile(current.CanonicalStackSpec); err != nil {
				return result, &Error{Code: ErrInvalidCurrent, CurrentSpecHash: current.SpecHash, CandidateSpecHash: result.SpecHash, Cause: err}
			}
			result.PreviousSpecHash = current.SpecHash
			switch {
			case current.SpecHash == result.SpecHash:
				result.Outcome = OutcomeAlreadyApplied
			case request.RequireAlreadyApplied:
				return result, &Error{Code: ErrResumeRequired, CurrentSpecHash: current.SpecHash, CandidateSpecHash: result.SpecHash,
					Cause: fmt.Errorf("resume cannot replace existing canonical StackSpec v2 intent")}
			case expected == "":
				return result, &Error{
					Code: ErrCASRequired, CurrentSpecHash: current.SpecHash, CandidateSpecHash: result.SpecHash,
					Cause: fmt.Errorf("expected_spec_hash is required to replace existing StackSpec v2 intent"),
				}
			case expected != current.SpecHash:
				return result, &Error{
					Code: ErrCASConflict, CurrentSpecHash: current.SpecHash, CandidateSpecHash: result.SpecHash,
					Cause: fmt.Errorf("expected_spec_hash does not match current CUE-normalized intent"),
				}
			default:
				if _, err := view.WriteAtomic0600(portable, result.Canonical); err != nil {
					return result, fmt.Errorf("replace canonical StackSpec v2 intent under CAS lock: %w", err)
				}
				result.Outcome = OutcomeReplaced
			}
		}
	}

	if result.Outcome != OutcomeAlreadyApplied {
		if err := localevidence.HandWorkspaceFileToOwner(absoluteRoot, portable); err != nil {
			return result, err
		}
		installed, _, err := transaction.ReadStable(portable)
		if err != nil {
			return result, fmt.Errorf("re-read installed canonical StackSpec v2 intent: %w", err)
		}
		if !bytes.Equal(installed, result.Canonical) {
			return result, fmt.Errorf("re-read installed canonical StackSpec v2 intent: bytes differ from validated candidate")
		}
	}
	if err := lock.Close(); err != nil {
		return result, fmt.Errorf("release StackSpec intent lock: %w", err)
	}
	lockClosed = true
	return result, nil
}

func admitPersistedDataProfile(canonical []byte) error {
	document, err := stackspecmigration.Read(canonical)
	if err != nil {
		return err
	}
	if document.V2 == nil {
		return fmt.Errorf("canonical StackSpec v2 identity is required for data profile admission")
	}
	return runtimeprofile.AdmitSpec(document.V2.DataProfile)
}

func IsCanonicalSHA256(value string) bool {
	if len(value) != len("sha256:")+64 || !strings.HasPrefix(value, "sha256:") || value != strings.ToLower(value) {
		return false
	}
	for _, character := range strings.TrimPrefix(value, "sha256:") {
		if (character < '0' || character > '9') && (character < 'a' || character > 'f') {
			return false
		}
	}
	return true
}

// ReplaceHeld replaces the stored intent bytes before with after. Both are
// validated by the caller, which holds the lifecycle mutation of the
// workspace; an intent that changed in between stays and is refused.
func ReplaceHeld(workspace, specPath string, before, after []byte) error {
	absolute, err := filepath.Abs(workspace)
	if err != nil {
		return err
	}
	if filepath.IsAbs(specPath) {
		if specPath, err = filepath.Rel(absolute, specPath); err != nil {
			return err
		}
	}
	return persistValidatedBasementDomainMigration(absolute, filepath.ToSlash(specPath), before, after)
}
