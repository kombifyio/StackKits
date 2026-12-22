package nativehost

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/kombifyio/stackkits/internal/architecturev2renderer"
	"github.com/kombifyio/stackkits/internal/confinedfs"
	"github.com/kombifyio/stackkits/internal/identity"
	"github.com/kombifyio/stackkits/internal/localevidence"
	"github.com/kombifyio/stackkits/internal/localowner"
	"github.com/kombifyio/stackkits/internal/pocketidruntime"
)

type osCloudCoreOperations struct {
	workspaceRoot string
	runtimeName   string
	runner        basementCoreProcessRunner
	prober        basementCoreProber
	ownerIdentity basementOwnerIdentity
	serverBinary  stackKitServerBinarySource
}

func NewOSCloudCoreOperations(workspaceRoot string) (CloudCoreOperations, error) {
	return newOSCloudCoreOperations(workspaceRoot, cloudStandaloneCoreRuntimeName)
}

// NewOSCloudJoinedCoreOperations runs the joined core of a Modern Homelab's
// Cloud member. Home is its identity authority: it holds no owner identity,
// no Pocket ID and no Cloud runtime custody, only the stackkit-server and the
// home-verifier directory the remote Access Gate verifies against.
func NewOSCloudJoinedCoreOperations(workspaceRoot string) (CloudCoreOperations, error) {
	return newOSCloudCoreOperations(workspaceRoot, cloudJoinedCoreRuntimeName)
}

const (
	cloudStandaloneCoreRuntimeName = "cloud-core-standalone"
	cloudJoinedCoreRuntimeName     = "cloud-core-joined"
	// retiredCloudCoreRuntimeName held the Full-Core Cloud Kit (Coolify
	// 4.1.2). No profile owns it; a workspace that still has it is refused.
	retiredCloudCoreRuntimeName = "cloud-core"
)

func newOSCloudCoreOperations(workspaceRoot, runtimeName string) (CloudCoreOperations, error) {
	absolute, err := filepath.Abs(workspaceRoot)
	if err != nil || strings.TrimSpace(workspaceRoot) == "" {
		return nil, errors.New("Cloud core operations require an absolute workspace root")
	}
	info, err := os.Lstat(absolute)
	if err != nil || !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
		return nil, errors.New("Cloud core operations require an existing plain workspace directory")
	}
	operations := &osCloudCoreOperations{
		workspaceRoot: filepath.Clean(absolute), runtimeName: runtimeName,
		runner: osCloudCoreProcessRunner{}, prober: osCloudCoreProber{},
		serverBinary: releaseStackKitServerBinary,
	}
	if runtimeName != cloudJoinedCoreRuntimeName {
		ownerIdentity, err := localowner.NewService(absolute)
		if err != nil {
			return nil, err
		}
		operations.ownerIdentity = localBasementOwnerIdentity{service: ownerIdentity}
	}
	return operations, nil
}

// joined reports the Modern Homelab member core.
func (o *osCloudCoreOperations) joined() bool { return o.name() == cloudJoinedCoreRuntimeName }

