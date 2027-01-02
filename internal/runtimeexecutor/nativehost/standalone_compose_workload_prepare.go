package nativehost

import (
	"context"
	"errors"
	"fmt"
	"github.com/kombifyio/stackkits/internal/architecturev2renderer"
	"github.com/kombifyio/stackkits/internal/generationartifact"
	"github.com/kombifyio/stackkits/internal/imagepreparation"
	"github.com/kombifyio/stackkits/internal/localevidence"
	"github.com/kombifyio/stackkits/internal/ownappfirewall"
	"github.com/kombifyio/stackkits/internal/runtimeprofile"
	"path/filepath"
	"strings"
)

type standaloneComposeProject struct {
	activation *localevidence.IssuedSecretSlot
	firewall   *ownappfirewall.Guard
	unitRef    string
	name       string
	// The selected manager's physical Compose identity; the canonical node
	// project and persisted recipe remain StackKits-owned.
	runtimeProject string
	directory      string
	compose        []byte
	// earlierCompose are the files earlier releases wrote for the same own
	// application; verifyPersisted replaces them.
	earlierCompose [][]byte
	environment    []byte
	configFiles    map[string][]byte
	bundle         architecturev2renderer.ApplicationDeliveryBundleDescriptor
	entry          architecturev2renderer.ApplicationDeliveryComponentDescriptor
}

func (o *osStandaloneComposeWorkloadOperations) prepare(
	ctx context.Context,
	deployment SelectedPaaSWorkloadDeployment,
) (standaloneComposeProject, error) {
	return o.prepareWithOptions(ctx, deployment, composePreparation{ensureIdentity: true, includePullCustody: true})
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
	return o.prepareWithOptions(ctx, deployment, composePreparation{ensureIdentity: ensureIdentity})
}

type composePreparation struct {
	ensureIdentity     bool
	includePullCustody bool
	// Only the manager preparing an Apply can select an issued replacement.
	activateIssued bool
	// A repeated removal can outlive the listener credential it revoked.
	removing bool
}

func (o *osStandaloneComposeWorkloadOperations) prepareWithOptions(
	ctx context.Context,
	deployment SelectedPaaSWorkloadDeployment,
	options composePreparation,
) (standaloneComposeProject, error) {
	ensureIdentity, includePullCustody := options.ensureIdentity, options.includePullCustody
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
	}
	// The Coolify provider uses retained identity but persists this recipe
	// before activating it. Read-only inspection sets neither option.
	if ensureIdentity || options.activateIssued {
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
		// Stalwart 1.x cannot open a store created before 1.0. Refuse the major
		// before any container change so the running 0.16 runtime stays put.
		if err := o.requireStalwartApplySafety(ctx, bundle); err != nil {
			return standaloneComposeProject{}, err
		}
		// A selected earlier release starts only on data the scoped release
		// rollback restored to its own checkpoint.
		if err := o.requireApplicationReleaseTransition(ctx, bundle); err != nil {
			return standaloneComposeProject{}, err
		}
	}
	// After every hold on existing data, before anything is written.
	library, err := o.libraryFolder(ctx, bundle, options)
	if err != nil {
		return standaloneComposeProject{}, err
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
	facts := standaloneComposeHostFacts{dockerRoot: dockerRoot, libraryFolder: library}
	if options.activateIssued && !o.preview && generationartifact.ImmichAddOnUsesIssuedCredential(bundle.ModuleRef) {
		slot, err := ImmichAddOnCredential(o.workspaceRoot, deployment)
		if err != nil {
			return standaloneComposeProject{}, err
		}
		if slot.Pending() {
			facts.activation = &slot
		}
	}
	// Setup and removal can ensure an identity too. They do not replace
	// the running container's authorization header.
	if facts.notify, err = o.resolveHomeAssistantNotify(ctx, bundle, options); err != nil {
		return standaloneComposeProject{}, err
	}
	if facts.applicationPassword, err = resolveApplicationPassword(o.workspaceRoot, bundle, ensureIdentity); err != nil {
		return standaloneComposeProject{}, err
	}
	compose, environment, configFiles, err := o.renderWithHostFacts(bundle, facts)
	if err != nil {
		return standaloneComposeProject{}, err
	}
	var earlierCompose [][]byte
	if bundle.OwnApplication {
		if earlierCompose, err = o.renderEarlierOwnApplication(bundle); err != nil {
			return standaloneComposeProject{}, err
		}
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
	bindLibraryFolder(&bundle, library)
	name := standaloneComposeProjectName(bundle)
	directory := standaloneComposeProjectDirectory(o.workspaceRoot, name)
	return standaloneComposeProject{
		activation: facts.activation,
		unitRef:    deployment.UnitRef,
		name:       name, directory: directory, compose: compose, earlierCompose: earlierCompose, environment: environment,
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
	standaloneComposeResourceBounds = architecturev2renderer.WorkloadComposeResourceBounds
	standaloneComposeLogging        = architecturev2renderer.WorkloadComposeLogging
	standaloneComposeNetwork        = architecturev2renderer.WorkloadComposeNetwork
)
