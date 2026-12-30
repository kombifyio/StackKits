package commands

import (
	"errors"
	"fmt"
	"net"
	"strconv"
	"strings"

	"github.com/kombifyio/stackkits/internal/applicationlifecycle"
	"github.com/kombifyio/stackkits/internal/appsetup"
	"github.com/kombifyio/stackkits/internal/architecturev2renderer"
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
		bundle, err := architecturev2renderer.ParseWorkloadBundleByModule("stackkits-pihole-runtime", deployment.Bundle)
		return bundle.OwnerPasswordRef, err
	case appsetup.AdguardHomePolicyAction:
		bundle, err := architecturev2renderer.ParseAdguardHomeWorkloadBundle(deployment.Bundle)
		return bundle.OwnerPasswordRef, err
	case appsetup.GuacamoleOwnerLoginAction:
		bundle, err := architecturev2renderer.ParseGuacamoleWorkloadBundle(deployment.Bundle)
		return bundle.OwnerPasswordRef, err
	case appsetup.PaperlessOwnerLoginAction:
		bundle, err := architecturev2renderer.ParseWorkloadBundleByModule("stackkits-paperless-runtime", deployment.Bundle)
		return bundle.OwnerPasswordRef, err
	case appsetup.NextcloudOwnerLoginAction:
		bundle, err := architecturev2renderer.ParseWorkloadBundleByModule("stackkits-nextcloud-runtime", deployment.Bundle)
		return bundle.OwnerPasswordRef, err
	case appsetup.GiteaOwnerLoginAction:
		bundle, err := architecturev2renderer.ParseWorkloadBundleByModule("stackkits-gitea-runtime", deployment.Bundle)
		return bundle.OwnerPasswordRef, err
	case appsetup.ForgejoOwnerLoginAction:
		bundle, err := architecturev2renderer.ParseWorkloadBundleByModule("stackkits-forgejo-runtime", deployment.Bundle)
		return bundle.OwnerPasswordRef, err
	default:
		return "", errors.New("the selected application has no custodied owner login action")
	}
}

func validateNativeOwnerSetupAction(deployment nativehost.SelectedPaaSWorkloadDeployment, action string, options nativeSetupOptions) error {
	if options.rotateImmichKey && (action != immichAddOnAPIKeyAction || !options.ownerApproved || options.automaticPlanBinding != nil) {
		return errors.New("--rotate-immich-key requires explicit owner approval for Immich Kiosk or Power Tools")
	}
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
		_, err := architecturev2renderer.ParseWorkloadBundleByModule("stackkits-audiobookshelf-runtime", deployment.Bundle)
		return err
	case appsetup.NavidromeOwnerBootstrapAction:
		if options.completeOnboarding {
			return errors.New("Navidrome has no separate startup wizard; omit --complete-onboarding")
		}
		_, err := architecturev2renderer.ParseWorkloadBundleByModule("stackkits-navidrome-runtime", deployment.Bundle)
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
		_, err := architecturev2renderer.ParseWorkloadBundleByModule("stackkits-pihole-runtime", deployment.Bundle)
		return err
	case appsetup.NtfyLiveDeliveryAction:
		if options.completeOnboarding || options.credentialsFile != "" {
			return errors.New("ntfy-live uses its admitted node transport; omit credentials and onboarding flags")
		}
		_, err := architecturev2renderer.ParseWorkloadBundleByModule("stackkits-ntfy-live-runtime", deployment.Bundle)
		return err
	case appsetup.WikiStarterSetupAction:
		if options.completeOnboarding || options.credentialsFile != "" {
			return errors.New("Wiki starter setup uses installed local custody; omit --credentials-file and --complete-onboarding")
		}
		_, err := architecturev2renderer.ParseWorkloadBundleByModule("stackkits-wiki-runtime", deployment.Bundle)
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
		_, err := architecturev2renderer.ParseWorkloadBundleByModule("stackkits-euro-office-runtime", deployment.Bundle)
		return err
	case "jellyfin-owner-bootstrap":
		_, err := architecturev2renderer.ParseWorkloadBundleByModule("stackkits-jellyfin-runtime", deployment.Bundle)
		return err
	case appsetup.EmbyOwnerBootstrapAction:
		if options.completeOnboarding {
			return errors.New("Emby first-run wizard completion is the owner's own step; omit --complete-onboarding and re-run setup after the wizard to verify")
		}
		_, err := architecturev2renderer.ParseWorkloadBundleByModule("stackkits-emby-runtime", deployment.Bundle)
		return err
	case "cloudreve-owner-bootstrap":
		if options.completeOnboarding {
			return errors.New("Files storage and sharing settings belong to the owner; omit --complete-onboarding to verify the administrator account")
		}
		_, err := architecturev2renderer.ParseWorkloadBundleByModule("stackkits-cloudreve-runtime", deployment.Bundle)
		return err
	case "immich-owner-bootstrap":
		_, err := architecturev2renderer.ParseImmichWorkloadBundle(deployment.Bundle)
		return err
	case immichAddOnAPIKeyAction:
		if options.completeOnboarding {
			return errors.New("the Immich add-on API key has no separate onboarding; omit --complete-onboarding")
		}
		_, err := nativehost.ImmichAddOnCredentialRef(deployment)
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
		_, err := architecturev2renderer.ParseWorkloadBundleByModule("stackkits-roundcube-runtime", deployment.Bundle)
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
		_, err := architecturev2renderer.ParseWorkloadBundleByModule("stackkits-vaultwarden-runtime", deployment.Bundle)
		return err
	default:
		return errors.New("the declared application setup action is not implemented")
	}
}

// privateRouteOrigin is the address a private application knows itself by.
// Papra refuses to close a session for any other origin.
func privateRouteOrigin(descriptor architecturev2renderer.SingleContainerWorkloadBundleDescriptor) string {
	host := strings.TrimSpace(descriptor.Route.Host)
	if host == "" {
		return ""
	}
	if descriptor.Route.Port != 0 && descriptor.Route.Port != 443 {
		host = net.JoinHostPort(host, strconv.Itoa(descriptor.Route.Port))
	}
	return "https://" + host
}

func parsePrivateSetupBundle(slug string, data []byte) (architecturev2renderer.SingleContainerWorkloadBundleDescriptor, error) {
	app, ok := architecturev2renderer.ApplicationBySlug(slug)
	if !ok {
		return architecturev2renderer.SingleContainerWorkloadBundleDescriptor{}, errors.New("private setup requires a registered application")
	}
	return app.Parse(data)
}
