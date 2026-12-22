package commands

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/kombifyio/stackkits/contracts/runtimeexecutor"
	"github.com/kombifyio/stackkits/internal/actionableerror"
	"github.com/kombifyio/stackkits/internal/backuplifecycle"
	"github.com/kombifyio/stackkits/internal/config"
	"github.com/kombifyio/stackkits/internal/generationartifact"
	"github.com/kombifyio/stackkits/internal/localbackupschedule"
	"github.com/kombifyio/stackkits/internal/localevidence"
	"github.com/kombifyio/stackkits/internal/productkits"
)

// A Modern Homelab backs up its Home server locally like a Basement Kit
// (brief B1a). Its Cloud server holds no Owner custody, and every local backup
// record is signed with the Owner key, so the Cloud is not backed up until B1
// gives it member-signed records and a backup runtime in the joined core.
const (
	reasonModernCloudBackupNotAvailable = "modern_cloud_backup_not_available"
	reasonModernLifecycleUnsupported    = "modern_lifecycle_unsupported"
	reasonModernRestoreActivation       = "modern_restore_activation_unsupported"

	modernCloudBackupMessage = reasonModernCloudBackupNotAvailable + ": this Cloud server of a Modern Homelab is not backed up yet; " +
		"the data of its applications is not protected, and the backup of the Home server does not cover it"
	modernLifecycleMessage = reasonModernLifecycleUnsupported + ": on the Home server of a Modern Homelab this command does not run yet; " +
		"backup and stackkit verify do"
)

var errModernLifecycleUnsupported = errors.New(modernLifecycleMessage)

// modernCloudBackupError is the backup authority of a Modern Cloud member.
type modernCloudBackupError struct{}

func (*modernCloudBackupError) Error() string { return modernCloudBackupMessage }

func (*modernCloudBackupError) Guidance() []string {
	return []string{
		"This server keeps no backup of its own yet. Keep a copy of the data of its applications elsewhere until Cloud backup is available.",
		"The Home server backs up only itself: run `stackkit backup status` there to see its backup.",
	}
}

func newModernCloudBackupError() error {
	return actionableerror.WithDiagnostic(reasonModernCloudBackupNotAvailable, &modernCloudBackupError{})
}

func isModernCloudBackupError(err error) bool {
	var cloud *modernCloudBackupError
	return errors.As(err, &cloud)
}

// requireModernBackupSource refuses the backup authority on the Cloud member
// of a Modern Homelab before any Owner custody is read. A member whose spec
// names another kit keeps its existing behaviour; a member whose kit cannot be
// read is refused, because nothing proves it is not a Modern Cloud server.
func requireModernBackupSource(workspace, requestedSpec string) error {
	if !architectureV2WorkspaceIsMember(workspace) {
		return nil
	}
	if kit, err := workspaceKitForSpec(workspace, requestedSpec); err == nil && kit != productkits.Modern {
		return nil
	}
	return newModernCloudBackupError()
}

// workspaceKitForSpec reads the kit of the requested spec, as loadWorkspaceKit
// does for the default one.
func workspaceKitForSpec(workspace, requestedSpec string) (string, error) {
	if strings.TrimSpace(requestedSpec) == "" {
		requestedSpec = specFile
	}
	loaded, err := config.NewLoader(workspace).ReadStackSpecDocument(requestedSpec)
	if err != nil {
		return "", err
	}
	if loaded.Document.V2 != nil {
		return string(loaded.Document.V2.KitProfile), nil
	}
	if loaded.Document.Legacy != nil && strings.TrimSpace(loaded.Document.Legacy.StackKit) != "" {
		return strings.TrimSpace(loaded.Document.Legacy.StackKit), nil
	}
	return "", fmt.Errorf("%s has no StackKit identity", loaded.DisplayPath)
}

// modernHomeBackupAdmission marks the backup commands that run on the Home
// node of a Modern Homelab: ensure, configure, run, status, schedule, staged
// restore and its abandonment, the photo copy that belongs to every backup run,
// and the reading callers (stackkit status, Verify, the backup digest). Every
// other caller of the backup authority, for example transfers, drives, attached
// targets, restore drills or restore activation, keeps the refusal there
// (closed by default).
type modernHomeBackupAdmission struct{}

