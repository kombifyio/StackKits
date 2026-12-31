package hostperipheral

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"slices"

	"github.com/kombifyio/stackkits/internal/confinedfs"
)

type Status string

const (
	Healthy           Status = "healthy"
	Disconnected      Status = "disconnected"
	PortChanged       Status = "port_changed"
	ConflictBusy      Status = "conflict_busy"
	ConflictDuplicate Status = "conflict_duplicate"
	OwnerChanged      Status = "owner_changed"
)

type Health struct {
	ID       string
	Status   Status
	Observed *Device
}

type ZigbeeRequest struct {
	Identity
	OwnerApproved bool
	Reader        HostReader
}

type Passthrough struct {
	HostPath string
	Target   string
}

type Assignment struct {
	ID string
	Identity
	Passthrough Passthrough
}

var (
	ErrConsent         = errors.New("owner approval required")
	ErrUnstable        = errors.New("select a Zigbee coordinator with a verified by-id link, serial and port")
	ErrUnverifiedOwner = errors.New("verify existing integration reservations before assigning a coordinator")
	ErrNotAssigned     = errors.New("no assignment for this by-id path")
)

// Assess by serial AND stable link. A replacement behind the same link, a
// lost link or a changed hardware identity cannot inherit an assignment.
func assess(id Identity, inv Inventory) (Health, error) {
	h := Health{ID: id.ByIDPath, Status: Disconnected}
	for i := range inv.Devices {
		d := &inv.Devices[i]
		if d.ByIDPath != id.ByIDPath && d.Serial != id.Serial {
			continue
		}
		if d.Duplicate || h.Observed != nil {
			h.Status = ConflictDuplicate
			return h, nil
		}
		h.Observed = d
	}
	d := h.Observed
	switch {
	case d == nil:
	case d.Owner != "":
		h.Status = OwnerChanged
	case d.Busy:
		h.Status = ConflictBusy
	case inv.Claims == nil:
		return Health{}, ErrUnverifiedOwner
	case d.Serial != id.Serial || d.VendorID != id.VendorID || d.ProductID != id.ProductID || d.ByIDPath != id.ByIDPath || d.Capability != CapabilityZigbee:
		// Keep the original reservation disconnected.
	case d.DeviceNode != id.DeviceNode || d.USBPortPath != id.USBPortPath:
		h.Status = PortChanged
	default:
		h.Status = Healthy
	}
	return h, nil
}

// AssignZigbee reserves the approved observation. Its by-id path is the ID
// used for rebind and release. A second assign cannot update a saved port.
func AssignZigbee(ctx context.Context, workspace string, req ZigbeeRequest) (Assignment, error) {
	return bind(ctx, workspace, req, false)
}

// RebindZigbee approves a new location for the same physical coordinator.
func RebindZigbee(ctx context.Context, workspace string, req ZigbeeRequest) (Assignment, error) {
	return bind(ctx, workspace, req, true)
}

func bind(ctx context.Context, workspace string, req ZigbeeRequest, rebind bool) (Assignment, error) {
	if !req.OwnerApproved {
		return Assignment{}, ErrConsent
	}
	if !req.stable() {
		return Assignment{}, ErrUnstable
	}
	err := withAssignments(ctx, workspace, func(saved []Identity) ([]Identity, error) {
		idx := indexByID(saved, req.ByIDPath)
		if rebind && idx < 0 {
			return nil, ErrNotAssigned
		}
		for i, old := range saved {
			if i != idx && overlaps(old, req.Identity) {
				return nil, fmt.Errorf("already reserved: %s", ConflictDuplicate)
			}
		}
		inv, err := Discover(ctx, req.Reader)
		if err != nil {
			return nil, err
		}
		h, err := assess(req.Identity, inv)
		if err != nil {
			return nil, err
		}
		if h.Status != Healthy {
			return nil, fmt.Errorf("cannot assign Zigbee coordinator: %s", h.Status)
		}
		if !rebind {
			if idx >= 0 {
				return nil, errors.New("already assigned; approve a rebind to change the port")
			}
			return append(saved, req.Identity), nil
		}
		old, err := assess(saved[idx], inv)
		if err != nil {
			return nil, err
		}
		if old.Status != PortChanged {
			return nil, fmt.Errorf("rebind requires the original coordinator on a changed port, got %s", old.Status)
		}
		saved[idx] = req.Identity
		return saved, nil
	})
	if err != nil {
		return Assignment{}, err
	}
	return Assignment{ID: req.ByIDPath, Identity: req.Identity, Passthrough: Passthrough{HostPath: req.ByIDPath, Target: "/dev/zigbee"}}, nil
}

// CheckHealth is observation only. Even a matching serial on a new port
// must go through a fresh, explicitly approved rebind.
func CheckHealth(ctx context.Context, workspace string, reader HostReader) ([]Health, error) {
	var reports []Health
	err := withAssignments(ctx, workspace, func(saved []Identity) ([]Identity, error) {
		if len(saved) == 0 {
			return nil, nil
		}
		inv, err := Discover(ctx, reader)
		if err != nil {
			return nil, err
		}
		for _, id := range saved {
			h, err := assess(id, inv)
			if err != nil {
				return nil, err
			}
			reports = append(reports, h)
		}
		return nil, nil
	})
	if err != nil {
		return nil, err
	}
	return reports, nil
}

// ReleaseAssignment forgets only our reservation, even when unplugged. It
// never stops a process or edits the integration's configuration.
func ReleaseAssignment(ctx context.Context, workspace, id string, ownerApproved bool) error {
	if !ownerApproved {
		return ErrConsent
	}
	return withAssignments(ctx, workspace, func(saved []Identity) ([]Identity, error) {
		i := indexByID(saved, id)
		if i < 0 {
			return nil, ErrNotAssigned
		}
		return slices.Delete(saved, i, i+1), nil
	})
}

func indexByID(saved []Identity, id string) int {
	return slices.IndexFunc(saved, func(v Identity) bool { return v.ByIDPath == id })
}

const statePath = ".stackkits-control/zigbee-assignments.json"

// Keep reservations separate from integration state. The workspace lock
// covers the fresh host read through the atomic replacement. A nil result
// means read-only; an empty list releases the last reservation.
func withAssignments(ctx context.Context, workspace string, fn func([]Identity) ([]Identity, error)) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	root, err := confinedfs.Open(workspace)
	if err != nil {
		return err
	}
	defer root.Close()
	view, err := root.View(".")
	if err != nil {
		return err
	}
	tx, err := root.BeginTransaction()
	if err != nil {
		return err
	}
	defer tx.Close()
	lock, err := tx.TryAcquireOutputLock("zigbee-assignments")
	if err != nil {
		return err
	}
	defer lock.Release()
	var saved []Identity
	data, _, err := tx.ReadStableBounded(statePath, 1<<20)
	if err == nil {
		if err := json.Unmarshal(data, &saved); err != nil || saved == nil {
			return errors.New("invalid Zigbee assignment state")
		}
		for i, id := range saved {
			if !id.stable() || slices.ContainsFunc(saved[:i], func(other Identity) bool { return overlaps(id, other) }) {
				return errors.New("invalid or duplicate saved Zigbee identity")
			}
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	updated, err := fn(saved)
	if err != nil || updated == nil {
		return err
	}
	data, err = json.Marshal(updated)
	if err != nil {
		return err
	}
	if len(data) > 1<<20 {
		return errors.New("Zigbee assignment state too large")
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := tx.VerifyPathIdentity(); err != nil {
		return err
	}
	_, err = view.WriteAtomic0600(statePath, data)
	return err
}
