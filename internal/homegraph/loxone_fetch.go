package homegraph

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// FetchLoxoneStructure reads /data/LoxAPP3.json from the Miniserver at baseURL
// (https only, without embedded credentials) using HTTP basic auth. It only
// reads. Credentials are never logged and never included in returned errors.
func FetchLoxoneStructure(ctx context.Context, baseURL, user, pass string) ([]byte, error) {
	return FetchLoxoneStructureWith(ctx, nil, baseURL, user, pass)
}

// FetchLoxoneStructureWith is FetchLoxoneStructure with a caller-supplied HTTP
// client, for example one that pins the Miniserver's self-signed certificate.
// A nil client uses a TLS 1.2+ client with a 30 s timeout. Redirects are refused.
func FetchLoxoneStructureWith(ctx context.Context, client *http.Client, baseURL, user, pass string) ([]byte, error) {
	targetURL, err := normalizeLoxoneURL(baseURL)
	if err != nil {
		return nil, err
	}
	c := loxoneFetchClient(client)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, targetURL, nil)
	if err != nil {
		return nil, errors.New("homegraph: build Loxone request")
	}
	req.Header.Set("Accept", "application/json")
	req.SetBasicAuth(user, pass)
	resp, err := c.Do(req)
	if err != nil {
		return nil, errors.New("homegraph: fetch Loxone structure failed")
	}
	defer resp.Body.Close()
	if resp.StatusCode >= http.StatusMultipleChoices && resp.StatusCode < http.StatusBadRequest {
		return nil, fmt.Errorf("%w (status %d)", ErrLoxoneRedirectRefused, resp.StatusCode)
	}
	if resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden {
		return nil, fmt.Errorf("%w (status %d)", ErrLoxoneAuthRejected, resp.StatusCode)
	}
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("homegraph: Loxone structure request returned status %d", resp.StatusCode)
	}
	if resp.ContentLength > MaxLoxoneBytes {
		return nil, ErrLoxoneStructureTooLarge
	}
	b, err := io.ReadAll(io.LimitReader(resp.Body, MaxLoxoneBytes+1))
	if err != nil {
		clear(b)
		return nil, errors.New("homegraph: read Loxone structure failed")
	}
	if len(b) > MaxLoxoneBytes {
		clear(b)
		return nil, ErrLoxoneStructureTooLarge
	}
	return b, nil
}

func normalizeLoxoneURL(baseURL string) (string, error) {
	raw := strings.TrimSpace(baseURL)
	if raw == "" {
		return "", ErrLoxoneInvalidBaseURL
	}
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "https" || u.Host == "" || u.Hostname() == "" || u.Opaque != "" || u.User != nil {
		return "", ErrLoxoneInvalidBaseURL
	}
	if u.RawQuery != "" || u.ForceQuery || u.Fragment != "" {
		return "", ErrLoxoneInvalidBaseURL
	}
	cleanPath := strings.TrimRight(u.Path, "/")
	if !strings.HasSuffix(cleanPath, loxoneStructurePath) {
		cleanPath += loxoneStructurePath
	}
	u.Path = cleanPath
	u.RawPath = ""
	return u.String(), nil
}

func loxoneFetchClient(client *http.Client) http.Client {
	var c http.Client
	if client == nil {
		transport := http.DefaultTransport.(*http.Transport).Clone()
		transport.TLSClientConfig = &tls.Config{MinVersion: tls.VersionTLS12}
		c = http.Client{Timeout: 30 * time.Second, Transport: transport}
	} else {
		c = *client
	}
	c.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	return c
}
