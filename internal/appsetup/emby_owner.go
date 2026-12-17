package appsetup

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"path"
	"strings"
	"time"

	"strconv"

	"github.com/google/uuid"
	"github.com/kombifyio/stackkits/internal/architecturev2renderer"
)

const (
	// EmbyOwnerBootstrapAction is the native setup action that verifies the
	// administrator and library readiness of an installed Emby media server.
	// Emby's first administrator is always created in Emby's own first-run
	// wizard; this action never creates one and never completes the wizard.
	EmbyOwnerBootstrapAction = "emby-owner-bootstrap"

	// EmbyPinnedVersion is the admitted Emby release. Emby reports its full
	// four-component version in /System/Info/Public (unlike Jellyfin, whose
	// image tag omits the patch component).
	EmbyPinnedVersion = architecturev2renderer.EmbyRelease

	// embyMediaMountPath is the container path of the owner-custodied,
	// read-only library volume declared by the Emby workload bundle.
	embyMediaMountPath = "/media"

	embyResponseBodyLimit     = 1 << 20
	embySessionCleanupTimeout = 5 * time.Second
)

// EmbyOwnerRequest contains only explicit operator credentials for repeatable
// administrator and library verification. The password is used in memory for
// this bounded operation and is never copied into the result or evidence.
type EmbyOwnerRequest struct {
	Username        string
	Password        string
	ExpectedVersion string
}

// EmbyOwnerResult is the credential-free readback of a verified Emby owner
// setup. The temporary access token remains private for cleanup and is never
// serialized or handed to another client.
type EmbyOwnerResult struct {
	Version                string `json:"version"`
	UserID                 string `json:"userId"`
	UserIsAdmin            bool   `json:"userIsAdmin"`
	StartupWizardCompleted bool   `json:"startupWizardCompleted"`
	LibraryCount           int    `json:"libraryCount"`
	MediaFolderBound       bool   `json:"mediaFolderBound"`

	accessToken string
}

// Cleanup invalidates the temporary session created by BootstrapEmbyOwner. The
// token is cleared before the bounded logout request is made.
func (r *EmbyOwnerResult) Cleanup(ctx context.Context, client *http.Client, baseURL string) error {
	if r == nil {
		return nil
	}
	token := strings.TrimSpace(r.accessToken)
	r.accessToken = ""
	return LogoutEmbySession(ctx, client, baseURL, token)
}

type embySystemInfo struct {
	Version string `json:"Version"`
}

// In the Emby 4.10.0.40 API, wizard completion is restricted to the
// authenticated server configuration. PublicSystemInfo omits this field.
type embyServerConfiguration struct {
	WizardComplete bool `json:"IsStartupWizardCompleted"`
}

type embyAuthenticationResult struct {
	AccessToken string        `json:"AccessToken"`
	User        embyLoginUser `json:"User"`
}

type embyLoginUser struct {
	ID   string `json:"Id"`
	Name string `json:"Name"`
}

type embyUserReadback struct {
	ID     string          `json:"Id"`
	Name   string          `json:"Name"`
	Policy *embyUserPolicy `json:"Policy"`
}

type embyUserPolicy struct {
	IsAdministrator bool `json:"IsAdministrator"`
}

type embyLibraryResult struct {
	Items []struct {
		Locations []string `json:"Locations"`
	} `json:"Items"`
	Total *int `json:"TotalRecordCount"`
}

