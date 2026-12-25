package commands

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/kombifyio/stackkits/internal/lifecyclemutation"
	"github.com/kombifyio/stackkits/internal/upgradelifecycle"
)

// Every phase of an upgrade has its own limit. How long an upgrade takes in
// total follows from the home's data and its line, so no limit covers more than
// one phase. The limits only end a phase that hangs; an earlier caller deadline
// still applies, and an upgrade it cuts off is finished by the same command.
const (
	// publicUpgradeDataLimit covers the snapshot, and again its verified copy.
	publicUpgradeDataLimit = 4 * time.Hour
	// publicUpgradeCheckLimit covers one Generate, Plan or Verify.
	publicUpgradeCheckLimit = 30 * time.Minute
	// publicUpgradeApplyLimit covers one Apply; its own steps have shorter ones.
	publicUpgradeApplyLimit = 3 * time.Hour
	// publicUpgradeImageLimit covers the download of one image.
	publicUpgradeImageLimit = 2 * time.Hour
	// publicUpgradeRollbackLimit covers the return of the prior data, which has
	// the data limit of its own, and the replay of the prior release.
	publicUpgradeRollbackLimit = publicUpgradeDataLimit + 4*time.Hour
)

// publicUpgradeDataContext bounds a phase that copies the home's data.
func publicUpgradeDataContext(ctx context.Context) (context.Context, context.CancelFunc) {
	if ctx == nil {
		ctx = context.Background()
	}
	return context.WithTimeout(
		withNativeV2BackupDataLimit(ctx, publicUpgradeDataLimit), publicUpgradeDataLimit,
	)
}

// publicUpgradeRollbackContext detaches a rollback from the failed upgrade's
// cancellation. It ends by the command deadline its caller recorded, so that it
// reports its outcome instead of being killed.
func publicUpgradeRollbackContext(ctx context.Context) (context.Context, context.CancelFunc) {
	deadline := time.Now().Add(publicUpgradeRollbackLimit)
	if command, named := lifecyclemutation.CommandDeadline(ctx); named && command.Before(deadline) {
		deadline = command
	}
	return context.WithDeadline(context.WithoutCancel(ctx), deadline)
}

// runPublicUpgradeStep runs one release command within its own limit.
func runPublicUpgradeStep(
	ctx context.Context,
	runner upgradelifecycle.Runner,
	limit time.Duration,
	binary string,
	args []string,
	workspace string,
) ([]byte, error) {
	stepContext, cancel := context.WithTimeout(ctx, limit)
	defer cancel()
	output, err := runner.Run(stepContext, binary, args, workspace)
	if err != nil && ctx.Err() == nil && errors.Is(stepContext.Err(), context.DeadlineExceeded) {
		return nil, fmt.Errorf("did not finish within %s: %w", limit, err)
	}
	return output, err
}
