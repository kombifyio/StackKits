package commands

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/kombifyio/stackkits/internal/applicationlifecycle"
	"github.com/kombifyio/stackkits/internal/appsetup"
	"github.com/kombifyio/stackkits/internal/architecturev2renderer"
	"github.com/kombifyio/stackkits/internal/localevidence"
	"github.com/kombifyio/stackkits/internal/localowner"
	"github.com/kombifyio/stackkits/internal/pocketid"
	"github.com/kombifyio/stackkits/internal/runtimeexecutor/nativehost"
)

type nativeOwnerSetupObservation struct {
	AccountRef             string
	Initialized            bool
	AdminLoginVerified     bool
	OnboardingComplete     bool
	Preparation            string
	EmailVerification      string
	HomeAssistantConnector *applicationlifecycle.HomeAssistantConnectorObservation
	HomeAssistantMQTT      *applicationlifecycle.HomeAssistantMQTTObservation
	EmbyOwner              *applicationlifecycle.EmbyOwnerObservation
	NextcloudEuroOffice    *applicationlifecycle.NextcloudEuroOfficeObservation
	NextcloudOIDC          *applicationlifecycle.NextcloudOIDCObservation
}

func custodiedOwnerPasswordRef(deployment nativehost.SelectedPaaSWorkloadDeployment, action string) (string, error) {
	switch action {
	case appsetup.PiholeFilterListsAction:
		bundle, err := architecturev2renderer.ParsePiholeWorkloadBundle(deployment.Bundle)
		return bundle.OwnerPasswordRef, err
	case appsetup.AdguardHomePolicyAction:
		bundle, err := architecturev2renderer.ParseAdguardHomeWorkloadBundle(deployment.Bundle)
		return bundle.OwnerPasswordRef, err
	case appsetup.GuacamoleOwnerLoginAction:
		bundle, err := architecturev2renderer.ParseGuacamoleWorkloadBundle(deployment.Bundle)
		return bundle.OwnerPasswordRef, err
	case appsetup.PaperlessOwnerLoginAction:
		bundle, err := architecturev2renderer.ParsePaperlessWorkloadBundle(deployment.Bundle)
		return bundle.OwnerPasswordRef, err
	case appsetup.NextcloudOwnerLoginAction:
		bundle, err := architecturev2renderer.ParseNextcloudWorkloadBundle(deployment.Bundle)
		return bundle.OwnerPasswordRef, err
	case appsetup.GiteaOwnerLoginAction:
		bundle, err := architecturev2renderer.ParseGiteaWorkloadBundle(deployment.Bundle)
		return bundle.OwnerPasswordRef, err
	case appsetup.ForgejoOwnerLoginAction:
		bundle, err := architecturev2renderer.ParseForgejoWorkloadBundle(deployment.Bundle)
		return bundle.OwnerPasswordRef, err
	default:
		return "", errors.New("the selected application has no custodied owner login action")
	}
}

