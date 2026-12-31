package hostdrive

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path"
	"time"
)

type Health string

const (
	HealthHealthy       Health = "healthy"
	HealthWarning       Health = "warning"
	HealthFailing       Health = "failing"
	HealthUnavailable   Health = "unavailable"
	HealthUnreadable    Health = "unreadable"
	ActionGuideRecovery        = "restore-from-backup"
)

var ErrSourceUnreadable = errors.New("source unreadable: stop copying and recover from a verified backup")

// CapacitySample is a forecast input, not a prediction. Keep a time series
// per filesystem: one reading says nothing about the rate of consumption.
type CapacitySample struct {
	UUID       string    `json:"uuid"`
	ObservedAt time.Time `json:"observedAt"`
	FreeBytes  int64     `json:"freeBytes"`
}

type DiskHealth struct {
	Physical     Physical         `json:"physical"`
	ObservedAt   time.Time        `json:"observedAt"`
	Health       Health           `json:"health"`
	Action       string           `json:"action,omitempty"`
	Passed       *bool            `json:"passed,omitempty"`
	TemperatureC *int             `json:"temperatureC,omitempty"`
	PowerOnHours *int64           `json:"powerOnHours,omitempty"`
	Capacity     []CapacitySample `json:"capacity,omitempty"`
}

// SMARTReader returns smartctl JSON and the command error, including any
// nonzero exit status. smartctl uses a bit mask even for successful reads.
type SMARTReader func(context.Context, string) ([]byte, error)

func readSMART(ctx context.Context, device string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	if path.Dir(device) != "/dev" || path.Clean(device) != device {
		return nil, os.ErrInvalid
	}
	return exec.CommandContext(ctx, "smartctl", "--json=c", "--all", device).Output()
}

// ObserveHealth asks once per physical disk. Missing or disabled passthrough
// never supplies a positive health signal.
func ObserveHealth(ctx context.Context, drives []Drive, read SMARTReader) []DiskHealth {
	var reports []DiskHealth
	for _, disk := range PhysicalDisks(drives) {
		report := observeDisk(ctx, disk.Physical, read)
		for _, d := range drives {
			if d.Physical.Device == disk.Device && d.UUID != "" && d.FreeBytes != nil && *d.FreeBytes >= 0 && !d.ObservedAt.IsZero() {
				report.Capacity = append(report.Capacity, CapacitySample{d.UUID, d.ObservedAt, *d.FreeBytes})
			}
		}
		reports = append(reports, report)
	}
	return reports
}

func observeDisk(ctx context.Context, disk Physical, read SMARTReader) DiskHealth {
	if read == nil {
		read = readSMART
	}
	raw, err := read(ctx, disk.Device)
	r := DiskHealth{Physical: disk, ObservedAt: time.Now().UTC(), Health: HealthUnavailable}
	var data struct {
		Smartctl struct {
			Exit int `json:"exit_status"`
		} `json:"smartctl"`
		Support     struct{ Available, Enabled *bool } `json:"smart_support"`
		Status      struct{ Passed *bool }             `json:"smart_status"`
		Temperature struct{ Current *int }
		Power       struct{ Hours *int64 } `json:"power_on_time"`
		NVMe        struct {
			Warning     int    `json:"critical_warning"`
			MediaErrors uint64 `json:"media_errors"`
			Used        int    `json:"percentage_used"`
		} `json:"nvme_smart_health_information_log"`
		ATA struct {
			Table []struct {
				ID  int
				Raw struct{ Value int64 }
			}
		} `json:"ata_smart_attributes"`
	}
	var exit *exec.ExitError
	if errors.Is(err, exec.ErrNotFound) || errors.Is(err, os.ErrNotExist) || errors.Is(err, os.ErrPermission) {
		return r
	}
	unreadable := func() DiskHealth { r.Health, r.Action = HealthUnreadable, ActionGuideRecovery; return r }
	if err != nil && !errors.As(err, &exit) {
		return unreadable()
	}
	valid := json.Unmarshal(raw, &data) == nil
	code := data.Smartctl.Exit
	if exit != nil {
		code |= exit.ExitCode()
	}
	if code < 0 || code > 255 {
		return unreadable()
	}
	if code&3 != 0 || (data.Support.Available != nil && !*data.Support.Available) || (data.Support.Enabled != nil && !*data.Support.Enabled) {
		return r
	}
	if !valid || code&4 != 0 {
		return unreadable()
	}
	r.Passed, r.TemperatureC, r.PowerOnHours = data.Status.Passed, data.Temperature.Current, data.Power.Hours
	switch {
	case code&8 != 0 || (r.Passed != nil && !*r.Passed) || data.NVMe.Warning != 0:
		r.Health = HealthFailing
	case code&0xf0 != 0 || data.NVMe.MediaErrors != 0 || data.NVMe.Used >= 100:
		r.Health = HealthWarning
	case r.Passed != nil && *r.Passed:
		r.Health = HealthHealthy
	}
	for _, attr := range data.ATA.Table {
		// Reallocated, pending or uncorrectable sectors.
		if (attr.ID == 5 || attr.ID == 197 || attr.ID == 198) && attr.Raw.Value > 0 && r.Health != HealthFailing {
			r.Health = HealthWarning
		}
	}
	return r
}
