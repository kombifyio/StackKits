package commands

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path"
	"slices"
	"strings"
	"time"

	"github.com/kombifyio/stackkits/contracts/runtimeexecutor"
	"github.com/kombifyio/stackkits/internal/actionableerror"
	"github.com/kombifyio/stackkits/internal/architecturev2"
	"github.com/kombifyio/stackkits/internal/architecturev2renderer"
	"github.com/kombifyio/stackkits/internal/backuplifecycle"
	"github.com/kombifyio/stackkits/internal/confinedfs"
	"github.com/kombifyio/stackkits/internal/generationartifact"
	"github.com/kombifyio/stackkits/internal/localbackuppolicy"
	"github.com/kombifyio/stackkits/internal/localevidence"
	"github.com/kombifyio/stackkits/internal/logging"
	"github.com/kombifyio/stackkits/internal/ownapplication"
	"github.com/kombifyio/stackkits/internal/productkits"
	"github.com/kombifyio/stackkits/internal/resolvedplan"
	"github.com/kombifyio/stackkits/internal/runtimeexecutor/nativehost"
	"github.com/kombifyio/stackkits/internal/runtimeexecutor/opentofu"
)

// The backup protects what runs on this node, and the last Apply the owner
// signed says what that is. Its generated files are kept beside the signed
// result, so a release that no longer accepts the home's StackSpec, or a
// description that moved on without an Apply, changes nothing for the backup:
// the daily snapshot, a manual one, the schedule and the staged restore read
// the retained Apply. Nothing here authorizes an Apply.

var (
	errNoRetainedApply = errors.New("no completed Apply is retained on this server")
	// errOwnApplicationBackup is about an application the owner added, not about
	// the description of the home.
	errOwnApplicationBackup = errors.New("the backup of an own application is not settled")
)

// nativeV2RetainedApply is the signed Apply the backup reads instead of the
// current generation.
type nativeV2RetainedApply struct {
	// refusal is why the current generation did not answer.
	refusal      error
	apply        architecturev2.RetainedApply
	artifacts    []architecturev2.RetainedArtifact
	signedResult []byte
	owner        localevidence.OwnerCustody
	// unfinishedApply: a later Apply started and did not end. What it added is
	// in no signed policy, so the backup names that gap.
	unfinishedApply bool
}

// retainedBackupUnavailableError reports a home whose current description does
// not verify and whose last signed Apply cannot carry the backup either. This
// server is not backed up until the named cause is gone.
type retainedBackupUnavailableError struct{ current, retained error }

func (e *retainedBackupUnavailableError) Error() string {
	return "this server cannot be backed up: " + e.retained.Error() + "; the current StackSpec does not verify either: " + backupRefusalText(e.current)
}

// backupRefusalText is a refusal for people and logs. A contract refusal quotes
// the stored values it compares, so only its fields are named.
func backupRefusalText(err error) string {
	if fields := resolvedplan.RefusedStackSpecFields(err); len(fields) > 0 {
		return "this release does not accept these StackSpec fields as they are stored: " + strings.Join(fields, ", ")
	}
	return logging.RedactText(err.Error())
}

func (e *retainedBackupUnavailableError) Unwrap() []error { return []error{e.current, e.retained} }

func (e *retainedBackupUnavailableError) ActionableStatus() string { return "failed" }

func (e *retainedBackupUnavailableError) ActionableError() actionableerror.Contract {
	next := "Correct what this message names, run `stackkit apply`, then `stackkit backup ensure`."
	if fields := resolvedplan.RefusedStackSpecFields(e.current); len(fields) > 0 {
		next = "Correct " + strings.Join(fields, ", ") + " in the StackSpec, run `stackkit apply`, then `stackkit backup ensure`."
	}
	return actionableerror.New("stackkit_command_failed", "backup_retained_apply_unusable",
		"This server is not backed up: neither its current StackSpec nor its last signed Apply can be read.",
		[]string{next}, false)
}

