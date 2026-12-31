package nativehost

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/kombifyio/stackkits/contracts/runtimeexecutor"
	"github.com/kombifyio/stackkits/internal/architecturev2renderer"
	"github.com/kombifyio/stackkits/internal/confinedfs"
	"github.com/kombifyio/stackkits/internal/generationartifact"
)

// ApplicationSetupAdapter is the executable setup access owned by one exact
// runtime adapter implementation. Adding a catalog capability does not create
// a transport: a provider adapter must also register an implementation here.
type ApplicationSetupAdapter interface {
	SupportsNativeAction(action string) bool
	WithHTTP(context.Context, string, SelectedPaaSWorkloadDeployment, func(*http.Client, string) error) error
}

type applicationSetupAdapterRegistration struct {
	matches func(runtimeexecutor.RuntimeAdapterBinding) bool
	adapter ApplicationSetupAdapter
}

var applicationSetupAdapterRegistrations = []applicationSetupAdapterRegistration{
	{
		matches: func(binding runtimeexecutor.RuntimeAdapterBinding) bool {
			return binding.ID == standaloneComposeAdapterRef &&
				binding.ProviderRef == "stackkits-standalone-compose" &&
				binding.ModuleRef == standaloneComposeModuleRef
		},
		adapter: standaloneComposeApplicationSetupAdapter{},
	},
	{
		matches: func(binding runtimeexecutor.RuntimeAdapterBinding) bool {
			return binding.ID == "coolify" && binding.ProviderRef == "stackkits-coolify" &&
				binding.ModuleRef == "stackkits-coolify-runtime"
		},
		adapter: coolifyApplicationSetupAdapter{},
	},
}

// ResolveApplicationSetupAdapter admits an executable setup transport from
// the exact verified runtime adapter binding and its catalog capability.
// Unknown provider adapters remain refused even if they declare the same
// capability; they need their own executable transport registration.
func ResolveApplicationSetupAdapter(binding runtimeexecutor.RuntimeAdapterBinding, capabilities []string) (ApplicationSetupAdapter, error) {
	if !slices.Contains(capabilities, generationartifact.ApplicationSetupLocalAPICapability) {
		return nil, fmt.Errorf("runtime adapter does not declare %q", generationartifact.ApplicationSetupLocalAPICapability)
	}
	if strings.TrimSpace(binding.ID) == "" || strings.TrimSpace(binding.ProviderRef) == "" ||
		strings.TrimSpace(binding.ProviderVersion) == "" || !validCoreHostBootstrapDigest(binding.ProviderContractHash) ||
		strings.TrimSpace(binding.ModuleRef) == "" || strings.TrimSpace(binding.ModuleVersion) == "" ||
		!validCoreHostBootstrapDigest(binding.ModuleContractHash) {
		return nil, errors.New("application setup runtime adapter binding is incomplete")
	}
	for _, registration := range applicationSetupAdapterRegistrations {
		if registration.matches(binding) {
			return registration.adapter, nil
		}
	}
	return nil, errors.New("runtime adapter has no executable application setup transport")
}

type standaloneComposeApplicationSetupAdapter struct{}

func (standaloneComposeApplicationSetupAdapter) SupportsNativeAction(action string) bool {
	return strings.TrimSpace(action) != ""
}

func (standaloneComposeApplicationSetupAdapter) WithHTTP(
	ctx context.Context,
	workspace string,
	deployment SelectedPaaSWorkloadDeployment,
	run func(*http.Client, string) error,
) error {
	return WithStandaloneComposeHTTP(ctx, workspace, deployment, run)
}

// WithStandaloneComposeHTTP extends the existing application adapter with a
// bounded local API session. The caller supplies its already admitted
// deployment, never a URL. Every request rechecks the same Compose container,
// image, persisted configuration, and loopback binding before sending secrets.
func WithStandaloneComposeHTTP(ctx context.Context, workspace string, deployment SelectedPaaSWorkloadDeployment, run func(*http.Client, string) error) error {
	operations, err := NewOSStandaloneComposeWorkloadOperations(workspace)
	if err != nil {
		return err
	}
	o := operations.(*osStandaloneComposeWorkloadOperations)
	return o.withHTTP(ctx, deployment, run)
}

