package appsetup

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"

	"golang.org/x/net/html"
)

const OpenHABOwnerBootstrapAction = "openhab-owner-bootstrap"

// OpenHABOwnerRequest carries owner-supplied credentials for first-owner
// creation or repeatable administrator verification against openHAB's OAuth2
// PKCE and REST interfaces. Password and token material never leave this call.
type OpenHABOwnerRequest struct {
	Username                    string
	Password                    string
	ExpectedRelease             string
	AllowFirstOwnerRegistration bool
}

// OpenHABOwnerResult is the credential-free readback of an openHAB owner setup
// run. SetupWizardCompleted reflects openHAB Main UI's overview page readback
// (/rest/ui/components/ui:page/overview) without automating personal regional
// or add-on choices.
type OpenHABOwnerResult struct {
	AccountRef            string `json:"accountRef"`
	Username              string `json:"username"`
	Version               string `json:"version"`
	AdminVerified         bool   `json:"adminVerified"`
	FirstOwnerCreated     bool   `json:"firstOwnerCreated"`
	SetupWizardCompleted  bool   `json:"setupWizardCompleted"`
	AnonymousAdminBlocked bool   `json:"anonymousAdminBlocked"`
}

type openHABRootResponse struct {
	Version     string `json:"version"`
	RuntimeInfo struct {
		Version     string `json:"version"`
		BuildString string `json:"buildString"`
	} `json:"runtimeInfo"`
	Links []struct {
		Type string `json:"type"`
		URL  string `json:"url"`
	} `json:"links"`
}

type openHABAuthForm struct {
	CSRFToken     string
	FreshInstance bool
}

type openHABTokenResponse struct {
	AccessToken  string `json:"access_token"`
	TokenType    string `json:"token_type"`
	RefreshToken string `json:"refresh_token"`
	Scope        string `json:"scope"`
	User         struct {
		Name  string   `json:"name"`
		Roles []string `json:"roles"`
	} `json:"user"`
}

// BootstrapOpenHABOwner verifies openHAB's pinned release via /rest/, inspects
// the OAuth2 PKCE form at /auth to distinguish an empty installation from one
// with existing accounts, gates first-owner creation on explicit
// AllowFirstOwnerRegistration, exchanges the PKCE authorization code via
// /rest/auth/token, proves administrator privileges and unauthenticated denial
// on administrator REST endpoints (/rest/services and /rest/systeminfo), reads
// Main UI setup wizard completion (/rest/ui/components/ui:page/overview), and
// revokes the temporary session via /rest/auth/logout before returning.
func BootstrapOpenHABOwner(
	ctx context.Context,
	client *http.Client,
	baseURL string,
	request OpenHABOwnerRequest,
) (result OpenHABOwnerResult, returnErr error) {
	base, username, expectedRelease, err := validateOpenHABOwnerInputs(ctx, client, baseURL, request)
	if err != nil {
		return result, err
	}

	ctx, cancel := context.WithTimeout(ctx, 120*time.Second)
	defer cancel()
	session := &http.Client{
		Transport:     client.Transport,
		Timeout:       client.Timeout,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}

	root, err := waitForOpenHABRESTRoot(ctx, session, base, expectedRelease)
	if err != nil {
		return result, err
	}

	codeVerifier, codeChallenge, err := newOpenHABPKCE()
	if err != nil {
		return result, err
	}
	clientOrigin := base.Scheme + "://" + base.Host

	form, err := fetchOpenHABAuthForm(ctx, session, base, clientOrigin, codeChallenge)
	if err != nil {
		return result, err
	}
	if form.FreshInstance && !request.AllowFirstOwnerRegistration {
		return result, errors.New("openHAB has no administrator yet; set allowFirstOwnerRegistration: true to create the first administrator, or create one in Main UI behind the private route and re-run setup to verify")
	}

	code, err := submitOpenHABAuthForm(ctx, session, base, clientOrigin, codeChallenge, form, username, request.Password)
	if err != nil {
		return result, err
	}

	tok, err := exchangeOpenHABToken(ctx, session, base, clientOrigin, code, codeVerifier)
	if err != nil {
		return result, err
	}
	accessToken := tok.AccessToken
	refreshToken := tok.RefreshToken
	defer func() {
		if refreshToken != "" {
			cleanupCtx, stop := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
			defer stop()
			if logoutErr := logoutOpenHABSession(cleanupCtx, session, base, accessToken, refreshToken); logoutErr != nil {
				result = OpenHABOwnerResult{}
				returnErr = errors.Join(returnErr, logoutErr)
			}
			refreshToken = ""
			accessToken = ""
		}
	}()

	if strings.TrimSpace(tok.User.Name) != username {
		return result, errors.New("openHAB token readback did not match the authenticated owner")
	}
	if !slices.Contains(tok.User.Roles, "administrator") {
		return result, errors.New("openHAB authenticated account lacks administrator role; existing accounts were preserved")
	}

	setupWizardCompleted, err := verifyOpenHABAdminReadback(ctx, session, base, clientOrigin, accessToken)
	if err != nil {
		return result, err
	}

	return OpenHABOwnerResult{
		AccountRef:            strings.TrimSpace(tok.User.Name),
		Username:              strings.TrimSpace(tok.User.Name),
		Version:               strings.TrimSpace(root.RuntimeInfo.Version),
		AdminVerified:         true,
		FirstOwnerCreated:     form.FreshInstance,
		SetupWizardCompleted:  setupWizardCompleted,
		AnonymousAdminBlocked: true,
	}, nil
}

