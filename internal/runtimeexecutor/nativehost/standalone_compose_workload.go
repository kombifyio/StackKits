package nativehost

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"runtime"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/kombifyio/stackkits/internal/accessgatetable"
	"github.com/kombifyio/stackkits/internal/architecturev2renderer"
	"github.com/kombifyio/stackkits/internal/confinedfs"
	"github.com/kombifyio/stackkits/internal/engine"
	"github.com/kombifyio/stackkits/internal/enteorigins"
	"github.com/kombifyio/stackkits/internal/imagepreparation"
	"github.com/kombifyio/stackkits/internal/localevidence"
	"github.com/kombifyio/stackkits/internal/localowner"
	"github.com/kombifyio/stackkits/internal/originca"
	"github.com/kombifyio/stackkits/internal/ownappfirewall"
	"github.com/kombifyio/stackkits/internal/runtimeprofile"
	"gopkg.in/yaml.v3"
)

const (
	standaloneComposeAdapterRef = "standalone-compose"
	standaloneComposeModuleRef  = "stackkits-standalone-compose-runtime"
	// standaloneComposeHealthNetwork carries only the entry component of an
	// unrouted workload so its loopback health port can bind.
	standaloneComposeHealthNetwork = "stackkit-workload-health"
	standaloneComposeOutputMax     = 256 << 10
	// standaloneComposeEnvFile is the private interpolation file beside
	// compose.yaml; `docker compose --env-file` reads it.
	standaloneComposeEnvFile = ".env"
	// standaloneComposeApplyBudget bounds cold image pull, startup, and readiness
	// for heavy standalone workloads (such as Photos/Immich + ML on home links).
	standaloneComposeApplyBudget = 1200 * time.Second
	// Verification permits one ordinary image health interval after a service
	// Start or Restart. It never extends the caller's cancellation/deadline.
	standaloneComposeVerifyReadinessBudget = 90 * time.Second
)

// standaloneComposeStartingError is limited to an exact, running component
// whose Docker health check is still starting. Missing, stopped, unhealthy,
// or foreign-image components remain permanent observation failures.
type standaloneComposeStartingError struct{ component string }

func (err *standaloneComposeStartingError) Error() string {
	return fmt.Sprintf("standalone Compose daemon component %q is still starting", err.component)
}

type standaloneComposeProcessRunner interface {
	Run(context.Context, []string, string) ([]byte, error)
}

// standaloneComposeProcessError carries the bounded, sanitized output of a
// failed closed-contract Compose process. The excerpt is what distinguishes a
// full disk, a missing architecture build, and a rate-limited registry from
// each other; discarding it made every failure read the same.
type standaloneComposeProcessError struct {
	output string
	cause  error
}

func (err *standaloneComposeProcessError) Error() string {
	return fmt.Sprintf("docker-compose-exit; output=%q", err.output)
}

func (err *standaloneComposeProcessError) Unwrap() error { return err.cause }

type standaloneComposeHTTPProber interface {
	Probe(context.Context, string, http.Header) (int, error)
}

// osStandaloneComposeWorkloadOperations is the StackKits-owned no-PaaS
// application adapter. It receives only a validated workload bundle and exact
// route authority, persists owner-only runtime files, and calls the fixed local
// Docker Compose capability. Server and Docker-daemon lifecycle stay outside
// this boundary.
type osStandaloneComposeWorkloadOperations struct {
	ownFirewallReceipt *ownappfirewall.Receipt
	ownFirewallRuleset string
	ownFirewallFactory func(context.Context, string, bool, ...ownappfirewall.AllowTarget) (*ownappfirewall.Guard, error)
	workspaceRoot      string
	preview            bool
	runner             standaloneComposeProcessRunner
	prober             standaloneComposeHTTPProber
	tcpProber          func(context.Context, string) error
	// ensureOIDCClient registers an application's Pocket ID client; nil uses
	// the local owner service.
	ensureOIDCClient func(context.Context, string, localowner.ApplicationOIDCClientRequest) error
	mediaRootProbe   func(string) error
	// A selected platform reuses preparation and read-only observation with
	// its own exact binding. That platform applies the workload.
	adapterRef       string
	adapterModuleRef string
}

// NewOSStandaloneComposeWorkloadOperations constructs the local no-PaaS
// workload adapter for an existing owner workspace.
func NewOSStandaloneComposeWorkloadOperations(workspaceRoot string) (NativeWorkloadComposeOperations, error) {
	if strings.TrimSpace(workspaceRoot) == "" {
		return nil, errors.New("standalone Compose operations require a workspace root")
	}
	absolute, err := filepath.Abs(workspaceRoot)
	if err != nil {
		return nil, errors.New("resolve standalone Compose workspace")
	}
	info, err := os.Lstat(absolute)
	if err != nil || !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
		return nil, errors.New("standalone Compose operations require an existing plain workspace directory")
	}
	return &osStandaloneComposeWorkloadOperations{
		workspaceRoot: filepath.Clean(absolute),
		runner:        osStandaloneComposeProcessRunner{},
		prober:        osStandaloneComposeHTTPProber{},
	}, nil
}

// applyOwnApplication starts one own application with Docker Compose. An own
// application is not a module of the resolved plan and has no OpenTofu root, so
// StackKits still starts it itself. Every workload of the plan is applied by
// internal/runtimeexecutor/opentofu and is refused here.
func (o *osStandaloneComposeWorkloadOperations) applyOwnApplication(
	ctx context.Context,
	deployment SelectedPaaSWorkloadDeployment,
) error {
	bundle, err := architecturev2renderer.ParseApplicationDeliveryWorkloadBundle(deployment.Bundle)
	if err != nil {
		return fmt.Errorf("validate own application bundle: %w", err)
	}
	if !bundle.OwnApplication {
		return errors.New("only an own application starts without its OpenTofu root")
	}
	prepared, err := o.PrepareWorkloadCompose(ctx, deployment)
	if err != nil {
		return err
	}
	project := prepared.project
	// Container startup and application readiness share the existing Compose
	// wait budget. A running container without a healthcheck is not HTTP-ready.
	ctx, cancel := context.WithTimeout(ctx, standaloneComposeApplyBudget)
	defer cancel()
	if project.firewall != nil {
		if err := project.firewall.Verify(ctx); err != nil {
			return err
		}
	}
	if err := o.startWorkload(ctx, project); err != nil {
		if project.firewall != nil {
			err = errors.Join(err, o.removeFailedOwnStart(context.WithoutCancel(ctx), project))
		}
		return fmt.Errorf("standalone Docker Compose Apply did not complete: %w", err)
	}
	if err := o.completeWorkloadCompose(ctx, project); err != nil {
		if project.firewall != nil {
			err = errors.Join(err, o.removeFailedOwnStart(context.WithoutCancel(ctx), project))
		}
		return err
	}
	return nil
}

// PrepareWorkloadCompose runs every step before `docker compose up`: it
// validates the deployment, renders the Compose project and its .env, and
// persists them owner-only under .stackkit/runtime/applications/<project>/.
func (o *osStandaloneComposeWorkloadOperations) PrepareWorkloadCompose(
	ctx context.Context,
	deployment SelectedPaaSWorkloadDeployment,
) (NativeWorkloadCompose, error) {
	project, err := o.prepare(ctx, deployment)
	if err != nil {
		return NativeWorkloadCompose{}, err
	}
	if err := o.persist(project); err != nil {
		return NativeWorkloadCompose{}, err
	}
	if project.bundle.OwnApplicationFirewalled {
		factory := o.ownFirewallFactory
		if factory == nil {
			factory = ownappfirewall.New
		}
		allowlist := make([]ownappfirewall.AllowTarget, 0, len(project.bundle.OwnApplicationEgressAllowlist))
		for _, target := range project.bundle.OwnApplicationEgressAllowlist {
			allowlist = append(allowlist, ownappfirewall.AllowTarget{Host: target.Host, Port: target.Port, Protocol: target.Protocol})
		}
		guard, err := factory(ctx, ownApplicationNetworkName(project.bundle.WorkloadRef, project.bundle.NodeRef), project.bundle.OwnApplicationOutbound, allowlist...)
		if err != nil {
			return NativeWorkloadCompose{}, err
		}
		if o.ownFirewallRuleset == "" || guard.Policy.Digest() != o.ownFirewallRuleset {
			return NativeWorkloadCompose{}, errors.New("own firewall: concrete static rules changed since review; review again")
		}
		if err = guard.ObserveEgress(ctx, o.workspaceRoot); err != nil {
			return NativeWorkloadCompose{}, err
		}
		receipt, err := guard.Apply(ctx)
		if err != nil {
			return NativeWorkloadCompose{}, err
		}
		project.firewall = guard
		// Create stopped: no image code runs until the Docker network and actual
		// bridge in this firewall namespace are both observed and admitted.
		if _, err = o.runner.Run(ctx, standaloneComposeArgs(project, "create"), project.directory); err != nil {
			return NativeWorkloadCompose{}, err
		}
		n, err := o.inspectOwnNetwork(ctx, ownApplicationNetworkName(project.bundle.WorkloadRef, project.bundle.NodeRef))
		if err != nil {
			return NativeWorkloadCompose{}, err
		}
		if n.Internal {
			return NativeWorkloadCompose{}, errors.New("own firewalled network remains internal")
		}
		if err = guard.VerifyBridge(); err != nil {
			return NativeWorkloadCompose{}, err
		}
		if err = guard.Verify(ctx); err != nil {
			return NativeWorkloadCompose{}, err
		}
		o.ownFirewallReceipt = &receipt
	}
	return preparedWorkloadCompose(project), nil
}

func preparedWorkloadCompose(project standaloneComposeProject) NativeWorkloadCompose {
	wait := true
	for _, component := range project.bundle.Components {
		if component.HealthFailure == "degraded" {
			wait = false
		}
	}
	return NativeWorkloadCompose{
		ProjectName: project.name, Directory: project.directory,
		Compose: append([]byte(nil), project.compose...), EnvFile: standaloneComposeEnvFile, Wait: wait,
		project: project,
	}
}

// WorkloadComposeStopped reads the containers of a prepared project once. It
// starts and waits for nothing.
func (o *osStandaloneComposeWorkloadOperations) WorkloadComposeStopped(ctx context.Context, prepared NativeWorkloadCompose) (bool, error) {
	project := prepared.project
	if project.name == "" || project.name != prepared.ProjectName {
		return false, errors.New("standalone Compose observation requires a prepared project")
	}
	raw, err := o.runner.Run(ctx, standaloneComposeArgs(project, "ps"), project.directory)
	if err != nil {
		return false, fmt.Errorf("standalone Docker Compose observation failed: %w", err)
	}
	if len(bytes.TrimSpace(raw)) == 0 {
		return true, nil
	}
	statuses, err := parseStandaloneComposeStatuses(raw)
	if err != nil {
		return false, err
	}
	for _, component := range project.bundle.Components {
		if component.Lifecycle == "one-shot" {
			continue
		}
		switch status, exists := statuses[component.ID]; {
		case !exists, status.State == "exited", status.State == "dead", status.State == "created":
			return true, nil
		}
	}
	return false, nil
}

// CompleteWorkloadCompose runs every step after `docker compose up`: the
// game node's Wings recreation and the blocking-component and application
// HTTP readiness waits, within the workload Apply budget.
func (o *osStandaloneComposeWorkloadOperations) CompleteWorkloadCompose(ctx context.Context, prepared NativeWorkloadCompose) error {
	if ctx == nil {
		return errors.New("standalone Compose operations require a context")
	}
	if prepared.project.name == "" || prepared.project.name != prepared.ProjectName {
		return errors.New("standalone Compose completion requires a prepared project")
	}
	ctx, cancel := context.WithTimeout(ctx, standaloneComposeApplyBudget)
	defer cancel()
	return o.completeWorkloadCompose(ctx, prepared.project)
}