func (o *osCloudCoreOperations) ApplyProject(ctx context.Context, project CloudCoreProject) (CloudCoreApplyObservation, error) {
	if o.joined() {
		return o.applyJoinedProject(ctx, project)
	}
	if state, err := localevidence.LoadCloudSessionRouting(o.workspaceRoot); err == nil && state.Phase != "aborted" {
		verified, err := o.observeSessionProject(ctx, project, state)
		if err != nil {
			return CloudCoreApplyObservation{}, err
		}
		return CloudCoreApplyObservation{ProjectRef: project.ProjectRef, ArtifactDigest: project.ArtifactDigest, Status: "applied", OwnerRef: verified.OwnerRef, PocketIDSubject: verified.PocketIDSubject, OwnerBindingDigest: verified.OwnerBindingDigest, SessionTransitionDigest: verified.SessionTransitionDigest, SessionOverlayDigest: verified.SessionOverlayDigest}, nil
	} else if err != nil && !errors.Is(err, os.ErrNotExist) {
		return CloudCoreApplyObservation{}, err
	}
	var bindingErr error
	project.Definition, bindingErr = bindKopiaApplicationHostPaths(ctx, o.workspaceRoot, project.SiteRef, project.NodeRef, project.Definition)
	if bindingErr != nil {
		return CloudCoreApplyObservation{}, bindingErr
	}
	if err := o.ready(ctx); err != nil {
		return CloudCoreApplyObservation{}, err
	}
	if err := o.validateModule(project); err != nil {
		return CloudCoreApplyObservation{}, err
	}
	recreateServer, err := o.prepareApply(project.Definition)
	if err != nil {
		return CloudCoreApplyObservation{}, err
	}
	if err := pocketidruntime.PrepareApply(ctx, o.workspaceRoot, "stackkit-"+o.name(), project.Definition); err != nil {
		return CloudCoreApplyObservation{}, err
	}
	composePath, err := o.persistCompose(project)
	if err != nil {
		return CloudCoreApplyObservation{}, err
	}
	if _, err := o.runner.Run(ctx, o.composeArgs(composePath, "up"), filepath.Dir(composePath), o.environment()); err != nil {
		return CloudCoreApplyObservation{}, fmt.Errorf("Cloud Docker Compose Apply did not complete: %w", err)
	}
	binding, err := o.completeApply(ctx, composePath, project, recreateServer)
	if err != nil {
		return CloudCoreApplyObservation{}, err
	}
	return CloudCoreApplyObservation{
		ProjectRef: project.ProjectRef, ArtifactDigest: project.ArtifactDigest, Status: "applied",
		OwnerRef: binding.OwnerRef, PocketIDSubject: binding.PocketIDSubject,
		OwnerBindingDigest: localevidence.OwnerRuntimeBindingDigest(binding),
	}, nil
}

// applyJoinedProject applies the joined core: persist the Compose file, stage
// the stackkit-server and its verification custody, `up`, recreate the server
// when its release changed, and wait until every service and probe is ready.
// It never touches Pocket ID or an owner identity.
func (o *osCloudCoreOperations) applyJoinedProject(ctx context.Context, project CloudCoreProject) (CloudCoreApplyObservation, error) {
	if err := o.ready(ctx); err != nil {
		return CloudCoreApplyObservation{}, err
	}
	if err := o.validateModule(project); err != nil {
		return CloudCoreApplyObservation{}, err
	}
	if err := o.refuseJoinedSessionRouting(); err != nil {
		return CloudCoreApplyObservation{}, err
	}
	recreateServer, err := o.prepareApply(project.Definition)
	if err != nil {
		return CloudCoreApplyObservation{}, err
	}
	composePath, err := o.persistCompose(project)
	if err != nil {
		return CloudCoreApplyObservation{}, err
	}
	if _, err := o.runner.Run(ctx, o.composeArgs(composePath, "up"), filepath.Dir(composePath), o.environment()); err != nil {
		return CloudCoreApplyObservation{}, fmt.Errorf("joined Cloud core Docker Compose Apply did not complete: %w", err)
	}
	if _, err := o.completeApply(ctx, composePath, project, recreateServer); err != nil {
		return CloudCoreApplyObservation{}, err
	}
	return CloudCoreApplyObservation{ProjectRef: project.ProjectRef, ArtifactDigest: project.ArtifactDigest, Status: "applied"}, nil
}

