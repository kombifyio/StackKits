package nativehost

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"time"

	"github.com/kombifyio/stackkits/internal/appsetup"
	"github.com/kombifyio/stackkits/internal/localevidence"
	"github.com/kombifyio/stackkits/internal/resolvedplan"
	"github.com/kombifyio/stackkits/pkg/workloadremoval"
)

const (
	composeProjectLabel     = "com.docker.compose.project"
	composeServiceLabel     = "com.docker.compose.service"
	composeWorkingDirLabel  = "com.docker.compose.project.working_dir"
	composeConfigFilesLabel = "com.docker.compose.project.config_files"
	composeVolumeLabel      = "com.docker.compose.volume"
	standaloneComposeOwner  = "standalone-compose"
	volumeCustodyAPIVersion = "stackkit.workload-removal-volume-custody/v1"
	volumeCustodyRelDir     = ".stackkit/evidence/removal/volume-custody"
)

var (
	errVolumeCustodyAbsent  = errors.New("standalone Compose volume custody is absent")
	errVolumeCustodyInvalid = errors.New("standalone Compose volume custody is invalid")
)

// RemovalProgressError records whether runtime mutation started. Callers must
// retain recovery state when Progressed is true instead of treating the
// workload as unchanged.
type RemovalProgressError struct {
	Err        error
	Progressed bool
}

func (e *RemovalProgressError) Error() string {
	if e == nil || e.Err == nil {
		return "standalone Compose removal failed"
	}
	return e.Err.Error()
}

func (e *RemovalProgressError) Unwrap() error {
	if e == nil {
		return nil
	}
	return e.Err
}

type standaloneComposeDockerCLI interface {
	Run(context.Context, []string) ([]byte, error)
}

type standaloneComposeRemover struct {
	ops    *osStandaloneComposeWorkloadOperations
	docker standaloneComposeDockerCLI
	// beforeStop runs once the removal is admitted and before anything stops. Its
	// error stops the removal with nothing changed.
	beforeStop func(context.Context, SelectedPaaSWorkloadDeployment) error
}

// RemoveStandaloneComposeWorkload removes one applied standalone Compose
// workload using the sealed owner request. It never rewrites generated
// Compose files and never deletes bind-mounted media or undeclared volumes.
func RemoveStandaloneComposeWorkload(
	ctx context.Context,
	workspace string,
	request workloadremoval.Request,
) (workloadremoval.Result, error) {
	return RemoveStandaloneComposeWorkloadAfter(ctx, workspace, request, nil)
}

// RemoveStandaloneComposeWorkloadAfter gives the still running application to
// beforeStop once every check admitted the removal. A refused removal never
// calls it. Its error leaves the application running. After it the removal
// counts as begun, whatever stops it then. It also runs when the containers are
// already gone.
func RemoveStandaloneComposeWorkloadAfter(
	ctx context.Context,
	workspace string,
	request workloadremoval.Request,
	beforeStop func(context.Context, SelectedPaaSWorkloadDeployment) error,
) (workloadremoval.Result, error) {
	operations, err := NewOSStandaloneComposeWorkloadOperations(workspace)
	if err != nil {
		return workloadremoval.Result{}, err
	}
	ops, ok := operations.(*osStandaloneComposeWorkloadOperations)
	if !ok {
		return workloadremoval.Result{}, errors.New("standalone Compose operations have an unexpected implementation")
	}
	return (standaloneComposeRemover{ops: ops, beforeStop: beforeStop}).remove(ctx, request)
}

func (r standaloneComposeRemover) dockerCLI() standaloneComposeDockerCLI {
	if r.docker != nil {
		return r.docker
	}
	return osStandaloneComposeDockerCLI{}
}

