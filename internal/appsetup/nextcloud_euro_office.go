package appsetup

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"path"
	"strconv"
	"strings"
	"time"
)

const (
	// NextcloudEuroOfficeSetupAction installs or preserves the pinned upstream
	// eurooffice Nextcloud connector app, configures DocumentServerUrl,
	// internal peer URLs and the custodied JWT secret via stdin (never CLI
	// arguments), reads back non-secret config, and runs the live upstream
	// `occ eurooffice:documentserver --check` round-trip verification.
	NextcloudEuroOfficeSetupAction = "nextcloud-euro-office-setup"

	// Upstream evidence (verified 2026-12-16):
	// - Repo: github.com/Euro-Office/eurooffice-nextcloud (appinfo/info.xml:
	//   <id>eurooffice</id>, <version>11.0.7</version>,
	//   <nextcloud min-version="33" max-version="36"/>).
	// - Official signed Nextcloud App Store release:
	//   github.com/nextcloud-releases/eurooffice tag v11.0.7.
	EuroOfficeConnectorAppID         = "eurooffice"
	EuroOfficeConnectorPinnedVersion = "11.0.7"
	EuroOfficeConnectorArchiveURL    = "https://github.com/nextcloud-releases/eurooffice/releases/download/v11.0.7/eurooffice-v11.0.7.tar.gz"
	EuroOfficeConnectorArchiveSHA256 = "309e8cd1f0b6040a87a7957ea972757cc67ba6d4f92f16e8f6d7919c56fb336d"
	EuroOfficeConnectorArchiveBytes  = int64(4912850)

	// Fixed internal peer-network endpoints shared across nextcloud-internal.
	EuroOfficeInternalURL       = "http://euro-office/"
	NextcloudInternalStorageURL = "http://nextcloud/"
	EuroOfficeJWTHeader         = "Authorization"

	// Upstream eurooffice/lib/DocumentService.php refuses secrets < 32 chars.
	EuroOfficeJWTSecretMinLen = 32
)

// NextcloudStatus is the non-secret readiness readback from `occ status --output=json`.
type NextcloudStatus struct {
	Installed      bool   `json:"installed"`
	Maintenance    bool   `json:"maintenance"`
	NeedsDBUpgrade bool   `json:"needsDbUpgrade"`
	VersionString  string `json:"versionstring"`
}

// NextcloudAppList is the enabled/disabled app inventory from `occ app:list --output=json`.
type NextcloudAppList struct {
	Enabled  map[string]string `json:"enabled"`
	Disabled map[string]string `json:"disabled"`
}

// NextcloudEuroOfficeConfig carries the non-secret connector configuration
// keys verified against Euro-Office/eurooffice-nextcloud lib/AppConfig.php.
type NextcloudEuroOfficeConfig struct {
	DocumentServerURL         string
	DocumentServerInternalURL string
	StorageURL                string
	JWTHeader                 string
}

// NextcloudEuroOfficeReadback is the secret-free state observed after config import.
type NextcloudEuroOfficeReadback struct {
	Enabled                   bool
	Version                   string
	DocumentServerURL         string
	DocumentServerInternalURL string
	StorageURL                string
	JWTHeader                 string
}

// NextcloudEuroOfficeCheckResult is the parsed live result of
// `occ eurooffice:documentserver --check`.
type NextcloudEuroOfficeCheckResult struct {
	DocumentServerURL     string
	DocumentServerVersion string
}

// NextcloudOfficeHost is the closed Nextcloud container boundary owned by the
// standalone Compose executor; it exposes no arbitrary shell or occ execution.
type NextcloudOfficeHost interface {
	Status(ctx context.Context) (NextcloudStatus, error)
	AppList(ctx context.Context) (NextcloudAppList, error)
	InstallConnectorArchive(ctx context.Context, archive []byte) error
	EnableConnectorApp(ctx context.Context) error
	EnsureTrustedDomains(ctx context.Context, domains ...string) error
	SetOverwriteCLIURL(ctx context.Context, origin string) error
	ImportConnectorConfig(ctx context.Context, cfg NextcloudEuroOfficeConfig, jwtSecret []byte) error
	ReadbackConnectorConfig(ctx context.Context) (NextcloudEuroOfficeReadback, error)
	CheckDocumentServer(ctx context.Context) (NextcloudEuroOfficeCheckResult, error)
}