// BootstrapEmbyOwner performs the bounded, read-only Emby owner verification:
// pinned version and startup-wizard readback, password login, administrator
// readback, completed wizard, library binding and bounded logout. It
// never creates a user, completes the wizard, changes a library, accepts a
// licence, enables remote access or claims playback.
func BootstrapEmbyOwner(
	ctx context.Context,
	client *http.Client,
	baseURL string,
	request EmbyOwnerRequest,
) (result EmbyOwnerResult, returnErr error) {
	if ctx == nil {
		ctx = context.Background()
	}
	normalizedBaseURL, err := normalizeEmbyBaseURL(baseURL)
	if err != nil {
		return EmbyOwnerResult{}, errors.New("Emby owner verification requires an absolute HTTP(S) URL")
	}
	username := strings.TrimSpace(request.Username)
	password := request.Password
	if username == "" || strings.TrimSpace(password) == "" {
		return EmbyOwnerResult{}, errors.New("Emby owner verification requires explicit owner credentials")
	}
	expectedVersion := strings.TrimSpace(request.ExpectedVersion)
	if expectedVersion == "" {
		expectedVersion = EmbyPinnedVersion
	}
	if expectedVersion != EmbyPinnedVersion {
		return EmbyOwnerResult{}, fmt.Errorf("Emby owner verification is bound to the pinned Media workload version %s", EmbyPinnedVersion)
	}
	client = cloneEmbyHTTPClient(client)
	defer client.CloseIdleConnections()

	var token string
	defer func() {
		if returnErr == nil || token == "" {
			return
		}
		returnErr = errors.Join(returnErr, LogoutEmbySession(context.WithoutCancel(ctx), client, normalizedBaseURL, token))
		token = ""
	}()

	var initialInfo embySystemInfo
	if err := embyJSONRequest(ctx, client, normalizedBaseURL, http.MethodGet, "/emby/System/Info/Public", "", nil, &initialInfo); err != nil {
		return EmbyOwnerResult{}, fmt.Errorf("failed to read the Emby server information (GET /emby/System/Info/Public): %w", err)
	}
	if strings.TrimSpace(initialInfo.Version) != EmbyPinnedVersion {
		return EmbyOwnerResult{}, fmt.Errorf("Emby server version %q differs from the pinned Media workload %s", strings.TrimSpace(initialInfo.Version), EmbyPinnedVersion)
	}
	var login embyAuthenticationResult
	if err := embyJSONRequest(ctx, client, normalizedBaseURL, http.MethodPost, "/emby/Users/AuthenticateByName", "", map[string]string{
		"Username": username,
		"Pw":       password,
	}, &login); err != nil {
		return EmbyOwnerResult{}, fmt.Errorf("Emby could not verify the administrator. Complete the private first-run wizard and check the owner credentials: %w", err)
	}
	token = strings.TrimSpace(login.AccessToken)
	if token == "" {
		return EmbyOwnerResult{}, errors.New("Emby login did not return an access token")
	}
	loginUserID := strings.TrimSpace(login.User.ID)
	if !validEmbyUserID(loginUserID) {
		return EmbyOwnerResult{}, errors.New("Emby login did not return the authenticated user identity")
	}

	var user embyUserReadback
	if err := embyJSONRequest(ctx, client, normalizedBaseURL, http.MethodGet, "/emby/Users/"+loginUserID, token, nil, &user); err != nil {
		return EmbyOwnerResult{}, fmt.Errorf("failed to read back the authenticated Emby owner (GET /emby/Users/{id}): %w", err)
	}
	if user.ID != loginUserID || !strings.EqualFold(strings.TrimSpace(user.Name), username) {
		return EmbyOwnerResult{}, errors.New("Emby login did not resolve to the requested owner")
	}
	if user.Policy == nil || !user.Policy.IsAdministrator {
		return EmbyOwnerResult{}, errors.New("Emby login did not resolve to an administrator")
	}

	var config embyServerConfiguration
	if err := embyJSONRequest(ctx, client, normalizedBaseURL, http.MethodGet, "/emby/System/Configuration", token, nil, &config); err != nil {
		return EmbyOwnerResult{}, fmt.Errorf("could not check Emby wizard completion: %w", err)
	}
	if !config.WizardComplete {
		return EmbyOwnerResult{}, errors.New("complete the Emby wizard on the private Media route and verify again")
	}

	// Emby returns the library collection in an Items envelope. Refuse an
	// incomplete response instead of claiming that a partial list is ready.
	var folders embyLibraryResult
	if err := embyJSONRequest(ctx, client, normalizedBaseURL, http.MethodGet, "/emby/Library/VirtualFolders/Query", token, nil, &folders); err != nil {
		return EmbyOwnerResult{}, fmt.Errorf("could not verify the Emby library list: %w", err)
	}
	if folders.Total == nil || *folders.Total != len(folders.Items) {
		return EmbyOwnerResult{}, errors.New("Emby returned an incomplete library list")
	}
	mediaFolderBound := false
	for _, folder := range folders.Items {
		for _, location := range folder.Locations {
			if embyMediaLocation(location) {
				mediaFolderBound = true
				break
			}
		}
	}
	if !mediaFolderBound {
		return EmbyOwnerResult{}, errors.New("add the read-only /media folder or a subfolder to a library in Emby and verify again")
	}

	result = EmbyOwnerResult{
		Version:                strings.TrimSpace(initialInfo.Version),
		UserID:                 loginUserID,
		UserIsAdmin:            true,
		StartupWizardCompleted: true,
		LibraryCount:           len(folders.Items),
		MediaFolderBound:       mediaFolderBound,
		accessToken:            token,
	}
	token = ""
	return result, nil
}

