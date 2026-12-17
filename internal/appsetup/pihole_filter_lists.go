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
	"strconv"
	"strings"
	"time"

	"github.com/kombifyio/stackkits/internal/architecturev2renderer"
)

// PiholeFilterListsAction is the read-only Network setup action of the Pi-hole
// alternative. It uses only supported Pi-hole v6 API endpoints.
const PiholeFilterListsAction = "pihole-filter-lists-check"

// piholeResponseLimit bounds every response body this action reads.
const piholeResponseLimit = 1 << 20

// PiholeFilterListsResult is the secret-free observation of one custodied
// owner session. It proves API configuration readback, never client DNS
// reachability and never a LAN-side filter effect.
type PiholeFilterListsResult struct {
	// SessionOpened and SessionClosed report the temporary owner session.
	SessionOpened bool
	SessionClosed bool
	// Blocking is the reported DNS blocking state ("enabled").
	Blocking string
	// Version is the image tag the running Pi-hole reports for itself.
	Version string
	// ListeningMode is the reported resolver listening scope.
	ListeningMode string
	// DNSPort is the reported resolver port.
	DNSPort int
	// QueryLogging, DHCPActive and NTPActive are the reported policy flags.
	QueryLogging bool
	DHCPActive   bool
	NTPActive    bool
	// MaxDBDays is the reported long-term database retention.
	MaxDBDays int
	// BlockedListCount is the number of enabled block lists.
	BlockedListCount int
	// BlockedDomains is the number of domains the installed gravity holds.
	BlockedDomains int
	// DHCPLeases is the number of DHCP leases the server holds.
	DHCPLeases int
}

