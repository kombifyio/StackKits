package releaseindex

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"path"
	"strings"
	"sync"
	"time"
)

const (
	defaultGitHubAPI              = "https://api.github.com"
	defaultGitHubRequestTimeout   = 30 * time.Second
	defaultGitHubLongBodyTimeout  = 15 * time.Minute
	defaultGitHubStallGuardPeriod = 30 * time.Second
)

// maxReleaseListBytes bounds one page of the GitHub release listing. A page
// carries every asset of up to 100 releases (about 12 MiB for ~50 assets per
// release), far more than one release index. Releases are decoded one at a
// time, so only the bound, not the page, is held in memory.
const maxReleaseListBytes int64 = 64 << 20

type GitHubSource struct {
	Client         *http.Client
	longBodyClient *http.Client
	APIBaseURL     string
	Repository     string
}

func NewGitHubSource(client *http.Client) *GitHubSource {
	longBodyClient := client
	if client == nil {
		// Metadata requests keep the original 30 s total timeout. Only the
		// large archive body uses a separate long-body client, which keeps
		// connection/header timeouts and cancels a stalled body read.
		client = &http.Client{Timeout: defaultGitHubRequestTimeout}
		longBodyClient = &http.Client{
			Timeout:   defaultGitHubLongBodyTimeout,
			Transport: newGitHubDownloadTransport(),
		}
	}
	return &GitHubSource{Client: client, longBodyClient: longBodyClient, APIBaseURL: defaultGitHubAPI, Repository: "kombifyio/stackKits"}
}

func newGitHubDownloadTransport() *http.Transport {
	var transport *http.Transport
	if base, ok := http.DefaultTransport.(*http.Transport); ok {
		transport = base.Clone()
	} else {
		transport = &http.Transport{
			Proxy:                 http.ProxyFromEnvironment,
			DialContext:           (&net.Dialer{Timeout: 30 * time.Second, KeepAlive: 30 * time.Second}).DialContext,
			ForceAttemptHTTP2:     true,
			MaxIdleConns:          10,
			IdleConnTimeout:       90 * time.Second,
			TLSHandshakeTimeout:   15 * time.Second,
			ExpectContinueTimeout: 1 * time.Second,
		}
	}
	transport.ResponseHeaderTimeout = defaultGitHubRequestTimeout
	return transport
}

// NewGitHubFixtureSource creates the hermetic HTTP adapter used by the
// standalone OSS E2E. It deliberately accepts only loopback and the reserved
// .localhost namespace; public release URLs retain the GitHub-only policy.
func NewGitHubFixtureSource(client *http.Client, apiBaseURL string) (*GitHubSource, error) {
	parsed, err := url.Parse(strings.TrimSpace(apiBaseURL))
	if err != nil {
		return nil, fmt.Errorf("parse GitHub release fixture URL: %w", err)
	}
	if parsed.Scheme != "http" || parsed.User != nil || parsed.RawQuery != "" || parsed.Fragment != "" ||
		!isLoopbackFixtureHost(parsed.Hostname()) || parsed.Port() == "" {
		return nil, fmt.Errorf("GitHub release fixture URL must be an explicit HTTP loopback or .localhost endpoint")
	}
	source := NewGitHubSource(client)
	source.APIBaseURL = strings.TrimRight(parsed.String(), "/")
	return source, nil
}

func (source *GitHubSource) ListReleases(ctx context.Context) ([]Release, error) {
	if source == nil || source.Client == nil {
		return nil, fmt.Errorf("GitHub HTTP client is required")
	}
	if source.Repository != "kombifyio/stackKits" {
		return nil, fmt.Errorf("GitHub release repository %q is not trusted", source.Repository)
	}
	endpoint := strings.TrimRight(source.APIBaseURL, "/") + "/repos/" + source.Repository + "/releases?per_page=100"
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return nil, err
	}
	request.Header.Set("Accept", "application/vnd.github+json")
	request.Header.Set("X-GitHub-Api-Version", "2022-11-28")
	response, err := source.Client.Do(request)
	if err != nil {
		return nil, err
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("GitHub releases returned HTTP %d", response.StatusCode)
	}
	decoder := json.NewDecoder(io.LimitReader(response.Body, maxReleaseListBytes))
	if err := expectReleaseListDelim(decoder, '['); err != nil {
		return nil, err
	}
	releases := []Release{}
	for decoder.More() {
		release, err := decodeGitHubRelease(decoder)
		if err != nil {
			return nil, err
		}
		if release != nil {
			releases = append(releases, *release)
		}
	}
	if err := expectReleaseListDelim(decoder, ']'); err != nil {
		return nil, err
	}
	return releases, nil
}

