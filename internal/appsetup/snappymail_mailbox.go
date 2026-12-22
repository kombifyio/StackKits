package appsetup

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"strings"
	"time"
	"unicode"
)

// SnappyMailMailboxLoginAction stores the owner's mail servers as the
// SnappyMail domain of the mailbox address and verifies a real login.
const SnappyMailMailboxLoginAction = "snappymail-mailbox-login"

const (
	snappyMailResponseBodyLimit = 1 << 20
	snappyMailSetupTimeout      = 2 * time.Minute
	// snappyMailJSONPath is the upstream client's JSON endpoint
	// (serverRequest('Json') in dev/Common/Links.js).
	snappyMailJSONPath = "/?/Json/&q[]=/0/"
)

// SnappyMailMailboxDomain returns the lower-case domain of a mailbox address.
// SnappyMail selects the server configuration by this domain, so the setup
// stores the owner's servers under exactly this name.
func SnappyMailMailboxDomain(email string) (string, error) {
	email = strings.TrimSpace(email)
	at := strings.LastIndexByte(email, '@')
	if at < 1 || at == len(email)-1 || len(email) > 320 || strings.IndexFunc(email, unicode.IsControl) >= 0 || strings.ContainsAny(email, " \t\"'\\") {
		return "", errors.New("email must be the full mailbox address, for example me@example.com")
	}
	domain, err := normalizeRoundcubeMailHost(email[at+1:])
	if err != nil || !strings.Contains(domain, ".") || strings.Trim(domain, "0123456789.") == "" {
		return "", errors.New("email must end in the mailbox's domain name, for example me@example.com")
	}
	return domain, nil
}

// SnappyMailMailboxLoginRequest is the private owner input for one bounded
// login check. Password is used for the login request only and is never
// logged, returned or persisted. IMAP only names the mailbox reference.
type SnappyMailMailboxLoginRequest struct {
	IMAP            RoundcubeMailboxEndpoint
	Email           string
	Password        string
	ExpectedRelease string
}

// SnappyMailMailboxLoginResult is secret-free. MailboxRef is a digest of the
// server and account so lifecycle evidence never records the address itself.
type SnappyMailMailboxLoginResult struct {
	MailboxRef string
	Version    string
}

type snappyMailAppData struct {
	Auth   bool `json:"Auth"`
	System struct {
		Version string `json:"version"`
		Token   string `json:"token"`
	} `json:"System"`
}

type snappyMailJSONResponse struct {
	Action string          `json:"Action"`
	Result json.RawMessage `json:"Result"`
	Code   int             `json:"code"`
}

// VerifySnappyMailMailboxLogin signs in to the owner's existing mailbox through
// SnappyMail's own JSON login with its connection token, succeeds only when
// SnappyMail reports an authenticated session, then signs out and confirms the
// session has ended. SnappyMail connects only to the servers stored for the
// mailbox domain; the login carries no server.
func VerifySnappyMailMailboxLogin(ctx context.Context, client *http.Client, baseURL string, request SnappyMailMailboxLoginRequest) (SnappyMailMailboxLoginResult, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	ctx, cancel := context.WithTimeout(ctx, snappyMailSetupTimeout)
	defer cancel()
	email := strings.TrimSpace(request.Email)
	if _, err := SnappyMailMailboxDomain(email); err != nil {
		return SnappyMailMailboxLoginResult{}, err
	}
	if request.Password == "" || len(request.Password) > 1024 {
		return SnappyMailMailboxLoginResult{}, errors.New("password must be the mailbox password")
	}
	release := strings.TrimPrefix(strings.TrimSpace(request.ExpectedRelease), "v")
	if release == "" {
		return SnappyMailMailboxLoginResult{}, errors.New("SnappyMail setup requires the admitted release")
	}
	base, err := url.Parse(strings.TrimRight(baseURL, "/"))
	if err != nil || base.Scheme == "" || base.Host == "" {
		return SnappyMailMailboxLoginResult{}, errors.New("SnappyMail setup requires the admitted application endpoint")
	}
	if client == nil || client.Transport == nil {
		return SnappyMailMailboxLoginResult{}, errors.New("SnappyMail setup requires the already-admitted application HTTP client")
	}
	jar, err := cookiejar.New(nil)
	if err != nil {
		return SnappyMailMailboxLoginResult{}, err
	}
	session := &snappyMailSession{base: base, client: &http.Client{
		Transport: client.Transport, Timeout: client.Timeout, Jar: jar,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}}

	appData, err := session.appData(ctx)
	if err != nil {
		return SnappyMailMailboxLoginResult{}, err
	}
	if appData.Auth {
		return SnappyMailMailboxLoginResult{}, errors.New("a new SnappyMail verification session is unexpectedly signed in")
	}
	// The image tag can add a rebuild suffix to the upstream release
	// (v3.3.3.1 carries SnappyMail 3.3.3).
	version := appData.System.Version
	if version == "" || (release != version && !strings.HasPrefix(release, version+".")) {
		return SnappyMailMailboxLoginResult{}, fmt.Errorf("running SnappyMail version differs from the admitted release %q", request.ExpectedRelease)
	}
	token := appData.System.Token
	if token == "" || len(token) > 256 {
		return SnappyMailMailboxLoginResult{}, errors.New("SnappyMail issued no connection token")
	}

	login, err := session.action(ctx, token, map[string]any{"Action": "Login", "Email": email, "Password": request.Password})
	if err != nil {
		return SnappyMailMailboxLoginResult{}, fmt.Errorf("submit the SnappyMail login: %w", err)
	}
	if login.Action != "Login" || !snappyMailAuthenticated(login.Result) {
		return SnappyMailMailboxLoginResult{}, fmt.Errorf("SnappyMail rejected the mailbox login (code %d); check the servers, ports, security modes, mailbox address and password (the SnappyMail container log names the cause), and wait a minute after repeated failures", login.Code)
	}
	if _, err := session.action(ctx, "", map[string]any{"Action": "Logout"}); err != nil {
		return SnappyMailMailboxLoginResult{}, errors.New("SnappyMail did not sign out the verification session")
	}
	after, err := session.appData(ctx)
	if err != nil || after.Auth {
		return SnappyMailMailboxLoginResult{}, errors.New("the SnappyMail verification session is still signed in after sign-out")
	}
	digest := sha256.Sum256([]byte(strings.ToLower(email) + "\x00" + request.IMAP.URI()))
	return SnappyMailMailboxLoginResult{MailboxRef: "mailbox:sha256:" + hex.EncodeToString(digest[:12]), Version: version}, nil
}

