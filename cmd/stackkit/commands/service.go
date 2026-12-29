package commands

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"time"

	"github.com/kombifyio/stackkits/internal/applicationlifecycle"
	"github.com/kombifyio/stackkits/internal/lifecyclemutation"
	"github.com/kombifyio/stackkits/internal/servicecontrol"
	"github.com/spf13/cobra"
)

var serviceCmd = newServiceCommand()

func newServiceCommand() *cobra.Command {
	command := &cobra.Command{
		Use:   "service",
		Short: "Control services declared by the active StackKits plan",
		Annotations: map[string]string{
			noDeployObservabilityAnnotation: "true",
		},
	}
	// Service keys come from the active plan: base, id (PocketID) and auth
	// (TinyAuth) are critical and cannot be stopped; coolify can.
	examples := map[string]string{
		servicecontrol.ActionStart: `  # Start a stopped service again
  stackkit service start coolify --owner-approve`,
		servicecontrol.ActionStop: `  # Stop a non-critical service; base, id and auth cannot be stopped
  stackkit service stop coolify --owner-approve`,
		servicecontrol.ActionRestart: `  # Restart the PocketID identity service
  stackkit service restart id --owner-approve

  # Restart the TinyAuth login gateway and print the result as JSON
  stackkit service restart auth --owner-approve --json`,
	}
	for _, action := range []string{servicecontrol.ActionStart, servicecontrol.ActionStop, servicecontrol.ActionRestart} {
		action := action
		var ownerApproved, outputJSON bool
		var expectedPlanHash string
		subcommand := &cobra.Command{
			Use:     action + " <service-key>",
			Short:   strings.ToUpper(action[:1]) + action[1:] + " one managed service",
			Example: examples[action],
			Args:    cobra.ExactArgs(1),
			RunE: func(cmd *cobra.Command, args []string) error {
				if action == servicecontrol.ActionRestart && cmd.Flags().Changed("expected-plan-hash") && !servicecontrol.ValidPlanHash(expectedPlanHash) {
					return machineAwareCommandError(cmd, &servicecontrol.Error{
						ReasonCode: servicecontrol.ReasonInvalidExpectedPlanHash,
						Message:    "expected-plan-hash must be a lowercase sha256 digest",
					})
				}
				return runServiceMutation(cmd, action, args[0], ownerApproved, outputJSON, expectedPlanHash)
			},
		}
		subcommand.Flags().BoolVar(&ownerApproved, "owner-approve", false, "Explicitly approve the owner-bound service mutation")
		subcommand.Flags().BoolVar(&outputJSON, "json", false, "Write the versioned service action result as JSON")
		if action == servicecontrol.ActionRestart {
			subcommand.Flags().StringVar(&expectedPlanHash, "expected-plan-hash", "", "Require the applied ResolvedPlan hash to match this sha256 digest immediately before restart")
		}
		bindRILPrimitive(subcommand, action+"-service")
		command.AddCommand(subcommand)
	}
	var tail int
	var cursor string
	var outputJSON bool
	logs := &cobra.Command{
		Use:   "logs <service-key>",
		Short: "Read bounded, redacted service logs",
		Example: `  # Read the last 50 redacted log entries of the TinyAuth login gateway
  stackkit service logs auth --tail 50

  # Read PocketID logs as JSON
  stackkit service logs id --json

  # Read the next page with the cursor the previous JSON result returned
  stackkit service logs id --json --cursor <cursor>`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			return runServiceLogs(cmd, args[0], tail, cursor, outputJSON)
		},
	}
	logs.Flags().IntVar(&tail, "tail", 100, "Number of redacted log entries to return (1..200)")
	logs.Flags().StringVar(&cursor, "cursor", "", "Opaque cursor from a previous result")
	logs.Flags().BoolVar(&outputJSON, "json", false, "Write the versioned service log page as JSON")
	command.AddCommand(logs)

	var seedID string
	var seedApproved, seedJSON bool
	pilotSeed := &cobra.Command{
		Use:    "pilot-log-seed <service-key>",
		Short:  "Seed the source-defined pilot test log line on one managed service",
		Hidden: true,
		Args:   cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			return runServicePilotLogSeed(cmd, args[0], seedID, seedApproved, seedJSON)
		},
	}
	pilotSeed.Flags().StringVar(&seedID, "seed-id", "", "Short token (8..64 of A-Z, a-z, 0-9, _, -) appended as pilot-seed=<id>")
	pilotSeed.Flags().BoolVar(&seedApproved, "owner-approve", false, "Explicitly approve the owner-bound pilot log seed")
	pilotSeed.Flags().BoolVar(&seedJSON, "json", false, "Write the versioned pilot log result as JSON")
	command.AddCommand(pilotSeed)

	var clearApproved, clearJSON bool
	pilotClear := &cobra.Command{
		Use:    "pilot-log-clear <service-key>",
		Short:  "Recreate the target component of one managed service to clear its pilot test log line",
		Hidden: true,
		Args:   cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			return runServicePilotLogClear(cmd, args[0], clearApproved, clearJSON)
		},
	}
	pilotClear.Flags().BoolVar(&clearApproved, "owner-approve", false, "Explicitly approve the owner-bound pilot log clear")
	pilotClear.Flags().BoolVar(&clearJSON, "json", false, "Write the versioned pilot log result as JSON")
	command.AddCommand(pilotClear)

	return command
}

