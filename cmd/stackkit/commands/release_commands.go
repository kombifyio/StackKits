package commands

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/kombifyio/stackkits/internal/actionableerror"
	"github.com/kombifyio/stackkits/internal/applicationlifecycle"
	"github.com/kombifyio/stackkits/internal/architecturev2"
	"github.com/kombifyio/stackkits/internal/backuplifecycle"
	"github.com/kombifyio/stackkits/internal/generationartifact"
	"github.com/kombifyio/stackkits/internal/lifecyclemutation"
	"github.com/kombifyio/stackkits/internal/localowner"
	"github.com/kombifyio/stackkits/internal/releaseindex"
	"github.com/kombifyio/stackkits/internal/servicecontrol"
	"github.com/kombifyio/stackkits/internal/upgradelifecycle"
	"github.com/spf13/cobra"
	"golang.org/x/mod/semver"
)

var (
	publicUpgradeTo                string
	publicUpgradeDryRun            bool
	publicUpgradeJSON              bool
	publicUpgradeRecover           string
	publicUpgradeForward           bool
	publicUpgradeOwnerApprove      bool
	newUpgradeInspectionRunner     = func() upgradelifecycle.Runner { return upgradelifecycle.ExecRunner{} }
	newCurrentUpgradeInspection    = currentUpgradeInspection
	inspectPublishedV012Current    = inspectPublishedV012CurrentGeneration
	inspectPublishedV011Current    = inspectPublishedV011CurrentGeneration
	inspectPublishedV010Current    = inspectPublishedV010CurrentGeneration
	inspectPublishedV09Current     = inspectPublishedV09CurrentGeneration
	inspectPublishedV08Current     = inspectPublishedV08CurrentGeneration
	inspectPublicUpgradeTarget     = inspectVerifiedPublicUpgradeTarget
	preparePublicUpgradeCheckpoint = createPublicUpgradeCheckpoint
	installPublicUpgradeRelease    = func(ctx context.Context, source releaseindex.Source, attestations releaseindex.AttestationVerifier, resolution releaseindex.Resolution, workspace string) (releaseindex.Receipt, error) {
		return (releaseindex.Installer{Source: source, Attestations: attestations}).Install(ctx, resolution, workspace)
	}
	executePublicUpgradeTransaction = runPublicUpgradeTransaction
	beginPublicUpgradeMutation      = func(
		workspace string,
		prepare func() (lifecyclemutation.BeginRequest, error),
	) (publicUpgradeLifecycleSession, error) {
		return lifecyclemutation.BeginUpgradePrepared(workspace, func() (lifecyclemutation.BeginRequest, error) {
			if err := servicecontrol.RequireUpgradeStartAllowed(workspace); err != nil {
				return lifecyclemutation.BeginRequest{}, err
			}
			return prepare()
		})
	}
)

type publicUpgradeCheckpoint struct {
	OperationID              string                          `json:"operationId"`
	KopiaAnchorID            string                          `json:"kopiaAnchorId"`
	ExecutorStateSnapshotID  string                          `json:"executorStateSnapshotId"`
	ApplicationLifecyclePlan generationartifact.VerifiedPlan `json:"-"`
}

type releaseCommandResult struct {
	Kit           string                       `json:"kit"`
	Version       string                       `json:"version"`
	Channel       releaseindex.Channel         `json:"channel"`
	Platform      releaseindex.Platform        `json:"platform"`
	Asset         string                       `json:"asset"`
	ArchiveSHA256 string                       `json:"archiveSha256"`
	InstallDir    string                       `json:"installDir,omitempty"`
	Receipt       *releaseindex.Receipt        `json:"receipt,omitempty"`
	Inspection    *upgradelifecycle.Inspection `json:"inspection,omitempty"`
	Checkpoint    *publicUpgradeCheckpoint     `json:"checkpoint,omitempty"`
	Transaction   *publicUpgradeTransaction    `json:"transaction,omitempty"`
	Policy        *publicUpgradePolicy         `json:"upgradePolicy,omitempty"`
	DryRun        bool                         `json:"dryRun"`
	ApplyInvoked  bool                         `json:"applyInvoked"`
	// Lifecycle is the account of the application setup after the upgrade.
	Lifecycle *lifecycleTiersReport `json:"lifecycle,omitempty"`
}

// publicUpgradeRecoveryResult is the recovered transaction and the account of
// the application setup that followed it.
type publicUpgradeRecoveryResult struct {
	publicUpgradeTransaction
	Lifecycle *lifecycleTiersReport `json:"lifecycle,omitempty"`
}