// refuseJoinedSessionRouting fails closed on a Cloud session transition
// record: only the standalone Cloud Kit core has one.
func (o *osCloudCoreOperations) refuseJoinedSessionRouting() error {
	if _, err := localevidence.LoadCloudSessionRouting(o.workspaceRoot); err == nil {
		return errors.New("joined Cloud core has no Cloud session transition; the workspace carries one")
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}

// prepareApply verifies Cloud runtime custody against the definition and
// stages the stackkit-server before any Compose project names it. It reports
// whether the running server must be recreated. The joined core has no Cloud
// runtime custody; it stages the server and creates the home-verifier
// directory its Access Gate mounts, so Docker never creates it as root.
func (o *osCloudCoreOperations) prepareApply(definition []byte) (bool, error) {
	if o.joined() {
		return o.prepareJoinedApply()
	}
	custody, err := localevidence.LoadCloudRuntimeCustody(o.workspaceRoot)
	if err != nil {
		return false, fmt.Errorf("verify Cloud runtime custody before Apply: %w", err)
	}
	if err := requireCloudIdentityAddress(custody, definition); err != nil {
		return false, err
	}
	if err := requireUnmigratedCloudSessionAddress(custody, definition); err != nil {
		return false, err
	}
	serverBinary, err := resolveCoreStackKitServerBinary(o.serverBinary)
	if err != nil {
		return false, fmt.Errorf("resolve the Cloud core stackkit-server: %w", err)
	}
	// Stage the server before compose.yaml names it, so a failure never
	// leaves a Compose project pointing at a missing ./stackkit-server.
	recreateServer, err := prepareCoreStackKitServer(o.workspaceRoot, filepath.Join(o.workspaceRoot, ".stackkit", "runtime", o.name()), serverBinary)
	if err != nil {
		return false, fmt.Errorf("prepare the Cloud core stackkit-server: %w", err)
	}
	// A standalone Cloud home serves its own Hub and device registry, so it
	// gets the Authority's verification custody and host-side signer. The
	// joined core returned above: Home is its Authority.
	if err := prepareCloudCoreIdentityCustody(o.workspaceRoot); err != nil {
		return false, fmt.Errorf("prepare the Cloud core identity custody: %w", err)
	}
	return recreateServer, nil
}

func (o *osCloudCoreOperations) prepareJoinedApply() (bool, error) {
	serverBinary, err := resolveCoreStackKitServerBinary(o.serverBinary)
	if err != nil {
		return false, fmt.Errorf("resolve the joined Cloud core stackkit-server: %w", err)
	}
	recreateServer, err := prepareCoreStackKitServer(o.workspaceRoot, filepath.Join(o.workspaceRoot, ".stackkit", "runtime", o.name()), serverBinary)
	if err != nil {
		return false, fmt.Errorf("prepare the joined Cloud core stackkit-server: %w", err)
	}
	// The Apply account owns the stackkit-server credentials and therefore
	// runs the server (localevidence.StackKitServerOwner), as for the
	// Basement core's identity custody. The server mounts the directory
	// read-write, so a symlink or a looser mode is refused or tightened first.
	if err := localevidence.EnsurePrivateCustodyDirectory(o.workspaceRoot, ".stackkit/custody/home-verifier"); err != nil {
		return false, fmt.Errorf("prepare the joined Cloud core home-verifier custody: %w", err)
	}
	return recreateServer, nil
}

// completeApply runs the steps that follow the first `up`: stackkit-server
// recreation, readiness, PocketID owner realization, and the reconciling `up`
// that binds TinyAuth to the owner. The joined core only recreates the server
// and waits until ready; it returns no owner binding.
func (o *osCloudCoreOperations) completeApply(ctx context.Context, composePath string, project CloudCoreProject, recreateServer bool) (localevidence.OwnerRuntimeBinding, error) {
	if o.joined() {
		if err := o.recreateServerIfNeeded(ctx, composePath, recreateServer); err != nil {
			return localevidence.OwnerRuntimeBinding{}, err
		}
		return localevidence.OwnerRuntimeBinding{}, o.waitUntilReady(ctx, composePath, project)
	}
	return o.completeApplyWithIdentity(ctx, composePath, project, recreateServer, "realization", o.ownerIdentity.Realize)
}

// completeRestoredApply retains the restored PocketID user, passkeys and
// TinyAuth credential by verifying existing custody instead of realizing or
// repairing identity resources during restore activation.
func (o *osCloudCoreOperations) completeRestoredApply(ctx context.Context, composePath string, project CloudCoreProject, recreateServer bool) (localevidence.OwnerRuntimeBinding, error) {
	if o.joined() {
		return localevidence.OwnerRuntimeBinding{}, errors.New("joined Cloud core has no restorable identity")
	}
	return o.completeApplyWithIdentity(ctx, composePath, project, recreateServer, "verification", o.ownerIdentity.Verify)
}

func (o *osCloudCoreOperations) completeApplyWithIdentity(
	ctx context.Context,
	composePath string,
	project CloudCoreProject,
	recreateServer bool,
	identityAction string,
	completeIdentity func(context.Context) (localevidence.OwnerRuntimeBinding, error),
) (localevidence.OwnerRuntimeBinding, error) {
	if err := o.recreateServerIfNeeded(ctx, composePath, recreateServer); err != nil {
		return localevidence.OwnerRuntimeBinding{}, err
	}
	if err := o.waitUntilReady(ctx, composePath, project); err != nil {
		return localevidence.OwnerRuntimeBinding{}, err
	}
	binding, err := completeIdentity(ctx)
	if err != nil {
		return localevidence.OwnerRuntimeBinding{}, fmt.Errorf("Cloud PocketID owner %s did not complete: %w", identityAction, err)
	}
	// Identity completion either realizes or verifies TinyAuth's PocketID client
	// and its private env override. Reconcile Compose once more so TinyAuth runs
	// with that bound credential before completion can succeed.
	if _, err := o.runner.Run(ctx, o.composeArgs(composePath, "up"), filepath.Dir(composePath), o.environment()); err != nil {
		return localevidence.OwnerRuntimeBinding{}, fmt.Errorf("Cloud TinyAuth PocketID binding did not complete: %w", err)
	}
	if err := o.waitUntilReady(ctx, composePath, project); err != nil {
		return localevidence.OwnerRuntimeBinding{}, err
	}
	if err := identity.RecordCloudHomeEnrollmentPolicy(o.workspaceRoot); err != nil {
		return localevidence.OwnerRuntimeBinding{}, fmt.Errorf("record the device enrollment policy of the Cloud home: %w", err)
	}
	if err := identity.ReconcileHomeJoinedClients(ctx, o.workspaceRoot, nil); err != nil {
		return localevidence.OwnerRuntimeBinding{}, fmt.Errorf("end the sign-in clients of servers that are no longer joined: %w", err)
	}
	// The core verifies the Home trust against the bound Owner subject.
	if _, err := localevidence.WriteHomeAuthorityPublic(o.workspaceRoot, time.Now()); err != nil {
		return localevidence.OwnerRuntimeBinding{}, fmt.Errorf("write the public Authority record after the owner %s: %w", identityAction, err)
	}
	// Owner completion writes custody after prepareApply handed it over. An
	// Apply run with sudo but without the installer has no hand-back after it.
	if err := handCoreCustodyToWorkspaceOwner(o.workspaceRoot); err != nil {
		return localevidence.OwnerRuntimeBinding{}, err
	}
	return pocketidruntime.Complete(ctx, o.workspaceRoot, "stackkit-"+o.name(), project.Definition, binding)
}

func (o *osCloudCoreOperations) recreateServerIfNeeded(ctx context.Context, composePath string, recreateServer bool) error {
	if !recreateServer {
		return nil
	}
	if _, err := o.runner.Run(ctx, o.composeArgs(composePath, "recreate-server"), filepath.Dir(composePath), o.environment()); err != nil {
		return fmt.Errorf("recreate the Cloud core stackkit-server with its new release or token: %w", err)
	}
	return completeCoreStackKitServerRecreate(filepath.Dir(composePath))
}

// requireCloudIdentityAddress keeps PocketID and TinyAuth on the hosts the
// Compose routes serve. Init fixes their public URLs in runtime custody and
// PocketID binds passkeys to that origin, so a later address is refused.
func requireCloudIdentityAddress(custody localevidence.CloudRuntimeCustody, definition []byte) error {
	domain, prefix, ok := architecturev2renderer.CloudComposeIdentityAddress(definition)
	if !ok {
		return errors.New("Cloud core Compose project has no PocketID route")
	}
	routed := localevidence.IdentityRuntimeAddress{Domain: domain, SubdomainPrefix: prefix}
	if routed != custody.IdentityAddress() {
		return fmt.Errorf(
			"Cloud identity runtime was initialized for %s, but this plan routes PocketID to %s; run stackkit init with the address-bound StackSpec in a new workspace",
			custody.IdentityAddress().PocketIDOrigin(), routed.PocketIDOrigin(),
		)
	}
	return nil
}

func (o *osCloudCoreOperations) waitUntilReady(ctx context.Context, composePath string, project CloudCoreProject) error {
	readinessCtx, cancel := context.WithTimeout(ctx, 5*time.Minute)
	defer cancel()
	lastPending := []string{"runtime-status"}
	for {
		pending, err := o.pendingReadiness(readinessCtx, composePath, project)
		if err != nil {
			if parentErr := ctx.Err(); parentErr != nil {
				return parentErr
			}
			if readinessCtx.Err() != nil {
				return fmt.Errorf("Cloud core readiness did not complete: %s", strings.Join(lastPending, ","))
			}
			return err
		}
		if len(pending) == 0 {
			return nil
		}
		lastPending = pending
		select {
		case <-readinessCtx.Done():
			if err := ctx.Err(); err != nil {
				return err
			}
			return fmt.Errorf("Cloud core readiness did not complete: %s", strings.Join(lastPending, ","))
		case <-time.After(5 * time.Second):
		}
	}
}

func (o *osCloudCoreOperations) pendingReadiness(ctx context.Context, composePath string, project CloudCoreProject) ([]string, error) {
	raw, err := o.runner.Run(ctx, o.composeArgs(composePath, "ps"), filepath.Dir(composePath), o.environment())
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return []string{"runtime-status"}, nil
	}
	_, pending, err := inspectBasementCoreComposeStatus(raw, project.Services)
	if err != nil {
		return nil, fmt.Errorf("Cloud core readiness differs from the authorized project: %w", err)
	}
	if len(pending) != 0 {
		sort.Strings(pending)
		return pending, nil
	}
	for _, expectation := range project.Health {
		attemptCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
		err := o.prober.Probe(attemptCtx, expectation)
		cancel()
		if err != nil {
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			pending = append(pending, "probe:"+expectation.RequirementID)
		}
	}
	sort.Strings(pending)
	return pending, nil
}

