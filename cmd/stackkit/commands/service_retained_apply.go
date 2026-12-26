package commands

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"time"

	"github.com/kombifyio/stackkits/internal/actionableerror"
	"github.com/kombifyio/stackkits/internal/architecturev2"
	"github.com/kombifyio/stackkits/internal/confinedfs"
	"github.com/kombifyio/stackkits/internal/localevidence"
	"github.com/kombifyio/stackkits/internal/productkits"
	"github.com/kombifyio/stackkits/internal/resolvedplan"
	"github.com/kombifyio/stackkits/internal/servicecontrol"
)

// Service commands operate on what actually runs on this node. When the current
// release refuses the stored StackSpec (or the description moved on without an
// Apply), starting, stopping, restarting and reading logs fall back to the last
// owner-signed Apply retained beside its verified receipt — matching
// inspectHomeBackupAuthority without authorizing an Apply.

// homeServiceAuthority carries the resolved service controller together with
// whether it came from a retained signed Apply and whether a later Apply
// started without finishing.
type homeServiceAuthority struct {
	controller      *servicecontrol.Controller
	retained        bool
	unfinishedApply bool
	appliedAt       time.Time
	currentErr      error
}

// retainedServiceUnavailableError reports a home whose current description does
// not verify and whose last signed Apply cannot carry service control either.
type retainedServiceUnavailableError struct{ current, retained error }

func (e *retainedServiceUnavailableError) Error() string {
	return "services on this server cannot be controlled: " + e.retained.Error() + "; the current StackSpec does not verify either: " + backupRefusalText(e.current)
}

func (e *retainedServiceUnavailableError) Unwrap() []error { return []error{e.current, e.retained} }

func (e *retainedServiceUnavailableError) ActionableStatus() string { return "failed" }

func (e *retainedServiceUnavailableError) ActionableError() actionableerror.Contract {
	next := "Correct what this message names and run `stackkit apply`."
	if fields := resolvedplan.RefusedStackSpecFields(e.current); len(fields) > 0 {
		next = "Correct " + strings.Join(fields, ", ") + " in the StackSpec and run `stackkit apply`."
	}
	return actionableerror.New("stackkit_command_failed", "service_retained_apply_unusable",
		"Services on this server cannot be controlled: neither its current StackSpec nor its last signed Apply can be read.",
		[]string{next}, false)
}

// retainedServiceUnfinishedApplyError refuses service mutations when a later
// Apply started after the retained Apply and did not finish: runtime files on
// disk may already reflect the newer unfinished Apply, so mutating or signing
// desired state against the earlier plan would misstate the server's state.
type retainedServiceUnfinishedApplyError struct {
	appliedAt time.Time
}

func (e *retainedServiceUnfinishedApplyError) Error() string {
	return "the last Apply on this server did not finish; services cannot be changed from the earlier Apply of " + e.appliedAt.Format(time.RFC3339)
}

func (e *retainedServiceUnfinishedApplyError) ActionableStatus() string { return "failed" }

func (e *retainedServiceUnfinishedApplyError) ActionableError() actionableerror.Contract {
	return actionableerror.New("stackkit_command_failed", "service_apply_unfinished",
		"The last Apply on this server did not finish, so services cannot be changed from the earlier Apply.",
		[]string{"Finish or recover the interrupted Apply with `stackkit apply` before changing services; `stackkit service logs` remains available for diagnosis."}, false)
}

