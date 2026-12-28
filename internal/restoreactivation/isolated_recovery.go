package restoreactivation

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"runtime"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/kombifyio/stackkits/internal/architecturev2renderer"
)

const (
	isolatedCloneStartTimeout   = 300 * time.Second
	isolatedCloneCleanupTimeout = 2 * time.Minute
	isolatedCloneHTTPTimeout    = 30 * time.Second
)

// IsolatedRecoveryError categorizes a fail-closed failure during isolated application recovery execution.
type IsolatedRecoveryError struct {
	Code  string
	Cause error
}

func (e *IsolatedRecoveryError) Error() string {
	if e == nil || e.Cause == nil {
		return "isolated application recovery failed"
	}
	return e.Cause.Error()
}

func (e *IsolatedRecoveryError) Unwrap() error {
	if e == nil {
		return nil
	}
	return e.Cause
}

// IsolatedVolumeInput identifies one application volume to create and, if Backup is true, populate from staging.
type IsolatedVolumeInput struct {
	ComponentRef string
	LogicalName  string
	LiveName     string
	CloneName    string
	Backup       bool
}

// IsolatedComponentInput identifies one component in the isolated clone project.
type IsolatedComponentInput struct {
	ID            string
	Role          string
	Lifecycle     string
	HealthFailure string
	ImageRef      string
	ImageDigest   string
}

// IsolatedApplicationRecoveryRequest holds all verified inputs needed to recover one application in an isolated clone.
type IsolatedApplicationRecoveryRequest struct {
	DrillID                 string
	WorkloadRef             string
	LiveProject             string
	CloneProject            string
	ComposePath             string
	EnvironmentPath         string
	StagingVolume           string
	StagingPath             string
	KopiaHelperImage        string
	EntryComponent          string
	EntryHealthPath         string
	EntryHealthPort         int
	DatabaseComponent       string
	DatabaseName            string
	DatabaseUser            string
	HasRestoreActivationEnv bool
	InternalNetworks        []string
	HealthNetwork           string
	Components              []IsolatedComponentInput
	Volumes                 []IsolatedVolumeInput
}

// IsolatedDependencyCheck records observed runtime readiness for one clone component.
type IsolatedDependencyCheck struct {
	ComponentRef string `json:"componentRef"`
	Role         string `json:"role"`
	Lifecycle    string `json:"lifecycle"`
	State        string `json:"state"`
	Health       string `json:"health,omitempty"`
	ExitCode     int    `json:"exitCode"`
	Ready        bool   `json:"ready"`
}

// IsolatedVolumeVerification records staged-to-clone byte copy and tree digest verification for one volume.
type IsolatedVolumeVerification struct {
	LiveName          string `json:"liveName"`
	CloneName         string `json:"cloneName"`
	Files             int64  `json:"files"`
	Bytes             int64  `json:"bytes"`
	Digest            string `json:"digest"`
	MatchesStaged     bool   `json:"matchesStaged"`
	PhotoSampleDigest string `json:"photoSampleDigest,omitempty"`
}

// IsolatedRuntimeIsolationEvidence records live Docker inspection checks proving the clone could not mutate production.
type IsolatedRuntimeIsolationEvidence struct {
	LiveVolumesUnmounted           bool `json:"liveVolumesUnmounted"`
	InternalNetworksOnly           bool `json:"internalNetworksOnly"`
	MasqueradeDisabled             bool `json:"masqueradeDisabled"`
	RoutingLabelsStripped          bool `json:"routingLabelsStripped"`
	PublishedHostPortsOnlyLoopback bool `json:"publishedHostPortsOnlyLoopback"`
	CloneResourcesCleanedUp        bool `json:"cloneResourcesCleanedUp"`
}

