package applicationlifecycle

import (
	"errors"
	"strings"

	"github.com/kombifyio/stackkits/internal/appsetup"
)

// validateSetupResult checks the bundled observations, the admitted authority
// and then the preparation state the action has to prove, in that order.
func validateSetupResult(contract Contract, result SetupResult) error {
	for _, validate := range []func(SetupResult) error{
		validateHomeAssistantMQTT,
		validateHomeAssistantConnector,
		validateNextcloudEuroOffice,
		validateNextcloudOIDC,
	} {
		if err := validate(result); err != nil {
			return err
		}
	}
	if err := validateSetupAuthority(contract, result); err != nil {
		return err
	}
	if err := refuseSetup(result.EmbyOwner != nil && result.ActionRef != appsetup.EmbyOwnerBootstrapAction,
		"Emby observations require the Emby administrator check"); err != nil {
		return err
	}
	return validateSetupPreparation(result)
}

// refuseSetup returns the refusal of one check, or nil when it holds.
func refuseSetup(refused bool, message string) error {
	if refused {
		return errors.New(message)
	}
	return nil
}

func validateHomeAssistantMQTT(result SetupResult) error {
	mqtt := result.HomeAssistantMQTT
	if mqtt == nil {
		return nil
	}
	return refuseSetup(result.WorkloadRef != "smart-home" || result.ActionRef != "home-assistant-owner-bootstrap" || mqtt.BrokerWorkloadRef != "smart-home-mqtt" || !digestPattern.MatchString(mqtt.BrokerArtifactDigest) || strings.TrimSpace(mqtt.Integration.EntryID) == "" || !mqtt.Integration.BrokerRoundTripVerified || mqtt.Integration.Created == mqtt.Integration.ExistingPreserved,
		"Home Assistant MQTT observation does not prove its applied broker integration")
}

func validateHomeAssistantConnector(result SetupResult) error {
	connector := result.HomeAssistantConnector
	if connector == nil {
		return nil
	}
	local, issuer := connector.VerifiedLocalDeployment, connector.Issuer
	state := connector.MCPSetup
	if err := refuseSetup(state != "" && (issuer.Status != "active" || (state != "created" && state != "present" && state != "setup_required")),
		"Home Assistant MCP setup has no matching active connector"); err != nil {
		return err
	}
	return refuseSetup(homeAssistantDeploymentDiffers(result, local, issuer) || homeAssistantIssuerDiffers(result, issuer),
		"Home Assistant connector observation differs from the verified setup deployment")
}

func homeAssistantDeploymentDiffers(result SetupResult, local HomeAssistantConnectorDeployment, issuer appsetup.HomeAssistantConnectorEvidence) bool {
	return result.ActionRef != "home-assistant-owner-bootstrap" ||
		local.InstanceRef != result.InstanceRef ||
		local.Node != issuer.RequestedBinding.Node ||
		local.Node.SiteRef == "" ||
		local.Node.NodeRef == "" ||
		local.Node.ChannelRef == "" ||
		local.ContainerID != issuer.RequestedBinding.ContainerID ||
		local.ImageDigest != issuer.RequestedBinding.ImageDigest ||
		!digestPattern.MatchString(local.ImageDigest) ||
		!digestPattern.MatchString("sha256:"+local.ContainerID)
}

func homeAssistantIssuerDiffers(result SetupResult, issuer appsetup.HomeAssistantConnectorEvidence) bool {
	return issuer.HAUserID != result.AccountRef ||
		issuer.HAVersion != result.ApplicationVersion ||
		!strings.HasPrefix(issuer.SecretRef, appsetup.HomeAssistantConnectorRefPrefix) ||
		issuer.ObservedAt.IsZero() ||
		(issuer.Status != "active" && issuer.Status != "revoked") ||
		(issuer.Status == "active" && !strings.HasPrefix(issuer.GuardIdentity, "guard:"))
}