// NextcloudEuroOfficeRequest is the plan-bound setup input. Secrets travel
// only in memory and never enter CLI args, outputs, or setup receipts.
type NextcloudEuroOfficeRequest struct {
	DocumentServerURL             string
	NextcloudOrigin               string
	ExpectedNextcloudRelease      string
	ExpectedDocumentServerVersion string
	JWTSecret                     []byte
	FetchArchive                  func(ctx context.Context) ([]byte, error)
	BootstrapWait                 time.Duration
	BootstrapPollInterval         time.Duration
}

// NextcloudEuroOfficeResult is the secret-free verified connector observation.
type NextcloudEuroOfficeResult struct {
	ConnectorAppID          string `json:"connectorAppId"`
	ConnectorVersion        string `json:"connectorVersion"`
	DocumentServerURL       string `json:"documentServerUrl"`
	DocumentServerInternal  string `json:"documentServerInternalUrl"`
	StorageURL              string `json:"storageUrl"`
	JWTHeader               string `json:"jwtHeader"`
	DocumentServerVersion   string `json:"documentServerVersion"`
	InstalledFresh          bool   `json:"installedFresh"`
	ExistingPreserved       bool   `json:"existingPreserved"`
	ConnectionCheckVerified bool   `json:"connectionCheckVerified"`
}

