package commands

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/kombifyio/stackkits/internal/applicationrelease"
	"github.com/kombifyio/stackkits/internal/architecturev2"
	"github.com/kombifyio/stackkits/internal/architecturev2renderer"
	"github.com/kombifyio/stackkits/internal/config"
	"github.com/kombifyio/stackkits/internal/docker"
	"github.com/kombifyio/stackkits/internal/generationartifact"
	"github.com/kombifyio/stackkits/internal/runtimeexecutor/nativehost"
	"github.com/kombifyio/stackkits/internal/runtimeexecutor/opentofu"
	"github.com/kombifyio/stackkits/internal/upgradelifecycle"
)

// The retained copy, Apply and verification need time once the application is
// stopped. With less of it left the change is refused while the application
// still runs. Preparing the target measures the server: on a lab home the rest
// took 3 to 4 minutes after a preparation of 20 to 30 seconds.
const (
	applicationReleaseStopReserve = 8 * time.Minute
	applicationReleaseStopFactor  = 8
)

const (
	updateRefusedTime            = "time_too_short"
	applicationReleaseRepeatHint = "start the same update again"
)

// preparedGeneration is one StackSpec taken through everything `stackkit
// generate` can refuse: inventory, resolution, readiness and rendering. It
// changed nothing in the workspace yet. A release change prepares its target
// while the application still runs and installs the same result once the data
// is retained.
type preparedGeneration struct {
	gate          architectureV2ExecutionGate
	authority     architectureV2ExecutionAuthority
	current       architecturev2.CurrentResolution
	canonical     []byte
	plan          generationartifact.VerifiedPlan
	rendered      architecturev2renderer.RenderResult
	inventory     []byte
	inventoryPath string
}

func prepareApplicationGeneration(ctx context.Context, wd string, spec []byte) (*preparedGeneration, error) {
	gate := newArchitectureV2ExecutionGate()
	options := architectureV2ExecutionCLIOptions{context: ctx, requireAppliedTarget: true}
	inventory, inventoryPath, err := locateArchitectureV2Inventory(wd, options.inventoryPath)
	if err != nil {
		return nil, err
	}
	inventory, persistPath, err := attestLocalInventoryFacts(ctx, wd, spec, inventory, inventoryPath, options, observeLocalInventory)
	if err != nil {
		return nil, err
	}
	authority, err := gate.openV2Authority(wd, architectureV2Generate, options)
	if err != nil {
		return nil, err
	}
	current, err := authority.ResolveCurrent(architecturev2.ResolveInput{StackSpec: spec, Inventory: inventory})
	if err != nil {
		return nil, err
	}
	resolved, err := current.Result()
	if err != nil {
		return nil, err
	}
	plan, err := authority.VerifyCanonicalPlan(resolved.CanonicalPlan)
	if err != nil {
		return nil, err
	}
	target, err := upgradelifecycle.GenerationTargetForPlan(plan)
	if err != nil {
		return nil, err
	}
	if err := opentofu.RequireAppliedGenerationTarget(target); err != nil {
		return nil, err
	}
	if err := plan.VerifyCompatibility(gate.versions); err != nil {
		return nil, err
	}
	for _, phase := range []generationartifact.ExecutionPhase{generationartifact.ExecutionPhaseGeneration, generationartifact.ExecutionPhaseApply} {
		if err := plan.RequireReady(phase); err != nil {
			return nil, err
		}
	}
	registry, err := gate.newRegistry()
	if err != nil {
		return nil, err
	}
	rendered, err := architecturev2renderer.RenderVerifiedPlan(ctx, plan, registry)
	if err != nil {
		return nil, err
	}
	if _, err := architecturev2renderer.ValidateManagedOutput(plan, rendered); err != nil {
		return nil, err
	}
	return &preparedGeneration{
		gate: gate, authority: authority, current: current, canonical: resolved.CanonicalPlan, plan: plan,
		rendered: rendered, inventory: inventory, inventoryPath: persistPath,
	}, nil
}

// prepareForwardRelease does everything that can refuse a release change while
// the application still runs: it resolves, renders and checks the target and
// downloads its images. Only the retained copy, Apply and verification are left
// for the time the application is stopped.
func prepareForwardRelease(ctx context.Context, wd string, record applicationrelease.Record) (*preparedGeneration, error) {
	started := time.Now()
	prepared, err := prepareApplicationGeneration(ctx, wd, record.TargetSpec)
	reserve := max(applicationReleaseStopReserve, applicationReleaseStopFactor*time.Since(started))
	if err != nil {
		return nil, refuseUpdate(updateFailedGenerate, "%s %s cannot be generated: %w", record.WorkloadRef, record.TargetRelease, err)
	}
	// A native host installation is applied from the plan, not from a bundle.
	if record.ModuleRef != architecturev2renderer.MarketplaceCoolifyModuleRef {
		components := prepared.applicationComponents(record)
		if err := requireReleaseImage(record, components, record.TargetImage); err != nil {
			return nil, refuseUpdate(updateFailedGenerate, "%w", err)
		}
		if err := pullApplicationReleaseImages(ctx, wd, record, components); err != nil {
			return nil, refuseUpdate(updateRefusedDatabaseImage, "%w", err)
		}
	}
	if deadline, bounded := ctx.Deadline(); bounded && time.Until(deadline) < reserve {
		return nil, refuseUpdate(updateRefusedTime, "finishing %s %s takes about %s on this server at its present load and %s are left, so this command did not stop %s; its images are downloaded, %s when the server is less busy",
			record.WorkloadRef, record.TargetRelease, reserve.Round(time.Minute), time.Until(deadline).Round(time.Minute), record.WorkloadRef, applicationReleaseRepeatHint)
	}
	return prepared, ctx.Err()
}