func validateNextcloudEuroOffice(result SetupResult) error {
	office := result.NextcloudEuroOffice
	if office == nil {
		return nil
	}
	return refuseSetup(result.WorkloadRef != "files-office" || result.ActionRef != NextcloudEuroOfficeSetupActionRef ||
		office.NextcloudWorkloadRef != "files" || !digestPattern.MatchString(office.NextcloudArtifactDigest) ||
		office.ConnectorAppID != appsetup.EuroOfficeConnectorAppID || strings.TrimSpace(office.ConnectorVersion) == "" ||
		!strings.HasPrefix(office.DocumentServerURL, "https://") ||
		office.DocumentServerInternal != appsetup.EuroOfficeInternalURL ||
		office.StorageURL != appsetup.NextcloudInternalStorageURL ||
		office.JWTHeader != appsetup.EuroOfficeJWTHeader ||
		strings.TrimSpace(office.DocumentServerVersion) == "" ||
		!office.ConnectionCheckVerified || office.InstalledFresh == office.ExistingPreserved,
		"Nextcloud Euro-Office observation does not prove its verified connector configuration")
}

func validateNextcloudOIDC(result SetupResult) error {
	if err := refuseSetup(result.ActionRef == appsetup.NextcloudOwnerLoginAction && result.NextcloudOIDC == nil,
		"Nextcloud owner setup is missing Pocket ID sign-in verification"); err != nil {
		return err
	}
	oidc := result.NextcloudOIDC
	if oidc == nil {
		return nil
	}
	return refuseSetup(result.WorkloadRef != "files" || result.ActionRef != appsetup.NextcloudOwnerLoginAction ||
		oidc.AppID != appsetup.NextcloudOIDCAppID || strings.TrimSpace(oidc.AppVersion) == "" ||
		oidc.ProviderIdentifier != appsetup.NextcloudOIDCProviderID ||
		!appsetup.IsApplicationSignInClient(oidc.ClientID, "files") ||
		!strings.HasPrefix(oidc.DiscoveryEndpoint, "https://") ||
		!strings.HasPrefix(oidc.CallbackURL, "https://") ||
		oidc.CABundlePath != appsetup.NextcloudOIDCCABundlePath ||
		!oidc.LoginFlowVerified || oidc.InstalledFresh == oidc.ExistingPreserved,
		"Nextcloud OIDC observation does not prove its verified Pocket ID sign-in configuration")
}

func validateSetupAuthority(contract Contract, result SetupResult) error {
	return refuseSetup(result.APIVersion != SetupResultAPIVersion || result.Authority != authorityFromContract(contract) || result.WorkloadRef != contract.WorkloadRef ||
		!operationIDPattern.MatchString(result.OperationID) || !contractIDPattern.MatchString(result.ActionRef) || !digestPattern.MatchString(result.ApplyResultHash) || !digestPattern.MatchString(result.ArtifactDigest) ||
		result.InstanceRef == "" || result.ApplicationVersion == "" || result.AccountRef == "" || result.VerifiedAt.IsZero() ||
		setupAdministratorMissing(result),
		"application setup result is incomplete or differs from the admitted authority")
}

// setupAdministratorMissing reports an unverified administrator for every
// action but those whose application has no account to sign in to.
func setupAdministratorMissing(result SetupResult) bool {
	return !result.AdminLoginVerified &&
		result.ActionRef != ComfyUIModelDownloadActionRef &&
		result.ActionRef != OllamaModelsActionRef &&
		result.ActionRef != NtfyLiveDeliveryActionRef &&
		result.ActionRef != NextcloudEuroOfficeSetupActionRef &&
		result.ActionRef != WikiStarterSetupActionRef
}

func validateSetupPreparation(result SetupResult) error {
	switch result.ActionRef {
	case appsetup.EmbyOwnerBootstrapAction:
		return validateEmbySetup(result)
	case NextcloudEuroOfficeSetupActionRef:
		return validateEuroOfficeSetup(result)
	case AdguardHomePolicyActionRef:
		return validateAdguardHomeSetup(result)
	case PiholeFilterListsActionRef:
		return validatePiholeSetup(result)
	case NtfyLiveDeliveryActionRef:
		return validateNtfySetup(result)
	case WikiStarterSetupActionRef:
		return validateWikiSetup(result)
	case ImmichAddOnAPIKeyActionRef:
		return validateImmichAddOnSetup(result)
	case OllamaModelsActionRef:
		return validateOllamaSetup(result)
	case ComfyUIModelDownloadActionRef:
		return validateComfyUISetup(result)
	case VaultOwnerInviteActionRef:
		return validateVaultInviteSetup(result)
	}
	return refuseSetup(result.Preparation != "" || result.EmailVerification != "" || !result.Initialized,
		"application setup result has an invalid preparation state")
}