// VerifyEuroOfficeDocumentServer probes the admitted Euro-Office DocumentServer
// loopback endpoint: /healthcheck must return "true" and a JWT-signed
// CommandService.ashx {"c":"version"} call must succeed with error == 0 and the
// expected release prefix. No secret or token is emitted in errors.
func VerifyEuroOfficeDocumentServer(ctx context.Context, client *http.Client, baseURL, expectedRelease string, jwtSecret []byte) (string, error) {
	if ctx == nil {
		return "", errors.New("Euro-Office verification requires a bounded caller context")
	}
	if err := validateEuroOfficeJWTSecret(jwtSecret); err != nil {
		return "", err
	}
	base, err := url.Parse(strings.TrimRight(strings.TrimSpace(baseURL), "/"))
	if err != nil || (base.Scheme != "http" && base.Scheme != "https") || base.Host == "" || base.User != nil || client == nil || client.Transport == nil {
		return "", errors.New("Euro-Office verification requires the admitted loopback HTTP endpoint and transport")
	}
	session := &http.Client{
		Transport:     client.Transport,
		Timeout:       30 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, base.String()+"/healthcheck", nil)
	if err != nil {
		return "", errors.New("cannot construct Euro-Office healthcheck request")
	}
	resp, err := session.Do(req)
	if err != nil {
		return "", errors.New("Euro-Office healthcheck request failed")
	}
	healthRaw, readErr := io.ReadAll(io.LimitReader(resp.Body, 4096))
	_ = resp.Body.Close()
	if readErr != nil || resp.StatusCode != http.StatusOK || strings.TrimSpace(string(healthRaw)) != "true" {
		return "", fmt.Errorf("Euro-Office healthcheck failed (HTTP %d)", resp.StatusCode)
	}

	now := time.Now().UTC().Unix()
	bodyClaims := map[string]any{"c": "version", "iat": now, "exp": now + 300}
	headerClaims := map[string]any{"payload": map[string]any{"c": "version"}, "iat": now, "exp": now + 300}
	bodyToken, err := signEuroOfficeHS256JWT(bodyClaims, jwtSecret)
	if err != nil {
		return "", errors.New("cannot sign Euro-Office JWT command body")
	}
	headerToken, err := signEuroOfficeHS256JWT(headerClaims, jwtSecret)
	if err != nil {
		return "", errors.New("cannot sign Euro-Office JWT command header")
	}
	payload, err := json.Marshal(map[string]any{"c": "version", "token": bodyToken})
	if err != nil {
		return "", errors.New("cannot encode Euro-Office command payload")
	}
	defer clear(payload)

	cmdReq, err := http.NewRequestWithContext(ctx, http.MethodPost, base.String()+"/coauthoring/CommandService.ashx", bytes.NewReader(payload))
	if err != nil {
		return "", errors.New("cannot construct Euro-Office command request")
	}
	cmdReq.Header.Set("Content-Type", "application/json")
	cmdReq.Header.Set(EuroOfficeJWTHeader, "Bearer "+headerToken)
	cmdResp, err := session.Do(cmdReq)
	if err != nil {
		return "", errors.New("Euro-Office JWT command verification failed")
	}
	cmdRaw, cmdReadErr := io.ReadAll(io.LimitReader(cmdResp.Body, 64<<10))
	_ = cmdResp.Body.Close()
	if cmdReadErr != nil || cmdResp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("Euro-Office JWT command verification refused (HTTP %d)", cmdResp.StatusCode)
	}
	var cmdResult struct {
		Error   int    `json:"error"`
		Version string `json:"version"`
	}
	if err := json.Unmarshal(cmdRaw, &cmdResult); err != nil {
		return "", errors.New("Euro-Office command response is invalid JSON")
	}
	if cmdResult.Error != 0 {
		return "", fmt.Errorf("Euro-Office rejected the custodied JWT command (error %d)", cmdResult.Error)
	}
	version := strings.TrimSpace(cmdResult.Version)
	if version == "" {
		return "", errors.New("Euro-Office command response omitted its version")
	}
	if prefix := euroOfficeMajorMinorPrefix(expectedRelease); prefix != "" && !strings.HasPrefix(version, prefix) {
		return "", fmt.Errorf("running Euro-Office version %q differs from admitted release %q", version, expectedRelease)
	}
	return version, nil
}

