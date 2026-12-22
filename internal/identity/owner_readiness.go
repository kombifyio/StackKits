package identity

import (
	"time"

	"github.com/kombifyio/stackkits/internal/localowner"
)

// CurrentOwnerDevice returns an active device for this Owner on the current
// identity origin. A previously approved device can be expired or predate a
// domain move. Neither is evidence that the Owner can approve a new device.
func CurrentOwnerDevice(root, subject string, now time.Time) (HomeDevice, bool, error) {
	service, err := localowner.NewService(root)
	if err != nil {
		return HomeDevice{}, false, err
	}
	movedAt, err := service.IdentityOriginMovedAt()
	if err != nil {
		return HomeDevice{}, false, err
	}
	devices, err := ListHomeDevices(root)
	if err != nil {
		return HomeDevice{}, false, err
	}
	device, ok := currentOwnerDevice(devices, subject, movedAt, now)
	return device, ok, nil
}

func currentOwnerDevice(devices []HomeDevice, subject string, movedAt, now time.Time) (HomeDevice, bool) {
	for _, device := range devices {
		if device.AccountSubject == subject && device.Active(now) && device.Approval.PendingUntil == nil &&
			device.EnrolledAt.After(movedAt) && !device.EnrolledAt.After(now) &&
			!device.LastUsedAt.Before(device.EnrolledAt) && !device.LastUsedAt.After(now) &&
			(device.Approval.Mode == HomeApprovalHome || device.Approval.Mode == HomeApprovalOwnDevice || device.Approval.Mode == HomeApprovalOwner ||
				device.Approval.Mode == HomeApprovalFirstDevice || device.Approval.Mode == HomeApprovalOwnerReturn) {
			return device, true
		}
	}
	return HomeDevice{}, false
}
