package appsetup

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
)

type dokuWikiHTTPClient struct {
	base   *url.URL
	client *http.Client
}

type dokuWikiHTTPResponse struct {
	status   int
	location string
	body     []byte
}

func (c *dokuWikiHTTPClient) do(ctx context.Context, method, path string, form url.Values) (dokuWikiHTTPResponse, error) {
	var bodyBytes []byte
	var reader io.Reader
	if form != nil {
		bodyBytes = []byte(form.Encode())
		defer clear(bodyBytes)
		reader = bytes.NewReader(bodyBytes)
	}
	req, err := http.NewRequestWithContext(ctx, method, c.base.String()+path, reader)
	if err != nil {
		return dokuWikiHTTPResponse{}, errors.New("cannot construct DokuWiki setup request")
	}
	req.Header.Set("Accept", "text/html,text/plain;q=0.9,*/*;q=0.8")
	if form != nil {
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	}
	resp, err := c.client.Do(req)
	if err != nil {
		// Never wrap the transport error verbatim because it can quote URLs.
		return dokuWikiHTTPResponse{}, fmt.Errorf("DokuWiki setup %s %s request failed", method, strings.SplitN(path, "?", 2)[0])
	}
	defer resp.Body.Close()
	raw, readErr := io.ReadAll(io.LimitReader(resp.Body, dokuWikiResponseBodyLimit+1))
	if readErr != nil || len(raw) > dokuWikiResponseBodyLimit {
		clear(raw)
		return dokuWikiHTTPResponse{status: resp.StatusCode}, errors.New("DokuWiki setup response exceeded its boundary")
	}
	return dokuWikiHTTPResponse{
		status:   resp.StatusCode,
		location: resp.Header.Get("Location"),
		body:     raw,
	}, nil
}

func verifyDokuWikiHealth(ctx context.Context, client *dokuWikiHTTPClient) error {
	resp, err := client.do(ctx, http.MethodGet, "/health.php", nil)
	defer clear(resp.body)
	if err != nil {
		return err
	}
	if resp.status != http.StatusOK || strings.TrimSpace(string(resp.body)) != "ok" {
		return fmt.Errorf("DokuWiki health check reported an unhealthy service (HTTP %d)", resp.status)
	}
	return nil
}

func inspectDokuWikiInstaller(ctx context.Context, client *dokuWikiHTTPClient) (bool, error) {
	resp, err := client.do(ctx, http.MethodGet, "/install.php?l=en", nil)
	defer clear(resp.body)
	if err != nil {
		return false, err
	}
	if resp.status == http.StatusNotFound || resp.status == http.StatusForbidden {
		return false, nil
	}
	if resp.status != http.StatusOK {
		return false, fmt.Errorf("DokuWiki installer inspection refused (HTTP %d)", resp.status)
	}
	doc, err := parseDokuWikiHTML(resp.body)
	if err != nil {
		return false, err
	}
	if hasDokuWikiInstallerForm(doc) {
		return true, nil
	}
	text := string(resp.body)
	if strings.Contains(text, "The installer found some problems") {
		return false, errors.New("DokuWiki installer reported host or permission problems")
	}
	if strings.Contains(text, "only work with a new and unmodified") {
		return false, nil
	}
	return false, errors.New("DokuWiki installer returned an unexpected state")
}

func submitDokuWikiInstaller(ctx context.Context, client *dokuWikiHTTPClient, req DokuWikiOwnerRequest) error {
	if req.Email == "" {
		return errors.New("DokuWiki first owner setup requires a valid email")
	}
	if req.DisplayName == "" {
		return errors.New("DokuWiki first owner setup requires displayName")
	}
	// Select closed ACL (policy 2: @ALL 0, @user 8), disable public
	// registration (allowreg 0 -> disableactions = register), and omit d[pop]
	// so popularity telemetry stays disabled.
	form := url.Values{
		"l":            {"en"},
		"d[title]":     {req.SiteTitle},
		"d[acl]":       {"1"},
		"d[superuser]": {req.Username},
		"d[fullname]":  {req.DisplayName},
		"d[email]":     {req.Email},
		"d[password]":  {req.Password},
		"d[confirm]":   {req.Password},
		"d[policy]":    {"2"},
		"d[allowreg]":  {"0"},
		"d[license]":   {"cc-by-sa"},
		"submit":       {"Save"},
	}
	defer func() {
		form.Del("d[password]")
		form.Del("d[confirm]")
	}()
	resp, err := client.do(ctx, http.MethodPost, "/install.php", form)
	defer clear(resp.body)
	if err != nil {
		return err
	}
	if resp.status != http.StatusOK {
		return fmt.Errorf("DokuWiki installer submission refused (HTTP %d)", resp.status)
	}
	doc, err := parseDokuWikiHTML(resp.body)
	if err != nil {
		return err
	}
	text := string(resp.body)
	if hasDokuWikiInstallerForm(doc) ||
		strings.Contains(text, "Some errors occurred while writing") ||
		strings.Contains(text, "The installer found some problems") ||
		strings.Contains(text, "only work with a new and unmodified") ||
		!strings.Contains(text, "The configuration was finished successfully") {
		return errors.New("DokuWiki installer did not finish configuring the first administrator")
	}
	return nil
}

func verifyDokuWikiAnonymousClosed(ctx context.Context, anonClient *dokuWikiHTTPClient) error {
	startResp, err := anonClient.do(ctx, http.MethodGet, "/doku.php?id=start", nil)
	defer clear(startResp.body)
	if err != nil {
		return err
	}
	switch startResp.status {
	case http.StatusUnauthorized, http.StatusForbidden:
		// Explicit HTTP denial is accepted.
	case http.StatusOK:
		doc, parseErr := parseDokuWikiHTML(startResp.body)
		if parseErr != nil {
			return parseErr
		}
		classes := extractDokuWikiTopClasses(doc)
		if !classes["mode_denied"] || classes["loggedIn"] || classes["mode_show"] {
			return errors.New("DokuWiki did not deny anonymous read access; verify closed ACL policy (@ALL 0)")
		}
	default:
		return fmt.Errorf("DokuWiki anonymous access check returned unexpected HTTP %d", startResp.status)
	}

	regResp, err := anonClient.do(ctx, http.MethodGet, "/doku.php?do=register", nil)
	defer clear(regResp.body)
	if err != nil {
		return err
	}
	switch regResp.status {
	case http.StatusUnauthorized, http.StatusForbidden:
		// Explicit HTTP denial is accepted.
	case http.StatusOK:
		doc, parseErr := parseDokuWikiHTML(regResp.body)
		if parseErr != nil {
			return parseErr
		}
		classes := extractDokuWikiTopClasses(doc)
		if hasElementByID(doc, "dw__register") || classes["mode_register"] || classes["loggedIn"] || (!classes["mode_denied"] && !classes["mode_login"]) {
			return errors.New("DokuWiki public registration is enabled; disable the register action before completing setup")
		}
	default:
		return fmt.Errorf("DokuWiki registration check returned unexpected HTTP %d", regResp.status)
	}
	return nil
}
