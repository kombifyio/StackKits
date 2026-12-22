package nativehost

import (
	"context"
	"errors"
	"fmt"
	"os/exec"
	"slices"

	"gopkg.in/yaml.v3"

	"github.com/kombifyio/stackkits/internal/localevidence"
)

// VerifyAppliedCoreCompose requires that every service of the signed core
// Compose definition runs from its image and passes its health check. The core
// has no one-shot service; a joined server runs no identity authority. It reads
// container state only, so it holds for a definition of any release.
func VerifyAppliedCoreCompose(ctx context.Context, workspaceRoot, moduleRef string, definition []byte) error {
	_, project, ok := NativeComposeProject(moduleRef)
	if !ok {
		return fmt.Errorf("module %q owns no core Compose project", moduleRef)
	}
	var compose struct {
		Name     string `yaml:"name"`
		Services map[string]struct {
			Image       string    `yaml:"image"`
			Profiles    []string  `yaml:"profiles"`
			Healthcheck yaml.Node `yaml:"healthcheck"`
		} `yaml:"services"`
	}
	if err := yaml.Unmarshal(definition, &compose); err != nil {
		return fmt.Errorf("read the core Compose definition: %w", err)
	}
	if compose.Name != project || len(compose.Services) == 0 {
		return errors.New("the core Compose definition belongs to another project")
	}
	command := exec.CommandContext(ctx, "docker", "compose", "--project-name", project, "ps", "--all", "--no-trunc", "--format", "json") //nolint:gosec // closed core project names, read only
	raw, err := command.Output()
	if err != nil {
		return fmt.Errorf("read the core services: %w", err)
	}
	statuses, err := parseStandaloneComposeStatuses(raw)
	if err != nil {
		return err
	}
	joined := localevidence.JoinedCoreActive(workspaceRoot)
	var down []string
	for service, definition := range compose.Services {
		if joined && slices.Contains(definition.Profiles, localevidence.ComposeAuthorityProfile) {
			continue
		}
		status := statuses[service]
		healthy := status.Health == "healthy" || (status.Health == "" && definition.Healthcheck.IsZero())
		if status.State != "running" || status.Image != definition.Image || !healthy {
			down = append(down, service)
		}
	}
	if len(down) != 0 {
		slices.Sort(down)
		return fmt.Errorf("core services %v do not run healthy from their applied image", down)
	}
	return nil
}