func runServiceMutation(cmd *cobra.Command, action, serviceKey string, ownerApproved, outputJSON bool, expectedPlanHash string) error {
	if _, bound, err := (applicationlifecycle.Store{Workspace: getWorkDir()}).AdoptionBinding(serviceKey); err != nil {
		return machineAwareCommandError(cmd, err)
	} else if bound {
		if expectedPlanHash != "" {
			return machineAwareCommandError(cmd, &servicecontrol.Error{
				ReasonCode: servicecontrol.ReasonInvalidExpectedPlanHash,
				Message:    "expected-plan-hash is not supported for adopted applications",
			})
		}
		result, err := executeApplication(commandContext(cmd), getWorkDir(), serviceKey, "control", applicationOptions{action: action, approved: ownerApproved})
		if err != nil {
			return machineAwareCommandError(cmd, applicationCommandError(err))
		}
		return writeServiceJSON(cmd, result)
	}
	var result servicecontrol.Result
	var authority homeServiceAuthority
	workspace, absErr := filepath.Abs(workDir)
	if absErr != nil {
		return machineAwareCommandError(cmd, absErr)
	}
	// Resolve the applied plan (or retained signed Apply), check for an
	// unfinished later Apply, compare expectedPlanHash, and execute the
	// mutation under the single workspace lifecycle lock so an Apply cannot
	// finish or crash between inspection and mutation.
	err := lifecyclemutation.WithIdleMutation(workspace, lifecyclemutation.JoinRequest{}, func() error {
		var authErr error
		authority, authErr = serviceAuthorityForWorkspace(commandContext(cmd), workspace)
		if authErr != nil {
			return authErr
		}
		if authority.unfinishedApply {
			return &retainedServiceUnfinishedApplyError{appliedAt: authority.appliedAt}
		}
		var mutateErr error
		result, mutateErr = authority.controller.MutateLocked(commandContext(cmd), action, serviceKey, ownerApproved, expectedPlanHash)
		return mutateErr
	})
	if err != nil && action != servicecontrol.ActionRestart {
		// Hand off to the source release OUTSIDE the workspace lifecycle lock so
		// the child executable can acquire the lock without deadlocking.
		var serviceErr *servicecontrol.Error
		switch {
		case authority.retained && errors.As(err, &serviceErr) &&
			serviceErr.ReasonCode == servicecontrol.ReasonContractChanged &&
			sourceReleaseServiceAction(action, authority.currentErr):
			result, err = mutateServiceWithSourceRelease(commandContext(cmd), action, serviceKey, ownerApproved, authority.currentErr)
			authority.retained = false
		case authority.controller == nil && sourceReleaseServiceAction(action, err):
			result, err = mutateServiceWithSourceRelease(commandContext(cmd), action, serviceKey, ownerApproved, sourceReleaseActionCause(err))
		}
	}
	if err != nil {
		return machineAwareCommandError(cmd, err)
	}
	if authority.retained {
		result.Checks = append(result.Checks, servicecontrol.Check{
			Name:   "retained_apply_authority",
			Status: "ok",
			Detail: "last owner-signed Apply",
		})
	}
	if outputJSON {
		return writeServiceJSON(cmd, result)
	}
	if authority.retained {
		fmt.Fprintf(cmd.ErrOrStderr(), "Notice: using the last owner-signed Apply from %s because the current StackSpec did not verify.\n", authority.appliedAt.Format(time.RFC3339))
	}
	printSuccess("%s %s: desired=%s observed=%s", strings.Title(action), result.ServiceKey, result.DesiredState, result.ObservedState) //nolint:staticcheck // stable CLI wording
	return nil
}