// WithStandaloneComposeReadOnlyHTTP admits the same local endpoint using only
// retained identity custody. Reconciliation must never register clients or
// repair configuration as a side effect of observing an existing credential.
func WithStandaloneComposeReadOnlyHTTP(ctx context.Context, workspace string, deployment SelectedPaaSWorkloadDeployment, run func(*http.Client, string) error) error {
	operations, err := NewOSStandaloneComposeWorkloadOperations(workspace)
	if err != nil {
		return err
	}
	o := operations.(*osStandaloneComposeWorkloadOperations)
	o.runner = newStandaloneComposeEngineReader(o.runner)
	return o.withHTTPIdentityMutation(ctx, deployment, run, false)
}

// ObserveStandaloneComposeContainerCustody reads the exact Compose container
// identity for every component in an already admitted deployment. It checks
// the owner-controlled Compose files before and after the daemon readback, and
// accepts stopped and one-shot containers because this is an identity check,
// not a health observation.
func ObserveStandaloneComposeContainerCustody(
	ctx context.Context,
	workspace string,
	deployment SelectedPaaSWorkloadDeployment,
) (map[string]string, error) {
	operations, err := NewOSStandaloneComposeWorkloadOperations(workspace)
	if err != nil {
		return nil, err
	}
	o, ok := operations.(*osStandaloneComposeWorkloadOperations)
	if !ok {
		return nil, errors.New("standalone Compose operations have an unexpected implementation")
	}
	return o.observeContainerCustody(ctx, deployment)
}

// ObserveHistoricalStandaloneComposeContainerCustody identifies the containers
// of a workload an earlier release rendered. This release renders the same
// signed bundle differently or no longer renders it at all, so nothing is
// rendered here: the release that wrote the project files has verified them
// live before an upgrade asks. The component set and the image pins still have
// to match the signed bundle.
func ObserveHistoricalStandaloneComposeContainerCustody(
	ctx context.Context,
	workspace string,
	deployment SelectedPaaSWorkloadDeployment,
) (map[string]string, error) {
	bundle, statuses, err := historicalStandaloneComposeStatuses(ctx, workspace, deployment)
	if err != nil {
		return nil, err
	}
	return standaloneComposeContainerIdentities(bundle.Components, statuses, true)
}

// VerifyHistoricalStandaloneComposeWorkload requires that every component of
// the signed bundle runs from its pinned image and passes its health check. It
// reads the containers only and makes no claim about the application's route.
func VerifyHistoricalStandaloneComposeWorkload(ctx context.Context, workspace string, deployment SelectedPaaSWorkloadDeployment) error {
	bundle, statuses, err := historicalStandaloneComposeStatuses(ctx, workspace, deployment)
	if err != nil {
		return err
	}
	_, err = observeStandaloneComposeComponentsWithIdentity(bundle.Components, statuses, true)
	return err
}

func historicalStandaloneComposeStatuses(
	ctx context.Context,
	workspace string,
	deployment SelectedPaaSWorkloadDeployment,
) (architecturev2renderer.ApplicationDeliveryBundleDescriptor, map[string]standaloneComposePS, error) {
	fail := func(err error) (architecturev2renderer.ApplicationDeliveryBundleDescriptor, map[string]standaloneComposePS, error) {
		return architecturev2renderer.ApplicationDeliveryBundleDescriptor{}, nil, err
	}
	operations, err := NewOSStandaloneComposeWorkloadOperations(workspace)
	if err != nil {
		return fail(err)
	}
	o, ok := operations.(*osStandaloneComposeWorkloadOperations)
	if !ok {
		return fail(errors.New("standalone Compose operations have an unexpected implementation"))
	}
	if deployment.RuntimeAdapter.ID != standaloneComposeAdapterRef || deployment.RuntimeAdapter.ModuleRef != standaloneComposeModuleRef {
		return fail(errors.New("deployment is not bound to the selected workload adapter"))
	}
	bundle, err := architecturev2renderer.ParseApplicationDeliveryWorkloadBundle(deployment.Bundle)
	if err != nil {
		return fail(fmt.Errorf("validate standalone workload bundle: %w", err))
	}
	if bundle.WorkloadRef != deployment.WorkloadRef || bundle.ModuleRef != deployment.ModuleRef ||
		bundle.SiteRef != deployment.SiteRef || bundle.NodeRef != deployment.NodeRef {
		return fail(errors.New("standalone workload bundle differs from the authorized deployment"))
	}
	name := standaloneComposeProjectName(bundle)
	project := standaloneComposeProject{
		name: name, directory: standaloneComposeProjectDirectory(o.workspaceRoot, name), bundle: bundle,
	}
	if err := requirePlainStandaloneComposeFiles(project.directory); err != nil {
		return fail(err)
	}
	raw, err := o.runner.Run(ctx, standaloneComposeArgs(project, "ps"), project.directory)
	if err != nil {
		return fail(fmt.Errorf("standalone Docker Compose custody observation failed: %w", err))
	}
	statuses, err := parseStandaloneComposeStatuses(raw)
	if err != nil {
		return fail(err)
	}
	return bundle, statuses, nil
}

