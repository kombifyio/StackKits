package capacityfit

import (
	"fmt"
	"math"
	"reflect"
	"slices"
	"strings"
	"time"
)

// StoragePlan compares the same proposed library on mutually exclusive
// targets. Only the selected target contributes to admission.
type StoragePlan struct {
	SelectedTarget string          `json:"selected_target"`
	Need           HouseholdNeed   `json:"need"`
	Targets        []StorageTarget `json:"targets"`
}

// VolumeRef is the inventory's stable accounting identity on this node,
// shared by aliases of the same free-space pool. Never use mount paths or
// add together partition sizes. PrimaryEligible requires a verified writable
// destination for this workload. Host capacity is never a free-space fact.
type StorageTarget struct {
	TargetRef       string           `json:"target_ref"`
	NodeRef         string           `json:"node_ref"`
	VolumeRef       string           `json:"volume_ref"`
	Host            string           `json:"host"`   // home_server or rental
	Medium          string           `json:"medium"` // internal, provider_volume, usb or remote_backup
	PrimaryEligible *bool            `json:"primary_eligible"`
	ObservedAt      *time.Time       `json:"observed_at,omitempty"`
	FreeBytes       *int64           `json:"free_bytes"`
	ReservedBytes   int64            `json:"reserved_bytes"`
	Forecast        *StorageForecast `json:"forecast,omitempty"`
}

type StorageEvidence struct {
	NodeRef                string           `json:"node_ref"`
	VolumeRef              string           `json:"volume_ref"`
	TargetRefs             []string         `json:"target_refs"`
	Host                   string           `json:"host"`
	Medium                 string           `json:"medium"`
	Status                 Verdict          `json:"status"`
	Reason                 string           `json:"reason"`
	ObservedAt             *time.Time       `json:"observed_at,omitempty"`
	FreeBytes              *int64           `json:"free_bytes"`
	ReservedBytes          int64            `json:"reserved_bytes"`
	PlannedDataBytes       *int64           `json:"planned_data_bytes"`
	RetainedGrowthBytes    int64            `json:"retained_growth_bytes"`
	MinimumKnownBytes      int64            `json:"minimum_known_bytes"`
	RequiredBytes          *int64           `json:"required_bytes"`
	RemainingBytes         *int64           `json:"remaining_bytes"`
	ActualRemainingBytes   *int64           `json:"actual_remaining_bytes"`
	ExpectedRemainingBytes *int64           `json:"expected_remaining_bytes"`
	PlanningDays           *float64         `json:"planning_days"`
	Forecast               *StorageForecast `json:"forecast"`
	Uncertainty            []string         `json:"uncertainty"`
}

type StorageAlternative struct {
	Host           string `json:"host"`
	TargetRef      string `json:"target_ref,omitempty"`
	Action         string `json:"action"`
	RemainingBytes *int64 `json:"remaining_bytes,omitempty"`
}

// StorageRecommendation is advisory. Apply must still revalidate placement
// and free space. Reasons and actions are stable localization keys.
type StorageRecommendation struct {
	SelectedTarget string               `json:"selected_target"`
	NodeRef        string               `json:"node_ref"`
	Status         Verdict              `json:"status"`
	Need           HouseholdNeed        `json:"need"`
	Reasons        []string             `json:"reasons"`
	Actions        []string             `json:"actions"`
	Alternatives   []StorageAlternative `json:"alternatives"`
	Evidence       []StorageEvidence    `json:"evidence"`
	Uncertainty    []string             `json:"uncertainty"`
	DraftAllowed   bool                 `json:"draft_allowed"`
	ApplyBlocked   bool                 `json:"apply_blocked"`
}

func (t StorageTarget) supportsPrimary() bool {
	switch t.Host {
	case "rental":
		return t.Medium == "internal" || t.Medium == "provider_volume"
	case "home_server":
		return t.Medium == "internal" || t.Medium == "usb"
	}
	return false
}

type storageVolume struct {
	StorageTarget
	refs []string
}

// A conflicting observation cannot be resolved by input order. Reject it
// rather than choosing an optimistic free-space reading or a smaller reserve.
func storageVolumes(targets []StorageTarget) ([]storageVolume, error) {
	targets = slices.Clone(targets)
	slices.SortFunc(targets, func(a, b StorageTarget) int { return strings.Compare(a.TargetRef, b.TargetRef) })
	seen := make(map[[2]string]int)
	hosts := make(map[string]string)
	volumes := make([]storageVolume, 0, len(targets))
	for i, t := range targets {
		for _, ref := range []string{t.TargetRef, t.NodeRef, t.VolumeRef} {
			if ref == "" || strings.TrimSpace(ref) != ref {
				return nil, fmt.Errorf("storage target, node and volume references are required")
			}
		}
		if i > 0 && targets[i-1].TargetRef == t.TargetRef {
			return nil, fmt.Errorf("duplicate storage target %s", t.TargetRef)
		}
		if host, ok := hosts[t.NodeRef]; ok && host != t.Host {
			return nil, fmt.Errorf("conflicting host types for %s", t.NodeRef)
		}
		hosts[t.NodeRef] = t.Host
		key := [2]string{t.NodeRef, t.VolumeRef}
		ref := t.TargetRef
		t.TargetRef = ""
		if prior, ok := seen[key]; ok {
			if !reflect.DeepEqual(volumes[prior].StorageTarget, t) {
				return nil, fmt.Errorf("conflicting facts for volume %s on %s", t.VolumeRef, t.NodeRef)
			}
			volumes[prior].refs = append(volumes[prior].refs, ref)
			continue
		}
		seen[key] = len(volumes)
		volumes = append(volumes, storageVolume{t, []string{ref}})
	}
	return volumes, nil
}

