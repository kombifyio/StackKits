package commands

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"

	"github.com/kombifyio/stackkits/internal/backuplifecycle"
	"github.com/kombifyio/stackkits/internal/confinedfs"
	"github.com/kombifyio/stackkits/internal/lifecyclemutation"
	"github.com/kombifyio/stackkits/internal/localbackupruntime"
	"github.com/kombifyio/stackkits/internal/localevidence"
	"github.com/kombifyio/stackkits/internal/restoreactivation"
	"github.com/spf13/cobra"
)

func configureApplicationTransferControlCommands() {
	target := &cobra.Command{Use: "transfer-target", Short: "Issue a signed receiving-node admission for a private age identity", Args: machineAwareNoArgs, RunE: runApplicationTransferTarget}
	target.Flags().String("identity-file", "", "Existing private receiving age identity (default: a new node-held identity)")
	target.Flags().String("expected-plan-hash", "", "Exact receiving candidate Plan hash")
	target.Flags().String("candidate-spec", "", "Managed node: the Homelab-approved receiving candidate StackSpec to persist and generate")
	target.Flags().String("source-owner", "", "Managed node: the source Owner the Homelab receive capability names")
	target.Flags().String("expected-spec-hash", "", "Managed node: the exact current intent the receiving candidate was authored from")
	target.Flags().String("portable-configuration-digest", "", "Managed node: the canonical digest of the portable application configuration the receiving candidate carries")
	target.Flags().String("capability", "", "Managed node: Homelab capability for this exact receiving admission")
	finish := &cobra.Command{Use: "transfer-finish", Short: "Retire selected source intent after signed destination activation and retain all source data", Args: machineAwareNoArgs, RunE: runApplicationTransferFinish}
	for _, f := range []string{"source-receipt", "target-outcome", "target-fingerprint", "candidate-output", "inventory"} {
		finish.Flags().String(f, "", "Exact existing transfer/source retirement input")
	}
	finish.Flags().String("capability", "", "Homelab capability for the exact Advanced held transfer retirement")
	finish.Flags().Bool("owner-approve", false, "Approve source intent retirement while preserving data")
	backupCmd.AddCommand(target, finish)
	abort := &cobra.Command{Use: "transfer-abort", Short: "Hold the receiving application stopped and issue signed abort evidence", Args: machineAwareNoArgs, RunE: runApplicationTransferAbort}
	for _, f := range []string{"source-receipt", "source-owner", "source-fingerprint", "transfer-id", "archive-sha256", "expected-plan-hash"} {
		abort.Flags().String(f, "", "Exact admitted transfer/target authority")
	}
	abort.Flags().String("candidate-output", "", "New candidate path for Advanced target abort retirement")
	abort.Flags().String("inventory", "", "Existing local inventory for selected target intent retirement")
	abort.Flags().String("capability", "", "Homelab capability for the exact Advanced held target retirement")
	abort.Flags().Bool("owner-approve", false, "Stop and hold only the receiving application closure")
	resume := &cobra.Command{Use: "transfer-resume", Short: "Resume held source only after independently verified stopped-destination evidence", Args: machineAwareNoArgs, RunE: runApplicationTransferResume}
	for _, f := range []string{"source-receipt", "target-outcome", "target-fingerprint"} {
		resume.Flags().String(f, "", "Exact original transfer and stopped-target proof")
	}
	resume.Flags().Bool("owner-approve", false, "Resume the retained original application after verified target stop")
	backupCmd.AddCommand(abort, resume)
}

func readApplicationTransferControlSource(cmd *cobra.Command) (backuplifecycle.ApplicationTransferExportReceipt, backuplifecycle.ApplicationTransfer, error) {
	values := map[string]string{}
	for _, name := range []string{"source-receipt", "source-owner", "source-fingerprint", "transfer-id", "archive-sha256"} {
		values[name], _ = cmd.Flags().GetString(name)
		if values[name] == "" {
			return backuplifecycle.ApplicationTransferExportReceipt{}, backuplifecycle.ApplicationTransfer{}, errors.New("receiving abort requires all exact source admission flags")
		}
	}
	raw, err := os.ReadFile(values["source-receipt"])
	if err != nil {
		return backuplifecycle.ApplicationTransferExportReceipt{}, backuplifecycle.ApplicationTransfer{}, err
	}
	var receipt backuplifecycle.ApplicationTransferExportReceipt
	if err = json.Unmarshal(raw, &receipt); err != nil {
		return receipt, backuplifecycle.ApplicationTransfer{}, err
	}
	t, err := backuplifecycle.VerifyApplicationTransferExportReceipt(receipt, values["source-owner"], values["source-fingerprint"], values["transfer-id"], values["archive-sha256"])
	if err != nil {
		return receipt, t, err
	}
	return receipt, t, requireApplicationTransferPeer(getWorkDir(), t.Destination.StackID, values["source-owner"], values["source-fingerprint"])
}

func runApplicationTransferAbort(cmd *cobra.Command, _ []string) error {
	return stopReceivingApplication(cmd, retireAbortedApplicationTransferTarget)
}

func runApplicationRelocationAbort(cmd *cobra.Command, _ []string) error {
	return stopReceivingApplication(cmd, restoreRelocatedDestinationIntent)
}