// publicUpgradePolicy is the admitted CUE-owned upgradePolicy of the
// workspace kit. A preview policy names the protections the transaction
// takes before target Apply: the Kopia snapshot anchor and the executor-state
// rollback anchor, behind explicit Owner approval.
type publicUpgradePolicy struct {
	Support                    string `json:"support"`
	OwnerApprovalRequired      bool   `json:"ownerApprovalRequired"`
	SnapshotRequired           bool   `json:"snapshotRequired"`
	RollbackAnchorRequired     bool   `json:"rollbackAnchorRequired"`
	LiveVolumeCutoverAvailable bool   `json:"liveVolumeCutoverAvailable"`
}

func newPublicUpgradeCmd(deprecatedAlias bool) *cobra.Command {
	command := &cobra.Command{
		Use:   "upgrade",
		Short: "Resolve and install a verified StackKit release",
		Annotations: map[string]string{
			noDeployObservabilityAnnotation: "true",
		},
		Long: `Resolve a public StackKit release from GitHub, verify its archive,
SPDX SBOM, GitHub OIDC/Sigstore attestation, and cached trusted root, then
atomically install it under .stackkit/releases/. Without --to the target is the
newest regular release. When that release is incomplete the command stops; it
never takes an older one, and it never moves a homelab to an older release.

With --dry-run it generates the verified target only in a bounded shadow
workspace and reports a canonical plan/artifact diff. Without --dry-run it
first inspects that target, creates a native Kopia snapshot plus an
owner-signed executor-state recovery checkpoint, stages and verifies the
rollback data without activating it, and only then installs and executes the
exact target generate/apply/verify transaction. When the target fails, the home
returns by itself to the prior release. After target Apply the data from before
the upgrade is copied back and read back first, so the prior release never opens
data the target may have changed; what was written after the restore point is
discarded. Data of applications installed through the Marketplace stays as it
is. A return that cannot start changes nothing, and the same command finishes
the target instead. Once a return has begun, the home stays stopped until it is
complete; the same command or --recover finishes it. A target that passed its
checks is never returned: if only the end of the upgrade is missing, the same
command or --recover completes it and applies nothing.
Run the same command again to finish an interrupted upgrade: before target
Apply it is taken back and starts afresh, after it the exact signed target
Apply and Verify run again, or those of a newer requested release.
A return that was itself interrupted is finished as a return, and the command
ends there: start the upgrade again when you want it.
--recover returns one named operation to the prior release. After target Apply
that puts the data from the restore point back and discards what was written
since, so it needs --owner-approve and names the time of the restore point. It
first asks the target whether it works: one that passes its checks is kept, and
one that cannot be asked changes nothing. With --forward recovery
finishes the operation instead, and with --to it does so with a newer verified
release. A return that has begun cannot go forward any more.
A completed target commit keeps its success proof for explicit finalization.
Fresh upgrades require support in the embedded CUE Kit policy, and a kit whose
policy requires Owner approval upgrades only with --owner-approve (--dry-run
needs none); recovery of an existing operation follows its signed journal and
checkpoint.`,
		Example: `  # Verify the newest stable release and preview its plan and artifact diff without applying it
  stackkit upgrade --dry-run

  # Upgrade to the newest stable release
  stackkit upgrade --owner-approve

  # Upgrade to the newest beta prerelease
  stackkit upgrade --to channel:beta --owner-approve

  # Recover an interrupted upgrade by its lifecycle operation ID
  stackkit upgrade --recover <operation-id>

  # Finish an upgrade interrupted after target Apply with its exact target release
  stackkit upgrade --recover <operation-id> --forward

  # Finish it with a newer verified release instead
  stackkit upgrade --recover <operation-id> --forward --to vX.Y.Z`,
		RunE: runPublicUpgrade,
	}
	if deprecatedAlias {
		command.Deprecated = "use stackkit upgrade"
	}
	command.Flags().StringVar(&publicUpgradeTo, "to", "latest", "Target: latest, vX.Y.Z, or channel:stable|beta|edge. With --recover --forward: a newer release that finishes the operation.")
	command.Flags().BoolVar(&publicUpgradeDryRun, "dry-run", false, "Verify and inspect target generation in a bounded shadow workspace without applying it.")
	command.Flags().BoolVar(&publicUpgradeJSON, "json", false, "Emit stackkit.command-result/v1 JSON.")
	command.Flags().StringVar(
		&publicUpgradeRecover, "recover", "",
		"Explicitly recover one exact interrupted lifecycle operation ID.",
	)
	command.Flags().BoolVar(
		&publicUpgradeOwnerApprove, "owner-approve", false,
		"Approve this fresh upgrade; required when the kit's upgrade policy requires Owner approval. With --recover: approve that data written since the restore point is discarded.",
	)
	bindRILPrimitive(command, "update-service")
	command.Flags().BoolVar(
		&publicUpgradeForward, "forward", false,
		"With --recover: approve finishing an operation interrupted after target Apply by rerunning its exact target Apply and Verify.",
	)
	return command
}

