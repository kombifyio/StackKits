package nativehost

import (
	"context"
	"errors"
	"net/http"
	"slices"
)

// platformSetupActions are the owner actions whose whole effect is the local
// application API session; actions that also need standalone-only host
// operations (media import, connectors, model pulls) stay unsupported.
var platformSetupActions = []string{"immich-owner-bootstrap", "cloudreve-owner-bootstrap", "vault-owner-invite"}

// coolifyApplicationSetupAdapter gives a Coolify-managed workload the same native
// setup as standalone Compose: Coolify runs the exact generated bundle, so the loopback session and its per-request identity
// checks are unchanged. The verified manager custody selects only the physical
// Compose project; no manager API or credential takes part in a request.
type coolifyApplicationSetupAdapter struct{}

func (coolifyApplicationSetupAdapter) SupportsNativeAction(action string) bool {
	return slices.Contains(platformSetupActions, action)
}

func (coolifyApplicationSetupAdapter) WithHTTP(ctx context.Context, workspace string, deployment SelectedPaaSWorkloadDeployment, run func(*http.Client, string) error) error {
	return withCoolifyHTTP(ctx, workspace, deployment, run, true)
}

func withCoolifyHTTP(ctx context.Context, workspace string, deployment SelectedPaaSWorkloadDeployment, run func(*http.Client, string) error, ensureIdentity bool) error {
	if deployment.RuntimeAdapter.ID != "coolify" {
		return errors.New("application setup adapter differs from the selected workload manager")
	}
	o, state, _, err := coolifyOwnedWorkload(ctx, workspace, deployment)
	if err != nil {
		return err
	}
	if state.Deployment.ExternalID == "" {
		return errors.New("Coolify setup requires the signed service identity")
	}
	return o.prepared.withRuntimeProjectHTTP(ctx, deployment, run, ensureIdentity, state.Deployment.ExternalID)
}