func validateOpenHABOwnerInputs(ctx context.Context, client *http.Client, baseURL string, request OpenHABOwnerRequest) (*url.URL, string, string, error) {
	if ctx == nil || client == nil || client.Transport == nil {
		return nil, "", "", errors.New("openHAB setup requires the admitted HTTP transport and bounded context")
	}
	username := strings.TrimSpace(request.Username)
	expectedRelease := strings.TrimSpace(request.ExpectedRelease)
	if username == "" || len(username) > 128 || strings.ContainsAny(username, " \t\r\n\x00") ||
		len(request.Password) == 0 || len(request.Password) > 4096 || strings.ContainsAny(request.Password, "\r\n\x00") ||
		expectedRelease == "" || strings.ContainsAny(expectedRelease, "\r\n\x00") {
		return nil, "", "", errors.New("openHAB setup requires valid owner credentials and the applied version")
	}
	base, err := url.Parse(strings.TrimRight(strings.TrimSpace(baseURL), "/"))
	if err != nil || (base.Scheme != "http" && base.Scheme != "https") || base.Host == "" || base.User != nil || base.RawQuery != "" || base.Fragment != "" {
		return nil, "", "", errors.New("openHAB setup requires the admitted application endpoint")
	}
	return base, username, expectedRelease, nil
}

func newOpenHABPKCE() (string, string, error) {
	rawVerifier := make([]byte, 32)
	if _, err := rand.Read(rawVerifier); err != nil {
		return "", "", errors.New("cannot generate openHAB PKCE verifier")
	}
	defer clear(rawVerifier)
	verifier := base64.RawURLEncoding.EncodeToString(rawVerifier)
	challengeSum := sha256.Sum256([]byte(verifier))
	challenge := base64.RawURLEncoding.EncodeToString(challengeSum[:])
	return verifier, challenge, nil
}

var errOpenHABInvalidJSON = errors.New("openHAB REST response was invalid")

// Karaf may serve a partial resource list or a non-JSON landing page while
// installing the REST bundles. Retry only the anonymous readiness check.
func waitForOpenHABRESTRoot(ctx context.Context, session *http.Client, base *url.URL, expectedRelease string) (openHABRootResponse, error) {
	ctx, cancel := context.WithTimeout(ctx, 90*time.Second)
	defer cancel()
	var previousReady bool
	for {
		var root openHABRootResponse
		attemptCtx, stop := context.WithTimeout(ctx, 4*time.Second)
		status, err := openHABJSONCall(attemptCtx, session, http.MethodGet, base, "/rest/", "", nil, &root)
		stop()
		if err != nil {
			pendingRoot := status == http.StatusOK && errors.Is(err, errOpenHABInvalidJSON)
			if !pendingRoot && status != 0 && status != http.StatusNotFound && status != http.StatusServiceUnavailable {
				return openHABRootResponse{}, err
			}
		}
		version := strings.TrimSpace(root.RuntimeInfo.Version)
		if err == nil && version != "" && version != expectedRelease {
			return openHABRootResponse{}, fmt.Errorf("running openHAB version %q differs from the admitted release %q", version, expectedRelease)
		}
		// During a cold start the REST bundle can restart after first listing
		// all resources. Wait for a second complete response before opening
		// an authorization flow or attempting a one-time registration.
		hasAuth, hasServices, hasUI, hasSystemInfo := openHABLinkPresence(root)
		ready := err == nil && version != "" && hasAuth && hasServices && hasUI && hasSystemInfo
		if ready && previousReady {
			return root, nil
		}
		previousReady = ready
		interval := 500 * time.Millisecond
		if ready {
			interval = 2 * time.Second
		}
		if err := openHABSleep(ctx, interval); err != nil {
			return openHABRootResponse{}, fmt.Errorf("waiting for openHAB REST resources: %w", err)
		}
	}
}

