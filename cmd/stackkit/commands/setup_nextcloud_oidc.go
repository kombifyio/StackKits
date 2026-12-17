package commands

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"time"

	"github.com/kombifyio/stackkits/internal/applicationlifecycle"
	"github.com/kombifyio/stackkits/internal/appsetup"
	"github.com/kombifyio/stackkits/internal/architecturev2renderer"
	"github.com/kombifyio/stackkits/internal/localevidence"
	"github.com/kombifyio/stackkits/internal/localowner"
	"github.com/kombifyio/stackkits/internal/runtimeexecutor/nativehost"
)

type nextcloudOIDCCustodyConfig struct {
	NextcloudOrigin string
	Issuer          string
	ClientID        string
	ClientSecret    []byte
	CABundlePath    string
}

// nextcloudOIDCCustody resolves the governed Pocket ID client custody for an
// applied `files=nextcloud` workload. Sign-in requires the declared client.
func nextcloudOIDCCustody(workspace string, bundle []byte) (*nextcloudOIDCCustodyConfig, error) {
	deployment, err := architecturev2renderer.ParseApplicationDeliveryWorkloadBundle(bundle)
	if err != nil {
		return nil, err
	}
	for _, component := range deployment.Components {
		if component.ID != "nextcloud" || component.PocketIDClient == nil {
			continue
		}
		if component.HomeIdentityAccess == nil {
			return nil, errors.New("Nextcloud Pocket ID sign-in requires its mounted home CA bundle")
		}
		if _, err := localevidence.LoadOwnerRuntimeBinding(workspace); err != nil {
			return nil, err
		}
		address, err := localevidence.LocalIdentityRuntimeAddress(workspace)
		if err != nil {
			return nil, err
		}
		origin, err := routeDescriptorHTTPSOrigin(deployment.Route, "Nextcloud")
		if err != nil {
			return nil, err
		}
		secret, err := localevidence.ResolveLocalSecretMaterial(workspace, localowner.ApplicationOIDCClientSecretRef("files"))
		if err != nil {
			return nil, errors.New("Nextcloud Pocket ID client secret custody is unavailable")
		}
		return &nextcloudOIDCCustodyConfig{
			NextcloudOrigin: origin,
			Issuer:          address.PocketIDOrigin(),
			ClientID:        localowner.ApplicationOIDCClientID("files"),
			ClientSecret:    secret,
			CABundlePath:    component.HomeIdentityAccess.CABundleTarget,
		}, nil
	}
	return nil, errors.New("Nextcloud sign-in requires a Pocket ID client in the applied workload")
}

// executeNextcloudOwnerSetup verifies the custodied Nextcloud administrator,
// configures and verifies native Pocket ID OIDC via oidc_login when declared on
// the applied workload bundle, re-verifies that local admin access remains
// intact, and checks that the Nextcloud container identity did not drift.
func executeNextcloudOwnerSetup(ctx context.Context, client *http.Client, baseURL, workspace string, deployment nativehost.SelectedPaaSWorkloadDeployment, release string) (nativeOwnerSetupObservation, error) {
	bundle, err := architecturev2renderer.ParseNextcloudWorkloadBundle(deployment.Bundle)
	if err != nil {
		return nativeOwnerSetupObservation{}, err
	}
	password, err := localevidence.ResolveLocalSecretMaterial(workspace, bundle.OwnerPasswordRef)
	if err != nil {
		return nativeOwnerSetupObservation{}, errors.New("Nextcloud owner password custody is unavailable")
	}
	defer clear(password)
	owner, err := localevidence.LoadOwnerCustody(workspace)
	if err != nil {
		return nativeOwnerSetupObservation{}, errors.New("the existing local owner identity is unavailable")
	}
	hostHeader := routeDescriptorHost(bundle.Route)
	ownerReq := appsetup.CustodiedOwnerLoginRequest{
		Action:          appsetup.NextcloudOwnerLoginAction,
		Email:           owner.PocketID.Email,
		Password:        password,
		HostHeader:      hostHeader,
		ExpectedRelease: release,
		BootstrapWait:   time.Minute,
	}
	verified, err := appsetup.VerifyCustodiedOwnerLogin(ctx, client, baseURL, ownerReq)
	if err != nil {
		return nativeOwnerSetupObservation{}, err
	}

	oidcCfg, err := nextcloudOIDCCustody(workspace, deployment.Bundle)
	if err != nil {
		return nativeOwnerSetupObservation{}, err
	}
	defer clear(oidcCfg.ClientSecret)

	beforeCustody, err := nativehost.ObserveStandaloneComposeContainerCustody(ctx, workspace, deployment)
	if err != nil {
		return nativeOwnerSetupObservation{}, fmt.Errorf("observe Nextcloud container custody before OIDC setup: %w", err)
	}
	ncHost, err := nativehost.NewStandaloneComposeNextcloud(ctx, workspace, deployment)
	if err != nil {
		return nativeOwnerSetupObservation{}, err
	}
	observedOIDC, err := appsetup.SetupNextcloudOIDC(ctx, ncHost, client, baseURL, appsetup.NextcloudOIDCRequest{
		NextcloudOrigin:          oidcCfg.NextcloudOrigin,
		ExpectedNextcloudRelease: release,
		Issuer:                   oidcCfg.Issuer,
		ClientID:                 oidcCfg.ClientID,
		ClientSecret:             oidcCfg.ClientSecret,
		CABundlePath:             oidcCfg.CABundlePath,
	})
	if err != nil {
		return nativeOwnerSetupObservation{}, err
	}

	// Re-verify the local custodied administrator remains usable alongside OIDC.
	ownerReq.BootstrapWait = 0
	reverified, err := appsetup.VerifyCustodiedOwnerLogin(ctx, client, baseURL, ownerReq)
	if err != nil {
		return nativeOwnerSetupObservation{}, fmt.Errorf("Nextcloud local owner admin verification failed after oidc_login setup: %w", err)
	}
	if reverified.AccountRef != verified.AccountRef {
		return nativeOwnerSetupObservation{}, errors.New("Nextcloud local owner account changed during oidc_login setup")
	}

	afterCustody, err := nativehost.ObserveStandaloneComposeContainerCustody(ctx, workspace, deployment)
	if err != nil {
		return nativeOwnerSetupObservation{}, fmt.Errorf("verify Nextcloud container custody after OIDC setup: %w", err)
	}
	if beforeCustody["nextcloud"] == "" || beforeCustody["nextcloud"] != afterCustody["nextcloud"] {
		return nativeOwnerSetupObservation{}, errors.New("Nextcloud container identity changed during oidc_login setup")
	}

	return nativeOwnerSetupObservation{
		AccountRef:         verified.AccountRef,
		Initialized:        true,
		AdminLoginVerified: true,
		OnboardingComplete: true,
		NextcloudOIDC: &applicationlifecycle.NextcloudOIDCObservation{
			AppID:              observedOIDC.AppID,
			AppVersion:         observedOIDC.AppVersion,
			ProviderIdentifier: observedOIDC.ProviderIdentifier,
			ClientID:           observedOIDC.ClientID,
			DiscoveryEndpoint:  observedOIDC.DiscoveryEndpoint,
			CallbackURL:        observedOIDC.CallbackURL,
			CABundlePath:       observedOIDC.CABundlePath,
			InstalledFresh:     observedOIDC.InstalledFresh,
			ExistingPreserved:  observedOIDC.ExistingPreserved,
			LoginFlowVerified:  observedOIDC.LoginFlowVerified,
		},
	}, nil
}