// GetRelease resolves one exact tag independently of the newest release page.
// It provides metadata only: Resolver and Installer still authenticate every
// index, archive and cached receipt before an executable can be used.
func (source *GitHubSource) GetRelease(ctx context.Context, tag string) (Release, error) {
	if source == nil || source.Client == nil || source.Repository != "kombifyio/stackKits" {
		return Release{}, fmt.Errorf("trusted GitHub release source is required")
	}
	_, exact, err := normalizeTarget(tag)
	if err != nil || exact == "" {
		return Release{}, fmt.Errorf("historical release requires an exact tag")
	}
	endpoint := strings.TrimRight(source.APIBaseURL, "/") + "/repos/" + source.Repository + "/releases/tags/" + url.PathEscape(exact)
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return Release{}, err
	}
	request.Header.Set("Accept", "application/vnd.github+json")
	request.Header.Set("X-GitHub-Api-Version", "2022-11-28")
	response, err := source.Client.Do(request)
	if err != nil {
		return Release{}, err
	}
	defer response.Body.Close()
	if response.StatusCode == http.StatusNotFound {
		return Release{}, ErrNoRelease
	}
	if response.StatusCode != http.StatusOK {
		return Release{}, fmt.Errorf("exact GitHub release returned HTTP %d", response.StatusCode)
	}
	decoder := json.NewDecoder(io.LimitReader(response.Body, maxReleaseListBytes))
	release, err := decodeGitHubRelease(decoder)
	if err != nil {
		return Release{}, err
	}
	if release == nil || release.TagName != exact {
		return Release{}, ErrNoRelease
	}
	if err := decoder.Decode(&struct{}{}); err != io.EOF {
		return Release{}, fmt.Errorf("exact GitHub release has trailing data")
	}
	return *release, nil
}

func decodeGitHubRelease(decoder *json.Decoder) (*Release, error) {
	var item struct {
		TagName     string    `json:"tag_name"`
		Prerelease  bool      `json:"prerelease"`
		Draft       bool      `json:"draft"`
		PublishedAt time.Time `json:"published_at"`
		Assets      []struct {
			Name               string `json:"name"`
			BrowserDownloadURL string `json:"browser_download_url"`
		} `json:"assets"`
	}
	if err := decoder.Decode(&item); err != nil {
		return nil, fmt.Errorf("decode GitHub release: %w", err)
	}
	if item.Draft {
		return nil, nil
	}
	assetURLs := make(map[string]string, len(item.Assets))
	for _, asset := range item.Assets {
		assetURLs[asset.Name] = asset.BrowserDownloadURL
	}
	indexURL, attestationURL, rootURL := assetURLs[ReleaseIndexAssetName], assetURLs[ReleaseIndexAttestationAssetName], assetURLs[TrustedRootAssetName]
	if indexURL == "" || attestationURL == "" || rootURL == "" {
		return nil, nil
	}
	return &Release{TagName: item.TagName, Prerelease: item.Prerelease, PublishedAt: item.PublishedAt,
		IndexURL: indexURL, IndexAttestationURL: attestationURL, TrustedRootURL: rootURL}, nil
}

func expectReleaseListDelim(decoder *json.Decoder, delim json.Delim) error {
	token, err := decoder.Token()
	if err != nil {
		return fmt.Errorf("decode GitHub releases: %w", err)
	}
	if token != delim {
		return fmt.Errorf("decode GitHub releases: expected %q in the release array", delim)
	}
	return nil
}

func (source *GitHubSource) Fetch(ctx context.Context, location string, limit int64) ([]byte, error) {
	if source == nil {
		return nil, fmt.Errorf("GitHub HTTP client is required")
	}
	return source.fetch(ctx, location, limit, source.Client, false)
}

// FetchLong downloads a large release archive body. Metadata stays on the
// short-timeout Fetch client; this client allows a long body transfer while
// cancelling a stalled read.
func (source *GitHubSource) FetchLong(ctx context.Context, location string, limit int64) ([]byte, error) {
	if source == nil {
		return nil, fmt.Errorf("GitHub HTTP client is required")
	}
	client := source.longBodyClient
	if client == nil {
		client = source.Client
	}
	return source.fetch(ctx, location, limit, client, true)
}