// Use the server's original spelling as the identifier in its REST path.
func validEmbyUserID(id string) bool {
	if n, err := strconv.ParseUint(id, 10, 64); err == nil && n > 0 {
		return true
	}
	if len(id) != 32 && len(id) != 36 {
		return false
	}
	value, err := uuid.Parse(id)
	return err == nil && value != uuid.Nil
}

// embyMediaLocation reports whether a library location resolves inside the
// owner-custodied read-only media mount.
func embyMediaLocation(location string) bool {
	location = path.Clean(location)
	if location == embyMediaMountPath {
		return true
	}
	return strings.HasPrefix(location, embyMediaMountPath+"/")
}

// LogoutEmbySession invalidates one temporary Emby session. Emby returns 200
// with no JSON success envelope; a 204 from a proxy is also accepted. Any
// other status is an unconfirmed cleanup.
func LogoutEmbySession(ctx context.Context, client *http.Client, baseURL, token string) error {
	token = strings.TrimSpace(token)
	if token == "" {
		return nil
	}
	normalizedBaseURL, err := normalizeEmbyBaseURL(baseURL)
	if err != nil {
		return errors.New("Emby session cleanup requires an absolute HTTP(S) URL")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	client = cloneEmbyHTTPClient(client)
	defer client.CloseIdleConnections()
	cleanupCtx, cancel := context.WithTimeout(ctx, embySessionCleanupTimeout)
	defer cancel()
	status, err := embyJSONRequestStatus(cleanupCtx, client, normalizedBaseURL, http.MethodPost, "/emby/Sessions/Logout", token, nil, nil)
	if err != nil {
		return fmt.Errorf("failed to invalidate the temporary Emby setup session (POST /emby/Sessions/Logout): %w", err)
	}
	if status != http.StatusOK && status != http.StatusNoContent {
		return fmt.Errorf("Emby did not confirm invalidation of the temporary setup session (HTTP %d)", status)
	}
	return nil
}

func normalizeEmbyBaseURL(raw string) (string, error) {
	trimmed := strings.TrimRight(strings.TrimSpace(raw), "/")
	if _, err := embyEndpointURL(trimmed, "/emby/System/Info/Public"); err != nil {
		return "", err
	}
	return trimmed, nil
}

// cloneEmbyHTTPClient preserves an admitted custom transport while enforcing
// the setup adapter's timeout and redirect boundary.
func cloneEmbyHTTPClient(client *http.Client) *http.Client {
	if client == nil {
		return &http.Client{
			Timeout:   20 * time.Second,
			Transport: &http.Transport{Proxy: nil},
			CheckRedirect: func(*http.Request, []*http.Request) error {
				return errors.New("Emby setup refuses HTTP redirects")
			},
		}
	}
	clone := *client
	if clone.Timeout <= 0 || clone.Timeout > 20*time.Second {
		clone.Timeout = 20 * time.Second
	}
	oldCheckRedirect := clone.CheckRedirect
	clone.CheckRedirect = func(req *http.Request, via []*http.Request) error {
		if oldCheckRedirect != nil {
			if err := oldCheckRedirect(req, via); err != nil {
				return err
			}
		}
		return errors.New("Emby setup refuses HTTP redirects")
	}
	if clone.Transport == nil {
		clone.Transport = &http.Transport{Proxy: nil}
	}
	return &clone
}

func embyJSONRequest(ctx context.Context, client *http.Client, baseURL, method, path, token string, payload any, out any) error {
	_, err := embyJSONRequestStatus(ctx, client, baseURL, method, path, token, payload, out)
	return err
}

func embyJSONRequestStatus(ctx context.Context, client *http.Client, baseURL, method, path, token string, payload any, out any) (int, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	endpoint, err := embyEndpointURL(baseURL, path)
	if err != nil {
		return 0, err
	}
	if client == nil {
		client = cloneEmbyHTTPClient(nil)
		defer client.CloseIdleConnections()
	}
	var body io.Reader
	if payload != nil {
		data, err := json.Marshal(payload)
		if err != nil {
			return 0, fmt.Errorf("Emby request payload was invalid: %w", err)
		}
		body = bytes.NewReader(data)
	}
	req, err := http.NewRequestWithContext(ctx, method, endpoint, body)
	if err != nil {
		return 0, fmt.Errorf("Emby request was invalid: %w", err)
	}
	req.Header.Set("Accept", "application/json")
	if payload != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	// Emby carries the client identity and session token in one header named
	// X-Emby-Authorization (the header may also be named Authorization).
	authorization, err := embyAuthorizationHeader(token)
	if err != nil {
		return 0, err
	}
	req.Header.Set("X-Emby-Authorization", authorization)
	resp, err := client.Do(req)
	if err != nil {
		return 0, fmt.Errorf("Emby request failed: %w", err)
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, embyResponseBodyLimit+1))
	defer clear(data)
	if err != nil {
		return resp.StatusCode, fmt.Errorf("Emby response was unreadable: %w", err)
	}
	if len(data) > embyResponseBodyLimit {
		return resp.StatusCode, errors.New("Emby response exceeded the bounded setup limit")
	}
	if resp.StatusCode < http.StatusOK || resp.StatusCode >= http.StatusMultipleChoices {
		return resp.StatusCode, fmt.Errorf("Emby request failed (HTTP %d)", resp.StatusCode)
	}
	if out == nil || len(bytes.TrimSpace(data)) == 0 {
		return resp.StatusCode, nil
	}
	if err := json.Unmarshal(data, out); err != nil {
		return resp.StatusCode, fmt.Errorf("Emby response was invalid: %w", err)
	}
	return resp.StatusCode, nil
}