// refusePublicUpgradeDowngrade keeps a homelab on its release when the resolved
// target is older, for example while a newer release is not a regular one yet.
func refusePublicUpgradeDowngrade(workspace, requestedSpec, target string) error {
	running, err := currentGenerationSourceHint(workspace, requestedSpec)
	if err != nil {
		return err
	}
	if running != "" && semver.Compare(target, running) < 0 {
		return fmt.Errorf("this homelab already runs StackKits %s, and %s is older; nothing was changed", running, target)
	}
	return nil
}

func init() {
	rootCmd.AddCommand(newPublicUpgradeCmd(false))
	kitCmd.AddCommand(newPublicUpgradeCmd(true))
}

func runPublicUpgrade(cmd *cobra.Command, _ []string) error {
	ctx := cmd.Context()
	if ctx == nil {
		ctx = context.Background()
	}
	workspace := getWorkDir()
	if publicUpgradeForward && strings.TrimSpace(publicUpgradeRecover) == "" {
		return errors.New("--forward requires --recover <operation-id>")
	}
	if !publicUpgradeDryRun {
		if err := localowner.RequireNoOpenDomainChange(workspace); err != nil {
			return machineAwareCommandError(cmd, err)
		}
	}
	if strings.TrimSpace(publicUpgradeRecover) != "" {
		if publicUpgradeDryRun || (cmd.Flags().Changed("to") && !publicUpgradeForward) {
			return errors.New("--recover cannot be combined with --dry-run, or with --to without --forward")
		}
		retargetTo := ""
		if cmd.Flags().Changed("to") {
			if retargetTo = strings.TrimSpace(publicUpgradeTo); retargetTo == "" {
				return errors.New("--to with --recover --forward requires a release")
			}
		}
		recoverProgress := startUpgradeProgressHeartbeat(
			"Recovering the StackKit upgrade. This can take several minutes.",
			"Still recovering upgrade",
		)
		defer recoverProgress.Stop()
		recovery, recoverErr := recoverPublicUpgradeOperation(
			ctx, workspace, specFile, strings.TrimSpace(publicUpgradeRecover),
			publicUpgradeForward, retargetTo, publicUpgradeOwnerApprove,
		)
		var serviceErr *servicecontrol.Error
		if errors.As(recoverErr, &serviceErr) && serviceErr.ReasonCode == servicecontrol.ReasonServiceStopped {
			return machineAwareCommandError(cmd, recoverErr)
		}
		var lifecycle *lifecycleTiersReport
		if recoverErr == nil {
			lifecycle = followRecoveredUpgrade(ctx, workspace, recovery)
		}
		if publicUpgradeJSON {
			if writeErr := writeCommandResultStatus(
				cmd, cmd.CommandPath(),
				map[bool]string{true: "success", false: "failed"}[recoverErr == nil],
				publicUpgradeRecoveryResult{publicUpgradeTransaction: recovery, Lifecycle: lifecycle},
			); writeErr != nil {
				return errors.Join(recoverErr, writeErr)
			}
		} else if recoverErr == nil {
			_, _ = fmt.Fprintf(
				cmd.OutOrStdout(),
				"Recovered lifecycle operation %s: %s\n",
				recovery.OperationID, recovery.Rollback.Status,
			)
			if stopped := recovery.Rollback.ContainersNotRestarted; len(stopped) != 0 {
				_, _ = fmt.Fprintf(cmd.OutOrStdout(), "Containers outside StackKits %s\n", notRestartedText(stopped))
			}
		}
		return recoverErr
	}
	kit, err := loadWorkspaceKit(workspace)
	if err != nil {
		return fmt.Errorf("load StackKit identity before upgrade admission: %w", err)
	}
	policy, err := admitPublicUpgradeKit(kit, publicUpgradeDryRun, publicUpgradeOwnerApprove)
	if err != nil {
		return machineAwareCommandError(cmd, err)
	}
	if !publicUpgradeDryRun {
		if err := servicecontrol.RequireUpgradeStartAllowed(workspace); err != nil {
			return machineAwareCommandError(cmd, err)
		}
		progress := startUpgradeProgressHeartbeat(
			"Upgrading the StackKit. Saving a rollback snapshot, applying the new release and checking it can take several minutes; the applications stop while the snapshot is taken, while the release is applied, or if a rollback restores earlier data.",
			"Still upgrading",
		)
		defer progress.Stop()
	}
	if !publicUpgradeDryRun {
		reportUpgradeStep("Resolving the target StackKit release.")
	}
	source := newPublicReleaseSource()
	resolution, err := (releaseindex.Resolver{
		Source: source, Attestations: newPublicAttestationVerifier(),
	}).Resolve(ctx, releaseindex.ResolveRequest{
		Kit: kit, Target: publicUpgradeTo, OS: runtime.GOOS, Arch: runtime.GOARCH,
	})
	if err != nil {
		return fmt.Errorf("resolve public StackKit release: %w", err)
	}
	result := releaseCommandResult{
		Kit: kit, Version: resolution.Asset.Version, Channel: resolution.Asset.Channel,
		Platform: resolution.Asset.Platform, Asset: resolution.Asset.Archive.Name,
		ArchiveSHA256: resolution.Asset.Archive.SHA256, DryRun: publicUpgradeDryRun,
		Policy: &policy,
	}
	if !publicUpgradeDryRun {
		done, resumeErr := resumeInterruptedPublicUpgrade(ctx, workspace, specFile, kit, resolution, &result)
		if resumeErr != nil {
			return failPublicUpgrade(cmd, result, resumeErr)
		}
		if done {
			result.Lifecycle = followUpgrade(ctx, workspace, result.Version)
			return reportPublicUpgrade(cmd, result, policy)
		}
	}
	if err := refusePublicUpgradeDowngrade(workspace, specFile, resolution.Asset.Version); err != nil {
		return machineAwareCommandError(cmd, err)
	}
	var bridge publicUpgradeBridge
	current, compatible, currentErr := inspectPublishedV012Current(
		ctx, workspace, specFile, kit, resolution,
	)
	if currentErr != nil {
		return fmt.Errorf("inspect published v0.12 current generation: %w", currentErr)
	}
	if !compatible {
		current, compatible, currentErr = inspectPublishedV011Current(
			ctx, workspace, specFile, kit, resolution,
		)
	}
	if currentErr != nil {
		return fmt.Errorf("inspect published v0.11 current generation: %w", currentErr)
	}
	if !compatible {
		current, compatible, currentErr = inspectPublishedV010Current(
			ctx, workspace, specFile, kit, resolution,
		)
		if currentErr != nil {
			return fmt.Errorf("inspect published v0.10 current generation: %w", currentErr)
		}
	}
	if !compatible {
		current, compatible, currentErr = inspectPublishedV09Current(
			ctx, workspace, specFile, kit, resolution,
		)
		if currentErr != nil {
			return fmt.Errorf("inspect published v0.9 current generation: %w", currentErr)
		}
	}
	if !compatible {
		current, compatible, currentErr = inspectPublishedV08Current(
			ctx, workspace, specFile, kit, resolution,
		)
		if currentErr != nil {
			return fmt.Errorf("inspect published v0.8 current generation: %w", currentErr)
		}
	}
	if !compatible {
		// Keep source Plan proof on its sealed Inventory; the target separately
		// receives the full current Inventory after checkpoint admission.
		attested, attestedErr := inspectAttestedCurrentGeneration(
			ctx, workspace, specFile, kit, resolution, !publicUpgradeDryRun, true,
		)
		if attestedErr != nil {
			return fmt.Errorf("inspect attested current generation: %w", attestedErr)
		}
		if attested.Enabled {
			bridge = attested
			current = attested.Current
			if publicUpgradeDryRun {
				return errors.New("cross-release authority requires a checkpointed live upgrade")
			}
		} else {
			current, currentErr = newCurrentUpgradeInspection(ctx, workspace, specFile)
			if currentErr != nil {
				return fmt.Errorf("inspect authoritative current generation: %w", currentErr)
			}
		}
	}
	attestations := newPublicAttestationVerifier()
	var inspection upgradelifecycle.Inspection
	if !bridge.Enabled {
		if !publicUpgradeDryRun {
			reportUpgradeStep("Checking the target release in a temporary workspace (generating and planning).")
		}
		var inspectErr error
		inspection, inspectErr = inspectPublicUpgradeTarget(
			ctx, source, attestations, newUpgradeInspectionRunner(),
			resolution, workspace, specFile, current,
		)
		if inspectErr != nil {
			return fmt.Errorf("inspect verified StackKit upgrade: %w", inspectErr)
		}
		result.Inspection = &inspection
	}
	if !publicUpgradeDryRun {
		if !bridge.Enabled {
			if err := downloadPublicUpgradeImages(ctx, inspection.Images); err != nil {
				return machineAwareCommandError(cmd, fmt.Errorf("nothing was changed: %w", err))
			}
		}
		var checkpoint publicUpgradeCheckpoint
		var receipt releaseindex.Receipt
		mutation, mutationErr := beginPublicUpgradeMutation(
			workspace,
			func() (lifecyclemutation.BeginRequest, error) {
				// The checkpoint stops every application for its data snapshot.
				// Download the target first, so a slow or broken download costs
				// no interruption.
				reportUpgradeStep("Installing the verified target release files.")
				installed, installErr := installPublicUpgradeRelease(
					ctx, source, attestations, resolution, workspace,
				)
				if installErr != nil {
					return lifecyclemutation.BeginRequest{}, fmt.Errorf(
						"install verified StackKit release: %w", installErr,
					)
				}
				if bridge.Enabled {
					// The same holds for the target's inspection and images. The
					// checkpoint reads neither.
					reportUpgradeStep("Checking the target release in a temporary workspace (generating and planning).")
					var inspectErr error
					inspection, inspectErr = inspectPublicUpgradeTarget(
						ctx, releaseindex.NewInstalledAssetSource(source, resolution.Asset, installed.InstallDir),
						attestations, newUpgradeInspectionRunner(),
						resolution, workspace, specFile, current,
					)
					if inspectErr != nil {
						return lifecyclemutation.BeginRequest{}, fmt.Errorf(
							"inspect verified StackKit upgrade: %w", inspectErr,
						)
					}
					result.Inspection = &inspection
					if imageErr := downloadPublicUpgradeImages(ctx, inspection.Images); imageErr != nil {
						return lifecyclemutation.BeginRequest{}, fmt.Errorf("nothing was changed: %w", imageErr)
					}
				}
				reportUpgradeStep("Preparing the rollback checkpoint: checking the local backup and taking a pre-upgrade snapshot.")
				prepared, checkpointErr := preparePublicUpgradeCheckpoint(
					ctx, workspace, kit, resolution,
				)
				if checkpointErr != nil {
					return lifecyclemutation.BeginRequest{}, fmt.Errorf(
						"create pre-upgrade rollback checkpoint: %w", checkpointErr,
					)
				}
				if checkpointErr := prepared.validate(); checkpointErr != nil {
					return lifecyclemutation.BeginRequest{}, checkpointErr
				}
				snapshot, loadErr := loadPublicUpgradeRecoveryCheckpoint(
					workspace, prepared.ExecutorStateSnapshotID,
				)
				if loadErr != nil {
					return lifecyclemutation.BeginRequest{}, fmt.Errorf(
						"load exact upgrade recovery checkpoint: %w", loadErr,
					)
				}
				var targetExecutableDigest string
				if executableErr := withPublicUpgradeInstalledExecutable(
					ctx, installed, func(path string) error {
						var digestErr error
						targetExecutableDigest, digestErr = executableFileSHA256(path)
						return digestErr
					},
				); executableErr != nil {
					return lifecyclemutation.BeginRequest{}, fmt.Errorf(
						"bind exact target lifecycle executable: %w", executableErr,
					)
				}
				checkpoint = prepared
				receipt = installed
				return lifecyclemutation.BeginRequest{
					OperationID: prepared.OperationID,
					OwnerRef:    snapshot.OwnerRef,
					Checkpoint: lifecyclemutation.CheckpointAuthority{
						ExecutorStateSnapshotID: prepared.ExecutorStateSnapshotID,
						KopiaAnchorID:           prepared.KopiaAnchorID,
					},
					Target: lifecyclemutation.ReleaseAuthority{
						Version:          architectureV2ComponentVersion(installed.Version),
						ArchiveSHA256:    "sha256:" + installed.ArchiveSHA256,
						ExecutableSHA256: targetExecutableDigest,
					},
					Prior: priorReleaseAuthority(snapshot),
				}, nil
			},
		)
		if mutationErr != nil {
			return machineAwareCommandError(cmd, fmt.Errorf("begin exclusive lifecycle mutation: %w", mutationErr))
		}
		defer mutation.Close()
		var applicationLifecycleRuns []architectureV2ApplicationLifecycleRun
		if len(checkpoint.ApplicationLifecyclePlan.Canonical()) != 0 {
			applicationLifecycleRuns, mutationErr = beginArchitectureV2ApplicationLifecycles(
				workspace,
				checkpoint.ApplicationLifecyclePlan,
				"upgrade",
				"stackkit.upgrade",
				"",
				time.Now().UTC(),
			)
			if mutationErr != nil {
				return fmt.Errorf("begin application upgrade lifecycle: %w", mutationErr)
			}
		}
		result.Checkpoint = &checkpoint
		result.InstallDir = receipt.InstallDir
		result.Receipt = &receipt
		transaction, transactionErr := executePublicUpgradeTransaction(
			ctx, workspace, specFile, receipt, inspection, checkpoint, mutation,
		)
		result.Transaction = &transaction
		result.ApplyInvoked = transaction.Target.ApplyInvoked
		if len(applicationLifecycleRuns) != 0 {
			resultRef, resultDigest, persistErr := persistPublicUpgradeApplicationLifecycleResult(
				workspace, transaction,
			)
			if persistErr != nil {
				transactionErr = requireArchitectureV2ApplicationLifecycleRecovery(
					workspace,
					applicationLifecycleRuns,
					"upgrade transaction completed without durable application owner evidence",
					"urn:stackkit:upgrade-operation:"+checkpoint.OperationID,
					time.Now().UTC(),
					errors.Join(transactionErr, persistErr),
				)
			} else {
				snapshotRef, snapshotErr := backuplifecycle.SnapshotAnchorEvidenceRef(
					checkpoint.KopiaAnchorID,
				)
				evidence := []applicationlifecycle.Evidence{
					{
						Kind: "snapshot-anchor", Ref: snapshotRef,
						Digest: checkpoint.KopiaAnchorID,
					},
					{Kind: "upgrade-result", Ref: resultRef, Digest: resultDigest},
					{
						Kind: "owner-observation", Ref: resultRef + "#success-proof",
						Digest: resultDigest,
					},
				}
				if snapshotErr != nil {
					transactionErr = requireArchitectureV2ApplicationLifecycleRecovery(
						workspace,
						applicationLifecycleRuns,
						"upgrade snapshot evidence could not be bound",
						resultRef,
						time.Now().UTC(),
						errors.Join(transactionErr, snapshotErr),
					)
				} else if transactionErr == nil {
					transactionErr = succeedArchitectureV2ApplicationLifecycles(
						workspace, applicationLifecycleRuns, evidence, time.Now().UTC(),
					)
				} else if transaction.Status == "rolled-back" && transaction.Rollback.Verified {
					evidence[2].Ref = resultRef + "#verified-rollback"
					transactionErr = recoverArchitectureV2ApplicationLifecycles(
						workspace,
						applicationLifecycleRuns,
						"upgrade target failed and the prior runtime was restored and verified",
						resultRef,
						evidence,
						time.Now().UTC(),
						transactionErr,
					)
				} else {
					transactionErr = requireArchitectureV2ApplicationLifecycleRecovery(
						workspace,
						applicationLifecycleRuns,
						"upgrade failed without a verified automatic recovery",
						resultRef,
						time.Now().UTC(),
						transactionErr,
					)
				}
			}
		}
		if transactionErr != nil {
			return failPublicUpgrade(cmd, result, transactionErr)
		}
		// The set-up steps take the lifecycle lock themselves, and the settled
		// upgrade would hold it until this function returns.
		if closeErr := mutation.Close(); closeErr != nil {
			reportBackupBaseline(backupBaselineResult{}, closeErr)
		} else {
			reportUpgradeStep("Setting up the upgraded applications and local backup.")
			result.Lifecycle = followUpgrade(ctx, workspace, receipt.Version)
		}
	}
	return reportPublicUpgrade(cmd, result, policy)
}