func openHABLinkPresence(root openHABRootResponse) (hasAuth, hasServices, hasUI, hasSystemInfo bool) {
	for _, link := range root.Links {
		switch strings.TrimSpace(link.Type) {
		case "auth":
			hasAuth = true
		case "services":
			hasServices = true
		case "ui":
			hasUI = true
		case "systeminfo":
			hasSystemInfo = true
		}
	}
	return hasAuth, hasServices, hasUI, hasSystemInfo
}

func openHABAuthQuery(clientOrigin, codeChallenge string) url.Values {
	return url.Values{
		"response_type":         {"code"},
		"client_id":             {clientOrigin},
		"redirect_uri":          {clientOrigin},
		"scope":                 {"admin"},
		"code_challenge":        {codeChallenge},
		"code_challenge_method": {"S256"},
	}
}

func fetchOpenHABAuthForm(ctx context.Context, session *http.Client, base *url.URL, clientOrigin, codeChallenge string) (openHABAuthForm, error) {
	endpoint := base.String() + "/auth?" + openHABAuthQuery(clientOrigin, codeChallenge).Encode()
	var lastErr error
	for attempt := range 6 {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
		if err != nil {
			return openHABAuthForm{}, errors.New("cannot construct openHAB auth page request")
		}
		req.Header.Set("Accept", "text/html")
		resp, err := session.Do(req)
		if err != nil {
			return openHABAuthForm{}, errors.New("openHAB GET /auth request failed")
		}
		raw, readErr := io.ReadAll(io.LimitReader(resp.Body, (1<<20)+1))
		resp.Body.Close()
		if readErr != nil || len(raw) > 1<<20 {
			clear(raw)
			return openHABAuthForm{}, errors.New("openHAB /auth response exceeded its boundary")
		}
		if resp.StatusCode == http.StatusOK {
			form, parseErr := parseOpenHABAuthForm(raw)
			clear(raw)
			return form, parseErr
		}
		clear(raw)
		lastErr = fmt.Errorf("openHAB GET /auth refused (HTTP %d)", resp.StatusCode)
		if (resp.StatusCode != http.StatusNotFound && resp.StatusCode != http.StatusServiceUnavailable) || attempt == 5 {
			break
		}
		if sleepErr := openHABSleep(ctx, 500*time.Millisecond); sleepErr != nil {
			return openHABAuthForm{}, sleepErr
		}
	}
	return openHABAuthForm{}, lastErr
}

func parseOpenHABAuthForm(raw []byte) (openHABAuthForm, error) {
	doc, err := html.Parse(bytes.NewReader(raw))
	if err != nil {
		return openHABAuthForm{}, errors.New("openHAB /auth page could not be parsed")
	}
	var csrfToken, repeatType string
	var formFound bool

	var walk func(*html.Node, bool)
	walk = func(n *html.Node, inVisibleForm bool) {
		if n.Type == html.ElementNode && n.Data == "form" && !htmlHasClass(n, "hide") {
			inVisibleForm = true
			formFound = true
		}
		if inVisibleForm && n.Type == html.ElementNode && n.Data == "input" {
			name, typ, val := openHABInputAttrs(n)
			if name == "csrf_token" {
				csrfToken = strings.TrimSpace(val)
			} else if name == "password_repeat" {
				repeatType = typ
			}
		}
		for child := n.FirstChild; child != nil; child = child.NextSibling {
			walk(child, inVisibleForm)
		}
	}
	walk(doc, false)

	if !formFound || csrfToken == "" {
		return openHABAuthForm{}, errors.New("openHAB /auth page did not present an active form with a CSRF token")
	}
	switch repeatType {
	case "password":
		return openHABAuthForm{CSRFToken: csrfToken, FreshInstance: true}, nil
	case "hidden":
		return openHABAuthForm{CSRFToken: csrfToken, FreshInstance: false}, nil
	default:
		return openHABAuthForm{}, errors.New("openHAB /auth page did not present a recognized sign-in or first-owner form")
	}
}

func htmlHasClass(n *html.Node, want string) bool {
	for _, attr := range n.Attr {
		if attr.Key == "class" && slices.Contains(strings.Fields(attr.Val), want) {
			return true
		}
	}
	return false
}

