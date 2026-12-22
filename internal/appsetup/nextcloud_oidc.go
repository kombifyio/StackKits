package appsetup

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// Nextcloud 35: the official App Store distribution of OpenID Connect Login
// uses its own OIDC client, so the exact private Pocket ID origin works with
// the home CA without allowing arbitrary local requests in Nextcloud.
const (
	NextcloudOIDCAppID              = "oidc_login"
	NextcloudOIDCPinnedVersion      = "3.4.0"
	NextcloudOIDCArchiveURL         = "https://github.com/pulsejet/nextcloud-oidc-login/releases/download/v3.4.0/oidc_login.tar.gz"
	NextcloudOIDCArchiveSHA256      = "d84e3616e865259c142af6cf40b6f0092228ad78bed843f85c6575f45942884b"
	NextcloudOIDCArchiveBytes       = int64(620482)
	NextcloudOIDCProviderID         = "pocketid"
	NextcloudOIDCClientID           = "stackkit-files"
	NextcloudOIDCCABundlePath       = "/etc/stackkit/ca-bundle.pem"
	NextcloudOIDCScope              = "openid email profile"
	NextcloudOIDCLoginLabel         = "Continue with Pocket ID"
	NextcloudOIDCCallbackPathPretty = "/apps/oidc_login/oidc"
	NextcloudOIDCCallbackPathIndex  = "/index.php/apps/oidc_login/oidc"
)

var nextcloudOIDCArchive = nextcloudArchive{NextcloudOIDCAppID, NextcloudOIDCArchiveURL, NextcloudOIDCArchiveSHA256, NextcloudOIDCArchiveBytes}

func ValidateNextcloudOIDCArchive(data []byte) error {
	return nextcloudOIDCArchive.validate(data)
}

type NextcloudOIDCHost interface {
	Status(context.Context) (NextcloudStatus, error)
	AppList(context.Context) (NextcloudAppList, error)
	HasCABundle(context.Context, string) error
	CheckOIDCProvider(ctx context.Context, issuer, clientID string) error
	InstallOIDCAppArchive(context.Context, []byte) error
	EnableOIDCApp(context.Context) error
	ConfigureOIDC(ctx context.Context, issuer, clientID string, clientSecret []byte) error
}

// NextcloudOIDCRequest is the plan-bound native OIDC setup input. The client
// secret travels only in memory and stdin, never in CLI arguments or receipts.
type NextcloudOIDCRequest struct {
	NextcloudOrigin          string
	ExpectedNextcloudRelease string
	Issuer                   string
	ClientID                 string
	ClientSecret             []byte
	CABundlePath             string
	FetchArchive             func(ctx context.Context) ([]byte, error)
	BootstrapWait            time.Duration
	BootstrapPollInterval    time.Duration
}

// NextcloudOIDCResult is the secret-free verified observation returned after
// oidc_login setup, config readback, and live login-initiation verification.
type NextcloudOIDCResult struct {
	AppID              string `json:"appId"`
	AppVersion         string `json:"appVersion"`
	ProviderIdentifier string `json:"providerIdentifier"`
	ClientID           string `json:"clientId"`
	DiscoveryEndpoint  string `json:"discoveryEndpoint"`
	CallbackURL        string `json:"callbackUrl"`
	CABundlePath       string `json:"caBundlePath"`
	InstalledFresh     bool   `json:"installedFresh"`
	ExistingPreserved  bool   `json:"existingPreserved"`
	LoginFlowVerified  bool   `json:"loginFlowVerified"`
}