// SetupNextcloudEuroOffice installs or preserves the pinned eurooffice
// connector app in Nextcloud, aligns trusted_domains and overwrite.cli.url,
// imports the connector URLs and custodied JWT secret via stdin, reads back the
// non-secret settings, and runs the live upstream connection round-trip check.
func SetupNextcloudEuroOffice(ctx context.Context, host NextcloudOfficeHost, req NextcloudEuroOfficeRequest) (NextcloudEuroOfficeResult, error) {
	if ctx == nil || host == nil {
		return NextcloudEuroOfficeResult{}, errors.New("Nextcloud Euro-Office setup requires a bounded context and admitted host")
	}
	if err := validateEuroOfficeJWTSecret(req.JWTSecret); err != nil {
		return NextcloudEuroOfficeResult{}, err
	}
	docServerURL, err := normalizeHTTPSOriginWithSlash(req.DocumentServerURL, "DocumentServerUrl")
	if err != nil {
		return NextcloudEuroOfficeResult{}, err
	}
	nextcloudOrigin, nextcloudHost, err := normalizeHTTPSOriginAndHost(req.NextcloudOrigin, "Nextcloud origin")
	if err != nil {
		return NextcloudEuroOfficeResult{}, err
	}

	status, err := waitNextcloudReady(ctx, host.Status, req.BootstrapWait, req.BootstrapPollInterval)
	if err != nil {
		return NextcloudEuroOfficeResult{}, err
	}
	if expected := nextcloudReleaseVersion(req.ExpectedNextcloudRelease); expected != "" && strings.TrimSpace(status.VersionString) != expected {
		return NextcloudEuroOfficeResult{}, fmt.Errorf("running Nextcloud version %q differs from the admitted release %q", strings.TrimSpace(status.VersionString), req.ExpectedNextcloudRelease)
	}

	apps, err := host.AppList(ctx)
	if err != nil {
		return NextcloudEuroOfficeResult{}, fmt.Errorf("inspect installed Nextcloud apps: %w", err)
	}
	installedFresh, existingPreserved := false, false
	enabledVersion, isEnabled := apps.Enabled[EuroOfficeConnectorAppID]
	disabledVersion, isDisabled := apps.Disabled[EuroOfficeConnectorAppID]
	switch {
	case isEnabled && compareSemver(enabledVersion, EuroOfficeConnectorPinnedVersion) >= 0:
		existingPreserved = true
	case isDisabled && compareSemver(disabledVersion, EuroOfficeConnectorPinnedVersion) >= 0:
		if err := host.EnableConnectorApp(ctx); err != nil {
			return NextcloudEuroOfficeResult{}, fmt.Errorf("enable existing %s connector app: %w", EuroOfficeConnectorAppID, err)
		}
		existingPreserved = true
	case isEnabled || isDisabled:
		// Never unpack an archive over a live, older connector directory.
		return NextcloudEuroOfficeResult{}, errors.New("upgrade the existing eurooffice connector in Nextcloud before configuring collaboration")
	default:
		fetch := req.FetchArchive
		if fetch == nil {
			fetch = func(fetchCtx context.Context) ([]byte, error) {
				return DownloadEuroOfficeConnectorArchive(fetchCtx, nil)
			}
		}
		archive, fetchErr := fetch(ctx)
		if fetchErr != nil {
			return NextcloudEuroOfficeResult{}, fmt.Errorf("fetch pinned %s %s connector archive: %w", EuroOfficeConnectorAppID, EuroOfficeConnectorPinnedVersion, fetchErr)
		}
		if err := ValidateEuroOfficeConnectorArchive(archive); err != nil {
			return NextcloudEuroOfficeResult{}, err
		}
		if err := host.InstallConnectorArchive(ctx, archive); err != nil {
			return NextcloudEuroOfficeResult{}, fmt.Errorf("install pinned %s %s connector app: %w", EuroOfficeConnectorAppID, EuroOfficeConnectorPinnedVersion, err)
		}
		installedFresh = true
	}

	if err := host.EnsureTrustedDomains(ctx, nextcloudHost, "nextcloud"); err != nil {
		return NextcloudEuroOfficeResult{}, fmt.Errorf("ensure Nextcloud trusted_domains for Euro-Office callbacks: %w", err)
	}
	if err := host.SetOverwriteCLIURL(ctx, nextcloudOrigin); err != nil {
		return NextcloudEuroOfficeResult{}, fmt.Errorf("set Nextcloud overwrite.cli.url: %w", err)
	}

	cfg := NextcloudEuroOfficeConfig{
		DocumentServerURL:         docServerURL,
		DocumentServerInternalURL: EuroOfficeInternalURL,
		StorageURL:                NextcloudInternalStorageURL,
		JWTHeader:                 EuroOfficeJWTHeader,
	}
	if err := host.ImportConnectorConfig(ctx, cfg, req.JWTSecret); err != nil {
		return NextcloudEuroOfficeResult{}, fmt.Errorf("configure Nextcloud %s connector: %w", EuroOfficeConnectorAppID, err)
	}

	readback, err := host.ReadbackConnectorConfig(ctx)
	if err != nil {
		return NextcloudEuroOfficeResult{}, fmt.Errorf("read back Nextcloud %s connector config: %w", EuroOfficeConnectorAppID, err)
	}
	if !readback.Enabled || compareSemver(readback.Version, EuroOfficeConnectorPinnedVersion) < 0 {
		return NextcloudEuroOfficeResult{}, fmt.Errorf("Nextcloud %s connector readback failed (enabled=%t version=%q)", EuroOfficeConnectorAppID, readback.Enabled, readback.Version)
	}
	if readback.DocumentServerURL != cfg.DocumentServerURL ||
		readback.DocumentServerInternalURL != cfg.DocumentServerInternalURL ||
		readback.StorageURL != cfg.StorageURL ||
		readback.JWTHeader != cfg.JWTHeader {
		return NextcloudEuroOfficeResult{}, errors.New("Nextcloud eurooffice connector readback differs from the plan-bound URLs and JWT header")
	}

	check, err := host.CheckDocumentServer(ctx)
	if err != nil {
		return NextcloudEuroOfficeResult{}, fmt.Errorf("Nextcloud Euro-Office live connection check failed: %w", err)
	}
	if check.DocumentServerURL != cfg.DocumentServerURL || strings.TrimSpace(check.DocumentServerVersion) == "" {
		return NextcloudEuroOfficeResult{}, errors.New("Nextcloud Euro-Office live connection check returned an unexpected server URL or empty version")
	}
	if prefix := euroOfficeMajorMinorPrefix(req.ExpectedDocumentServerVersion); prefix != "" && !strings.HasPrefix(check.DocumentServerVersion, prefix) {
		return NextcloudEuroOfficeResult{}, fmt.Errorf("Euro-Office version %q observed by Nextcloud differs from admitted release %q", check.DocumentServerVersion, req.ExpectedDocumentServerVersion)
	}

	return NextcloudEuroOfficeResult{
		ConnectorAppID:          EuroOfficeConnectorAppID,
		ConnectorVersion:        readback.Version,
		DocumentServerURL:       readback.DocumentServerURL,
		DocumentServerInternal:  readback.DocumentServerInternalURL,
		StorageURL:              readback.StorageURL,
		JWTHeader:               readback.JWTHeader,
		DocumentServerVersion:   check.DocumentServerVersion,
		InstalledFresh:          installedFresh,
		ExistingPreserved:       existingPreserved,
		ConnectionCheckVerified: true,
	}, nil
}

