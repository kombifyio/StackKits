package nativehost

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"hash/crc32"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"time"

	"github.com/kombifyio/stackkits/internal/architecturev2renderer"
	"github.com/kombifyio/stackkits/internal/confinedfs"
	"github.com/kombifyio/stackkits/internal/extensions/coolify"
	"github.com/kombifyio/stackkits/internal/localbackuppolicy"
	"github.com/kombifyio/stackkits/internal/localevidence"
	"github.com/kombifyio/stackkits/internal/localowner"
	"gopkg.in/yaml.v3"
)

const marketplaceDirectory = localbackuppolicy.MarketplaceRuntimeDirectory
const marketplaceProject = localbackuppolicy.MarketplaceComposeProject

// MarketplaceRevokedAccess reports access the Marketplace bootstrap revoked.
type MarketplaceRevokedAccess struct {
	RootTeamMembers int `json:"rootTeamMembers"`
	OIDCIdentities  int `json:"oidcIdentities"`
	// RootTeamInvitations counts pending team-0 invitations, which another
	// account could accept after the Apply to regain root-team access.
	RootTeamInvitations int `json:"rootTeamInvitations"`
}

type MarketplaceObservation struct {
	Status              string                     `json:"status"`
	RootAdmin           bool                       `json:"rootAdmin"`
	RegistrationClosed  bool                       `json:"registrationClosed"`
	AutoUpdateDisabled  bool                       `json:"autoUpdateDisabled"`
	PocketIDClientID    string                     `json:"pocketIdClientId"`
	ServerID            string                     `json:"serverId"`
	Proxy               string                     `json:"proxy"`
	APIPrivate          bool                       `json:"apiPrivate"`
	Image               string                     `json:"image"`
	UIProtected         bool                       `json:"uiProtected"`
	TrustMode           string                     `json:"trustMode,omitempty"`
	HostIsolated        bool                       `json:"hostIsolated"`
	PrivateListenerAddr string                     `json:"privateListenerAddr,omitempty"`
	OwnHostSSH          bool                       `json:"ownHostSSH"`
	SSH                 *marketplaceSSHObservation `json:"ssh,omitempty"`
	// APITokenAbilities and APITokenTeamWide are the read-back grant of the
	// node's Coolify API token; APITokenRolled reports a roll on this Apply.
	APITokenAbilities []string `json:"apiTokenAbilities"`
	APITokenTeamWide  bool     `json:"apiTokenTeamWide"`
	APITokenRolled    bool     `json:"apiTokenRolled"`
	// Dedicated kombify-agent-apps project and least-privilege agent token
	// read-back (ADR-0054 §3: read, write, deploy only; never read:sensitive or delete).
	AgentProjectUUID     string   `json:"agentProjectUuid,omitempty"`
	AgentProjectName     string   `json:"agentProjectName,omitempty"`
	AgentEnvironmentName string   `json:"agentEnvironmentName,omitempty"`
	AgentTokenAbilities  []string `json:"agentTokenAbilities,omitempty"`
	AgentTokenRolled     bool     `json:"agentTokenRolled,omitempty"`
	// RevokedForeignAccess counts root-team memberships and OIDC identities of
	// other accounts that the bootstrap revoked on this Apply.
	RevokedForeignAccess *MarketplaceRevokedAccess `json:"revokedForeignAccess,omitempty"`
}

type MarketplaceOperations interface {
	ApplyMarketplace(context.Context, architecturev2renderer.MarketplaceCoolifyDocument) (MarketplaceObservation, error)
}

// MarketplaceUpgradeAuthority is supplied by the installed lifecycle owner.
// It must verify the signed target-Apply join and prior executor checkpoint.
type MarketplaceUpgradeAuthority func(context.Context, architecturev2renderer.MarketplaceCoolifyDocument) error

type osMarketplaceOperations struct {
	workspace string
	upgrade   MarketplaceUpgradeAuthority
}
type marketplaceCustody struct {
	Version          string `json:"version"`
	OwnerRef         string `json:"ownerRef"`
	SiteRef          string `json:"siteRef"`
	NodeRef          string `json:"nodeRef"`
	Domain           string `json:"domain"`
	AppID            string `json:"appId"`
	AppKey           string `json:"appKey"`
	AdminPassword    string `json:"adminPassword"`
	DatabasePassword string `json:"databasePassword"`
	RedisPassword    string `json:"redisPassword"`
	PusherKey        string `json:"pusherKey"`
	PusherSecret     string `json:"pusherSecret"`
	APIToken         string `json:"apiToken,omitempty"`
	// PendingAPIToken is the replacement secret of an API token roll that has
	// not been confirmed by the bootstrap yet.
	PendingAPIToken      string            `json:"pendingApiToken,omitempty"`
	AgentProjectUUID     string            `json:"agentProjectUuid,omitempty"`
	AgentEnvironmentName string            `json:"agentEnvironmentName,omitempty"`
	AgentAPIToken        string            `json:"agentApiToken,omitempty"`
	PendingAgentAPIToken string            `json:"pendingAgentApiToken,omitempty"`
	TrustMode            string            `json:"trustMode,omitempty"`
	PrivateListenerAddr  string            `json:"privateListenerAddr,omitempty"`
	ServerID             string            `json:"serverId,omitempty"`
	CuratedProjects      map[string]string `json:"curatedProjects,omitempty"`
}

func NewOSMarketplaceOperations(workspace string, upgrade ...MarketplaceUpgradeAuthority) (MarketplaceOperations, error) {
	if len(upgrade) > 1 {
		return nil, errors.New("Marketplace requires one installed upgrade authority")
	}
	absolute, err := filepath.Abs(workspace)
	if err != nil || strings.TrimSpace(workspace) == "" {
		return nil, errors.New("Marketplace requires its owner workspace")
	}
	root, err := confinedfs.Open(absolute)
	if err != nil {
		return nil, err
	}
	root.Close()
	operations := &osMarketplaceOperations{workspace: absolute}
	if len(upgrade) == 1 {
		operations.upgrade = upgrade[0]
	}
	return operations, nil
}

