// Package appsetup configures applications and verifies setup through their native interfaces.
package appsetup

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"strings"
	"time"
)

const (
	DokuWikiOwnerBootstrapAction = "dokuwiki-owner-bootstrap"

	defaultDokuWikiTitle      = "Personal Wiki"
	dokuWikiResponseBodyLimit = 1 << 20
	dokuWikiSetupTimeout      = 45 * time.Second
	dokuWikiLogoutTimeout     = 10 * time.Second
)

// DokuWikiOwnerRequest carries owner-supplied credentials for first-owner
// installation with closed ACLs or existing administrator verification.
// Password material is never copied into DokuWikiOwnerResult or persisted in
// setup evidence.
type DokuWikiOwnerRequest struct {
	Username                    string
	Password                    string
	Email                       string
	DisplayName                 string
	SiteTitle                   string
	ExpectedRelease             string
	AllowFirstOwnerRegistration bool
}

// DokuWikiOwnerResult is the credential-free readback of a DokuWiki owner setup
// run.
type DokuWikiOwnerResult struct {
	AccountRef                 string `json:"accountRef"`
	Username                   string `json:"username"`
	Version                    string `json:"version"`
	HealthOK                   bool   `json:"healthOk"`
	InitializedFresh           bool   `json:"initializedFresh"`
	AdminVerified              bool   `json:"adminVerified"`
	AnonymousDenied            bool   `json:"anonymousDenied"`
	PublicRegistrationDisabled bool   `json:"publicRegistrationDisabled"`
}

// BootstrapDokuWikiOwner verifies DokuWiki health, optionally initializes a
// fresh instance with closed ACLs and public registration disabled only when
// AllowFirstOwnerRegistration is explicitly set, verifies anonymous read denial
// and disabled public registration, logs in as the owner administrator, proves
// pinned release and real administrator privilege (/doku.php?do=admin and
// /doku.php?do=admin&page=acl), signs out and confirms the session ended before
// returning. It never resets existing data, ACLs or credentials, and never
// persists session cookies or security tokens.
func BootstrapDokuWikiOwner(ctx context.Context, client *http.Client, baseURL string, request DokuWikiOwnerRequest) (result DokuWikiOwnerResult, returnErr error) {
	req, base, err := validateDokuWikiOwnerRequest(ctx, client, baseURL, request)
	if err != nil {
		return result, err
	}

	ctx, cancel := context.WithTimeout(ctx, dokuWikiSetupTimeout)
	defer cancel()

	anonClient := &dokuWikiHTTPClient{
		base: base,
		client: &http.Client{
			Transport:     client.Transport,
			Timeout:       client.Timeout,
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		},
	}

	if err := verifyDokuWikiHealth(ctx, anonClient); err != nil {
		return result, err
	}

	needsInstall, err := inspectDokuWikiInstaller(ctx, anonClient)
	if err != nil {
		return result, err
	}

	initializedFresh := false
	if needsInstall {
		if !req.AllowFirstOwnerRegistration {
			return result, errors.New("DokuWiki is not initialized; set allowFirstOwnerRegistration to true to create the first administrator with closed ACLs")
		}
		if err := submitDokuWikiInstaller(ctx, anonClient, req); err != nil {
			return result, err
		}
		initializedFresh = true
	}

	if err := verifyDokuWikiAnonymousClosed(ctx, anonClient); err != nil {
		return result, err
	}

	jar, err := cookiejar.New(nil)
	if err != nil {
		return result, errors.New("cannot initialize DokuWiki session cookie jar")
	}
	sessionClient := &dokuWikiHTTPClient{
		base: base,
		client: &http.Client{
			Transport:     client.Transport,
			Timeout:       client.Timeout,
			Jar:           jar,
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		},
	}

	logoutSectok, err := loginDokuWikiAdmin(ctx, sessionClient, jar, req)
	if err != nil {
		return result, err
	}
	authenticated := true
	defer func() {
		if !authenticated {
			return
		}
		authenticated = false
		cleanupCtx, stop := context.WithTimeout(context.WithoutCancel(ctx), dokuWikiLogoutTimeout)
		defer stop()
		logoutErr := logoutDokuWikiSession(cleanupCtx, sessionClient, logoutSectok)
		logoutSectok = ""
		if logoutErr != nil {
			result = DokuWikiOwnerResult{}
			returnErr = errors.Join(returnErr, logoutErr)
		}
	}()

	observedVersion, adminSectok, err := verifyDokuWikiAdminPrivilege(ctx, sessionClient, req.Username, req.ExpectedRelease)
	if adminSectok != "" {
		logoutSectok = adminSectok
	}
	if err != nil {
		return result, err
	}

	return DokuWikiOwnerResult{
		AccountRef:                 req.Username,
		Username:                   req.Username,
		Version:                    observedVersion,
		HealthOK:                   true,
		InitializedFresh:           initializedFresh,
		AdminVerified:              true,
		AnonymousDenied:            true,
		PublicRegistrationDisabled: true,
	}, nil
}