func (o *osStandaloneComposeWorkloadOperations) completeWorkloadCompose(ctx context.Context, project standaloneComposeProject) error {
	if project.bundle.OwnApplicationFirewalled {
		if project.firewall == nil {
			return errors.New("own application firewalled start requires managed firewall verification")
		}
		if err := project.firewall.VerifyWatcher(ctx); err != nil {
			return errors.Join(err, o.removeFailedOwnStart(context.WithoutCancel(ctx), project))
		}
	}

	if project.bundle.ModuleRef == "stackkits-adguard-home-runtime" {
		// AdGuard persists UI edits in its own configuration volume. Its
		// governed startup restores the plan-owned policy only when it runs.
		if _, err := o.runner.Run(ctx, standaloneComposeRecreateArgs(project, "adguard-home"), project.directory); err != nil {
			return fmt.Errorf("activate the plan-owned Network policy: %w", err)
		}
	}
	if gameNode, ok := architecturev2renderer.GameNodeModuleFor(project.bundle.ModuleRef); ok {
		// Wings reads the configuration its bootstrap just converged only at
		// start. Recreating Wings leaves running game servers attached.
		if _, err := o.runner.Run(ctx, standaloneComposeRecreateArgs(project, gameNode.WingsComponent), project.directory); err != nil {
			return fmt.Errorf("restart the game node with its converged configuration: %w", err)
		}
	}
	if err := o.waitForBlockingComponents(ctx, project); err != nil {
		return err
	}
	if project.bundle.OwnApplication {
		return o.completeOwnApplication(ctx, project)
	}
	if project.bundle.Route.ID == "" && project.entry.HealthKind == "command" {
		return o.waitForApplicationTCP(ctx, project)
	}
	return o.waitForApplicationHTTP(ctx, project)
}

func (o *osStandaloneComposeWorkloadOperations) waitForBlockingComponents(
	ctx context.Context,
	project standaloneComposeProject,
) error {
	return o.waitForComponentReadiness(ctx, project, func(statuses map[string]standaloneComposePS) (bool, error) {
		return blockingStandaloneComposeReadiness(project.bundle.Components, statuses)
	})
}

func (o *osStandaloneComposeWorkloadOperations) waitForComponentReadiness(
	ctx context.Context,
	project standaloneComposeProject,
	validate func(map[string]standaloneComposePS) (bool, error),
) error {
	for {
		raw, err := o.runner.Run(ctx, standaloneComposeArgs(project, "ps"), project.directory)
		if err != nil {
			return fmt.Errorf("standalone Docker Compose readiness observation failed: %w", err)
		}
		statuses, err := parseStandaloneComposeStatuses(raw)
		if project.runtimeProject != "" && len(bytes.TrimSpace(raw)) == 0 {
			statuses, err = map[string]standaloneComposePS{}, nil
		}
		if err != nil {
			return err
		}
		ready, err := validate(statuses)
		if err != nil {
			return err
		}
		if ready {
			return nil
		}
		timer := time.NewTimer(time.Second)
		select {
		case <-ctx.Done():
			timer.Stop()
			return fmt.Errorf("standalone Docker Compose blocking component readiness did not complete: %w", ctx.Err())
		case <-timer.C:
		}
	}
}

func blockingStandaloneComposeReadiness(
	components []architecturev2renderer.ApplicationDeliveryComponentDescriptor,
	statuses map[string]standaloneComposePS,
) (bool, error) {
	for _, component := range components {
		if component.HealthFailure == "degraded" {
			continue
		}
		status, exists := statuses[component.ID]
		if !exists {
			return false, nil
		}
		if status.Image != composeComponentImage(component) {
			return false, fmt.Errorf("standalone Compose blocking component %q differs from its pinned image", component.ID)
		}
		if component.Lifecycle == "one-shot" {
			if status.State == "exited" && status.ExitCode == 0 {
				continue
			}
			if status.State == "exited" {
				return false, fmt.Errorf("standalone Compose blocking one-shot component %q failed", component.ID)
			}
			return false, nil
		}
		if status.State == "exited" || status.State == "dead" {
			return false, fmt.Errorf("standalone Compose blocking daemon component %q stopped", component.ID)
		}
		if status.State != "running" {
			return false, nil
		}
		if len(component.HealthCommand) > 0 {
			if status.Health == "healthy" {
				continue
			}
			if status.Health == "unhealthy" {
				return false, fmt.Errorf("standalone Compose blocking daemon component %q is unhealthy", component.ID)
			}
			return false, nil
		}
		if status.Health != "" && status.Health != "healthy" {
			if status.Health == "unhealthy" {
				return false, fmt.Errorf("standalone Compose blocking daemon component %q is unhealthy", component.ID)
			}
			return false, nil
		}
	}
	return true, nil
}

func (o *osStandaloneComposeWorkloadOperations) waitForApplicationTCP(ctx context.Context, project standaloneComposeProject) error {
	if project.bundle.ServicePort <= 0 {
		return errors.New("standalone unrouted command-health workload requires a declared TCP service port")
	}
	portRaw, err := o.runner.Run(ctx, standaloneComposeArgs(project, "port"), project.directory)
	if err != nil {
		return fmt.Errorf("standalone Docker Compose TCP readiness port observation failed: %w", err)
	}
	address, err := standaloneComposeLoopbackAddress(portRaw)
	if err != nil {
		return err
	}
	for {
		probeErr := o.probeTCP(ctx, address)
		if err := ctx.Err(); err != nil {
			return fmt.Errorf("standalone TCP application readiness interrupted: %w", errors.Join(err, probeErr))
		}
		if probeErr == nil {
			return nil
		}
		timer := time.NewTimer(time.Second)
		select {
		case <-ctx.Done():
			timer.Stop()
			return fmt.Errorf("standalone TCP application readiness did not complete: %w", errors.Join(ctx.Err(), probeErr))
		case <-timer.C:
		}
	}
}

func (o *osStandaloneComposeWorkloadOperations) waitForApplicationHTTP(ctx context.Context, project standaloneComposeProject) error {
	portRaw, err := o.runner.Run(ctx, standaloneComposeArgs(project, "port"), project.directory)
	if err != nil {
		return fmt.Errorf("standalone Docker Compose readiness port observation failed: %w", err)
	}
	address, err := standaloneComposeLoopbackAddress(portRaw)
	if err != nil {
		return err
	}
	expectedStatuses := selectedPaaSExpectedHTTPStatusesForModule(project.bundle.ModuleRef)
	for {
		status, probeErr := o.prober.Probe(ctx, "http://"+address+project.entry.HealthPath, standaloneComposeProbeHeader(project.bundle.ModuleRef))
		if err := ctx.Err(); err != nil {
			return fmt.Errorf("standalone application readiness interrupted: %w", errors.Join(err, probeErr))
		}
		if probeErr == nil && slices.Contains(expectedStatuses, status) {
			return o.recordOriginBackend(ctx, project, address)
		}
		if probeErr == nil {
			probeErr = fmt.Errorf("application returned HTTP status %d", status)
		}
		timer := time.NewTimer(time.Second)
		select {
		case <-ctx.Done():
			timer.Stop()
			return fmt.Errorf("standalone application readiness did not complete: %w", errors.Join(ctx.Err(), probeErr))
		case <-timer.C:
		}
	}
}

// observeReadyWorkload is used only by Verify. Ordinary inventory and backup
// observations keep their immediate readback behavior. The existing readiness
// owner polls Compose status without invoking a runtime action or completion.
func (o *osStandaloneComposeWorkloadOperations) observeReadyWorkload(
	ctx context.Context,
	deployment SelectedPaaSWorkloadDeployment,
) (SelectedPaaSWorkloadObservation, error) {
	observation, err := o.ObserveWorkload(ctx, deployment)
	var starting *standaloneComposeStartingError
	if !errors.As(err, &starting) {
		return observation, err
	}
	project, err := o.prepareWithIdentityMutation(ctx, deployment, false)
	if err != nil {
		return SelectedPaaSWorkloadObservation{}, err
	}
	if err := o.verifyPersisted(project); err != nil {
		return SelectedPaaSWorkloadObservation{}, err
	}
	if err := o.waitForComponentReadiness(ctx, project, func(statuses map[string]standaloneComposePS) (bool, error) {
		if err := o.verifyPersisted(project); err != nil {
			return false, err
		}
		if o.classifiesStandaloneComposeDrift() {
			if err := classifyStandaloneComposeStatus(project, statuses, o.originServes(project.bundle.Route)); err != nil {
				return false, err
			}
		}
		if err := validateStandaloneComposeRouteReadback(statuses[project.bundle.EntryComponent], project.bundle.Route, o.originServes(project.bundle.Route)); err != nil {
			return false, err
		}
		// The strict observer validates the entire authorized graph and its pins
		// before classifying starting. Apply keeps its broader startup semantics.
		_, err := observeStandaloneComposeComponents(project.bundle.Components, statuses)
		var starting *standaloneComposeStartingError
		if errors.As(err, &starting) {
			return false, nil
		}
		return err == nil, err
	}); err != nil {
		return SelectedPaaSWorkloadObservation{}, err
	}
	return o.ObserveWorkload(ctx, deployment)
}

func (o *osStandaloneComposeWorkloadOperations) ObserveWorkload(
	ctx context.Context,
	deployment SelectedPaaSWorkloadDeployment,
) (SelectedPaaSWorkloadObservation, error) {
	// Inspection uses existing signed custody. In particular, backup repeats
	// this while identity services may be stopped; it must not register clients,
	// rotate secrets, or reconcile IdP policy as a side effect of readback.
	project, err := o.prepareWithIdentityMutation(ctx, deployment, false)
	if err != nil {
		return SelectedPaaSWorkloadObservation{}, err
	}
	if err := o.verifyPersisted(project); err != nil {
		return SelectedPaaSWorkloadObservation{}, err
	}
	return o.observePreparedWorkload(ctx, deployment, project)
}

