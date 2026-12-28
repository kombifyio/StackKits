package appsetup

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"io"
	"log/slog"
	"net/http"
	"net/mail"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/kombifyio/stackkits/internal/architecturev2renderer"
)

// VaultwardenPinnedVersion is the release admitted by the native
// Vaultwarden workload. The adapter refuses to mutate another release.
var VaultwardenPinnedVersion = architecturev2renderer.VaultwardenRelease

const (
	vaultwardenResponseBodyLimit = 256 << 10
	vaultwardenOverviewLimit     = 8 << 20
	vaultwardenSetupTimeout      = 3 * time.Minute
	vaultwardenCleanupTimeout    = 5 * time.Second
)

// VaultwardenOwnerRequest contains only the explicit owner invitation input.
// AdminToken is resolved from the signed Apply/deployment custody by the
// caller, used for this bounded operation, and never copied into a result.
type VaultwardenOwnerRequest struct {
	Email           string
	AdminToken      []byte
	ExpectedVersion string
	// SSOIdentifier is the owner's current issuer and Pocket ID subject. When
	// set, an account of the same subject under another address is found before
	// anybody is invited, and a link at an earlier issuer is released.
	SSOIdentifier string
	// ReconcileInvitation fences the invitation effect around exact owner
	// readback. The observer returns an empty account ID only when absent.
	ReconcileInvitation func(context.Context, func(context.Context) (string, error), func(context.Context) error) error
}

// VaultwardenOwnerResult is a secret-free observation of the administrator
// invitation state. It deliberately does not claim personal login,
// encryption-key setup, or client usability.
type VaultwardenOwnerResult struct {
	UserID             string `json:"userId"`
	UserEnabled        bool   `json:"userEnabled"`
	AdminLoginVerified bool   `json:"adminLoginVerified"`
	Preparation        string `json:"preparation"`
	Version            string `json:"version"`

	session *vaultwardenAdminSession
}