// inspectHomeBackupAuthority is the authority of every backup operation. The
// verified current generation answers first and the retained signed Apply
// otherwise; both name the same Apply on a home that did not change.
func inspectHomeBackupAuthority(ctx context.Context, workspace, requestedSpec string) (nativeV2BackupAuthority, error) {
	current, currentErr := inspectNativeV2BackupAuthority(ctx, workspace, requestedSpec)
	if currentErr == nil {
		return current, nil
	}
	// These are facts about this home or this moment, not about its description.
	var unsupported *unsupportedBackupDelivery
	if errors.As(currentErr, &unsupported) || errors.Is(currentErr, errBackupSourceAbsent) || isModernCloudBackupError(currentErr) ||
		errors.Is(currentErr, confinedfs.ErrOutputLockBusy) || ctx.Err() != nil {
		return nativeV2BackupAuthority{}, currentErr
	}
	retained, err := inspectRetainedBackupAuthority(ctx, workspace)
	switch {
	case err == nil:
		retained.Retained.refusal = currentErr
		return retained, nil
	case errors.Is(err, errNoRetainedApply):
		return nativeV2BackupAuthority{}, currentErr
	case errors.As(err, &unsupported) || errors.Is(err, errBackupSourceAbsent) || errors.Is(err, errOwnApplicationBackup) ||
		errors.Is(err, errModernLifecycleUnsupported):
		return nativeV2BackupAuthority{}, err
	}
	return nativeV2BackupAuthority{}, &retainedBackupUnavailableError{current: currentErr, retained: err}
}

// warning is what this backup does not settle: applications it does not hold,
// because an Apply or their own last change did not finish, or the owner
// decision the stored description still waits for. The backup continues; its
// status says so.
func (a nativeV2BackupAuthority) warning() *retainedBackupWarning {
	if a.Retained != nil && a.Retained.unfinishedApply {
		return &retainedBackupWarning{ReasonCode: "backup_apply_unfinished",
			Message: "The last Apply on this server did not finish. The backup holds the homelab as of " +
				a.Retained.apply.AppliedAt.Format(time.RFC3339) + "; applications that Apply added are not in it. Run `stackkit apply` again."}
	}
	if len(a.Unsettled) != 0 {
		return &retainedBackupWarning{ReasonCode: "backup_own_application_unsettled",
			Message: "The last change of these own applications did not finish, so the backup does not hold their current data: " +
				strings.Join(a.Unsettled, ", ") + ". Everything else is backed up. Read what failed with `stackkit app own --action status --name <name>`, then restart, update or remove the application."}
	}
	var decision *resolvedplan.PrivilegedRouteOwnerDecision
	if a.Retained == nil || !errors.As(a.Retained.refusal, &decision) {
		return nil
	}
	detail := decision.ActionableError()
	return &retainedBackupWarning{ReasonCode: detail.ReasonCode, Message: detail.Message, AccessPolicyRefs: detail.AccessPolicyRefs}
}

// retainedApplyAuthority is the newest signed Apply together with the owner and
// the sign-in binding that hold on this server now.
type retainedApplyAuthority struct {
	workspace   string
	retained    *nativeV2RetainedApply
	receiptHash string
	binding     localevidence.OwnerRuntimeBinding
}

func loadRetainedApplyAuthority(ctx context.Context, workspace string, admitsModern bool) (retainedApplyAuthority, error) {
	root, err := confinedfs.Open(workspace)
	if err != nil {
		return retainedApplyAuthority{}, err
	}
	defer func() { _ = root.Close() }()
	workspace = root.Name()
	record, signedResult, receiptHash, err := readNewestSignedApply(workspace, root)
	if err != nil {
		return retainedApplyAuthority{}, err
	}
	journal, err := architecturev2.NewProductApplyFileJournal(workspace)
	if err != nil {
		return retainedApplyAuthority{}, err
	}
	defer func() { _ = journal.Close() }()
	apply, err := journal.LoadRetainedApply(ctx, record)
	if err != nil {
		return retainedApplyAuthority{}, err
	}
	if apply.KitSlug == productkits.Modern && !admitsModern {
		return retainedApplyAuthority{}, modernLocalLifecycleRefusal(workspace)
	}
	owner, err := localevidence.LoadOwnerCustody(workspace)
	if err != nil {
		return retainedApplyAuthority{}, fmt.Errorf("verify local owner custody: %w", err)
	}
	binding, err := localevidence.CurrentOwnerRuntimeBinding(workspace)
	if err != nil {
		return retainedApplyAuthority{}, fmt.Errorf("verify the sign-in owner binding: %w", err)
	}
	if binding.OwnerRef != owner.OwnerRef {
		return retainedApplyAuthority{}, errors.New("the sign-in owner binding differs from local owner custody")
	}
	unfinished, err := journal.ApplyUnfinishedSince(ctx, apply.AppliedAt)
	if err != nil {
		return retainedApplyAuthority{}, err
	}
	return retainedApplyAuthority{
		workspace: workspace, receiptHash: receiptHash, binding: binding,
		retained: &nativeV2RetainedApply{apply: apply, artifacts: apply.Artifacts(), signedResult: signedResult, owner: owner, unfinishedApply: unfinished},
	}, nil
}