func validateEmbySetup(result SetupResult) error {
	return refuseSetup(result.WorkloadRef != "media" || result.Preparation != "" || result.EmailVerification != "" || !result.Initialized ||
		!result.AdminLoginVerified || !result.OnboardingComplete || !appsetup.EmbyReleaseAdmitted(result.ApplicationVersion) ||
		result.EmbyOwner == nil || result.EmbyOwner.LibraryCount < 1 || !result.EmbyOwner.MediaFolderBound,
		"Emby setup requires a verified administrator and a consistent library observation")
}

func validateEuroOfficeSetup(result SetupResult) error {
	return refuseSetup(result.WorkloadRef != "files-office" || result.AccountRef != "connector:eurooffice" ||
		result.Preparation != NextcloudEuroOfficePreparation || !result.Initialized ||
		result.AdminLoginVerified || !result.OnboardingComplete || result.EmailVerification != "" ||
		result.NextcloudEuroOffice == nil,
		"Nextcloud Euro-Office setup result has an invalid preparation state")
}

func validateAdguardHomeSetup(result SetupResult) error {
	return refuseSetup(result.WorkloadRef != "network" || result.AccountRef != "owner" || result.Preparation != AdguardHomePolicyPreparation || !result.Initialized || !result.AdminLoginVerified || result.OnboardingComplete || result.EmailVerification != "",
		"Network setup result does not prove its installed selected-client policy")
}

func validatePiholeSetup(result SetupResult) error {
	return refuseSetup(result.WorkloadRef != "network" || result.AccountRef != "owner" || result.Preparation != PiholeFilterListsPreparation || !result.Initialized || !result.AdminLoginVerified || result.OnboardingComplete || result.EmailVerification != "",
		"Network Pi-hole setup result does not prove its verified owner session and read-back policy")
}

func validateNtfySetup(result SetupResult) error {
	return refuseSetup(result.WorkloadRef != "automation-notifications" || result.AccountRef != "delivery:live-only" || result.Preparation != NtfyLiveDeliveryPreparation || !result.Initialized || result.AdminLoginVerified || result.OnboardingComplete || result.EmailVerification != "",
		"ntfy live setup result does not prove its explicit non-account delivery effect")
}

func validateWikiSetup(result SetupResult) error {
	return refuseSetup(result.WorkloadRef != "wiki" || (result.AccountRef != "wiki:local-writer" && result.AccountRef != "wiki:replica") || result.Preparation != WikiStarterSetupPreparation || !result.Initialized || result.AdminLoginVerified || result.OnboardingComplete || result.EmailVerification != "",
		"Wiki starter setup result does not prove its local reader, search, graph and MCP verification")
}

func validateImmichAddOnSetup(result SetupResult) error {
	return refuseSetup(result.Preparation != ImmichAddOnAPIKeyPreparation || result.EmailVerification != "" || !result.Initialized,
		"Immich add-on setup result has an invalid preparation state")
}

func validateOllamaSetup(result SetupResult) error {
	operation, ok := strings.CutPrefix(result.Preparation, OllamaModelsPreparation)
	return refuseSetup(!ok || (operation != "list" && operation != "pull" && operation != "remove") || result.AccountRef != "ollama:"+operation ||
		result.EmailVerification != "" || !result.Initialized || result.AdminLoginVerified,
		"Ollama model manager result has an invalid preparation state")
}

func validateComfyUISetup(result SetupResult) error {
	preset, ok := strings.CutPrefix(result.Preparation, ComfyUIModelPresetPreparation)
	return refuseSetup(!ok || !contractIDPattern.MatchString(preset) || result.AccountRef != "preset:"+preset ||
		result.EmailVerification != "" || !result.Initialized || result.AdminLoginVerified,
		"ComfyUI model setup result has an invalid preparation state")
}

func validateVaultInviteSetup(result SetupResult) error {
	if err := refuseSetup(result.Initialized || result.OnboardingComplete || (result.Preparation != VaultOwnerPreparationInvited && result.Preparation != VaultOwnerPreparationRegistered),
		"Vaultwarden invitation setup result has invalid personal-account state"); err != nil {
		return err
	}
	// Empty is accepted only when reading signed historical v1 receipts;
	// SaveSetupResult requires the field on every new Vault observation.
	return refuseSetup(result.EmailVerification != "" && result.EmailVerification != OwnerEmailVerificationPending && result.EmailVerification != OwnerEmailVerificationVerified,
		"Vaultwarden invitation setup result has invalid owner email verification state")
}