// BootstrapVaultwardenOwner authenticates the exact owner-custodied admin
// session, checks the pinned API/config identity, and invites the requested
// email only when no server-side user exists and no other account belongs to the
// owner's sign-in. Existing invited or registered users are read back and never
// reinvited. The admin session must be cleaned up by the caller through Cleanup
// before setup evidence is persisted.
func BootstrapVaultwardenOwner(
	ctx context.Context,
	client *http.Client,
	baseURL string,
	request VaultwardenOwnerRequest,
) (result VaultwardenOwnerResult, returnErr error) {
	if ctx == nil {
		ctx = context.Background()
	}
	setupCtx, cancel := context.WithTimeout(ctx, vaultwardenSetupTimeout)
	defer cancel()
	ctx = setupCtx

	baseURL, err := normalizeVaultwardenBaseURL(baseURL)
	if err != nil {
		return result, err
	}
	email, err := normalizeVaultwardenEmail(request.Email)
	if err != nil {
		return result, err
	}
	if len(request.AdminToken) == 0 {
		return result, errors.New("Vaultwarden owner invitation requires the owner-custodied admin token")
	}
	// An empty expectation admits whichever catalog-admitted release runs.
	expectedVersion := strings.TrimSpace(request.ExpectedVersion)
	if expectedVersion != "" && !vaultwardenReleaseAdmitted(expectedVersion) {
		return result, fmt.Errorf("Vaultwarden owner invitation is bound to an admitted application version, not %q", expectedVersion)
	}

	if client == nil || client.Transport == nil {
		return result, errors.New("Vaultwarden setup requires the already-admitted application HTTP client")
	}
	client = cloneVaultwardenHTTPClient(client)

	var session *vaultwardenAdminSession
	defer func() {
		if returnErr == nil || session == nil {
			return
		}
		cleanupErr := session.cleanup(context.Background())
		session.clear()
		session = nil
		if cleanupErr != nil {
			returnErr = errors.Join(returnErr, errors.New("Vaultwarden admin session cleanup failed"))
		}
	}()

	var version string
	if err := vaultwardenJSONRequest(ctx, client, baseURL, http.MethodGet, "/api/version", nil, nil, &version); err != nil {
		return result, fmt.Errorf("read Vaultwarden release: %w", err)
	}
	version = strings.TrimSpace(version)
	if (expectedVersion != "" && version != expectedVersion) || !vaultwardenReleaseAdmitted(version) {
		return result, fmt.Errorf("Vaultwarden release %q differs from the admitted version %q", version, expectedVersion)
	}
	var config vaultwardenConfigReadback
	if err := vaultwardenJSONRequest(ctx, client, baseURL, http.MethodGet, "/api/config", nil, nil, &config); err != nil {
		return result, fmt.Errorf("read Vaultwarden API configuration: %w", err)
	}
	// The exact release is bound by /api/version above. The advertised Bitwarden
	// client-compatibility version moves with each release and adds no identity.
	if config.Server.Name != "Vaultwarden" || config.Server.URL != "https://github.com/dani-garcia/vaultwarden" {
		return result, errors.New("Vaultwarden API configuration is not the pinned source")
	}

	cookies, loginErr := vaultwardenAdminLogin(ctx, client, baseURL, request.AdminToken)
	if len(cookies) > 0 {
		// Claim the allowlisted session cookie before inspecting the response
		// body or status so every issued session is cleaned up on failure.
		session = &vaultwardenAdminSession{client: client, baseURL: baseURL, cookies: cookies}
	}
	if loginErr != nil {
		return result, loginErr
	}
	if session == nil {
		return result, errors.New("Vaultwarden admin login did not return its authenticated session cookie")
	}
	// The public disableUserRegistration flag only hides the registration link.
	// With invitations and no SMTP it is false even when public signups are closed.
	// Read the effective policy from the masked authenticated diagnostics instead.
	var signupPolicy struct {
		Allowed *bool   `json:"signups_allowed"`
		Domains *string `json:"signups_domains_whitelist"`
	}
	if err := vaultwardenJSONRequest(ctx, client, baseURL, http.MethodGet, "/admin/diagnostics/config", nil, session.cookies, &signupPolicy); err != nil {
		return result, errors.New("read Vaultwarden effective signup policy failed")
	}
	if signupPolicy.Allowed == nil || *signupPolicy.Allowed || signupPolicy.Domains == nil || strings.TrimSpace(*signupPolicy.Domains) != "" {
		return result, errors.New("Vaultwarden owner invitation requires closed public signups without domain exceptions")
	}

	if request.ReconcileInvitation == nil {
		return result, errors.New("Vaultwarden owner invitation requires a setup checkpoint")
	}
	var (
		user           vaultwardenUserReadback
		identity       uuid.UUID
		preparation    string
		atOwnerAddress bool
		links          vaultwardenOwnerLinks
		linkErr        error
	)
	observe := func(ctx context.Context) (string, error) {
		var found bool
		user, found, err = vaultwardenReadUser(ctx, session, "by-mail/"+email)
		if err != nil {
			return "", err
		}
		atOwnerAddress = found
		links, linkErr = readVaultwardenOwnerLinks(ctx, session, request.SSOIdentifier)
		if linkErr != nil && !found {
			// A second account could strand the owner's existing vault.
			return "", linkErr
		}
		if other := links.otherAccount(user.ID); other != "" {
			if links.accounts[other] == request.SSOIdentifier {
				slog.Warn("the owner's vault account carries another address than the homelab; single sign-on keeps opening that account and nobody is invited")
			} else {
				slog.Warn("the owner's vault account carries another address than the homelab and is linked to an earlier sign-in address; single sign-on opens another, empty account. Open the vault with its email and master password, set its email to the owner's address again (delete an empty account that already holds it first) and run `stackkit apply`")
			}
			if !found {
				user, found, err = vaultwardenReadUser(ctx, session, other)
				if err != nil {
					return "", err
				}
				if !found {
					return "", errors.New("Vaultwarden did not return the account linked to the owner's sign-in")
				}
			}
		}
		if !found {
			return "", nil
		}
		if user.UserEnabled == nil || !*user.UserEnabled {
			return "", errors.New("the requested Vaultwarden owner exists but is disabled")
		}
		identity, err = uuid.Parse(strings.TrimSpace(user.ID))
		if err != nil || identity == uuid.Nil || user.Status == nil {
			return "", errors.New("Vaultwarden owner readback omitted the bounded identity state")
		}
		if atOwnerAddress && user.Email != nil && !strings.EqualFold(strings.TrimSpace(*user.Email), email) {
			return "", errors.New("Vaultwarden owner readback differs from the requested owner")
		}
		preparation, err = vaultwardenPreparation(*user.Status)
		return identity.String(), err
	}
	invite := func(ctx context.Context) error {
		err := vaultwardenInviteUser(ctx, session, email)
		if errors.Is(err, errVaultwardenUserAlreadyExists) {
			return nil
		}
		return err
	}
	if err := request.ReconcileInvitation(ctx, observe, invite); err != nil {
		return result, err
	}
	if identity == uuid.Nil || user.UserEnabled == nil || !*user.UserEnabled {
		return result, errors.New("Vaultwarden owner invitation completed without verified owner identity")
	}
	if linkErr == nil && atOwnerAddress {
		linkErr = links.releaseMoved(ctx, session, user.ID)
	}
	if linkErr != nil {
		slog.Warn("the vault may refuse single sign-on after the homelab's sign-in address changed; the email and master password still open it, and the next apply tries again", "error", linkErr)
	}

	result = VaultwardenOwnerResult{
		UserID:             identity.String(),
		UserEnabled:        *user.UserEnabled,
		AdminLoginVerified: true,
		Preparation:        preparation,
		Version:            version,
		session:            session,
	}
	session = nil
	return result, nil
}