func inspectRetainedBackupAuthority(ctx context.Context, workspace string) (nativeV2BackupAuthority, error) {
	last, err := loadRetainedApplyAuthority(ctx, workspace, modernHomeBackupAdmitted(ctx))
	if err != nil {
		return nativeV2BackupAuthority{}, err
	}
	workspace, retained := last.workspace, last.retained
	apply, owner, binding := retained.apply, retained.owner, last.binding
	policy, err := retained.backupPolicy()
	if err != nil {
		return nativeV2BackupAuthority{}, err
	}
	if err := retained.requireBackupDelivery(workspace, policy); err != nil {
		return nativeV2BackupAuthority{}, err
	}
	policy, policyArtifact, policyDigest, unsettled, err := extendedBackupPolicy(workspace, policy)
	if err != nil {
		return nativeV2BackupAuthority{}, err
	}
	return nativeV2BackupAuthority{
		OwnerRef: owner.OwnerRef, AuthorityRef: owner.Trust.HumanAuthorityRef, WorkspaceRoot: workspace,
		OutputRoot: apply.OutputRoot,
		Lineage: backuplifecycle.AuthorityLineage{
			Binding: apply.Binding, ManifestHash: apply.ManifestHash, GenerationReceiptHash: apply.GenerationReceiptHash,
			ApplyResultHash: apply.ResultHash, ApplyReceiptHash: last.receiptHash,
			OwnerBindingDigest: localevidence.OwnerRuntimeBindingDigest(binding), PocketIDSubject: binding.PocketIDSubject,
		},
		PolicyDigest: policyDigest, PolicyArtifact: policyArtifact, Policy: policy, Retained: retained, Unsettled: unsettled,
	}, nil
}

// readNewestSignedApply selects the newest persisted Apply and verifies the
// owner's signature over it. It never falls back to an older one: that would
// back up a state the server has already left.
func readNewestSignedApply(workspace string, root *confinedfs.Root) (architecturev2.RetainedApplyRecord, []byte, string, error) {
	return readNewestSignedApplyWhere(workspace, root, func(architecturev2.RetainedApplyRecord) bool { return true })
}

func readNewestSignedApplyWhere(workspace string, root *confinedfs.Root, accept func(architecturev2.RetainedApplyRecord) bool) (record architecturev2.RetainedApplyRecord, signedResult []byte, receiptHash string, returnErr error) {
	fail := func(err error) (architecturev2.RetainedApplyRecord, []byte, string, error) {
		return architecturev2.RetainedApplyRecord{}, nil, "", err
	}
	transaction, err := root.BeginTransaction()
	if err != nil {
		return fail(err)
	}
	defer func() { returnErr = errors.Join(returnErr, transaction.Close()) }()
	directory := path.Join(architectureV2ApplyEvidenceRoot, "results")
	exists, _, err := transaction.Exists(directory)
	if err != nil {
		return fail(err)
	}
	if !exists {
		return fail(errNoRetainedApply)
	}
	entries, err := transaction.Walk(directory)
	if err != nil {
		return fail(fmt.Errorf("read the persisted Apply results: %w", err))
	}
	ambiguous := false
	for _, entry := range entries[min(1, len(entries)):] {
		if !entry.Info.Mode().IsRegular() || path.Dir(entry.Path) != directory || !strings.HasSuffix(entry.Path, ".json") {
			return fail(fmt.Errorf("the Apply result directory contains an unsupported entry %q", entry.Path))
		}
		raw, _, err := transaction.ReadStable(entry.Path)
		if err != nil {
			return fail(err)
		}
		candidate, err := architecturev2.InspectRetainedApplyRecord(raw)
		if err != nil {
			return fail(fmt.Errorf("read Apply result %q: %w", entry.Path, err))
		}
		if path.Base(entry.Path) != strings.TrimPrefix(candidate.ResultHash, "sha256:")+".json" {
			return fail(fmt.Errorf("the Apply result %q is not stored at its content address", entry.Path))
		}
		if !accept(candidate) {
			continue
		}
		if signedResult != nil && !candidate.AppliedAt.After(record.AppliedAt) {
			ambiguous = ambiguous || candidate.AppliedAt.Equal(record.AppliedAt)
			continue
		}
		record, signedResult, ambiguous = candidate, raw, false
	}
	if signedResult == nil {
		return fail(errNoRetainedApply)
	}
	if ambiguous {
		return fail(errors.New("two Apply results share the latest Apply time"))
	}
	receiptPath := path.Join(architectureV2ApplyEvidenceRoot, "receipts", strings.TrimPrefix(record.ResultHash, "sha256:")+".json")
	receipt, info, err := transaction.ReadStable(receiptPath)
	if err != nil || !info.Mode().IsRegular() || info.Size() <= 0 || info.Size() > 64<<10 {
		return fail(errors.New("the last Apply has no owner-signed receipt; it did not complete"))
	}
	if err := verifyOwnerApplyResultReceipt(workspace, signedResult, receipt, record.ResultHash); err != nil {
		return fail(fmt.Errorf("verify the owner signature of the last Apply: %w", err))
	}
	return record, signedResult, historicalCheckpointDigest(receipt), nil
}

