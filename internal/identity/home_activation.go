package identity

import (
	"slices"
	"time"

	"github.com/kombifyio/stackkits/internal/householdapps"
)

// HomeAppsToActivate are the apps of account that the Owner opens only on a
// device that was connected in the home network, and that device is not one yet:
// it was let in from outside, or the request names no device. Once the device
// proved home (CompleteEnrollmentAtHome) they open at home and away like every
// other app. A registry that cannot be read holds them back, and so does a
// joined server, which has none.
func HomeAppsToActivate(root, account, device string, now time.Time) []string {
	groups, _ := HomeAccountGroups(root, account, now)
	apps := householdapps.AtHomeApps(groups)
	if len(apps) == 0 {
		return nil
	}
	if registry, err := loadHomeDeviceRegistry(root); err == nil && device != "" {
		if entry, ok := findHomeDevice(registry.Devices, device); ok && entry.Active(now) &&
			entry.AccountSubject == account && entry.Approval.Mode == HomeApprovalHome {
			return nil
		}
	}
	return apps
}

// homeAppToActivate reports whether service waits for this device to come home.
func homeAppToActivate(root, service string, caller HomeAuthentication, now time.Time) bool {
	return slices.Contains(HomeAppsToActivate(root, caller.Subject, caller.Device, now), service)
}