func (source *GitHubSource) fetch(ctx context.Context, location string, limit int64, client *http.Client, longBody bool) ([]byte, error) {
	if source == nil || client == nil {
		return nil, fmt.Errorf("GitHub HTTP client is required")
	}
	if limit <= 0 {
		return nil, fmt.Errorf("positive download limit is required")
	}
	parsed, err := url.Parse(location)
	if err != nil {
		return nil, fmt.Errorf("parse GitHub asset URL: %w", err)
	}
	if err := source.admitURL(parsed); err != nil {
		return nil, err
	}
	if fixtureBase, fixtureMode := localFixtureBase(source.APIBaseURL); fixtureMode && parsed.Host != fixtureBase.Host {
		parsed = &url.URL{
			Scheme: fixtureBase.Scheme,
			Host:   fixtureBase.Host,
			Path:   "/assets/" + url.PathEscape(path.Base(parsed.Path)),
		}
	}
	requestCtx := ctx
	cancel := func() {}
	if longBody {
		requestCtx, cancel = context.WithCancel(ctx)
	}
	defer cancel()
	request, err := http.NewRequestWithContext(requestCtx, http.MethodGet, parsed.String(), nil)
	if err != nil {
		return nil, err
	}
	request.Header.Set("Accept", "application/octet-stream")
	response, err := client.Do(request)
	if err != nil {
		return nil, err
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("GitHub asset returned HTTP %d", response.StatusCode)
	}
	var body io.Reader = response.Body
	var guard *stallGuard
	if longBody {
		guard = newStallGuard(defaultGitHubStallGuardPeriod, cancel)
		defer guard.stop()
		body = &stallReader{reader: response.Body, guard: guard}
	}
	data, err := io.ReadAll(io.LimitReader(body, limit+1))
	if err != nil {
		if guard != nil && guard.fired() {
			return nil, fmt.Errorf("GitHub asset download stalled for %s", defaultGitHubStallGuardPeriod)
		}
		return nil, err
	}
	if int64(len(data)) > limit {
		return nil, fmt.Errorf("GitHub asset exceeds %d bytes", limit)
	}
	return data, nil
}

type stallGuard struct {
	timeout    time.Duration
	cancel     context.CancelFunc
	mu         sync.Mutex
	timer      *time.Timer
	generation uint64
	stopped    bool
	stalled    bool
}

func newStallGuard(timeout time.Duration, cancel context.CancelFunc) *stallGuard {
	guard := &stallGuard{timeout: timeout, cancel: cancel}
	guard.arm()
	return guard
}

// arm replaces the pending timer with a fresh generation so an already-fired
// callback cannot cancel a read that has since made progress.
func (guard *stallGuard) arm() {
	guard.generation++
	generation := guard.generation
	if guard.timer != nil {
		guard.timer.Stop()
	}
	guard.timer = time.AfterFunc(guard.timeout, func() {
		guard.expire(generation)
	})
}

func (guard *stallGuard) expire(generation uint64) {
	guard.mu.Lock()
	defer guard.mu.Unlock()
	if guard.stopped || guard.stalled || guard.generation != generation {
		return
	}
	guard.stalled = true
	guard.cancel()
}

func (guard *stallGuard) touch() {
	guard.mu.Lock()
	defer guard.mu.Unlock()
	if !guard.stopped && !guard.stalled {
		guard.arm()
	}
}

func (guard *stallGuard) stop() {
	guard.mu.Lock()
	defer guard.mu.Unlock()
	guard.stopped = true
	if guard.timer != nil {
		guard.timer.Stop()
	}
}

func (guard *stallGuard) fired() bool {
	guard.mu.Lock()
	defer guard.mu.Unlock()
	return guard.stalled
}

type stallReader struct {
	reader io.Reader
	guard  *stallGuard
}

func (reader *stallReader) Read(buffer []byte) (int, error) {
	read, err := reader.reader.Read(buffer)
	if read > 0 {
		reader.guard.touch()
	}
	return read, err
}

func (source *GitHubSource) admitURL(parsed *url.URL) error {
	fixtureBase, fixtureMode := localFixtureBase(source.APIBaseURL)
	if parsed.Scheme != "https" && !fixtureMode {
		return fmt.Errorf("release asset URL must use HTTPS")
	}
	if fixtureMode {
		if parsed.Scheme == fixtureBase.Scheme && parsed.Host == fixtureBase.Host {
			return nil
		}
	}
	switch strings.ToLower(parsed.Hostname()) {
	case "github.com", "api.github.com", "objects.githubusercontent.com", "release-assets.githubusercontent.com", "github-releases.githubusercontent.com":
		return nil
	default:
		return fmt.Errorf("release asset host %q is not GitHub-controlled", parsed.Hostname())
	}
}

func localFixtureBase(raw string) (*url.URL, bool) {
	parsed, err := url.Parse(raw)
	return parsed, err == nil && parsed.Scheme == "http" && parsed.Port() != "" &&
		isLoopbackFixtureHost(parsed.Hostname())
}

func isLoopbackFixtureHost(host string) bool {
	host = strings.ToLower(strings.TrimSuffix(host, "."))
	if host == "localhost" || strings.HasSuffix(host, ".localhost") {
		return true
	}
	parsed := net.ParseIP(host)
	return parsed != nil && parsed.IsLoopback()
}
