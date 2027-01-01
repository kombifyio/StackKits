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
// (brief B1a). Its Cloud server holds no Owner custody: since brief B1 it
// backs up the applications placed on it with the Kopia of its joined core,
// and signs its local backup records with its own member key. A Cloud member
// without a member key (not yet certified by Home) is not backed up.
const (
	reasonModernCloudBackupNotAvailable = "modern_cloud_backup_not_available"
	reasonModernLifecycleUnsupported    = "modern_lifecycle_unsupported"
	reasonModernRestoreActivation       = "modern_restore_activation_unsupported"

	modernCloudBackupMessage = reasonModernCloudBackupNotAvailable + ": this Cloud server of a Modern Homelab is not backed up yet; " +
		"the data of its applications is not protected, and the backup of the Home server does not cover it"
	modernLifecycleMessage = reasonModernLifecycleUnsupported + ": on the Home server of a Modern Homelab this command does not run yet; " +
		"application setup (`stackkit setup`, `stackkit retry-appsetup`), `stackkit backup` and `stackkit verify` do"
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
	if !architectureV2WorkspaceIsMember(workspace) || isModernCloudMember(workspace) {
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

// modernHomeBackupAdmission marks a backup caller that a Modern Homelab admits
// explicitly. On Home those are ensure, configure, run, status, schedule,
// staged restore and its abandonment, the restore drill, the photo copy that
// belongs to every backup run, the reading callers (stackkit status, Verify, the backup
// digest), and attaching Home's own off-site store, copying to it and reading
// that store. On the Cloud member they are the local backup, its schedule and
// status, a staged restore, the restore drill Home approved, the attached
// store and the copy. On both it is
// also the move of an application between them. Every other caller stays
// refused (closed by default), restore activation on both.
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
// except the ones that need no workspace. A certified member may run only the
// backup commands B1 admits; every other backup command keeps the closed
// refusal. A member without a certified key stays modern_cloud_backup_not_available,
// except backup target restore, which runs before the first Apply.
func guardModernCloudBackupCommand(cmd *cobra.Command) error {
	if cmd == backupCmd {
		return nil
	}
	if openingSealedRepositoryKey(cmd) && architectureV2WorkspaceIsMember(getWorkDir()) {
		return errors.New("the Owner's recovery key does not go to the Cloud server; open this copy on Home")
	}
	for current := cmd; current != nil && current != backupCmd; current = current.Parent() {
		if current.Parent() == backupCmd && (current.Name() == "init" || current.Name() == "emergency-restore") {
			return nil
		}
	}
	if err := requireModernBackupSource(getWorkDir(), specFile); err != nil {
		// A Cloud member brings its application volumes back before the first
		// Apply, including one whose member key is not certified yet.
		if restoringCloudMemberVolumes(cmd) && architectureV2WorkspaceIsMember(getWorkDir()) {
			return nil
		}
		if movingMemberApplication(cmd) && architectureV2WorkspaceIsMember(getWorkDir()) {
			return errors.New("the key of this Cloud server is not certified for the plan it holds; run fleet certify-member-key on Home with its key request and fleet import-member-key here, then repeat this command")
		}
		return err
	}
	if isModernCloudMember(getWorkDir()) && !modernCloudMemberBackupAllowed(cmd) {
		return errors.New("the joined Cloud core has no local owner binding; verify its node with stackkit verify")
	}
	return nil
}

// openingSealedRepositoryKey is backup target open-key. It runs on Home only.
func openingSealedRepositoryKey(cmd *cobra.Command) bool {
	parent := cmd.Parent()
	return cmd.Name() == "open-key" && parent != nil && parent.Name() == "target" && parent.Parent() == backupCmd
}

// restoringCloudMemberVolumes is backup target restore, which a Cloud member
// runs before its first Apply.
func restoringCloudMemberVolumes(cmd *cobra.Command) bool {
	parent := cmd.Parent()
	return cmd.Name() == "restore" && parent != nil && parent.Name() == "target" && parent.Parent() == backupCmd
}

// movingMemberApplication is the member's part of moving one application between
// it and its Home. A transfer to or from another deployment stays refused.
func movingMemberApplication(cmd *cobra.Command) bool {
	if cmd.Parent() != backupCmd {
		return false
	}
	switch cmd.Name() {
	case "transfer-configuration", "relocate-target", "transfer-export", "transfer-serve", "transfer-push", "transfer-fetch",
		"transfer-prepare", "transfer-import", "transfer-recover", "transfer-resume", "transfer-withdraw", "relocate-finish", "relocate-abort":
		return true
	}
	return false
}

// modernCloudMemberBackupAllowed is the backup surface B1 admits on a
// certified Cloud member: local backup, its schedule, status, the attached
// store and the copy to it, a staged restore, moving an application from or to
// its Home, and bringing the application volumes back from the remote copy.
func modernCloudMemberBackupAllowed(cmd *cobra.Command) bool {
	for current := cmd; current != nil; current = current.Parent() {
		parent := current.Parent()
		if parent == nil {
			return false
		}
		if parent == backupCmd {
			switch current.Name() {
			case "configure", "status", "run", "ensure", "schedule", "restore":
				return true
			default:
				return movingMemberApplication(current)
			}
		}
		if parent.Parent() == backupCmd && parent.Name() == "target" {
			switch current.Name() {
			case "import", "recipient", "status", "copy", "restore":
				return true
			default:
				return false
			}
		}
	}
	return false
}

func init() {
	backupCmd.PersistentPreRunE = func(cmd *cobra.Command, args []string) error {
		if err := rootCmd.PersistentPreRunE(cmd, args); err != nil {
			return err
		}
		if err := admitBackupDataProfile(getWorkDir()); err != nil {
			return machineAwareCommandError(cmd, err)
		}
		if err := guardModernCloudBackupCommand(cmd); err != nil {
			return machineAwareCommandError(cmd, err)
		}
		return nil
	}
}

// admitBackupDataProfile refuses a backup command that runs with another data
// profile than the home has. A StackSpec that cannot be read is left to the
// command, because a restore starts without one.
func admitBackupDataProfile(wd string) error {
	if _, version, handled, err := classifyArchitectureV2ExecutionSpec(wd, specFile); handled && version.IsV2() {
		return err
	}
	return nil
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
		// The Cloud member backs up its own applications with the Kopia of
		// its joined core (brief B1): verify its member custody and, when
		// live, the joined core it runs.
		if !isModernCloudMember(workspaceRoot) {
			return architectureV2OwnerVerifySummary{}, nil, newModernCloudBackupError()
		}
		ownerSummary, localBinding, err := verifyArchitectureV2OwnerCustody(workspaceRoot)
		if err != nil || offline {
			return ownerSummary, nil, err
		}
		runtime, err := verifyArchitectureV2JoinedCloudState(ctx, workspaceRoot, appliedRequest, localBinding)
		return ownerSummary, runtime, err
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
// Home server runs only application setup, backup and Verify through it yet.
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
	if architectureV2WorkspaceIsMember(workspaceRoot) && !isModernCloudMember(workspaceRoot) {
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
// restore, and its recovery, on both servers of a Modern Homelab before any
// snapshot or lock. Its restore authority knows the Basement and Cloud Kit
// cores only and reads the whole plan, not the node's part; a staged restore
// still runs, and the staged data can be abandoned. Activation checks the
// loaded plan again.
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