func requirePlainStandaloneComposeFiles(directory string) error {
	root, err := confinedfs.Open(directory)
	if err != nil {
		return err
	}
	defer func() { _ = root.Close() }()
	transaction, err := root.BeginTransaction()
	if err != nil {
		return err
	}
	defer func() { _ = transaction.Close() }()
	for _, name := range []string{"compose.yaml", ".env"} {
		raw, info, err := transaction.ReadStable(name)
		clear(raw)
		if err != nil || info == nil || !info.Mode().IsRegular() {
			return errors.New("standalone Compose runtime custody is unavailable")
		}
	}
	return nil
}

func (o *osStandaloneComposeWorkloadOperations) observeContainerCustody(
	ctx context.Context,
	deployment SelectedPaaSWorkloadDeployment,
) (map[string]string, error) {
	// Inspection uses existing signed custody. In particular, backup repeats
	// this while identity services may be stopped; it must not register clients,
	// rotate secrets, or reconcile IdP policy as a side effect of readback.
	project, err := o.prepareWithIdentityMutation(ctx, deployment, false)
	if err != nil {
		return nil, err
	}
	if err := o.verifyPersisted(project); err != nil {
		return nil, err
	}
	raw, err := o.runner.Run(ctx, standaloneComposeArgs(project, "ps"), project.directory)
	if err != nil {
		return nil, fmt.Errorf("standalone Docker Compose custody observation failed: %w", err)
	}
	statuses, err := parseStandaloneComposeStatuses(raw)
	if err != nil {
		return nil, err
	}
	if err := o.verifyPersisted(project); err != nil {
		return nil, err
	}
	return standaloneComposeContainerIdentities(project.bundle.Components, statuses, true)
}

func (o *osStandaloneComposeWorkloadOperations) withHTTP(ctx context.Context, deployment SelectedPaaSWorkloadDeployment, run func(*http.Client, string) error) error {
	return o.withHTTPIdentityMutation(ctx, deployment, run, true)
}

func (o *osStandaloneComposeWorkloadOperations) withHTTPIdentityMutation(ctx context.Context, deployment SelectedPaaSWorkloadDeployment, run func(*http.Client, string) error, ensureIdentity bool) error {
	return o.withRuntimeProjectHTTP(ctx, deployment, run, ensureIdentity, "")
}

// withRuntimeProjectHTTP admits the same endpoint for a workload its platform
// manager runs under another physical Compose project (Coolify's service
// UUID). The caller has verified that manager's signed custody; "" keeps the
// node project.
func (o *osStandaloneComposeWorkloadOperations) withRuntimeProjectHTTP(ctx context.Context, deployment SelectedPaaSWorkloadDeployment, run func(*http.Client, string) error, ensureIdentity bool, runtimeProject string) error {
	if run == nil {
		return errors.New("application setup requires a bounded API action")
	}
	project, err := o.prepareWithIdentityMutation(ctx, deployment, ensureIdentity)
	if err != nil {
		return err
	}
	if runtimeProject != "" {
		project.runtimeProject = runtimeProject
	}
	inspect := func(ctx context.Context) (string, string, error) {
		entry, err := o.admitEntryContainer(ctx, project)
		if err != nil {
			return "", "", err
		}
		var port []byte
		args := standaloneComposeArgs(project, "port")
		if engine, direct := o.runner.(standaloneComposeEngineReader); direct {
			port, err = engine.port(ctx, entry.ID, args[len(args)-1])
		} else {
			port, err = o.runner.Run(ctx, args, project.directory)
		}
		if err != nil {
			return "", "", err
		}
		address, err := standaloneComposeLoopbackAddress(port)
		return entry.ID, address, err
	}
	identity, address, err := inspect(ctx)
	if err != nil {
		return fmt.Errorf("admit application setup endpoint: %w", err)
	}
	transport := &http.Transport{Proxy: nil}
	defer transport.CloseIdleConnections()
	client := &http.Client{
		Timeout: 20 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return errors.New("application setup refuses HTTP redirects")
		},
		Transport: setupRoundTripper(func(request *http.Request) (*http.Response, error) {
			if request.URL.Scheme != "http" || request.URL.Host != address || request.URL.User != nil {
				return nil, errors.New("application setup request left its admitted loopback endpoint")
			}
			currentID, currentAddress, err := inspect(request.Context())
			if err != nil {
				return nil, err
			}
			if currentID != identity || currentAddress != address {
				return nil, errors.New("application setup container or loopback endpoint changed")
			}
			return transport.RoundTrip(request)
		}),
	}
	if err := run(client, "http://"+address); err != nil {
		return err
	}
	currentID, currentAddress, err := inspect(ctx)
	if err != nil {
		return err
	}
	if currentID != identity || currentAddress != address {
		return errors.New("application setup target changed before result verification")
	}
	return nil
}