func (o *osMarketplaceOperations) ApplyMarketplace(ctx context.Context, d architecturev2renderer.MarketplaceCoolifyDocument) (MarketplaceObservation, error) {
	if ctx == nil || o == nil {
		return MarketplaceObservation{}, errors.New("Marketplace requires its node operations owner")
	}
	if err := architecturev2renderer.ValidateMarketplaceCoolifyDocument(d); err != nil {
		return MarketplaceObservation{}, err
	}
	posture, err := ResolveMarketplaceTrustBoundary(d)
	if err != nil {
		return MarketplaceObservation{}, err
	}
	owner, err := localevidence.LoadOwnerCustody(o.workspace)
	if err != nil {
		return MarketplaceObservation{}, err
	}
	if owner.Binding.SiteRef != d.SiteRef || owner.Binding.NodeRef != d.NodeRef {
		return MarketplaceObservation{}, errors.New("Marketplace names another owner node")
	}
	if runtime.GOOS != "linux" || os.Geteuid() != 0 {
		return MarketplaceObservation{}, errors.New("Marketplace installation runs on its own Linux node as the installed lifecycle owner")
	}
	if err := requireMarketplaceKitContext(o.workspace, d); err != nil {
		return MarketplaceObservation{}, err
	}
	if err := requireMarketplaceReleaseTransition(o.workspace, d); err != nil {
		return MarketplaceObservation{}, err
	}
	if localevidence.IsPlaceholderOwnerEmail(owner.PocketID.Email) {
		return MarketplaceObservation{}, errors.New("Marketplace requires established Kit custody and the root owner's email")
	}
	scrubberBinary, err := marketplaceCookieScrubberBinary()
	if err != nil {
		return MarketplaceObservation{}, fmt.Errorf("Marketplace needs stackkit-server for the cookie scrubber: %w", err)
	}
	root, err := confinedfs.Open(o.workspace)
	if err != nil {
		return MarketplaceObservation{}, err
	}
	defer root.Close()
	tx, err := root.BeginTransaction()
	if err != nil {
		return MarketplaceObservation{}, err
	}
	defer tx.Close()
	lock, err := tx.TryAcquireOutputLock(marketplaceDirectory)
	if err != nil {
		return MarketplaceObservation{}, err
	}
	defer lock.Release()
	if err := tx.MkdirAll(marketplaceDirectory, 0700); err != nil {
		return MarketplaceObservation{}, err
	}
	view, err := root.View(marketplaceDirectory)
	if err != nil {
		return MarketplaceObservation{}, err
	}
	state, err := o.loadMarketplaceCustody(ctx, view, owner.OwnerRef, d)
	if err != nil {
		return MarketplaceObservation{}, err
	}
	if err := ValidateMarketplaceTrustTransition(state.TrustMode, state.PrivateListenerAddr, state.ServerID != "" || state.APIToken != "", posture); err != nil {
		return MarketplaceObservation{}, err
	}
	service, err := localowner.NewService(o.workspace)
	if err != nil {
		return MarketplaceObservation{}, err
	}
	// The root admin is linked to the owner's exact signed Pocket ID subject,
	// never by email, so Coolify needs no email_verified claim to sign in.
	ownerBinding, err := service.Verify(ctx)
	if err != nil || ownerBinding.OwnerRef != owner.OwnerRef || ownerBinding.PocketIDEmail != owner.PocketID.Email || ownerBinding.PocketIDSubject == "" {
		return MarketplaceObservation{}, errors.New("Marketplace requires the signed Pocket ID owner binding")
	}
	client, err := service.EnsureApplicationOIDCClient(ctx, localowner.ApplicationOIDCClientRequest{
		RequiredPrivilege: "admin", ClientID: localowner.ApplicationOIDCClientID("marketplace"), Name: "Marketplace",
		CallbackURL: "https://" + d.Host() + "/auth/oidc/callback", SecretRef: localowner.ApplicationOIDCClientSecretRef("marketplace"),
	})
	if err != nil {
		return MarketplaceObservation{}, err
	}
	secret, err := localevidence.ResolveLocalSecretMaterial(o.workspace, localowner.ApplicationOIDCClientSecretRef("marketplace"))
	if err != nil {
		return MarketplaceObservation{}, err
	}
	defer clear(secret)
	if err := o.prepareMarketplace(view, state, owner.PocketID.Email, client.Issuer, d, posture, scrubberBinary); err != nil {
		return MarketplaceObservation{}, err
	}
	directory := filepath.Join(o.workspace, filepath.FromSlash(marketplaceDirectory))
	if _, err := o.compose(ctx, directory, nil, "run", "--rm", "--no-deps", "--user", "0", "--entrypoint", "/bin/sh", "coolify", "-ec",
		"for path in ssh applications databases services backups images; do mkdir -p /var/www/html/storage/app/$path; chown -R 9999:9999 /var/www/html/storage/app/$path; done"); err != nil {
		return MarketplaceObservation{}, fmt.Errorf("initialize Marketplace storage: %w", err)
	}
	if _, err := o.compose(ctx, directory, nil, "up", "-d", "--wait", "--wait-timeout", "240", "postgres", "redis"); err != nil {
		return MarketplaceObservation{}, fmt.Errorf("start Marketplace dependencies: %w", err)
	}
	args := []string{"up", "-d", "--wait", "--wait-timeout", "240"}
	browserCAReload := false
	if d.KitRef == "basement-kit" {
		_, _, browserCAReload, err = localevidence.BasementBrowserCAMigrationChain(o.workspace)
		if err != nil {
			return MarketplaceObservation{}, err
		}
	}
	if state.ServerID == "" || browserCAReload {
		args = append(args, "--force-recreate")
	}
	args = append(args, "coolify", "coolify-cookie-scrubber")
	if _, err := o.compose(ctx, directory, nil, args...); err != nil {
		return MarketplaceObservation{}, fmt.Errorf("start Marketplace application: %w", err)
	}
	endpoint, err := o.endpoint(ctx, directory)
	if err != nil {
		return MarketplaceObservation{}, err
	}
	if err := waitMarketplaceHTTP(ctx, endpoint); err != nil {
		return MarketplaceObservation{}, err
	}
	// A held token whose grant differs from the current least-privilege grant
	// is rolled, never reissued. The replacement secret is saved before the
	// bootstrap runs, so an interrupted roll is resumed with the same secret.
	custodyChanged := false
	if state.APIToken != "" && state.PendingAPIToken == "" {
		if state.PendingAPIToken, err = marketplaceRollCandidate(state.APIToken); err != nil {
			return MarketplaceObservation{}, err
		}
		custodyChanged = true
	}
	if state.AgentAPIToken != "" && state.PendingAgentAPIToken == "" {
		if state.PendingAgentAPIToken, err = marketplaceRollCandidate(state.AgentAPIToken); err != nil {
			return MarketplaceObservation{}, err
		}
		custodyChanged = true
	}
	if custodyChanged {
		if err := saveMarketplaceCustody(view, state); err != nil {
			return MarketplaceObservation{}, err
		}
	}
	input, _ := json.Marshal(map[string]string{
		"ownerEmail":         owner.PocketID.Email,
		"ownerSubject":       ownerBinding.PocketIDSubject,
		"clientId":           client.ClientID,
		"clientSecret":       string(secret),
		"issuer":             client.Issuer,
		"origin":             "https://" + d.Host(),
		"existingToken":      state.APIToken,
		"rollToken":          state.PendingAPIToken,
		"agentProjectName":   marketplaceAgentProjectName,
		"existingAgentToken": state.AgentAPIToken,
		"rollAgentToken":     state.PendingAgentAPIToken,
	})
	defer clear(input)
	raw, err := o.compose(ctx, directory, input, "exec", "-T", "coolify", "php", "-r", strings.TrimPrefix(marketplaceBootstrapPHP, "<?php\n"))
	if err != nil {
		return MarketplaceObservation{}, fmt.Errorf("configure Marketplace: %w", err)
	}
	defer clear(raw)
	var result struct {
		Observation MarketplaceObservation `json:"observation"`
		Token       string                 `json:"token"`
		AgentToken  string                 `json:"agentToken"`
	}
	if json.Unmarshal(raw, &result) != nil || !result.Observation.RootAdmin || !result.Observation.RegistrationClosed || !result.Observation.AutoUpdateDisabled ||
		result.Observation.Proxy != "NONE" || result.Observation.ServerID == "" || result.Token == "" ||
		!slices.Equal(result.Observation.APITokenAbilities, marketplaceAPITokenAbilities) || !result.Observation.APITokenTeamWide ||
		result.Observation.AgentProjectName != marketplaceAgentProjectName || result.Observation.AgentProjectUUID == "" ||
		result.Observation.AgentEnvironmentName != marketplaceAgentEnvironmentName || result.AgentToken == "" ||
		!slices.Equal(result.Observation.AgentTokenAbilities, marketplaceAgentTokenAbilities) {
		return MarketplaceObservation{}, errors.New("Marketplace admin bootstrap failed closed; its private installation is retained for repair")
	}
	if state.ServerID != "" && state.ServerID != result.Observation.ServerID {
		return MarketplaceObservation{}, errors.New("Marketplace server identity changed; preserve its node custody")
	}
	if state.APIToken != "" && result.Token != state.APIToken && result.Token != state.PendingAPIToken {
		return MarketplaceObservation{}, errors.New("Marketplace API token changed outside its roll; preserve its node custody")
	}
	if state.AgentProjectUUID != "" && state.AgentProjectUUID != result.Observation.AgentProjectUUID {
		return MarketplaceObservation{}, errors.New("Marketplace agent project identity changed; preserve its node custody")
	}
	if state.AgentAPIToken != "" && result.AgentToken != state.AgentAPIToken && result.AgentToken != state.PendingAgentAPIToken {
		return MarketplaceObservation{}, errors.New("Marketplace agent API token changed outside its roll; preserve its node custody")
	}
	state.APIToken, state.PendingAPIToken, state.ServerID = result.Token, "", result.Observation.ServerID
	state.AgentProjectUUID, state.AgentEnvironmentName = result.Observation.AgentProjectUUID, result.Observation.AgentEnvironmentName
	state.AgentAPIToken, state.PendingAgentAPIToken = result.AgentToken, ""
	state.TrustMode, state.PrivateListenerAddr = string(posture.Mode), posture.PrivateListenerAddr
	if err := saveMarketplaceCustody(view, state); err != nil {
		return MarketplaceObservation{}, err
	}
	// kombify-StackKits-ytlt: the steps after the admin bootstrap race the
	// freshly started application (its queue workers, the Kit router's label
	// discovery, sshd). Each retries within its own bound and a failure names
	// its step, so a window receipt shows which readiness was missing.
	if err := retryMarketplaceStep(ctx, "api-readback", 90*time.Second, 3*time.Second, func(ctx context.Context) error {
		return verifyMarketplaceAPI(ctx, endpoint, state.APIToken)
	}); err != nil {
		return MarketplaceObservation{}, err
	}
	for _, image := range d.Components {
		if err := retryMarketplaceStep(ctx, "image-pin", 30*time.Second, 2*time.Second, func(ctx context.Context) error {
			return o.verifyMarketplaceImagePin(ctx, directory, image)
		}); err != nil {
			return MarketplaceObservation{}, err
		}
	}
	if !posture.HostIsolated && d.Route.ID != "" {
		if err := retryMarketplaceStep(ctx, "private-ui", 90*time.Second, 2*time.Second, func(ctx context.Context) error {
			return o.verifyPrivateUI(ctx, d)
		}); err != nil {
			return MarketplaceObservation{}, err
		}
		result.Observation.UIProtected = true
	}
	result.Observation.TrustMode = string(posture.Mode)
	result.Observation.HostIsolated = posture.HostIsolated
	result.Observation.PrivateListenerAddr = posture.PrivateListenerAddr
	if posture.CoreHostSSHAllowed {
		sshObservation, err := o.ensureMarketplaceSSH(ctx, view, state)
		if err != nil {
			return MarketplaceObservation{}, marketplaceStepFailed("own-host-ssh", err)
		}
		result.Observation.OwnHostSSH = sshObservation.OwnHostAuthenticated && sshObservation.OutsidePolicyPreserved
		result.Observation.SSH = &sshObservation
	} else {
		// ADR-0054 §3 isolated-extension-vm: ZERO Core-host SSH binding.
		result.Observation.OwnHostSSH = false
		result.Observation.SSH = nil
	}
	result.Observation.Status = "ready"
	result.Observation.APIPrivate = true
	result.Observation.PocketIDClientID = client.ClientID
	for _, image := range d.Components {
		if image.ID == "coolify" {
			result.Observation.Image = image.ImageRef + "@" + image.ImageDigest
		}
	}
	return result.Observation, nil
}