// failPublicUpgrade reports a failed upgrade. Past target Apply the same
// command finishes it, so the owner needs no recovery command.
func failPublicUpgrade(cmd *cobra.Command, result releaseCommandResult, cause error) error {
	if result.Transaction == nil {
		return machineAwareCommandError(cmd, cause)
	}
	if publicUpgradeJSON {
		return errors.Join(cause, writeCommandResultStatus(cmd, cmd.CommandPath(), "failed", result))
	}
	out := cmd.OutOrStdout()
	_, _ = fmt.Fprintf(out, "Upgrade failed during %s; rollback status: %s\n",
		result.Transaction.FailedPhase, result.Transaction.Rollback.Status)
	switch result.Transaction.Rollback.Status {
	case publicUpgradeRollbackDataRequired, publicUpgradeRollbackCommitRequired:
		_, _ = fmt.Fprintf(out, "Your data is kept. To finish this upgrade, %s.\n", publicUpgradeRepeatHint)
	case publicUpgradeRollbackDataRestored:
		_, _ = fmt.Fprintf(out, "%s runs again with the data saved before the update.\n", result.Transaction.Rollback.PriorReleaseVersion)
		if stopped := result.Transaction.Rollback.ContainersNotRestarted; len(stopped) != 0 {
			_, _ = fmt.Fprintf(out, "Containers outside StackKits %s\n", notRestartedText(stopped))
		}
	case publicUpgradeRollbackFailed:
		if !result.Transaction.Rollback.begun {
			_, _ = fmt.Fprintf(out, "The return to the previous release did not start. Your data is kept. To finish this upgrade, %s.\n", publicUpgradeRepeatHint)
			break
		}
		_, _ = fmt.Fprintf(out, "The return to the previous release is not finished, and the home may be stopped until it is. The data from before the update is kept. To finish the return, %s.\n", publicUpgradeRepeatHint)
	}
	return cause
}