func (o *osCloudCoreOperations) VerifyProject(ctx context.Context, project CloudCoreProject) (CloudCoreVerifyObservation, error) {
	if o.joined() {
		return o.verifyJoinedProject(ctx, project)
	}
	if state, err := localevidence.LoadCloudSessionRouting(o.workspaceRoot); err == nil && state.Phase != "aborted" {
		return o.observeSessionProject(ctx, project, state)
	} else if err != nil && !errors.Is(err, os.ErrNotExist) {
		return CloudCoreVerifyObservation{}, err
	}
	var bindingErr error
	project.Definition, bindingErr = bindKopiaApplicationHostPaths(ctx, o.workspaceRoot, project.SiteRef, project.NodeRef, project.Definition)
	if bindingErr != nil {
		return CloudCoreVerifyObservation{}, bindingErr
	}
	if err := o.ready(ctx); err != nil {
		return CloudCoreVerifyObservation{}, err
	}
	if err := o.validateModule(project); err != nil {
		return CloudCoreVerifyObservation{}, err
	}
	custody, err := localevidence.LoadCloudRuntimeCustody(o.workspaceRoot)
	if err != nil {
		return CloudCoreVerifyObservation{}, fmt.Errorf("verify Cloud runtime custody before observation: %w", err)
	}
	if err := requireCloudIdentityAddress(custody, project.Definition); err != nil {
		return CloudCoreVerifyObservation{}, err
	}
	if err := requireUnmigratedCloudSessionAddress(custody, project.Definition); err != nil {
		return CloudCoreVerifyObservation{}, err
	}
	composePath := filepath.Join(o.workspaceRoot, ".stackkit", "runtime", o.name(), "compose.yaml")
	content, err := readStablePrivateBasementRuntimeFile(o.workspaceRoot, composePath)
	if err != nil {
		return CloudCoreVerifyObservation{}, fmt.Errorf("verify Cloud core Compose authority: %w", err)
	}
	if !bytes.Equal(content, project.Definition) {
		return CloudCoreVerifyObservation{}, errors.New("verified Cloud runtime differs from the authorized Compose project")
	}
	return o.observeProject(ctx, project, composePath)
}