// verifyMarketplaceImagePin reads one component's running container back and
// compares its image with the selected pin. It only reads, so the post-start
// readiness retry may repeat it while a recreated container settles.
func (o *osMarketplaceOperations) verifyMarketplaceImagePin(ctx context.Context, directory string, image architecturev2renderer.MarketplaceComponentImage) error {
	raw, err := o.compose(ctx, directory, nil, "ps", "--quiet", image.ID)
	if err != nil {
		return err
	}
	id := strings.TrimSpace(string(raw))
	if len(id) != 64 {
		return errors.New("Marketplace component has no single running identity")
	}
	actual, err := o.run(ctx, []string{"inspect", "--format", "{{.Config.Image}}", id}, nil, directory)
	if err != nil || strings.TrimSpace(string(actual)) != image.ImageRef+"@"+image.ImageDigest {
		return errors.New("Marketplace running image differs from its selected pin")
	}
	return nil
}

func (o *osMarketplaceOperations) loadMarketplaceCustody(ctx context.Context, view confinedfs.View, owner string, d architecturev2renderer.MarketplaceCoolifyDocument) (marketplaceCustody, error) {
	var state marketplaceCustody
	file, err := view.Open("custody.json")
	if err == nil {
		defer file.Close()
		info, err := file.Stat()
		if err != nil || info.Mode().Perm()&0077 != 0 {
			return state, errors.New("Marketplace custody must remain private")
		}
		raw, err := io.ReadAll(io.LimitReader(file, 65537))
		defer clear(raw)
		if err != nil || len(raw) > 65536 || json.Unmarshal(raw, &state) != nil || state.Version != "stackkit.marketplace-custody/v1" || state.OwnerRef != owner || state.SiteRef != d.SiteRef || state.NodeRef != d.NodeRef || state.Domain != d.DomainBase {
			return state, errors.New("Marketplace private custody differs from the selected node")
		}
		for _, value := range []string{state.AppID, state.AppKey, state.AdminPassword, state.DatabasePassword, state.RedisPassword, state.PusherKey, state.PusherSecret} {
			if value == "" || strings.ContainsAny(value, "\r\n\x00") {
				return state, errors.New("Marketplace private bootstrap material is incomplete; preserve custody and repair it before applying")
			}
		}
		if (state.APIToken == "") != (state.ServerID == "") || (state.PendingAPIToken != "" && state.APIToken == "") || (state.PendingAgentAPIToken != "" && state.AgentAPIToken == "") || ((state.AgentAPIToken != "") != (state.AgentProjectUUID != "")) {
			return state, errors.New("Marketplace API token and server custody are inconsistent")
		}
		composeFile, err := view.Open("compose.yaml")
		// New custody is saved before its first recipe. An Apply interrupted
		// between the two started nothing from it and holds no API token, so
		// the same custody resumes and Apply writes its recipe. Containers
		// prove a recipe existed; then its loss needs repair, not a rewrite.
		if errors.Is(err, os.ErrNotExist) && state.APIToken == "" {
			raw, psErr := o.run(ctx, []string{"ps", "--all", "--filter", "label=com.docker.compose.project=" + marketplaceProject, "--quiet"}, nil, o.workspace)
			if psErr != nil {
				return state, psErr
			}
			if strings.TrimSpace(string(raw)) != "" {
				return state, errors.New("Marketplace custody has no installation recipe but has containers; repair it before applying")
			}
			return state, nil
		}
		if err != nil {
			return state, errors.New("Marketplace custody has no existing installation recipe")
		}
		defer composeFile.Close()
		var recipe struct {
			Services map[string]struct {
				Image string `yaml:"image"`
			} `yaml:"services"`
		}
		rawRecipe, err := io.ReadAll(io.LimitReader(composeFile, 131073))
		if err != nil || len(rawRecipe) > 131072 || yaml.Unmarshal(rawRecipe, &recipe) != nil {
			return state, errors.New("Marketplace installation recipe is invalid")
		}
		for _, c := range d.Components {
			if recipe.Services[c.ID].Image != c.ImageRef+"@"+c.ImageDigest {
				// A scoped Coolify release change (use-cases upgrade
				// marketplace) is admitted by its owner-signed checkpoint.
				if admitted, err := admitMarketplaceReleaseImage(o.workspace, d); admitted || err != nil {
					if err != nil {
						return state, fmt.Errorf("Marketplace release change: %w", err)
					}
					// The release record admits only the Coolify image; its
					// database and cache stay on the installed recipe.
					for _, other := range d.Components {
						if other.ID != "coolify" && recipe.Services[other.ID].Image != other.ImageRef+"@"+other.ImageDigest {
							return state, fmt.Errorf("Marketplace release change admits only the Coolify image; %s differs from the installed recipe", other.ID)
						}
					}
					break
				}
				if o.upgrade == nil {
					return state, errors.New("Marketplace image changes require its explicit checkpointed upgrade")
				}
				if err := o.upgrade(ctx, d); err != nil {
					return state, fmt.Errorf("Marketplace checkpointed upgrade: %w", err)
				}
				break
			}
		}
		return state, nil
	}
	if !errors.Is(err, os.ErrNotExist) {
		return state, err
	}
	raw, err := o.run(ctx, []string{"ps", "--all", "--filter", "label=com.docker.compose.project=" + marketplaceProject, "--quiet"}, nil, o.workspace)
	if err != nil {
		return state, err
	}
	if strings.TrimSpace(string(raw)) != "" {
		return state, errors.New("Marketplace refuses to adopt an installation without its node custody")
	}
	state = marketplaceCustody{Version: "stackkit.marketplace-custody/v1", OwnerRef: owner, SiteRef: d.SiteRef, NodeRef: d.NodeRef, Domain: d.DomainBase}
	for _, p := range []*string{&state.AppID, &state.AdminPassword, &state.DatabasePassword, &state.RedisPassword, &state.PusherKey, &state.PusherSecret} {
		b := make([]byte, 32)
		if _, err := rand.Read(b); err != nil {
			return state, err
		}
		*p = hex.EncodeToString(b)
	}
	state.AdminPassword += "!aA7"
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return state, err
	}
	state.AppKey = "base64:" + base64.StdEncoding.EncodeToString(b)
	return state, saveMarketplaceCustody(view, state)
}