func reportPublicUpgrade(cmd *cobra.Command, result releaseCommandResult, policy publicUpgradePolicy) error {
	if publicUpgradeJSON {
		return writeCommandResult(cmd, cmd.CommandPath(), result)
	}
	if publicUpgradeDryRun {
		_, err := fmt.Fprintf(cmd.OutOrStdout(), "Inspected verified %s %s (%s, %s/%s)\nAsset: %s\nSHA-256: %s\nPlan changed: %t\nArtifacts: %d\nUpgrade policy: %s (Owner approval required: %t, Kopia snapshot anchor required: %t, executor-state rollback anchor required: %t)\nApply: not invoked\n",
			result.Kit, result.Version, result.Channel, result.Platform.OS, result.Platform.Arch,
			result.Asset, result.ArchiveSHA256, result.Inspection.Plan.Changed, len(result.Inspection.Artifacts),
			policy.Support, policy.OwnerApprovalRequired, policy.SnapshotRequired, policy.RollbackAnchorRequired)
		return err
	}
	_, err := fmt.Fprintf(cmd.OutOrStdout(), "Upgraded and verified %s %s from %s\nRollback checkpoint: %s (Kopia %s)\nApply: completed\n",
		result.Kit, result.Version, result.InstallDir,
		result.Checkpoint.ExecutorStateSnapshotID, result.Checkpoint.KopiaAnchorID)
	if err == nil && !runningRelease(result.Version) {
		_, err = fmt.Fprintf(cmd.OutOrStdout(), "This server's stackkit command is still the previous release. Update it to work with the upgraded homelab, then carry its backup forward:\n  curl -sSL https://install.stackkit.cc | STACKKIT_CLI_ONLY=1 STACKKIT_RELEASE_VERSION=v%s sh\n  stackkit backup ensure\n", strings.TrimPrefix(result.Version, "v"))
	}
	return err
}