func (o *osStandaloneComposeWorkloadOperations) observePreparedWorkload(ctx context.Context, deployment SelectedPaaSWorkloadDeployment, project standaloneComposeProject) (SelectedPaaSWorkloadObservation, error) {
	var statuses map[string]standaloneComposePS
	if o.classifiesStandaloneComposeDrift() {
		// Classify the readback first: only a complete status that proves a
		// difference becomes drift; everything the strict checks below would
		// reject without proof stays an unavailable observation.
		read, err := o.readStandaloneComposeVerifyStatus(ctx, project)
		if err != nil {
			return SelectedPaaSWorkloadObservation{}, err
		}
		if err := classifyStandaloneComposeStatus(project, read, o.originServes(project.bundle.Route)); err != nil {
			return SelectedPaaSWorkloadObservation{}, err
		}
		statuses = read
	} else {
		raw, err := o.runner.Run(ctx, standaloneComposeArgs(project, "ps"), project.directory)
		if err != nil {
			return SelectedPaaSWorkloadObservation{}, fmt.Errorf("standalone Docker Compose status observation failed: %w", err)
		}
		statuses, err = parseStandaloneComposeStatuses(raw)
		if err != nil {
			return SelectedPaaSWorkloadObservation{}, err
		}
	}
	if err := validateStandaloneComposeRouteReadback(
		statuses[project.bundle.EntryComponent],
		project.bundle.Route,
		o.originServes(project.bundle.Route),
	); err != nil {
		return SelectedPaaSWorkloadObservation{}, err
	}
	components, err := observeStandaloneComposeComponents(project.bundle.Components, statuses)
	if err != nil {
		return SelectedPaaSWorkloadObservation{}, err
	}
	entry := project.entry
	status := 0
	method := ""
	healthPath := ""
	if entry.HealthKind == "http" {
		portRaw, err := o.runner.Run(ctx, standaloneComposeArgs(project, "port"), project.directory)
		if err != nil {
			return SelectedPaaSWorkloadObservation{}, fmt.Errorf("standalone Docker Compose route port observation failed: %w", err)
		}
		address, err := standaloneComposeLoopbackAddress(portRaw)
		if err != nil {
			return SelectedPaaSWorkloadObservation{}, err
		}
		status, err = o.prober.Probe(ctx, "http://"+address+entry.HealthPath, standaloneComposeProbeHeader(project.bundle.ModuleRef))
		if err != nil {
			return SelectedPaaSWorkloadObservation{}, fmt.Errorf("standalone workload route health probe failed: %w", err)
		}
		method = "GET"
		healthPath = entry.HealthPath
	} else if project.bundle.Route.ID == "" && entry.HealthKind == "command" {
		if project.bundle.ServicePort <= 0 {
			return SelectedPaaSWorkloadObservation{}, errors.New("standalone unrouted command-health workload requires a declared TCP service port")
		}
		portRaw, err := o.runner.Run(ctx, standaloneComposeArgs(project, "port"), project.directory)
		if err != nil {
			return SelectedPaaSWorkloadObservation{}, fmt.Errorf("standalone Docker Compose TCP service port observation failed: %w", err)
		}
		address, err := standaloneComposeLoopbackAddress(portRaw)
		if err != nil {
			return SelectedPaaSWorkloadObservation{}, err
		}
		if err := o.probeTCP(ctx, address); err != nil {
			return SelectedPaaSWorkloadObservation{}, fmt.Errorf("standalone workload TCP health probe failed: %w", err)
		}
		method = "TCP"
	}
	workloadStatus := "running"
	for _, component := range components {
		if component.Status == "degraded" {
			workloadStatus = "degraded"
			break
		}
	}
	return SelectedPaaSWorkloadObservation{
		WorkloadRef: deployment.WorkloadRef, Release: deployment.Release,
		InstanceRef: deployment.InstanceRef, ArtifactDigest: deployment.ArtifactDigest,
		Status: workloadStatus, Components: components,
		Route: SelectedPaaSRouteObservation{
			RouteRef: deployment.Route.ID, ServiceRef: deployment.Route.ServiceRef,
			ModuleRef: deployment.Route.ModuleRef, Exposure: deployment.Route.Exposure,
			Protocol: deployment.Route.Protocol, UpstreamProtocol: deployment.Route.UpstreamProtocol,
			HealthGateRef: deployment.Route.HealthGateRef, BackendPoolRef: deployment.Route.BackendPoolRef,
			Host: deployment.Route.Host, RoutePath: deployment.Route.Path,
			Port: deployment.Route.Port, TargetPort: deployment.Route.TargetPort,
			TLSRequired: deployment.Route.TLSRequired, TLSMode: deployment.Route.TLSMode,
			TLSMinVersion: deployment.Route.TLSMinVersion,
			TLSProfileRef: deployment.Route.TLSProfileRef, TLSIssuerRef: deployment.Route.TLSIssuerRef,
			TLSOwnerCapabilityRef: deployment.Route.TLSOwnerCapabilityRef,
			Method:                method, Path: healthPath, Status: "healthy", HTTPStatus: status,
		},
	}, nil
}

func (o *osStandaloneComposeWorkloadOperations) probeTCP(ctx context.Context, address string) error {
	if o != nil && o.tcpProber != nil {
		return o.tcpProber(ctx, address)
	}
	dialer := net.Dialer{Timeout: 3 * time.Second}
	conn, err := dialer.DialContext(ctx, "tcp", address)
	if err != nil {
		return err
	}
	return conn.Close()
}

func (o *osStandaloneComposeWorkloadOperations) ValidateWorkloadObservation(
	deployment SelectedPaaSWorkloadDeployment,
	observation SelectedPaaSWorkloadObservation,
) error {
	return ValidateSelectedPaaSWorkloadObservation(deployment, observation)
}

type standaloneComposeProject struct {
	firewall *ownappfirewall.Guard
	unitRef  string
	name     string
	// The selected manager's physical Compose identity; the canonical node
	// project and persisted recipe remain StackKits-owned.
	runtimeProject string
	directory      string
	compose        []byte
	environment    []byte
	configFiles    map[string][]byte
	bundle         architecturev2renderer.ApplicationDeliveryBundleDescriptor
	entry          architecturev2renderer.ApplicationDeliveryComponentDescriptor
}

func (o *osStandaloneComposeWorkloadOperations) prepare(
	ctx context.Context,
	deployment SelectedPaaSWorkloadDeployment,
) (standaloneComposeProject, error) {
	return o.prepareWithOptions(ctx, deployment, true, true)
}

// prepareWithIdentityMutation renders from existing owner custody when
// ensureIdentity is false. Inspection and recovery must keep existing users,
// passkeys and issued client secrets; missing or invalid custody fails closed
// instead of contacting the IdP or rotating a credential. Renewable pull grants
// belong only to Apply (prepare), never to inspection or HTTP setup readback.
func (o *osStandaloneComposeWorkloadOperations) prepareWithIdentityMutation(
	ctx context.Context,
	deployment SelectedPaaSWorkloadDeployment,
	ensureIdentity bool,
) (standaloneComposeProject, error) {
	return o.prepareWithOptions(ctx, deployment, ensureIdentity, false)
}

func (o *osStandaloneComposeWorkloadOperations) prepareWithOptions(
	ctx context.Context,
	deployment SelectedPaaSWorkloadDeployment,
	ensureIdentity bool,
	includePullCustody bool,
) (standaloneComposeProject, error) {
	if ctx == nil {
		return standaloneComposeProject{}, errors.New("standalone Compose operations require a context")
	}
	if err := ctx.Err(); err != nil {
		return standaloneComposeProject{}, err
	}
	if o == nil || o.workspaceRoot == "" || o.runner == nil || o.prober == nil {
		return standaloneComposeProject{}, errors.New("standalone Compose operations are not initialized")
	}
	adapterRef, moduleRef := o.adapterRef, o.adapterModuleRef
	if adapterRef == "" {
		adapterRef, moduleRef = standaloneComposeAdapterRef, standaloneComposeModuleRef
	}
	if deployment.RuntimeAdapter.ID != adapterRef || deployment.RuntimeAdapter.ModuleRef != moduleRef {
		return standaloneComposeProject{}, errors.New("deployment is not bound to the selected workload adapter")
	}
	bundle, err := architecturev2renderer.ParseApplicationDeliveryWorkloadBundle(deployment.Bundle)
	if err != nil {
		return standaloneComposeProject{}, fmt.Errorf("validate standalone workload bundle: %w", err)
	}
	// Before anything reads Owner custody or contacts Pocket ID.
	if err := refuseJoinedCoreHomeIdentity(bundle); err != nil {
		return standaloneComposeProject{}, err
	}
	if bundle.ModuleRef == "stackkits-private-ai-runtime" {
		if err := runtimeprofile.AdmitSpec(string(bundle.DataProfile)); err != nil {
			return standaloneComposeProject{}, err
		}
		if bundle.DataProfile.FullLocal() {
			if bundle.OfflineBundle == nil {
				return standaloneComposeProject{}, errors.New("Full Local model source is unavailable")
			}
			for _, component := range bundle.Components {
				for _, volume := range component.Volumes {
					if architecturev2renderer.GovernedOfflineModelMount(bundle.ModuleRef, component.ID, volume.ID, volume.Target, volume.HostPath, bundle.OfflineBundle) {
						if _, err := imagepreparation.VerifyOfflineModelRef(ctx, *bundle.OfflineBundle, component.ID); err != nil {
							return standaloneComposeProject{}, fmt.Errorf("offline model admission: %w", err)
						}
					}
				}
			}
		}
	}
	if bundle.WorkloadRef != deployment.WorkloadRef || bundle.ModuleRef != deployment.ModuleRef ||
		bundle.Release != deployment.Release || bundle.SiteRef != deployment.SiteRef ||
		bundle.NodeRef != deployment.NodeRef || bundle.InstanceRef != deployment.InstanceRef ||
		!sameApplicationDeliveryRoute(bundle.Route, deployment.Route) {
		return standaloneComposeProject{}, errors.New("standalone workload bundle differs from the authorized deployment")
	}
	entry, ok := standaloneComposeComponent(bundle.Components, bundle.EntryComponent)
	unroutedCommandHealth := ok && bundle.Route.ID == "" && entry.HealthKind == "command" && len(entry.HealthCommand) > 0
	if !ok || (!unroutedCommandHealth && (entry.HealthKind != "http" || !strings.HasPrefix(entry.HealthPath, "/") ||
		(bundle.Route.ID != "" && entry.HealthPort != bundle.Route.TargetPort))) {
		return standaloneComposeProject{}, errors.New("standalone workload entry component has no exact HTTP health contract")
	}
	if ensureIdentity {
		if err := o.requireMediaLibrarySource(ctx, bundle); err != nil {
			return standaloneComposeProject{}, err
		}
		// This guard precedes every mutating step. In particular, a refused
		// Jellyfin major transition must not register a new Pocket ID client,
		// replace runtime files, or reach Compose up.
		if err := o.requireJellyfinApplySafety(ctx, bundle); err != nil {
			return standaloneComposeProject{}, err
		}
		// The same hold covers an Immich major release, whose first start
		// migrates the Photos database forward without a supported downgrade.
		if err := o.requireImmichApplySafety(ctx, bundle); err != nil {
			return standaloneComposeProject{}, err
		}
		// A selected earlier release starts only on data the scoped release
		// rollback restored to its own checkpoint.
		if err := o.requireApplicationReleaseTransition(ctx, bundle); err != nil {
			return standaloneComposeProject{}, err
		}
	}
	dockerRoot := ""
	if standaloneComposeNeedsDockerRoot(bundle) {
		raw, err := o.runner.Run(ctx, standaloneComposeDockerRootArgs, o.workspaceRoot)
		if err != nil {
			return standaloneComposeProject{}, fmt.Errorf("observe Docker root for the game node data volume: %w", err)
		}
		dockerRoot = strings.TrimSpace(string(raw))
		if !filepath.IsAbs(dockerRoot) || filepath.Clean(dockerRoot) != dockerRoot {
			return standaloneComposeProject{}, errors.New("Docker root directory is not a clean absolute path")
		}
	}
	if ensureIdentity {
		if err := o.ensurePocketIDClients(ctx, bundle); err != nil {
			return standaloneComposeProject{}, err
		}
	}
	facts := standaloneComposeHostFacts{dockerRoot: dockerRoot}
	if facts.notify, err = o.resolveHomeAssistantNotify(ctx, bundle, ensureIdentity); err != nil {
		return standaloneComposeProject{}, err
	}
	if facts.applicationPassword, err = resolveApplicationPassword(o.workspaceRoot, bundle, ensureIdentity); err != nil {
		return standaloneComposeProject{}, err
	}
	compose, environment, configFiles, err := o.renderWithHostFacts(bundle, facts)
	if err != nil {
		return standaloneComposeProject{}, err
	}
	// Pull configuration belongs to Apply. Readback and HTTP setup must not
	// resolve or compare renewable grants with the installed application files.
	if bundle.ModuleRef == "stackkits-wiki-runtime" && includePullCustody {
		registryFiles, err := o.wikiRegistryFiles(bundle)
		if err != nil {
			return standaloneComposeProject{}, err
		}
		for name, data := range registryFiles {
			configFiles[name] = data
		}
	}
	name := standaloneComposeProjectName(bundle)
	directory := standaloneComposeProjectDirectory(o.workspaceRoot, name)
	return standaloneComposeProject{
		unitRef: deployment.UnitRef,
		name:    name, directory: directory, compose: compose, environment: environment,
		configFiles: configFiles, bundle: bundle, entry: entry,
	}, nil
}