func (r *nativeV2RetainedApply) onOwnerNode(siteRefs, nodeRefs []string) bool {
	return len(siteRefs) == 1 && siteRefs[0] == r.owner.Binding.SiteRef &&
		len(nodeRefs) == 1 && nodeRefs[0] == r.owner.Binding.NodeRef
}

// plan is the resolved plan of the retained Apply. LoadRetainedApply refuses an
// Apply that keeps none.
func (r *nativeV2RetainedApply) plan() []byte {
	for _, artifact := range r.artifacts {
		if artifact.OwnerKind == "plan" {
			return artifact.Content
		}
	}
	return nil
}

// backupPolicy reads the one source policy the applied kit core owns on this
// node, under the same selection rule as nativeV2BackupPolicyRequirement.
func (r *nativeV2RetainedApply) backupPolicy() (localbackuppolicy.Policy, error) {
	var selected []architecturev2.RetainedArtifact
	for _, artifact := range r.artifacts {
		if artifact.OwnerKind == "render-instance" && artifact.UnitRef == "source-policy" &&
			artifact.Kind == "native-config" && artifact.Format == "json" && artifact.Mode == "0600" &&
			artifact.ExecutionClass == generationartifact.ApplyExecutionClassArtifactOnly &&
			(artifact.ModuleRef == localbackuppolicy.CoreModuleRef || artifact.ModuleRef == localbackuppolicy.CloudCoreModuleRef) &&
			r.onOwnerNode(artifact.SiteRefs, artifact.NodeRefs) {
			selected = append(selected, artifact)
		}
	}
	if len(selected) == 0 {
		return localbackuppolicy.Policy{}, errBackupSourceAbsent
	}
	if len(selected) != 1 {
		return localbackuppolicy.Policy{}, errors.New("the last Apply has more than one backup source policy for this server")
	}
	policy, err := localbackuppolicy.Decode(selected[0].Content)
	if err != nil {
		return localbackuppolicy.Policy{}, fmt.Errorf("read the backup source policy of the last Apply: %w", err)
	}
	if policy.Target.SiteRef != r.owner.Binding.SiteRef || policy.Target.NodeRef != r.owner.Binding.NodeRef ||
		policy.Source.CoreModuleRef != selected[0].ModuleRef {
		return localbackuppolicy.Policy{}, errors.New("the backup source policy of the last Apply belongs to another server or kit core")
	}
	return policy, nil
}