func validateNativeOwnerSetupAction(deployment nativehost.SelectedPaaSWorkloadDeployment, action string, options nativeSetupOptions) error {
	if options.mediaFile != "" && action != "jellyfin-owner-bootstrap" {
		return errors.New("--media-file belongs only to the Jellyfin owner setup action")
	}
	switch action {
	case appsetup.DokuWikiOwnerBootstrapAction:
		if options.completeOnboarding {
			return errors.New("DokuWiki has no separate onboarding wizard; omit --complete-onboarding")
		}
		_, err := parsePrivateSetupBundle("dokuwiki", deployment.Bundle)
		return err
	case appsetup.AudiobookshelfOwnerBootstrapAction:
		if options.completeOnboarding {
			return errors.New("Audiobookshelf setup completes its native library bootstrap; omit --complete-onboarding")
		}
		_, err := architecturev2renderer.ParseAudiobookshelfWorkloadBundle(deployment.Bundle)
		return err
	case appsetup.NavidromeOwnerBootstrapAction:
		if options.completeOnboarding {
			return errors.New("Navidrome has no separate startup wizard; omit --complete-onboarding")
		}
		_, err := architecturev2renderer.ParseNavidromeWorkloadBundle(deployment.Bundle)
		return err
	case appsetup.AdguardHomePolicyAction:
		if options.completeOnboarding || options.credentialsFile != "" {
			return errors.New("Network policy check uses installed owner custody; omit credentials and onboarding flags")
		}
		_, err := architecturev2renderer.ParseAdguardHomeWorkloadBundle(deployment.Bundle)
		return err
	case appsetup.PiholeFilterListsAction:
		if options.completeOnboarding || options.credentialsFile != "" {
			return errors.New("Pi-hole filter policy check uses installed owner custody; omit credentials and onboarding flags")
		}
		_, err := architecturev2renderer.ParsePiholeWorkloadBundle(deployment.Bundle)
		return err
	case appsetup.NtfyLiveDeliveryAction:
		if options.completeOnboarding || options.credentialsFile != "" {
			return errors.New("ntfy-live uses its admitted node transport; omit credentials and onboarding flags")
		}
		_, err := architecturev2renderer.ParseNtfyLiveWorkloadBundle(deployment.Bundle)
		return err
	case appsetup.WikiStarterSetupAction:
		if options.completeOnboarding || options.credentialsFile != "" {
			return errors.New("Wiki starter setup uses installed local custody; omit --credentials-file and --complete-onboarding")
		}
		_, err := architecturev2renderer.ParseWikiWorkloadBundle(deployment.Bundle)
		return err
	case appsetup.PaperlessOwnerLoginAction, appsetup.NextcloudOwnerLoginAction, appsetup.GiteaOwnerLoginAction, appsetup.ForgejoOwnerLoginAction, appsetup.GuacamoleOwnerLoginAction:
		if options.completeOnboarding || options.credentialsFile != "" {
			return errors.New("this owner login uses the installed workload custody; omit --credentials-file and --complete-onboarding")
		}
		_, err := custodiedOwnerPasswordRef(deployment, action)
		return err
	case appsetup.PapraOwnerBootstrapAction:
		if options.completeOnboarding {
			return errors.New("Papra has no separate onboarding wizard; omit --complete-onboarding")
		}
		_, err := parsePrivateSetupBundle("papra", deployment.Bundle)
		return err
	case appsetup.NextcloudEuroOfficeSetupAction:
		if options.completeOnboarding || options.credentialsFile != "" {
			return errors.New("Euro-Office connector setup uses installed workload custody; omit --credentials-file and --complete-onboarding")
		}
		_, err := architecturev2renderer.ParseEuroofficeWorkloadBundle(deployment.Bundle)
		return err
	case "jellyfin-owner-bootstrap":
		_, err := architecturev2renderer.ParseJellyfinWorkloadBundle(deployment.Bundle)
		return err
	case appsetup.EmbyOwnerBootstrapAction:
		if options.completeOnboarding {
			return errors.New("Emby first-run wizard completion is the owner's own step; omit --complete-onboarding and re-run setup after the wizard to verify")
		}
		_, err := architecturev2renderer.ParseEmbyWorkloadBundle(deployment.Bundle)
		return err
	case "cloudreve-owner-bootstrap":
		if options.completeOnboarding {
			return errors.New("Files storage and sharing settings belong to the owner; omit --complete-onboarding to verify the administrator account")
		}
		_, err := architecturev2renderer.ParseCloudreveWorkloadBundle(deployment.Bundle)
		return err
	case "immich-owner-bootstrap":
		_, err := architecturev2renderer.ParseImmichWorkloadBundle(deployment.Bundle)
		return err
	case immichAddOnAPIKeyAction:
		if options.completeOnboarding {
			return errors.New("the Immich add-on API key has no separate onboarding; omit --complete-onboarding")
		}
		_, err := immichAddOnAPIKeyRef(deployment)
		return err
	case "home-assistant-owner-bootstrap":
		_, err := architecturev2renderer.ParseHomeAssistantWorkloadBundle(deployment.Bundle)
		return err
	case appsetup.OpenHABOwnerBootstrapAction:
		if options.completeOnboarding {
			return errors.New("openHAB regional, location and add-on onboarding is completed in Main UI; omit --complete-onboarding and re-run setup after the UI wizard to verify completion")
		}
		_, err := parsePrivateSetupBundle("openhab", deployment.Bundle)
		return err
	case "pterodactyl-game-server-setup", "pelican-game-server-setup", "calagopus-game-server-setup":
		if options.completeOnboarding {
			return errors.New("game server setup has no separate onboarding; omit --complete-onboarding")
		}
		module, ok := gamePlatformModules[deployment.ModuleRef]
		if !ok || action != module.platform+"-game-server-setup" {
			return fmt.Errorf("setup action %s does not belong to the installed Game platform %s", action, deployment.ModuleRef)
		}
		var err error
		switch module.platform {
		case appsetup.GamePlatformCalagopus:
			_, err = architecturev2renderer.ParseCalagopusWorkloadBundle(deployment.Bundle)
		case appsetup.GamePlatformPelican:
			_, err = architecturev2renderer.ParsePelicanWorkloadBundle(deployment.Bundle)
		default:
			_, err = architecturev2renderer.ParsePterodactylWorkloadBundle(deployment.Bundle)
		}
		return err
	case appsetup.ComfyUIModelDownloadAction:
		if options.completeOnboarding {
			return errors.New("the model download has no separate onboarding; omit --complete-onboarding")
		}
		_, err := architecturev2renderer.ParseComfyUIWorkloadBundle(deployment.Bundle)
		return err
	case appsetup.OllamaModelsAction:
		if options.completeOnboarding {
			return errors.New("the model manager has no separate onboarding; omit --complete-onboarding")
		}
		if deployment.ModuleRef != "stackkits-private-ai-runtime" {
			return errors.New("the model manager needs the Open WebUI chat module; other Private AI chat modules do not declare it")
		}
		_, err := architecturev2renderer.ParsePrivateAIWorkloadBundle(deployment.Bundle)
		return err
	case "roundcube-mailbox-login":
		if options.completeOnboarding {
			return errors.New("the mailbox login check has no separate onboarding; omit --complete-onboarding")
		}
		_, err := architecturev2renderer.ParseRoundcubeWorkloadBundle(deployment.Bundle)
		return err
	case appsetup.SnappyMailMailboxLoginAction:
		if options.completeOnboarding {
			return errors.New("the mailbox login check has no separate onboarding; omit --complete-onboarding")
		}
		_, err := parsePrivateSetupBundle("snappymail", deployment.Bundle)
		return err
	case "stalwart-mail-domain-setup":
		if options.completeOnboarding {
			return errors.New("the mail domain setup has no separate onboarding; omit --complete-onboarding")
		}
		_, err := architecturev2renderer.ParseStalwartWorkloadBundle(deployment.Bundle)
		return err
	case applicationlifecycle.VaultOwnerInviteActionRef:
		if options.completeOnboarding {
			return errors.New("the owner completes the personal encryption setup in the Web Vault; omit --complete-onboarding")
		}
		_, err := architecturev2renderer.ParseVaultwardenWorkloadBundle(deployment.Bundle)
		return err
	default:
		return errors.New("the declared application setup action is not implemented")
	}
}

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
		installed, err := architecturev2renderer.ParsePiholeWorkloadBundle(deployment.Bundle)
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
		if _, err := architecturev2renderer.ParseNtfyLiveWorkloadBundle(deployment.Bundle); err != nil {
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
		if _, err := architecturev2renderer.ParseEmbyWorkloadBundle(deployment.Bundle); err != nil {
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
		observed, err := appsetup.BootstrapImmichOwner(ctx, client, baseURL, appsetup.ImmichOwnerRequest{
			Email: credentials.Email, Password: credentials.Password, DisplayName: credentials.DisplayName,
			CompleteOnboarding: options.completeOnboarding,
		})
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
		return inviteVaultOwner(ctx, client, baseURL, workspace, deployment, release, credentials)
	default:
		return nativeOwnerSetupObservation{}, errors.New("the declared application setup action is not implemented")
	}
}

