package nativehost

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"sort"
	"strings"

	"github.com/kombifyio/stackkits/internal/architecturev2renderer"
	"github.com/kombifyio/stackkits/pkg/workloadremoval"
)

type dockerContainerMount struct {
	Type        string `json:"Type"`
	Name        string `json:"Name"`
	Source      string `json:"Source"`
	Destination string `json:"Destination"`
	Driver      string `json:"Driver"`
	RW          bool   `json:"RW"`
}

type dockerContainerInspect struct {
	ID     string `json:"Id"`
	Config struct {
		Labels map[string]string `json:"Labels"`
	} `json:"Config"`
	Mounts []dockerContainerMount `json:"Mounts"`
}

type standaloneComposePresentContainer struct {
	Service     string
	ID          string
	Image       string
	WorkingDir  string
	ConfigFiles string
	Mounts      []dockerContainerMount
}

func standaloneComposeDeploymentFromRemovalRequest(request workloadremoval.Request) (SelectedPaaSWorkloadDeployment, error) {
	deployment, err := standaloneComposeDeploymentFromApplied(request.Applied.RuntimeTargets[0], request.Applied.Artifacts)
	if err != nil {
		return SelectedPaaSWorkloadDeployment{}, err
	}
	for _, artifact := range deployment.AdapterArtifacts {
		if slicesContainsString(deployment.RuntimeAdapter.ArtifactRefs, artifact.ID) {
			if err := requireStandaloneComposeRemovalAdmission(artifact.Content); err != nil {
				return SelectedPaaSWorkloadDeployment{}, err
			}
		}
	}
	return deployment, nil
}

func requireStandaloneComposeRemovalAdmission(raw []byte) error {
	var adapter struct {
		APIVersion string `json:"apiVersion"`
		Kind       string `json:"kind"`
		Adapter    struct {
			ID         string   `json:"id"`
			ModuleRef  string   `json:"moduleRef"`
			Operations []string `json:"operations"`
		} `json:"adapter"`
	}
	if err := json.Unmarshal(raw, &adapter); err != nil {
		return errors.New("applied standalone Compose adapter contract is unreadable")
	}
	if adapter.APIVersion != "stackkit.runtime-adapter/v1" || adapter.Kind != "WorkloadRuntimeAdapter" ||
		adapter.Adapter.ID != standaloneComposeAdapterRef || adapter.Adapter.ModuleRef != standaloneComposeModuleRef {
		return errors.New("applied runtime adapter is not the standalone Compose contract")
	}
	for _, operation := range adapter.Adapter.Operations {
		if operation == "remove" {
			return nil
		}
	}
	return errors.New("applied standalone Compose adapter contract does not admit remove")
}

func slicesContainsString(values []string, want string) bool {
	for _, value := range values {
		if value == want {
			return true
		}
	}
	return false
}

func standaloneComposeRemovalArgs(project standaloneComposeProject, extra ...string) []string {
	return append([]string{
		"compose", "--project-name", project.name, "--env-file", filepath.Join(project.directory, ".env"),
		"-f", filepath.Join(project.directory, "compose.yaml"),
	}, extra...)
}

func (r standaloneComposeRemover) readComposeStatuses(
	ctx context.Context,
	project standaloneComposeProject,
) (map[string]standaloneComposePS, error) {
	raw, err := r.ops.runner.Run(ctx, standaloneComposeRemovalArgs(project, "ps", "--all", "--no-trunc", "--format", "json"), project.directory)
	if err != nil {
		return nil, fmt.Errorf("standalone Docker Compose removal status observation failed: %w", err)
	}
	return parseStandaloneComposeStatusesAllowingEmpty(raw)
}

func parseStandaloneComposeStatusesAllowingEmpty(raw []byte) (map[string]standaloneComposePS, error) {
	if len(bytes.TrimSpace(raw)) == 0 {
		return map[string]standaloneComposePS{}, nil
	}
	return parseStandaloneComposeStatuses(raw)
}

