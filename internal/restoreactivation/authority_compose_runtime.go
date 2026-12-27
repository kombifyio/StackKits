package restoreactivation

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"path"
	"slices"
	"strings"

	"github.com/kombifyio/stackkits/internal/confinedfs"
	"github.com/kombifyio/stackkits/internal/localbackuppolicy"
	"gopkg.in/yaml.v3"
)

type standaloneComposeCustodyDocument struct {
	Name     string                                     `yaml:"name"`
	Services map[string]standaloneComposeCustodyService `yaml:"services"`
	Volumes  map[string]map[string]any                  `yaml:"volumes"`
}

type standaloneComposeCustodyService struct {
	Image string `yaml:"image"`
	// Volumes holds short "name:target" mounts and long-form binds; only named
	// volumes count as logical storage (ADR-0043 game node binds its socket).
	Volumes []any             `yaml:"volumes"`
	Labels  map[string]string `yaml:"labels"`
}

// deriveStandaloneComposeRuntimeContracts reads the typed application runtime
// graph already embedded in the verified CUE-owned source projection. The
// graph, including its exact image pins, is the expected contract; current
// Compose bytes are only an observation and must never redefine it.
func deriveStandaloneComposeRuntimeContracts(
	plan map[string]any,
) (map[string]localbackuppolicy.ApplicationRuntime, error) {
	modules, err := array(plan, "modules")
	if err != nil {
		return nil, errors.New("restoreactivation: plan modules are absent")
	}
	kit, err := object(plan, "kit")
	if err != nil {
		return nil, errors.New("restoreactivation: plan kit identity is absent")
	}
	core, profile, err := selectCoreBackupSource(text(kit, "slug"), modules)
	if err != nil {
		return nil, err
	}
	rawSource, _, err := readSourcePolicy(core, profile.policyOutputRef)
	if err != nil {
		return nil, err
	}
	var source localbackuppolicy.Source
	encoded, err := json.Marshal(rawSource)
	if err != nil {
		return nil, fmt.Errorf("restoreactivation: encode backup source authority: %w", err)
	}
	if err := json.Unmarshal(encoded, &source); err != nil {
		return nil, fmt.Errorf("restoreactivation: decode backup source authority: %w", err)
	}
	if err := localbackuppolicy.ValidateSourceProjection(source); err != nil {
		return nil, fmt.Errorf("restoreactivation: backup source authority is not the governed projection: %w", err)
	}
	runtimes := make(map[string]localbackuppolicy.ApplicationRuntime, len(source.ApplicationRuntimes))
	for _, runtime := range source.ApplicationRuntimes {
		if _, duplicate := runtimes[runtime.ComposeProject]; duplicate {
			return nil, fmt.Errorf("restoreactivation: duplicate standalone Application runtime %q", runtime.ComposeProject)
		}
		runtimes[runtime.ComposeProject] = runtime
	}
	return runtimes, nil
}

func bindStandaloneComposeCustody(
	workspaceRoot, project string,
	expectedLogicalVolumes []string,
	expectedRuntime localbackuppolicy.ApplicationRuntime,
) (StandaloneComposeRuntimeCustody, error) {
	relativePath := path.Join(".stackkit", "runtime", "applications", project, "compose.yaml")
	environmentPath := path.Join(".stackkit", "runtime", "applications", project, ".env")
	return bindComposeRuntimeCustody(workspaceRoot, project, relativePath, environmentPath, expectedLogicalVolumes, expectedRuntime)
}