type vaultOwnerCredentials struct {
	Email        string `json:"email"`
	SMTPHost     string `json:"smtpHost"`
	SMTPPort     int    `json:"smtpPort"`
	SMTPFrom     string `json:"smtpFrom"`
	SMTPUser     string `json:"smtpUser"`
	SMTPPassword string `json:"smtpPassword"`
	SMTPTLS      string `json:"smtpTls"`
}

// inviteVaultOwner invites the owner into the vault, or reads the existing
// account back, and keeps its sign-in link current. It holds no password, so
// repeating it changes nothing that is already right.
func inviteVaultOwner(ctx context.Context, client *http.Client, baseURL, workspace string, deployment nativehost.SelectedPaaSWorkloadDeployment, release string, credentials vaultOwnerCredentials) (observation nativeOwnerSetupObservation, returnErr error) {
	ownerIdentity, err := localowner.NewService(workspace)
	if err != nil {
		return nativeOwnerSetupObservation{}, err
	}
	emailVerification, err := ownerIdentity.ConfigureOwnerEmailVerification(ctx, credentials.Email, pocketid.SMTPConfiguration{
		Host: credentials.SMTPHost, Port: credentials.SMTPPort, From: credentials.SMTPFrom,
		User: credentials.SMTPUser, Password: credentials.SMTPPassword, TLS: credentials.SMTPTLS,
	})
	if err != nil {
		return nativeOwnerSetupObservation{}, err
	}
	descriptor, err := architecturev2renderer.ParseVaultwardenWorkloadBundle(deployment.Bundle)
	if err != nil {
		return nativeOwnerSetupObservation{}, err
	}
	adminToken, err := localevidence.ResolveLocalSecretMaterial(workspace, descriptor.AdminTokenRef)
	if err != nil {
		return nativeOwnerSetupObservation{}, errors.New("resolve the owner-custodied Vaultwarden admin token before setup")
	}
	defer clear(adminToken)
	observed, err := appsetup.BootstrapVaultwardenOwner(ctx, client, baseURL, appsetup.VaultwardenOwnerRequest{
		Email: credentials.Email, AdminToken: adminToken, ExpectedVersion: release,
		SSOIdentifier: emailVerification.SSOIdentifier,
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
	if !observed.AdminLoginVerified || observed.Version != release || observed.UserID == "" || observed.Preparation == "" {
		return nativeOwnerSetupObservation{}, errors.New("Vaultwarden did not verify the admitted administrator invitation state")
	}
	return nativeOwnerSetupObservation{
		AccountRef: observed.UserID, AdminLoginVerified: true, Preparation: observed.Preparation,
		EmailVerification: emailVerification.Status,
	}, nil
}

// executeGameServerSetup creates one curated game server through the Panel
// APIs of the installed Game platform with keys derived from owner custody
// (ADR-0043, ADR-0048). The owner's EULA acceptance is part of the private
// input and never assumed.
func executeGameServerSetup(ctx context.Context, client *http.Client, baseURL, workspace string, deployment nativehost.SelectedPaaSWorkloadDeployment, release string, options nativeSetupOptions) (nativeOwnerSetupObservation, error) {
	var credentials struct {
		Profile    string   `json:"profile"`
		Name       string   `json:"name"`
		AcceptEULA bool     `json:"acceptEula"`
		AllowList  []string `json:"allowList"`
		Password   string   `json:"password"`
	}
	if err := readNativeSetupCredentialJSON(workspace, options.credentialsFile, &credentials); err != nil {
		return nativeOwnerSetupObservation{}, err
	}
	keys, err := gameCustodyKeys(workspace, deployment)
	if err != nil {
		return nativeOwnerSetupObservation{}, err
	}
	panel, err := keys.panel(client, baseURL)
	if err != nil {
		return nativeOwnerSetupObservation{}, err
	}
	owner, err := localevidence.LoadOwnerCustody(workspace)
	if err != nil {
		return nativeOwnerSetupObservation{}, fmt.Errorf("resolve the workload owner identity: %w", err)
	}
	result, err := panel.CreateGameServer(ctx, appsetup.GameServerRequest{
		Profile: credentials.Profile, Name: credentials.Name, AcceptEULA: credentials.AcceptEULA, AllowList: credentials.AllowList,
		Password: credentials.Password, OwnerEmail: owner.PocketID.Email, ExpectedVersion: release,
	})
	if err != nil {
		return nativeOwnerSetupObservation{}, err
	}
	printInfo("Game server %s is ready on port %d/%s; join check: %s", result.Identifier, result.Port, result.Protocol, result.Reachable)
	return nativeOwnerSetupObservation{AccountRef: result.ServerUUID, Initialized: true, AdminLoginVerified: true, OnboardingComplete: true}, nil
}

// executeRoundcubeMailboxSetup stores the owner's IMAP and SMTP endpoints on
// the Mail workload's persistent mailbox volume (never the password), then
// verifies a real login through Roundcube's own form. A failed login restores
// the previously active endpoints, so a typo never replaces a working setup.
func executeRoundcubeMailboxSetup(ctx context.Context, client *http.Client, baseURL, workspace string, deployment nativehost.SelectedPaaSWorkloadDeployment, release string, options nativeSetupOptions) (nativeOwnerSetupObservation, error) {
	var credentials struct {
		IMAPHost     string `json:"imapHost"`
		IMAPPort     int    `json:"imapPort"`
		IMAPSecurity string `json:"imapSecurity"`
		SMTPHost     string `json:"smtpHost"`
		SMTPPort     int    `json:"smtpPort"`
		SMTPSecurity string `json:"smtpSecurity"`
		Username     string `json:"username"`
		Password     string `json:"password"`
	}
	if err := readNativeSetupCredentialJSON(workspace, options.credentialsFile, &credentials); err != nil {
		return nativeOwnerSetupObservation{}, err
	}
	defer func() { credentials.Password = "" }()
	imap, err := appsetup.ResolveRoundcubeMailboxEndpoint("IMAP", credentials.IMAPHost, credentials.IMAPPort, credentials.IMAPSecurity)
	if err != nil {
		return nativeOwnerSetupObservation{}, err
	}
	smtp, err := appsetup.ResolveRoundcubeMailboxEndpoint("SMTP", credentials.SMTPHost, credentials.SMTPPort, credentials.SMTPSecurity)
	if err != nil {
		return nativeOwnerSetupObservation{}, err
	}
	if err := nativehost.ConfigureStandaloneComposeRoundcubeMailbox(ctx, workspace, deployment, imap.URI(), smtp.URI()); err != nil {
		return nativeOwnerSetupObservation{}, err
	}
	observed, err := appsetup.VerifyRoundcubeMailboxLogin(ctx, client, baseURL, appsetup.RoundcubeMailboxLoginRequest{
		IMAP: imap, Username: credentials.Username, Password: credentials.Password, ExpectedRelease: release,
	})
	if err != nil {
		if revertErr := nativehost.RevertStandaloneComposeRoundcubeMailbox(context.WithoutCancel(ctx), workspace, deployment); revertErr != nil {
			return nativeOwnerSetupObservation{}, errors.Join(err, fmt.Errorf("restore the previous mailbox endpoints: %w", revertErr))
		}
		return nativeOwnerSetupObservation{}, err
	}
	printInfo("Mail is set up: IMAP %s, SMTP %s. Device setup: see the mail-client guide.", imap.URI(), smtp.URI())
	return nativeOwnerSetupObservation{AccountRef: observed.MailboxRef, Initialized: true, AdminLoginVerified: true}, nil
}

// executeSnappyMailMailboxSetup stores the owner's IMAP and SMTP servers as
// the SnappyMail domain of the mailbox address on the Mail workload's
// persistent data volume (never the password), then verifies a real login
// through SnappyMail's own login API. A failed login restores the previous
// domain, so a typo never replaces a working setup.
func executeSnappyMailMailboxSetup(ctx context.Context, client *http.Client, baseURL, workspace string, deployment nativehost.SelectedPaaSWorkloadDeployment, release string, options nativeSetupOptions) (nativeOwnerSetupObservation, error) {
	if _, err := parsePrivateSetupBundle("snappymail", deployment.Bundle); err != nil {
		return nativeOwnerSetupObservation{}, err
	}
	var credentials struct {
		IMAPHost     string `json:"imapHost"`
		IMAPPort     int    `json:"imapPort"`
		IMAPSecurity string `json:"imapSecurity"`
		SMTPHost     string `json:"smtpHost"`
		SMTPPort     int    `json:"smtpPort"`
		SMTPSecurity string `json:"smtpSecurity"`
		Email        string `json:"email"`
		Password     string `json:"password"`
	}
	if err := readNativeSetupCredentialJSON(workspace, options.credentialsFile, &credentials); err != nil {
		return nativeOwnerSetupObservation{}, err
	}
	defer func() { credentials.Password = "" }()
	domain, err := appsetup.SnappyMailMailboxDomain(credentials.Email)
	if err != nil {
		return nativeOwnerSetupObservation{}, err
	}
	imap, err := appsetup.ResolveRoundcubeMailboxEndpoint("IMAP", credentials.IMAPHost, credentials.IMAPPort, credentials.IMAPSecurity)
	if err != nil {
		return nativeOwnerSetupObservation{}, err
	}
	smtp, err := appsetup.ResolveRoundcubeMailboxEndpoint("SMTP", credentials.SMTPHost, credentials.SMTPPort, credentials.SMTPSecurity)
	if err != nil {
		return nativeOwnerSetupObservation{}, err
	}
	imapServer, err := nativehost.SnappyMailServerFrom(imap.Host, imap.Port, imap.Security)
	if err != nil {
		return nativeOwnerSetupObservation{}, err
	}
	smtpServer, err := nativehost.SnappyMailServerFrom(smtp.Host, smtp.Port, smtp.Security)
	if err != nil {
		return nativeOwnerSetupObservation{}, err
	}
	if err := nativehost.ConfigureStandaloneComposeSnappyMailDomain(ctx, workspace, deployment, domain, imapServer, smtpServer); err != nil {
		return nativeOwnerSetupObservation{}, err
	}
	observed, err := appsetup.VerifySnappyMailMailboxLogin(ctx, client, baseURL, appsetup.SnappyMailMailboxLoginRequest{
		IMAP: imap, Email: credentials.Email, Password: credentials.Password, ExpectedRelease: release,
	})
	if err != nil {
		if revertErr := nativehost.RevertStandaloneComposeSnappyMailDomain(context.WithoutCancel(ctx), workspace, deployment); revertErr != nil {
			return nativeOwnerSetupObservation{}, errors.Join(err, fmt.Errorf("restore the previous mail servers: %w", revertErr))
		}
		return nativeOwnerSetupObservation{}, err
	}
	printInfo("Mail is set up for %s in SnappyMail: IMAP %s, SMTP %s.", domain, imap.URI(), smtp.URI())
	return nativeOwnerSetupObservation{AccountRef: observed.MailboxRef, Initialized: true, AdminLoginVerified: true}, nil
}

// immichAddOnAPIKeyAction issues the Immich API key of an Immich add-on
// (kiosk, power tools). Its HTTP target is the applied photos workload.
const immichAddOnAPIKeyAction = "immich-add-on-api-key" // #nosec G101 -- This is an action identifier, not an API key.

// immichAddOnAPIKeyRef returns the custody ref of the add-on's API key slot
// after validating that the deployment is a governed Immich add-on.
func immichAddOnAPIKeyRef(deployment nativehost.SelectedPaaSWorkloadDeployment) (string, error) {
	switch deployment.ModuleRef {
	case "stackkits-immich-kiosk-runtime":
		if _, err := architecturev2renderer.ParseImmichKioskWorkloadBundle(deployment.Bundle); err != nil {
			return "", err
		}
	case "stackkits-immich-power-tools-runtime":
		if _, err := architecturev2renderer.ParseImmichPowerToolsWorkloadBundle(deployment.Bundle); err != nil {
			return "", err
		}
	default:
		return "", errors.New("the Immich add-on API key belongs only to the Immich kiosk and power tools add-ons")
	}
	bundle, err := architecturev2renderer.ParseApplicationDeliveryWorkloadBundle(deployment.Bundle)
	if err != nil {
		return "", err
	}
	ref := bundle.SecretRefs["immich-api-key"]
	if ref == "" {
		return "", errors.New("the Immich add-on declares no API key slot")
	}
	return ref, nil
}

// executeImmichAddOnAPIKey signs in as the Immich owner, issues a key named
// after the add-on workload (replacing an earlier one) and custodies it under
// the add-on's secret slot. The key reaches the add-on on its next apply.
func executeImmichAddOnAPIKey(ctx context.Context, client *http.Client, immichURL, workspace string, deployment nativehost.SelectedPaaSWorkloadDeployment, options nativeSetupOptions) (nativeOwnerSetupObservation, error) {
	ref, err := immichAddOnAPIKeyRef(deployment)
	if err != nil {
		return nativeOwnerSetupObservation{}, err
	}
	var credentials struct {
		Email       string `json:"email"`
		Password    string `json:"password"`
		DisplayName string `json:"displayName"`
	}
	if err := readNativeSetupCredentialJSON(workspace, options.credentialsFile, &credentials); err != nil {
		return nativeOwnerSetupObservation{}, err
	}
	defer func() { credentials.Password = "" }()
	issued, issueErr := appsetup.IssueImmichAddOnAPIKey(ctx, client, immichURL, credentials.Email, credentials.Password, "stackkits-"+deployment.WorkloadRef, appsetup.ImmichAllPermissions())
	if issueErr != nil {
		return nativeOwnerSetupObservation{}, issueErr
	}
	secret := []byte(issued.Secret)
	defer clear(secret)
	if err := localevidence.StoreLocalIssuedSecret(workspace, ref, secret); err != nil {
		return nativeOwnerSetupObservation{}, fmt.Errorf("custody the issued Immich API key: %w", err)
	}
	return nativeOwnerSetupObservation{
		AccountRef: issued.KeyID, Initialized: true, AdminLoginVerified: true,
		Preparation: "immich-api-key-issued",
	}, nil
}

// executeComfyUIModelDownload downloads one reviewed model preset into the
// ComfyUI models volume after the owner accepted its license, refuses a
// preset the node cannot run (GPU VRAM, or host RAM on the CPU), and verifies that ComfyUI lists every file.
func executeComfyUIModelDownload(ctx context.Context, client *http.Client, baseURL, workspace string, deployment nativehost.SelectedPaaSWorkloadDeployment, options nativeSetupOptions) (nativeOwnerSetupObservation, error) {
	var request struct {
		Preset        string `json:"preset"`
		AcceptLicense string `json:"acceptLicense"`
	}
	if err := readNativeSetupCredentialJSON(workspace, options.credentialsFile, &request); err != nil {
		return nativeOwnerSetupObservation{}, err
	}
	preset, err := appsetup.ResolveComfyUIModelPreset(request.Preset, request.AcceptLicense)
	if err != nil {
		return nativeOwnerSetupObservation{}, err
	}
	vram, err := appsetup.ComfyUIDeviceVRAMGiB(ctx, client, baseURL)
	if err != nil {
		return nativeOwnerSetupObservation{}, err
	}
	ram, err := appsetup.ComfyUIHostRAMGiB(ctx, client, baseURL)
	if err != nil {
		return nativeOwnerSetupObservation{}, err
	}
	onCPU, err := appsetup.CheckComfyUIPresetFits(preset, vram, ram)
	if err != nil {
		return nativeOwnerSetupObservation{}, err
	}
	if onCPU {
		printInfo("ComfyUI runs on the CPU here: %s works, but each run takes much longer than on a GPU.", preset.Template)
	}
	for _, file := range preset.Files {
		printInfo("Downloading %s/%s (%.1f GB, %s license)", file.Folder, file.Name, float64(file.Bytes)/1e9, preset.License)
		if err := nativehost.DownloadStandaloneComposeComfyUIModel(ctx, workspace, deployment, nativehost.ComfyUIModelFile{
			Folder: file.Folder, Name: file.Name, URL: file.URL, SHA256: file.SHA256, Bytes: file.Bytes,
		}); err != nil {
			return nativeOwnerSetupObservation{}, err
		}
	}
	if err := appsetup.VerifyComfyUIModels(ctx, client, baseURL, preset); err != nil {
		return nativeOwnerSetupObservation{}, err
	}
	printInfo("Model preset %s is installed; open the %s workflow in ComfyUI.", preset.ID, preset.Template)
	return nativeOwnerSetupObservation{AccountRef: "preset:" + preset.ID, Initialized: true, Preparation: "model-preset-" + preset.ID}, nil
}

// executeOllamaModels lists, pulls or removes models in the node's Ollama
// through the fixed Compose exec contract. A pull is closed to the reviewed
// model table, needs the model's license accepted, fits the disk budget of the
// models volume and streams Ollama's progress; the model must be listed
// afterwards. The result is recorded as the operation (list, pull or remove).
func executeOllamaModels(ctx context.Context, workspace string, deployment nativehost.SelectedPaaSWorkloadDeployment, options nativeSetupOptions) (nativeOwnerSetupObservation, error) {
	var request appsetup.OllamaModelsRequest
	if err := readNativeSetupCredentialJSON(workspace, options.credentialsFile, &request); err != nil {
		return nativeOwnerSetupObservation{}, err
	}
	request, err := appsetup.ValidateOllamaModelsRequest(request)
	if err != nil {
		return nativeOwnerSetupObservation{}, err
	}
	host, err := nativehost.NewStandaloneComposeOllama(ctx, workspace, deployment)
	if err != nil {
		return nativeOwnerSetupObservation{}, err
	}
	var progress io.Writer = os.Stderr
	if quiet || humanOutputSuppressed() {
		progress = io.Discard
	}
	result, err := appsetup.RunOllamaModels(ctx, host, request, progress)
	if err != nil {
		return nativeOwnerSetupObservation{}, err
	}
	switch {
	case result.Skipped:
		printInfo("%s is already installed.", result.Model)
	case result.Operation == appsetup.OllamaOperationPull:
		printInfo("%s is installed.", result.Model)
	case result.Operation == appsetup.OllamaOperationRemove:
		printInfo("%s is removed.", result.Model)
	}
	for _, model := range result.Installed {
		printInfo("installed: %s (%.1f GB)", model.Name, float64(model.SizeBytes)/1e9)
	}
	return nativeOwnerSetupObservation{
		AccountRef: "ollama:" + result.Operation, Initialized: true,
		Preparation: applicationlifecycle.OllamaModelsPreparation + result.Operation,
	}, nil
}

func wikiReadBearerRef(raw []byte) (string, error) {
	if _, err := architecturev2renderer.ParseWikiWorkloadBundle(raw); err != nil {
		return "", err
	}
	descriptor, err := architecturev2renderer.ParseApplicationDeliveryWorkloadBundle(raw)
	if err != nil {
		return "", err
	}
	readRef := descriptor.SecretRefs["read-bearer"]
	if readRef == "" {
		return "", errors.New("Wiki workload bundle lacks the read-bearer custody reference")
	}
	return readRef, nil
}

// seedEmptyLocalWikiIfNeeded inspects the running Wiki over its admitted
// loopback HTTP boundary and seeds the canonical starter example only when the
// Wiki is an untouched empty local writer (generation 1, zero pages, zero graph
// nodes). Existing or restored Wikis are left untouched.
func seedEmptyLocalWikiIfNeeded(
	ctx context.Context,
	withHTTP func(context.Context, string, nativehost.SelectedPaaSWorkloadDeployment, func(*http.Client, string) error) error,
	workspace string,
	deployment nativehost.SelectedPaaSWorkloadDeployment,
) (bool, error) {
	readRef, err := wikiReadBearerRef(deployment.Bundle)
	if err != nil {
		return false, err
	}
	readBearer, err := localevidence.ResolveLocalSecretMaterial(workspace, readRef)
	if err != nil {
		return false, errors.New("Wiki read-bearer custody is unavailable")
	}
	defer clear(readBearer)

	var inspection appsetup.WikiStarterInspection
	if err := withHTTP(ctx, workspace, deployment, func(client *http.Client, baseURL string) error {
		var inspectErr error
		inspection, inspectErr = appsetup.InspectWikiForStarterSeed(ctx, client, baseURL, readBearer)
		return inspectErr
	}); err != nil {
		return false, err
	}
	if !inspection.NeedsSeed {
		return false, nil
	}
	starterFiles, _, err := appsetup.BuildWikiStarterBundle(
		inspection.SpaceID, inspection.WriterID, deployment.SiteRef, deployment.NodeRef, time.Now().UTC(),
	)
	if err != nil {
		return false, err
	}
	if err := nativehost.SeedStandaloneComposeWikiStarter(
		ctx, workspace, deployment, inspection.SpaceID, inspection.WriterID, starterFiles,
	); err != nil {
		return false, err
	}
	return true, nil
}

func parsePrivateSetupBundle(slug string, data []byte) (architecturev2renderer.SingleContainerWorkloadBundleDescriptor, error) {
	app, ok := architecturev2renderer.PrivateServiceBySlug(slug)
	if !ok {
		return architecturev2renderer.SingleContainerWorkloadBundleDescriptor{}, errors.New("private setup requires a registered application")
	}
	return app.Parse(data)
}