// verifyJoinedProject observes the joined core's services and probes against
// the persisted Compose file; it carries no owner binding.
func (o *osCloudCoreOperations) verifyJoinedProject(ctx context.Context, project CloudCoreProject) (CloudCoreVerifyObservation, error) {
	if err := o.ready(ctx); err != nil {
		return CloudCoreVerifyObservation{}, err
	}
	if err := o.validateModule(project); err != nil {
		return CloudCoreVerifyObservation{}, err
	}
	if err := o.refuseJoinedSessionRouting(); err != nil {
		return CloudCoreVerifyObservation{}, err
	}
	composePath := filepath.Join(o.workspaceRoot, ".stackkit", "runtime", o.name(), "compose.yaml")
	content, err := readStablePrivateBasementRuntimeFile(o.workspaceRoot, composePath)
	if err != nil {
		return CloudCoreVerifyObservation{}, fmt.Errorf("verify joined Cloud core Compose authority: %w", err)
	}
	if !bytes.Equal(content, project.Definition) {
		return CloudCoreVerifyObservation{}, errors.New("verified Cloud runtime differs from the authorized Compose project")
	}
	return o.observeProject(ctx, project, composePath)
}

func requireUnmigratedCloudSessionAddress(custody localevidence.CloudRuntimeCustody, definition []byte) error {
	topology, ok := architecturev2renderer.CloudComposeSessionTopology(definition)
	address := custody.IdentityAddress()
	if !ok || topology.TinyAuthHost != address.ServiceHost("auth") || topology.HubHost != address.ServiceHost("base") {
		return localevidence.CloudSessionRoutingDiagnostic(errors.New("cloud_session_transition_pending: mixed session routes require their authenticated address lifecycle before Apply or Verify"))
	}
	return nil
}

