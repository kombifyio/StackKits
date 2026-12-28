package commands

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/kombifyio/stackkits/internal/backupexec"
	"github.com/kombifyio/stackkits/internal/backuplifecycle"
	"github.com/kombifyio/stackkits/internal/localbackuppolicy"
	"github.com/kombifyio/stackkits/internal/localbackupruntime"
	"github.com/kombifyio/stackkits/internal/runtimeexecutor/nativehost"
)

const nativeV2BackupMaximumOperationTimeout = 15 * time.Minute

type nativeV2BackupService interface {
	Configure(context.Context, backuplifecycle.ConfigureInput) (backuplifecycle.Configuration, error)
	Rebind(context.Context, backuplifecycle.ConfigureInput) (backuplifecycle.Configuration, bool, error)
	Status(context.Context, backuplifecycle.StatusInput) (backuplifecycle.RepositoryStatus, error)
	Run(context.Context, backuplifecycle.RunInput) (backuplifecycle.SnapshotAnchor, error)
	Restore(context.Context, backuplifecycle.RestoreInput) (backuplifecycle.RestoreResult, error)
}

type nativeV2BackupAbandonService interface {
	AbandonRestore(context.Context, backuplifecycle.RestoreAbandonInput) (backuplifecycle.RestoreAbandonment, error)
}

var newNativeV2BackupService = func(authority nativeV2BackupAuthority) (nativeV2BackupService, error) {
	runtime, err := newNativeV2BackupRuntime(authority)
	if err != nil {
		return nil, err
	}
	service, err := backuplifecycle.NewCreator().Create(authority.WorkspaceRoot, runtime)
	if err != nil {
		return nil, fmt.Errorf("initialize native v2 backup lifecycle: %w", err)
	}
	return service, nil
}

func newNativeV2BackupRuntime(authority nativeV2BackupAuthority) (*localbackupruntime.Runtime, error) {
	custody, err := nativeBackupApplicationCustody(authority)
	if err != nil {
		return nil, err
	}
	bindings, err := nativeBackupApplicationBindings(context.Background(), authority)
	if err != nil {
		return nil, err
	}
	runtime, err := localbackupruntime.New(authority.WorkspaceRoot, authority.Policy, custody, bindings...)
	if err != nil {
		return nil, fmt.Errorf("initialize native v2 backup runtime: %w", err)
	}
	if len(authority.Policy.SourceProjection().MarketplaceServices) != 0 {
		deployments, err := nativeBackupApplicationDeployments(authority)
		if err != nil {
			return nil, err
		}
		document, err := nativeBackupMarketplaceDocument(context.Background(), authority)
		if err != nil {
			return nil, err
		}
		err = runtime.BindMarketplaceControl(func(ctx context.Context, s localbackuppolicy.MarketplaceService) (backupexec.QuiesceContainer, error) {
			return nativehost.ObserveMarketplaceStore(ctx, authority.WorkspaceRoot, document, s)
		}, func(s localbackuppolicy.MarketplaceService, op string) (backuplifecycle.RuntimeControlDriver, error) {
			return nativehost.NewMarketplaceStoreControlDriver(authority.WorkspaceRoot, document, s, op)
		}, func(c backuplifecycle.SnapshotQuiescedContainer, op string) (backuplifecycle.RuntimeControlDriver, error) {
			for _, dep := range deployments {
				if dep.WorkloadRef == c.WorkloadRef {
					return nativehost.NewCoolifyBackupControlDriver(authority.WorkspaceRoot, document, dep, c.ComponentRef, c.ID, op)
				}
			}
			return nil, errors.New("selected curated writer has no native completion driver")
		})
		if err != nil {
			return nil, err
		}
	}
	return runtime, nil
}

