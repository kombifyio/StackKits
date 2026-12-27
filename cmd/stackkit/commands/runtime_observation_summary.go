package commands

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/kombifyio/stackkits/internal/architecturev2"
	"github.com/kombifyio/stackkits/internal/generationartifact"
	"github.com/kombifyio/stackkits/internal/servicecontrol"
)

func runtimeObservationRunID(now time.Time) string {
	if rolloutRecorder != nil {
		if runID := strings.TrimSpace(rolloutRecorder.RunID()); runID != "" {
			return runID
		}
	}
	if deployLog != nil {
		if runID := strings.TrimSpace(deployLog.RunID()); runID != "" {
			return runID
		}
	}
	return "runtime-observation-" + now.UTC().Format("20060102T150405.000000000Z")
}

func historicalRuntimeObservationIdentity(appliedAt time.Time) (time.Time, string) {
	observedAt := appliedAt.UTC()
	return observedAt, "runtime-observation-" + observedAt.Format("20060102T150405.000000000Z")
}

func unavailableArchitectureV2ProcessRuntime() *architectureV2RuntimeVerifySummary {
	return &architectureV2RuntimeVerifySummary{
		ExecutionMode: "standard-process",
		Live:          false,
		Status:        "unavailable",
		ServiceCount:  0,
		ProbeCount:    0,
	}
}

func readArchitectureV2AccessSummary(workspaceRoot string, plan generationartifact.VerifiedPlan, apply architecturev2.ApplyResultSummary) (*accessSummary, error) {
	path := filepath.Join(workspaceRoot, ".stackkit", "access.json")
	raw, err := os.ReadFile(path) // #nosec G304 -- This reads the fixed .stackkit/access.json file in the local CLI workspace.
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read Architecture v2 access manifest: %w", err)
	}
	var summary accessSummary
	if err := json.Unmarshal(raw, &summary); err != nil {
		return nil, fmt.Errorf("decode Architecture v2 access manifest: %w", err)
	}
	expected, err := buildArchitectureV2AccessSummary(plan, apply)
	if err != nil {
		return nil, err
	}
	if architectureV2AccessSummaryMatches(&summary, expected) {
		return &summary, nil
	}
	// Existing two-server Modern Homelab installations applied by an earlier CLI
	// wrote an unfiltered access.json before per-node scoping. Accept that exact
	// verified legacy manifest and return the host-scoped projection until the
	// next Apply rewrites access.json.
	if expected.StackKit == "modern-homelab" {
		legacy, legacyErr := buildArchitectureV2AccessSummaryFromCanonical(plan.Canonical(), architectureV2AccessBinding{
			PlanHash: plan.Binding().PlanHash, ApplyResultHash: apply.ResultHash, AppliedAt: apply.AppliedAt,
		}, nil, false)
		if legacyErr == nil && architectureV2AccessSummaryMatches(&summary, legacy) {
			expected.SignInOriginURL = summary.SignInOriginURL
			expected.ClientTrust = summary.ClientTrust
			expected.SecondDevice = summary.SecondDevice
			return expected, nil
		}
	}
	return nil, errors.New("Architecture v2 access manifest differs from the verified plan or Apply result")
}

func architectureV2AccessSummaryMatches(summary, expected *accessSummary) bool {
	if (summary.SchemaVersion != "stackkit.access-manifest/v2" && summary.SchemaVersion != expected.SchemaVersion) || summary.StackID != expected.StackID || summary.PlanHash != expected.PlanHash ||
		summary.ApplyResultHash != expected.ApplyResultHash || summary.StackKit != expected.StackKit ||
		summary.StackKitVersion != expected.StackKitVersion || summary.Mode != expected.Mode || summary.Domain != expected.Domain ||
		summary.SubdomainPrefix != expected.SubdomainPrefix || summary.HubURL != expected.HubURL ||
		!slices.Equal(summary.SetupActions, expected.SetupActions) || !summary.GeneratedAt.Equal(expected.GeneratedAt) ||
		!exactArchitectureV2AccessServices(summary.Services, expected.Services) {
		return false
	}
	if summary.SchemaVersion == expected.SchemaVersion && !exactArchitectureV2RuntimeServices(summary.RuntimeServices, expected.RuntimeServices) {
		return false
	}
	return true
}

func exactArchitectureV2RuntimeServices(actual, expected []accessRuntimeService) bool {
	if len(actual) != len(expected) {
		return false
	}
	byIdentity := make(map[string]accessRuntimeService, len(actual))
	for _, service := range actual {
		key := service.RuntimeIdentity.RuntimeRef + "\x00" + service.ServiceKey
		if service.ServiceKey == "" || service.ApplicationKey == "" || service.DisplayName == "" || service.Role == "" || service.Lifecycle == "" || service.OperationalImpact == "" || service.RuntimeIdentity.Kind == "" || service.RuntimeIdentity.Adapter == "" || service.RuntimeIdentity.RuntimeRef == "" {
			return false
		}
		if _, duplicate := byIdentity[key]; duplicate {
			return false
		}
		byIdentity[key] = service
	}
	for _, want := range expected {
		got, ok := byIdentity[want.RuntimeIdentity.RuntimeRef+"\x00"+want.ServiceKey]
		if !ok || got != want {
			return false
		}
	}
	return true
}

func exactArchitectureV2AccessServices(actual, expected []accessService) bool {
	if len(actual) != len(expected) {
		return false
	}
	byKey := make(map[string]accessService, len(actual))
	for _, service := range actual {
		if service.Key == "" {
			return false
		}
		if _, duplicate := byKey[service.Key]; duplicate {
			return false
		}
		byKey[service.Key] = service
	}
	for _, want := range expected {
		got, ok := byKey[want.Key]
		if !ok || got.Name != want.Name || got.DisplayName != want.DisplayName || got.ToolName != want.ToolName ||
			got.ModuleSlug != want.ModuleSlug || got.RouteSlug != want.RouteSlug || got.RouteRef != want.RouteRef ||
			got.Section != want.Section || got.URL != want.URL || got.Host != want.Host || got.Status != want.Status ||
			!slices.Equal(got.LegacyAliases, want.LegacyAliases) || !validArchitectureV2ServiceControlProjection(got, want) {
			return false
		}
	}
	return true
}

func validArchitectureV2ServiceControlProjection(got, expected accessService) bool {
	if got.DesiredState == expected.DesiredState && slices.Equal(got.AllowedActions, expected.AllowedActions) && got.EvidenceRef == expected.EvidenceRef {
		return true
	}
	if len(expected.AllowedActions) == 0 {
		return false
	}
	if (got.DesiredState != servicecontrol.DesiredRunning && got.DesiredState != servicecontrol.DesiredStopped) ||
		!slices.Equal(got.AllowedActions, expected.AllowedActions) ||
		!strings.HasPrefix(got.EvidenceRef, "stackkit-evidence://service-control/") ||
		!architectureV2AccessDigestPattern.MatchString(strings.TrimPrefix(got.EvidenceRef, "stackkit-evidence://service-control/")) {
		return false
	}
	return got.DesiredState != servicecontrol.DesiredStopped || slices.Contains(got.AllowedActions, servicecontrol.ActionStop)
}
