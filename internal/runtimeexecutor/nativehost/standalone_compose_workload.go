package nativehost

import (
	"context"
	"errors"
	"fmt"
	"github.com/kombifyio/stackkits/internal/architecturev2renderer"
	"github.com/kombifyio/stackkits/internal/localowner"
	"github.com/kombifyio/stackkits/internal/ownappfirewall"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"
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
	releases           ApplicationReleaseAuthority
	ownFirewallReceipt *ownappfirewall.Receipt
	ownFirewallRuleset string
	ownFirewallFactory func(context.Context, string, bool, ...ownappfirewall.AllowTarget) (*ownappfirewall.Guard, error)
	workspaceRoot      string
	preview            bool
	trial              *ownTrial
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
	return NewOSStandaloneComposeWorkloadOperationsForApply(workspaceRoot, ApplicationReleaseAuthority{})
}

// NewOSStandaloneComposeWorkloadOperationsForApply binds an upgrade verifier
// to the actual Apply executor. Other clients cannot approve a migration.
func NewOSStandaloneComposeWorkloadOperationsForApply(workspaceRoot string, releases ApplicationReleaseAuthority) (NativeWorkloadComposeOperations, error) {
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
		releases:      releases,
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
	project, err := o.prepareWithOptions(ctx, deployment, composePreparation{
		ensureIdentity: true, includePullCustody: true, activateIssued: true,
	})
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
		if project.bundle.OwnApplicationProject {
			if guard.Policy, err = guard.Policy.WithMembers(ownApplicationServiceNames(project.bundle)); err != nil {
				return NativeWorkloadCompose{}, err
			}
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
	} else if project.bundle.OwnApplication {
		// Create stopped here too: Docker names the bridge, and no image code
		// runs before the host is closed to it.
		if _, err = o.runner.Run(ctx, standaloneComposeArgs(project, "create"), project.directory); err != nil {
			return NativeWorkloadCompose{}, err
		}
		n, err := o.inspectOwnNetwork(ctx, ownApplicationNetworkName(project.bundle.WorkloadRef, project.bundle.NodeRef))
		if err != nil {
			return NativeWorkloadCompose{}, err
		}
		if !n.Internal {
			return NativeWorkloadCompose{}, errors.New("own application network is not internal")
		}
		if err = protectHostFrom(ctx, n); err != nil {
			return NativeWorkloadCompose{}, err
		}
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