// admitPublicUpgradeKit enforces the CUE-owned kit upgrade policy before any
// release resolution or lifecycle mutation: the kit must support a fresh
// upgrade, and a mutating upgrade of a kit that requires Owner approval needs
// --owner-approve. Recovery of an already-authorized operation is handled
// before this fresh-upgrade admission.
func admitPublicUpgradeKit(kit string, dryRun, ownerApproved bool) (publicUpgradePolicy, error) {
	definition, err := architecturev2.EmbeddedKitDefinition(strings.TrimSpace(kit))
	if err != nil {
		return publicUpgradePolicy{}, fmt.Errorf("load CUE-owned upgrade policy for %q: %w", kit, err)
	}
	raw, ok := definition["upgradePolicy"].(map[string]any)
	if !ok {
		return publicUpgradePolicy{}, fmt.Errorf("CUE-owned upgrade policy for %q is missing", kit)
	}
	support, ok := raw["support"].(string)
	if !ok || strings.TrimSpace(support) == "" {
		return publicUpgradePolicy{}, fmt.Errorf("CUE-owned upgrade policy for %q has no support level", kit)
	}
	policy := publicUpgradePolicy{Support: strings.TrimSpace(support)}
	for field, value := range map[string]*bool{
		"ownerApprovalRequired":      &policy.OwnerApprovalRequired,
		"snapshotRequired":           &policy.SnapshotRequired,
		"rollbackAnchorRequired":     &policy.RollbackAnchorRequired,
		"liveVolumeCutoverAvailable": &policy.LiveVolumeCutoverAvailable,
	} {
		if *value, ok = raw[field].(bool); !ok {
			return publicUpgradePolicy{}, fmt.Errorf("CUE-owned upgrade policy for %q has no %s", kit, field)
		}
	}
	switch policy.Support {
	case "preview":
		// The transaction always takes both recovery anchors; a preview
		// policy that waived either is not the governed transaction.
		if !policy.SnapshotRequired || !policy.RollbackAnchorRequired {
			return publicUpgradePolicy{}, fmt.Errorf("CUE-owned preview upgrade policy for %q must require the snapshot and rollback anchors", kit)
		}
		if policy.OwnerApprovalRequired && !dryRun && !ownerApproved {
			return publicUpgradePolicy{}, actionableerror.WithDiagnostic("upgrade_owner_approval_required",
				fmt.Errorf("StackKit %q upgrades only with explicit Owner approval (--owner-approve)", kit))
		}
		return policy, nil
	case "unsupported":
		return publicUpgradePolicy{}, actionableerror.WithDiagnostic("upgrade_kit_unsupported",
			fmt.Errorf("StackKit %q does not support public upgrades (upgradePolicy.support=%q)", kit, support))
	default:
		return publicUpgradePolicy{}, fmt.Errorf("CUE-owned upgrade policy for %q has unsupported support level %q", kit, support)
	}
}