// The workload Compose project is the shared typed model of the renderer
// package, so the Stage 2 native renderer translates exactly what this owner
// emits.
type (
	standaloneComposeDocument       = architecturev2renderer.WorkloadComposeDocument
	standaloneComposeService        = architecturev2renderer.WorkloadComposeService
	standaloneComposeDependency     = architecturev2renderer.WorkloadComposeDependency
	standaloneComposeDeploy         = architecturev2renderer.WorkloadComposeDeploy
	standaloneComposeResources      = architecturev2renderer.WorkloadComposeResources
	standaloneComposeResourceBounds = architecturev2renderer.WorkloadComposeResourceBounds
	standaloneComposeLogging        = architecturev2renderer.WorkloadComposeLogging
	standaloneComposeNetwork        = architecturev2renderer.WorkloadComposeNetwork
)

// componentDeploy renders only what the component actually declared. A
// component without declared resources gets no deploy block at all: a ceiling
// invented for a footprint nobody measured would cause the very kill this
// exists to prevent.
func componentDeploy(declared *architecturev2renderer.ApplicationDeliveryResourcesDescriptor) *standaloneComposeDeploy {
	if declared == nil {
		return nil
	}
	deploy := &standaloneComposeDeploy{}
	if declared.MemoryLimit != "" || declared.CPUs > 0 {
		deploy.Resources.Limits = &standaloneComposeResourceBounds{Memory: declared.MemoryLimit}
		if declared.CPUs > 0 {
			deploy.Resources.Limits.CPUs = strconv.FormatFloat(declared.CPUs, 'f', -1, 64)
		}
	}
	if declared.MemoryReservation != "" {
		deploy.Resources.Reservations = &standaloneComposeResourceBounds{Memory: declared.MemoryReservation}
	}
	if deploy.Resources.Limits == nil && deploy.Resources.Reservations == nil {
		return nil
	}
	return deploy
}

// workloadLogging is the bounded log policy every workload container gets.
func workloadLogging() *standaloneComposeLogging {
	return &standaloneComposeLogging{
		Driver:  "json-file",
		Options: map[string]string{"max-size": "10m", "max-file": "3"},
	}
}

// oomScoreAdjForRole biases which container the kernel kills first when the
// host runs out of memory.
//
// The default OOM killer picks by memory footprint, which on a small device
// means it takes the database a workload cannot survive losing. The declared
// component role already says what each container is, so the bias follows it:
// stateful components are protected, and a recomputable worker such as machine
// learning is offered up first. This does not prevent an out-of-memory kill; it
// decides which one hurts least.
func oomScoreAdjForRole(role string) *int {
	scores := map[string]int{
		"database":         -500,
		"database-init":    -500,
		"cache":            -250,
		"application":      -100,
		"machine-learning": 500,
	}
	score, declared := scores[role]
	if !declared {
		return nil
	}
	return &score
}

// standaloneComposeMailNodeModuleRef is the only workload admitted to the
// ADR-0046 mail-node rights: mail ports published on every host address, the
// route host as the mail host name and a TLS-ALPN-01 router passthrough.
const standaloneComposeMailNodeModuleRef = "stackkits-stalwart-runtime"

// standaloneComposeControlPlaneModuleRef is the only workload admitted to the
// route-host binding on a private route: Paperclip's hostname guard must know
// the route host, and Paperclip is never published.
const standaloneComposeControlPlaneModuleRef = "stackkits-paperclip-runtime"

// standaloneComposeControlPlaneRouteHost binds the private route host to the
// Paperclip entry component's declared variable. Without a route nothing is
// bound and Paperclip answers only loopback.
func standaloneComposeControlPlaneRouteHost(
	bundle architecturev2renderer.ApplicationDeliveryBundleDescriptor,
	component architecturev2renderer.ApplicationDeliveryComponentDescriptor,
	service *standaloneComposeService,
) error {
	if component.ID != bundle.EntryComponent || len(component.PublishedTCPPorts) != 0 || component.ACMETLSALPNPort != 0 {
		return errors.New("the control plane binds only its route host")
	}
	if bundle.Route.Exposure == "public" {
		return errors.New("the control plane is never published")
	}
	if bundle.Route.ID == "" || bundle.Route.Host == "" {
		return nil
	}
	for _, name := range component.RouteHostEnvironment {
		if _, conflict := service.Environment[name]; conflict {
			return errors.New("control plane route-host binding conflicts with a declared variable")
		}
		service.Environment[name] = strings.ReplaceAll(bundle.Route.Host, "$", "$$")
	}
	return nil
}

// standaloneComposeHostBindings applies the ADR-0046 mail-node rights and the
// Paperclip route-host binding to their entry components. It refuses them
// anywhere else, so every other workload keeps publishing nothing beyond its
// loopback health port.
func standaloneComposeHostBindings(
	bundle architecturev2renderer.ApplicationDeliveryBundleDescriptor,
	component architecturev2renderer.ApplicationDeliveryComponentDescriptor,
	service *standaloneComposeService,
) error {
	if len(component.PublishedTCPPorts) == 0 && len(component.RouteHostEnvironment) == 0 && component.ACMETLSALPNPort == 0 {
		return nil
	}
	if bundle.ModuleRef == standaloneComposeControlPlaneModuleRef {
		return standaloneComposeControlPlaneRouteHost(bundle, component, service)
	}
	if bundle.ModuleRef != standaloneComposeMailNodeModuleRef || component.ID != bundle.EntryComponent ||
		bundle.Route.ID == "" || bundle.Route.Host == "" || bundle.Route.Exposure != "public" {
		return errors.New("published mail ports are admitted only for the public mail node entry")
	}
	for _, port := range component.PublishedTCPPorts {
		service.Ports = append(service.Ports, fmt.Sprintf("%d:%d/tcp", port, port))
	}
	for _, name := range component.RouteHostEnvironment {
		if _, conflict := service.Environment[name]; conflict {
			return errors.New("mail node route-host binding conflicts with a declared variable")
		}
		service.Environment[name] = strings.ReplaceAll(bundle.Route.Host, "$", "$$")
	}
	if component.ACMETLSALPNPort != 0 {
		router := "stackkit-" + bundle.Route.ServiceRef + "-acme-tls-alpn"
		service.Labels["traefik.tcp.routers."+router+".entrypoints"] = "websecure"
		service.Labels["traefik.tcp.routers."+router+".rule"] = "HostSNI(`" + bundle.Route.Host + "`) && ALPN(`acme-tls/1`)"
		service.Labels["traefik.tcp.routers."+router+".tls.passthrough"] = "true"
		service.Labels["traefik.tcp.routers."+router+".service"] = router
		service.Labels["traefik.tcp.services."+router+".loadbalancer.server.port"] = strconv.Itoa(component.ACMETLSALPNPort)
	}
	return nil
}

func standaloneComposeNeedsDockerRoot(bundle architecturev2renderer.ApplicationDeliveryBundleDescriptor) bool {
	for _, component := range bundle.Components {
		for _, volume := range component.Volumes {
			if volume.SelfPath {
				return true
			}
		}
		if component.DockerLifecycleOwner {
			return true
		}
	}
	return false
}

func (o *osStandaloneComposeWorkloadOperations) render(
	bundle architecturev2renderer.ApplicationDeliveryBundleDescriptor,
) ([]byte, []byte, map[string][]byte, error) {
	return o.renderWithDockerRoot(bundle, "")
}

func (o *osStandaloneComposeWorkloadOperations) renderWithDockerRoot(
	bundle architecturev2renderer.ApplicationDeliveryBundleDescriptor,
	dockerRoot string,
) ([]byte, []byte, map[string][]byte, error) {
	return o.renderWithHostFacts(bundle, standaloneComposeHostFacts{dockerRoot: dockerRoot})
}

// renderWithHostFacts renders a curated workload from its embedded module
// declaration and an own application from its reviewed definition. Nothing else
// has a Compose project.
func (o *osStandaloneComposeWorkloadOperations) renderWithHostFacts(
	bundle architecturev2renderer.ApplicationDeliveryBundleDescriptor,
	facts standaloneComposeHostFacts,
) ([]byte, []byte, map[string][]byte, error) {
	if bundle.OwnApplication {
		return o.renderOwnApplication(bundle)
	}
	module, declared, err := engine.EmbeddedAppModuleV3(bundle.ModuleRef)
	if err != nil {
		return nil, nil, nil, fmt.Errorf("load embedded workload module: %w", err)
	}
	if !declared {
		return nil, nil, nil, errors.New("workload has no embedded module declaration")
	}
	return o.renderAppModule(module, bundle, facts)
}

// bindOwnerEnvironment binds the variables that receive the owner's identity
// from this node's custody.
func (o *osStandaloneComposeWorkloadOperations) bindOwnerEnvironment(
	component architecturev2renderer.ApplicationDeliveryComponentDescriptor,
	service *standaloneComposeService,
) error {
	if len(component.OwnerEnvironment) == 0 {
		return nil
	}
	owner, err := localevidence.LoadOwnerCustody(o.workspaceRoot)
	if err != nil {
		return fmt.Errorf("resolve workload owner identity: %w", err)
	}
	for key, field := range component.OwnerEnvironment {
		_, hasPublic := component.Environment[key]
		_, hasSecret := component.SecretEnvironment[key]
		if key == "" || field != "email" || strings.TrimSpace(owner.PocketID.Email) == "" || hasPublic || hasSecret {
			return errors.New("workload owner identity binding is invalid or ambiguous")
		}
		service.Environment[key] = strings.ReplaceAll(owner.PocketID.Email, "$", "$$")
	}
	return nil
}

// bindComponentHostTraits binds the rights a component resolves on this node:
// identity, CI trust and the owner-enabled notify gateway. The document holds
// the routing network the identity binding requires.
func (o *osStandaloneComposeWorkloadOperations) bindComponentHostTraits(
	bundle architecturev2renderer.ApplicationDeliveryBundleDescriptor,
	component architecturev2renderer.ApplicationDeliveryComponentDescriptor,
	facts standaloneComposeHostFacts,
	document standaloneComposeDocument,
	service *standaloneComposeService,
	secretValues map[string]string,
	configFiles map[string][]byte,
) error {
	if err := applyHomeAssistantIntegrations(bundle.ModuleRef, component.ID, service, configFiles); err != nil {
		return err
	}
	if err := applyJellyfinSSOPlugin(component.JellyfinSSOPlugin, service, configFiles); err != nil {
		return err
	}
	if err := applyHomeAssistantOIDC(o.workspaceRoot, bundle.Route.CoreModuleRef, component.HomeAssistantOIDC, service, configFiles); err != nil {
		return err
	}
	if err := applyHomeIdentityAccess(o.workspaceRoot, bundle.Route.CoreModuleRef, document.Networks["stackkit-routing"], component.HomeIdentityAccess, service, configFiles); err != nil {
		return err
	}
	if err := applyDevCIFabricTrust(o.workspaceRoot, bundle, component, service, configFiles); err != nil {
		return err
	}
	if err := applyHomeAssistantNotify(component.HomeAssistantNotify, facts.notify, service, configFiles); err != nil {
		return err
	}
	if err := applyPocketIDClientEnvironment(o.workspaceRoot, bundle, component, service, secretValues, configFiles); err != nil {
		return err
	}
	applyApplicationPassword(bundle, component, facts.applicationPassword, service, secretValues)
	return nil
}

