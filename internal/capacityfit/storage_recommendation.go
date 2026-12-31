package capacityfit

import (
	"cmp"
	"encoding/json"
	"fmt"
	"math"
	"slices"
	"time"
)

// StorageForecast is the projection of Homelab storageforecast.Estimate for
// the same filesystem observation. The producer owns freshness, continuity,
// outlier checks and the scenario envelope. Never turn a planned rate into a
// measured deadline or fill in an open-ended range.
type StorageForecast struct {
	State             string           `json:"state"`
	Reason            string           `json:"reason,omitempty"`
	BucketCount       int              `json:"bucket_count"`
	ObservedFrom      time.Time        `json:"observed_from"`
	LatestAt          time.Time        `json:"latest_at"`
	FreeBytes         *float64         `json:"free_bytes"`
	GrowthBytesPerDay float64          `json:"growth_bytes_per_day"`
	Exhaustion        *ExhaustionRange `json:"exhaustion"`
}

type ExhaustionRange struct {
	EarliestDays float64  `json:"earliest_days"`
	LatestDays   *float64 `json:"latest_days,omitempty"`
}

// Accept the complete monitoring forecast under the strict assessment JSON
// decoder. Only the fields used for this decision cross into the payload.
func (f *StorageForecast) UnmarshalJSON(data []byte) error {
	type projection StorageForecast
	return json.Unmarshal(data, (*projection)(f))
}

func (f *StorageForecast) supported(free *int64, observedAt *time.Time) bool {
	if f == nil || free == nil || *free <= 0 || f.FreeBytes == nil || *f.FreeBytes != float64(*free) ||
		observedAt == nil || !observedAt.Equal(f.LatestAt) || f.State != "growing" || f.Reason != "" ||
		f.BucketCount < 5 || f.ObservedFrom.IsZero() ||
		f.LatestAt.Sub(f.ObservedFrom) < 4*24*time.Hour || f.Exhaustion == nil ||
		!(f.GrowthBytesPerDay > 0) || math.IsInf(f.GrowthBytesPerDay, 0) {
		return false
	}
	lo, hi := f.Exhaustion.EarliestDays, f.Exhaustion.LatestDays
	return lo > 0 && lo <= 90 && (hi == nil || (*hi >= lo && *hi <= 90))
}

// RecommendStorage is the single UI and agent projection. Alternatives are
// independent what-if placements. Never pool free space across hosts.
func RecommendStorage(plan StoragePlan) (StorageRecommendation, error) {
	need, err := plan.Need.resolve()
	if err != nil {
		return StorageRecommendation{}, err
	}
	volumes, err := storageVolumes(plan.Targets)
	if err != nil {
		return StorageRecommendation{}, err
	}
	r := StorageRecommendation{SelectedTarget: plan.SelectedTarget, Need: need, DraftAllowed: true,
		Actions: []string{}, Alternatives: []StorageAlternative{}}
	for _, t := range volumes {
		e, err := t.budget(need)
		if err != nil {
			return StorageRecommendation{}, err
		}
		r.Evidence = append(r.Evidence, e)
		if slices.Contains(e.TargetRefs, plan.SelectedTarget) {
			r.selectVolume(e)
			continue
		}
		if e.Status == Pass {
			r.Alternatives = append(r.Alternatives, StorageAlternative{Host: e.Host, TargetRef: e.TargetRefs[0], Action: "select-target", RemainingBytes: e.RemainingBytes})
		}
	}
	if r.NodeRef == "" {
		return StorageRecommendation{}, fmt.Errorf("selected storage target is absent")
	}
	slices.SortFunc(r.Alternatives, func(a, b StorageAlternative) int {
		return cmp.Or(cmp.Compare(*b.RemainingBytes, *a.RemainingBytes), cmp.Compare(a.TargetRef, b.TargetRef))
	})
	if r.Status == Fail {
		// Prospective hosts must be measured before selection. Never invent
		// free space, an attached drive or a usable backup destination.
		for _, host := range []string{"home_server", "rental"} {
			if !slices.ContainsFunc(r.Alternatives, func(a StorageAlternative) bool { return a.Host == host }) {
				r.Alternatives = append(r.Alternatives, StorageAlternative{Host: host, Action: "measure-larger-host"})
			}
		}
	}
	return r, nil
}

func (r *StorageRecommendation) selectVolume(e StorageEvidence) {
	r.NodeRef, r.Status = e.NodeRef, e.Status
	r.Reasons = []string{e.Reason}
	r.Uncertainty = e.Uncertainty
	r.ApplyBlocked = e.Status != Pass
	if e.PlannedDataBytes == nil {
		r.Actions = append(r.Actions, "estimate-or-measure-library")
	}
	if e.FreeBytes == nil {
		r.Actions = append(r.Actions, "observe-resolved-storage-free-space")
	}
	if slices.Contains(e.Uncertainty, "PRIMARY_STORAGE_UNVERIFIED") {
		r.Actions = append(r.Actions, "verify-primary-storage")
	}
	if e.Reason == "DATA_CAPACITY_UNSATISFIED" {
		r.Actions = append(r.Actions, "reduce-data-budget-or-provide-storage")
		if e.Host == "rental" {
			r.Reasons = append(r.Reasons, "RENTAL_STORAGE_LIMIT")
		}
	}
	if e.Status == Fail {
		r.Actions = append(r.Actions, "choose-primary-storage")
	}
}

func (e StorageEvidence) check() Check {
	gib := func(bytes *int64) *float64 {
		if bytes == nil {
			return nil
		}
		return new(float64(*bytes) / (1 << 30))
	}
	return Check{Axis: DataStorage, Observed: gib(e.FreeBytes), Minimum: gib(e.RequiredBytes), Status: e.Status, ReasonCode: e.Reason}
}