func openHABInputAttrs(n *html.Node) (name, typ, val string) {
	for _, attr := range n.Attr {
		switch attr.Key {
		case "name":
			name = attr.Val
		case "type":
			typ = strings.ToLower(strings.TrimSpace(attr.Val))
		case "value":
			val = attr.Val
		}
	}
	return name, typ, val
}

func submitOpenHABAuthForm(
	ctx context.Context,
	session *http.Client,
	base *url.URL,
	clientOrigin, codeChallenge string,
	form openHABAuthForm,
	username, password string,
) (string, error) {
	values := openHABAuthQuery(clientOrigin, codeChallenge)
	values.Set("csrf_token", form.CSRFToken)
	values.Set("username", username)
	values.Set("password", password)
	if form.FreshInstance {
		values.Set("password_repeat", password)
	}
	encoded := []byte(values.Encode())
	defer clear(encoded)

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, base.String()+"/auth", bytes.NewReader(encoded))
	if err != nil {
		return "", errors.New("cannot construct openHAB auth submission")
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Accept", "text/html")

	resp, err := session.Do(req)
	if err != nil {
		return "", errors.New("openHAB POST /auth request failed")
	}
	defer resp.Body.Close()
	raw, readErr := io.ReadAll(io.LimitReader(resp.Body, (1<<20)+1))
	defer clear(raw)
	if readErr != nil || len(raw) > 1<<20 {
		return "", errors.New("openHAB POST /auth response exceeded its boundary")
	}
	if resp.StatusCode != http.StatusFound && resp.StatusCode != http.StatusSeeOther {
		if form.FreshInstance {
			return "", fmt.Errorf("openHAB first-owner registration was refused (HTTP %d); existing accounts and configuration were preserved", resp.StatusCode)
		}
		return "", fmt.Errorf("openHAB administrator authentication was refused (HTTP %d); existing accounts and configuration were preserved", resp.StatusCode)
	}
	location := strings.TrimSpace(resp.Header.Get("Location"))
	locURL, parseErr := url.Parse(location)
	if parseErr != nil || locURL.Scheme != base.Scheme || locURL.Host != base.Host || (locURL.Path != "" && locURL.Path != "/") {
		return "", errors.New("openHAB /auth redirect left its admitted endpoint")
	}
	if errCode := strings.TrimSpace(locURL.Query().Get("error")); errCode != "" {
		return "", fmt.Errorf("openHAB authorization returned error %q", errCode)
	}
	code := strings.TrimSpace(locURL.Query().Get("code"))
	if code == "" {
		return "", errors.New("openHAB /auth redirect did not include an authorization code")
	}
	return code, nil
}

func exchangeOpenHABToken(ctx context.Context, session *http.Client, base *url.URL, clientOrigin, code, codeVerifier string) (openHABTokenResponse, error) {
	values := url.Values{
		"grant_type":    {"authorization_code"},
		"code":          {code},
		"client_id":     {clientOrigin},
		"redirect_uri":  {clientOrigin},
		"code_verifier": {codeVerifier},
	}
	encoded := []byte(values.Encode())
	defer clear(encoded)

	var tok openHABTokenResponse
	var err error
	for attempt := range 6 {
		var status int
		status, err = openHABFormCall(ctx, session, base, "/rest/auth/token", "", encoded, &tok)
		if err == nil || (status != http.StatusNotFound && status != http.StatusServiceUnavailable) || attempt == 5 {
			break
		}
		if sleepErr := openHABSleep(ctx, 300*time.Millisecond); sleepErr != nil {
			return openHABTokenResponse{}, sleepErr
		}
	}
	if err != nil {
		return openHABTokenResponse{}, err
	}
	if strings.TrimSpace(tok.AccessToken) == "" || strings.TrimSpace(tok.RefreshToken) == "" || !strings.EqualFold(strings.TrimSpace(tok.TokenType), "Bearer") {
		return openHABTokenResponse{}, errors.New("openHAB /rest/auth/token did not issue a valid Bearer token pair")
	}
	return tok, nil
}