// IsolatedApplicationRecoveryResult reports verified readiness, database readback, data readback, and cleanup.
type IsolatedApplicationRecoveryResult struct {
	DatabaseReady      bool                             `json:"databaseReady"`
	DatabaseName       string                           `json:"databaseName"`
	PublicTableCount   int64                            `json:"publicTableCount"`
	EntryHTTPStatus    int                              `json:"entryHttpStatus"`
	EntryHTTPReady     bool                             `json:"entryHttpReady"`
	DependencyChecks   []IsolatedDependencyCheck        `json:"dependencyChecks"`
	VolumeVerification []IsolatedVolumeVerification     `json:"volumeVerification"`
	Isolation          IsolatedRuntimeIsolationEvidence `json:"isolation"`
}

// ExecuteIsolatedApplicationRecovery copies staged application data into fresh labeled clone volumes, boots the
// isolated Compose stack offline, verifies isolation, dependencies, PostgreSQL readback, and entry HTTP readiness,
// and always cleans up all temporary clone resources.
func ExecuteIsolatedApplicationRecovery(
	ctx context.Context,
	workspace string,
	req IsolatedApplicationRecoveryRequest,
) (IsolatedApplicationRecoveryResult, error) {
	if err := validateIsolatedRecoveryRequest(req); err != nil {
		return IsolatedApplicationRecoveryResult{}, err
	}
	rt := &dockerRuntime{workspace: workspace}
	var result IsolatedApplicationRecoveryResult

	if err := verifyLocalCloneImages(ctx, rt, req.Components); err != nil {
		return result, err
	}
	if err := requireNoExistingCloneResources(ctx, rt, req); err != nil {
		return result, err
	}

	var cleanupErr error
	defer func() {
		cleanupCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), isolatedCloneCleanupTimeout)
		defer cancel()
		err := cleanupIsolatedCloneResources(cleanupCtx, rt, req)
		if err != nil {
			cleanupErr = err
		} else {
			result.Isolation.CloneResourcesCleanedUp = true
		}
	}()

	volChecks, err := stageIsolatedCloneVolumes(ctx, rt, req)
	if err != nil {
		return result, err
	}
	result.VolumeVerification = volChecks

	if err := startIsolatedCloneCompose(ctx, rt, req); err != nil {
		return result, err
	}
	isoEvidence, err := inspectRunningCloneIsolation(ctx, rt, req)
	if err != nil {
		return result, err
	}
	result.Isolation = isoEvidence

	depChecks, err := verifyIsolatedDependencies(ctx, rt, req)
	if err != nil {
		return result, err
	}
	result.DependencyChecks = depChecks

	tableCount, err := verifyIsolatedPostgreSQL(ctx, rt, req)
	if err != nil {
		return result, err
	}
	result.DatabaseReady = true
	result.DatabaseName = req.DatabaseName
	result.PublicTableCount = tableCount

	status, err := probeIsolatedEntryHTTP(ctx, rt, req)
	if err != nil {
		return result, err
	}
	result.EntryHTTPStatus = status
	result.EntryHTTPReady = true

	// Trigger deferred cleanup before checking cleanupErr.
	if err := cleanupIsolatedCloneNow(ctx, rt, req, &result, &cleanupErr); err != nil {
		return result, err
	}
	return result, nil
}

func cleanupIsolatedCloneNow(
	ctx context.Context,
	rt *dockerRuntime,
	req IsolatedApplicationRecoveryRequest,
	result *IsolatedApplicationRecoveryResult,
	cleanupErr *error,
) error {
	cleanupCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), isolatedCloneCleanupTimeout)
	defer cancel()
	if err := cleanupIsolatedCloneResources(cleanupCtx, rt, req); err != nil {
		*cleanupErr = err
		return &IsolatedRecoveryError{Code: "cleanup_failed", Cause: err}
	}
	result.Isolation.CloneResourcesCleanedUp = true
	return nil
}