// SetupNextcloudOIDC preserves the local admin login, refuses a different
// issuer and verifies a real authorization redirect before issuing a receipt.
func SetupNextcloudOIDC(ctx context.Context, host NextcloudOIDCHost, httpClient *http.Client, baseURL string, req NextcloudOIDCRequest) (NextcloudOIDCResult, error) {
	if ctx == nil || host == nil {
		return NextcloudOIDCResult{}, errors.New("Nextcloud OIDC setup requires a bounded context and admitted host")
	}
	if err := validateNextcloudOIDCClientSecret(req.ClientSecret); err != nil {
		return NextcloudOIDCResult{}, err
	}
	nextcloudOrigin, nextcloudHost, err := normalizeHTTPSOriginAndHost(req.NextcloudOrigin, "Nextcloud origin")
	if err != nil {
		return NextcloudOIDCResult{}, err
	}
	issuerOrigin, issuerHost, err := normalizeHTTPSOriginAndHost(req.Issuer, "Pocket ID issuer")
	if err != nil {
		return NextcloudOIDCResult{}, err
	}
	if !IsApplicationSignInClient(req.ClientID, "files") {
		return NextcloudOIDCResult{}, fmt.Errorf("Nextcloud OIDC client ID %q is not the governed client of this application", req.ClientID)
	}
	caBundlePath := strings.TrimSpace(req.CABundlePath)
	if caBundlePath == "" {
		caBundlePath = NextcloudOIDCCABundlePath
	}
	if caBundlePath != NextcloudOIDCCABundlePath {
		return NextcloudOIDCResult{}, errors.New("Nextcloud OIDC requires the governed mounted CA bundle path")
	}
	base, err := url.Parse(strings.TrimRight(strings.TrimSpace(baseURL), "/"))
	if err != nil || (base.Scheme != "http" && base.Scheme != "https") || base.Host == "" || base.User != nil || httpClient == nil || httpClient.Transport == nil {
		return NextcloudOIDCResult{}, errors.New("Nextcloud OIDC verification requires the admitted loopback HTTP endpoint and transport")
	}

	status, err := waitNextcloudReady(ctx, host.Status, req.BootstrapWait, req.BootstrapPollInterval)
	if err != nil {
		return NextcloudOIDCResult{}, err
	}
	if expected := nextcloudReleaseVersion(req.ExpectedNextcloudRelease); expected != "" && strings.TrimSpace(status.VersionString) != expected {
		return NextcloudOIDCResult{}, fmt.Errorf("running Nextcloud version %q differs from the admitted release %q", strings.TrimSpace(status.VersionString), req.ExpectedNextcloudRelease)
	}

	if err := host.HasCABundle(ctx, caBundlePath); err != nil {
		return NextcloudOIDCResult{}, fmt.Errorf("verify Nextcloud mounted CA bundle at %s: %w", caBundlePath, err)
	}

	apps, err := host.AppList(ctx)
	if err != nil {
		return NextcloudOIDCResult{}, fmt.Errorf("inspect installed Nextcloud apps: %w", err)
	}
	if _, conflict := apps.Enabled["user_oidc"]; conflict {
		return NextcloudOIDCResult{}, errors.New("an existing Nextcloud user_oidc identity backend needs an explicit migration before enabling OpenID Connect Login")
	}
	if err := host.CheckOIDCProvider(ctx, issuerOrigin, req.ClientID); err != nil {
		return NextcloudOIDCResult{}, err
	}
	installedFresh, existingPreserved := false, false
	enabledVersion, isEnabled := apps.Enabled[NextcloudOIDCAppID]
	disabledVersion, isDisabled := apps.Disabled[NextcloudOIDCAppID]
	switch {
	case isEnabled && compareSemver(enabledVersion, NextcloudOIDCPinnedVersion) >= 0:
		existingPreserved = true
	case isDisabled && compareSemver(disabledVersion, NextcloudOIDCPinnedVersion) >= 0:
		if err := host.EnableOIDCApp(ctx); err != nil {
			return NextcloudOIDCResult{}, fmt.Errorf("enable existing %s app: %w", NextcloudOIDCAppID, err)
		}
		existingPreserved = true
	case isEnabled || isDisabled:
		// Never unpack an archive over a live, older oidc_login directory.
		return NextcloudOIDCResult{}, errors.New("upgrade the existing oidc_login app in Nextcloud before configuring Pocket ID sign-in")
	default:
		fetch := req.FetchArchive
		if fetch == nil {
			fetch = func(fetchCtx context.Context) ([]byte, error) {
				return nextcloudOIDCArchive.download(fetchCtx, nil)
			}
		}
		archive, fetchErr := fetch(ctx)
		if fetchErr != nil {
			return NextcloudOIDCResult{}, fmt.Errorf("fetch pinned %s %s archive: %w", NextcloudOIDCAppID, NextcloudOIDCPinnedVersion, fetchErr)
		}
		if err := ValidateNextcloudOIDCArchive(archive); err != nil {
			return NextcloudOIDCResult{}, err
		}
		if err := host.InstallOIDCAppArchive(ctx, archive); err != nil {
			return NextcloudOIDCResult{}, fmt.Errorf("install pinned %s %s app: %w", NextcloudOIDCAppID, NextcloudOIDCPinnedVersion, err)
		}
		installedFresh = true
	}

	if err := host.ConfigureOIDC(ctx, issuerOrigin, req.ClientID, req.ClientSecret); err != nil {
		return NextcloudOIDCResult{}, err
	}
	apps, err = host.AppList(ctx)
	if err != nil || compareSemver(apps.Enabled[NextcloudOIDCAppID], NextcloudOIDCPinnedVersion) < 0 {
		return NextcloudOIDCResult{}, errors.New("Nextcloud did not report the expected enabled oidc_login app")
	}
	callbackURL, err := verifyNextcloudOIDCLoginInitiation(ctx, httpClient, base, nextcloudHost, nextcloudOrigin, issuerHost, req.ClientID)
	if err != nil {
		return NextcloudOIDCResult{}, err
	}
	return NextcloudOIDCResult{
		AppID: NextcloudOIDCAppID, AppVersion: apps.Enabled[NextcloudOIDCAppID],
		ProviderIdentifier: NextcloudOIDCProviderID, ClientID: req.ClientID, DiscoveryEndpoint: issuerOrigin + "/.well-known/openid-configuration",
		CallbackURL: callbackURL, CABundlePath: caBundlePath, InstalledFresh: installedFresh, ExistingPreserved: existingPreserved, LoginFlowVerified: true,
	}, nil
}

