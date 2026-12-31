package capacityfit

import (
	"fmt"
	"math"
)

// HouseholdNeed describes one library being placed. Callers supply only an
// authorized aggregate size, never credentials, filenames or inventory rows.
// Additional growth and backup history exclude bytes already charged to free
// space. A planning rate is a scenario, never an observed forecast.
type HouseholdNeed struct {
	InventoryBytes     *int64           `json:"inventory_bytes,omitempty"`
	EstimatedBytes     *int64           `json:"estimated_bytes,omitempty"`
	Counts             *HouseholdCounts `json:"counts,omitempty"`
	GrowthBytes        int64            `json:"growth_bytes"`
	BackupHistoryBytes int64            `json:"backup_history_bytes"`
	GrowthBytesPerDay  int64            `json:"growth_bytes_per_day"`
}

// Counts use decimal bytes. The returned estimate includes the assumptions so
// a household can correct them or replace the estimate with a measured size.
type HouseholdCounts struct {
	Photos            int64 `json:"photos"`
	Films             int64 `json:"films"`
	Files             int64 `json:"files"`
	Cameras           int64 `json:"cameras"`
	RetentionDays     int64 `json:"retention_days"`
	BytesPerPhoto     int64 `json:"bytes_per_photo"`
	BytesPerFilm      int64 `json:"bytes_per_film"`
	BytesPerFile      int64 `json:"bytes_per_file"`
	BytesPerCameraDay int64 `json:"bytes_per_camera_day"`
}

func (c HouseholdCounts) estimate() (*HouseholdCounts, *int64, error) {
	if c.BytesPerPhoto == 0 {
		c.BytesPerPhoto = 4_000_000
	}
	if c.BytesPerFilm == 0 {
		c.BytesPerFilm = 5_000_000_000
	}
	if c.BytesPerFile == 0 {
		c.BytesPerFile = 1_000_000
	}
	// Continuous 2 Mbit/s recording, before any motion filtering.
	if c.BytesPerCameraDay == 0 {
		c.BytesPerCameraDay = 21_600_000_000
	}
	if c.Cameras < 0 || c.RetentionDays < 0 || (c.Cameras == 0 && c.RetentionDays != 0) ||
		(c.Cameras > 0 && c.RetentionDays > math.MaxInt64/c.Cameras) {
		return nil, nil, fmt.Errorf("invalid camera retention")
	}
	var total int64
	for _, item := range []struct{ count, size int64 }{
		{c.Photos, c.BytesPerPhoto}, {c.Films, c.BytesPerFilm}, {c.Files, c.BytesPerFile},
		{c.Cameras * c.RetentionDays, c.BytesPerCameraDay},
	} {
		if item.count < 0 || item.size <= 0 || item.count > (math.MaxInt64-total)/item.size {
			return nil, nil, fmt.Errorf("invalid household count or byte size")
		}
		total += item.count * item.size
	}
	if total == 0 {
		return &c, nil, nil
	}
	return &c, &total, nil
}

func (n HouseholdNeed) resolve() (HouseholdNeed, error) {
	if n.GrowthBytes < 0 || n.BackupHistoryBytes < 0 || n.GrowthBytesPerDay < 0 ||
		n.GrowthBytes > math.MaxInt64-n.BackupHistoryBytes ||
		(n.InventoryBytes != nil && *n.InventoryBytes < 0) ||
		(n.EstimatedBytes != nil && *n.EstimatedBytes < 0) {
		return HouseholdNeed{}, fmt.Errorf("invalid household byte budget")
	}
	if n.Counts != nil {
		if n.EstimatedBytes != nil {
			return HouseholdNeed{}, fmt.Errorf("supply either an estimate or counts")
		}
		var err error
		n.Counts, n.EstimatedBytes, err = n.Counts.estimate()
		if err != nil {
			return HouseholdNeed{}, err
		}
	}
	return n, nil
}