func runApplicationTransferResume(cmd *cobra.Command, _ []string) error {
	approved, _ := cmd.Flags().GetBool("owner-approve")
	sourcePath, _ := cmd.Flags().GetString("source-receipt")
	outcomePath, _ := cmd.Flags().GetString("target-outcome")
	fingerprint, _ := cmd.Flags().GetString("target-fingerprint")
	if !approved || sourcePath == "" || outcomePath == "" || fingerprint == "" {
		return errors.New("source resume requires source receipt, independently pinned signed stopped-target outcome and --owner-approve")
	}
	raw, err := os.ReadFile(sourcePath) // #nosec G304 -- The local transfer workflow selects the StackSpec and its own generated intent/outcome files.
	if err != nil {
		return err
	}
	var receipt backuplifecycle.ApplicationTransferExportReceipt
	if err = json.Unmarshal(raw, &receipt); err != nil {
		return err
	}
	if receipt.Export.Manifest.ApplicationTransfer == nil {
		return errors.New("no source transfer")
	}
	signer, err := localevidence.LoadApplicationTransferSigner(getWorkDir())
	if err != nil {
		return err
	}
	t, err := backuplifecycle.VerifyApplicationTransferExportReceipt(receipt, signer.OwnerRef, signer.Fingerprint, receipt.Export.Manifest.ApplicationTransfer.ID, receipt.Export.ArchiveSHA256)
	if err != nil {
		return err
	}
	raw, err = os.ReadFile(outcomePath) // #nosec G304 -- The local transfer workflow selects the StackSpec and its own generated intent/outcome files.
	if err != nil {
		return err
	}
	var outcome backuplifecycle.ApplicationTransferOutcome
	if err = json.Unmarshal(raw, &outcome); err != nil {
		return err
	}
	if err = backuplifecycle.VerifyApplicationTransferOutcome(outcome, t, fingerprint); err != nil {
		return err
	}
	if err = requireApplicationTransferPeer(getWorkDir(), t.Destination.StackID, t.Destination.OwnerRef, fingerprint); err != nil {
		return err
	}
	if outcome.State != "stopped" {
		return errors.New("source cannot resume while receiving operation may be active or unknown")
	}
	workloads, err := backuplifecycle.ReadApplicationTransferHold(getWorkDir(), receipt.SourceOperationID, t.ID)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(admitModernHomeBackup(cmd.Context()), backupLongOperationTimeout)
	defer cancel()
	current, err := inspectNativeV2BackupAuthorityForRequest(ctx, getWorkDir(), specFile)
	if err != nil {
		return err
	}
	if current.Lineage != t.Lineage {
		return errors.New("source lineage changed while transfer was held")
	}
	if err = requireRelocationInsideModern(current.WorkspaceRoot, current.Plan, t.Destination.OwnerRef); err != nil {
		return err
	}
	closure, err := restoreactivation.ApplicationTransferProjection(current.WorkspaceRoot, current.Plan, current.AppliedAuthority.Manifest, workloads, current.Policy)
	if err != nil {
		return err
	}
	custody, err := nativeBackupApplicationCustody(current, closure)
	if err != nil {
		return err
	}
	bindings, err := nativeBackupApplicationBindings(ctx, current)
	if err != nil {
		return err
	}
	persistent, err := restoreactivation.ApplicationTransferPersistentWorkloads(current.Policy, workloads)
	if err != nil {
		return err
	}
	runtime, err := localbackupruntime.NewApplicationSnapshotRuntime(getWorkDir(), current.Policy, custody, persistent, bindings...)
	if err != nil {
		return err
	}
	if err = runtime.BindApplicationTransferClosure(closure, custody); err != nil {
		return err
	}
	if err = runtime.BindApplicationTransferResume(t.ID); err != nil {
		return err
	}
	backup, err := backuplifecycle.NewCreator().Create(getWorkDir(), runtime)
	if err != nil {
		return err
	}
	canonical, err := json.Marshal(outcome)
	if err != nil {
		return err
	}
	sum := sha256.Sum256(canonical)
	join, err := currentLifecycleMutationJoin("backup transfer-resume")
	if err != nil {
		return err
	}
	err = lifecyclemutation.WithSnapshotMutationContext(ctx, getWorkDir(), join, receipt.SourceOperationID, func(read context.Context) error {
		if e := backup.RecordApplicationTransferOutcome(receipt.SourceOperationID, t.ID, "sha256:"+hex.EncodeToString(sum[:]), "stopped"); e != nil {
			return e
		}
		_, e := backup.Run(read, backuplifecycle.RunInput{OwnerRef: current.OwnerRef, AuthorityRef: current.AuthorityRef, Lineage: current.Lineage, PolicyArtifact: current.PolicyArtifact, OperationID: receipt.SourceOperationID, ProtectRecovery: true, Workloads: persistent})
		return e
	})
	if err != nil {
		return err
	}
	return json.NewEncoder(cmd.OutOrStdout()).Encode(map[string]string{"transferId": t.ID, "sourceState": "resumed-after-verified-target-stop"})
}

// Atomic no-replace publication keeps a crash from exposing a partial signed
// proof or candidate. The existing confined filesystem owns the parent handle.
func writeApplicationTransferFile(output string, data []byte) error {
	target, err := filepath.Abs(output)
	if err != nil {
		return err
	}
	root, err := confinedfs.Open(filepath.Dir(target))
	if err != nil {
		return err
	}
	defer root.Close()
	view, err := root.View(".")
	if err != nil {
		return err
	}
	result, err := view.WriteAtomic0600NoReplace(filepath.Base(target), data)
	if err != nil {
		return err
	}
	if !result.Installed || !result.FileSynced {
		return errors.New("transfer evidence was not durably installed")
	}
	return root.VerifyPathIdentity()
}
