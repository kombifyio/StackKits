package user

import (
	"context"
	"errors"
	"fmt"
	"os/exec"
	"time"

	"github.com/kombifyio/stackkits/internal/backupcustody"
	"github.com/kombifyio/stackkits/internal/identity"
	"github.com/kombifyio/stackkits/internal/localevidence"
	"github.com/kombifyio/stackkits/internal/localowner"
	"github.com/kombifyio/stackkits/internal/remotereach"
	"github.com/spf13/cobra"
)

// Owner setup steps in their fixed order (homelab identity target section 5
// and 14.2): the identity origin is decided at init, before any passkey
// exists; the Owner then registers a passkey bound to it; then the recovery
// key and recovery code are shown once; then the Owner's first device is
// enrolled at home, so away confirmations have an enrolled device.
type ownerSetupStep struct {
	ID     string `json:"id"`
	Status string `json:"status"`
	Detail string `json:"detail,omitempty"`
}

func newOwnerSetupCommand(api householdAPI) *cobra.Command {
	return &cobra.Command{
		Use:   "setup",
		Short: "Show the ordered Owner setup: identity origin, Owner passkey, recovery key and code, first Owner device",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			root, err := workspaceRoot(cmd)
			if err != nil {
				return err
			}
			service, err := resolveHousehold(cmd, api)
			if err != nil {
				return err
			}
			steps := []ownerSetupStep{{ID: "identity-origin"}, {ID: "owner-passkey"}, {ID: "recovery-key-and-code"}, {ID: "first-owner-device"}}
			blocked := false
			mark := func(step *ownerSetupStep, done bool, doneDetail, nextDetail string) {
				switch {
				case blocked:
					step.Status = "waiting"
				case done:
					step.Status, step.Detail = "done", doneDetail
				default:
					step.Status, step.Detail, blocked = "next", nextDetail, true
				}
			}
			address, originErr := localevidence.LocalIdentityRuntimeAddress(root)
			origin := ""
			if originErr == nil {
				origin = address.PocketIDOrigin()
			}
			mark(&steps[0], originErr == nil, origin, "run stackkit init: the identity origin is fixed before the Owner passkey")
			if originErr != nil {
				for index := 1; index < len(steps); index++ {
					steps[index].Status = "waiting"
				}
			} else {
				activation, activationErr := service.OwnerActivationStatus(cmd.Context())
				switch {
				case activationErr == nil && activation.Status == localowner.OwnerActivationNotBound:
					mark(&steps[1], false, "", "run stackkit apply: Pocket ID must run before the Owner registers a passkey")
				case activationErr != nil:
					// Pocket ID is not reachable (a move quiesced the Core): the passkey
					// step is the next one, once the StackKit is applied again.
					mark(&steps[1], false, "", "Pocket ID cannot be read ("+activationErr.Error()+"); run stackkit apply")
				default:
					mark(&steps[1], activation.Status == localowner.OwnerActivationActive && activation.Origin == origin, activation.Origin, string(activation.Status)+"; run stackkit user owner activate --owner-approve")
				}
				if blocked {
					steps[2].Status, steps[3].Status = "waiting", "waiting"
					return writeOwnerSetup(cmd, steps)
				}
				recovery, recoveryErr := identity.LoadRecoveryStatus(root)
				if recoveryErr != nil {
					return recoveryErr
				}
				local, err := localowner.NewService(root)
				if err != nil {
					return err
				}
				movedAt, err := local.IdentityOriginMovedAt()
				if err != nil {
					return err
				}
				moved := !movedAt.IsZero()
				// A recovery set binds the identity origin it was written under:
				// after a move only a set of the current origin counts.
				// Recovery is done only once a written set binds the current
				// origin and the Owner confirmed the offline custody.
				readiness := identity.RecoverySetReadinessFor(recovery, origin)
				recoveryDone, recoveryNext := readiness.Ready, "run stackkit break-glass setup --owner-approve (the key and code are shown once)"
				recoveryDetail := "recovery key and code set up, code issued " + recovery.CodeIssuedAt.UTC().Format("2006-01-02")
				if recovery.SetIdentityOrigin != "" {
					recoveryDetail += "; recovery set for " + recovery.SetIdentityOrigin + " written " + recovery.SetWrittenAt.UTC().Format("2006-01-02")
				}
				switch {
				case !recovery.Configured:
				case recovery.AwaitsBrowser:
					recoveryNext = "confirm the recovery in the Homelab app, or start again here: run " + readiness.Next
				case moved && recovery.SetIdentityOrigin != origin:
					recoveryNext = "the identity origin moved to " + origin + " on " + movedAt.UTC().Format("2006-01-02") + ": write a recovery set that binds it (stackkit break-glass write)"
				case readiness.SetWritten && recovery.SetIdentityOrigin == origin && !readiness.Ready:
					recoveryNext = "store the recovery key and code offline, then run " + readiness.Next
				case !readiness.Ready:
					recoveryNext = "no recovery set is written for " + origin + ": run stackkit break-glass write"
				}
				mark(&steps[2], recoveryDone, recoveryDetail, recoveryNext)
				binding, bindingErr := localevidence.LoadOwnerRuntimeBinding(root)
				if bindingErr != nil && !errors.Is(bindingErr, localevidence.ErrOwnerRuntimeBindingMissing) {
					return bindingErr
				}
				var ownerDevice bool
				if bindingErr == nil {
					if _, ownerDevice, err = identity.CurrentOwnerDevice(root, binding.PocketIDSubject, time.Now()); err != nil {
						return err
					}
				}
				mark(&steps[3], ownerDevice, "an Owner device is enrolled", "sign in to the Homelab Hub with the Owner passkey (a device enrolled before an identity origin move belongs to the old origin; stackkit device bootstrap prints where)")
			}
			return writeOwnerSetup(cmd, steps)
		},
	}
}