func embyAuthorizationHeader(token string) (string, error) {
	if strings.ContainsAny(token, "\r\n\\\"") {
		return "", errors.New("Emby session token was invalid")
	}
	header := `Emby Client="StackKit", Device="StackKit", DeviceId="stackkit-native-setup", Version="` + EmbyPinnedVersion + `"`
	if token != "" {
		header += `, Token="` + token + `"`
	}
	return header, nil
}

func embyEndpointURL(baseURL, path string) (string, error) {
	base, err := url.Parse(strings.TrimRight(strings.TrimSpace(baseURL), "/"))
	if err != nil || base.Scheme == "" || base.Host == "" {
		return "", errors.New("Emby setup requires an absolute HTTP(S) URL")
	}
	if base.Scheme != "http" && base.Scheme != "https" {
		return "", errors.New("Emby setup accepts only HTTP(S) URLs")
	}
	if base.User != nil || base.RawQuery != "" || base.Fragment != "" {
		return "", errors.New("Emby setup URL cannot contain credentials, query, or fragment data")
	}
	if path == "" || !strings.HasPrefix(path, "/") {
		return "", errors.New("Emby setup endpoint must be an absolute path")
	}
	endpoint, err := url.Parse(path)
	if err != nil || endpoint.IsAbs() || endpoint.Host != "" || endpoint.RawQuery != "" || endpoint.Fragment != "" {
		return "", errors.New("Emby setup endpoint is invalid")
	}
	base.Path = strings.TrimRight(base.Path, "/") + endpoint.Path
	base.RawPath = ""
	base.RawQuery = ""
	base.Fragment = ""
	return base.String(), nil
}