// finishStandaloneComposeProject validates the host-bound companions, applies
// the Full Local network and writes the Compose definition and its private
// .env. Every render path ends here.
func finishStandaloneComposeProject(
	bundle architecturev2renderer.ApplicationDeliveryBundleDescriptor,
	document standaloneComposeDocument,
	secretValues map[string]string,
	configFiles map[string][]byte,
) ([]byte, []byte, map[string][]byte, error) {
	if err := validateHomeAssistantMatterRuntime(bundle, &document, configFiles); err != nil {
		return nil, nil, nil, err
	}
	if err := validateHomeAssistantHomeKitRuntime(bundle, &document, configFiles); err != nil {
		return nil, nil, nil, err
	}
	if bundle.DataProfile.FullLocal() {
		if bundle.LocalNetwork == nil {
			return nil, nil, nil, errors.New("Full Local requires its plan-bound network")
		}
		if err := bundle.LocalNetwork.Validate(); err != nil {
			return nil, nil, nil, err
		}
		for key, network := range document.Networks {
			if network.External {
				continue
			}
			name := network.Name
			if name == "" {
				name = document.Name + "_" + key
				network.Name = name
			}
			network.DriverOpts, network.Labels = architecturev2renderer.FullLocalNetworkOptions(bundle.LocalNetwork.StackID, name)
			network.Labels[architecturev2renderer.FullLocalResolverLabel] = bundle.LocalNetwork.Resolver
			document.Networks[key] = network
		}
		for key, service := range document.Services {
			service.DNS = []string{bundle.LocalNetwork.Resolver}
			service.Restart = "no"
			document.Services[key] = service
		}
	}
	compose, err := yaml.Marshal(document)
	if err != nil {
		return nil, nil, nil, fmt.Errorf("marshal standalone Compose definition: %w", err)
	}
	variables := make([]string, 0, len(secretValues))
	for variable := range secretValues {
		variables = append(variables, variable)
	}
	sort.Strings(variables)
	var environment strings.Builder
	for _, variable := range variables {
		environment.WriteString(variable)
		environment.WriteByte('=')
		environment.WriteString(secretValues[variable])
		environment.WriteByte('\n')
	}
	return compose, []byte(environment.String()), configFiles, nil
}

// Values in the governed bundle belong to the container, not the Compose host.
// Only the generated secret environment references intentionally interpolate.
func standaloneComposeLiteralArguments(values []string) []string {
	result := make([]string, len(values))
	for i, value := range values {
		result[i] = strings.ReplaceAll(value, "$", "$$")
	}
	return result
}

func standaloneComposeVolumeOwnsPath(volumes []architecturev2renderer.ApplicationDeliveryVolumeDescriptor, path string) bool {
	for _, volume := range volumes {
		prefix := strings.TrimSuffix(volume.Target, "/")
		if path == prefix || strings.HasPrefix(path, prefix+"/") {
			return true
		}
	}
	return false
}

func standaloneComposeKombifySessionEligible(moduleRef string) bool {
	switch moduleRef {
	case "",
		"stackkits-vaultwarden-runtime",
		"stackkits-passbolt-runtime",
		"stackkits-coolify-runtime",
		"stackkits-redroid-runtime",
		"stackkits-ntfy-live-runtime":
		return false
	default:
		return true
	}
}

func standaloneComposeHostRule(hosts []string, path string) string {
	if len(hosts) == 0 {
		return "PathPrefix(`" + path + "`)"
	}
	rule := "Host(`" + hosts[0] + "`)"
	if len(hosts) > 1 {
		// Every address of the service (#ServiceRouteAddressV1) is grouped so a
		// further condition binds to all of them.
		for _, host := range hosts[1:] {
			rule += " || Host(`" + host + "`)"
		}
		rule = "(" + rule + ")"
	}
	if path != "" && path != "/" {
		rule += " && PathPrefix(`" + path + "`)"
	}
	return rule
}

func standaloneComposeRouteLabels(route architecturev2renderer.ApplicationDeliveryRouteDescriptor, originServed bool) map[string]string {
	routingNetwork, _ := standaloneComposeCoreNetwork(route.CoreModuleRef) // validated before render or readback
	router := "stackkit-" + route.ServiceRef
	var primaryHosts, acmeAdditionalHosts []string
	if route.Host != "" {
		primaryHosts = append(primaryHosts, route.Host)
		splitACME := !standaloneComposeHomeCore(route.CoreModuleRef) && route.TLSRequired && route.TLSIssuerRef != "" &&
			originServed && originca.ManagedHost(route.Host)
		for _, host := range route.AdditionalHosts {
			if splitACME && !originca.ManagedHost(host) {
				acmeAdditionalHosts = append(acmeAdditionalHosts, host)
				continue
			}
			primaryHosts = append(primaryHosts, host)
		}
	}
	rule := standaloneComposeHostRule(primaryHosts, route.Path)
	entrypoint := "web"
	if route.TLSRequired {
		entrypoint = "websecure"
	}
	labels := map[string]string{
		"traefik.enable":                                                  "true",
		"traefik.docker.network":                                          routingNetwork,
		"traefik.http.routers." + router + ".entrypoints":                 entrypoint,
		"traefik.http.routers." + router + ".rule":                        rule,
		"traefik.http.services." + router + ".loadbalancer.server.port":   strconv.Itoa(route.TargetPort),
		"traefik.http.services." + router + ".loadbalancer.server.scheme": route.UpstreamProtocol,
		"io.stackkit.route.id":                                            route.ID,
		"io.stackkit.route.core-module-ref":                               route.CoreModuleRef,
		"io.stackkit.route.exposure":                                      route.Exposure,
		"io.stackkit.route.protocol":                                      route.Protocol,
		"io.stackkit.route.upstream-protocol":                             route.UpstreamProtocol,
		"io.stackkit.route.health-gate-ref":                               route.HealthGateRef,
		"io.stackkit.route.backend-pool-ref":                              route.BackendPoolRef,
		"io.stackkit.route.path":                                          route.Path,
		"io.stackkit.route.port":                                          strconv.Itoa(route.Port),
		"io.stackkit.route.target-port":                                   strconv.Itoa(route.TargetPort),
		"io.stackkit.route.tls.required":                                  strconv.FormatBool(route.TLSRequired),
		"io.stackkit.route.tls.mode":                                      route.TLSMode,
		"io.stackkit.route.tls.min-version":                               route.TLSMinVersion,
		"io.stackkit.route.tls.profile-ref":                               route.TLSProfileRef,
		"io.stackkit.route.tls.issuer-ref":                                route.TLSIssuerRef,
		"io.stackkit.route.tls.owner-capability-ref":                      route.TLSOwnerCapabilityRef,
	}
	if route.TLSRequired {
		labels["traefik.http.routers."+router+".tls"] = "true"
		// A managed kombify.me route served by the delivered Origin CA
		// certificate (ADR-0047), or a Home route the serving public-names
		// certificate covers, requests no ACME certificate.
		if route.TLSIssuerRef != "" && !originServed {
			// The plan carries provider-neutral issuer/profile identities. All
			// supported Compose core owners expose that authority to Traefik
			// through their installed resolver named "stackkits".
			labels["traefik.http.routers."+router+".tls.certresolver"] = "stackkits"
		}
	}
	if !standaloneComposeHomeCore(route.CoreModuleRef) {
		// A Cloud core has no LAN listener: its public listener is the remote
		// one, so the remote Access Gate is in front of every route and
		// TinyAuth's parent-domain cookie is never consulted.
		labels["traefik.http.routers."+router+".middlewares"] = "stackkit-access-gate-remote@docker"
		if len(acmeAdditionalHosts) != 0 {
			// Additional custom-domain hosts on a managed kombify.me home are not
			// covered by the delivered Origin CA certificate; give them their own
			// ACME router behind the same remote Access Gate and backend service.
			acmeRouter := router + "-acme"
			labels["traefik.http.routers."+acmeRouter+".entrypoints"] = entrypoint
			labels["traefik.http.routers."+acmeRouter+".rule"] = standaloneComposeHostRule(acmeAdditionalHosts, route.Path)
			labels["traefik.http.routers."+acmeRouter+".tls"] = "true"
			labels["traefik.http.routers."+acmeRouter+".tls.certresolver"] = "stackkits"
			labels["traefik.http.routers."+acmeRouter+".middlewares"] = "stackkit-access-gate-remote@docker"
			labels["traefik.http.routers."+acmeRouter+".service"] = router
		}
	} else {
		// LAN listener: the Access Gate decides first, then TinyAuth checks the
		// session and the route's groups. A native endpoint authenticates itself.
		if route.IngressAuth == "forward-auth" && route.LANGateSession {
			// No TinyAuth zone serves this host (a flat kombify.me name, an
			// apex or a foreign parent): the Access Gate alone decides it with
			// its own per-host session. Binding the core TinyAuth would loop
			// between sign-in domains (#1507).
			labels["traefik.http.routers."+router+".middlewares"] = "stackkit-access-gate-lan@docker"
		} else if route.IngressAuth == "forward-auth" {
			// A host on an owned zone signs in at that zone's own TinyAuth
			// (auth.<zone>), whose cookie parent is the host's own parent;
			// the primary TinyAuth would loop between sign-in domains (#1507).
			// Every auxiliary router below applies to both alike.
			forwardAuth := "stackkit-forward-auth@docker"
			if route.LANForwardAuthMiddleware != "" {
				forwardAuth = route.LANForwardAuthMiddleware
			}
			labels["traefik.http.routers."+router+".middlewares"] = "stackkit-access-gate-lan@docker," + forwardAuth
			if route.Host != "" && standaloneComposeKombifySessionEligible(route.ModuleRef) {
				// Optional kombify-account sessions (__Host-stackkit-kombify-session)
				// on LAN forward-auth user routes go to the dedicated fail-closed
				// /v1/gate/lan-session middleware (never /v1/gate/lan, never TinyAuth
				// fallthrough). Priority 1400 sits below gate-launch (2000) and
				// app-oidc/forge-api (1500) and above the default TinyAuth router.
				// \x3d avoids an '=' after the comma so standaloneComposeCSVMap
				// preserves the rule byte-for-byte.
				kombifyRouter := router + "-kombify-session"
				labels["traefik.http.routers."+kombifyRouter+".entrypoints"] = entrypoint
				labels["traefik.http.routers."+kombifyRouter+".rule"] = rule + " && HeaderRegexp(`Cookie`,`(?:^|;\\s*)__Host-stackkit-kombify-session\\x3d`)"
				labels["traefik.http.routers."+kombifyRouter+".priority"] = "1400"
				labels["traefik.http.routers."+kombifyRouter+".middlewares"] = "stackkit-access-gate-lan-session@docker"
				labels["traefik.http.routers."+kombifyRouter+".service"] = router
				if route.TLSRequired {
					labels["traefik.http.routers."+kombifyRouter+".tls"] = "true"
					if route.TLSIssuerRef != "" && !originServed {
						labels["traefik.http.routers."+kombifyRouter+".tls.certresolver"] = "stackkits"
					}
				}
			}
			// Native Vault clients carry a device-bound Hub OIDC session in
			// Stackkit-App-OIDC instead of a TinyAuth browser cookie. Route those
			// requests through the LAN Access Gate directly (priority 1500: above
			// the default host router, below the 2000 gate-launch routers); the
			// gate strips the header, refuses /admin, and enforces household
			// group membership fail-closed. No space after the comma so
			// standaloneComposeCSVMap reads the rule back byte-for-byte.
			if route.Host != "" && route.ModuleRef == "stackkits-vaultwarden-runtime" {
				appOIDCRouter := router + "-app-oidc"
				labels["traefik.http.routers."+appOIDCRouter+".entrypoints"] = entrypoint
				labels["traefik.http.routers."+appOIDCRouter+".rule"] = rule + " && HeaderRegexp(`Stackkit-App-OIDC`,`.+`)"
				labels["traefik.http.routers."+appOIDCRouter+".priority"] = "1500"
				labels["traefik.http.routers."+appOIDCRouter+".middlewares"] = "stackkit-access-gate-lan@docker"
				labels["traefik.http.routers."+appOIDCRouter+".service"] = router
				if route.TLSRequired {
					labels["traefik.http.routers."+appOIDCRouter+".tls"] = "true"
					if route.TLSIssuerRef != "" && !originServed {
						labels["traefik.http.routers."+appOIDCRouter+".tls.certresolver"] = "stackkits"
					}
				}
			}
			// Self-hosted CI (Woodpecker) performs server-to-server OAuth token
			// exchange (POST /login/oauth/access_token), token-authenticated
			// forge API calls (/api/v1/*), and authenticated Git smart HTTP
			// checkout (/*/info/refs, /*/git-upload-pack) against Gitea/Forgejo,
			// and receives cryptographically signed forge webhooks at
			// POST /api/hook. Route only those machine-authenticated endpoints
			// through the LAN Access Gate without interactive forward-auth while
			// keeping browser UIs behind TinyAuth. No spaces after commas so
			// standaloneComposeCSVMap reads the rule back byte-for-byte.
			if route.Host != "" && (route.ModuleRef == "stackkits-gitea-runtime" || route.ModuleRef == "stackkits-forgejo-runtime") {
				forgeAPIRouter := router + "-forge-api"
				labels["traefik.http.routers."+forgeAPIRouter+".entrypoints"] = entrypoint
				labels["traefik.http.routers."+forgeAPIRouter+".rule"] = rule + " && ((Method(`POST`) && Path(`/login/oauth/access_token`)) || (HeaderRegexp(`Authorization`,`.+`) && (PathPrefix(`/api/v1/`) || PathRegexp(`/info/refs$`) || PathRegexp(`/git-upload-pack$`))))"
				labels["traefik.http.routers."+forgeAPIRouter+".priority"] = "1500"
				labels["traefik.http.routers."+forgeAPIRouter+".middlewares"] = "stackkit-access-gate-lan@docker"
				labels["traefik.http.routers."+forgeAPIRouter+".service"] = router
				if route.TLSRequired {
					labels["traefik.http.routers."+forgeAPIRouter+".tls"] = "true"
					if route.TLSIssuerRef != "" && !originServed {
						labels["traefik.http.routers."+forgeAPIRouter+".tls.certresolver"] = "stackkits"
					}
				}
			}
			if route.Host != "" && route.ModuleRef == "stackkits-woodpecker-runtime" {
				webhookRouter := router + "-webhook"
				labels["traefik.http.routers."+webhookRouter+".entrypoints"] = entrypoint
				labels["traefik.http.routers."+webhookRouter+".rule"] = rule + " && Method(`POST`) && Path(`/api/hook`)"
				labels["traefik.http.routers."+webhookRouter+".priority"] = "1500"
				labels["traefik.http.routers."+webhookRouter+".middlewares"] = "stackkit-access-gate-lan@docker"
				labels["traefik.http.routers."+webhookRouter+".service"] = router
				if route.TLSRequired {
					labels["traefik.http.routers."+webhookRouter+".tls"] = "true"
					if route.TLSIssuerRef != "" && !originServed {
						labels["traefik.http.routers."+webhookRouter+".tls.certresolver"] = "stackkits"
					}
				}
			}
		}
		// Remote listener: the remote router binds the Access Gate to its only
		// entrypoint for every route, native endpoints included. Only a host
		// rule is published there: a host-less path rule could outrank another
		// host's router. The remote router reads only labelled containers.
		if route.Host != "" && (route.Exposure == "remote-private" || route.Exposure == "public") {
			remote := router + "-remote"
			labels[standaloneComposeRemoteListenerLabel] = "true"
			labels["traefik.http.routers."+remote+".entrypoints"] = "remote"
			labels["traefik.http.routers."+remote+".rule"] = rule
			labels["traefik.http.routers."+remote+".service"] = router
		}
		if route.ModuleRef == "stackkits-own-application-runtime" {
			for key, value := range ownApplicationRouteLabels(route, originServed) {
				labels[key] = value
			}
		}
	}
	accessgatetable.AddAppAddressRouters(labels, route.ModuleRef, router)
	if route.ModuleRef == enteorigins.ModuleRef {
		if origins, err := enteorigins.ValidateRoute(enteorigins.RouteInput{
			Host:        route.Host,
			Path:        route.Path,
			Port:        route.Port,
			Protocol:    route.Protocol,
			Exposure:    route.Exposure,
			IngressAuth: route.IngressAuth,
			TLSRequired: route.TLSRequired,
			TLSMode:     route.TLSMode,
		}); err == nil {
			primaryRule := "Host(`" + origins.PhotosHost + "`)"
			labels["traefik.http.routers."+router+".rule"] = primaryRule
			if _, hasRemote := labels["traefik.http.routers."+router+"-remote.rule"]; hasRemote {
				labels["traefik.http.routers."+router+"-remote.rule"] = primaryRule
			}
			for _, companion := range origins.Siblings() {
				subRouter := router + "-" + companion.Suffix
				subRule := "Host(`" + companion.Host + "`)"
				labels["traefik.http.routers."+subRouter+".entrypoints"] = entrypoint
				labels["traefik.http.routers."+subRouter+".rule"] = subRule
				labels["traefik.http.routers."+subRouter+".service"] = router
				if route.TLSRequired {
					labels["traefik.http.routers."+subRouter+".tls"] = "true"
					if route.TLSIssuerRef != "" && !originServed {
						labels["traefik.http.routers."+subRouter+".tls.certresolver"] = "stackkits"
					}
				}
				if !standaloneComposeHomeCore(route.CoreModuleRef) {
					labels["traefik.http.routers."+subRouter+".middlewares"] = "stackkit-access-gate-remote@docker"
				} else if route.Exposure == "remote-private" {
					subRemote := subRouter + "-remote"
					labels["traefik.http.routers."+subRemote+".entrypoints"] = "remote"
					labels["traefik.http.routers."+subRemote+".rule"] = subRule
					labels["traefik.http.routers."+subRemote+".service"] = router
				}
			}
		}
	}
	accessgatetable.AddFirstPageRouters(labels, route.ModuleRef)
	if accessgatetable.ApplicationToolPage(route.ModuleRef) {
		// A tool that runs commands on the server is never framed, whatever
		// its presentation says.
		standaloneComposeResponseHeaderLabels(labels, router, "tool-frame", map[string]string{
			"X-Frame-Options": accessgatetable.ApplicationToolFrameOptions,
		})
	} else if route.Embed {
		// An application whose catalog presentation allows it is framed by
		// kombify.io dashboards: the policy names the application itself and
		// kombify.io, and an empty value removes the application's own
		// X-Frame-Options.
		standaloneComposeResponseHeaderLabels(labels, router, "embed", map[string]string{
			"Content-Security-Policy": architecturev2renderer.ApplicationEmbedFrameAncestors, "X-Frame-Options": "",
		})
	}
	return labels
}