func saveMarketplaceCustody(view confinedfs.View, state marketplaceCustody) error {
	raw, err := json.Marshal(state)
	if err != nil {
		return err
	}
	defer clear(raw)
	_, err = view.WriteAtomic0600("custody.json", raw)
	return err
}

func (o *osMarketplaceOperations) prepareMarketplace(view confinedfs.View, s marketplaceCustody, email, issuer string, d architecturev2renderer.MarketplaceCoolifyDocument, posture coolify.TrustPosture, scrubberBinary string) error {
	var coreNetwork string
	if !posture.HostIsolated {
		var err error
		_, coreNetwork, err = marketplaceCoreRuntime(d)
		if err != nil {
			return err
		}
	}
	extraHosts, err := marketplaceIssuerHosts(d, issuer)
	if err != nil {
		return err
	}
	env := map[string]string{"APP_ID": s.AppID, "APP_NAME": "Marketplace", "APP_ENV": "production", "APP_KEY": s.AppKey, "APP_URL": "https://" + d.Host(), "DB_HOST": "postgres", "DB_PORT": "5432", "DB_DATABASE": "coolify", "DB_USERNAME": "coolify", "DB_PASSWORD": s.DatabasePassword, "REDIS_HOST": "redis", "REDIS_PASSWORD": s.RedisPassword, "PUSHER_APP_ID": s.AppID, "PUSHER_APP_KEY": s.PusherKey, "PUSHER_APP_SECRET": s.PusherSecret, "ROOT_USERNAME": "StackKits Owner", "ROOT_USER_EMAIL": email, "ROOT_USER_PASSWORD": s.AdminPassword, "AUTOUPDATE": "false", "SSL_CERT_FILE": "/etc/ssl/certs/stackkit-ca-bundle.crt", "CURL_CA_BUNDLE": "/etc/ssl/certs/stackkit-ca-bundle.crt"}
	var lines strings.Builder
	for k, v := range env {
		if strings.ContainsAny(v, "\r\n\x00' ") {
			v = "'" + strings.ReplaceAll(v, "'", "'\\''") + "'"
		}
		fmt.Fprintf(&lines, "%s=%s\n", k, v)
	}
	if _, err := view.WriteAtomic0600("coolify.env", []byte(lines.String())); err != nil {
		return err
	}
	caBundle, err := homeIdentityCABundle(o.workspace)
	if err != nil {
		return err
	}
	if _, err := view.WriteAtomic0600("ca-bundle.crt", caBundle); err != nil {
		return err
	}
	// PHP's cURL extension uses curl.cainfo rather than the curl CLI's
	// CURL_CA_BUNDLE environment variable. Both PHP transports consume the
	// same custody-authenticated bundle without relaxing peer verification.
	if _, err := view.WriteAtomic0600("php-trust.ini", []byte("curl.cainfo = \"/etc/ssl/certs/stackkit-ca-bundle.crt\"\nopenssl.cafile = \"/etc/ssl/certs/stackkit-ca-bundle.crt\"\n")); err != nil {
		return err
	}
	// Upstream PHP runs as 9999. Its read-only private mounts must be readable
	// by that principal without making credentials readable by other users.
	for _, name := range []string{"coolify.env", "ca-bundle.crt", "php-trust.ini"} {
		file, err := view.Open(name)
		if err != nil {
			return err
		}
		err = file.Chown(9999, 9999)
		file.Close()
		if err != nil {
			return err
		}
	}
	raw, err := BuildMarketplaceComposeDocument(MarketplaceComposeRenderInput{
		OwnerRef:         s.OwnerRef,
		NodeRef:          s.NodeRef,
		DatabasePassword: s.DatabasePassword,
		RedisPassword:    s.RedisPassword,
		CoreNetwork:      coreNetwork,
		ExtraHosts:       extraHosts,
		ScrubberBinary:   scrubberBinary,
		Document:         d,
		Posture:          posture,
	})
	if err != nil {
		return err
	}
	defer clear(raw)
	_, err = view.WriteAtomic0600("compose.yaml", raw)
	return err
}

