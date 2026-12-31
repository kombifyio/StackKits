package commands

import (
	"context"
	"fmt"
	"strings"

	contract "github.com/kombifyio/stackkits/contracts/ownapplication"
	"github.com/kombifyio/stackkits/internal/ownapplication"
)

// bringBackOwnApplications starts the own applications again that the restored
// home names as running and this server has no container of. An ordinary Apply
// finds none and reads the records only.
func bringBackOwnApplications(ctx context.Context, workspace string, authority nativeV2AppliedAuthority) error {
	results, err := ownapplication.BringBack(ctx, workspace, func() (contract.Installation, error) {
		return ownApplicationInstallation(authority)
	})
	var names, reasons []string
	for _, result := range results {
		if result.Err != nil {
			names = append(names, result.Name)
			reasons = append(reasons, fmt.Sprintf("%s: %v", result.Name, result.Err))
			continue
		}
		printInfo("Own application %s runs again on its restored data", result.Name)
	}
	if len(names) != 0 {
		// Homelab reads the names in front of the reasons.
		return fmt.Errorf("own applications not running on this server yet: %s (%s)", strings.Join(names, ", "), strings.Join(reasons, "; "))
	}
	return err
}