// standaloneComposeResponseHeaderLabels sets response headers on every router
// of the route. The headers middleware runs after the Access Gate and TinyAuth,
// so it changes no admission decision. Every other route keeps its headers
// untouched.
func standaloneComposeResponseHeaderLabels(labels map[string]string, router, name string, headers map[string]string) {
	middleware := router + "-" + name
	for header, value := range headers {
		labels["traefik.http.middlewares."+middleware+".headers.customresponseheaders."+header] = value
	}
	routers := make([]string, 0, 4)
	for key := range labels {
		if name, found := strings.CutPrefix(key, "traefik.http.routers."); found {
			if name, found = strings.CutSuffix(name, ".rule"); found {
				routers = append(routers, name)
			}
		}
	}
	for _, name := range routers {
		key := "traefik.http.routers." + name + ".middlewares"
		if chain := labels[key]; chain != "" {
			labels[key] = chain + "," + middleware + "@docker"
		} else {
			labels[key] = middleware + "@docker"
		}
	}
}

func normalizeApplicationDeliveryRoute(route architecturev2renderer.ApplicationDeliveryRouteDescriptor) architecturev2renderer.ApplicationDeliveryRouteDescriptor {
	if route.IngressAuth == "" {
		route.IngressAuth = "native"
	}
	return route
}

// sameApplicationDeliveryRoute compares two routes after normalization,
// including every additional address.
func sameApplicationDeliveryRoute(a, b architecturev2renderer.ApplicationDeliveryRouteDescriptor) bool {
	return reflect.DeepEqual(normalizeApplicationDeliveryRoute(a), normalizeApplicationDeliveryRoute(b))
}

func standaloneComposeSecretVariable(componentID, environmentName string) string {
	value := strings.ToUpper(componentID + "_" + environmentName)
	replacer := strings.NewReplacer("-", "_", ".", "_")
	return "STACKKIT_SECRET_" + replacer.Replace(value)
}

func (o *osStandaloneComposeWorkloadOperations) persist(project standaloneComposeProject) error {
	return o.persistFiles(project, standaloneComposeProjectFiles(project))
}

// standaloneComposeProjectFiles are the governed Compose project files of one
// prepared project by project-relative name: compose.yaml, the private .env
// and every configuration file.
func standaloneComposeProjectFiles(project standaloneComposeProject) map[string][]byte {
	files := map[string][]byte{"compose.yaml": project.compose, standaloneComposeEnvFile: project.environment}
	for name, content := range project.configFiles {
		files[name] = content
	}
	return files
}

// persistFiles installs the given project files atomically and owner-only;
// only the public CA bundle is readable by a container user.
func (o *osStandaloneComposeWorkloadOperations) persistFiles(project standaloneComposeProject, files map[string][]byte) error {
	if err := os.MkdirAll(project.directory, 0o700); err != nil {
		return fmt.Errorf("create standalone Compose runtime directory: %w", err)
	}
	if err := os.Chmod(project.directory, 0o700); err != nil {
		return fmt.Errorf("restrict standalone Compose runtime directory: %w", err)
	}
	root, err := confinedfs.Open(project.directory)
	if err != nil {
		return err
	}
	defer func() { _ = root.Close() }()
	view, err := root.View(".")
	if err != nil {
		return err
	}
	if len(project.configFiles) > 0 {
		if err := os.MkdirAll(filepath.Join(project.directory, "files"), 0o700); err != nil {
			return fmt.Errorf("create standalone Compose config directory: %w", err)
		}
	}
	readable := standaloneComposeReadableConfigFiles(project.bundle)
	for name, content := range files {
		write := view.WriteAtomic0600
		if readable[name] {
			write = view.WriteAtomic0644
		}
		result, err := write(name, content)
		if err != nil {
			return fmt.Errorf("persist private standalone Compose %s: %w", name, err)
		}
		if !result.Installed || !result.FileSynced {
			return errors.New("standalone Compose persistence did not prove an installed private artifact")
		}
	}
	return nil
}

// standaloneComposeReadableConfigFiles are the project files a container user
// other than root must read: the CA bundle holds public certificates only,
// and an image that drops to an unprivileged user (Paperless runs its web
// server as uid 1000) cannot open an owner-only bind mount. The 0700 project
// directory still keeps host users out.
func standaloneComposeReadableConfigFiles(bundle architecturev2renderer.ApplicationDeliveryBundleDescriptor) map[string]bool {
	readable := map[string]bool{}
	if gameNode, ok := architecturev2renderer.GameNodeModuleFor(bundle.ModuleRef); ok && gameNode.ReadableConfigFiles {
		for _, file := range bundle.ConfigFiles {
			readable[architecturev2renderer.StandaloneComposeConfigRelPath(file.Path)] = true
		}
	}
	for _, component := range bundle.Components {
		if access := component.HomeIdentityAccess; access != nil {
			readable[architecturev2renderer.StandaloneComposeConfigRelPath(access.CABundleTarget)] = true
		}
	}
	if standaloneComposeHomeCore(bundle.Route.CoreModuleRef) &&
		(bundle.ModuleRef == "stackkits-woodpecker-runtime" || bundle.ModuleRef == "stackkits-gitea-runtime" || bundle.ModuleRef == "stackkits-forgejo-runtime") {
		readable[architecturev2renderer.StandaloneComposeConfigRelPath(devCIFabricTrustCABundleTarget)] = true
	}
	return readable
}