func validateDokuWikiOwnerRequest(ctx context.Context, client *http.Client, baseURL string, request DokuWikiOwnerRequest) (DokuWikiOwnerRequest, *url.URL, error) {
	if ctx == nil || client == nil || client.Transport == nil {
		return DokuWikiOwnerRequest{}, nil, errors.New("DokuWiki setup requires the admitted HTTP transport and bounded context")
	}
	username := strings.ToLower(strings.TrimSpace(request.Username))
	if !validDokuWikiUsername(username) {
		return DokuWikiOwnerRequest{}, nil, errors.New("DokuWiki setup requires a valid lowercase administrator username")
	}
	if !validDokuWikiSecretField(request.Password, 4096) {
		return DokuWikiOwnerRequest{}, nil, errors.New("DokuWiki setup requires a valid administrator password")
	}
	expectedRelease := strings.TrimSpace(request.ExpectedRelease)
	if !validDokuWikiRelease(expectedRelease) {
		return DokuWikiOwnerRequest{}, nil, errors.New("DokuWiki setup requires the applied release version")
	}
	email := strings.TrimSpace(request.Email)
	if email != "" && !validDokuWikiEmail(email) {
		return DokuWikiOwnerRequest{}, nil, errors.New("DokuWiki setup email is invalid")
	}
	displayName := strings.TrimSpace(request.DisplayName)
	if len(displayName) > 128 || strings.ContainsAny(displayName, "\r\n\x00:") {
		return DokuWikiOwnerRequest{}, nil, errors.New("DokuWiki setup displayName is invalid")
	}
	siteTitle := strings.TrimSpace(request.SiteTitle)
	if siteTitle == "" {
		siteTitle = defaultDokuWikiTitle
	}
	if len(siteTitle) > 128 || strings.ContainsAny(siteTitle, "\r\n\x00") {
		return DokuWikiOwnerRequest{}, nil, errors.New("DokuWiki setup title is invalid")
	}
	base, err := parseDokuWikiBaseURL(baseURL)
	if err != nil {
		return DokuWikiOwnerRequest{}, nil, err
	}
	return DokuWikiOwnerRequest{
		Username:                    username,
		Password:                    request.Password,
		Email:                       email,
		DisplayName:                 displayName,
		SiteTitle:                   siteTitle,
		ExpectedRelease:             expectedRelease,
		AllowFirstOwnerRegistration: request.AllowFirstOwnerRegistration,
	}, base, nil
}

func validDokuWikiSecretField(value string, maxLen int) bool {
	return len(value) > 0 && len(value) <= maxLen && !strings.ContainsAny(value, "\r\n\x00")
}

func validDokuWikiRelease(release string) bool {
	return release != "" && len(release) <= 64 && !strings.ContainsAny(release, " \t\r\n\x00")
}

func validDokuWikiEmail(email string) bool {
	return len(email) <= 254 && !strings.ContainsAny(email, "\r\n\x00:") &&
		strings.Contains(email, "@") && !strings.HasPrefix(email, "@") && !strings.HasSuffix(email, "@")
}