func (checkpoint publicUpgradeCheckpoint) validate() error {
	switch {
	case !publicUpgradeOperationIDPattern.MatchString(checkpoint.OperationID):
		return fmt.Errorf("operation ID must be canonical")
	case !nativeV2BackupDigestPattern.MatchString(checkpoint.KopiaAnchorID):
		return fmt.Errorf("Kopia anchor ID must be a canonical sha256 digest")
	case !nativeV2BackupDigestPattern.MatchString(checkpoint.ExecutorStateSnapshotID):
		return fmt.Errorf("executor-state snapshot ID must be a canonical sha256 digest")
	default:
		return nil
	}
}

func inspectVerifiedPublicUpgradeTarget(
	ctx context.Context,
	source releaseindex.Source,
	attestations releaseindex.AttestationVerifier,
	runner upgradelifecycle.Runner,
	resolution releaseindex.Resolution,
	workspace string,
	requestedSpec string,
	current generationartifact.PlanInspection,
) (upgradelifecycle.Inspection, error) {
	_, inventoryPath, err := locateArchitectureV2Inventory(workspace, "")
	if err != nil {
		return upgradelifecycle.Inspection{}, err
	}
	var inventoryRelative string
	if inventoryPath != "" {
		inventoryRelative, err = filepath.Rel(workspace, inventoryPath)
		if err != nil {
			return upgradelifecycle.Inspection{}, err
		}
	}
	pinned, err := currentPlanInventoryDocument(workspace, current.OutputRoot)
	if err != nil {
		return upgradelifecycle.Inspection{}, err
	}
	// The node agent may have updated its operations executable since that plan.
	// The target's plan names the current one, and an executable that is another
	// one still ends the upgrade here, before anything changed.
	if pinned, _, err = currentOperationsInventory(workspace, pinned); err != nil {
		return upgradelifecycle.Inspection{}, fmt.Errorf("nothing was changed: %w", err)
	}
	ctx, cancel := context.WithTimeout(ctx, publicUpgradeCheckLimit)
	defer cancel()
	return (upgradelifecycle.Inspector{
		Source: source, Attestations: attestations, Runner: runner, Timeout: publicUpgradeCheckLimit,
		InventoryPath:   filepath.ToSlash(inventoryRelative),
		PinnedInventory: pinned,
	}).Inspect(ctx, resolution, workspace, requestedSpec, current)
}