func verifyOpenHABAdminReadback(
	ctx context.Context,
	session *http.Client,
	base *url.URL,
	clientOrigin, accessToken string,
) (bool, error) {
	// Confirm anonymous/unauthenticated requests cannot reach administrator REST endpoints.
	if err := requireOpenHABUnauthenticatedRefusal(ctx, session, base, "/rest/services"); err != nil {
		return false, err
	}
	if err := requireOpenHABUnauthenticatedRefusal(ctx, session, base, "/rest/systeminfo"); err != nil {
		return false, err
	}

	// Verify live administrator REST access using the OAuth2 Bearer token.
	var services []json.RawMessage
	if _, err := openHABJSONGetWithStartupRetry(ctx, session, base, "/rest/services", accessToken, &services); err != nil {
		return false, fmt.Errorf("openHAB administrator /rest/services readback failed: %w", err)
	}
	var sysInfo struct {
		SystemInfo map[string]any `json:"systemInfo"`
	}
	if _, err := openHABJSONGetWithStartupRetry(ctx, session, base, "/rest/systeminfo", accessToken, &sysInfo); err != nil {
		return false, fmt.Errorf("openHAB administrator /rest/systeminfo readback failed: %w", err)
	}
	if len(sysInfo.SystemInfo) == 0 {
		return false, errors.New("openHAB /rest/systeminfo readback was empty")
	}

	// Verify the temporary OAuth2 admin session is active in openHAB.
	var sessions []struct {
		SessionID string `json:"sessionId"`
		ClientID  string `json:"clientId"`
		Scope     string `json:"scope"`
	}
	if _, err := openHABJSONGetWithStartupRetry(ctx, session, base, "/rest/auth/sessions", accessToken, &sessions); err != nil {
		return false, fmt.Errorf("openHAB /rest/auth/sessions readback failed: %w", err)
	}
	activeSession := false
	for _, s := range sessions {
		if s.ClientID == clientOrigin && s.Scope == "admin" && strings.TrimSpace(s.SessionID) != "" {
			activeSession = true
			break
		}
	}
	if !activeSession {
		return false, errors.New("openHAB /rest/auth/sessions did not show the active administrator session")
	}

	// Read back Main UI setup wizard completion without mutating regional/add-on settings.
	// Confirm the ui:page namespace is serving so a 404 on overview unambiguously means
	// the Main UI wizard has not created the overview page yet.
	var pages []json.RawMessage
	if _, err := openHABJSONGetWithStartupRetry(ctx, session, base, "/rest/ui/components/ui:page", accessToken, &pages); err != nil {
		return false, fmt.Errorf("openHAB /rest/ui/components/ui:page readback failed: %w", err)
	}
	var overview struct {
		UID string `json:"uid"`
	}
	status, err := openHABJSONCall(ctx, session, http.MethodGet, base, "/rest/ui/components/ui:page/overview", accessToken, nil, &overview)
	if err != nil {
		if status == http.StatusNotFound {
			return false, nil
		}
		return false, fmt.Errorf("openHAB Main UI overview page readback failed: %w", err)
	}
	if strings.TrimSpace(overview.UID) != "overview" {
		return false, errors.New("openHAB Main UI overview page readback returned an unexpected component UID")
	}
	return true, nil
}

func requireOpenHABUnauthenticatedRefusal(ctx context.Context, session *http.Client, base *url.URL, path string) error {
	for attempt := range 6 {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, base.String()+path, nil)
		if err != nil {
			return errors.New("cannot construct openHAB unauthenticated protection check")
		}
		req.Header.Set("Accept", "application/json")
		resp, err := session.Do(req)
		if err != nil {
			return fmt.Errorf("openHAB unauthenticated protection check %s failed", path)
		}
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 1<<16))
		resp.Body.Close()
		if resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden {
			return nil
		}
		if (resp.StatusCode == http.StatusNotFound || resp.StatusCode == http.StatusServiceUnavailable) && attempt < 5 {
			if sleepErr := openHABSleep(ctx, 300*time.Millisecond); sleepErr != nil {
				return sleepErr
			}
			continue
		}
		return fmt.Errorf("openHAB administrator REST endpoint %s did not refuse unauthenticated access (HTTP %d)", path, resp.StatusCode)
	}
	return fmt.Errorf("openHAB administrator REST endpoint %s did not become ready for unauthenticated check", path)
}