func parseDokuWikiBaseURL(baseURL string) (*url.URL, error) {
	base, err := url.Parse(strings.TrimRight(strings.TrimSpace(baseURL), "/"))
	if err != nil || (base.Scheme != "http" && base.Scheme != "https") || base.Host == "" || base.User != nil || base.RawQuery != "" || base.Fragment != "" {
		return nil, errors.New("DokuWiki setup requires the admitted application endpoint")
	}
	return base, nil
}

// validDokuWikiUsername matches DokuWiki install.php's cleanID($superuser)
// constraint for ASCII administrator logins: lowercase letters, digits, and
// single interior '.', '_' or '-' characters, with no ':' or consecutive '_'.
func validDokuWikiUsername(username string) bool {
	if len(username) == 0 || len(username) > 64 {
		return false
	}
	if strings.Contains(username, "__") {
		return false
	}
	for i := 0; i < len(username); i++ {
		c := username[i]
		isAlnum := (c >= 'a' && c <= 'z') || (c >= '0' && c <= '9')
		isSep := c == '.' || c == '_' || c == '-'
		if !isAlnum && !isSep {
			return false
		}
		if (i == 0 || i == len(username)-1) && !isAlnum {
			return false
		}
	}
	return true
}

func loginDokuWikiAdmin(ctx context.Context, sessionClient *dokuWikiHTTPClient, jar http.CookieJar, req DokuWikiOwnerRequest) (string, error) {
	loginPage, err := sessionClient.do(ctx, http.MethodGet, "/doku.php?do=login", nil)
	defer clear(loginPage.body)
	if err != nil {
		return "", err
	}
	if loginPage.status != http.StatusOK {
		return "", fmt.Errorf("DokuWiki login page refused (HTTP %d)", loginPage.status)
	}
	loginDoc, err := parseDokuWikiHTML(loginPage.body)
	if err != nil {
		return "", err
	}
	hidden := extractFormHiddenInputs(loginDoc, "dw__login")
	// DokuWiki sends an empty sectok before the first authenticated
	// request. Preserve it exactly and require the native POST form.
	formNode := findElementByID(loginDoc, "dw__login")
	if _, present := hidden["sectok"]; !present || formNode == nil || formNode.Data != "form" || !strings.EqualFold(attrValue(formNode, "method"), "post") || hidden["do"] != "login" {
		return "", errors.New("DokuWiki did not expose its administrator login form")
	}

	form := url.Values{}
	for name, value := range hidden {
		form.Set(name, value)
	}
	form.Set("id", "start")
	form.Set("do", "login")
	form.Set("u", req.Username)
	form.Set("p", req.Password)
	defer form.Del("p")

	resp, err := sessionClient.do(ctx, http.MethodPost, "/doku.php", form)
	defer clear(resp.body)
	if err != nil {
		return "", err
	}
	if resp.status == http.StatusForbidden || resp.status == http.StatusUnauthorized {
		return "", errors.New("DokuWiki rejected the supplied administrator credentials; existing credentials are never reset")
	}
	if resp.status != http.StatusOK && resp.status != http.StatusFound && resp.status != http.StatusSeeOther {
		return "", fmt.Errorf("DokuWiki administrator login refused (HTTP %d)", resp.status)
	}
	if len(jar.Cookies(sessionClient.base)) == 0 {
		return "", errors.New("DokuWiki login did not establish a session cookie")
	}
	if resp.status == http.StatusOK {
		doc, parseErr := parseDokuWikiHTML(resp.body)
		if parseErr != nil {
			return "", parseErr
		}
		classes := extractDokuWikiTopClasses(doc)
		if !classes["loggedIn"] {
			return "", errors.New("DokuWiki rejected the supplied administrator credentials; existing credentials are never reset")
		}
		return extractDokuWikiLogoutSectok(doc), nil
	}
	return "", nil
}