// requireBackupDelivery refuses a home that runs an application whose data the
// source policy does not reach, so a retained Apply never reports a complete
// backup that is not one.
func (r *nativeV2RetainedApply) requireBackupDelivery(workspace string, policy localbackuppolicy.Policy) error {
	targets := make([]generationartifact.ApplyRuntimeRequirement, 0, len(r.apply.Workloads))
	for _, workload := range r.apply.Workloads {
		for _, placement := range workload.Placements {
			targets = append(targets, generationartifact.ApplyRuntimeRequirement{
				WorkloadRef: workload.WorkloadRef, InstanceRef: workload.InstanceRef,
				SiteRefs: []string{placement.SiteRef}, NodeRefs: []string{placement.NodeRef},
				RuntimeAdapter: &generationartifact.ApplyRuntimeAdapterRequirement{ID: workload.RuntimeOwnerRef},
			})
		}
	}
	if err := requireNativeBackupManagerDelivery(workspace, targets, r.owner.Binding); err != nil {
		return err
	}
	source := policy.SourceProjection()
	refused := func(workloadRef, instanceRef string) error {
		adapter := ""
		if applied := r.workload(workloadRef, instanceRef); applied != nil {
			adapter = applied.RuntimeOwnerRef
		}
		return &unsupportedBackupDelivery{workload: workloadRef, adapter: adapter}
	}
	for _, workload := range r.apply.Workloads {
		// The Marketplace has no workload bundle; its data is named by the policy
		// alone.
		if workload.WorkloadRef == "marketplace" && r.workload(workload.WorkloadRef, workload.InstanceRef) != nil &&
			!slices.ContainsFunc(source.ApplicationVolumes, func(volume localbackuppolicy.ApplicationVolume) bool {
				return volume.WorkloadRef == workload.WorkloadRef
			}) {
			return refused(workload.WorkloadRef, workload.InstanceRef)
		}
	}
	for _, artifact := range r.artifacts {
		if !isRetainedWorkloadBundle(artifact) || !r.onOwnerNode(artifact.SiteRefs, artifact.NodeRefs) {
			continue
		}
		bundle, err := architecturev2renderer.ParseApplicationDeliveryWorkloadBundle(artifact.Content)
		if err != nil {
			return fmt.Errorf("read application %s of the last Apply: %w", artifact.InstanceRef, err)
		}
		if !coversApplicationData(source, bundle) {
			return refused(bundle.WorkloadRef, bundle.InstanceRef)
		}
	}
	return nil
}

// coversApplicationData reports whether the policy names every volume of the
// application that is backed up, and the containers to pause for it.
func coversApplicationData(source localbackuppolicy.Source, bundle architecturev2renderer.ApplicationDeliveryBundleDescriptor) bool {
	quiesced := slices.ContainsFunc(source.ApplicationRuntimes, func(runtime localbackuppolicy.ApplicationRuntime) bool {
		return runtime.WorkloadRef == bundle.WorkloadRef
	})
	for _, component := range bundle.Components {
		for _, volume := range component.Volumes {
			// A shared volume belongs to the component that owns it.
			if !volume.Backup || volume.SharedFromVolume != "" {
				continue
			}
			if !quiesced || !slices.ContainsFunc(source.ApplicationVolumes, func(named localbackuppolicy.ApplicationVolume) bool {
				return named.WorkloadRef == bundle.WorkloadRef && named.ComponentRef == component.ID && named.VolumeRef == volume.ID
			}) {
				return false
			}
		}
	}
	return true
}

func isRetainedWorkloadBundle(artifact architecturev2.RetainedArtifact) bool {
	if artifact.OwnerKind != "render-instance" || artifact.Kind != "native-config" || artifact.Format != "json" {
		return false
	}
	var envelope struct {
		APIVersion string `json:"apiVersion"`
		Kind       string `json:"kind"`
	}
	return json.Unmarshal(artifact.Content, &envelope) == nil && strings.HasSuffix(envelope.Kind, "WorkloadBundle") &&
		strings.HasPrefix(envelope.APIVersion, "stackkit.workload-bundle/")
}

func (r *nativeV2RetainedApply) workload(workloadRef, instanceRef string) *architecturev2.AppliedWorkloadIdentity {
	for index := range r.apply.Workloads {
		workload := &r.apply.Workloads[index]
		if workload.WorkloadRef == workloadRef && workload.InstanceRef == instanceRef &&
			len(workload.Placements) == 1 && workload.Placements[0].SiteRef == r.owner.Binding.SiteRef &&
			workload.Placements[0].NodeRef == r.owner.Binding.NodeRef {
			return workload
		}
	}
	return nil
}

