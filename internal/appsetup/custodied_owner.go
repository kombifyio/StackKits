package appsetup

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"
)

const (
	PaperlessOwnerLoginAction = "paperless-owner-login"
	GiteaOwnerLoginAction     = "gitea-owner-login"
	ForgejoOwnerLoginAction   = "forgejo-owner-login"
	NextcloudOwnerLoginAction = "nextcloud-owner-login"
)

// CustodiedOwnerLoginAction needs no credential document: application startup
// already consumes the selected workload's owner-password custody.
func CustodiedOwnerLoginAction(action string) bool {
	switch action {
	case PaperlessOwnerLoginAction, GiteaOwnerLoginAction, ForgejoOwnerLoginAction, GuacamoleOwnerLoginAction, NextcloudOwnerLoginAction:
		return true
	}
	return false
}

type CustodiedOwnerLoginRequest struct {
	Action          string
	Email           string
	Password        []byte
	HostHeader      string
	ExpectedRelease string
	// Only the first Nextcloud readiness probe waits for first boot.
	BootstrapWait         time.Duration
	BootstrapPollInterval time.Duration
}

type CustodiedOwnerLoginResult struct {
	AccountRef string
}

// VerifyCustodiedOwnerLogin observes the existing administrator using the
// pinned application's Basic-auth API. It never creates an account, changes a
// password or follows a redirect with credentials. Guacamole alone requires a
// temporary token, which is revoked before returning. The transport
// is the runtime adapter's already-admitted container/loopback session.
func VerifyCustodiedOwnerLogin(ctx context.Context, client *http.Client, baseURL string, request CustodiedOwnerLoginRequest) (CustodiedOwnerLoginResult, error) {
	if ctx == nil {
		return CustodiedOwnerLoginResult{}, errors.New("owner observation requires a bounded caller context")
	}
	timeout := 30 * time.Second
	if request.Action == NextcloudOwnerLoginAction && request.BootstrapWait > 0 {
		timeout += min(request.BootstrapWait, time.Minute)
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	if !CustodiedOwnerLoginAction(request.Action) || len(request.Password) == 0 || len(request.Password) > 4096 || strings.ContainsAny(string(request.Password), "\x00\r\n") {
		return CustodiedOwnerLoginResult{}, errors.New("owner login requires the selected application's existing password custody")
	}
	base, err := url.Parse(baseURL)
	if err != nil || (base.Scheme != "http" && base.Scheme != "https") || base.Host == "" || base.User != nil || base.RawQuery != "" || base.Fragment != "" || client == nil || client.Transport == nil {
		return CustodiedOwnerLoginResult{}, errors.New("owner login requires the admitted application HTTP endpoint and transport")
	}
	session := &http.Client{Transport: client.Transport, Timeout: client.Timeout,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	if request.Action == GuacamoleOwnerLoginAction {
		return verifyGuacamoleOwnerLogin(ctx, session, base, request.Password)
	}
	if request.Action == NextcloudOwnerLoginAction {
		return verifyNextcloudOwnerLogin(ctx, session, base, request)
	}
	get := func(path string, destination any) error {
		endpoint := strings.TrimRight(base.String(), "/") + path
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
		if err != nil {
			return errors.New("cannot construct the application owner observation")
		}
		req.SetBasicAuth("owner", string(request.Password))
		req.Header.Set("Accept", "application/json")
		resp, err := session.Do(req)
		if err != nil {
			return errors.New("application owner authentication request failed")
		}
		defer resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			return fmt.Errorf("application owner authentication was refused (HTTP %d); retain the existing account and custody", resp.StatusCode)
		}
		raw, err := io.ReadAll(io.LimitReader(resp.Body, (1<<20)+1))
		if err != nil || len(raw) > 1<<20 {
			return errors.New("application owner observation exceeds its response boundary")
		}
		defer clear(raw)
		if err := json.Unmarshal(raw, destination); err != nil {
			return errors.New("application owner observation is invalid")
		}
		return nil
	}
	if request.Action == PaperlessOwnerLoginAction {
		var result struct {
			Results []struct {
				ID        int64  `json:"id"`
				Username  string `json:"username"`
				Active    bool   `json:"is_active"`
				Staff     bool   `json:"is_staff"`
				Superuser bool   `json:"is_superuser"`
			} `json:"results"`
		}
		if err := get("/api/users/?username__iexact=owner", &result); err != nil {
			return CustodiedOwnerLoginResult{}, err
		}
		for _, row := range result.Results {
			if row.ID > 0 && row.Username == "owner" && row.Active && row.Staff && row.Superuser {
				return CustodiedOwnerLoginResult{AccountRef: strconv.FormatInt(row.ID, 10)}, nil
			}
		}
		return CustodiedOwnerLoginResult{}, errors.New("Paperless did not verify the active custodied administrator")
	}
	if strings.TrimSpace(request.Email) == "" {
		return CustodiedOwnerLoginResult{}, errors.New("Git owner observation requires the existing local owner email")
	}
	var owner struct {
		ID            int64  `json:"id"`
		Username      string `json:"login"`
		Email         string `json:"email"`
		Active        bool   `json:"active"`
		Admin         bool   `json:"is_admin"`
		ProhibitLogin bool   `json:"prohibit_login"`
	}
	if err := get("/api/v1/user", &owner); err != nil {
		return CustodiedOwnerLoginResult{}, err
	}
	if owner.ID <= 0 || owner.Username != "owner" || owner.Email != strings.TrimSpace(request.Email) || !owner.Active || !owner.Admin || owner.ProhibitLogin {
		return CustodiedOwnerLoginResult{}, errors.New("Git application did not verify the active administrator bound to local owner custody")
	}
	return CustodiedOwnerLoginResult{AccountRef: strconv.FormatInt(owner.ID, 10)}, nil
}

// verifyNextcloudOwnerLogin observes Nextcloud's /status.php readiness and
// verifies the existing custodied administrator through OCS (/ocs/v2.php/cloud/user).
// It sets Host to the validated delivery route host so loopback requests pass
// trusted_domains, refuses redirects, and never creates or modifies users.
func verifyNextcloudOwnerLogin(ctx context.Context, session *http.Client, base *url.URL, request CustodiedOwnerLoginRequest) (CustodiedOwnerLoginResult, error) {
	doJSON := func(ctx context.Context, path string, auth bool, destination any) error {
		endpoint := strings.TrimRight(base.String(), "/") + path
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
		if err != nil {
			return errors.New("cannot construct the Nextcloud owner observation")
		}
		if host := strings.TrimSpace(request.HostHeader); host != "" {
			req.Host = host
		}
		req.Header.Set("Accept", "application/json")
		if auth {
			req.SetBasicAuth("owner", string(request.Password))
			req.Header.Set("OCS-APIRequest", "true")
		}
		resp, err := session.Do(req)
		if err != nil {
			return errors.New("Nextcloud owner observation request failed")
		}
		defer resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			if auth {
				return fmt.Errorf("Nextcloud owner authentication was refused (HTTP %d); retain the existing account and custody", resp.StatusCode)
			}
			return fmt.Errorf("Nextcloud status endpoint returned HTTP %d", resp.StatusCode)
		}
		raw, err := io.ReadAll(io.LimitReader(resp.Body, (1<<20)+1))
		if err != nil || len(raw) > 1<<20 {
			return errors.New("Nextcloud owner observation exceeds its response boundary")
		}
		defer clear(raw)
		if err := json.Unmarshal(raw, destination); err != nil {
			return errors.New("Nextcloud owner observation is invalid")
		}
		return nil
	}
	status, err := waitNextcloudReady(ctx, func(ctx context.Context) (NextcloudStatus, error) {
		var observed NextcloudStatus
		err := doJSON(ctx, "/status.php", false, &observed)
		return observed, err
	}, min(request.BootstrapWait, time.Minute), request.BootstrapPollInterval)
	if err != nil {
		return CustodiedOwnerLoginResult{}, err
	}
	if expected := nextcloudReleaseVersion(request.ExpectedRelease); expected != "" && strings.TrimSpace(status.VersionString) != expected {
		return CustodiedOwnerLoginResult{}, fmt.Errorf("running Nextcloud version %q differs from the admitted release %q", strings.TrimSpace(status.VersionString), request.ExpectedRelease)
	}
	var ocs struct {
		OCS struct {
			Meta struct {
				StatusCode int `json:"statuscode"`
			} `json:"meta"`
			Data struct {
				ID      string   `json:"id"`
				Enabled bool     `json:"enabled"`
				Groups  []string `json:"groups"`
			} `json:"data"`
		} `json:"ocs"`
	}
	if err := doJSON(ctx, "/ocs/v2.php/cloud/user?format=json", true, &ocs); err != nil {
		return CustodiedOwnerLoginResult{}, err
	}
	if ocs.OCS.Meta.StatusCode != 200 || ocs.OCS.Data.ID != "owner" || !ocs.OCS.Data.Enabled || !slices.Contains(ocs.OCS.Data.Groups, "admin") {
		return CustodiedOwnerLoginResult{}, errors.New("Nextcloud did not verify the active custodied administrator")
	}
	return CustodiedOwnerLoginResult{AccountRef: ocs.OCS.Data.ID}, nil
}

func nextcloudReleaseVersion(release string) string {
	trimmed := strings.TrimSpace(release)
	if trimmed == "" {
		return ""
	}
	if idx := strings.IndexByte(trimmed, '-'); idx > 0 {
		return trimmed[:idx]
	}
	return trimmed
}