func verifyDokuWikiAdminPrivilege(ctx context.Context, sessionClient *dokuWikiHTTPClient, username, expectedRelease string) (string, string, error) {
	adminResp, err := sessionClient.do(ctx, http.MethodGet, "/doku.php?do=admin", nil)
	defer clear(adminResp.body)
	if err != nil {
		return "", "", err
	}
	if adminResp.status != http.StatusOK {
		return "", "", fmt.Errorf("DokuWiki admin screen refused (HTTP %d)", adminResp.status)
	}
	adminDoc, err := parseDokuWikiHTML(adminResp.body)
	if err != nil {
		return "", "", err
	}
	classes := extractDokuWikiTopClasses(adminDoc)
	logoutSectok := extractDokuWikiLogoutSectok(adminDoc)
	if !classes["loggedIn"] || !classes["mode_admin"] || classes["mode_denied"] {
		return "", logoutSectok, errors.New("DokuWiki authenticated account lacks administrator access; retain existing accounts and verify the first owner")
	}

	if !matchesDokuWikiLoggedInUser(adminDoc, username) {
		return "", logoutSectok, errors.New("DokuWiki authenticated user readback did not match the requested administrator")
	}
	if !hasDokuWikiAdminMenuTasks(adminDoc) {
		return "", logoutSectok, errors.New("DokuWiki authenticated account lacks full administrator tasks (acl, usermanager, config)")
	}
	versionLine := extractDokuWikiAdminVersion(adminDoc)
	observedRelease := dokuWikiReleaseToken(versionLine)
	if observedRelease == "" || observedRelease != expectedRelease {
		return "", logoutSectok, fmt.Errorf("running DokuWiki version %q differs from the admitted release %q", observedRelease, expectedRelease)
	}

	// Prove real admin-only plugin access (admin_plugin_acl has forAdminOnly=true;
	// non-admin managers and regular users receive mode_denied).
	aclResp, err := sessionClient.do(ctx, http.MethodGet, "/doku.php?do=admin&page=acl", nil)
	defer clear(aclResp.body)
	if err != nil {
		return "", logoutSectok, err
	}
	if aclResp.status != http.StatusOK {
		return "", logoutSectok, fmt.Errorf("DokuWiki ACL admin panel refused (HTTP %d)", aclResp.status)
	}
	aclDoc, err := parseDokuWikiHTML(aclResp.body)
	if err != nil {
		return "", logoutSectok, err
	}
	aclClasses := extractDokuWikiTopClasses(aclDoc)
	if !aclClasses["loggedIn"] || !aclClasses["mode_admin"] || aclClasses["mode_denied"] || !hasElementByID(aclDoc, "acl_manager") {
		return "", logoutSectok, errors.New("DokuWiki authenticated account was denied access to the admin-only ACL manager")
	}
	if logoutSectok == "" {
		logoutSectok = extractDokuWikiLogoutSectok(aclDoc)
	}
	return observedRelease, logoutSectok, nil
}

func logoutDokuWikiSession(ctx context.Context, sessionClient *dokuWikiHTTPClient, sectok string) error {
	if strings.TrimSpace(sectok) == "" {
		return errors.New("DokuWiki sign-out security token was unavailable")
	}
	logoutResp, err := sessionClient.do(ctx, http.MethodGet, "/doku.php?id=start&do=logout&sectok="+url.QueryEscape(sectok), nil)
	defer clear(logoutResp.body)
	if err != nil {
		return err
	}
	if (logoutResp.status != http.StatusFound && logoutResp.status != http.StatusSeeOther) || !strings.Contains(logoutResp.location, "do=login") {
		return fmt.Errorf("DokuWiki sign-out was refused (HTTP %d)", logoutResp.status)
	}

	checkResp, err := sessionClient.do(ctx, http.MethodGet, "/doku.php?do=admin", nil)
	defer clear(checkResp.body)
	if err != nil {
		return err
	}
	if checkResp.status == http.StatusUnauthorized || checkResp.status == http.StatusForbidden {
		return nil
	}
	if checkResp.status != http.StatusOK {
		return fmt.Errorf("DokuWiki post-logout verification returned unexpected HTTP %d", checkResp.status)
	}
	doc, err := parseDokuWikiHTML(checkResp.body)
	if err != nil {
		return err
	}
	classes := extractDokuWikiTopClasses(doc)
	if classes["loggedIn"] || classes["mode_admin"] {
		return errors.New("DokuWiki verification session remained signed in after sign-out")
	}
	return nil
}