// DownloadEuroOfficeConnectorArchive downloads the pinned signed Nextcloud App
// Store release archive of eurooffice v11.0.7 and verifies its exact size,
// SHA-256 digest, and tar entry safety before returning.
func DownloadEuroOfficeConnectorArchive(ctx context.Context, client *http.Client) ([]byte, error) {
	return euroOfficeArchive.download(ctx, client)
}

func ValidateEuroOfficeConnectorArchive(data []byte) error {
	return euroOfficeArchive.validate(data)
}

// Both apps are independent signed Nextcloud Store releases with pinned archives.
type nextcloudArchive struct {
	id, url, digest string
	size            int64
}

var euroOfficeArchive = nextcloudArchive{EuroOfficeConnectorAppID, EuroOfficeConnectorArchiveURL, EuroOfficeConnectorArchiveSHA256, EuroOfficeConnectorArchiveBytes}

func (app nextcloudArchive) download(ctx context.Context, client *http.Client) ([]byte, error) {
	if client == nil {
		client = &http.Client{Timeout: 2 * time.Minute}
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, app.url, nil)
	if err != nil {
		return nil, errors.New("cannot construct connector archive download request")
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("download pinned Nextcloud app archive: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("pinned Nextcloud app archive returned HTTP %d", resp.StatusCode)
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, app.size+1))
	if err != nil {
		return nil, fmt.Errorf("read pinned Nextcloud app archive: %w", err)
	}
	if err := app.validate(data); err != nil {
		return nil, err
	}
	return data, nil
}

