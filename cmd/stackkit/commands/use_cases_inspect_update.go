package commands

import (
	"context"
	"encoding/json"
	"path/filepath"
	"regexp"
	"time"

	"github.com/kombifyio/stackkits/internal/advancedtrust"
	"github.com/kombifyio/stackkits/internal/lifecyclemutation"
	"github.com/kombifyio/stackkits/internal/restoreactivation"
	"github.com/kombifyio/stackkits/internal/runtimeexecutor/nativehost"
	"github.com/kombifyio/stackkits/internal/runtimeprofile"
	"github.com/kombifyio/stackkits/internal/servicecontrol"
	"github.com/spf13/cobra"
)

func newUseCasesInspectUpdateCommand() *cobra.Command {
	var asJSON bool
	cmd := &cobra.Command{
		Use:         "inspect-update <slug>",
		Short:       "Check the installed application before proposing an update",
		Long:        "Read a managed application's applied plan, owner intent, recovery prerequisites and running image. This local observation does not select a target, authorize an update or start a service.",
		Args:        cobra.ExactArgs(1),
		Annotations: map[string]string{noDeployObservabilityAnnotation: "true"},
		RunE: func(cmd *cobra.Command, args []string) error {
			ctx, cancel := context.WithTimeout(cmd.Context(), 30*time.Second)
			defer cancel()
			result := inspectApplicationUpdate(ctx, getWorkDir(), args[0])
			if asJSON {
				return writeCommandResult(cmd, cmd.CommandPath(), result)
			}
			if result.Reason != "" {
				printInfo("Update check on hold (%s). No changes made.", result.Reason)
				return nil
			}
			printInfo("%s %s is healthy on %s/%s. Owner intent is %s. No changes made.", result.UseCase, result.Version, result.OSPin, result.Arch, result.Intent)
			return nil
		},
	}
	cmd.Flags().BoolVar(&asJSON, "json", false, "Emit the installed application observation as JSON")
	return cmd
}

// Only a complete, stable sample contains installation facts. A hold never
// exposes a partially populated tuple that another process might reuse.
type applicationUpdateObservation struct {
	APIVersion  string    `json:"apiVersion"`
	Observation string    `json:"observation"`
	ObservedAt  time.Time `json:"observed_at"`
	Reason      string    `json:"reason_code,omitempty"`
	*installedApplication
}

type installedApplication struct {
	StackID        string    `json:"stack_id"`
	NodeRef        string    `json:"node_ref"`
	WorkloadRef    string    `json:"workload_ref"`
	Module         string    `json:"module"`
	ServiceKey     string    `json:"service_key"`
	UseCase        string    `json:"use_case"`
	Kit            string    `json:"kit"`
	OSPin          string    `json:"os_pin"`
	Arch           string    `json:"arch"`
	SpecHash       string    `json:"applied_spec_hash"`
	PlanHash       string    `json:"plan_hash"`
	ApplyHash      string    `json:"apply_receipt_hash"`
	Intent         string    `json:"owner_intent"`
	IntentRevision uint64    `json:"intent_revision,omitempty"`
	IntentDigest   string    `json:"intent_sha256,omitempty"`
	Version        string    `json:"version"`
	Image          string    `json:"image_ref"`
	ImageDigest    string    `json:"image_digest"`
	PlatformDigest string    `json:"platform_manifest_digest"`
	Health         string    `json:"health"`
	StartedAt      time.Time `json:"started_at"`
}

// These extra bindings are compared locally only. Never return the trust
// record, Compose project, container ID or Docker inspection document.
type applicationUpdateSample struct {
	installedApplication
	project, entry, trust, checkpoint string
}

func inspectApplicationUpdate(ctx context.Context, wd, slug string) applicationUpdateObservation {
	result := applicationUpdateObservation{APIVersion: "stackkit.application-update-inspection/v1", Observation: "held"}
	hold := func(reason string) applicationUpdateObservation {
		result.Reason, result.ObservedAt = reason, time.Now().UTC()
		return result
	}
	before, reason := readApplicationUpdateSample(ctx, wd, slug)
	if reason != "" {
		return hold(reason)
	}
	live, reason := nativehost.NewOwnAdoptionDocker().ObserveRelease(ctx, before.project, before.entry, before.Image, before.ImageDigest)
	if reason != "" {
		return hold(reason)
	}
	sampled := time.Now().UTC()
	if live.OS != "linux" || live.Architecture != before.Arch || live.StartedAt.After(sampled) {
		return hold("platform_mismatch")
	}
	after, reason := readApplicationUpdateSample(ctx, wd, slug)
	if reason != "" {
		return hold(reason)
	}
	if before != after || ctx.Err() != nil {
		return hold("installation_changed")
	}
	before.PlatformDigest, before.Health, before.StartedAt = live.PlatformManifestDigest, live.Health, live.StartedAt
	result.Observation, result.ObservedAt = "measured", sampled
	result.installedApplication = &before.installedApplication
	return result
}