// prepareActiveGeneration prepares the StackSpec as it stands on disk.
func prepareActiveGeneration(ctx context.Context, wd string) (*preparedGeneration, error) {
	specPath, _, _, err := config.NewLoader(wd).ResolveStackSpecPathForRead(specFile)
	if err != nil {
		return nil, err
	}
	spec, err := os.ReadFile(specPath) // #nosec G304 -- This reads the active StackSpec selected by the local CLI workspace loader.
	if err != nil {
		return nil, err
	}
	return prepareApplicationGeneration(ctx, wd, spec)
}

// applicationComponents are the containers the generated output starts for the
// application of a release change.
func (p *preparedGeneration) applicationComponents(record applicationrelease.Record) []architecturev2renderer.ApplicationDeliveryComponentDescriptor {
	for _, artifact := range p.rendered.Artifacts() {
		if artifact.ModuleID != record.ModuleRef {
			continue
		}
		if bundle, err := architecturev2renderer.ParseApplicationDeliveryWorkloadBundle(artifact.Bytes); err == nil && bundle.WorkloadRef == record.WorkloadRef {
			return bundle.Components
		}
	}
	return nil
}

// requireReleaseImage refuses a generated application that does not start
// exactly the release the change selected.
func requireReleaseImage(record applicationrelease.Record, components []architecturev2renderer.ApplicationDeliveryComponentDescriptor, image applicationrelease.Image) error {
	for _, component := range components {
		if component.ID != record.ReleasedComponent() {
			continue
		}
		if component.ImageRef == image.Ref && component.ImageDigest == image.Digest {
			return nil
		}
		return fmt.Errorf("the generated %s starts %s instead of %s", record.WorkloadRef, component.ImageRef, image.Ref)
	}
	return fmt.Errorf("the generated output has no application bundle for %s", record.WorkloadRef)
}

// pullApplicationReleaseImages downloads what the target application starts and
// this node lacks. The Wiki image needs the pull grant of its own Apply, which
// then downloads it.
func pullApplicationReleaseImages(ctx context.Context, wd string, record applicationrelease.Record, components []architecturev2renderer.ApplicationDeliveryComponentDescriptor) error {
	generated := upgradelifecycle.GeneratedImages{SingleNode: true}
	for _, component := range components {
		generated.Images = append(generated.Images, upgradelifecycle.GeneratedImage{Ref: component.ImageRef, Digest: component.ImageDigest})
	}
	if err := pullReleaseImages(ctx, generated, applicationReleaseRepeatHint); err != nil {
		return err
	}
	project := "stackkit-" + record.WorkloadRef + "-" + record.NodeRef
	granted, cached, err := nativehost.WikiRegistryApplyAuthority(project, filepath.Join(wd, ".stackkit", "runtime", "applications", project))
	if err != nil || granted != "" || cached {
		return nil
	}
	target := publicUpgradeImageRepository(record.TargetImage.Ref) + "@" + record.TargetImage.Digest
	if _, err := queryPublicUpgradeDocker(ctx, docker.NewLocalClient(docker.WithTimeout(publicUpgradeImageQuery)), "image", "inspect", "--format", "{{.Id}}", target); err != nil {
		return errors.Join(fmt.Errorf("the image %s could not be downloaded", record.TargetImage.Ref), ctx.Err())
	}
	return nil
}

// install writes the prepared plan and its artifacts as `stackkit generate`
// does. The active StackSpec already names the prepared one.
func (p *preparedGeneration) install(ctx context.Context, wd string) error {
	return withLifecycleMutation(wd, "generate", func() error {
		if err := ctx.Err(); err != nil {
			return err
		}
		if p.inventoryPath != "" {
			if err := persistInventoryDocument(p.inventoryPath, p.inventory); err != nil {
				return err
			}
		}
		planPath, _, _ := p.plan.MetadataPaths(wd)
		if _, err := p.authority.PersistCanonicalPlan(planPath, p.canonical); err != nil {
			return fmt.Errorf("persist the canonical ResolvedPlan of the release change: %w", err)
		}
		if err := p.gate.installV2Generation(wd, p.authority, p.current, func(authorization architecturev2.GenerationAuthorization, options architecturev2renderer.InstallOptions) error {
			_, err := authorization.Install(p.rendered, options)
			return err
		}); err != nil {
			return err
		}
		return persistGeneratedEmergencyExportContract(wd, p.plan.OutputRoot())
	})
}