func marketplaceCookieScrubberBinary() (string, error) {
	binary, err := releaseStackKitServerBinary()
	if err != nil {
		return "", err
	}
	abs, err := filepath.Abs(binary)
	if err != nil {
		return "", err
	}
	// Ensure the read-only binary mount never sits inside a .stackkit custody path.
	if strings.Contains(filepath.ToSlash(abs), "/.stackkit/") {
		stageDir := "/run/stackkit-cookie-scrubber"
		if mkErr := os.MkdirAll(stageDir, 0o755); mkErr != nil {
			return "", mkErr
		}
		target := filepath.Join(stageDir, "stackkit-server")
		if _, _, stageErr := stageStackKitServerBinary(abs, target); stageErr != nil {
			return "", stageErr
		}
		return target, nil
	}
	return abs, nil
}

// marketplaceIssuerHosts keeps the canonical Pocket ID issuer reachable from
// Coolify for its OIDC discovery. Basement publishes its router on the node,
// so the issuer host resolves to the host gateway exactly as for the other
// home applications. Cloud resolves the issuer through the router alias on
// its core network, which a host-gateway entry would shadow.
func marketplaceIssuerHosts(d architecturev2renderer.MarketplaceCoolifyDocument, issuer string) ([]string, error) {
	hosts := []string{"host.docker.internal:host-gateway"}
	if d.KitRef != "basement-kit" || d.IsIsolatedExtensionVM() {
		return hosts, nil
	}
	parsed, err := url.Parse(issuer)
	if err != nil || parsed.Scheme != "https" || parsed.Hostname() == "" || parsed.Port() != "" || net.ParseIP(parsed.Hostname()) != nil {
		return nil, errors.New("Marketplace requires the canonical HTTPS Pocket ID issuer host")
	}
	return append(hosts, parsed.Hostname()+":host-gateway"), nil
}

func (o *osMarketplaceOperations) run(ctx context.Context, args []string, input []byte, directory string) ([]byte, error) {
	cmd := exec.CommandContext(ctx, "docker", append([]string{"--host", "unix:///var/run/docker.sock"}, args...)...)
	cmd.Dir = directory
	cmd.Stdin = bytes.NewReader(input)
	for _, entry := range os.Environ() {
		if !strings.HasPrefix(entry, "DOCKER_") {
			cmd.Env = append(cmd.Env, entry)
		}
	}
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		detail := ""
		if start := strings.Index(stderr.String(), "Marketplace bootstrap postcondition failed:"); start >= 0 {
			detail = "; " + strings.Split(strings.TrimSpace(stderr.String()[start:]), "\n")[0]
		}
		return nil, fmt.Errorf("Marketplace Docker operation failed (%s)%s: %w", args[0], detail, err)
	}
	if stdout.Len() > 2<<20 {
		return nil, errors.New("Marketplace Docker output exceeds its bound")
	}
	return stdout.Bytes(), nil
}
func (o *osMarketplaceOperations) compose(ctx context.Context, directory string, input []byte, args ...string) ([]byte, error) {
	return o.run(ctx, append([]string{"compose", "--project-name", marketplaceProject, "--file", filepath.Join(directory, "compose.yaml")}, args...), input, directory)
}
func (o *osMarketplaceOperations) endpoint(ctx context.Context, directory string) (string, error) {
	raw, err := o.compose(ctx, directory, nil, "port", "coolify", "8080")
	if err != nil {
		return "", err
	}
	address := strings.TrimSpace(string(raw))
	if !strings.HasPrefix(address, "127.0.0.1:") {
		return "", errors.New("Marketplace API must remain loopback-only")
	}
	return "http://" + address, nil
}

