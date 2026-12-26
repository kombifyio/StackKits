package gateserver

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"time"

	"github.com/kombifyio/stackkits/internal/auth/accessgate"
	"github.com/kombifyio/stackkits/internal/identity"
)

// identityAppHosts resolves personal app hosts against the Authority's records.
type identityAppHosts struct{ root string }

func (a identityAppHosts) ResolveAppHost(_ context.Context, host string) (accessgate.AppHostGrant, error) {
	verifier, err := identity.HomeVerifierFor(a.root)
	if err != nil {
		return accessgate.AppHostGrant{}, err
	}
	record, err := verifier.ResolveHomeAppHost(host)
	if err != nil {
		return accessgate.AppHostGrant{}, err
	}
	return accessgate.AppHostGrant{
		Principal: withHouseholdGroups(a.root, accessgate.Principal{
			Subject: record.Account, Device: record.Device, AuthMethod: accessgate.AuthMethodAppHost, ExpiresAt: record.ExpiresAt,
		}),
		ID: record.ID, ServiceHost: record.ServiceHost, SignInUntil: record.SignInUntil,
	}, nil
}

func (a identityAppHosts) AppHostUsed(_ context.Context, grant accessgate.AppHostGrant) {
	if verifier, err := identity.HomeVerifierFor(a.root); err == nil {
		verifier.HomeAppHostUsed(identity.HomeAppHost{
			ID: grant.ID, Account: grant.Principal.Subject, Device: grant.Principal.Device, ExpiresAt: grant.Principal.ExpiresAt,
		})
	}
}

// applicationAccess asks the sign-in component packaged with Home Assistant on
// the core network (internal/hassoidc, AppAccessView). A release of it that does
// not know the question answers 404, and so does Home Assistant without it: the
// gate then lets nothing in. Secrets go nowhere else and into no message.
type applicationAccess struct{ client *http.Client }

const (
	appAccessPath    = "/api/stackkit/app-access"
	appAccessSchema  = "stackkit.app-access/v1"
	appAccessWebhook = "Stackkit-App-Webhook"
	// appAccessTimeout stays below the listener's write timeout.
	appAccessTimeout = 4 * time.Second
)

func newApplicationAccess() applicationAccess {
	return applicationAccess{client: &http.Client{
		Timeout: appAccessTimeout,
		Transport: &http.Transport{
			Proxy: nil, MaxIdleConnsPerHost: 4, MaxConnsPerHost: 16, IdleConnTimeout: 30 * time.Second,
			MaxResponseHeaderBytes: 16 << 10,
		},
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}}
}

func (a applicationAccess) CheckAppAccess(ctx context.Context, backend string, question accessgate.AppAccessQuestion) error {
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, backend+appAccessPath, nil)
	if err != nil {
		return errors.New("gateserver: the application cannot be asked")
	}
	request.Header.Set(accessgate.HeaderSubject, question.Subject)
	if question.Token != "" {
		request.Header.Set(accessgate.HeaderAuthorization, "Bearer "+question.Token)
	}
	if question.Webhook != "" {
		request.Header.Set(appAccessWebhook, question.Webhook)
	}
	response, err := a.client.Do(request)
	if err != nil {
		return errors.New("gateserver: the application did not answer")
	}
	defer func() { _ = response.Body.Close() }()
	var answer struct {
		Schema  string `json:"schema"`
		Allowed bool   `json:"allowed"`
	}
	if response.StatusCode != http.StatusOK || json.NewDecoder(io.LimitReader(response.Body, 4<<10)).Decode(&answer) != nil || answer.Schema != appAccessSchema {
		return errors.New("gateserver: the application does not bind personal hosts")
	}
	if !answer.Allowed {
		return accessgate.ErrAppAccessRefused
	}
	return nil
}
