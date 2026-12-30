package nativehost

import (
	"context"
	"errors"
	"path/filepath"

	"github.com/kombifyio/stackkits/internal/appsetup"
)

const opencloudWorkloadModuleRef = "stackkits-opencloud-runtime"

// StandaloneComposeOpenCloud issues OpenCloud app tokens inside the admitted
// standalone Compose `files=opencloud` deployment. Every call verifies
// persisted Compose custody; a token travels over the exec's stdout only and
// never enters command arguments, logs, or returned diagnostics.
type StandaloneComposeOpenCloud struct {
	operations *osStandaloneComposeWorkloadOperations
	project    standaloneComposeProject
}

// NewStandaloneComposeOpenCloud admits the exact OpenCloud deployment with its
// persisted Compose custody intact.
func NewStandaloneComposeOpenCloud(ctx context.Context, workspace string, deployment SelectedPaaSWorkloadDeployment) (*StandaloneComposeOpenCloud, error) {
	if deployment.ModuleRef != opencloudWorkloadModuleRef {
		return nil, errors.New("OpenCloud setup belongs only to the OpenCloud Files workload")
	}
	operations, err := NewOSStandaloneComposeWorkloadOperations(workspace)
	if err != nil {
		return nil, err
	}
	o, ok := operations.(*osStandaloneComposeWorkloadOperations)
	if !ok {
		return nil, errors.New("standalone Compose operations have an unexpected implementation")
	}
	project, err := o.prepareWithIdentityMutation(ctx, deployment, false)
	if err != nil {
		return nil, err
	}
	if err := o.verifyPersisted(project); err != nil {
		return nil, err
	}
	if _, found := standaloneComposeComponent(project.bundle.Components, "opencloud"); !found || project.bundle.ModuleRef != opencloudWorkloadModuleRef {
		return nil, errors.New("the OpenCloud bundle has no opencloud component")
	}
	return &StandaloneComposeOpenCloud{operations: o, project: project}, nil
}

// IssueAppToken runs `opencloud auth-app create` for one account and returns
// the new token in memory only.
func (h *StandaloneComposeOpenCloud) IssueAppToken(ctx context.Context, username, expiration string) (string, error) {
	if err := appsetup.ValidateOpenCloudAppTokenRequest(username, expiration); err != nil {
		return "", err
	}
	if err := h.operations.verifyPersisted(h.project); err != nil {
		return "", err
	}
	args := []string{
		"compose", "--project-name", h.project.name, "--env-file", filepath.Join(h.project.directory, ".env"),
		"-f", filepath.Join(h.project.directory, "compose.yaml"),
		"exec", "-T", "opencloud",
		"opencloud", "auth-app", "create", "--user-name=" + username, "--expiration=" + expiration,
	}
	raw, err := h.operations.runner.Run(ctx, args, h.project.directory)
	defer clear(raw)
	if err != nil {
		// Never include raw command output here so no token bytes can ever leak.
		return "", errors.New("OpenCloud issued no app token")
	}
	return appsetup.ParseOpenCloudAppToken(raw, username)
}