// observeProject is the shared post-authority half of Verify: the pinned
// service set through docker compose ps, every governed probe, and the
// PocketID owner binding (none on the joined core). Callers first prove
// custody and that composePath holds the authorized definition.
func (o *osCloudCoreOperations) observeProject(ctx context.Context, project CloudCoreProject, composePath string) (CloudCoreVerifyObservation, error) {
	raw, err := o.runner.Run(ctx, o.composeArgs(composePath, "ps"), filepath.Dir(composePath), o.environment())
	if err != nil {
		return CloudCoreVerifyObservation{}, errors.New("verified Cloud runtime status is unavailable")
	}
	services, err := parseBasementCoreComposeStatus(raw, project.Services)
	if err != nil {
		return CloudCoreVerifyObservation{}, errors.New("verified Cloud runtime service set differs from the authorized project")
	}
	probes := make([]BasementCoreProbeObservation, 0, len(project.Health))
	for _, expectation := range project.Health {
		if err := o.prober.Probe(ctx, expectation); err != nil {
			return CloudCoreVerifyObservation{}, errors.New("verified Cloud runtime health differs from the authorized project")
		}
		probes = append(probes, BasementCoreProbeObservation{RequirementID: expectation.RequirementID, Status: "healthy"})
	}
	if o.joined() {
		return CloudCoreVerifyObservation{
			ProjectRef: project.ProjectRef, ArtifactDigest: project.ArtifactDigest, Status: "ready", Services: services, Probes: probes,
		}, nil
	}
	binding, err := o.ownerIdentity.Verify(ctx)
	if err != nil {
		return CloudCoreVerifyObservation{}, fmt.Errorf("Cloud PocketID owner verification did not complete: %w", err)
	}
	return CloudCoreVerifyObservation{
		ProjectRef: project.ProjectRef, ArtifactDigest: project.ArtifactDigest, Status: "ready", Services: services, Probes: probes,
		OwnerRef: binding.OwnerRef, PocketIDSubject: binding.PocketIDSubject,
		OwnerBindingDigest: localevidence.OwnerRuntimeBindingDigest(binding),
	}, nil
}