// Only extract the pinned app directory. Paths and file types are checked before tar receives any bytes.
func (app nextcloudArchive) validate(data []byte) error {
	if int64(len(data)) != app.size {
		return fmt.Errorf("Nextcloud app archive size %d differs from pinned %d bytes", len(data), app.size)
	}
	sum := sha256.Sum256(data)
	if hex.EncodeToString(sum[:]) != app.digest {
		return errors.New("Nextcloud app archive SHA-256 differs from its pinned release")
	}
	gz, err := gzip.NewReader(bytes.NewReader(data))
	if err != nil {
		return fmt.Errorf("open Nextcloud app gzip stream: %w", err)
	}
	defer gz.Close()
	tr := tar.NewReader(gz)
	hasInfoXML := false
	for {
		hdr, err := tr.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return fmt.Errorf("read Nextcloud app tar entry: %w", err)
		}
		if hdr.Typeflag == tar.TypeXGlobalHeader || hdr.Typeflag == tar.TypeXHeader {
			continue
		}
		if hdr.Typeflag != tar.TypeDir && hdr.Typeflag != tar.TypeReg {
			return fmt.Errorf("Nextcloud app archive contains unsupported entry type %q for %q", hdr.Typeflag, hdr.Name)
		}
		cleaned := path.Clean(strings.TrimPrefix(hdr.Name, "./"))
		if strings.HasPrefix(hdr.Name, "/") || strings.Contains(hdr.Name, "\\") ||
			cleaned == "." || cleaned == ".." || strings.Contains("/"+hdr.Name+"/", "/../") ||
			(cleaned != app.id && !strings.HasPrefix(cleaned, app.id+"/")) {
			return fmt.Errorf("Nextcloud app archive entry %q escapes %s/", hdr.Name, app.id)
		}
		if hdr.Typeflag == tar.TypeReg && cleaned == app.id+"/appinfo/info.xml" {
			hasInfoXML = true
		}
	}
	if !hasInfoXML {
		return errors.New("Nextcloud app archive is missing appinfo/info.xml")
	}
	return nil
}

// ParseEuroOfficeDocumentServerCheckOutput parses the exact stdout emitted by
// Euro-Office/eurooffice-nextcloud lib/Command/DocumentServer.php:
//
//	Document server <url> version <version> is successfully connected
func ParseEuroOfficeDocumentServerCheckOutput(raw string) (NextcloudEuroOfficeCheckResult, error) {
	for _, line := range strings.Split(raw, "\n") {
		trimmed := strings.TrimSpace(line)
		const prefix = "Document server "
		const middle = " version "
		const suffix = " is successfully connected"
		if !strings.HasPrefix(trimmed, prefix) || !strings.HasSuffix(trimmed, suffix) {
			continue
		}
		body := strings.TrimSuffix(strings.TrimPrefix(trimmed, prefix), suffix)
		idx := strings.LastIndex(body, middle)
		if idx <= 0 {
			continue
		}
		serverURL := strings.TrimSpace(body[:idx])
		version := strings.TrimSpace(body[idx+len(middle):])
		if serverURL != "" && version != "" {
			return NextcloudEuroOfficeCheckResult{
				DocumentServerURL:     serverURL,
				DocumentServerVersion: version,
			}, nil
		}
	}
	return NextcloudEuroOfficeCheckResult{}, errors.New("occ eurooffice:documentserver --check did not report a verified connection")
}

// waitNextcloudReady checks readiness before the first authenticated request
// and again through occ before changing a connector. Only the status call is
// retried. Never repeat an administrator login or run an upgrade here.
func waitNextcloudReady(ctx context.Context, read func(context.Context) (NextcloudStatus, error), wait, interval time.Duration) (NextcloudStatus, error) {
	if wait > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, wait)
		defer cancel()
	}
	if interval <= 0 {
		interval = 2 * time.Second
	}
	for {
		status, err := read(ctx)
		if err == nil {
			switch {
			case status.NeedsDBUpgrade:
				return NextcloudStatus{}, errors.New("Nextcloud requires a database upgrade before running application setup")
			case status.Installed && status.Maintenance:
				return NextcloudStatus{}, errors.New("Nextcloud is in maintenance mode. Exit maintenance before running application setup")
			case status.Installed:
				return status, nil
			}
			err = errors.New("first-boot installation has not completed yet")
		}
		if wait <= 0 {
			return NextcloudStatus{}, fmt.Errorf("observe Nextcloud status: %w", err)
		}
		select {
		case <-ctx.Done():
			return NextcloudStatus{}, fmt.Errorf("waiting for Nextcloud to initialize: %w (last status check: %w)", ctx.Err(), err)
		case <-time.After(interval):
		}
	}
}