func runServiceLogs(cmd *cobra.Command, serviceKey string, tail int, cursor string, outputJSON bool) error {
	if _, bound, err := (applicationlifecycle.Store{Workspace: getWorkDir()}).AdoptionBinding(serviceKey); err != nil {
		return machineAwareCommandError(cmd, err)
	} else if bound {
		return machineAwareCommandError(cmd, &servicecontrol.Error{ReasonCode: "service_logs_not_supported",
			Message: "adopted lifecycle does not admit logs; use application verify for current source evidence"})
	}
	authority, err := serviceAuthority(commandContext(cmd))
	if err != nil {
		return machineAwareCommandError(cmd, err)
	}
	result, err := authority.controller.Logs(commandContext(cmd), serviceKey, tail, cursor)
	if err != nil {
		return machineAwareCommandError(cmd, err)
	}
	if authority.unfinishedApply {
		fmt.Fprintf(cmd.ErrOrStderr(), "Warning: the last Apply on this server did not finish; showing logs from the earlier owner-signed Apply (%s).\n", authority.appliedAt.Format(time.RFC3339))
	} else if authority.retained {
		fmt.Fprintf(cmd.ErrOrStderr(), "Notice: showing logs from the last owner-signed Apply (%s) because the current StackSpec did not verify.\n", authority.appliedAt.Format(time.RFC3339))
	}
	if outputJSON {
		return writeServiceJSON(cmd, result)
	}
	for _, entry := range result.Entries {
		fmt.Fprintf(cmd.OutOrStdout(), "%s %s\n", entry.Timestamp.Format("2006-01-02T15:04:05.000Z07:00"), entry.Message)
	}
	return nil
}