func bindComposeRuntimeCustody(
	workspaceRoot, project, relativePath, environmentPath string,
	expectedLogicalVolumes []string,
	expectedRuntime localbackuppolicy.ApplicationRuntime,
) (StandaloneComposeRuntimeCustody, error) {
	root, err := confinedfs.Open(workspaceRoot)
	if err != nil {
		return StandaloneComposeRuntimeCustody{}, err
	}
	defer func() { _ = root.Close() }()
	transaction, err := root.BeginTransaction()
	if err != nil {
		return StandaloneComposeRuntimeCustody{}, err
	}
	defer func() { _ = transaction.Close() }()
	raw, err := readStandaloneComposeCustodyFile(transaction, relativePath, false)
	if err != nil {
		return StandaloneComposeRuntimeCustody{}, errors.New("standalone Compose custody is not a bounded plain file")
	}
	var document standaloneComposeCustodyDocument
	if err := yaml.Unmarshal(raw, &document); err != nil || document.Name != project || len(document.Services) == 0 {
		return StandaloneComposeRuntimeCustody{}, errors.New("standalone Compose custody does not bind the expected project")
	}
	expectedServices := make(map[string]struct{}, len(expectedRuntime.Components))
	hasDegradedComponent := slices.ContainsFunc(expectedRuntime.Components, func(component localbackuppolicy.ApplicationRuntimeComponent) bool {
		return component.HealthFailure == "degraded"
	})
	readiness := make([]ComposeRuntimeReadiness, 0, len(expectedRuntime.Components))
	for _, component := range expectedRuntime.Components {
		expectedServices[component.ComponentRef] = struct{}{}
		service, exists := document.Services[component.ComponentRef]
		if !exists || service.Image != component.ImageRef+"@"+component.ImageDigest {
			return StandaloneComposeRuntimeCustody{}, fmt.Errorf("standalone Compose service %q does not match its CUE-owned pinned image", component.ComponentRef)
		}
		if hasDegradedComponent {
			healthFailure := component.HealthFailure
			if healthFailure == "" {
				healthFailure = "blocking"
			}
			if service.Labels["io.stackkit.health-failure"] != healthFailure ||
				service.Labels["io.stackkit.lifecycle"] != component.Lifecycle {
				return StandaloneComposeRuntimeCustody{}, fmt.Errorf("standalone Compose service %q does not match its CUE-owned readiness", component.ComponentRef)
			}
			readiness = append(readiness, ComposeRuntimeReadiness{
				ComponentRef: component.ComponentRef, Lifecycle: component.Lifecycle,
				HealthFailure: healthFailure,
			})
		}
	}
	if unlisted, volume := expectedRuntime.UnlistedComponent(); unlisted != "" {
		if _, running := document.Services[unlisted]; running {
			expectedServices[unlisted] = struct{}{}
			expectedLogicalVolumes = append(slices.Clone(expectedLogicalVolumes), volume)
		}
	}
	if len(document.Services) != len(expectedServices) {
		return StandaloneComposeRuntimeCustody{}, errors.New("standalone Compose service set differs from the CUE-owned runtime graph")
	}
	for serviceName := range document.Services {
		if _, exists := expectedServices[serviceName]; !exists {
			return StandaloneComposeRuntimeCustody{}, fmt.Errorf("standalone Compose contains unselected service %q", serviceName)
		}
	}
	declared := make(map[string]struct{}, len(document.Volumes))
	for name := range document.Volumes {
		declared[name] = struct{}{}
	}
	mounted := map[string]struct{}{}
	for _, service := range document.Services {
		for _, raw := range service.Volumes {
			switch mount := raw.(type) {
			case string:
				if name, _, found := strings.Cut(mount, ":"); found {
					mounted[name] = struct{}{}
				}
			case map[string]any:
				if kind, _ := mount["type"].(string); kind == "volume" {
					if name, _ := mount["source"].(string); name != "" {
						mounted[name] = struct{}{}
					}
				}
			}
		}
	}
	if len(declared) != len(expectedLogicalVolumes) {
		return StandaloneComposeRuntimeCustody{}, errors.New("standalone Compose volume set differs from the resolved storage allocation")
	}
	for _, name := range expectedLogicalVolumes {
		if _, exists := declared[name]; !exists {
			return StandaloneComposeRuntimeCustody{}, errors.New("standalone Compose omits a resolved storage allocation")
		}
		if _, exists := mounted[name]; !exists {
			return StandaloneComposeRuntimeCustody{}, errors.New("standalone Compose does not mount a resolved storage allocation")
		}
	}
	sum := sha256.Sum256(raw)
	environment, err := readStandaloneComposeCustodyFile(transaction, environmentPath, true)
	if err != nil {
		return StandaloneComposeRuntimeCustody{}, errors.New("standalone Compose environment custody is not a bounded plain file")
	}
	environmentSum := sha256.Sum256(environment)
	return StandaloneComposeRuntimeCustody{
		Project: project,
		Runtime: ComposeRuntime{
			Project: project, Path: relativePath, Digest: "sha256:" + hex.EncodeToString(sum[:]),
			EnvironmentPath: environmentPath, EnvironmentDigest: "sha256:" + hex.EncodeToString(environmentSum[:]),
			Readiness: readiness,
		},
		Compose:     StandaloneComposeRuntimeFile{Path: relativePath, Mode: "0600", Data: append([]byte(nil), raw...)},
		Environment: StandaloneComposeRuntimeFile{Path: environmentPath, Mode: "0600", Data: append([]byte(nil), environment...)},
	}, nil
}

func readStandaloneComposeCustodyFile(
	transaction *confinedfs.Transaction,
	relativePath string,
	allowEmpty bool,
) ([]byte, error) {
	data, info, err := transaction.ReadStableBounded(relativePath, 1<<20)
	if err != nil || info == nil || info.Size() > 1<<20 || (!allowEmpty && info.Size() == 0) {
		return nil, errors.New("standalone Compose custody file is not bounded")
	}
	return append([]byte(nil), data...), nil
}
