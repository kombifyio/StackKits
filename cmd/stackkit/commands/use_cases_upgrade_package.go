package commands

import (
	"context"
	"errors"
	"fmt"
	"slices"

	"github.com/kombifyio/stackkits/internal/applicationrelease"
	"github.com/kombifyio/stackkits/internal/architecturev2renderer"
	"github.com/kombifyio/stackkits/internal/generationartifact"
	"github.com/kombifyio/stackkits/internal/runtimeexecutor/nativehost"
	"github.com/kombifyio/stackkits/internal/runtimeprofile"
)

const updateRefusedPackage = "release_package_incomplete"
const updateRefusedGuardProfile = "guard_profile_unavailable"

// Fail before accepting the last checkpoint or stopping the app. A recovery
// already in progress may still restore its data and must remain available.
func checkForwardApplicationRelease(ctx context.Context, wd string, record applicationrelease.Record) error {
	if err := checkApplicationReleasePackage(ctx, wd, record); err != nil {
		return refuseUpdate(updateRefusedPackage, "%v", err)
	}
	if record.Managed != nil {
		if err := runtimeprofile.CheckRILProfileDestination(wd); err != nil {
			return refuseUpdate(updateRefusedGuardProfile, "repair the Guard executor state directory before updating this application: %v", err)
		}
	}
	return nil
}

var errReleasePackage = errors.New("incomplete local release package")

// Core stages its server from beside the executing CLI on each Apply, and
// the Marketplace Coolify stages the same binary as its cookie scrubber.
// Only a local placement of either consumer is relevant: a Core or a
// Marketplace on another node does not make the server a prerequisite here.
func applicationReleaseNeedsServer(applied nativeV2AppliedAuthority) bool {
	local := applied.Owner.Binding
	return releasePackageNeedsLocalServer(local.SiteRef, local.NodeRef, applied.Plan.ApplyRequirements().RuntimeInstances)
}

func releasePackageNeedsLocalServer(siteRef, nodeRef string, targets []generationartifact.ApplyRuntimeRequirement) bool {
	if siteRef == "" || nodeRef == "" || len(targets) == 0 {
		return true
	}
	for _, target := range targets {
		if _, _, core := nativehost.NativeComposeProject(target.ModuleRef); !core &&
			target.ModuleRef != architecturev2renderer.MarketplaceCoolifyModuleRef {
			continue
		}
		// Incomplete placement cannot establish that the dependency is remote.
		if target.OwnerKind != "module" || target.OwnerRef != target.ModuleRef ||
			len(target.SiteRefs) == 0 || len(target.NodeRefs) == 0 {
			return true
		}
		if slices.Contains(target.SiteRefs, siteRef) && slices.Contains(target.NodeRefs, nodeRef) {
			return true
		}
	}
	return false
}

func checkApplicationReleasePackage(ctx context.Context, wd string, record applicationrelease.Record) error {
	// This gate covers Homelab-managed releases, including explicit owner
	// rollback. Standalone owner workflows have no managed capability.
	if record.Managed == nil || (record.RequiresLocalServer != nil && !*record.RequiresLocalServer) {
		return nil
	}
	err := nativehost.VerifyLocalReleasePackage()
	if err == nil {
		return nil
	}
	if record.RequiresLocalServer == nil {
		// Earlier records lack the signed placement projection. Only the
		// verified original Apply on this node can waive the requirement.
		// Architecture v2 Plan with readOnly uses a read-only output view,
		// without re-entering the lifecycle mutation lock.
		prior, readErr := inspectNativeV2Authority(ctx, wd, specFile, nativeV2InspectionOptions{requireApply: true, readOnly: true})
		if readErr != nil || prior.Owner.Binding.NodeRef != record.NodeRef || prior.Plan.Binding().PlanHash != record.PlanHash || prior.Plan.Binding().SpecHash != record.PriorSpecHash {
			return fmt.Errorf("%w: %v. The original Core or Marketplace placement could not be verified. Use the complete StackKits release package", errReleasePackage, err)
		}
		if !applicationReleaseNeedsServer(prior) {
			return nil
		}
	}
	return fmt.Errorf("%w: %v. Use the complete StackKits release package with stackkit-server beside the CLI", errReleasePackage, err)
}