// StandaloneComposeDriftError reports an observed difference between the
// running workload and the authorized rendering: a persisted project file, or
// a complete Compose status readback that proves a changed service set, image
// pin, container health or route. It is drift, not a failed observation: the
// caller reports it as a typed difference, and a reconcile restores the
// authorized workload by re-applying it. An unreadable status is never drift.
type StandaloneComposeDriftError struct {
	projectRef string
	// code is empty for a changed project file.
	code string
	// detail names only authorized component IDs and is already bounded.
	detail string
}

func (err *StandaloneComposeDriftError) Error() string {
	if err.detail != "" {
		return "standalone Compose runtime differs from the authorized workload: " + err.detail
	}
	return "standalone Compose runtime differs from the authorized workload"
}
func (err *StandaloneComposeDriftError) DriftSubject() string { return "runtime-configuration" }
func (err *StandaloneComposeDriftError) DriftCode() string {
	if err.code != "" {
		return err.code
	}
	return "standalone-compose-runtime-changed"
}
func (err *StandaloneComposeDriftError) DriftProjectRef() string { return err.projectRef }

func (o *osStandaloneComposeWorkloadOperations) verifyPersisted(project standaloneComposeProject) error {
	root, err := confinedfs.Open(project.directory)
	if err != nil {
		return err
	}
	defer func() { _ = root.Close() }()
	transaction, err := root.BeginTransaction()
	if err != nil {
		return err
	}
	defer func() { _ = transaction.Close() }()
	for name, expected := range standaloneComposeProjectFiles(project) {
		actual, info, err := transaction.ReadStable(name)
		if err != nil || info == nil || !info.Mode().IsRegular() || info.Mode()&os.ModeSymlink != 0 {
			return errors.New("standalone Compose runtime custody is unavailable")
		}
		if !bytes.Equal(actual, expected) {
			return &StandaloneComposeDriftError{projectRef: project.name}
		}
	}
	return nil
}

// standaloneComposeRecreateArgs recreates one service without its
// dependencies, so a game node's Wings reads its converged configuration.
func standaloneComposeRecreateArgs(project standaloneComposeProject, service string) []string {
	return []string{
		"compose", "--project-name", project.name, "--env-file", filepath.Join(project.directory, ".env"),
		"-f", filepath.Join(project.directory, "compose.yaml"), "up", "-d", "--no-deps", "--force-recreate", service,
	}
}

func standaloneComposeProjectName(bundle architecturev2renderer.ApplicationDeliveryBundleDescriptor) string {
	return "stackkit-" + bundle.WorkloadRef + "-" + bundle.NodeRef
}

func standaloneComposeProjectDirectory(workspaceRoot, name string) string {
	return filepath.Join(workspaceRoot, ".stackkit", "runtime", "applications", name)
}

func standaloneComposeArgs(project standaloneComposeProject, operation string) []string {
	physicalProject := project.name
	if project.runtimeProject != "" {
		physicalProject = project.runtimeProject
	}
	prefix := []string{
		"compose", "--project-name", physicalProject, "--env-file", filepath.Join(project.directory, ".env"),
		"-f", filepath.Join(project.directory, "compose.yaml"),
	}
	switch operation {
	case "create":
		return append(prefix, "create", "--no-build", "--pull", "never", "app")
	case "up":
		// The adapter owns the project: a component the bundle no longer
		// declares (an optional component the owner turned off, such as the
		// kombify AI connector) is removed, never left running.
		args := append(prefix, "up", "-d", "--remove-orphans")
		for _, component := range project.bundle.Components {
			if component.HealthFailure == "degraded" {
				return args
			}
		}
		return append(args, "--wait", "--wait-timeout", "600")
	case "ps":
		return append(prefix, "ps", "--all", "--no-trunc", "--format", "json")
	case "port":
		port := project.entry.HealthPort
		if port == 0 {
			port = project.bundle.ServicePort
		}
		return append(prefix, "port", project.bundle.EntryComponent, strconv.Itoa(port))
	default:
		return nil
	}
}

// standaloneComposeDockerRootArgs is a read-only non-Compose query the
// runner admits: the daemon's data root for the game node's self-path volume.
var standaloneComposeDockerRootArgs = []string{"info", "--format", "{{.DockerRootDir}}"}

// fullLocalComposeUpArgs adds the fixed offline policy after the native runner
// has admitted its process contract. It covers initial starts and individual
// service recreations without widening either runner's accepted commands.
func fullLocalComposeUpArgs(args []string, operationIndex int) []string {
	if !runtimeprofile.FullLocal() || len(args) <= operationIndex || args[0] != "compose" || args[operationIndex] != "up" {
		return args
	}
	return slices.Insert(slices.Clone(args), operationIndex+1, "--pull", "never")
}

type osStandaloneComposeProcessRunner struct{}

func (r osStandaloneComposeProcessRunner) Run(
	ctx context.Context,
	args []string,
	directory string,
) ([]byte, error) {
	return r.run(ctx, args, directory, nil, nil)
}

// RunWithInput executes under the same closed process contract as Run while
// passing stdin directly to the child process (used so secret material such as
// Nextcloud occ config:import JSON never appears in process arguments or env).
func (r osStandaloneComposeProcessRunner) RunWithInput(
	ctx context.Context,
	args []string,
	directory string,
	stdin io.Reader,
) ([]byte, error) {
	return r.run(ctx, args, directory, stdin, nil)
}

// RunStreaming is Run under the same closed process contract that also
// forwards the live output to live. A streamed process (a model pull prints
// thousands of progress updates) is not bounded by the 256 KiB buffer: the
// writer keeps only the last bytes for diagnostics and the call returns them.
func (r osStandaloneComposeProcessRunner) RunStreaming(
	ctx context.Context,
	args []string,
	directory string,
	live io.Writer,
) ([]byte, error) {
	return r.run(ctx, args, directory, nil, live)
}

func (r osStandaloneComposeProcessRunner) run(
	ctx context.Context,
	args []string,
	directory string,
	stdin io.Reader,
	live io.Writer,
) ([]byte, error) {
	routerMutation := ownRouterNetworkMutation(args)
	if routerMutation {
		if err := r.admitOwnRouterNetworkMutation(ctx, args, directory); err != nil {
			return nil, err
		}
	}
	dockerRootQuery := slices.Equal(args, standaloneComposeDockerRootArgs)
	majorHoldDiscoveryQuery := validJellyfinDiscoveryQuery(args) || validImmichDiscoveryQuery(args) || validApplicationReleaseDiscoveryQuery(args)
	if !routerMutation && !dockerRootQuery && !majorHoldDiscoveryQuery && !validOwnApplicationImageQuery(args) && !validOwnNetworkQuery(args) && !validNetworkGatewayQuery(args) && !validWorkloadManagerQuery(args) && !validWorkloadVolumeCreateQuery(args, directory) && (len(args) < 9 || args[0] != "compose" || args[1] != "--project-name" ||
		args[3] != "--env-file" || filepath.Dir(args[4]) != directory ||
		filepath.Base(args[4]) != ".env" || args[5] != "-f" ||
		filepath.Dir(args[6]) != directory || filepath.Base(args[6]) != "compose.yaml") {
		return nil, &standaloneComposeProcessError{
			output: "closed-contract-rejected", cause: errors.New("invalid process contract"),
		}
	}
	executable, err := exec.LookPath("docker")
	if err != nil {
		return nil, &standaloneComposeProcessError{output: "docker-not-found", cause: err}
	}
	var admission *fullLocalComposeDocument
	if !dockerRootQuery && !majorHoldDiscoveryQuery && len(args) > 7 && args[7] == "up" {
		admission, err = admitFullLocalCompose(ctx, args[6], args[2])
		if err != nil {
			return nil, err
		}
	}
	args, registry, err := wikiRegistryCommand(fullLocalComposeUpArgs(args, 7), directory)
	if err != nil {
		return nil, err
	}
	command := exec.CommandContext(ctx, executable, append([]string{"--host", ownLocalDockerEndpoint()}, args...)...)
	command.Dir = directory
	if stdin != nil {
		command.Stdin = stdin
	}
	command.Env = []string{"LANG=C", "LC_ALL=C"}
	if registry != "" {
		command.Env = append(command.Env, "DOCKER_CONFIG="+registry)
	}
	// Docker discovers system-wide Windows plugins below ProgramFiles. Keep
	// user profiles/config and transport overrides out of this local runner.
	if runtime.GOOS == "windows" {
		if directory := os.Getenv("ProgramFiles"); directory != "" {
			command.Env = append(command.Env, "ProgramFiles="+directory)
		}
	}
	output := &standaloneComposeBoundedBuffer{remaining: standaloneComposeOutputMax}
	if live != nil {
		tail := &standaloneComposeTailBuffer{limit: 16 << 10}
		command.Stdout = io.MultiWriter(tail, live)
		command.Stderr = command.Stdout
		var runErr error
		if err := command.Run(); err != nil {
			runErr = &standaloneComposeProcessError{output: boundedBasementCoreProcessDiagnostic(tail.Bytes()), cause: err}
		}
		if err := finishFullLocalCompose(ctx, admission, runErr); err != nil {
			return nil, err
		}
		return append([]byte(nil), tail.Bytes()...), nil
	}
	command.Stdout, command.Stderr = output, output
	var runErr error
	if err := command.Run(); err != nil {
		runErr = &standaloneComposeProcessError{
			output: boundedBasementCoreProcessDiagnostic(output.Bytes()), cause: err,
		}
	} else if output.exceeded {
		runErr = &standaloneComposeProcessError{
			output: "output-exceeded", cause: errors.New("bounded process output exceeded"),
		}
	}
	if err := finishFullLocalCompose(ctx, admission, runErr); err != nil {
		return nil, err
	}
	return append([]byte(nil), output.Bytes()...), nil
}

// standaloneComposeTailBuffer keeps the last limit bytes written to it.
type standaloneComposeTailBuffer struct {
	bytes.Buffer
	limit int
}

func (b *standaloneComposeTailBuffer) Write(value []byte) (int, error) {
	_, _ = b.Buffer.Write(value)
	if extra := b.Len() - b.limit; extra > 0 {
		b.Next(extra)
	}
	return len(value), nil
}

type standaloneComposeBoundedBuffer struct {
	bytes.Buffer
	remaining int
	exceeded  bool
}

func (b *standaloneComposeBoundedBuffer) Write(value []byte) (int, error) {
	original := len(value)
	if len(value) > b.remaining {
		value = value[:b.remaining]
		b.exceeded = true
	}
	b.remaining -= len(value)
	_, _ = b.Buffer.Write(value)
	return original, nil
}

type standaloneComposePS struct {
	ID       string `json:"ID"`
	Service  string `json:"Service"`
	Image    string `json:"Image"`
	State    string `json:"State"`
	Health   string `json:"Health"`
	ExitCode int    `json:"ExitCode"`
	Labels   string `json:"Labels"`
	Networks string `json:"Networks"`
}