func validateIsolatedRecoveryRequest(req IsolatedApplicationRecoveryRequest) error {
	if runtime.GOOS != "linux" {
		return &IsolatedRecoveryError{
			Code:  "unsupported_workload",
			Cause: fmt.Errorf("isolated application recovery requires Linux (current OS: %s)", runtime.GOOS),
		}
	}
	if strings.TrimSpace(req.DrillID) == "" || strings.TrimSpace(req.CloneProject) == "" ||
		strings.TrimSpace(req.ComposePath) == "" || strings.TrimSpace(req.EnvironmentPath) == "" ||
		strings.TrimSpace(req.StagingVolume) == "" || strings.TrimSpace(req.StagingPath) == "" ||
		strings.TrimSpace(req.KopiaHelperImage) == "" || strings.TrimSpace(req.DatabaseComponent) == "" ||
		strings.TrimSpace(req.EntryComponent) == "" || req.EntryHealthPort <= 0 {
		return &IsolatedRecoveryError{
			Code:  "isolation_violation",
			Cause: errors.New("isolated application recovery request is incomplete"),
		}
	}
	if req.CloneProject == req.LiveProject {
		return &IsolatedRecoveryError{
			Code:  "isolation_violation",
			Cause: fmt.Errorf("clone project %q collides with live project %q", req.CloneProject, req.LiveProject),
		}
	}
	return nil
}

func cloneComposeBaseArgs(req IsolatedApplicationRecoveryRequest) []string {
	return []string{
		"compose",
		"--project-name", req.CloneProject,
		"--env-file", req.EnvironmentPath,
		"-f", req.ComposePath,
	}
}

func startIsolatedCloneCompose(ctx context.Context, rt *dockerRuntime, req IsolatedApplicationRecoveryRequest) error {
	args := append(cloneComposeBaseArgs(req), "up", "-d", "--no-build", "--pull", "never", "--wait", "--wait-timeout", strconv.Itoa(int(isolatedCloneStartTimeout.Seconds())))
	var extra []string
	if req.HasRestoreActivationEnv {
		extra = []string{architecturev2renderer.RestoreActivationComposeVariable + "=true"}
	}
	if _, err := rt.dockerWithEnvironment(ctx, extra, args...); err != nil {
		return &IsolatedRecoveryError{
			Code:  "app_not_ready",
			Cause: fmt.Errorf("start isolated clone Compose project %q: %w", req.CloneProject, err),
		}
	}
	return nil
}

type inspectContainerRecord struct {
	Config struct {
		Labels map[string]string `json:"Labels"`
	} `json:"Config"`
	HostConfig struct {
		NetworkMode  string `json:"NetworkMode"`
		PortBindings map[string][]struct {
			HostIP   string `json:"HostIp"`
			HostPort string `json:"HostPort"`
		} `json:"PortBindings"`
	} `json:"HostConfig"`
	Mounts []struct {
		Type   string `json:"Type"`
		Name   string `json:"Name"`
		Source string `json:"Source"`
		RW     bool   `json:"RW"`
	} `json:"Mounts"`
	NetworkSettings struct {
		Networks map[string]any `json:"Networks"`
	} `json:"NetworkSettings"`
}

type inspectNetworkRecord struct {
	Name     string            `json:"Name"`
	Internal bool              `json:"Internal"`
	Options  map[string]string `json:"Options"`
	Labels   map[string]string `json:"Labels"`
}

