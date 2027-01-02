package appsetup

// NativeActionDescription is the user-facing metadata for a native setup
// action. It is shared by status surfaces so they do not maintain their own
// application or credential lists.
type NativeActionDescription struct {
	Title                        string
	CredentialFields             []string
	CredentialsFile              string
	GuideURL                     string
	SupportsOnboardingCompletion bool
	// OwnerAccount says that CredentialsFile holds the Owner's own account in this
	// very application, which the Hub may show them. Without the word a file is
	// never offered: others hold a mailbox login, an API key's maker or a server.
	OwnerAccount bool
}

// NativeActionSupport is implemented by an executable runtime adapter setup
// transport. Catalog metadata alone never makes an action executable.
type NativeActionSupport interface {
	SupportsNativeAction(action string) bool
}

// DescribeNativeAction returns the bounded native setup contract only when
// the admitted runtime adapter owns an executable transport for the action.
func DescribeNativeAction(action string, support NativeActionSupport) (NativeActionDescription, bool) {
	if !SupportsNativeAction(action, support) {
		return NativeActionDescription{}, false
	}
	return NativeActionMetadata(action)
}

// NativeActionMetadata returns the provider-neutral description of a known
// setup action. Callers must use DescribeNativeAction before presenting or
// executing it for a selected runtime target.
func NativeActionMetadata(action string) (NativeActionDescription, bool) {
	switch action {
	case AudiobookshelfOwnerBootstrapAction:
		return NativeActionDescription{Title: "Audiobook owner and library setup", CredentialFields: []string{"username", "password"}, CredentialsFile: ".stackkit/setup/media-audiobooks-owner.json", GuideURL: "https://github.com/kombifyio/stackKits/blob/main/use-cases/media/agent/audiobook-library/SKILL.md"}, true
	case NavidromeOwnerBootstrapAction:
		return NativeActionDescription{Title: "Music owner and library setup", CredentialFields: []string{"username", "password"}, CredentialsFile: ".stackkit/setup/media-music-owner.json", GuideURL: "https://github.com/kombifyio/stackKits/blob/main/use-cases/media/agent/music-library/SKILL.md", OwnerAccount: true}, true
	case DokuWikiOwnerBootstrapAction:
		return NativeActionDescription{
			Title:                        "Wiki (DokuWiki) owner setup",
			CredentialFields:             []string{"username", "password", "email", "displayName"},
			CredentialsFile:              ".stackkit/setup/wiki-owner.json",
			GuideURL:                     "https://github.com/kombifyio/stackKits/blob/main/use-cases/wiki/agent/file-wiki/SKILL.md",
			SupportsOnboardingCompletion: false,
			OwnerAccount:                 true,
		}, true
	case AdguardHomePolicyAction:
		return NativeActionDescription{Title: "Selected-client DNS policy check", GuideURL: "https://github.com/kombifyio/stackKits/blob/main/use-cases/network/agent/dns-policy/SKILL.md"}, true
	case PiholeFilterListsAction:
		return NativeActionDescription{Title: "Pi-hole filter and DHCP policy check", GuideURL: "https://github.com/kombifyio/stackKits/blob/main/use-cases/network/agent/filter-lists/SKILL.md"}, true
	case NtfyLiveDeliveryAction:
		return NativeActionDescription{Title: "Live notification delivery check", GuideURL: "https://github.com/kombifyio/stackKits/blob/main/use-cases/automation-live/agent/ntfy-live/SKILL.md"}, true
	case WikiStarterSetupAction:
		return NativeActionDescription{Title: "Personal IT Wiki starter and reader check", GuideURL: "https://github.com/kombifyio/stackKits/blob/main/use-cases/wiki/agent/wiki-first/SKILL.md"}, true
	case GuacamoleOwnerLoginAction:
		return NativeActionDescription{Title: "Remote owner login", GuideURL: "https://github.com/kombifyio/stackKits/blob/main/use-cases/remote/agent/owner-setup/SKILL.md"}, true
	case PaperlessOwnerLoginAction:
		return NativeActionDescription{Title: "Paperless-ngx owner login", GuideURL: "https://github.com/kombifyio/stackKits/blob/main/use-cases/files/agent/paperless-setup/SKILL.md"}, true
	case PapraOwnerBootstrapAction:
		return NativeActionDescription{
			Title:                        "Documents (Papra) owner setup",
			CredentialFields:             []string{"email", "password", "displayName"},
			CredentialsFile:              ".stackkit/setup/documents-owner.json",
			GuideURL:                     "https://github.com/kombifyio/stackKits/blob/main/use-cases/files/agent/papra-archive/SKILL.md",
			SupportsOnboardingCompletion: false,
			OwnerAccount:                 true,
		}, true
	case NextcloudOwnerLoginAction:
		return NativeActionDescription{Title: "Nextcloud owner login", GuideURL: "https://github.com/kombifyio/stackKits/blob/main/use-cases/files/agent/nextcloud-office/SKILL.md"}, true
	case NextcloudEuroOfficeSetupAction:
		return NativeActionDescription{Title: "Nextcloud Euro-Office connector setup", GuideURL: "https://github.com/kombifyio/stackKits/blob/main/use-cases/files/agent/nextcloud-office/SKILL.md"}, true
	case GiteaOwnerLoginAction, ForgejoOwnerLoginAction:
		return NativeActionDescription{Title: "Dev owner login", GuideURL: "https://github.com/kombifyio/stackKits/blob/main/use-cases/dev/agent/owner-setup/SKILL.md"}, true
	case "jellyfin-owner-bootstrap":
		return NativeActionDescription{
			Title:                        "Media owner setup",
			CredentialFields:             []string{"username", "password"},
			CredentialsFile:              ".stackkit/setup/media-owner.json",
			GuideURL:                     "https://github.com/kombifyio/stackKits/blob/main/use-cases/media/agent/owner-setup/SKILL.md#jellyfin-administrator",
			SupportsOnboardingCompletion: true,
		}, true
	case EmbyOwnerBootstrapAction:
		// Emby's first-run wizard creates the administrator; StackKits only
		// verifies it and the owner-custodied libraries with explicit owner
		// credentials. Onboarding completion is the owner's own step.
		return NativeActionDescription{
			Title:                        "Media (Emby) owner setup",
			CredentialFields:             []string{"username", "password"},
			CredentialsFile:              ".stackkit/setup/media-owner.json",
			GuideURL:                     "https://github.com/kombifyio/stackKits/blob/main/use-cases/media/agent/emby-setup/SKILL.md#emby-administrator",
			SupportsOnboardingCompletion: false,
			OwnerAccount:                 true,
		}, true
	case "cloudreve-owner-bootstrap":
		return NativeActionDescription{
			Title:                        "Files owner setup",
			CredentialFields:             []string{"email", "password"},
			CredentialsFile:              ".stackkit/setup/files-owner.json",
			GuideURL:                     "https://github.com/kombifyio/stackKits/blob/main/use-cases/files/agent/owner-setup/SKILL.md#owner-setup",
			SupportsOnboardingCompletion: false,
			OwnerAccount:                 true,
		}, true
	case "immich-add-on-api-key":
		// The Immich owner credentials of the photos owner setup issue the key.
		return NativeActionDescription{
			Title:            "Immich add-on API key",
			CredentialFields: []string{"email", "password"},
			CredentialsFile:  ".stackkit/setup/owner.json",
			GuideURL:         "https://github.com/kombifyio/stackKits/blob/main/use-cases/photos/agent/family-vault/SKILL.md#owner-setup",
		}, true
	case "immich-owner-bootstrap":
		return NativeActionDescription{
			Title:                        "Photos owner setup",
			CredentialFields:             []string{"email", "password", "displayName"},
			CredentialsFile:              ".stackkit/setup/owner.json",
			GuideURL:                     "https://github.com/kombifyio/stackKits/blob/main/use-cases/photos/agent/family-vault/SKILL.md#owner-setup",
			SupportsOnboardingCompletion: true,
		}, true
	case "home-assistant-owner-bootstrap":
		return NativeActionDescription{
			Title:                        "Smart Home owner setup",
			CredentialFields:             []string{"username", "password", "displayName"},
			CredentialsFile:              ".stackkit/setup/home-assistant-owner.json",
			GuideURL:                     "https://github.com/kombifyio/stackKits/blob/main/use-cases/smart-home/agent/homelab-mcp/SKILL.md#owner-setup",
			SupportsOnboardingCompletion: true,
		}, true
	case OpenHABOwnerBootstrapAction:
		return NativeActionDescription{
			Title:                        "Smart Home (openHAB) owner setup",
			CredentialFields:             []string{"username", "password"},
			CredentialsFile:              ".stackkit/setup/openhab-owner.json",
			GuideURL:                     "https://github.com/kombifyio/stackKits/blob/main/use-cases/smart-home/agent/openhab-bindings/SKILL.md#first-owner-setup-and-verification",
			SupportsOnboardingCompletion: false,
			OwnerAccount:                 true,
		}, true
	case "pterodactyl-game-server-setup", "pelican-game-server-setup", "calagopus-game-server-setup":
		return NativeActionDescription{
			Title:                        "Game server setup",
			CredentialFields:             []string{"profile", "name", "acceptEula", "allowList"},
			CredentialsFile:              ".stackkit/setup/game.json",
			GuideURL:                     "https://github.com/kombifyio/stackKits/blob/main/use-cases/game/agent/game-server/SKILL.md#create-a-server",
			SupportsOnboardingCompletion: false,
		}, true
	case ComfyUIModelDownloadAction:
		// The owner chooses a preset and accepts its model license.
		return NativeActionDescription{
			Title:                        "Image and video model download",
			CredentialFields:             []string{"preset", "acceptLicense"},
			CredentialsFile:              ".stackkit/setup/ai-image-video.json",
			GuideURL:                     "https://github.com/kombifyio/stackKits/blob/main/use-cases/ai/agent/image-video/SKILL.md#download-a-model",
			SupportsOnboardingCompletion: false,
		}, true
	case OllamaModelsAction:
		// The owner lists, pulls (reviewed models only, after accepting the
		// license) or removes models in the node's Ollama.
		return NativeActionDescription{
			Title:                        "Model manager",
			CredentialFields:             []string{"operation", "model", "acceptLicense"},
			CredentialsFile:              ".stackkit/setup/ai-models.json",
			GuideURL:                     "https://github.com/kombifyio/stackKits/blob/main/docs/USE_CASE_PACKAGES.md#private-ai-model-manager",
			SupportsOnboardingCompletion: false,
		}, true
	case "roundcube-mailbox-login":
		return NativeActionDescription{
			Title:                        "Mailbox login check",
			CredentialFields:             []string{"imapHost", "imapPort", "imapSecurity", "smtpHost", "smtpPort", "smtpSecurity", "username", "password"},
			CredentialsFile:              ".stackkit/setup/mail.json",
			GuideURL:                     "https://github.com/kombifyio/stackKits/blob/main/use-cases/mail/agent/mail-client/SKILL.md#verify-the-mailbox",
			SupportsOnboardingCompletion: false,
		}, true
	case SnappyMailMailboxLoginAction:
		return NativeActionDescription{
			Title:                        "Mailbox login check (SnappyMail)",
			CredentialFields:             []string{"imapHost", "imapPort", "imapSecurity", "smtpHost", "smtpPort", "smtpSecurity", "email", "password"},
			CredentialsFile:              ".stackkit/setup/snappymail-mailbox.json",
			GuideURL:                     "https://github.com/kombifyio/stackKits/blob/main/use-cases/mail/agent/snappymail-webmail/SKILL.md#verify-the-mailbox",
			SupportsOnboardingCompletion: false,
		}, true
	case "stalwart-mail-domain-setup":
		return NativeActionDescription{
			Title:                        "Mail domain and first mailbox",
			CredentialFields:             []string{"domain", "localPart", "password", "requestCertificate"},
			CredentialsFile:              ".stackkit/setup/mail-server.json",
			GuideURL:                     "https://github.com/kombifyio/stackKits/blob/main/use-cases/mail/agent/mail-server/SKILL.md#set-up-the-mail-domain",
			SupportsOnboardingCompletion: false,
		}, true
	case "vault-owner-invite":
		return NativeActionDescription{
			Title:                        "Vault owner invitation",
			CredentialFields:             []string{"email", "smtpHost", "smtpPort", "smtpFrom", "smtpUser", "smtpPassword", "smtpTls"},
			CredentialsFile:              ".stackkit/setup/vault-owner.json",
			GuideURL:                     "https://github.com/kombifyio/stackKits/blob/main/use-cases/vault/agent/owner-setup/SKILL.md#owner-setup",
			SupportsOnboardingCompletion: false,
		}, true
	default:
		return NativeActionDescription{}, false
	}
}

// SupportsNativeAction reports executable adapter support, separately from
// CUE's declared application intent. Unsupported adapters never fall back.
func SupportsNativeAction(action string, support NativeActionSupport) bool {
	if support == nil || !support.SupportsNativeAction(action) {
		return false
	}
	_, known := NativeActionMetadata(action)
	return known
}
