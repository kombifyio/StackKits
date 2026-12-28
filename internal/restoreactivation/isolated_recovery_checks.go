package restoreactivation

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"
)

func verifyLocalCloneImages(ctx context.Context, rt *dockerRuntime, components []IsolatedComponentInput) error {
	seen := map[string]bool{}
	for _, comp := range components {
		ref := comp.ImageRef
		if comp.ImageDigest != "" {
			ref += "@" + comp.ImageDigest
		}
		if seen[ref] {
			continue
		}
		seen[ref] = true
		if _, err := rt.docker(ctx, "image", "inspect", "--format", "{{.Id}}", ref); err != nil {
			return &IsolatedRecoveryError{
				Code:  "missing_dependency",
				Cause: fmt.Errorf("required local container image %q for component %q is unavailable: %w", ref, comp.ID, err),
			}
		}
	}
	return nil
}

func requireNoExistingCloneResources(ctx context.Context, rt *dockerRuntime, req IsolatedApplicationRecoveryRequest) error {
	psOut, err := rt.docker(ctx, "ps", "-a", "--filter", "label=com.docker.compose.project="+req.CloneProject, "--format", "{{.ID}}")
	if err == nil && strings.TrimSpace(string(psOut)) != "" {
		return &IsolatedRecoveryError{
			Code:  "isolation_violation",
			Cause: fmt.Errorf("unexpected existing containers found for clone project %q", req.CloneProject),
		}
	}
	for _, vol := range req.Volumes {
		if _, err := rt.docker(ctx, "volume", "inspect", vol.CloneName); err == nil {
			return &IsolatedRecoveryError{
				Code:  "isolation_violation",
				Cause: fmt.Errorf("unexpected existing clone volume %q", vol.CloneName),
			}
		}
	}
	return nil
}

func verifyIsolatedDependencies(
	ctx context.Context,
	rt *dockerRuntime,
	req IsolatedApplicationRecoveryRequest,
) ([]IsolatedDependencyCheck, error) {
	raw, err := rt.docker(ctx, append(cloneComposeBaseArgs(req), "ps", "--all", "--no-trunc", "--format", "json")...)
	if err != nil {
		return nil, &IsolatedRecoveryError{
			Code:  "missing_dependency",
			Cause: fmt.Errorf("observe clone service statuses: %w", err),
		}
	}
	statuses, err := parseComposeReadinessStatuses(raw)
	if err != nil {
		return nil, &IsolatedRecoveryError{Code: "missing_dependency", Cause: err}
	}

	checks := make([]IsolatedDependencyCheck, 0, len(req.Components))
	for _, comp := range req.Components {
		st, ok := statuses[comp.ID]
		if !ok {
			return nil, &IsolatedRecoveryError{
				Code:  "missing_dependency",
				Cause: fmt.Errorf("clone component %q is missing from runtime status", comp.ID),
			}
		}
		ready := false
		if comp.Lifecycle == "one-shot" {
			ready = st.State == "exited" && st.ExitCode == 0
		} else {
			ready = st.State == "running" && (st.Health == "" || st.Health == "healthy")
		}
		if !ready && comp.HealthFailure != "degraded" {
			return nil, &IsolatedRecoveryError{
				Code:  "app_not_ready",
				Cause: fmt.Errorf("clone component %q is not ready (state=%q, health=%q, exitCode=%d)", comp.ID, st.State, st.Health, st.ExitCode),
			}
		}
		checks = append(checks, IsolatedDependencyCheck{
			ComponentRef: comp.ID,
			Role:         comp.Role,
			Lifecycle:    comp.Lifecycle,
			State:        st.State,
			Health:       st.Health,
			ExitCode:     st.ExitCode,
			Ready:        ready,
		})
	}
	sort.Slice(checks, func(i, j int) bool { return checks[i].ComponentRef < checks[j].ComponentRef })
	return checks, nil
}

const pgReadbackScript = `user=${POSTGRES_USER:-$1}
db=${POSTGRES_DB:-$2}
if [ -n "${POSTGRES_PASSWORD_FILE:-}" ] && [ -r "${POSTGRES_PASSWORD_FILE}" ]; then
  export PGPASSWORD="$(cat "${POSTGRES_PASSWORD_FILE}")"
elif [ -n "${POSTGRES_PASSWORD:-}" ]; then
  export PGPASSWORD="${POSTGRES_PASSWORD}"
fi
pg_isready -U "$user" -d "$db" >/dev/null
psql -X -v ON_ERROR_STOP=1 -U "$user" -d "$db" -tAc "SELECT count(*) FROM information_schema.tables WHERE table_schema = 'public';"`

