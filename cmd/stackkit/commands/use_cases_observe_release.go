package commands

import (
	"context"
	"encoding/hex"
	"errors"
	"reflect"
	"strings"
	"time"

	"github.com/kombifyio/stackkits/internal/applicationrelease"
	"github.com/kombifyio/stackkits/internal/lifecyclemutation"
	"github.com/kombifyio/stackkits/internal/runtimeexecutor/nativehost"
	"github.com/spf13/cobra"
)

func newUseCasesObserveReleaseCommand() *cobra.Command {
	var digest string
	var asJSON bool
	cmd := &cobra.Command{
		Use: "observe-release <slug>", Short: "Check the running application after a managed update reply was lost",
		Long:        "Read the latest owner-signed operation for a tested application release by its exact capability digest. Check the applied plan, Compose image, running container, platform manifest and health. An unresolved result leaves recovery on hold. This command never starts, updates or rolls back an application.",
		Args:        cobra.ExactArgs(1),
		Annotations: map[string]string{noDeployObservabilityAnnotation: "true"},
		RunE: func(cmd *cobra.Command, args []string) error {
			raw, ok := strings.CutPrefix(digest, "sha256:")
			if _, err := hex.DecodeString(raw); !ok || err != nil || len(raw) != 64 || strings.ToLower(raw) != raw {
				return errors.New("--capability-sha256 requires the SHA-256 digest of the original capability bytes")
			}
			ctx, cancel := context.WithTimeout(cmd.Context(), 30*time.Second)
			defer cancel()
			result := observeApplicationRelease(ctx, getWorkDir(), args[0], digest)
			if asJSON {
				return writeCommandResult(cmd, cmd.CommandPath(), result)
			}
			if result.Reason != "" {
				printInfo("Release observation unresolved (%s). Keep recovery on hold.", result.Reason)
				return nil
			}
			printInfo("%s: %s (%s, %s)", result.OperationID, result.Observation, result.Version, result.Runtime.PlatformManifestDigest)
			return nil
		},
	}
	cmd.Flags().StringVar(&digest, "capability-sha256", "", "Digest of the original signed capability file, including its exact encoding")
	_ = cmd.MarkFlagRequired("capability-sha256")
	cmd.Flags().BoolVar(&asJSON, "json", false, "Emit the release observation as JSON")
	return cmd
}

type releaseObservation struct {
	APIVersion       string                     `json:"apiVersion"`
	Observation      string                     `json:"observation"`
	Reason           string                     `json:"reason_code,omitempty"`
	ObservedAt       time.Time                  `json:"observed_at"`
	CapabilityDigest string                     `json:"capability_sha256"`
	CapabilityID     string                     `json:"capability_id,omitempty"`
	OperationID      string                     `json:"operation_id,omitempty"`
	State            applicationrelease.State   `json:"operation_state,omitempty"`
	NodeRef          string                     `json:"node_ref,omitempty"`
	WorkloadRef      string                     `json:"workload_ref,omitempty"`
	UseCase          string                     `json:"use_case,omitempty"`
	TargetDigest     string                     `json:"target_digest,omitempty"`
	PriorDigest      string                     `json:"prior_digest,omitempty"`
	SpecHash         string                     `json:"applied_spec_hash,omitempty"`
	ApplyHash        string                     `json:"apply_receipt_hash,omitempty"`
	Version          string                     `json:"version,omitempty"`
	Runtime          *nativehost.ReleaseRuntime `json:"runtime,omitempty"`
}

// Only the status of the installed image is observed. In particular a signed
// rollback checkpoint alone cannot establish that the prior release restarted.
func observeApplicationRelease(ctx context.Context, wd, slug, digest string) releaseObservation {
	result := releaseObservation{APIVersion: "stackkit.application-release-observation/v1", Observation: "unresolved", CapabilityDigest: digest}
	unresolved := func(reason string) releaseObservation {
		result.Reason = reason
		result.ObservedAt = time.Now().UTC()
		return result
	}
	if lifecyclemutation.RequireIdle(wd) != nil {
		return unresolved("lifecycle_not_idle")
	}
	applied, err := inspectNativeV2AppliedAuthority(ctx, wd, specFile)
	if err != nil {
		return unresolved("applied_plan_unavailable")
	}
	service, _, err := applicationReleaseIntentAuthority(wd)
	if err != nil {
		return unresolved("intent_unavailable")
	}
	workloads, err := service.SelectedApplicationWorkloads(applied.Plan, slug)
	if err != nil {
		return unresolved("use_case_unavailable")
	}
	selected, err := selectReleaseWorkload(applied.Plan, workloads)
	if err != nil {
		return unresolved("workload_unavailable")
	}
	record, err := applicationrelease.FindManaged(ctx, wd, selected.workload, digest)
	if err != nil || record.UseCaseRef != slug || record.ModuleRef != selected.module || record.EntryComponent != selected.entry ||
		record.NodeRef != applied.Owner.Binding.NodeRef || record.Managed == nil || record.Managed.TestFault != "" {
		return unresolved("release_binding_unconfirmed")
	}
	if record.TargetUntested {
		return unresolved("untested_release")
	}
	result.CapabilityID = record.Managed.CapabilityID
	result.OperationID, result.State = record.OperationID, record.State
	result.UseCase, result.NodeRef, result.WorkloadRef = slug, record.NodeRef, record.WorkloadRef
	result.PriorDigest, result.TargetDigest = record.PriorImage.Digest, record.TargetImage.Digest
	current := selected.current
	matches := func(version string, image applicationrelease.Image, hash string) bool {
		return current.Release == version && current.Ref == image.Ref && current.Digest == image.Digest && applied.Plan.Binding().SpecHash == hash
	}
	var observed string
	switch {
	case (record.State == applicationrelease.StateCheckpointed || record.State == applicationrelease.StateFinalized) && matches(record.TargetRelease, record.TargetImage, record.TargetSpecHash):
		observed = "target_running"
	case (record.State == applicationrelease.StateRolledBack || record.State == applicationrelease.StateFinalized) && matches(record.PriorRelease, record.PriorImage, record.PriorSpecHash):
		observed = "prior_running"
	default:
		return unresolved("release_not_applied")
	}
	persisted := func() bool {
		ref, found, err := nativehost.PersistedApplicationEntryImage(wd, record.ComposeProject, record.EntryComponent)
		return err == nil && found && ref == current.Ref+"@"+current.Digest
	}
	if !persisted() {
		return unresolved("compose_image_mismatch")
	}
	live, reason := nativehost.NewOwnAdoptionDocker().ObserveRelease(ctx, record.ComposeProject, record.EntryComponent, current.Ref, current.Digest)
	if reason != "" {
		return unresolved(reason)
	}
	sampled := time.Now().UTC()
	again, err := applicationrelease.FindManaged(ctx, wd, selected.workload, digest)
	if err != nil || !reflect.DeepEqual(record, again) || !persisted() {
		return unresolved("release_changed")
	}
	verification, err := inspectNativeV2AppliedAuthority(ctx, wd, specFile)
	if err != nil || !reflect.DeepEqual(applied.Lineage, verification.Lineage) || lifecyclemutation.RequireIdle(wd) != nil || ctx.Err() != nil {
		return unresolved("applied_plan_changed")
	}
	result.Observation, result.ObservedAt = observed, sampled
	result.SpecHash, result.ApplyHash = applied.Plan.Binding().SpecHash, applied.Lineage.ApplyReceiptHash
	result.Version, result.Runtime = current.Release, &live
	return result
}