func (t storageVolume) budget(need HouseholdNeed) (StorageEvidence, error) {
	e := StorageEvidence{TargetRefs: t.refs, ObservedAt: t.ObservedAt, NodeRef: t.NodeRef, VolumeRef: t.VolumeRef, Host: t.Host, Medium: t.Medium,
		FreeBytes: t.FreeBytes, ReservedBytes: t.ReservedBytes, RetainedGrowthBytes: need.GrowthBytes + need.BackupHistoryBytes,
		PlannedDataBytes: need.InventoryBytes, Uncertainty: []string{}}
	// With missing retention, other known items still establish a lower
	// bound. That bound can prove a shortfall but can never prove a fit.
	partial := need.Counts != nil && need.Counts.Cameras > 0 && need.Counts.RetentionDays == 0
	if e.PlannedDataBytes == nil && !partial {
		e.PlannedDataBytes = need.EstimatedBytes
	}
	if (t.FreeBytes != nil && *t.FreeBytes < 0) || t.ReservedBytes < 0 || t.ReservedBytes > math.MaxInt64-e.RetainedGrowthBytes {
		return StorageEvidence{}, fmt.Errorf("invalid storage budget for %s", t.VolumeRef)
	}
	base := t.ReservedBytes + e.RetainedGrowthBytes
	remaining := func(size *int64) *int64 {
		if size == nil || t.FreeBytes == nil {
			return nil
		}
		return new(*t.FreeBytes - base - *size)
	}
	for _, size := range []*int64{need.InventoryBytes, need.EstimatedBytes} {
		if size != nil && *size > math.MaxInt64-base {
			return StorageEvidence{}, fmt.Errorf("storage demand exceeds byte range")
		}
	}
	e.ActualRemainingBytes = remaining(need.InventoryBytes)
	if !partial {
		e.ExpectedRemainingBytes = remaining(need.EstimatedBytes)
	}
	e.RemainingBytes = remaining(e.PlannedDataBytes)
	e.MinimumKnownBytes = base
	if e.PlannedDataBytes != nil {
		e.MinimumKnownBytes += *e.PlannedDataBytes
		e.RequiredBytes = new(e.MinimumKnownBytes)
	} else {
		if need.EstimatedBytes != nil {
			e.MinimumKnownBytes += *need.EstimatedBytes
		}
		e.Uncertainty = append(e.Uncertainty, "DATA_SIZE_UNKNOWN")
	}
	if t.FreeBytes == nil {
		e.Uncertainty = append(e.Uncertainty, "FREE_SPACE_UNKNOWN")
	}
	e.Status, e.Reason = compareStorage(e.MinimumKnownBytes, t.FreeBytes)
	if e.Status == Pass && e.PlannedDataBytes == nil {
		e.Status, e.Reason = Unverified, "DATA_CAPACITY_INTENT_MISSING"
	}
	if t.PrimaryEligible == nil {
		e.Uncertainty = append(e.Uncertainty, "PRIMARY_STORAGE_UNVERIFIED")
		if e.Status == Pass {
			e.Status, e.Reason = Unverified, "PRIMARY_STORAGE_UNVERIFIED"
		}
	}
	if !t.supportsPrimary() || (t.PrimaryEligible != nil && !*t.PrimaryEligible) {
		e.Status, e.Reason = Fail, "PRIMARY_STORAGE_UNSUITABLE"
	}
	if need.InventoryBytes == nil && e.PlannedDataBytes != nil {
		e.Uncertainty = append(e.Uncertainty, "DATA_SIZE_ESTIMATED")
	}
	if need.GrowthBytesPerDay > 0 && e.RemainingBytes != nil && *e.RemainingBytes >= 0 {
		e.PlanningDays = new(float64(*e.RemainingBytes) / float64(need.GrowthBytesPerDay))
	}
	if t.Forecast.supported(t.FreeBytes, t.ObservedAt) {
		e.Forecast = t.Forecast
	} else {
		e.Uncertainty = append(e.Uncertainty, "NO_RELIABLE_TREND")
	}
	return e, nil
}