// Cleanup requests Vaultwarden's admin logout, then clears the temporary
// cookie value held in memory. The admin JWT is stateless in Vaultwarden, so
// this does not claim server-side token revocation. The extra arguments
// preserve the existing appsetup adapter shape; the authenticated session is
// bound to the client and URL admitted above.
func (r *VaultwardenOwnerResult) Cleanup(ctx context.Context, _ *http.Client, _ string) error {
	if r == nil || r.session == nil {
		return nil
	}
	session := r.session
	r.session = nil
	defer session.clear()
	return session.cleanup(ctx)
}

type vaultwardenAdminSession struct {
	client  *http.Client
	baseURL string
	cookies []vaultwardenCookie
}

type vaultwardenCookie struct {
	name  string
	value string
}

func (s *vaultwardenAdminSession) cleanup(ctx context.Context) error {
	if s == nil || s.client == nil || s.baseURL == "" || len(s.cookies) == 0 {
		return nil
	}
	if ctx == nil {
		ctx = context.Background()
	}
	cleanupCtx, cancel := context.WithTimeout(ctx, vaultwardenCleanupTimeout)
	defer cancel()
	endpoint, err := vaultwardenEndpointURL(s.baseURL, "/admin/logout")
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(cleanupCtx, http.MethodGet, endpoint, nil)
	if err != nil {
		return err
	}
	for _, cookie := range s.cookies {
		req.AddCookie(&http.Cookie{Name: cookie.name, Value: cookie.value})
	}
	resp, err := s.client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if err := discardVaultwardenBody(resp.Body); err != nil {
		return err
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 400 {
		return fmt.Errorf("Vaultwarden admin logout returned HTTP %d", resp.StatusCode)
	}
	return nil
}

func (s *vaultwardenAdminSession) clear() {
	if s == nil {
		return
	}
	for index := range s.cookies {
		s.cookies[index].name = ""
		s.cookies[index].value = ""
	}
	s.cookies = nil
	s.client = nil
	s.baseURL = ""
}

type vaultwardenConfigReadback struct {
	Server struct {
		Name string `json:"name"`
		URL  string `json:"url"`
	} `json:"server"`
}

type vaultwardenUserReadback struct {
	ID          string  `json:"id"`
	Email       *string `json:"email,omitempty"`
	Status      *int    `json:"_status"`
	UserEnabled *bool   `json:"userEnabled"`
}

var errVaultwardenUserAlreadyExists = errors.New("Vaultwarden owner already exists")

// The admin endpoint can refuse a burst of sign-ins before any invitation
// is attempted. Report a delay without copying untrusted headers into a receipt.
func vaultwardenAdminRateLimit(header string, now time.Time) error {
	wait := "for the configured admin sign-in window to reopen"
	raw := strings.TrimSpace(header)
	if len(raw) > 0 && len(raw) <= 64 {
		var delay time.Duration
		if seconds, err := strconv.ParseUint(raw, 10, 32); err == nil {
			delay = time.Duration(seconds) * time.Second
		} else if after, err := http.ParseTime(raw); err == nil {
			delay = after.Sub(now)
		}
		if delay > 0 && delay <= 24*time.Hour {
			rounded := (delay + time.Second - 1) / time.Second * time.Second
			wait = "at least " + rounded.String()
		}
	}
	return fmt.Errorf("Vaultwarden limited admin sign-ins (HTTP 429). Wait %s before retrying Vault setup", wait)
}

func vaultwardenAdminLogin(ctx context.Context, client *http.Client, baseURL string, token []byte) ([]vaultwardenCookie, error) {
	values := url.Values{"token": {string(token)}}
	resp, err := vaultwardenRequest(ctx, client, baseURL, http.MethodPost, "/admin", strings.NewReader(values.Encode()), "application/x-www-form-urlencoded", nil)
	if err != nil {
		if resp != nil {
			cookies := vaultwardenAdminCookies(resp)
			_ = discardVaultwardenBody(resp.Body)
			_ = resp.Body.Close()
			return cookies, errors.New("Vaultwarden admin login request failed")
		}
		return nil, errors.New("Vaultwarden admin login request failed")
	}
	defer resp.Body.Close()
	cookies := vaultwardenAdminCookies(resp)
	if err := discardVaultwardenBody(resp.Body); err != nil {
		return cookies, errors.New("Vaultwarden admin login response was not bounded")
	}
	if resp.StatusCode == http.StatusTooManyRequests {
		return cookies, vaultwardenAdminRateLimit(resp.Header.Get("Retry-After"), time.Now())
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return cookies, fmt.Errorf("Vaultwarden admin login returned HTTP %d", resp.StatusCode)
	}
	if len(cookies) == 0 {
		return cookies, errors.New("Vaultwarden admin login did not return its authenticated session cookie")
	}
	return cookies, nil
}

func vaultwardenAdminCookies(resp *http.Response) []vaultwardenCookie {
	if resp == nil {
		return nil
	}
	var cookies []vaultwardenCookie
	for _, cookie := range resp.Cookies() {
		if cookie.Name == "VW_ADMIN" && cookie.Value != "" {
			cookies = append(cookies, vaultwardenCookie{name: cookie.Name, value: cookie.Value})
		}
	}
	return cookies
}

// vaultwardenReadUser reads one account by its ID or by "by-mail/<address>".
func vaultwardenReadUser(ctx context.Context, session *vaultwardenAdminSession, account string) (vaultwardenUserReadback, bool, error) {
	resp, err := session.request(ctx, http.MethodGet, "/admin/users/"+account, nil, "")
	if err != nil {
		return vaultwardenUserReadback{}, false, errors.New("read Vaultwarden owner invitation state failed")
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusNotFound {
		if err := discardVaultwardenBody(resp.Body); err != nil {
			return vaultwardenUserReadback{}, false, err
		}
		return vaultwardenUserReadback{}, false, nil
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		_ = discardVaultwardenBody(resp.Body)
		return vaultwardenUserReadback{}, false, fmt.Errorf("Vaultwarden owner readback returned HTTP %d", resp.StatusCode)
	}
	var user vaultwardenUserReadback
	if err := decodeVaultwardenJSON(resp.Body, &user); err != nil {
		return vaultwardenUserReadback{}, false, errors.New("Vaultwarden owner readback was not a bounded allowlisted JSON result")
	}
	return user, true, nil
}

var (
	vaultwardenOverviewUser       = regexp.MustCompile(`data-vw-user-uuid="([^"]*)"`)
	vaultwardenOverviewIdentifier = regexp.MustCompile(`<span class="d-block text-break text-wrap">([^<]*)</span>`)
)

// vaultwardenOwnerLinks holds the accounts and their sign-in links as Vaultwarden
// shows them, next to the owner's current link.
type vaultwardenOwnerLinks struct {
	identifier string            // current issuer and subject of the owner
	subject    string            // "/" and the owner's subject
	accounts   map[string]string // account ID to issuer and subject, empty without a link
}

// readVaultwardenOwnerLinks reads the sign-in link of every account from the
// user page, the only place Vaultwarden shows them. A page that does not show
// them is an error, never "no link".
func readVaultwardenOwnerLinks(ctx context.Context, session *vaultwardenAdminSession, identifier string) (vaultwardenOwnerLinks, error) {
	separator := strings.LastIndex(identifier, "/")
	if separator <= 0 || separator == len(identifier)-1 {
		return vaultwardenOwnerLinks{}, nil
	}
	resp, err := session.request(ctx, http.MethodGet, "/admin/users/overview", nil, "")
	if err != nil {
		return vaultwardenOwnerLinks{}, errors.New("read the Vaultwarden sign-in links failed")
	}
	defer resp.Body.Close()
	page, err := io.ReadAll(io.LimitReader(resp.Body, vaultwardenOverviewLimit+1))
	if err != nil || resp.StatusCode != http.StatusOK || len(page) > vaultwardenOverviewLimit {
		return vaultwardenOwnerLinks{}, fmt.Errorf("Vaultwarden user page returned HTTP %d without a bounded result", resp.StatusCode)
	}
	if !bytes.Contains(page, []byte(`class="vw-sso-identifier"`)) {
		return vaultwardenOwnerLinks{}, errors.New("Vaultwarden user page does not show the sign-in links")
	}
	links := vaultwardenOwnerLinks{identifier: identifier, subject: identifier[separator:], accounts: map[string]string{}}
	for _, row := range strings.Split(string(page), "<tr>") {
		user, link := vaultwardenOverviewUser.FindStringSubmatch(row), vaultwardenOverviewIdentifier.FindStringSubmatch(row)
		if user == nil {
			continue
		}
		if _, err := uuid.Parse(user[1]); err != nil || link == nil {
			return vaultwardenOwnerLinks{}, errors.New("Vaultwarden user page shows an account without its sign-in link")
		}
		links.accounts[user[1]] = strings.TrimSpace(html.UnescapeString(link[1]))
	}
	return links, nil
}

// otherAccount returns an account that belongs to the owner's subject but is
// not the given one. The current link wins over one at an earlier issuer.
func (l vaultwardenOwnerLinks) otherAccount(userID string) string {
	other := ""
	for account, link := range l.accounts {
		if account == userID || !strings.HasSuffix(link, l.subject) {
			continue
		}
		if link == l.identifier {
			return account
		}
		other = account
	}
	return other
}

// releaseMoved lets the owner sign in again after the homelab's sign-in address
// changed. Vaultwarden remembers a person as issuer and subject and refuses the
// same person from the new issuer. Only a link of the owner's own subject at
// another issuer is released; the next sign-in links the account again through
// the confirmed address. A link of any other subject stays, so an account never
// passes to another person. An account under another address keeps its link too:
// released, the next sign-in would open a new, empty account.
func (l vaultwardenOwnerLinks) releaseMoved(ctx context.Context, session *vaultwardenAdminSession, userID string) error {
	if l.subject == "" {
		return nil
	}
	link, shown := l.accounts[userID]
	if !shown {
		return errors.New("Vaultwarden user page does not show the owner's account")
	}
	if link == "" || link == l.identifier {
		return nil
	}
	if !strings.HasSuffix(link, l.subject) {
		slog.Warn("the owner's vault account is linked to another sign-in, so single sign-on is refused; the email and master password open it")
		return nil
	}
	released, err := session.request(ctx, http.MethodDelete, "/admin/users/"+userID+"/sso", nil, "application/json")
	if err != nil {
		return errors.New("release the earlier Vaultwarden sign-in link failed")
	}
	defer released.Body.Close()
	if err := discardVaultwardenBody(released.Body); err != nil {
		return err
	}
	if released.StatusCode < 200 || released.StatusCode >= 300 {
		return fmt.Errorf("release of the earlier Vaultwarden sign-in link returned HTTP %d", released.StatusCode)
	}
	return nil
}

// VaultwardenInvitationHTTPError is the status returned by the invitation
// endpoint. The caller uses it to distinguish rejection from uncertain dispatch.
type VaultwardenInvitationHTTPError struct {
	Status int
}

func (err *VaultwardenInvitationHTTPError) Error() string {
	return fmt.Sprintf("Vaultwarden owner invitation returned HTTP %d", err.Status)
}

func vaultwardenInviteUser(ctx context.Context, session *vaultwardenAdminSession, email string) error {
	payload, err := json.Marshal(struct {
		Email string `json:"email"`
	}{Email: email})
	if err != nil {
		return err
	}
	resp, err := session.request(ctx, http.MethodPost, "/admin/invite", bytes.NewReader(payload), "application/json")
	if err != nil {
		return errors.New("Vaultwarden owner invitation request failed")
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusConflict {
		return errVaultwardenUserAlreadyExists
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return &VaultwardenInvitationHTTPError{Status: resp.StatusCode}
	}
	return discardVaultwardenBody(resp.Body)
}

func (s *vaultwardenAdminSession) request(ctx context.Context, method, path string, body io.Reader, contentType string) (*http.Response, error) {
	return vaultwardenRequest(ctx, s.client, s.baseURL, method, path, body, contentType, s.cookies)
}

func vaultwardenJSONRequest(ctx context.Context, client *http.Client, baseURL, method, path string, body io.Reader, cookies []vaultwardenCookie, out any) error {
	resp, err := vaultwardenRequest(ctx, client, baseURL, method, path, body, "", cookies)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		_ = discardVaultwardenBody(resp.Body)
		return fmt.Errorf("Vaultwarden %s returned HTTP %d", method, resp.StatusCode)
	}
	if out == nil {
		return discardVaultwardenBody(resp.Body)
	}
	return decodeVaultwardenJSON(resp.Body, out)
}

func vaultwardenRequest(ctx context.Context, client *http.Client, baseURL, method, path string, body io.Reader, contentType string, cookies []vaultwardenCookie) (*http.Response, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	endpoint, err := vaultwardenEndpointURL(baseURL, path)
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, method, endpoint, body)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "application/json")
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}
	for _, cookie := range cookies {
		req.AddCookie(&http.Cookie{Name: cookie.name, Value: cookie.value})
	}
	return client.Do(req)
}

