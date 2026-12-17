// Package monitoringregistration registers stacked own applications whose
// owner chose the monitoring integration with the Uptime Kuma instance running
// on the node, and removes them again. Everything it acts on is derived on the
// node: the applications and their choice from the signed own-application
// custody of the StackKit workspace, the Kuma endpoint from the node's
// container engine. It touches only monitors it created (description marker).
package monitoringregistration

import (
	"context"
	"errors"
	"sort"

	"github.com/kombifyio/stackkits/internal/architecturev2renderer"
	"github.com/kombifyio/stackkits/internal/ownapplication"
)

const (
	// ResultVersion is the data document of `stackkit monitoring reconcile --json`.
	ResultVersion = "stackkit.monitoring-reconcile/v1"
	// ManagedMarkerPrefix starts the description of every monitor this package
	// owns; the application name follows it. Monitors without it are never
	// changed or removed.
	ManagedMarkerPrefix = "stackkit:own-application="
	// MonitorIntervalSeconds is the check interval of a registered monitor.
	MonitorIntervalSeconds = 60
)

// Status of one reconcile run.
const (
	// StatusReconciled: Kuma now holds exactly the desired managed monitors.
	StatusReconciled = "reconciled"
	// StatusNotActive: no Uptime Kuma runs on this node; nothing was registered.
	StatusNotActive = "monitoring_not_active"
	// StatusAuthRequired: Kuma runs with its own login enabled; StackKits holds
	// no credential for it and changed nothing.
	StatusAuthRequired = "monitoring_auth_required"
	// StatusUnreachable: Kuma runs but did not answer.
	StatusUnreachable = "monitoring_unreachable"
	// StatusAmbiguous: more than one Kuma runs; StackKits does not guess.
	StatusAmbiguous = "monitoring_ambiguous"
	// StatusFailed: Kuma answered but refused or failed a change.
	StatusFailed = "monitoring_failed"
)

// Monitor is one desired HTTP monitor of a stacked own application.
type Monitor struct {
	Application string
	URL         string
	// IgnoreTLS is true only when the application's route presents a
	// certificate of the node's private PKI.
	IgnoreTLS bool
}

// ApplicationOutcome reports one opted-in application after the run.
type ApplicationOutcome struct {
	Name       string `json:"name"`
	Registered bool   `json:"registered"`
	ReasonCode string `json:"reasonCode,omitempty"`
}

// Result is the machine answer of one reconcile run.
type Result struct {
	APIVersion   string               `json:"apiVersion"`
	Monitoring   string               `json:"monitoring"`
	Status       string               `json:"status"`
	Applications []ApplicationOutcome `json:"applications"`
	Added        []string             `json:"added"`
	Updated      []string             `json:"updated"`
	Removed      []string             `json:"removed"`
}

// DesiredMonitors are the monitors the signed custody asks for: every stacked
// own application (adopted from an observed container) that is not removed and
// whose owner chose the monitoring integration.
func DesiredMonitors(state ownapplication.State) []Monitor {
	out := []Monitor{}
	for name, record := range state.Applications {
		app := record.Bundle.Application
		if record.State == "removed" || app.AdoptedFrom == nil || app.IntegrationOptions == nil || !app.IntegrationOptions.MonitoringIntegration {
			continue
		}
		if app.Name != name || app.Hostname == "" {
			continue
		}
		out = append(out, Monitor{
			Application: name,
			URL:         "https://" + app.Hostname + "/",
			// Verification stays on unless the route's issuer is the node's
			// own certificate authority.
			IgnoreTLS: record.Bundle.Installation.TLSIssuerRef == architecturev2renderer.InternalPKIIssuerRef,
		})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Application < out[j].Application })
	return out
}

// Reconcile reads the signed custody of workspace and converges the managed
// monitors of the node's Uptime Kuma to it.
func Reconcile(ctx context.Context, workspace string) (Result, error) {
	state, err := ownapplication.Load(workspace)
	if err != nil {
		return Result{}, errors.New("read own-application custody: " + err.Error())
	}
	return ReconcileMonitors(ctx, DesiredMonitors(state), DockerEngine{})
}

