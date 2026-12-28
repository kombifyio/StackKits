package nativehost

import (
	"bytes"
	"context"
	"errors"
	"slices"
	"sync"

	"github.com/kombifyio/stackkits/internal/applicationrelease"
	"github.com/kombifyio/stackkits/internal/architecturev2renderer"
	"github.com/kombifyio/stackkits/internal/generationartifact"
	"github.com/kombifyio/stackkits/internal/localbackuppolicy"
)

// ApplicationReleaseAuthority binds release decisions to the local workspace.
// Installed reads prior signed placement. Upgrade proves an exact transaction.
type ApplicationReleaseAuthority struct {
	Installed func(workload, node string) (bool, error)
	Deleted   func(workload, node string, volumes []string) (bool, error)
	Upgrade   ApplicationUpgradeAuthority
}

func (a ApplicationReleaseAuthority) requireNoPriorInstall(workload, node string) error {
	if a.Installed == nil {
		return nil
	}
	installed, err := a.Installed(workload, node)
	if err != nil || installed {
		return &ApplicationReleaseSafetyError{reason: applicationReleaseUnknown, workload: workload, cause: err}
	}
	return nil
}

// Do not infer a deletion from a missing volume. After a signed deletion
// check the project containers, labelled volumes and names Compose could
// reuse. Run the same read-only queries again at Apply.
func (a ApplicationReleaseAuthority) reinstallCheck(ctx context.Context, workspace string, runner standaloneComposeProcessRunner, workload, node string) func([]string) (bool, error) {
	if a.Deleted == nil {
		return nil
	}
	return func(volumes []string) (bool, error) {
		deleted, err := a.Deleted(workload, node, volumes)
		if err != nil || !deleted {
			return false, err
		}
		project := localbackuppolicy.StandaloneComposeProjectName(workload, node)
		queries := [][]string{{"ps", "--all", "--filter", "label=com.docker.compose.project=" + project, "--format", "{{.ID}}"}}
		for _, filter := range applicationReleaseVolumeFilters(project, true) {
			queries = append(queries, applicationReleaseVolumeDiscoveryArgs(filter))
		}
		for _, args := range queries {
			raw, err := runner.Run(ctx, args, workspace)
			if err != nil {
				return false, err
			}
			if len(bytes.TrimSpace(raw)) != 0 {
				return false, errors.New("removed application still has containers or volumes")
			}
		}
		return true, nil
	}
}

// RequireApplicationReleaseGeneration checks local custody before replacing
// the plan needed to checkpoint the prior release. First installation needs
// no Docker access. Re-adding after a signed deletion checks live absence.
func RequireApplicationReleaseGeneration(ctx context.Context, workspace string, plan generationartifact.VerifiedPlan, authority ApplicationReleaseAuthority) error {
	artifacts := sync.OnceValues(func() ([]architecturev2renderer.Artifact, error) {
		registry, err := architecturev2renderer.NewProductRegistry()
		if err != nil {
			return nil, err
		}
		result, err := architecturev2renderer.RenderVerifiedPlan(ctx, plan, registry)
		if err != nil {
			return nil, err
		}
		return result.Artifacts(), nil
	})
	requirements := plan.ApplyRequirements()
	for _, runtime := range requirements.RuntimeInstances {
		if runtime.WorkloadRef == "" || runtime.RuntimeAdapter == nil {
			continue
		}
		app, ok := architecturev2renderer.ApplicationByModule(runtime.ModuleRef)
		if !ok {
			continue
		}
		for _, node := range runtime.NodeRefs {
			project := localbackuppolicy.StandaloneComposeProjectName(runtime.WorkloadRef, node)
			prior, err := persistedApplicationCustody(workspace, project)
			if err != nil {
				return &ApplicationReleaseSafetyError{reason: applicationReleaseUnknown, workload: runtime.WorkloadRef, cause: err}
			}
			if prior == nil {
				if err := authority.requireNoPriorInstall(runtime.WorkloadRef, node); err != nil {
					return err
				}
				continue
			}
			if prior.images[app.EntryComponent] == runtime.ImageRef+"@"+runtime.ImageDigest {
				continue
			}
			// A runtime can span sites. Use the same host-to-site binding as
			// the signed Apply result rather than the order of its site list.
			site, err := applicationSiteForNode(requirements.Hosts, runtime.SiteRefs, node)
			if err != nil {
				return &ApplicationReleaseSafetyError{reason: applicationReleaseUnknown, workload: runtime.WorkloadRef, cause: err}
			}
			record, open, err := applicationrelease.OpenFor(workspace, runtime.WorkloadRef)
			if err != nil {
				return &ApplicationReleaseSafetyError{reason: applicationReleaseUnknown, workload: runtime.WorkloadRef, cause: err}
			}
			target := applicationEntryTarget{adapter: runtime.RuntimeAdapter.ID, workload: runtime.WorkloadRef, module: runtime.ModuleRef, entry: app.EntryComponent,
				site: site, node: node, ref: runtime.ImageRef, digest: runtime.ImageDigest}
			target.reinstall = authority.reinstallCheck(ctx, workspace, osStandaloneComposeProcessRunner{}, runtime.WorkloadRef, node)
			// Only a major crossing needs the target's fully resolved mounts. Read
			// the exact selected artifact in memory, without generating any files.
			target.render = func() ([]architecturev2renderer.ApplicationDeliveryComponentDescriptor, error) {
				all, err := artifacts()
				if err != nil {
					return nil, err
				}
				return target.renderedComponents(all, runtime.ArtifactRefs)
			}
			if _, err := target.checkMajorUpgrade(ctx, prior, record, open, nil, authority.Upgrade); err != nil {
				return err
			}
		}
	}
	return nil
}

func applicationSiteForNode(hosts []generationartifact.ApplyHostRequirement, sites []string, node string) (string, error) {
	site := ""
	for _, host := range hosts {
		if host.NodeRef != node {
			continue
		}
		if site != "" || host.SiteRef == "" || !slices.Contains(sites, host.SiteRef) {
			return "", errors.New("application release has an ambiguous host placement")
		}
		site = host.SiteRef
	}
	if site == "" {
		return "", errors.New("application release has no host placement")
	}
	return site, nil
}

func (target applicationEntryTarget) renderedComponents(artifacts []architecturev2renderer.Artifact, refs []string) ([]architecturev2renderer.ApplicationDeliveryComponentDescriptor, error) {
	var components []architecturev2renderer.ApplicationDeliveryComponentDescriptor
	for _, artifact := range artifacts {
		if artifact.ModuleID != target.module || !slices.Contains(refs, artifact.ID) {
			continue
		}
		bundle, err := architecturev2renderer.ParseApplicationDeliveryWorkloadBundle(artifact.Bytes)
		if err != nil {
			continue
		}
		if bundle.ModuleRef != target.module || bundle.WorkloadRef != target.workload || bundle.NodeRef != target.node || bundle.SiteRef != target.site {
			continue
		}
		entry, ok := standaloneComposeComponent(bundle.Components, bundle.EntryComponent)
		if components != nil || !ok || bundle.EntryComponent != target.entry || entry.ImageRef != target.ref || entry.ImageDigest != target.digest {
			return nil, errors.New("application release has an ambiguous or different target bundle")
		}
		components = bundle.Components
	}
	if components == nil {
		return nil, errors.New("application release has no bound target bundle")
	}
	return components, nil
}