func inspectRunningCloneIsolation(
	ctx context.Context,
	rt *dockerRuntime,
	req IsolatedApplicationRecoveryRequest,
) (IsolatedRuntimeIsolationEvidence, error) {
	psRaw, err := rt.docker(ctx, append(cloneComposeBaseArgs(req), "ps", "-a", "-q")...)
	if err != nil {
		return IsolatedRuntimeIsolationEvidence{}, &IsolatedRecoveryError{
			Code:  "isolation_violation",
			Cause: fmt.Errorf("list clone containers: %w", err),
		}
	}
	ids := strings.Fields(string(psRaw))
	if len(ids) == 0 {
		return IsolatedRuntimeIsolationEvidence{}, &IsolatedRecoveryError{
			Code:  "isolation_violation",
			Cause: errors.New("no clone containers were created"),
		}
	}

	inspectRaw, err := rt.docker(ctx, append([]string{"inspect"}, ids...)...)
	if err != nil {
		return IsolatedRuntimeIsolationEvidence{}, &IsolatedRecoveryError{
			Code:  "isolation_violation",
			Cause: fmt.Errorf("inspect clone containers: %w", err),
		}
	}
	var containers []inspectContainerRecord
	if err := json.Unmarshal(inspectRaw, &containers); err != nil {
		return IsolatedRuntimeIsolationEvidence{}, &IsolatedRecoveryError{
			Code:  "isolation_violation",
			Cause: fmt.Errorf("decode clone container inspection: %w", err),
		}
	}

	liveSet := map[string]bool{req.StagingVolume: true}
	cloneVolSet := map[string]bool{}
	for _, vol := range req.Volumes {
		liveSet[vol.LiveName] = true
		cloneVolSet[vol.CloneName] = true
	}

	netNames := map[string]bool{}
	for _, c := range containers {
		for k := range c.Config.Labels {
			if strings.HasPrefix(k, "traefik.") || strings.HasPrefix(k, "io.stackkit.route.") {
				return IsolatedRuntimeIsolationEvidence{}, &IsolatedRecoveryError{
					Code:  "isolation_violation",
					Cause: fmt.Errorf("clone container retained forbidden routing label %q", k),
				}
			}
		}
		for _, m := range c.Mounts {
			if m.Source == "/var/run/docker.sock" || strings.HasSuffix(m.Source, "/docker.sock") {
				return IsolatedRuntimeIsolationEvidence{}, &IsolatedRecoveryError{
					Code:  "isolation_violation",
					Cause: errors.New("clone container mounts Docker socket"),
				}
			}
			if m.Type == "volume" {
				if liveSet[m.Name] || !cloneVolSet[m.Name] {
					return IsolatedRuntimeIsolationEvidence{}, &IsolatedRecoveryError{
						Code:  "isolation_violation",
						Cause: fmt.Errorf("clone container mounted unauthorized or live volume %q", m.Name),
					}
				}
			}
			if m.Type == "bind" && m.RW {
				return IsolatedRuntimeIsolationEvidence{}, &IsolatedRecoveryError{
					Code:  "isolation_violation",
					Cause: fmt.Errorf("clone container holds writable host bind mount %q", m.Source),
				}
			}
		}
		for _, bindings := range c.HostConfig.PortBindings {
			for _, b := range bindings {
				if b.HostIP != "127.0.0.1" {
					return IsolatedRuntimeIsolationEvidence{}, &IsolatedRecoveryError{
						Code:  "isolation_violation",
						Cause: fmt.Errorf("clone container published port on non-loopback host IP %q", b.HostIP),
					}
				}
			}
		}
		for netName := range c.NetworkSettings.Networks {
			if netName == "bridge" || netName == "host" || netName == "none" ||
				netName == "stackkit-routing" || netName == "stackkit-workload-egress" || strings.Contains(netName, "routing") {
				return IsolatedRuntimeIsolationEvidence{}, &IsolatedRecoveryError{
					Code:  "isolation_violation",
					Cause: fmt.Errorf("clone container attached to disallowed network %q", netName),
				}
			}
			netNames[netName] = true
		}
	}

	masqueradeDisabled, err := verifyCloneNetworks(ctx, rt, req, netNames)
	if err != nil {
		return IsolatedRuntimeIsolationEvidence{}, err
	}
	return IsolatedRuntimeIsolationEvidence{
		LiveVolumesUnmounted:           true,
		InternalNetworksOnly:           true,
		MasqueradeDisabled:             masqueradeDisabled,
		RoutingLabelsStripped:          true,
		PublishedHostPortsOnlyLoopback: true,
	}, nil
}