func decodeVaultwardenJSON(body io.Reader, out any) error {
	limited := &io.LimitedReader{R: body, N: vaultwardenResponseBodyLimit + 1}
	decoder := json.NewDecoder(limited)
	if err := decoder.Decode(out); err != nil {
		return err
	}
	var trailing struct{}
	if err := decoder.Decode(&trailing); !errors.Is(err, io.EOF) {
		return errors.New("Vaultwarden response had trailing JSON")
	}
	if limited.N <= 0 {
		return errors.New("Vaultwarden response exceeded the bounded setup limit")
	}
	return nil
}

func discardVaultwardenBody(body io.Reader) error {
	read, err := io.Copy(io.Discard, io.LimitReader(body, vaultwardenResponseBodyLimit+1))
	if err != nil {
		return err
	}
	if read > vaultwardenResponseBodyLimit {
		return errors.New("Vaultwarden response exceeded the bounded setup limit")
	}
	return nil
}

func vaultwardenPreparation(status int) (string, error) {
	switch status {
	case 0:
		return "owner-registered", nil
	case 1:
		return "owner-invited", nil
	default:
		return "", errors.New("Vaultwarden owner readback returned an unsupported account state")
	}
}

func normalizeVaultwardenBaseURL(raw string) (string, error) {
	trimmed := strings.TrimRight(strings.TrimSpace(raw), "/")
	u, err := url.Parse(trimmed)
	if err != nil || u.Scheme == "" || u.Host == "" {
		return "", errors.New("Vaultwarden setup requires an absolute HTTP(S) URL")
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return "", errors.New("Vaultwarden setup accepts only HTTP(S) URLs")
	}
	if u.User != nil || u.RawQuery != "" || u.Fragment != "" {
		return "", errors.New("Vaultwarden setup URL cannot contain credentials, query, or fragment data")
	}
	u.Path = strings.TrimRight(u.Path, "/")
	u.RawPath = ""
	return strings.TrimRight(u.String(), "/"), nil
}

