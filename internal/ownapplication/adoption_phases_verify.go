package ownapplication

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"strconv"
	"strings"
	"time"

	contract "github.com/kombifyio/stackkits/contracts/ownapplication"
	"github.com/kombifyio/stackkits/internal/localbackuppolicy"
	"github.com/kombifyio/stackkits/internal/runtimeexecutor/nativehost"
)

// verifyRebuilt requires the signed own-application status, an answer on
// every published TCP port, and a rebuilt container that keeps running
// without a restart for the stability window. "Running" alone is not success.
func verifyRebuilt(ctx context.Context, workspace string, docker nativehost.OwnAdoptionDocker, installation contract.Installation, app contract.Application, window time.Duration, result *AdoptionResult) error {
	status, err := Execute(ctx, workspace, installation, Request{Action: "status", Name: app.Name})
	if err != nil {
		return err
	}
	if status.ObservationError != "" || len(status.Observation) == 0 {
		return errors.New("no runtime observation: " + status.ObservationError)
	}
	project := localbackuppolicy.StandaloneComposeProjectName(app.WorkloadRef(), installation.NodeRef)
	ids, err := docker.ComposePeers(ctx, project)
	expected := 1
	if app.IsProject() {
		expected = len(app.Services)
	}
	if err != nil || len(ids) != expected {
		return fmt.Errorf("the rebuilt containers of %s are not observable (expected %d, got %d)", project, expected, len(ids))
	}
	first := make(map[string]containerHealthObservation, len(ids))
	for _, id := range ids {
		obs, err := containerHealth(ctx, docker, id)
		if err != nil {
			return err
		}
		first[id] = obs
	}
	deadline := time.Now().Add(window)
	for {
		for _, id := range ids {
			current, err := containerHealth(ctx, docker, id)
			if err != nil {
				return err
			}
			if !current.running || current.restarts != first[id].restarts {
				return fmt.Errorf("the rebuilt container did not stay up (state %s, restarts %d -> %d)", current.status, first[id].restarts, current.restarts)
			}
		}
		if !time.Now().Before(deadline) {
			break
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(min(10*time.Second, time.Until(deadline)+time.Millisecond)):
		}
	}
	result.PortProbes = probePublishedPorts(ctx, app)
	for address, outcome := range result.PortProbes {
		if !strings.HasPrefix(outcome, "answers") {
			return fmt.Errorf("published port %s does not answer: %s", address, outcome)
		}
	}
	return nil
}

type containerHealthObservation struct {
	running  bool
	status   string
	restarts int
}

func containerHealth(ctx context.Context, docker nativehost.OwnAdoptionDocker, id string) (containerHealthObservation, error) {
	raw, err := docker.InspectContainer(ctx, id)
	if err != nil {
		return containerHealthObservation{}, err
	}
	var containers []struct {
		ID           string `json:"Id"`
		RestartCount int    `json:"RestartCount"`
		State        struct {
			Running bool   `json:"Running"`
			Status  string `json:"Status"`
		} `json:"State"`
	}
	if json.Unmarshal(raw, &containers) != nil || len(containers) != 1 || containers[0].ID != id {
		return containerHealthObservation{}, errors.New("rebuilt container inspection is malformed")
	}
	c := containers[0]
	return containerHealthObservation{running: c.State.Running, status: c.State.Status, restarts: c.RestartCount}, nil
}

func verifyAdoption(ctx context.Context, workspace string, docker nativehost.OwnAdoptionDocker, req AdoptionRequest) (AdoptionResult, error) {
	result := emptyAdoptionResult("verify")
	checkpoint, err := checkpointForContainer(ctx, workspace, docker, req)
	if err != nil {
		return result, err
	}
	result.Checkpoint, result.Name, result.ContainerID = &checkpoint, checkpoint.Name, checkpoint.ContainerID
	result.SourceImage, result.SourceImages, result.IntegrationOptions = checkpoint.SourceImage, checkpoint.SourceImages, checkpoint.IntegrationOptions
	if !checkpoint.RetainUntil.IsZero() {
		result.RetainUntil = &checkpoint.RetainUntil
	}
	result.OriginalState = originalsState(ctx, docker, checkpoint)
	state, err := Load(workspace)
	if err != nil {
		return result, err
	}
	record, exists := state.Applications[checkpoint.Name]
	if !exists || !matchesAdoptedRecord(record, checkpoint) {
		result.Outcome = outcomeForPhase(checkpoint.Phase)
		result.Notice = "No adopted application is recorded for this container (adoption " + checkpoint.Phase + ")."
		return result, nil
	}
	app := record.Bundle.Application
	result.Application = &app
	if app.IntegrationOptions != nil {
		result.IntegrationOptions = app.IntegrationOptions
	}
	if app.AdoptedFrom != nil && app.AdoptedFrom.SourceImage != "" {
		result.SourceImage = app.AdoptedFrom.SourceImage
	}
	result.OutboundInternet = app.OutboundEnabled()
	if app.PublishedPorts != nil {
		result.PublishedPorts = app.PublishedPorts
	}
	result.Outcome = outcomeForPhase(checkpoint.Phase)
	if checkpoint.Phase == "adopted" && record.State == "running" {
		// A short window: verify is a read; adopt already held the full one.
		if err := verifyRebuilt(ctx, workspace, docker, req.Installation, app, 10*time.Second, &result); err != nil {
			result.Outcome = "unhealthy"
			result.Notice = "Adopted, but the application is not healthy: " + err.Error()
			return result, nil
		}
		result.Admissible, result.Outcome = true, "verified"
	}
	result.Notice = "Adoption " + checkpoint.Phase + "; application " + record.State + "; original " + result.OriginalState + "."
	return result, nil
}

func outcomeForPhase(phase string) string {
	switch phase {
	case "rolled-back":
		return "rolled_back"
	case "rollback-failed":
		return "rollback_failed"
	case "adopted", "released", "restored":
		return phase
	case "":
		return "unknown"
	}
	return "in_progress"
}

// probePublishedPorts reports whether each published TCP host port answers
// on this host: HTTP for the web port, a TCP connection for the others.
func probePublishedPorts(ctx context.Context, app contract.Application) map[string]string {
	probes := map[string]string{}
	for _, port := range app.PublishedPorts {
		if port.Protocol != "tcp" {
			continue
		}
		host := port.HostIP
		if host == "" || host == "0.0.0.0" {
			host = "127.0.0.1"
		}
		address := net.JoinHostPort(host, strconv.Itoa(port.HostPort))
		if port.ContainerPort == app.HTTPPort {
			status, err := probeHTTP(ctx, address)
			switch {
			case err != nil:
				probes[address] = "no answer: " + err.Error()
			case status >= 200 && status < 400:
				probes[address] = "answers HTTP " + strconv.Itoa(status)
			default:
				probes[address] = "unexpected HTTP " + strconv.Itoa(status)
			}
			continue
		}
		dialer := net.Dialer{Timeout: 3 * time.Second}
		connection, err := dialer.DialContext(ctx, "tcp", address)
		if err != nil {
			probes[address] = "no connection: " + err.Error()
			continue
		}
		connection.Close()
		probes[address] = "answers TCP"
	}
	return probes
}