func (r standaloneComposeRemover) remove(
	ctx context.Context,
	request workloadremoval.Request,
) (result workloadremoval.Result, err error) {
	progressed := false
	defer func() {
		if err == nil {
			return
		}
		var progress *RemovalProgressError
		if errors.As(err, &progress) {
			return
		}
		err = &RemovalProgressError{Err: err, Progressed: progressed}
	}()
	if ctx == nil {
		return workloadremoval.Result{}, errors.New("standalone Compose removal requires a context")
	}
	if err := ctx.Err(); err != nil {
		return workloadremoval.Result{}, err
	}
	if r.ops == nil {
		return workloadremoval.Result{}, errors.New("standalone Compose operations are not initialized")
	}
	validUntil, err := time.Parse(time.RFC3339Nano, request.ValidUntil)
	if err != nil {
		return workloadremoval.Result{}, fmt.Errorf("workload-removal validity is unreadable: %w", err)
	}
	ctx, cancel := context.WithDeadline(ctx, validUntil)
	defer cancel()
	if err := r.requireFresh(ctx, request); err != nil {
		return workloadremoval.Result{}, err
	}
	payload, err := request.AuthorizationBytes()
	if err != nil {
		return workloadremoval.Result{}, err
	}
	if err := localevidence.VerifyLocalLifecycleMutation(r.ops.workspaceRoot, payload, localevidence.OwnerLifecycleMutationSignature{
		OwnerRef: request.Authorization.OwnerRef, KeyID: request.Authorization.KeyID, Value: request.Authorization.Value,
	}); err != nil {
		return workloadremoval.Result{}, fmt.Errorf("verify workload-removal Owner authorization: %w", err)
	}
	deployment, err := standaloneComposeDeploymentFromRemovalRequest(request)
	if err != nil {
		return workloadremoval.Result{}, err
	}
	project, err := r.ops.prepareWithOptions(ctx, deployment, composePreparation{
		ensureIdentity: true, includePullCustody: true, removing: true,
	})
	if err != nil {
		return workloadremoval.Result{}, err
	}
	if err := r.ops.verifyPersisted(project); err != nil {
		return workloadremoval.Result{}, err
	}
	owned, hostPaths := standaloneComposeVolumeDeclarations(project.bundle)
	if err := standaloneComposeRejectUnsafeDelete(request.DataDisposition, hostPaths); err != nil {
		return workloadremoval.Result{}, err
	}
	statuses, err := r.readComposeStatuses(ctx, project)
	if err != nil {
		return workloadremoval.Result{}, err
	}
	if err := r.ops.verifyPersisted(project); err != nil {
		return workloadremoval.Result{}, err
	}
	present, err := r.inspectPresentContainers(ctx, project, statuses)
	if err != nil {
		return workloadremoval.Result{}, err
	}
	volumes, err := r.admitOwnedVolumes(ctx, request, project, owned, present)
	if err != nil {
		return workloadremoval.Result{}, err
	}
	if err := r.requireFresh(ctx, request); err != nil {
		return workloadremoval.Result{}, err
	}
	if r.beforeStop != nil {
		if err := r.beforeStop(ctx, deployment); err != nil {
			return workloadremoval.Result{}, err
		}
		progressed = true
		if err := r.requireFresh(ctx, request); err != nil {
			return workloadremoval.Result{}, err
		}
	}
	if len(present) != 0 {
		progressed = true
		if err := r.stopAndRemoveContainers(ctx, present); err != nil {
			return workloadremoval.Result{}, err
		}
	}
	if err := r.verifyAdmittedContainersAbsent(ctx, project, present); err != nil {
		return workloadremoval.Result{}, err
	}
	if err := r.withdrawOrigin(request, project); err != nil {
		return workloadremoval.Result{}, err
	}
	if request.DataDisposition == workloadremoval.DataDispositionDelete {
		if err := r.requireFresh(ctx, request); err != nil {
			return workloadremoval.Result{}, err
		}
		progressed = true
		if err := r.deleteOwnedVolumes(ctx, project, volumes); err != nil {
			return workloadremoval.Result{}, err
		}
	}
	finalVolumes, err := r.observeAdmittedVolumes(ctx, project, volumes, request.DataDisposition)
	if err != nil {
		return workloadremoval.Result{}, err
	}
	if err := r.ops.verifyPersisted(project); err != nil {
		return workloadremoval.Result{}, err
	}
	after, err := r.readComposeStatuses(ctx, project)
	if err != nil {
		return workloadremoval.Result{}, err
	}
	observation, err := observeStandaloneComposeRemoval(project, request.DataDisposition, after, owned, hostPaths, finalVolumes)
	if err != nil {
		return workloadremoval.Result{}, err
	}
	canonical, err := resolvedplan.CanonicalJSON(observation)
	if err != nil {
		return workloadremoval.Result{}, fmt.Errorf("canonicalize standalone Compose removal observation: %w", err)
	}
	sum := sha256.Sum256(canonical)
	target := request.Applied.RuntimeTargets[0]
	if err := r.requireFresh(ctx, request); err != nil {
		return workloadremoval.Result{}, err
	}
	result, err = workloadremoval.NewResult(request, time.Now().UTC(), workloadremoval.Outcome{
		RequirementID:     target.RequirementID,
		WorkloadRef:       request.WorkloadRef,
		InstanceRef:       target.InstanceRef,
		RuntimeOwnerRef:   standaloneComposeOwner,
		ArtifactDigest:    appliedStandaloneArtifactDigest(request),
		DataDisposition:   request.DataDisposition,
		Status:            workloadremoval.StatusRemoved,
		ObservedState:     workloadremoval.ObservedStateAbsent,
		ObservationRef:    "removal-observation://standalone-compose/" + request.WorkloadRef + "/" + target.InstanceRef,
		ObservationDigest: "sha256:" + hex.EncodeToString(sum[:]),
	})
	if err != nil {
		return workloadremoval.Result{}, err
	}
	// Preparation and refused removals must leave a live target alone.
	// Only the confirmed, final absence permits retiring its credential.
	if attempted, err := r.ops.revokeRemovedNotify(project); err != nil {
		progressed = progressed || attempted
		return workloadremoval.Result{}, fmt.Errorf("revoke removed Smart Home notification credential: %w", err)
	}
	if err := appsetup.RemoveNodeAppAccess(r.ops.workspaceRoot, request.WorkloadRef); err != nil {
		progressed = true
		return workloadremoval.Result{}, err
	}
	return result, nil
}

func (r standaloneComposeRemover) requireFresh(ctx context.Context, request workloadremoval.Request) error {
	if err := ctx.Err(); err != nil {
		return fmt.Errorf("workload-removal authorization expired before mutation: %w", err)
	}
	if err := request.ValidateAt(time.Now().UTC()); err != nil {
		return fmt.Errorf("validate standalone Compose workload removal: %w", err)
	}
	return nil
}

func appliedStandaloneArtifactDigest(request workloadremoval.Request) string {
	target := request.Applied.RuntimeTargets[0]
	if len(target.ArtifactRefs) != 1 {
		return ""
	}
	for _, artifact := range request.Applied.Artifacts {
		if artifact.ID == target.ArtifactRefs[0] {
			return artifact.Digest
		}
	}
	return ""
}