// deployment selects the signed bundle of one application the last Apply ran
// on this node.
func (r *nativeV2RetainedApply) deployment(workloadRef string) (nativehost.SelectedPaaSWorkloadDeployment, error) {
	var selected *nativehost.SelectedPaaSWorkloadDeployment
	for _, artifact := range r.artifacts {
		if !isRetainedWorkloadBundle(artifact) || !r.onOwnerNode(artifact.SiteRefs, artifact.NodeRefs) {
			continue
		}
		applied := r.workload(workloadRef, artifact.InstanceRef)
		if applied == nil || !slices.Contains(applied.Artifacts, architecturev2.AppliedArtifactIdentity{Ref: artifact.ID, Digest: artifact.SHA256}) {
			continue
		}
		bundle, err := architecturev2renderer.ParseApplicationDeliveryWorkloadBundle(artifact.Content)
		if err != nil {
			return nativehost.SelectedPaaSWorkloadDeployment{}, fmt.Errorf("read application %s of the last Apply: %w", workloadRef, err)
		}
		if bundle.WorkloadRef != workloadRef || bundle.ModuleRef != artifact.ModuleRef || bundle.InstanceRef != artifact.InstanceRef ||
			bundle.SiteRef != r.owner.Binding.SiteRef || bundle.NodeRef != r.owner.Binding.NodeRef {
			return nativehost.SelectedPaaSWorkloadDeployment{}, fmt.Errorf("application %s of the last Apply differs from its signed placement", workloadRef)
		}
		if selected != nil {
			return nativehost.SelectedPaaSWorkloadDeployment{}, fmt.Errorf("application %s of the last Apply is ambiguous", workloadRef)
		}
		adapter, err := r.runtimeAdapter(applied.RuntimeOwnerRef)
		if err != nil {
			return nativehost.SelectedPaaSWorkloadDeployment{}, err
		}
		selected = &nativehost.SelectedPaaSWorkloadDeployment{
			WorkloadRef: workloadRef, ModuleRef: artifact.ModuleRef, UnitRef: artifact.UnitRef, Release: bundle.Release,
			SiteRef: bundle.SiteRef, NodeRef: bundle.NodeRef, InstanceRef: artifact.InstanceRef,
			ExecutionChannelRef: r.owner.Binding.ChannelRef, ArtifactRef: artifact.ID, ArtifactDigest: artifact.SHA256,
			Bundle: artifact.Content, Route: bundle.Route, RuntimeAdapter: adapter,
		}
	}
	if selected == nil {
		return nativehost.SelectedPaaSWorkloadDeployment{}, fmt.Errorf("the last Apply did not run application %s on this server", workloadRef)
	}
	return *selected, nil
}

// runtimeAdapter reads the adapter identity the last Apply generated for this
// node.
func (r *nativeV2RetainedApply) runtimeAdapter(id string) (runtimeexecutor.RuntimeAdapterBinding, error) {
	for _, artifact := range r.artifacts {
		if artifact.Kind != "native-config" || artifact.Format != "json" || !r.onOwnerNode(artifact.SiteRefs, artifact.NodeRefs) {
			continue
		}
		var document struct {
			Kind    string `json:"kind"`
			Adapter struct {
				ID          string `json:"id"`
				ProviderRef string `json:"providerRef"`
				ModuleRef   string `json:"moduleRef"`
				Version     string `json:"version"`
			} `json:"adapter"`
		}
		if json.Unmarshal(artifact.Content, &document) != nil || document.Kind != "WorkloadRuntimeAdapter" ||
			document.Adapter.ID != id || document.Adapter.ModuleRef != artifact.ModuleRef {
			continue
		}
		return runtimeexecutor.RuntimeAdapterBinding{
			ID: id, ProviderRef: document.Adapter.ProviderRef, ModuleRef: document.Adapter.ModuleRef, ModuleVersion: document.Adapter.Version,
		}, nil
	}
	return runtimeexecutor.RuntimeAdapterBinding{}, fmt.Errorf("the last Apply names no runtime adapter %q on this server", id)
}

