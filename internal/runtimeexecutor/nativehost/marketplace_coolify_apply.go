package nativehost

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"time"

	"github.com/kombifyio/stackkits/internal/architecturev2renderer"
	"github.com/kombifyio/stackkits/internal/confinedfs"
	"github.com/kombifyio/stackkits/internal/localevidence"
	"github.com/kombifyio/stackkits/internal/localowner"
)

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
