package commands

import (
	"github.com/kombifyio/stackkits/internal/architecturev2"
	"github.com/kombifyio/stackkits/internal/runtimeexecutor/opentofu"
)

func architectureV2LocalCoolifyRegistrations(workspace, version string) ([]architecturev2.ProductRuntimeOwnerRegistration, error) {
	operations, err := opentofu.NewCoolifyWorkloadOperations(opentofu.Runtime{WorkspaceRoot: workspace})
	if err != nil {
		return nil, err
	}
	var registrations []architecturev2.ProductRuntimeOwnerRegistration
	for _, application := range []string{"esphome", "immich", "cloudreve", "vaultwarden", "jellyfin", "home-assistant"} {
		registration, err := architecturev2.NewProductApplicationRegistration(application, version, "coolify", "stackkits-coolify-runtime", operations)
		if err != nil {
			return nil, err
		}
		registrations = append(registrations, registration)
	}
	return registrations, nil
}