// verifyRetainedBackupRuntime proves for a restore, read-only, that what the
// last signed Apply started is what runs now: every service of its core Compose
// project and every application of its signed bundles is up and healthy.
func verifyRetainedBackupRuntime(ctx context.Context, current nativeV2BackupAuthority) (backuplifecycle.RestoreVerification, error) {
	definition := []byte(nil)
	for _, artifact := range current.Retained.artifacts {
		// The opentofu and terramate targets carry the Core Compose project
		// inside its root configuration.
		root := (artifact.Kind == opentofu.UnitRef || artifact.Kind == opentofu.TerramateUnitRef) && path.Base(artifact.OutputRef) == opentofu.ConfigFile
		if artifact.ModuleRef != current.Policy.Source.CoreModuleRef || artifact.Kind != "compose" && !root ||
			!current.Retained.onOwnerNode(artifact.SiteRefs, artifact.NodeRefs) {
			continue
		}
		if definition != nil {
			return backuplifecycle.RestoreVerification{}, errors.New("the last Apply has more than one core Compose project for this server")
		}
		definition = artifact.Content
		if root {
			payload, err := architecturev2renderer.ExtractComposePayload(artifact.Content)
			if err != nil {
				return backuplifecycle.RestoreVerification{}, fmt.Errorf("read the core Compose project of the last Apply: %w", err)
			}
			definition = payload
		}
	}
	if definition == nil {
		return backuplifecycle.RestoreVerification{}, errors.New("the last Apply has no core Compose project for this server")
	}
	if err := nativehost.VerifyAppliedCoreCompose(ctx, current.WorkspaceRoot, current.Policy.Source.CoreModuleRef, definition); err != nil {
		return backuplifecycle.RestoreVerification{}, fmt.Errorf("verify the services of the last Apply: %w", err)
	}
	if err := verifyNativeV2BackupApplications(ctx, current); err != nil {
		return backuplifecycle.RestoreVerification{}, err
	}
	return backuplifecycle.RestoreVerification{
		APIVersion: "stackkit.local-backup-restore-verification/v1",
		OwnerRef:   current.OwnerRef, OwnerBindingDigest: current.Lineage.OwnerBindingDigest,
		PocketIDSubject: current.Lineage.PocketIDSubject, PlanHash: current.Lineage.Binding.PlanHash,
		ServicesVerified: true, VerifiedAt: time.Now().UTC(),
	}, nil
}

// custody is the complete signed Apply request.
func (r *nativeV2RetainedApply) custody(ctx context.Context, workspace string) (architecturev2.HistoricalAppliedRuntimeCustody, error) {
	journal, err := architecturev2.NewProductApplyFileJournal(workspace)
	if err != nil {
		return architecturev2.HistoricalAppliedRuntimeCustody{}, err
	}
	defer func() { _ = journal.Close() }()
	return journal.LoadHistoricalAppliedRuntimeCustody(ctx, r.apply.Binding, r.apply.OutputRoot, r.signedResult)
}

// marketplaceRequest is the complete signed Apply request. Of the backup only
// the Marketplace installation needs it, and only while this release still
// reads its contract.
func (r *nativeV2RetainedApply) marketplaceRequest(ctx context.Context, workspace string) (runtimeexecutor.ExecutionRequest, error) {
	custody, err := r.custody(ctx, workspace)
	if err != nil {
		return runtimeexecutor.ExecutionRequest{}, fmt.Errorf("read the Marketplace installation of the last Apply: %w", err)
	}
	return custody.Request(), nil
}

// extendedBackupPolicy adds the owner's own applications to the source policy
// of the kit and encodes the result as this release writes it.
func extendedBackupPolicy(workspace string, policy localbackuppolicy.Policy) (localbackuppolicy.Policy, []byte, string, []string, error) {
	policy, err := ownapplication.ExtendBackupPolicy(workspace, policy)
	if err != nil {
		return localbackuppolicy.Policy{}, nil, "", nil, fmt.Errorf("%w: %w", errOwnApplicationBackup, err)
	}
	unsettled, err := ownapplication.UnsettledBackupApplications(workspace)
	if err != nil {
		return localbackuppolicy.Policy{}, nil, "", nil, fmt.Errorf("%w: %w", errOwnApplicationBackup, err)
	}
	artifact, err := localbackuppolicy.ArtifactBytes(policy)
	if err != nil {
		return localbackuppolicy.Policy{}, nil, "", nil, err
	}
	digest, err := localbackuppolicy.Digest(artifact)
	if err != nil {
		return localbackuppolicy.Policy{}, nil, "", nil, err
	}
	return policy, artifact, digest, unsettled, nil
}