func snappyMailAuthenticated(result json.RawMessage) bool {
	var data struct {
		Auth bool `json:"Auth"`
	}
	return len(result) > 0 && result[0] == '{' && json.Unmarshal(result, &data) == nil && data.Auth
}

type snappyMailSession struct {
	base   *url.URL
	client *http.Client
}

func (s *snappyMailSession) appData(ctx context.Context) (snappyMailAppData, error) {
	nonce := make([]byte, 8)
	if _, err := rand.Read(nonce); err != nil {
		return snappyMailAppData{}, err
	}
	status, body, err := s.do(ctx, http.MethodGet, "/?/AppData/0/"+hex.EncodeToString(nonce)+"/", "", nil)
	if err != nil {
		return snappyMailAppData{}, fmt.Errorf("open the SnappyMail application data: %w", err)
	}
	var data snappyMailAppData
	if status != http.StatusOK || json.Unmarshal(body, &data) != nil {
		return snappyMailAppData{}, fmt.Errorf("SnappyMail did not return its application data (HTTP %d)", status)
	}
	return data, nil
}

func (s *snappyMailSession) action(ctx context.Context, token string, payload map[string]any) (snappyMailJSONResponse, error) {
	raw, err := json.Marshal(payload)
	clear(payload)
	if err != nil {
		return snappyMailJSONResponse{}, err
	}
	status, body, err := s.do(ctx, http.MethodPost, snappyMailJSONPath, token, raw)
	clear(raw)
	if err != nil {
		return snappyMailJSONResponse{}, err
	}
	var response snappyMailJSONResponse
	if status != http.StatusOK || json.Unmarshal(body, &response) != nil {
		return snappyMailJSONResponse{}, fmt.Errorf("SnappyMail returned no JSON result (HTTP %d)", status)
	}
	return response, nil
}

func (s *snappyMailSession) do(ctx context.Context, method, path, token string, payload []byte) (int, []byte, error) {
	var body io.Reader
	if payload != nil {
		body = bytes.NewReader(payload)
	}
	request, err := http.NewRequestWithContext(ctx, method, s.base.String()+path, body)
	if err != nil {
		return 0, nil, err
	}
	request.Header.Set("Accept", "application/json")
	if payload != nil {
		request.Header.Set("Content-Type", "application/json")
	}
	if token != "" {
		request.Header.Set("X-SM-Token", token)
	}
	response, err := s.client.Do(request)
	if err != nil {
		// Never wrap the transport error: it can quote the request URL.
		return 0, nil, errors.New("the SnappyMail request failed")
	}
	defer response.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(response.Body, snappyMailResponseBodyLimit+1))
	if err != nil || len(raw) > snappyMailResponseBodyLimit {
		return 0, nil, errors.New("the SnappyMail response could not be read within its size limit")
	}
	return response.StatusCode, raw, nil
}
