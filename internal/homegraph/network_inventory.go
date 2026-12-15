package homegraph

import (
	"regexp"
	"strings"
)

// NetworkDevice is an unmatched physical device from the paired registry.
// Only the connector's device ID can be used to bind it to a household.
type NetworkDevice struct {
	HAID   string `json:"haId"`
	Name   string `json:"name"`
	Class  string `json:"class"`
	RoomID string `json:"roomId,omitempty"`
}

var registryID = regexp.MustCompile(`^[a-f0-9]{32}$`)
var addressInName = regexp.MustCompile(`(?i)(?:[0-9a-f]{2}[:.-]){5}[0-9a-f]{2}|(?:[0-9a-f]{4}\.){2}[0-9a-f]{4}|[0-9a-f]{12}|(?:[0-9]{1,3}\.){3}[0-9]{1,3}|::|(?:[0-9a-f]{1,4}:){3}`)

func networkConnected(d HADevice) bool {
	for _, pair := range d.Connections {
		if len(pair) == 2 && pair[0] == "mac" && normMAC(pair[1]) != "" {
			return true
		}
	}
	return false
}

// Only the device registry establishes network membership. An entity or a
// friendly name alone cannot identify a device. Never copy a connection
// value, a tracker or a private class into the suggestion list.
func (r *AdoptionResult) networkInventory(plan AdoptionPlan) {
	r.Matched, r.OnlyKombify, r.OnlyHA, r.Conflicts = []AdoptionItem{}, []AdoptionItem{}, []AdoptionItem{}, []AdoptionConflict{}
	r.Links = SyncLinks{Floors: map[string]string{}, Areas: map[string]string{}, Devices: map[string]string{}}
	r.Inventory = SyncInventory{Floors: []InventoryFloor{}, Areas: []InventoryArea{}}
	rooms := map[string]string{}
	for _, pair := range plan.Matched {
		if pair.Kind == "room" {
			rooms[pair.HAID] = pair.KombifyID
		}
	}
	eligible := map[string]bool{}
	for _, item := range plan.OnlyHA {
		if item.Kind == "device" {
			eligible[item.ID] = true
		}
	}
	// Even a disabled tracker or private entity rules a device out. Only
	// enabled entities can positively identify a supported class.
	active := make([]HAEntity, 0, len(plan.Snapshot.Entities))
	for _, entity := range plan.Snapshot.Entities {
		if entity.DisabledBy == nil {
			active = append(active, entity)
		}
		if entity.DeviceID != nil && (isPrivateMirrorClass(entityDomainClass(entity.EntityID)) || strings.HasPrefix(entity.EntityID, "device_tracker.") || strings.HasPrefix(entity.EntityID, "person.")) {
			delete(eligible, *entity.DeviceID)
		}
	}
	classes := indexDeviceClasses(active)
	for _, device := range plan.Snapshot.Devices {
		if device.DisabledBy != nil || !eligible[device.ID] || !registryID.MatchString(device.ID) || !networkConnected(device) {
			continue
		}
		class := classifyHADevice(device.ID, classes)
		if class != ClassSpeaker && class != ClassActuator && class != ClassSensor {
			continue
		}
		name := strings.TrimSpace(device.DisplayName())
		if name == "" || name == device.ID || strings.ContainsAny(name, "\r\n\x00") || addressInName.MatchString(name) {
			continue
		}
		if len(r.NetworkDevices) == 256 {
			r.Truncated = true
			break
		}
		r.NetworkDevices = append(r.NetworkDevices, NetworkDevice{HAID: device.ID, Name: clipName(name), Class: class, RoomID: rooms[deref(device.AreaID)]})
		delete(eligible, device.ID)
	}
}