// ReconcileMonitors converges the managed monitors of the one Kuma the engine
// reports to desired. Without a Kuma it changes nothing and reports every
// desired application unregistered.
func ReconcileMonitors(ctx context.Context, desired []Monitor, engine Engine) (Result, error) {
	result := Result{APIVersion: ResultVersion, Monitoring: "none", Applications: []ApplicationOutcome{}, Added: []string{}, Updated: []string{}, Removed: []string{}}
	endpoints, err := findKuma(ctx, engine)
	switch {
	case err != nil:
		return result, err
	case len(endpoints) == 0:
		return finish(result, StatusNotActive, desired, nil), nil
	case len(endpoints) > 1:
		result.Monitoring = "uptime-kuma"
		return finish(result, StatusAmbiguous, desired, nil), nil
	}
	result.Monitoring = "uptime-kuma"
	session, err := dialKuma(ctx, endpoints[0])
	if err != nil {
		return finish(result, StatusUnreachable, desired, nil), nil
	}
	defer session.Close()
	if !session.authenticated {
		return finish(result, StatusAuthRequired, desired, nil), nil
	}
	existing, duplicates := managedMonitors(session.monitors)
	registered := map[string]bool{}
	status := converge(ctx, session, desired, existing, duplicates, registered, &result)
	return finish(result, status, desired, registered), nil
}

// managedMonitors indexes the monitors StackKits created by application; any
// further copy of one is returned as a duplicate to remove.
func managedMonitors(monitors []kumaMonitor) (map[string]kumaMonitor, []kumaMonitor) {
	existing := map[string]kumaMonitor{}
	var duplicates []kumaMonitor
	for _, m := range monitors {
		app, ok := managedApplication(m.Description)
		if !ok {
			continue
		}
		prior, seen := existing[app]
		switch {
		case !seen:
			existing[app] = m
		case m.ID < prior.ID:
			existing[app] = m
			duplicates = append(duplicates, prior)
		default:
			duplicates = append(duplicates, m)
		}
	}
	return existing, duplicates
}

type monitorSession interface {
	addMonitor(context.Context, Monitor) error
	deleteMonitor(context.Context, int) error
}

// converge adds or replaces every desired monitor that differs and removes
// every managed monitor that is no longer desired.
func converge(ctx context.Context, session monitorSession, desired []Monitor, existing map[string]kumaMonitor, duplicates []kumaMonitor, registered map[string]bool, result *Result) string {
	wanted := map[string]bool{}
	for _, m := range desired {
		wanted[m.Application] = true
		current, ok := existing[m.Application]
		if ok && current.URL == m.URL && current.IgnoreTLS == m.IgnoreTLS && current.Name == m.Application && current.Interval == MonitorIntervalSeconds {
			registered[m.Application] = true
			continue
		}
		if ok {
			if err := session.deleteMonitor(ctx, current.ID); err != nil {
				return StatusFailed
			}
		}
		if err := session.addMonitor(ctx, m); err != nil {
			return StatusFailed
		}
		registered[m.Application] = true
		if ok {
			result.Updated = append(result.Updated, m.Application)
		} else {
			result.Added = append(result.Added, m.Application)
		}
	}
	for app, current := range existing {
		if wanted[app] {
			continue
		}
		if err := session.deleteMonitor(ctx, current.ID); err != nil {
			return StatusFailed
		}
		result.Removed = append(result.Removed, app)
	}
	for _, m := range duplicates {
		if err := session.deleteMonitor(ctx, m.ID); err != nil {
			return StatusFailed
		}
	}
	sort.Strings(result.Removed)
	return StatusReconciled
}

func finish(result Result, status string, desired []Monitor, registered map[string]bool) Result {
	result.Status = status
	for _, m := range desired {
		outcome := ApplicationOutcome{Name: m.Application, Registered: registered[m.Application]}
		if !outcome.Registered {
			outcome.ReasonCode = status
		}
		result.Applications = append(result.Applications, outcome)
	}
	return result
}

func managedApplication(description string) (string, bool) {
	if len(description) <= len(ManagedMarkerPrefix) || description[:len(ManagedMarkerPrefix)] != ManagedMarkerPrefix {
		return "", false
	}
	return description[len(ManagedMarkerPrefix):], true
}