func writeOwnerSetup(cmd *cobra.Command, steps []ownerSetupStep) error {
	if jsonOutput(cmd) {
		return writeJSON(cmd, map[string]any{"steps": steps})
	}
	for _, step := range steps {
		if _, err := fmt.Fprintf(cmd.OutOrStdout(), "%-24s %-8s %s\n", step.ID, step.Status, step.Detail); err != nil {
			return err
		}
	}
	return nil
}

// Include only readiness facts in the ordinary Guard status response. A
// missing observation stays absent, distinct from a known incomplete step.
func addOwnerReadiness(cmd *cobra.Command, activation localowner.OwnerActivation, data map[string]any) {
	root, err := workspaceRoot(cmd)
	if err != nil || activation.Status != localowner.OwnerActivationActive || activation.Origin == "" {
		return
	}
	address, err := localevidence.LocalIdentityRuntimeAddress(root)
	if err != nil || address.PocketIDOrigin() != activation.Origin {
		return
	}
	// Only a home server has a connector; a Cloud Kit is served by its public
	// edge, so it reports no remote reach of its own.
	if _, err := localevidence.LoadBasementRuntimeCustody(root); err == nil {
		ctx, cancel := context.WithTimeout(cmd.Context(), 10*time.Second)
		reach := remotereach.Host{Workspace: root, Run: runReadOnly}
		data["remoteReach"] = reach.Reach(ctx)
		// A homelab on its own domain has a way in for its applications and one
		// for the sign-in: name the one that does not work.
		var missing []string
		for _, part := range reach.Parts(ctx) {
			if part.State == remotereach.ReachDisconnected {
				missing = append(missing, part.Name)
			}
		}
		if len(missing) != 0 {
			data["remoteReachMissing"] = missing
		}
		cancel()
	}
	if companion, err := identity.HomeCompanionEnrollmentAddress(root); err == nil {
		data["companionAddress"] = companion
	}
	if recovery, err := identity.LoadRecoveryStatus(root); err == nil {
		readiness := identity.RecoverySetReadinessFor(recovery, activation.Origin)
		data["recoveryReady"] = readiness.Ready
		data["recovery"] = map[string]any{
			"action":        readiness.Action,
			"acknowledged":  readiness.Acknowledged,
			"verified":      readiness.SetVerification != "",
			"offServerCopy": readiness.OffServerCopy,
			// The copies in another location wait for the new key or do not
			// have it yet: until then the former one opens them.
			"copiesNeedFormerKey": backupcustody.NeedsFormerRecoveryKey(root, identity.RecoverySetupID(recovery.Recipient)),
		}
	}
	binding, err := localevidence.LoadOwnerRuntimeBinding(root)
	if err != nil || binding.PocketIDSubject == "" {
		return
	}
	if _, ready, err := identity.CurrentOwnerDevice(root, binding.PocketIDSubject, time.Now()); err == nil {
		data["ownerDeviceReady"] = ready
	}
}

func runReadOnly(ctx context.Context, name string, args ...string) ([]byte, error) {
	return exec.CommandContext(ctx, name, args...).Output() // #nosec G204 -- remotereach passes a constant docker read; no shell is used.
}