func validateEuroOfficeJWTSecret(secret []byte) error {
	if len(secret) < EuroOfficeJWTSecretMinLen || len(secret) > 4096 {
		return fmt.Errorf("Euro-Office JWT secret must be between %d and 4096 bytes", EuroOfficeJWTSecretMinLen)
	}
	if strings.ContainsAny(string(secret), "\x00\r\n \t") {
		return errors.New("Euro-Office JWT secret contains invalid control or whitespace characters")
	}
	return nil
}

func normalizeHTTPSOriginWithSlash(raw, label string) (string, error) {
	origin, _, err := normalizeHTTPSOriginAndHost(raw, label)
	if err != nil {
		return "", err
	}
	return origin + "/", nil
}

func normalizeHTTPSOriginAndHost(raw, label string) (string, string, error) {
	trimmed := strings.TrimRight(strings.TrimSpace(raw), "/")
	parsed, err := url.Parse(trimmed)
	if err != nil || parsed.Scheme != "https" || parsed.Host == "" || parsed.User != nil || parsed.Path != "" || parsed.RawQuery != "" || parsed.Fragment != "" {
		return "", "", fmt.Errorf("%s must be a clean HTTPS origin", label)
	}
	return "https://" + parsed.Host, parsed.Host, nil
}

func signEuroOfficeHS256JWT(claims map[string]any, secret []byte) (string, error) {
	headerBytes, err := json.Marshal(map[string]string{"alg": "HS256", "typ": "JWT"})
	if err != nil {
		return "", err
	}
	payloadBytes, err := json.Marshal(claims)
	if err != nil {
		return "", err
	}
	defer clear(payloadBytes)
	signingInput := base64.RawURLEncoding.EncodeToString(headerBytes) + "." + base64.RawURLEncoding.EncodeToString(payloadBytes)
	mac := hmac.New(sha256.New, secret)
	_, _ = mac.Write([]byte(signingInput))
	sig := mac.Sum(nil)
	defer clear(sig)
	return signingInput + "." + base64.RawURLEncoding.EncodeToString(sig), nil
}

func euroOfficeMajorMinorPrefix(release string) string {
	trimmed := strings.TrimPrefix(strings.TrimSpace(release), "v")
	parts := strings.Split(trimmed, ".")
	if len(parts) < 2 {
		return ""
	}
	if _, err := strconv.Atoi(parts[0]); err != nil {
		return ""
	}
	if _, err := strconv.Atoi(parts[1]); err != nil {
		return ""
	}
	return parts[0] + "." + parts[1] + "."
}

// compareSemver compares dotted numeric version strings (e.g. "11.0.7").
func compareSemver(a, b string) int {
	pa := strings.Split(strings.TrimPrefix(strings.TrimSpace(a), "v"), ".")
	pb := strings.Split(strings.TrimPrefix(strings.TrimSpace(b), "v"), ".")
	n := len(pa)
	if len(pb) > n {
		n = len(pb)
	}
	for i := 0; i < n; i++ {
		var va, vb int
		if i < len(pa) {
			va, _ = strconv.Atoi(strings.SplitN(pa[i], "-", 2)[0])
		}
		if i < len(pb) {
			vb, _ = strconv.Atoi(strings.SplitN(pb[i], "-", 2)[0])
		}
		if va < vb {
			return -1
		}
		if va > vb {
			return 1
		}
	}
	return 0
}