func admitModernHomeBackup(ctx context.Context) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	return context.WithValue(ctx, modernHomeBackupAdmission{}, true)
}

func modernHomeBackupAdmitted(ctx context.Context) bool {
	if ctx == nil {
		return false
	}
	admitted, _ := ctx.Value(modernHomeBackupAdmission{}).(bool)
	return admitted
}

// nativeV2BackupWorkloadsOnNode names the workloads with a runtime instance on
// this node of a Modern Homelab; nil for every other kit, whose workloads all
// run on its one node.
func nativeV2BackupWorkloadsOnNode(plan generationartifact.VerifiedPlan, siteRef, nodeRef string) map[string]bool {
	if !architectureV2ModernPlan(plan) {
		return nil
	}
	onNode := map[string]bool{}
	for _, instance := range plan.ApplyRequirements().RuntimeInstances {
		if instance.WorkloadRef != "" && slices.Contains(instance.SiteRefs, siteRef) && slices.Contains(instance.NodeRefs, nodeRef) {
			onNode[instance.WorkloadRef] = true
		}
	}
	return onNode
}

// guardModernCloudBackupCommand refuses every backup subcommand on the Cloud
// member of a Modern Homelab before it reaches Owner custody or systemd,
// except the ones that need no workspace. B1 opens what the member may run.
func guardModernCloudBackupCommand(cmd *cobra.Command) error {
	if cmd == backupCmd {
		return nil
	}
	for current := cmd; current != nil && current != backupCmd; current = current.Parent() {
		if current.Parent() == backupCmd && (current.Name() == "init" || current.Name() == "emergency-restore") {
			return nil
		}
	}
	return requireModernBackupSource(getWorkDir(), specFile)
}

func init() {
	backupCmd.PersistentPreRunE = func(cmd *cobra.Command, args []string) error {
		if err := rootCmd.PersistentPreRunE(cmd, args); err != nil {
			return err
		}
		if err := guardModernCloudBackupCommand(cmd); err != nil {
			return machineAwareCommandError(cmd, err)
		}
		return nil
	}
}

// verifyArchitectureV2LocalBackupState is the owner-bound Verify of the backup
// commands. On the Home node of a Modern Homelab it verifies Home's Basement
// core and Home's applications on the plan scoped to Home, the scope
// `stackkit verify` uses there; the Cloud member has no local backup. Every
// other plan goes through verifyArchitectureV2LocalState unchanged.
func verifyArchitectureV2LocalBackupState(
	ctx context.Context,
	workspaceRoot string,
	plan generationartifact.VerifiedPlan,
	manifest generationartifact.ArtifactManifest,
	offline bool,
	appliedRequests ...runtimeexecutor.ExecutionRequest,
) (architectureV2OwnerVerifySummary, *architectureV2RuntimeVerifySummary, error) {
	if !architectureV2ModernPlan(plan) {
		return verifyArchitectureV2LocalState(ctx, workspaceRoot, plan, manifest, offline, appliedRequests...)
	}
	if len(appliedRequests) > 1 {
		return architectureV2OwnerVerifySummary{}, nil, errors.New("local Architecture v2 Verify accepts at most one applied runtime request")
	}
	var appliedRequest runtimeexecutor.ExecutionRequest
	if len(appliedRequests) == 1 {
		appliedRequest = appliedRequests[0]
	}
	local, err := loadArchitectureV2LocalExecution(workspaceRoot, time.Now())
	if err != nil {
		return architectureV2OwnerVerifySummary{}, nil, localApplyCustodyError(err)
	}
	if local.member != nil {
		return architectureV2OwnerVerifySummary{}, nil, newModernCloudBackupError()
	}
	ownerSummary, localBinding, err := verifyArchitectureV2OwnerCustody(workspaceRoot)
	if err != nil {
		return architectureV2OwnerVerifySummary{}, nil, err
	}
	scoped, err := local.scopedPlan(plan)
	if err != nil {
		return architectureV2OwnerVerifySummary{}, nil, err
	}
	return verifyArchitectureV2LocalBasementState(ctx, workspaceRoot, scoped, manifest, appliedRequest, ownerSummary, localBinding, offline)
}

