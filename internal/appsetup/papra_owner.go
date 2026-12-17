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
	"slices"
	"strings"
	"time"
)

const PapraOwnerBootstrapAction = "papra-owner-bootstrap"

// PapraOwnerRequest carries owner-supplied credentials for first-owner
// registration or existing administrator verification. Password material is
// never copied into PapraOwnerResult or persisted in evidence.
type PapraOwnerRequest struct {
	Email                       string
	Password                    string
	DisplayName                 string
	RouteOrigin                 string
	ExpectedRelease             string
	AllowFirstOwnerRegistration bool
	// Record the first registration in the local lifecycle journal before
	// asking Papra to create an account. Papra cannot check this for us.
	BeginFirstOwnerRegistration func() (bool, error)
}

// PapraOwnerResult is the credential-free readback of a Papra owner setup run.
type PapraOwnerResult struct {
	AccountRef            string `json:"accountRef"`
	Email                 string `json:"email"`
	Version               string `json:"version"`
	AdminVerified         bool   `json:"adminVerified"`
	DatabaseHealthy       bool   `json:"databaseHealthy"`
	OrganizationsReadable bool   `json:"organizationsReadable"`
	OrganizationsCount    int    `json:"organizationsCount"`
}

// BootstrapPapraOwner checks the pinned release and signs in as the owner.
// Registration requires owner approval and an unused journal entry. The
// temporary session is closed after administrator and organization readback.
//
//nolint:gocyclo // One closed setup sequence: health, config, auth, readback, logout.
func BootstrapPapraOwner(ctx context.Context, client *http.Client, baseURL string, request PapraOwnerRequest) (result PapraOwnerResult, returnErr error) {
	if ctx == nil || client == nil || client.Transport == nil {
		return result, errors.New("Papra setup requires the admitted HTTP transport and bounded context")
	}
	email := strings.TrimSpace(request.Email)
	displayName := strings.TrimSpace(request.DisplayName)
	expectedVersion := papraReleaseVersion(request.ExpectedRelease)
	if email == "" || len(email) > 254 || strings.ContainsAny(email, "\r\n\x00") ||
		len(request.Password) == 0 || len(request.Password) > 4096 || strings.ContainsAny(request.Password, "\r\n\x00") ||
		len(displayName) > 128 || strings.ContainsAny(displayName, "\r\n\x00") ||
		expectedVersion == "" {
		return result, errors.New("Papra setup requires valid owner credentials and the applied version")
	}
	base, err := url.Parse(strings.TrimRight(strings.TrimSpace(baseURL), "/"))
	if err != nil || (base.Scheme != "http" && base.Scheme != "https") || base.Host == "" || base.User != nil || base.RawQuery != "" || base.Fragment != "" {
		return result, errors.New("Papra setup requires the admitted application endpoint")
	}
	origin := strings.TrimRight(strings.TrimSpace(request.RouteOrigin), "/")
	if origin != "" {
		parsedOrigin, parseErr := url.Parse(origin)
		if parseErr != nil || (parsedOrigin.Scheme != "http" && parsedOrigin.Scheme != "https") || parsedOrigin.Host == "" || parsedOrigin.User != nil || parsedOrigin.Path != "" || parsedOrigin.RawQuery != "" || parsedOrigin.Fragment != "" {
			return result, errors.New("Papra setup route origin is invalid")
		}
	}

	ctx, cancel := context.WithTimeout(ctx, 45*time.Second)
	defer cancel()
	session := &http.Client{
		Transport:     client.Transport,
		Timeout:       client.Timeout,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}

	call := func(callCtx context.Context, method, path, cookie string, payload any, out any) (int, []*http.Cookie, error) {
		var body []byte
		if payload != nil {
			var marshalErr error
			body, marshalErr = json.Marshal(payload)
			if marshalErr != nil {
				return 0, nil, errors.New("cannot construct Papra setup request")
			}
			defer clear(body)
		}
		var reader io.Reader
		if body != nil {
			reader = bytes.NewReader(body)
		}
		req, reqErr := http.NewRequestWithContext(callCtx, method, base.String()+path, reader)
		if reqErr != nil {
			return 0, nil, errors.New("cannot construct Papra setup request")
		}
		req.Header.Set("Accept", "application/json")
		if body != nil {
			req.Header.Set("Content-Type", "application/json")
		}
		if origin != "" {
			req.Header.Set("Origin", origin)
		}
		if cookie != "" {
			req.Header.Set("Cookie", cookie)
		}
		resp, doErr := session.Do(req)
		if doErr != nil {
			return 0, nil, fmt.Errorf("Papra setup %s %s request failed", method, path)
		}
		defer resp.Body.Close()
		raw, readErr := io.ReadAll(io.LimitReader(resp.Body, (1<<20)+1))
		defer clear(raw)
		if readErr != nil || len(raw) > 1<<20 {
			return resp.StatusCode, nil, errors.New("Papra setup response exceeded its boundary")
		}
		if resp.StatusCode < 200 || resp.StatusCode >= 300 {
			return resp.StatusCode, nil, fmt.Errorf("Papra setup %s refused (HTTP %d)", path, resp.StatusCode)
		}
		if out != nil && json.Unmarshal(raw, out) != nil {
			return resp.StatusCode, nil, errors.New("Papra setup response was invalid")
		}
		return resp.StatusCode, resp.Cookies(), nil
	}

	var health struct {
		IsDatabaseHealthy bool   `json:"isDatabaseHealthy"`
		IsEverythingOk    bool   `json:"isEverythingOk"`
		Status            string `json:"status"`
	}
	if _, _, err := call(ctx, http.MethodGet, "/api/health", "", nil, &health); err != nil {
		return result, err
	}
	if !health.IsDatabaseHealthy || !health.IsEverythingOk || health.Status != "ok" {
		return result, errors.New("Papra health check reported an unhealthy database or service")
	}

	var cfg struct {
		Config struct {
			Version string `json:"version"`
			Auth    struct {
				IsEmailVerificationRequired bool `json:"isEmailVerificationRequired"`
				IsRegistrationEnabled       bool `json:"isRegistrationEnabled"`
				Providers                   struct {
					Email struct {
						IsEnabled bool `json:"isEnabled"`
					} `json:"email"`
				} `json:"providers"`
			} `json:"auth"`
		} `json:"config"`
	}
	if _, _, err := call(ctx, http.MethodGet, "/api/config", "", nil, &cfg); err != nil {
		return result, err
	}
	if strings.TrimSpace(cfg.Config.Version) != expectedVersion {
		return result, fmt.Errorf("running Papra version %q differs from the admitted release %q", strings.TrimSpace(cfg.Config.Version), expectedVersion)
	}
	if !cfg.Config.Auth.Providers.Email.IsEnabled || cfg.Config.Auth.IsEmailVerificationRequired {
		return result, errors.New("Papra email/password authentication without external email verification is required for setup")
	}

	signInPayload := map[string]string{"email": email, "password": request.Password}
	defer delete(signInPayload, "password")
	status, cookies, err := call(ctx, http.MethodPost, "/api/auth/sign-in/email", "", signInPayload, nil)
	justRegistered := false
	if err != nil {
		if status != http.StatusUnauthorized || !request.AllowFirstOwnerRegistration {
			return result, err
		}
		if !cfg.Config.Auth.IsRegistrationEnabled {
			return result, errors.New("Papra registration is disabled; cannot register the first owner")
		}
		if displayName == "" {
			return result, errors.New("Papra first owner registration requires displayName")
		}
		if request.BeginFirstOwnerRegistration == nil {
			return result, errors.New("Papra first owner registration requires a local lifecycle journal")
		}
		allowed, gateErr := request.BeginFirstOwnerRegistration()
		if gateErr != nil {
			return result, gateErr
		}
		if !allowed {
			return result, errors.New("Papra registration was already attempted or an owner was verified. Sign in with the existing administrator account")
		}
		signUpPayload := map[string]string{"email": email, "password": request.Password, "name": displayName}
		defer delete(signUpPayload, "password")
		_, cookies, err = call(ctx, http.MethodPost, "/api/auth/sign-up/email", "", signUpPayload, nil)
		if err != nil {
			return result, err
		}
		justRegistered = true
	}

	sessionCookie := extractPapraSessionCookie(cookies)
	if sessionCookie == "" {
		return result, errors.New("Papra authentication did not issue a session cookie")
	}
	defer func() {
		if sessionCookie != "" {
			cleanupCtx, stop := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
			defer stop()
			if _, _, logoutErr := call(cleanupCtx, http.MethodPost, "/api/auth/sign-out", sessionCookie, map[string]any{}, nil); logoutErr != nil {
				result = PapraOwnerResult{}
				returnErr = errors.Join(returnErr, logoutErr)
			}
			sessionCookie = ""
		}
	}()

	var me struct {
		User struct {
			ID          string   `json:"id"`
			Email       string   `json:"email"`
			Name        string   `json:"name"`
			Permissions []string `json:"permissions"`
		} `json:"user"`
	}
	attempts := 1
	if justRegistered {
		// Upstream assigns ROLES.ADMIN to the first user asynchronously via
		// eventServices.emitEvent (setImmediate); allow bounded convergence.
		attempts = 10
	}
	isAdmin := false
	for attempt := range attempts {
		me = struct {
			User struct {
				ID          string   `json:"id"`
				Email       string   `json:"email"`
				Name        string   `json:"name"`
				Permissions []string `json:"permissions"`
			} `json:"user"`
		}{}
		if _, _, err := call(ctx, http.MethodGet, "/api/users/me", sessionCookie, nil, &me); err != nil {
			return result, err
		}
		if me.User.ID == "" || !strings.EqualFold(strings.TrimSpace(me.User.Email), email) {
			return result, errors.New("Papra /api/users/me readback did not match the authenticated owner")
		}
		isAdmin = slices.Contains(me.User.Permissions, "bo:access") && slices.Contains(me.User.Permissions, "users:view")
		if isAdmin || attempt+1 == attempts {
			break
		}
		timer := time.NewTimer(100 * time.Millisecond)
		select {
		case <-ctx.Done():
			timer.Stop()
			return result, ctx.Err()
		case <-timer.C:
		}
	}
	if !isAdmin {
		return result, errors.New("Papra authenticated account lacks administrator permissions; retain existing accounts and verify the first owner")
	}

	var orgs struct {
		Organizations []struct {
			ID   string `json:"id"`
			Name string `json:"name"`
		} `json:"organizations"`
	}
	if _, _, err := call(ctx, http.MethodGet, "/api/organizations", sessionCookie, nil, &orgs); err != nil {
		return result, err
	}

	return PapraOwnerResult{
		AccountRef:            me.User.ID,
		Email:                 me.User.Email,
		Version:               strings.TrimSpace(cfg.Config.Version),
		AdminVerified:         true,
		DatabaseHealthy:       true,
		OrganizationsReadable: true,
		OrganizationsCount:    len(orgs.Organizations),
	}, nil
}

func papraReleaseVersion(release string) string {
	trimmed := strings.TrimSpace(release)
	trimmed = strings.TrimSuffix(trimmed, "-rootless")
	trimmed = strings.TrimSuffix(trimmed, "-root")
	return trimmed
}

func extractPapraSessionCookie(cookies []*http.Cookie) string {
	for _, c := range cookies {
		if c == nil || c.Value == "" {
			continue
		}
		if c.Name == "__Secure-better-auth.session_token" || c.Name == "better-auth.session_token" {
			return c.Name + "=" + c.Value
		}
	}
	return ""
}