// VerifyPiholeFilterLists opens one temporary session with the existing
// custodied owner password, reads back the installed filter, resolver and
// DHCP policy through supported Pi-hole v6 endpoints and closes the session
// again. It never changes configuration, lists, clients or DNS, and it never
// proves client DNS reachability.
//
// Upstream limits this observation can and cannot make:
//   - The API proves the administrator login and the configured policy only.
//     A LAN client's blocked or allowed answer cannot be read back through it,
//     so no client DNS reachability is claimed.
//   - FTLCONF_* values are re-applied by the image on every container start,
//     so a configuration that differs from the applied bundle is drift of the
//     running container and is reported, never repaired.
//   - Both HTTP 401 and an invalid session in a successful response fail the check.
func VerifyPiholeFilterLists(ctx context.Context, client *http.Client, baseURL string, installed architecturev2renderer.PiholeWorkloadBundleDescriptor, password []byte) (result PiholeFilterListsResult, returnErr error) {
	if ctx == nil || client == nil || client.Transport == nil {
		return result, errors.New("Pi-hole observation requires the admitted application endpoint and transport")
	}
	base, err := url.Parse(baseURL)
	if err != nil || base.Host == "" || base.User != nil || base.RawQuery != "" || base.Fragment != "" || (base.Scheme != "http" && base.Scheme != "https") {
		return result, errors.New("Pi-hole observation requires the admitted application endpoint and transport")
	}
	if len(password) == 0 || len(password) > 4096 || strings.ContainsAny(string(password), "\x00\r\n") {
		return result, errors.New("Pi-hole observation requires the existing owner password custody")
	}
	if installed.Release == "" || installed.DNSPort <= 0 || installed.WebPort == "" || installed.OwnerPasswordRef == "" {
		return result, errors.New("Pi-hole observation requires the installed workload intent")
	}
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	session := &http.Client{Transport: client.Transport, Timeout: client.Timeout, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	root := strings.TrimRight(base.String(), "/")

	var authentication struct {
		Session struct {
			Valid *bool   `json:"valid"`
			SID   *string `json:"sid"`
			TOTP  *bool   `json:"totp"`
		} `json:"session"`
	}
	payload, err := json.Marshal(struct {
		Password string `json:"password"`
	}{Password: string(password)})
	if err != nil {
		return result, errors.New("cannot construct the Pi-hole owner login")
	}
	defer clear(payload)
	login, err := http.NewRequestWithContext(ctx, http.MethodPost, root+"/api/auth", bytes.NewReader(payload))
	if err != nil {
		return result, errors.New("cannot construct the Pi-hole owner login")
	}
	login.Header.Set("Content-Type", "application/json")
	login.Header.Set("Accept", "application/json")
	if err := piholeLogin(session, login, &authentication); err != nil {
		return result, err
	}
	if authentication.Session.Valid == nil || !*authentication.Session.Valid {
		if authentication.Session.TOTP != nil && *authentication.Session.TOTP {
			return result, errors.New("Pi-hole requires a second factor; this observation uses the existing password custody only")
		}
		return result, errors.New("Pi-hole did not verify the existing custodied owner password")
	}
	sid := ""
	if authentication.Session.SID != nil {
		sid = strings.TrimSpace(*authentication.Session.SID)
	}
	// A password-less instance answers with valid=true and no session ID.
	// That state must never be observed as a verified owner login. The
	// session ID is sent back as a header, so it must be a bounded,
	// single-line token.
	if sid == "" {
		return result, errors.New("Pi-hole accepted no owner session; the administrator password custody is not in effect")
	}
	if len(sid) > 256 || strings.ContainsAny(sid, "\x00\r\n") {
		return result, errors.New("Pi-hole returned an unusable owner session identifier")
	}
	result.SessionOpened = true
	// The session is temporary. Close it as soon as a session ID exists, also
	// when a later read fails, so no session seat stays occupied.
	defer func() {
		cleanup, cancelCleanup := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
		defer cancelCleanup()
		logout, logoutErr := http.NewRequestWithContext(cleanup, http.MethodDelete, root+"/api/auth", nil)
		if logoutErr == nil {
			logout.Header.Set("X-FTL-SID", sid)
			var response *http.Response
			response, logoutErr = session.Do(logout)
			if logoutErr == nil {
				defer response.Body.Close()
				_, _ = io.Copy(io.Discard, io.LimitReader(response.Body, piholeResponseLimit))
				// 204 is the closed session; 404 means no session is active any more.
				if response.StatusCode == http.StatusNoContent || response.StatusCode == http.StatusNotFound {
					result.SessionClosed = true
					return
				}
			}
		}
		// An unclosed session keeps one of the limited session seats occupied,
		// so its observation proves nothing. Never report a partial result.
		result = PiholeFilterListsResult{}
		if returnErr == nil {
			returnErr = errors.New("the temporary Pi-hole owner session could not be closed")
		}
	}()

	get := func(path string, destination any) error {
		request, requestErr := http.NewRequestWithContext(ctx, http.MethodGet, root+"/api/"+path, nil)
		if requestErr != nil {
			return errors.New("cannot construct the Pi-hole observation")
		}
		request.Header.Set("X-FTL-SID", sid)
		request.Header.Set("Accept", "application/json")
		return piholeRead(session, request, destination)
	}

	var version struct {
		Version struct {
			Docker struct {
				Local *string `json:"local"`
			} `json:"docker"`
		} `json:"version"`
	}
	// A fresh container can serve the dashboard before its startup check
	// writes the image tag. Wait only for an absent tag, never a mismatch.
	for attempt := 0; ; attempt++ {
		if err := get("info/version", &version); err != nil {
			return result, err
		}
		if tag := version.Version.Docker.Local; tag != nil && strings.TrimSpace(*tag) != "" {
			if strings.TrimPrefix(strings.TrimSpace(*tag), "v") != strings.TrimPrefix(installed.Release, "v") {
				return result, errors.New("Pi-hole reports a different image release from the applied plan")
			}
			break
		}
		if attempt >= 8 {
			return result, errors.New("Pi-hole has not reported its image release yet")
		}
		select {
		case <-ctx.Done():
			return result, ctx.Err()
		case <-time.After(time.Second):
		}
	}
	result.Version = strings.TrimSpace(*version.Version.Docker.Local)

	var blocking struct {
		Blocking string `json:"blocking"`
	}
	if err := get("dns/blocking", &blocking); err != nil {
		return result, err
	}
	if blocking.Blocking != "enabled" {
		return result, errors.New("Pi-hole DNS blocking is not enabled")
	}
	result.Blocking = blocking.Blocking

	var config struct {
		Config struct {
			DNS struct {
				Port          *int   `json:"port"`
				ListeningMode string `json:"listeningMode"`
				QueryLogging  *bool  `json:"queryLogging"`
				Blocking      struct {
					Active *bool `json:"active"`
				} `json:"blocking"`
			} `json:"dns"`
			DHCP struct {
				Active *bool `json:"active"`
			} `json:"dhcp"`
			NTP struct {
				IPv4 struct {
					Active *bool `json:"active"`
				} `json:"ipv4"`
				IPv6 struct {
					Active *bool `json:"active"`
				} `json:"ipv6"`
				Sync struct {
					Active *bool `json:"active"`
				} `json:"sync"`
			} `json:"ntp"`
			Database struct {
				MaxDBDays *int `json:"maxDBdays"`
			} `json:"database"`
			Webserver struct {
				Port string `json:"port"`
			} `json:"webserver"`
		} `json:"config"`
	}
	if err := get("config", &config); err != nil {
		return result, err
	}
	if config.Config.DNS.Port == nil || *config.Config.DNS.Port != installed.DNSPort {
		return result, errors.New("Pi-hole resolver port differs from the installed plan")
	}
	if config.Config.Webserver.Port != installed.WebPort {
		return result, errors.New("Pi-hole webserver port differs from the installed plan")
	}
	if !strings.EqualFold(config.Config.DNS.ListeningMode, "LOCAL") {
		return result, errors.New("Pi-hole resolver listening scope is no longer limited to local subnets")
	}
	if config.Config.DNS.Blocking.Active == nil || !*config.Config.DNS.Blocking.Active {
		return result, errors.New("Pi-hole blocking configuration is inactive")
	}
	if config.Config.DNS.QueryLogging == nil || *config.Config.DNS.QueryLogging {
		return result, errors.New("Pi-hole query logging is enabled; the installed plan keeps it off")
	}
	if config.Config.Database.MaxDBDays == nil || *config.Config.Database.MaxDBDays != 0 {
		return result, errors.New("Pi-hole long-term query history is retained; the installed plan keeps none")
	}
	if config.Config.DHCP.Active == nil || *config.Config.DHCP.Active {
		return result, errors.New("Pi-hole DHCP server is active; the installed plan keeps DHCP off")
	}
	if config.Config.NTP.IPv4.Active == nil || *config.Config.NTP.IPv4.Active ||
		config.Config.NTP.IPv6.Active == nil || *config.Config.NTP.IPv6.Active ||
		config.Config.NTP.Sync.Active == nil || *config.Config.NTP.Sync.Active {
		return result, errors.New("Pi-hole NTP serving or synchronisation is active; the installed plan keeps it off")
	}
	result.DNSPort = *config.Config.DNS.Port
	result.ListeningMode = strings.ToUpper(config.Config.DNS.ListeningMode)
	result.QueryLogging = *config.Config.DNS.QueryLogging
	result.DHCPActive = *config.Config.DHCP.Active
	result.NTPActive = *config.Config.NTP.IPv4.Active || *config.Config.NTP.IPv6.Active || *config.Config.NTP.Sync.Active
	result.MaxDBDays = *config.Config.Database.MaxDBDays

	var leases struct {
		Leases *[]struct{} `json:"leases"`
	}
	if err := get("dhcp/leases", &leases); err != nil {
		return result, err
	}
	if leases.Leases == nil || len(*leases.Leases) != 0 {
		return result, errors.New("Pi-hole did not confirm an empty DHCP lease list")
	}
	result.DHCPLeases = len(*leases.Leases)

	var lists struct {
		Lists []struct {
			Type    string `json:"type"`
			Enabled *bool  `json:"enabled"`
		} `json:"lists"`
	}
	if err := get("lists", &lists); err != nil {
		return result, err
	}
	blocked := 0
	for _, list := range lists.Lists {
		if list.Type == "block" && list.Enabled != nil && *list.Enabled {
			blocked++
		}
	}
	if blocked == 0 {
		return result, errors.New("Pi-hole has no enabled block list; filtering is not configured")
	}
	result.BlockedListCount = blocked

	// The blocked-domain count of the installed gravity database is a list
	// fact, independent of query logging, and proves the filter is populated.
	var summary struct {
		Gravity struct {
			DomainsBeingBlocked *int `json:"domains_being_blocked"`
		} `json:"gravity"`
	}
	if err := get("stats/summary", &summary); err != nil {
		return result, err
	}
	if summary.Gravity.DomainsBeingBlocked == nil || *summary.Gravity.DomainsBeingBlocked <= 0 {
		return result, errors.New("Pi-hole gravity holds no blocked domains; the filter is not populated")
	}
	result.BlockedDomains = *summary.Gravity.DomainsBeingBlocked
	return result, nil
}

// piholeLogin reads the session object of the login endpoint. Upstream
// answers a wrong password with HTTP 401 and the same session object
// (valid=false); a rejected second factor, a malformed payload or a rate
// limit is a different status and never yields a session.
func piholeLogin(session *http.Client, request *http.Request, destination any) error {
	response, err := session.Do(request)
	if err != nil {
		return errors.New("Pi-hole owner authentication request failed")
	}
	defer response.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(response.Body, piholeResponseLimit+1))
	defer clear(raw)
	if err != nil || len(raw) > piholeResponseLimit {
		return errors.New("Pi-hole owner authentication response is invalid or exceeds its response boundary")
	}
	switch response.StatusCode {
	case http.StatusOK:
		if json.Unmarshal(raw, destination) != nil {
			return errors.New("Pi-hole owner authentication response is invalid")
		}
		return nil
	case http.StatusUnauthorized:
		return errors.New("Pi-hole refused the existing custodied owner login")
	case http.StatusBadRequest:
		return errors.New("Pi-hole refused the owner login payload; a second factor may be required")
	case http.StatusTooManyRequests:
		return errors.New("Pi-hole refused the owner login: rate limited or no free session seat")
	default:
		return fmt.Errorf("Pi-hole owner authentication was refused (HTTP %s)", strconv.Itoa(response.StatusCode))
	}
}

// piholeRead performs one request and decodes a bounded JSON response.
func piholeRead(session *http.Client, request *http.Request, destination any) error {
	response, err := session.Do(request)
	if err != nil {
		return errors.New("Pi-hole observation request failed")
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return fmt.Errorf("Pi-hole observation refused (HTTP %s)", strconv.Itoa(response.StatusCode))
	}
	raw, err := io.ReadAll(io.LimitReader(response.Body, piholeResponseLimit+1))
	defer clear(raw)
	if err != nil || len(raw) > piholeResponseLimit || json.Unmarshal(raw, destination) != nil {
		return errors.New("Pi-hole observation is invalid or exceeds its response boundary")
	}
	return nil
}