func logoutOpenHABSession(ctx context.Context, session *http.Client, base *url.URL, accessToken, refreshToken string) error {
	values := url.Values{"refresh_token": {refreshToken}}
	encoded := []byte(values.Encode())
	defer clear(encoded)
	var err error
	for attempt := range 6 {
		var status int
		var isJSONError bool
		status, isJSONError, err = openHABFormCallWithType(ctx, session, base, "/rest/auth/logout", accessToken, encoded, nil)
		if err == nil {
			return nil
		}
		// Only retry transient JAX-RS whiteboard 404/503 reloads (non-JSON Jetty response),
		// never an explicit JSON 404 ("Session not found") from TokenResource.
		if ((status == http.StatusNotFound && !isJSONError) || status == http.StatusServiceUnavailable) && attempt < 5 {
			if sleepErr := openHABSleep(ctx, 300*time.Millisecond); sleepErr != nil {
				return fmt.Errorf("openHAB temporary session logout failed: %w", sleepErr)
			}
			continue
		}
		break
	}
	return fmt.Errorf("openHAB temporary session logout failed: %w", err)
}

func openHABJSONGetWithStartupRetry(ctx context.Context, session *http.Client, base *url.URL, path, bearerToken string, out any) (int, error) {
	var status int
	var err error
	for attempt := range 6 {
		status, err = openHABJSONCall(ctx, session, http.MethodGet, base, path, bearerToken, nil, out)
		if err == nil || (status != http.StatusNotFound && status != http.StatusServiceUnavailable) || attempt == 5 {
			break
		}
		if sleepErr := openHABSleep(ctx, 300*time.Millisecond); sleepErr != nil {
			return 0, sleepErr
		}
	}
	return status, err
}

func openHABSleep(ctx context.Context, d time.Duration) error {
	timer := time.NewTimer(d)
	select {
	case <-ctx.Done():
		timer.Stop()
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}

func openHABJSONCall(ctx context.Context, session *http.Client, method string, base *url.URL, path, bearerToken string, payload any, out any) (int, error) {
	var body []byte
	if payload != nil {
		var err error
		body, err = json.Marshal(payload)
		if err != nil {
			return 0, errors.New("cannot construct openHAB JSON request")
		}
		defer clear(body)
	}
	var reader io.Reader
	if body != nil {
		reader = bytes.NewReader(body)
	}
	req, err := http.NewRequestWithContext(ctx, method, base.String()+path, reader)
	if err != nil {
		return 0, errors.New("cannot construct openHAB REST request")
	}
	req.Header.Set("Accept", "application/json")
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if bearerToken != "" {
		req.Header.Set("Authorization", "Bearer "+bearerToken)
	}
	resp, err := session.Do(req)
	if err != nil {
		return 0, fmt.Errorf("openHAB %s %s request failed", method, path)
	}
	defer resp.Body.Close()
	raw, readErr := io.ReadAll(io.LimitReader(resp.Body, (1<<20)+1))
	defer clear(raw)
	if readErr != nil || len(raw) > 1<<20 {
		return resp.StatusCode, errors.New("openHAB REST response exceeded its boundary")
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return resp.StatusCode, fmt.Errorf("openHAB %s %s refused (HTTP %d)", method, path, resp.StatusCode)
	}
	if out != nil && json.Unmarshal(raw, out) != nil {
		return resp.StatusCode, errOpenHABInvalidJSON
	}
	return resp.StatusCode, nil
}

func openHABFormCall(ctx context.Context, session *http.Client, base *url.URL, path, bearerToken string, encoded []byte, out any) (int, error) {
	status, _, err := openHABFormCallWithType(ctx, session, base, path, bearerToken, encoded, out)
	return status, err
}

func openHABFormCallWithType(ctx context.Context, session *http.Client, base *url.URL, path, bearerToken string, encoded []byte, out any) (int, bool, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, base.String()+path, bytes.NewReader(encoded))
	if err != nil {
		return 0, false, errors.New("cannot construct openHAB form request")
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Accept", "application/json")
	if bearerToken != "" {
		req.Header.Set("Authorization", "Bearer "+bearerToken)
	}
	resp, err := session.Do(req)
	if err != nil {
		return 0, false, fmt.Errorf("openHAB POST %s request failed", path)
	}
	defer resp.Body.Close()
	raw, readErr := io.ReadAll(io.LimitReader(resp.Body, (1<<20)+1))
	defer clear(raw)
	if readErr != nil || len(raw) > 1<<20 {
		return resp.StatusCode, false, errors.New("openHAB POST response exceeded its boundary")
	}
	isJSON := strings.Contains(strings.ToLower(resp.Header.Get("Content-Type")), "application/json")
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return resp.StatusCode, isJSON, fmt.Errorf("openHAB POST %s refused (HTTP %d)", path, resp.StatusCode)
	}
	if out != nil && json.Unmarshal(raw, out) != nil {
		return resp.StatusCode, isJSON, errors.New("openHAB POST response was invalid")
	}
	return resp.StatusCode, isJSON, nil
}