// modernLocalLifecycleRefusal names the server a refused lifecycle command of
// a Modern Homelab runs on: the Cloud member has no local owner binding, the
// Home server runs only backup and Verify through it yet.
func modernLocalLifecycleRefusal(workspaceRoot string) error {
	if architectureV2WorkspaceIsMember(workspaceRoot) {
		return errors.New("the joined Cloud core has no local owner binding; verify its node with stackkit verify")
	}
	return actionableerror.WithDiagnostic(reasonModernLifecycleUnsupported, errModernLifecycleUnsupported)
}

// architectureV2ModernLocalBackup reports the local backup of this node of a
// Modern Homelab in Verify. It never fails Verify, as a Basement Kit's
// Verify does not; it only says what is protected. Home is backed up when its
// configuration follows the current Apply, its timer is enabled and active,
// and a snapshot of its repository is recorded; the Cloud member is not
// backed up until B1.
func architectureV2ModernLocalBackup(ctx context.Context, workspaceRoot string, binding localevidence.LocalBinding) architectureV2ModernOwnerSummary {
	summary := architectureV2ModernOwnerSummary{
		Owner: architectureV2ModernOwnerLocalBackup, SiteRef: binding.SiteRef, NodeRef: binding.NodeRef,
		Status: architectureV2ModernOwnerNotBackedUp,
	}
	if architectureV2WorkspaceIsMember(workspaceRoot) {
		summary.Message = modernCloudBackupMessage
		return summary
	}
	status := readArchitectureV2BackupStatus(ctx, workspaceRoot)
	switch {
	case status == nil:
		summary.Message = "no local backup is configured; run stackkit backup ensure"
		return summary
	case status.Reason != "":
		summary.Message = status.Reason
		return summary
	case len(status.Attention) != 0:
		summary.Message = strings.Join(status.Attention, " ")
		return summary
	case status.Configuration != backupBindingBound || status.Schedule != "enabled":
		summary.Message = "the local backup is " + status.Configuration + " and its schedule " + status.Schedule + "; run stackkit backup ensure"
		return summary
	}
	timer, err := localbackupschedule.New(localbackupschedule.Options{}).Status(ctx, workspaceRoot)
	if err != nil || !timer.Enabled || !timer.Active {
		summary.Message = "the backup schedule is configured, but its timer is not running; run stackkit backup ensure"
		return summary
	}
	if recorded, err := backuplifecycle.HasSnapshotAnchor(workspaceRoot); err != nil || !recorded {
		summary.Message = "the local backup is set up, but no snapshot has been taken yet; the schedule takes the first, or run stackkit backup run"
		return summary
	}
	if status.Photos != nil && len(status.Photos.Attention) != 0 {
		// Photos are copied beside the snapshot, never inside it.
		summary.Message = strings.Join(status.Photos.Attention, " ")
		return summary
	}
	if status.Photos != nil && slices.ContainsFunc(status.Photos.Photos, func(photo photoCopyStatus) bool { return photo.State == photoCopyPending }) {
		summary.Message = "the first copy of the photos is still running"
		return summary
	}
	summary.Status = architectureV2ModernOwnerBackedUp
	summary.Message = "the local backup follows the current Apply, its timer runs and a snapshot is recorded; it covers this server only"
	return summary
}

// refuseModernRestoreActivation refuses the live activation of a staged
// restore, and its recovery, on a Modern Homelab before any snapshot or lock.
// Its restore authority knows the Basement and Cloud Kit cores only and reads
// the whole plan, not the node's part; a staged restore still runs, and the
// staged data can be abandoned. Activation checks the loaded plan again.
func refuseModernRestoreActivation(workspace string) error {
	if err := requireModernBackupSource(workspace, specFile); err != nil {
		return err
	}
	if kit, err := loadWorkspaceKit(workspace); err != nil || kit != productkits.Modern {
		return nil
	}
	return modernRestoreActivationRefusal()
}

func modernRestoreActivationRefusal() error {
	return actionableerror.WithDiagnostic(reasonModernRestoreActivation, errors.New(reasonModernRestoreActivation+
		": on a Modern Homelab a staged restore cannot be activated into the live volumes yet; nothing was changed"))
}