var updateOSPart = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{0,62}$`)

func readApplicationUpdateSample(ctx context.Context, wd, slug string) (applicationUpdateSample, string) {
	var zero applicationUpdateSample
	if ctx.Err() != nil || lifecyclemutation.RequireIdle(wd) != nil {
		return zero, "lifecycle_not_idle"
	}
	applied, err := inspectNativeV2Authority(ctx, wd, specFile, nativeV2InspectionOptions{requireApply: true, readOnly: true})
	if err != nil {
		return zero, "applied_plan_unavailable"
	}
	trusted, err := advancedtrust.Load(wd)
	if err != nil || trusted.OwnerRef != applied.OwnerRef || trusted.BundleSHA256 == "" {
		return zero, "managed_trust_unavailable"
	}
	var plan architectureV2AccessPlan
	if json.Unmarshal(applied.Plan.Canonical(), &plan) != nil || plan.StackID == "" || plan.Kit.Slug == "" {
		return zero, "installation_unavailable"
	}
	service, _, err := applicationReleaseIntentAuthority(wd)
	if err != nil {
		return zero, "intent_unavailable"
	}
	workloads, err := service.SelectedApplicationWorkloads(applied.Plan, slug)
	if err != nil {
		return zero, "use_case_unavailable"
	}
	selected, err := selectReleaseWorkload(applied.Plan, workloads)
	if err != nil {
		return zero, "workload_unavailable"
	}
	planPath := filepath.Join(wd, filepath.FromSlash(applied.OutputRoot), ".stackkit", "resolved-plan.json")
	controller, err := servicecontrol.NewOSController(wd, planPath, applied.Plan)
	if err != nil {
		return zero, "service_unavailable"
	}
	intent, err := controller.ObserveUpdateIntent(selected.module)
	if err != nil {
		return zero, "owner_intent_unverified"
	}
	if intent.State == servicecontrol.DesiredStopped {
		return zero, servicecontrol.ReasonServiceStopped
	}
	checkpoint, err := replaceableApplicationRelease(wd, selected.workload, "")
	if err != nil {
		return zero, "release_in_progress"
	}
	// The operation name is used solely to derive the existing recovery
	// graph. No operation, backup, journal entry or grant is created.
	recovery, err := restoreactivation.DeriveApplicationReleaseAuthority(wd, applied.Plan, applied.Manifest, applied.Lineage, "inspect-update", selected.workload)
	if err != nil || len(recovery.ComposeRuntimes) != 1 || recovery.StackID != plan.StackID {
		return zero, "recovery_unavailable"
	}
	if applicationReleaseNeedsServer(applied) && nativehost.VerifyLocalReleasePackage() != nil {
		return zero, updateRefusedPackage
	}
	if runtimeprofile.CheckRILProfileDestination(wd) != nil {
		return zero, updateRefusedGuardProfile
	}
	project := recovery.ComposeRuntimes[0].Project
	image, exists, err := nativehost.PersistedApplicationEntryImage(wd, project, selected.entry)
	if err != nil || !exists || image != selected.current.Ref+"@"+selected.current.Digest {
		return zero, "compose_image_mismatch"
	}
	host := detectCompatOS()
	if !updateOSPart.MatchString(host.DistroFamily) || !updateOSPart.MatchString(host.Version) || host.DistroFamily == "linux" || host.Arch == "" {
		return zero, "os_pin_unavailable"
	}
	if ctx.Err() != nil || lifecyclemutation.RequireIdle(wd) != nil {
		return zero, "lifecycle_not_idle"
	}
	return applicationUpdateSample{
		installedApplication: installedApplication{
			StackID: plan.StackID, NodeRef: applied.Owner.Binding.NodeRef,
			WorkloadRef: selected.workload, Module: selected.module, ServiceKey: intent.ServiceKey, UseCase: slug,
			Kit: plan.Kit.Slug, OSPin: host.DistroFamily + "-" + host.Version, Arch: host.Arch,
			SpecHash: applied.Plan.Binding().SpecHash, PlanHash: applied.Plan.Binding().PlanHash, ApplyHash: applied.Lineage.ApplyReceiptHash,
			Intent: intent.State, IntentRevision: intent.Revision, IntentDigest: intent.Digest,
			Version: selected.current.Release, Image: selected.current.Ref, ImageDigest: selected.current.Digest,
		},
		project: project, entry: selected.entry, trust: trusted.BundleSHA256, checkpoint: checkpoint,
	}, ""
}