func runServicePilotLogSeed(cmd *cobra.Command, serviceKey, seedID string, ownerApproved, outputJSON bool) error {
	if _, bound, err := (applicationlifecycle.Store{Workspace: getWorkDir()}).AdoptionBinding(serviceKey); err != nil {
		return machineAwareCommandError(cmd, err)
	} else if bound {
		return machineAwareCommandError(cmd, fmt.Errorf("adopted lifecycle does not admit pilot log seeding"))
	}
	workspace, absErr := filepath.Abs(workDir)
	if absErr != nil {
		return machineAwareCommandError(cmd, absErr)
	}
	var result servicecontrol.PilotLogResult
	var authority homeServiceAuthority
	err := lifecyclemutation.WithIdleMutation(workspace, lifecyclemutation.JoinRequest{}, func() error {
		var authErr error
		authority, authErr = serviceAuthorityForWorkspace(commandContext(cmd), workspace)
		if authErr != nil {
			return authErr
		}
		if authority.unfinishedApply {
			return &retainedServiceUnfinishedApplyError{appliedAt: authority.appliedAt}
		}
		var runErr error
		result, runErr = authority.controller.SeedPilotLogLocked(commandContext(cmd), serviceKey, seedID, ownerApproved)
		return runErr
	})
	if err != nil {
		return machineAwareCommandError(cmd, err)
	}
	if authority.retained {
		result.Checks = append(result.Checks, servicecontrol.Check{
			Name:   "retained_apply_authority",
			Status: "ok",
			Detail: "last owner-signed Apply",
		})
	}
	if outputJSON {
		return writeServiceJSON(cmd, result)
	}
	if authority.retained {
		fmt.Fprintf(cmd.ErrOrStderr(), "Notice: using the last owner-signed Apply from %s because the current StackSpec did not verify.\n", authority.appliedAt.Format(time.RFC3339))
	}
	printSuccess("Seeded pilot log on %s (%s): seed=%s observed=%s", result.ServiceKey, result.ComponentRef, result.SeedID, result.ObservedState)
	return nil
}

func runServicePilotLogClear(cmd *cobra.Command, serviceKey string, ownerApproved, outputJSON bool) error {
	if _, bound, err := (applicationlifecycle.Store{Workspace: getWorkDir()}).AdoptionBinding(serviceKey); err != nil {
		return machineAwareCommandError(cmd, err)
	} else if bound {
		return machineAwareCommandError(cmd, fmt.Errorf("adopted lifecycle does not admit pilot log clearing"))
	}
	workspace, absErr := filepath.Abs(workDir)
	if absErr != nil {
		return machineAwareCommandError(cmd, absErr)
	}
	var result servicecontrol.PilotLogResult
	var authority homeServiceAuthority
	err := lifecyclemutation.WithIdleMutation(workspace, lifecyclemutation.JoinRequest{}, func() error {
		var authErr error
		authority, authErr = serviceAuthorityForWorkspace(commandContext(cmd), workspace)
		if authErr != nil {
			return authErr
		}
		if authority.unfinishedApply {
			return &retainedServiceUnfinishedApplyError{appliedAt: authority.appliedAt}
		}
		var runErr error
		result, runErr = authority.controller.ClearPilotLogLocked(commandContext(cmd), serviceKey, ownerApproved)
		return runErr
	})
	if err != nil {
		return machineAwareCommandError(cmd, err)
	}
	if authority.retained {
		result.Checks = append(result.Checks, servicecontrol.Check{
			Name:   "retained_apply_authority",
			Status: "ok",
			Detail: "last owner-signed Apply",
		})
	}
	if outputJSON {
		return writeServiceJSON(cmd, result)
	}
	if authority.retained {
		fmt.Fprintf(cmd.ErrOrStderr(), "Notice: using the last owner-signed Apply from %s because the current StackSpec did not verify.\n", authority.appliedAt.Format(time.RFC3339))
	}
	printSuccess("Cleared pilot log on %s (%s): observed=%s", result.ServiceKey, result.ComponentRef, result.ObservedState)
	return nil
}

func serviceAuthority(ctx context.Context) (homeServiceAuthority, error) {
	workspace, err := filepath.Abs(workDir)
	if err != nil {
		return homeServiceAuthority{}, err
	}
	return serviceAuthorityForWorkspace(ctx, workspace)
}

func serviceAuthorityForWorkspace(ctx context.Context, workspace string) (homeServiceAuthority, error) {
	return inspectHomeServiceAuthority(ctx, workspace, specFile)
}

func commandContext(cmd *cobra.Command) context.Context {
	if cmd == nil || cmd.Context() == nil {
		return context.Background()
	}
	return cmd.Context()
}

func writeServiceJSON(cmd *cobra.Command, value any) error {
	encoder := json.NewEncoder(cmd.OutOrStdout())
	encoder.SetEscapeHTML(false)
	return encoder.Encode(value)
}