func parseStandaloneComposeStatuses(raw []byte) (map[string]standaloneComposePS, error) {
	raw = bytes.TrimSpace(raw)
	var values []standaloneComposePS
	if len(raw) == 0 {
		return nil, errors.New("standalone Compose returned no service status")
	}
	if raw[0] == '[' {
		if err := json.Unmarshal(raw, &values); err != nil {
			return nil, errors.New("standalone Compose status is malformed")
		}
	} else {
		for _, line := range bytes.Split(raw, []byte{'\n'}) {
			var value standaloneComposePS
			if err := json.Unmarshal(bytes.TrimSpace(line), &value); err != nil {
				return nil, errors.New("standalone Compose status is malformed")
			}
			values = append(values, value)
		}
	}
	result := make(map[string]standaloneComposePS, len(values))
	for _, value := range values {
		if value.Service == "" {
			return nil, errors.New("standalone Compose status has no service identity")
		}
		if _, duplicate := result[value.Service]; duplicate {
			return nil, errors.New("standalone Compose status duplicates a service")
		}
		result[value.Service] = value
	}
	return result, nil
}

func validateStandaloneComposeRouteReadback(
	status standaloneComposePS,
	route architecturev2renderer.ApplicationDeliveryRouteDescriptor,
	originServed bool,
) error {
	labels := standaloneComposeCSVMap(status.Labels)
	networks := standaloneComposeCSVSet(status.Networks)
	if route.ID == "" {
		for key := range labels {
			if strings.HasPrefix(key, "traefik.http.") ||
				strings.HasPrefix(key, "io.stackkit.route.") ||
				key == "traefik.enable" || key == "traefik.docker.network" {
				return errors.New("unrouted standalone workload gained route labels")
			}
		}
		for _, network := range []string{"stackkit-basement-core", "stackkit-cloud-core", "stackkit-cloud-core-standalone", "stackkit-cloud-core-joined"} {
			if _, exists := networks[network]; exists {
				return errors.New("unrouted standalone workload joined a routing network")
			}
		}
		return nil
	}
	routingNetwork, err := standaloneComposeCoreNetwork(route.CoreModuleRef)
	if err != nil {
		return err
	}
	for key, expected := range standaloneComposeRouteLabels(route, originServed) {
		if labels[key] != expected {
			return fmt.Errorf("standalone Compose route readback differs at label %q", key)
		}
	}
	if _, exists := networks[routingNetwork]; !exists {
		return errors.New("standalone Compose route readback lacks the routing network")
	}
	return nil
}

// standaloneComposeCSVMap parses the comma-joined labels `docker compose ps`
// reports. A label value may itself hold commas (a router's middleware chain,
// "stackkit-access-gate-lan@docker,stackkit-forward-auth@docker"): a field
// without "=" continues the previous value.
func standaloneComposeCSVMap(raw string) map[string]string {
	result := map[string]string{}
	previous := ""
	for _, field := range strings.Split(raw, ",") {
		key, value, found := strings.Cut(strings.TrimSpace(field), "=")
		switch {
		case found && key != "":
			result[key], previous = value, key
		case !found && previous != "" && key != "":
			result[previous] += "," + key
		}
	}
	return result
}

func standaloneComposeCSVSet(raw string) map[string]struct{} {
	result := map[string]struct{}{}
	for _, field := range strings.Split(raw, ",") {
		if value := strings.TrimSpace(field); value != "" {
			result[value] = struct{}{}
		}
	}
	return result
}

func standaloneComposeContainerIdentities(
	components []architecturev2renderer.ApplicationDeliveryComponentDescriptor,
	statuses map[string]standaloneComposePS,
	requireIDs bool,
) (map[string]string, error) {
	if missing := standaloneComposeMissingComponents(components, statuses); missing != "" {
		return nil, fmt.Errorf("standalone Compose components %s have no container in the project", missing)
	}
	if len(statuses) != len(components) {
		return nil, errors.New("standalone Compose service set differs from the authorized component graph")
	}
	identities := make(map[string]string, len(components))
	seenComponents := make(map[string]struct{}, len(components))
	seenIDs := make(map[string]string, len(components))
	for _, component := range components {
		if _, duplicate := seenComponents[component.ID]; duplicate {
			return nil, fmt.Errorf("standalone Compose component %q occurs more than once in the authorized graph", component.ID)
		}
		seenComponents[component.ID] = struct{}{}
		status, exists := statuses[component.ID]
		if !exists || status.Image != composeComponentImage(component) {
			return nil, fmt.Errorf("standalone Compose component %q differs from its pinned image", component.ID)
		}
		if requireIDs && strings.TrimSpace(status.ID) == "" {
			return nil, fmt.Errorf("standalone Compose component %q has no exact container identity", component.ID)
		}
		if status.ID != "" {
			if previous, duplicate := seenIDs[status.ID]; duplicate {
				return nil, fmt.Errorf("standalone Compose components %q and %q share a container identity", previous, component.ID)
			}
			seenIDs[status.ID] = component.ID
		}
		identities[component.ID] = status.ID
	}
	return identities, nil
}

func observeStandaloneComposeComponents(
	components []architecturev2renderer.ApplicationDeliveryComponentDescriptor,
	statuses map[string]standaloneComposePS,
) ([]SelectedPaaSComponentObservation, error) {
	return observeStandaloneComposeComponentsWithIdentity(components, statuses, false)
}

func observeStandaloneComposeComponentsWithIdentity(
	components []architecturev2renderer.ApplicationDeliveryComponentDescriptor,
	statuses map[string]standaloneComposePS,
	requireIDs bool,
) ([]SelectedPaaSComponentObservation, error) {
	if _, err := standaloneComposeContainerIdentities(components, statuses, requireIDs); err != nil {
		return nil, err
	}
	result := make([]SelectedPaaSComponentObservation, len(components))
	var starting *standaloneComposeStartingError
	for index, component := range components {
		status, exists := statuses[component.ID]
		if !exists {
			return nil, fmt.Errorf("standalone Compose component %q is absent from status readback", component.ID)
		}
		observation := SelectedPaaSComponentObservation{ID: component.ID, ImageDigest: component.ImageDigest}
		if component.Lifecycle == "one-shot" {
			if status.State != "exited" || status.ExitCode != 0 {
				if component.HealthFailure != "degraded" {
					return nil, fmt.Errorf("standalone Compose one-shot component %q did not complete", component.ID)
				}
				observation.Status, observation.Health = "degraded", standaloneComposeObservedHealth(status)
				observation.Reason = standaloneComposeDegradedReason(status)
				result[index] = observation
				continue
			}
			observation.Status, observation.Health = "completed", "completed"
		} else {
			if status.State != "running" {
				if component.HealthFailure != "degraded" {
					return nil, fmt.Errorf("standalone Compose daemon component %q is not healthy", component.ID)
				}
				observation.Status, observation.Health = "degraded", standaloneComposeObservedHealth(status)
				observation.Reason = standaloneComposeDegradedReason(status)
				result[index] = observation
				continue
			}
			if len(component.HealthCommand) > 0 {
				if status.Health != "healthy" {
					if component.HealthFailure != "degraded" {
						if status.Health == "starting" {
							starting = &standaloneComposeStartingError{component: component.ID}
							continue
						}
						return nil, fmt.Errorf("standalone Compose daemon component %q is not healthy", component.ID)
					}
					observation.Status, observation.Health = "degraded", standaloneComposeObservedHealth(status)
					observation.Reason = standaloneComposeDegradedReason(status)
					result[index] = observation
					continue
				}
			} else if status.Health != "" && status.Health != "healthy" {
				if component.HealthFailure != "degraded" {
					if status.Health == "starting" {
						starting = &standaloneComposeStartingError{component: component.ID}
						continue
					}
					return nil, fmt.Errorf("standalone Compose daemon component %q is not healthy", component.ID)
				}
				observation.Status, observation.Health = "degraded", standaloneComposeObservedHealth(status)
				observation.Reason = standaloneComposeDegradedReason(status)
				result[index] = observation
				continue
			}
			observation.Status, observation.Health = "running", "healthy"
		}
		result[index] = observation
	}
	if starting != nil {
		return nil, starting
	}
	sort.Slice(result, func(i, j int) bool { return result[i].ID < result[j].ID })
	return result, nil
}

func standaloneComposeObservedHealth(status standaloneComposePS) string {
	if status.Health != "" {
		return status.Health
	}
	return "unavailable"
}

func standaloneComposeDegradedReason(status standaloneComposePS) string {
	if status.State != "running" {
		return "container-state-" + normalizedComposeDiagnostic(status.State)
	}
	return "container-health-" + normalizedComposeDiagnostic(standaloneComposeObservedHealth(status))
}

func normalizedComposeDiagnostic(value string) string {
	switch value {
	case "created", "exited", "paused", "restarting", "running", "starting", "unhealthy", "unavailable":
		return value
	default:
		return "unknown"
	}
}

func standaloneComposeLoopbackAddress(raw []byte) (string, error) {
	value := strings.TrimSpace(string(raw))
	host, port, err := net.SplitHostPort(value)
	if err != nil || (host != "127.0.0.1" && host != "::1") {
		return "", errors.New("standalone Compose route is not bound to loopback")
	}
	if _, err := strconv.ParseUint(port, 10, 16); err != nil {
		return "", errors.New("standalone Compose route has an invalid loopback port")
	}
	return net.JoinHostPort(host, port), nil
}

type osStandaloneComposeHTTPProber struct{}

// standaloneComposeProbeHeader makes the probe of Home Assistant ask as the
// router does for a person's browser. Home Assistant answers a direct request
// also when it no longer trusts the router and refuses everyone who comes
// through it. The router itself cannot be asked: without a session the Access
// Gate answers in Home Assistant's place. The address is one nobody has.
func standaloneComposeProbeHeader(moduleRef string) http.Header {
	if moduleRef != homeAssistantWorkloadModuleRef {
		return nil
	}
	return http.Header{"X-Forwarded-For": {"192.0.2.1"}}
}

func (osStandaloneComposeHTTPProber) Probe(ctx context.Context, target string, header http.Header) (int, error) {
	transport := &http.Transport{Proxy: nil}
	defer transport.CloseIdleConnections()
	client := &http.Client{
		Timeout:   10 * time.Second,
		Transport: transport,
		CheckRedirect: func(_ *http.Request, _ []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
	if err != nil {
		return 0, err
	}
	for name, values := range header {
		request.Header[name] = values
	}
	response, err := client.Do(request)
	if err != nil {
		return 0, err
	}
	defer func() { _ = response.Body.Close() }()
	return response.StatusCode, nil
}

func standaloneComposeComponent(
	components []architecturev2renderer.ApplicationDeliveryComponentDescriptor,
	id string,
) (architecturev2renderer.ApplicationDeliveryComponentDescriptor, bool) {
	for _, component := range components {
		if component.ID == id {
			return component, true
		}
	}
	return architecturev2renderer.ApplicationDeliveryComponentDescriptor{}, false
}

var _ NativeWorkloadComposeOperations = (*osStandaloneComposeWorkloadOperations)(nil)

// originServes reports whether a certificate the router already holds serves
// a TLS route's host, so the route names no ACME resolver: an installed origin
// certificate, or on a Home core the serving public-names certificate of a
// public identity origin, which a step-ca leaf ordered for the exact host
// would otherwise shadow whenever the router's Docker provider loads first.
func (o *osStandaloneComposeWorkloadOperations) originServes(route architecturev2renderer.ApplicationDeliveryRouteDescriptor) bool {
	// A joined Cloud core serves its routes with ACME only; it never holds
	// an origin certificate (Modern design §6.2).
	if o.preview || !route.TLSRequired || route.Host == "" || route.CoreModuleRef == cloudJoinedCoreModuleRef {
		return false
	}
	return originca.Covers(o.workspaceRoot, route.Host) ||
		standaloneComposeHomeCore(route.CoreModuleRef) && localevidence.PublicRouterCertificateCovers(o.workspaceRoot, route.Host)
}
