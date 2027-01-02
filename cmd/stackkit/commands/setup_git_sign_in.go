package commands

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"

	"github.com/kombifyio/stackkits/internal/appsetup"
	"github.com/kombifyio/stackkits/internal/architecturev2renderer"
	"github.com/kombifyio/stackkits/internal/confinedfs"
	"github.com/kombifyio/stackkits/internal/localevidence"
	"github.com/kombifyio/stackkits/internal/localowner"
	"github.com/kombifyio/stackkits/internal/runtimeexecutor/nativehost"
)

// keepGitOwnerSignIn lets the homelab's owner enter Gitea or Forgejo with the
// home's passkey, as the account "owner". It runs on the running application
// after its owner setup, at every Apply: what is already in place stays
// untouched, and what failed before is tried again. The password keeps working
// whatever happens here.
func keepGitOwnerSignIn(ctx context.Context, authority nativeV2AppliedAuthority, workload, action string) error {
	deployment, err := nativeAppliedWorkloadDeployment(authority, workload)
	if err != nil {
		return err
	}
	workspace := authority.WorkspaceRoot
	bundle, err := architecturev2renderer.ParseApplicationDeliveryWorkloadBundle(deployment.Bundle)
	if err != nil {
		return err
	}
	if !bundle.SignInBesideOwnLogin() || bundle.Route.CoreModuleRef == "stackkits-cloud-core-joined-runtime" {
		return nil // A plan from before the sign-in, or a Cloud member, which offers none.
	}
	adapter, err := nativeApplicationSetupAdapter(deployment)
	if err != nil {
		return err
	}
	err = withLifecycleMutation(workspace, "setup", func() error {
		return withArchitectureV2OutputLock(workspace, authority.OutputRoot, func(*confinedfs.Transaction, *confinedfs.OutputLock) error {
			return joinGitOwnerSignIn(ctx, workspace, deployment, bundle, adapter, action)
		})
	})
	if err != nil {
		return fmt.Errorf("the home sign-in of %s is missing: %s. The application runs and its password works; the next Apply tries again", workload, strings.TrimRight(err.Error(), ". "))
	}
	return nil
}

func joinGitOwnerSignIn(ctx context.Context, workspace string, deployment nativehost.SelectedPaaSWorkloadDeployment, bundle architecturev2renderer.ApplicationDeliveryBundleDescriptor, adapter nativehost.ApplicationSetupAdapter, action string) error {
	if bundle.Route.Host == "" {
		return errors.New("the application has no address of its own")
	}
	if err := nativehost.HomeIdentityAccessReady(workspace); err != nil {
		return err
	}
	if !localevidence.JoinedCoreActive(workspace) {
		service, err := localowner.NewService(workspace)
		if err != nil {
			return err
		}
		for _, request := range localowner.ApplicationSignInRequests(bundle) {
			if _, err := service.EnsureApplicationOIDCClient(ctx, request); err != nil {
				return err
			}
		}
	} else if err := localowner.VerifyJoinedApplicationClients(workspace, bundle); err != nil {
		return err
	}
	signIn, err := localowner.ResolveApplicationSignIn(workspace, bundle.WorkloadRef)
	if err != nil {
		return err
	}
	secret, err := localevidence.ResolveLocalSecretMaterial(workspace, localowner.ApplicationOIDCClientSecretRef(bundle.WorkloadRef))
	if err != nil {
		return errors.New("its secret is not on this server")
	}
	defer clear(secret)
	binding, err := localevidence.CurrentOwnerRuntimeBinding(workspace)
	if err != nil {
		return err
	}
	source, err := nativehost.SetGitSignInSource(ctx, workspace, deployment, appsetup.GitSignInSource{
		Issuer: signIn.Issuer, ClientID: signIn.ClientID, Secret: secret, Subject: binding.PocketIDSubject,
	})
	if err != nil || source.Kept {
		return err
	}
	ref, err := custodiedOwnerPasswordRef(deployment, action)
	if err != nil {
		return err
	}
	password, err := localevidence.ResolveLocalSecretMaterial(workspace, ref)
	if err != nil {
		return errors.New("the existing owner password is not on this server")
	}
	defer clear(password)
	owner, err := localevidence.LoadOwnerCustody(workspace)
	if err != nil {
		return errors.New("the local owner identity is unavailable")
	}
	err = adapter.WithHTTP(ctx, workspace, deployment, func(client *http.Client, baseURL string) error {
		if err := appsetup.LinkGitOwnerSignIn(ctx, client, baseURL, appsetup.GitOwnerSignInRequest{
			Password: password, SourceID: source.ID, Subject: binding.PocketIDSubject,
		}); err != nil {
			return err
		}
		// The same account still has to take its password: Git and the paired
		// host's token depend on it.
		_, err := appsetup.VerifyCustodiedOwnerLogin(ctx, client, baseURL, appsetup.CustodiedOwnerLoginRequest{
			Action: action, Email: owner.PocketID.Email, Password: password, ExpectedRelease: deployment.Release,
		})
		return err
	})
	if err != nil {
		return err
	}
	return source.Finish(ctx)
}