// ErrApplicationNotRunning says that the containers were read and one of the
// application's services is stopped, unhealthy, still starting or gone. Every
// other failure says nothing about the application.
var ErrApplicationNotRunning = errors.New("the application is not running")

func standaloneComposeStopped(components []architecturev2renderer.ApplicationDeliveryComponentDescriptor, statuses map[string]standaloneComposePS) bool {
	return slices.ContainsFunc(components, func(component architecturev2renderer.ApplicationDeliveryComponentDescriptor) bool {
		status, exists := statuses[component.ID]
		return component.Lifecycle != "one-shot" && component.HealthFailure != "degraded" &&
			(!exists || status.State != "running" || status.Health != "" && status.Health != "healthy")
	})
}

// admitEntryContainer returns the running entry container of the project, after
// its persisted files, pinned images, health and route, which includes the
// core network, have been verified.
func (o *osStandaloneComposeWorkloadOperations) admitEntryContainer(ctx context.Context, project standaloneComposeProject) (standaloneComposePS, error) {
	if err := o.verifyPersisted(project); err != nil {
		return standaloneComposePS{}, err
	}
	raw, err := o.runner.Run(ctx, standaloneComposeArgs(project, "ps"), project.directory)
	if err != nil {
		return standaloneComposePS{}, err
	}
	statuses, err := parseStandaloneComposeStatuses(raw)
	if err != nil {
		return standaloneComposePS{}, err
	}
	if _, err := observeStandaloneComposeComponentsWithIdentity(project.bundle.Components, statuses, true); err != nil {
		if standaloneComposeStopped(project.bundle.Components, statuses) {
			err = fmt.Errorf("%w: %w", ErrApplicationNotRunning, err)
		}
		return standaloneComposePS{}, err
	}
	entry := statuses[project.bundle.EntryComponent]
	if entry.ID == "" {
		return standaloneComposePS{}, errors.New("application setup requires an exact live container identity")
	}
	if err := validateStandaloneComposeRouteReadback(entry, project.bundle.Route, o.originServes(project.bundle.Route)); err != nil {
		return standaloneComposePS{}, err
	}
	return entry, nil
}

type setupRoundTripper func(*http.Request) (*http.Response, error)

func (r setupRoundTripper) RoundTrip(request *http.Request) (*http.Response, error) {
	return r(request)
}

// ApplicationCoreAddress is where the core's own services reach the entry
// component of a routed workload: its container name on the core network. The
// node's own Compose project fixes that name. Under Coolify it is the name of
// the verified running container of this node's signed service.
func ApplicationCoreAddress(ctx context.Context, workspace string, deployment SelectedPaaSWorkloadDeployment) (string, error) {
	switch deployment.RuntimeAdapter.ID {
	case standaloneComposeAdapterRef:
		bundle, err := architecturev2renderer.ParseApplicationDeliveryWorkloadBundle(deployment.Bundle)
		if err != nil {
			return "", fmt.Errorf("validate standalone workload bundle: %w", err)
		}
		return fmt.Sprintf("http://%s-%s-1:%d", standaloneComposeProjectName(bundle), bundle.EntryComponent, bundle.Route.TargetPort), nil
	case coolifyAdapterRef:
		operations, err := NewOSCoolifyWorkloadOperations(workspace)
		if err != nil {
			return "", err
		}
		return operations.(*osCoolifyWorkloadOperations).coreAddress(ctx, deployment)
	default:
		return "", errors.New("this workload manager gives the application no fixed address on the core network")
	}
}

// WithApplicationReadOnlyHTTP admits the workload's local endpoint under its
// own manager, with retained identity custody only.
func WithApplicationReadOnlyHTTP(ctx context.Context, workspace string, deployment SelectedPaaSWorkloadDeployment, run func(*http.Client, string) error) error {
	if deployment.RuntimeAdapter.ID == coolifyAdapterRef {
		return withCoolifyHTTP(ctx, workspace, deployment, run, false)
	}
	return WithStandaloneComposeReadOnlyHTTP(ctx, workspace, deployment, run)
}