// marketplaceAPITokenAbilities is the least-privilege grant of the node's
// Coolify API token, in Coolify's stored order: it creates and changes the
// curated projects and services, deploys them and, since Coolify 4.6, needs
// its own delete ability to remove them. It never holds root or the separate
// read:sensitive/write:sensitive abilities. The token covers the root team:
// at Coolify 4.7 creating a project, and controlling the owner's store apps
// across projects, need a team-wide token, so it carries no project scope.
var marketplaceAPITokenAbilities = []string{"read", "write", "deploy", "delete"}

// marketplaceAgentProjectName and marketplaceAgentTokenAbilities implement the
// ADR-0054 §3 Layer-3 agent boundary: one dedicated Coolify project and one
// separate Sanctum token holding ONLY read, write and deploy (never delete or
// read:sensitive).
const (
	marketplaceAgentProjectName     = "kombify-agent-apps"
	marketplaceAgentEnvironmentName = "production"
)

var marketplaceAgentTokenAbilities = []string{"read", "write", "deploy"}

// marketplaceRollCandidate is the replacement plain-text token of a roll.
// Rolling keeps the Sanctum row, so the candidate keeps the held token's ID
// and only replaces its secret, in Coolify's own secret shape.
func marketplaceRollCandidate(held string) (string, error) {
	id, _, ok := strings.Cut(held, "|")
	if !ok || id == "" || strings.Trim(id, "0123456789") != "" {
		return "", errors.New("Marketplace API token custody is not a Coolify token")
	}
	entropy := make([]byte, 20)
	if _, err := rand.Read(entropy); err != nil {
		return "", err
	}
	secret := hex.EncodeToString(entropy)
	return fmt.Sprintf("%s|%s%08x", id, secret, crc32.ChecksumIEEE([]byte(secret))), nil
}

// marketplaceStepFailed names the Marketplace step behind a failure.
func marketplaceStepFailed(step string, err error) error {
	return fmt.Errorf("Marketplace step %s failed: %w", step, err)
}

// retryMarketplaceStep repeats one read-only readiness check until it passes
// or its bound expires. The interval keeps a failing API token below Coolify's
// 30 failed requests per minute.
func retryMarketplaceStep(ctx context.Context, step string, bound, interval time.Duration, check func(context.Context) error) error {
	deadline := time.NewTimer(bound)
	defer deadline.Stop()
	for {
		err := check(ctx)
		if err == nil {
			return nil
		}
		select {
		case <-ctx.Done():
			return marketplaceStepFailed(step, errors.Join(err, ctx.Err()))
		case <-deadline.C:
			return marketplaceStepFailed(step, err)
		case <-time.After(interval):
		}
	}
}

func waitMarketplaceHTTP(ctx context.Context, endpoint string) error {
	return waitPlatformHTTP(ctx, endpoint, "/api/health", "Marketplace")
}

// waitPlatformHTTP waits until a Layer-2 platform's private loopback API
// answers its health path.
func waitPlatformHTTP(ctx context.Context, endpoint, path, label string) error {
	client := &http.Client{Timeout: 5 * time.Second, Transport: &http.Transport{Proxy: nil}}
	deadline := time.NewTimer(90 * time.Second)
	defer deadline.Stop()
	for {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint+path, nil)
		if err != nil {
			return err
		}
		reply, err := client.Do(req)
		if err == nil {
			reply.Body.Close()
			if reply.StatusCode == 200 {
				return nil
			}
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-deadline.C:
			return errors.New(label + " private API did not become healthy")
		case <-time.After(time.Second):
		}
	}
}
func verifyMarketplaceAPI(ctx context.Context, endpoint, token string) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint+"/api/v1/projects", nil)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+token)
	client := &http.Client{Timeout: 15 * time.Second, Transport: &http.Transport{Proxy: nil}, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	reply, err := client.Do(req)
	if err != nil {
		return errors.New("Marketplace authenticated API readback failed")
	}
	defer reply.Body.Close()
	if reply.StatusCode != 200 {
		return errors.New("Marketplace API token did not authorize project readback")
	}
	return nil
}

func (o *osMarketplaceOperations) verifyPrivateUI(ctx context.Context, d architecturev2renderer.MarketplaceCoolifyDocument) error {
	coreProject, coreNetwork, err := marketplaceCoreRuntime(d)
	if err != nil {
		return err
	}
	return verifyKitRouterDeniesAnonymous(ctx, o.workspace, "Marketplace", coreProject, coreNetwork, d.Route.Host, func(ctx context.Context, args []string) ([]byte, error) {
		return o.run(ctx, args, nil, o.workspace)
	})
}

