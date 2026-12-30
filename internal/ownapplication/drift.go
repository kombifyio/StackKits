package ownapplication

import (
	"context"
	"errors"
	"maps"
	"slices"
	"time"

	"github.com/kombifyio/stackkits/internal/runtimeexecutor/nativehost"
)

// The states of one own application in a drift report. DriftUnknown names an
// application whose state could not be read or whose last operation is open.
const (
	DriftInSync  = "in-sync"
	DriftDrifted = "drifted"
	DriftUnknown = "unknown"
)

// driftReadLimit bounds one application, driftTotalLimit all of them.
const (
	driftReadLimit  = 30 * time.Second
	driftTotalLimit = 90 * time.Second
)

// Drift is one own application compared with its signed record.
type Drift struct {
	Name   string `json:"name"`
	Status string `json:"status"`
	Code   string `json:"code,omitempty"`
	Detail string `json:"detail,omitempty"`
}

// ObserveDrift compares every own application of this node with its signed
// record, by name. It changes nothing. One that cannot be read is unknown and
// hides no other; only an unreadable record fails the observation.
func ObserveDrift(ctx context.Context, workspace string) ([]Drift, error) {
	state, err := Load(workspace)
	if err != nil {
		return nil, err
	}
	limited, cancel := context.WithTimeout(ctx, driftTotalLimit)
	defer cancel()
	var observed []Drift
	for _, name := range slices.Sorted(maps.Keys(state.Applications)) {
		record := state.Applications[name]
		if record.State == "removed" && record.Operation.Status == "succeeded" {
			continue
		}
		observed = append(observed, observeDrift(limited, workspace, name, record))
	}
	return observed, ctx.Err()
}

func observeDrift(ctx context.Context, workspace, name string, record Record) Drift {
	drift := Drift{Name: name, Status: DriftUnknown}
	if record.Operation.Status != "succeeded" || record.TransitionFrom != nil {
		drift.Code, drift.Detail = "operation-pending", "its last operation did not finish"
		return drift
	}
	ctx, cancel := context.WithTimeout(ctx, driftReadLimit)
	defer cancel()
	runtime, err := nativehost.NewOwnApplicationRuntime(workspace)
	if err == nil {
		err = runtime.Drift(ctx, record.Bundle, record.State == "running")
	}
	var difference *nativehost.StandaloneComposeDriftError
	switch {
	case err == nil:
		drift.Status = DriftInSync
	case errors.As(err, &difference):
		drift.Status, drift.Code, drift.Detail = DriftDrifted, difference.DriftCode(), difference.DriftDetail()
	default:
		drift.Code, drift.Detail = "runtime-status-unavailable", "its state could not be read; check Docker, then retry"
	}
	return drift
}