// currentPlanInventoryDocument returns the Inventory document the persisted
// current plan was generated from, or nil when the plan recorded none. The
// shadow inspection and the target execution resolve this document, with only the
// current digests of the operations executables: the workspace file carries the
// latest re-attested free-space sample instead.
func currentPlanInventoryDocument(workspace, outputRoot string) ([]byte, error) {
	root := strings.TrimSpace(outputRoot)
	if root == "" {
		root = "."
	}
	raw, err := os.ReadFile(filepath.Join(workspace, filepath.FromSlash(root), ".stackkit", "resolved-plan.json")) // #nosec G304 -- This reads the admitted generation output root in the local CLI workspace.
	if err != nil {
		return nil, fmt.Errorf("read the current persisted plan for the pinned upgrade Inventory: %w", err)
	}
	document, err := sealedPlanInventory(raw)
	if err != nil {
		return nil, fmt.Errorf("decode the current persisted plan Inventory: %w", err)
	}
	return document, nil
}

func currentUpgradeInspection(ctx context.Context, workspace, requestedSpec string) (generationartifact.PlanInspection, error) {
	var inspection generationartifact.PlanInspection
	options := architectureV2ExecutionCLIOptions{
		context: ctx,
		inspectionSink: func(value generationartifact.PlanInspection) error {
			inspection = value
			return nil
		},
	}
	handled, err := newArchitectureV2ExecutionGate().preflight(workspace, requestedSpec, architectureV2Plan, options)
	if err != nil {
		return generationartifact.PlanInspection{}, err
	}
	if !handled {
		return generationartifact.PlanInspection{}, fmt.Errorf("upgrade inspection requires the authoritative Architecture v2 generation closure")
	}
	return inspection, nil
}