func vaultwardenEndpointURL(baseURL, path string) (string, error) {
	if path == "" || !strings.HasPrefix(path, "/") {
		return "", errors.New("Vaultwarden setup endpoint must be an absolute path")
	}
	u, err := url.Parse(baseURL)
	if err != nil || u.Scheme == "" || u.Host == "" || u.User != nil {
		return "", errors.New("Vaultwarden setup endpoint has an invalid base URL")
	}
	u.Path = strings.TrimRight(u.Path, "/") + path
	u.RawPath = ""
	u.RawQuery = ""
	u.Fragment = ""
	return u.String(), nil
}

func normalizeVaultwardenEmail(raw string) (string, error) {
	email := strings.ToLower(strings.TrimSpace(raw))
	parsed, err := mail.ParseAddress(email)
	if err != nil || parsed.Address != email || len(email) > 254 || strings.ContainsAny(email, "/?#%\\") ||
		strings.IndexFunc(email, func(r rune) bool { return r <= ' ' || r > 126 }) >= 0 {
		return "", errors.New("Vaultwarden owner invitation requires one valid email address")
	}
	return email, nil
}

func cloneVaultwardenHTTPClient(client *http.Client) *http.Client {
	clone := *client
	if clone.Timeout <= 0 || clone.Timeout > 20*time.Second {
		clone.Timeout = 20 * time.Second
	}
	// Keep redirects as responses so logout's documented 303 can be consumed;
	// every setup request rejects 3xx before it can become a new authority.
	clone.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	// The admitted runtime client does not need a cookie jar for this action;
	// keep the admin cookie only in the short-lived, explicitly cleaned session.
	clone.Jar = nil
	return &clone
}

// vaultwardenReleaseAdmitted reports a release Vaultwarden may run.
func vaultwardenReleaseAdmitted(version string) bool {
	return releaseAdmitted("stackkits-vaultwarden-runtime", VaultwardenPinnedVersion, version)
}