// inspectHomeServiceAuthority resolves the service controller for a workspace:
// the verified current generation answers first, and the newest owner-signed
// retained Apply answers otherwise when safe.
func inspectHomeServiceAuthority(ctx context.Context, workspace, requestedSpec string) (homeServiceAuthority, error) {
	authority, currentErr := inspectNativeV2AppliedAuthority(ctx, workspace, requestedSpec)
	if currentErr == nil {
		planPath := filepath.Join(workspace, filepath.FromSlash(authority.OutputRoot), ".stackkit", "resolved-plan.json")
		controller, err := servicecontrol.NewOSController(workspace, planPath, authority.Plan)
		if err != nil {
			return homeServiceAuthority{}, err
		}
		return homeServiceAuthority{controller: controller}, nil
	}
	// Do not fall back on host-level or caller-cancellation errors, or on
	// Modern Homelab members where local owner lifecycle is refused.
	if errors.Is(currentErr, confinedfs.ErrOutputLockBusy) ||
		errors.Is(currentErr, errModernLifecycleUnsupported) ||
		isModernCloudMember(workspace) ||
		ctx.Err() != nil {
		return homeServiceAuthority{}, currentErr
	}
	retained, err := inspectRetainedServiceAuthority(ctx, workspace)
	switch {
	case err == nil:
		retained.currentErr = currentErr
		return retained, nil
	case errors.Is(err, errNoRetainedApply):
		return homeServiceAuthority{}, currentErr
	case errors.Is(err, errModernLifecycleUnsupported):
		return homeServiceAuthority{}, err
	}
	return homeServiceAuthority{}, &retainedServiceUnavailableError{current: currentErr, retained: err}
}

func inspectRetainedServiceAuthority(ctx context.Context, workspace string) (homeServiceAuthority, error) {
	root, err := confinedfs.Open(workspace)
	if err != nil {
		return homeServiceAuthority{}, err
	}
	defer func() { _ = root.Close() }()
	workspace = root.Name()
	record, _, _, err := readNewestSignedApply(workspace, root)
	if err != nil {
		return homeServiceAuthority{}, err
	}
	journal, err := architecturev2.NewProductApplyFileJournal(workspace)
	if err != nil {
		return homeServiceAuthority{}, err
	}
	defer func() { _ = journal.Close() }()
	apply, err := journal.LoadRetainedApply(ctx, record)
	if err != nil {
		return homeServiceAuthority{}, err
	}
	if apply.KitSlug == productkits.Modern {
		return homeServiceAuthority{}, modernLocalLifecycleRefusal(workspace)
	}
	owner, err := localevidence.LoadOwnerCustody(workspace)
	if err != nil {
		return homeServiceAuthority{}, fmt.Errorf("verify local owner custody: %w", err)
	}
	binding, err := localevidence.CurrentOwnerRuntimeBinding(workspace)
	if err != nil {
		return homeServiceAuthority{}, fmt.Errorf("verify the sign-in owner binding: %w", err)
	}
	if binding.OwnerRef != owner.OwnerRef {
		return homeServiceAuthority{}, errors.New("the sign-in owner binding differs from local owner custody")
	}
	unfinished, err := journal.ApplyUnfinishedSince(ctx, apply.AppliedAt)
	if err != nil {
		return homeServiceAuthority{}, err
	}
	planBytes, err := retainedResolvedPlanBytes(apply)
	if err != nil {
		return homeServiceAuthority{}, err
	}
	controller, err := servicecontrol.NewRetainedOSController(workspace, planBytes, apply.Binding.PlanHash)
	if err != nil {
		return homeServiceAuthority{}, err
	}
	return homeServiceAuthority{
		controller:      controller,
		retained:        true,
		unfinishedApply: unfinished,
		appliedAt:       apply.AppliedAt,
	}, nil
}

func retainedResolvedPlanBytes(apply architecturev2.RetainedApply) ([]byte, error) {
	var selected []byte
	for _, artifact := range apply.Artifacts() {
		if artifact.OwnerKind != "plan" || artifact.ID != "resolved-plan" {
			continue
		}
		if selected != nil {
			return nil, errors.New("the last Apply keeps more than one resolved plan")
		}
		selected = artifact.Content
	}
	if len(selected) == 0 {
		return nil, errors.New("the last Apply keeps no resolved plan")
	}
	return selected, nil
}
