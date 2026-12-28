package commands

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"strconv"
	"strings"

	"github.com/kombifyio/stackkits/internal/applicationlifecycle"
	"github.com/kombifyio/stackkits/internal/appsetup"
	"github.com/kombifyio/stackkits/internal/architecturev2renderer"
	"github.com/kombifyio/stackkits/internal/localevidence"
	"github.com/kombifyio/stackkits/internal/runtimeexecutor/nativehost"
)

func executeNativeOwnerSetupAction(ctx context.Context, client *http.Client, baseURL, workspace string, deployment nativehost.SelectedPaaSWorkloadDeployment, release, action string, options nativeSetupOptions) (observation nativeOwnerSetupObservation, returnErr error) {
	switch action {
	case appsetup.DokuWikiOwnerBootstrapAction:
		if _, err := parsePrivateSetupBundle("dokuwiki", deployment.Bundle); err != nil {
			return nativeOwnerSetupObservation{}, err
		}
		var credentials struct {
			Username                    string `json:"username"`
			Password                    string `json:"password"`
			Email                       string `json:"email"`
			DisplayName                 string `json:"displayName"`
			Title                       string `json:"title"`
			AllowFirstOwnerRegistration bool   `json:"allowFirstOwnerRegistration"`
		}
		if err := readNativeSetupCredentialJSON(workspace, options.credentialsFile, &credentials); err != nil {
			return nativeOwnerSetupObservation{}, err
		}
		defer func() { credentials.Password = "" }()
		observed, err := appsetup.BootstrapDokuWikiOwner(ctx, client, baseURL, appsetup.DokuWikiOwnerRequest{
			Username:                    credentials.Username,
			Password:                    credentials.Password,
			Email:                       credentials.Email,
			DisplayName:                 credentials.DisplayName,
			SiteTitle:                   credentials.Title,
			ExpectedRelease:             release,
			AllowFirstOwnerRegistration: credentials.AllowFirstOwnerRegistration,
		})
		if err != nil {
			return nativeOwnerSetupObservation{}, err
		}
		return nativeOwnerSetupObservation{
			AccountRef:         observed.AccountRef,
			Initialized:        observed.HealthOK && observed.AdminVerified && observed.AnonymousDenied && observed.PublicRegistrationDisabled,
			AdminLoginVerified: observed.AdminVerified,
			OnboardingComplete: observed.AdminVerified && observed.AnonymousDenied && observed.PublicRegistrationDisabled,
		}, nil
	case appsetup.AudiobookshelfOwnerBootstrapAction:
		var credentials struct {
			Username string `json:"username"`
			Password string `json:"password"`
		}
		if err := readNativeSetupCredentialJSON(workspace, options.credentialsFile, &credentials); err != nil {
			return nativeOwnerSetupObservation{}, err
		}
		defer func() { credentials.Password = "" }()
		oidc, err := audiobookshelfOIDCCustody(workspace, deployment.Bundle)
		if err != nil {
			return nativeOwnerSetupObservation{}, err
		}
		observed, err := appsetup.BootstrapAudiobookshelfOwner(ctx, client, baseURL, appsetup.AudiobookshelfOwnerRequest{Username: credentials.Username, Password: credentials.Password, ExpectedVersion: release, AllowFirstOwnerRegistration: true, OIDC: oidc})
		if err != nil {
			return nativeOwnerSetupObservation{}, err
		}
		return nativeOwnerSetupObservation{AccountRef: observed.AccountRef, Initialized: observed.AdminVerified, AdminLoginVerified: observed.AdminVerified, OnboardingComplete: observed.LibraryReady}, nil
	case appsetup.NavidromeOwnerBootstrapAction:
		var credentials struct {
			Username string `json:"username"`
			Password string `json:"password"`
		}
		if err := readNativeSetupCredentialJSON(workspace, options.credentialsFile, &credentials); err != nil {
			return nativeOwnerSetupObservation{}, err
		}
		defer func() { credentials.Password = "" }()
		observed, err := appsetup.BootstrapNavidromeOwner(ctx, client, baseURL, appsetup.NavidromeOwnerRequest{Username: credentials.Username, Password: credentials.Password, ExpectedVersion: release, AllowFirstOwnerRegistration: true})
		if err != nil {
			return nativeOwnerSetupObservation{}, err
		}
		return nativeOwnerSetupObservation{AccountRef: observed.AccountRef, Initialized: observed.AdminVerified, AdminLoginVerified: observed.AdminVerified, OnboardingComplete: observed.LibraryReady}, nil
	case appsetup.AdguardHomePolicyAction:
		installed, err := architecturev2renderer.ParseAdguardHomeWorkloadBundle(deployment.Bundle)
		if err != nil {
			return nativeOwnerSetupObservation{}, err
		}
		password, err := localevidence.ResolveLocalSecretMaterial(workspace, installed.OwnerPasswordRef)
		if err != nil {
			return nativeOwnerSetupObservation{}, errors.New("Network owner password custody is unavailable")
		}
		defer clear(password)
		if err := appsetup.VerifyAdguardHomePolicy(ctx, client, baseURL, installed, password); err != nil {
			return nativeOwnerSetupObservation{}, err
		}
		return nativeOwnerSetupObservation{AccountRef: "owner", Initialized: true, AdminLoginVerified: true, Preparation: applicationlifecycle.AdguardHomePolicyPreparation}, nil
	case appsetup.PiholeFilterListsAction:
		installed, err := architecturev2renderer.ParseWorkloadBundleByModule("stackkits-pihole-runtime", deployment.Bundle)
		if err != nil {
			return nativeOwnerSetupObservation{}, err
		}
		password, err := localevidence.ResolveLocalSecretMaterial(workspace, installed.OwnerPasswordRef)
		if err != nil {
			return nativeOwnerSetupObservation{}, errors.New("Network owner password custody is unavailable")
		}
		defer clear(password)
		observed, err := appsetup.VerifyPiholeFilterLists(ctx, client, baseURL, installed, password)
		if err != nil {
			return nativeOwnerSetupObservation{}, err
		}
		if !observed.SessionOpened || !observed.SessionClosed {
			return nativeOwnerSetupObservation{}, errors.New("Pi-hole owner session was not opened and closed")
		}
		return nativeOwnerSetupObservation{AccountRef: "owner", Initialized: true, AdminLoginVerified: true, Preparation: applicationlifecycle.PiholeFilterListsPreparation}, nil
	case appsetup.NtfyLiveDeliveryAction:
		if _, err := architecturev2renderer.ParseWorkloadBundleByModule("stackkits-ntfy-live-runtime", deployment.Bundle); err != nil {
			return nativeOwnerSetupObservation{}, err
		}
		proof, err := appsetup.VerifyNtfyLiveDelivery(ctx, client, baseURL)
		if err != nil {
			return nativeOwnerSetupObservation{}, err
		}
		if !proof.Delivered || !proof.ReplayAbsent {
			return nativeOwnerSetupObservation{}, errors.New("ntfy live-delivery effect is incomplete")
		}
		return nativeOwnerSetupObservation{AccountRef: "delivery:live-only", Initialized: true, Preparation: applicationlifecycle.NtfyLiveDeliveryPreparation}, nil
	case appsetup.NextcloudOwnerLoginAction:
		return executeNextcloudOwnerSetup(ctx, client, baseURL, workspace, deployment, release)
	case appsetup.WikiStarterSetupAction:
		readRef, err := wikiReadBearerRef(deployment.Bundle)
		if err != nil {
			return nativeOwnerSetupObservation{}, err
		}
		readBearer, err := localevidence.ResolveLocalSecretMaterial(workspace, readRef)
		if err != nil {
			return nativeOwnerSetupObservation{}, errors.New("Wiki read-bearer custody is unavailable")
		}
		defer clear(readBearer)
		verified, err := appsetup.VerifyWikiStarter(ctx, client, baseURL, appsetup.WikiStarterVerifyRequest{
			ReadBearer:          readBearer,
			ExpectedStarterSlug: appsetup.WikiStarterPageSlug,
			ExpectedSearchQuery: appsetup.WikiStarterSearchQuery,
			Seeded:              options.wikiStarterSeeded,
		})
		if err != nil {
			return nativeOwnerSetupObservation{}, err
		}
		if !verified.PrivateAuthClosed || !verified.MCPVerified || verified.PageCount < 1 || verified.SearchHits < 1 {
			return nativeOwnerSetupObservation{}, errors.New("Wiki starter verification is incomplete")
		}
		accountRef := "wiki:local-writer"
		if verified.Mode == "replica" {
			accountRef = "wiki:replica"
		}
		return nativeOwnerSetupObservation{AccountRef: accountRef, Initialized: true, Preparation: applicationlifecycle.WikiStarterSetupPreparation}, nil
	case appsetup.PaperlessOwnerLoginAction, appsetup.GiteaOwnerLoginAction, appsetup.ForgejoOwnerLoginAction, appsetup.GuacamoleOwnerLoginAction:
		ref, err := custodiedOwnerPasswordRef(deployment, action)
		if err != nil {
			return nativeOwnerSetupObservation{}, err
		}
		password, err := localevidence.ResolveLocalSecretMaterial(workspace, ref)
		if err != nil {
			return nativeOwnerSetupObservation{}, errors.New("the selected application's existing owner password custody is unavailable")
		}
		defer clear(password)
		owner, err := localevidence.LoadOwnerCustody(workspace)
		if err != nil {
			return nativeOwnerSetupObservation{}, errors.New("the existing local owner identity is unavailable")
		}
		verified, err := appsetup.VerifyCustodiedOwnerLogin(ctx, client, baseURL, appsetup.CustodiedOwnerLoginRequest{
			Action: action, Email: owner.PocketID.Email, Password: password, ExpectedRelease: release,
		})
		if err != nil {
			return nativeOwnerSetupObservation{}, err
		}
		return nativeOwnerSetupObservation{AccountRef: verified.AccountRef, Initialized: true, AdminLoginVerified: true, OnboardingComplete: true}, nil
	case appsetup.NextcloudEuroOfficeSetupAction:
		return executeNextcloudEuroOfficeSetup(ctx, client, baseURL, workspace, deployment, release, options)
	case appsetup.PapraOwnerBootstrapAction:
		descriptor, err := parsePrivateSetupBundle("papra", deployment.Bundle)
		if err != nil {
			return nativeOwnerSetupObservation{}, err
		}
		var credentials struct {
			Email                       string `json:"email"`
			Password                    string `json:"password"`
			DisplayName                 string `json:"displayName"`
			AllowFirstOwnerRegistration bool   `json:"allowFirstOwnerRegistration"`
		}
		if err := readNativeSetupCredentialJSON(workspace, options.credentialsFile, &credentials); err != nil {
			return nativeOwnerSetupObservation{}, err
		}
		defer func() { credentials.Password = "" }()
		routeOrigin := ""
		if host := strings.TrimSpace(descriptor.Route.Host); host != "" {
			if descriptor.Route.Port != 0 && descriptor.Route.Port != 443 {
				host = net.JoinHostPort(host, strconv.Itoa(descriptor.Route.Port))
			}
			routeOrigin = "https://" + host
		}
		observed, err := appsetup.BootstrapPapraOwner(ctx, client, baseURL, appsetup.PapraOwnerRequest{
			Email:                       credentials.Email,
			Password:                    credentials.Password,
			DisplayName:                 credentials.DisplayName,
			RouteOrigin:                 routeOrigin,
			ExpectedRelease:             release,
			AllowFirstOwnerRegistration: credentials.AllowFirstOwnerRegistration,
			BeginFirstOwnerRegistration: options.papraFirstOwnerRegister,
		})
		if err != nil {
			return nativeOwnerSetupObservation{}, err
		}
		return nativeOwnerSetupObservation{
			AccountRef:         observed.AccountRef,
			Initialized:        observed.DatabaseHealthy && observed.AdminVerified,
			AdminLoginVerified: observed.AdminVerified,
			OnboardingComplete: observed.AdminVerified && observed.OrganizationsReadable,
		}, nil
	case appsetup.OpenHABOwnerBootstrapAction:
		if _, err := parsePrivateSetupBundle("openhab", deployment.Bundle); err != nil {
			return nativeOwnerSetupObservation{}, err
		}
		var credentials struct {
			Username                    string `json:"username"`
			Password                    string `json:"password"`
			AllowFirstOwnerRegistration bool   `json:"allowFirstOwnerRegistration"`
		}
		if err := readNativeSetupCredentialJSON(workspace, options.credentialsFile, &credentials); err != nil {
			return nativeOwnerSetupObservation{}, err
		}
		defer func() { credentials.Password = "" }()
		observed, err := appsetup.BootstrapOpenHABOwner(ctx, client, baseURL, appsetup.OpenHABOwnerRequest{
			Username:                    credentials.Username,
			Password:                    credentials.Password,
			ExpectedRelease:             release,
			AllowFirstOwnerRegistration: credentials.AllowFirstOwnerRegistration,
		})
		if err != nil {
			return nativeOwnerSetupObservation{}, err
		}
		return nativeOwnerSetupObservation{
			AccountRef:         observed.AccountRef,
			Initialized:        observed.AdminVerified && observed.AnonymousAdminBlocked,
			AdminLoginVerified: observed.AdminVerified,
			OnboardingComplete: observed.SetupWizardCompleted,
		}, nil
	case "jellyfin-owner-bootstrap":
		var credentials struct {
			Username string `json:"username"`
			Password string `json:"password"`
		}
		if err := readNativeSetupCredentialJSON(workspace, options.credentialsFile, &credentials); err != nil {
			return nativeOwnerSetupObservation{}, err
		}
		defer func() { credentials.Password = "" }()
		observed, err := appsetup.BootstrapJellyfinOwner(ctx, client, baseURL, appsetup.JellyfinOwnerRequest{
			Username: credentials.Username, Password: credentials.Password, ExpectedVersion: release,
			CompleteOnboarding: options.completeOnboarding,
		})
		if err != nil {
			return nativeOwnerSetupObservation{}, err
		}
		defer func() {
			if cleanupErr := observed.Cleanup(context.Background(), client, baseURL); cleanupErr != nil {
				observation = nativeOwnerSetupObservation{}
				returnErr = errors.Join(returnErr, cleanupErr)
			}
		}()
		if !observed.UserIsAdmin || observed.Version != appsetup.JellyfinServerVersion(release) {
			return nativeOwnerSetupObservation{}, errors.New("Jellyfin did not verify the administrator of the admitted application version")
		}
		if options.mediaFile != "" {
			if !observed.StartupWizardCompleted {
				return nativeOwnerSetupObservation{}, errors.New("complete Jellyfin onboarding before importing media")
			}
			if _, err := nativehost.ImportStandaloneComposeJellyfinMedia(ctx, workspace, deployment, options.mediaFile); err != nil {
				return nativeOwnerSetupObservation{}, err
			}
			if err := observed.EnsureImportedLibrary(ctx, client, baseURL, options.mediaLibraryCreate); err != nil {
				return nativeOwnerSetupObservation{}, err
			}
		}
		if observed.StartupWizardCompleted {
			if err := configureJellyfinSSO(ctx, client, baseURL, workspace, &observed); err != nil {
				return nativeOwnerSetupObservation{}, err
			}
		}
		return nativeOwnerSetupObservation{AccountRef: observed.UserID, Initialized: true, AdminLoginVerified: observed.UserIsAdmin, OnboardingComplete: observed.StartupWizardCompleted}, nil
	case appsetup.EmbyOwnerBootstrapAction:
		if _, err := architecturev2renderer.ParseWorkloadBundleByModule("stackkits-emby-runtime", deployment.Bundle); err != nil {
			return nativeOwnerSetupObservation{}, err
		}
		var credentials struct {
			Username string `json:"username"`
			Password string `json:"password"`
		}
		if err := readNativeSetupCredentialJSON(workspace, options.credentialsFile, &credentials); err != nil {
			return nativeOwnerSetupObservation{}, err
		}
		defer func() { credentials.Password = "" }()
		observed, err := appsetup.BootstrapEmbyOwner(ctx, client, baseURL, appsetup.EmbyOwnerRequest{
			Username: credentials.Username, Password: credentials.Password, ExpectedVersion: release,
		})
		if err != nil {
			return nativeOwnerSetupObservation{}, err
		}
		defer func() {
			if cleanupErr := observed.Cleanup(context.Background(), client, baseURL); cleanupErr != nil {
				observation = nativeOwnerSetupObservation{}
				returnErr = errors.Join(returnErr, cleanupErr)
			}
		}()
		if !observed.UserIsAdmin || observed.Version != release || !observed.StartupWizardCompleted {
			return nativeOwnerSetupObservation{}, errors.New("Emby did not verify the administrator of the admitted application version with a completed wizard")
		}
		return nativeOwnerSetupObservation{
			AccountRef: observed.UserID, Initialized: true, AdminLoginVerified: observed.UserIsAdmin,
			OnboardingComplete: observed.StartupWizardCompleted,
			EmbyOwner:          &applicationlifecycle.EmbyOwnerObservation{LibraryCount: observed.LibraryCount, MediaFolderBound: observed.MediaFolderBound},
		}, nil
	case "cloudreve-owner-bootstrap":
		credentials, err := readFilesOwnerCredentials(workspace, options.credentialsFile)
		if err != nil {
			return nativeOwnerSetupObservation{}, err
		}
		defer func() { credentials.Password = "" }()
		observed, setupErr := appsetup.BootstrapCloudreveOwner(ctx, client, baseURL, appsetup.CloudreveOwnerRequest{
			Email: credentials.Email, Password: credentials.Password, Language: credentials.Language, ExpectedVersion: release,
			AllowFirstOwnerRegistration: credentials.AllowFirstOwnerRegistration,
		})
		if setupErr != nil {
			return nativeOwnerSetupObservation{}, setupErr
		}
		defer func() {
			if cleanupErr := observed.Cleanup(context.Background(), client, baseURL); cleanupErr != nil {
				observation = nativeOwnerSetupObservation{}
				returnErr = errors.Join(returnErr, cleanupErr)
			}
		}()
		if !observed.UserIsAdmin || observed.Version != release {
			return nativeOwnerSetupObservation{}, errors.New("Cloudreve did not verify the administrator of the admitted application version")
		}
		if err := keepFilesOwnerSignIn(ctx, workspace, deployment, credentials); err != nil {
			printWarning("Files is set up, but its page will ask the owner to sign in: %v", err)
		}
		return nativeOwnerSetupObservation{AccountRef: observed.UserID, Initialized: observed.ServerInitialized, AdminLoginVerified: observed.UserIsAdmin, OnboardingComplete: observed.ServerInitialized && observed.UserIsAdmin}, nil
	case "immich-owner-bootstrap":
		var credentials struct {
			Email       string `json:"email"`
			Password    string `json:"password"`
			DisplayName string `json:"displayName"`
		}
		if err := readNativeSetupCredentialJSON(workspace, options.credentialsFile, &credentials); err != nil {
			return nativeOwnerSetupObservation{}, err
		}
		defer func() { credentials.Password = "" }()
		var version struct{ Major, Minor, Patch int }
		if err := appsetup.ImmichRequest(ctx, client, baseURL, http.MethodGet, "/api/server/version", nil, "", &version); err != nil {
			return nativeOwnerSetupObservation{}, errors.New("could not verify the applied Immich API version before setup")
		}
		if fmt.Sprintf("v%d.%d.%d", version.Major, version.Minor, version.Patch) != release {
			return nativeOwnerSetupObservation{}, errors.New("running Immich API version differs from the admitted workload")
		}
		request := appsetup.ImmichOwnerRequest{
			Email: credentials.Email, Password: credentials.Password, DisplayName: credentials.DisplayName,
			CompleteOnboarding: options.completeOnboarding, RequireExistingAdmin: true,
		}
		if err := reconcileImmichFirstOwner(ctx, client, baseURL, workspace, deployment, request, options.confirmManualRecovery); err != nil {
			return nativeOwnerSetupObservation{}, err
		}
		observed, err := appsetup.BootstrapImmichOwner(ctx, client, baseURL, request)
		if err != nil {
			return nativeOwnerSetupObservation{}, err
		}
		defer func() {
			if cleanupErr := observed.Cleanup(context.Background(), client, baseURL); cleanupErr != nil {
				observation = nativeOwnerSetupObservation{}
				if returnErr == nil {
					returnErr = cleanupErr
				} else {
					returnErr = errors.Join(returnErr, cleanupErr)
				}
			}
		}()
		var finalVersion struct{ Major, Minor, Patch int }
		if err := appsetup.ImmichRequest(ctx, client, baseURL, http.MethodGet, "/api/server/version", nil, "", &finalVersion); err != nil || fmt.Sprintf("v%d.%d.%d", finalVersion.Major, finalVersion.Minor, finalVersion.Patch) != release {
			return nativeOwnerSetupObservation{}, errors.New("running Immich API version changed before setup result verification")
		}
		return nativeOwnerSetupObservation{AccountRef: observed.UserID, Initialized: observed.ServerInitialized, AdminLoginVerified: observed.UserIsAdmin, OnboardingComplete: observed.OnboardingComplete}, nil
	case "home-assistant-owner-bootstrap":
		var credentials homeAssistantSetupCredentials
		if err := readNativeSetupCredentialJSON(workspace, options.credentialsFile, &credentials); err != nil {
			return nativeOwnerSetupObservation{}, err
		}
		defer func() { credentials.Password = "" }()
		if options.connectorRequest != nil {
			if credentials.Connector != nil {
				return nativeOwnerSetupObservation{}, errors.New("select the Home Assistant connector request once")
			}
			credentials.Connector = options.connectorRequest
		}
		observe := nativehost.ObserveStandaloneComposeContainerCustody
		if options.connectorDependencies != nil {
			observe = options.connectorDependencies.observe
		}
		// Revocation matches the retained owner and never creates an identity
		// link. It must remain available when Pocket ID no longer answers.
		var oidcBinding *appsetup.HomeAssistantOIDCBinding
		if options.connectorRequest == nil || options.connectorRequest.Action != "revoke" {
			binding, err := homeAssistantOIDCOwnerCustody(workspace)
			if err != nil {
				return nativeOwnerSetupObservation{}, err
			}
			oidcBinding = &binding
		}
		var mqttRequest *appsetup.HomeAssistantMQTTRequest
		if options.homeAssistantMQTT != nil {
			mqttRequest = &options.homeAssistantMQTT.Request
		}
		observed, connector, err := executeVerifiedHomeAssistantConnector(ctx, workspace, deployment, credentials.Connector, observe, func(request *appsetup.HomeAssistantConnectorRequest) (appsetup.HomeAssistantOwnerResult, error) {
			return appsetup.BootstrapHomeAssistantOwner(ctx, client, baseURL, appsetup.HomeAssistantOwnerRequest{
				Connector:               request,
				RecordConnectorDispatch: options.recordConnectorDispatch,
				CompleteOnboarding:      options.completeOnboarding,
				OIDC:                    oidcBinding,
				MQTT:                    mqttRequest,
				Username:                credentials.Username, Password: credentials.Password, DisplayName: credentials.DisplayName,
				Language: credentials.Language, ExpectedVersion: release,
			})
		})
		if err != nil {
			return nativeOwnerSetupObservation{}, err
		}
		if !observed.UserIsOwner || !observed.UserIsAdmin || observed.Version != release {
			return nativeOwnerSetupObservation{}, errors.New("Home Assistant did not verify the owner of the admitted application version")
		}
		var mqtt *applicationlifecycle.HomeAssistantMQTTObservation
		if options.homeAssistantMQTT != nil {
			if observed.MQTT == nil || !observed.MQTT.BrokerRoundTripVerified {
				return nativeOwnerSetupObservation{}, errors.New("Home Assistant did not verify the selected MQTT integration")
			}
			mqtt = &applicationlifecycle.HomeAssistantMQTTObservation{BrokerWorkloadRef: "smart-home-mqtt", BrokerArtifactDigest: options.homeAssistantMQTT.BrokerArtifactDigest, Integration: *observed.MQTT}
		}
		return nativeOwnerSetupObservation{AccountRef: observed.UserID, Initialized: observed.ServerInitialized, AdminLoginVerified: observed.UserIsOwner && observed.UserIsAdmin, OnboardingComplete: observed.OnboardingComplete, HomeAssistantConnector: connector, HomeAssistantMQTT: mqtt}, nil
	case immichAddOnAPIKeyAction:
		return executeImmichAddOnAPIKey(ctx, client, baseURL, workspace, deployment, options)
	case "pterodactyl-game-server-setup", "pelican-game-server-setup", "calagopus-game-server-setup":
		return executeGameServerSetup(ctx, client, baseURL, workspace, deployment, release, options)
	case appsetup.ComfyUIModelDownloadAction:
		return executeComfyUIModelDownload(ctx, client, baseURL, workspace, deployment, options)
	case appsetup.OllamaModelsAction:
		return executeOllamaModels(ctx, workspace, deployment, options)
	case "roundcube-mailbox-login":
		return executeRoundcubeMailboxSetup(ctx, client, baseURL, workspace, deployment, release, options)
	case appsetup.SnappyMailMailboxLoginAction:
		return executeSnappyMailMailboxSetup(ctx, client, baseURL, workspace, deployment, release, options)
	case "stalwart-mail-domain-setup":
		return executeStalwartMailDomainSetup(ctx, client, baseURL, workspace, deployment, options)
	case applicationlifecycle.VaultOwnerInviteActionRef:
		var credentials vaultOwnerCredentials
		if err := readNativeSetupCredentialJSON(workspace, options.credentialsFile, &credentials); err != nil {
			return nativeOwnerSetupObservation{}, err
		}
		defer func() { credentials.SMTPPassword = "" }()
		return inviteVaultOwner(ctx, client, baseURL, workspace, deployment, release, credentials, options.confirmManualRecovery)
	default:
		return nativeOwnerSetupObservation{}, errors.New("the declared application setup action is not implemented")
	}
}