func (o *osCloudCoreOperations) ready(ctx context.Context) error {
	if ctx == nil {
		return errors.New("Cloud core operations require a context")
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if o == nil || o.workspaceRoot == "" || o.runner == nil || o.prober == nil {
		return errors.New("Cloud core operations are not initialized")
	}
	if !slices.Contains(cloudCoreRuntimeNames, o.name()) {
		return errors.New("Cloud core operations have an unknown custody profile")
	}
	// Only the joined core runs without a local owner identity.
	if (o.ownerIdentity == nil) != o.joined() {
		return errors.New("the owner identity does not match the Cloud core custody profile")
	}
	return nil
}

// cloudCoreRuntimeNames are the runtime directories of the closed Cloud core
// set; their Compose projects are "stackkit-" + name.
var (
	cloudCoreRuntimeNames    = []string{cloudStandaloneCoreRuntimeName, cloudJoinedCoreRuntimeName}
	cloudCoreComposeProjects = []string{"stackkit-" + cloudStandaloneCoreRuntimeName, "stackkit-" + cloudJoinedCoreRuntimeName}
)

func (o *osCloudCoreOperations) persistCompose(project CloudCoreProject) (string, error) {
	for _, other := range append([]string{retiredCloudCoreRuntimeName}, cloudCoreRuntimeNames...) {
		if other == o.name() {
			continue
		}
		if _, err := os.Lstat(filepath.Join(o.workspaceRoot, ".stackkit", "runtime", other, "compose.yaml")); err == nil {
			return "", errors.New("the Cloud core transition requires explicit reconciliation of the existing core custody")
		} else if !errors.Is(err, os.ErrNotExist) {
			return "", fmt.Errorf("inspect existing Cloud core custody: %w", err)
		}
	}
	runtimeDir := filepath.Join(o.workspaceRoot, ".stackkit", "runtime", o.name())
	if err := os.MkdirAll(runtimeDir, 0o700); err != nil {
		return "", fmt.Errorf("create private Cloud runtime directory: %w", err)
	}
	if err := os.Chmod(runtimeDir, 0o700); err != nil {
		return "", err
	}
	root, err := confinedfs.Open(runtimeDir)
	if err != nil {
		return "", err
	}
	defer func() { _ = root.Close() }()
	view, err := root.View(".")
	if err != nil {
		return "", err
	}
	result, err := view.WriteAtomic0600("compose.yaml", project.Definition)
	if err != nil || !result.Installed || !result.FileSynced {
		return "", errors.New("atomically persist Cloud core Compose definition")
	}
	target := filepath.Join(runtimeDir, "compose.yaml")
	if err := restrictBasementRuntimeFile(target); err != nil {
		return "", err
	}
	return target, nil
}

func (o *osCloudCoreOperations) environment() []string {
	return append([]string{"LANG=C", "LC_ALL=C", "STACKKIT_CUSTODY_DIR=" + filepath.Join(o.workspaceRoot, ".stackkit", "custody")},
		localevidence.StackKitServerComposeEnvironment(o.workspaceRoot)...)
}

func cloudCoreComposeArgs(composePath, operation string) []string {
	return (&osCloudCoreOperations{}).composeArgs(composePath, operation)
}

func (o *osCloudCoreOperations) name() string {
	if o.runtimeName == "" {
		return cloudStandaloneCoreRuntimeName
	}
	return o.runtimeName
}

func (o *osCloudCoreOperations) validateModule(project CloudCoreProject) error {
	expected := cloudStandaloneCoreModuleRef
	if o.joined() {
		expected = cloudJoinedCoreModuleRef
	}
	if project.ModuleRef != expected {
		return errors.New("Cloud operations profile differs from the authorized module")
	}
	return nil
}

func (o *osCloudCoreOperations) composeArgs(composePath, operation string) []string {
	prefix := []string{"compose", "--project-name", "stackkit-" + o.name(), "-f", composePath}
	switch operation {
	case "up":
		return append(prefix, "up", "-d")
	case "recreate-server":
		return append(prefix, cloudCoreRecreateServerArgs...)
	}
	return append(prefix, "ps", "--all", "--format", "json")
}

var cloudCoreRecreateServerArgs = []string{"up", "-d", "--no-deps", "--force-recreate", architecturev2renderer.StackKitServerComponentRef}

type osCloudCoreProcessRunner struct{}

func (osCloudCoreProcessRunner) Run(ctx context.Context, args []string, directory string, environment []string) ([]byte, error) {
	if validCloudSessionComposeArgs(args, directory) {
		command := exec.CommandContext(ctx, "docker", args...) //nolint:gosec // exact closed session-consumer operation
		command.Dir, command.Env = directory, append([]string(nil), environment...)
		output, err := command.CombinedOutput()
		if err != nil {
			return nil, &basementCoreProcessError{output: boundedBasementCoreProcessDiagnostic(output), cause: err}
		}
		return output, nil
	}
	if !validCloudCoreComposeArgs(args, directory) {
		return nil, errors.New("Cloud core process runner rejected an unbounded command")
	}
	command := exec.CommandContext(ctx, "docker", args...) //nolint:gosec // exact finite arguments validated above
	command.Dir = directory
	command.Env = append([]string(nil), environment...)
	output, err := command.CombinedOutput()
	if err != nil {
		return nil, &basementCoreProcessError{output: boundedBasementCoreProcessDiagnostic(output), cause: err}
	}
	return output, nil
}

// validCloudCoreComposeArgs admits the finite Compose operations of the
// closed Cloud core projects. The session restore operations belong to the
// Cloud Kit cores only; the joined core has no TinyAuth or session state.
func validCloudCoreComposeArgs(args []string, directory string) bool {
	if len(args) < 6 || args[0] != "compose" || args[1] != "--project-name" || !slices.Contains(cloudCoreComposeProjects, args[2]) ||
		args[3] != "-f" || filepath.Clean(args[4]) != args[4] || filepath.Base(args[4]) != "compose.yaml" || filepath.Dir(args[4]) != directory {
		return false
	}
	operation := args[5:]
	for _, allowed := range [][]string{{"up", "-d"}, {"ps", "--all", "--format", "json"}, {"config", "--format", "json"}, cloudCoreRecreateServerArgs} {
		if slices.Equal(operation, allowed) {
			return true
		}
	}
	if args[2] == "stackkit-"+cloudJoinedCoreRuntimeName {
		return false
	}
	return slices.Equal(operation, cloudSessionRestoreArgs) || slices.Equal(operation, cloudSessionStopTinyAuthArgs)
}

func validCloudSessionComposeArgs(args []string, directory string) bool {
	if len(args) < 8 || !slices.Equal(args[:4], []string{"compose", "--project-name", "stackkit-cloud-core-standalone", "-f"}) ||
		filepath.Clean(args[4]) != args[4] || filepath.Base(args[4]) != "compose.yaml" || filepath.Dir(args[4]) != directory ||
		args[5] != "-f" || args[6] != filepath.Join(directory, "session-routing.yaml") {
		return false
	}
	return slices.Equal(args[7:], []string{"up", "-d", "--wait", "--wait-timeout", "60", "--no-build", "--pull", "never", "--no-deps", "tinyauth", "hub"}) ||
		slices.Equal(args[7:], []string{"config", "--format", "json"}) ||
		slices.Equal(args[7:], []string{"ps", "--all", "--format", "json"})
}

// osCloudCoreProber probes the Cloud core's loopback listeners directly.
// Unlike the Home router (whose port 8080 is confined to container loopback and
// read via routerdiagnostics.ReadHome on stackkit-basement-core), every Cloud
// core variant publishes 127.0.0.1:8080:8080 on host loopback.
type osCloudCoreProber struct{}

func (osCloudCoreProber) Probe(ctx context.Context, expectation BasementCoreHealthExpectation) error {
	return probeLocalCoreEndpoint(ctx, expectation)
}

var (
	_ CloudCoreOperations       = (*osCloudCoreOperations)(nil)
	_ basementCoreProcessRunner = osCloudCoreProcessRunner{}
	_ basementCoreProber        = osCloudCoreProber{}
)