// marketplaceBootstrapPHP binds Coolify sign-in to the node's own Pocket ID.
// Its accounts are owner-provisioned and passkey-bound, and email
// verification there is an optional SMTP flow, so Coolify must not demand an
// email_verified claim the owner's account does not carry by default. The root
// admin is pre-linked to the owner's signed subject, so no account is ever
// linked by email alone (Coolify keeps that guard for existing accounts).
// OIDC registration and root-team auto-join stay off: any other Pocket ID
// user admitted by the client would otherwise become a root-team member able
// to deploy to server 0, which is root on the node.
const marketplaceBootstrapPHP = `<?php
require '/var/www/html/vendor/autoload.php';
$app=require '/var/www/html/bootstrap/app.php';
$app->make(Illuminate\Contracts\Console\Kernel::class)->bootstrap();
try {
 $phase='input';
 $input=json_decode(stream_get_contents(STDIN),true,32,JSON_THROW_ON_ERROR);
 $phase='issuer-trust';
 if (ini_get('curl.cainfo')!=='/etc/ssl/certs/stackkit-ca-bundle.crt' || ini_get('openssl.cafile')!=='/etc/ssl/certs/stackkit-ca-bundle.crt') {throw new RuntimeException('PHP issuer trust is not loaded');}
 $curl=curl_init(rtrim($input['issuer'],'/').'/.well-known/openid-configuration');
 curl_setopt_array($curl,[CURLOPT_RETURNTRANSFER=>true,CURLOPT_TIMEOUT=>20,CURLOPT_SSL_VERIFYPEER=>true,CURLOPT_SSL_VERIFYHOST=>2]);
 $discovery=curl_exec($curl);$discoveryStatus=curl_getinfo($curl,CURLINFO_HTTP_CODE);curl_close($curl);
 if ($discovery===false || $discoveryStatus!==200 || (json_decode($discovery,true,32,JSON_THROW_ON_ERROR)['issuer']??null)!==$input['issuer']) {throw new RuntimeException('Verified node-local issuer discovery failed');}
 $phase='root-admin';
 $root=App\Models\User::find(0);
 // Only the upstream root seeder, never the development DatabaseSeeder. It
 // echoes its result, which must not reach the JSON answer on stdout.
 if (!$root) { ob_start(); try { Illuminate\Support\Facades\Artisan::call('db:seed',['--class'=>'Database\\Seeders\\RootUserSeeder','--force'=>true]); } finally { ob_end_clean(); } $root=App\Models\User::find(0); }
 if (!$root || $root->email!==$input['ownerEmail'] || !$root->teams()->where('team_id',0)->wherePivot('role','owner')->exists()) { throw new RuntimeException('Root admin bootstrap not established'); }
 $settings=App\Models\InstanceSettings::findOrFail(0);
 if ($settings->is_registration_enabled) {throw new RuntimeException('Public registration remained enabled');}
 $settings->is_auto_update_enabled=false; $settings->is_api_enabled=true; $settings->save();
 $phase='pocketid';
 $oidc=App\Models\OauthSetting::updateOrCreate(['provider'=>'oidc'],[
  'client_id'=>$input['clientId'],'client_secret'=>$input['clientSecret'],'base_url'=>$input['issuer'],
  'redirect_uri'=>$input['origin'].'/auth/oidc/callback','enabled'=>true,'custom_label'=>'Pocket ID',
  'scopes'=>'openid email profile','allow_registration'=>false,'auto_join_root_team'=>false,'require_email_verified'=>false,'use_pkce'=>true]);
 $phase='owner-identity';
 if (!is_string($input['ownerSubject']??null) || $input['ownerSubject']==='') {throw new RuntimeException('Owner subject missing');}
 $ownerIdentity=['provider'=>'oidc','issuer'=>$input['issuer'],'provider_user_id'=>$input['ownerSubject']];
 $identity=App\Models\OauthIdentity::where($ownerIdentity)->first();
 if ($identity && $identity->user_id!==$root->id) {throw new RuntimeException('Owner identity is linked to another account');}
 if (!$identity) {
  if ($root->oauthIdentities()->exists()) {throw new RuntimeException('Root admin is linked to another identity');}
  App\Models\OauthIdentity::create($ownerIdentity+['user_id'=>$root->id,'email'=>$root->email,'raw_claims'=>[]]);
 }
 $phase='access-revocation';
 // Installs before registration was closed may hold household-created
 // accounts in the root team or OIDC identities of other subjects. Revoke
 // their access (team-0 membership, pending team-0 invitations, OIDC
 // identities, API tokens, sessions) and keep the user rows and their
 // resources for the owner's review. The owner re-invites through Coolify.
 $foreignMembers=Illuminate\Support\Facades\DB::table('team_user')->where('team_id',0)->where('user_id','!=',$root->id)->pluck('user_id')->all();
 $foreignIdentityUsers=App\Models\OauthIdentity::where('user_id','!=',$root->id)->pluck('user_id')->all();
 $foreignUsers=array_values(array_unique(array_merge($foreignMembers,$foreignIdentityUsers)));
 $rootInvitations=Illuminate\Support\Facades\DB::table('team_invitations')->where('team_id',0)->count();
 $revoked=['rootTeamMembers'=>count(array_unique($foreignMembers)),'oidcIdentities'=>count($foreignIdentityUsers),'rootTeamInvitations'=>$rootInvitations];
 if ($foreignUsers || $rootInvitations) {
  Illuminate\Support\Facades\DB::transaction(function() use ($root,$foreignUsers) {
   Illuminate\Support\Facades\DB::table('team_invitations')->where('team_id',0)->delete();
   Illuminate\Support\Facades\DB::table('team_user')->where('team_id',0)->where('user_id','!=',$root->id)->delete();
   App\Models\OauthIdentity::where('user_id','!=',$root->id)->delete();
   Illuminate\Support\Facades\DB::table('personal_access_tokens')->where('tokenable_type',App\Models\User::class)->whereIn('tokenable_id',$foreignUsers)->delete();
   if (Illuminate\Support\Facades\Schema::hasTable('sessions')) { Illuminate\Support\Facades\DB::table('sessions')->whereIn('user_id',$foreignUsers)->delete(); }
  });
 }
 if (Illuminate\Support\Facades\DB::table('team_user')->where('team_id',0)->where('user_id','!=',$root->id)->exists() || App\Models\OauthIdentity::where('user_id','!=',$root->id)->exists() || Illuminate\Support\Facades\DB::table('team_invitations')->where('team_id',0)->exists()) {throw new RuntimeException('Foreign root-team access remained');}
 $server=App\Models\Server::findOrFail(0);
 $phase='proxy';
 $server->proxy=['type'=>'NONE','status'=>'exited'];$server->save();
 $proxy=json_decode($server->getRawOriginal('proxy'),true,32,JSON_THROW_ON_ERROR);
 if(($proxy['type']??null)!=='NONE'){throw new RuntimeException('Stored proxy owner differs');}
 $phase='api-token';
 // Least privilege: read, write, deploy and the delete ability Coolify 4.6
 // made separate; root team, no project scope (creating a project needs a
 // team-wide token), no expiry. A held token whose stored grant differs is
 // rolled: the same row keeps its ID, takes the grant and the replacement
 // secret StackKits saved beforehand, and its old secret stops working.
 $abilities=['read','write','deploy','delete'];
 $tokenModel=Laravel\Sanctum\Sanctum::$personalAccessTokenModel;
 $held=$input['existingToken']??'';$roll=$input['rollToken']??'';$rolled=false;
 $wanted=$abilities;sort($wanted);
 if ($held!=='') {
  [$heldId,$heldSecret]=array_pad(explode('|',$held,2),2,'');[$rollId,$rollSecret]=array_pad(explode('|',$roll,2),2,'');
  if ($heldSecret==='' || $rollSecret==='' || $rollId!==$heldId || !ctype_digit($heldId)) {throw new RuntimeException('API token custody is incomplete');}
  $row=$tokenModel::find((int)$heldId);
  if (!$row || $row->name!=='stackkit-node-marketplace' || $row->tokenable_type!==App\Models\User::class || (int)$row->tokenable_id!==$root->id) {throw new RuntimeException('API token custody differs from Coolify');}
  if ($row->paused_at!==null) {throw new RuntimeException('API token is paused in Coolify');}
  $isHeld=hash_equals($row->token,hash('sha256',$heldSecret));$isRolled=hash_equals($row->token,hash('sha256',$rollSecret));
  if (!$isHeld && !$isRolled) {throw new RuntimeException('API token custody differs from Coolify');}
  $grant=$row->abilities??[];sort($grant);
  $differs=$grant!==$wanted || $row->scopes!==null || (int)$row->team_id!==0 || $row->expires_at!==null;
  if ($isRolled) {$token=$roll;}
  if ($differs) {
   $row->forceFill(['abilities'=>$abilities,'scopes'=>null,'team_id'=>0,'expires_at'=>null,'token'=>hash('sha256',$rollSecret),'last_used_at'=>null])->save();
   $token=$roll;$rolled=true;
  } elseif ($isHeld) {$token=$held;}
 } else {
  if ($root->tokens()->where('name','stackkit-node-marketplace')->exists()) {throw new RuntimeException('Uncertain API token issuance; inspect custody');}
  $token=$root->createToken('stackkit-node-marketplace',$abilities,null,0)->plainTextToken;
 }
 $issued=$tokenModel::findToken($token);
 $got=is_array($issued?->abilities)?$issued->abilities:[];sort($got);
 if (!$issued || $issued->name!=='stackkit-node-marketplace' || $issued->tokenable_type!==App\Models\User::class || (int)$issued->tokenable_id!==$root->id || !is_array($issued->abilities) || $issued->scopes!==null || (int)$issued->team_id!==0 || $issued->expires_at!==null || $issued->paused_at!==null || $got!==$wanted) {throw new RuntimeException('API token grant readback differs');}
 $phase='agent-project';
 $agentProjectName=$input['agentProjectName']??'kombify-agent-apps';
 if ($agentProjectName!=='kombify-agent-apps') {throw new RuntimeException('Unexpected agent project name');}
 $agentProjects=App\Models\Project::where('team_id',0)->where('name',$agentProjectName)->get();
 if ($agentProjects->count()>1) {throw new RuntimeException('Ambiguous kombify-agent-apps project');}
 $agentProject=$agentProjects->first();
 if (!$agentProject) {
  $agentProject=App\Models\Project::create(['name'=>$agentProjectName,'description'=>'StackKits governed Layer-3 apps (Dev, Sites Factory, Agent)','team_id'=>0]);
 }
 if (!$agentProject || !is_string($agentProject->uuid) || $agentProject->uuid==='') {throw new RuntimeException('Agent project creation failed');}
 $agentEnv=$agentProject->environments()->where('name','production')->first();
 if (!$agentEnv) {
  $agentEnv=$agentProject->environments()->create(['name'=>'production']);
 }
 if (!$agentEnv || $agentEnv->name!=='production') {throw new RuntimeException('Agent project production environment missing');}
 $phase='agent-api-token';
 // ADR-0054 §3: separate agent token strictly limited to read, write, deploy.
 // NEVER delete, NEVER read:sensitive, NEVER write:sensitive, NEVER root.
 $agentAbilities=['read','write','deploy'];
 $agentHeld=$input['existingAgentToken']??'';$agentRoll=$input['rollAgentToken']??'';$agentRolled=false;
 $agentWanted=$agentAbilities;sort($agentWanted);
 if ($agentHeld!=='') {
  [$aHeldId,$aHeldSecret]=array_pad(explode('|',$agentHeld,2),2,'');[$aRollId,$aRollSecret]=array_pad(explode('|',$agentRoll,2),2,'');
  if ($aHeldSecret==='' || $aRollSecret==='' || $aRollId!==$aHeldId || !ctype_digit($aHeldId)) {throw new RuntimeException('Agent API token custody is incomplete');}
  $aRow=$tokenModel::find((int)$aHeldId);
  if (!$aRow || $aRow->name!=='stackkit-agent-marketplace' || $aRow->tokenable_type!==App\Models\User::class || (int)$aRow->tokenable_id!==$root->id) {throw new RuntimeException('Agent API token custody differs from Coolify');}
  if ($aRow->paused_at!==null) {throw new RuntimeException('Agent API token is paused in Coolify');}
  $aIsHeld=hash_equals($aRow->token,hash('sha256',$aHeldSecret));$aIsRolled=hash_equals($aRow->token,hash('sha256',$aRollSecret));
  if (!$aIsHeld && !$aIsRolled) {throw new RuntimeException('Agent API token custody differs from Coolify');}
  $aGrant=$aRow->abilities??[];sort($aGrant);
  $aDiffers=$aGrant!==$agentWanted || $aRow->scopes!==null || (int)$aRow->team_id!==0 || $aRow->expires_at!==null;
  if ($aIsRolled) {$agentToken=$agentRoll;}
  if ($aDiffers) {
   $aRow->forceFill(['abilities'=>$agentAbilities,'scopes'=>null,'team_id'=>0,'expires_at'=>null,'token'=>hash('sha256',$aRollSecret),'last_used_at'=>null])->save();
   $agentToken=$agentRoll;$agentRolled=true;
  } elseif ($aIsHeld) {$agentToken=$agentHeld;}
 } else {
  if ($root->tokens()->where('name','stackkit-agent-marketplace')->exists()) {throw new RuntimeException('Uncertain agent API token issuance; inspect custody');}
  $agentToken=$root->createToken('stackkit-agent-marketplace',$agentAbilities,null,0)->plainTextToken;
 }
 $agentIssued=$tokenModel::findToken($agentToken);
 $agentGot=is_array($agentIssued?->abilities)?$agentIssued->abilities:[];sort($agentGot);
 if (!$agentIssued || $agentIssued->name!=='stackkit-agent-marketplace' || $agentIssued->tokenable_type!==App\Models\User::class || (int)$agentIssued->tokenable_id!==$root->id || !is_array($agentIssued->abilities) || $agentIssued->scopes!==null || (int)$agentIssued->team_id!==0 || $agentIssued->expires_at!==null || $agentIssued->paused_at!==null || $agentGot!==$agentWanted) {throw new RuntimeException('Agent API token grant readback differs');}
 $phase='observation';
 echo json_encode(['token'=>$token,'agentToken'=>$agentToken,'observation'=>['revokedForeignAccess'=>$revoked,'rootAdmin'=>true,'registrationClosed'=>!$settings->is_registration_enabled,'autoUpdateDisabled'=>!$settings->is_auto_update_enabled,'serverId'=>$server->uuid,'proxy'=>$proxy['type'],'apiTokenAbilities'=>$abilities,'apiTokenTeamWide'=>$issued->scopes===null,'apiTokenRolled'=>$rolled,'agentProjectUuid'=>$agentProject->uuid,'agentProjectName'=>$agentProject->name,'agentEnvironmentName'=>$agentEnv->name,'agentTokenAbilities'=>$agentAbilities,'agentTokenRolled'=>$agentRolled]],JSON_THROW_ON_ERROR);
} catch (Throwable $e) {fwrite(STDERR,"Marketplace bootstrap postcondition failed: ".$phase." (".get_class($e).")\n");exit(1);}
`