func verifyNextcloudOIDCLoginInitiation(
	ctx context.Context,
	client *http.Client,
	base *url.URL,
	nextcloudHost, nextcloudOrigin, issuerHost, clientID string,
) (string, error) {
	session := &http.Client{
		Transport:     client.Transport,
		Timeout:       30 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	endpoint := strings.TrimRight(base.String(), "/") + NextcloudOIDCCallbackPathIndex
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return "", errors.New("cannot construct Nextcloud OIDC login-initiation verification request")
	}
	req.Host = nextcloudHost
	resp, err := session.Do(req)
	if err != nil {
		return "", errors.New("Nextcloud OIDC login-initiation verification request failed")
	}
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 32<<10))
	_ = resp.Body.Close()

	if resp.StatusCode != http.StatusFound && resp.StatusCode != http.StatusSeeOther {
		return "", fmt.Errorf("Nextcloud OIDC login initiation returned unexpected HTTP %d instead of redirecting to Pocket ID", resp.StatusCode)
	}
	location := strings.TrimSpace(resp.Header.Get("Location"))
	parsed, err := url.Parse(location)
	if err != nil || parsed.Scheme != "https" || !strings.EqualFold(parsed.Host, issuerHost) || parsed.User != nil || parsed.Fragment != "" {
		return "", errors.New("Nextcloud OIDC login initiation redirected outside the governed Pocket ID HTTPS issuer")
	}
	query := parsed.Query()
	if query.Get("client_id") != clientID ||
		query.Get("response_type") != "code" ||
		query.Get("code_challenge_method") != "S256" ||
		query.Get("state") == "" || len(query.Get("code_challenge")) != 43 {
		return "", errors.New("Nextcloud OIDC login redirect omitted required PKCE S256 or client_id parameters")
	}
	callbackURL := strings.TrimSpace(query.Get("redirect_uri"))
	allowedPretty := nextcloudOrigin + NextcloudOIDCCallbackPathPretty
	allowedIndex := nextcloudOrigin + NextcloudOIDCCallbackPathIndex
	if callbackURL != allowedPretty && callbackURL != allowedIndex {
		return "", errors.New("Nextcloud OIDC login differs from registered Pocket ID callbacks")
	}
	return callbackURL, nil
}

func validateNextcloudOIDCClientSecret(secret []byte) error {
	if len(secret) == 0 || len(secret) > 4096 {
		return errors.New("Nextcloud Pocket ID client secret custody is missing or invalid")
	}
	if strings.ContainsAny(string(secret), "\x00\r\n \t") {
		return errors.New("Nextcloud Pocket ID client secret contains invalid control or whitespace characters")
	}
	return nil
}