// reconcileImmichFirstOwner fences the non-repeatable administrator creation.
// Profile and onboarding writes follow separately after ownership is proven.
func reconcileImmichFirstOwner(ctx context.Context, client *http.Client, baseURL, workspace string, deployment nativehost.SelectedPaaSWorkloadDeployment, request appsetup.ImmichOwnerRequest, confirmManualRecovery bool) error {
	email := strings.TrimSpace(request.Email)
	if email == "" || strings.TrimSpace(request.Password) == "" || strings.TrimSpace(request.DisplayName) == "" {
		return errors.New("Immich owner setup requires email, password and display name")
	}
	store := applicationlifecycle.Store{Workspace: workspace}
	_, err := store.ReconcileCheckpointedSetup(ctx, applicationlifecycle.CheckpointedSetupRequest{
		// The first-owner fence follows the persistent workload across plan and
		// release changes. executeNativeSetup holds the applied authority lock.
		Scope:                 nativeOwnerCheckpointScope(deployment, immichFirstOwnerCheckpointAction, "first-administrator"),
		ConfirmManualRecovery: confirmManualRecovery,
		Observe: func(ctx context.Context) (applicationlifecycle.RemoteSetupObservation, error) {
			var config struct{ IsInitialized *bool }
			if err := appsetup.ImmichRequest(ctx, client, baseURL, http.MethodGet, "/api/server/config", nil, "", &config); err != nil {
				return applicationlifecycle.RemoteSetupObservation{}, err
			}
			if config.IsInitialized == nil {
				return applicationlifecycle.RemoteSetupObservation{}, errors.New("Immich omitted initialization state")
			}
			if !*config.IsInitialized {
				return applicationlifecycle.RemoteSetupObservation{Kind: applicationlifecycle.RemoteStateAbsent}, nil
			}
			var login struct{ AccessToken string }
			if err := appsetup.ImmichRequest(ctx, client, baseURL, http.MethodPost, "/api/auth/login",
				map[string]string{"email": email, "password": request.Password}, "", &login); err != nil {
				return applicationlifecycle.RemoteSetupObservation{}, errors.New("could not authenticate the existing Immich owner")
			}
			if login.AccessToken == "" {
				return applicationlifecycle.RemoteSetupObservation{}, errors.New("Immich owner readback did not return a session")
			}
			var account struct {
				ID, Email string
				IsAdmin   bool
			}
			readErr := appsetup.ImmichRequest(ctx, client, baseURL, http.MethodGet, "/api/users/me", nil, login.AccessToken, &account)
			logoutErr := appsetup.LogoutImmichSession(context.WithoutCancel(ctx), client, baseURL, login.AccessToken)
			if readErr != nil || logoutErr != nil {
				return applicationlifecycle.RemoteSetupObservation{}, errors.New("could not verify Immich owner identity and close its session")
			}
			if account.ID == "" || !account.IsAdmin || !strings.EqualFold(account.Email, email) {
				return applicationlifecycle.RemoteSetupObservation{
					Kind: applicationlifecycle.RemoteStateAmbiguous, Detail: "Immich did not verify the requested administrator",
				}, nil
			}
			return applicationlifecycle.RemoteSetupObservation{Kind: applicationlifecycle.RemoteStatePresent, AccountRef: account.ID}, nil
		},
		Mutate: func(ctx context.Context) (applicationlifecycle.RemoteMutationResult, error) {
			err := appsetup.ImmichRequest(ctx, client, baseURL, http.MethodPost, "/api/auth/admin-sign-up",
				map[string]string{"email": email, "password": request.Password, "name": strings.TrimSpace(request.DisplayName)}, "", nil)
			var refused *appsetup.ImmichHTTPError
			if errors.As(err, &refused) {
				switch refused.Status {
				case http.StatusBadRequest, http.StatusUnauthorized, http.StatusForbidden, http.StatusTooManyRequests:
					err = errors.Join(applicationlifecycle.ErrSetupMutationRejected, err)
				}
			}
			return applicationlifecycle.RemoteMutationResult{}, err
		},
	})
	return err
}