func verifyCloneNetworks(
	ctx context.Context,
	rt *dockerRuntime,
	req IsolatedApplicationRecoveryRequest,
	netNames map[string]bool,
) (bool, error) {
	if len(netNames) == 0 {
		return false, &IsolatedRecoveryError{
			Code:  "isolation_violation",
			Cause: errors.New("clone containers have no attached networks"),
		}
	}
	args := []string{"network", "inspect"}
	sorted := make([]string, 0, len(netNames))
	for n := range netNames {
		sorted = append(sorted, n)
	}
	sort.Strings(sorted)
	args = append(args, sorted...)
	raw, err := rt.docker(ctx, args...)
	if err != nil {
		return false, &IsolatedRecoveryError{
			Code:  "isolation_violation",
			Cause: fmt.Errorf("inspect clone networks: %w", err),
		}
	}
	var networks []inspectNetworkRecord
	if err := json.Unmarshal(raw, &networks); err != nil {
		return false, &IsolatedRecoveryError{
			Code:  "isolation_violation",
			Cause: fmt.Errorf("decode clone network inspection: %w", err),
		}
	}

	healthNetworkFull := req.CloneProject + "_" + req.HealthNetwork
	sawHealth := false
	masqueradeDisabled := true
	for _, netRec := range networks {
		if netRec.Name == healthNetworkFull {
			sawHealth = true
			if netRec.Options["com.docker.network.bridge.enable_ip_masquerade"] != "false" {
				masqueradeDisabled = false
				return false, &IsolatedRecoveryError{
					Code:  "isolation_violation",
					Cause: fmt.Errorf("clone health bridge %q does not disable outbound masquerading", netRec.Name),
				}
			}
			continue
		}
		if !netRec.Internal {
			return false, &IsolatedRecoveryError{
				Code:  "isolation_violation",
				Cause: fmt.Errorf("clone network %q is not internal-only", netRec.Name),
			}
		}
	}
	return sawHealth && masqueradeDisabled, nil
}

func cleanupIsolatedCloneResources(ctx context.Context, rt *dockerRuntime, req IsolatedApplicationRecoveryRequest) error {
	var errs []error
	if _, err := rt.docker(ctx, append(cloneComposeBaseArgs(req), "down", "--volumes", "--remove-orphans")...); err != nil {
		errs = append(errs, err)
	}

	labelFilter := "label=" + "io.stackkit.restore-drill.operation=" + req.DrillID
	if psOut, err := rt.docker(ctx, "ps", "-a", "-q", "--filter", labelFilter); err == nil {
		for _, id := range strings.Fields(string(psOut)) {
			if _, rmErr := rt.docker(ctx, "rm", "-f", id); rmErr != nil {
				errs = append(errs, rmErr)
			}
		}
	}
	for _, vol := range req.Volumes {
		if _, err := rt.docker(ctx, "volume", "inspect", vol.CloneName); err == nil {
			if _, rmErr := rt.docker(ctx, "volume", "rm", "-f", vol.CloneName); rmErr != nil {
				errs = append(errs, rmErr)
			}
		}
	}
	if netOut, err := rt.docker(ctx, "network", "ls", "-q", "--filter", labelFilter); err == nil {
		for _, id := range strings.Fields(string(netOut)) {
			if _, rmErr := rt.docker(ctx, "network", "rm", id); rmErr != nil {
				errs = append(errs, rmErr)
			}
		}
	}

	// Verify zero lingering labeled resources remain.
	if remPS, err := rt.docker(ctx, "ps", "-a", "-q", "--filter", labelFilter); err == nil && strings.TrimSpace(string(remPS)) != "" {
		errs = append(errs, fmt.Errorf("clone containers remain after cleanup: %s", strings.TrimSpace(string(remPS))))
	}
	if remNet, err := rt.docker(ctx, "network", "ls", "-q", "--filter", labelFilter); err == nil && strings.TrimSpace(string(remNet)) != "" {
		errs = append(errs, fmt.Errorf("clone networks remain after cleanup: %s", strings.TrimSpace(string(remNet))))
	}
	for _, vol := range req.Volumes {
		if !slices.Contains([]string{req.StagingVolume, vol.LiveName}, vol.CloneName) {
			if _, err := rt.docker(ctx, "volume", "inspect", vol.CloneName); err == nil {
				errs = append(errs, fmt.Errorf("clone volume %q remains after cleanup", vol.CloneName))
			}
		}
	}
	return errors.Join(errs...)
}