func verifyIsolatedPostgreSQL(
	ctx context.Context,
	rt *dockerRuntime,
	req IsolatedApplicationRecoveryRequest,
) (int64, error) {
	idOut, err := rt.docker(ctx, append(cloneComposeBaseArgs(req), "ps", "-q", req.DatabaseComponent)...)
	if err != nil || strings.TrimSpace(string(idOut)) == "" {
		return 0, &IsolatedRecoveryError{
			Code:  "database_not_ready",
			Cause: fmt.Errorf("locate clone PostgreSQL container for %q: %w", req.DatabaseComponent, err),
		}
	}
	containerID := strings.Fields(string(idOut))[0]
	out, err := rt.docker(ctx, "exec", containerID, "/bin/sh", "-ceu", pgReadbackScript, "--", req.DatabaseUser, req.DatabaseName)
	if err != nil {
		return 0, &IsolatedRecoveryError{
			Code:  "database_not_ready",
			Cause: fmt.Errorf("PostgreSQL readiness/readback check failed: %w", err),
		}
	}
	lines := strings.Fields(string(out))
	if len(lines) == 0 {
		return 0, &IsolatedRecoveryError{
			Code:  "database_not_ready",
			Cause: errors.New("PostgreSQL readback returned empty output"),
		}
	}
	count, err := strconv.ParseInt(lines[len(lines)-1], 10, 64)
	if err != nil || count < 0 {
		return 0, &IsolatedRecoveryError{
			Code:  "database_not_ready",
			Cause: fmt.Errorf("PostgreSQL public table count is malformed: %q", string(out)),
		}
	}
	return count, nil
}

func probeIsolatedEntryHTTP(ctx context.Context, rt *dockerRuntime, req IsolatedApplicationRecoveryRequest) (int, error) {
	portOut, err := rt.docker(ctx, append(cloneComposeBaseArgs(req), "port", req.EntryComponent, strconv.Itoa(req.EntryHealthPort))...)
	if err != nil {
		return 0, &IsolatedRecoveryError{
			Code:  "app_not_ready",
			Cause: fmt.Errorf("resolve loopback health port for %q: %w", req.EntryComponent, err),
		}
	}
	host, port, err := net.SplitHostPort(strings.TrimSpace(string(portOut)))
	if err != nil || host != "127.0.0.1" {
		return 0, &IsolatedRecoveryError{
			Code:  "isolation_violation",
			Cause: fmt.Errorf("clone entry port binding %q is not restricted to 127.0.0.1", strings.TrimSpace(string(portOut))),
		}
	}
	target := fmt.Sprintf("http://%s%s", net.JoinHostPort(host, port), req.EntryHealthPath)
	transport := &http.Transport{Proxy: nil}
	defer transport.CloseIdleConnections()
	client := &http.Client{
		Timeout:   5 * time.Second,
		Transport: transport,
		CheckRedirect: func(_ *http.Request, _ []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}

	deadline := time.Now().Add(isolatedCloneHTTPTimeout)
	var lastStatus int
	var lastErr error
	for {
		httpReq, reqErr := http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
		if reqErr != nil {
			return 0, &IsolatedRecoveryError{Code: "app_not_ready", Cause: reqErr}
		}
		resp, doErr := client.Do(httpReq)
		if doErr == nil {
			_ = resp.Body.Close()
			lastStatus = resp.StatusCode
			if resp.StatusCode >= 200 && resp.StatusCode < 400 {
				return resp.StatusCode, nil
			}
			lastErr = fmt.Errorf("HTTP %d from %s", resp.StatusCode, req.EntryHealthPath)
		} else {
			lastErr = doErr
		}
		if time.Now().After(deadline) || ctx.Err() != nil {
			break
		}
		timer := time.NewTimer(time.Second)
		select {
		case <-ctx.Done():
			timer.Stop()
			return lastStatus, &IsolatedRecoveryError{Code: "app_not_ready", Cause: ctx.Err()}
		case <-timer.C:
		}
	}
	return lastStatus, &IsolatedRecoveryError{
		Code:  "app_not_ready",
		Cause: fmt.Errorf("isolated application HTTP readiness check failed: %w", lastErr),
	}
}