func (r standaloneComposeRemover) inspectPresentContainers(
	ctx context.Context,
	project standaloneComposeProject,
	statuses map[string]standaloneComposePS,
) ([]standaloneComposePresentContainer, error) {
	declared := map[string]architecturev2renderer.ApplicationDeliveryComponentDescriptor{}
	for _, component := range project.bundle.Components {
		declared[component.ID] = component
	}
	var unexpected []string
	for service := range statuses {
		if _, known := declared[service]; !known {
			unexpected = append(unexpected, service)
		}
	}
	if len(unexpected) != 0 {
		sort.Strings(unexpected)
		return nil, fmt.Errorf("standalone Compose project contains undeclared components %q; removal refuses orphan cleanup", unexpected)
	}
	var present []standaloneComposePresentContainer
	for _, component := range project.bundle.Components {
		status, exists := statuses[component.ID]
		if !exists {
			continue
		}
		if status.Image != composeComponentImage(component) {
			return nil, fmt.Errorf("standalone Compose component %q differs from its pinned image", component.ID)
		}
		id := strings.TrimPrefix(strings.TrimSpace(status.ID), "sha256:")
		if !validStandaloneComposeContainerID(id) {
			return nil, fmt.Errorf("standalone Compose component %q has no exact container identity", component.ID)
		}
		inspected, err := r.inspectContainer(ctx, id)
		if err != nil {
			return nil, err
		}
		if err := r.verifyWorkspaceContainer(project, component.ID, inspected); err != nil {
			return nil, err
		}
		present = append(present, standaloneComposePresentContainer{
			Service: component.ID, ID: id, Image: status.Image,
			WorkingDir:  inspected.Config.Labels[composeWorkingDirLabel],
			ConfigFiles: inspected.Config.Labels[composeConfigFilesLabel],
			Mounts:      inspected.Mounts,
		})
	}
	return present, nil
}

func (r standaloneComposeRemover) inspectContainer(ctx context.Context, id string) (dockerContainerInspect, error) {
	raw, err := r.dockerCLI().Run(ctx, []string{"inspect", id})
	if err != nil {
		return dockerContainerInspect{}, fmt.Errorf("inspect standalone Compose container identity: %w", err)
	}
	var values []dockerContainerInspect
	if err := json.Unmarshal(raw, &values); err != nil || len(values) != 1 {
		return dockerContainerInspect{}, errors.New("standalone Compose container inspection is invalid")
	}
	actual := values[0]
	actual.ID = strings.TrimPrefix(actual.ID, "sha256:")
	if actual.ID != id {
		return dockerContainerInspect{}, errors.New("standalone Compose container identity changed during inspection")
	}
	return actual, nil
}

func (r standaloneComposeRemover) verifyWorkspaceContainer(
	project standaloneComposeProject,
	service string,
	inspected dockerContainerInspect,
) error {
	labels := inspected.Config.Labels
	if labels[composeProjectLabel] != project.name || labels[composeServiceLabel] != service {
		return errors.New("standalone Compose container is not the exact applied project service")
	}
	workingDir := labels[composeWorkingDirLabel]
	if workingDir == "" || filepath.Clean(workingDir) != filepath.Clean(project.directory) {
		return errors.New("standalone Compose container is not bound to this owner workspace")
	}
	composeFile := filepath.Clean(filepath.Join(project.directory, "compose.yaml"))
	if !composeConfigFilesExact(labels[composeConfigFilesLabel], composeFile) {
		return errors.New("standalone Compose container is not bound to the exact persisted Compose definition")
	}
	return nil
}

func composeConfigFilesExact(raw, composeFile string) bool {
	if strings.TrimSpace(raw) == "" {
		return false
	}
	parts := strings.Split(raw, ",")
	if len(parts) != 1 {
		return false
	}
	return filepath.Clean(strings.TrimSpace(parts[0])) == filepath.Clean(composeFile)
}