func continueNativeV2BackupProduction(
	ctx context.Context,
	operation nativeV2BackupOperation,
	authority nativeV2BackupAuthority,
	request nativeV2BackupRequest,
) (any, error) {
	service, err := newNativeV2BackupService(authority)
	if err != nil {
		return nil, err
	}

	switch operation {
	case nativeV2BackupConfigure:
		operationContext, cancel := nativeV2BackupOperationContext(ctx, backupLongOperationTimeout)
		defer cancel()
		return service.Configure(operationContext, backuplifecycle.ConfigureInput{
			OwnerRef:       authority.OwnerRef,
			AuthorityRef:   authority.AuthorityRef,
			Lineage:        authority.Lineage,
			PolicyArtifact: append([]byte(nil), authority.PolicyArtifact...),
		})
	case nativeV2BackupStatus:
		return nativeV2BackupStatusRead(ctx, service, authority)
	case nativeV2BackupRun:
		operationContext, cancel := nativeV2BackupOperationContext(ctx, backupLongOperationTimeout)
		defer cancel()
		var anchor any
		err := withGameServersHeld(ctx, authority.WorkspaceRoot, false, func() error {
			var runErr error
			anchor, runErr = service.Run(operationContext, backuplifecycle.RunInput{
				OwnerRef:       authority.OwnerRef,
				AuthorityRef:   authority.AuthorityRef,
				Lineage:        authority.Lineage,
				PolicyArtifact: append([]byte(nil), authority.PolicyArtifact...),
				OperationID:    request.OperationID,
			})
			return runErr
		})
		return anchor, err
	case nativeV2BackupRestore:
		operationContext, cancel := nativeV2BackupOperationContext(ctx, backupLongOperationTimeout)
		defer cancel()
		return service.Restore(operationContext, backuplifecycle.RestoreInput{
			OwnerRef:         authority.OwnerRef,
			AuthorityRef:     authority.AuthorityRef,
			Lineage:          authority.Lineage,
			PolicyArtifact:   append([]byte(nil), authority.PolicyArtifact...),
			SnapshotAnchorID: request.SnapshotAnchorID,
			OperationID:      request.OperationID,
			OwnerApproved:    request.OwnerApproved,
			PostVerify: func(
				verifyContext context.Context,
				verifyRequest backuplifecycle.RestoreVerificationRequest,
			) (backuplifecycle.RestoreVerification, error) {
				if modernHomeBackupAdmitted(ctx) {
					verifyContext = admitModernHomeBackup(verifyContext)
				}
				return verifyNativeV2BackupRestore(verifyContext, authority, verifyRequest, false)
			},
		})
	case nativeV2BackupAbandon:
		operationContext, cancel := nativeV2BackupOperationContext(ctx, backupQuickOperationTimeout)
		defer cancel()
		abandonService, ok := service.(nativeV2BackupAbandonService)
		if !ok {
			return nil, errors.New("native v2 backup service does not support restore abandonment")
		}
		return abandonService.AbandonRestore(operationContext, backuplifecycle.RestoreAbandonInput{
			OwnerRef:       authority.OwnerRef,
			AuthorityRef:   authority.AuthorityRef,
			Lineage:        authority.Lineage,
			PolicyArtifact: append([]byte(nil), authority.PolicyArtifact...),
			OperationID:    request.OperationID,
			OwnerApproved:  request.OwnerApproved,
		})
	default:
		return nil, errors.New("native v2 backup operation is unsupported")
	}
}

type nativeV2BackupDataLimitKey struct{}

// withNativeV2BackupDataLimit lets the long backup operations below ctx (a
// snapshot, a staged restore) run up to limit instead of the general phase
// policy. How long they take follows from how much data the home holds.
func withNativeV2BackupDataLimit(ctx context.Context, limit time.Duration) context.Context {
	return context.WithValue(ctx, nativeV2BackupDataLimitKey{}, limit)
}

// A status or room check verifies a policy and several volume receipts.
// Allow four quick calls' worth of time for the sequence, once. This read
// is never a data transfer whose budget grows with the size of the home.
const backupSnapshotReadTimeout = 4 * backupQuickOperationTimeout

func nativeV2BackupStatusRead(ctx context.Context, service nativeV2BackupService, authority nativeV2BackupAuthority) (backuplifecycle.RepositoryStatus, error) {
	ctx, cancel := nativeV2BackupOperationContext(ctx, backupSnapshotReadTimeout)
	defer cancel()
	status, err := service.Status(ctx, backuplifecycle.StatusInput{
		OwnerRef: authority.OwnerRef, AuthorityRef: authority.AuthorityRef,
		Lineage: authority.Lineage, PolicyArtifact: append([]byte(nil), authority.PolicyArtifact...),
	})
	if err = snapshotReadError(ctx, err); err != nil {
		return backuplifecycle.RepositoryStatus{}, err
	}
	return status, nil
}

// Docker may only return a killed process. Keep both causes on one line
// and refuse even a successful answer once its deadline has passed.
func snapshotReadError(ctx context.Context, err error) error {
	cause := ctx.Err()
	if cause == nil || errors.Is(err, cause) {
		return err
	}
	if err == nil {
		return cause
	}
	return fmt.Errorf("%w: %w", cause, err)
}

func nativeV2BackupOperationContext(parent context.Context, maximum time.Duration) (context.Context, context.CancelFunc) {
	if parent == nil {
		parent = context.Background()
	}
	if limit, ok := parent.Value(nativeV2BackupDataLimitKey{}).(time.Duration); ok && limit > 0 && maximum == backupLongOperationTimeout {
		maximum = limit
	} else if maximum <= 0 || maximum > nativeV2BackupMaximumOperationTimeout {
		maximum = nativeV2BackupMaximumOperationTimeout
	}
	if deadline, ok := parent.Deadline(); ok && time.Until(deadline) <= maximum {
		return context.WithCancel(parent)
	}
	return context.WithTimeout(parent, maximum)
}

// resumeInterruptedSnapshots starts the applications that an earlier local
// snapshot left stopped when it was cut off. except is the operation this run
// continues itself.
func resumeInterruptedSnapshots(current nativeV2BackupAuthority, except string) error {
	return backuplifecycle.ResumeInterruptedSnapshots(current.WorkspaceRoot, current.Lineage, except,
		func(request backuplifecycle.RepositorySnapshotRequest, journal backuplifecycle.SnapshotQuiescence, persist func(backuplifecycle.SnapshotQuiescence) error) error {
			runtime, err := newNativeV2BackupRuntime(current)
			if err != nil {
				return err
			}
			return runtime.ResumeInterruptedSnapshot(request, journal, persist)
		})
}
